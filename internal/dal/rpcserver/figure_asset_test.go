package rpcserver

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/figure"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

const (
	figureTestGeneration = 7
	figureTestDialect    = 3
)

var (
	figureExeOnce  sync.Once
	figureExeBytes []byte
	figureExeErr   error
)

const figureFakeWorkerMain = `package main

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"os"
	"time"
)

type frameHead struct {
	Type string
}

func readType(r io.Reader) (string, error) {
	var lenBuf [4]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return "", err
	}
	size := int(binary.BigEndian.Uint32(lenBuf[:]))
	if size < 4 || size > 64<<20 {
		return "", io.ErrUnexpectedEOF
	}
	payload := make([]byte, size)
	if _, err := io.ReadFull(r, payload); err != nil {
		return "", err
	}
	headLen := int(binary.BigEndian.Uint32(payload[:4]))
	if headLen < 0 || 4+headLen > len(payload) {
		return "", io.ErrUnexpectedEOF
	}
	var head frameHead
	if err := json.Unmarshal(payload[4:4+headLen], &head); err != nil {
		return "", err
	}
	return head.Type, nil
}

func writeReady(w io.Writer) error {
	head := []byte("{\"type\":\"ready\"}")
	payload := make([]byte, 4+len(head))
	binary.BigEndian.PutUint32(payload[:4], uint32(len(head)))
	copy(payload[4:], head)
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(payload)))
	if _, err := w.Write(lenBuf[:]); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

func main() {
	for {
		typ, err := readType(os.Stdin)
		if err != nil {
			return
		}
		switch typ {
		case "init":
			if writeErr := writeReady(os.Stdout); writeErr != nil {
				return
			}
		case "job":
			time.Sleep(time.Hour)
		default:
			return
		}
	}
}
`

func figureFontBytes(name string) ([]byte, error) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return nil, errors.New("locate test file")
	}
	path := filepath.Join(filepath.Dir(file), "..", "..", "dalgona", "gui", "platform", "fontfaces", name)
	return os.ReadFile(path)
}

func figureWorkerExeBytes() ([]byte, error) {
	figureExeOnce.Do(func() {
		figureExeBytes, figureExeErr = buildFigureWorkerExe()
	})
	return figureExeBytes, figureExeErr
}

func buildFigureWorkerExe() ([]byte, error) {
	dir, err := os.MkdirTemp(".", "figureworker-test-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	main := "package main\n\nimport (\n\t\"os\"\n\n\t\"github.com/gosuda/dalgona/internal/dal/figure\"\n)\n\nfunc main() {\n\tos.Exit(figure.WorkerMain(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))\n}\n"
	if writeErr := os.WriteFile(filepath.Join(dir, "main.go"), []byte(main), 0o600); writeErr != nil {
		return nil, writeErr
	}
	outDir, err := os.MkdirTemp("", "figure-worker-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(outDir)
	exe := filepath.Join(outDir, "figure-worker")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "build", "-o", exe, "./"+filepath.Base(dir))
	if out, buildErr := cmd.CombinedOutput(); buildErr != nil {
		return nil, errors.New(string(out) + ": " + buildErr.Error())
	}
	return os.ReadFile(exe)
}

func figureExePath(t *testing.T) string {
	t.Helper()
	data, err := figureWorkerExeBytes()
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(t.TempDir(), "figure-worker")
	if writeErr := os.WriteFile(exe, data, 0o755); writeErr != nil {
		t.Fatal(writeErr)
	}
	return exe
}

func newFigureService(t *testing.T, cfg figure.Config) *figure.Service {
	t.Helper()
	svc, err := figure.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	return svc
}

func figureTestService(t *testing.T) *figure.Service {
	t.Helper()
	mathFont, err := figureFontBytes("STIXTwoMath-Regular.otf")
	if err != nil {
		t.Fatal(err)
	}
	textFace, err := figureFontBytes("HankenGrotesk-400.ttf")
	if err != nil {
		t.Fatal(err)
	}
	return newFigureService(t, figure.Config{
		Executable:      figureExePath(t),
		Generation:      figureTestGeneration,
		DialectRevision: figureTestDialect,
		MathFont:        mathFont,
		TextFaces:       [][]byte{textFace},
	})
}

func figureFakeWorkerExe(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	if err := os.WriteFile(src, []byte(figureFakeWorkerMain), 0o600); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "figure-fake-worker")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "build", "-o", exe, src)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fake figure worker: %v: %s", err, out)
	}
	return exe
}

