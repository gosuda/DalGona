package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func helpModel(t *testing.T) model {
	t.Helper()
	m := bandModel("/work/ws")
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m, _ = drive(t, m, press('?', 0, "?"))
	return m
}

func plainBody(body []string) []string {
	out := make([]string, len(body))
	for i, line := range body {
		out[i] = stripANSI(line)
	}
	return out
}

var keysDocGroups = []string{"Compose", "Turn", "Panels", "Approval", "Questions", "Review", "Machines", "Settings"}

type keysDocEntryText struct{ group, text string }

func keysDocTrim(line string) string {
	s := strings.TrimSpace(line)
	for {
		trimmed := strings.TrimSpace(strings.Trim(s, "│┃|"))
		if trimmed == s {
			return trimmed
		}
		s = trimmed
	}
}

func keysDocHasChord(line, chord string) bool {
	for field := range strings.FieldsSeq(line) {
		if strings.Trim(field, ",;·") == chord {
			return true
		}
	}
	return false
}

func keysDocLine(plain string) (int, string) {
	leading := 0
	for leading < len(plain) && plain[leading] == ' ' {
		leading++
	}
	rest := plain[leading:]
	for _, rail := range []string{"│", "┃", "|"} {
		if strings.HasPrefix(rest, rail) {
			rest = rest[len(rail):]
			spaces := 0
			for spaces < len(rest) && rest[spaces] == ' ' {
				spaces++
			}
			return max(0, leading+spaces-3), strings.TrimSpace(rest)
		}
	}
	return leading, strings.TrimSpace(rest)
}

func keysDocTitleLine(plain, text string) bool {
	return strings.Contains(text, "Keys") && (strings.Contains(plain, "╭") || strings.HasPrefix(text, "+-"))
}

func keysDocChromeLine(plain, text string) bool {
	return text == "" || keysDocTitleLine(plain, text) || strings.Contains(text, "Esc close") || keysCueLine(text) || strings.Contains(text, "more lines")
}

func keysDocIsGroup(text string) bool {
	return slices.Contains(keysDocGroups, text) || text == "Commands" || text == "Status"
}

func keysDocRepeated(afterChrome bool, indent int, text string, lastIndent int, lastText string) bool {
	return afterChrome && indent == lastIndent && text == lastText
}

func keysDocEntries(lines []string) ([]keysDocEntryText, string) {
	entries := []keysDocEntryText{}
	current := ""
	entryAt := -1
	lastText := ""
	lastIndent := 0
	afterChrome := false
	for _, line := range lines {
		plain := stripANSI(line)
		text := keysDocTrim(plain)
		if keysDocChromeLine(plain, text) {
			afterChrome = true
			continue
		}
		indent, _ := keysDocLine(plain)
		if keysDocRepeated(afterChrome, indent, text, lastIndent, lastText) {
			afterChrome = false
			continue
		}
		afterChrome = false
		lastIndent = indent
		lastText = text
		switch indent {
		case 0:
			entryAt = -1
			if keysDocIsGroup(text) {
				current = text
			}
		case 2:
			entries = append(entries, keysDocEntryText{group: current, text: text})
			entryAt = len(entries) - 1
		default:
			if entryAt >= 0 {
				entries[entryAt].text += " " + text
			}
		}
	}
	return entries, current
}

func keysDocEntryMatches(entry keysDocEntryText, group, chord string, frags []string) bool {
	if group != "" && entry.group != group {
		return false
	}
	normalized := strings.Join(strings.Fields(entry.text), " ")
	if !keysDocHasChord(normalized, chord) {
		return false
	}
	lower := strings.ToLower(normalized)
	for _, frag := range frags {
		if strings.Contains(lower, strings.ToLower(frag)) {
			return true
		}
	}
	return false
}

func keysDocEntry(lines []string, group, chord string, frags ...string) (string, bool) {
	entries, current := keysDocEntries(lines)
	for _, entry := range entries {
		if keysDocEntryMatches(entry, group, chord, frags) {
			return entry.group, true
		}
	}
	return current, false
}

func keysDocAssert(t *testing.T, lines []string, group, chord string, frags ...string) {
	t.Helper()
	got, ok := keysDocEntry(lines, group, chord, frags...)
	if !ok {
		t.Errorf("Keys lacks chord %q near %v", chord, frags)
		return
	}
	if group != "" && got != group {
		t.Errorf("chord %q sits under %q, want %q", chord, got, group)
	}
}

func keysDocFrame(m model) []string {
	return strings.Split(stripANSI(m.View().Content), "\n")
}

func keysDocVisibleGroup(t *testing.T, m model, group string) {
	t.Helper()
	lines := keysDocFrame(m)
	for _, line := range lines {
		if keysDocTrim(line) == group {
			return
		}
	}
	t.Fatalf("visible Keys frame has no %q group:\n%s", group, strings.Join(lines, "\n"))
}

