package tui

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func startReply(t *testing.T, start tea.Cmd) resultMsg {
	t.Helper()
	for _, msg := range commandMsgs(start) {
		if reply, ok := msg.(resultMsg); ok && reply.op == "send" {
			return reply
		}
	}
	t.Fatal("missing turn/start reply")
	return resultMsg{}
}

func interruptBeforeStartReply(t *testing.T, caller *fakeCaller) (model, tea.Msg) {
	t.Helper()
	m := newTestModel(caller, Options{})
	m.thread.id = "t1"
	m.input.composer.SetValue("work")
	m, start := drive(t, m, press(tea.KeyEnter, 0, ""))
	if start == nil {
		t.Fatal("Enter sent no prompt")
	}
	reply := startReply(t, start)
	m = firstEscArms(t, m, caller)
	entries := len(m.out.entries)
	m, cmd := drive(t, m, press(tea.KeyEscape, 0, ""))
	if cmd != nil {
		m = runCommand(t, m, cmd, "second Esc")
	}
	if len(caller.calls) != 1 || caller.calls[0].method != "turn/start" {
		t.Fatalf("calls before start reply = %+v, want only turn/start", caller.calls)
	}
	assertQuietRunning(t, m)
	assertNoJournalGrowth(t, m, entries)
	assertStopping(t, m)
	m = pressEscWhilePending(t, m)
	if len(caller.calls) != 1 {
		t.Fatalf("repeated Esc while the turn ID is unknown sent %+v, want no dispatch yet", caller.calls)
	}
	assertQuietRunning(t, m)
	assertStopping(t, m)
	return m, reply
}

func TestEarlyInterruptDispatchesOnceWhenTheStartReplyArrives(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m, reply := interruptBeforeStartReply(t, caller)
	entries := len(m.out.entries)
	m, cmd := drive(t, m, reply)
	m = runResults(t, m, cmd)
	want := rpc.TurnInterruptParams{ThreadID: "t1", TurnID: "turn-1"}
	if calls := interruptCalls(caller); len(caller.calls) != 2 || len(calls) != 1 || calls[0] != want {
		t.Fatalf("calls = %+v, want one interrupt for %+v", caller.calls, want)
	}
	if m.notice != "" || m.noticeError || m.thread.state != stateRunning {
		t.Fatalf("after the acknowledgement notice %q, error %t, state %q, want none and running", m.notice, m.noticeError, m.thread.state)
	}
	if len(m.out.entries) != entries {
		t.Fatalf("acceptance and the acknowledgement journaled rows, want no growth from Stopping")
	}
	assertStopping(t, m)
	m, _ = drive(t, m, turnCompleted("interrupted"))
	if m.thread.state != stateInterrupted {
		t.Fatalf("state after the host interrupted the turn = %q, want stopped", m.thread.state)
	}
	assertNotStopping(t, m)
	assertContains(t, liveRowText(m), "Stopped")
}

func TestPreviousIdleDoesNotDropDeferredInterrupt(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m, reply := interruptBeforeStartReply(t, caller)
	m, _ = drive(t, m, newNotification("thread/status/changed", []byte(`{"threadId":"t1","status":{"type":"idle"},"seq":3}`)))
	assertStopping(t, m)
	m, cmd := drive(t, m, reply)
	m = runResults(t, m, cmd)
	want := rpc.TurnInterruptParams{ThreadID: "t1", TurnID: "turn-1"}
	if calls := interruptCalls(caller); len(calls) != 1 || calls[0] != want {
		t.Fatalf("calls after idle = %+v, want one interrupt for %+v", caller.calls, want)
	}
	assertStopping(t, m)
}

func TestTurnStartedBeforeTheStartReplyDispatchesExactlyOneInterrupt(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m, reply := interruptBeforeStartReply(t, caller)
	m, cmd := drive(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}`)))
	assertQuietRunning(t, m)
	assertStopping(t, m)
	want := rpc.TurnInterruptParams{ThreadID: "t1", TurnID: "turn-1"}
	m = runResults(t, m, cmd)
	assertInterruptParams(t, caller, want)
	assertStopping(t, m)
	m, cmd = drive(t, m, reply)
	m = runResults(t, m, cmd)
	if len(caller.calls) != 2 {
		t.Fatalf("calls = %+v, want the start and exactly one interrupt", caller.calls)
	}
	assertInterruptParams(t, caller, want)
	assertQuietRunning(t, m)
	assertStopping(t, m)
	m = pressEscWhilePending(t, m)
	assertInterruptParams(t, caller, want)
	assertStopping(t, m)
	m, _ = drive(t, m, turnCompleted("completed"))
	if m.thread.state != stateIdle {
		t.Fatalf("state after the racing completion = %q, want idle", m.thread.state)
	}
	assertNotStopping(t, m)
	assertContains(t, liveRowText(m), "Done")
}

func TestUnknownStartAfterDispatchKeepsInterrupt(t *testing.T) {
	t.Parallel()
	for _, err := range []error{nil, errors.New("lost reply")} {
		caller := new(fakeCaller)
		m, _ := interruptBeforeStartReply(t, caller)
		m, stop := drive(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}`)))
		m.conn.link.Endpoint = "proof"
		reply := resultMsg{op: "send", value: new(rpc.TurnStartResponse), err: err}
		m = deliverEvent(t, m, reply)
		assertStopping(t, m)
		assertContains(t, m.notice, "outcome unknown")
		if strings.Contains(m.notice, "interrupt was not sent") {
			t.Fatalf("dispatched stop reported as unsent: %s", m.notice)
		}
		m = pressEscWhilePending(t, m)
		m = runResults(t, m, stop)
		assertStopping(t, m)
		assertInterruptParams(t, caller, rpc.TurnInterruptParams{ThreadID: "t1", TurnID: "turn-1"})
	}
}

