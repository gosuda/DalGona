package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func keyMachineResolve(t *testing.T, raw map[string]string) keymap {
	t.Helper()
	keys, err := resolveKeys(raw)
	if err != nil {
		t.Fatalf("resolveKeys(%v): %v", raw, err)
	}
	return keys
}

func keyMachineCapable(t *testing.T, keys keymap) (*machineModel, *labeledCatalog) {
	t.Helper()
	set := new(labeledCatalog)
	mm, err := newMachineModel(set, Options{InitialMachine: "/home/u/.dalgona", bindings: keys}, nil)
	if err != nil {
		t.Fatal(err)
	}
	mm.active.model.screen.width, mm.active.model.screen.height = 104, 30
	mm.active.model = playTerminal(mm.active.model)
	mm.Update(tea.EnvMsg{"EDITOR=", "VISUAL="})
	mm.active.model.input.composer.SetValue("capable draft")
	return mm, set
}

func keyMachinePlain(t *testing.T, keys keymap, draft string) (model, *fakeCaller) {
	t.Helper()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{bindings: keys})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 104, Height: 30})
	m, _ = drive(t, m, tea.EnvMsg{"EDITOR=", "VISUAL="})
	if draft != "" {
		m = typeKeys(t, m, draft)
	}
	return m, caller
}

func keyMachineAssertNoEditor(t *testing.T, notice string) {
	t.Helper()
	if strings.Contains(notice, "set $EDITOR") {
		t.Fatalf("notice = %q, want no external editor remedy", notice)
	}
}

func keyMachineAssertDraft(t *testing.T, m model, want string) {
	t.Helper()
	if got := m.input.composer.Expanded(); got != want {
		t.Fatalf("draft = %q, want %q", got, want)
	}
}

func TestRemappedEditorMachinesChordsRouteByCapability(t *testing.T) {
	t.Parallel()
	keys := keyMachineResolve(t, map[string]string{"editor": "F8", "machines": "F9"})

	t.Run("capable", func(t *testing.T) {
		t.Parallel()
		mm, set := keyMachineCapable(t, keys)
		machineKeysPress(mm, press(tea.KeyF8, 0, ""))
		if mm.panel != nil {
			t.Fatal("F8 opened Machines on a machine-capable model")
		}
		keyMachineAssertNoEditor(t, mm.active.model.notice)
		keyMachineAssertDraft(t, mm.active.model, "capable draft")
		machineKeysPress(mm, press('g', tea.ModCtrl, ""))
		if mm.panel != nil {
			t.Fatal("Ctrl+G opened Machines after machines was remapped to F9")
		}
		keyMachineAssertNoEditor(t, mm.active.model.notice)
		keyMachineAssertDraft(t, mm.active.model, "capable draft")
		machineKeysPress(mm, press(tea.KeyF9, 0, ""))
		if mm.panel == nil {
			t.Fatal("F9 did not open Machines on a machine-capable model")
		}
		keyMachineAssertDraft(t, mm.active.model, "capable draft")
		machineKeysPress(mm, press(tea.KeyF9, 0, ""))
		if mm.panel != nil {
			t.Fatal("F9 did not dismiss Machines on a machine-capable model")
		}
		assertNoMachineActions(t, set.actions)
	})

	t.Run("plain", func(t *testing.T) {
		t.Parallel()
		m, caller := keyMachinePlain(t, keys, "plain draft")
		m, _ = drive(t, m, press(tea.KeyF9, 0, ""))
		if m.machines != nil {
			t.Fatal("F9 opened Machines on a plain prompt")
		}
		keyMachineAssertNoEditor(t, m.notice)
		keyMachineAssertDraft(t, m, "plain draft")
		m, _ = drive(t, m, press('g', tea.ModCtrl, ""))
		keyMachineAssertNoEditor(t, m.notice)
		keyMachineAssertDraft(t, m, "plain draft")
		m, _ = drive(t, m, press(tea.KeyF8, 0, ""))
		assertContains(t, m.notice, "set $EDITOR or $VISUAL to edit drafts externally")
		assertShown(t, m, "set $EDITOR")
		keyMachineAssertDraft(t, m, "plain draft")
		if len(caller.calls) != 0 {
			t.Fatalf("editor chord performed RPC calls: %v", callMethods(caller.calls))
		}
	})
}

