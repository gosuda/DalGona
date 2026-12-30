package tui

import (
	"errors"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

func TestQueuedAskSurvivesCorrectionExpiryAndDuplicateResolution(t *testing.T) {
	t.Parallel()
	now := time.Date(2040, 1, 1, 12, 0, 0, 0, time.UTC)
	m := newTestModel(nil, Options{})
	m.conn.clock = func() time.Time { return now }
	m.thread.id = "t1"
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	approved := make(chan requestAnswer, 1)
	asked := make(chan requestAnswer, 1)
	m, _ = drive(t, m, queuedApproval("host", "script", approved))
	m, _ = drive(t, m, questionRequest(asked, askBatchInput(t)))
	m, _ = drive(t, m, correctionWarning("t1", "req-1", "answers.q2.text"))
	assertQuestionUnsent(t, asked)
	now = now.Add(72 * time.Second)
	askScreen(t, m, "Approval", "3:00")
	m = askKeys(t, m, "n", "1", "enter", "s", "d", "enter")
	assertApprovalDecision(t, approved, "decline")
	m, _ = drive(t, m, requestResolved("t1", "host", "answered"))
	askScreen(t, m, "Storage", "3:00")
	now = now.Add(time.Second)
	m = askKeys(t, m, "enter", "enter", "s", "enter")
	requireAskReply(t, asked, `{"answers":{"q1":{"picks":["o2"]},"q2":{"text":"7"},"q3":{}}}`)
	now = now.Add(29 * time.Second)
	m, _ = drive(t, m, correctionWarning("t1", "req-1", "answers.q2.text"))
	askScreen(t, m, "Retention", "2:30", "Remove the NUL character from this answer")
	m = askKeys(t, m, "clear", "25")
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: 12})
	askScreen(t, m, "2:30")
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 32, Height: 4})
	tcCheck(t, m, m.screen.method, "queued ask correction")
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	askScreen(t, m, "Retention", "2:30", "25")
	now = now.Add(time.Second)
	m = askKeys(t, m, "enter", "enter", "enter")
	requireAskReply(t, asked, `{"answers":{"q1":{"picks":["o2"]},"q2":{"text":"25"},"q3":{}}}`)
	now = now.Add(151 * time.Second)
	askScreen(t, m, "0:00", "Answer sent", "Waiting for the host")
	m = askKeys(t, m, "enter", "d", "enter", "esc")
	assertQuestionUnsent(t, asked)
	m, _ = drive(t, m, correctionWarning("t1", "req-1", "answers.q2.text"))
	now = now.Add(time.Second)
	askScreen(t, m, "Retention", "25", "Remove the NUL character from this answer")
	m = askKeys(t, m, "enter", "enter")
	assertQuestionUnsent(t, asked)
	assertAskWaiting(t, m)
	m, _ = drive(t, m, requestResolved("t1", "req-1", "timedOut"))
	if len(m.approvals) != 0 || m.notice != "Question timed out" {
		t.Fatalf("host timeout left %d cards, notice %q", len(m.approvals), m.notice)
	}
	assertQuestionUnsent(t, asked)
	m, _ = drive(t, m, requestResolved("t1", "req-1", "timedOut"))
	if len(m.approvals) != 0 || m.notice != "Question timed out" {
		t.Fatalf("duplicate timeout changed the closed ask: %d cards, notice %q", len(m.approvals), m.notice)
	}
}

