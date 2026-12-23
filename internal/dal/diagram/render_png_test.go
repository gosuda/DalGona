package diagram

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/png"
	"strings"
	"testing"
)

type pngCase struct {
	name      string
	kind      Kind
	source    string
	wantNodes int
	wantEdges int
}

func TestRenderPNGMermaidAndD2(t *testing.T) {
	t.Parallel()
	cases := []pngCase{
		{"mermaid", KindMermaid, "graph LR\n  A[Start] --> B[End]\n", 2, 1},
		{"d2", KindD2, "x -> y: hello\ny -> z: world\n", 3, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			runPNGCase(t, tc)
		})
	}
}

func runPNGCase(t *testing.T, tc pngCase) {
	t.Helper()
	result, err := RenderPNG(context.Background(), PNGRequest{Kind: tc.kind, Source: tc.source, MaxCols: 80, MaxRows: 24})
	if err != nil {
		t.Fatalf("RenderPNG: %v", err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(result.PNG))
	if err != nil {
		t.Fatalf("decode PNG: %v", err)
	}
	if cfg.Width != result.Width || cfg.Height != result.Height || cfg.Width <= 0 || cfg.Height <= 0 {
		t.Fatalf("PNG %dx%d, result %dx%d", cfg.Width, cfg.Height, result.Width, result.Height)
	}
	if result.Nodes != tc.wantNodes || result.Edges != tc.wantEdges {
		t.Fatalf("counts nodes=%d edges=%d, want %d and %d", result.Nodes, result.Edges, tc.wantNodes, tc.wantEdges)
	}
}

func TestRenderPNGCaps(t *testing.T) {
	t.Parallel()
	var nodes strings.Builder
	nodes.WriteString("graph TD\n")
	for i := range MaxNodes + 1 {
		fmt.Fprintf(&nodes, "n%d --> n%d\n", i, i+1)
	}
	if _, err := RenderPNG(context.Background(), PNGRequest{Kind: KindMermaid, Source: nodes.String()}); !errors.Is(err, ErrTooManyNodes) {
		t.Fatalf("node cap err = %v, want ErrTooManyNodes", err)
	}
	edges := "graph TD\n" + strings.Repeat("a --> b\n", MaxEdges+1)
	if _, err := RenderPNG(context.Background(), PNGRequest{Kind: KindMermaid, Source: edges}); !errors.Is(err, ErrTooManyEdges) {
		t.Fatalf("edge cap err = %v, want ErrTooManyEdges", err)
	}
	if _, err := RenderPNG(context.Background(), PNGRequest{Kind: KindSVG, Source: "<svg/>"}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("svg err = %v, want ErrUnsupported", err)
	}
}

func TestRenderPNGGitGraphCommitCap(t *testing.T) {
	t.Parallel()
	source := "gitGraph\n" + strings.Repeat("commit\n", MaxNodes+1)
	if _, err := RenderPNG(context.Background(), PNGRequest{Kind: KindMermaid, Source: source}); !errors.Is(err, ErrTooManyNodes) {
		t.Fatalf("gitGraph commit cap err = %v, want ErrTooManyNodes", err)
	}
}

func TestRenderPNGGitGraphBranchCap(t *testing.T) {
	t.Parallel()
	var src strings.Builder
	src.WriteString("gitGraph\ncommit\n")
	for i := range MaxNodes + 1 {
		fmt.Fprintf(&src, "branch b%d\n", i)
	}
	if _, err := RenderPNG(context.Background(), PNGRequest{Kind: KindMermaid, Source: src.String()}); !errors.Is(err, ErrTooManyNodes) {
		t.Fatalf("gitGraph branch cap err = %v, want ErrTooManyNodes", err)
	}
}

func TestRenderPNGDashedClassEdgeCap(t *testing.T) {
	t.Parallel()
	source := "classDiagram\n" + strings.Repeat("A<|..B\n", MaxEdges+1)
	if _, err := RenderPNG(context.Background(), PNGRequest{Kind: KindMermaid, Source: source}); !errors.Is(err, ErrTooManyEdges) {
		t.Fatalf("dashed class edge cap err = %v, want ErrTooManyEdges", err)
	}
}

func TestCountMermaidGraphEdgeForms(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		source string
	}{
		{"sequenceLost", "sequenceDiagram\nA-x B\n"},
		{"sequenceAsync", "sequenceDiagram\nA-) B\n"},
		{"sequenceDashedAsync", "sequenceDiagram\nA--) B\n"},
		{"classBareDotDot", "classDiagram\nA .. B\n"},
		{"classComment", "classDiagram\n%% A .. B\nA --> B\n"},
		{"gitGraphMerge", "gitGraph\ncommit\nbranch b\nmerge b\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			nodes, edges := countMermaidGraph(tc.source)
			if nodes != 2 || edges != 1 {
				t.Fatalf("counts nodes=%d edges=%d, want 2 and 1", nodes, edges)
			}
		})
	}
}

func TestRenderPNGEdgeFormsCap(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		prefix string
		line   string
	}{
		{"sequenceLost", "sequenceDiagram\n", "A-x B\n"},
		{"sequenceAsync", "sequenceDiagram\n", "A-) B\n"},
		{"sequenceDashedAsync", "sequenceDiagram\n", "A--) B\n"},
		{"classBareDotDot", "classDiagram\n", "A .. B\n"},
		{"gitGraphMerge", "gitGraph\n", "merge b\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			source := tc.prefix + strings.Repeat(tc.line, MaxEdges+1)
			if len(source) > SourceLimit {
				t.Fatalf("source length %d > SourceLimit %d", len(source), SourceLimit)
			}
			if _, err := RenderPNG(context.Background(), PNGRequest{Kind: KindMermaid, Source: source}); !errors.Is(err, ErrTooManyEdges) {
				t.Fatalf("edge cap err = %v, want ErrTooManyEdges", err)
			}
		})
	}
}

func TestRenderPNGPixelCap(t *testing.T) {
	t.Parallel()
	var src strings.Builder
	src.WriteString("graph TD\n")
	const cols = 30
	const rows = 30
	for row := 0; row < rows-1; row++ {
		for col := 0; col < cols; col++ {
			idx := row*cols + col
			fmt.Fprintf(&src, "n%d --> n%d\n", idx, idx+cols)
		}
	}
	source := src.String()
	if len(source) >= SourceLimit {
		t.Fatalf("source length %d >= SourceLimit %d", len(source), SourceLimit)
	}
	if _, err := RenderPNG(context.Background(), PNGRequest{Kind: KindMermaid, Source: source, MaxCols: 10000, MaxRows: 10000}); !errors.Is(err, ErrTooManyPixels) {
		t.Fatalf("pixel cap err = %v, want ErrTooManyPixels", err)
	}
}
