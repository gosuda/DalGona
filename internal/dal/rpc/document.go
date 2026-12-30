package rpc

import (
	"bytes"
	"encoding/base64"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gosuda/marksani"
)

const (
	MethodDocumentPatch    = "dalgona/document/patch"
	MethodDocumentSnapshot = "dalgona/document/snapshot"
	MethodDocumentSource   = "dalgona/document/source"
	MethodDocumentFragment = "dalgona/document/fragment"

	DocumentSchemaVersion = 1

	DocumentFrameLimit       = 1 << 20
	DocumentFragmentBytes    = 512 << 10
	DocumentTransactionLimit = 32 << 20
	DocumentSourceChunkLimit = 256 << 10
)

const (
	documentMaxKindLen        = 64
	documentMaxPatchBlocks    = 16384
	documentMaxSnapshotBlocks = 524288
	documentMaxBlockDepth     = 32
	documentMaxDiagnostics    = 256
)

var (
	documentPatchFields    = []string{"schemaVersion", "threadId", "itemId", "generation", "dialectRevision", "base", "revision", "through", "final", "sealed", "tail"}
	documentSnapshotFields = []string{"schemaVersion", "threadId", "itemId", "generation", "dialectRevision", "revision", "through", "final", "sealed", "tail"}
	documentFragmentFields = []string{"schemaVersion", "threadId", "itemId", "generation", "dialectRevision", "transaction", "method", "index", "count", "total", "payload"}
	documentSourceFields   = []string{"threadId", "itemId", "generation", "dialectRevision", "span"}
)

type documentBudget struct {
	nodes       int
	diagnostics int
}

type documentBlockScope struct {
	generation string
	through    int
	limit      int
	budget     *documentBudget
}

func (s DocumentSpan) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, s) }

func (d DocumentDiagnostic) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, d) }

func (r DocumentRun) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, r) }

func (b DocumentBlock) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, b) }

func (p DocumentPatch) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, p) }

func (s DocumentSnapshot) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, s) }

func (p DocumentSnapshotParams) MarshalJSONTo(enc *jsontext.Encoder) error {
	return marshalTo(enc, p)
}

func (p DocumentSourceParams) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, p) }

func (r DocumentSourceResult) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, r) }

func (f DocumentFragment) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, f) }

func (s DocumentSpan) Encode(o *Writer) {
	o.Open()
	o.Int("start", int64(s.Start))
	o.Int("end", int64(s.End))
	o.Close()
}

func (d DocumentDiagnostic) Encode(o *Writer) {
	o.Open()
	o.Key("span")
	d.Span.Encode(o)
	o.Str("reason", d.Reason)
	o.Close()
}

func (r DocumentRun) Encode(o *Writer) {
	o.Open()
	o.Str("kind", r.Kind)
	o.Key("span")
	r.Span.Encode(o)
	o.Str("text", r.Text)
	if r.Style != 0 {
		o.Int("style", int64(r.Style))
	}
	o.OptStr("link", r.Link)
	o.OptStr("title", r.Title)
	o.OptStr("imageUrl", r.ImageURL)
	if r.Link != "" {
		o.Int("linkStart", int64(r.LinkStart))
	}
	if r.Display {
		o.Bool("display", true)
	}
	if len(r.Body) > 0 {
		o.Key("body")
		o.OpenArray()
		for _, span := range r.Body {
			span.Encode(o)
		}
		o.CloseArray()
	}
	if r.Grade != "" && r.Grade != "exact" {
		o.Str("grade", r.Grade)
	}
	o.OptStr("reason", r.Reason)
	o.Close()
}

func (b DocumentBlock) Encode(o *Writer) {
	o.Open()
	o.OptStr("id", b.ID)
	o.Str("kind", b.Kind)
	o.Key("span")
	b.Span.Encode(o)
	if len(b.Children) > 0 {
		encodeDocumentBlocks(o, "children", b.Children)
	}
	encodeDocumentBlockRuns(o, b.Runs)
	if b.Level != 0 {
		o.Int("level", int64(b.Level))
	}
	if b.StartNumber != 0 {
		o.Int("startNumber", int64(b.StartNumber))
	}
	if b.Tight {
		o.Bool("tight", true)
	}
	o.OptStr("task", b.Task)
	o.OptStr("language", b.Language)
	o.OptStr("fence", b.Fence)
	o.OptStr("align", b.Align)
	encodeDocumentBlockDiagnostics(o, b.Diagnostics)
	o.Close()
}

func encodeDocumentBlocks(o *Writer, key string, blocks []DocumentBlock) {
	o.Key(key)
	o.OpenArray()
	for _, block := range blocks {
		block.Encode(o)
	}
	o.CloseArray()
}

func encodeDocumentBlockRuns(o *Writer, runs []DocumentRun) {
	if len(runs) == 0 {
		return
	}
	o.Key("runs")
	o.OpenArray()
	for _, run := range runs {
		run.Encode(o)
	}
	o.CloseArray()
}

func encodeDocumentBlockDiagnostics(o *Writer, diagnostics []DocumentDiagnostic) {
	if len(diagnostics) == 0 {
		return
	}
	o.Key("diagnostics")
	o.OpenArray()
	for _, diagnostic := range diagnostics {
		diagnostic.Encode(o)
	}
	o.CloseArray()
}

func (p DocumentPatch) Encode(o *Writer) {
	o.Open()
	o.Int("schemaVersion", int64(p.SchemaVersion))
	o.Str("threadId", p.ThreadID)
	o.Str("itemId", p.ItemID)
	o.Str("generation", p.Generation)
	o.Int("dialectRevision", int64(p.DialectRevision))
	o.Str("base", strconv.FormatUint(p.Base, 10))
	o.Str("revision", strconv.FormatUint(p.Revision, 10))
	o.Str("through", strconv.FormatInt(int64(p.Through), 10))
	o.Bool("final", p.Final)
	encodeDocumentBlocks(o, "sealed", p.Sealed)
	encodeDocumentBlocks(o, "tail", p.Tail)
	o.Close()
}

func (s DocumentSnapshot) Encode(o *Writer) {
	o.Open()
	o.Int("schemaVersion", int64(s.SchemaVersion))
	o.Str("threadId", s.ThreadID)
	o.Str("itemId", s.ItemID)
	o.Str("generation", s.Generation)
	o.Int("dialectRevision", int64(s.DialectRevision))
	o.Str("revision", strconv.FormatUint(s.Revision, 10))
	o.Str("through", strconv.FormatInt(int64(s.Through), 10))
	o.Bool("final", s.Final)
	encodeDocumentBlocks(o, "sealed", s.Sealed)
	encodeDocumentBlocks(o, "tail", s.Tail)
	o.Close()
}

func (p DocumentSnapshotParams) Encode(o *Writer) {
	o.Open()
	o.Str("threadId", p.ThreadID)
	o.Str("itemId", p.ItemID)
	if p.Transaction != "" {
		o.Str("transaction", p.Transaction)
		o.Int("index", int64(p.Index))
	}
	o.Close()
}

func (p DocumentSourceParams) Encode(o *Writer) {
	o.Open()
	o.Str("threadId", p.ThreadID)
	o.Str("itemId", p.ItemID)
	o.Str("generation", p.Generation)
	o.Int("dialectRevision", int64(p.DialectRevision))
	o.Key("span")
	p.Span.Encode(o)
	o.Close()
}