func figureFakeService(t *testing.T, mutate func(*figure.Config)) *figure.Service {
	t.Helper()
	cfg := figure.Config{
		Executable:      figureFakeWorkerExe(t),
		Generation:      figureTestGeneration,
		DialectRevision: figureTestDialect,
		Workers:         1,
		WaitingCap:      1,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	return newFigureService(t, cfg)
}

func sealForFigureRead(svc *figure.Service, req figure.SealRequest) figure.Ref {
	req.Generation = figureTestGeneration
	req.DialectRevision = figureTestDialect
	req.Item = "item-1"
	return svc.Seal(req)
}

func figureParamsFromRef(ref figure.Ref) rpc.FigureReadParams {
	return rpc.FigureReadParams{
		Generation: ref.Generation, DialectRevision: ref.DialectRevision,
		Item: ref.Item, Block: ref.Block, Kind: string(ref.Kind),
		Inputs: rpc.FigureRenderingInputs{
			Dark: ref.Inputs.Dark, Palette: ref.Inputs.Palette, Scale: ref.Inputs.Scale,
			MaxCols: ref.Inputs.MaxCols, MaxRows: ref.Inputs.MaxRows, Display: ref.Inputs.Display,
		},
		InputsDigest: hex.EncodeToString(ref.InputsDigest[:]),
		SourceDigest: hex.EncodeToString(ref.SourceDigest[:]),
		Digest:       hex.EncodeToString(ref.Digest[:]),
	}
}

func figureParamsJSON(t *testing.T, p rpc.FigureReadParams) jsontext.Value {
	t.Helper()
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	return jsontext.Value(raw)
}

func figureServer(svc *figure.Service) *server {
	return &server{opts: ServeOptions{Figures: svc}}
}

func decodeFigureResult(t *testing.T, out jsontext.Value) rpc.FigureReadResult {
	t.Helper()
	validateFigureResultSchema(t, out)
	var res rpc.FigureReadResult
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatalf("decode figure result: %v", err)
	}
	return res
}

func figureReadCall(t *testing.T, svc *figure.Service, params jsontext.Value) rpc.FigureReadResult {
	t.Helper()
	out, err := figureServer(svc).figureRead(context.Background(), params)
	if err != nil {
		t.Fatalf("figureRead: %v", err)
	}
	return decodeFigureResult(t, out)
}

func validateFigureResultSchema(t *testing.T, out jsontext.Value) {
	t.Helper()
	sch, err := jsonschema.NewCompiler().Compile(filepath.Join("..", "rpc", "testdata", "dalgona-schema", "dalgona.figure.read.result.json"))
	if err != nil {
		t.Fatal(err)
	}
	value, err := jsonschema.UnmarshalJSON(strings.NewReader(string(out)))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(value); err != nil {
		t.Fatalf("figure result schema rejected %s: %v", out, err)
	}
}

func requireFigurePNG(t *testing.T, res rpc.FigureReadResult) {
	t.Helper()
	cfg, err := png.DecodeConfig(bytes.NewReader(res.PNG))
	if err != nil {
		t.Fatalf("decode PNG: %v", err)
	}
	if cfg.Width != res.Width || cfg.Height != res.Height {
		t.Fatalf("PNG size %dx%d, result reports %dx%d", cfg.Width, cfg.Height, res.Width, res.Height)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		t.Fatalf("PNG size %dx%d, want positive", cfg.Width, cfg.Height)
	}
}

