package tui

import (
	"fmt"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestInfoPanelScrollSupportsHomeEndAndHalfPageBindings(t *testing.T) {
	t.Parallel()
	m := rowModel(t, 80)
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 18})
	body := make([]string, 30)
	for i := range body {
		body[i] = fmt.Sprintf("line-%02d", i)
	}
	m.openInfo(&infoPanel{
		kind:    infoUsage,
		title:   "Usage",
		body:    body,
		actions: []string{"Esc close"},
		cursor:  -1,
	})
	m, _ = drive(t, m, press('d', tea.ModCtrl, ""))
	mid := m.info.scroll
	if mid <= 0 {
		t.Fatalf("ctrl+d scroll = %d, want > 0", mid)
	}
	m, _ = drive(t, m, press('G', 0, "G"))
	bottom := m.info.scroll
	if bottom <= mid {
		t.Fatalf("G scroll = %d, want > %d", bottom, mid)
	}
	m, _ = drive(t, m, press('u', tea.ModCtrl, ""))
	if m.info.scroll >= bottom {
		t.Fatalf("ctrl+u scroll = %d, want < %d", m.info.scroll, bottom)
	}
	m, _ = drive(t, m, press('g', 0, "g"))
	if m.info.scroll != 0 {
		t.Fatalf("g scroll = %d, want 0", m.info.scroll)
	}
}

func TestInfoPanelCursorSupportsHomeEndAndMouseWheelClamp(t *testing.T) {
	t.Parallel()
	m := rowModel(t, 80)
	m.openInfo(&infoPanel{
		kind:    infoMCP,
		title:   "MCP servers",
		body:    []string{"one", "two", "three", "four"},
		actions: []string{"Esc close"},
		cursor:  0,
	})
	m, _ = drive(t, m, press(tea.KeyEnd, 0, ""))
	if m.info.cursor != 3 {
		t.Fatalf("End cursor = %d, want 3", m.info.cursor)
	}
	m, _ = drive(t, m, press(tea.KeyHome, 0, ""))
	if m.info.cursor != 0 {
		t.Fatalf("Home cursor = %d, want 0", m.info.cursor)
	}
	m.wheelInfo(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	m.wheelInfo(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if m.info.cursor != 2 {
		t.Fatalf("wheel down cursor = %d, want 2", m.info.cursor)
	}
	for range 5 {
		m.wheelInfo(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	}
	if m.info.cursor != 0 {
		t.Fatalf("wheel up clamp cursor = %d, want 0", m.info.cursor)
	}
}

func TestAgentsPanelGraphShortcutWinsOverScrollHome(t *testing.T) {
	t.Parallel()
	m := rowModel(t, 80)
	m.openInfo(&infoPanel{
		kind:    infoAgents,
		title:   "Agents & Topology",
		body:    []string{"cards"},
		actions: []string{"Esc close"},
		cursor:  -1,
	})
	m.live.agentsTab = agentsTabCards
	m, _ = drive(t, m, press('g', 0, "g"))
	if m.live.agentsTab != agentsTabGraph {
		t.Fatalf("agents tab = %v, want Graph", m.live.agentsTab)
	}
}

func TestInfoPanelMouseWheelClampsSelection(t *testing.T) {
	t.Parallel()
	m := rowModel(t, 80)
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 18})
	m.openInfo(&infoPanel{
		kind:    infoMCP,
		title:   "MCP servers",
		body:    []string{"one", "two", "three", "four"},
		actions: []string{"Esc close"},
		cursor:  0,
	})
	m.mouseEnabled = true
	at := clickText(t, m, "one")
	m, _ = drive(t, m, tea.MouseWheelMsg{Button: tea.MouseWheelUp, X: at.X, Y: at.Y})
	if m.info.cursor != 0 {
		t.Fatalf("wheel up cursor = %d, want 0", m.info.cursor)
	}
	m, _ = drive(t, m, press(tea.KeyEnd, 0, ""))
	m, _ = drive(t, m, tea.MouseWheelMsg{Button: tea.MouseWheelDown, X: at.X, Y: at.Y})
	if m.info.cursor != 3 {
		t.Fatalf("wheel down cursor = %d, want 3", m.info.cursor)
	}
}