func TestSharedEditorMachinesChordRoutesByCapability(t *testing.T) {
	t.Parallel()
	keys := keyMachineResolve(t, map[string]string{"editor": "F8", "machines": "F8"})

	t.Run("capable", func(t *testing.T) {
		t.Parallel()
		mm, set := keyMachineCapable(t, keys)
		machineKeysPress(mm, press('g', tea.ModCtrl, ""))
		if mm.panel != nil {
			t.Fatal("Ctrl+G opened Machines after machines was remapped to F8")
		}
		machineKeysPress(mm, press(tea.KeyF8, 0, ""))
		if mm.panel == nil {
			t.Fatal("shared F8 did not open Machines on a machine-capable model")
		}
		keyMachineAssertDraft(t, mm.active.model, "capable draft")
		machineKeysPress(mm, press(tea.KeyF8, 0, ""))
		if mm.panel != nil {
			t.Fatal("shared F8 did not dismiss Machines on a machine-capable model")
		}
		keyMachineAssertNoEditor(t, mm.active.model.notice)
		assertNoMachineActions(t, set.actions)
	})

	t.Run("plain", func(t *testing.T) {
		t.Parallel()
		m, caller := keyMachinePlain(t, keys, "plain draft")
		m, _ = drive(t, m, press('g', tea.ModCtrl, ""))
		keyMachineAssertNoEditor(t, m.notice)
		keyMachineAssertDraft(t, m, "plain draft")
		m, _ = drive(t, m, press(tea.KeyF8, 0, ""))
		assertContains(t, m.notice, "set $EDITOR or $VISUAL to edit drafts externally")
		assertShown(t, m, "set $EDITOR")
		keyMachineAssertDraft(t, m, "plain draft")
		if len(caller.calls) != 0 {
			t.Fatalf("shared editor chord performed RPC calls: %v", callMethods(caller.calls))
		}
	})
}

func TestDefaultCtrlGRoutesByCapability(t *testing.T) {
	t.Parallel()
	keys := keyMachineResolve(t, map[string]string{})

	t.Run("capable empty config", func(t *testing.T) {
		t.Parallel()
		mm, set := keyMachineCapable(t, keys)
		machineKeysPress(mm, press(tea.KeyF8, 0, ""))
		if mm.panel != nil {
			t.Fatal("F8 opened Machines with empty config")
		}
		keyMachineAssertNoEditor(t, mm.active.model.notice)
		machineKeysPress(mm, press('g', tea.ModCtrl, ""))
		if mm.panel == nil {
			t.Fatal("Ctrl+G did not open Machines with empty config")
		}
		keyMachineAssertDraft(t, mm.active.model, "capable draft")
		machineKeysPress(mm, press('g', tea.ModCtrl, ""))
		if mm.panel != nil {
			t.Fatal("Ctrl+G did not dismiss Machines with empty config")
		}
		assertNoMachineActions(t, set.actions)
	})

	t.Run("plain empty config", func(t *testing.T) {
		t.Parallel()
		m, caller := keyMachinePlain(t, keys, "plain draft")
		m, _ = drive(t, m, press(tea.KeyF9, 0, ""))
		keyMachineAssertNoEditor(t, m.notice)
		keyMachineAssertDraft(t, m, "plain draft")
		m, _ = drive(t, m, press('g', tea.ModCtrl, ""))
		assertContains(t, m.notice, "set $EDITOR or $VISUAL to edit drafts externally")
		assertShown(t, m, "set $EDITOR")
		keyMachineAssertDraft(t, m, "plain draft")
		if len(caller.calls) != 0 {
			t.Fatalf("default editor chord performed RPC calls: %v", callMethods(caller.calls))
		}
	})

	t.Run("plain zero bindings", func(t *testing.T) {
		t.Parallel()
		m, _ := keyMachinePlain(t, keymap{}, "plain draft")
		m, _ = drive(t, m, press('g', tea.ModCtrl, ""))
		assertContains(t, m.notice, "set $EDITOR or $VISUAL to edit drafts externally")
		keyMachineAssertDraft(t, m, "plain draft")
	})
}