func TestFigureReadFetchesSealedMath(t *testing.T) {
	svc := figureTestService(t)
	mathSource := `\frac{1}{2}+x`
	mathRef := sealForFigureRead(svc, figure.SealRequest{Block: "block-math", Kind: figure.KindMath, Inputs: figure.RenderingInputs{Scale: 2, Display: true}, Source: []byte(mathSource)})
	mathRes := figureReadCall(t, svc, figureParamsJSON(t, figureParamsFromRef(mathRef)))
	requireFigurePNG(t, mathRes)
	if mathRes.Kind != "math" || mathRes.Reason != "" {
		t.Fatalf("math result kind=%q reason=%q detail=%q", mathRes.Kind, mathRes.Reason, mathRes.Detail)
	}
	if string(mathRes.Source) != mathSource || mathRes.AccessibleText != mathSource {
		t.Fatalf("math source=%q accessible=%q, want %q", mathRes.Source, mathRes.AccessibleText, mathSource)
	}
	if mathRes.Baseline <= 0 || mathRes.Baseline > mathRes.Height {
		t.Fatalf("math baseline %d outside height %d", mathRes.Baseline, mathRes.Height)
	}
}

func requireSealedDiagramRead(t *testing.T, kind figure.Kind, block, source string, want [2]int) {
	t.Helper()
	svc := figureTestService(t)
	ref := sealForFigureRead(svc, figure.SealRequest{Block: block, Kind: kind, Inputs: figure.RenderingInputs{MaxCols: 80, MaxRows: 24}, Source: []byte(source)})
	res := figureReadCall(t, svc, figureParamsJSON(t, figureParamsFromRef(ref)))
	requireFigurePNG(t, res)
	if res.Kind != string(kind) || res.Reason != "" {
		t.Fatalf("diagram result kind=%q reason=%q detail=%q, want kind %q", res.Kind, res.Reason, res.Detail, string(kind))
	}
	if res.Nodes != want[0] || res.Edges != want[1] {
		t.Fatalf("diagram counts nodes=%d edges=%d, want %d and %d", res.Nodes, res.Edges, want[0], want[1])
	}
	if string(res.Source) != source || res.AccessibleText != source {
		t.Fatalf("diagram source=%q accessible=%q, want %q", res.Source, res.AccessibleText, source)
	}
}

func TestFigureReadFetchesSealedDiagram(t *testing.T) {
	requireSealedDiagramRead(t, figure.KindMermaid, "block-diagram", "graph LR\n  A[Start] --> B[End]\n", [2]int{2, 1})
}

func TestFigureReadFetchesSealedD2(t *testing.T) {
	requireSealedDiagramRead(t, figure.KindD2, "block-d2", "x -> y: hello\ny -> z: world\n", [2]int{3, 2})
}

func TestFigureReadDispatchThroughHandle(t *testing.T) {
	svc := figureTestService(t)
	ref := sealForFigureRead(svc, figure.SealRequest{Block: "block-dispatch", Kind: figure.KindMath, Inputs: figure.RenderingInputs{Scale: 2}, Source: []byte("x+1")})
	out, err := figureServer(svc).handle(context.Background(), rpc.MethodFigureRead, figureParamsJSON(t, figureParamsFromRef(ref)))
	if err != nil {
		t.Fatalf("handle %s: %v", rpc.MethodFigureRead, err)
	}
	res := decodeFigureResult(t, out)
	requireFigurePNG(t, res)
	if res.Kind != "math" || string(res.Source) != "x+1" {
		t.Fatalf("dispatch result kind=%q source=%q, want math x+1", res.Kind, res.Source)
	}
}

func requireFigureRPCError(t *testing.T, err error, code int) {
	t.Helper()
	coded, ok := errors.AsType[*rpc.RPCError](err)
	if !ok {
		t.Fatalf("error %T %q, want RPCError code %d", err, err, code)
	}
	if coded.Code != code {
		t.Fatalf("error code %d (%q), want %d", coded.Code, coded.Message, code)
	}
}

