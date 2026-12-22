package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

func interruptedRunningModel(t *testing.T) model {
	t.Helper()
	caller := new(fakeCaller)
	m := newModel(caller, Options{}, nil)
	m.thread.id = "t1"
	m.thread.turnID = "turn-1"
	m.thread.state = stateRunning
	m = firstEscArms(t, m, caller)
	m, command := drive(t, m, press(tea.KeyEscape, 0, ""))
	m = runCommand(t, m, command, "Esc did not interrupt the active turn")
	return m
}

func TestIdleStatusAfterInterruptKeepsStopped(t *testing.T) {
	t.Parallel()
	m := interruptedRunningModel(t)
	m, _ = drive(t, m, newNotification("turn/completed", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"interrupted"}}`)))
	m, _ = drive(t, m, newNotification("thread/status/changed", []byte(`{"threadId":"t1","status":{"type":"idle"},"seq":3}`)))
	if got := stripANSI(m.liveRow()); !strings.Contains(got, "Stopped") {
		t.Fatalf("live row after an interrupted turn and an idle status = %q, want Stopped", got)
	}
}

func TestInterruptPendingShowsStoppingUntilTurnEnds(t *testing.T) {
	t.Parallel()
	m := interruptedRunningModel(t)
	row := stripANSI(m.liveRow())
	if !strings.Contains(row, "Stopping") || strings.Contains(row, "Stopped") {
		t.Fatalf("live row while the interrupt is pending = %q, want Stopping and not Stopped", row)
	}
	if strings.Contains(dockText(m), "interrupt requested") {
		t.Fatalf("dock while the interrupt is pending carries the removed notice text:\n%s", dockText(m))
	}
	for _, entry := range m.out.entries {
		if strings.Contains(stripANSI(entry.text), "interrupt requested") {
			t.Fatalf("committed row = %q, want no printed interrupt notice", entry.text)
		}
	}
	m, _ = drive(t, m, newNotification("thread/status/changed", []byte(`{"threadId":"t1","status":{"type":"idle"},"seq":2}`)))
	if got := stripANSI(m.liveRow()); !strings.Contains(got, "Stopping") {
		t.Fatalf("live row after an early idle status = %q, want Stopping until the turn ends", got)
	}
	m, _ = drive(t, m, newNotification("turn/completed", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"interrupted"}}`)))
	row = stripANSI(m.liveRow())
	if !strings.Contains(row, "Stopped") || strings.Contains(row, "Stopping") {
		t.Fatalf("live row after the interrupted turn ended = %q, want Stopped and not Stopping", row)
	}
}

func TestInterruptPendingTagMonoFillTracksState(t *testing.T) {
	t.Parallel()
	m := interruptedRunningModel(t)
	m.screen.theme = newTheme(themeNight, false)
	tag := m.liveTag()
	if !strings.Contains(tag, "\x1b[1;7m") {
		t.Fatalf("pending live tag = %q, want bold reverse-video mono styling", tag)
	}
	if got := stripANSI(tag); !strings.Contains(got, "/ Stopping") {
		t.Fatalf("pending live tag = %q, want / Stopping", got)
	}
	waiting := m
	waiting.thread.state = stateAwaitingApproval
	if tag := waiting.liveTag(); strings.Contains(tag, "\x1b[1;7m") {
		t.Fatalf("waiting live tag = %q, want no bold reverse-video mono styling", tag)
	}
	if row := stripANSI(waiting.liveRow()); !strings.Contains(row, "Needs approval") {
		t.Fatalf("live row while awaiting approval = %q, want Needs approval", row)
	}
	m, _ = drive(t, m, newNotification("turn/completed", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"interrupted"}}`)))
	if tag := m.liveTag(); strings.Contains(tag, "\x1b[1;7m") {
		t.Fatalf("live tag after the interrupted turn ended = %q, want no bold reverse-video mono styling", tag)
	}
}

func TestIdleStatusAfterFailedTurnKeepsFailed(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newModel(caller, Options{}, nil)
	m.thread.id = "t1"
	m.thread.turnID = "turn-1"
	m.thread.state = stateRunning
	m, _ = drive(t, m, newNotification("turn/completed", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"failed"}}`)))
	m, _ = drive(t, m, newNotification("thread/status/changed", []byte(`{"threadId":"t1","status":{"type":"idle"},"seq":3}`)))
	if got := stripANSI(m.liveRow()); !strings.Contains(got, "Failed") {
		t.Fatalf("live row after a failed turn and an idle status = %q, want Failed", got)
	}
}

func TestQuestionLiveRowSaysAnswerNotApproval(t *testing.T) {
	t.Parallel()
	m, _ := openQuestion(t, questionParamsJSON)
	row := stripANSI(m.liveRow())
	if !strings.Contains(row, "Needs an answer") {
		t.Fatalf("live row while a question waits = %q, want the answer wording", row)
	}
	if strings.Contains(row, "Needs approval") {
		t.Fatalf("live row while a question waits = %q, want no approval wording", row)
	}
	if got := strings.Count(row, "Waiting"); got != 1 {
		t.Fatalf("live row repeats Waiting %d times: %q", got, row)
	}
	if got := cellCount(m, row); got > m.screen.width-1 {
		t.Fatalf("live row is %d cells: %q", got, row)
	}
}

func TestWaitingStatesNameTheirReason(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		state  string
		reason string
	}{
		{stateAwaitingApproval, "Needs approval"},
		{stateAwaitingInput, "Needs an answer"},
	} {
		m := liveModel(t, &now)
		m.thread.state = tc.state
		row := stripANSI(m.liveRow())
		if !strings.Contains(row, tc.reason) {
			t.Fatalf("live row in %s = %q, want %q", tc.state, row, tc.reason)
		}
		if got := strings.Count(row, "Waiting"); got != 1 {
			t.Fatalf("live row in %s repeats Waiting %d times: %q", tc.state, got, row)
		}
	}
}

func TestZeroElapsedCompletionShowsDoneWithoutVerified(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m.conn.clock = func() time.Time { return now }
	m.screen.width = 120
	m, _ = drive(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}`)))
	m, _ = drive(t, m, newNotification("item/completed", []byte(`{"threadId":"t1","turnId":"turn-1","item":{"type":"commandExecution","id":"check","command":"go test","status":"completed","exitCode":0}}`)))
	m, _ = drive(t, m, newNotification("turn/completed", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"completed"}}`)))
	row := stripANSI(m.liveRow())
	if !strings.Contains(row, "Done") {
		t.Fatalf("live row after a zero-elapsed completion = %q, want Done", row)
	}
	if strings.Contains(dockText(m), "Verified") {
		t.Fatalf("dock after a passing command claims Verified:\n%s", dockText(m))
	}
	if strings.Contains(row, "0ms") {
		t.Fatalf("live row after completion shows a zero elapsed it should keep silent: %q", row)
	}
}