func keysCueLine(plain string) bool {
	fields := strings.Fields(plain)
	if len(fields) < 3 || fields[2] != "more" {
		return false
	}
	for _, r := range fields[1] {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func keysPanelBodyLines(m model) []string {
	raw := m.panelLines()
	out := []string{}
	for _, line := range raw[1:] {
		plain := keysDocTrim(stripANSI(line))
		if plain == "" || keysCueLine(plain) || strings.Contains(plain, "Esc close") || strings.Contains(plain, "PgUp/PgDn page") {
			continue
		}
		out = append(out, plain)
	}
	return out
}

func keysDocCollect(t *testing.T, m model) (model, []string) {
	t.Helper()
	if m.help == nil {
		t.Fatal("collecting Keys before it opened")
	}
	lines := []string{}
	for range 200 {
		for _, line := range m.panelLines() {
			lines = append(lines, stripANSI(line))
		}
		before := m.help.scroll
		m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyPgDown})
		if m.help == nil {
			t.Fatal("page down closed Keys")
		}
		if m.help.scroll == before {
			break
		}
	}
	return m, lines
}

func keysPageToEnd(t *testing.T, m model) model {
	t.Helper()
	for range 200 {
		before := m.help.scroll
		m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyPgDown})
		if m.help == nil {
			t.Fatal("page down closed Keys")
		}
		if m.help.scroll < before {
			t.Fatalf("page down moved Keys back from %d to %d", before, m.help.scroll)
		}
		if m.help.scroll == before {
			return m
		}
	}
	t.Fatal("page down over Keys never stopped")
	return m
}

func keysOpenList(t *testing.T, m model) model {
	t.Helper()
	m.openList(&listPanel{kind: "resume", title: "Threads", items: []listItem{
		{id: "t1", label: "First thread"},
		{id: "t2", label: "Second thread"},
	}})
	return m
}

func keysAssertNoAnswer(t *testing.T, answer chan requestAnswer, when string) {
	t.Helper()
	select {
	case got := <-answer:
		t.Fatalf("%s answered while covered: %+v", when, got)
	default:
	}
}

func keysAssertAnswer(t *testing.T, answer chan requestAnswer, when string) {
	t.Helper()
	select {
	case got := <-answer:
		if got.err != nil {
			t.Fatalf("%s failed: %v", when, got.err)
		}
	default:
		t.Fatalf("%s produced no answer", when)
	}
}

func keysAssertHelpClosed(t *testing.T, m model) {
	t.Helper()
	if m.help != nil {
		t.Fatalf("Keys stayed open:\n%s", m.View().Content)
	}
}

func keysAssertDraft(t *testing.T, m model, caller *fakeCaller, want string) {
	t.Helper()
	if got := m.input.composer.Expanded(); got != want || len(caller.calls) != 0 {
		t.Fatalf("draft = %q, want %q, calls=%v", got, want, callMethods(caller.calls))
	}
}

func keysAssertListState(t *testing.T, m model) {
	t.Helper()
	cursor := 0
	if m.list != nil {
		cursor = m.list.cursor
	}
	if m.list == nil || m.input.field.value() != "thread" || m.list.cursor != 1 {
		t.Fatalf("closing Keys lost list state: list=%t filter=%q cursor=%d", m.list != nil, m.input.field.value(), cursor)
	}
}

func keysAssertPastedDraft(t *testing.T, m model) {
	t.Helper()
	if got := m.input.composer.Expanded(); got != "one\ntwo\nthree" || m.input.composer.cursor != 13 {
		t.Fatalf("pasted draft = %q cursor=%d, want %q cursor=13", got, m.input.composer.cursor, "one\ntwo\nthree")
	}
}

func keysAssertReviewOpen(t *testing.T, m model) {
	t.Helper()
	if m.review == nil || !m.View().AltScreen {
		t.Fatalf("review is not open on alt screen: review=%t alt=%t", m.review != nil, m.View().AltScreen)
	}
}

func keysAssertKeysOverReview(t *testing.T, m model) {
	t.Helper()
	if m.help == nil {
		t.Fatalf("Keys is not open over Review:\n%s", m.View().Content)
	}
	keysAssertReviewOpen(t, m)
}

func keysOpenReview(t *testing.T, m model) model {
	t.Helper()
	m.commit("row", []string{"review entry line"})
	m, _ = drive(t, m, press('o', tea.ModCtrl, ""))
	keysAssertReviewOpen(t, m)
	return m
}

func keysMachinesPress(t *testing.T, mm *machineModel, msg tea.Msg) *machineModel {
	t.Helper()
	if mm == nil {
		t.Fatal("machines update on a nil model")
	}
	updated, _ := mm.Update(msg)
	out, ok := updated.(*machineModel)
	if !ok || out == nil {
		t.Fatalf("machines update returned %T, want *machineModel", updated)
	}
	return out
}