func TestFigureReadRejectsStaleAndMalformedRefs(t *testing.T) {
	svc := figureTestService(t)
	ref := sealForFigureRead(svc, figure.SealRequest{Block: "block-stale", Kind: figure.KindMath, Inputs: figure.RenderingInputs{Scale: 2}, Source: []byte("x+1")})
	base := figureParamsFromRef(ref)
	staleCode := -32012
	cases := []struct {
		name   string
		mutate func(p *rpc.FigureReadParams)
		code   int
	}{
		{"generation", func(p *rpc.FigureReadParams) { p.Generation++ }, staleCode},
		{"dialect", func(p *rpc.FigureReadParams) { p.DialectRevision++ }, staleCode},
		{"item", func(p *rpc.FigureReadParams) { p.Item = "other-item" }, staleCode},
		{"block", func(p *rpc.FigureReadParams) { p.Block = "other-block" }, staleCode},
		{"kind", func(p *rpc.FigureReadParams) { p.Kind = "d2" }, staleCode},
		{"inputs", func(p *rpc.FigureReadParams) { p.Inputs.Scale = 3 }, staleCode},
		{"inputsDigest", func(p *rpc.FigureReadParams) { p.InputsDigest = strings.Repeat("d", 64) }, staleCode},
		{"sourceDigest", func(p *rpc.FigureReadParams) { p.SourceDigest = strings.Repeat("d", 64) }, staleCode},
		{"digest mismatch", func(p *rpc.FigureReadParams) { p.Digest = strings.Repeat("e", 64) }, staleCode},
		{"malformed digest", func(p *rpc.FigureReadParams) { p.Digest = strings.Repeat("z", 64) }, rpc.CodeInvalidParams},
		{"short digest", func(p *rpc.FigureReadParams) { p.SourceDigest = "abc" }, rpc.CodeInvalidParams},
		{"uppercase digest", func(p *rpc.FigureReadParams) { p.Digest = strings.ToUpper(p.Digest) }, rpc.CodeInvalidParams},
		{"empty item", func(p *rpc.FigureReadParams) { p.Item = "" }, rpc.CodeInvalidParams},
		{"empty block", func(p *rpc.FigureReadParams) { p.Block = "" }, rpc.CodeInvalidParams},
		{"negative scale", func(p *rpc.FigureReadParams) { p.Inputs.Scale = -1 }, rpc.CodeInvalidParams},
		{"negative maxCols", func(p *rpc.FigureReadParams) { p.Inputs.MaxCols = -1 }, rpc.CodeInvalidParams},
		{"negative maxRows", func(p *rpc.FigureReadParams) { p.Inputs.MaxRows = -1 }, rpc.CodeInvalidParams},
		{"unknown kind", func(p *rpc.FigureReadParams) { p.Kind = "bogus" }, rpc.CodeInvalidParams},
	}
	s := figureServer(svc)
	for _, c := range cases {
		p := base
		c.mutate(&p)
		_, err := s.figureRead(context.Background(), figureParamsJSON(t, p))
		if err == nil {
			t.Fatalf("%s: figureRead succeeded, want code %d", c.name, c.code)
		}
		requireFigureRPCError(t, err, c.code)
	}
}

func TestFigureReadRejectsUnknownAndDuplicateFields(t *testing.T) {
	svc := figureTestService(t)
	ref := sealForFigureRead(svc, figure.SealRequest{Block: "block-strict", Kind: figure.KindMath, Inputs: figure.RenderingInputs{Scale: 2}, Source: []byte("x+1")})
	raw := string(figureParamsJSON(t, figureParamsFromRef(ref)))
	s := figureServer(svc)
	unknown := strings.Replace(raw, "{", `{"bogus":1,`, 1)
	if _, err := s.figureRead(context.Background(), jsontext.Value(unknown)); err == nil {
		t.Fatalf("unknown field accepted: %s", unknown)
	} else {
		requireFigureRPCError(t, err, rpc.CodeInvalidParams)
	}
	duplicate := strings.Replace(raw, "{", `{"item":"dup",`, 1)
	if _, err := s.figureRead(context.Background(), jsontext.Value(duplicate)); err == nil {
		t.Fatalf("duplicate field accepted: %s", duplicate)
	} else {
		requireFigureRPCError(t, err, rpc.CodeInvalidParams)
	}
	unknownInput := strings.Replace(raw, `"dark":false`, `"bogus":1,"dark":false`, 1)
	if unknownInput == raw {
		unknownInput = strings.Replace(raw, `"scale":2`, `"bogus":1,"scale":2`, 1)
	}
	if _, err := s.figureRead(context.Background(), jsontext.Value(unknownInput)); err == nil {
		t.Fatalf("unknown inputs field accepted: %s", unknownInput)
	} else {
		requireFigureRPCError(t, err, rpc.CodeInvalidParams)
	}
	duplicateInput := strings.Replace(raw, `"dark":false`, `"dark":true,"dark":false`, 1)
	if duplicateInput == raw {
		duplicateInput = strings.Replace(raw, `"scale":2`, `"scale":2,"scale":2`, 1)
	}
	if _, err := s.figureRead(context.Background(), jsontext.Value(duplicateInput)); err == nil {
		t.Fatalf("duplicate inputs field accepted: %s", duplicateInput)
	} else {
		requireFigureRPCError(t, err, rpc.CodeInvalidParams)
	}
}

