package tui

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestSettingsDoesNotHideRowsBehindEmptyDetails(t *testing.T) {
	t.Parallel()
	for _, width := range []int{60, 120} {
		m := newTestModel(nil, Options{})
		m.conn.product = "dal"
		m.screen.width, m.screen.height = width, 30
		m.openSettings()
		view := stripANSI(strings.Join(m.panelLines(), "\n"))
		if strings.Contains(view, "more lines") || !strings.Contains(view, "Notifications") {
			t.Errorf("%d columns hide settings despite room for 14 rows:\n%s", width, view)
		}
	}
}

func helpScreenPlain(line string) string {
	return strings.TrimSpace(strings.TrimLeft(stripANSI(line), " │┃|"))
}

func helpCueStart(plain string) bool {
	fields := strings.Fields(plain)
	if len(fields) < 3 {
		return false
	}
	if fields[2] != "more" {
		return false
	}
	if fields[0] != "v" && fields[0] != "↓" {
		return false
	}
	for _, r := range fields[1] {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func helpScreenBodyAndCue(m model) ([]string, int) {
	body := []string{}
	cueRows := 0
	inCue := false
	for _, line := range m.panelLines()[1:] {
		plain := helpScreenPlain(line)
		if plain == "" {
			continue
		}
		if strings.Contains(plain, "Esc close") {
			break
		}
		if inCue {
			cueRows++
			continue
		}
		if helpCueStart(plain) {
			inCue, cueRows = true, cueRows+1
			continue
		}
		body = append(body, plain)
	}
	return body, cueRows
}

func assertHelpVisiblePage(t *testing.T, m model, size [2]int, before []string, cueRows int) {
	t.Helper()
	if cueRows == 0 {
		t.Fatalf("%dx%d: Keys shows no overflow cue row on screen:\n%s", size[0], size[1], m.View().Content)
	}
	if len(before) < 5 {
		t.Fatalf("%dx%d: Keys shows %d body rows, want at least 5", size[0], size[1], len(before))
	}
	if size == [2]int{40, 12} && len(before) != 5 {
		t.Fatalf("%dx%d: Keys shows %d body rows beside the cue, want exactly 5", size[0], size[1], len(before))
	}
	if got := len(before) + cueRows + 2; got != len(m.panelLines()) {
		t.Fatalf("%dx%d: panel rows account for %d body + %d cue + header/footer, panel has %d rows", size[0], size[1], len(before), cueRows, len(m.panelLines()))
	}
}

func assertHelpNextLine(t *testing.T, m model, size [2]int, before []string, body []string) int {
	t.Helper()
	wantAt := m.help.scroll + len(before)
	if wantAt >= len(body) {
		t.Fatalf("%dx%d: visible rows reach past the body end", size[0], size[1])
	}
	for i, line := range before {
		if line != strings.TrimSpace(body[m.help.scroll+i]) {
			t.Fatalf("%dx%d: visible row %d starts at %q, want %q from the document", size[0], size[1], i, line, strings.TrimSpace(body[m.help.scroll+i]))
		}
	}
	return wantAt
}

func assertHelpPagedToNextLine(t *testing.T, m model, size [2]int, want string, wantAt int) {
	t.Helper()
	if m.help == nil {
		t.Fatalf("%dx%d: page down closed Keys", size[0], size[1])
	}
	after, _ := helpScreenBodyAndCue(m)
	if len(after) == 0 {
		t.Fatalf("%dx%d: page down shows no body rows", size[0], size[1])
	}
	if after[0] != want {
		t.Fatalf("%dx%d: page down starts at %q, want the line after the last visible row %q", size[0], size[1], after[0], want)
	}
	if m.help.scroll != wantAt {
		t.Fatalf("%dx%d: page down scrolled to %d, want one visible page to %d", size[0], size[1], m.help.scroll, wantAt)
	}
}

func checkHelpPageDoesNotSkipLine(t *testing.T, profile string, size [2]int) {
	t.Helper()
	m := newTestModel(nil, Options{})
	m.screen.iconsSetting = profile
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: size[0], Height: size[1]})
	m, _ = drive(t, m, press(tea.KeyF1, 0, ""))
	if m.help == nil {
		t.Fatalf("%dx%d/%s: F1 did not open Keys", size[0], size[1], profile)
	}
	before, cueRows := helpScreenBodyAndCue(m)
	assertHelpVisiblePage(t, m, size, before, cueRows)
	body := plainBody(m.helpBody())
	wantAt := assertHelpNextLine(t, m, size, before, body)
	want := strings.TrimSpace(body[wantAt])
	m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyPgDown})
	assertHelpPagedToNextLine(t, m, size, want, wantAt)
}

