package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func linkedModel() model {
	m := runningModel(new(fakeCaller))
	m.conn.link = Link{Endpoint: "proof", Generation: 1}
	m.conn.threadOpen = true
	return m
}

func TestPromptLostOnAMachineLinkIsNotRestored(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"send", "steer", "followup"} {
		m := linkedModel()
		m, _ = drive(t, m, resultMsg{op: op, text: "rm -rf build", err: errors.New("the machine connection has ended")})
		if got := m.input.composer.Value(); got != "" || len(m.queue) != 0 {
			t.Fatalf("%s: draft %q and queue %q, want neither refilled with a prompt whose outcome is unknown", op, got, queuedTexts(m.queue))
		}
		if m.thread.state == stateFailed || !m.noticeError || strings.Contains(strings.ToLower(m.notice), "retry") {
			t.Fatalf("%s: uncertain delivery was treated as a rejection: %s, %q", op, m.thread.state, m.notice)
		}
		assertContains(t, m.notice, "outcome unknown", "/resume", "before resending", "history")
	}
}

func TestExplicitUnknownOutcomeNeverRestoresOrRequeues(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"send", "steer", "followup"} {
		m := linkedModel()
		m.thread.title = "Review estimates"
		m.input.composer.SetValue("new draft")
		m.queue = []followup{{text: "later"}}
		m.applyResult(resultMsg{op: op, text: "already sent", err: rpc.NativeKind(rpc.ErrorUnknownOutcome)})
		if m.input.composer.Value() != "new draft" || len(m.queue) != 1 || m.queue[0].text != "later" {
			t.Fatalf("%s restored text with an unknown effect: composer %q, queue %v", op, m.input.composer.Value(), m.queue)
		}
		assertContains(t, m.notice, "outcome unknown", "/resume", "Review estimates", "before resending", "history")
	}
}

func TestUnknownDeliveryStaysHeldAcrossIdle(t *testing.T) {
	t.Parallel()
	for _, reply := range []resultMsg{
		{op: "send", err: rpc.NativeKind(rpc.ErrorUnknownOutcome)},
		{op: "followup", err: rpc.NativeKind(rpc.ErrorUnknownOutcome)},
		{op: "send", value: new(rpc.TurnStartResponse)},
		{op: "followup", value: new(rpc.TurnStartResponse)},
	} {
		op := reply.op
		client := new(deliveryCaller)
		m := panelPicker(t, client)
		m.queue = queued("held")
		reply.text = "uncertain"
		m, _ = drive(t, m, reply)
		assertContains(t, m.View().WindowTitle, "Unknown")
		assertContains(t, m.notice, "/resume")
		m = deliverEvent(t, m, newNotification("thread/status/changed", []byte(`{"threadId":"t1","status":{"type":"idle"},"seq":4}`)))
		assertContains(t, m.View().WindowTitle, "Unknown")
		m = deliverEvent(t, typeText(t, m, "later"), press(tea.KeyEnter, tea.ModAlt, ""))
		if sent := startedDrafts(t, client); len(sent) != 0 {
			t.Fatalf("%s: idle released an unconfirmed queue: %q", op, sent)
		}
		m = deliverEvent(t, m, press(tea.KeyEnter, 0, ""))
		if sent := startedDrafts(t, client); len(sent) != 1 || sent[0] != "t1:held" {
			t.Fatalf("%s: explicit release sent %q instead of the first held draft", op, sent)
		}
		if left := queuedTexts(m.queue); len(left) != 1 || left[0] != "later" {
			t.Fatalf("%s: release must leave the later draft queued, got %q", op, left)
		}
	}
}

func TestPromptRejectedOnAMachineLinkIsRestored(t *testing.T) {
	t.Parallel()
	rejected := &rpc.RPCError{Code: -32600, Message: "thread is busy"}
	m := linkedModel()
	m, _ = drive(t, m, resultMsg{op: "send", text: "first", err: rejected})
	if got := m.input.composer.Value(); got != "first" {
		t.Fatalf("draft after a rejected send = %q, want the text restored", got)
	}
	m = linkedModel()
	m, _ = drive(t, m, resultMsg{op: "steer", text: "second", err: rejected})
	if got := m.input.composer.Value(); got != "second" {
		t.Fatalf("draft after a rejected steer = %q, want the text restored", got)
	}
	m = linkedModel()
	m, _ = drive(t, m, resultMsg{op: "followup", text: "third", err: rejected})
	if got := queuedTexts(m.queue); len(got) != 1 || got[0] != "third" {
		t.Fatalf("queue after a rejected follow-up = %q, want the follow-up restored", got)
	}
}

