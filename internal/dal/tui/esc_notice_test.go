package tui

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func escNoticeModel(state, draft string) (model, *fakeCaller) {
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m.thread.id = "t1"
	m.thread.state = state
	m.input.composer.SetValue(draft)
	return m, caller
}

func assertQuietEscNotice(t *testing.T, state, draft, want string) {
	t.Helper()
	m, caller := escNoticeModel(state, draft)
	m, command := drive(t, m, press(tea.KeyEscape, 0, ""))
	if command != nil {
		m, _ = drive(t, m, command())
	}
	if m.notice != want {
		t.Fatalf("notice = %q, want %q", m.notice, want)
	}
	if m.thread.interruptPending {
		t.Fatalf("quiet Esc in state %q set interruptPending, want false", state)
	}
	if got := m.input.composer.Value(); got != draft {
		t.Fatalf("draft = %q, want %q", got, draft)
	}
	if len(caller.calls) != 0 {
		t.Fatalf("Esc sent %q, want no request", caller.calls[0].method)
	}
	assertShown(t, m, want)
}

func TestEscNoticeNamesState(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		state string
		draft string
		want  string
	}{
		{name: "stopped", state: stateInterrupted, want: "stopped; nothing to interrupt"},
		{name: "stopped with a draft", state: stateInterrupted, draft: "keep me", want: "stopped; nothing to interrupt"},
		{name: "failed", state: stateFailed, want: "failed; nothing to interrupt"},
		{name: "failed with a draft", state: stateFailed, draft: "keep me", want: "failed; nothing to interrupt"},
		{name: "idle with a draft", state: stateIdle, draft: "keep me", want: "idle, draft kept; nothing to interrupt"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			assertQuietEscNotice(t, test.state, test.draft, test.want)
		})
	}
}

func TestEscNoticeIdleEmptyDraftKeepsRewindHint(t *testing.T) {
	t.Parallel()
	m, caller := escNoticeModel(stateIdle, "")
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if strings.Contains(m.notice, "nothing to interrupt") {
		t.Fatalf("notice = %q on an empty idle prompt, want the rewind hint only", m.notice)
	}
	if m.hint.text != "Esc again to rewind" || len(caller.calls) != 0 {
		t.Fatalf("hint = %q after %d calls, want Esc again to rewind and no request", m.hint.text, len(caller.calls))
	}
}

func TestEscNoticeIdleEmptyDraftWithoutThreadIsSilent(t *testing.T) {
	t.Parallel()
	m, caller := escNoticeModel(stateIdle, "")
	m.thread.id = ""
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if m.notice != "" || m.hint.text != "" || len(caller.calls) != 0 {
		t.Fatalf("notice %q, hint %q, %d calls; want a silent Esc", m.notice, m.hint.text, len(caller.calls))
	}
}

func assertEscInterruptsLiveState(t *testing.T, state string) {
	t.Helper()
	m, caller := escNoticeModel(state, "keep me")
	m.thread.turnID = "turn-1"
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if m.hint.text != "Esc again to interrupt" {
		t.Fatalf("first Esc hint = %q, want Esc again to interrupt", m.hint.text)
	}
	entries := len(m.out.entries)
	m, command := drive(t, m, press(tea.KeyEscape, 0, ""))
	m = runCommand(t, m, command, "the second Esc sent no request")
	assertInterruptParams(t, caller, rpc.TurnInterruptParams{ThreadID: "t1", TurnID: "turn-1"})
	if m.thread.state != state {
		t.Fatalf("state = %q after the second Esc, want %q", m.thread.state, state)
	}
	if m.notice != "" {
		t.Fatalf("notice = %q after the second Esc, want empty", m.notice)
	}
	if got := len(m.out.entries); got != entries {
		t.Fatalf("journal entries = %d after the second Esc, want unchanged %d", got, entries)
	}
	assertStopping(t, m)
	if got := m.input.composer.Value(); got != "keep me" {
		t.Fatalf("composer = %q after the second Esc, want %q", got, "keep me")
	}
}

func TestEscInterruptsEveryLiveState(t *testing.T) {
	t.Parallel()
	for _, state := range []string{stateRunning, stateAwaitingApproval, stateAwaitingInput} {
		t.Run(strings.ReplaceAll(state, " ", "-"), func(t *testing.T) {
			t.Parallel()
			assertEscInterruptsLiveState(t, state)
		})
	}
}

func TestEscInIdlePromptWithDraftStaysInert(t *testing.T) {
	t.Parallel()
	m, caller := escNoticeModel(stateIdle, "keep me")
	for range 2 {
		m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
		if m.hint.text != "" || m.hint.pending != "" {
			t.Fatalf("hint %q, pending %q after Esc over a draft, want none", m.hint.text, m.hint.pending)
		}
		if m.list != nil {
			t.Fatalf("Esc over a draft opened the %q list", m.list.kind)
		}
		if m.notice != "idle, draft kept; nothing to interrupt" {
			t.Fatalf("notice = %q", m.notice)
		}
	}
	if got := m.input.composer.Value(); got != "keep me" || len(caller.calls) != 0 {
		t.Fatalf("draft %q after %d calls, want the draft kept and no request", got, len(caller.calls))
	}
}

