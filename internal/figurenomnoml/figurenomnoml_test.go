package figurenomnoml

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/svgrender"
	"github.com/gosuda/dalgona/internal/fontfaces"
)

var testFacesOnce = sync.OnceValues(func() (*svgrender.TextFaces, error) {
	read := func(name string) []byte {
		data, err := fontfaces.Face(name)
		if err != nil {
			panic(err)
		}
		return data
	}
	return svgrender.NewTextFaces(svgrender.Fonts{
		Sans:   map[int][]byte{400: read("HankenGrotesk-400.ttf"), 700: read("HankenGrotesk-700.ttf")},
		Mono:   map[int][]byte{400: read("SourceCodePro-400.ttf"), 700: read("SourceCodePro-700.ttf")},
		Hangul: map[int][]byte{400: read("Pretendard-400.otf"), 700: read("Pretendard-700.otf")},
	})
})

func loadFaces(t *testing.T) *svgrender.TextFaces {
	t.Helper()
	faces, err := testFacesOnce()
	if err != nil {
		t.Fatalf("load test faces: %v", err)
	}
	return faces
}

func testTheme() Theme {
	return Theme{Stroke: "#100F0F", Fill: "#E6E4D9", Tone: "#CECDC3"}
}

func requireCode(t *testing.T, err error, code svgrender.FailureCode) {
	t.Helper()
	failure := svgrender.FailureOf(err)
	if err == nil || failure.Code != code {
		t.Fatalf("err = %v, want failure code %s", err, code)
	}
}

func TestNomnomlRendersSVGWithCounts(t *testing.T) {
	t.Parallel()
	result, err := Render(context.Background(), loadFaces(t), "[A]->[B]", testTheme())
	if err != nil {
		t.Fatal(err)
	}
	if result.Nodes != 2 || result.Edges != 1 {
		t.Fatalf("counts = %d nodes and %d edges, want 2 and 1", result.Nodes, result.Edges)
	}
	if len(result.SVG) == 0 || !strings.Contains(string(result.SVG), "<svg") {
		t.Fatalf("svg = %q, want an svg document", result.SVG)
	}
}

func TestNomnomlMeasuresHangulWithFaces(t *testing.T) {
	t.Parallel()
	faces := loadFaces(t)
	result, err := Render(context.Background(), faces, "[가나다라마바사 상자 Box]", testTheme())
	if err != nil {
		t.Fatal(err)
	}
	match := regexp.MustCompile(`<rect x="0.0" y="0.0" height="[0-9.]+" width="([0-9.]+)" data-name=`).FindSubmatch(result.SVG)
	if match == nil {
		t.Fatalf("svg = %q, want a classifier box", result.SVG)
	}
	width, err := strconv.ParseFloat(string(match[1]), 64)
	if err != nil {
		t.Fatalf("parse rect width %q: %v", match[1], err)
	}
	measured := faces.Face(700, false).MeasureText("가나다라마바사 상자 Box", 16).Width
	if diff := math.Abs(width - 16 - float64(measured)); diff > 1 {
		t.Fatalf("rect width = %v, want within 1 of measured %v plus 16", width, measured)
	}
}

func TestNomnomlInvalidSource(t *testing.T) {
	t.Parallel()
	result, err := Render(context.Background(), loadFaces(t), "[A]->[B\n", testTheme())
	requireCode(t, err, svgrender.FailureInvalid)
	if len(result.SVG) != 0 {
		t.Fatalf("svg = %q, want no output for invalid source", result.SVG)
	}
}

func TestNomnomlRefusesImports(t *testing.T) {
	t.Parallel()
	_, err := Render(context.Background(), loadFaces(t), "[A]->[B]\n#import: secrets.nomnoml", testTheme())
	requireCode(t, err, svgrender.FailureForbidden)
	if failure := svgrender.FailureOf(err); failure.Span.Line != 2 {
		t.Fatalf("span = %+v, want line 2", failure.Span)
	}
}

func TestNomnomlContextFailure(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Render(ctx, loadFaces(t), "[A]->[B]", testTheme())
	requireCode(t, err, svgrender.FailureCancelled)

	ctx, cancel = context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	_, err = Render(ctx, loadFaces(t), "[A]->[B]", testTheme())
	requireCode(t, err, svgrender.FailureTimeout)
}

func TestNomnomlDeadlineInterruptsRender(t *testing.T) {
	t.Parallel()
	engine, err := NewEngine(context.Background(), loadFaces(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := engine.Close(); closeErr != nil {
			t.Fatalf("close engine: %v", closeErr)
		}
	}()
	var source strings.Builder
	for i := 0; i < NodeLimit-1; i++ {
		fmt.Fprintf(&source, "[n%d]->[n%d]\n", i, i+1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = engine.Render(ctx, source.String(), testTheme())
	elapsed := time.Since(start)
	requireCode(t, err, svgrender.FailureTimeout)
	if elapsed >= 10*time.Second {
		t.Fatalf("elapsed = %v, want < 10s", elapsed)
	}
}

func TestNomnomlCountMatchesRender(t *testing.T) {
	t.Parallel()
	nodes, edges, err := Count(context.Background(), loadFaces(t), "[A]->[<frame>B|[C]]", testTheme())
	if err != nil {
		t.Fatal(err)
	}
	if nodes != 3 || edges != 1 {
		t.Fatalf("counts = %d nodes and %d edges, want 3 and 1", nodes, edges)
	}
}

func TestNomnomlSourceLimit(t *testing.T) {
	t.Parallel()
	_, err := Render(context.Background(), loadFaces(t), strings.Repeat("a", svgrender.SourceLimit+1), testTheme())
	requireCode(t, err, svgrender.FailureLimit)
}

func TestNomnomlGraphNodeLimit(t *testing.T) {
	var source strings.Builder
	for i := 0; i < 2000; i++ {
		fmt.Fprintf(&source, "[n%d]->[n%d]\n", i, i+1)
	}
	_, err := Render(context.Background(), loadFaces(t), source.String(), testTheme())
	requireCode(t, err, svgrender.FailureLimit)
}

func TestNomnomlGraphEdgeLimit(t *testing.T) {
	_, err := Render(context.Background(), loadFaces(t), strings.Repeat("[a]->[b]\n", EdgeLimit+1), testTheme())
	requireCode(t, err, svgrender.FailureLimit)
}

func TestNomnomlEngineReuse(t *testing.T) {
	t.Parallel()
	engine, err := NewEngine(context.Background(), loadFaces(t))
	if err != nil {
		t.Fatal(err)
	}
	result, err := engine.Render(context.Background(), "[A]->[B]", testTheme())
	if err != nil {
		t.Fatal(err)
	}
	if result.Nodes != 2 || result.Edges != 1 {
		t.Fatalf("counts = %d nodes and %d edges, want 2 and 1", result.Nodes, result.Edges)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = engine.Render(ctx, "[A]->[B]", testTheme())
	requireCode(t, err, svgrender.FailureCancelled)

	result, err = engine.Render(context.Background(), "[A]->[B]", testTheme())
	if err != nil {
		t.Fatal(err)
	}
	if result.Nodes != 2 || result.Edges != 1 {
		t.Fatalf("counts = %d nodes and %d edges, want 2 and 1", result.Nodes, result.Edges)
	}
	if err := engine.Close(); err != nil {
		t.Fatalf("close engine: %v", err)
	}
}