func TestQueuedAskStaleLinkReceiptCannotStealFreshOffer(t *testing.T) {
	t.Parallel()
	now := time.Date(2040, 1, 1, 12, 0, 0, 0, time.UTC)
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m.conn.product = "dal"
	m.conn.clock = func() time.Time { return now }
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m, _ = drive(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}`)))
	approved := make(chan requestAnswer, 1)
	asked := make(chan requestAnswer, 1)
	m, _ = drive(t, m, commandApprovalRequest(approved))
	m, _ = drive(t, m, questionRequest(asked, askBatchInput(t)))
	root, err := newMachineModel(localCatalog{}, Options{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	root.active.model = m
	root.Update(MachinePhase{Link: localLink(), Phase: "offline", Err: errors.New("EOF")})
	m = root.active.model
	if len(m.approvals) != 0 {
		t.Fatalf("%d cards stay open after the connection dropped", len(m.approvals))
	}
	assertErrorAnswer(t, "the approval request", approved)
	assertErrorAnswer(t, "the queued ask", asked)
	freshLink := Link{Endpoint: localMachineID, Generation: 2}
	root.Update(MachinePhase{Link: freshLink, Phase: "connected"})
	stale := make(chan requestAnswer, 1)
	root.Update(machineMsg{link: localLink(), body: questionRequest(stale, askBatchInput(t))})
	assertErrorAnswer(t, "the stale receipt", stale)
	fresh := make(chan requestAnswer, 1)
	root.Update(machineMsg{link: freshLink, body: questionRequest(fresh, askBatchInput(t))})
	askScreen(t, root.active.model, "Storage")
	root.Update(machineMsg{link: localLink(), body: requestResolved("t1", "req-1", "timedOut")})
	askScreen(t, root.active.model, "Storage")
	now = now.Add(2 * time.Second)
	m = askKeys(t, root.active.model, "enter", "enter", "s", "enter")
	root.active.model = m
	requireAskReply(t, fresh, `{"answers":{"q1":{"picks":["o2"]},"q2":{"text":"7"},"q3":{}}}`)
	assertQuestionUnsent(t, stale)
	root.Update(machineMsg{link: freshLink, body: requestResolved("t1", "req-1", "timedOut")})
	askScreen(t, root.active.model, "Answer sent")
	snapshot := resumedTurn()
	seq := root.active.model.pendingState().seq
	snapshot.resumeSeq = seq
	root.Update(machineMsg{link: freshLink, body: resultMsg{op: "resumed", seq: seq, value: snapshot}})
	if len(root.active.model.approvals) != 0 || root.active.model.notice != "Question timed out" {
		t.Fatalf("held fresh resolution left %d cards, notice %q", len(root.active.model.approvals), root.active.model.notice)
	}
	root.Update(machineMsg{link: freshLink, body: requestResolved("t1", "req-1", "timedOut")})
	late := make(chan requestAnswer, 1)
	root.Update(machineMsg{link: freshLink, body: questionRequest(late, askBatchInput(t))})
	assertErrorAnswer(t, "the redelivered resolved request", late)
	if len(root.active.model.approvals) != 0 || root.active.model.notice != "Question timed out" {
		t.Fatalf("duplicate resolution or redelivery changed the closed ask: %d cards, notice %q", len(root.active.model.approvals), root.active.model.notice)
	}
}

func TestExpiredQueuedAskStaysInertAcrossSizesAndGrow(t *testing.T) {
	t.Parallel()
	now := time.Unix(2_000_000_000, 0)
	m := timedAskModel(t, &now)
	answer := make(chan requestAnswer, 1)
	offer := questionRequest(answer, askVerdicts)
	offer.receivedAt = now.Add(-298 * time.Second)
	m, _ = drive(t, m, offer)
	now = now.Add(time.Second - time.Nanosecond)
	m = askKeys(t, m, "n", "enter")
	now = now.Add(time.Second)
	sizes := [][2]int{{160, 48}, {120, 40}, {80, 24}, {60, 15}, {40, 12}, {32, 5}, {32, 4}, {32, 3}, {32, 2}, {32, 1}, {1, 12}}
	for _, size := range sizes {
		m, _ = drive(t, m, tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		tcCheck(t, m, m.screen.method, "expired ask")
		m = askKeys(t, m, "enter")
		assertQuestionUnsent(t, answer)
		if len(m.approvals) != 1 {
			t.Fatalf("expired ask closed at %dx%d: %d cards", size[0], size[1], len(m.approvals))
		}
	}
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	tcCheck(t, m, m.screen.method, "expired ask grown")
	assertAskWaiting(t, m)
	assertQuestionUnsent(t, answer)
}
