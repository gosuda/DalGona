package tui

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func keyCtxExec(t *testing.T, m model, cmd tea.Cmd) model {
	t.Helper()
	if cmd == nil {
		return m
	}
	next, _ := drive(t, m, cmd())
	return next
}

func keyCtxSend(t *testing.T, m model, msgs ...tea.Msg) model {
	t.Helper()
	for _, msg := range msgs {
		var cmd tea.Cmd
		m, cmd = drive(t, m, msg)
		m = keyCtxExec(t, m, cmd)
	}
	return m
}

func keyCtxAssertCalls(t *testing.T, caller *fakeCaller, before int, stage string) {
	t.Helper()
	if got := len(caller.calls); got != before {
		t.Fatalf("%s: RPC calls grew from %d to %d (%v)", stage, before, got, callMethods(caller.calls))
	}
}

func keyCtxAssertOpen(t *testing.T, m model, stage string) {
	t.Helper()
	if m.help == nil {
		t.Fatalf("%s: Keys closed instead of staying open", stage)
	}
}

func keyCtxAssertClosed(t *testing.T, m model) {
	t.Helper()
	if m.help != nil {
		t.Fatal("Keys stayed open after the closing key")
	}
}

func keyCtxTitleLine(t *testing.T, m model) int {
	t.Helper()
	for i, line := range keysDocFrame(m) {
		if strings.Contains(line, "Keys") {
			return i
		}
	}
	t.Fatalf("Keys title is missing:\n%s", stripANSI(m.View().Content))
	return -1
}

func keyCtxFirstBodyLine(t *testing.T, m model) string {
	t.Helper()
	lines := keysDocFrame(m)
	for _, line := range lines[keyCtxTitleLine(t, m)+1:] {
		if text := keysDocTrim(line); text != "" {
			return text
		}
	}
	t.Fatalf("Keys body is empty:\n%s", stripANSI(m.View().Content))
	return ""
}

func keyCtxAssertGroup(t *testing.T, m model, group string) {
	t.Helper()
	if m.help == nil {
		t.Fatalf("Keys did not open for the %s group", group)
	}
	keysDocVisibleGroup(t, m, group)
	if got := keyCtxFirstBodyLine(t, m); got != group {
		t.Fatalf("first Keys body line = %q, want the %s group:\n%s", got, group, stripANSI(m.View().Content))
	}
}

func keyCtxPanelBody(t *testing.T, m model) []string {
	t.Helper()
	lines := keysDocFrame(m)
	body := []string{}
	for _, line := range lines[keyCtxTitleLine(t, m)+1:] {
		if strings.Contains(line, "Esc close") {
			break
		}
		body = append(body, keysDocTrim(line))
	}
	return body
}

func keyCtxCloseEsc(t *testing.T, m model) model {
	t.Helper()
	m = keyCtxSend(t, m, press(tea.KeyEscape, 0, ""))
	keyCtxAssertClosed(t, m)
	return m
}

func keyCtxCloseF1(t *testing.T, m model) model {
	t.Helper()
	m = keyCtxSend(t, m, press(tea.KeyF1, 0, ""))
	keyCtxAssertClosed(t, m)
	return m
}

type keyCtxChipState struct {
	expanded string
	cursor   int
	lead     int
	chips    int
	at       int
}

func keyCtxChip(m model) keyCtxChipState {
	state := keyCtxChipState{expanded: m.input.composer.Expanded(), cursor: m.input.composer.cursor, lead: m.input.composer.lead, chips: len(m.input.composer.chips), at: -1}
	if len(m.input.composer.chips) == 1 {
		state.at = m.input.composer.chips[0].at
	}
	return state
}

func keyCtxAssertChip(t *testing.T, m model, want keyCtxChipState, stage string) {
	t.Helper()
	if got := keyCtxChip(m); got != want {
		t.Fatalf("%s: chip draft = %+v, want %+v", stage, got, want)
	}
}

type keyCtxPopupState struct {
	ptr      *completion
	cursor   int
	selected string
	draft    string
}

func keyCtxCapturePopup(m model) keyCtxPopupState {
	if m.input.popup == nil {
		return keyCtxPopupState{}
	}
	return keyCtxPopupState{ptr: m.input.popup, cursor: m.input.popup.cursor, selected: m.input.popup.selected(), draft: m.input.composer.Expanded()}
}