func keysMachinesCollect(t *testing.T, mm *machineModel) []string {
	t.Helper()
	if mm == nil || mm.active.model.help == nil {
		t.Fatal("collecting Keys from Machines before it opened")
	}
	lines := []string{}
	for range 200 {
		lines = append(lines, keysDocFrame(mm.active.model)...)
		before := mm.active.model.help.scroll
		mm = keysMachinesPress(t, mm, tea.KeyPressMsg{Code: tea.KeyPgDown})
		if mm.active.model.help == nil || mm.active.model.help.scroll == before {
			break
		}
	}
	return lines
}

func keysAssertMachinesBorrowed(t *testing.T, mm *machineModel) {
	t.Helper()
	if mm == nil || mm.active.model.help == nil || mm.panel == nil {
		t.Fatal("F1 in Machines did not borrow the panel")
	}
}

func keysAssertChildHairline(t *testing.T, m model) {
	t.Helper()
	view := stripANSI(m.View().Content)
	backIndex := strings.Index(view, "Alt+B")
	hintIndex := strings.Index(view, "F1 keys")
	if backIndex < 0 || hintIndex <= backIndex {
		t.Fatalf("child hairline must keep Alt+B first and put F1 keys after it:\n%s", view)
	}
}

func keysAssertChildBlocked(t *testing.T, m model, caller *fakeCaller) {
	t.Helper()
	if m.help == nil || m.thread.id != "child-1" || m.input.composer.Expanded() != "work" || len(caller.calls) != 0 {
		t.Fatalf("Alt+B navigated while Keys covered the composer: help=%t thread=%q draft=%q calls=%v", m.help != nil, m.thread.id, m.input.composer.Expanded(), callMethods(caller.calls))
	}
}

func keysAssertParentResume(t *testing.T, caller *fakeCaller) {
	t.Helper()
	for _, call := range caller.calls {
		if call.method == "thread/resume" {
			if params, ok := call.params.(rpc.ThreadResumeParams); ok && params.ThreadID == "parent-1" {
				return
			}
		}
	}
	t.Fatalf("Alt+B after Keys closed did not resume the parent: %v", callMethods(caller.calls))
}

type keysGateCase struct {
	name, draft, wantDraft                            string
	key                                               tea.KeyPressMsg
	wantHelp, wantMouse, wantSuspendMsg, wantExitHint bool
}

func keysGateModel(t *testing.T, caller *fakeCaller) model {
	t.Helper()
	m := newTestModel(caller, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	return m
}

func keysGateAssertFlags(t *testing.T, m model, tc keysGateCase, command tea.Cmd) {
	t.Helper()
	if tc.wantMouse && !m.mouseEnabled {
		t.Fatalf("%s: mouseEnabled = false, want true", tc.name)
	}
	if tc.wantSuspendMsg && !hasMsg[tea.SuspendMsg](commandMsgs(command)) {
		t.Fatalf("%s: command stream has no suspend message", tc.name)
	}
	if tc.wantExitHint && m.hint.text != "Ctrl+C again to exit" {
		t.Fatalf("%s: exit hint = %q, want %q", tc.name, m.hint.text, "Ctrl+C again to exit")
	}
}

func keysGateAssert(t *testing.T, m model, caller *fakeCaller, tc keysGateCase, command tea.Cmd) {
	t.Helper()
	if (m.help != nil) != tc.wantHelp {
		t.Fatalf("%s: help = %t, want %t", tc.name, m.help != nil, tc.wantHelp)
	}
	if tc.wantHelp {
		keysDocVisibleGroup(t, m, "Compose")
	}
	if got := m.input.composer.Expanded(); got != tc.wantDraft {
		t.Fatalf("%s: draft = %q, want %q", tc.name, got, tc.wantDraft)
	}
	keysGateAssertFlags(t, m, tc, command)
	if m.quitting || len(caller.calls) != 0 {
		t.Fatalf("%s: quitting = %t, calls = %v", tc.name, m.quitting, callMethods(caller.calls))
	}
}

func TestHelpOverlayListsKeysAndCloses(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	if got := m.keysGroup(); got != "Compose" {
		t.Fatalf("empty prompt Keys group = %q, want Compose", got)
	}
	m, _ = drive(t, m, press('?', 0, "?"))
	if m.help == nil {
		t.Fatal("? on an empty prompt did not open Keys")
	}
	keysDocVisibleGroup(t, m, "Compose")
	keysDocAssert(t, keysDocFrame(m), "Compose", "Enter", "prompt")
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if m.help != nil {
		t.Fatalf("help panel stayed open after esc:\n%s", m.View().Content)
	}
}

func TestKeysShortcutGateOwnsOnlyKeysChords(t *testing.T) {
	t.Parallel()
	cases := []keysGateCase{
		{name: "f1", wantHelp: true, key: press(tea.KeyF1, 0, "")},
		{name: "question on empty prompt", wantHelp: true, key: press('?', 0, "?")},
		{name: "question with a draft types", draft: "draft", wantDraft: "draft?", key: press('?', 0, "?")},
		{name: "f1 with a draft opens keys", draft: "draft", wantDraft: "draft", wantHelp: true, key: press(tea.KeyF1, 0, "")},
		{name: "ctrl+c only arms exit", wantExitHint: true, key: press('c', tea.ModCtrl, "")},
		{name: "ctrl+z suspends", draft: "draft", wantDraft: "draft", wantSuspendMsg: true, key: press('z', tea.ModCtrl, "")},
		{name: "f6 toggles mouse", wantMouse: true, key: press(tea.KeyF6, 0, "")},
		{name: "alt+b at root", draft: "draft", wantDraft: "draft", key: press('b', tea.ModAlt, "")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			caller := new(fakeCaller)
			m := keysGateModel(t, caller)
			if tc.draft != "" {
				m = typeText(t, m, tc.draft)
			}
			threadBefore := m.thread.id
			m, command := drive(t, m, tc.key)
			keysGateAssert(t, m, caller, tc, command)
			if m.thread.id != threadBefore {
				t.Fatalf("%s: thread = %q, want %q", tc.name, m.thread.id, threadBefore)
			}
		})
	}
	caller2 := new(fakeCaller)
	m := keysGateModel(t, caller2)
	m = typeText(t, m, "keep")
	m, _ = drive(t, m, press(tea.KeyF1, 0, ""))
	if m.help == nil {
		t.Fatal("F1 with a draft did not open Keys")
	}
	m, _ = drive(t, m, press(tea.KeyF1, 0, ""))
	keysAssertHelpClosed(t, m)
	keysAssertDraft(t, m, caller2, "keep")
}

