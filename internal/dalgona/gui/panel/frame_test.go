//go:build gui

package panel

import (
	"image"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/op"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/record"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func compactHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	h.thread = threadA
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Parser work")}
	h.open(shell.Route{Panel: "compact", Thread: threadA})
	return h
}

func TestTabAndShiftTabStayInsideThePanel(t *testing.T) {
	h := compactHarness(t)
	run, dismiss := h.panels.context.op.run.Tag(), h.panels.frame.dismiss.Tag()
	if !h.focused(run) {
		t.Fatalf("opening did not focus the first panel control")
	}
	for i, want := range []any{dismiss, run, dismiss} {
		h.press(key.NameTab, 0)
		if h.focused(&h.outside) || !h.focused(want) {
			t.Fatalf("Tab %d moved focus outside the panel or out of order", i+1)
		}
	}
	h.press(key.NameTab, key.ModShift)
	if !h.focused(run) {
		t.Fatal("Shift+Tab did not move back to the previous panel control")
	}
}

func TestStepMovesFocusAlongTheRingInBothDirections(t *testing.T) {
	h := compactHarness(t)
	run, dismiss := h.panels.context.op.run.Tag(), h.panels.frame.dismiss.Tag()
	for i, move := range []struct {
		step int
		want any
	}{{1, dismiss}, {1, run}, {-1, dismiss}, {-1, run}} {
		h.panels.frame.Step(h.gtx(new(op.Ops)), move.step)
		h.settle()
		if !h.focused(move.want) {
			t.Fatalf("Step %d (%+d) did not reach the neighbouring ring control", i+1, move.step)
		}
	}
}

func TestEscapeClosesThePanelAndStopsWatching(t *testing.T) {
	h := compactHarness(t)
	h.click("Compact")
	call := h.call("thread/compact/start")
	h.running(call)
	h.take()
	h.press(key.NameEscape, 0)
	if h.closed != 1 {
		t.Fatalf("Escape closed the panel %d times, want 1", h.closed)
	}
	cancels := submitted[state.CancelCall](h.take())
	if len(cancels) != 1 || cancels[0].ID != call.ID {
		t.Fatalf("closing released %v, want the compaction call %s", cancels, call.ID)
	}
}

func TestBusyControlShowsProgressAndRejectsDuplicates(t *testing.T) {
	h := compactHarness(t)
	h.click("Compact")
	call := h.call("thread/compact/start")
	h.running(call)
	h.settle()
	if n, ok := h.button("Compact"); !ok || !n.Desc.Disabled || !strings.Contains(n.Desc.Description, "Compacting") {
		t.Fatalf("busy control shows no progress: %q", h.labels())
	}
	h.click("Compact")
	if n := len(submitted[state.Call](h.intents)); n != 1 {
		t.Fatalf("busy activation sent %d compaction calls, want 1", n)
	}
	if _, ok := h.button("Close"); !ok {
		t.Fatal("busy panel lost its Close action")
	}
	h.want("Closing stops watching; the daemon finishes the operation.")
}

func TestMinimumWindowLargeTextPanels(t *testing.T) {
	advisor := threadPanel(t, "advisor", "")
	advisor.answer(advisor.call("dalgona/advisor/status"), []rpc.AdvisorState{{Name: "critic", Model: "openai/main"}})
	model := modelPanelWith(t, sampleModels, rpc.ConfigValues{Model: "openai/main"})
	decider := openDecider(t, "")
	for _, tc := range []struct {
		name    string
		h       *harness
		actions []string
	}{
		{"model", model, []string{"Use model", "Close"}},
		{"advisor", advisor, []string{"Turn advisor off", "Reset advisor", "Close"}},
		{"resume", resumeHarness(t), []string{"Close"}},
		{"preset", decider, []string{"Close"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := tc.h
			h.size, h.textScale = image.Pt(320, 320), 2
			h.settle()
			for _, label := range tc.actions {
				n, ok := h.button(label)
				if !ok || n.Desc.Bounds.Empty() || !n.Desc.Bounds.In(image.Rectangle{Max: h.size}) {
					t.Errorf("%q unreachable: %v, labels %q", label, n.Desc.Bounds, h.labels())
				}
			}
		})
	}
	status, _ := decider.button("Decider · Automatic · Smol · Not checked")
	change, found := decider.button("Change decider")
	if !found || status.Desc.Bounds.Dx() < decider.size.X/2 || change.Desc.Bounds.Min.Y < status.Desc.Bounds.Max.Y {
		t.Errorf("decider controls did not stack: %v, %v", status.Desc.Bounds, change.Desc.Bounds)
	}
	checkModelScroll(t, model)
}