func keyCtxAssertPopup(t *testing.T, m model, want keyCtxPopupState, stage string) {
	t.Helper()
	got := keyCtxCapturePopup(m)
	if got != want {
		t.Fatalf("%s: popup = cursor %d selected %q draft %q same object %t, want cursor %d selected %q draft %q",
			stage, got.cursor, got.selected, got.draft, got.ptr == want.ptr, want.cursor, want.selected, want.draft)
	}
}

type keyCtxHistoryState struct {
	list     *listPanel
	filter   string
	cursor   int
	selected string
}

func keyCtxHistorySelected(m model) string {
	visible := m.list.visible(m.listQuery())
	return visible[m.list.cursor].label
}

func keyCtxCaptureHistory(m model) keyCtxHistoryState {
	if m.list == nil || m.list.cursor < 0 || m.list.cursor >= len(m.list.visible(m.listQuery())) {
		return keyCtxHistoryState{}
	}
	return keyCtxHistoryState{list: m.list, filter: m.input.field.value(), cursor: m.list.cursor, selected: keyCtxHistorySelected(m)}
}

func keyCtxAssertHistory(t *testing.T, m model, want keyCtxHistoryState, stage string) {
	t.Helper()
	got := keyCtxCaptureHistory(m)
	if got != want {
		t.Fatalf("%s: history = filter %q cursor %d selected %q same list %t, want filter %q cursor %d selected %q",
			stage, got.filter, got.cursor, got.selected, got.list == want.list, want.filter, want.cursor, want.selected)
	}
}

func keyCtxSeedHistory(t *testing.T, m model) model {
	t.Helper()
	for _, text := range []string{"alpha one", "beta two", "alphabet three"} {
		m = typeText(t, m, text)
		m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	}
	return m
}

func keyCtxAssertLiteralQuestionFilter(t *testing.T, m model) {
	t.Helper()
	if got := m.input.field.value(); got != "alpha?" || m.help != nil {
		t.Fatalf("typed ? in the history filter: filter %q, help %t, want literal text", got, m.help != nil)
	}
}

func keyCtxFilteredHistory(t *testing.T, m model) (model, keyCtxHistoryState) {
	t.Helper()
	m = keyCtxSeedHistory(t, m)
	m, _ = drive(t, m, press('r', tea.ModCtrl, ""))
	if m.list == nil || m.list.kind != historyKind {
		t.Fatal("setup: Ctrl+R did not open prompt history")
	}
	m = typeKeys(t, m, "alpha")
	m, _ = drive(t, m, press('?', 0, "?"))
	keyCtxAssertLiteralQuestionFilter(t, m)
	m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyBackspace})
	m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyDown})
	want := keyCtxCaptureHistory(m)
	if want.filter != "alpha" || want.selected != "alpha one" || len(m.list.visible(m.listQuery())) != 2 {
		t.Fatalf("setup filtered history = filter %q selected %q rows %d, want alpha filtering to alpha one", want.filter, want.selected, len(m.list.visible(m.listQuery())))
	}
	return m, want
}

func keyCtxProbeHistoryUnderKeys(t *testing.T, m model, want keyCtxHistoryState, caller *fakeCaller, callsBefore int) model {
	t.Helper()
	probes := []tea.Msg{
		press('x', 0, "x"),
		tea.KeyPressMsg{Code: tea.KeyDown},
		press(tea.KeyEnter, 0, ""),
		tea.PasteMsg{Content: "zz"},
		tea.KeyPressMsg{Code: tea.KeyExtended, Text: "?"},
	}
	for _, probe := range probes {
		m = keyCtxSend(t, m, probe)
		keyCtxAssertOpen(t, m, "probe over history")
		keyCtxAssertHistory(t, m, want, "probe while Keys owns input")
		if got := m.input.composer.Value(); got != "" {
			t.Fatalf("probe %q loaded a history entry into the draft: %q", probe, got)
		}
		keyCtxAssertCalls(t, caller, callsBefore, "history probes")
	}
	return m
}

type keyCtxSettingsState struct {
	panel *settingsPanel
	focus int
	value string
}

func keyCtxCaptureSettings(m model) keyCtxSettingsState {
	if m.settings == nil {
		return keyCtxSettingsState{}
	}
	return keyCtxSettingsState{panel: m.settings, focus: m.settings.focus, value: m.settingValue(m.focusedRow())}
}

