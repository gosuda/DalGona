//go:build unix

package e2e

import (
	json "encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const termMatrixSettingsTOML = "[keys]\nreview = \"F7\"\n"

type termMatrixSize struct {
	cols uint16
	rows uint16
}

type termMatrixScreen uint8

const (
	termMatrixMainScreen termMatrixScreen = iota
	termMatrixReviewScreen
)

var termMatrixSizes = []termMatrixSize{
	{160, 48},
	{120, 40},
	{80, 24},
	{60, 15},
	{40, 12},
	{32, 5},
	{32, 4},
	{32, 3},
	{32, 2},
	{32, 1},
	{1, 12},
}

var termMatrixSGRPattern = regexp.MustCompile(`\x1b\[[0-9;]*m`)

type termMatrixRun struct {
	exe         string
	home        string
	baseURL     string
	wsDir       string
	prompt      string
	answer      string
	turn        string
	recordPath  string
	journalHome string
	binDir      string
	extraEnv    []string
	stub        *stubProcess
	daemon      *exec.Cmd
	client      *rpc.Conn
}

func TestTerminalMatrixDalPTY(t *testing.T) {
	bin := buildPTYBinaries(t)
	stub := startLLMStubProcess(t, bin)
	runTermMatrixPTY(t, termMatrixRun{
		exe:        bin.dal,
		baseURL:    stub.baseURL,
		wsDir:      newPTYWorkspace(t),
		prompt:     "hello",
		answer:     "Hello from pty e2e.",
		turn:       "t-hello",
		recordPath: stub.recordPath,
		binDir:     bin.dir,
		extraEnv:   []string{"NO_COLOR=1"},
		stub:       stub,
	})
}

func TestTerminalMatrixDalgonaPTY(t *testing.T) {
	durability := newDurabilityRun(t)
	daemon, client := durability.start(t, make(durabilityEvents, 64))
	runTermMatrixPTY(t, termMatrixRun{
		exe:         durability.bin,
		home:        durability.home,
		wsDir:       durability.workspace,
		prompt:      "remember cedar",
		answer:      "Cedar recorded.",
		journalHome: durability.home,
		binDir:      filepath.Dir(durability.bin),
		extraEnv:    []string{"LOCAL_LLM_KEY=" + stubKey, "DAL_NO_MOTION=1", "NO_COLOR=1"},
		daemon:      daemon,
		client:      client,
	})
}

func (run termMatrixRun) stop(t *testing.T) {
	t.Helper()
	if run.stub != nil {
		run.stub.stop()
	}
	if run.client != nil {
		_ = run.client.Close()
	}
	if run.daemon != nil && run.daemon.ProcessState == nil {
		_ = run.daemon.Process.Kill()
		_ = run.daemon.Wait()
	}
	assertNoLeakedProcesses(t, run.binDir)
}

func runTermMatrixPTY(t *testing.T, run termMatrixRun) {
	t.Helper()
	s := startPTYSession(t, ptyLaunchOpts{
		exe:          run.exe,
		home:         run.home,
		baseURL:      run.baseURL,
		wsDir:        run.wsDir,
		term:         "xterm-256color",
		extraEnv:     run.extraEnv,
		cols:         80,
		rows:         24,
		settingsTOML: termMatrixSettingsTOML,
	})
	waitTermMatrixPrompt(t, s, 24)
	assertTermMatrixNoColor(t, s)
	for _, size := range termMatrixSizes {
		resizeTermMatrix(t, s, size, termMatrixMainScreen)
	}
	resizeTermMatrix(t, s, termMatrixSize{cols: 80, rows: 24}, termMatrixMainScreen)
	driveTermMatrixDraft(t, s, run)
	driveTermMatrixSubmit(t, s, run)
	driveTermMatrixReview(t, s, run)
	assertTermMatrixFit(t, s, termMatrixSize{cols: 80, rows: 24}, termMatrixMainScreen)
	s.sendInput(t, "/exit\r")
	if code := s.waitExit(t); code != 0 {
		t.Fatalf("graceful /exit code = %d, want 0", code)
	}
	run.stop(t)
}

func waitTermMatrixPrompt(t *testing.T, s *ptySession, rows int) {
	t.Helper()
	s.waitUntil(t, "terminal matrix prompt dock", ptyWaitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(screen, "Send a prompt") && strings.Contains(s.physicalRow(rows-1), "dal")
	})
	s.waitSettled(t, ptySettleQuiet)
}

func assertTermMatrixNoColor(t *testing.T, s *ptySession) {
	t.Helper()
	for _, seq := range termMatrixSGRPattern.FindAllString(s.rawString(), -1) {
		if strings.Contains(seq, "38;") || strings.Contains(seq, "48;") {
			t.Fatalf("unexpected SGR color sequence %q under NO_COLOR", seq)
		}
	}
}

