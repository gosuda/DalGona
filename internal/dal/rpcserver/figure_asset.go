package rpcserver

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/document"
	"github.com/gosuda/dalgona/internal/dal/figure"
	"github.com/gosuda/dalgona/internal/dal/rpc"

	"github.com/gosuda/marksani"
)

func figureMethods() map[string]method {
	return map[string]method{rpc.MethodFigureRead: (*server).figureRead}
}

func (s *server) figureRead(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	p, err := decodeFigureReadParams(params)
	if err != nil {
		return nil, err
	}
	if s.opts.Figures == nil {
		return nil, figureUnavailable()
	}
	kind, err := validateFigureReadParams(p)
	if err != nil {
		return nil, err
	}
	snap, err := s.figureDocumentSnapshot(ctx, p.ThreadID, p.ItemID)
	if err != nil {
		return nil, err
	}
	source, err := figureSourceForParams(snap, p, kind)
	if err != nil {
		return nil, err
	}
	ref := s.opts.Figures.Seal(figure.SealRequest{
		Generation: p.Generation, DialectRevision: p.DialectRevision,
		Item: p.ItemID, Block: figureBlockToken(p), Kind: kind,
		Inputs: figureRenderingInputs(p.Inputs), Source: []byte(source),
	})
	result, err := s.opts.Figures.Fetch(ctx, ref)
	if err != nil {
		return nil, figureReadError(err)
	}
	return marshalFigureReadResult(figureReadResultFrom(result))
}

func figureUnavailable() *rpc.RPCError {
	return &rpc.RPCError{Code: rpc.CodeNotAvailable, Message: "figure service is not available"}
}

func figureReadError(err error) error {
	switch {
	case errors.Is(err, figure.ErrStaleRef):
		return rpc.NativeKind(rpc.ErrorStaleRevision)
	case errors.Is(err, figure.ErrClosed):
		return figureUnavailable()
	default:
		return internalError(err)
	}
}

func figureStale() error {
	return rpc.NativeKind(rpc.ErrorStaleRevision)
}

func (s *server) figureDocumentSnapshot(ctx context.Context, threadID, itemID string) (document.Snapshot, error) {
	if s.host == nil {
		return document.Snapshot{}, figureUnavailable()
	}
	key := document.MessageKey{Thread: threadID, Item: itemID}
	if docs := s.host.Documents(); docs != nil {
		snap, err := docs.Snapshot(key)
		switch {
		case err == nil:
			return snap, nil
		case errors.Is(err, document.ErrNoSession):
		default:
			return document.Snapshot{}, internalError(err)
		}
	}
	text, err := s.completedMessageText(ctx, threadID, itemID)
	if err != nil {
		return document.Snapshot{}, err
	}
	patches, err := document.ReplayFinal(itemID, text, document.ServerOptions)
	if err != nil {
		return document.Snapshot{}, internalError(err)
	}
	view := document.Snapshot{Key: key, Generation: itemID, DialectRevision: marksani.DialectRevision}
	for _, patch := range patches {
		view.Sealed = append(view.Sealed, patch.Sealed...)
		view.Tail = patch.Tail
		view.Revision = patch.Revision
		view.Through = patch.Through
		view.Final = patch.Final
	}
	return view, nil
}

func figureSourceForParams(snap document.Snapshot, p rpc.FigureReadParams, kind figure.Kind) (string, error) {
	if figureParamsStale(snap, p) {
		return "", figureStale()
	}
	block, ok := figureSealedBlockByID(snap, p.Block)
	if !ok {
		return "", figureStale()
	}
	source, err := figureSourceForBlock(block, p, kind)
	if err != nil {
		return "", err
	}
	return validatedFigureSource(source)
}

func figureParamsStale(snap document.Snapshot, p rpc.FigureReadParams) bool {
	return p.Generation != p.ItemID || snap.Generation != p.Generation ||
		snap.DialectRevision != p.DialectRevision || snap.Key.Item != p.ItemID || snap.Key.Thread != p.ThreadID
}

func figureSourceForBlock(block marksani.Block, p rpc.FigureReadParams, kind figure.Kind) (string, error) {
	if p.RunStart != nil {
		return figureDescendantSource(block, *p.RunStart, kind)
	}
	return figureBlockSource(block, kind)
}