func keyCtxAssertSettings(t *testing.T, m model, want keyCtxSettingsState, stage string) {
	t.Helper()
	got := keyCtxCaptureSettings(m)
	if got != want {
		t.Fatalf("%s: settings = focus %d value %q same panel %t, want focus %d value %q",
			stage, got.focus, got.value, got.panel == want.panel, want.focus, want.value)
	}
}

func keyCtxAssertChildDraft(t *testing.T, m model, want, stage string) {
	t.Helper()
	if got := m.input.composer.Expanded(); got != want {
		t.Fatalf("%s: child draft = %q, want %q", stage, got, want)
	}
}

func TestKeysF1OverNonemptyPromptPreservesDraftAndBlocksSend(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m.thread.id = "t1"
	m = typeText(t, m, "draft text")
	m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeyLeft}, tea.KeyPressMsg{Code: tea.KeyLeft}, tea.KeyPressMsg{Code: tea.KeyLeft})
	assertDraft(t, m, "caret setup", "draft text", 7)
	_, rowBefore, colBefore := m.dock()
	callsBefore := len(caller.calls)
	m = keyCtxSend(t, m, press(tea.KeyF1, 0, ""))
	keyCtxAssertGroup(t, m, "Compose")
	assertDraft(t, m, "F1 open", "draft text", 7)
	keyCtxAssertCalls(t, caller, callsBefore, "F1 open")
	probes := []tea.Msg{
		press(tea.KeyEnter, 0, ""),
		press('x', 0, "x"),
		tea.KeyPressMsg{Code: tea.KeyBackspace},
		tea.KeyPressMsg{Code: tea.KeyLeft},
		tea.KeyPressMsg{Code: tea.KeyRight},
		tea.PasteMsg{Content: "zzz"},
		tea.KeyPressMsg{Code: tea.KeyExtended, Text: "한글"},
	}
	for _, probe := range probes {
		m = keyCtxSend(t, m, probe)
		keyCtxAssertOpen(t, m, "probe while Keys owns input")
		assertDraft(t, m, "probe while Keys owns input", "draft text", 7)
		keyCtxAssertCalls(t, caller, callsBefore, "probe while Keys owns input")
	}
	m = keyCtxCloseEsc(t, m)
	assertDraft(t, m, "Esc close", "draft text", 7)
	if _, rowAfter, colAfter := m.dock(); rowAfter != rowBefore || colAfter != colBefore {
		t.Fatalf("caret after Esc close at row %d col %d, want row %d col %d", rowAfter, colAfter, rowBefore, colBefore)
	}
	assertContains(t, dockText(m), "draft text")
	m = keyCtxSend(t, m, press(tea.KeyF1, 0, ""))
	keyCtxAssertGroup(t, m, "Compose")
	m = keyCtxCloseF1(t, m)
	assertDraft(t, m, "F1 close", "draft text", 7)
	keyCtxAssertCalls(t, caller, callsBefore, "F1 close")
}

func TestKeysQuestionShapesStayTextOutsideKeys(t *testing.T) {
	t.Parallel()
	m, caller := corpusModel(t)
	m = typeText(t, m, "ab")
	m, _ = drive(t, m, press('?', 0, "?"))
	assertDraft(t, m, "typed question mark", "ab?", 3)
	keyCtxAssertClosed(t, m)
	m, _ = drive(t, m, tea.PasteMsg{Content: "?"})
	assertDraft(t, m, "pasted question mark", "ab??", 4)
	keyCtxAssertClosed(t, m)
	m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyExtended, Text: "?"})
	assertDraft(t, m, "IME question mark", "ab???", 5)
	keyCtxAssertClosed(t, m)
	callsBefore := len(caller.calls)
	m = keyCtxSend(t, m, press(tea.KeyF1, 0, ""))
	keyCtxAssertGroup(t, m, "Compose")
	m = keyCtxSend(t, m, tea.PasteMsg{Content: "?"})
	assertDraft(t, m, "pasted ? while Keys owns input", "ab???", 5)
	keyCtxAssertOpen(t, m, "pasted ? while Keys owns input")
	m = keyCtxSend(t, m, tea.KeyPressMsg{Code: tea.KeyExtended, Text: "?"})
	assertDraft(t, m, "IME ? while Keys owns input", "ab???", 5)
	keyCtxAssertOpen(t, m, "IME ? while Keys owns input")
	m = keyCtxSend(t, m, press('?', 0, "?"))
	assertDraft(t, m, "typed ? while Keys owns input", "ab???", 5)
	keyCtxAssertClosed(t, m)
	keyCtxAssertCalls(t, caller, callsBefore, "question shapes")
	empty := paletteModel(t)
	empty, _ = drive(t, empty, tea.KeyPressMsg{Code: tea.KeyExtended, Text: "?"})
	if got := empty.input.composer.Value(); got != "?" || empty.help != nil {
		t.Fatalf("IME ? on an empty prompt: draft %q, help open %t, want literal text and no Keys", got, empty.help != nil)
	}
}

