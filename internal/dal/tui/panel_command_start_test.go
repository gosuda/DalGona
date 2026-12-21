package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestMachinesExitNeverSubmitsDraft(t *testing.T) {
	t.Parallel()
	m := imageModel(t, new(fakeCaller), "text", "image")
	m = typeKeys(t, m, "unfinished")
	machines := machineModel{active: &machineSession{model: m}, panel: &machinePanel{}}
	machines.active.model.machines = machines.panel
	machines.machineKey(press('/', 0, "/"))
	m = typeKeys(t, machines.active.model, "exit")
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	if !m.quitting || m.thread.turnSent {
		t.Fatalf("/exit: quitting=%t, sent prompt=%t", m.quitting, m.thread.turnSent)
	}
}

func TestMachinesHelpExitNeverSelectsMachine(t *testing.T) {
	t.Parallel()
	set := new(labeledCatalog)
	m := labeledModel(t, set, "/home/u/.dalgona")
	m.active.model.input.composer.SetValue("unfinished")
	machineKeysPress(m, press('g', tea.ModCtrl, ""))
	machineKeysPress(m, press(tea.KeyF1, 0, ""))
	assertKeysOverMachines(t, m)
	machineKeysType(m, "/exit")
	machineKeysPress(m, press(tea.KeyEnter, 0, ""))
	if !m.active.model.quitting || m.active.model.thread.turnSent {
		t.Fatal("/exit over Machines help did not quit without submitting")
	}
	assertNoMachineActions(t, set.actions)
}
