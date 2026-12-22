package tui

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type heldStartCaller struct {
	fakeCaller
	started int
	reject  int
}

func (c *heldStartCaller) Call(ctx context.Context, method string, params, result any) error {
	if method != "turn/start" {
		return c.callOther(ctx, method, params, result)
	}
	c.started++
	c.calls = append(c.calls, callRecord{method: method, params: params})
	if c.started == c.reject {
		return &rpc.RPCError{Code: -32600, Message: "thread is busy"}
	}
	if out, ok := result.(*rpc.TurnStartResponse); ok {
		out.Turn = rpc.Turn{ID: fmt.Sprintf("turn-%d", c.started), Status: "inProgress"}
	}
	return nil
}

func (c *heldStartCaller) callOther(ctx context.Context, method string, params, result any) error {
	err := c.fakeCaller.Call(ctx, method, params, result)
	if out, ok := result.(*rpc.TurnSteerResponse); ok {
		if steer, ok := params.(rpc.TurnSteerParams); ok {
			out.TurnID = steer.ExpectedTurnID
		}
	}
	return err
}

func heldReply(t *testing.T, command tea.Cmd) tea.Msg {
	t.Helper()
	var held tea.Msg
	for _, msg := range commandMsgs(command) {
		if _, ok := msg.(resultMsg); !ok {
			continue
		}
		if held != nil {
			t.Fatal("dispatched command produced multiple replies")
		}
		held = msg
	}
	if held == nil {
		t.Fatal("dispatched command produced no reply")
	}
	return held
}

func dispatchSendOnA(t *testing.T, m model, text string) (model, tea.Msg) {
	t.Helper()
	m, command := drive(t, typeText(t, m, text), press(tea.KeyEnter, 0, ""))
	if command == nil {
		t.Fatal("Enter dispatched no turn/start for thread A")
	}
	return m, heldReply(t, command)
}