func validatedFigureSource(source string) (string, error) {
	if source == "" {
		return "", invalidParams("figure source is empty")
	}
	if len(source) > figure.SourceLimit {
		return "", invalidParams("figure source exceeds size limit")
	}
	return source, nil
}

func figureSealedBlockByID(snap document.Snapshot, id string) (marksani.Block, bool) {
	for _, block := range snap.Sealed {
		if block.ID == id {
			return block, true
		}
	}
	return marksani.Block{}, false
}

func figureBlockSource(block marksani.Block, kind figure.Kind) (string, error) {
	switch block.Kind {
	case marksani.Formula:
		if kind != figure.KindMath {
			return "", figureStale()
		}
		return joinedRunText(block.Runs), nil
	case marksani.Diagram, marksani.CodeBlock:
		if diagramKind(block.Language) != kind {
			return "", figureStale()
		}
		return joinedRunText(block.Runs), nil
	case marksani.Paragraph, marksani.Heading, marksani.Rule, marksani.Quote, marksani.UnorderedList, marksani.OrderedList, marksani.ListItem, marksani.Table, marksani.TableHeader, marksani.TableRow, marksani.TableCell, marksani.Literal, marksani.Trivia:
		return "", figureStale()
	default:
		return "", figureStale()
	}
}

func diagramKind(language string) figure.Kind {
	switch language {
	case "mermaid":
		return figure.KindMermaid
	case "d2":
		return figure.KindD2
	case "svg":
		return figure.KindSVG
	case "nomnoml":
		return figure.KindNomnoml
	default:
		return ""
	}
}

func figureDescendantSource(parent marksani.Block, start int, kind figure.Kind) (string, error) {
	run, hasRun := figureFormulaRun(parent, start)
	child, hasChild := figureDescendantBlockByStart(parent, start, kind)
	if hasRun == hasChild {
		return "", figureStale()
	}
	if hasRun {
		if kind != figure.KindMath || parent.Kind == marksani.Formula || parent.Kind == marksani.Diagram || run.Span.Start < parent.Span.Start || run.Span.End > parent.Span.End {
			return "", figureStale()
		}
		return run.Text, nil
	}
	return figureBlockSource(child, kind)
}

func figureDescendantBlockByStart(parent marksani.Block, start int, kind figure.Kind) (marksani.Block, bool) {
	if start < parent.Span.Start || start > parent.Span.End {
		return marksani.Block{}, false
	}
	var found marksani.Block
	count := 0
	var walk func(blocks []marksani.Block)
	walk = func(blocks []marksani.Block) {
		for _, block := range blocks {
			if block.Span.Start == start && block.Span.End > block.Span.Start && block.Span.End <= parent.Span.End && figureBlockMatchesKind(block, kind) {
				count++
				found = block
			}
			walk(block.Children)
		}
	}
	walk(parent.Children)
	if count != 1 {
		return marksani.Block{}, false
	}
	return found, true
}

func figureBlockMatchesKind(block marksani.Block, kind figure.Kind) bool {
	if block.Kind == marksani.Formula {
		return kind == figure.KindMath
	}
	return (block.Kind == marksani.Diagram || block.Kind == marksani.CodeBlock) && diagramKind(block.Language) == kind
}

func figureFormulaRun(block marksani.Block, start int) (marksani.Run, bool) {
	for _, run := range block.Runs {
		if run.Kind == marksani.InlineFormula && run.Span.Start == start {
			return run, true
		}
	}
	for _, child := range block.Children {
		if run, ok := figureFormulaRun(child, start); ok {
			return run, true
		}
	}
	return marksani.Run{}, false
}

func joinedRunText(runs []marksani.Run) string {
	var out strings.Builder
	for _, run := range runs {
		out.WriteString(run.Text)
	}
	return out.String()
}

func figureBlockToken(p rpc.FigureReadParams) string {
	if p.RunStart == nil {
		return p.Block
	}
	return p.Block + "@" + strconv.Itoa(*p.RunStart)
}

var figureReadRequiredFields = []string{
	"threadId", "itemId", "generation", "dialectRevision", "block", "kind", "inputs",
}

