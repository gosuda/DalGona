package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func retryNoticeModel(t *testing.T) model {
	t.Helper()
	m := newTestModel(nil, Options{})
	m.screen.width = 160
	m, _ = drive(t, m, turnStartedMsg())
	m, _ = drive(t, m, newNotification("error", []byte(`{"threadId":"t1","turnId":"turn-1","willRetry":true,"error":{"message":"model request failed (retry, status 429); retry 1 in 2000 ms"}}`)))
	if !m.noticeRetry || m.noticeError || !strings.Contains(m.notice, "model request failed (retry, status 429)") {
		t.Fatalf("retry notice = %q, error %t, want the retry notice as a plain notice", m.notice, m.noticeError)
	}
	return m
}

func turnCompleted(status string) notificationMsg {
	return newNotification("turn/completed", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"`+status+`"}}`))
}

func TestRetryNoticeEndsWhenItsTurnCompletes(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"completed", "interrupted"} {
		t.Run(status, func(t *testing.T) {
			t.Parallel()
			m := retryNoticeModel(t)
			m, _ = drive(t, m, turnCompleted(status))
			if m.notice != "" {
				t.Fatalf("notice after a %s turn = %q, want none", status, m.notice)
			}
			if row := stripANSI(m.liveRow()); strings.Contains(row, "model request failed") {
				t.Fatalf("live row after a %s turn = %q, want no retry notice", status, row)
			}
		})
	}
}

func TestFailedTurnKeepsItsFailureNotice(t *testing.T) {
	t.Parallel()
	m := retryNoticeModel(t)
	m, _ = drive(t, m, newNotification("error", []byte(`{"threadId":"t1","turnId":"turn-1","willRetry":false,"error":{"message":"stream reset"}}`)))
	m, _ = drive(t, m, turnCompleted("failed"))
	if !strings.Contains(m.notice, "retry the turn, /resume t1, or /new") || !m.noticeError {
		t.Fatalf("notice after a failed turn = %q, error %t, want the failure notice", m.notice, m.noticeError)
	}
}

func TestTurnCompletionKeepsAnotherNotice(t *testing.T) {
	t.Parallel()
	m := retryNoticeModel(t)
	otherNotice := fmt.Sprintf("Queued%s1 of 32", m.iconSet().separator)
	m.noticef("%s", otherNotice)
	m, _ = drive(t, m, turnCompleted("completed"))
	if m.notice != otherNotice {
		t.Fatalf("notice after the turn = %q, want the notice that replaced the retry notice", m.notice)
	}
}

func TestAsyncQuotaErrorOffersModelNotRetry(t *testing.T) {
	t.Parallel()
	m := retryNoticeModel(t)
	m.screen.width = 240
	m.queue = append(m.queue, followup{text: "later"})
	failure := newNotification("error", []byte(`{"threadId":"t1","turnId":"turn-1","willRetry":false,"error":{"message":"quota exhausted: insufficient_quota"}}`))
	m, _ = drive(t, m, failure)
	m, _ = drive(t, m, failure)
	if !m.noticeError || !strings.Contains(m.notice, "/model to switch") || !strings.Contains(m.notice, "Restore quota") || strings.Contains(m.notice, "retry the turn") {
		t.Fatalf("notice after a quota error = %q, error %t, want a quota notice offering /model to switch, without retrying the turn", m.notice, m.noticeError)
	}
	m, _ = drive(t, m, press(tea.KeyLeft, 0, ""))
	m, _ = drive(t, m, turnCompleted("failed"))
	if got := entriesWithText(m, "/model to switch"); len(got) != 1 {
		t.Fatalf("quota recovery rows after failed completion = %d, want one", len(got))
	}
	assertContains(t, stripANSI(m.liveRow()), "Enter sends next", "1 held")
	if len(m.queue) != 1 {
		t.Fatalf("queue after a failed turn = %d, want the follow-up held", len(m.queue))
	}
}

func TestAsyncExpiredSignInOffersLogin(t *testing.T) {
	t.Parallel()
	m := retryNoticeModel(t)
	m, _ = drive(t, m, newNotification("error", []byte(`{"threadId":"t1","turnId":"turn-1","willRetry":false,"error":{"message":"authentication failed: token expired"}}`)))
	if !m.noticeError || !strings.Contains(m.notice, "/login to sign in") || strings.Contains(m.notice, "retry the turn") {
		t.Fatalf("notice after an authentication error = %q, error %t, want an authentication notice offering /login to sign in, without retrying the turn", m.notice, m.noticeError)
	}
}

func TestAsyncUnknownOutcomeOffersResumeInspect(t *testing.T) {
	t.Parallel()
	m := retryNoticeModel(t)
	m, _ = drive(t, m, newNotification("error", []byte(`{"threadId":"t1","turnId":"turn-1","willRetry":false,"error":{"message":"outcome unknown: provider stream ended before the result was recorded"}}`)))
	if !m.noticeError || !strings.Contains(strings.ToLower(m.notice), "outcome unknown") || !strings.Contains(m.notice, "/resume to inspect") || !strings.Contains(m.notice, "before resending") {
		t.Fatalf("notice after an unknown-outcome error = %q, error %t, want an outcome-unknown notice offering /resume to inspect before resending", m.notice, m.noticeError)
	}
	if m.noticeAction != "/resume to inspect before resending" {
		t.Fatalf("notice action after an unknown-outcome error = %q, want /resume to inspect before resending", m.noticeAction)
	}
}

func attemptItemStartedMsg() notificationMsg {
	return newNotification("item/started", []byte(`{"threadId":"t1","turnId":"turn-1","startedAtMs":1,"item":{"type":"agentMessage","id":"a1","text":""}}`))
}

func attemptDeltaMsg(text string) notificationMsg {
	return newNotification("item/agentMessage/delta", []byte(fmt.Sprintf(`{"threadId":"t1","turnId":"turn-1","itemId":"a1","delta":%q}`, text)))
}

func attemptCompletedMsg(text string) notificationMsg {
	return newNotification("item/completed", []byte(fmt.Sprintf(`{"threadId":"t1","turnId":"turn-1","completedAtMs":2,"item":{"type":"agentMessage","id":"a1","text":%q}}`, text)))
}

func attemptModel(t *testing.T) model {
	t.Helper()
	m := newTestModel(nil, Options{})
	m.screen.width = 160
	m, _ = drive(t, m, turnStartedMsg())
	m, _ = drive(t, m, attemptItemStartedMsg())
	return m
}

func entryContaining(t *testing.T, m model, mark string) string {
	t.Helper()
	for _, text := range entryTexts(m.out.entries) {
		if strings.Contains(text, mark) {
			return text
		}
	}
	t.Fatalf("no committed entry contains %q; entries:\n%s", mark, strings.Join(entryTexts(m.out.entries), "\n---\n"))
	return ""
}

func TestStaleTurnErrorsDoNotFailOrSeparateCurrentTurn(t *testing.T) {
	t.Parallel()
	m := attemptModel(t)
	m, _ = drive(t, m, attemptDeltaMsg("hel"))
	m, _ = drive(t, m, newNotification("error", []byte(`{"threadId":"t1","turnId":"turn-9","willRetry":false,"error":{"message":"boom"}}`)))
	if strings.Contains(m.notice, "boom") || m.thread.state != stateRunning {
		t.Fatalf("stale error changed the current turn: notice = %q, state = %q, want notice without boom and state running", m.notice, m.thread.state)
	}
	m, _ = drive(t, m, attemptDeltaMsg("lo world\n\n"))
	m, _ = drive(t, m, attemptCompletedMsg("hello world\n\n"))
	m, _ = drive(t, m, docSnapshotNotification(t, "t1", "a1", "hello world\n\n"))
	entryContaining(t, m, "hello world")

	m = attemptModel(t)
	m, _ = drive(t, m, attemptDeltaMsg("alp"))
	m, _ = drive(t, m, newNotification("error", []byte(`{"threadId":"t1","turnId":"turn-9","willRetry":true,"error":{"message":"boom"}}`)))
	m, _ = drive(t, m, attemptDeltaMsg("ha\n\n"))
	m, _ = drive(t, m, attemptCompletedMsg("alpha\n\n"))
	m, _ = drive(t, m, docSnapshotNotification(t, "t1", "a1", "alpha\n\n"))
	for _, text := range entryTexts(m.out.entries) {
		if strings.Contains(text, "alp") && !strings.Contains(text, "alpha") {
			t.Fatalf("stale retry error split the current attempt: %q", text)
		}
	}
	entryContaining(t, m, "alpha")
}

func TestRetryLineFormat(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		left time.Duration
		want string
	}{
		{108 * time.Second, "Esc stops · retry in 1m 48s"},
		{107*time.Second + 200*time.Millisecond, "Esc stops · retry in 1m 48s"},
		{61 * time.Second, "Esc stops · retry in 1m 01s"},
		{59 * time.Second, "Esc stops · retry in 0m 59s"},
		{time.Millisecond, "Esc stops · retry in 0m 01s"},
		{0, "Esc stops · retry in 0m 00s"},
	} {
		if got := retryLine(tc.left); got != tc.want {
			t.Errorf("retryLine(%s) = %q, want %q", tc.left, got, tc.want)
		}
	}
}

func assertSingleInterrupt(t *testing.T, caller *fakeCaller) {
	t.Helper()
	if len(caller.calls) != 1 {
		t.Fatalf("RPC calls = %d, want exactly 1", len(caller.calls))
	}
	call := caller.calls[0]
	params, ok := call.params.(rpc.TurnInterruptParams)
	if call.method != "turn/interrupt" || !ok || params != (rpc.TurnInterruptParams{ThreadID: "t1", TurnID: "turn-1"}) {
		t.Fatalf("interrupt call = %s %T %+v, want turn/interrupt with rpc.TurnInterruptParams{ThreadID: \"t1\", TurnID: \"turn-1\"}", call.method, call.params, call.params)
	}
}

func TestRetryWaitLineAndSingleEscInterrupt(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m.conn.clock = func() time.Time { return now }
	m.screen.width = 120
	m, _ = drive(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}`)))
	m, _ = drive(t, m, newNotification("dalgona/retry/wait", []byte(`{"threadId":"t1","turnId":"turn-1","remainingMs":108000}`)))
	if row := stripANSI(m.liveRow()); !strings.Contains(row, "Esc stops · retry in 1m 48s") {
		t.Fatalf("live row during retry wait = %q, want Esc stops · retry in 1m 48s", row)
	}
	now = now.Add(time.Second)
	if row := stripANSI(m.liveRow()); !strings.Contains(row, "Esc stops · retry in 1m 47s") {
		t.Fatalf("live row 1s into retry wait = %q, want Esc stops · retry in 1m 47s", row)
	}
	m, cmd := drive(t, m, press(tea.KeyEscape, 0, ""))
	if cmd == nil {
		t.Fatal("Esc during retry wait returned no command, want turn/interrupt command")
	}
	if len(caller.calls) != 0 {
		t.Fatalf("Esc update made %d RPC calls before its command ran, want 0", len(caller.calls))
	}
	m = runCommand(t, m, cmd, "Esc during retry wait sent nothing")
	assertSingleInterrupt(t, caller)
	assertStopping(t, m)
}