func (r DocumentSourceResult) Encode(o *Writer) {
	o.Open()
	o.Str("threadId", r.ThreadID)
	o.Str("itemId", r.ItemID)
	o.Str("generation", r.Generation)
	o.Int("dialectRevision", int64(r.DialectRevision))
	o.Key("span")
	r.Span.Encode(o)
	o.Str("source", base64.StdEncoding.EncodeToString(r.Source))
	o.Close()
}

func (f DocumentFragment) Encode(o *Writer) {
	o.Open()
	o.Int("schemaVersion", int64(f.SchemaVersion))
	o.Str("threadId", f.ThreadID)
	o.Str("itemId", f.ItemID)
	o.Str("generation", f.Generation)
	o.Int("dialectRevision", int64(f.DialectRevision))
	o.Str("transaction", f.Transaction)
	o.Str("method", f.Method)
	o.Int("index", int64(f.Index))
	o.Int("count", int64(f.Count))
	o.Int("total", int64(f.Total))
	o.Str("payload", base64.StdEncoding.EncodeToString(f.Payload))
	o.Close()
}

func documentSpanFromMarksani(span marksani.Span) DocumentSpan {
	return DocumentSpan{Start: span.Start, End: span.End}
}

func documentSpanToMarksani(span DocumentSpan) marksani.Span {
	return marksani.Span{Start: span.Start, End: span.End}
}

func documentGradeFromMarksani(grade marksani.Grade) (string, error) {
	switch grade {
	case marksani.Exact:
		return "exact", nil
	case marksani.High:
		return "high", nil
	case marksani.Medium:
		return "medium", nil
	case marksani.Unsure:
		return "unsure", nil
	default:
		return "", errors.New("document: unknown marksani grade")
	}
}

func documentGradeToMarksani(grade string) marksani.Grade {
	switch grade {
	case "high":
		return marksani.High
	case "medium":
		return marksani.Medium
	case "unsure":
		return marksani.Unsure
	default:
		return marksani.Exact
	}
}

func documentStyleToMarksani(style int) marksani.Style {
	if style < 0 || style > 15 {
		return 0
	}
	return marksani.Style(style)
}

func documentRunFromMarksani(run marksani.Run) (DocumentRun, error) {
	grade, err := documentGradeFromMarksani(run.Grade)
	if err != nil {
		return DocumentRun{}, err
	}
	out := DocumentRun{
		Kind:      string(run.Kind),
		Span:      documentSpanFromMarksani(run.Span),
		Text:      run.Text,
		Style:     int(run.Style),
		Link:      run.Link,
		Title:     run.Title,
		ImageURL:  run.ImageURL,
		LinkStart: run.LinkStart,
		Display:   run.Display,
		Grade:     grade,
		Reason:    string(run.Reason),
	}
	for _, span := range run.Body {
		out.Body = append(out.Body, documentSpanFromMarksani(span))
	}
	if err := validateDocumentRunSelf(out); err != nil {
		return DocumentRun{}, err
	}
	return out, nil
}

func documentRunToMarksani(run DocumentRun) marksani.Run {
	out := marksani.Run{
		Kind:      marksani.RunKind(run.Kind),
		Span:      documentSpanToMarksani(run.Span),
		Text:      run.Text,
		Style:     documentStyleToMarksani(run.Style),
		Link:      run.Link,
		Title:     run.Title,
		ImageURL:  run.ImageURL,
		LinkStart: run.LinkStart,
		Display:   run.Display,
		Grade:     documentGradeToMarksani(run.Grade),
		Reason:    marksani.Reason(run.Reason),
	}
	for _, span := range run.Body {
		out.Body = append(out.Body, documentSpanToMarksani(span))
	}
	return out
}

func documentBlockFromMarksani(block marksani.Block) (DocumentBlock, error) {
	out := DocumentBlock{
		ID:          block.ID,
		Kind:        string(block.Kind),
		Span:        documentSpanFromMarksani(block.Span),
		Level:       block.Level,
		StartNumber: block.StartNumber,
		Tight:       block.Tight,
		Task:        string(block.Task),
		Language:    block.Language,
		Fence:       string(block.Fence),
		Align:       string(block.Align),
	}
	var err error
	out.Children, err = documentBlocksFromMarksani(block.Children)
	if err != nil {
		return DocumentBlock{}, err
	}
	for _, run := range block.Runs {
		converted, runErr := documentRunFromMarksani(run)
		if runErr != nil {
			return DocumentBlock{}, runErr
		}
		out.Runs = append(out.Runs, converted)
	}
	for _, diagnostic := range block.Diagnostics {
		out.Diagnostics = append(out.Diagnostics, DocumentDiagnostic{
			Span:   documentSpanFromMarksani(diagnostic.Span),
			Reason: string(diagnostic.Reason),
		})
	}
	if err := validateDocumentBlockLocal(out); err != nil {
		return DocumentBlock{}, err
	}
	return out, nil
}

func documentBlocksFromMarksani(blocks []marksani.Block) ([]DocumentBlock, error) {
	var out []DocumentBlock
	for _, block := range blocks {
		converted, err := documentBlockFromMarksani(block)
		if err != nil {
			return nil, err
		}
		out = append(out, converted)
	}
	return out, nil
}

func (b DocumentBlock) Marksani() marksani.Block {
	out := marksani.Block{
		ID:          b.ID,
		Kind:        marksani.BlockKind(b.Kind),
		Span:        documentSpanToMarksani(b.Span),
		Level:       b.Level,
		StartNumber: b.StartNumber,
		Tight:       b.Tight,
		Task:        marksani.Task(b.Task),
		Language:    b.Language,
		Fence:       marksani.Fence(b.Fence),
		Align:       marksani.Alignment(b.Align),
	}
	for _, child := range b.Children {
		out.Children = append(out.Children, child.Marksani())
	}
	for _, run := range b.Runs {
		out.Runs = append(out.Runs, documentRunToMarksani(run))
	}
	for _, diagnostic := range b.Diagnostics {
		out.Diagnostics = append(out.Diagnostics, marksani.Diagnostic{
			Span:   documentSpanToMarksani(diagnostic.Span),
			Reason: marksani.Reason(diagnostic.Reason),
		})
	}
	return out
}

func DocumentPatchFromMarksani(threadID, itemID string, patch marksani.Patch) (DocumentPatch, error) {
	sealed, err := documentBlocksFromMarksani(patch.Sealed)
	if err != nil {
		return DocumentPatch{}, err
	}
	tail, err := documentBlocksFromMarksani(patch.Tail)
	if err != nil {
		return DocumentPatch{}, err
	}
	out := DocumentPatch{
		SchemaVersion:   DocumentSchemaVersion,
		ThreadID:        threadID,
		ItemID:          itemID,
		Generation:      patch.Generation,
		DialectRevision: marksani.DialectRevision,
		Base:            patch.Base,
		Revision:        patch.Revision,
		Through:         patch.Through,
		Final:           patch.Final,
		Sealed:          sealed,
		Tail:            tail,
	}
	if err := validateDocumentPatch(out); err != nil {
		return DocumentPatch{}, err
	}
	return out, nil
}

type DocumentSnapshotSource struct {
	ThreadID string
	ItemID   string
	Revision uint64
	Through  int
	Final    bool
	Sealed   []marksani.Block
	Tail     []marksani.Block
}