func TestCompactAdvisorKeyboardActions(t *testing.T) {
	off := rpc.AdvisorState{Name: "critic", Model: "openai/main", Status: "disabled"}
	reviewing := rpc.AdvisorState{Name: "reviewer", Model: "openai/main", Status: "reviewing"}
	for _, tc := range []struct {
		name     string
		label    string
		advisors []rpc.AdvisorState
		method   string
		enabled  bool
	}{
		{"empty turns on", "Turn advisor on", []rpc.AdvisorState{}, "dalgona/advisor/set", true},
		{"disabled turns on", "Turn advisor on", []rpc.AdvisorState{off}, "dalgona/advisor/set", true},
		{"all off turns on", "Turn advisor on", []rpc.AdvisorState{off, {Name: "reviewer", Model: "openai/main", Status: "disabled"}}, "dalgona/advisor/set", true},
		{"mixed turns off", "Turn advisor off", []rpc.AdvisorState{off, reviewing}, "dalgona/advisor/set", false},
		{"reviewing turns off", "Turn advisor off", []rpc.AdvisorState{reviewing}, "dalgona/advisor/set", false},
		{"reviewing resets", "Reset advisor", []rpc.AdvisorState{reviewing}, "dalgona/advisor/reset", false},
		{"disabled resets", "Reset advisor", []rpc.AdvisorState{off}, "dalgona/advisor/reset", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := threadPanel(t, "advisor", "")
			h.size, h.textScale = image.Pt(320, 320), 2
			h.ax = accesstest.New()
			h.answer(h.call("dalgona/advisor/status"), tc.advisors)
			h.take()
			focusAdvisorAction(t, h, tc.label)
			h.press(key.NameSpace, 0)
			h.press(key.NameSpace, 0)
			call := h.call(tc.method)
			if !call.Operation || call.Endpoint != threadA.Endpoint || len(h.methods()) != 1 {
				t.Fatalf("keyboard activation dispatched %v to %v", h.methods(), call.Endpoint)
			}
			checkAdvisorTarget(t, call, tc.enabled)
		})
	}
}

func checkAdvisorTarget(t *testing.T, call state.Call, wantEnabled bool) {
	t.Helper()
	if call.Method == "dalgona/advisor/reset" {
		if p := params[rpc.DalgonaAdvisorStatusParams](t, call); p.ThreadID != threadA.Thread {
			t.Fatalf("reset sent to %q", p.ThreadID)
		}
		return
	}
	p := params[rpc.DalgonaAdvisorSetParams](t, call)
	if p.ThreadID != threadA.Thread || p.Enabled != wantEnabled {
		t.Fatalf("advisor toggle sent %+v, want Enabled=%v for %s", p, wantEnabled, threadA.Thread)
	}
}

func focusAdvisorAction(t *testing.T, h *harness, label string) {
	t.Helper()
	for range 8 {
		h.press(key.NameTab, 0)
		button := h.ax.Find(t, label, platform.RoleButton)
		if h.ax.Tree.Snapshot().Focus() != button.ID {
			continue
		}
		if advisorAction(t, h, label).Disabled {
			t.Fatalf("Tab focused disabled %q", label)
		}
		return
	}
	t.Fatalf("Tab never reached %q", label)
}

