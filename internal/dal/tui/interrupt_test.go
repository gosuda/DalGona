package tui

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const wantInterruptNotice = "interrupt requested; wait for turn completion before sending"

func liveTurnModel(t *testing.T, caller caller) model {
	t.Helper()
	m := newTestModel(caller, Options{})
	m.thread.id = "t1"
	m, _ = drive(t, m, turnStartedMsg())
	return m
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

func TestSecondEscShowsTheInterruptAtOnce(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := liveTurnModel(t, caller)
	assertLiveState(t, m, "Working")
	m = firstEscArms(t, m, caller)
	m, command := drive(t, m, press(tea.KeyEscape, 0, ""))
	if command == nil {
		t.Fatal("the second Esc sent no request")
	}
	if m.notice != wantInterruptNotice || m.noticeError {
		t.Fatalf("notice before the reply = %q, error %t, want %q", m.notice, m.noticeError, wantInterruptNotice)
	}
	if m.thread.state != stateRunning {
		t.Fatalf("state before the reply = %q, want running", m.thread.state)
	}
	assertLiveState(t, m, "Stopping")
	m = runCommand(t, m, command, "the second Esc sent no request")
	last := caller.calls[len(caller.calls)-1]
	params, _ := last.params.(rpc.TurnInterruptParams)
	if last.method != "turn/interrupt" || params.TurnID != "turn-1" || m.thread.state != stateInterrupted {
		t.Fatalf("call %q %+v, state %q, want turn/interrupt for turn-1 and acknowledged interrupt", last.method, last.params, m.thread.state)
	}
	m.noticef("another notice")
	assertLiveState(t, m, "Stopping")
	m, _ = drive(t, m, newNotification("turn/completed", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"interrupted"}}`)))
	assertLiveState(t, m, "Stopped")
}

func TestIdleDuringKnownInterruptWaitsForCompletion(t *testing.T) {
	t.Parallel()
	m := liveTurnModel(t, new(fakeCaller))
	cmd := m.interrupt()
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
	cmd := m.interrupt()
	if m.interrupt() != nil {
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

func TestFailedInterruptNamesHowToTryAgain(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := firstEscArms(t, liveTurnModel(t, caller), caller)
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	assertLiveState(t, m, "Stopping")
	m, _ = drive(t, m, resultMsg{op: "interrupt", turnID: "turn-1", err: errors.New("turn turn-1 is not running")})
	want := "Interrupt failed: turn turn-1 is not running. If the turn is still running, press Esc twice."
	if m.notice != want || !m.noticeError {
		t.Fatalf("notice = %q, error %t, want %q as an error", m.notice, m.noticeError, want)
	}
	if m.thread.state != stateRunning {
		t.Fatalf("state after a failed interrupt = %q, want running", m.thread.state)
	}
	assertLiveState(t, m, "Working")
	assertShown(t, m, want)
	retry := m.interrupt()
	m = runCommand(t, m, retry, "failed interrupt blocked retry")
	assertLiveState(t, m, "Stopping")
}

func TestFailedInterruptOfAnEarlierTurnShowsNothing(t *testing.T) {
	t.Parallel()
	m := liveTurnModel(t, new(fakeCaller))
	m, _ = drive(t, m, resultMsg{op: "interrupt", turnID: "turn-old", err: errors.New("turn turn-old is not running")})
	if m.notice != "" || m.thread.state != stateRunning {
		t.Fatalf("notice %q, state %q after a failed interrupt of an earlier turn, want none and running", m.notice, m.thread.state)
	}
}

func TestFailedInterruptSentBeforeTheTurnIdWasKnownShowsTheFailure(t *testing.T) {
	t.Parallel()
	m := liveTurnModel(t, new(fakeCaller))
	m, _ = drive(t, m, resultMsg{op: "interrupt", err: errors.New("missing turnId")})
	want := "Interrupt failed: missing turnId. If the turn is still running, press Esc twice."
	if m.notice != want || !m.noticeError {
		t.Fatalf("notice = %q, error %t, want %q as an error", m.notice, m.noticeError, want)
	}
}
