//go:build gui

package terminal

import (
	"image"
	"strings"
	"testing"

	"gioui.org/layout"
	"gioui.org/op"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

func TestAccessibleTerminalConcealedCells(t *testing.T) {
	r := replicaOf(t, 16, 5, concealedLine+"\r\na\r\nb\r\nc\r\nd\r\n"+concealedLine)
	out := r.ReadableOutput()
	if out.Scrollback != "left    right" || out.Screen != "a\nb\nc\nd\nleft    right" {
		t.Fatalf("history %q screen %q", out.Scrollback, out.Screen)
	}
}

func TestAccessibleTerminalWrappedWideConceal(t *testing.T) {
	r := replicaOf(t, 8, 2, "abcdef\x1b[8m界\x1b[28m漢!")
	extent := r.Extent(Selection{Anchor: Point{1, 1}, Head: Point{0, 7}})
	if extent != (Extent{Start: Point{0, 6}, End: Point{1, 1}}) || r.Text(extent) != "  漢" {
		t.Fatalf("reverse copy %+v: %q", extent, r.Text(extent))
	}
	checkWrappedConcealPresentation(t, r, extent)
	if got := r.Search("  漢", true).Matches; len(got) != 1 || got[0] != (Match{Point{0, 6}, Point{1, 1}}) {
		t.Errorf("wrapped matches %+v", got)
	}
	if got := r.Search("界", true).Matches; len(got) != 0 {
		t.Errorf("concealed matches %+v", got)
	}
	cells, wrapped, _ := r.AppendLine(nil, 0)
	if !wrapped || cells[6].Text != "界" || !cells[7].Continuation() {
		t.Fatalf("lost retained wide cell: %+v", cells)
	}
}

func checkWrappedConcealPresentation(t *testing.T, r *Replica, extent Extent) {
	t.Helper()
	var view View
	r.Window(&view, r.ScreenTop(), 2)
	view.Selection, view.HasSelection = extent, true
	p := testPainter()
	p.Layout(testContext(), &view)
	for i, want := range []string{"abcdef", "漢!"} {
		line := view.Lines[i]
		runs := appendGlyphRuns(nil, &p.Palette, rowInput{line: line, selection: rowSelectionFor(&view, line)})
		var painted strings.Builder
		for _, run := range runs {
			text, _ := buildRunText(line.Cells, run.start, run.end, nil)
			painted.WriteString(text)
		}
		if painted.String() != want {
			t.Errorf("painted row %d: %q, want %q", i, painted.String(), want)
		}
	}
	ax := accesstest.New()
	size := image.Pt(200, 80)
	gtx := ax.Begin(layout.Context{Constraints: layout.Exact(size), Ops: new(op.Ops)})
	r.ReadableOutput().Register(gtx, OutputRegion{ID: "one", Size: size, Reveal: func(int64) {}})
	ax.End(t, gtx)
	if got := ax.Find(t, "Current screen", platform.RoleTerminal).Value; got != "abcdef  漢!" {
		t.Errorf("accessible screen %q", got)
	}
}

func TestAccessibleTerminalSeparatesScreenAndScrollback(t *testing.T) {
	r := replicaOf(t, 20, 5, "earlier\r\na\r\nb\r\nc\r\nd\r\ncurrent")
	ax := accesstest.New()
	size := image.Pt(200, 80)
	gtx := ax.Begin(layout.Context{Constraints: layout.Exact(size), Ops: new(op.Ops)})
	r.ReadableOutput().Register(gtx, OutputRegion{ID: "one", Size: size, Reveal: func(int64) {}})
	ax.End(t, gtx)
	history := ax.Find(t, "Retained scrollback", platform.RoleTerminal)
	screen := ax.Find(t, "Current screen", platform.RoleTerminal)
	if history.Parent == screen.Parent || history.Value != "earlier" || strings.Contains(screen.Value, "earlier") || !strings.Contains(screen.Value, "current") {
		t.Fatalf("wrong terminal regions: history %q screen %q", history.Value, screen.Value)
	}
}