func resizeTermMatrix(t *testing.T, s *ptySession, size termMatrixSize, want termMatrixScreen) {
	t.Helper()
	alt := want == termMatrixReviewScreen
	before := len(s.rawString())
	changed := s.cols != int(size.cols) || s.rows != int(size.rows)
	s.resize(t, size.cols, size.rows)
	s.waitUntil(t, fmt.Sprintf("frame at %dx%d alt=%v", size.cols, size.rows, alt), ptyWaitTimeout, func(_, _, raw string) bool {
		return termMatrixFrameReady(s, size, want) && (!changed || len(raw) > before)
	})
	s.waitSettled(t, ptySettleQuiet)
	assertTermMatrixFit(t, s, size, want)
}

func termMatrixFrameReady(s *ptySession, size termMatrixSize, want termMatrixScreen) bool {
	if s.cols != int(size.cols) || s.rows != int(size.rows) || s.isAltScreen() != (want == termMatrixReviewScreen) {
		return false
	}
	if want == termMatrixReviewScreen {
		return termMatrixReviewReady(s, size)
	}
	return termMatrixPrimaryReady(s, size)
}

func termMatrixReviewReady(s *ptySession, size termMatrixSize) bool {
	if size.rows < 3 {
		return true
	}
	if size.cols < 8 {
		return true
	}
	return strings.HasPrefix(s.physicalRow(0), "Review · ")
}

func termMatrixPrimaryReady(s *ptySession, size termMatrixSize) bool {
	if size.rows < 2 {
		return true
	}
	if size.rows >= 5 && size.cols >= 5 {
		top := ptyDockTopRow(s)
		return top > 0 && top < s.rows
	}
	_, cy := s.cursorPos()
	return cy > 0 && cy < s.rows
}

func assertTermMatrixFit(t *testing.T, s *ptySession, size termMatrixSize, want termMatrixScreen) {
	t.Helper()
	alt := want == termMatrixReviewScreen
	_, screen, _ := s.snapshot()
	assertTermMatrixScreen(t, s, size, want, screen)
	top := 0
	if !alt {
		top = termMatrixDockTop(s)
	}
	maxWidth := max(1, int(size.cols)-1)
	for y := top; y < int(size.rows); y++ {
		row := strings.TrimRight(s.physicalRow(y), " ")
		if width := ansi.StringWidth(row); width > maxWidth {
			t.Fatalf("row %d at %dx%d alt=%v has %d cells, want at most %d: %q", y, size.cols, size.rows, alt, width, maxWidth, row)
		}
	}
	if alt {
		assertTermMatrixReviewHeight(t, s, size, screen)
		return
	}
	if height := int(size.rows) - top; height > max(0, int(size.rows)-1) {
		t.Fatalf("dock height at %dx%d = %d, want at most %d:\n%s", size.cols, size.rows, height, max(0, int(size.rows)-1), screen)
	}
}

func assertTermMatrixScreen(t *testing.T, s *ptySession, size termMatrixSize, want termMatrixScreen, screen string) {
	t.Helper()
	alt := want == termMatrixReviewScreen
	if s.isAltScreen() != alt {
		t.Fatalf("alt screen = %v, want %v at %dx%d:\n%s", s.isAltScreen(), alt, size.cols, size.rows, screen)
	}
	if !alt && strings.Contains(screen, "Approval ·") {
		t.Fatalf("unexpected approval card at %dx%d:\n%s", size.cols, size.rows, screen)
	}
}

func termMatrixDockTop(s *ptySession) int {
	if top := ptyDockTopRow(s); top < s.rows {
		return top
	}
	if s.rows < 2 {
		return s.rows
	}
	_, cy := s.cursorPos()
	return min(max(cy, 0), s.rows)
}

func assertTermMatrixReviewHeight(t *testing.T, s *ptySession, size termMatrixSize, screen string) {
	t.Helper()
	if size.cols < 2 {
		return
	}
	height := 0
	for y := range int(size.rows) {
		if strings.TrimSpace(s.physicalRow(y)) != "" {
			height++
		}
	}
	if height > max(1, int(size.rows)-1) {
		t.Fatalf("review height at %dx%d = %d, want at most %d:\n%s", size.cols, size.rows, height, max(1, int(size.rows)-1), screen)
	}
}

