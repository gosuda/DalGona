package figure

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/png"
	"io"
	"math"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/fontfaces"
	"github.com/gosuda/marksani"
)

const (
	testHangSource  = "__figure_hang__"
	testCrashSource = "__figure_crash__"
)

func testRenderJob(state *workerState, job jobRequest) jobResult {
	source := string(job.source)
	switch {
	case strings.HasPrefix(source, testHangSource):
		time.Sleep(time.Hour)
		return jobResult{status: statusCrash, message: "hang ended"}
	case strings.HasPrefix(source, testCrashSource):
		os.Exit(3)
	default:
		return renderProductionJob(state, job)
	}
	return jobResult{status: statusCrash, message: "unreachable"}
}

func testFontBytes(t *testing.T, name string) []byte {
	t.Helper()
	data, err := fontfaces.Face(name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func startTestService(t *testing.T, cfg Config) *Service {
	t.Helper()
	var lastErr error
	for attempt := range 3 {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * 250 * time.Millisecond)
		}
		svc, err := New(cfg)
		if err == nil {
			t.Cleanup(func() { _ = svc.Close() })
			return svc
		}
		lastErr = err
		if !errors.Is(err, context.DeadlineExceeded) {
			break
		}
	}
	t.Fatalf("New: %v", lastErr)
	return nil
}

func newTestService(t *testing.T, mutate func(*Config)) *Service {
	t.Helper()
	cfg := Config{
		MathFont:  testFontBytes(t, "STIXTwoMath-Regular.otf"),
		TextFaces: [][]byte{testFontBytes(t, "HankenGrotesk-400.ttf")},
		Args:      []string{testWorkerArgument},
	}
	if mutate != nil {
		mutate(&cfg)
	}
	svc := startTestService(t, cfg)
	t.Cleanup(func() { _ = svc.Close() })
	return svc
}

type testFigure struct {
	generation string
	dialect    int
	item       string
	block      string
	kind       Kind
	source     string
	inputs     RenderingInputs
}

func sealFigure(t *testing.T, svc *Service, fig testFigure) Ref {
	t.Helper()
	generation := fig.generation
	if generation == "" {
		generation = fig.item
	}
	dialect := fig.dialect
	if dialect == 0 {
		dialect = marksani.DialectRevision
	}
	return svc.Seal(SealRequest{
		Generation: generation, DialectRevision: dialect,
		Item: fig.item, Block: fig.block, Kind: fig.kind, Inputs: fig.inputs, Source: []byte(fig.source),
	})
}

