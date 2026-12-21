//go:build gui

package chrome

import (
	"bytes"
	"fmt"
	"image"
	"strings"
	"testing"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/text"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestLabelsWrapAtTheirPaintedMeasure(t *testing.T) {
	configureHeadlessTestEnv(t)
	r := newRig(t)
	for _, scale := range []float32{1, 1.5, 2} {
		for _, size := range []theme.Sp{theme.SizeCaption, theme.SizeTitle} {
			t.Run(fmt.Sprintf("%gsp/%gx", size, scale), func(t *testing.T) {
				checkTrackedLabel(t, r, size, scale)
			})
		}
	}
}

func checkTrackedLabel(t *testing.T, r *testRig, size theme.Sp, scale float32) {
	t.Helper()
	const label = "HHHHHHHHHH HHHHHHHHHH"
	p := theme.Day.Palette()
	style := TextStyle{Face: platform.TitleFace, Weight: theme.WeightTitle, Size: size, Tracking: TrackingFor(size), Color: p.Text}
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: scale}}
	gtx.Constraints.Max = image.Pt(1500, 200)
	full := PaintText(gtx, r.shaper, style, label).Size.X
	gtx.Reset()
	cell := image.Pt(full+12, 200)
	page := image.Pt(cell.X*7, cell.Y)
	FillRect(gtx, p.Canvas, image.Rectangle{Max: page})
	for i := range 7 {
		gtx.Constraints.Max.X = full - 3 + i
		at := op.Offset(image.Pt(cell.X*i, 0)).Push(gtx.Ops)
		DrawText(gtx, r.shaper, style, label)
		at.Pop()
	}
	img := renderHeadless(t, page, gtx.Ops)
	for i := range 7 {
		bounds := image.Rectangle{Max: cell}.Add(image.Pt(cell.X*i, 0))
		lines := paintedLineTops(img, bounds)
		want := 1
		if i < 3 {
			want = 2
		}
		if len(lines) != want {
			t.Errorf("width %d, unbroken measure %d: %d painted rows, want %d", full-3+i, full, len(lines), want)
		}
	}
}

func TestProseLineLimitsPreserveSpokenText(t *testing.T) {
	r := newRig(t)
	for _, tc := range []struct {
		text string
		rows int
	}{
		{strings.Repeat("i", 75), 1},
		{strings.Repeat("i", 76), 2},
		{strings.Repeat("i\u0301", 75), 1},
		{strings.Repeat("i\u0301", 76), 2},
		{strings.Repeat("W", 64), 2},
	} {
		checkProseMeasure(t, r, tc.text, tc.rows)
	}
}

func checkProseMeasure(t *testing.T, r *testRig, txt string, want int) {
	t.Helper()
	r.size = image.Pt(1500, 180)
	st := TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeBody, Leading: theme.LeadingBody, Color: theme.Day.Palette().Text}
	layoutLabel := func(label string) layout.Widget {
		return func(gtx layout.Context) layout.Dimensions { return DrawText(gtx, r.shaper, st, label) }
	}
	one, _ := r.frame(layoutLabel("i"))
	dims, _ := r.frame(layoutLabel(txt))
	if (dims.Size.Y > one.Size.Y) != (want > 1) || dims.Size.X > 40*int(theme.SizeBody) {
		t.Errorf("%q at %v, want %d lines within 40 em, single-line height %d", txt, dims.Size, want, one.Size.Y)
	}
	for _, node := range r.router.AppendSemantics(nil) {
		if node.Desc.Label == txt {
			return
		}
	}
	t.Errorf("spoken text changed at a visual line break in %q", txt)
}

func TestWordAtTheEdgeDoesNotCreateABlankLine(t *testing.T) {
	r := newRig(t)
	style := TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeBody, Leading: theme.LeadingBody, Tracking: theme.TrackingBody, Color: theme.Day.Palette().Text}
	measure := func(label string, width int) image.Point {
		r.size.X = width
		dims, _ := r.frame(func(gtx layout.Context) layout.Dimensions { return PaintText(gtx, r.shaper, style, label) })
		return dims.Size
	}
	for _, word := range []string{"Waiting", "요청사항", "i\u0301i\u0301i\u0301"} {
		width := measure(word, 480).X
		want := measure(word+"\n"+word, 480)
		for margin := range 4 {
			got := measure(word+" "+word, width+margin)
			if got != want {
				t.Errorf("%q plus %d spare pixels wrapped to %v, want %v", word, margin, got, want)
			}
		}
	}
}

func TestKoreanWordsMoveTogetherWhenTheyFit(t *testing.T) {
	r := newRig(t)
	st := TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeBody, Leading: theme.LeadingBody, Color: theme.Day.Palette().Text}
	measure := func(txt string) image.Point {
		dims, _ := r.frame(func(gtx layout.Context) layout.Dimensions { return DrawText(gtx, r.shaper, st, txt) })
		return dims.Size
	}
	want := measure("작업\n완료됨")
	r.size.X = measure("작업 완").X
	if got := measure("작업 완료됨"); got != want {
		t.Fatalf("Korean word split across lines at %dpx: %v, want %v", r.size.X, got, want)
	}
}

func TestCodeWrapPreservesSourceWhitespace(t *testing.T) {
	configureHeadlessTestEnv(t)
	r := newRig(t)
	st := TextStyle{Face: platform.CodeFace, Weight: theme.WeightText, Size: theme.SizeBody, Leading: theme.LeadingCode, Color: theme.Day.Palette().Text, Wrap: text.WrapHeuristically}
	page := image.Pt(500, 160)
	draw := func(label string, width int) (*image.RGBA, layout.Dimensions) {
		return captureLabel(t, page, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Max.X = width
			return PaintText(gtx, r.shaper, st, label)
		})
	}
	for _, tc := range []struct{ first, rest string }{
		{"run --name \"alpha   ", "         beta\""},
		{"run \"alpha\t", "\tbeta\""},
		{"    run \"alpha   ", "         beta\""},
		{"run --name \"alpha   ", "         beta\"\n      done"},
	} {
		_, line := draw(tc.first, page.X)
		want, dims := draw(tc.first+"\n"+tc.rest, page.X)
		got, measured := draw(tc.first+tc.rest, line.Size.X)
		if dims.Size.Y <= line.Size.Y || measured != dims || !bytes.Equal(got.Pix, want.Pix) {
			t.Errorf("code %q at %dpx lost whitespace: layout %v, explicit break %v", tc.first+tc.rest, line.Size.X, measured, dims)
		}
	}
}