func TestKeysF1OverChipDraftPreservesChipAndCaret(t *testing.T) {
	t.Parallel()
	m, caller := corpusModel(t)
	pasted := pasteLines(11)
	m = typeText(t, m, "ab")
	m, _ = drive(t, m, tea.PasteMsg{Content: pasted})
	want := keyCtxChip(m)
	if want.expanded != "ab"+pasted || want.chips != 1 || want.at != 2 || want.lead != 1 {
		t.Fatalf("setup chip state = %+v, want one chip at 2 after ab with the caret past it", want)
	}
	callsBefore := len(caller.calls)
	m = keyCtxSend(t, m, press(tea.KeyF1, 0, ""))
	keyCtxAssertGroup(t, m, "Compose")
	keyCtxAssertChip(t, m, want, "F1 open")
	probes := []tea.Msg{
		tea.KeyPressMsg{Code: tea.KeyBackspace},
		tea.KeyPressMsg{Code: tea.KeyDelete},
		tea.KeyPressMsg{Code: tea.KeyLeft},
		press('z', 0, "z"),
	}
	for _, probe := range probes {
		m = keyCtxSend(t, m, probe)
		keyCtxAssertOpen(t, m, "probe over the chip draft")
		keyCtxAssertChip(t, m, want, "probe while Keys owns input")
	}
	m = keyCtxCloseEsc(t, m)
	keyCtxAssertChip(t, m, want, "Esc close")
	keyCtxAssertCalls(t, caller, callsBefore, "chip preservation")
}

func TestKeysF1OverSlashPopupPreservesSelection(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m.thread.id = "t1"
	m = typeKeys(t, m, "/")
	if m.input.popup == nil || len(m.input.popup.items) < 2 {
		t.Fatal("setup: slash popup did not open")
	}
	before := keyCtxCapturePopup(m)
	assertContains(t, dockText(m), "/"+before.selected)
	m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyDown})
	want := keyCtxCapturePopup(m)
	if want.cursor == 0 {
		t.Fatal("setup: Down did not move the slash popup selection")
	}
	if want.selected == before.selected {
		t.Fatalf("setup: Down did not change slash popup selection from %q", before.selected)
	}
	assertContains(t, dockText(m), "/"+want.selected)
	callsBefore := len(caller.calls)
	m = keyCtxSend(t, m, press(tea.KeyF1, 0, ""))
	keyCtxAssertGroup(t, m, "Compose")
	keyCtxAssertPopup(t, m, want, "F1 open")
	probes := []tea.Msg{
		tea.KeyPressMsg{Code: tea.KeyDown},
		press(tea.KeyEnter, 0, ""),
		press(tea.KeyTab, 0, ""),
		press('x', 0, "x"),
	}
	for _, probe := range probes {
		m = keyCtxSend(t, m, probe)
		keyCtxAssertOpen(t, m, "probe over the popup")
		keyCtxAssertPopup(t, m, want, "probe while Keys owns input")
		keyCtxAssertCalls(t, caller, callsBefore, "popup probes")
	}
	m = keyCtxCloseEsc(t, m)
	keyCtxAssertPopup(t, m, want, "Esc close")
	assertContains(t, dockText(m), "/"+want.selected)
	m = keyCtxSend(t, m, press(tea.KeyF1, 0, ""))
	keyCtxAssertGroup(t, m, "Compose")
	m = keyCtxCloseF1(t, m)
	keyCtxAssertPopup(t, m, want, "F1 close")
}

