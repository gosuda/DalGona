package rpcserver

import (
	"context"
	"encoding/hex"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"strconv"

	"github.com/gosuda/dalgona/internal/dal/rpc"

	"github.com/gosuda/dalgona/internal/dal/figure"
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
	ref, err := figureRefFromParams(p)
	if err != nil {
		return nil, err
	}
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

var figureReadRequiredFields = []string{
	"generation", "dialectRevision", "item", "block", "kind",
	"inputs", "inputsDigest", "sourceDigest", "digest",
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
	switch name {
	case "generation":
		var err error
		p.Generation, err = readFigureUint64(d)
		return err
	case "dialectRevision":
		var err error
		p.DialectRevision, err = readFigureUint64(d)
		return err
	case "item":
		var err error
		p.Item, err = readFigureString(d)
		return err
	case "block":
		var err error
		p.Block, err = readFigureString(d)
		return err
	case "kind":
		var err error
		p.Kind, err = readFigureString(d)
		return err
	default:
		return readFigureReadMemberRest(name, d, p)
	}
}

func readFigureReadMemberRest(name string, d *jsontext.Decoder, p *rpc.FigureReadParams) error {
	var err error
	switch name {
	case "inputs":
		err = readFigureInputs(d, &p.Inputs)
	case "inputsDigest":
		p.InputsDigest, err = readFigureString(d)
	case "sourceDigest":
		p.SourceDigest, err = readFigureString(d)
	case "digest":
		p.Digest, err = readFigureString(d)
	default:
		err = fmt.Errorf("unknown field %q", name)
	}
	return err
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

func readFigureUint64(d *jsontext.Decoder) (uint64, error) {
	t, ok, err := rpc.ReadToken(d, jsontext.KindNumber)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, errors.New("expected an unsigned integer")
	}
	n, parseErr := strconv.ParseUint(t.String(), 10, 64)
	if parseErr != nil {
		return 0, errors.New("expected an unsigned integer")
	}
	return n, nil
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

func figureRefFromParams(p rpc.FigureReadParams) (figure.Ref, error) {
	if p.Item == "" {
		return figure.Ref{}, invalidParams("item is required")
	}
	if p.Block == "" {
		return figure.Ref{}, invalidParams("block is required")
	}
	if err := validateFigureInputs(p.Inputs); err != nil {
		return figure.Ref{}, err
	}
	kind, err := figureKind(p.Kind)
	if err != nil {
		return figure.Ref{}, err
	}
	inputsDigest, err := figureDigest(p.InputsDigest, "inputsDigest")
	if err != nil {
		return figure.Ref{}, err
	}
	sourceDigest, err := figureDigest(p.SourceDigest, "sourceDigest")
	if err != nil {
		return figure.Ref{}, err
	}
	digest, err := figureDigest(p.Digest, "digest")
	if err != nil {
		return figure.Ref{}, err
	}
	inputs := figure.RenderingInputs{
		Dark: p.Inputs.Dark, Palette: p.Inputs.Palette, Scale: p.Inputs.Scale,
		MaxCols: p.Inputs.MaxCols, MaxRows: p.Inputs.MaxRows, Display: p.Inputs.Display,
	}
	if figure.DigestInputs(inputs) != inputsDigest {
		return figure.Ref{}, rpc.NativeKind(rpc.ErrorStaleRevision)
	}
	return figure.Ref{
		Generation: p.Generation, DialectRevision: p.DialectRevision,
		Item: p.Item, Block: p.Block, Kind: kind, Inputs: inputs,
		InputsDigest: inputsDigest, SourceDigest: sourceDigest, Digest: digest,
	}, nil
}

func figureKind(raw string) (figure.Kind, error) {
	switch figure.Kind(raw) {
	case figure.KindMath, figure.KindMermaid, figure.KindD2:
		return figure.Kind(raw), nil
	default:
		return "", invalidParams("unsupported figure kind " + raw)
	}
}

func figureDigest(raw, field string) ([32]byte, error) {
	var out [32]byte
	if len(raw) != 64 || !isLowerHex(raw) {
		return out, invalidParams(field + " must be 64 lowercase hex characters")
	}
	decoded, err := hex.DecodeString(raw)
	if err != nil {
		return out, invalidParams(field + " must be 64 lowercase hex characters")
	}
	copy(out[:], decoded)
	return out, nil
}

func isLowerHex(s string) bool {
	for i := range len(s) {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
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
