package tui

import (
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

func kdModel(t *testing.T, now *time.Time, width, height int) model {
	t.Helper()
	m := newTestModel(nil, Options{})
	m.conn.clock = func() time.Time { return *now }
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: width, Height: height})
	return m
}

func kdPress(t *testing.T, m model, msgs ...tea.KeyPressMsg) model {
	t.Helper()
	for _, msg := range msgs {
		m, _ = drive(t, m, msg)
	}
	return m
}

func kdScreen(m model) string {
	return stripANSI(m.View().Content)
}

func kdHas(t *testing.T, m model, wants ...string) {
	t.Helper()
	assertContains(t, kdScreen(m), wants...)
}

func kdLacks(t *testing.T, m model, unwants ...string) {
	t.Helper()
	screen := kdScreen(m)
	for _, unwant := range unwants {
		if strings.Contains(screen, unwant) {
			t.Fatalf("screen shows covered text %q:\n%s", unwant, screen)
		}
	}
}

func kdGroupShown(t *testing.T, m model, group string) {
	t.Helper()
	for line := range strings.SplitSeq(kdScreen(m), "\n") {
		got := strings.TrimSpace(line)
		got = strings.TrimSpace(strings.TrimPrefix(got, "|"))
		got = strings.TrimSpace(strings.TrimPrefix(got, "│"))
		if got == group {
			return
		}
	}
	t.Fatalf("Keys does not start at the %s group:\n%s", group, kdScreen(m))
}

func kdNoAnswer(t *testing.T, answer chan requestAnswer, stage string) {
	t.Helper()
	select {
	case got := <-answer:
		t.Fatalf("%s: unexpected answer %#v", stage, got)
	default:
	}
}

func kdAltState(t *testing.T, m model, want bool, stage string) {
	t.Helper()
	if got := m.View().AltScreen; got != want {
		t.Fatalf("%s: alternate screen = %v, want %v:\n%s", stage, got, want, kdScreen(m))
	}
}

func kdAltShown(t *testing.T, m model, stage string) {
	t.Helper()
	kdAltState(t, m, true, stage)
}

func kdAltHidden(t *testing.T, m model, stage string) {
	t.Helper()
	kdAltState(t, m, false, stage)
}

func kdApproval(answer chan requestAnswer, id, item, command string) serverRequestMsg {
	params := `{"threadId":"t1","turnId":"turn-1","itemId":"` + item +
		`","startedAtMs":1,"command":` + strconv.Quote(command) + `}`
	return serverRequestMsg{method: "item/commandExecution/requestApproval", requestID: id, params: []byte(params), answer: answer}
}

func kdLongApproval(answer chan requestAnswer) serverRequestMsg {
	return kdApproval(answer, "r2", "cmd2", strings.Repeat("go test ./internal/tui/... -run TestFrame -count=1\n", 12))
}

func TestKeysOverApprovalCannotAuthorizeDecision(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	answer := make(chan requestAnswer, 1)
	m := kdModel(t, &now, 80, 24)
	m.mouseEnabled = true
	m, _ = drive(t, m, commandApprovalRequest(answer))
	now = now.Add(decisionArmWindow)
	click := clickText(t, m, "y accept")

	m = kdPress(t, m, press('?', 0, "?"))
	kdHas(t, m, "Keys")
	kdGroupShown(t, m, "Approval")
	kdLacks(t, m, "go test ./...")

	m = kdPress(t, m, press('y', 0, "y"), press('a', 0, "a"), press('n', 0, "n"), press(tea.KeyEnter, 0, ""))
	m, _ = drive(t, m, click)
	m, _ = drive(t, m, click)
	m, _ = drive(t, m, tea.PasteMsg{Content: "y"})
	kdNoAnswer(t, answer, "Keys-owned keys, clicks and paste reached the approval")
	kdHas(t, m, "Keys")
	kdLacks(t, m, "go test ./...")

	m = kdPress(t, m, press(tea.KeyEscape, 0, ""))
	kdHas(t, m, "go test ./...")
	assertDisarmedDecision(t, m.View().Content)
	m = kdPress(t, m, press('y', 0, "y"))
	kdNoAnswer(t, answer, "y fired inside the guard after Keys closed")

	now = now.Add(decisionArmWindow)
	kdPress(t, m, press('n', 0, "n"))
	if got := answerJSON(t, answer); got != `{"decision":"decline"}` {
		t.Fatalf("refusal after the guard = %s, want decline", got)
	}
}