func TestKeysF1OverFilteredHistoryPreservesFilterAndSelection(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m.thread.id = "t1"
	m, want := keyCtxFilteredHistory(t, m)
	callsBefore := len(caller.calls)
	m = keyCtxSend(t, m, press(tea.KeyF1, 0, ""))
	keyCtxAssertGroup(t, m, "Panels")
	keyCtxAssertHistory(t, m, want, "F1 open")
	m = keyCtxProbeHistoryUnderKeys(t, m, want, caller, callsBefore)
	m = keyCtxCloseEsc(t, m)
	keyCtxAssertHistory(t, m, want, "Esc close")
	assertContains(t, dockText(m), want.selected)
	m = keyCtxSend(t, m, press(tea.KeyF1, 0, ""))
	keyCtxAssertGroup(t, m, "Panels")
	m = keyCtxCloseF1(t, m)
	keyCtxAssertHistory(t, m, want, "F1 close")
	if got := m.input.composer.Value(); got != "" {
		t.Fatalf("F1 close loaded a history entry into the draft: %q", got)
	}
}

func TestKeysF1OverSettingsPreservesFocusAndValues(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m = openSettingsPanel(t, m, "ask")
	if m.settings == nil {
		t.Fatal("setup: Settings did not open")
	}
	m = focusSettingRow(t, m, sandboxRootsKey)
	rootsBefore := m.settings.roots.value()
	m, _ = drive(t, m, press('?', 0, "?"))
	if got := m.settings.roots.value(); got != rootsBefore+"?" || m.help != nil {
		t.Fatalf("typed ? in the sandbox roots editor: value %q, help %t, want literal text", got, m.help != nil)
	}
	m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyBackspace})
	if got := m.settings.roots.value(); got != rootsBefore {
		t.Fatalf("roots editor after removing ?: %q, want %q", got, rootsBefore)
	}
	m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeyUp}, tea.KeyPressMsg{Code: tea.KeyUp})
	m = focusSettingRow(t, m, "approval")
	initial := m.settingValue(m.focusedRow())
	m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeyRight})
	want := keyCtxCaptureSettings(m)
	if want.value == initial {
		t.Fatalf("setup: Right did not change the covered approval setting from %q", initial)
	}
	callsBefore := len(caller.calls)
	m = keyCtxSend(t, m, press(tea.KeyF1, 0, ""))
	keyCtxAssertGroup(t, m, "Settings")
	keyCtxAssertSettings(t, m, want, "F1 open")
	probes := []tea.Msg{
		tea.KeyPressMsg{Code: tea.KeyRight},
		press(tea.KeySpace, 0, ""),
		tea.KeyPressMsg{Code: tea.KeyDown},
		press(tea.KeyEnter, 0, ""),
		tea.PasteMsg{Content: "x"},
	}
	for _, probe := range probes {
		m = keyCtxSend(t, m, probe)
		keyCtxAssertOpen(t, m, "probe over Settings")
		keyCtxAssertSettings(t, m, want, "probe while Keys owns input")
		keyCtxAssertCalls(t, caller, callsBefore, "settings probes")
	}
	m = keyCtxCloseEsc(t, m)
	keyCtxAssertSettings(t, m, want, "Esc close")
	assertContains(t, dockText(m), "Settings")
	m = keyCtxSend(t, m, press(tea.KeyF1, 0, ""))
	keyCtxAssertGroup(t, m, "Settings")
	m = keyCtxCloseF1(t, m)
	keyCtxAssertSettings(t, m, want, "F1 close")
}

