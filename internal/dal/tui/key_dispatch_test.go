package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func keyDispatchModel(t *testing.T, caller caller, keys keymap, cwd string) model {
	t.Helper()
	m := newTestModel(caller, Options{Cwd: cwd, bindings: keys})
	m.thread.id = "t1"
	m.thread.cwd = cwd
	m.conn.threadOpen = true
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 100, Height: 30})
	return m
}

func keyDispatchRunning(t *testing.T, caller caller, keys keymap) model {
	t.Helper()
	m := keyDispatchModel(t, caller, keys, "")
	m.thread.state = stateRunning
	m.thread.turnID = "turn-1"
	return m
}

func keyDispatchReviewModel(t *testing.T, keys keymap) model {
	t.Helper()
	m := newTestModel(new(fakeCaller), Options{bindings: keys})
	m = rawUpdate(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m = rawUpdate(t, m, reviewThreadStarted())
	for _, name := range []string{"alpha", "beta", "gamma"} {
		m = rawUpdate(t, m, commandOutput(name, numberedOutput(60)))
		m = settleFrames(m)
	}
	return m
}

func keyDispatchDraft(t *testing.T, m model, want string) {
	t.Helper()
	if got := m.input.composer.Expanded(); got != want {
		t.Fatalf("draft = %q, want %q", got, want)
	}
}

func keyDispatchQueue(t *testing.T, m model, want []string) {
	t.Helper()
	if got := queuedTexts(m.queue); !slices.Equal(got, want) {
		t.Fatalf("queue = %q, want %q", got, want)
	}
}

func TestRemappedCycleModeKeyDispatchThroughPrompt(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	keys := keyMachineResolve(t, map[string]string{"cycle_mode": "F2"})
	m := keyDispatchModel(t, caller, keys, t.TempDir())
	m.thread.approvalMode = "ask"
	m.thread.sandbox = "workspace-write"
	m.setPref("approval", "ask")

	m, _ = drive(t, m, press(tea.KeyTab, tea.ModShift, ""))
	if m.thread.approvalMode != "ask" || m.prefs["approval"] != "ask" || len(caller.calls) != 0 {
		t.Fatalf("former Shift+Tab cycled mode: mode %q prefs %q calls %v", m.thread.approvalMode, m.prefs["approval"], callMethods(caller.calls))
	}

	m, cmd := drive(t, m, press(tea.KeyF2, 0, ""))
	if m.thread.approvalMode != "auto" {
		t.Fatalf("F2 optimistic mode = %q, want auto", m.thread.approvalMode)
	}
	m = runCommand(t, m, cmd, "F2 mode cycle sent no command")
	if len(caller.calls) != 1 {
		t.Fatalf("F2 mode cycle calls = %v, want one config write", callMethods(caller.calls))
	}
	requireApprovalWrite(t, caller.calls[0], "on-request")
	if m.prefs["approval"] != "auto" || m.thread.sandbox != "workspace-write" {
		t.Fatalf("after F2: prefs[approval] = %q sandbox = %q, want auto/workspace-write", m.prefs["approval"], m.thread.sandbox)
	}

	m = submitPromptText(t, m, "first turn")
	if len(caller.calls) != 2 {
		t.Fatalf("turn after F2 calls = %v, want a config write then turn/start", callMethods(caller.calls))
	}
	requireTurnOverrides(t, caller.calls[1], "", "on-request", "workspaceWrite")
}

func TestRemappedQueueAndRecallKeysDispatchThroughPrompt(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	keys := keyMachineResolve(t, map[string]string{"queue_followup": "F3", "recall_queued": "F5"})
	m := keyDispatchRunning(t, caller, keys)

	m = typeText(t, m, "first queued")
	m, _ = drive(t, m, press(tea.KeyEnter, tea.ModAlt, ""))
	keyDispatchDraft(t, m, "first queued")
	keyDispatchQueue(t, m, []string{})

	m, _ = drive(t, m, press(tea.KeyF3, 0, ""))
	keyDispatchQueue(t, m, []string{"first queued"})
	keyDispatchDraft(t, m, "")

	m = typeText(t, m, "second queued")
	m, _ = drive(t, m, press(tea.KeyF3, 0, ""))
	keyDispatchQueue(t, m, []string{"first queued", "second queued"})

	m, _ = drive(t, m, press('q', tea.ModAlt, ""))
	if m.list == nil || m.list.kind != queueKind {
		t.Fatalf("fixed Alt+Q opened %#v, want the queue panel", m.list)
	}
	dock := dockText(m)
	if !strings.Contains(dock, "first queued") || !strings.Contains(dock, "second queued") {
		t.Fatalf("queue panel dock = %q, want both queued drafts", dock)
	}
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if m.list != nil || m.thread.state != stateRunning {
		t.Fatalf("Esc after Alt+Q: list = %#v state = %q, want panel closed while running", m.list, m.thread.state)
	}

	m, _ = drive(t, m, press(tea.KeyUp, tea.ModAlt, ""))
	keyDispatchDraft(t, m, "")
	keyDispatchQueue(t, m, []string{"first queued", "second queued"})

	m, _ = drive(t, m, press(tea.KeyF5, 0, ""))
	keyDispatchDraft(t, m, "second queued")
	keyDispatchQueue(t, m, []string{"first queued"})

	m, _ = drive(t, m, press('u', tea.ModCtrl, ""))
	keyDispatchDraft(t, m, "")

	m, _ = drive(t, m, press(tea.KeyF5, 0, ""))
	keyDispatchDraft(t, m, "first queued")
	keyDispatchQueue(t, m, []string{})

	if len(caller.calls) != 0 {
		t.Fatalf("queue gestures made RPC calls: %v", callMethods(caller.calls))
	}
}

func TestRemappedQueueKeyKeepsSlashPriorityForClear(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	keys := keyMachineResolve(t, map[string]string{"queue_followup": "F3", "recall_queued": "F5"})
	m := keyDispatchRunning(t, caller, keys)
	m.input.composer.SetValue("/clear")

	m, _ = drive(t, m, press(tea.KeyEnter, tea.ModAlt, ""))
	if len(m.queue) != 0 || m.confirm != nil || m.notice != "" {
		t.Fatalf("former Alt+Enter on /clear: queue %q confirm %#v notice %q, want no action", queuedTexts(m.queue), m.confirm, m.notice)
	}
	keyDispatchDraft(t, m, "/clear")

	m, _ = drive(t, m, press(tea.KeyF3, 0, ""))
	if len(m.queue) != 0 || m.confirm != nil || m.notice != busyNotice("clear") || len(caller.calls) != 0 {
		t.Fatalf("busy F3 on /clear: queue %q confirm %#v notice %q calls %v, want the busy refusal", queuedTexts(m.queue), m.confirm, m.notice, callMethods(caller.calls))
	}
}

func TestRemappedHistoryKeyOpensFilteredSearch(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	keys := keyMachineResolve(t, map[string]string{"history": "F4"})
	m := keyDispatchModel(t, caller, keys, "")
	m = keyCtxSeedHistory(t, m)
	calls := len(caller.calls)

	m, _ = drive(t, m, press('r', tea.ModCtrl, ""))
	if m.list != nil {
		t.Fatalf("former Ctrl+R opened %#v, want no history panel", m.list)
	}

	m, _ = drive(t, m, press(tea.KeyF4, 0, ""))
	if m.list == nil || m.list.kind != historyKind {
		t.Fatalf("F4 opened %#v, want the history panel", m.list)
	}
	m = typeKeys(t, m, "alpha")
	dock := dockText(m)
	if !strings.Contains(dock, "alpha one") || !strings.Contains(dock, "alphabet three") || strings.Contains(dock, "beta two") {
		t.Fatalf("filtered history dock = %q, want the alpha prompts without beta two", dock)
	}

	m, _ = drive(t, m, press(tea.KeyDown, 0, ""))
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	if m.list != nil {
		t.Fatalf("Enter in filtered history left %#v open", m.list)
	}
	keyDispatchDraft(t, m, "alpha one")
	if len(caller.calls) != calls {
		t.Fatalf("filtered history recall calls = %v, want no new RPC calls", callMethods(caller.calls))
	}
}

func keyDispatchReviewShown(t *testing.T, m model, title, position, absent string) string {
	t.Helper()
	view := m.View()
	content := stripANSI(view.Content)
	if m.review == nil || !view.AltScreen || !strings.Contains(content, title) || !strings.Contains(content, position) || strings.Contains(content, absent) {
		t.Fatalf("review does not show %q at %s without %q:\n%s", title, position, absent, content)
	}
	return content
}

func keyDispatchReviewOpened(t *testing.T, m model, before string) string {
	t.Helper()
	content := keyDispatchReviewShown(t, m, "gamma", "3/3", "beta")
	if content == stripANSI(before) {
		t.Fatal("F7 did not replace the prompt with the newest Review entry")
	}
	return content
}

func keyDispatchReviewPrevious(t *testing.T, m model) model {
	t.Helper()
	newest := stripANSI(m.View().Content)
	m = rawUpdate(t, m, press('[', 0, "["))
	previous := keyDispatchReviewShown(t, m, "beta", "2/3", "gamma")
	if previous == newest {
		t.Fatal("[ did not move Review to the previous entry")
	}
	return m
}

func keyDispatchReviewRestored(t *testing.T, m model, newest string) model {
	t.Helper()
	m = rawUpdate(t, m, press(']', 0, "]"))
	restored := keyDispatchReviewShown(t, m, "gamma", "3/3", "beta")
	if restored != newest {
		t.Fatal("] did not restore the newest Review entry")
	}
	return m
}

func keyDispatchReviewClosed(t *testing.T, m model, gesture string) {
	t.Helper()
	if m.review != nil || m.View().AltScreen {
		t.Fatalf("%s did not close Review", gesture)
	}
}

func TestRemappedReviewKeyOpensAndClosesReview(t *testing.T) {
	t.Parallel()
	keys := keyMachineResolve(t, map[string]string{"review": "F7"})
	m := keyDispatchReviewModel(t, keys)

	m = rawUpdate(t, m, press('o', tea.ModCtrl, ""))
	if m.review != nil {
		t.Fatal("former Ctrl+O opened Review")
	}
	before := m.View().Content

	m = rawUpdate(t, m, press(tea.KeyF7, 0, ""))
	newest := keyDispatchReviewOpened(t, m, before)

	m = keyDispatchReviewPrevious(t, m)
	m = keyDispatchReviewRestored(t, m, newest)

	m = rawUpdate(t, m, press('o', tea.ModCtrl, ""))
	if m.review == nil {
		t.Fatal("former Ctrl+O closed the F7 Review")
	}

	m = rawUpdate(t, m, press(tea.KeyF7, 0, ""))
	keyDispatchReviewClosed(t, m, "F7")

	m = rawUpdate(t, m, press(tea.KeyF7, 0, ""))
	keyDispatchReviewShown(t, m, "gamma", "3/3", "beta")

	m = rawUpdate(t, m, press(tea.KeyEscape, 0, ""))
	keyDispatchReviewClosed(t, m, "Esc")
}

func TestKeyDispatchEmptySettingsStillUseDefaults(t *testing.T) {
	t.Parallel()
	keys := keyMachineResolve(t, map[string]string{})

	t.Run("cycle mode", func(t *testing.T) {
		t.Parallel()
		caller := new(fakeCaller)
		m := keyDispatchModel(t, caller, keys, t.TempDir())
		m.thread.approvalMode = "ask"
		m.thread.sandbox = "workspace-write"
		m.setPref("approval", "ask")
		m, cmd := drive(t, m, press(tea.KeyTab, tea.ModShift, ""))
		if m.thread.approvalMode != "auto" {
			t.Fatalf("Shift+Tab mode = %q, want auto", m.thread.approvalMode)
		}
		m = runCommand(t, m, cmd, "Shift+Tab mode cycle sent no command")
		if len(caller.calls) != 1 {
			t.Fatalf("Shift+Tab calls = %v, want one config write", callMethods(caller.calls))
		}
		requireApprovalWrite(t, caller.calls[0], "on-request")
	})

	t.Run("queue and recall", func(t *testing.T) {
		t.Parallel()
		m := keyDispatchRunning(t, new(fakeCaller), keys)
		m = typeText(t, m, "default queued")
		m, _ = drive(t, m, press(tea.KeyEnter, tea.ModAlt, ""))
		keyDispatchQueue(t, m, []string{"default queued"})
		keyDispatchDraft(t, m, "")
		m, _ = drive(t, m, press(tea.KeyUp, tea.ModAlt, ""))
		keyDispatchDraft(t, m, "default queued")
		keyDispatchQueue(t, m, []string{})
	})

	t.Run("history", func(t *testing.T) {
		t.Parallel()
		m := keyDispatchModel(t, new(fakeCaller), keys, "")
		m = typeText(t, m, "default prompt")
		m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
		m, _ = drive(t, m, press('r', tea.ModCtrl, ""))
		if m.list == nil || m.list.kind != historyKind {
			t.Fatalf("Ctrl+R opened %#v, want the history panel", m.list)
		}
		if dock := dockText(m); !strings.Contains(dock, "default prompt") {
			t.Fatalf("history dock = %q, want the seeded prompt", dock)
		}
	})

	t.Run("review", func(t *testing.T) {
		t.Parallel()
		m := keyDispatchReviewModel(t, keys)
		m = rawUpdate(t, m, press('o', tea.ModCtrl, ""))
		if m.review == nil {
			t.Fatal("Ctrl+O did not open Review with empty settings")
		}
		m = rawUpdate(t, m, press('o', tea.ModCtrl, ""))
		if m.review != nil {
			t.Fatal("Ctrl+O did not close Review with empty settings")
		}
	})
}