func TestStopTurnNamesEveryStateWithoutATurn(t *testing.T) {
	t.Parallel()
	for state, want := range map[string]string{
		stateIdle:         "idle; nothing to interrupt",
		stateInterrupted:  "stopped; nothing to interrupt",
		stateFailed:       "failed; nothing to interrupt",
		stateDisconnected: "offline; nothing to interrupt",
	} {
		m, caller := escNoticeModel(state, "")
		m.stopTurn()
		if m.notice != want {
			t.Fatalf("state %q: notice = %q, want %q", state, m.notice, want)
		}
		if m.thread.interruptPending {
			t.Fatalf("state %q: interruptPending = true after a quiet interrupt, want false", state)
		}
		if len(caller.calls) != 0 {
			t.Fatalf("state %q: interrupt sent %q, want no request", state, caller.calls[0].method)
		}
	}
}

func TestWhitespaceOnlyPromptCountsAsEmpty(t *testing.T) {
	t.Parallel()
	m, caller := escNoticeModel(stateIdle, " \t ")
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if m.hint.text != "Esc again to rewind" || m.notice != "" {
		t.Fatalf("Esc over whitespace: hint %q, notice %q, want the rewind hint only", m.hint.text, m.notice)
	}
	m, _ = drive(t, m, press('c', tea.ModCtrl, ""))
	if m.hint.text != "Ctrl+C again to exit" {
		t.Fatalf("Ctrl+C over whitespace: hint = %q, want Ctrl+C again to exit", m.hint.text)
	}
	if got := m.input.history.entries; len(got) != 0 || len(caller.calls) != 0 {
		t.Fatalf("history %#v and %d calls over a whitespace prompt, want none", got, len(caller.calls))
	}
}

