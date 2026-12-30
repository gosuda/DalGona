package tui

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func liveTurnModel(t *testing.T, caller caller) model {
	t.Helper()
	m := newTestModel(caller, Options{})
	m.thread.id = "t1"
	m, _ = drive(t, m, turnStartedMsg())
	return m
}

func interruptCalls(caller *fakeCaller) []rpc.TurnInterruptParams {
	var out []rpc.TurnInterruptParams
	for _, call := range caller.calls {
		if call.method != "turn/interrupt" {
			continue
		}
		params, _ := call.params.(rpc.TurnInterruptParams)
		out = append(out, params)
	}
	return out
}

func assertStopping(t *testing.T, m model) {
	t.Helper()
	if !m.thread.interruptPending {
		t.Fatalf("interrupt not pending in state %q, want Stopping", m.thread.state)
	}
	assertContains(t, liveRowText(m), "Stopping")
}

func assertNotStopping(t *testing.T, m model) {
	t.Helper()
	if m.thread.interruptPending {
		t.Fatalf("interrupt still pending in state %q, want settled", m.thread.state)
	}
	if row := liveRowText(m); strings.Contains(row, "Stopping") {
		t.Fatalf("live row %q still shows Stopping, want the settled state", row)
	}
}

func acceptedStop(t *testing.T, m model, caller *fakeCaller) (model, tea.Cmd) {
	t.Helper()
	m = firstEscArms(t, m, caller)
	entries := len(m.out.entries)
	m, command := drive(t, m, press(tea.KeyEscape, 0, ""))
	if command == nil {
		t.Fatal("the second Esc sent no request")
	}
	if !m.thread.interruptPending {
		t.Fatal("the second Esc did not mark the stop pending")
	}
	if m.notice != "" || m.noticeError {
		t.Fatalf("notice %q, error %t after the second Esc, want none", m.notice, m.noticeError)
	}
	if len(m.out.entries) != entries {
		t.Fatalf("the second Esc journaled %d rows, want no growth from Stopping", len(m.out.entries)-entries)
	}
	assertStopping(t, m)
	return m, command
}

func assertInterruptParams(t *testing.T, caller *fakeCaller, want ...rpc.TurnInterruptParams) {
	t.Helper()
	calls := interruptCalls(caller)
	if len(calls) != len(want) {
		t.Fatalf("interrupt calls = %+v, want %+v", calls, want)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Fatalf("interrupt calls = %+v, want %+v", calls, want)
		}
	}
}

func assertQuietRunning(t *testing.T, m model) {
	t.Helper()
	if m.thread.state != stateRunning {
		t.Fatalf("state = %q, want running", m.thread.state)
	}
	if m.notice != "" || m.noticeError {
		t.Fatalf("notice %q, error %t, want none", m.notice, m.noticeError)
	}
}

func assertNoJournalGrowth(t *testing.T, m model, entries int) {
	t.Helper()
	if len(m.out.entries) != entries {
		t.Fatalf("journaled %d rows, want no growth", len(m.out.entries)-entries)
	}
}

func assertErrorNotice(t *testing.T, m model, want string) {
	t.Helper()
	if m.notice != want || !m.noticeError {
		t.Fatalf("notice = %q, error %t, want %q as an error", m.notice, m.noticeError, want)
	}
}

func pressEscWhilePending(t *testing.T, m model) model {
	t.Helper()
	for range 2 {
		var command tea.Cmd
		m, command = drive(t, m, press(tea.KeyEscape, 0, ""))
		m = runResults(t, m, command)
	}
	return m
}

func interruptReply(t *testing.T, command tea.Cmd) resultMsg {
	t.Helper()
	var reply resultMsg
	found := false
	for _, msg := range commandMsgs(command) {
		if result, ok := msg.(resultMsg); ok && result.op == "interrupt" {
			reply = result
			found = true
		}
	}
	if !found {
		t.Fatal("dispatched interrupt sent no interrupt reply")
	}
	return reply
}