func TestKeysF1OverChildBlocksAltBUntilCloseThenReturnsToParent(t *testing.T) {
	t.Parallel()
	caller := &runAgentsCaller{resumed: map[string]rpc.Thread{
		"parent-1": {ID: "parent-1", Name: "Parent task", Status: rpc.ThreadStatus{Type: "idle"}},
	}}
	m := newRunAgentsModel(t, caller, 100, 24)
	m.rememberThreadTitle("parent-1", "Parent task")
	m, _ = drive(t, m, resultMsg{op: "resumed", value: &resumedThread{Thread: rpc.Thread{
		ID: "child-1", Name: "Worker", ParentThreadID: "parent-1", Status: rpc.ThreadStatus{Type: "idle"},
	}}})
	assertContains(t, stripANSI(m.dockLines()[0]), "Back to Parent task", "Alt+B")
	m = typeText(t, m, "child draft")
	callsBefore := len(caller.calls)
	m = keyCtxSend(t, m, press(tea.KeyF1, 0, ""))
	keyCtxAssertGroup(t, m, "Compose")
	keyCtxAssertChildDraft(t, m, "child draft", "F1 open")
	m = keyCtxSend(t, m, press('b', tea.ModAlt, ""))
	keyCtxAssertOpen(t, m, "Alt+B under Keys")
	if m.thread.id != "child-1" {
		t.Fatalf("Alt+B under Keys navigated to %q", m.thread.id)
	}
	keyCtxAssertCalls(t, &caller.fakeCaller, callsBefore, "Alt+B under Keys")
	keyCtxAssertChildDraft(t, m, "child draft", "Alt+B under Keys")
	m = keyCtxCloseEsc(t, m)
	keyCtxAssertChildDraft(t, m, "child draft", "Esc close")
	assertContains(t, stripANSI(m.dockLines()[0]), "Back to Parent task", "Alt+B")
	m, cmd := drive(t, m, press('b', tea.ModAlt, ""))
	if cmd == nil {
		t.Fatal("Alt+B after Keys closed produced no parent navigation")
	}
	m = keyCtxExec(t, m, cmd)
	if m.thread.id != "parent-1" || m.thread.parentID != "" {
		t.Fatalf("Alt+B after Keys closed: thread %q parent %q, want parent-1 with no parent", m.thread.id, m.thread.parentID)
	}
	if !slices.Contains(callMethods(caller.calls), "thread/resume") {
		t.Fatalf("Alt+B after Keys closed made no resume call: %v", callMethods(caller.calls))
	}
}

func TestKeysEmptyQuestionSlashHelpAndF1ShowSameBody(t *testing.T) {
	t.Parallel()
	m := paletteModel(t)
	m, _ = drive(t, m, press('?', 0, "?"))
	keyCtxAssertGroup(t, m, "Compose")
	byQuestion := keyCtxPanelBody(t, m)
	m = keyCtxCloseEsc(t, m)
	m = typeText(t, m, "/help")
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	keyCtxAssertGroup(t, m, "Compose")
	bySlash := keyCtxPanelBody(t, m)
	m = keyCtxCloseEsc(t, m)
	m, _ = drive(t, m, press(tea.KeyF1, 0, ""))
	keyCtxAssertGroup(t, m, "Compose")
	byF1 := keyCtxPanelBody(t, m)
	m = keyCtxCloseEsc(t, m)
	if !slices.Equal(byQuestion, bySlash) || !slices.Equal(byQuestion, byF1) {
		t.Fatalf("empty Keys bodies differ:\nquestion:\n%s\nslash:\n%s\nF1:\n%s",
			strings.Join(byQuestion, "\n"), strings.Join(bySlash, "\n"), strings.Join(byF1, "\n"))
	}
	if got := m.input.composer.Expanded(); got != "" {
		t.Fatalf("opening Keys on an empty prompt left draft %q", got)
	}
}

func TestKeysSlashExitUnderBorrowedHelpQuitsWithoutSending(t *testing.T) {
	t.Parallel()
	t.Run("prompt", func(t *testing.T) {
		t.Parallel()
		caller := new(fakeCaller)
		m := newTestModel(caller, Options{})
		m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
		m.thread.id = "t1"
		m = typeText(t, m, "unfinished")
		historyBefore := len(m.input.history.entries)
		callsBefore := len(caller.calls)
		m = keyCtxSend(t, m, press(tea.KeyF1, 0, ""))
		keyCtxAssertGroup(t, m, "Compose")
		m = keyCtxSend(t, m, press('/', 0, "/"))
		m = typeKeys(t, m, "exit")
		m = keyCtxSend(t, m, press(tea.KeyEnter, 0, ""))
		if !m.quitting || m.thread.turnSent {
			t.Fatalf("/exit under Keys: quitting %t, prompt sent %t", m.quitting, m.thread.turnSent)
		}
		if len(m.input.history.entries) != historyBefore {
			t.Fatalf("/exit under Keys recorded %d prompt-history entries, want %d", len(m.input.history.entries), historyBefore)
		}
		keyCtxAssertCalls(t, caller, callsBefore, "/exit under borrowed Keys")
	})
	t.Run("settings", func(t *testing.T) {
		t.Parallel()
		caller := new(fakeCaller)
		m := newTestModel(caller, Options{})
		m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
		m = openSettingsPanel(t, m, "ask")
		if m.settings == nil {
			t.Fatal("setup: Settings did not open")
		}
		callsBefore := len(caller.calls)
		m = keyCtxSend(t, m, press(tea.KeyF1, 0, ""))
		keyCtxAssertGroup(t, m, "Settings")
		m = keyCtxSend(t, m, press('/', 0, "/"))
		m = typeKeys(t, m, "exit")
		m = keyCtxSend(t, m, press(tea.KeyEnter, 0, ""))
		if !m.quitting || m.thread.turnSent {
			t.Fatalf("/exit under Keys over Settings: quitting %t, prompt sent %t", m.quitting, m.thread.turnSent)
		}
		if methods := callMethods(caller.calls[callsBefore:]); slices.Contains(methods, "config/batchWrite") || slices.Contains(methods, "turn/start") {
			t.Fatalf("/exit under Keys over Settings called %v, want no save and no send", methods)
		}
	})
}

