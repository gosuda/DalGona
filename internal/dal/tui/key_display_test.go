package tui

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func keyDisplayKeys(t *testing.T) keymap {
	t.Helper()
	keys, err := resolveKeys(map[string]string{
		"cycle_mode":     "F2",
		"queue_followup": "F3",
		"review":         "Alt+K",
		"history":        "F4",
		"editor":         "F8",
		"recall_queued":  "F5",
		"machines":       "F9",
	})
	if err != nil {
		t.Fatalf("resolveKeys configured spellings: %v", err)
	}
	return keys
}

func keyDisplayModel(t *testing.T, keys keymap, width, height int) model {
	t.Helper()
	m := newTestModel(new(fakeCaller), Options{bindings: keys})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: width, Height: height})
	return m
}

func keyDisplayTurnModel(t *testing.T, keys keymap) model {
	t.Helper()
	m := keyDisplayModel(t, keys, 80, 24)
	m, _ = drive(t, m, newNotification("thread/started", []byte(`{"thread":{"id":"t1","name":"demo","preview":"","status":{"type":"active","activeFlags":[]},"turns":[]}}`)))
	m.screen.verbosity = verbosityMedium
	return holdPrints(notifyTurn(t, m, "turn/started", "inProgress"))
}

func keyDisplayAbsent(t *testing.T, lines []string, group, chord string, frags ...string) {
	t.Helper()
	if _, ok := keysDocEntry(lines, group, chord, frags...); ok {
		t.Errorf("Keys still lists retired chord %q under %q near %v", chord, group, frags)
	}
}

func TestConfiguredKeyLabelsInKeysPanelByScope(t *testing.T) {
	t.Parallel()
	keys := keyDisplayKeys(t)

	plain, _ := keyMachinePlain(t, keys, "")
	plain, _ = drive(t, plain, press(tea.KeyF1, 0, ""))
	if plain.help == nil {
		t.Fatal("F1 did not open Keys on a plain model")
	}
	_, lines := keysDocCollect(t, plain)
	keysDocAssert(t, lines, "Compose", "F2", "effort")
	keysDocAssert(t, lines, "Compose", "F3", "queues")
	keysDocAssert(t, lines, "Compose", "F4", "history")
	keysDocAssert(t, lines, "Compose", "F8", "editor")
	keysDocAssert(t, lines, "Compose", "F5", "newest")
	keysDocAssert(t, lines, "Turn", "Alt+K", "full")
	keysDocAssert(t, lines, "Approval", "Alt+K", "full", "review")
	keysDocAssert(t, lines, "Approval", "F3", "queues")
	keysDocAssert(t, lines, "Review", "Alt+K", "closes")
	keysDocAssert(t, lines, "Questions", "Shift+Tab", "previous")
	keysDocAssert(t, lines, "Questions", "Shift+Tab", "structured")
	keysDocAssert(t, lines, "Questions", "Alt+Enter", "structured editor")
	keyDisplayAbsent(t, lines, "Compose", "Shift+Tab", "effort")
	keyDisplayAbsent(t, lines, "Compose", "Alt+Enter", "queues")
	keyDisplayAbsent(t, lines, "Compose", "Ctrl+R", "history")
	keyDisplayAbsent(t, lines, "Compose", "Ctrl+G", "editor")
	keyDisplayAbsent(t, lines, "Compose", "Alt+Up", "newest")
	keyDisplayAbsent(t, lines, "Turn", "Ctrl+O", "full")
	keyDisplayAbsent(t, lines, "Approval", "Ctrl+O", "full", "review")
	keyDisplayAbsent(t, lines, "Review", "Ctrl+O", "closes")
	keyDisplayAbsent(t, lines, "Machines", "F9", "Machines")

	capable, _ := keyMachineCapable(t, keys)
	machineKeysPress(capable, press(tea.KeyF1, 0, ""))
	if capable.active.model.help == nil {
		t.Fatal("F1 did not open Keys on a machine-capable model")
	}
	_, capableLines := keysDocCollect(t, capable.active.model)
	keysDocAssert(t, capableLines, "Machines", "F9", "Machines")
	keysDocAssert(t, capableLines, "Machines", "F9", "closes Machines")
	keyDisplayAbsent(t, capableLines, "Compose", "F8", "editor")
	keyDisplayAbsent(t, capableLines, "Compose", "Ctrl+G", "editor")
	keyDisplayAbsent(t, capableLines, "Machines", "Ctrl+G", "Machines")
}

type panelOverflowCase struct {
	name     string
	keys     keymap
	width    int
	layout   panelKind
	cursor   int
	budget   int
	want     []string
	forbid   []string
	chord    string
	fragment string
	rowWidth func(*screenState) int
}

func assertPanelOverflowCue(t *testing.T, tc panelOverflowCase, cue []string) {
	t.Helper()
	joined := strings.Join(cue, "\n")
	for _, want := range tc.want {
		if !strings.Contains(joined, want) {
			t.Errorf("%s: overflow cue = %q, want %q", tc.name, joined, want)
		}
	}
	for _, stale := range tc.forbid {
		if strings.Contains(joined, stale) {
			t.Errorf("%s: overflow cue = %q, want no %q", tc.name, joined, stale)
		}
	}
}

