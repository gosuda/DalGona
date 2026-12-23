package tui

import (
	"image/color"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
)

const emulatorFaint = 2

func liveRowCells(t *testing.T, run *emulatedRun, text string) (y, x int) {
	t.Helper()
	run.mu.Lock()
	defer run.mu.Unlock()
	for row, line := range strings.Split(run.em.String(), "\n") {
		if before, _, found := strings.Cut(line, text); found {
			return row, len([]rune(before))
		}
	}
	t.Fatalf("screen has no %q:\n%s", text, run.em.String())
	return 0, 0
}

func liveRowAttrs(run *emulatedRun, y, x, width int) []uint8 {
	run.mu.Lock()
	defer run.mu.Unlock()
	attrs := make([]uint8, 0, width)
	for i := range width {
		attrs = append(attrs, run.em.CellAt(x+i, y).Style.Attrs)
	}
	return attrs
}

func requireCellAttrs(t *testing.T, run *emulatedRun, text string, want uint8, what string) {
	t.Helper()
	y, x := liveRowCells(t, run, text)
	for i, attr := range liveRowAttrs(run, y, x, len(text)) {
		if attr&want != want {
			t.Fatalf("%s cell %d has attributes %b, want %b with colour off", what, i, attr, want)
		}
	}
}

func requireColourOffLiveRow(t *testing.T, messages ...tea.Msg) {
	t.Helper()
	run := startEmulated(80, 24, nil)
	defer run.stop()
	run.send(commandDone("seq 1"))
	run.waitFor(t, "first row printed", func(h, s string) bool { return rowCount(h, s, "seq 1") == 1 })
	for _, msg := range messages {
		run.send(msg)
		synctest.Wait()
	}
	run.send(tea.BackgroundColorMsg{Color: color.Black})
	synctest.Wait()
	run.send(newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}`)))
	waitModel(t, run, "turn running", func(m model) bool { return m.thread.state == stateRunning })
	time.Sleep(12*time.Second + 250*time.Millisecond)
	synctest.Wait()
	checkMonochromeDock(t, run)
}

func checkMonochromeDock(t *testing.T, run *emulatedRun) {
	t.Helper()
	var logical string
	waitModel(t, run, "running dock", func(m model) bool {
		logical = m.View().Content
		return m.thread.state == stateRunning
	})
	raw := run.raw()
	run.mu.Lock()
	screen := run.em.String()
	run.mu.Unlock()
	defer func() {
		if t.Failed() {
			t.Logf("logical=%q\nemitted=%q\nemulated=%q", logical, raw, screen)
		}
	}()

	if !hasLiveElapsedRow(stripANSI(logical)) {
		t.Error("logical dock has no Working row with 12s elapsed")
	}
	if colourSGR(t, raw) {
		t.Error("emitted colour sequence with colour off")
	}
	if colourSGR(t, logical) {
		t.Error("logical dock holds a colour sequence with colour off")
	}
	if !hasLiveElapsedRow(screen) {
		t.Fatal("emulated dock has no Working row with 12s elapsed")
	}
	requireCellAttrs(t, run, "Working", emulatorBold|emulatorReverse, "tag")
	y, x := liveRowCells(t, run, "12s")
	for i, attrs := range liveRowAttrs(run, y, x, 3) {
		if attrs&emulatorFaint != 0 {
			t.Fatalf("elapsed cell %d is dimmed with colour off: %b", i, attrs)
		}
	}
}

func hasLiveElapsedRow(view string) bool {
	for line := range strings.SplitSeq(view, "\n") {
		if strings.Contains(line, "Working") && strings.Contains(line, "12s") {
			return true
		}
	}
	return false
}

func TestColourOffKeepsLiveTagReverseOnDumbTerminal(t *testing.T) {
	t.Parallel()
	for _, profile := range []colorprofile.Profile{colorprofile.NoTTY, colorprofile.ASCII} {
		colour := tea.ColorProfileMsg{Profile: profile}
		env := tea.EnvMsg([]string{"TERM=dumb", "NO_COLOR=1"})
		for _, order := range []struct {
			name   string
			first  tea.Msg
			second tea.Msg
		}{
			{"ProfileBeforeEnv", colour, env},
			{"ProfileAfterEnv", env, colour},
		} {
			t.Run(profile.String()+"/"+order.name, func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					requireColourOffLiveRow(t, order.first, order.second)
				})
			})
		}
	}
}

func TestLiveRowColourCheckDetectsEmittedColour(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		run := startEmulated(80, 24, nil)
		defer run.stop()
		run.send(commandDone("seq 1"))
		run.waitFor(t, "first row printed", func(h, s string) bool { return rowCount(h, s, "seq 1") == 1 })
		run.send(tea.ColorProfileMsg{Profile: colorprofile.TrueColor})
		synctest.Wait()
		run.send(tea.EnvMsg([]string{"TERM=xterm-256color"}))
		run.send(tea.BackgroundColorMsg{Color: color.Black})
		synctest.Wait()
		run.send(newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}`)))
		waitModel(t, run, "turn running", func(m model) bool { return m.thread.state == stateRunning })
		time.Sleep(12*time.Second + 250*time.Millisecond)
		synctest.Wait()
		var logical string
		waitModel(t, run, "running dock", func(m model) bool {
			logical = m.View().Content
			return m.thread.state == stateRunning
		})
		if !colourSGR(t, run.raw()) {
			t.Error("expected emitted colour sequence with colour on")
		}
		if !colourSGR(t, logical) {
			t.Error("expected logical dock to hold a colour sequence with colour on")
		}
		if !hasLiveElapsedRow(stripANSI(logical)) {
			t.Error("logical dock has no Working row with 12s elapsed")
		}
	})
}