func fetchExpectOK(t *testing.T, svc *Service, ref Ref) Result {
	t.Helper()
	var result Result
	for attempt := range 2 {
		var err error
		result, err = svc.Fetch(context.Background(), ref)
		if err != nil {
			t.Fatalf("Fetch: %v", err)
		}
		if result.OK() {
			return result
		}
		if result.Reason != ReasonTimeout || attempt > 0 {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("Fetch reason=%q detail=%q, want success", result.Reason, result.Detail)
	return Result{}
}

func requirePNG(t *testing.T, result Result) {
	t.Helper()
	if !bytes.HasPrefix(result.PNG, []byte{0x89, 'P', 'N', 'G'}) {
		t.Fatalf("result is not PNG: %q", result.PNG[:min(8, len(result.PNG))])
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(result.PNG))
	if err != nil {
		t.Fatalf("decode PNG: %v", err)
	}
	if cfg.Width != result.Width || cfg.Height != result.Height {
		t.Fatalf("PNG size %dx%d, result reports %dx%d", cfg.Width, cfg.Height, result.Width, result.Height)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > MaxPixels {
		t.Fatalf("PNG size %dx%d outside pixel cap", cfg.Width, cfg.Height)
	}
}

func TestMathPNGWithMetadataAndOwnedCopies(t *testing.T) {
	svc := newTestService(t, nil)
	source := `\frac{1}{2}+x`
	ref := sealFigure(t, svc, testFigure{item: "item-1", block: "block-1", kind: KindMath, source: source, inputs: RenderingInputs{Scale: 2, Display: true}})
	first := fetchExpectOK(t, svc, ref)
	requirePNG(t, first)
	if string(first.Source) != source {
		t.Fatalf("source = %q, want %q", first.Source, source)
	}
	if first.AccessibleText != source {
		t.Fatalf("accessible text = %q, want source", first.AccessibleText)
	}
	if first.Baseline <= 0 || first.Baseline > first.Height {
		t.Fatalf("baseline %d outside height %d", first.Baseline, first.Height)
	}
	if ref.Generation != "item-1" || ref.Item != "item-1" || ref.Block != "block-1" {
		t.Fatalf("ref scope = %+v", ref)
	}
	requireOwnedCopies(t, svc, ref, first, source)
}

func requireOwnedCopies(t *testing.T, svc *Service, ref Ref, first Result, source string) {
	t.Helper()
	first.PNG[0] = 0
	first.Source[0] = '?'
	second := fetchExpectOK(t, svc, ref)
	requirePNG(t, second)
	if string(second.Source) != source {
		t.Fatalf("cached source mutated through first result: %q", second.Source)
	}
	if &first.PNG[0] == &second.PNG[0] {
		t.Fatal("cached PNG shares storage with first result")
	}
}

func TestMermaidAndD2PNG(t *testing.T) {
	svc := newTestService(t, nil)
	mermaid := "graph LR\n  A[Start] --> B[End]\n"
	mRef := sealFigure(t, svc, testFigure{item: "item-1", block: "block-m", kind: KindMermaid, source: mermaid, inputs: RenderingInputs{MaxCols: 80, MaxRows: 24}})
	mResult := fetchExpectOK(t, svc, mRef)
	requirePNG(t, mResult)
	if mResult.Nodes < 2 || mResult.Edges < 1 {
		t.Fatalf("mermaid counts nodes=%d edges=%d, want at least 2 and 1", mResult.Nodes, mResult.Edges)
	}
	if mResult.AccessibleText != mermaid {
		t.Fatalf("mermaid accessible text = %q", mResult.AccessibleText)
	}
	d2 := "x -> y: hello\ny -> z: world\n"
	dRef := sealFigure(t, svc, testFigure{item: "item-1", block: "block-d", kind: KindD2, source: d2, inputs: RenderingInputs{MaxCols: 80, MaxRows: 24}})
	dResult := fetchExpectOK(t, svc, dRef)
	requirePNG(t, dResult)
	if dResult.Nodes != 3 || dResult.Edges != 2 {
		t.Fatalf("d2 counts nodes=%d edges=%d, want 3 and 2", dResult.Nodes, dResult.Edges)
	}
	svgSource := `<svg xmlns="http://www.w3.org/2000/svg" width="120" height="40"><rect class="emd-s-node" x="4" y="4" width="112" height="32" fill="#e6f4fe" stroke="#80838d"/><text x="12" y="26" fill="#1c2024">svg fence</text></svg>`
	svgRef := sealFigure(t, svc, testFigure{item: "item-1", block: "block-s", kind: KindSVG, source: svgSource, inputs: RenderingInputs{MaxCols: 80, MaxRows: 24}})
	result := fetchExpectOK(t, svc, svgRef)
	requirePNG(t, result)
	if result.Nodes != 0 || result.Edges != 0 {
		t.Fatalf("svg counts nodes=%d edges=%d, want 0 and 0", result.Nodes, result.Edges)
	}
	if result.AccessibleText != svgSource {
		t.Fatalf("svg accessible text = %q", result.AccessibleText)
	}
}

func TestNomnomlPNGAndInvalidSource(t *testing.T) {
	svc := newTestService(t, nil)
	source := "[A]->[B]"
	ref := sealFigure(t, svc, testFigure{item: "item-1", block: "block-nomnoml", kind: KindNomnoml, source: source, inputs: RenderingInputs{MaxCols: 80, MaxRows: 24}})
	result := fetchExpectOK(t, svc, ref)
	requirePNG(t, result)
	if result.Nodes != 2 || result.Edges != 1 {
		t.Fatalf("nomnoml counts nodes=%d edges=%d, want 2 and 1", result.Nodes, result.Edges)
	}
	if result.AccessibleText != source {
		t.Fatalf("nomnoml accessible text = %q", result.AccessibleText)
	}
	malformed := "[A]->[B\n"
	malformedRef := sealFigure(t, svc, testFigure{item: "item-1", block: "block-nomnoml-invalid", kind: KindNomnoml, source: malformed, inputs: RenderingInputs{MaxCols: 80, MaxRows: 24}})
	malformedResult, err := svc.Fetch(context.Background(), malformedRef)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if malformedResult.Reason != ReasonUnsupported {
		t.Fatalf("reason = %q detail=%q, want unsupported", malformedResult.Reason, malformedResult.Detail)
	}
	if len(malformedResult.PNG) != 0 {
		t.Fatalf("malformed PNG = %q, want empty", malformedResult.PNG)
	}
	if !strings.Contains(malformedResult.Detail, "rejected") {
		t.Fatalf("detail = %q, want contains %q", malformedResult.Detail, "rejected")
	}
	if string(malformedResult.Source) != malformed {
		t.Fatalf("fallback source = %q, want %q", malformedResult.Source, malformed)
	}
}

func TestDiagramThemeAffectsPNG(t *testing.T) {
	svc := newTestService(t, nil)
	kinds := []struct {
		kind   Kind
		source string
	}{
		{KindMermaid, "graph LR\n  A[Start] --> B[End]\n"},
		{KindD2, "x -> y: hello\ny -> z: world\n"},
		{KindNomnoml, "[A]->[B]"},
	}
	themes := []RenderingInputs{
		{Palette: "day", MaxCols: 80, MaxRows: 24},
		{Palette: "night", Dark: true, MaxCols: 80, MaxRows: 24},
		{Palette: "soft-night", Dark: true, MaxCols: 80, MaxRows: 24},
	}
	for kindIndex, tc := range kinds {
		warm := sealFigure(t, svc, testFigure{item: "item-1", block: fmt.Sprintf("block-warm-%d", kindIndex), kind: tc.kind, source: tc.source, inputs: RenderingInputs{Palette: "day", MaxCols: 80, MaxRows: 24}})
		fetchExpectOK(t, svc, warm)
		var previous []byte
		for inputIndex, inputs := range themes {
			ref := sealFigure(t, svc, testFigure{item: "item-1", block: fmt.Sprintf("block-theme-%d-%d", kindIndex, inputIndex), kind: tc.kind, source: tc.source, inputs: inputs})
			result := fetchExpectOK(t, svc, ref)
			requirePNG(t, result)
			if previous != nil && bytes.Equal(previous, result.PNG) {
				t.Fatalf("kind %s palette %v: PNG unchanged from previous theme", tc.kind, inputs.Palette)
			}
			previous = bytes.Clone(result.PNG)
		}
	}
}

func TestSaturationRejectsWhenEightWaiting(t *testing.T) {
	svc := newTestService(t, nil)
	results := make(chan Result, DefaultWorkers+DefaultWaitingCap)
	launchHangFetches(t, svc, results)
	waitForCounts(t, svc, DefaultWaitingCap, DefaultWorkers)
	requireSaturation(t, svc)
	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	drainHangResults(t, results)
}

func launchHangFetches(t *testing.T, svc *Service, results chan<- Result) {
	t.Helper()
	for i := range DefaultWorkers + DefaultWaitingCap {
		source := fmt.Sprintf("%s-%d", testHangSource, i)
		ref := sealFigure(t, svc, testFigure{item: "item-hang", block: fmt.Sprintf("block-%d", i), kind: KindMath, source: source, inputs: RenderingInputs{Scale: 2}})
		go func() {
			result, err := svc.Fetch(context.Background(), ref)
			if err != nil {
				result = Result{Reason: ReasonCrash, Detail: err.Error()}
			}
			results <- result
		}()
	}
}

func requireSaturation(t *testing.T, svc *Service) {
	t.Helper()
	ref := sealFigure(t, svc, testFigure{item: "item-hang", block: "block-extra", kind: KindMath, source: "x+1", inputs: RenderingInputs{Scale: 2}})
	start := time.Now()
	result, err := svc.Fetch(context.Background(), ref)
	if err != nil {
		t.Fatalf("saturated Fetch: %v", err)
	}
	if result.Reason != ReasonSaturation {
		t.Fatalf("reason = %q, want %q", result.Reason, ReasonSaturation)
	}
	if string(result.Source) != "x+1" || len(result.PNG) != 0 {
		t.Fatalf("saturated fallback source=%q png=%d bytes", result.Source, len(result.PNG))
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("saturated Fetch blocked for %s", elapsed)
	}
}

func drainHangResults(t *testing.T, results <-chan Result) {
	t.Helper()
	for range DefaultWorkers + DefaultWaitingCap {
		select {
		case hung := <-results:
			if hung.Reason == ReasonNone {
				t.Fatal("hanging job reported success")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("hanging Fetch did not return after Close")
		}
	}
}

func waitForCounts(t *testing.T, svc *Service, wantWaiting, wantRunning int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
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

func TestTimeoutKillsAndRestartsWorker(t *testing.T) {
	svc := newTestService(t, func(cfg *Config) { cfg.MathTimeout = time.Second })
	source := testHangSource + "-timeout"
	ref := sealFigure(t, svc, testFigure{item: "item-1", block: "block-hang", kind: KindMath, source: source, inputs: RenderingInputs{Scale: 2}})
	start := time.Now()
	result, err := svc.Fetch(context.Background(), ref)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if result.Reason != ReasonTimeout {
		t.Fatalf("reason = %q detail=%q, want timeout", result.Reason, result.Detail)
	}
	if string(result.Source) != source {
		t.Fatalf("timeout fallback source = %q", result.Source)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("timeout Fetch took %s", elapsed)
	}
	okRef := sealFigure(t, svc, testFigure{item: "item-1", block: "block-ok", kind: KindMath, source: "x+1", inputs: RenderingInputs{Scale: 2}})
	requirePNG(t, fetchExpectOK(t, svc, okRef))
}

func TestCrashRestartsWorker(t *testing.T) {
	svc := newTestService(t, nil)
	source := testCrashSource
	ref := sealFigure(t, svc, testFigure{item: "item-1", block: "block-crash", kind: KindMath, source: source, inputs: RenderingInputs{Scale: 2}})
	result, err := svc.Fetch(context.Background(), ref)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if result.Reason != ReasonCrash {
		t.Fatalf("reason = %q detail=%q, want crash", result.Reason, result.Detail)
	}
	if string(result.Source) != source || len(result.PNG) != 0 {
		t.Fatalf("crash fallback source=%q png=%d", result.Source, len(result.PNG))
	}
	okRef := sealFigure(t, svc, testFigure{item: "item-1", block: "block-ok", kind: KindMath, source: "y+2", inputs: RenderingInputs{Scale: 2}})
	requirePNG(t, fetchExpectOK(t, svc, okRef))
}

func TestSourceLimitFallback(t *testing.T) {
	svc := newTestService(t, nil)
	source := strings.Repeat("x", SourceLimit+1)
	ref := sealFigure(t, svc, testFigure{item: "item-1", block: "block-big", kind: KindMath, source: source, inputs: RenderingInputs{Scale: 2}})
	result, err := svc.Fetch(context.Background(), ref)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if result.Reason != ReasonLimits {
		t.Fatalf("reason = %q, want limits", result.Reason)
	}
	if len(result.Source) != SourceLimit+1 || len(result.PNG) != 0 {
		t.Fatalf("fallback source=%d png=%d", len(result.Source), len(result.PNG))
	}
}

func TestStaleRefRejections(t *testing.T) {
	svc := newTestService(t, nil)
	good := sealFigure(t, svc, testFigure{item: "item-1", block: "block-1", kind: KindMath, source: "x+1", inputs: RenderingInputs{Scale: 2}})
	cases := []struct {
		name   string
		mutate func(*Ref)
	}{
		{"generation", func(ref *Ref) { ref.Generation = "item-2" }},
		{"dialect", func(ref *Ref) { ref.DialectRevision-- }},
		{"item", func(ref *Ref) { ref.Item = "item-2" }},
		{"block", func(ref *Ref) { ref.Block = "block-2" }},
		{"inputs", func(ref *Ref) { ref.Inputs.Scale = 4 }},
		{"inputs digest", func(ref *Ref) { ref.InputsDigest[0] ^= 0xff }},
		{"digest", func(ref *Ref) { ref.Digest[0] ^= 0xff }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ref := good
			tc.mutate(&ref)
			result, err := svc.Fetch(context.Background(), ref)
			if !errors.Is(err, ErrStaleRef) {
				t.Fatalf("err = %v result=%+v, want ErrStaleRef", err, result)
			}
		})
	}
}

func TestTwoGenerationsCoexist(t *testing.T) {
	svc := newTestService(t, nil)
	firstRef := sealFigure(t, svc, testFigure{item: "item-1", block: "block-1", kind: KindMath, source: "x+1", inputs: RenderingInputs{Scale: 2}})
	secondRef := sealFigure(t, svc, testFigure{item: "item-2", block: "block-1", kind: KindMath, source: "y+1", inputs: RenderingInputs{Scale: 2}})

	first := fetchExpectOK(t, svc, firstRef)
	requirePNG(t, first)
	if string(first.Source) != "x+1" {
		t.Fatalf("first source = %q, want %q", first.Source, "x+1")
	}
	second := fetchExpectOK(t, svc, secondRef)
	requirePNG(t, second)
	if string(second.Source) != "y+1" {
		t.Fatalf("second source = %q, want %q", second.Source, "y+1")
	}
	again := fetchExpectOK(t, svc, firstRef)
	requirePNG(t, again)
	if string(again.Source) != "x+1" {
		t.Fatalf("first refetch source = %q, want %q", again.Source, "x+1")
	}

	thirdRef := sealFigure(t, svc, testFigure{item: "item-3", block: "block-1", kind: KindMath, source: "z+1", dialect: marksani.DialectRevision + 1, inputs: RenderingInputs{Scale: 2}})
	third := fetchExpectOK(t, svc, thirdRef)
	requirePNG(t, third)
	if string(third.Source) != "z+1" {
		t.Fatalf("third source = %q, want %q", third.Source, "z+1")
	}
}

func TestNodeEdgePixelAndResultCaps(t *testing.T) {
	svc := newTestService(t, nil)
	var nodeSource strings.Builder
	nodeSource.WriteString("graph TD\n")
	for i := range MaxNodes + 1 {
		fmt.Fprintf(&nodeSource, "n%d --> n%d\n", i, i+1)
	}
	nodeRef := sealFigure(t, svc, testFigure{item: "item-1", block: "block-nodes", kind: KindMermaid, source: nodeSource.String(), inputs: RenderingInputs{MaxCols: 80, MaxRows: 24}})
	requireLimitFetch(t, svc, nodeRef)
	edgeSource := "graph TD\n" + strings.Repeat("a --> b\n", MaxEdges+1)
	edgeRef := sealFigure(t, svc, testFigure{item: "item-1", block: "block-edges", kind: KindMermaid, source: edgeSource, inputs: RenderingInputs{MaxCols: 80, MaxRows: 24}})
	requireLimitFetch(t, svc, edgeRef)
	pixelRef := sealFigure(t, svc, testFigure{item: "item-1", block: "block-pixels", kind: KindMath, source: "x+1", inputs: RenderingInputs{Scale: 10000}})
	requireLimitFetch(t, svc, pixelRef)
	reason, detail := validatePNG(jobOutcome{header: resultHeader{Type: frameRest, Status: statusOK}, png: make([]byte, MaxResultBytes+1)})
	if reason != ReasonLimits {
		t.Fatalf("validatePNG reason = %q detail = %q, want limits", reason, detail)
	}
}

func requireLimitFetch(t *testing.T, svc *Service, ref Ref) {
	t.Helper()
	result, err := svc.Fetch(context.Background(), ref)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if result.Reason != ReasonLimits {
		t.Fatalf("reason = %q detail=%q, want limits", result.Reason, result.Detail)
	}
}

func TestUnsupportedKindFallback(t *testing.T) {
	svc := newTestService(t, nil)
	ref := sealFigure(t, svc, testFigure{item: "item-1", block: "block-graphviz", kind: Kind("graphviz"), source: "<svg/>"})
	result, err := svc.Fetch(context.Background(), ref)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if result.Reason != ReasonUnsupported {
		t.Fatalf("reason = %q, want unsupported", result.Reason)
	}
	if string(result.Source) != "<svg/>" {
		t.Fatalf("fallback source = %q", result.Source)
	}
}

func TestCloseIsIdempotentAndRejectsFetch(t *testing.T) {
	svc := newTestService(t, nil)
	ref := sealFigure(t, svc, testFigure{item: "item-1", block: "block-1", kind: KindMath, source: "x+1", inputs: RenderingInputs{Scale: 2}})
	requirePNG(t, fetchExpectOK(t, svc, ref))
	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := svc.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, err := svc.Fetch(context.Background(), ref); !errors.Is(err, ErrClosed) {
		t.Fatalf("Fetch after Close err = %v, want ErrClosed", err)
	}
}

func TestCloseWaitsForAdmittedWork(t *testing.T) {
	svc := newTestService(t, nil)
	if !svc.admit() {
		t.Fatal("admit = false, want admitted work")
	}
	closed := make(chan error, 1)
	go func() { closed <- svc.Close() }()
	select {
	case err := <-closed:
		svc.inflight.Done()
		t.Fatalf("Close returned %v before admitted work finished", err)
	case <-time.After(200 * time.Millisecond):
	}
	svc.mu.Lock()
	svc.waiting--
	svc.mu.Unlock()
	svc.inflight.Done()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("Close: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not return after admitted work finished")
	}
}

func launchCloseHangFetches(t *testing.T, svc *Service) chan Result {
	t.Helper()
	results := make(chan Result, 4)
	for i := range 4 {
		source := fmt.Sprintf("%s-close-%d", testHangSource, i)
		ref := sealFigure(t, svc, testFigure{item: "item-close", block: fmt.Sprintf("block-%d", i), kind: KindMath, source: source, inputs: RenderingInputs{Scale: 2}})
		go func() {
			result, err := svc.Fetch(context.Background(), ref)
			if err != nil {
				result = Result{Reason: ReasonCrash, Detail: err.Error()}
			}
			results <- result
		}()
	}
	return results
}

func requireCloseHangResults(t *testing.T, results <-chan Result) {
	t.Helper()
	for range 4 {
		select {
		case result := <-results:
			if result.OK() {
				t.Fatal("hanging Fetch reported success during Close")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Fetch did not return after Close")
		}
	}
}

func requireZeroCounts(t *testing.T, svc *Service) {
	t.Helper()
	waiting, running, alive := svc.Counts()
	if waiting != 0 || running != 0 || alive != 0 {
		t.Fatalf("counts waiting=%d running=%d alive=%d, want all zero after Close", waiting, running, alive)
	}
}

func TestConcurrentFetchAndClose(t *testing.T) {
	svc := newTestService(t, func(cfg *Config) { cfg.MathTimeout = 200 * time.Millisecond })
	results := launchCloseHangFetches(t, svc)
	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	requireCloseHangResults(t, results)
	requireZeroCounts(t, svc)
}

func collectWorkerPool(t *testing.T, svc *Service) []*worker {
	t.Helper()
	workers := make([]*worker, 0, 2*DefaultWorkers)
	for range DefaultWorkers {
		select {
		case w := <-svc.idle:
			workers = append(workers, w)
		case <-time.After(3 * time.Second):
			t.Fatal("timed out draining idle workers")
		}
	}
	for range DefaultWorkers {
		w, err := svc.spawnWorker(time.Time{})
		if err != nil {
			t.Fatalf("spawnWorker: %v", err)
		}
		workers = append(workers, w)
	}
	return workers
}

func killWorkersAndWaitDead(t *testing.T, workers []*worker) {
	t.Helper()
	for _, w := range workers {
		killWorkerProcess(w.cmd)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		allDead := true
		for _, w := range workers {
			if !w.isDead() {
				allDead = false
				break
			}
		}
		if allDead {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("workers did not die after kill")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func waitSpawnWGDone(t *testing.T, svc *Service) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		svc.spawnWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("spawnWG did not finish after workers died")
	}
}

func TestAcquireWorkerDeadIdleCountsRestored(t *testing.T) {
	svc := newTestService(t, nil)
	workers := collectWorkerPool(t, svc)
	svc.idle = make(chan *worker, 8)
	for _, w := range workers {
		svc.idle <- w
	}
	svc.executable = "/nonexistent-figure-worker-xyz"
	killWorkersAndWaitDead(t, workers)
	svc.mu.Lock()
	svc.waiting = 1
	svc.mu.Unlock()
	if _, err := svc.acquireWorker(context.Background(), time.Now().Add(2*time.Second)); err == nil {
		t.Fatal("acquireWorker with dead idle workers and nonexistent executable succeeded, want error")
	}
	requireZeroCounts(t, svc)
	waitSpawnWGDone(t, svc)
}

func TestStaleRefWhileHangRuns(t *testing.T) {
	svc := newTestService(t, func(cfg *Config) { cfg.MathTimeout = 800 * time.Millisecond })
	source := testHangSource + "-stale"
	ref := sealFigure(t, svc, testFigure{item: "item-1", block: "block-stale-hang", kind: KindMath, source: source, inputs: RenderingInputs{Scale: 2}})
	results := make(chan struct {
		result Result
		err    error
	}, 1)
	go func() {
		result, err := svc.Fetch(context.Background(), ref)
		results <- struct {
			result Result
			err    error
		}{result: result, err: err}
	}()
	waitForCounts(t, svc, 0, 1)
	svc.mu.Lock()
	svc.removeIssuedKeyLocked(ref.Digest)
	svc.mu.Unlock()
	select {
	case got := <-results:
		if !errors.Is(got.err, ErrStaleRef) {
			t.Fatalf("Fetch err = %v result=%+v, want ErrStaleRef", got.err, got.result)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Fetch did not return ErrStaleRef after ref invalidation")
	}
	svc.mu.Lock()
	cached := len(svc.cacheItems)
	svc.mu.Unlock()
	if cached != 0 {
		t.Fatalf("cacheItems = %d, want 0 after stale Fetch", cached)
	}
}

func TestStaleRefWhileWaitingForWorker(t *testing.T) {
	svc := newTestService(t, nil)
	hangResults := make(chan struct {
		result Result
		err    error
	}, DefaultWorkers)
	for i := range DefaultWorkers {
		source := fmt.Sprintf("%s-waiting-%d", testHangSource, i)
		ref := sealFigure(t, svc, testFigure{item: "item-1", block: fmt.Sprintf("block-waiting-hang-%d", i), kind: KindMath, source: source, inputs: RenderingInputs{Scale: 2}})
		go func() {
			result, err := svc.Fetch(context.Background(), ref)
			hangResults <- struct {
				result Result
				err    error
			}{result: result, err: err}
		}()
	}
	waitForCounts(t, svc, 0, DefaultWorkers)
	targetRef := sealFigure(t, svc, testFigure{item: "item-1", block: "block-waiting-target", kind: KindMath, source: "x+1", inputs: RenderingInputs{Scale: 2}})
	targetResults := make(chan struct {
		result Result
		err    error
	}, 1)
	go func() {
		result, err := svc.Fetch(context.Background(), targetRef)
		targetResults <- struct {
			result Result
			err    error
		}{result: result, err: err}
	}()
	waitForCounts(t, svc, 1, DefaultWorkers)
	svc.mu.Lock()
	svc.removeIssuedKeyLocked(targetRef.Digest)
	svc.mu.Unlock()
	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case got := <-targetResults:
		if !errors.Is(got.err, ErrStaleRef) {
			t.Fatalf("Fetch err = %v result=%+v, want ErrStaleRef", got.err, got.result)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("waiting Fetch did not return ErrStaleRef after ref invalidation and Close")
	}
	for range DefaultWorkers {
		select {
		case <-hangResults:
		case <-time.After(5 * time.Second):
			t.Fatal("hanging Fetch did not return after Close")
		}
	}
}

func TestStaleCachedRefReturnsErrStaleRef(t *testing.T) {
	svc := newTestService(t, nil)
	ref := sealFigure(t, svc, testFigure{item: "item-1", block: "block-cached-stale", kind: KindMath, source: "x+1", inputs: RenderingInputs{Scale: 2}})
	requirePNG(t, fetchExpectOK(t, svc, ref))
	svc.mu.Lock()
	cached := len(svc.cacheItems)
	svc.mu.Unlock()
	if cached != 1 {
		t.Fatalf("cacheItems = %d, want 1 after successful Fetch", cached)
	}
	cachedResult, ok, err := svc.cachedResultIfCurrent(ref)
	if err != nil || !ok || !cachedResult.OK() {
		t.Fatalf("cachedResultIfCurrent before stale = %+v ok=%v err=%v, want ok result", cachedResult, ok, err)
	}
	svc.mu.Lock()
	svc.removeIssuedKeyLocked(ref.Digest)
	svc.mu.Unlock()
	_, ok, err = svc.cachedResultIfCurrent(ref)
	if ok || !errors.Is(err, ErrStaleRef) {
		t.Fatalf("cachedResultIfCurrent after ref invalidation ok=%v err=%v, want !ok and ErrStaleRef", ok, err)
	}
	if _, err := svc.Fetch(context.Background(), ref); !errors.Is(err, ErrStaleRef) {
		t.Fatalf("Fetch with stale generation and cached result err = %v, want ErrStaleRef", err)
	}
	svc.mu.Lock()
	cached = len(svc.cacheItems)
	svc.mu.Unlock()
	if cached != 1 {
		t.Fatalf("cacheItems = %d, want 1 retained after stale Fetch", cached)
	}
}

func TestOverflowAndNonFiniteScaleRejected(t *testing.T) {
	svc := newTestService(t, nil)
	scales := []float32{math.MaxFloat32, 1e30, float32(math.Inf(1)), float32(math.NaN())}
	for i, scale := range scales {
		ref := sealFigure(t, svc, testFigure{item: "item-1", block: fmt.Sprintf("block-overflow-%d", i), kind: KindMath, source: "x+1", inputs: RenderingInputs{Scale: scale}})
		result, err := svc.Fetch(context.Background(), ref)
		if err != nil {
			t.Fatalf("scale %v: Fetch: %v", scale, err)
		}
		if result.Reason != ReasonLimits {
			t.Fatalf("scale %v: reason = %q, want limits", scale, result.Reason)
		}
		if string(result.Source) != "x+1" {
			t.Fatalf("scale %v: fallback source = %q, want %q", scale, result.Source, "x+1")
		}
		if len(result.PNG) != 0 {
			t.Fatalf("scale %v: len(PNG) = %d, want 0", scale, len(result.PNG))
		}
	}
}

func requireConfigCaps(t *testing.T, got, want Config) {
	t.Helper()
	if got.Workers != want.Workers {
		t.Fatalf("Workers = %d, want %d", got.Workers, want.Workers)
	}
	if got.WaitingCap != want.WaitingCap {
		t.Fatalf("WaitingCap = %d, want %d", got.WaitingCap, want.WaitingCap)
	}
	if got.MathTimeout != want.MathTimeout {
		t.Fatalf("MathTimeout = %s, want %s", got.MathTimeout, want.MathTimeout)
	}
	if got.DiagramTimeout != want.DiagramTimeout {
		t.Fatalf("DiagramTimeout = %s, want %s", got.DiagramTimeout, want.DiagramTimeout)
	}
	if got.MemoryLimit != want.MemoryLimit {
		t.Fatalf("MemoryLimit = %d, want %d", got.MemoryLimit, want.MemoryLimit)
	}
	if got.CacheBytes != want.CacheBytes {
		t.Fatalf("CacheBytes = %d, want %d", got.CacheBytes, want.CacheBytes)
	}
}

func TestConfigClampsHardCaps(t *testing.T) {
	wantCaps := Config{Workers: 2, WaitingCap: 8, MathTimeout: 3 * time.Second, DiagramTimeout: 2 * time.Second, MemoryLimit: MaxWorkerBytes, CacheBytes: DefaultCacheBytes}
	clamped := normalizedConfig(Config{Workers: 99, WaitingCap: 99, MathTimeout: 30 * time.Second, DiagramTimeout: 30 * time.Second, MemoryLimit: 1 << 40})
	requireConfigCaps(t, clamped, wantCaps)
	smallWant := Config{Workers: 1, WaitingCap: 2, MathTimeout: 150 * time.Millisecond, DiagramTimeout: 100 * time.Millisecond, MemoryLimit: 1 << 20, CacheBytes: 1 << 20}
	requireConfigCaps(t, normalizedConfig(smallWant), smallWant)
	if got := normalizedConfig(Config{CacheBytes: 1 << 60}).CacheBytes; got != DefaultCacheBytes {
		t.Fatalf("CacheBytes = %d, want %d", got, DefaultCacheBytes)
	}
	svc := newTestService(t, func(cfg *Config) {
		cfg.Workers = 99
		cfg.WaitingCap = 99
		cfg.MathTimeout = 30 * time.Second
		cfg.DiagramTimeout = 30 * time.Second
		cfg.MemoryLimit = 1 << 40
		cfg.CacheBytes = 1 << 60
	})
	requireConfigCaps(t, Config{Workers: svc.workers, WaitingCap: svc.waitingCap, MathTimeout: svc.mathTimeout, DiagramTimeout: svc.diagramTimeout, MemoryLimit: svc.memoryLimit, CacheBytes: svc.cacheBytes}, wantCaps)
}

func sealRetentionRefs(t *testing.T, svc *Service, source []byte) []Ref {
	t.Helper()
	refs := make([]Ref, 0, 40)
	for i := range 40 {
		refs = append(refs, sealFigure(t, svc, testFigure{item: "item-1", block: fmt.Sprintf("retention-%d", i), kind: KindMath, source: string(source), inputs: RenderingInputs{Scale: 2}}))
	}
	return refs
}

func requireIssuedBound(t *testing.T, svc *Service) {
	t.Helper()
	svc.mu.Lock()
	issuedBytes := svc.issuedBytes
	svc.mu.Unlock()
	if issuedBytes <= 0 || issuedBytes > maxIssuedBytes {
		t.Fatalf("issuedBytes = %d, want >0 and <= %d", issuedBytes, maxIssuedBytes)
	}
}

func requireNewestRetained(t *testing.T, svc *Service, ref Ref) {
	t.Helper()
	result, err := svc.Fetch(context.Background(), ref)
	if err != nil {
		t.Fatalf("Fetch refs[39]: %v", err)
	}
	if result.Reason != ReasonLimits {
		t.Fatalf("Fetch refs[39] reason = %q detail=%q, want limits", result.Reason, result.Detail)
	}
	if len(result.Source) != 1<<20 {
		t.Fatalf("Fetch refs[39] source len = %d, want %d", len(result.Source), 1<<20)
	}
}

func TestSealRetentionBoundAndAfterClose(t *testing.T) {
	svc := newTestService(t, nil)
	source := []byte(strings.Repeat("x", 1<<20))
	refs := sealRetentionRefs(t, svc, source)
	requireIssuedBound(t, svc)
	if _, err := svc.Fetch(context.Background(), refs[0]); !errors.Is(err, ErrStaleRef) {
		t.Fatalf("Fetch refs[0] err = %v, want ErrStaleRef", err)
	}
	requireNewestRetained(t, svc, refs[39])
	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	svc.mu.Lock()
	issuedBefore := len(svc.issued)
	svc.mu.Unlock()
	after := sealFigure(t, svc, testFigure{item: "item-1", block: "block-after-close", kind: KindMath, source: "x+1", inputs: RenderingInputs{Scale: 2}})
	svc.mu.Lock()
	issuedAfter := len(svc.issued)
	svc.mu.Unlock()
	if issuedAfter != issuedBefore {
		t.Fatalf("issued len after Seal after Close = %d, want unchanged %d", issuedAfter, issuedBefore)
	}
	if _, err := svc.Fetch(context.Background(), after); !errors.Is(err, ErrClosed) {
		t.Fatalf("Fetch after Close err = %v, want ErrClosed", err)
	}
}

func TestOversizedSealPreservesIssuedRefs(t *testing.T) {
	svc := newTestService(t, nil)
	source := []byte(strings.Repeat("x", 1<<20))
	refs := sealRetentionRefs(t, svc, source)
	svc.mu.Lock()
	issuedLen := len(svc.issued)
	issuedBytes := svc.issuedBytes
	svc.mu.Unlock()
	oversized := sealFigure(t, svc, testFigure{item: "item-1", block: "block-oversized", kind: KindMath, source: strings.Repeat("x", int(maxIssuedBytes)+1), inputs: RenderingInputs{Scale: 2}})
	svc.mu.Lock()
	issuedLenAfter := len(svc.issued)
	issuedBytesAfter := svc.issuedBytes
	svc.mu.Unlock()
	if issuedLenAfter != issuedLen || issuedBytesAfter != issuedBytes {
		t.Fatalf("issued after oversized Seal len=%d bytes=%d, want unchanged len=%d bytes=%d", issuedLenAfter, issuedBytesAfter, issuedLen, issuedBytes)
	}
	if _, err := svc.Fetch(context.Background(), oversized); !errors.Is(err, ErrStaleRef) {
		t.Fatalf("Fetch oversized ref err = %v, want ErrStaleRef", err)
	}
	requireNewestRetained(t, svc, refs[39])
}

func TestZombieProcessIsNotAlive(t *testing.T) {
	requireZombiePlatform(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("Executable: %v", err)
	}
	running, runningStdin := startRunningWorker(t, exe)
	defer func() {
		_ = runningStdin.Close()
		_ = running.Process.Kill()
		_ = running.Wait()
	}()
	if !processAlive(running.Process.Pid) {
		t.Fatalf("running process %d reported dead", running.Process.Pid)
	}
	exited := startExitedWorker(t, exe)
	defer func() {
		_ = exited.Wait()
	}()
	waitForProcessDeath(exited.Process.Pid)
	if processAlive(exited.Process.Pid) {
		t.Fatalf("zombie process %d reported alive", exited.Process.Pid)
	}
}

func requireZombiePlatform(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("zombie process check requires linux or darwin")
	}
}

func startRunningWorker(t *testing.T, exe string) (*exec.Cmd, io.WriteCloser) {
	t.Helper()
	running := exec.Command(exe, testWorkerArgument)
	runningStdin, err := running.StdinPipe()
	if err != nil {
		t.Fatalf("StdinPipe: %v", err)
	}
	if err := running.Start(); err != nil {
		t.Fatalf("Start running: %v", err)
	}
	return running, runningStdin
}

func startExitedWorker(t *testing.T, exe string) *exec.Cmd {
	t.Helper()
	exited := exec.Command(exe, testWorkerArgument)
	exited.Stdin = strings.NewReader("")
	if err := exited.Start(); err != nil {
		t.Fatalf("Start exited: %v", err)
	}
	return exited
}

func waitForProcessDeath(pid int) {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && processAlive(pid) {
		time.Sleep(5 * time.Millisecond)
	}
}
