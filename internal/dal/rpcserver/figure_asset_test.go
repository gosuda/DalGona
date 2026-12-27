package rpcserver

import (
	"bytes"
	"context"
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

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/document"
	"github.com/gosuda/dalgona/internal/dal/figure"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/marksani"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

const (
	figureTestThread = "thread-figure"
	figureTestItem   = "item-1"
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
	path := filepath.Join(filepath.Dir(file), "..", "..", "fontfaces", "fontfaces", name)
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
	exe := filepath.Join(outDir, figureWorkerExeName("figure-worker"))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "build", "-o", exe, "./"+filepath.Base(dir))
	if out, buildErr := cmd.CombinedOutput(); buildErr != nil {
		return nil, errors.New(string(out) + ": " + buildErr.Error())
	}
	return os.ReadFile(exe)
}

func figureWorkerExeName(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func figureExePath(t *testing.T) string {
	t.Helper()
	data, err := figureWorkerExeBytes()
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(t.TempDir(), figureWorkerExeName("figure-worker"))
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
		Executable: figureExePath(t),
		MathFont:   mathFont,
		TextFaces:  [][]byte{textFace},
	})
}

func figureFakeWorkerExe(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	if err := os.WriteFile(src, []byte(figureFakeWorkerMain), 0o600); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, figureWorkerExeName("figure-fake-worker"))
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
		Executable: figureFakeWorkerExe(t),
		Workers:    1,
		WaitingCap: 1,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	return newFigureService(t, cfg)
}

func figureBaseParams() rpc.FigureReadParams {
	return rpc.FigureReadParams{
		ThreadID: figureTestThread, ItemID: figureTestItem, Generation: figureTestItem,
		DialectRevision: marksani.DialectRevision, Block: figureTestItem + "#0", Kind: "math",
		Inputs: rpc.FigureRenderingInputs{Scale: 2},
	}
}

func figureParamsFor(snap document.Snapshot, blockID, kind string, inputs rpc.FigureRenderingInputs, runStart *int) rpc.FigureReadParams {
	return rpc.FigureReadParams{
		ThreadID: snap.Key.Thread, ItemID: snap.Key.Item, Generation: snap.Generation,
		DialectRevision: snap.DialectRevision, Block: blockID, RunStart: runStart,
		Kind: kind, Inputs: inputs,
	}
}

func figureJournalServer(t *testing.T, svc *figure.Service, source string) (*server, document.Snapshot) {
	t.Helper()
	r := newRig(t, config.ApprovalYolo)
	thread, err := r.host.Start(t.Context(), agent.ThreadSpec{})
	if err != nil {
		t.Fatal(err)
	}
	err = thread.Append(t.Context(),
		event.TurnStarted{TurnID: "turn-1"},
		event.AssistantMessage{ItemID: figureTestItem, TurnID: "turn-1", Text: source, StopReason: "stop"},
		event.TurnCompleted{TurnID: "turn-1", Status: "completed"},
	)
	if err != nil {
		t.Fatal(err)
	}
	s := &server{host: r.host, opts: ServeOptions{Figures: svc}}
	snap, err := s.figureDocumentSnapshot(context.Background(), thread.ID(), figureTestItem)
	if err != nil {
		t.Fatal(err)
	}
	return s, snap
}

func figureLiveServer(t *testing.T, svc *figure.Service, source string) (*server, document.Snapshot) {
	t.Helper()
	r := newRig(t, config.ApprovalYolo)
	docs := r.host.Documents()
	if docs == nil {
		t.Fatal("host documents is nil")
	}
	key := document.MessageKey{Thread: figureTestThread, Item: figureTestItem}
	if err := docs.Feed(key, []byte(source)); err != nil {
		t.Fatal(err)
	}
	if err := docs.Preview(key); err != nil {
		t.Fatal(err)
	}
	s := &server{host: r.host, opts: ServeOptions{Figures: svc}}
	snap, err := docs.Snapshot(key)
	if err != nil {
		t.Fatal(err)
	}
	return s, snap
}

func figureSealedBlock(t *testing.T, snap document.Snapshot, kind marksani.BlockKind, language string) marksani.Block {
	t.Helper()
	for _, block := range snap.Sealed {
		if block.Kind == kind && (language == "" || block.Language == language) {
			return block
		}
	}
	t.Fatalf("no sealed %s block with language %q in %+v", kind, language, snap.Sealed)
	return marksani.Block{}
}