func assertSecondEscSettles(t *testing.T, status string, wantState string, wantWord string) {
	t.Helper()
	caller := new(fakeCaller)
	m := liveTurnModel(t, caller)
	m, command := acceptedStop(t, m, caller)
	if m.thread.state != stateRunning {
		t.Fatalf("state before the reply = %q, want running", m.thread.state)
	}
	entries := len(m.out.entries)
	m = runCommand(t, m, command, "the second Esc sent no request")
	wantTurn := rpc.TurnInterruptParams{ThreadID: "t1", TurnID: "turn-1"}
	assertInterruptParams(t, caller, wantTurn)
	assertQuietRunning(t, m)
	assertNoJournalGrowth(t, m, entries)
	assertStopping(t, m)
	m = pressEscWhilePending(t, m)
	assertInterruptParams(t, caller, wantTurn)
	assertStopping(t, m)
	m, _ = drive(t, m, turnCompleted(status))
	if m.thread.state != wantState {
		t.Fatalf("state after the host settled it = %q, want %q", m.thread.state, wantState)
	}
	assertNotStopping(t, m)
	assertContains(t, liveRowText(m), wantWord)
}

func TestSecondEscShowsStoppingUntilTheHostEndsTheTurn(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name      string
		status    string
		wantState string
		wantWord  string
	}{
		{name: "interrupted", status: "interrupted", wantState: stateInterrupted, wantWord: "Stopped"},
		{name: "racing completed", status: "completed", wantState: stateIdle, wantWord: "Done"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			assertSecondEscSettles(t, test.status, test.wantState, test.wantWord)
		})
	}
}

func TestFailedInterruptNamesHowToTryAgain(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := liveTurnModel(t, caller)
	m, command := acceptedStop(t, m, caller)
	reply := interruptReply(t, command)
	if reply.turnID != "turn-1" {
		t.Fatalf("dispatched interrupt reply turn %q, want turn-1", reply.turnID)
	}
	m, _ = drive(t, m, resultMsg{op: "interrupt", text: "t1", turnID: "turn-1", err: errors.New("turn turn-1 is not running")})
	want := "Interrupt failed: turn turn-1 is not running. If the turn is still running, press Esc twice, or press Esc once during a retry wait."
	assertErrorNotice(t, m, want)
	if m.thread.state != stateRunning {
		t.Fatalf("state after a failed interrupt = %q, want running", m.thread.state)
	}
	assertNotStopping(t, m)
	assertShown(t, m, want)
	m = firstEscArms(t, m, caller)
	m, command = drive(t, m, press(tea.KeyEscape, 0, ""))
	m = runCommand(t, m, command, "retrying the stop sent no request")
	wantTurn := rpc.TurnInterruptParams{ThreadID: "t1", TurnID: "turn-1"}
	assertInterruptParams(t, caller, wantTurn, wantTurn)
	if m.thread.state != stateRunning {
		t.Fatalf("state after the retried acknowledgement = %q, want running", m.thread.state)
	}
	assertStopping(t, m)
}

func TestFailedInterruptOfAnEarlierTurnShowsNothing(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := liveTurnModel(t, caller)
	m, command := acceptedStop(t, m, caller)
	m, _ = drive(t, m, resultMsg{op: "interrupt", text: "t1", turnID: "turn-old", err: errors.New("turn turn-old is not running")})
	if m.notice != "" || m.noticeError || m.thread.state != stateRunning {
		t.Fatalf("notice %q, error %t, state %q after a failed interrupt of an earlier turn, want none and running", m.notice, m.noticeError, m.thread.state)
	}
	assertStopping(t, m)
	m = runCommand(t, m, command, "the second Esc sent no request")
	if calls := interruptCalls(caller); len(calls) != 1 || calls[0].TurnID != "turn-1" {
		t.Fatalf("interrupt calls = %+v, want one for turn-1", calls)
	}
	assertStopping(t, m)
}

func TestUnboundInterruptFailureCannotClearPendingStop(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := liveTurnModel(t, caller)
	m, command := acceptedStop(t, m, caller)
	entries := len(m.out.entries)
	m, _ = drive(t, m, resultMsg{op: "interrupt", text: "t1", err: errors.New("interrupt outcome unknown")})
	if m.notice != "" || m.noticeError || m.thread.state != stateRunning {
		t.Fatalf("notice %q, error %t, state %q after an unbound interrupt failure, want none and running", m.notice, m.noticeError, m.thread.state)
	}
	assertStopping(t, m)
	assertNoJournalGrowth(t, m, entries)
	m = pressEscWhilePending(t, m)
	assertStopping(t, m)
	assertNoJournalGrowth(t, m, entries)
	m = runCommand(t, m, command, "the second Esc sent no request")
	wantTurn := rpc.TurnInterruptParams{ThreadID: "t1", TurnID: "turn-1"}
	assertInterruptParams(t, caller, wantTurn)
	assertQuietRunning(t, m)
	assertStopping(t, m)
	m, _ = drive(t, m, turnCompleted("interrupted"))
	if m.thread.state != stateInterrupted {
		t.Fatalf("state after the host settled it = %q, want %q", m.thread.state, stateInterrupted)
	}
	assertNotStopping(t, m)
	assertContains(t, liveRowText(m), "Stopped")
}