func advisorAction(t *testing.T, h *harness, label string) platform.SemanticNode {
	t.Helper()
	raw, ok := h.button(label)
	action := h.ax.Find(t, label, platform.RoleButton)
	if !ok || raw.Desc.Bounds.Empty() || !raw.Desc.Bounds.In(image.Rectangle{Max: h.size}) {
		t.Fatalf("missing or clipped advisor action %q: %v", label, raw.Desc.Bounds)
	}
	if action.Disabled != raw.Desc.Disabled || action.Bounds.Empty() || !action.Bounds.In(raw.Desc.Bounds) || action.Bounds.Dy() != raw.Desc.Bounds.Dy() {
		t.Fatalf("different accessible and visible action: %+v vs %+v", action, raw.Desc)
	}
	return action
}

func requireInactiveAdvisor(t *testing.T, h *harness) {
	t.Helper()
	for _, label := range []string{"Turn advisor on", "Reset advisor"} {
		if !advisorAction(t, h, label).Disabled {
			t.Fatalf("action %q is enabled without a usable status", label)
		}
		h.click(label)
	}
}

func assertAdvisorDoesNotSubmit(t *testing.T, h *harness) {
	t.Helper()
	toggle, reset := h.panels.advisor.toggle.run.Tag(), h.panels.advisor.reset.run.Tag()
	for range 6 {
		h.press(key.NameTab, 0)
		if h.focused(toggle) || h.focused(reset) {
			h.press(key.NameSpace, 0)
		}
	}
	if methods := h.methods(); len(methods) != 0 {
		t.Fatalf("disabled advisor actions submitted %v", methods)
	}
}

func TestAdvisorLoadingAndUnavailableDoNotSubmit(t *testing.T) {
	holdStatus := func(h *harness) {}
	rejectStatus := func(h *harness) {
		call := h.call("dalgona/advisor/status")
		h.calls[call.ID] = state.CallView{ID: call.ID, Endpoint: call.Endpoint, Generation: 1, State: state.CallFailed, Err: &rpc.RPCError{Code: rpc.CodeNotAvailable, Message: "Advisor not configured"}}
	}
	for _, tc := range []struct {
		name  string
		setup func(*harness)
		want  string
	}{
		{"loading", holdStatus, "Reading advisor status."},
		{"unavailable", rejectStatus, "The advisor is unavailable on local"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := threadPanel(t, "advisor", "")
			h.size, h.textScale = image.Pt(320, 320), 2
			h.ax = accesstest.New()
			tc.setup(h)
			h.settle()
			h.take()
			h.want(tc.want)
			if _, ok := h.button("Try again"); ok {
				t.Fatalf("Try again shown for %s advisor status: %q", tc.name, h.labels())
			}
			requireInactiveAdvisor(t, h)
			assertAdvisorDoesNotSubmit(t, h)
			if h.closed != 0 {
				t.Fatalf("%s advisor panel closed %d times, want 0", tc.name, h.closed)
			}
		})
	}
}

func TestAdvisorUnreadableRetryViaKeyboardAtMinimumWindow(t *testing.T) {
	h := threadPanel(t, "advisor", "")
	h.size, h.textScale = image.Pt(320, 320), 2
	h.ax = accesstest.New()
	h.settle()
	h.fail(h.call("dalgona/advisor/status"), "journal unreadable")
	h.take()
	h.want("The advisor status could not be read: journal unreadable")
	requireInactiveAdvisor(t, h)
	focusAdvisorAction(t, h, "Try again")
	h.press(key.NameSpace, 0)
	call := h.call("dalgona/advisor/status")
	if call.Operation || call.Endpoint != threadA.Endpoint || len(h.methods()) != 1 {
		t.Fatalf("retry dispatched %v to %v, want sole status call to %v", h.methods(), call.Endpoint, threadA.Endpoint)
	}
	if p := params[rpc.DalgonaAdvisorStatusParams](t, call); p.ThreadID != threadA.Thread {
		t.Fatalf("retry status sent to %q, want %q", p.ThreadID, threadA.Thread)
	}
	h.take()
	h.answer(call, []rpc.AdvisorState{{Name: "critic", Model: "openai/main", Status: "disabled"}})
	h.want("critic · openai/main", "Off · 0 notes")
	if _, ok := h.button("Try again"); ok {
		t.Fatalf("Try again remained after successful retry: %q", h.labels())
	}
	if advisorAction(t, h, "Turn advisor on").Disabled {
		t.Fatal("retry did not restore the advisor control")
	}
}

