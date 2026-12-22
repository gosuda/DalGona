package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

type shortDock struct {
	panel int
	live  bool
	band  bool
}

func (d shortDock) rows() int {
	rows := 1 + d.panel
	if d.live {
		rows++
	}
	if d.band {
		rows++
	}
	return rows
}

func checkShortDock(t *testing.T, lines []string, title string, dock shortDock) string {
	t.Helper()
	panel, live, band := dock.panel, dock.live, dock.band
	if want := dock.rows(); len(lines) != want {
		t.Fatalf("dock has %d rows, want %d:\n%s", len(lines), want, strings.Join(lines, "\n"))
	}
	if !strings.HasPrefix(lines[0], "›") {
		t.Fatalf("row 0 is not the input line: %q", lines[0])
	}
	if !strings.HasPrefix(lines[1], title) {
		t.Fatalf("row 1 is not the title: %q", lines[1])
	}
	if live && !strings.Contains(lines[1+panel], "Waiting") {
		t.Fatalf("row %d is not the live row: %q", 1+panel, lines[1+panel])
	}
	if band && !strings.Contains(lines[len(lines)-1], "⊡") {
		t.Fatalf("last row is not the status band: %q", lines[len(lines)-1])
	}
	return strings.Join(lines[1:1+panel], "\n")
}

func checkDockReserveHeight(t *testing.T, height, wantRows int) {
	t.Helper()
	m := newTestModel(new(fakeCaller), Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: height})
	lines, row, col := m.dock()
	if len(lines) != wantRows {
		t.Fatalf("height %d: dock has %d rows, want %d:\n%s", height, len(lines), wantRows, strings.Join(lines, "\n"))
	}
	if height == 1 {
		if row != 0 || col != 0 {
			t.Fatalf("height %d: caret row/col = %d/%d, want 0/0", height, row, col)
		}
		return
	}
	if row < 0 || row >= len(lines) {
		t.Fatalf("height %d: caret row %d is outside the %d dock row(s)", height, row, len(lines))
	}
}

func TestDockReserveAtHeightOneAndTwo(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		height   int
		wantRows int
	}{
		{height: 1, wantRows: 0},
		{height: 2, wantRows: 1},
	} {
		t.Run(fmt.Sprintf("height-%d", tc.height), func(t *testing.T) {
			t.Parallel()
			checkDockReserveHeight(t, tc.height, tc.wantRows)
		})
	}
}