func TestStaleInterruptRepliesCannotChangeASuccessorTurn(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := liveTurnModel(t, caller)
	m, command := acceptedStop(t, m, caller)
	m = runCommand(t, m, command, "the second Esc sent no request")
	m, _ = drive(t, m, turnCompleted("interrupted"))
	assertNotStopping(t, m)
	m, _ = drive(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"turn-2","items":[],"status":"inProgress"}}`)))
	m, command = acceptedStop(t, m, caller)
	m = runCommand(t, m, command, "the second Esc sent no request for the successor")
	if calls := interruptCalls(caller); len(calls) != 2 || calls[1].TurnID != "turn-2" {
		t.Fatalf("interrupt calls = %+v, want stops for turn-1 and turn-2", calls)
	}
	for _, stale := range []resultMsg{
		{op: "interrupt", text: "t1", turnID: "turn-1"},
		{op: "interrupt", text: "t2", turnID: "turn-2"},
		{op: "interrupt", text: "t1", turnID: "turn-1", err: errors.New("turn turn-1 is not running")},
		{op: "interrupt", text: "t2", turnID: "turn-2", err: errors.New("turn turn-2 is not running")},
	} {
		m, _ = drive(t, m, stale)
		if m.notice != "" || m.noticeError || m.thread.state != stateRunning {
			t.Fatalf("stale reply %+v changed the successor: notice %q, error %t, state %q", stale, m.notice, m.noticeError, m.thread.state)
		}
		assertStopping(t, m)
	}
	if calls := interruptCalls(caller); len(calls) != 2 {
		t.Fatalf("stale replies sent %+v, want no new stop", calls)
	}
	m, _ = drive(t, m, newNotification("turn/completed", []byte(`{"threadId":"t1","turn":{"id":"turn-2","items":[],"status":"completed"}}`)))
	if m.thread.state != stateIdle {
		t.Fatalf("state after the successor completed = %q, want idle", m.thread.state)
	}
	assertNotStopping(t, m)
	assertContains(t, liveRowText(m), "Done")
}

func reopenTurn(t *testing.T, m model) model {
	t.Helper()
	m.setThread("t2")
	m.setThread("t1")
	m, _ = drive(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}`)))
	return m
}

func TestInterruptSurvivesLeavingAndReturning(t *testing.T) {
	t.Parallel()
	t.Run("current thread", func(t *testing.T) {
		t.Parallel()
		caller := new(fakeCaller)
		m := liveTurnModel(t, caller)
		m, command := acceptedStop(t, m, caller)
		reply := interruptReply(t, command)
		m = reopenTurn(t, m)
		assertStopping(t, m)
		m = pressEscWhilePending(t, m)
		assertInterruptParams(t, caller, rpc.TurnInterruptParams{ThreadID: "t1", TurnID: "turn-1"})
		m, _ = drive(t, m, reply)
		assertStopping(t, m)
		m, _ = drive(t, m, turnCompleted("interrupted"))
		assertNotStopping(t, m)
		assertLiveState(t, m, "Stopped")
	})
	t.Run("child before adoption with an unrelated thread between", func(t *testing.T) {
		t.Parallel()
		caller := new(fakeCaller)
		m := runningModel(caller)
		want := rpc.TurnInterruptParams{ThreadID: "child", TurnID: "turn-9"}
		m, command := escOnCardHoldReply(t, m, childCardRequest)
		reply := interruptReply(t, command)
		m.setThread("t2")
		m = visitChildTurn(t, m)
		assertStopping(t, m)
		m = pressEscWhilePending(t, m)
		assertInterruptParams(t, caller, want)
		m, _ = drive(t, m, reply)
		assertStopping(t, m)
		m, _ = drive(t, m, turnCompletedNotification("child", "turn-9"))
		assertNotStopping(t, m)
	})
	t.Run("adopted child leaves and returns", func(t *testing.T) {
		t.Parallel()
		caller := new(fakeCaller)
		m := runningModel(caller)
		want := rpc.TurnInterruptParams{ThreadID: "child", TurnID: "turn-9"}
		m, command := escOnCardHoldReply(t, m, childCardRequest)
		reply := interruptReply(t, command)
		m = visitChildTurn(t, m)
		assertStopping(t, m)
		m.setThread("t2")
		m = visitChildTurn(t, m)
		assertStopping(t, m)
		m = pressEscWhilePending(t, m)
		assertInterruptParams(t, caller, want)
		m, _ = drive(t, m, reply)
		assertStopping(t, m)
	})
}