func TestAdvisorPointerActivationWhenAdvisorOff(t *testing.T) {
	h := threadPanel(t, "advisor", "")
	h.size, h.textScale = image.Pt(320, 320), 2
	h.answer(h.call("dalgona/advisor/status"), []rpc.AdvisorState{{Name: "critic", Model: "openai/main", Status: "disabled"}})
	h.take()
	h.click("Turn advisor on")
	call := h.call("dalgona/advisor/set")
	if !call.Operation || call.Endpoint != threadA.Endpoint || len(h.methods()) != 1 {
		t.Fatalf("pointer activation dispatched %v to %v", h.methods(), call.Endpoint)
	}
	checkAdvisorTarget(t, call, true)
}

func checkModelScroll(t *testing.T, model *harness) {
	t.Helper()
	heading, ok := model.nodeLabel("Models")
	if !ok {
		t.Fatalf("missing model list: %q", model.labels())
	}
	footer, _ := model.button("Use model")
	top, bottom := heading.Desc.Bounds.Min.Y, footer.Desc.Bounds.Min.Y
	if bottom-top < int(theme.ControlHeight) {
		t.Fatalf("model viewport too short: %d to %d", top, bottom)
	}
	for range 30 {
		n, visible := model.node(semantic.RadioButton, "Tiny")
		if visible && n.Desc.Bounds.Min.Y >= top && n.Desc.Bounds.Min.Y < bottom {
			return
		}
		model.router.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: f32.Pt(160, float32((top+bottom)/2)), Scroll: f32.Pt(0, 32)})
		model.frame()
	}
	t.Fatalf("cannot scroll to Tiny: %q", model.labels())
}

func TestTitleAndFooterStayReachableWhenTheBodyOverflows(t *testing.T) {
	h := newHarness(t)
	h.size = image.Pt(320, 320)
	h.thread = threadA
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Parser work")}
	h.open(shell.Route{Panel: "fork", Thread: threadA})
	turns := make([]rpc.TreeTurn, 60)
	for i := range turns {
		turns[i] = rpc.TreeTurn{TurnID: "t" + string(rune('A'+i%26)) + string(rune('a'+i/26)), Preview: "turn preview"}
	}
	h.answer(h.call("dalgona/thread/tree"), rpc.ThreadTreeResponse{Turns: turns})
	bounds := image.Rectangle{Max: h.size}
	title, ok := h.nodeLabel("Fork at a turn")
	footer, _ := h.button("Fork here")
	if !ok || !title.Desc.Bounds.Min.In(bounds) || title.Desc.Bounds.Min.Y >= footer.Desc.Bounds.Min.Y {
		t.Fatalf("title starts outside the window or below the footer: %v", title.Desc.Bounds)
	}
	for _, label := range []string{"Fork here", "Close"} {
		n, ok := h.button(label)
		if !ok || !n.Desc.Bounds.In(bounds) {
			t.Fatalf("footer control %q is unreachable at the minimum window: %v", label, n.Desc.Bounds)
		}
	}
}

func (h *harness) nodeLabel(label string) (input.SemanticNode, bool) {
	for _, node := range h.nodes {
		if node.Desc.Label == label {
			return node, true
		}
	}
	return input.SemanticNode{}, false
}

