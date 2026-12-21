package tui

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestWelcomeKeepsProjectOnOneRow(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{Cwd: filepath.FromSlash(strings.Repeat("/長い", 40) + "/project")})
	m.conn.product, m.conn.version = "dal", "v1"
	m.screen.width = 60
	row := stripANSI(strings.Join(m.welcomeLines(""), "\n"))
	if m.screen.cells(row) >= 60 || !strings.HasPrefix(row, "dal v1 · ...") || !strings.HasSuffix(row, filepath.FromSlash("/project")) || strings.Contains(row, "\n") {
		t.Fatalf("wrapped or lost project: %q", row)
	}
	m.conn.opts.Cwd = "/work/line\nbreak"
	if got := stripANSI(strings.Join(m.welcomeLines(""), "\n")); strings.Contains(got, "\n") {
		t.Fatalf("directory broke welcome row: %q", got)
	}
	m.conn.opts.Cwd = ""
	if got := stripANSI(strings.Join(m.welcomeLines(""), "\n")); got != "dal v1" {
		t.Fatalf("dangling delimiter: %q", got)
	}
}

func TestOperationFailureExplainsRecoveryWithoutWireText(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m.applyResult(resultMsg{op: "resumed", err: errors.New("rpc error -32602: unknown thread missing")})
	if m.notice != "Resume failed: unknown thread missing. Run /resume to pick a thread, or /new." {
		t.Errorf("resume notice: %q", m.notice)
	}
	m.applyResult(resultMsg{op: "forkTree", err: &rpc.RPCError{Message: "offline."}})
	if m.notice != "Turn list failed: offline. Retry, use /resume, or start a thread with /new." {
		t.Errorf("fork notice: %q", m.notice)
	}
	m.setStatusHide([]any{"model"})
	if m.notice != "The model segment cannot be hidden." {
		t.Errorf("status notice: %q", m.notice)
	}
}

func TestHelpExplainsPriorityReviewModelsAndMotion(t *testing.T) {
	t.Parallel()
	m := helpModel(t)
	_, lines := keysDocCollect(t, m)
	keysDocAssert(t, lines, "Compose", "Alt+Enter", "never queued")
	keysDocAssert(t, lines, "", "/clear", "context")
	keysDocAssert(t, lines, "", "/exit", "terminal", "quit")
	keysDocAssert(t, lines, "Compose", "@m:", "preset")
	keysDocAssert(t, lines, "Compose", "Tab", "highlighted")
	keysDocAssert(t, lines, "Turn", "Ctrl+O", "full")
	keysDocAssert(t, lines, "", "/preset", "decider")
	keysDocAssert(t, lines, "Turn", "DAL_NO_MOTION=1", "motion")
}

func TestHelpNeverQueuedPhraseAtNarrowWidth(t *testing.T) {
	t.Parallel()
	m := bandModel("/work/ws")
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: 12})
	m, _ = drive(t, m, press(tea.KeyF1, 0, ""))
	if m.help == nil {
		t.Fatal("help did not open at narrow width")
	}
	_, lines := keysDocCollect(t, m)
	keysDocAssert(t, lines, "Compose", "Alt+Enter", "never queued")
	keysDocAssert(t, lines, "Turn", "Ctrl+O", "full")
}