func TestInterruptFailureAfterLeavingAndReturningShowsErrorAndAllowsRetry(t *testing.T) {
	t.Parallel()
	t.Run("current thread", func(t *testing.T) {
		t.Parallel()
		caller := new(fakeCaller)
		m := liveTurnModel(t, caller)
		m, command := acceptedStop(t, m, caller)
		reply := interruptReply(t, command)
		m = reopenTurn(t, m)
		assertStopping(t, m)
		reply.err = errors.New("context deadline exceeded")
		m, _ = drive(t, m, reply)
		assertErrorNotice(t, m, "Interrupt failed: context deadline exceeded. If the turn is still running, press Esc twice, or press Esc once during a retry wait.")
		assertNotStopping(t, m)
		m = freshStopOnCurrentTurn(t, m, caller)
		want := rpc.TurnInterruptParams{ThreadID: "t1", TurnID: "turn-1"}
		assertInterruptParams(t, caller, want, want)
		assertStopping(t, m)
	})
	t.Run("adopted child thread", func(t *testing.T) {
		t.Parallel()
		caller := new(fakeCaller)
		m := runningModel(caller)
		want := rpc.TurnInterruptParams{ThreadID: "child", TurnID: "turn-9"}
		m, command := escOnCardHoldReply(t, m, childCardRequest)
		failure := interruptReply(t, command)
		m = visitChildTurn(t, m)
		assertStopping(t, m)
		failure.err = errors.New("turn turn-9 is not running")
		m, _ = drive(t, m, failure)
		assertErrorNotice(t, m, "Interrupt failed: turn turn-9 is not running. If the turn is still running, press Esc twice, or press Esc once during a retry wait.")
		assertNotStopping(t, m)
		m = freshStopOnCurrentTurn(t, m, caller)
		assertInterruptParams(t, caller, want, want)
		assertStopping(t, m)
	})
}

func TestLateInterruptFailureAfterTheTurnEndedShowsNothing(t *testing.T) {
	t.Parallel()
	t.Run("current thread", func(t *testing.T) {
		t.Parallel()
		caller := new(fakeCaller)
		m := liveTurnModel(t, caller)
		m, command := acceptedStop(t, m, caller)
		reply := interruptReply(t, command)
		m, _ = drive(t, m, reply)
		m, _ = drive(t, m, turnCompleted("interrupted"))
		if m.thread.state != stateInterrupted {
			t.Fatalf("state after the host ended the turn = %q, want interrupted", m.thread.state)
		}
		entries := len(m.out.entries)
		reply.err = errors.New("turn turn-1 is not running")
		m, _ = drive(t, m, reply)
		if m.notice != "" || m.noticeError {
			t.Fatalf("notice %q, error %t after a late failure, want none", m.notice, m.noticeError)
		}
		assertNotStopping(t, m)
		assertNoJournalGrowth(t, m, entries)
	})
	t.Run("adopted child thread", func(t *testing.T) {
		t.Parallel()
		caller := new(fakeCaller)
		m := runningModel(caller)
		m, command := escOnCardHoldReply(t, m, childCardRequest)
		reply := interruptReply(t, command)
		m = visitChildTurn(t, m)
		m, _ = drive(t, m, reply)
		m, _ = drive(t, m, turnCompletedNotification("child", "turn-9"))
		assertNotStopping(t, m)
		entries := len(m.out.entries)
		reply.err = errors.New("turn turn-9 is not running")
		m, _ = drive(t, m, reply)
		if m.notice != "" || m.noticeError {
			t.Fatalf("notice %q, error %t after a late failure, want none", m.notice, m.noticeError)
		}
		assertNotStopping(t, m)
		assertNoJournalGrowth(t, m, entries)
	})
}