func TestRemappedChordsSurviveMachineSwitch(t *testing.T) {
	t.Parallel()
	keys := keyMachineResolve(t, map[string]string{"editor": "F8", "machines": "F9"})
	mm, set := keyMachineCapable(t, keys)
	for _, key := range []tea.KeyPressMsg{
		press(tea.KeyF9, 0, ""), press(tea.KeyDown, 0, ""), press(tea.KeyEnter, 0, ""),
	} {
		_, follow := mm.Update(key)
		for _, msg := range commandMsgs(follow) {
			mm.Update(msg)
		}
	}
	if got := mm.active.model.conn.link.Endpoint; got != "proof" {
		t.Fatalf("selected endpoint = %q, want proof", got)
	}
	if mm.panel != nil {
		t.Fatal("selecting proof left the Machines panel open")
	}
	assertNoMachineActions(t, set.actions)
	machineKeysPress(mm, press(tea.KeyF8, 0, ""))
	if mm.panel != nil {
		t.Fatal("F8 opened Machines after switching machines")
	}
	keyMachineAssertNoEditor(t, mm.active.model.notice)
	machineKeysPress(mm, press('g', tea.ModCtrl, ""))
	if mm.panel != nil {
		t.Fatal("Ctrl+G opened Machines after switching machines")
	}
	keyMachineAssertNoEditor(t, mm.active.model.notice)
	machineKeysPress(mm, press(tea.KeyF9, 0, ""))
	if mm.panel == nil {
		t.Fatal("F9 did not open Machines after switching machines")
	}
	machineKeysPress(mm, press(tea.KeyF9, 0, ""))
	if mm.panel != nil {
		t.Fatal("F9 did not dismiss Machines after switching machines")
	}
	assertNoMachineActions(t, set.actions)
}

func TestRemappedCapableKeysShowMachinesChord(t *testing.T) {
	t.Parallel()
	keys := keyMachineResolve(t, map[string]string{"editor": "F8", "machines": "F9"})
	mm, _ := keyMachineCapable(t, keys)
	machineKeysPress(mm, press(tea.KeyF1, 0, ""))
	if mm.active.model.help == nil {
		t.Fatal("F1 did not open Keys on a machine-capable model")
	}
	_, lines := keysDocCollect(t, mm.active.model)
	keysDocAssert(t, lines, "Machines", "F9", "Machines")
	if _, ok := keysDocEntry(lines, "", "Ctrl+G", "Ctrl+G"); ok {
		t.Fatal("remapped capable Keys still lists Ctrl+G")
	}
	if _, ok := keysDocEntry(lines, "Compose", "F8", "editor"); ok {
		t.Fatal("capable Keys lists the editor chord")
	}
	machineKeysPress(mm, press(tea.KeyEscape, 0, ""))
	if mm.active.model.help != nil {
		t.Fatal("Esc did not close Keys on a machine-capable model")
	}
}