func DocumentSnapshotFromMarksani(source DocumentSnapshotSource) (DocumentSnapshot, error) {
	sealed, err := documentBlocksFromMarksani(source.Sealed)
	if err != nil {
		return DocumentSnapshot{}, err
	}
	tail, err := documentBlocksFromMarksani(source.Tail)
	if err != nil {
		return DocumentSnapshot{}, err
	}
	out := DocumentSnapshot{
		SchemaVersion:   DocumentSchemaVersion,
		ThreadID:        source.ThreadID,
		ItemID:          source.ItemID,
		Generation:      source.ItemID,
		DialectRevision: marksani.DialectRevision,
		Revision:        source.Revision,
		Through:         source.Through,
		Final:           source.Final,
		Sealed:          sealed,
		Tail:            tail,
	}
	if err := validateDocumentSnapshot(out); err != nil {
		return DocumentSnapshot{}, err
	}
	return out, nil
}

func parseDocumentDecimal(text string) (uint64, error) {
	if text == "" || len(text) > 20 {
		return 0, errors.New("document: invalid decimal")
	}
	if len(text) > 1 && text[0] == '0' {
		return 0, errors.New("document: decimal has a leading zero")
	}
	for i := range len(text) {
		if text[i] < '0' || text[i] > '9' {
			return 0, errors.New("document: invalid decimal")
		}
	}
	value, err := strconv.ParseUint(text, 10, 64)
	if err != nil {
		return 0, errors.New("document: decimal out of range")
	}
	return value, nil
}

func parseDocumentThrough(text string) (int, error) {
	value, err := parseDocumentDecimal(text)
	if err != nil {
		return 0, err
	}
	if value > uint64(^uint(0)>>1) {
		return 0, errors.New("document: through out of range")
	}
	return int(value), nil
}

func safeDocumentURL(text string) bool {
	if text == "" || strings.ContainsAny(text, " \t\r\n") {
		return false
	}
	parsed, err := url.Parse(text)
	if err != nil {
		return false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return false
	}
	return parsed.Host != ""
}

func validDocumentKind(kind string) bool {
	if len(kind) < 1 || len(kind) > documentMaxKindLen || !utf8.ValidString(kind) {
		return false
	}
	for _, char := range kind {
		if char < 0x20 || char == 0x7f {
			return false
		}
	}
	return true
}

func validDocumentGrade(grade string) bool {
	switch grade {
	case "", "exact", "high", "medium", "unsure":
		return true
	default:
		return false
	}
}

func documentSpanWithin(span, parent DocumentSpan) bool {
	return span.Start >= parent.Start && span.End <= parent.End
}

func validDocumentSpan(span DocumentSpan) bool {
	return span.Start >= 0 && span.End >= span.Start
}

func validateDocumentHeader(schemaVersion, dialectRevision int, threadID, itemID, generation string) error {
	switch {
	case schemaVersion != DocumentSchemaVersion:
		return errors.New("document: unsupported schema version")
	case dialectRevision < 1:
		return errors.New("document: dialect revision must be at least 1")
	case threadID == "":
		return errors.New("document: threadId is empty")
	case itemID == "":
		return errors.New("document: itemId is empty")
	case generation == "":
		return errors.New("document: generation is empty")
	case generation != itemID:
		return errors.New("document: generation does not match itemId")
	default:
		return nil
	}
}

func validateDocumentSourceHeader(dialectRevision int, threadID, itemID, generation string) error {
	switch {
	case dialectRevision < 1:
		return errors.New("document: dialect revision must be at least 1")
	case threadID == "":
		return errors.New("document: threadId is empty")
	case itemID == "":
		return errors.New("document: itemId is empty")
	case generation == "":
		return errors.New("document: generation is empty")
	case generation != itemID:
		return errors.New("document: generation does not match itemId")
	default:
		return nil
	}
}

func validateDocumentPatch(patch DocumentPatch) error {
	if err := validateDocumentHeader(patch.SchemaVersion, patch.DialectRevision, patch.ThreadID, patch.ItemID, patch.Generation); err != nil {
		return err
	}
	if patch.Through < 0 {
		return errors.New("document: through is negative")
	}
	if patch.Base == ^uint64(0) || patch.Revision != patch.Base+1 {
		return errors.New("document: patch revision does not follow base")
	}
	return validateDocumentBlockArrays(patch.Generation, patch.Through, documentMaxPatchBlocks, patch.Sealed, patch.Tail)
}

func validateDocumentSnapshot(snapshot DocumentSnapshot) error {
	if err := validateDocumentHeader(snapshot.SchemaVersion, snapshot.DialectRevision, snapshot.ThreadID, snapshot.ItemID, snapshot.Generation); err != nil {
		return err
	}
	if snapshot.Through < 0 {
		return errors.New("document: through is negative")
	}
	return validateDocumentBlockArrays(snapshot.Generation, snapshot.Through, documentMaxSnapshotBlocks, snapshot.Sealed, snapshot.Tail)
}

func validateDocumentSnapshotParams(params DocumentSnapshotParams) error {
	if params.ThreadID == "" {
		return errors.New("document: threadId is empty")
	}
	if params.ItemID == "" {
		return errors.New("document: itemId is empty")
	}
	if params.Transaction != "" && params.Index < 1 {
		return errors.New("document: continuation index must be at least 1")
	}
	if params.Transaction == "" && params.Index != 0 {
		return errors.New("document: continuation index requires a transaction")
	}
	return nil
}

func validateDocumentSourceSpan(span DocumentSpan) error {
	if !validDocumentSpan(span) {
		return errors.New("document: invalid span")
	}
	if span.End-span.Start > DocumentSourceChunkLimit {
		return errors.New("document: source span exceeds chunk limit")
	}
	return nil
}

func validateDocumentSourceParams(params DocumentSourceParams) error {
	if err := validateDocumentSourceHeader(params.DialectRevision, params.ThreadID, params.ItemID, params.Generation); err != nil {
		return err
	}
	return validateDocumentSourceSpan(params.Span)
}

func validateDocumentSourceResult(result DocumentSourceResult) error {
	if err := validateDocumentSourceHeader(result.DialectRevision, result.ThreadID, result.ItemID, result.Generation); err != nil {
		return err
	}
	if err := validateDocumentSourceSpan(result.Span); err != nil {
		return err
	}
	if len(result.Source) != result.Span.End-result.Span.Start {
		return errors.New("document: source length does not match span")
	}
	return nil
}

func validateDocumentTransaction(generation, transaction string) error {
	prefix := generation + ":"
	if !strings.HasPrefix(transaction, prefix) {
		return errors.New("document: transaction does not match generation")
	}
	_, err := parseDocumentDecimal(transaction[len(prefix):])
	return err
}

func validateDocumentFragment(fragment DocumentFragment) error {
	if err := validateDocumentHeader(fragment.SchemaVersion, fragment.DialectRevision, fragment.ThreadID, fragment.ItemID, fragment.Generation); err != nil {
		return err
	}
	if fragment.Method != MethodDocumentPatch && fragment.Method != MethodDocumentSnapshot {
		return errors.New("document: unknown fragment method")
	}
	if err := validateDocumentTransaction(fragment.Generation, fragment.Transaction); err != nil {
		return err
	}
	if err := validateDocumentFragmentCounts(fragment); err != nil {
		return err
	}
	return validateDocumentFragmentPayload(fragment)
}

