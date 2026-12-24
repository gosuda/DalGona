package tui

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestTmuxResizeWithoutEnvironmentRecoversClippedReserve(t *testing.T) {
	t.Setenv("TMUX", "")
	m := anchorTestModel()
	m.updateTerminal(tea.TerminalVersionMsg{Name: "tmux 3.6"})
	m.resizeTerminal(tea.WindowSizeMsg{Width: 120, Height: 36})
	m.out.geometry = m.currentGeometry()
	var wire strings.Builder
	output := &dockOutput{writer: &wire}
	m.anchorState().output = output
	for _, step := range []struct {
		width, height, reserve int
		move                   string
	}{
		{60, 20, 30, ansi.CursorUp(1) + ansi.CursorDown(1)},
		{100, 30, 15, ""},
		{120, 36, 15, ansi.CursorUp(36) + ansi.CursorDown(2)},
		{60, 20, 13, ansi.CursorUp(1)},
	} {
		m.anchorState().reserve = step.reserve
		m.resizeTerminal(tea.WindowSizeMsg{Width: step.width, Height: step.height})
		m.settle()
		wire.Reset()
		if _, err := output.Write([]byte(ansi.EraseScreenBelow)); err != nil {
			t.Fatal(err)
		}
		want := step.move + ansi.EraseScreenBelow
		if wire.String() != want {
			t.Errorf("%dx%d erase = %q, want %q", step.width, step.height, wire.String(), want)
		}
	}
}

func TestResizeErasesReflowedDockFromFirstRow(t *testing.T) {
	t.Setenv("TMUX", "test")
	family := strings.Repeat("\U0001f468\u200d\U0001f469\u200d\U0001f467", 4) + "\nnext"
	for _, tc := range []struct {
		name                    string
		oldWidth, width, height int
		method                  ansi.Method
		draft                   string
		up                      int
	}{
		{"height grows", 150, 60, 31, ansi.WcWidth, "", 2},
		{"scalar joined emoji", 80, 20, 30, ansi.WcWidth, family, 4},
		{"cluster joined emoji", 80, 20, 30, ansi.GraphemeWidth, family, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := anchorTestModel()
			m.screen.method = tc.method
			m.resizeTerminal(tea.WindowSizeMsg{Width: tc.oldWidth, Height: 30})
			m.input.composer.SetValue(tc.draft)
			m.out.geometry = m.currentGeometry()
			var wire strings.Builder
			output := &dockOutput{writer: &wire}
			m.anchorState().output = output
			m.resizeTerminal(tea.WindowSizeMsg{Width: tc.width, Height: tc.height})
			if _, err := output.Write([]byte(ansi.EraseScreenBelow)); err != nil {
				t.Fatal(err)
			}
			if want := ansi.CursorUp(tc.up) + ansi.EraseScreenBelow; wire.String() != want {
				t.Fatalf("erase = %q, want %q", wire.String(), want)
			}
		})
	}
}

func TestLiveWidthChangeDoesNotCommitDockReserveBeforeAnswer(t *testing.T) {
	t.Setenv("TMUX", "test")
	synctest.Test(t, func(t *testing.T) {
		em, run := startInitialized(150, 30)
		defer run.stop()
		run.send(resultMsg{op: "new", value: &rpc.ThreadStartResponse{Thread: rpc.Thread{ID: "t1"}}})
		bandAtBottom(t, run, em, 30, "thread started")
		run.send(turnStartedMsg())
		run.send(promptEcho("take your time"))
		run.waitFor(t, "prompt", func(_, s string) bool { return strings.Contains(s, "take your time") })
		run.send(answerDelta("Starting."))
		time.Sleep(time.Second)
		synctest.Wait()
		dockRows := len(run.dock())
		for _, width := range []int{60, 150} {
			dock := run.dock()
			run.mu.Lock()
			em.Resize(width, 30)
			run.width = width
			run.mu.Unlock()
			if width == 60 {
				reflowWideDock(t, run, dock, width)
			}
			run.send(tea.WindowSizeMsg{Width: width, Height: 30})
			time.Sleep(time.Second)
			synctest.Wait()
			bandAtBottom(t, run, em, 30, "streaming")
			if got := len(run.dock()); got != dockRows {
				t.Fatalf("dock height at width %d = %d, want %d", width, got, dockRows)
			}
		}
		run.send(docSnapshotNotification(t, "t1", "a1", "Starting."))
		run.send(turnCompleted("interrupted"))
		run.waitFor(t, "answer committed", func(_, s string) bool { return strings.Contains(s, "Starting.") })
		run.send(commitRows("flush", 31))
		run.waitFor(t, "answer in history", func(h, _ string) bool { return strings.Contains(h, "Starting.") })
		checkResizeHistory(t, run)
	})
}