func TestKeysOverBasicQuestionCannotChangeChoice(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	answer := make(chan requestAnswer, 1)
	m := kdModel(t, &now, 80, 24)
	m, _ = drive(t, m, questionRequest(answer, choiceQuestion("q1")))
	now = now.Add(decisionArmWindow)

	m = kdPress(t, m, press(tea.KeyF1, 0, ""))
	kdHas(t, m, "Keys")
	kdGroupShown(t, m, "Questions")
	kdLacks(t, m, "Which store?", "SQLite")

	m = kdPress(t, m, press('1', 0, "1"), press('2', 0, "2"), press(tea.KeyEnter, 0, ""), press('y', 0, "y"))
	kdNoAnswer(t, answer, "Keys-owned keys changed or submitted the basic choice")
	kdLacks(t, m, "Which store?")

	m = kdPress(t, m, press(tea.KeyEscape, 0, ""))
	kdHas(t, m, "Which store?", "SQLite")
	m = kdPress(t, m, press('1', 0, "1"))
	kdNoAnswer(t, answer, "choice fired inside the guard after Keys closed")

	now = now.Add(decisionArmWindow)
	m = kdPress(t, m, press('2', 0, "2"))
	kdNoAnswer(t, answer, "review submitted before Enter")
	kdPress(t, m, press(tea.KeyEnter, 0, ""))
	if got := answerJSON(t, answer); !strings.Contains(got, `"q1":{"answers":["Postgres"]}`) {
		t.Fatalf("answer = %s, want the Postgres choice made after Keys", got)
	}
}

func TestKeysOverStructuredQuestionCannotChangeChoice(t *testing.T) {
	t.Parallel()
	now := time.Unix(2_000_000_000, 0)
	m := timedAskModel(t, &now)
	answer := make(chan requestAnswer, 1)
	m, _ = drive(t, m, questionRequest(answer, askVerdicts))
	now = now.Add(decisionArmWindow)

	m = kdPress(t, m, press('?', 0, "?"))
	kdHas(t, m, "Keys")
	kdGroupShown(t, m, "Questions")
	kdLacks(t, m, "Remove the old format?")

	m = kdPress(t, m, press('2', 0, "2"), press('n', 0, "n"), press('y', 0, "y"),
		press('s', 0, "s"), press('d', 0, "d"), press(tea.KeyEnter, 0, ""))
	kdNoAnswer(t, answer, "Keys-owned keys changed or submitted the structured choice")
	kdLacks(t, m, "Remove the old format?")

	m = kdPress(t, m, press(tea.KeyEscape, 0, ""))
	kdHas(t, m, "Remove the old format?")
	m = kdPress(t, m, press('y', 0, "y"))
	kdNoAnswer(t, answer, "verdict fired inside the guard after Keys closed")

	now = now.Add(decisionArmWindow)
	askKeys(t, m, "y", "y", "enter")
	requireAskReply(t, answer, `{"answers":{"q1":{"picks":["o1"]},"q2":{"picks":["o1"]}}}`)
}

func TestKeysApprovalResolutionDuringHelpStaysResolved(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	answer := make(chan requestAnswer, 1)
	m := kdModel(t, &now, 80, 24)
	m, _ = drive(t, m, kdApproval(answer, "req-1", "cmd1", "go test ./..."))
	now = now.Add(decisionArmWindow)
	m = kdPress(t, m, press(tea.KeyF1, 0, ""))

	m, _ = drive(t, m, requestResolved("t1", "req-1", "answered"))
	kdHas(t, m, "Keys")
	m = kdPress(t, m, press(tea.KeyEscape, 0, ""))
	kdNoAnswer(t, answer, "closing Keys answered a request resolved during help")
	kdHas(t, m, "Approval answered in another window")
	kdLacks(t, m, "go test ./...")

	m = kdPress(t, m, press('y', 0, "y"), press('n', 0, "n"), press(tea.KeyEnter, 0, ""))
	kdNoAnswer(t, answer, "resolved approval answered after Keys closed")
	kdLacks(t, m, "go test ./...")
}