func validateDocumentFragmentCounts(fragment DocumentFragment) error {
	if fragment.Count < 1 {
		return errors.New("document: fragment count must be at least 1")
	}
	if fragment.Index < 0 || fragment.Index >= fragment.Count {
		return errors.New("document: fragment index out of range")
	}
	if fragment.Total < 1 || fragment.Total > DocumentTransactionLimit {
		return errors.New("document: fragment total out of range")
	}
	if fragment.Total < fragment.Count {
		return errors.New("document: fragment total is smaller than count")
	}
	return nil
}

func validateDocumentFragmentPayload(fragment DocumentFragment) error {
	if len(fragment.Payload) < 1 || len(fragment.Payload) > DocumentFragmentBytes {
		return errors.New("document: fragment payload out of range")
	}
	if fragment.Count == 1 && len(fragment.Payload) != fragment.Total {
		return errors.New("document: single fragment payload does not match total")
	}
	if fragment.Total > fragment.Count*DocumentFragmentBytes {
		return errors.New("document: fragment total exceeds fragment capacity")
	}
	return nil
}

func validateDocumentBlockArrays(generation string, through int, maxNodes int, sealed, tail []DocumentBlock) error {
	scope := &documentBlockScope{generation: generation, through: through, limit: maxNodes, budget: &documentBudget{}}
	for i := range sealed {
		if err := validateDocumentBlockTree(&sealed[i], nil, 1, scope); err != nil {
			return err
		}
	}
	for i := range tail {
		if err := validateDocumentBlockTree(&tail[i], nil, 1, scope); err != nil {
			return err
		}
	}
	return nil
}

func validateDocumentBlockTree(block *DocumentBlock, parent *DocumentSpan, depth int, scope *documentBlockScope) error {
	if depth > documentMaxBlockDepth {
		return errors.New("document: block nesting too deep")
	}
	scope.budget.nodes++
	if scope.budget.nodes > scope.limit {
		return errors.New("document: too many blocks")
	}
	if err := validateDocumentBlockLocal(*block); err != nil {
		return err
	}
	if err := validateDocumentBlockPlacement(block, parent, scope); err != nil {
		return err
	}
	scope.budget.diagnostics += len(block.Diagnostics)
	if scope.budget.diagnostics > documentMaxDiagnostics {
		return errors.New("document: too many diagnostics")
	}
	return validateDocumentChildren(block, depth, scope)
}

func validateDocumentBlockPlacement(block *DocumentBlock, parent *DocumentSpan, scope *documentBlockScope) error {
	if block.Span.End > scope.through {
		return errors.New("document: block span exceeds through")
	}
	if parent == nil {
		if block.ID != scope.generation+"#"+strconv.Itoa(block.Span.Start) {
			return errors.New("document: top-level block id does not match span")
		}
	} else if block.ID != "" {
		return errors.New("document: child block id must be empty")
	}
	if parent != nil && !documentSpanWithin(block.Span, *parent) {
		return errors.New("document: child span outside parent span")
	}
	return nil
}

func validateDocumentChildren(block *DocumentBlock, depth int, scope *documentBlockScope) error {
	previousEnd := 0
	seenSpan := false
	for i := range block.Children {
		child := &block.Children[i]
		if err := validateDocumentBlockTree(child, &block.Span, depth+1, scope); err != nil {
			return err
		}
		if child.Span.Start == child.Span.End {
			continue
		}
		if seenSpan && child.Span.Start < previousEnd {
			return errors.New("document: child spans out of order")
		}
		previousEnd = child.Span.End
		seenSpan = true
	}
	return nil
}

func validateDocumentBlockLocal(block DocumentBlock) error {
	if !validDocumentKind(block.Kind) {
		return errors.New("document: invalid block kind")
	}
	if !validDocumentSpan(block.Span) {
		return errors.New("document: invalid block span")
	}
	if block.Level < 0 || block.Level > 6 {
		return errors.New("document: block level out of range")
	}
	if block.StartNumber < 0 {
		return errors.New("document: block startNumber is negative")
	}
	if !utf8.ValidString(block.Language) {
		return errors.New("document: block language is not valid UTF-8")
	}
	if err := validateDocumentBlockEnums(block.Task, block.Fence, block.Align); err != nil {
		return err
	}
	if err := validateDocumentDiagnostics(block.Diagnostics, block.Span); err != nil {
		return err
	}
	return validateDocumentRuns(block.Runs, block.Span)
}

func validateDocumentBlockEnums(task, fence, align string) error {
	switch task {
	case "", "open", "done":
	default:
		return errors.New("document: invalid block task")
	}
	switch fence {
	case "", "open", "closed":
	default:
		return errors.New("document: invalid block fence")
	}
	switch align {
	case "", "left", "center", "right":
	default:
		return errors.New("document: invalid block align")
	}
	return nil
}

func validateDocumentDiagnostics(diagnostics []DocumentDiagnostic, blockSpan DocumentSpan) error {
	for _, diagnostic := range diagnostics {
		if !validDocumentSpan(diagnostic.Span) {
			return errors.New("document: invalid diagnostic span")
		}
		if !documentSpanWithin(diagnostic.Span, blockSpan) {
			return errors.New("document: diagnostic span outside block span")
		}
		if !utf8.ValidString(diagnostic.Reason) {
			return errors.New("document: diagnostic reason is not valid UTF-8")
		}
	}
	return nil
}

func validateDocumentRuns(runs []DocumentRun, blockSpan DocumentSpan) error {
	for _, run := range runs {
		if err := validateDocumentRunSelf(run); err != nil {
			return err
		}
		if !documentSpanWithin(run.Span, blockSpan) {
			return errors.New("document: run span outside block span")
		}
	}
	return nil
}

func validateDocumentRunSelf(run DocumentRun) error {
	if !validDocumentKind(run.Kind) {
		return errors.New("document: invalid run kind")
	}
	if !utf8.ValidString(run.Text) {
		return errors.New("document: run text is not valid UTF-8")
	}
	if !validDocumentSpan(run.Span) {
		return errors.New("document: invalid run span")
	}
	if run.Style < 0 || run.Style > 15 {
		return errors.New("document: run style out of range")
	}
	if !validDocumentGrade(run.Grade) {
		return errors.New("document: invalid run grade")
	}
	if err := validateDocumentRunLinks(run); err != nil {
		return err
	}
	return validateDocumentRunBody(run)
}

func validateDocumentRunLinks(run DocumentRun) error {
	if !utf8.ValidString(run.Title) || !utf8.ValidString(run.Reason) {
		return errors.New("document: run title or reason is not valid UTF-8")
	}
	if err := validateDocumentRunLink(run); err != nil {
		return err
	}
	if run.ImageURL != "" && !safeDocumentURL(run.ImageURL) {
		return errors.New("document: unsafe run imageUrl")
	}
	return nil
}

func validateDocumentRunLink(run DocumentRun) error {
	if run.LinkStart < 0 {
		return errors.New("document: run linkStart is negative")
	}
	if run.Link != "" && !safeDocumentURL(run.Link) {
		return errors.New("document: unsafe run link")
	}
	if run.Link == "" && run.LinkStart != 0 {
		return errors.New("document: run linkStart without link")
	}
	return nil
}