func figureSealedLanguageBlock(t *testing.T, snap document.Snapshot, language string) marksani.Block {
	t.Helper()
	for _, block := range snap.Sealed {
		if block.Language == language {
			return block
		}
	}
	t.Fatalf("no sealed block with language %q in %+v", language, snap.Sealed)
	return marksani.Block{}
}

func figureBlockSourceText(block marksani.Block) string {
	var out strings.Builder
	for _, run := range block.Runs {
		out.WriteString(run.Text)
	}
	return out.String()
}

func figureInlineRun(t *testing.T, block marksani.Block) marksani.Run {
	t.Helper()
	if run, ok := findFigureFormulaRun(block); ok {
		return run
	}
	t.Fatalf("no inline formula run in block %+v", block)
	return marksani.Run{}
}

func findFigureFormulaRun(block marksani.Block) (marksani.Run, bool) {
	for _, run := range block.Runs {
		if run.Kind == marksani.InlineFormula {
			return run, true
		}
	}
	for _, child := range block.Children {
		if run, ok := findFigureFormulaRun(child); ok {
			return run, true
		}
	}
	return marksani.Run{}, false
}

func findFigureNestedBlock(block marksani.Block, kind marksani.BlockKind, language string) (marksani.Block, bool) {
	for _, child := range block.Children {
		if child.Kind == kind && (language == "" || child.Language == language) {
			return child, true
		}
		if nested, ok := findFigureNestedBlock(child, kind, language); ok {
			return nested, true
		}
	}
	return marksani.Block{}, false
}

