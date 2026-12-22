package tui

import (
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

type decisionRebindCase struct {
	name  string
	size  tea.WindowSizeMsg
	armed bool
}

type decisionRebindAsk struct {
	size  tea.WindowSizeMsg
	draft string
	data  string
}

func decisionRebindKeys(t *testing.T) keymap {
	t.Helper()
	keys, err := resolveKeys(map[string]string{
		"review":         "F7",
		"queue_followup": "F3",
		"cycle_mode":     "F2",
	})
	if err != nil {
		t.Fatalf("resolveKeys: %v", err)
	}
	return keys
}

func assertDecisionAnswerSilent(t *testing.T, answer chan requestAnswer, when string) {
	t.Helper()
	select {
	case got := <-answer:
		t.Fatalf("%s sent an answer: %#v", when, got)
	default:
	}
}

func assertRemappedReviewState(t *testing.T, m model, want bool, stage string) {
	t.Helper()
	if got := m.review != nil; got != want {
		t.Fatalf("%s: review open = %v, want %v:\n%s", stage, got, want, stripANSI(m.View().Content))
	}
	if got := m.View().AltScreen; got != want {
		t.Fatalf("%s: alternate screen = %v, want %v:\n%s", stage, got, want, stripANSI(m.View().Content))
	}
}

func assertRemappedReviewOpen(t *testing.T, m model, stage string) {
	t.Helper()
	assertRemappedReviewState(t, m, true, stage)
}

func assertRemappedReviewClosed(t *testing.T, m model, stage string) {
	t.Helper()
	assertRemappedReviewState(t, m, false, stage)
}

func assertApprovalArmedActions(t *testing.T, frame string) {
	t.Helper()
	assertContains(t, frame, "y accept", "n decline", "F7")
}

func assertApprovalWaitingActions(t *testing.T, frame string) {
	t.Helper()
	assertContains(t, frame, "Please wait", "F7")
}

func decisionRebindApproval(t *testing.T, keys keymap, size tea.WindowSizeMsg, now *time.Time) (*fakeCaller, model, chan requestAnswer) {
	t.Helper()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{Approval: "ask", bindings: keys})
	m.conn.clock = func() time.Time { return *now }
	m, _ = drive(t, m, size)
	m, _ = drive(t, m, newNotification("thread/started", []byte(`{"thread":{"id":"t1","name":"demo","preview":"","status":{"type":"idle"},"turns":[]}}`)))
	m, _ = drive(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}`)))
	answer := make(chan requestAnswer, 1)
	m, _ = drive(t, m, commandApprovalRequest(answer))
	if len(m.approvals) != 1 {
		t.Fatalf("approval was not queued: %d open", len(m.approvals))
	}
	return caller, m, answer
}

func decisionRebindQuestion(t *testing.T, keys keymap, now *time.Time, ask decisionRebindAsk) (model, chan requestAnswer) {
	t.Helper()
	answer := make(chan requestAnswer, 1)
	m := newTestModel(nil, Options{Approval: "ask", bindings: keys})
	m.conn.clock = func() time.Time { return *now }
	m, _ = drive(t, m, ask.size)
	if ask.draft != "" {
		m = typeText(t, m, ask.draft)
	}
	m, _ = drive(t, m, questionRequest(answer, ask.data))
	if len(m.approvals) != 1 || m.approvals[0].card == nil {
		t.Fatalf("question was not queued: %d open", len(m.approvals))
	}
	return m, answer
}

func checkRemappedReviewApproval(t *testing.T, keys keymap, tc decisionRebindCase) {
	t.Helper()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	_, m, answer := decisionRebindApproval(t, keys, tc.size, &now)
	if tc.armed {
		now = now.Add(decisionArmWindow)
	}
	frame := stripANSI(m.View().Content)
	assertFrame(t, strings.Split(frame, "\n"), tc.size.Width, tc.size.Height)
	if tc.armed {
		assertApprovalArmedActions(t, frame)
	} else {
		assertApprovalWaitingActions(t, frame)
	}
	m, _ = drive(t, m, press('o', tea.ModCtrl, ""))
	assertRemappedReviewClosed(t, m, "displaced Ctrl+O")
	assertDecisionAnswerSilent(t, answer, "displaced Ctrl+O")
	m, _ = drive(t, m, press(tea.KeyF7, 0, ""))
	assertRemappedReviewOpen(t, m, "F7 open")
	assertContains(t, stripANSI(m.View().Content), "$ go test ./...")
	assertDecisionAnswerSilent(t, answer, "opening Review with F7")
	m, _ = drive(t, m, press('o', tea.ModCtrl, ""))
	assertRemappedReviewOpen(t, m, "displaced Ctrl+O in Review")
	m, _ = drive(t, m, press(tea.KeyF7, 0, ""))
	assertRemappedReviewClosed(t, m, "F7 close")
	if len(m.approvals) != 1 {
		t.Fatalf("Review cycle closed the approval: %d open", len(m.approvals))
	}
	assertDecisionAnswerSilent(t, answer, "closing Review with F7")
	if !tc.armed {
		m, _ = drive(t, m, press('y', 0, "y"))
		if len(m.approvals) != 1 {
			t.Fatal("Review cycle let y accept before the arming window")
		}
		assertDecisionAnswerSilent(t, answer, "unarmed y after Review")
		now = now.Add(decisionArmWindow)
	}
	_, _ = drive(t, m, press('y', 0, "y"))
	if got := answerJSON(t, answer); got != `{"decision":"accept"}` {
		t.Fatalf("approval answer after Review cycle = %s, want accept", got)
	}
}

func TestRemappedReviewChordDisplacesCtrlOOnApproval(t *testing.T) {
	t.Parallel()
	keys := decisionRebindKeys(t)
	for _, tc := range []decisionRebindCase{
		{name: "wide unarmed", size: tea.WindowSizeMsg{Width: 100, Height: 24}},
		{name: "wide armed", size: tea.WindowSizeMsg{Width: 100, Height: 24}, armed: true},
		{name: "40x12 unarmed", size: tea.WindowSizeMsg{Width: 40, Height: 12}},
		{name: "40x12 armed", size: tea.WindowSizeMsg{Width: 40, Height: 12}, armed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			checkRemappedReviewApproval(t, keys, tc)
		})
	}
}

func checkRemappedReviewWideWords(t *testing.T, m model, answer chan requestAnswer, frame string) model {
	t.Helper()
	assertContains(t, frame, "F7 full view")
	fullClick := clickText(t, m, "full view")
	m, _ = drive(t, m, fullClick)
	assertRemappedReviewOpen(t, m, "mouse full hint")
	assertDecisionAnswerSilent(t, answer, "mouse full hint")
	if len(m.approvals) != 1 {
		t.Fatalf("mouse full hint changed approvals: %d open", len(m.approvals))
	}
	m, _ = drive(t, m, press(tea.KeyF7, 0, ""))
	assertRemappedReviewClosed(t, m, "F7 closes mouse full Review")
	assertDecisionAnswerSilent(t, answer, "closing mouse full Review")
	viewClick := clickText(t, m, "full view")
	viewClick.X += len("full ")
	m, _ = drive(t, m, viewClick)
	assertRemappedReviewOpen(t, m, "mouse view hint")
	assertDecisionAnswerSilent(t, answer, "mouse view hint")
	if len(m.approvals) != 1 {
		t.Fatalf("mouse view hint changed approvals: %d open", len(m.approvals))
	}
	m, _ = drive(t, m, press(tea.KeyF7, 0, ""))
	assertRemappedReviewClosed(t, m, "F7 closes mouse view Review")
	assertDecisionAnswerSilent(t, answer, "closing mouse view Review")
	return m
}

func checkRemappedReviewMouse(t *testing.T, keys keymap, tc decisionRebindCase) {
	t.Helper()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	_, m, answer := decisionRebindApproval(t, keys, tc.size, &now)
	if tc.armed {
		now = now.Add(decisionArmWindow)
	}
	if !m.mouseEnabled {
		m, _ = drive(t, m, press(tea.KeyF6, 0, ""))
	}
	frame := stripANSI(m.View().Content)
	assertFrame(t, strings.Split(frame, "\n"), tc.size.Width, tc.size.Height)
	assertContains(t, frame, "F7")
	m, _ = drive(t, m, clickText(t, m, "F7"))
	assertRemappedReviewOpen(t, m, "mouse F7 hint")
	assertDecisionAnswerSilent(t, answer, "mouse Review hint")
	m, _ = drive(t, m, press(tea.KeyF7, 0, ""))
	assertRemappedReviewClosed(t, m, "F7 closes mouse Review")
	if len(m.approvals) != 1 {
		t.Fatal("F7 did not close mouse-opened Review onto the approval")
	}
	assertDecisionAnswerSilent(t, answer, "closing mouse-opened Review")
	if tc.size.Width >= 100 {
		m = checkRemappedReviewWideWords(t, m, answer, frame)
	}
	if !tc.armed {
		m, _ = drive(t, m, press('y', 0, "y"))
		if len(m.approvals) != 1 {
			t.Fatal("mouse Review hint let y accept before the arming window")
		}
		assertDecisionAnswerSilent(t, answer, "unarmed y after mouse Review")
		now = now.Add(decisionArmWindow)
	}
	drive(t, m, press('n', 0, "n"))
	if got := answerJSON(t, answer); got != `{"decision":"decline"}` {
		t.Fatalf("decline after mouse Review hint = %s", got)
	}
}

func TestRemappedReviewHintMouseOpensFromWideAndCompactArmStates(t *testing.T) {
	t.Parallel()
	keys := decisionRebindKeys(t)
	for _, tc := range []decisionRebindCase{
		{name: "wide unarmed", size: tea.WindowSizeMsg{Width: 100, Height: 24}},
		{name: "wide armed", size: tea.WindowSizeMsg{Width: 100, Height: 24}, armed: true},
		{name: "40x12 unarmed", size: tea.WindowSizeMsg{Width: 40, Height: 12}},
		{name: "40x12 armed", size: tea.WindowSizeMsg{Width: 40, Height: 12}, armed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			checkRemappedReviewMouse(t, keys, tc)
		})
	}
}

func TestRemappedReviewAtTightConsentViewportRequiresCompletedReviewAndArming(t *testing.T) {
	t.Parallel()
	keys := decisionRebindKeys(t)
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	_, m, answer := decisionRebindApproval(t, keys, tea.WindowSizeMsg{Width: 40, Height: 5}, &now)
	frame := stripANSI(m.View().Content)
	assertFrame(t, strings.Split(frame, "\n"), 40, 5)
	assertContains(t, frame, "Please wait", "F7")
	if !m.mouseEnabled {
		m, _ = drive(t, m, press(tea.KeyF6, 0, ""))
	}
	m, _ = drive(t, m, clickText(t, m, "F7"))
	assertRemappedReviewOpen(t, m, "tight viewport mouse F7")
	assertDecisionAnswerSilent(t, answer, "tight viewport mouse Review")
	m, _ = drive(t, m, press(tea.KeyF7, 0, ""))
	assertRemappedReviewClosed(t, m, "tight viewport F7 close")
	if len(m.approvals) != 1 {
		t.Fatal("tight viewport Review did not close onto the approval")
	}
	now = now.Add(decisionArmWindow)
	armed := stripANSI(m.View().Content)
	assertFrame(t, strings.Split(armed, "\n"), 40, 5)
	assertContains(t, armed, "Review to end", "n decline", "F7")
	m, _ = drive(t, m, press('y', 0, "y"))
	if len(m.approvals) != 1 {
		t.Fatal("tight viewport accepted y without a completed Review")
	}
	assertDecisionAnswerSilent(t, answer, "tight viewport y without Review credit")
	m, _ = drive(t, m, press(tea.KeyF7, 0, ""))
	assertRemappedReviewOpen(t, m, "tight viewport F7 reopen")
	m, _ = drive(t, m, press('G', 0, "G"))
	m, _ = drive(t, m, press(tea.KeyF7, 0, ""))
	assertRemappedReviewClosed(t, m, "tight viewport completed Review close")
	assertDecisionAnswerSilent(t, answer, "completed Review")
	assertContains(t, stripANSI(m.View().Content), "y accept")
	_, _ = drive(t, m, press('y', 0, "y"))
	if got := answerJSON(t, answer); got != `{"decision":"accept"}` {
		t.Fatalf("acceptance after completed Review = %s", got)
	}
}

func TestRemappedSteerEditorQueuesOnF3NotAltEnter(t *testing.T) {
	t.Parallel()
	keys := decisionRebindKeys(t)
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	caller, m, answer := decisionRebindApproval(t, keys, tea.WindowSizeMsg{Width: 100, Height: 24}, &now)
	m, _ = drive(t, m, press(tea.KeyTab, 0, ""))
	m = typeText(t, m, "follow up note")
	if got := m.input.composer.Value(); got != "follow up note" {
		t.Fatalf("steer draft = %q, want 'follow up note'", got)
	}
	m, _ = drive(t, m, press(tea.KeyF3, 0, ""))
	if got := queuedTexts(m.queue); !slices.Equal(got, []string{"follow up note"}) {
		t.Fatalf("F3 in steer editor queued %q, want the draft", got)
	}
	if got := m.input.composer.Value(); got != "" {
		t.Fatalf("F3 queue left steer draft %q", got)
	}
	if len(m.approvals) != 1 {
		t.Fatal("F3 in steer editor answered or closed the approval")
	}
	assertDecisionAnswerSilent(t, answer, "F3 in steer editor")
	m = typeText(t, m, "not queued")
	m, _ = drive(t, m, press(tea.KeyEnter, tea.ModAlt, ""))
	if got := queuedTexts(m.queue); !slices.Equal(got, []string{"follow up note"}) {
		t.Fatalf("displaced Alt+Enter changed queue to %q", got)
	}
	if got := m.input.composer.Value(); got != "not queued" {
		t.Fatalf("displaced Alt+Enter changed steer draft to %q", got)
	}
	if len(m.approvals) != 1 {
		t.Fatal("displaced Alt+Enter closed the approval")
	}
	assertDecisionAnswerSilent(t, answer, "displaced Alt+Enter in steer editor")
	m, cmd := drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runCommand(t, m, cmd, "Enter in steer editor sent no steer")
	assertSteerSent(t, caller, "not queued", "turn-1")
	if len(m.approvals) != 1 {
		t.Fatal("steering closed the approval")
	}
	assertDecisionAnswerSilent(t, answer, "steering submit")
}

func TestRemappedChordsLeaveBasicQuestionNavigationFixed(t *testing.T) {
	t.Parallel()
	keys := decisionRebindKeys(t)
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	m, answer := decisionRebindQuestion(t, keys, &now, decisionRebindAsk{
		size:  tea.WindowSizeMsg{Width: 80, Height: 24},
		draft: "composer draft",
		data:  questionParamsJSON,
	})
	m, _ = drive(t, m, press(tea.KeyTab, tea.ModShift, ""))
	if m.thread.approvalMode != "ask" {
		t.Fatalf("Shift+Tab cycled mode on a basic question: %q", m.thread.approvalMode)
	}
	if len(m.queue) != 0 {
		t.Fatalf("Shift+Tab queued %q on a basic question", queuedTexts(m.queue))
	}
	assertContains(t, stripANSI(m.View().Content), "Review · 2 questions")
	assertQuestionUnsent(t, answer)
	now = now.Add(decisionArmWindow)
	m, _ = drive(t, m, press(tea.KeyEnter, tea.ModAlt, ""))
	if m.thread.approvalMode != "ask" || len(m.queue) != 0 {
		t.Fatal("Alt+Enter cycled mode or queued on a basic question")
	}
	if got := m.input.composer.Value(); got != "composer draft" {
		t.Fatalf("Alt+Enter on a basic question changed the draft to %q", got)
	}
	assertContains(t, stripANSI(m.View().Content), "Review · 2 questions")
	assertQuestionUnsent(t, answer)
	m, _ = drive(t, m, press(tea.KeyTab, tea.ModShift, ""))
	assertContains(t, stripANSI(m.View().Content), "Question 2 of 2")
	if m.thread.approvalMode != "ask" || len(m.queue) != 0 {
		t.Fatal("second Shift+Tab cycled mode or queued on a basic question")
	}
	assertQuestionUnsent(t, answer)
}

func assertStructuredEditorField(t *testing.T, m model, stage string) {
	t.Helper()
	if view := stripANSI(m.View().Content); !strings.Contains(view, "Answer: kept answer") {
		t.Fatalf("%s: editor field missing:\n%s", stage, view)
	}
}

func assertStructuredNonEditorField(t *testing.T, m model, stage string) {
	t.Helper()
	view := stripANSI(m.View().Content)
	if strings.Contains(view, "Answer: kept answer") {
		t.Fatalf("%s: still in editor field:\n%s", stage, view)
	}
	if !strings.Contains(view, "kept answer") {
		t.Fatalf("%s: kept answer missing from question body:\n%s", stage, view)
	}
}

func assertStructuredEditorSideEffectsSilent(t *testing.T, m model, answer chan requestAnswer, name, stage string) {
	t.Helper()
	if m.thread.approvalMode != "ask" {
		t.Fatalf("%s %s cycled mode to %q", name, stage, m.thread.approvalMode)
	}
	if len(m.queue) != 0 {
		t.Fatalf("%s %s queued %q", name, stage, queuedTexts(m.queue))
	}
	if got := m.input.composer.Value(); got != "" {
		t.Fatalf("%s %s wrote %q into the composer", name, stage, got)
	}
	if len(m.approvals) != 1 {
		t.Fatalf("%s %s submitted or closed the structured question", name, stage)
	}
	assertQuestionUnsent(t, answer)
}

func checkStructuredEditorFixed(t *testing.T, keys keymap, name string, key tea.KeyPressMsg) {
	t.Helper()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	m, answer := decisionRebindQuestion(t, keys, &now, decisionRebindAsk{
		size: tea.WindowSizeMsg{Width: 80, Height: 24},
		data: askEditorInput("text", ""),
	})
	m = typeText(t, m, "kept answer")
	assertStructuredEditorField(t, m, name+" typed")
	m, _ = drive(t, m, key)
	assertStructuredEditorField(t, m, name+" before arming")
	assertStructuredEditorSideEffectsSilent(t, m, answer, name, "before arming")
	now = now.Add(decisionArmWindow)
	m, _ = drive(t, m, key)
	assertStructuredNonEditorField(t, m, name+" after arming")
	assertStructuredEditorSideEffectsSilent(t, m, answer, name, "after arming")
	m, _ = drive(t, m, press('e', 0, "e"))
	assertStructuredEditorField(t, m, name+" returned to edit")
	assertStructuredEditorSideEffectsSilent(t, m, answer, name, "returned to edit")
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	assertQuestionUnsent(t, answer)
	_, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	requireAskReply(t, answer, `{"answers":{"q1":{"text":"kept answer"}}}`)
}

func checkStructuredChoiceFocus(t *testing.T, keys keymap) {
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	m, answer := decisionRebindQuestion(t, keys, &now, decisionRebindAsk{
		size: tea.WindowSizeMsg{Width: 80, Height: 24},
		data: askVerdicts,
	})
	m, _ = drive(t, m, press(tea.KeyTab, tea.ModShift, ""))
	if m.thread.approvalMode != "ask" {
		t.Fatalf("structured Shift+Tab cycled mode to %q", m.thread.approvalMode)
	}
	if len(m.queue) != 0 {
		t.Fatalf("structured Shift+Tab queued %q", queuedTexts(m.queue))
	}
	assertQuestionUnsent(t, answer)
	now = now.Add(decisionArmWindow)
	m, _ = drive(t, m, press(tea.KeySpace, 0, ""))
	for range 3 {
		m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	}
	requireAskReply(t, answer, `{"answers":{"q1":{"picks":["o2"]},"q2":{"picks":["o2"]}}}`)
}

func checkStructuredChoiceAltEnter(t *testing.T, keys keymap) {
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	m, answer := decisionRebindQuestion(t, keys, &now, decisionRebindAsk{
		size: tea.WindowSizeMsg{Width: 80, Height: 24},
		data: askVerdicts,
	})
	now = now.Add(decisionArmWindow)
	m, _ = drive(t, m, press(tea.KeyEnter, tea.ModAlt, ""))
	if m.thread.approvalMode != "ask" || len(m.queue) != 0 {
		t.Fatal("structured Alt+Enter cycled mode or queued follow-up")
	}
	if len(m.approvals) != 1 {
		t.Fatal("structured Alt+Enter closed or submitted the question")
	}
	assertContains(t, stripANSI(m.View().Content), "Remove", "Keep")
	assertQuestionUnsent(t, answer)
}

func TestRemappedChordsLeaveStructuredQuestionControlsFixed(t *testing.T) {
	t.Parallel()
	keys := decisionRebindKeys(t)
	for _, tc := range []struct {
		name string
		key  tea.KeyPressMsg
	}{
		{name: "editor shift tab", key: press(tea.KeyTab, tea.ModShift, "")},
		{name: "editor alt enter", key: press(tea.KeyEnter, tea.ModAlt, "")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			checkStructuredEditorFixed(t, keys, tc.name, tc.key)
		})
	}
	t.Run("choice shift tab moves focus", func(t *testing.T) {
		t.Parallel()
		checkStructuredChoiceFocus(t, keys)
	})
	t.Run("choice alt enter does nothing", func(t *testing.T) {
		t.Parallel()
		checkStructuredChoiceAltEnter(t, keys)
	})
}

func TestRemappedPromptChordsOnlyUseConfiguredBindings(t *testing.T) {
	t.Parallel()
	keys := decisionRebindKeys(t)
	m := newTestModel(nil, Options{Approval: "ask", bindings: keys})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m = typeText(t, m, "queued follow-up")
	m, _ = drive(t, m, press(tea.KeyTab, tea.ModShift, ""))
	if m.thread.approvalMode != "ask" {
		t.Fatalf("displaced Shift+Tab cycled mode to %q", m.thread.approvalMode)
	}
	if got := m.input.composer.Value(); got != "queued follow-up" {
		t.Fatalf("displaced Shift+Tab changed the draft to %q", got)
	}
	m, _ = drive(t, m, press(tea.KeyF2, 0, ""))
	if m.thread.approvalMode != "auto" {
		t.Fatalf("F2 did not cycle mode: approvalMode = %q", m.thread.approvalMode)
	}
	m, _ = drive(t, m, press(tea.KeyEnter, tea.ModAlt, ""))
	if len(m.queue) != 0 || m.input.composer.Value() != "queued follow-up" {
		t.Fatal("displaced Alt+Enter queued or cleared the draft")
	}
	m, _ = drive(t, m, press(tea.KeyF3, 0, ""))
	if got := queuedTexts(m.queue); !slices.Equal(got, []string{"queued follow-up"}) {
		t.Fatalf("F3 queued %q, want the draft", got)
	}
	if got := m.input.composer.Value(); got != "" {
		t.Fatalf("F3 queue left composer %q", got)
	}
}