func validateDocumentRunBody(run DocumentRun) error {
	for _, span := range run.Body {
		if !validDocumentSpan(span) {
			return errors.New("document: invalid run body span")
		}
		if !documentSpanWithin(span, run.Span) {
			return errors.New("document: run body span outside run span")
		}
	}
	return nil
}

func decodeDocumentValue(raw jsontext.Value, what string, read func(*jsontext.Decoder) error) error {
	decoder := jsontext.NewDecoder(bytes.NewReader(raw))
	if err := read(decoder); err != nil {
		if _, syntax := errors.AsType[*jsontext.SyntacticError](err); syntax {
			return fmt.Errorf("document: malformed %s", what)
		}
		return err
	}
	if _, err := decoder.ReadToken(); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		if _, syntax := errors.AsType[*jsontext.SyntacticError](err); syntax {
			return fmt.Errorf("document: malformed %s", what)
		}
		return err
	}
	return fmt.Errorf("document: unexpected data after %s", what)
}

func requireDocumentObject(decoder *jsontext.Decoder) error {
	if decoder.PeekKind() != jsontext.KindBeginObject {
		return errors.New("document: expected an object")
	}
	return nil
}

func requireDocumentArray(decoder *jsontext.Decoder) error {
	if decoder.PeekKind() != jsontext.KindBeginArray {
		return errors.New("document: expected an array")
	}
	return nil
}

func requireDocumentFields(seen map[string]bool, fields []string) error {
	for _, field := range fields {
		if !seen[field] {
			return fmt.Errorf("document: missing field %q", field)
		}
	}
	return nil
}

func readDocumentString(decoder *jsontext.Decoder) (string, error) {
	token, ok, err := ReadToken(decoder, jsontext.KindString)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errors.New("document: expected a string")
	}
	return token.String(), nil
}

func readDocumentDecimal(decoder *jsontext.Decoder) (uint64, error) {
	text, err := readDocumentString(decoder)
	if err != nil {
		return 0, err
	}
	return parseDocumentDecimal(text)
}

func readDocumentThrough(decoder *jsontext.Decoder) (int, error) {
	text, err := readDocumentString(decoder)
	if err != nil {
		return 0, err
	}
	return parseDocumentThrough(text)
}

func readDocumentInt(decoder *jsontext.Decoder) (int, error) {
	token, ok, err := ReadToken(decoder, jsontext.KindNumber)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, errors.New("document: expected an integer")
	}
	value, err := strconv.Atoi(token.String())
	if err != nil {
		return 0, errors.New("document: expected an integer")
	}
	return value, nil
}

func readDocumentBool(decoder *jsontext.Decoder) (bool, error) {
	token, ok, err := ReadToken(decoder, jsontext.KindTrue, jsontext.KindFalse)
	if err != nil {
		return false, err
	}
	if !ok {
		return false, errors.New("document: expected a boolean")
	}
	return token.Bool(), nil
}

func readDocumentBase64(decoder *jsontext.Decoder) ([]byte, error) {
	text, err := readDocumentString(decoder)
	if err != nil {
		return nil, err
	}
	data, err := base64.StdEncoding.Strict().DecodeString(text)
	if err != nil {
		return nil, errors.New("document: invalid base64")
	}
	return data, nil
}

func decodeDocumentSpan(decoder *jsontext.Decoder) (DocumentSpan, error) {
	var span DocumentSpan
	if err := requireDocumentObject(decoder); err != nil {
		return span, err
	}
	seen := map[string]bool{}
	err := ReadMembers(decoder, func(name string, decoder *jsontext.Decoder) error {
		if seen[name] {
			return fmt.Errorf("document: duplicate span field %q", name)
		}
		seen[name] = true
		switch name {
		case "start":
			value, err := readDocumentInt(decoder)
			span.Start = value
			return err
		case "end":
			value, err := readDocumentInt(decoder)
			span.End = value
			return err
		default:
			return fmt.Errorf("document: unknown span field %q", name)
		}
	})
	if err != nil {
		return span, err
	}
	if err := requireDocumentFields(seen, []string{"start", "end"}); err != nil {
		return span, err
	}
	if !validDocumentSpan(span) {
		return span, errors.New("document: invalid span")
	}
	return span, nil
}

func decodeDocumentDiagnostic(decoder *jsontext.Decoder) (DocumentDiagnostic, error) {
	var diagnostic DocumentDiagnostic
	if err := requireDocumentObject(decoder); err != nil {
		return diagnostic, err
	}
	seen := map[string]bool{}
	err := ReadMembers(decoder, func(name string, decoder *jsontext.Decoder) error {
		if seen[name] {
			return fmt.Errorf("document: duplicate diagnostic field %q", name)
		}
		seen[name] = true
		switch name {
		case "span":
			span, err := decodeDocumentSpan(decoder)
			diagnostic.Span = span
			return err
		case "reason":
			reason, err := readDocumentString(decoder)
			diagnostic.Reason = reason
			return err
		default:
			return fmt.Errorf("document: unknown diagnostic field %q", name)
		}
	})
	if err != nil {
		return diagnostic, err
	}
	if err := requireDocumentFields(seen, []string{"span", "reason"}); err != nil {
		return diagnostic, err
	}
	return diagnostic, nil
}

func readDocumentDiagnostics(decoder *jsontext.Decoder) ([]DocumentDiagnostic, error) {
	if err := requireDocumentArray(decoder); err != nil {
		return nil, err
	}
	var diagnostics []DocumentDiagnostic
	err := ReadArray(decoder, func() error {
		if len(diagnostics) >= documentMaxDiagnostics {
			return errors.New("document: too many diagnostics")
		}
		diagnostic, err := decodeDocumentDiagnostic(decoder)
		if err != nil {
			return err
		}
		diagnostics = append(diagnostics, diagnostic)
		return nil
	})
	return diagnostics, err
}

func readDocumentBlocks(decoder *jsontext.Decoder) ([]DocumentBlock, error) {
	if err := requireDocumentArray(decoder); err != nil {
		return nil, err
	}
	var blocks []DocumentBlock
	err := ReadArray(decoder, func() error {
		if len(blocks) >= documentMaxSnapshotBlocks {
			return errors.New("document: too many blocks")
		}
		block, err := decodeDocumentBlock(decoder)
		if err != nil {
			return err
		}
		blocks = append(blocks, block)
		return nil
	})
	return blocks, err
}

func readDocumentRuns(decoder *jsontext.Decoder) ([]DocumentRun, error) {
	if err := requireDocumentArray(decoder); err != nil {
		return nil, err
	}
	var runs []DocumentRun
	err := ReadArray(decoder, func() error {
		if len(runs) >= documentMaxPatchBlocks {
			return errors.New("document: too many runs")
		}
		run, err := decodeDocumentRun(decoder)
		if err != nil {
			return err
		}
		runs = append(runs, run)
		return nil
	})
	return runs, err
}

func readDocumentBody(decoder *jsontext.Decoder) ([]DocumentSpan, error) {
	if err := requireDocumentArray(decoder); err != nil {
		return nil, err
	}
	var spans []DocumentSpan
	err := ReadArray(decoder, func() error {
		if len(spans) >= documentMaxPatchBlocks {
			return errors.New("document: too many body spans")
		}
		span, err := decodeDocumentSpan(decoder)
		if err != nil {
			return err
		}
		spans = append(spans, span)
		return nil
	})
	return spans, err
}