func TestRunningTurnRefusesGuardedPanelsWithInterruptAndClose(t *testing.T) {
	for _, panel := range []string{"compact", "clear", "fork", "tree", "revert"} {
		h := newHarness(t)
		h.thread = threadA
		h.snap.Threads = []*state.ThreadView{runningThread(threadA, "Parser work", "turn-9")}
		h.open(shell.Route{Panel: panel, Thread: threadA})
		h.want("/"+panel+" is unavailable while a turn is working", "Turn turn-9 is working in Parser work")
		if calls := submitted[state.Call](h.take()); len(calls) != 0 {
			t.Fatalf("%s entered while a turn runs: %v", panel, calls)
		}
		h.click("Interrupt")
		interrupts := submitted[state.Interrupt](h.take())
		if len(interrupts) != 1 || interrupts[0] != (state.Interrupt{Window: window, Thread: threadA, Turn: "turn-9"}) {
			t.Fatalf("%s interrupt %v did not target turn-9 of thread-a", panel, interrupts)
		}
		h.click("Interrupt")
		if again := submitted[state.Interrupt](h.take()); len(again) != 0 {
			t.Fatalf("%s busy Interrupt sent again: %v", panel, again)
		}
		if _, ok := h.button("Close"); !ok {
			t.Fatalf("%s refusal has no Close", panel)
		}
	}
}

func TestNewThreadOpensWhileAnotherTurnRuns(t *testing.T) {
	h := newHarness(t)
	h.thread = threadA
	h.snap.Threads = []*state.ThreadView{runningThread(threadA, "Parser work", "turn-9")}
	h.open(shell.Route{Panel: "new", Thread: threadA})
	h.want("Start a new thread?")
	if _, ok := h.button("Interrupt"); ok {
		t.Fatal("/new was refused while another turn ran")
	}
}

func TestInterruptedRefusalNeedsANewInvocation(t *testing.T) {
	h := newHarness(t)
	h.thread = threadA
	h.snap.Threads = []*state.ThreadView{runningThread(threadA, "Parser work", "turn-9")}
	h.open(shell.Route{Panel: "compact", Thread: threadA})
	h.click("Interrupt")
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Parser work")}
	h.settle()
	h.want("The turn has stopped. Choose /compact again to continue.")
	if _, ok := h.button("Compact"); ok {
		t.Fatal("the refusal turned into the compaction panel without a new invocation")
	}
	if calls := submitted[state.Call](h.take()); len(calls) != 0 {
		t.Fatalf("interruption started %v", calls)
	}
}

func TestPendingActionKeepsTheThreadItWasOpenedFor(t *testing.T) {
	h := compactHarness(t)
	h.thread = threadB
	h.snap.Threads = append(h.snap.Threads, idleThread(threadB, "Other"))
	h.settle()
	h.click("Compact")
	call := h.call("thread/compact/start")
	if call.Endpoint != threadA.Endpoint || params[rpc.ThreadCompactStartParams](t, call).ThreadID != threadA.Thread {
		t.Fatalf("compaction went to %s %v after the window changed threads", call.Endpoint, call.Params)
	}
}

func TestAClosedPanelResultDoesNotReachTheNextPanel(t *testing.T) {
	h := compactHarness(t)
	h.click("Compact")
	first := h.call("thread/compact/start")
	h.open(shell.Route{Panel: "compact", Thread: threadA})
	h.fail(first, "late failure")
	h.reject("late failure")
	if _, ok := h.node(semantic.Button, "Compact"); !ok {
		t.Fatal("the reopened panel is not idle")
	}
}