var figureInputsRequiredFields = []string{
	"dark", "palette", "scale", "maxCols", "maxRows", "display",
}

func requireFigureFields(seen map[string]bool, required []string) error {
	for _, name := range required {
		if !seen[name] {
			return invalidParams("missing required field " + name)
		}
	}
	return nil
}

func decodeFigureReadParams(params jsontext.Value) (rpc.FigureReadParams, error) {
	var p rpc.FigureReadParams
	seen := map[string]bool{}
	err := decodeParams(params, func(name string, d *jsontext.Decoder) error {
		if seen[name] {
			return fmt.Errorf("duplicate field %q", name)
		}
		seen[name] = true
		return readFigureReadMember(name, d, &p)
	})
	if err != nil {
		return p, err
	}
	return p, requireFigureFields(seen, figureReadRequiredFields)
}

func readFigureReadMember(name string, d *jsontext.Decoder, p *rpc.FigureReadParams) error {
	var err error
	switch name {
	case "dialectRevision":
		p.DialectRevision, err = readFigureInt(d)
	case "runStart":
		err = readFigureRunStart(d, p)
	default:
		err = readFigureStringOrRestMember(name, d, p)
	}
	return err
}

func readFigureRunStart(d *jsontext.Decoder, p *rpc.FigureReadParams) error {
	start, err := readFigureInt(d)
	if err == nil {
		p.RunStart = &start
	}
	return err
}

func readFigureStringOrRestMember(name string, d *jsontext.Decoder, p *rpc.FigureReadParams) error {
	if handled, err := readFigureStringMember(name, d, p); handled {
		return err
	}
	return readFigureReadMemberRest(name, d, p)
}

func readFigureStringMember(name string, d *jsontext.Decoder, p *rpc.FigureReadParams) (bool, error) {
	var err error
	switch name {
	case "threadId":
		p.ThreadID, err = readFigureString(d)
	case "itemId":
		p.ItemID, err = readFigureString(d)
	case "generation":
		p.Generation, err = readFigureString(d)
	case "block":
		p.Block, err = readFigureString(d)
	case "kind":
		p.Kind, err = readFigureString(d)
	default:
		return false, nil
	}
	return true, err
}

func readFigureReadMemberRest(name string, d *jsontext.Decoder, p *rpc.FigureReadParams) error {
	if name == "inputs" {
		return readFigureInputs(d, &p.Inputs)
	}
	return fmt.Errorf("unknown field %q", name)
}

func readFigureInputs(d *jsontext.Decoder, in *rpc.FigureRenderingInputs) error {
	seen := map[string]bool{}
	err := rpc.ReadMembers(d, func(name string, d *jsontext.Decoder) error {
		if seen[name] {
			return fmt.Errorf("duplicate field %q", name)
		}
		seen[name] = true
		return readFigureInputsMember(name, d, in)
	})
	if err != nil {
		return err
	}
	return requireFigureFields(seen, figureInputsRequiredFields)
}

func readFigureInputsMember(name string, d *jsontext.Decoder, in *rpc.FigureRenderingInputs) error {
	var err error
	switch name {
	case "dark":
		in.Dark, err = readFigureBool(d)
	case "palette":
		in.Palette, err = readFigureString(d)
	case "scale":
		in.Scale, err = readFigureFloat32(d)
	case "maxCols":
		in.MaxCols, err = readFigureInt(d)
	case "maxRows":
		in.MaxRows, err = readFigureInt(d)
	case "display":
		in.Display, err = readFigureBool(d)
	default:
		err = fmt.Errorf("unknown field %q", name)
	}
	return err
}

func readFigureFloat32(d *jsontext.Decoder) (float32, error) {
	t, ok, err := rpc.ReadToken(d, jsontext.KindNumber)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, errors.New("expected a number")
	}
	f, parseErr := strconv.ParseFloat(t.String(), 32)
	if parseErr != nil {
		return 0, errors.New("expected a number")
	}
	return float32(f), nil
}

func readFigureString(d *jsontext.Decoder) (string, error) {
	t, ok, err := rpc.ReadToken(d, jsontext.KindString)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errors.New("expected a string")
	}
	return t.String(), nil
}