func TestUnknownSteerOutcomeIsNotRestoredOrResent(t *testing.T) {
	t.Parallel()
	caller := &turnFeedbackCaller{steerErr: rpc.NativeKind(rpc.ErrorUnknownOutcome)}
	m := runningFeedbackModel(t, caller)
	m, cmd := dispatchSteer(t, m, "secret correction")
	if !slices.Contains(historyTexts(m), "secret correction") {
		t.Fatalf("history = %q, want the posted steer text preserved", historyTexts(m))
	}
	m = typeText(t, m, "newer draft")
	m = runCommand(t, m, cmd, "missing unknown steer answer")
	checkUnknownSteerOutcome(t, m, caller)
	m, _ = drive(t, m, newNotification("turn/completed", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"completed"}}`)))
	checkUnknownSteerNotResent(t, m, caller)
}

func checkUnknownSteerOutcome(t *testing.T, m model, caller *turnFeedbackCaller) {
	t.Helper()
	if got := m.input.composer.Value(); got != "newer draft" {
		t.Fatalf("composer after unknown steer = %q, want the newer draft unchanged", got)
	}
	if m.thread.steerAccepted {
		t.Fatal("unknown steer outcome set steerAccepted, want false")
	}
	if got := steeringEntries(m); len(got) != 0 {
		t.Fatalf("unknown steer committed Steering receipts %+v, want none", got)
	}
	if !m.noticeError {
		t.Fatalf("noticeError after unknown steer = false, want true: %q", m.notice)
	}
	assertContains(t, m.notice, "outcome unknown", "/resume", "before resending", "history")
	if n := methodCallCount(caller, "turn/steer"); n != 1 {
		t.Fatalf("turn/steer calls after unknown outcome = %d, want exactly 1", n)
	}
}

func checkUnknownSteerNotResent(t *testing.T, m model, caller *turnFeedbackCaller) {
	t.Helper()
	if n := methodCallCount(caller, "turn/steer"); n != 1 {
		t.Fatalf("turn completion resent an unknown steer: calls = %d, want 1", n)
	}
	if got := m.input.composer.Value(); got != "newer draft" {
		t.Fatalf("composer after turn completion = %q, want the newer draft unchanged", got)
	}
	if !slices.Contains(historyTexts(m), "secret correction") {
		t.Fatalf("history after turn completion = %q, want the posted steer text preserved", historyTexts(m))
	}
}

func TestKnownSteerFailureRestoresDraftAheadOfNewerText(t *testing.T) {
	t.Parallel()
	caller := &turnFeedbackCaller{steerErr: &rpc.RPCError{Code: -32600, Message: "thread is busy"}}
	m := runningFeedbackModel(t, caller)
	m, cmd := dispatchSteer(t, m, "first correction")
	m = typeText(t, m, "newer")
	m = runCommand(t, m, cmd, "missing rejected steer answer")
	if got := m.input.composer.Value(); got != "first correction\nnewer" {
		t.Fatalf("composer after known steer failure = %q, want the failed draft ahead of the newer text", got)
	}
	if m.thread.steerAccepted {
		t.Fatal("rejected steer set steerAccepted, want false")
	}
	if got := steeringEntries(m); len(got) != 0 {
		t.Fatalf("rejected steer committed Steering receipts %+v, want none", got)
	}
	if !m.noticeError {
		t.Fatalf("noticeError after rejected steer = false, want true: %q", m.notice)
	}
	assertContains(t, m.notice, "busy")
	if n := methodCallCount(caller, "turn/steer"); n != 1 {
		t.Fatalf("turn/steer calls after rejection = %d, want exactly 1", n)
	}
	m, _ = drive(t, m, newNotification("turn/completed", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"completed"}}`)))
	if n := methodCallCount(caller, "turn/steer"); n != 1 {
		t.Fatalf("turn completion resent a rejected steer: calls = %d, want 1", n)
	}
	if got := m.input.composer.Value(); got != "first correction\nnewer" {
		t.Fatalf("composer after turn completion = %q, want the restored draft unchanged", got)
	}
}