func driveTermMatrixDraft(t *testing.T, s *ptySession, run termMatrixRun) {
	t.Helper()
	s.sendInput(t, "한글 café 👨‍👩‍👧 draft")
	s.waitUntil(t, "unicode draft visible", ptyWaitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(screen, "한글") && strings.Contains(screen, "caf")
	})
	assertTermMatrixFit(t, s, termMatrixSize{cols: 80, rows: 24}, termMatrixMainScreen)
	assertTermMatrixProviderNone(t, run)
	historyBefore, _, _ := s.snapshot()
	s.sendInput(t, "\x1bOP")
	s.waitUntil(t, "F1 Keys panel", ptyWaitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(screen, "╭─ Keys") && strings.Contains(screen, "Esc close")
	})
	assertTermMatrixFit(t, s, termMatrixSize{cols: 80, rows: 24}, termMatrixMainScreen)
	s.sendInput(t, "\x1b")
	s.waitUntil(t, "Esc closes Keys with draft kept", ptyWaitTimeout, func(_, screen, _ string) bool {
		return !strings.Contains(screen, "╭─ Keys") && strings.Contains(screen, "한글")
	})
	historyAfter, _, _ := s.snapshot()
	if historyAfter != historyBefore {
		t.Fatalf("primary scrollback changed across F1/Esc:\nbefore:\n%s\nafter:\n%s", historyBefore, historyAfter)
	}
	driveTermMatrixMouseToggle(t, s)
	s.sendInput(t, "\x15")
	s.waitUntil(t, "draft cleared to empty prompt", ptyWaitTimeout, func(_, screen, _ string) bool {
		return !strings.Contains(screen, "한글") && strings.Contains(screen, "Send a prompt")
	})
	s.sendInput(t, run.prompt)
	s.waitUntil(t, "exact prompt drafted", ptyWaitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(screen, "› "+run.prompt)
	})
	assertTermMatrixProviderNone(t, run)
}

func driveTermMatrixMouseToggle(t *testing.T, s *ptySession) {
	t.Helper()
	first := toggleTermMatrixMouse(t, s)
	second := toggleTermMatrixMouse(t, s)
	if first == second {
		t.Fatalf("F6 mouse mode = %v after both toggles, want opposite modes", second)
	}
	_, screen, _ := s.snapshot()
	if !strings.Contains(screen, "한글") {
		t.Fatalf("draft lost across F6 toggles:\n%s", screen)
	}
}

func toggleTermMatrixMouse(t *testing.T, s *ptySession) bool {
	t.Helper()
	before := len(s.rawString())
	s.sendInput(t, "\x1b[17~")
	s.waitUntil(t, "F6 mouse protocol change", ptyWaitTimeout, func(_, _, raw string) bool {
		if len(raw) <= before {
			return false
		}
		_, ok := termMatrixMouseMode(raw[before:])
		return ok
	})
	s.waitSettled(t, ptySettleQuiet)
	_, _, raw := s.snapshot()
	mode, ok := termMatrixMouseMode(raw[before:])
	if !ok {
		t.Fatalf("F6 emitted no mouse mode sequence")
	}
	return mode
}

func termMatrixMouseMode(suffix string) (bool, bool) {
	on := strings.LastIndex(suffix, "\x1b[?1002h")
	off := strings.LastIndex(suffix, "\x1b[?1002l")
	if on < 0 && off < 0 {
		return false, false
	}
	return on > off, true
}

func driveTermMatrixSubmit(t *testing.T, s *ptySession, run termMatrixRun) {
	t.Helper()
	s.sendInput(t, "\r")
	s.waitUntil(t, "scripted answer and idle prompt", ptyWaitTimeout, func(history, screen, _ string) bool {
		return strings.Contains(history+"\n"+screen, run.answer) && strings.Contains(screen, "Send a prompt")
	})
	s.waitSettled(t, ptySettleQuiet)
	assertTermMatrixFit(t, s, termMatrixSize{cols: 80, rows: 24}, termMatrixMainScreen)
	history, screen, _ := s.snapshot()
	if count := strings.Count(history+"\n"+screen, run.answer); count != 1 {
		t.Fatalf("visible answer count = %d, want exactly 1:\n%s\n%s", count, history, screen)
	}
	s.waitUntil(t, "one recorded provider turn", ptyWaitTimeout, func(_, _, _ string) bool {
		count := termMatrixProviderCount(t, run)
		if count > 1 {
			t.Fatalf("provider recorded %d completed turns, want exactly 1", count)
		}
		return count == 1
	})
}

func driveTermMatrixReview(t *testing.T, s *ptySession, run termMatrixRun) {
	t.Helper()
	historyBefore, _, _ := s.snapshot()
	openTermMatrixReview(t, s, run)
	assertTermMatrixFit(t, s, termMatrixSize{cols: 80, rows: 24}, termMatrixReviewScreen)
	assertTermMatrixOldChordInert(t, s, run)
	stepTermMatrixReviewEntry(t, s, run.answer, run.prompt, "]")
	for _, size := range termMatrixSizes {
		resizeTermMatrix(t, s, size, termMatrixReviewScreen)
	}
	resizeTermMatrix(t, s, termMatrixSize{cols: 80, rows: 24}, termMatrixReviewScreen)
	s.waitUntil(t, "review answer after resize restore", ptyWaitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(screen, run.answer)
	})
	closeTermMatrixReviewF7(t, s)
	openTermMatrixReview(t, s, run)
	closeTermMatrixReviewEsc(t, s)
	historyAfter, _, _ := s.snapshot()
	if !strings.HasPrefix(historyAfter, historyBefore) {
		t.Fatalf("primary scrollback changed across Review:\nbefore:\n%s\nafter:\n%s", historyBefore, historyAfter)
	}
}