func TestPinnedWayfindingHeaderKeepsContextAndEscAboveOverflowingBody(t *testing.T) {
	h := newHarness(t)
	h.size = image.Pt(320, 320)
	h.thread = threadA
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Parser work")}
	h.open(shell.Route{Panel: "fork", Thread: threadA})
	turns := make([]rpc.TreeTurn, 60)
	for i := range turns {
		turns[i] = rpc.TreeTurn{TurnID: "t" + string(rune('A'+i%26)) + string(rune('a'+i/26)), Preview: "turn preview"}
	}
	h.answer(h.call("dalgona/thread/tree"), rpc.ThreadTreeResponse{Turns: turns})
	bounds := image.Rectangle{Max: h.size}
	footer, _ := h.button("Fork here")
	for _, want := range []string{"Fork at a turn", "Thread: Parser work on local", "Esc"} {
		n, ok := h.nodeLabel(want)
		if !ok || !n.Desc.Bounds.In(bounds) || n.Desc.Bounds.Max.Y > footer.Desc.Bounds.Min.Y {
			t.Fatalf("header wayfinding %q missing or misplaced: present=%v bounds=%v footer=%v", want, ok, n.Desc.Bounds, footer.Desc.Bounds)
		}
	}
}

func TestFocusedFieldEscapeRoutesThroughUnifiedFrameDismissOnce(t *testing.T) {
	h := newHarness(t)
	h.open(shell.Route{Panel: "resume"})
	filter := h.panels.resume.filter.Ensure()
	if filter == nil {
		t.Fatal("resume filter editor missing")
	}
	h.focus(filter.Tag())
	if !h.focused(filter.Tag()) {
		t.Fatal("resume filter did not receive focus")
	}
	h.press(key.NameEscape, 0)
	if h.closed != 1 {
		t.Fatalf("focused field Escape closed %d times, want 1", h.closed)
	}
}

func TestFrameCoalescesSimultaneousDismissSignalsIntoOneCallback(t *testing.T) {
	h := newHarness(t)
	var frame Frame
	dismissed := 0
	content := Content{
		Title:     "Sample",
		Context:   "Endpoint: local",
		Dismiss:   "Close",
		OnDismiss: func() { dismissed++ },
	}
	frame.Layout(h.gtx(new(op.Ops)), h.env(), content)
	frame.RequestDismiss()
	h.router.Queue(key.Event{Name: key.NameEscape, State: key.Press})
	frame.Layout(h.gtx(new(op.Ops)), h.env(), content)
	if dismissed != 1 {
		t.Fatalf("coalesced dismiss fired %d times, want 1", dismissed)
	}
}

func TestFrameCapsStandardModalsAndKeepsWideModals(t *testing.T) {
	if got := modalMaxWidth(Content{Title: "Choose a model"}); got != theme.StatusCompactWidth {
		t.Fatalf("standard modal width = %v, want %v", got, theme.StatusCompactWidth)
	}
	if got := modalMaxWidth(Content{Title: "Files"}); got != theme.ModalMaxWidth {
		t.Fatalf("wide modal width = %v, want %v", got, theme.ModalMaxWidth)
	}
	if got := modalMaxWidth(Content{Title: "Custom", Wide: true}); got != theme.ModalMaxWidth {
		t.Fatalf("explicit wide modal width = %v, want %v", got, theme.ModalMaxWidth)
	}
}

func TestFrameEnterMotionSettlesToZeroIdleFrames(t *testing.T) {
	h := newHarness(t)
	h.size = image.Pt(1280, 800)
	var frame Frame
	frame.Reset()
	content := Content{Title: "Choose a model", Context: "Endpoint: local"}
	run := func(still bool) bool {
		ops := new(op.Ops)
		env := h.env()
		env.Still = still
		frame.Layout(h.gtx(ops), env, content)
		h.router.Frame(ops)
		_, woke := h.router.WakeupTime()
		return woke
	}
	if !run(false) {
		t.Fatal("freshly opened modal did not request entrance animation frame")
	}
	h.now = h.now.Add(theme.MotionEnter)
	run(false)
	for i := range 4 {
		h.now = h.now.Add(16 * time.Millisecond)
		if run(false) {
			t.Fatalf("settled modal frame %d requested unexpected wakeup", i)
		}
	}
	frame.Reset()
	if run(true) {
		t.Fatal("reduced-motion modal requested animation frame")
	}
}