func figureRawMap(t *testing.T, raw []byte) map[string]jsontext.Value {
	t.Helper()
	fields := map[string]jsontext.Value{}
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	return fields
}

func marshalFigureRawMap(t *testing.T, fields map[string]jsontext.Value) jsontext.Value {
	t.Helper()
	raw, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return jsontext.Value(raw)
}

func omitFigureRawField(t *testing.T, raw []byte, field string) jsontext.Value {
	t.Helper()
	return mutateFigureRaw(t, raw, field, true)
}

func nullFigureRawField(t *testing.T, raw []byte, field string) jsontext.Value {
	t.Helper()
	return mutateFigureRaw(t, raw, field, false)
}

func mutateFigureRaw(t *testing.T, raw []byte, field string, omit bool) jsontext.Value {
	t.Helper()
	fields := figureRawMap(t, raw)
	if omit {
		delete(fields, field)
	} else {
		fields[field] = jsontext.Value("null")
	}
	return marshalFigureRawMap(t, fields)
}

func omitFigureInputField(t *testing.T, raw []byte, field string) jsontext.Value {
	t.Helper()
	return mutateFigureInput(t, raw, field, true)
}

func nullFigureInputField(t *testing.T, raw []byte, field string) jsontext.Value {
	t.Helper()
	return mutateFigureInput(t, raw, field, false)
}

func mutateFigureInput(t *testing.T, raw []byte, field string, omit bool) jsontext.Value {
	t.Helper()
	fields := figureRawMap(t, raw)
	inputs := figureRawMap(t, fields["inputs"])
	if omit {
		delete(inputs, field)
	} else {
		inputs[field] = jsontext.Value("null")
	}
	fields["inputs"] = marshalFigureRawMap(t, inputs)
	return marshalFigureRawMap(t, fields)
}

func requireFigureInvalidParams(t *testing.T, s *server, params jsontext.Value) {
	t.Helper()
	_, err := s.figureRead(context.Background(), params)
	if err == nil {
		t.Fatalf("figureRead(%s) succeeded, want invalid params", params)
	}
	requireFigureRPCError(t, err, rpc.CodeInvalidParams)
}

func TestFigureReadRejectsOmittedAndNullFields(t *testing.T) {
	svc := figureTestService(t)
	ref := sealForFigureRead(svc, figure.SealRequest{Block: "block-omission", Kind: figure.KindMath, Inputs: figure.RenderingInputs{Scale: 2, Display: true}, Source: []byte("x+1")})
	raw, err := json.Marshal(figureParamsFromRef(ref))
	if err != nil {
		t.Fatal(err)
	}
	s := figureServer(svc)
	topFields := []string{"generation", "dialectRevision", "item", "block", "kind", "inputs", "inputsDigest", "sourceDigest", "digest"}
	for _, field := range topFields {
		requireFigureInvalidParams(t, s, omitFigureRawField(t, raw, field))
		requireFigureInvalidParams(t, s, nullFigureRawField(t, raw, field))
	}
	inputFields := []string{"dark", "palette", "scale", "maxCols", "maxRows", "display"}
	for _, field := range inputFields {
		requireFigureInvalidParams(t, s, omitFigureInputField(t, raw, field))
		requireFigureInvalidParams(t, s, nullFigureInputField(t, raw, field))
	}
	requireFigureInvalidParams(t, s, jsontext.Value("null"))
	requireFigureInvalidParams(t, s, jsontext.Value("{}"))
	requireFigureInvalidParams(t, s, jsontext.Value(""))
}