func TestKeysApprovalArrivalAndPromotionDuringHelpRearms(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	first, second := make(chan requestAnswer, 1), make(chan requestAnswer, 1)
	m := kdModel(t, &now, 80, 24)
	m, _ = drive(t, m, kdApproval(first, "req-1", "cmd1", "go test ./first/..."))
	now = now.Add(decisionArmWindow)
	m = kdPress(t, m, press('?', 0, "?"))

	m, _ = drive(t, m, kdApproval(second, "req-2", "cmd2", "go test ./second/..."))
	m, _ = drive(t, m, requestResolved("t1", "req-1", "answered"))
	m = kdPress(t, m, press(tea.KeyEscape, 0, ""))
	kdHas(t, m, "go test ./second/...")
	kdLacks(t, m, "go test ./first/...")

	m = kdPress(t, m, press('y', 0, "y"))
	kdNoAnswer(t, second, "promoted approval inherited the arm from before Keys")
	kdNoAnswer(t, first, "resolved approval answered locally after Keys closed")

	now = now.Add(decisionArmWindow)
	kdPress(t, m, press('n', 0, "n"))
	if got := answerJSON(t, second); got != `{"decision":"decline"}` {
		t.Fatalf("promoted refusal = %s, want decline", got)
	}
	kdNoAnswer(t, first, "promoted refusal also answered the resolved approval")
}

func TestKeysStructuredReplacementDuringHelpSendsOnce(t *testing.T) {
	t.Parallel()
	now := time.Unix(2_000_000_000, 0)
	m := timedAskModel(t, &now)
	first, second := make(chan requestAnswer, 1), make(chan requestAnswer, 1)
	m, _ = drive(t, m, questionRequest(first, askVerdicts))
	now = now.Add(decisionArmWindow)
	m = kdPress(t, m, press(tea.KeyF1, 0, ""))

	m, _ = drive(t, m, questionRequest(second, askVerdicts))
	m = kdPress(t, m, press(tea.KeyEscape, 0, ""))
	kdHas(t, m, "Remove the old format?")
	m = kdPress(t, m, press('y', 0, "y"))
	kdNoAnswer(t, second, "replaced question answered inside the guard after Keys")

	now = now.Add(decisionArmWindow)
	askKeys(t, m, "y", "y", "enter")
	kdNoAnswer(t, first, "replacement submitted to the replaced channel")
	requireAskReply(t, second, `{"answers":{"q1":{"picks":["o1"]},"q2":{"picks":["o1"]}}}`)
}

func TestKeysStructuredExpiryDuringHelpWaitsForHost(t *testing.T) {
	t.Parallel()
	now := time.Unix(2_000_000_000, 0)
	m := timedAskModel(t, &now)
	answer := make(chan requestAnswer, 1)
	m, _ = drive(t, m, questionRequest(answer, askVerdicts))
	now = now.Add(decisionArmWindow)
	m = kdPress(t, m, press(tea.KeyF1, 0, ""))

	now = now.Add(300 * time.Second)
	m = kdPress(t, m, press(tea.KeyEscape, 0, ""))
	assertAskWaiting(t, m)
	m = kdPress(t, m, press(tea.KeyEnter, 0, ""), press('y', 0, "y"), press('n', 0, "n"))
	kdNoAnswer(t, answer, "expired question submitted locally after Keys closed")
	assertAskWaiting(t, m)

	m, _ = drive(t, m, requestResolved("t1", "req-1", "answered"))
	kdHas(t, m, "Question answered")
	kdLacks(t, m, "Remove the old format?")
	kdPress(t, m, press(tea.KeyEnter, 0, ""), press('y', 0, "y"))
	kdNoAnswer(t, answer, "expired question resurrected and answered after resolution")
}

func TestKeysQuestionMarkStaysLiteralInBasicTypingAnswer(t *testing.T) {
	t.Parallel()
	m, answer := openQuestion(t, questionParamsJSON)
	m = kdPress(t, m, press('3', 0, "3"))
	m = typeText(t, m, "?why")
	m, _ = drive(t, m, tea.PasteMsg{Content: "?"})
	kdHas(t, m, "?why?")
	assertQuestionUnsent(t, answer)

	m = kdPress(t, m, press(tea.KeyEnter, 0, ""))
	assertQuestionUnsent(t, answer)
	kdPress(t, m, press('s', 0, "s"))
	if got := answerJSON(t, answer); !strings.Contains(got, `"q1":{"answers":["?why?"]}`) {
		t.Fatalf("answer = %s, want the literal ?why? text", got)
	}
}

func TestKeysQuestionMarkStaysLiteralInStructuredEditor(t *testing.T) {
	t.Parallel()
	m, answer := openQuestion(t, askBatchInput(t))
	m = askKeys(t, m, "n")
	m = typeText(t, m, "?note")
	m, _ = drive(t, m, tea.PasteMsg{Content: "?more"})
	kdHas(t, m, "?note?more")
	assertQuestionUnsent(t, answer)

	m = kdPress(t, m, press(tea.KeyF1, 0, ""))
	kdHas(t, m, "Keys")
	kdGroupShown(t, m, "Questions")
	kdLacks(t, m, "?note?more")
	m = kdPress(t, m, press('x', 0, "x"), press(tea.KeyEscape, 0, ""))
	kdHas(t, m, "?note?more")
	kdLacks(t, m, "?note?morex")
	assertQuestionUnsent(t, answer)
}

