//go:build gui

package shell

import (
	"image"
	"testing"
	"time"

	"gioui.org/io/key"
	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func overlayAlphaSum(t *testing.T, h *harness, v *state.View) int {
	t.Helper()
	img := sidebarPixels(t, h, func(gtx layout.Context) layout.Dimensions {
		h.shell.overlay(gtx, h.shell.prepare(Frame{Theme: h.theme, View: v, Still: !h.moving}))
		return layout.Dimensions{Size: gtx.Constraints.Max}
	})
	sum := 0
	for i := 3; i < len(img.Pix); i += 4 {
		sum += int(img.Pix[i])
	}
	return sum
}

func openPointerOverlay(t *testing.T, h *harness, v *state.View, name string) {
	t.Helper()
	switch name {
	case "palette":
		h.click(v, paletteButtonLabel)
		if !h.shell.palette.open {
			t.Fatal("palette trigger button did not open the command palette")
		}
	default:
		h.click(v, "Approval Ask")
		if !h.shell.panel.showing(statusRoute) {
			t.Fatal("band Approval Ask button did not open the status panel")
		}
	}
}

func openSandboxPointer(t *testing.T) (*harness, *state.View) {
	t.Helper()
	h := newHarness(t)
	h.ax = accesstest.New()
	h.size = image.Pt(1280, 1600)
	h.moving = true
	key0 := state.ThreadKey{Endpoint: local, Thread: "thread-0"}
	v := menuView(key0, "")
	h.settle(v)
	h.click(v, "Thread 0")
	h.click(v, appMenuLabel)
	h.clickAt(menuItem(h, "Sandbox").Bounds)
	h.frame(v)
	if !h.shell.panel.showing(sandboxRoute) {
		t.Fatal("application menu Sandbox entry did not open the sandbox panel")
	}
	return h, v
}

func dismissByScrim(h *harness, v *state.View) {
	h.clickAt(image.Rect(10, 10, 20, 20))
	h.frame(v)
}

func TestDismissedOverlayLeavesNoPaintOrInput(t *testing.T) {
	for _, name := range []string{statusRoute, sandboxRoute, "palette"} {
		t.Run(name, func(t *testing.T) {
			checkOverlayDismissal(t, name)
		})
	}
}

func checkOverlayDismissal(t *testing.T, name string) {
	t.Helper()
	var h *harness
	var v *state.View
	if name == sandboxRoute {
		h, v = openSandboxPointer(t)
	} else {
		snap, _ := bandSnapshot(nil, []string{"low", "medium"}, nil)
		h, v = openBand(t, snap, image.Pt(1280, 800))
		h.moving = true
		h.settle(v)
		openPointerOverlay(t, h, v, name)
	}
	h.frame(v)
	if !h.woke {
		t.Fatal("pointer-opened overlay did not animate entrance")
	}
	h.now = h.now.Add(theme.MotionEnter + time.Millisecond)
	h.settle(v)
	if overlayAlphaSum(t, h, v) == 0 {
		t.Fatal("settled overlay painted nothing")
	}
	h.press(v, key.NameEscape, 0)
	if h.shell.modal() {
		t.Fatal("dismissed overlay retained modal input")
	}
	if sum := overlayAlphaSum(t, h, v); sum != 0 {
		t.Fatalf("Escape dismissal kept %d alpha of paint, want immediate stop at zero", sum)
	}
	if name == sandboxRoute {
		h.click(v, appMenuLabel)
		_ = menuItem(h, "Sandbox")
		return
	}
	h.click(v, "Approval Ask")
	if !h.shell.panel.showing(statusRoute) {
		t.Fatal("dismissed overlay intercepted the band click")
	}
}

func openSettledScrimOverlay(t *testing.T, name string) (*harness, *state.View) {
	t.Helper()
	snap, _ := bandSnapshot(nil, []string{"low", "medium"}, nil)
	h, v := openBand(t, snap, image.Pt(1280, 800))
	h.moving = true
	h.settle(v)
	openPointerOverlay(t, h, v, name)
	h.now = h.now.Add(theme.MotionEnter + time.Millisecond)
	h.settle(v)
	if overlayAlphaSum(t, h, v) == 0 {
		t.Fatal("settled overlay painted nothing")
	}
	return h, v
}

func dismissScrimAndRequireReleased(t *testing.T, h *harness, v *state.View) {
	t.Helper()
	dismissByScrim(h, v)
	if h.shell.modal() {
		t.Fatal("pointer scrim dismissal retained modal input during exit paint")
	}
}

func requireScrimExitPaint(t *testing.T, h *harness, v *state.View) {
	t.Helper()
	if overlayAlphaSum(t, h, v) == 0 {
		t.Fatal("pointer scrim dismissal dropped exit paint before input release was observable")
	}
}

func checkPaletteScrimRelease(t *testing.T, h *harness, v *state.View) {
	t.Helper()
	h.settle(v)
	if !h.focused(&h.shell.palette.trigger) {
		t.Fatal("palette dismissal did not return focus to its trigger during exit paint")
	}
	requireScrimExitPaint(t, h, v)
	h.click(v, "Approval Ask")
	if !h.shell.panel.showing(statusRoute) {
		t.Fatal("band click during palette exit paint did not reach the band")
	}
}

func checkStatusScrimRelease(t *testing.T, h *harness, v *state.View) {
	t.Helper()
	if _, ok := h.button(closeLabel); ok {
		t.Fatal("dismissed status card retained Close semantics during exit paint")
	}
	requireScrimExitPaint(t, h, v)
	h.click(v, paletteButtonLabel)
	if !h.shell.palette.open {
		t.Fatal("palette trigger during status exit paint did not reach the trigger")
	}
}

func TestPointerScrimDismissalReleasesInputAndSemanticsDuringExitPaint(t *testing.T) {
	for _, name := range []string{"palette", statusRoute} {
		t.Run(name, func(t *testing.T) {
			h, v := openSettledScrimOverlay(t, name)
			dismissScrimAndRequireReleased(t, h, v)
			if name == "palette" {
				checkPaletteScrimRelease(t, h, v)
			} else {
				checkStatusScrimRelease(t, h, v)
			}
		})
	}
}

func TestPointerScrimExitPaintDeclinesToZeroWithinMotionQuick(t *testing.T) {
	for _, name := range []string{"palette", statusRoute} {
		t.Run(name, func(t *testing.T) {
			snap, _ := bandSnapshot(nil, []string{"low", "medium"}, nil)
			h, v := openBand(t, snap, image.Pt(1280, 800))
			h.moving = true
			h.settle(v)
			openPointerOverlay(t, h, v, name)
			h.now = h.now.Add(theme.MotionEnter + time.Millisecond)
			h.settle(v)
			settled := overlayAlphaSum(t, h, v)
			if settled == 0 {
				t.Fatal("settled overlay painted nothing")
			}
			dismissByScrim(h, v)
			if got := overlayAlphaSum(t, h, v); got == 0 {
				t.Fatal("pointer scrim dismissal dropped exit paint on the dismissal frame")
			}
			h.now = h.now.Add(30 * time.Millisecond)
			h.frame(v)
			if got := overlayAlphaSum(t, h, v); got == 0 || got >= settled {
				t.Fatalf("mid-exit paint %d alpha, want strictly between 0 and settled %d", got, settled)
			}
			h.now = h.now.Add(theme.MotionQuick)
			h.frame(v)
			if got := overlayAlphaSum(t, h, v); got != 0 {
				t.Fatalf("exit paint %d alpha at the MotionQuick deadline, want 0", got)
			}
			assertQuiescentFrames(t, h, v, "settled pointer scrim dismissal")
		})
	}
}

func TestPointerReopenDuringExitResumesFromDisplayedProgress(t *testing.T) {
	snap, _ := bandSnapshot(nil, []string{"low", "medium"}, nil)
	h, v := openBand(t, snap, image.Pt(1280, 800))
	h.moving = true
	h.settle(v)
	openPointerOverlay(t, h, v, "palette")
	h.now = h.now.Add(theme.MotionEnter + time.Millisecond)
	h.settle(v)
	settled := overlayAlphaSum(t, h, v)
	if settled == 0 {
		t.Fatal("settled palette painted nothing")
	}
	dismissByScrim(h, v)
	if h.shell.palette.open {
		t.Fatal("palette scrim dismissal retained the open palette during exit paint")
	}
	h.now = h.now.Add(30 * time.Millisecond)
	h.frame(v)
	displayed := overlayAlphaSum(t, h, v)
	if displayed == 0 || displayed >= settled {
		t.Fatalf("mid-exit paint %d alpha, want strictly between 0 and settled %d", displayed, settled)
	}
	h.click(v, paletteButtonLabel)
	if !h.shell.palette.open {
		t.Fatal("palette trigger during exit paint did not reopen the palette")
	}
	got := overlayAlphaSum(t, h, v)
	if got >= settled || got < displayed/2 {
		t.Fatalf("reopen paint %d alpha, want resumed from displayed %d and below settled %d", got, displayed, settled)
	}
	h.now = h.now.Add(theme.MotionEnter)
	h.settle(v)
	if overlayAlphaSum(t, h, v) == 0 {
		t.Fatal("reopened palette painted nothing after settling")
	}
	assertQuiescentFrames(t, h, v, "reopened palette")
}

func TestReducedMotionPointerScrimDismissalStopsPaintImmediately(t *testing.T) {
	for _, name := range []string{"palette", statusRoute} {
		t.Run(name, func(t *testing.T) {
			snap, _ := bandSnapshot(nil, []string{"low", "medium"}, nil)
			h, v := openBand(t, snap, image.Pt(1280, 800))
			h.settle(v)
			openPointerOverlay(t, h, v, name)
			h.settle(v)
			if overlayAlphaSum(t, h, v) == 0 {
				t.Fatal("settled overlay painted nothing under reduced motion")
			}
			dismissByScrim(h, v)
			if h.shell.modal() {
				t.Fatal("reduced motion dismissal retained modal input")
			}
			if got := overlayAlphaSum(t, h, v); got != 0 {
				t.Fatalf("reduced motion dismissal kept %d alpha of paint, want immediate stop at zero", got)
			}
			assertQuiescentFrames(t, h, v, "reduced motion dismissal")
		})
	}
}