func TestHelpF1OpensComposingDraftWithoutSending(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m = typeText(t, m, "keep me")
	m, _ = drive(t, m, press(tea.KeyF1, 0, ""))
	if m.help == nil {
		t.Fatal("F1 with a draft did not open Keys")
	}
	keysDocVisibleGroup(t, m, "Compose")
	keysAssertDraft(t, m, caller, "keep me")
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	if m.help == nil {
		t.Fatal("Enter closed Keys over the draft")
	}
	keysAssertDraft(t, m, caller, "keep me")
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	keysAssertHelpClosed(t, m)
	keysAssertDraft(t, m, caller, "keep me")
	m, _ = drive(t, m, press('?', 0, "?"))
	keysAssertHelpClosed(t, m)
	keysAssertDraft(t, m, caller, "keep me?")
}

func TestHelpOpensFromListAndRestoresFilterAndCursor(t *testing.T) {
	t.Parallel()
	m := keysOpenList(t, paletteModel(t))
	m = typeText(t, m, "thread")
	m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyDown})
	keysAssertListState(t, m)
	if got := m.keysGroup(); got != "Panels" {
		t.Fatalf("list Keys group = %q, want Panels", got)
	}
	m, _ = drive(t, m, press('?', 0, "?"))
	if m.help != nil || m.input.field.value() != "thread?" {
		t.Fatalf("? in a filter: field=%q help=%t", m.input.field.value(), m.help != nil)
	}
	m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyBackspace})
	m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyDown})
	keysAssertListState(t, m)
	m, _ = drive(t, m, press(tea.KeyF1, 0, ""))
	if m.help == nil {
		t.Fatal("F1 in a list did not open Keys")
	}
	keysDocVisibleGroup(t, m, "Panels")
	_, lines := keysDocCollect(t, m)
	for _, chord := range []string{"Up", "Ctrl+P", "Down", "Ctrl+N"} {
		keysDocAssert(t, lines, "Panels", chord, "list cursor")
	}
	m, _ = drive(t, m, press('y', 0, "y"))
	if m.help == nil {
		t.Fatal("y closed Keys over the list")
	}
	keysAssertListState(t, m)
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	keysAssertHelpClosed(t, m)
	keysAssertListState(t, m)
}

func TestHelpOpensFromTurnWithoutInterrupting(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := liveTurnModel(t, caller)
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	if got := m.keysGroup(); got != "Turn" {
		t.Fatalf("live turn Keys group = %q, want Turn", got)
	}
	before := len(caller.calls)
	m, _ = drive(t, m, press(tea.KeyF1, 0, ""))
	if m.help == nil {
		t.Fatal("F1 during a turn did not open Keys")
	}
	keysDocVisibleGroup(t, m, "Turn")
	_, lines := keysDocCollect(t, m)
	keysDocAssert(t, lines, "Turn", "Esc", "interrupt")
	keysDocAssert(t, lines, "Turn", "Ctrl+Z", "suspend")
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if m.help != nil || m.thread.interruptPending || m.hint.pending == "interrupt" || len(caller.calls) != before {
		t.Fatalf("Esc closing Keys acted on the turn: pending=%t hint=%q calls=%d", m.thread.interruptPending, m.hint.pending, len(caller.calls))
	}
}