func TestKeysQuestionMarkStaysLiteralInApprovalSteering(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	caller, m, answer := openSteerableApproval(t, func() time.Time { return now })
	m = kdPress(t, m, press(tea.KeyTab, 0, ""))
	m = typeText(t, m, "?why")
	m, _ = drive(t, m, tea.PasteMsg{Content: "?paste"})
	kdHas(t, m, "?why?paste")

	m, cmd := drive(t, m, press(tea.KeyEnter, 0, ""))
	runCommand(t, m, cmd, "Enter while steering sent no turn/steer")
	assertSteerSent(t, caller, "?why?paste", "turn-1")
	kdNoAnswer(t, answer, "steering question mark answered the approval")
}

func TestKeysOverApprovalReviewEarnsNoCreditWhilePaging(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	answer := make(chan requestAnswer, 1)
	m := kdModel(t, &now, 40, 7)
	m.thread.id = "t1"
	m, _ = drive(t, m, kdLongApproval(answer))
	now = now.Add(decisionArmWindow)

	m = kdPress(t, m, press('o', tea.ModCtrl, ""))
	kdAltShown(t, m, "Ctrl+O did not open Review")
	kdHas(t, m, "$ go test")
	m = kdPress(t, m, press(tea.KeyF1, 0, ""))
	kdAltShown(t, m, "Keys over Review left the alternate screen")
	kdHas(t, m, "Keys")
	kdLacks(t, m, "$ go test")

	m = kdPress(t, m, press(tea.KeyPgDown, 0, ""), press(tea.KeyPgDown, 0, ""), press(tea.KeyEnd, 0, ""), press('G', 0, "G"), press(tea.KeyDown, 0, ""), press('j', 0, "j"))
	kdAltShown(t, m, "paging Keys closed Review")
	kdNoAnswer(t, answer, "paging Keys over Review answered the approval")

	m = kdPress(t, m, press(tea.KeyEscape, 0, ""))
	kdAltShown(t, m, "Esc closing Keys closed Review")
	kdHas(t, m, "$ go test")
	m = kdPress(t, m, press(tea.KeyEscape, 0, ""))
	kdAltHidden(t, m, "second Esc did not close Review")

	now = now.Add(decisionArmWindow)
	m = kdPress(t, m, press('y', 0, "y"))
	kdNoAnswer(t, answer, "y accepted on credit earned while paging Keys")
	kdPress(t, m, press('n', 0, "n"))
	if got := answerJSON(t, answer); got != `{"decision":"decline"}` {
		t.Fatalf("refusal after Keys = %s, want decline", got)
	}
}

func TestKeysAfterGenuineApprovalReviewCreditAcceptsAfterGuard(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	answer := make(chan requestAnswer, 1)
	m := kdModel(t, &now, 40, 7)
	m.thread.id = "t1"
	m, _ = drive(t, m, kdLongApproval(answer))
	now = now.Add(decisionArmWindow)

	m = kdPress(t, m, press('o', tea.ModCtrl, ""))
	kdAltShown(t, m, "Ctrl+O did not open Review")
	kdHas(t, m, "$ go test")
	m = kdPress(t, m, press('G', 0, "G"))
	m = kdPress(t, m, press(tea.KeyEscape, 0, ""))
	kdAltHidden(t, m, "Esc did not close Review")

	m = kdPress(t, m, press(tea.KeyF1, 0, ""))
	kdHas(t, m, "Keys")
	kdLacks(t, m, "go test ./internal/tui/")
	m = kdPress(t, m, press(tea.KeyPgDown, 0, ""), press(tea.KeyDown, 0, ""), press(tea.KeyEscape, 0, ""))
	m = kdPress(t, m, press('y', 0, "y"))
	kdNoAnswer(t, answer, "y fired inside the deliberate guard after Keys")

	now = now.Add(decisionArmWindow)
	kdPress(t, m, press('y', 0, "y"))
	if got := answerJSON(t, answer); got != `{"decision":"accept"}` {
		t.Fatalf("acceptance after the guard = %s, want accept on genuine review credit", got)
	}
}