func decodeDocumentBlock(decoder *jsontext.Decoder) (DocumentBlock, error) {
	var block DocumentBlock
	if err := requireDocumentObject(decoder); err != nil {
		return block, err
	}
	seen := make(map[string]bool, 13)
	err := ReadMembers(decoder, func(name string, decoder *jsontext.Decoder) error {
		if seen[name] {
			return fmt.Errorf("document: duplicate block field %q", name)
		}
		seen[name] = true
		return readDocumentBlockMember(name, decoder, &block)
	})
	if err != nil {
		return block, err
	}
	if err := requireDocumentFields(seen, []string{"kind", "span"}); err != nil {
		return block, err
	}
	return block, nil
}

func readDocumentBlockMember(name string, decoder *jsontext.Decoder, block *DocumentBlock) error {
	handled, err := readDocumentBlockText(name, decoder, block)
	if handled || err != nil {
		return err
	}
	handled, err = readDocumentBlockScalar(name, decoder, block)
	if handled || err != nil {
		return err
	}
	handled, err = readDocumentBlockList(name, decoder, block)
	if handled || err != nil {
		return err
	}
	return fmt.Errorf("document: unknown block field %q", name)
}

func readDocumentBlockText(name string, decoder *jsontext.Decoder, block *DocumentBlock) (bool, error) {
	switch name {
	case "id":
		value, err := readDocumentString(decoder)
		block.ID = value
		return true, err
	case "kind":
		value, err := readDocumentString(decoder)
		block.Kind = value
		return true, err
	case "task":
		value, err := readDocumentString(decoder)
		block.Task = value
		return true, err
	case "language":
		value, err := readDocumentString(decoder)
		block.Language = value
		return true, err
	case "fence":
		value, err := readDocumentString(decoder)
		block.Fence = value
		return true, err
	case "align":
		value, err := readDocumentString(decoder)
		block.Align = value
		return true, err
	default:
		return false, nil
	}
}

func readDocumentBlockScalar(name string, decoder *jsontext.Decoder, block *DocumentBlock) (bool, error) {
	switch name {
	case "span":
		span, err := decodeDocumentSpan(decoder)
		block.Span = span
		return true, err
	case "level":
		value, err := readDocumentInt(decoder)
		block.Level = value
		return true, err
	case "startNumber":
		value, err := readDocumentInt(decoder)
		block.StartNumber = value
		return true, err
	case "tight":
		value, err := readDocumentBool(decoder)
		block.Tight = value
		return true, err
	default:
		return false, nil
	}
}

func readDocumentBlockList(name string, decoder *jsontext.Decoder, block *DocumentBlock) (bool, error) {
	switch name {
	case "children":
		value, err := readDocumentBlocks(decoder)
		block.Children = value
		return true, err
	case "runs":
		value, err := readDocumentRuns(decoder)
		block.Runs = value
		return true, err
	case "diagnostics":
		value, err := readDocumentDiagnostics(decoder)
		block.Diagnostics = value
		return true, err
	default:
		return false, nil
	}
}

func decodeDocumentRun(decoder *jsontext.Decoder) (DocumentRun, error) {
	run := DocumentRun{Grade: "exact"}
	if err := requireDocumentObject(decoder); err != nil {
		return run, err
	}
	seen := make(map[string]bool, 12)
	hasLinkStart := false
	err := ReadMembers(decoder, func(name string, decoder *jsontext.Decoder) error {
		if seen[name] {
			return fmt.Errorf("document: duplicate run field %q", name)
		}
		seen[name] = true
		return readDocumentRunMember(name, decoder, &run, &hasLinkStart)
	})
	if err != nil {
		return run, err
	}
	if err := requireDocumentFields(seen, []string{"kind", "span", "text"}); err != nil {
		return run, err
	}
	if (run.Link != "") != hasLinkStart {
		return run, errors.New("document: linkStart must be present exactly when link is present")
	}
	return run, nil
}

func readDocumentRunMember(name string, decoder *jsontext.Decoder, run *DocumentRun, hasLinkStart *bool) error {
	handled, err := readDocumentRunText(name, decoder, run)
	if handled || err != nil {
		return err
	}
	handled, err = readDocumentRunScalar(name, decoder, run, hasLinkStart)
	if handled || err != nil {
		return err
	}
	handled, err = readDocumentRunList(name, decoder, run)
	if handled || err != nil {
		return err
	}
	return fmt.Errorf("document: unknown run field %q", name)
}

func readDocumentRunText(name string, decoder *jsontext.Decoder, run *DocumentRun) (bool, error) {
	switch name {
	case "kind":
		value, err := readDocumentString(decoder)
		run.Kind = value
		return true, err
	case "text":
		value, err := readDocumentString(decoder)
		run.Text = value
		return true, err
	case "link":
		value, err := readDocumentString(decoder)
		run.Link = value
		return true, err
	case "title":
		value, err := readDocumentString(decoder)
		run.Title = value
		return true, err
	case "imageUrl":
		value, err := readDocumentString(decoder)
		run.ImageURL = value
		return true, err
	case "grade":
		value, err := readDocumentString(decoder)
		run.Grade = value
		return true, err
	case "reason":
		value, err := readDocumentString(decoder)
		run.Reason = value
		return true, err
	default:
		return false, nil
	}
}

func readDocumentRunScalar(name string, decoder *jsontext.Decoder, run *DocumentRun, hasLinkStart *bool) (bool, error) {
	switch name {
	case "span":
		span, err := decodeDocumentSpan(decoder)
		run.Span = span
		return true, err
	case "style":
		value, err := readDocumentInt(decoder)
		run.Style = value
		return true, err
	case "linkStart":
		value, err := readDocumentInt(decoder)
		run.LinkStart = value
		*hasLinkStart = true
		return true, err
	default:
		return false, nil
	}
}

func readDocumentRunList(name string, decoder *jsontext.Decoder, run *DocumentRun) (bool, error) {
	switch name {
	case "display":
		value, err := readDocumentBool(decoder)
		run.Display = value
		return true, err
	case "body":
		value, err := readDocumentBody(decoder)
		run.Body = value
		return true, err
	default:
		return false, nil
	}
}

func DecodeDocumentPatch(raw jsontext.Value) (DocumentPatch, error) {
	var out DocumentPatch
	err := decodeDocumentValue(raw, "document patch", func(decoder *jsontext.Decoder) error {
		if err := requireDocumentObject(decoder); err != nil {
			return err
		}
		seen := make(map[string]bool, len(documentPatchFields))
		err := ReadMembers(decoder, func(name string, decoder *jsontext.Decoder) error {
			if seen[name] {
				return fmt.Errorf("document: duplicate patch field %q", name)
			}
			seen[name] = true
			return readDocumentPatchMember(name, decoder, &out)
		})
		if err != nil {
			return err
		}
		if err := requireDocumentFields(seen, documentPatchFields); err != nil {
			return err
		}
		return validateDocumentPatch(out)
	})
	if err != nil {
		return DocumentPatch{}, err
	}
	return out, nil
}

func readDocumentPatchMember(name string, decoder *jsontext.Decoder, out *DocumentPatch) error {
	handled, err := readDocumentPatchText(name, decoder, out)
	if handled || err != nil {
		return err
	}
	handled, err = readDocumentPatchScalar(name, decoder, out)
	if handled || err != nil {
		return err
	}
	handled, err = readDocumentPatchBlocks(name, decoder, out)
	if handled || err != nil {
		return err
	}
	return fmt.Errorf("document: unknown patch field %q", name)
}