func openTermMatrixReview(t *testing.T, s *ptySession, run termMatrixRun) {
	t.Helper()
	before := len(s.rawString())
	s.sendInput(t, "\x1b[18~")
	s.waitUntil(t, "F7 Review on alternate screen", ptyWaitTimeout, func(_, screen, raw string) bool {
		return s.isAltScreen() && strings.Contains(screen, run.answer) && len(raw) > before && strings.Contains(raw[before:], "\x1b[?1049h")
	})
}

func assertTermMatrixOldChordInert(t *testing.T, s *ptySession, run termMatrixRun) {
	t.Helper()
	before := len(s.rawString())
	s.sendInput(t, "\x0f")
	_, entry, _ := s.snapshot()
	if !strings.Contains(entry, run.answer) {
		t.Fatalf("old Ctrl+O chord already left the answer entry before \"[\" step:\n%s", entry)
	}
	stepTermMatrixReviewEntry(t, s, run.prompt, run.answer, "[")
	_, screen, raw := s.snapshot()
	if !s.isAltScreen() || !strings.Contains(screen, run.prompt) || (len(raw) >= before && strings.Contains(raw[before:], "\x1b[?1049l")) {
		t.Fatalf("old Ctrl+O chord changed Review state after F7 remap:\n%s", screen)
	}
}

func closeTermMatrixReviewF7(t *testing.T, s *ptySession) {
	t.Helper()
	before := len(s.rawString())
	s.sendInput(t, "\x1b[18~")
	s.waitUntil(t, "F7 closes Review", ptyWaitTimeout, func(_, screen, raw string) bool {
		return !s.isAltScreen() && strings.Contains(screen, "Send a prompt") && len(raw) > before && strings.Contains(raw[before:], "\x1b[?1049l")
	})
}

func closeTermMatrixReviewEsc(t *testing.T, s *ptySession) {
	t.Helper()
	before := len(s.rawString())
	s.sendInput(t, "\x1b")
	s.waitUntil(t, "Esc closes Review", ptyWaitTimeout, func(_, screen, raw string) bool {
		return !s.isAltScreen() && strings.Contains(screen, "Send a prompt") && len(raw) > before && strings.Contains(raw[before:], "\x1b[?1049l")
	})
}

func stepTermMatrixReviewEntry(t *testing.T, s *ptySession, want, other, key string) {
	t.Helper()
	screen := ""
	for range 24 {
		_, screen, _ = s.snapshot()
		if strings.Contains(screen, want) && !strings.Contains(screen, other) {
			return
		}
		s.sendInput(t, key)
		s.waitUntil(t, "review entry change", ptyWaitTimeout, func(_, nextScreen, _ string) bool {
			return nextScreen != screen
		})
		s.waitSettled(t, ptySettleQuiet)
	}
	t.Fatalf("review entry %q not reached after 24 %q presses:\n%s", want, key, screen)
}

func assertTermMatrixProviderNone(t *testing.T, run termMatrixRun) {
	t.Helper()
	if count := termMatrixProviderCount(t, run); count != 0 {
		t.Fatalf("provider already recorded %d completed turns before submit, want 0", count)
	}
}

func termMatrixProviderCount(t *testing.T, run termMatrixRun) int {
	t.Helper()
	if run.recordPath != "" {
		return termMatrixCountLines(t, run.recordPath, func(rec termMatrixRecord) bool {
			return rec.Turn == run.turn
		})
	}
	return termMatrixJournalCount(t, run.journalHome)
}

type termMatrixRecord struct {
	Turn string `json:"turn"`
	Ev   struct {
		Type string `json:"type"`
	} `json:"ev"`
}

func termMatrixCountLines(t *testing.T, path string, match func(termMatrixRecord) bool) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	count := 0
	for line := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var rec termMatrixRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		if match(rec) {
			count++
		}
	}
	return count
}

func termMatrixJournalCount(t *testing.T, home string) int {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(home, "sessions", "*", "journal.jsonl"))
	if err != nil {
		t.Fatalf("glob journals: %v", err)
	}
	count := 0
	for _, path := range paths {
		count += termMatrixCountLines(t, path, func(rec termMatrixRecord) bool {
			return rec.Ev.Type == "turn.completed"
		})
	}
	return count
}