func assertNoPartialPanelOverflowChord(t *testing.T, tc panelOverflowCase, cue []string) {
	t.Helper()
	for _, line := range cue {
		if tc.fragment != "" && strings.Contains(line, tc.fragment) && !strings.Contains(line, tc.chord) {
			t.Errorf("%s: overflow cue half-prints the binding: %q", tc.name, line)
		}
	}
}

func assertPanelOverflowWindow(t *testing.T, tc panelOverflowCase, state *screenState, shown, cue []string) {
	t.Helper()
	if tc.cursor >= 0 && !slices.Contains(shown, strconv.Itoa(tc.cursor)) {
		t.Errorf("%s: overflow lost the cursor row %d: shown=%q cue=%q", tc.name, tc.cursor, shown, cue)
	}
	if len(shown)+len(cue) > tc.budget {
		t.Errorf("%s: overflow overran row budget %d: shown=%q cue=%q", tc.name, tc.budget, shown, cue)
	}
	for _, line := range cue {
		if state.cells(line) > tc.rowWidth(state) {
			t.Errorf("%s: overflow cue line %q exceeds %d cells", tc.name, line, tc.rowWidth(state))
		}
	}
}

func TestPanelOverflowCuesUseConfiguredReviewKey(t *testing.T) {
	t.Parallel()
	f2Keys, err := resolveKeys(map[string]string{"review": "F2"})
	if err != nil {
		t.Fatalf("resolveKeys review F2: %v", err)
	}
	emptyKeys, err := resolveKeys(map[string]string{})
	if err != nil {
		t.Fatalf("resolveKeys empty: %v", err)
	}
	altKKeys := keyDisplayKeys(t)
	body := make([]string, 20)
	for i := range body {
		body[i] = strconv.Itoa(i)
	}
	cases := []panelOverflowCase{
		{name: "F2 wide list", keys: f2Keys, width: 120, layout: panelList, cursor: 9, budget: 4, want: []string{"F2 full view"}, forbid: []string{"Ctrl+O"}, chord: "F2", rowWidth: panelBodyWidth},
		{name: "F2 narrow login", keys: f2Keys, width: 40, layout: panelLogin, cursor: -1, budget: 3, want: []string{"F2 full view"}, forbid: []string{"Ctrl+O"}, chord: "F2", rowWidth: panelRowWidth},
		{name: "Alt+K wide list", keys: altKKeys, width: 120, layout: panelList, cursor: 9, budget: 4, want: []string{"more lines", "Alt+K full view"}, forbid: []string{"Ctrl+O"}, chord: "Alt+K", fragment: "Alt+", rowWidth: panelBodyWidth},
		{name: "Alt+K narrow login", keys: altKKeys, width: 40, layout: panelLogin, cursor: -1, budget: 3, want: []string{"Alt+K full view"}, forbid: []string{"Ctrl+O"}, chord: "Alt+K", fragment: "Alt+", rowWidth: panelRowWidth},
		{name: "empty config wide list", keys: emptyKeys, width: 120, layout: panelList, cursor: 9, budget: 4, want: []string{"Ctrl+O full view"}, forbid: []string{"F2", "Alt+K"}, chord: "Ctrl+O", fragment: "Ctrl+", rowWidth: panelBodyWidth},
	}
	for _, tc := range cases {
		state := &screenState{width: tc.width, height: 40, keys: tc.keys}
		_, shown, cue := state.panelWindow(panelView{layout: tc.layout, body: body, cursor: tc.cursor}, tc.budget)
		assertPanelOverflowCue(t, tc, cue)
		assertNoPartialPanelOverflowChord(t, tc, cue)
		assertPanelOverflowWindow(t, tc, state, shown, cue)
	}
}