func TestUnidentifiedReplyCannotRedirectAnInterrupt(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m, _ := interruptBeforeStartReply(t, caller)
	m = deliverEvent(t, m, resultMsg{op: "send", value: new(rpc.TurnStartResponse)})
	assertContains(t, m.View().WindowTitle, "Unknown")
	assertContains(t, m.notice, "interrupt was not sent", "/resume")
	assertNotStopping(t, m)
	m = deliverEvent(t, typeText(t, m, "new work"), press(tea.KeyEnter, 0, ""))
	assertContains(t, m.View().WindowTitle, "Working")
	assertNotStopping(t, m)
	if len(caller.calls) != 2 || caller.calls[0].method != "turn/start" || caller.calls[1].method != "turn/start" {
		t.Fatalf("an unsent interrupt was applied to a later turn: %+v", caller.calls)
	}
	if calls := interruptCalls(caller); len(calls) != 0 {
		t.Fatalf("interrupt calls = %+v, want none", calls)
	}
}

func TestTurnStartedAfterAcceptanceKeepsStopping(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m, reply := interruptBeforeStartReply(t, caller)
	m, cmd := drive(t, m, reply)
	entries := len(m.out.entries)
	m, _ = drive(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}`)))
	if m.notice != "" || m.noticeError || m.thread.state != stateRunning {
		t.Fatalf("turn/started notice %q, error %t, state %q, want none and running", m.notice, m.noticeError, m.thread.state)
	}
	if len(m.out.entries) != entries {
		t.Fatalf("turn/started journaled rows for a stopping turn, want no growth")
	}
	assertStopping(t, m)
	m = runResults(t, m, cmd)
	if calls := interruptCalls(caller); len(calls) != 1 || calls[0].TurnID != "turn-1" {
		t.Fatalf("interrupt calls = %+v, want one for turn-1", calls)
	}
	assertStopping(t, m)
	m, _ = drive(t, m, turnCompleted("interrupted"))
	if m.thread.state != stateInterrupted {
		t.Fatalf("state after the host interrupted the turn = %q, want stopped", m.thread.state)
	}
	assertNotStopping(t, m)
}

func TestFailedStartDoesNotInterruptRetry(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m, _ := interruptBeforeStartReply(t, caller)
	m, _ = drive(t, m, resultMsg{op: "send", text: "work", err: errors.New("rejected")})
	if !m.noticeError || m.thread.state != stateFailed {
		t.Fatalf("start error notice %q, state %q", m.notice, m.thread.state)
	}
	assertNotStopping(t, m)
	m, start := drive(t, m, press(tea.KeyEnter, 0, ""))
	if start == nil {
		t.Fatal("retry sent no prompt")
	}
	m, cmd := drive(t, m, startReply(t, start))
	m = runResults(t, m, cmd)
	if len(caller.calls) != 2 || caller.calls[1].method != "turn/start" || m.thread.state != stateRunning {
		t.Fatalf("retry inherited the stop: calls %+v, state %q", caller.calls, m.thread.state)
	}
	if calls := interruptCalls(caller); len(calls) != 0 {
		t.Fatalf("interrupt calls = %+v, want none", calls)
	}
	assertNotStopping(t, m)
}

func TestEarlyInterruptOnASuccessorTurnDispatchesOnce(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m.thread.id = "t1"
	m.input.composer.SetValue("work")
	m, start := drive(t, m, press(tea.KeyEnter, 0, ""))
	if start == nil {
		t.Fatal("Enter sent no prompt")
	}
	m, cmd := drive(t, m, startReply(t, start))
	m = runResults(t, m, cmd)
	if m.thread.state != stateRunning {
		t.Fatalf("setup state = %q, want running", m.thread.state)
	}
	m = firstEscArms(t, m, caller)
	m, cmd = drive(t, m, press(tea.KeyEscape, 0, ""))
	m = runResults(t, m, cmd)
	wantFirst := rpc.TurnInterruptParams{ThreadID: "t1", TurnID: "turn-1"}
	assertInterruptParams(t, caller, wantFirst)
	m, _ = drive(t, m, turnCompleted("interrupted"))
	assertNotStopping(t, m)

	m.input.composer.SetValue("again")
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	m = firstEscArms(t, m, caller)
	m, cmd = drive(t, m, press(tea.KeyEscape, 0, ""))
	m = runResults(t, m, cmd)
	if len(caller.calls) != 2 {
		t.Fatalf("calls = %+v, want no new calls beyond the first interrupt", caller.calls)
	}
	assertQuietRunning(t, m)
	assertStopping(t, m)

	m, cmd = drive(t, m, resultMsg{op: "send", value: &rpc.TurnStartResponse{Turn: rpc.Turn{ID: "turn-2", Status: "inProgress"}}})
	m = runResults(t, m, cmd)
	wantSecond := rpc.TurnInterruptParams{ThreadID: "t1", TurnID: "turn-2"}
	assertInterruptParams(t, caller, wantFirst, wantSecond)
	assertStopping(t, m)
	if m.thread.state != stateRunning {
		t.Fatalf("state after successor acceptance = %q, want running", m.thread.state)
	}

	m, _ = drive(t, m, newNotification("turn/completed", []byte(`{"threadId":"t1","turn":{"id":"turn-2","items":[],"status":"interrupted"}}`)))
	if m.thread.state != stateInterrupted {
		t.Fatalf("state after the successor interrupted completion = %q, want stopped", m.thread.state)
	}
	assertNotStopping(t, m)
}