func TestFigureReadRejectsMissingService(t *testing.T) {
	svc := figureTestService(t)
	ref := sealForFigureRead(svc, figure.SealRequest{Block: "block-noservice", Kind: figure.KindMath, Inputs: figure.RenderingInputs{Scale: 2}, Source: []byte("x+1")})
	s := &server{}
	_, err := s.figureRead(context.Background(), figureParamsJSON(t, figureParamsFromRef(ref)))
	if err == nil {
		t.Fatal("figureRead without service succeeded")
	}
	requireFigureRPCError(t, err, rpc.CodeNotAvailable)
	badRef := figureParamsFromRef(ref)
	badRef.Block = ""
	_, err = s.figureRead(context.Background(), figureParamsJSON(t, badRef))
	if err == nil {
		t.Fatal("figureRead without service and invalid ref succeeded")
	}
	requireFigureRPCError(t, err, rpc.CodeNotAvailable)
}

func TestFigureReadClosedServiceReturnsNotAvailable(t *testing.T) {
	svc := figureTestService(t)
	ref := sealForFigureRead(svc, figure.SealRequest{Block: "block-closed", Kind: figure.KindMath, Inputs: figure.RenderingInputs{Scale: 2}, Source: []byte("x+1")})
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	_, err := figureServer(svc).figureRead(context.Background(), figureParamsJSON(t, figureParamsFromRef(ref)))
	if err == nil {
		t.Fatal("figureRead on closed service succeeded")
	}
	requireFigureRPCError(t, err, rpc.CodeNotAvailable)
}

func TestFigureReadContextCancelledFetch(t *testing.T) {
	svc := figureFakeService(t, nil)
	ref := sealForFigureRead(svc, figure.SealRequest{Block: "block-cancelled", Kind: figure.KindMath, Inputs: figure.RenderingInputs{Scale: 2}, Source: []byte("x+1")})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out, err := figureServer(svc).figureRead(ctx, figureParamsJSON(t, figureParamsFromRef(ref)))
	if err != nil {
		t.Fatalf("figureRead with cancelled context: %v", err)
	}
	res := decodeFigureResult(t, out)
	if res.Reason != "crash" || len(res.PNG) != 0 || string(res.Source) != "x+1" {
		t.Fatalf("cancelled result reason=%q png=%d source=%q, want crash fallback", res.Reason, len(res.PNG), res.Source)
	}
}

func TestFigureReadTimeoutFallbackPassthrough(t *testing.T) {
	svc := figureFakeService(t, func(cfg *figure.Config) { cfg.MathTimeout = 100 * time.Millisecond })
	ref := sealForFigureRead(svc, figure.SealRequest{Block: "block-timeout", Kind: figure.KindMath, Inputs: figure.RenderingInputs{Scale: 2}, Source: []byte("x+1")})
	res := figureReadCall(t, svc, figureParamsJSON(t, figureParamsFromRef(ref)))
	if res.Reason != "timeout" || len(res.PNG) != 0 {
		t.Fatalf("timeout result reason=%q png=%d detail=%q, want timeout fallback", res.Reason, len(res.PNG), res.Detail)
	}
	if string(res.Source) != "x+1" || res.AccessibleText != "x+1" {
		t.Fatalf("timeout fallback source=%q accessible=%q, want x+1", res.Source, res.AccessibleText)
	}
}