func readDocumentPatchText(name string, decoder *jsontext.Decoder, out *DocumentPatch) (bool, error) {
	switch name {
	case "threadId":
		value, err := readDocumentString(decoder)
		out.ThreadID = value
		return true, err
	case "itemId":
		value, err := readDocumentString(decoder)
		out.ItemID = value
		return true, err
	case "generation":
		value, err := readDocumentString(decoder)
		out.Generation = value
		return true, err
	case "base":
		value, err := readDocumentDecimal(decoder)
		out.Base = value
		return true, err
	case "revision":
		value, err := readDocumentDecimal(decoder)
		out.Revision = value
		return true, err
	case "through":
		value, err := readDocumentThrough(decoder)
		out.Through = value
		return true, err
	default:
		return false, nil
	}
}

func readDocumentPatchScalar(name string, decoder *jsontext.Decoder, out *DocumentPatch) (bool, error) {
	switch name {
	case "schemaVersion":
		value, err := readDocumentInt(decoder)
		out.SchemaVersion = value
		return true, err
	case "dialectRevision":
		value, err := readDocumentInt(decoder)
		out.DialectRevision = value
		return true, err
	case "final":
		value, err := readDocumentBool(decoder)
		out.Final = value
		return true, err
	default:
		return false, nil
	}
}

func readDocumentPatchBlocks(name string, decoder *jsontext.Decoder, out *DocumentPatch) (bool, error) {
	switch name {
	case "sealed":
		value, err := readDocumentBlocks(decoder)
		out.Sealed = value
		return true, err
	case "tail":
		value, err := readDocumentBlocks(decoder)
		out.Tail = value
		return true, err
	default:
		return false, nil
	}
}

func DecodeDocumentSnapshot(raw jsontext.Value) (DocumentSnapshot, error) {
	var out DocumentSnapshot
	err := decodeDocumentValue(raw, "document snapshot", func(decoder *jsontext.Decoder) error {
		if err := requireDocumentObject(decoder); err != nil {
			return err
		}
		seen := make(map[string]bool, len(documentSnapshotFields))
		err := ReadMembers(decoder, func(name string, decoder *jsontext.Decoder) error {
			if seen[name] {
				return fmt.Errorf("document: duplicate snapshot field %q", name)
			}
			seen[name] = true
			return readDocumentSnapshotMember(name, decoder, &out)
		})
		if err != nil {
			return err
		}
		if err := requireDocumentFields(seen, documentSnapshotFields); err != nil {
			return err
		}
		return validateDocumentSnapshot(out)
	})
	if err != nil {
		return DocumentSnapshot{}, err
	}
	return out, nil
}

func readDocumentSnapshotMember(name string, decoder *jsontext.Decoder, out *DocumentSnapshot) error {
	handled, err := readDocumentSnapshotText(name, decoder, out)
	if handled || err != nil {
		return err
	}
	handled, err = readDocumentSnapshotScalar(name, decoder, out)
	if handled || err != nil {
		return err
	}
	handled, err = readDocumentSnapshotBlocks(name, decoder, out)
	if handled || err != nil {
		return err
	}
	return fmt.Errorf("document: unknown snapshot field %q", name)
}

func readDocumentSnapshotText(name string, decoder *jsontext.Decoder, out *DocumentSnapshot) (bool, error) {
	switch name {
	case "threadId":
		value, err := readDocumentString(decoder)
		out.ThreadID = value
		return true, err
	case "itemId":
		value, err := readDocumentString(decoder)
		out.ItemID = value
		return true, err
	case "generation":
		value, err := readDocumentString(decoder)
		out.Generation = value
		return true, err
	case "revision":
		value, err := readDocumentDecimal(decoder)
		out.Revision = value
		return true, err
	case "through":
		value, err := readDocumentThrough(decoder)
		out.Through = value
		return true, err
	default:
		return false, nil
	}
}

func readDocumentSnapshotScalar(name string, decoder *jsontext.Decoder, out *DocumentSnapshot) (bool, error) {
	switch name {
	case "schemaVersion":
		value, err := readDocumentInt(decoder)
		out.SchemaVersion = value
		return true, err
	case "dialectRevision":
		value, err := readDocumentInt(decoder)
		out.DialectRevision = value
		return true, err
	case "final":
		value, err := readDocumentBool(decoder)
		out.Final = value
		return true, err
	default:
		return false, nil
	}
}

func readDocumentSnapshotBlocks(name string, decoder *jsontext.Decoder, out *DocumentSnapshot) (bool, error) {
	switch name {
	case "sealed":
		value, err := readDocumentBlocks(decoder)
		out.Sealed = value
		return true, err
	case "tail":
		value, err := readDocumentBlocks(decoder)
		out.Tail = value
		return true, err
	default:
		return false, nil
	}
}

func decodeDocumentSnapshotParams(raw jsontext.Value) (DocumentSnapshotParams, error) {
	var out DocumentSnapshotParams
	err := decodeDocumentValue(raw, "document snapshot params", func(decoder *jsontext.Decoder) error {
		if err := requireDocumentObject(decoder); err != nil {
			return err
		}
		seen := make(map[string]bool, 4)
		err := ReadMembers(decoder, func(name string, decoder *jsontext.Decoder) error {
			if seen[name] {
				return fmt.Errorf("document: duplicate snapshot params field %q", name)
			}
			seen[name] = true
			return readDocumentSnapshotParamsMember(name, decoder, &out)
		})
		if err != nil {
			return err
		}
		if err := requireDocumentFields(seen, []string{"threadId", "itemId"}); err != nil {
			return err
		}
		if seen["transaction"] != seen["index"] {
			return errors.New("document: transaction and index must be supplied together")
		}
		return validateDocumentSnapshotParams(out)
	})
	if err != nil {
		return DocumentSnapshotParams{}, err
	}
	return out, nil
}

func readDocumentSnapshotParamsMember(name string, decoder *jsontext.Decoder, out *DocumentSnapshotParams) error {
	handled, err := readDocumentSnapshotParamsText(name, decoder, out)
	if handled || err != nil {
		return err
	}
	if name == "index" {
		value, err := readDocumentInt(decoder)
		out.Index = value
		return err
	}
	return fmt.Errorf("document: unknown snapshot params field %q", name)
}

func readDocumentSnapshotParamsText(name string, decoder *jsontext.Decoder, out *DocumentSnapshotParams) (bool, error) {
	switch name {
	case "threadId":
		value, err := readDocumentString(decoder)
		out.ThreadID = value
		return true, err
	case "itemId":
		value, err := readDocumentString(decoder)
		out.ItemID = value
		return true, err
	case "transaction":
		value, err := readDocumentString(decoder)
		out.Transaction = value
		return true, err
	default:
		return false, nil
	}
}

func DecodeDocumentSnapshotOrFragment(raw jsontext.Value) (DocumentSnapshot, *DocumentFragment, error) {
	isFragment, err := documentSnapshotResultIsFragment(raw)
	if err != nil {
		return DocumentSnapshot{}, nil, err
	}
	if isFragment {
		var fragment DocumentFragment
		fragment, err = DecodeDocumentFragment(raw)
		if err != nil {
			return DocumentSnapshot{}, nil, err
		}
		return DocumentSnapshot{}, &fragment, nil
	}
	snapshot, err := DecodeDocumentSnapshot(raw)
	if err != nil {
		return DocumentSnapshot{}, nil, err
	}
	return snapshot, nil, nil
}

