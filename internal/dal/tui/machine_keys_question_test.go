package tui

import (
	"context"
	"strings"
	"sync"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestQuestionOnMachineListOpensKeysAndKeepsDraft(t *testing.T) {
	t.Parallel()
	set := new(labeledCatalog)
	m := labeledModel(t, set, "/home/u/.dalgona")
	m.active.model.input.composer.SetValue("draft stays")
	machineKeysPress(m, press('g', tea.ModCtrl, ""))
	if m.panel == nil {
		t.Fatal("setup: ctrl+g did not open the Machines panel")
	}
	panel := m.panel
	machineKeysPress(m, press('?', 0, "?"))
	assertKeysOverMachines(t, m)
	assertMachinePanelKept(t, m, "/home/u/.dalgona", panel)
	assertMachineDraftKept(t, m, "draft stays")
	assertNoMachineActions(t, set.actions)
	machineKeysPress(m, press('?', 0, "?"))
	assertKeysClosedOverMachines(t, m)
	assertMachinePanelKept(t, m, "/home/u/.dalgona", panel)
	assertMachineDraftKept(t, m, "draft stays")
}

func TestQuestionDuringMachineSetupOpensKeysAndKeepsDraft(t *testing.T) {
	t.Parallel()
	set := &lateSetupCatalog{entered: make(chan context.Context), finish: make(chan struct{})}
	release := sync.OnceFunc(func() { close(set.finish) })
	defer release()
	m, err := newMachineModel(set, Options{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	m.active.model.screen.width, m.active.model.screen.height = 104, 30
	m.active.model.input.composer.SetValue("local draft stays")
	m.openMachineForm("pair")
	m.panel.form.values = [len(pairingFields)]string{
		"paired", "https://loopback.invalid", strings.Repeat("1", 64), strings.Repeat("2", 64), "one-use-pairing-code-0123456789", "test device",
	}
	m.panel.form.step = len(pairingFields)
	start := m.machineFormKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	if start == nil {
		t.Fatal("setup: consent did not start pairing")
	}
	result := make(chan tea.Msg, 1)
	go func() { result <- start() }()
	ctx := <-set.entered
	panel := m.panel
	machineKeysPress(m, press('?', 0, "?"))
	assertKeysOverMachines(t, m)
	assertMachinePanelKept(t, m, "local", panel)
	assertMachineDraftKept(t, m, "local draft stays")
	assertSetupStillRunning(t, m, ctx, "? during setup")
	release()
	_, follow := m.Update(<-result)
	commandMsgs(follow)
}
