package tui

import (
	"errors"
	"fmt"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func escOnCard(t *testing.T, m model, caller *fakeCaller, request string) (model, rpc.TurnInterruptParams) {
	t.Helper()
	answer := make(chan requestAnswer, 1)
	m, _ = drive(t, m, serverRequestMsg{method: "item/commandExecution/requestApproval", params: []byte(request), answer: answer})
	m = armModel(m)
	m, command := drive(t, m, press(tea.KeyEscape, 0, ""))
	select {
	case got := <-answer:
		want := rpc.CommandExecutionRequestApprovalResponse{Decision: "cancel"}
		if got.err != nil || got.value != want {
			t.Fatalf("Esc answered %#v, want the cancel decision", got)
		}
	default:
		t.Fatal("Esc left the approval request unanswered")
	}
	m = runCommand(t, m, command, "Esc on the card sent no request")
	if len(caller.calls) == 0 {
		t.Fatal("Esc on the card sent no request")
	}
	last := caller.calls[len(caller.calls)-1]
	params, ok := last.params.(rpc.TurnInterruptParams)
	if !ok || last.method != "turn/interrupt" {
		t.Fatalf("Esc on the card sent %q %#v, want turn/interrupt", last.method, last.params)
	}
	return m, params
}

func TestEscOnCardOverOpenListInterruptsTheTurn(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := runningModel(caller)
	m.openList(&listPanel{kind: "models", title: "Models"})
	m, params := escOnCard(t, m, caller, `{"threadId":"t1","turnId":"turn-1","itemId":"cmd1","startedAtMs":1,"command":"go test ./..."}`)
	if want := (rpc.TurnInterruptParams{ThreadID: "t1", TurnID: "turn-1"}); params != want {
		t.Fatalf("turn/interrupt params = %#v, want %#v", params, want)
	}
	if m.list == nil {
		t.Fatalf("the list under the card closed on Esc, want it kept open")
	}
	assertQuietRunning(t, m)
	assertStopping(t, m)
	m, _ = drive(t, m, turnCompleted("interrupted"))
	if m.thread.state != stateInterrupted {
		t.Fatalf("state after the host ended the turn = %q, want stopped", m.thread.state)
	}
	assertNotStopping(t, m)
	assertContains(t, liveRowText(m), "Stopped")
}

func TestEscOnCardOfAnotherThreadInterruptsThatThread(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := runningModel(caller)
	m, params := escOnCard(t, m, caller, `{"threadId":"child","turnId":"turn-9","itemId":"cmd1","startedAtMs":1,"command":"go test ./..."}`)
	if want := (rpc.TurnInterruptParams{ThreadID: "child", TurnID: "turn-9"}); params != want {
		t.Fatalf("turn/interrupt params = %#v, want %#v", params, want)
	}
	assertQuietRunning(t, m)
	assertNotStopping(t, m)
}

const (
	childCardRequest  = `{"threadId":"child","turnId":"turn-9","itemId":"cmd1","startedAtMs":1,"command":"go test ./..."}`
	childBCardRequest = `{"threadId":"childB","turnId":"turn-4","itemId":"cmd1","startedAtMs":1,"command":"go test ./..."}`
)

func escOnCardHoldReply(t *testing.T, m model, request string) (model, tea.Cmd) {
	t.Helper()
	answer := make(chan requestAnswer, 1)
	m, _ = drive(t, m, serverRequestMsg{method: "item/commandExecution/requestApproval", params: []byte(request), answer: answer})
	m = armModel(m)
	m, command := drive(t, m, press(tea.KeyEscape, 0, ""))
	select {
	case got := <-answer:
		want := rpc.CommandExecutionRequestApprovalResponse{Decision: "cancel"}
		if got.err != nil || got.value != want {
			t.Fatalf("Esc answered %#v, want the cancel decision", got)
		}
	default:
		t.Fatal("Esc left the approval request unanswered")
	}
	if command == nil {
		t.Fatal("Esc on the card sent no request")
	}
	return m, command
}

func visitChildTurn(t *testing.T, m model) model {
	t.Helper()
	m.setThread("child")
	m, _ = drive(t, m, newNotification("turn/started", []byte(`{"threadId":"child","turn":{"id":"turn-9","items":[],"status":"inProgress"}}`)))
	return m
}

func freshStopOnCurrentTurn(t *testing.T, m model, caller *fakeCaller) model {
	t.Helper()
	m, command := acceptedStop(t, m, caller)
	return runCommand(t, m, command, "the fresh stop sent no request")
}

func TestEscOnChildCardAfterDisconnectDispatchesFreshStopOnRevisit(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := runningModel(caller)
	want := rpc.TurnInterruptParams{ThreadID: "child", TurnID: "turn-9"}
	m, command := escOnCardHoldReply(t, m, childCardRequest)
	assertInterruptParams(t, caller)
	m = loseLink(t, m, errors.New("connection reset"))
	if m.thread.state != stateDisconnected {
		t.Fatalf("state after the disconnect = %q, want offline", m.thread.state)
	}
	assertNotStopping(t, m)
	m = runCommand(t, m, command, "the held stop sent no request")
	assertInterruptParams(t, caller, want)
	if m.thread.state != stateDisconnected {
		t.Fatalf("state after the late acknowledgement = %q, want offline", m.thread.state)
	}
	m.conn.client = caller
	m.thread.state = stateIdle
	m = visitChildTurn(t, m)
	assertQuietRunning(t, m)
	assertNotStopping(t, m)
	m = freshStopOnCurrentTurn(t, m, caller)
	assertInterruptParams(t, caller, want, want)
	assertStopping(t, m)
	m = pressEscWhilePending(t, m)
	assertInterruptParams(t, caller, want, want)
	assertStopping(t, m)
}

func TestChildStopReceiptSurvivesMismatchedFailureAndRetriesAfterMatchingFailure(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := runningModel(caller)
	want := rpc.TurnInterruptParams{ThreadID: "child", TurnID: "turn-9"}
	m, command := escOnCardHoldReply(t, m, childCardRequest)
	failure := interruptReply(t, command)
	m, _ = drive(t, m, resultMsg{op: "interrupt", text: "child", turnID: "turn-8", err: errors.New("turn turn-8 is not running")})
	assertQuietRunning(t, m)
	m = visitChildTurn(t, m)
	assertStopping(t, m)
	assertInterruptParams(t, caller, want)
	m = pressEscWhilePending(t, m)
	assertInterruptParams(t, caller, want)
	assertStopping(t, m)
	failure.err = errors.New("turn turn-9 is not running")
	m, _ = drive(t, m, failure)
	assertErrorNotice(t, m, "Interrupt failed: turn turn-9 is not running. If the turn is still running, press Esc twice, or press Esc once during a retry wait.")
	assertNotStopping(t, m)
	m = freshStopOnCurrentTurn(t, m, caller)
	assertInterruptParams(t, caller, want, want)
	assertStopping(t, m)
}

func TestChildStopReceiptExpiresOnMatchingFailureBeforeRevisit(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := runningModel(caller)
	want := rpc.TurnInterruptParams{ThreadID: "child", TurnID: "turn-9"}
	m, command := escOnCardHoldReply(t, m, childCardRequest)
	failure := interruptReply(t, command)
	failure.err = errors.New("turn turn-9 is not running")
	m, _ = drive(t, m, failure)
	assertQuietRunning(t, m)
	assertNotStopping(t, m)
	m = visitChildTurn(t, m)
	assertQuietRunning(t, m)
	assertNotStopping(t, m)
	m = freshStopOnCurrentTurn(t, m, caller)
	assertInterruptParams(t, caller, want, want)
	assertStopping(t, m)
}

func TestChildStopReceiptSurvivesSupersedingSwitchWithStaleReplies(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := runningModel(caller)
	want := rpc.TurnInterruptParams{ThreadID: "child", TurnID: "turn-9"}
	m, _ = escOnCard(t, m, caller, childCardRequest)
	m.setThread("t2")
	for _, reply := range []resultMsg{
		{op: "interrupt", text: "child", turnID: "turn-9"},
		{op: "interrupt", text: "child", turnID: "turn-9", err: errors.New("turn turn-9 is not running")},
	} {
		m, _ = drive(t, m, reply)
		if m.thread.state != stateIdle || m.notice != "" || m.noticeError {
			t.Fatalf("stale reply %+v changed the switched thread: state %q, notice %q, error %t", reply, m.thread.state, m.notice, m.noticeError)
		}
		assertNotStopping(t, m)
	}
	m = visitChildTurn(t, m)
	assertStopping(t, m)
	m = pressEscWhilePending(t, m)
	assertInterruptParams(t, caller, want)
	m, _ = drive(t, m, turnCompletedNotification("child", "turn-9"))
	assertNotStopping(t, m)
}

func TestChildStopReceiptSurvivesUnrelatedIdleStatus(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := runningModel(caller)
	want := rpc.TurnInterruptParams{ThreadID: "child", TurnID: "turn-9"}
	m, _ = escOnCard(t, m, caller, childCardRequest)
	m, _ = drive(t, m, newNotification("thread/status/changed", []byte(`{"threadId":"t1","status":{"type":"idle"},"seq":1}`)))
	m = visitChildTurn(t, m)
	assertStopping(t, m)
	assertInterruptParams(t, caller, want)
}

func turnCompletedNotification(threadID, turnID string) notificationMsg {
	return newNotification("turn/completed", fmt.Appendf(nil, `{"threadId":%q,"turn":{"id":%q,"items":[],"status":"interrupted"}}`, threadID, turnID))
}

func TestChildStopReceiptExpiresOnExactChildCompletion(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := runningModel(caller)
	want := rpc.TurnInterruptParams{ThreadID: "child", TurnID: "turn-9"}
	m, _ = escOnCard(t, m, caller, childCardRequest)
	entries := len(m.out.entries)
	m, _ = drive(t, m, turnCompletedNotification("child", "turn-9"))
	assertQuietRunning(t, m)
	assertNotStopping(t, m)
	assertNoJournalGrowth(t, m, entries)
	assertInterruptParams(t, caller, want)
	m = visitChildTurn(t, m)
	assertQuietRunning(t, m)
	assertNotStopping(t, m)
	m = freshStopOnCurrentTurn(t, m, caller)
	assertInterruptParams(t, caller, want, want)
	assertStopping(t, m)
}

func TestChildStopReceiptSurvivesMismatchedChildCompletion(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := runningModel(caller)
	want := rpc.TurnInterruptParams{ThreadID: "child", TurnID: "turn-9"}
	m, _ = escOnCard(t, m, caller, childCardRequest)
	entries := len(m.out.entries)
	m, _ = drive(t, m, turnCompletedNotification("other-child", "turn-9"))
	m, _ = drive(t, m, turnCompletedNotification("child", "turn-8"))
	assertQuietRunning(t, m)
	assertNotStopping(t, m)
	assertNoJournalGrowth(t, m, entries)
	assertInterruptParams(t, caller, want)
	m = visitChildTurn(t, m)
	assertStopping(t, m)
	m = pressEscWhilePending(t, m)
	assertInterruptParams(t, caller, want)
	assertStopping(t, m)
}

func TestInterleavedChildStopsKeepFirstReceiptAfterOtherChildFailure(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := runningModel(caller)
	first := rpc.TurnInterruptParams{ThreadID: "child", TurnID: "turn-9"}
	second := rpc.TurnInterruptParams{ThreadID: "childB", TurnID: "turn-4"}
	m, params := escOnCard(t, m, caller, childCardRequest)
	if params != first {
		t.Fatalf("turn/interrupt params = %#v, want %#v", params, first)
	}
	m, command := escOnCardHoldReply(t, m, childBCardRequest)
	failure := interruptReply(t, command)
	assertInterruptParams(t, caller, first, second)
	assertQuietRunning(t, m)
	assertNotStopping(t, m)
	failure.err = errors.New("turn turn-4 is not running")
	m, _ = drive(t, m, failure)
	assertQuietRunning(t, m)
	assertNotStopping(t, m)
	assertInterruptParams(t, caller, first, second)
	m = visitChildTurn(t, m)
	assertStopping(t, m)
	assertInterruptParams(t, caller, first, second)
	m = pressEscWhilePending(t, m)
	assertInterruptParams(t, caller, first, second)
	assertStopping(t, m)
}

func TestChildStopReceiptOnResumeSnapshot(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m, want := escOnCard(t, runningModel(caller), caller, childCardRequest)
	m, _ = drive(t, m, resultMsg{op: "resumed", value: &resumedThread{Thread: rpc.Thread{
		ID: "child", Turns: []rpc.Turn{{ID: "turn-9", Status: rpc.StatusInProgress}},
	}}})
	assertStopping(t, m)
	m = pressEscWhilePending(t, m)
	assertStopping(t, m)
	assertInterruptParams(t, caller, want)
}

func TestAcknowledgedChildStopSurvivesLateFailure(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"before promotion", "after promotion"} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			caller := new(fakeCaller)
			m, want := escOnCard(t, runningModel(caller), caller, childCardRequest)
			if phase == "after promotion" {
				m = visitChildTurn(t, m)
			}
			m, _ = drive(t, m, resultMsg{op: "interrupt", text: want.ThreadID, turnID: want.TurnID, err: errors.New("already stopping")})
			if phase == "before promotion" {
				if m.interruptTurn(want.ThreadID, want.TurnID) != nil {
					t.Fatal("late error allowed another child interrupt")
				}
				m = visitChildTurn(t, m)
			}
			assertQuietRunning(t, m)
			assertStopping(t, m)
			m = pressEscWhilePending(t, m)
			assertInterruptParams(t, caller, want)
		})
	}
}