func TestConfiguredReviewLabelInFoldedThinkingAndAfterToolDetail(t *testing.T) {
	t.Parallel()
	keys := keyDisplayKeys(t)

	thinking := keyDisplayTurnModel(t, keys)
	for _, delta := range []string{"a\n", "b\n", "c\n"} {
		params := []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"r1","delta":` + strconv.Quote(delta) + `}`)
		thinking = rawUpdate(t, thinking, newNotification("item/reasoning/textDelta", params))
	}
	thinking = notifyItem(t, thinking, "item/completed", `{"type":"reasoning","id":"r1","status":"completed"}`)
	folded := stripANSI(strings.Join(pendingText(thinking.out.pending), "\n"))
	assertContains(t, folded, "Thinking · 3 lines · Alt+K")
	if strings.Contains(folded, "ctrl+o") || strings.Contains(folded, "Ctrl+O") {
		t.Fatalf("folded thinking still names the default review chord:\n%s", folded)
	}

	detail := keyDisplayTurnModel(t, keys)
	detail = notifyItem(t, detail, "item/completed", commandItem("c1", "completed", 30))
	shown := strings.Contains(dockText(detail), "Alt+K details")
	detail = settleFrames(detail)
	if !shown && !strings.Contains(dockText(detail), "Alt+K details") {
		t.Fatalf("no Alt+K details hint after a completed tool:\n%s", dockText(detail))
	}
	if strings.Contains(dockText(detail), "Ctrl+O") {
		t.Fatalf("after-tool hint still names the default review chord:\n%s", dockText(detail))
	}
}

func TestConfiguredHistoryAndQueueLabelsInRecoveryAndCompose(t *testing.T) {
	t.Parallel()
	keys := keyDisplayKeys(t)

	rejected := keyDisplayModel(t, keys, 80, 24)
	rejected.thread.id = "t1"
	rejected.thread.modelName = "openai/demo"
	rejected.conn.link = Link{Endpoint: "proof", Generation: 1}
	rejected.conn.threadOpen = true
	rejected.input.composer.SetValue("newer")
	rejected.applyResult(resultMsg{op: "send", text: "first", err: &rpc.RPCError{Message: "HTTP 429: temporarily rate limited"}})
	assertContains(t, rejected.notice, "F4 to recall")
	if strings.Contains(rejected.notice, "Ctrl+R") {
		t.Fatalf("recovery notice still names the default history chord: %q", rejected.notice)
	}

	compose := keyDisplayTurnModel(t, keys)
	compose = typeText(t, compose, "next draft")
	row := liveRowText(compose)
	assertContains(t, row, "Enter steer · F3 queue")
	if strings.Contains(row, "Alt+Enter") {
		t.Fatalf("compose hint still names the default queue chord: %q", row)
	}
}

func TestConfiguredReviewLabelInApprovalHint(t *testing.T) {
	t.Parallel()
	keys := keyDisplayKeys(t)
	m := keyDisplayModel(t, keys, 120, 40)
	m.thread.id = "t1"
	m, _ = drive(t, m, commandApprovalRequest(make(chan requestAnswer, 1)))
	if len(m.approvals) != 1 {
		t.Fatalf("approval was not queued: %#v", m.approvals)
	}
	assertContains(t, stripANSI(m.View().Content), "Alt+K full view")
	m = armModel(m)
	frame := stripANSI(m.View().Content)
	assertContains(t, frame, "Alt+K full view")
	if strings.Contains(frame, "Ctrl+O") {
		t.Fatalf("approval hint still names the default review chord:\n%s", frame)
	}
}

func TestConfiguredKeyLabelsAt40ColumnsKeepBindingsWhole(t *testing.T) {
	t.Parallel()
	keys := keyDisplayKeys(t)
	m := keyDisplayModel(t, keys, 40, 12)
	m, _ = drive(t, m, press(tea.KeyF1, 0, ""))
	if m.help == nil {
		t.Fatal("F1 did not open Keys at 40 columns")
	}
	assertFrame(t, strings.Split(stripANSI(m.View().Content), "\n"), 40, 12)
	_, lines := keysDocCollect(t, m)
	keysDocAssert(t, lines, "Compose", "F2", "effort")
	keysDocAssert(t, lines, "Compose", "F3", "queues")
	keysDocAssert(t, lines, "Compose", "F4", "history")
	keysDocAssert(t, lines, "Compose", "F8", "editor")
	keysDocAssert(t, lines, "Compose", "F5", "newest")
	keysDocAssert(t, lines, "Turn", "Alt+K", "full")
	keysDocAssert(t, lines, "Questions", "Shift+Tab", "previous")
}

func assertNoPartialCompactLoginChord(t *testing.T, width int, rendered, chord string) {
	t.Helper()
	for n := 1; n < len(chord); n++ {
		if strings.Contains(rendered, chord[:n]+"...") {
			t.Errorf("width %d: compact login cue clips review chord to %q: %q", width, chord[:n]+"...", rendered)
		}
	}
}

func TestRenderedCompactLoginCueKeepsWholeChordFrom32Columns(t *testing.T) {
	t.Parallel()
	keys, err := resolveKeys(map[string]string{"review": "Ctrl+Down"})
	if err != nil {
		t.Fatalf("resolveKeys review Ctrl+Down: %v", err)
	}
	chord := keys.label(keyReview)
	body := make([]string, 39)
	for i := range body {
		body[i] = strconv.Itoa(i)
	}
	for width := 12; width <= 40; width++ {
		state := &screenState{width: width, height: 15, keys: keys}
		rows := framePanel(state, panelView{layout: panelLogin, title: "Login", body: body, cursor: -1}, 5)
		rendered := stripANSI(strings.Join(rows, "\n"))
		assertNoPartialCompactLoginChord(t, width, rendered, chord)
		if width >= 32 && (!strings.Contains(rendered, "36 more") || !strings.Contains(rendered, chord)) {
			t.Errorf("width %d: compact login cue must show omitted count and review chord %q: %q", width, chord, rendered)
		}
		if width >= 40 && !strings.Contains(rendered, chord+" full view") {
			t.Errorf("width %d: compact login cue drops full wording: %q", width, rendered)
		}
	}
}