func documentSnapshotResultIsFragment(raw jsontext.Value) (bool, error) {
	isFragment := false
	err := decodeDocumentValue(raw, "document snapshot result", func(decoder *jsontext.Decoder) error {
		if err := requireDocumentObject(decoder); err != nil {
			return err
		}
		return ReadMembers(decoder, func(name string, decoder *jsontext.Decoder) error {
			if name == "payload" {
				isFragment = true
			}
			return decoder.SkipValue()
		})
	})
	return isFragment, err
}

func DecodeDocumentSourceParams(raw jsontext.Value) (DocumentSourceParams, error) {
	var out DocumentSourceParams
	err := decodeDocumentValue(raw, "document source params", func(decoder *jsontext.Decoder) error {
		if err := requireDocumentObject(decoder); err != nil {
			return err
		}
		seen := make(map[string]bool, len(documentSourceFields))
		err := ReadMembers(decoder, func(name string, decoder *jsontext.Decoder) error {
			if seen[name] {
				return fmt.Errorf("document: duplicate source params field %q", name)
			}
			seen[name] = true
			return readDocumentSourceParamsMember(name, decoder, &out)
		})
		if err != nil {
			return err
		}
		if err := requireDocumentFields(seen, documentSourceFields); err != nil {
			return err
		}
		return validateDocumentSourceParams(out)
	})
	if err != nil {
		return DocumentSourceParams{}, err
	}
	return out, nil
}

func readDocumentSourceParamsMember(name string, decoder *jsontext.Decoder, out *DocumentSourceParams) error {
	handled, err := readDocumentSourceIdentityText(name, decoder, &out.ThreadID, &out.ItemID, &out.Generation)
	if handled || err != nil {
		return err
	}
	handled, err = readDocumentSourceScalar(name, decoder, &out.DialectRevision, &out.Span)
	if handled || err != nil {
		return err
	}
	return fmt.Errorf("document: unknown source params field %q", name)
}

func readDocumentSourceIdentityText(name string, decoder *jsontext.Decoder, threadID, itemID, generation *string) (bool, error) {
	switch name {
	case "threadId":
		value, err := readDocumentString(decoder)
		*threadID = value
		return true, err
	case "itemId":
		value, err := readDocumentString(decoder)
		*itemID = value
		return true, err
	case "generation":
		value, err := readDocumentString(decoder)
		*generation = value
		return true, err
	default:
		return false, nil
	}
}

func readDocumentSourceScalar(name string, decoder *jsontext.Decoder, dialectRevision *int, span *DocumentSpan) (bool, error) {
	switch name {
	case "dialectRevision":
		value, err := readDocumentInt(decoder)
		*dialectRevision = value
		return true, err
	case "span":
		value, err := decodeDocumentSpan(decoder)
		*span = value
		return true, err
	default:
		return false, nil
	}
}

func DecodeDocumentSourceResult(raw jsontext.Value) (DocumentSourceResult, error) {
	var out DocumentSourceResult
	err := decodeDocumentValue(raw, "document source result", func(decoder *jsontext.Decoder) error {
		if err := requireDocumentObject(decoder); err != nil {
			return err
		}
		fields := append(slices.Clone(documentSourceFields), "source")
		seen := make(map[string]bool, len(fields))
		err := ReadMembers(decoder, func(name string, decoder *jsontext.Decoder) error {
			if seen[name] {
				return fmt.Errorf("document: duplicate source result field %q", name)
			}
			seen[name] = true
			return readDocumentSourceResultMember(name, decoder, &out)
		})
		if err != nil {
			return err
		}
		if err := requireDocumentFields(seen, fields); err != nil {
			return err
		}
		return validateDocumentSourceResult(out)
	})
	if err != nil {
		return DocumentSourceResult{}, err
	}
	return out, nil
}

func readDocumentSourceResultMember(name string, decoder *jsontext.Decoder, out *DocumentSourceResult) error {
	handled, err := readDocumentSourceIdentityText(name, decoder, &out.ThreadID, &out.ItemID, &out.Generation)
	if handled || err != nil {
		return err
	}
	if name == "source" {
		value, readErr := readDocumentBase64(decoder)
		out.Source = value
		return readErr
	}
	handled, err = readDocumentSourceScalar(name, decoder, &out.DialectRevision, &out.Span)
	if handled || err != nil {
		return err
	}
	return fmt.Errorf("document: unknown source result field %q", name)
}

func DecodeDocumentFragment(raw jsontext.Value) (DocumentFragment, error) {
	var out DocumentFragment
	err := decodeDocumentValue(raw, "document fragment", func(decoder *jsontext.Decoder) error {
		if err := requireDocumentObject(decoder); err != nil {
			return err
		}
		seen := make(map[string]bool, len(documentFragmentFields))
		err := ReadMembers(decoder, func(name string, decoder *jsontext.Decoder) error {
			if seen[name] {
				return fmt.Errorf("document: duplicate fragment field %q", name)
			}
			seen[name] = true
			return readDocumentFragmentMember(name, decoder, &out)
		})
		if err != nil {
			return err
		}
		if err := requireDocumentFields(seen, documentFragmentFields); err != nil {
			return err
		}
		return validateDocumentFragment(out)
	})
	if err != nil {
		return DocumentFragment{}, err
	}
	return out, nil
}

func readDocumentFragmentMember(name string, decoder *jsontext.Decoder, out *DocumentFragment) error {
	handled, err := readDocumentFragmentText(name, decoder, out)
	if handled || err != nil {
		return err
	}
	handled, err = readDocumentFragmentScalar(name, decoder, out)
	if handled || err != nil {
		return err
	}
	return fmt.Errorf("document: unknown fragment field %q", name)
}

func readDocumentFragmentText(name string, decoder *jsontext.Decoder, out *DocumentFragment) (bool, error) {
	switch name {
	case "threadId":
		value, err := readDocumentString(decoder)
		out.ThreadID = value
		return true, err
	case "itemId":
		value, err := readDocumentString(decoder)
		out.ItemID = value
		return true, err
	case "generation":
		value, err := readDocumentString(decoder)
		out.Generation = value
		return true, err
	case "transaction":
		value, err := readDocumentString(decoder)
		out.Transaction = value
		return true, err
	case "method":
		value, err := readDocumentString(decoder)
		out.Method = value
		return true, err
	case "payload":
		value, err := readDocumentBase64(decoder)
		out.Payload = value
		return true, err
	default:
		return false, nil
	}
}

func readDocumentFragmentScalar(name string, decoder *jsontext.Decoder, out *DocumentFragment) (bool, error) {
	switch name {
	case "schemaVersion":
		value, err := readDocumentInt(decoder)
		out.SchemaVersion = value
		return true, err
	case "dialectRevision":
		value, err := readDocumentInt(decoder)
		out.DialectRevision = value
		return true, err
	case "index":
		value, err := readDocumentInt(decoder)
		out.Index = value
		return true, err
	case "count":
		value, err := readDocumentInt(decoder)
		out.Count = value
		return true, err
	case "total":
		value, err := readDocumentInt(decoder)
		out.Total = value
		return true, err
	default:
		return false, nil
	}
}