func TestHelpOpensFromApprovalWithoutAnswering(t *testing.T) {
	t.Parallel()
	m := paletteModel(t)
	answer := make(chan requestAnswer, 1)
	m, _ = drive(t, m, queuedApproval("req-1", "cmd-1", answer))
	m = armModel(m)
	if got := m.keysGroup(); got != "Approval" {
		t.Fatalf("approval Keys group = %q, want Approval", got)
	}
	armedAt := m.approvals[0].armedAt
	m, _ = drive(t, m, press('?', 0, "?"))
	if m.help == nil {
		t.Fatal("? at a waiting approval did not open Keys")
	}
	keysDocVisibleGroup(t, m, "Approval")
	_, lines := keysDocCollect(t, m)
	keysDocAssert(t, lines, "Approval", "y", "accept")
	keysDocAssert(t, lines, "Approval", "a", "thread")
	keysDocAssert(t, lines, "Approval", "n", "decline")
	keysDocAssert(t, lines, "Approval", "Tab", "steer")
	m, _ = drive(t, m, press('y', 0, "y"))
	keysAssertNoAnswer(t, answer, "covered approval")
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if m.help != nil || len(m.approvals) != 1 {
		t.Fatalf("closing Keys lost the approval: help=%t approvals=%d", m.help != nil, len(m.approvals))
	}
	if m.approvals[0].armedAt.Equal(armedAt) {
		t.Fatal("closing Keys did not re-arm the waiting approval")
	}
	m = armModel(m)
	m, _ = drive(t, m, press('y', 0, "y"))
	keysAssertAnswer(t, answer, "approval after Keys")
}

func TestHelpOpensFromQuestionWithoutAnswering(t *testing.T) {
	t.Parallel()
	answer := make(chan requestAnswer, 1)
	m := paletteModel(t)
	m, _ = drive(t, m, serverRequestMsg{method: "item/tool/requestUserInput", requestID: "req-1", params: []byte(choiceQuestion("q-1")), answer: answer})
	m = armModel(m)
	if got := m.keysGroup(); got != "Questions" {
		t.Fatalf("question Keys group = %q, want Questions", got)
	}
	m, _ = drive(t, m, press('?', 0, "?"))
	if m.help == nil {
		t.Fatal("? at a waiting question did not open Keys")
	}
	keysDocVisibleGroup(t, m, "Questions")
	_, lines := keysDocCollect(t, m)
	keysDocAssert(t, lines, "Questions", "Tab", "question")
	keysDocAssert(t, lines, "Questions", "Space", "toggle", "choose")
	keysDocAssert(t, lines, "Questions", "s", "Skip", "submit")
	m, _ = drive(t, m, press('s', 0, "s"))
	keysAssertNoAnswer(t, answer, "covered question")
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if m.help != nil || len(m.approvals) != 1 {
		t.Fatal("closing Keys lost the question")
	}
	m = armModel(m)
	m, _ = drive(t, m, press('s', 0, "s"))
	keysAssertAnswer(t, answer, "question after Keys")
}

func TestHelpQuestionTypingKeepsQuestionMarkAsText(t *testing.T) {
	t.Parallel()
	m, _ := openTypingQuestion(t, "because")
	m, _ = drive(t, m, press('?', 0, "?"))
	if m.help != nil || m.input.field.value() != "because?" {
		t.Fatalf("? while typing a question: field=%q help=%t", m.input.field.value(), m.help != nil)
	}
	m, _ = drive(t, m, press(tea.KeyF1, 0, ""))
	if m.help == nil {
		t.Fatal("F1 while typing a question did not open Keys")
	}
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if m.input.field.value() != "because?" {
		t.Fatalf("closing Keys changed the typed answer: %q", m.input.field.value())
	}
}

func TestHelpOpensFromStructuredQuestionWithF1(t *testing.T) {
	t.Parallel()
	m, answer := openQuestion(t, askVerdicts)
	m = armModel(m)
	if got := m.keysGroup(); got != "Questions" {
		t.Fatalf("structured Keys group = %q, want Questions", got)
	}
	m, _ = drive(t, m, press(tea.KeyF1, 0, ""))
	if m.help == nil {
		t.Fatal("F1 at a structured question did not open Keys")
	}
	keysDocVisibleGroup(t, m, "Questions")
	_, lines := keysDocCollect(t, m)
	keysDocAssert(t, lines, "Questions", "d", "Dismiss")
	keysDocAssert(t, lines, "Questions", "p", "preview")
	keysDocAssert(t, lines, "Questions", "s", "Skip", "submit")
	m, _ = drive(t, m, press('d', 0, "d"))
	keysAssertNoAnswer(t, answer, "covered structured question")
	if panel := m.approvals[0].card.ask.panel; panel != "" {
		t.Fatalf("covered structured question opened panel %q", panel)
	}
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if m.help != nil || len(m.approvals) != 1 {
		t.Fatal("closing Keys lost the structured question")
	}
}

func TestHelpReviewBorrowsAlternateScreenAndRestores(t *testing.T) {
	t.Parallel()
	m := keysOpenReview(t, paletteModel(t))
	if got := m.keysGroup(); got != "Review" {
		t.Fatalf("review Keys group = %q, want Review", got)
	}
	m, _ = drive(t, m, press(tea.KeyF1, 0, ""))
	keysAssertKeysOverReview(t, m)
	keysDocVisibleGroup(t, m, "Review")
	m, _ = drive(t, m, press('q', 0, "q"))
	keysAssertKeysOverReview(t, m)
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	keysAssertHelpClosed(t, m)
	keysAssertReviewOpen(t, m)
	assertContains(t, m.View().Content, "review entry line")
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if m.review != nil {
		t.Fatal("second Esc did not close Review")
	}
}