func TestKeysHintsShowF1WithDraftAndCtrlODetailsAfterTool(t *testing.T) {
	t.Parallel()
	t.Run("F1 hint", func(t *testing.T) {
		t.Parallel()
		m := paletteModel(t)
		m = typeText(t, m, "x")
		assertContains(t, stripANSI(m.View().Content), "F1 keys")
	})
	t.Run("Ctrl+O details after a tool", func(t *testing.T) {
		t.Parallel()
		m := verbosityModel(t, verbosityMedium)
		m = notifyItem(t, m, "item/completed", commandItem("c1", "completed", 30))
		shown := strings.Contains(dockText(m), "Ctrl+O details")
		m = settleFrames(m)
		if !shown && !strings.Contains(dockText(m), "Ctrl+O details") {
			t.Fatalf("no Ctrl+O details hint after a completed tool:\n%s", dockText(m))
		}
	})
}

func TestKeysHelpAt40x12KeepsFiveBodyRowsAndFitsWidths(t *testing.T) {
	t.Parallel()
	for _, width := range []int{40, 60, 80} {
		t.Run(strconv.Itoa(width), func(t *testing.T) {
			t.Parallel()
			m := newTestModel(nil, Options{})
			m, _ = drive(t, m, tea.WindowSizeMsg{Width: width, Height: 12})
			m, _ = drive(t, m, press(tea.KeyF1, 0, ""))
			keyCtxAssertGroup(t, m, "Compose")
			assertFrame(t, strings.Split(m.View().Content, "\n"), width, 12)
			if rows := visibleKeysBodyRows(m.View().Content); rows < 5 {
				t.Fatalf("Keys at %dx12 shows %d body rows, want at least 5:\n%s", width, rows, stripANSI(m.View().Content))
			}
			m = keyCtxCloseEsc(t, m)
			assertFrame(t, strings.Split(m.View().Content, "\n"), width, 12)
		})
	}
}

func TestKeysF1DuringLiveTurnOpensTurnAndEscDoesNotInterrupt(t *testing.T) {
	t.Parallel()
	m, caller := corpusModel(t)
	m = notifyTurn(t, m, "turn/started", "inProgress")
	if !m.turnLive() {
		t.Fatal("setup: turn is not live")
	}
	callsBefore := len(caller.calls)
	m = keyCtxSend(t, m, press(tea.KeyF1, 0, ""))
	keyCtxAssertGroup(t, m, "Turn")
	m = keyCtxCloseEsc(t, m)
	if !m.turnLive() || m.thread.turnID != "turn-1" {
		t.Fatalf("Esc under Keys disturbed the live turn: live %t, turn %q", m.turnLive(), m.thread.turnID)
	}
	keyCtxAssertCalls(t, caller, callsBefore, "Esc closes Keys during a turn")
	m = keyCtxSend(t, m, press('?', 0, "?"))
	keyCtxAssertGroup(t, m, "Turn")
	m = keyCtxCloseF1(t, m)
	if !m.turnLive() {
		t.Fatal("F1 close disturbed the live turn")
	}
	keyCtxAssertCalls(t, caller, callsBefore, "live turn Keys cycle")
}