func figureSealedParentOf(t *testing.T, snap document.Snapshot, kind marksani.BlockKind, language string) (marksani.Block, marksani.Block) {
	t.Helper()
	for _, parent := range snap.Sealed {
		child, ok := findFigureNestedBlock(parent, kind, language)
		if !ok {
			continue
		}
		if child.ID != "" {
			t.Fatalf("nested %s block inside %q has ID %q, want empty ID", kind, parent.ID, child.ID)
		}
		return parent, child
	}
	t.Fatalf("no sealed block with nested %s block language %q in %+v", kind, language, snap.Sealed)
	return marksani.Block{}, marksani.Block{}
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

func figureReadCall(t *testing.T, s *server, params jsontext.Value) rpc.FigureReadResult {
	t.Helper()
	out, err := s.figureRead(context.Background(), params)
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
	s, snap := figureJournalServer(t, svc, "$$\\frac{1}{2}+x$$\n")
	block := figureSealedBlock(t, snap, marksani.Formula, "")
	wantSource := figureBlockSourceText(block)
	params := figureParamsFor(snap, block.ID, "math", rpc.FigureRenderingInputs{Scale: 2, Display: true}, nil)
	mathRes := figureReadCall(t, s, figureParamsJSON(t, params))
	requireFigurePNG(t, mathRes)
	if mathRes.Kind != "math" || mathRes.Reason != "" {
		t.Fatalf("math result kind=%q reason=%q detail=%q", mathRes.Kind, mathRes.Reason, mathRes.Detail)
	}
	if string(mathRes.Source) != wantSource || mathRes.AccessibleText != wantSource {
		t.Fatalf("math source=%q accessible=%q, want %q", mathRes.Source, mathRes.AccessibleText, wantSource)
	}
	if mathRes.Baseline <= 0 || mathRes.Baseline > mathRes.Height {
		t.Fatalf("math baseline %d outside height %d", mathRes.Baseline, mathRes.Height)
	}
}

func TestFigureReadFetchesInlineMath(t *testing.T) {
	svc := figureTestService(t)
	s, snap := figureJournalServer(t, svc, "value $x+1$ end\n")
	block := figureSealedBlock(t, snap, marksani.Paragraph, "")
	run := figureInlineRun(t, block)
	params := figureParamsFor(snap, block.ID, "math", rpc.FigureRenderingInputs{Scale: 2}, &run.Span.Start)
	res := figureReadCall(t, s, figureParamsJSON(t, params))
	requireFigurePNG(t, res)
	if res.Kind != "math" || res.Reason != "" || string(res.Source) != "x+1" || res.AccessibleText != "x+1" {
		t.Fatalf("inline math kind=%q reason=%q source=%q accessible=%q, want math x+1", res.Kind, res.Reason, res.Source, res.AccessibleText)
	}
}

func TestFigureReadRejectsWrongRunStart(t *testing.T) {
	svc := figureTestService(t)
	s, snap := figureJournalServer(t, svc, "value $x+1$ end\n")
	block := figureSealedBlock(t, snap, marksani.Paragraph, "")
	run := figureInlineRun(t, block)
	wrong := run.Span.Start + 1
	params := figureParamsFor(snap, block.ID, "math", rpc.FigureRenderingInputs{Scale: 2}, &wrong)
	_, err := s.figureRead(context.Background(), figureParamsJSON(t, params))
	if err == nil {
		t.Fatalf("wrong runStart accepted")
	}
	requireFigureRPCError(t, err, -32012)
	absent := figureParamsFor(snap, block.ID, "math", rpc.FigureRenderingInputs{Scale: 2}, nil)
	_, err = s.figureRead(context.Background(), figureParamsJSON(t, absent))
	if err == nil {
		t.Fatalf("absent runStart for inline formula accepted")
	}
	requireFigureRPCError(t, err, -32012)
}

func TestFigureReadFetchesNestedSealedMath(t *testing.T) {
	svc := figureTestService(t)
	s, snap := figureJournalServer(t, svc, "> $$\n> x+1\n> $$\n")
	parent, child := figureSealedParentOf(t, snap, marksani.Formula, "")
	wantSource := figureBlockSourceText(child)
	params := figureParamsFor(snap, parent.ID, "math", rpc.FigureRenderingInputs{Scale: 2, Display: true}, &child.Span.Start)
	res := figureReadCall(t, s, figureParamsJSON(t, params))
	requireFigurePNG(t, res)
	if res.Kind != "math" || res.Reason != "" {
		t.Fatalf("nested math result kind=%q reason=%q detail=%q", res.Kind, res.Reason, res.Detail)
	}
	if string(res.Source) != wantSource || res.AccessibleText != wantSource {
		t.Fatalf("nested math source=%q accessible=%q, want %q", res.Source, res.AccessibleText, wantSource)
	}
}

func TestFigureReadFetchesNestedSealedDiagram(t *testing.T) {
	svc := figureTestService(t)
	s, snap := figureJournalServer(t, svc, "- ~~~d2\n  x -> y: hello\n  y -> z: world\n  ~~~\n")
	parent, child := figureSealedParentOf(t, snap, marksani.Diagram, "d2")
	wantSource := figureBlockSourceText(child)
	params := figureParamsFor(snap, parent.ID, "d2", rpc.FigureRenderingInputs{MaxCols: 80, MaxRows: 24}, &child.Span.Start)
	res := figureReadCall(t, s, figureParamsJSON(t, params))
	requireFigurePNG(t, res)
	if res.Kind != "d2" || res.Reason != "" {
		t.Fatalf("nested diagram result kind=%q reason=%q detail=%q, want kind %q", res.Kind, res.Reason, res.Detail, "d2")
	}
	if res.Nodes != 3 || res.Edges != 2 {
		t.Fatalf("nested diagram counts nodes=%d edges=%d, want %d and %d", res.Nodes, res.Edges, 3, 2)
	}
	if string(res.Source) != wantSource || res.AccessibleText != wantSource {
		t.Fatalf("nested diagram source=%q accessible=%q, want %q", res.Source, res.AccessibleText, wantSource)
	}
}

func TestFigureReadRejectsNestedSelectorBadParentStaleAndStartMismatch(t *testing.T) {
	svc := figureTestService(t)
	s, snap := figureJournalServer(t, svc, "> $$\n> x+1\n> $$\n")
	parent, child := figureSealedParentOf(t, snap, marksani.Formula, "")
	base := figureParamsFor(snap, parent.ID, "math", rpc.FigureRenderingInputs{Scale: 2, Display: true}, &child.Span.Start)
	cases := []struct {
		name   string
		mutate func(p *rpc.FigureReadParams)
	}{
		{"unknown parent", func(p *rpc.FigureReadParams) {
			p.Block = "item-1#999"
		}},
		{"descendant start mismatch", func(p *rpc.FigureReadParams) {
			start := child.Span.Start + 1
			p.RunStart = &start
		}},
		{"parent start is not a descendant", func(p *rpc.FigureReadParams) {
			start := parent.Span.Start
			p.RunStart = &start
		}},
		{"stale dialect", func(p *rpc.FigureReadParams) { p.DialectRevision++ }},
	}
	for _, c := range cases {
		p := base
		c.mutate(&p)
		_, err := s.figureRead(context.Background(), figureParamsJSON(t, p))
		if err == nil {
			t.Fatalf("%s: figureRead with block %q succeeded, want stale", c.name, p.Block)
		}
		requireFigureRPCError(t, err, -32012)
	}
}

func TestFigureReadFetchesInlineMathInsideSealedQuote(t *testing.T) {
	svc := figureTestService(t)
	s, snap := figureJournalServer(t, svc, "> value $x+1$ end\n")
	parent := figureSealedBlock(t, snap, marksani.Quote, "")
	run := figureInlineRun(t, parent)
	params := figureParamsFor(snap, parent.ID, "math", rpc.FigureRenderingInputs{Scale: 2}, &run.Span.Start)
	res := figureReadCall(t, s, figureParamsJSON(t, params))
	requireFigurePNG(t, res)
	if res.Kind != "math" || res.Reason != "" || string(res.Source) != "x+1" || res.AccessibleText != "x+1" {
		t.Fatalf("inline math in quote kind=%q reason=%q source=%q accessible=%q, want math x+1", res.Kind, res.Reason, res.Source, res.AccessibleText)
	}
}

func requireSealedDiagramRead(t *testing.T, kind figure.Kind, language, source string, want [2]int) {
	t.Helper()
	svc := figureTestService(t)
	s, snap := figureJournalServer(t, svc, source)
	block := figureSealedLanguageBlock(t, snap, language)
	wantSource := figureBlockSourceText(block)
	params := figureParamsFor(snap, block.ID, string(kind), rpc.FigureRenderingInputs{MaxCols: 80, MaxRows: 24}, nil)
	res := figureReadCall(t, s, figureParamsJSON(t, params))
	requireFigurePNG(t, res)
	if res.Kind != string(kind) || res.Reason != "" {
		t.Fatalf("diagram result kind=%q reason=%q detail=%q, want kind %q", res.Kind, res.Reason, res.Detail, string(kind))
	}
	if res.Nodes != want[0] || res.Edges != want[1] {
		t.Fatalf("diagram counts nodes=%d edges=%d, want %d and %d", res.Nodes, res.Edges, want[0], want[1])
	}
	if string(res.Source) != wantSource || res.AccessibleText != wantSource {
		t.Fatalf("diagram source=%q accessible=%q, want %q", res.Source, res.AccessibleText, wantSource)
	}
}

func TestFigureReadFetchesSealedDiagram(t *testing.T) {
	requireSealedDiagramRead(t, figure.KindMermaid, "mermaid", "```mermaid\ngraph LR\n  A[Start] --> B[End]\n```\n", [2]int{2, 1})
}

func TestFigureReadFetchesSealedD2(t *testing.T) {
	requireSealedDiagramRead(t, figure.KindD2, "d2", "```d2\nx -> y: hello\ny -> z: world\n```\n", [2]int{3, 2})
}

func TestFigureReadFetchesSealedNomnoml(t *testing.T) {
	requireSealedDiagramRead(t, figure.KindNomnoml, "nomnoml", "```nomnoml\n[A]->[B]\n```\n", [2]int{2, 1})
}

func TestFigureReadFetchesSealedSVG(t *testing.T) {
	svc := figureTestService(t)
	s, snap := figureJournalServer(t, svc, "```svg\n<svg xmlns=\"http://www.w3.org/2000/svg\" width=\"120\" height=\"40\"><rect x=\"4\" y=\"4\" width=\"112\" height=\"32\" fill=\"#e6f4fe\" stroke=\"#80838d\"/><text x=\"12\" y=\"26\" fill=\"#1c2024\">svg fence</text></svg>\n```\n")
	block := figureSealedBlock(t, snap, marksani.CodeBlock, "svg")
	wantSource := figureBlockSourceText(block)
	params := figureParamsFor(snap, block.ID, "svg", rpc.FigureRenderingInputs{MaxCols: 80, MaxRows: 24}, nil)
	res := figureReadCall(t, s, figureParamsJSON(t, params))
	requireFigurePNG(t, res)
	if res.Kind != "svg" || res.Reason != "" {
		t.Fatalf("svg result kind=%q reason=%q detail=%q, want kind \"svg\" with no reason", res.Kind, res.Reason, res.Detail)
	}
	if res.Nodes != 0 || res.Edges != 0 {
		t.Fatalf("svg result nodes=%d edges=%d, want 0 and 0", res.Nodes, res.Edges)
	}
	if string(res.Source) != wantSource || res.AccessibleText != wantSource {
		t.Fatalf("svg source=%q accessible=%q, want %q", res.Source, res.AccessibleText, wantSource)
	}
}

func TestFigureReadDispatchThroughHandle(t *testing.T) {
	svc := figureTestService(t)
	s, snap := figureJournalServer(t, svc, "$$x+1$$\n")
	block := figureSealedBlock(t, snap, marksani.Formula, "")
	params := figureParamsFor(snap, block.ID, "math", rpc.FigureRenderingInputs{Scale: 2}, nil)
	out, err := s.handle(context.Background(), rpc.MethodFigureRead, figureParamsJSON(t, params))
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
	s, snap := figureJournalServer(t, svc, "$$x+1$$\n")
	block := figureSealedBlock(t, snap, marksani.Formula, "")
	base := figureParamsFor(snap, block.ID, "math", rpc.FigureRenderingInputs{Scale: 2}, nil)
	staleCode := -32012
	cases := []struct {
		name   string
		mutate func(p *rpc.FigureReadParams)
		code   int
	}{
		{"generation", func(p *rpc.FigureReadParams) { p.Generation = "other-item" }, staleCode},
		{"dialect", func(p *rpc.FigureReadParams) { p.DialectRevision++ }, staleCode},
		{"item", func(p *rpc.FigureReadParams) { p.ItemID = "other-item" }, staleCode},
		{"block", func(p *rpc.FigureReadParams) { p.Block = "other-block" }, staleCode},
		{"kind", func(p *rpc.FigureReadParams) { p.Kind = "d2" }, staleCode},
		{"runStart on block", func(p *rpc.FigureReadParams) { start := 0; p.RunStart = &start }, staleCode},
		{"empty thread", func(p *rpc.FigureReadParams) { p.ThreadID = "" }, rpc.CodeInvalidParams},
		{"empty item", func(p *rpc.FigureReadParams) { p.ItemID = "" }, rpc.CodeInvalidParams},
		{"empty generation", func(p *rpc.FigureReadParams) { p.Generation = "" }, rpc.CodeInvalidParams},
		{"empty block", func(p *rpc.FigureReadParams) { p.Block = "" }, rpc.CodeInvalidParams},
		{"negative runStart", func(p *rpc.FigureReadParams) { start := -1; p.RunStart = &start }, rpc.CodeInvalidParams},
		{"negative scale", func(p *rpc.FigureReadParams) { p.Inputs.Scale = -1 }, rpc.CodeInvalidParams},
		{"negative maxCols", func(p *rpc.FigureReadParams) { p.Inputs.MaxCols = -1 }, rpc.CodeInvalidParams},
		{"negative maxRows", func(p *rpc.FigureReadParams) { p.Inputs.MaxRows = -1 }, rpc.CodeInvalidParams},
		{"unknown kind", func(p *rpc.FigureReadParams) { p.Kind = "bogus" }, rpc.CodeInvalidParams},
	}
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

func TestFigureReadRejectsTailBlock(t *testing.T) {
	svc := figureTestService(t)
	s, snap := figureLiveServer(t, svc, "value $x+1$ tail")
	var tail marksani.Block
	found := false
	for _, block := range snap.Tail {
		if _, ok := findFigureFormulaRun(block); ok {
			tail = block
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("no tail block with inline formula in %+v", snap.Tail)
	}
	run := figureInlineRun(t, tail)
	params := figureParamsFor(snap, tail.ID, "math", rpc.FigureRenderingInputs{Scale: 2}, &run.Span.Start)
	_, err := s.figureRead(context.Background(), figureParamsJSON(t, params))
	if err == nil {
		t.Fatalf("tail block read accepted")
	}
	requireFigureRPCError(t, err, -32012)
}

func TestFigureReadRejectsUnknownAndDuplicateFields(t *testing.T) {
	svc := figureTestService(t)
	raw := string(figureParamsJSON(t, figureBaseParams()))
	s := figureServer(svc)
	unknown := strings.Replace(raw, "{", `{"bogus":1,`, 1)
	if _, err := s.figureRead(context.Background(), jsontext.Value(unknown)); err == nil {
		t.Fatalf("unknown field accepted: %s", unknown)
	} else {
		requireFigureRPCError(t, err, rpc.CodeInvalidParams)
	}
	duplicate := strings.Replace(raw, "{", `{"threadId":"dup",`, 1)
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
	raw, err := json.Marshal(figureBaseParams())
	if err != nil {
		t.Fatal(err)
	}
	s := figureServer(svc)
	topFields := []string{"threadId", "itemId", "generation", "dialectRevision", "block", "kind", "inputs"}
	for _, field := range topFields {
		requireFigureInvalidParams(t, s, omitFigureRawField(t, raw, field))
		requireFigureInvalidParams(t, s, nullFigureRawField(t, raw, field))
	}
	inputFields := []string{"dark", "palette", "scale", "maxCols", "maxRows", "display"}
	for _, field := range inputFields {
		requireFigureInvalidParams(t, s, omitFigureInputField(t, raw, field))
		requireFigureInvalidParams(t, s, nullFigureInputField(t, raw, field))
	}
	requireFigureInvalidParams(t, s, nullFigureRawField(t, raw, "runStart"))
	requireFigureInvalidParams(t, s, jsontext.Value("null"))
	requireFigureInvalidParams(t, s, jsontext.Value("{}"))
	requireFigureInvalidParams(t, s, jsontext.Value(""))
}

func TestFigureReadRejectsMissingService(t *testing.T) {
	s := &server{}
	_, err := s.figureRead(context.Background(), figureParamsJSON(t, figureBaseParams()))
	if err == nil {
		t.Fatal("figureRead without service succeeded")
	}
	requireFigureRPCError(t, err, rpc.CodeNotAvailable)
	bad := figureBaseParams()
	bad.Block = ""
	_, err = s.figureRead(context.Background(), figureParamsJSON(t, bad))
	if err == nil {
		t.Fatal("figureRead without service and invalid ref succeeded")
	}
	requireFigureRPCError(t, err, rpc.CodeNotAvailable)
}

func TestFigureReadClosedServiceReturnsNotAvailable(t *testing.T) {
	svc := figureTestService(t)
	s, snap := figureJournalServer(t, svc, "$$x+1$$\n")
	block := figureSealedBlock(t, snap, marksani.Formula, "")
	params := figureParamsFor(snap, block.ID, "math", rpc.FigureRenderingInputs{Scale: 2}, nil)
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	_, err := s.figureRead(context.Background(), figureParamsJSON(t, params))
	if err == nil {
		t.Fatal("figureRead on closed service succeeded")
	}
	requireFigureRPCError(t, err, rpc.CodeNotAvailable)
}

func TestFigureReadContextCancelledFetch(t *testing.T) {
	svc := figureFakeService(t, nil)
	s, snap := figureLiveServer(t, svc, "value $x+1$ end\n\nopen tail")
	block := figureSealedBlock(t, snap, marksani.Paragraph, "")
	run := figureInlineRun(t, block)
	params := figureParamsFor(snap, block.ID, "math", rpc.FigureRenderingInputs{Scale: 2}, &run.Span.Start)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out, err := s.figureRead(ctx, figureParamsJSON(t, params))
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
	s, snap := figureJournalServer(t, svc, "$$x+1$$\n")
	block := figureSealedBlock(t, snap, marksani.Formula, "")
	params := figureParamsFor(snap, block.ID, "math", rpc.FigureRenderingInputs{Scale: 2}, nil)
	res := figureReadCall(t, s, figureParamsJSON(t, params))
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
		ref := svc.Seal(figure.SealRequest{Generation: figureTestItem, DialectRevision: marksani.DialectRevision, Item: figureTestItem, Block: "block-hang-" + strconv.Itoa(i), Kind: figure.KindMath, Inputs: figure.RenderingInputs{Scale: 2}, Source: []byte("x+1")})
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
	s, snap := figureJournalServer(t, svc, "$$x+1$$\n")
	block := figureSealedBlock(t, snap, marksani.Formula, "")
	params := figureParamsFor(snap, block.ID, "math", rpc.FigureRenderingInputs{Scale: 2}, nil)
	res := figureReadCall(t, s, figureParamsJSON(t, params))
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