func TestHelpOpensFromSettingsAndRestoresFocus(t *testing.T) {
	t.Parallel()
	m := paletteModel(t)
	m.openSettings()
	if got := m.keysGroup(); got != "Settings" {
		t.Fatalf("settings Keys group = %q, want Settings", got)
	}
	focused := m.focusedRow().key
	value := m.settingValue(m.focusedRow())
	m, _ = drive(t, m, press(tea.KeyF1, 0, ""))
	if m.help == nil {
		t.Fatal("F1 in Settings did not open Keys")
	}
	keysDocVisibleGroup(t, m, "Settings")
	_, lines := keysDocCollect(t, m)
	keysDocAssert(t, lines, "Settings", "Left", "cycle")
	keysDocAssert(t, lines, "Settings", "Space", "toggle")
	m, _ = drive(t, m, press(tea.KeySpace, 0, ""))
	if got := m.settingValue(m.focusedRow()); got != value {
		t.Fatalf("Space reached the covered setting: %q, want %q", got, value)
	}
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if m.help != nil || m.settings == nil || m.focusedRow().key != focused {
		t.Fatalf("closing Keys lost Settings focus: settings=%t focus=%q", m.settings != nil, m.focusedRow().key)
	}
}

func TestHelpOpensFromMachinesAndRestoresPanel(t *testing.T) {
	t.Parallel()
	mm := labeledModel(t, new(labeledCatalog), "proof")
	mm.openMachinePanel()
	if got := mm.active.model.keysGroup(); got != "Machines" {
		t.Fatalf("machines Keys group = %q, want Machines", got)
	}
	mm = keysMachinesPress(t, mm, press(tea.KeyF1, 0, ""))
	keysAssertMachinesBorrowed(t, mm)
	keysDocVisibleGroup(t, mm.active.model, "Machines")
	lines := keysMachinesCollect(t, mm)
	keysDocAssert(t, lines, "Machines", "Ctrl+G", "Machines")
	mm = keysMachinesPress(t, mm, press('a', 0, "a"))
	keysAssertMachinesBorrowed(t, mm)
	if mm.panel.form != nil {
		t.Fatal("a reached the covered Machines panel while Keys was open")
	}
	mm = keysMachinesPress(t, mm, press(tea.KeyEscape, 0, ""))
	if mm.active.model.help != nil || mm.panel == nil || mm.active.model.machines != mm.panel {
		t.Fatal("closing Keys lost the Machines panel")
	}
}

func TestHelpChildListsAltBAndRestoresNavigation(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 120, Height: 24})
	m.thread.id = "child-1"
	m.thread.parentID = "parent-1"
	m.thread.parentTitle = "Parent task"
	m = typeText(t, m, "work")
	keysAssertChildHairline(t, m)
	m, _ = drive(t, m, press(tea.KeyF1, 0, ""))
	if m.help == nil {
		t.Fatal("F1 in a child thread did not open Keys")
	}
	_, lines := keysDocCollect(t, m)
	keysDocAssert(t, lines, "Compose", "Alt+B", "parent")
	m, _ = drive(t, m, press('b', tea.ModAlt, ""))
	keysAssertChildBlocked(t, m, caller)
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	keysAssertHelpClosed(t, m)
	keysAssertDraft(t, m, caller, "work")
	keysAssertChildHairline(t, m)
	m, command := drive(t, m, press('b', tea.ModAlt, ""))
	keyCtxExec(t, m, command)
	keysAssertParentResume(t, caller)
}

func TestKeysHintTeachesQuestionOnEmptyAndF1WithDraft(t *testing.T) {
	t.Parallel()
	m := paletteModel(t)
	assertContains(t, stripANSI(m.View().Content), "? keys")
	m = typeText(t, m, "x")
	assertContains(t, stripANSI(m.View().Content), "F1 keys")
}

func TestHelpMachinesRowsFollowCapability(t *testing.T) {
	t.Parallel()
	plain := bandModel("/work/ws")
	plain, _ = drive(t, plain, tea.WindowSizeMsg{Width: 80, Height: 24})
	plain, _ = drive(t, plain, press(tea.KeyF1, 0, ""))
	_, lines := keysDocCollect(t, plain)
	for _, line := range lines {
		if keysDocTrim(line) == "Machines" {
			t.Fatal("Keys lists Machines without a machine capability")
		}
	}
	capable := bandModel("/work/ws")
	capable.conn.machine = "proof"
	capable, _ = drive(t, capable, tea.WindowSizeMsg{Width: 80, Height: 24})
	capable, _ = drive(t, capable, press(tea.KeyF1, 0, ""))
	_, lines = keysDocCollect(t, capable)
	keysDocAssert(t, lines, "Machines", "Ctrl+G", "Machines")
}