func checkResizeHistory(t *testing.T, run *emulatedRun) {
	t.Helper()
	history := run.history()
	if strings.Count(history, "take your time") != 1 || strings.Count(history, "Starting.") != 1 {
		t.Fatalf("history should contain prompt and answer exactly once:\n%s", history)
	}
	between := rowsBetween(t, strings.Split(history, "\n"), "take your time", "Starting.")
	if len(between) > 1 || strings.TrimSpace(strings.Join(between, "")) != "" {
		t.Fatalf("%d rows between prompt and answer in history, want at most one blank separator", len(between))
	}
}

func reflowWideDock(t *testing.T, run *emulatedRun, dock []string, width int) {
	t.Helper()
	below := 0
	for _, line := range dock[2:] {
		below += (ansi.StringWidth(line)-1)/width + 1
	}
	redraw := ansi.SetModeAutoWrap + ansi.CursorUp(1) + "\r" + strings.Join(dock, "\r\n")
	caret := "\r" + ansi.CursorUp(below) + ansi.CursorForward(2)
	if _, err := run.wire.Write([]byte(redraw + caret)); err != nil {
		t.Fatalf("emulate tmux reflow: %v", err)
	}
}

func TestLiveStopSkipsFillerOverTmuxReserve(t *testing.T) {
	for _, tc := range []struct {
		name     string
		tmuxEnv  string
		detected bool
		reserve  int
		compact  bool
	}{
		{"normal terminal", "", false, 0, false},
		{"tmux environment", "test", false, 2, true},
		{"detected tmux", "", true, 2, true},
		{"tmux environment at first reserve", "test", false, 1, true},
		{"detected tmux at first reserve", "", true, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TMUX", tc.tmuxEnv)
			now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
			m := liveModel(t, &now)
			now = now.Add(2 * time.Second)
			m = notifyItem(t, m, "item/started", "{\"type\":\"commandExecution\",\"id\":\"c1\",\"command\":\"show build\",\"target\":\"show build\",\"status\":\"inProgress\"}")
			if tc.detected {
				m.updateTerminal(tea.TerminalVersionMsg{Name: "tmux 3.6"})
			}
			m.screen.width = 150
			m.screen.height = 30
			m.anchorState().reserve = tc.reserve
			row := stripANSI(m.liveRow())
			prefix := requireWholeStopSuffix(t, m, row)
			if !strings.Contains(prefix, "Working") {
				t.Fatalf("live row prefix = %q, want it to contain %q", prefix, "Working")
			}
			if !strings.Contains(prefix, "Running show build") {
				t.Fatalf("live row prefix = %q, want it to contain %q", prefix, "Running show build")
			}
			if !strings.Contains(prefix, "2s") {
				t.Fatalf("live row prefix = %q, want it to contain %q", prefix, "2s")
			}
			requireStopPlacement(t, m, row, prefix, tc.compact)
			requireExactFitStopCue(t, m)
		})
	}
}

func requireExactFitStopCue(t *testing.T, m model) {
	t.Helper()
	m.screen.width = 40
	m.live.items = []liveItem{{ID: "c2", Type: "commandExecution", Command: "abcdefg", Target: "abcdefg", Status: "inProgress"}}
	if exact := stripANSI(m.liveRow()); !strings.HasSuffix(exact, "Working Running abcdefg Esc Esc stops") {
		t.Fatalf("exact-fit stop cue = %q", exact)
	}
}

func requireStopPlacement(t *testing.T, m model, row, prefix string, compact bool) {
	t.Helper()
	if compact {
		if got, want := strings.TrimSpace(row), prefix+" "+"Esc Esc stops"; got != want {
			t.Fatalf("compact live row = %q, want %q", got, want)
		}
		return
	}
	if cells := m.screen.cells(row); cells != m.screen.width-1 {
		t.Fatalf("padded live row is %d cells at %d columns, want %d: %q", cells, m.screen.width, m.screen.width-1, row)
	}
	if !strings.HasSuffix(row, "Esc Esc stops") {
		t.Fatalf("padded live row should end with %q: %q", "Esc Esc stops", row)
	}
}
