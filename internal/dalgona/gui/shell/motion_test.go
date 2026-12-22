//go:build gui

package shell

import (
	"image"
	"testing"
	"time"

	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"

	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func motionHarness(t *testing.T, moving bool, turn state.TurnView) (*harness, *state.View) {
	h := newHarness(t)
	h.moving = moving
	key := state.ThreadKey{Endpoint: local, Thread: "thread-0"}
	snap := connectedView(manyRows(2)...)
	tv := openThread(key, "Thread 0", turn)
	tv.ActiveTurn = turn.ID
	snap.Threads = []*state.ThreadView{tv}
	v := snap.View()
	h.settle(v)
	h.click(v, "Thread 0")
	for range 4 {
		h.frame(v)
	}
	return h, v
}

func TestLiveHeaderKeepsElapsedFieldClearOfControls(t *testing.T) {
	const start = 1_799_999_990
	h, v := motionHarness(t, false, state.TurnView{ID: "t1", Status: "inProgress", StartedAt: start})
	h.size = image.Pt(320, 320)
	h.metric.PxPerSp = 2
	gtx := layout.Context{Ops: new(op.Ops), Metric: h.metric, Constraints: layout.Constraints{Max: h.size}}
	st := chrome.TextStyle{Face: platform.TitleFace, Weight: theme.WeightControl, Size: theme.SizeCaption, Leading: theme.LeadingTight, MaxLines: 1}
	reserve := chrome.PaintText(gtx, h.shell.shaper, st, "0000000").Size.X
	st.Tracking = theme.TrackingTitle
	titleWidth := chrome.PaintText(gtx, h.shell.shaper, st, "Thread 0").Size.X
	var first image.Rectangle
	for _, tc := range []struct {
		seconds int64
		label   string
	}{{9, "9s"}, {3599, "59m 59s"}, {3600, "1h 00m"}} {
		h.now = time.Unix(start+tc.seconds, 0)
		h.frame(v)
		clock := h.region(tc.label)
		requireLiveHeaderTitleClearance(t, h, titleWidth)
		if clock.Dx() < reserve || !clock.In(image.Rect(0, 0, 320, 80)) || clock.Overlaps(h.region("Model")) || clock.Overlaps(headerStatusBounds(t, h)) {
			t.Fatalf("%q clock %v needs %d pixels clear of controls", tc.label, clock, reserve)
		}
		if !first.Empty() && first != clock {
			t.Fatalf("clock moved from %v to %v", first, clock)
		}
		first = clock
	}
}

func requireLiveHeaderTitleClearance(t *testing.T, h *harness, titleWidth int) {
	t.Helper()
	title, status := h.region("Thread 0"), headerStatusBounds(t, h)
	if title.Empty() || title.Max.X+int(theme.Space2) > status.Min.X || title.Dx() < titleWidth {
		t.Fatalf("title %v needs readable space before Status %v", title, status)
	}
}

func TestWorkingTagRequestsFramesOnlyWhileMotionIsAllowed(t *testing.T) {
	running := state.TurnView{ID: "t1", Status: "inProgress", StartedAt: 1_799_999_990}
	h, v := motionHarness(t, true, running)
	if !h.has("Working") {
		t.Fatalf("no Working tag: %v", h.labels())
	}
	for i := range 3 {
		h.frame(v)
		if !h.animating() {
			t.Fatalf("frame %d of a running turn with motion allowed requested no next frame", i)
		}
	}
	still, sv := motionHarness(t, false, running)
	if !still.has("Working") {
		t.Fatalf("no Working tag under reduced motion: %v", still.labels())
	}
	still.frame(sv)
	if still.animating() {
		t.Error("reduced motion still requests animation frames for a running turn")
	}
}

func TestAnInactiveWindowKeepsOnlyTheOncePerSecondElapsedTick(t *testing.T) {
	running := state.TurnView{ID: "t1", Status: "inProgress", StartedAt: 1_799_999_990}
	h, v := motionHarness(t, true, running)
	h.inactive = true
	for i := range 3 {
		h.frame(v)
		if !h.has("Working") {
			t.Fatalf("no Working tag in an inactive window: %v", h.labels())
		}
		if h.animating() {
			t.Fatalf("frame %d of an inactive window requested an immediate next frame", i)
		}
		if want := h.now.Add(time.Second); !h.woke || !h.wake.Equal(want) {
			t.Fatalf("frame %d of an inactive window scheduled woke=%v at %v, want one frame at %v", i, h.woke, h.wake, want)
		}
	}
	h.inactive = false
	h.frame(v)
	if !h.animating() {
		t.Error("a window that became active again did not resume the breathing dot")
	}
}

func TestReducedMotionKeepsElapsedTextTicking(t *testing.T) {
	running := state.TurnView{ID: "t1", Status: "inProgress", StartedAt: 1_799_999_990}
	h, v := motionHarness(t, false, running)
	for i, want := range []string{"10s", "11s", "12s"} {
		h.inactive = i == 1
		h.now = time.Unix(1_800_000_000+int64(i), 0)
		h.frame(v)
		if !h.woke || !h.wake.Equal(h.now.Add(time.Second)) {
			t.Errorf("reduced motion clock scheduled %v, want one second after %v", h.wake, h.now)
		}
		if !h.has(want) {
			t.Fatalf("missing elapsed %q in %v", want, h.labels())
		}
	}
}

func TestWorkingTagSchedulesAtMostOneBreathFramePer84ms(t *testing.T) {
	running := state.TurnView{ID: "t1", Status: "inProgress", StartedAt: 1_799_999_990}
	h, v := motionHarness(t, true, running)
	for i := range 3 {
		h.frame(v)
		delay := h.wake.Sub(h.now)
		if !h.woke || delay < 84*time.Millisecond || delay >= time.Second {
			t.Fatalf("frame %d: woke=%v, delay=%v, want an animation wake in [84ms, 1s)", i, h.woke, delay)
		}
	}
}

func TestLiveTagRetryTicksOncePerSecondWithoutMotion(t *testing.T) {
	start := time.Unix(1_800_000_000, 0)
	running := state.TurnView{ID: "t1", Status: "inProgress", RetryWaitAt: start, RetryWait: 76 * time.Second}
	h, v := motionHarness(t, false, running)
	for i, want := range []string{"retrying in 1m 15s", "retrying in 1m 14s"} {
		h.moving, h.inactive = i == 1, i == 1
		h.now = start.Add(time.Duration(i) * time.Second)
		h.frame(v)
		if !h.woke || !h.wake.Equal(h.now.Add(time.Second)) || !h.has(want) {
			t.Fatalf("frame %d: woke=%v delay=%v labels=%v, want 1s and %q", i, h.woke, h.wake.Sub(h.now), h.labels(), want)
		}
	}
}

func TestPointerOpenedPaletteSamplesEnterProgressBeforeSettling(t *testing.T) {
	snap, _ := bandSnapshot(nil, []string{"low", "medium"}, nil)
	h, v := openBand(t, snap, image.Pt(1280, 800))
	h.moving = true
	h.settle(v)
	h.click(v, paletteButtonLabel)
	if !h.shell.palette.open {
		t.Fatal("palette did not open")
	}
	h.frame(v)
	if !h.woke {
		t.Fatal("opening frame did not request the next palette animation frame")
	}
	h.now = h.now.Add(30 * time.Millisecond)
	h.frame(v)
	mid := overlayAlphaSum(t, h, v)
	if mid == 0 {
		t.Fatal("palette overlay was still transparent 30ms after opening")
	}
	h.now = h.now.Add(theme.MotionEnter)
	h.frame(v)
	settled := overlayAlphaSum(t, h, v)
	if settled == 0 {
		t.Fatal("settled palette overlay is transparent")
	}
	if mid >= settled {
		t.Fatalf("palette overlay alpha did not progress before settling: mid=%v settled=%v", mid, settled)
	}
	assertQuiescentFrames(t, h, v, "settled pointer-opened palette")
}

func switchConfirmationFixture(t *testing.T) (*harness, *state.View, state.ThreadKey) {
	t.Helper()
	snap, _ := waitingRouteSnapshot(1, "initial")
	from := addRequestThread(&snap, snap.Endpoints[0].Link, "draft", "Here")
	k := state.DraftKey{Window: testWindow, Endpoint: local, Thread: from.Key.Thread}
	snap.FollowUps = map[state.DraftKey][]state.FollowUp{k: {{ID: 1, Text: "Keep this"}}}
	h := newHarness(t)
	h.moving = true
	h.shell.Adopt(from.Key)
	v := snap.View()
	h.settle(v)
	return h, v, from.Key
}

func requireOverlaySettledOnFirstPaint(t *testing.T, h *harness, v *state.View, label string) {
	t.Helper()
	first := overlayAlphaSum(t, h, v)
	h.now = h.now.Add(theme.MotionEnter)
	h.frame(v)
	settled := overlayAlphaSum(t, h, v)
	if first == 0 || first != settled {
		t.Fatalf("%s was not settled on first paint: first=%v settled=%v", label, first, settled)
	}
	assertQuiescentFrames(t, h, v, "settled "+label)
}

func requireSwitchEnterProgress(t *testing.T, h *harness, v *state.View, label string) {
	t.Helper()
	h.now = h.now.Add(30 * time.Millisecond)
	h.frame(v)
	mid := overlayAlphaSum(t, h, v)
	h.now = h.now.Add(theme.MotionEnter)
	h.frame(v)
	settled := overlayAlphaSum(t, h, v)
	if mid == 0 || mid >= settled {
		t.Fatalf("%s did not progress before settling: mid=%v settled=%v", label, mid, settled)
	}
	assertQuiescentFrames(t, h, v, "settled "+label)
}

func requireFirstFrameEnterProgress(t *testing.T, h *harness, v *state.View, label string) {
	t.Helper()
	first := overlayAlphaSum(t, h, v)
	h.now = h.now.Add(30 * time.Millisecond)
	h.frame(v)
	mid := overlayAlphaSum(t, h, v)
	h.now = h.now.Add(theme.MotionEnter)
	h.frame(v)
	settled := overlayAlphaSum(t, h, v)
	if first >= mid || mid >= settled {
		t.Fatalf("%s did not progress from first frame before settling: first=%v mid=%v settled=%v", label, first, mid, settled)
	}
	assertQuiescentFrames(t, h, v, "settled "+label)
}

func TestKeyboardSwitchConfirmationIsSettledOnFirstPaint(t *testing.T) {
	h, v, _ := switchConfirmationFixture(t)
	h.press(v, "A", key.ModShortcut|key.ModShift)
	if !h.has(discardLabel) {
		t.Fatalf("keyboard next-request switch did not ask to discard: %v", h.labels())
	}
	requireOverlaySettledOnFirstPaint(t, h, v, "keyboard switch confirmation")
}

func TestCloseConfirmationWithoutPointerOriginIsSettledOnFirstPaint(t *testing.T) {
	h := newHarness(t)
	h.moving = true
	v := pendingView()
	h.settle(v)
	if !h.shell.Closing(v, CloseScope{}) {
		t.Fatal("close with pending decisions did not ask")
	}
	h.frame(v)
	if !h.has("Close with pending decisions?") {
		t.Fatalf("close confirmation did not paint: %v", h.labels())
	}
	first := overlayAlphaSum(t, h, v)
	h.now = h.now.Add(theme.MotionEnter)
	h.frame(v)
	settled := overlayAlphaSum(t, h, v)
	if first == 0 || first != settled {
		t.Fatalf("close confirmation without pointer origin was not settled on first paint: first=%v settled=%v", first, settled)
	}
	assertQuiescentFrames(t, h, v, "settled close confirmation")
}

func TestPointerSwitchConfirmationSamplesEnterProgressBeforeSettling(t *testing.T) {
	for _, trigger := range []string{nextRequestLabel, "Deploy"} {
		t.Run(trigger, func(t *testing.T) {
			h, v, _ := switchConfirmationFixture(t)
			h.click(v, trigger)
			if !h.has(discardLabel) {
				t.Fatalf("pointer switch did not ask to discard: %v", h.labels())
			}
			requireSwitchEnterProgress(t, h, v, "pointer switch confirmation")
		})
	}
}

func dismissPointerSwitchConfirmation(t *testing.T, h *harness, v *state.View, from state.ThreadKey) {
	t.Helper()
	h.click(v, nextRequestLabel)
	if !h.has(discardLabel) {
		t.Fatalf("pointer next-request switch did not ask to discard: %v", h.labels())
	}
	h.now = h.now.Add(theme.MotionEnter)
	h.frame(v)
	h.take()
	h.press(v, key.NameEscape, 0)
	h.settle(v)
	if h.has(discardLabel) {
		t.Fatalf("escape did not dismiss pointer switch confirmation: %v", h.labels())
	}
	if got := h.shell.Open(); got != from {
		t.Fatalf("dismissing pointer switch confirmation changed open thread: got %v, want %v", got, from)
	}
	if got := h.take(); len(got) != 0 {
		t.Fatalf("dismissing the confirmation emitted intents %v: the queued follow-up must remain until a confirmed discard", got)
	}
}

func activateFocusedNextRequest(t *testing.T, h *harness, v *state.View, name key.Name) {
	t.Helper()
	h.focus(v, h.shell.nextRequest.click)
	if !h.focused(h.shell.nextRequest.click) {
		t.Fatalf("next request control did not take focus for %v", name)
	}
	h.press(v, name, 0)
}

func TestKeyboardSwitchAfterPointerDismissalIsSettledOnFirstPaint(t *testing.T) {
	for _, tc := range []struct {
		name     string
		activate func(t *testing.T, h *harness, v *state.View)
	}{
		{
			name: "shortcut",
			activate: func(t *testing.T, h *harness, v *state.View) {
				h.press(v, "A", key.ModShortcut|key.ModShift)
			},
		},
		{
			name: "focused Return",
			activate: func(t *testing.T, h *harness, v *state.View) {
				activateFocusedNextRequest(t, h, v, key.NameReturn)
			},
		},
		{
			name: "focused Space",
			activate: func(t *testing.T, h *harness, v *state.View) {
				activateFocusedNextRequest(t, h, v, key.NameSpace)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, v, from := switchConfirmationFixture(t)
			dismissPointerSwitchConfirmation(t, h, v, from)
			tc.activate(t, h, v)
			if !h.has(discardLabel) {
				t.Fatalf("keyboard next-request switch after pointer dismissal did not ask to discard: %v", h.labels())
			}
			requireOverlaySettledOnFirstPaint(t, h, v, "keyboard switch confirmation after pointer dismissal")
			if got := h.shell.Open(); got != from {
				t.Fatalf("keyboard switch confirmation after pointer dismissal changed open thread: got %v, want %v", got, from)
			}
		})
	}
}

func TestKeyboardPaletteAfterPointerDismissalIsSettledOnFirstPaint(t *testing.T) {
	h, v := openSettledScrimOverlay(t, "palette")
	settled := overlayAlphaSum(t, h, v)
	if settled == 0 {
		t.Fatal("settled palette overlay is transparent")
	}
	dismissScrimAndRequireReleased(t, h, v)
	h.now = h.now.Add(30 * time.Millisecond)
	h.frame(v)
	mid := overlayAlphaSum(t, h, v)
	if mid == 0 || mid >= settled {
		t.Fatalf("palette overlay alpha did not progress on exit after pointer dismissal: mid-exit=%v settled=%v", mid, settled)
	}
	h.focus(v, &h.shell.palette.trigger)
	if !h.focused(&h.shell.palette.trigger) {
		t.Fatal("palette trigger did not take focus")
	}
	h.press(v, key.NameReturn, 0)
	if !h.shell.palette.open {
		t.Fatal("keyboard palette reopen after pointer dismissal did not open palette")
	}
	first := overlayAlphaSum(t, h, v)
	if first <= mid {
		t.Fatalf("keyboard palette reopen after pointer dismissal resumed the fading exit instead of painting settled: first=%v mid-exit=%v", first, mid)
	}
	h.now = h.now.Add(theme.MotionEnter)
	h.frame(v)
	if got := overlayAlphaSum(t, h, v); got <= mid {
		t.Fatalf("keyboard palette reopen after pointer dismissal stayed at or below mid-exit alpha: got=%v mid-exit=%v", got, mid)
	}
	assertQuiescentFrames(t, h, v, "settled keyboard palette reopen")
}

func TestPointerPaletteSandboxSamplesEnterProgressBeforeSettling(t *testing.T) {
	snap, _ := bandSnapshot(nil, []string{"low", "medium"}, nil)
	h, v := openBand(t, snap, image.Pt(1280, 800))
	h.moving = true
	h.settle(v)
	h.click(v, paletteButtonLabel)
	if !h.shell.palette.open {
		t.Fatal("palette did not open")
	}
	h.now = h.now.Add(theme.MotionEnter)
	h.frame(v)
	setPaletteQuery(t, h, v, "Sandbox")
	_ = h.take()
	h.click(v, "Sandbox")
	if h.shell.palette.open {
		t.Fatal("palette still open after clicking Sandbox row")
	}
	if !h.shell.panel.showing(sandboxRoute) {
		t.Fatal("palette Sandbox activation did not show the sandbox route")
	}
	if !h.has("Sandbox") || !h.has(closeLabel) {
		t.Fatalf("sandbox route did not show: %v", h.labels())
	}
	if _, ok := h.button("Sandbox"); ok {
		t.Fatalf("palette Sandbox activation left a Sandbox button: %v", h.labels())
	}
	requireFirstFrameEnterProgress(t, h, v, "pointer palette sandbox")
	if got := h.take(); len(got) != 0 {
		t.Fatalf("opening sandbox via pointer palette emitted intents %v", got)
	}
}

func TestPointerPaletteNextRequestSwitchSamplesEnterProgressBeforeSettling(t *testing.T) {
	h, v, from := switchConfirmationFixture(t)
	h.click(v, paletteButtonLabel)
	if !h.shell.palette.open {
		t.Fatal("palette did not open")
	}
	h.now = h.now.Add(theme.MotionEnter)
	h.frame(v)
	setPaletteQuery(t, h, v, nextRequestLabel)
	_ = h.take()
	h.click(v, nextRequestLabel)
	if h.shell.palette.open {
		t.Fatal("palette still open after clicking next-request row")
	}
	if !h.has(discardLabel) || !h.has(cancelLabel) {
		t.Fatalf("pointer palette next-request switch did not ask to discard: %v", h.labels())
	}
	if _, ok := h.button(nextRequestLabel); ok {
		t.Fatalf("pointer palette next-request switch left a next-request button: %v", h.labels())
	}
	if got := h.shell.Open(); got != from {
		t.Fatalf("pointer palette next-request switch changed open thread before confirmation: got %v, want %v", got, from)
	}
	requireFirstFrameEnterProgress(t, h, v, "pointer palette next-request switch confirmation")
	if got := h.shell.Open(); got != from {
		t.Fatalf("pointer palette next-request switch changed open thread before confirmation: got %v, want %v", got, from)
	}
	if got := h.take(); len(got) != 0 {
		t.Fatalf("pointer palette next-request switch emitted intents %v before confirmation", got)
	}
}

func TestKeyboardPaletteSandboxIsSettledOnFirstPaint(t *testing.T) {
	snap, _ := bandSnapshot(nil, []string{"low", "medium"}, nil)
	h, v := openBand(t, snap, image.Pt(1280, 800))
	h.moving = true
	h.settle(v)
	h.press(v, "K", key.ModShortcut)
	if !h.shell.palette.open {
		t.Fatal("Mod+K did not open palette")
	}
	setPaletteQuery(t, h, v, "Sandbox")
	_ = h.take()
	h.press(v, key.NameReturn, 0)
	if h.shell.palette.open {
		t.Fatal("palette still open after keyboard Sandbox activation")
	}
	if !h.shell.panel.showing(sandboxRoute) {
		t.Fatal("keyboard palette Sandbox activation did not show the sandbox route")
	}
	if !h.has("Sandbox") || !h.has(closeLabel) {
		t.Fatalf("sandbox route did not show: %v", h.labels())
	}
	if _, ok := h.button("Sandbox"); ok {
		t.Fatalf("keyboard palette Sandbox activation left a Sandbox button: %v", h.labels())
	}
	requireOverlaySettledOnFirstPaint(t, h, v, "keyboard palette sandbox")
	if got := h.take(); len(got) != 0 {
		t.Fatalf("opening sandbox via keyboard palette emitted intents %v", got)
	}
}

func TestKeyboardPaletteNextRequestSwitchIsSettledOnFirstPaint(t *testing.T) {
	h, v, from := switchConfirmationFixture(t)
	searchWaitingCommand(h, v)
	if !h.shell.palette.open {
		t.Fatal("searching waiting command did not open palette")
	}
	_ = h.take()
	h.press(v, key.NameReturn, 0)
	if h.shell.palette.open {
		t.Fatal("palette still open after keyboard next-request activation")
	}
	if !h.has(discardLabel) {
		t.Fatalf("keyboard palette next-request switch did not ask to discard: %v", h.labels())
	}
	if _, ok := h.button(nextRequestLabel); ok {
		t.Fatalf("keyboard palette next-request switch left a next-request button: %v", h.labels())
	}
	if got := h.shell.Open(); got != from {
		t.Fatalf("keyboard palette next-request switch changed open thread before confirmation: got %v, want %v", got, from)
	}
	requireOverlaySettledOnFirstPaint(t, h, v, "keyboard palette next-request switch confirmation")
	if got := h.shell.Open(); got != from {
		t.Fatalf("keyboard palette next-request switch changed open thread before confirmation: got %v, want %v", got, from)
	}
	if got := h.take(); len(got) != 0 {
		t.Fatalf("keyboard palette next-request switch emitted intents %v before confirmation", got)
	}
}