func TestFrameScrimPreservesDrafts(t *testing.T) {
	clickScrim := func(h *harness) {
		h.wait(theme.MotionEnter)
		pt := f32.Pt(12, 12)
		h.router.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: pt})
		h.frame()
		h.router.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pt})
		h.settle()
		if h.closed != 0 {
			h.t.Fatal("scrim discarded unsaved edits")
		}
	}
	t.Run("settings", func(t *testing.T) {
		h := settingsPanelWith(t, "auto")
		h.choose("Ask")
		clickScrim(h)
	})
	t.Run("preedit", func(t *testing.T) {
		h := settingsPanelWithPayload(t, fullSettings(true))
		roots := &h.panels.settings.roots
		h.focus(roots.Ensure().Tag())
		h.router.Queue(key.EditEvent{Text: "ㅇ"}, key.CompositionEvent{Start: 0, End: 1}, key.SelectionEvent{Start: 1, End: 1})
		h.frame()
		if !roots.Composing() || roots.Text() != "" {
			t.Fatal("expected uncommitted roots composition")
		}
		clickScrim(h)
	})
	t.Run("review", func(t *testing.T) {
		h := threadPanel(t, "review", "")
		h.choose("Custom")
		h.typeInto(&h.panels.review.instructions, "Check error handling")
		clickScrim(h)
	})
}

func TestFrameScrimClickDismissesCleanModalsOnly(t *testing.T) {
	h := newHarness(t)
	h.size = image.Pt(1280, 800)
	var frame Frame
	dismissed := 0
	content := Content{Title: "Keys", OnDismiss: func() { dismissed++ }}
	render := func() {
		ops := new(op.Ops)
		frame.Layout(h.gtx(ops), h.env(), content)
		h.router.Frame(ops)
	}
	clickAt := func(pt f32.Point) {
		h.router.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: pt})
		render()
		h.router.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: pt})
		render()
	}
	frame.Reset()
	h.now = h.now.Add(theme.MotionEnter)
	render()
	clickAt(f32.Pt(640, 400))
	if dismissed != 0 {
		t.Fatalf("inside-card click dismissed %d times, want 0", dismissed)
	}
	clickAt(f32.Pt(12, 12))
	if dismissed != 1 {
		t.Fatalf("clean scrim click dismissed %d times, want 1", dismissed)
	}
	content = Content{Title: "Log in", OnDismiss: func() { dismissed++ }}
	render()
	clickAt(f32.Pt(12, 12))
	if dismissed != 1 {
		t.Fatalf("blocked scrim click dismissed %d times, want 1", dismissed)
	}
}

func TestDockedFrameOmitsScrimAndEnterMotionWithZeroIdleFrames(t *testing.T) {
	h := newHarness(t)
	h.size = image.Pt(440, 800)
	h.docked = true
	var frame Frame
	frame.Reset()
	dismissed := 0
	content := Content{
		Title:     "Changes",
		Context:   "Thread: Parser work on local",
		OnDismiss: func() { dismissed++ },
	}
	run := func(modal bool) bool {
		ops := new(op.Ops)
		env := h.env()
		env.Still = false
		env.Modal = modal
		frame.Layout(h.gtx(ops), env, content)
		h.router.Frame(ops)
		_, woke := h.router.WakeupTime()
		return woke
	}
	for i := range 4 {
		h.now = h.now.Add(16 * time.Millisecond)
		if run(false) {
			t.Fatalf("docked frame %d requested unexpected animation wakeup", i)
		}
	}
	h.router.Queue(key.Event{Name: key.NameEscape, State: key.Press})
	run(true)
	if dismissed != 0 {
		t.Fatalf("docked frame under foreground modal consumed Escape (%d dismisses)", dismissed)
	}
	run(false)
	h.router.Queue(key.Event{Name: key.NameEscape, State: key.Press})
	run(false)
	if dismissed != 1 {
		t.Fatalf("docked frame without foreground modal dismissed %d times on Escape, want 1", dismissed)
	}
}