func readFigureBool(d *jsontext.Decoder) (bool, error) {
	t, ok, err := rpc.ReadToken(d, jsontext.KindTrue, jsontext.KindFalse)
	if err != nil {
		return false, err
	}
	if !ok {
		return false, errors.New("expected a boolean")
	}
	return t.Bool(), nil
}

func readFigureInt(d *jsontext.Decoder) (int, error) {
	t, ok, err := rpc.ReadToken(d, jsontext.KindNumber)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, errors.New("expected an integer")
	}
	n, parseErr := strconv.ParseInt(t.String(), 10, 64)
	if parseErr != nil {
		return 0, errors.New("expected an integer")
	}
	return int(n), nil
}

func validateFigureReadParams(p rpc.FigureReadParams) (figure.Kind, error) {
	if p.ThreadID == "" {
		return "", invalidParams("threadId is required")
	}
	if p.ItemID == "" {
		return "", invalidParams("itemId is required")
	}
	if p.Generation == "" {
		return "", invalidParams("generation is required")
	}
	if p.Generation != p.ItemID {
		return "", figureStale()
	}
	if p.Block == "" {
		return "", invalidParams("block is required")
	}
	if p.RunStart != nil && *p.RunStart < 0 {
		return "", invalidParams("runStart must not be negative")
	}
	if err := validateFigureInputs(p.Inputs); err != nil {
		return "", err
	}
	return figureKind(p.Kind)
}

func validateFigureInputs(in rpc.FigureRenderingInputs) error {
	if in.Scale < 0 {
		return invalidParams("scale must not be negative")
	}
	if in.MaxCols < 0 {
		return invalidParams("maxCols must not be negative")
	}
	if in.MaxRows < 0 {
		return invalidParams("maxRows must not be negative")
	}
	return nil
}

func figureRenderingInputs(in rpc.FigureRenderingInputs) figure.RenderingInputs {
	return figure.RenderingInputs{
		Dark: in.Dark, Palette: in.Palette, Scale: in.Scale,
		MaxCols: in.MaxCols, MaxRows: in.MaxRows, Display: in.Display,
	}
}

func figureKind(raw string) (figure.Kind, error) {
	switch figure.Kind(raw) {
	case figure.KindMath, figure.KindMermaid, figure.KindD2, figure.KindSVG, figure.KindNomnoml:
		return figure.Kind(raw), nil
	default:
		return "", invalidParams("unsupported figure kind " + raw)
	}
}

func figureReadResultFrom(result figure.Result) rpc.FigureReadResult {
	return rpc.FigureReadResult{
		Kind: string(result.Kind), PNG: result.PNG,
		Width: result.Width, Height: result.Height, Baseline: result.Baseline,
		Nodes: result.Nodes, Edges: result.Edges,
		AccessibleText: result.AccessibleText, Source: result.Source,
		Reason: string(result.Reason), Detail: result.Detail,
	}
}

func marshalFigureReadResult(res rpc.FigureReadResult) (jsontext.Value, error) {
	out, err := rpc.Marshal(res)
	if err != nil {
		return nil, err
	}
	if len(out) < rpc.FrameLimit {
		return out, nil
	}
	return marshalFigureLimitsResult(figureLimitsFallback(res))
}

func marshalFigureLimitsResult(res rpc.FigureReadResult) (jsontext.Value, error) {
	out, err := rpc.Marshal(res)
	if err != nil {
		return nil, err
	}
	if len(out) < rpc.FrameLimit {
		return out, nil
	}
	res.Source = nil
	res.AccessibleText = ""
	res.Detail = "figure response exceeds frame limit; source omitted"
	out, err = rpc.Marshal(res)
	if err != nil {
		return nil, err
	}
	if len(out) >= rpc.FrameLimit {
		return nil, &rpc.RPCError{Code: rpc.CodeInternal, Message: "figure response exceeds frame limit"}
	}
	return out, nil
}

func figureLimitsFallback(res rpc.FigureReadResult) rpc.FigureReadResult {
	return rpc.FigureReadResult{
		Kind: res.Kind, Source: res.Source, AccessibleText: res.AccessibleText,
		Reason: string(figure.ReasonLimits), Detail: "figure response exceeds frame limit",
	}
}