func retryWaitEndedBy(t *testing.T, caller *fakeCaller, state string) model {
	t.Helper()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	m := newTestModel(caller, Options{})
	m.conn.clock = func() time.Time { return now }
	m, _ = drive(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}`)))
	m, _ = drive(t, m, newNotification("dalgona/retry/wait", []byte(`{"threadId":"t1","turnId":"turn-1","remainingMs":125000}`)))
	if state == stateDisconnected {
		m = loseLink(t, m, errors.New("connection reset"))
		return m
	}
	m.setState(state)
	return m
}

func TestEscDuringARetryWaitSendsNothingForAnEndedTurn(t *testing.T) {
	t.Parallel()
	for state, want := range map[string]string{
		stateDisconnected: "",
		stateFailed:       "failed; nothing to interrupt",
		stateInterrupted:  "stopped; nothing to interrupt",
	} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			caller := new(fakeCaller)
			m, command := drive(t, retryWaitEndedBy(t, caller, state), press(tea.KeyEscape, 0, ""))
			if command != nil {
				m, _ = drive(t, m, command())
			}
			if len(caller.calls) != 0 {
				t.Fatalf("Esc in state %q sent %q, want no request", state, caller.calls[0].method)
			}
			if want != "" && m.notice != want {
				t.Fatalf("notice = %q, want %q", m.notice, want)
			}
		})
	}
}

func TestCtrlCAndExitStillWorkWhileStopping(t *testing.T) {
	t.Parallel()
	m, caller := escNoticeModel(stateRunning, "keep me")
	m.thread.turnID = "turn-1"
	m = firstEscArms(t, m, caller)
	m, command := drive(t, m, press(tea.KeyEscape, 0, ""))
	m = runCommand(t, m, command, "the second Esc sent no request")
	assertStopping(t, m)

	m, _ = drive(t, m, press('c', tea.ModCtrl, ""))
	if got := m.input.composer.Value(); got != "" {
		t.Fatalf("composer = %q after Ctrl+C, want empty", got)
	}
	if entries := m.input.history.entries; len(entries) != 1 || entries[0].text != "keep me" {
		t.Fatalf("history entries = %v, want one entry %q", entries, "keep me")
	}
	if m.hint.text != "Draft saved to history · Ctrl+C again to exit" {
		t.Fatalf("hint = %q after Ctrl+C, want %q", m.hint.text, "Draft saved to history · Ctrl+C again to exit")
	}
	if calls := interruptCalls(caller); len(calls) != 1 {
		t.Fatalf("interrupt calls = %v, want exactly one", calls)
	}
	assertStopping(t, m)

	m, _ = drive(t, m, hintExpiredMsg{id: m.hint.id})
	assertStopping(t, m)

	m = typeKeys(t, m, "/exit")
	m, _ = updateWithCommand(t, m, press(tea.KeyEnter, 0, ""))
	if !m.quitting {
		t.Fatal("m.quitting = false after /exit while stopping, want true")
	}
	if m.thread.interruptPending {
		t.Fatal("interruptPending = true after /exit while stopping, want false")
	}
	if calls := interruptCalls(caller); len(calls) != 1 {
		t.Fatalf("interrupt calls = %v after /exit, want exactly one", calls)
	}
}

func promptReplyForOp(t *testing.T, command tea.Cmd, op string) resultMsg {
	t.Helper()
	for _, msg := range commandMsgs(command) {
		if reply, ok := msg.(resultMsg); ok && reply.op == op {
			return reply
		}
	}
	t.Fatalf("missing %s reply", op)
	return resultMsg{}
}

func TestSameThreadTurnStartSuccessStillBindsAfterEarlyStarted(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m.thread.id = "A"
	m.thread.state = stateIdle
	m.input.composer.SetValue("A prompt")
	m, command := drive(t, m, press(tea.KeyEnter, 0, ""))
	reply := promptReplyForOp(t, command, "send")
	reply.value.(*rpc.TurnStartResponse).Turn.ID = "a-turn"
	m, _ = drive(t, m, newNotification("turn/started", []byte(`{"threadId":"A","turn":{"id":"a-turn","items":[],"status":"inProgress"}}`)))
	m.thread.interruptPending = true
	m, command = drive(t, m, reply)
	m = runResults(t, m, command)
	if m.thread.id != "A" || m.thread.turnID != "a-turn" || m.thread.state != stateRunning {
		t.Fatalf("thread %q turn %q state %q, want A/a-turn/running", m.thread.id, m.thread.turnID, m.thread.state)
	}
	if m.notice != "" || m.noticeError {
		t.Fatalf("notice = %q error %t, want none", m.notice, m.noticeError)
	}
	if calls := interruptCalls(caller); len(calls) != 1 {
		t.Fatalf("interrupt calls = %v, want exactly one", calls)
	}
	assertInterruptParams(t, caller, rpc.TurnInterruptParams{ThreadID: "A", TurnID: "a-turn"})
	if !m.thread.interruptPending || m.thread.interruptSent != (rpc.TurnInterruptParams{ThreadID: "A", TurnID: "a-turn"}) {
		t.Fatalf("interruptPending = %t, interruptSent = %+v, want pending stop for A/a-turn", m.thread.interruptPending, m.thread.interruptSent)
	}
}

func rejectedSteerReplyAfterCompletion(t *testing.T, successorTurn string) (model, *turnFeedbackCaller, resultMsg) {
	t.Helper()
	caller := &turnFeedbackCaller{}
	m := runningFeedbackModel(t, caller)
	m, command := dispatchSteer(t, m, "correction text")
	reply := promptReplyForOp(t, command, "steer")
	reply.err = &rpc.RPCError{Code: -32600, Message: "thread is busy"}
	m, _ = drive(t, m, newNotification("turn/completed", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"completed"}}`)))
	if successorTurn != "" {
		started := []byte(`{"threadId":"t1","turn":{"id":"` + successorTurn + `","items":[],"status":"inProgress"}}`)
		m, _ = drive(t, m, newNotification("turn/started", started))
	}
	m.input.composer.SetValue("newer draft")
	return m, caller, reply
}

func assertLateSteerRejectionNotAccepted(t *testing.T, m model, caller *turnFeedbackCaller) {
	t.Helper()
	if m.thread.steerAccepted || len(steeringEntries(m)) != 0 {
		t.Fatalf("rejected steer was accepted: steerAccepted %t receipts %d", m.thread.steerAccepted, len(steeringEntries(m)))
	}
	requireCallCount(t, caller, "turn/steer", 1)
}

func TestKnownSteerRejectionAfterCompletionRestoresText(t *testing.T) {
	t.Parallel()
	t.Run("no successor", func(t *testing.T) {
		t.Parallel()
		m, caller, reply := rejectedSteerReplyAfterCompletion(t, "")
		m, _ = drive(t, m, reply)
		if got := m.input.composer.Value(); got != "correction text\nnewer draft" {
			t.Fatalf("composer = %q, want the rejected steer ahead of the newer draft", got)
		}
		assertContains(t, m.notice, "busy")
		assertLateSteerRejectionNotAccepted(t, m, caller)
	})
	t.Run("with successor", func(t *testing.T) {
		t.Parallel()
		m, caller, reply := rejectedSteerReplyAfterCompletion(t, "turn-2")
		m, _ = drive(t, m, reply)
		if got := m.input.composer.Value(); got != "newer draft" {
			t.Fatalf("composer = %q, want the successor draft untouched", got)
		}
		if strings.Contains(m.notice, "busy") {
			t.Fatalf("notice = %q, want the successor steer rejection ignored", m.notice)
		}
		assertLateSteerRejectionNotAccepted(t, m, caller)
	})
}