func closedPanelPaint(t *testing.T, h *harness) (*record.Recorder, *image.RGBA) {
	t.Helper()
	rec := record.New(t, image.Pt(1000, 800), 1, 1)
	rec.Now = h.now
	gtx := rec.Begin()
	h.panels.Layout(gtx, h.env())
	rec.End()
	img, err := rec.Capture()
	if err != nil {
		t.Fatalf("capture closed panel paint: %v", err)
	}
	return rec, img
}

func requireTransparent(t *testing.T, img *image.RGBA, context string) {
	t.Helper()
	for y := img.Bounds().Min.Y; y < img.Bounds().Max.Y; y++ {
		for x := img.Bounds().Min.X; x < img.Bounds().Max.X; x++ {
			if alpha := img.RGBAAt(x, y).A; alpha != 0 {
				t.Fatalf("%s painted pixel (%d, %d) with alpha %d", context, x, y, alpha)
			}
		}
	}
}

func pressAtOldControl(t *testing.T, h *harness, bounds image.Rectangle) {
	t.Helper()
	centre := f32.Pt(float32((bounds.Min.X+bounds.Max.X)/2), float32((bounds.Min.Y+bounds.Max.Y)/2))
	h.router.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: centre})
	h.settle()
	h.router.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: centre})
	h.settle()
}

func TestLoginEscapeCloseLeavesNoPaintLabelsOrInputSink(t *testing.T) {
	h := loginOn(t, endpointOf(local, "local", client.PhaseConnected))
	h.choose("OpenAI Not logged in")
	loginButton, ok := h.button("Log in")
	if !ok {
		t.Fatalf("missing Log in button: %q", h.labels())
	}
	bounds := loginButton.Desc.Bounds
	h.take()
	h.press(key.NameEscape, 0)
	if h.closed != 1 {
		t.Fatalf("Escape closed the login panel %d times, want 1", h.closed)
	}
	if _, ok := h.button("Log in"); ok {
		t.Fatalf("Log in button remained after Escape: %q", h.labels())
	}
	h.reject("Log in", "API key")
	pressAtOldControl(t, h, bounds)
	if intents := h.take(); len(intents) != 0 {
		t.Fatalf("closed login panel input sink submitted %v", intents)
	}
	if h.closed != 1 {
		t.Fatalf("closed login panel input sink closed %d times, want 1", h.closed)
	}
	rec, img := closedPanelPaint(t, h)
	if rec.HasLabel("Log in") {
		t.Fatal("closed login panel still has the Log in label")
	}
	requireTransparent(t, img, "closed login panel")
	if intents := h.take(); len(intents) != 0 {
		t.Fatalf("closed login panel paint submitted %v", intents)
	}
}

func TestCleanPanelCloseButtonReleasesLabelsAndInputSink(t *testing.T) {
	h := compactHarness(t)
	compact, ok := h.button("Compact")
	if !ok {
		t.Fatalf("missing Compact button: %q", h.labels())
	}
	bounds := compact.Desc.Bounds
	h.take()
	h.click("Close")
	if h.closed != 1 {
		t.Fatalf("Close closed the compact panel %d times, want 1", h.closed)
	}
	if _, ok := h.button("Compact"); ok {
		t.Fatalf("Compact button remained after Close: %q", h.labels())
	}
	h.reject("Compact", "Compact the context")
	pressAtOldControl(t, h, bounds)
	if intents := h.take(); len(intents) != 0 {
		t.Fatalf("closed compact panel input sink submitted %v", intents)
	}
	if h.closed != 1 {
		t.Fatalf("closed compact panel input sink closed %d times, want 1", h.closed)
	}
	rec, img := closedPanelPaint(t, h)
	if rec.HasLabel("Compact") {
		t.Fatal("closed compact panel still has the Compact label")
	}
	if paintedHasInk(img, img.Bounds(), theme.Night.Palette().Text) {
		t.Fatal("closed compact panel still painted text ink")
	}
	if intents := h.take(); len(intents) != 0 {
		t.Fatalf("closed compact panel paint submitted %v", intents)
	}
}