func TestSlashHelpOpensContextualKeys(t *testing.T) {
	t.Parallel()
	m := keysOpenList(t, paletteModel(t))
	m = startPanelSlash(t, m, "picker")
	m = typeKeys(t, m, "help")
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	if m.help == nil {
		t.Fatal("/help from a list did not open Keys")
	}
	keysDocVisibleGroup(t, m, "Compose")
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if m.help != nil {
		t.Fatal("Esc did not close slash-opened Keys")
	}
}

func TestSlashExitFromHelpQuitsWithoutSending(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m = typeText(t, m, "unfinished")
	m, _ = drive(t, m, press(tea.KeyF1, 0, ""))
	m = startPanelSlash(t, m, "help")
	m = typeKeys(t, m, "exit")
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	if !m.quitting || len(caller.calls) != 0 {
		t.Fatalf("/exit from Keys: quitting=%t calls=%v", m.quitting, callMethods(caller.calls))
	}
}

func TestHelpStatusLegendPerShownItem(t *testing.T) {
	t.Parallel()
	m := bandModel("/work/ws")
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m, _ = drive(t, m, resultMsg{op: "settings", value: &settingsReply{Settings: []settingValue{{Key: "statusHide", Value: []any{"folder"}}}}})
	m, _ = drive(t, m, press(tea.KeyF1, 0, ""))
	_, lines := keysDocCollect(t, m)
	joined := strings.Join(lines, "\n")
	assertContains(t, joined, "model gpt-test", "effort high", "approval auto", "sandbox workspace-write", "queue 2", "context 25%", "mark dalgona")
	body := plainBody(m.helpBody())
	start := slices.Index(body, "Status")
	if start < 0 {
		t.Fatalf("help body has no Status header:\n%s", strings.Join(body, "\n"))
	}
	for _, line := range body[start+1:] {
		if strings.Contains(strings.ToLower(line), "folder") {
			t.Fatalf("hidden folder item has a legend line: %q", line)
		}
	}
}

func TestHelpStatusLegendNamesShownAgents(t *testing.T) {
	t.Parallel()
	m := bandModel("/work/ws")
	m.live.subagents.working = 2
	m.live.subagents.waiting = 1
	m.live.subagents.rendered = "2 working · 1 waiting"
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 120, Height: 24})
	m, _ = drive(t, m, press(tea.KeyF1, 0, ""))
	body := plainBody(m.helpBody())
	start := slices.Index(body, "Status")
	if start < 0 {
		t.Fatalf("help body has no Status header:\n%s", strings.Join(body, "\n"))
	}
	for _, line := range body[start+1:] {
		lower := strings.ToLower(line)
		if keysDocHasChord(lower, "agents") {
			if !strings.Contains(lower, "working") || !strings.Contains(lower, "2") {
				t.Fatalf("agents legend line %q lacks its shown counts", line)
			}
			return
		}
	}
	t.Fatalf("shown agents item has no legend line:\n%s", strings.Join(body[start:], "\n"))
}

