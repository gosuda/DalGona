//go:build gui

package panel

import (
	"image"
	"math"
	"testing"

	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/record"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type motionRig struct {
	rec     *record.Recorder
	frame   Frame
	env     shell.Env
	content Content
}

func newMotionRig(t *testing.T, h *harness, size image.Point) *motionRig {
	t.Helper()
	ink := theme.Night.Palette().Text
	rig := &motionRig{rec: record.New(t, size, 1, 1), env: h.env()}
	rig.rec.Now = h.now
	rig.content = Content{
		Title: "Keys",
		Rows:  1,
		Row: func(gtx layout.Context, _ int) layout.Dimensions {
			chrome.FillRect(gtx, ink, image.Rectangle{Max: gtx.Constraints.Max})
			return layout.Dimensions{Size: gtx.Constraints.Max}
		},
	}
	rig.frame.Reset()
	return rig
}

func (r *motionRig) render(t *testing.T) *image.RGBA {
	t.Helper()
	gtx := r.rec.Begin()
	r.frame.Layout(gtx, r.env, r.content)
	r.rec.End()
	img, err := r.rec.Capture()
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func (r *motionRig) wakes() bool {
	_, woke := r.rec.Router.WakeupTime()
	return woke
}

func scrimCornerAlpha(img *image.RGBA) uint8 {
	return img.RGBAAt(8, 8).A
}

func centerBandAlphas(img *image.RGBA) (uint8, uint8) {
	cx, cy := img.Bounds().Dx()/2, img.Bounds().Dy()/2
	lo, hi := uint8(255), uint8(0)
	for y := cy - 10; y < cy+10; y++ {
		for x := cx - 10; x < cx+10; x++ {
			a := img.RGBAAt(x, y).A
			lo, hi = min(lo, a), max(hi, a)
		}
	}
	return lo, hi
}

func requireFullEntryPaint(t *testing.T, img *image.RGBA) {
	t.Helper()
	if a, want := scrimCornerAlpha(img), chrome.ScrimFill(theme.Night, false).A; a != want {
		t.Fatalf("entry frame scrim alpha = %d, want %d", a, want)
	}
	if lo, hi := centerBandAlphas(img); lo != 255 || hi != 255 {
		t.Fatalf("entry frame card alpha range %d..%d, want 255", lo, hi)
	}
}

func requireNoEntryPaint(t *testing.T, img *image.RGBA) {
	t.Helper()
	corner := scrimCornerAlpha(img)
	_, hi := centerBandAlphas(img)
	if corner != 0 || hi != 0 {
		t.Fatalf("entry onset paint scrim/card alpha = %d/%d, want 0", corner, hi)
	}
}

func requirePartialEntryPaint(t *testing.T, img *image.RGBA, full uint8) {
	t.Helper()
	corner := scrimCornerAlpha(img)
	lo, hi := centerBandAlphas(img)
	if corner == 0 || corner >= full {
		t.Fatalf("mid entry scrim alpha = %d, want between 0 and %d", corner, full)
	}
	if lo == 0 || hi == 255 {
		t.Fatalf("mid entry card alpha range %d..%d, want strictly between 0 and 255", lo, hi)
	}
	if drift := math.Abs(float64(corner)/float64(full) - float64(hi)/255); drift > 0.12 {
		t.Fatalf("scrim and card entry progress diverged by %f", drift)
	}
}

func TestFramePointerEntryFadesScrimAndCardTogether(t *testing.T) {
	h := newHarness(t)
	rig := newMotionRig(t, h, image.Pt(1280, 800))
	full := chrome.ScrimFill(theme.Night, false).A
	requireNoEntryPaint(t, rig.render(t))
	rig.rec.Now = rig.rec.Now.Add(theme.MotionEnter / 2)
	requirePartialEntryPaint(t, rig.render(t), full)
	rig.rec.Now = rig.rec.Now.Add(theme.MotionEnter)
	requireFullEntryPaint(t, rig.render(t))
}

func TestFrameReducedMotionEntryPaintsAtFullOpacityImmediately(t *testing.T) {
	h := newHarness(t)
	rig := newMotionRig(t, h, image.Pt(1280, 800))
	rig.env.Still = true
	start := rig.rec.Now
	requireFullEntryPaint(t, rig.render(t))
	due, woke := rig.rec.Router.WakeupTime()
	if woke && due.After(start) {
		t.Fatalf("reduced motion entry scheduled a timed wakeup at %v, want none after %v", due, start)
	}
	for i := range 4 {
		rig.render(t)
		if rig.wakes() {
			t.Fatalf("reduced motion entry requested an animation frame on settle frame %d", i)
		}
	}
	rig.rec.Now = start.Add(theme.MotionEnter)
	requireFullEntryPaint(t, rig.render(t))
	if rig.wakes() {
		t.Fatal("reduced motion entry requested an animation frame at the enter deadline")
	}
	rig.frame.Reset()
	requireFullEntryPaint(t, rig.render(t))
	if rig.wakes() {
		t.Fatal("reduced motion entry requested an animation frame after reset")
	}
}

func TestFrameOpaqueScrimStaysOpaqueThroughEntry(t *testing.T) {
	h := newHarness(t)
	rig := newMotionRig(t, h, image.Pt(1280, 800))
	rig.env.Opaque = true
	want := chrome.ScrimFill(theme.Night, true).A
	if a := scrimCornerAlpha(rig.render(t)); a != want {
		t.Fatalf("opaque scrim first entry frame alpha = %d, want %d", a, want)
	}
	rig.rec.Now = rig.rec.Now.Add(theme.MotionEnter / 2)
	if a := scrimCornerAlpha(rig.render(t)); a != want {
		t.Fatalf("opaque scrim mid entry frame alpha = %d, want %d", a, want)
	}
}

func TestDockedFramePaintsSurfaceImmediatelyWithoutScrim(t *testing.T) {
	h := newHarness(t)
	h.docked = true
	rig := newMotionRig(t, h, image.Pt(440, 800))
	img := rig.render(t)
	if corner := img.RGBAAt(8, 8); !record.BorderColorMatches(corner, theme.Night.Palette().Surface) {
		t.Fatalf("docked first frame corner = %v, want surface %v with no scrim wash", corner, theme.Night.Palette().Surface)
	}
	if lo, hi := centerBandAlphas(img); lo != 255 || hi != 255 {
		t.Fatalf("docked first frame body alpha range %d..%d, want 255", lo, hi)
	}
	if rig.wakes() {
		t.Fatal("docked frame requested an enter animation frame")
	}
}