func completeActiveTurn(t *testing.T, m model) (model, tea.Cmd) {
	t.Helper()
	m, command := drive(t, m, newNotification("turn/completed", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"completed"}}`)))
	if command == nil {
		t.Fatal("clean completion dispatched no queued follow-up")
	}
	return m, command
}

func dispatchHeldFollowupOnA(t *testing.T, m model) (model, tea.Msg) {
	t.Helper()
	m, command := completeActiveTurn(t, m)
	return m, heldReply(t, command)
}

func selectLiveThreadB(t *testing.T, m model) model {
	t.Helper()
	m.setThread("t2")
	m, _ = drive(t, m, newNotification("turn/started", []byte(`{"threadId":"t2","turn":{"id":"turn-b","items":[],"status":"inProgress"}}`)))
	m = queueFollowupTexts(t, m, "B queued")
	return typeText(t, m, "B draft")
}

type liveThreadBSnapshot struct {
	calls   int
	notice  string
	entries int
}

func snapshotLiveThreadB(m model, caller *heldStartCaller) liveThreadBSnapshot {
	return liveThreadBSnapshot{calls: len(caller.calls), notice: m.notice, entries: len(m.out.entries)}
}

func assertLiveThreadB(t *testing.T, m model) {
	t.Helper()
	if m.thread.id != "t2" || m.thread.turnID != "turn-b" || m.thread.state != stateRunning || m.thread.interruptPending {
		t.Fatalf("selected thread changed: id %q turn %q state %q stop pending %t, want t2 turn-b running without a pending stop", m.thread.id, m.thread.turnID, m.thread.state, m.thread.interruptPending)
	}
	if got := m.input.composer.Value(); got != "B draft" {
		t.Fatalf("selected thread draft = %q, want %q", got, "B draft")
	}
	if got := queuedTexts(m.queue); !slices.Equal(got, []string{"B queued"}) {
		t.Fatalf("selected thread queue = %q, want %q", got, []string{"B queued"})
	}
}

func assertNoStaleSideEffects(t *testing.T, m model, caller *heldStartCaller, snap liveThreadBSnapshot) {
	t.Helper()
	if len(caller.calls) != snap.calls || m.notice != snap.notice || m.noticeError || len(m.out.entries) != snap.entries {
		t.Fatalf("stale reply had side effects on selected thread: calls %d->%d notice %q->%q error %t entries %d->%d", snap.calls, len(caller.calls), snap.notice, m.notice, m.noticeError, snap.entries, len(m.out.entries))
	}
}

func steerInputMatches(got, want []rpc.InputItem) bool {
	matches := len(got) == len(want)
	for i := range got {
		if matches && (got[i].Type != want[i].Type || got[i].Text != want[i].Text) {
			matches = false
		}
	}
	return matches
}

func dispatchSteerTo(t *testing.T, m model, caller *heldStartCaller, want rpc.TurnSteerParams) {
	t.Helper()
	m, command := drive(t, m, press(tea.KeyEnter, 0, ""))
	if command == nil {
		t.Fatal("Enter on the live turn dispatched no steer")
	}
	updated, _ := drive(t, m, command())
	requireSteerAccepted(t, updated)
	if len(caller.calls) == 0 {
		t.Fatal("steer dispatch recorded no RPC call")
	}
	last := caller.calls[len(caller.calls)-1]
	params, ok := last.params.(rpc.TurnSteerParams)
	if last.method != "turn/steer" || !ok || params.ThreadID != want.ThreadID || params.ExpectedTurnID != want.ExpectedTurnID || !steerInputMatches(params.Input, want.Input) {
		t.Fatalf("next real RPC = %+v, want turn/steer to %q turn %q with %#v", last, want.ThreadID, want.ExpectedTurnID, want.Input)
	}
}

func checkStaleSend(t *testing.T, caller *heldStartCaller) {
	t.Helper()
	m := panelPicker(t, caller)
	m, held := dispatchSendOnA(t, m, "A prompt")
	m = selectLiveThreadB(t, m)
	snap := snapshotLiveThreadB(m, caller)
	m, _ = drive(t, m, held)
	assertLiveThreadB(t, m)
	assertNoStaleSideEffects(t, m, caller, snap)
	dispatchSteerTo(t, m, caller, rpc.TurnSteerParams{ThreadID: "t2", ExpectedTurnID: "turn-b", Input: []rpc.InputItem{{Type: "text", Text: "B draft"}}})
}

func checkStaleFollowup(t *testing.T, caller *heldStartCaller) {
	t.Helper()
	m := panelPicker(t, caller)
	m, held := dispatchSendOnA(t, m, "A active")
	m, _ = drive(t, m, held)
	m = queueFollowupTexts(t, m, "A followup")
	m, held = dispatchHeldFollowupOnA(t, m)
	m = selectLiveThreadB(t, m)
	snap := snapshotLiveThreadB(m, caller)
	m, _ = drive(t, m, held)
	assertLiveThreadB(t, m)
	assertNoStaleSideEffects(t, m, caller, snap)
	dispatchSteerTo(t, m, caller, rpc.TurnSteerParams{ThreadID: "t2", ExpectedTurnID: "turn-b", Input: []rpc.InputItem{{Type: "text", Text: "B draft"}}})
}

func checkSameThreadSendRejection(t *testing.T) {
	t.Helper()
	caller := &heldStartCaller{reject: 1}
	m := panelPicker(t, caller)
	m, held := dispatchSendOnA(t, m, "A prompt")
	if got := m.input.composer.Value(); got != "" {
		t.Fatalf("accepted send left draft %q, want an empty composer", got)
	}
	m = typeText(t, m, "newer")
	m, _ = drive(t, m, held)
	if got := m.input.composer.Value(); got != "A prompt\nnewer" {
		t.Fatalf("draft after same-thread rejection = %q, want the rejected prompt restored exactly once ahead of the newer draft", got)
	}
	if m.thread.state != stateFailed || len(m.queue) != 0 || !m.noticeError {
		t.Fatalf("same-thread rejection state %q queue %q error %t, want failed, empty queue and an error notice", m.thread.state, queuedTexts(m.queue), m.noticeError)
	}
	if len(caller.calls) != 1 || caller.started != 1 {
		t.Fatalf("same-thread rejection calls = %+v started %d, want one turn/start", caller.calls, caller.started)
	}
}

func checkSameThreadFollowupRejection(t *testing.T) {
	t.Helper()
	caller := &heldStartCaller{reject: 2}
	m := panelPicker(t, caller)
	m, held := dispatchSendOnA(t, m, "A active")
	m, _ = drive(t, m, held)
	m = queueFollowupTexts(t, m, "A followup", "A later")
	m, held = dispatchHeldFollowupOnA(t, m)
	m, _ = drive(t, m, held)
	if got := queuedTexts(m.queue); !slices.Equal(got, []string{"A followup", "A later"}) {
		t.Fatalf("queue after same-thread follow-up rejection = %q, want the follow-up restored exactly once at the head", got)
	}
	if got := m.input.composer.Value(); got != "" || m.thread.state != stateFailed {
		t.Fatalf("same-thread follow-up rejection composer %q state %q, want empty composer and failed state", got, m.thread.state)
	}
	if caller.started != 2 {
		t.Fatalf("turn/start count after same-thread follow-up rejection = %d, want 2", caller.started)
	}
}

func checkOrdinarySendSuccess(t *testing.T) {
	t.Helper()
	caller := new(heldStartCaller)
	m := panelPicker(t, caller)
	m, held := dispatchSendOnA(t, m, "A prompt")
	m, _ = drive(t, m, held)
	if m.thread.id != "t1" || m.thread.turnID != "turn-1" || m.thread.state != stateRunning {
		t.Fatalf("accepted send on its own thread: id %q turn %q state %q, want t1 turn-1 running", m.thread.id, m.thread.turnID, m.thread.state)
	}
	if got := m.input.composer.Value(); got != "" {
		t.Fatalf("accepted send left draft %q, want an empty composer", got)
	}
	m = typeText(t, m, "correction")
	dispatchSteerTo(t, m, caller, rpc.TurnSteerParams{ThreadID: "t1", ExpectedTurnID: "turn-1", Input: []rpc.InputItem{{Type: "text", Text: "correction"}}})
}

func TestStaleSendSuccessDoesNotChangeSelectedThread(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		checkStaleSend(t, new(heldStartCaller))
	})
}

func TestStaleSendRejectionDoesNotChangeSelectedThread(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		checkStaleSend(t, &heldStartCaller{reject: 1})
	})
}

func TestStaleFollowupSuccessDoesNotChangeSelectedThread(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		checkStaleFollowup(t, new(heldStartCaller))
	})
}

func TestStaleFollowupRejectionDoesNotChangeSelectedThread(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		checkStaleFollowup(t, &heldStartCaller{reject: 2})
	})
}

func TestSameThreadSendRejectionRestoresExactlyOnce(t *testing.T) {
	t.Parallel()
	synctest.Test(t, checkSameThreadSendRejection)
}

func TestSameThreadFollowupRejectionRequeuesExactlyOnce(t *testing.T) {
	t.Parallel()
	synctest.Test(t, checkSameThreadFollowupRejection)
}

func TestOrdinarySendSuccessStillTracksItsTurn(t *testing.T) {
	t.Parallel()
	synctest.Test(t, checkOrdinarySendSuccess)
}
