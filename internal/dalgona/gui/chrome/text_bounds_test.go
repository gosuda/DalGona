//go:build gui

package chrome

import (
	"bytes"
	"image"
	"strings"
	"testing"

	giofont "gioui.org/font"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestMessageHitRegionEndsBeforeTheNextAction(t *testing.T) {
	r := newRig(t)
	const label = "Waiting · 답변"
	for _, tracking := range []float32{0, theme.TrackingCaption, theme.TrackingBody} {
		dims, _ := r.frame(func(gtx layout.Context) layout.Dimensions {
			return PaintText(gtx, r.shaper, TextStyle{
				Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeSmall,
				Leading: theme.LeadingBody, Tracking: tracking, Color: theme.Day.Palette().Text,
			}, label)
		})
		names := 0
		for _, n := range r.router.AppendSemantics(nil) {
			if n.Desc.Label != label {
				continue
			}
			names++
			bounds := n.Desc.Bounds
			if bounds.Empty() || !bounds.In(image.Rectangle{Max: dims.Size}.Inset(-1)) || !bounds.Overlaps(image.Rectangle{Max: dims.Size}) {
				t.Errorf("tracking %g: spoken message at %v would cover controls beyond %v", tracking, bounds, dims.Size)
			}
		}
		if names != 1 {
			t.Fatalf("tracking %g: %d spoken copies of %q", tracking, names, label)
		}
	}
}

func captureLabel(t *testing.T, size image.Point, w layout.Widget) (*image.RGBA, layout.Dimensions) {
	t.Helper()
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: size}}
	FillRect(gtx, theme.Day.Palette().Canvas, image.Rectangle{Max: size})
	dims := w(gtx)
	return renderHeadless(t, size, gtx.Ops), dims
}

func TestTightAlignedTextKeepsAllItsInk(t *testing.T) {
	configureHeadlessTestEnv(t)
	r := newRig(t)
	p := theme.Day.Palette()
	for _, label := range []string{"HHHHHHHHHHHHHHHH", "אבגדהוזחטיכלמנס", "Status 123 אבג", strings.Repeat("י", 100)} {
		for _, tracking := range []float32{theme.TrackingCaption, theme.TrackingDisplay} {
			assertTightAlignment(t, r, label, TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeTitle, Tracking: tracking, Color: p.Text, MaxLines: 1})
		}
	}
}

func assertTightAlignment(t *testing.T, r *testRig, label string, st TextStyle) {
	t.Helper()
	draw := func(align text.Alignment) (*image.RGBA, layout.Dimensions) {
		st.Align = align
		return captureLabel(t, image.Pt(1400, 48), func(gtx layout.Context) layout.Dimensions {
			return DrawText(gtx, r.shaper, st, label)
		})
	}
	start, want := draw(text.Start)
	ink := tightInkBounds(start)
	if ink.Empty() || !ink.In(image.Rectangle{Max: want.Size}) || !ink.In(start.Bounds().Inset(1)) {
		t.Fatalf("%q: ink %v missing or outside tight size %v", label, ink, want.Size)
	}
	for _, align := range []text.Alignment{text.Middle, text.End} {
		got, dims := draw(align)
		if dims != want || !bytes.Equal(got.Pix, start.Pix) {
			t.Errorf("alignment %d cropped or shifted tight label %q at tracking %g: dimensions %v, want %v", align, label, st.Tracking, dims, want)
		}
	}
}

func tightInkBounds(img *image.RGBA) image.Rectangle {
	bounds := img.Bounds()
	bg := img.RGBAAt(bounds.Max.X-1, bounds.Max.Y-1)
	var box image.Rectangle
	for y := range bounds.Dy() {
		for x := range bounds.Dx() {
			if img.RGBAAt(x, y) != bg {
				box = box.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	return box
}

func TestBlankLinesKeepTheirHeightAndInk(t *testing.T) {
	configureHeadlessTestEnv(t)
	r := newRig(t)
	size := image.Pt(128, 180)
	st := TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeTitle, Leading: theme.LeadingBody, Color: theme.Day.Palette().Text}
	face := giofont.Font{Typeface: st.Face, Weight: platform.FontWeight(st.Weight)}
	for _, label := range []string{"\nH", "\n\nH", "H\n", "H\n\n"} {
		reference, want := captureLabel(t, size, func(gtx layout.Context) layout.Dimensions {
			return widget.Label{LineHeightScale: st.Leading}.Layout(gtx, r.shaper, face, unit.Sp(st.Size), label, Material(gtx, st.Color))
		})
		ink := tightInkBounds(reference)
		for _, tracking := range []float32{0, theme.TrackingCaption} {
			st.Tracking = tracking
			painted, got := captureLabel(t, size, func(gtx layout.Context) layout.Dimensions {
				return DrawText(gtx, r.shaper, st, label)
			})
			if ink.Empty() || got.Size.Y != want.Size.Y || got.Baseline != want.Baseline || tightInkBounds(painted) != ink {
				t.Errorf("%q tracking %g: layout %v ink %v, native layout %v ink %v", label, tracking, got, tightInkBounds(painted), want, ink)
			}
		}
	}
}