func TestTurnReportedStartedAgainAfterFailureStaysEnded(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := liveTurnModel(t, caller)
	want := rpc.TurnInterruptParams{ThreadID: "t1", TurnID: "turn-1"}
	m, command := acceptedStop(t, m, caller)
	old := interruptReply(t, command)
	m, _ = drive(t, m, newNotification("turn/completed", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"failed"}}`)))
	if m.thread.state != stateFailed {
		t.Fatalf("state after the failed completion = %q, want failed", m.thread.state)
	}
	assertNotStopping(t, m)
	m, _ = drive(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}`)))
	if m.thread.state != stateFailed {
		t.Fatalf("state after the turn was reported started again = %q, want failed", m.thread.state)
	}
	if command := m.interruptTurn("t1", "turn-1"); command != nil {
		t.Fatal("interrupt sent for an ended turn reported started again")
	}
	assertInterruptParams(t, caller, want)
	notice, noticeError := m.notice, m.noticeError
	entries := len(m.out.entries)
	old.err = errors.New("context deadline exceeded")
	m, _ = drive(t, m, old)
	if m.notice != notice || m.noticeError != noticeError {
		t.Fatalf("notice %q, error %t after the late failure, want %q, %t", m.notice, m.noticeError, notice, noticeError)
	}
	assertNotStopping(t, m)
	assertNoJournalGrowth(t, m, entries)
}

func TestDisconnectClearsPendingStop(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := liveTurnModel(t, caller)
	m, command := acceptedStop(t, m, caller)
	m = runCommand(t, m, command, "the second Esc sent no request")
	assertStopping(t, m)
	m = loseLink(t, m, errors.New("connection reset"))
	if m.thread.state != stateDisconnected {
		t.Fatalf("state after the disconnect = %q, want offline", m.thread.state)
	}
	assertNotStopping(t, m)
	m, command = drive(t, m, press(tea.KeyEscape, 0, ""))
	runResults(t, m, command)
	if calls := interruptCalls(caller); len(calls) != 1 {
		t.Fatalf("Esc after the disconnect sent %+v, want no new stop", calls)
	}
}

func assertLiveState(t *testing.T, m model, want string) {
	t.Helper()
	row := stripANSI(m.liveRow())
	if fields := strings.Fields(row); len(fields) < 2 || fields[1] != want {
		t.Fatalf("live row = %q, want state %q", row, want)
	}
}

func TestEarlyInterruptShowsStoppingUntilTurnOutcome(t *testing.T) {
	t.Parallel()
	for status, word := range map[string]string{"completed": "Done", "failed": "Failed"} {
		t.Run(status, func(t *testing.T) {
			t.Parallel()
			m, reply := interruptBeforeStartReply(t, new(fakeCaller))
			assertLiveState(t, m, "Stopping")
			m, cmd := drive(t, m, reply)
			m.noticef("another notice")
			assertLiveState(t, m, "Stopping")
			m = runCommand(t, m, cmd, "missing deferred interrupt")
			assertLiveState(t, m, "Stopping")
			event := `{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"` + status + `"}}`
			m, _ = drive(t, m, newNotification("turn/completed", []byte(event)))
			assertLiveState(t, m, word)
		})
	}
}

func TestIdleDuringKnownInterruptWaitsForCompletion(t *testing.T) {
	t.Parallel()
	m := liveTurnModel(t, new(fakeCaller))
	cmd := m.stopTurn()
	m, _ = drive(t, m, newNotification("thread/status/changed", []byte(`{"threadId":"t1","status":{"type":"idle"},"seq":3}`)))
	assertLiveState(t, m, "Stopping")
	m = runCommand(t, m, cmd, "missing interrupt")
	assertLiveState(t, m, "Stopping")
	m, _ = drive(t, m, turnCompletedMsg())
	assertLiveState(t, m, "Done")
}

func TestRepeatedInterruptCannotUndoAcknowledgement(t *testing.T) {
	t.Parallel()
	m := liveTurnModel(t, new(fakeCaller))
	cmd := m.stopTurn()
	if m.stopTurn() != nil {
		t.Error("sent a second interrupt before the first reply")
	}
	m = runCommand(t, m, cmd, "missing interrupt")
	m, _ = drive(t, m, resultMsg{op: "interrupt", text: "t1", turnID: "turn-1", err: errors.New("already stopping")})
	assertLiveState(t, m, "Stopping")
	if m.noticeError {
		t.Fatalf("late failure replaced acknowledgement: %q", m.notice)
	}
	m, _ = drive(t, m, newNotification("turn/completed", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"interrupted"}}`)))
	assertLiveState(t, m, "Stopped")
}