func TestHelpStatusLegendSkipsBlankEffort(t *testing.T) {
	t.Parallel()
	m := bandModel("/work/ws")
	m.thread.turnSent = true
	check := func(stage string) {
		t.Helper()
		legend := strings.Join(plainBody(m.statusLegend()), "\n")
		assertContains(t, legend, "model gpt-test", "approval auto")
		if strings.Contains(legend, "effort") {
			t.Fatalf("%s: empty reservation has a legend entry:\n%s", stage, legend)
		}
	}
	check("sent")
	m, _ = drive(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"active","items":[],"status":"inProgress"}}`)))
	check("started")
	applyEffortNote(t, &m, `{"threadId":"t1","turnId":"active","effort":""}`)
	check("resolved empty")
}

func TestHelpStatusLegendUsesResolvedRank(t *testing.T) {
	t.Parallel()
	m := bandModel("/work/ws")
	m.thread.turnID = "active"
	applyEffortNote(t, &m, `{"threadId":"t1","turnId":"active","effort":"low"}`)
	if got := plainBody(m.statusLegend()); !slices.Contains(got, "⣀ effort low") {
		t.Fatalf("fixed turn rank replaced by the high default: %q", got)
	}
	m = autoBandModel()
	applyEffortNote(t, &m, `{"threadId":"t1","turnId":"turn-2","effort":"high","auto":true}`)
	if got := plainBody(m.statusLegend()); !slices.Contains(got, "auto · ⣶ effort high") {
		t.Fatalf("auto pick lost its rank: %q", got)
	}
}

func TestHelpStatusLegendNamesCost(t *testing.T) {
	t.Parallel()
	priced := costModel(12345000, true)
	body := plainBody(priced.helpBody())
	if !slices.Contains(body, "cost $12.35+") {
		t.Fatalf("help body has no legend line for the partial cost:\n%s", strings.Join(body, "\n"))
	}
	unpriced := bandModel("/work/ws")
	for _, line := range plainBody(unpriced.helpBody()) {
		if strings.HasPrefix(line, "cost ") {
			t.Fatalf("help body names a cost that is unknown: %q", line)
		}
	}
}

func TestHelpScrollReachesLastLine(t *testing.T) {
	t.Parallel()
	for _, size := range [][2]int{{40, 12}, {80, 24}, {120, 40}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			t.Parallel()
			m := bandModel("/work/ws")
			m, _ = drive(t, m, tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			m, _ = drive(t, m, press(tea.KeyF1, 0, ""))
			if strings.Contains(m.View().Content, "mark dalgona") {
				t.Fatalf("last legend line is visible before scrolling:\n%s", m.View().Content)
			}
			m = keysPageToEnd(t, m)
			assertContains(t, m.View().Content, "mark dalgona")
			scroll := m.help.scroll
			m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyPgDown})
			m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyDown})
			if m.help == nil || m.help.scroll != scroll {
				t.Fatalf("scroll moved past the end: %d, want %d", m.help.scroll, scroll)
			}
		})
	}
}

func TestHelpDockSteady(t *testing.T) {
	t.Parallel()
	m := helpModel(t)
	assertFrame(t, m.dockLines(), 80, 24)
	if got := len(keysPanelBodyLines(m)); got < 5 {
		t.Fatalf("help shows %d body rows, want at least 5", got)
	}
	keys := make([]tea.KeyPressMsg, 50)
	for i := range keys {
		keys[i] = tea.KeyPressMsg{Code: tea.KeyDown}
	}
	assertSteadyDock(t, m, keys)
}

func draftComposerRow(line string) bool {
	plain := stripANSI(line)
	trimmed := strings.TrimSpace(plain)
	if trimmed == "" || strings.HasPrefix(trimmed, "│") || strings.HasPrefix(trimmed, "┃") || strings.HasPrefix(trimmed, "╭") || strings.HasPrefix(trimmed, "╰") || strings.HasPrefix(trimmed, "─") {
		return false
	}
	return strings.HasPrefix(plain, "›") || strings.HasPrefix(plain, "  ")
}

func TestHelpDockKeepsInputLineWithPaste(t *testing.T) {
	t.Parallel()
	m := bandModel("/work/ws")
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m, _ = drive(t, m, tea.PasteMsg{Content: "one\ntwo\nthree"})
	keysAssertPastedDraft(t, m)
	m, _ = drive(t, m, press(tea.KeyF1, 0, ""))
	if m.help == nil {
		t.Fatal("F1 over a pasted draft did not open Keys")
	}
	assertFrame(t, m.dockLines(), 80, 24)
	if got := len(keysPanelBodyLines(m)); got < 5 {
		t.Fatalf("help with a pasted draft shows %d body rows, want at least 5", got)
	}
	draftRows, draftRow := 0, ""
	for _, line := range m.dockLines() {
		if !draftComposerRow(line) {
			continue
		}
		draftRows++
		draftRow = strings.TrimSpace(stripANSI(line))
	}
	if draftRows != 1 || draftRow != "› one" {
		t.Fatalf("covered draft rows = %d last %q, want exactly one %q:\n%s", draftRows, draftRow, "› one", strings.Join(m.dockLines(), "\n"))
	}
	keysAssertPastedDraft(t, m)
	m, _ = drive(t, m, tea.PasteMsg{Content: "replacement"})
	if m.help == nil {
		t.Fatal("guarded paste closed Keys")
	}
	keysAssertPastedDraft(t, m)
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	keysAssertHelpClosed(t, m)
	assertContains(t, stripANSI(strings.Join(m.dockLines(), "\n")), "one", "two", "three")
	keysAssertPastedDraft(t, m)
}

func TestHelpKeyColumnHasSpace(t *testing.T) {
	t.Parallel()
	for _, size := range [][2]int{{40, 12}, {80, 24}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			t.Parallel()
			m := newTestModel(nil, Options{})
			m, _ = drive(t, m, tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			m = keysOpenList(t, m)
			m, _ = drive(t, m, press(tea.KeyF1, 0, ""))
			assertHelpFits(t, m, size[0])
			if size[0] == 40 && len(keysPanelBodyLines(m)) < 5 {
				t.Fatalf("40x12 help shows %d body rows, want at least 5", len(keysPanelBodyLines(m)))
			}
			_, lines := keysDocCollect(t, m)
			for _, chord := range []string{"Up", "Ctrl+P", "Down", "Ctrl+N"} {
				keysDocAssert(t, lines, "Panels", chord, "list cursor")
			}
		})
	}
}

func TestHelpNotOpenedInShellMode(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m, _ = drive(t, m, press('!', 0, "!"))
	m, _ = drive(t, m, press('?', 0, "?"))
	if strings.Contains(m.View().Content, "Compose") {
		t.Fatalf("? opened help in shell mode:\n%s", m.View().Content)
	}
	if got := m.input.composer.Value(); got != "?" {
		t.Fatalf("shell line = %q, want the typed ?", got)
	}
}