func waitFigureCounts(t *testing.T, svc *figure.Service, wantWaiting, wantRunning int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		waiting, running, _ := svc.Counts()
		if waiting == wantWaiting && running == wantRunning {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	waiting, running, _ := svc.Counts()
	t.Fatalf("counts waiting=%d running=%d, want %d and %d", waiting, running, wantWaiting, wantRunning)
}

func launchHangingFigureFetches(t *testing.T, svc *figure.Service, results chan<- figure.Result) {
	t.Helper()
	for i := range 2 {
		ref := sealForFigureRead(svc, figure.SealRequest{Block: "block-hang-" + strconv.Itoa(i), Kind: figure.KindMath, Inputs: figure.RenderingInputs{Scale: 2}, Source: []byte("x+1")})
		go func(ref figure.Ref) {
			result, err := svc.Fetch(context.Background(), ref)
			if err != nil {
				result = figure.Result{Reason: figure.ReasonCrash, Detail: err.Error()}
			}
			results <- result
		}(ref)
	}
}

func TestFigureReadSaturationFallbackPassthrough(t *testing.T) {
	svc := figureFakeService(t, nil)
	results := make(chan figure.Result, 2)
	launchHangingFigureFetches(t, svc, results)
	waitFigureCounts(t, svc, 1, 1)
	ref := sealForFigureRead(svc, figure.SealRequest{Block: "block-saturated", Kind: figure.KindMath, Inputs: figure.RenderingInputs{Scale: 2}, Source: []byte("x+1")})
	res := figureReadCall(t, svc, figureParamsJSON(t, figureParamsFromRef(ref)))
	if res.Reason != "saturation" || len(res.PNG) != 0 {
		t.Fatalf("saturated result reason=%q png=%d detail=%q, want saturation fallback", res.Reason, len(res.PNG), res.Detail)
	}
	if string(res.Source) != "x+1" || res.AccessibleText != "x+1" {
		t.Fatalf("saturated fallback source=%q accessible=%q, want x+1", res.Source, res.AccessibleText)
	}
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		select {
		case <-results:
		case <-time.After(10 * time.Second):
			t.Fatal("hanging fetch did not return after close")
		}
	}
}

func TestFigureReadOversizeResultFallsBackToLimits(t *testing.T) {
	res := rpc.FigureReadResult{
		Kind: "math", PNG: make([]byte, rpc.FrameLimit), Width: 10, Height: 10, Baseline: 5,
		AccessibleText: "x+1", Source: []byte("x+1"),
	}
	out, err := marshalFigureReadResult(res)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) >= rpc.FrameLimit {
		t.Fatalf("fallback size %d, want below frame limit %d", len(out), rpc.FrameLimit)
	}
	got := decodeFigureResult(t, out)
	if got.Reason != "limits" || len(got.PNG) != 0 {
		t.Fatalf("oversize fallback reason=%q png=%d bytes, want limits with no PNG", got.Reason, len(got.PNG))
	}
	if string(got.Source) != "x+1" || got.AccessibleText != "x+1" || got.Kind != "math" {
		t.Fatalf("oversize fallback kind=%q source=%q accessible=%q, want preserved", got.Kind, got.Source, got.AccessibleText)
	}
}

func TestFigureReadOversizeFallbackOmitsUnframeableSource(t *testing.T) {
	res := rpc.FigureReadResult{
		Kind: "math", Source: make([]byte, rpc.FrameLimit), AccessibleText: "x+1",
	}
	out, err := marshalFigureReadResult(res)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) >= rpc.FrameLimit {
		t.Fatalf("fallback size %d, want below frame limit %d", len(out), rpc.FrameLimit)
	}
	got := decodeFigureResult(t, out)
	if got.Reason != "limits" || len(got.PNG) != 0 {
		t.Fatalf("oversize fallback reason=%q png=%d bytes, want limits with no PNG", got.Reason, len(got.PNG))
	}
	if len(got.Source) != 0 || got.AccessibleText != "" {
		t.Fatalf("oversize fallback source=%d bytes accessible=%q, want both empty", len(got.Source), got.AccessibleText)
	}
	if !strings.Contains(got.Detail, "source omitted") {
		t.Fatalf("oversize fallback detail %q, want it to contain %q", got.Detail, "source omitted")
	}
}