func TestHelpPageDoesNotSkipLineUnderScrollCue(t *testing.T) {
	t.Parallel()
	for _, profile := range []string{"unicode", "ascii", "nerd"} {
		for _, size := range [][2]int{{40, 12}, {60, 14}, {120, 14}} {
			checkHelpPageDoesNotSkipLine(t, profile, size)
		}
	}
}

func TestSettingsLongestLabelDoesNotShiftValue(t *testing.T) {
	t.Parallel()
	for _, width := range []int{60, 120} {
		m := newTestModel(nil, Options{})
		m.screen.width, m.screen.height = width, 30
		m.openSettings()
		m.settings.preview["approval"] = "ask"
		m.settings.preview["sandbox.on_unavailable"] = "adaptive"
		lines := m.panelLines()
		for i, value := range map[int]string{1: "ask", 5: "adaptive"} {
			line := stripANSI(lines[i])
			prefix, _, found := strings.Cut(line, value)
			if !found || m.screen.cells(prefix) != 4+len("Sandbox unavailable  ") {
				t.Errorf("%d columns: misaligned value in %q", width, line)
			}
		}
	}
}

func panelErrorModel(t *testing.T, op string, width, height int) model {
	t.Helper()
	if op != "interrupt" {
		m := newTestModel(nil, Options{})
		m.screen.width, m.screen.height = width, height
		return m
	}
	caller := new(fakeCaller)
	m := liveTurnModel(t, caller)
	m.screen.width, m.screen.height = width, height
	m, _ = acceptedStop(t, m, caller)
	return m
}

func TestPanelErrorsExplainRecoveryWithoutWireCodes(t *testing.T) {
	t.Parallel()
	for op, want := range map[string]string{
		"presetSet":       "Preset failed: unknown preset /login. Run /preset to list presets.",
		"presets":         "Preset list failed: offline. Run /preset again.",
		"undoFilesDryRun": "File restore preview failed: offline. Run /undo-files again.",
		"undoFilesApply":  "File restore failed: offline. Check your files before retrying /undo-files.",
		"handoff":         "Handoff failed: offline. Run /handoff again.",
		"interrupt":       "Interrupt failed: offline. If the turn is still running, press Esc twice, or press Esc once during a retry wait.",
	} {
		for _, width := range []int{60, 120} {
			t.Run(fmt.Sprintf("%s/%d", op, width), func(t *testing.T) {
				t.Parallel()
				m := panelErrorModel(t, op, width, 30)
				err := errors.New("rpc error -32603: offline")
				if op == "presetSet" {
					err = &rpc.RPCError{Code: rpc.CodeInvalidParams, Message: "unknown preset /login"}
				}
				result := resultMsg{op: op, err: err}
				if op == "interrupt" {
					result.text, result.turnID = "t1", "turn-1"
				}
				m, _ = drive(t, m, result)
				assertShown(t, m, want)
			})
		}
	}
}

func TestDeclinedEditKeepsTargetAndDecisionWithoutDiff(t *testing.T) {
	t.Parallel()
	for _, width := range []int{60, 120} {
		m := newTestModel(nil, Options{})
		m.screen.width = width
		item := rpc.Item{Type: rpc.KindFileChange, Status: rpc.StatusDeclined, Arguments: jsontext.Value(`{"paths":["notes.md"]}`), Output: "outside the requested scope", Target: "notes.md", Diagnostic: "outside the requested scope"}
		for _, level := range []string{verbosityMedium, verbosityHigh, verbosityFull} {
			view := stripANSI(strings.Join(m.renderItem(item, level), "\n"))
			assertContains(t, view, "Declined", "notes.md", "outside the requested scope")
		}
		live := liveItem{Type: rpc.KindFileChange, Arguments: jsontext.Value(`{"input":"*** Begin Patch\n*** Update File: notes.md\n@@\n-old line\n+new line\n*** End Patch\n"}`)}
		item.Arguments, item.Target = jsontext.Value(`{"paths":["[masked].md"]}`), "[masked].md"
		settled := live.settle(item)
		assertContains(t, stripANSI(settledText(&m, settled)), "Declined", "[masked].md", "outside the requested scope")
		item.Arguments, item.Target = nil, ""
		settled = live.settle(item)
		text := stripANSI(settledText(&m, settled))
		assertContains(t, text, "Declined", "outside the requested scope")
		if len(settled.Arguments) != 0 || strings.Contains(text, "notes.md") || strings.Contains(text, "+new line") {
			t.Errorf("decline without targets restored preview: %q", text)
		}
	}
}