func TestF1OverRemappedMachinesRestoresAndCtrlCCloses(t *testing.T) {
	t.Parallel()
	keys := keyMachineResolve(t, map[string]string{"editor": "F8", "machines": "F9"})
	mm, set := keyMachineCapable(t, keys)
	machineKeysPress(mm, press(tea.KeyF9, 0, ""))
	panel := mm.panel
	if panel == nil {
		t.Fatal("setup: F9 did not open the Machines panel")
	}
	machineKeysPress(mm, press(tea.KeyF1, 0, ""))
	keysAssertMachinesBorrowed(t, mm)
	assertMachinePanelKept(t, mm, "/home/u/.dalgona", panel)
	keysDocAssert(t, keysMachinesCollect(t, mm), "Machines", "F9", "Machines")
	machineKeysPress(mm, press('a', 0, "a"))
	if mm.panel.form != nil || mm.active.model.help == nil {
		t.Fatal("a reached the covered Machines panel while Keys was open")
	}
	machineKeysPress(mm, press(tea.KeyEscape, 0, ""))
	if mm.active.model.help != nil || mm.panel != panel {
		t.Fatal("closing Keys lost the Machines panel")
	}
	assertMachinePanelKept(t, mm, "/home/u/.dalgona", panel)
	machineKeysPress(mm, press('c', tea.ModCtrl, ""))
	if mm.panel != nil {
		t.Fatal("Ctrl+C did not close the Machines panel after remapping")
	}
	if mm.active.model.quitting {
		t.Fatal("Ctrl+C quit instead of closing the Machines panel")
	}
	assertNoMachineActions(t, set.actions)
}

func TestRemappedPlainKeysAndCtrlC(t *testing.T) {
	t.Parallel()
	keys := keyMachineResolve(t, map[string]string{"editor": "F8", "machines": "F9"})
	m, _ := keyMachinePlain(t, keys, "plain draft")
	m, _ = drive(t, m, press(tea.KeyF1, 0, ""))
	if m.help == nil {
		t.Fatal("F1 did not open Keys on a plain prompt")
	}
	_, lines := keysDocCollect(t, m)
	keysDocAssert(t, lines, "Compose", "F8", "editor")
	if _, ok := keysDocEntry(lines, "Machines", "F9", "Machines"); ok {
		t.Fatal("plain Keys lists the machines chord")
	}
	if _, ok := keysDocEntry(lines, "", "Ctrl+G", "Ctrl+G"); ok {
		t.Fatal("remapped plain Keys still lists Ctrl+G")
	}
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if m.help != nil {
		t.Fatal("Esc did not close Keys on a plain prompt")
	}
	keyMachineAssertDraft(t, m, "plain draft")

	empty, _ := keyMachinePlain(t, keys, "")
	empty, _ = drive(t, empty, press('c', tea.ModCtrl, ""))
	if got := empty.hint.text; got != "Ctrl+C again to exit" {
		t.Fatalf("first Ctrl+C hint = %q, want %q", got, "Ctrl+C again to exit")
	}
	if empty.quitting {
		t.Fatal("first Ctrl+C quit instead of arming exit")
	}
	empty, _ = drive(t, empty, press('c', tea.ModCtrl, ""))
	if !empty.quitting {
		t.Fatal("second Ctrl+C did not quit after remapping")
	}
}

func TestDefaultCtrlGKeysMeaningByCapability(t *testing.T) {
	t.Parallel()
	keys := keyMachineResolve(t, map[string]string{})

	t.Run("capable", func(t *testing.T) {
		t.Parallel()
		mm, _ := keyMachineCapable(t, keys)
		machineKeysPress(mm, press(tea.KeyF1, 0, ""))
		if mm.active.model.help == nil {
			t.Fatal("F1 did not open Keys on a machine-capable model")
		}
		_, lines := keysDocCollect(t, mm.active.model)
		keysDocAssert(t, lines, "Machines", "Ctrl+G", "Machines")
		if _, ok := keysDocEntry(lines, "Compose", "Ctrl+G", "editor"); ok {
			t.Fatal("capable default Keys lists Ctrl+G as the editor chord")
		}
	})

	t.Run("plain", func(t *testing.T) {
		t.Parallel()
		m, _ := keyMachinePlain(t, keys, "")
		m, _ = drive(t, m, press(tea.KeyF1, 0, ""))
		if m.help == nil {
			t.Fatal("F1 did not open Keys on a plain prompt")
		}
		_, lines := keysDocCollect(t, m)
		keysDocAssert(t, lines, "Compose", "Ctrl+G", "editor")
		if _, ok := keysDocEntry(lines, "Machines", "Ctrl+G", "Machines"); ok {
			t.Fatal("plain default Keys lists Ctrl+G as the machines chord")
		}
	})
}
