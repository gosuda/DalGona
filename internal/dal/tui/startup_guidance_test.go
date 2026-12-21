package tui

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestWelcomeReservesLastCell(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m.screen.width = 40
	long := strings.Repeat("界", 20)
	for _, fields := range [][3]string{
		{long, "v1", "model"},
		{"dal", long, "model"},
		{"dal", "v1", long},
	} {
		m.conn.product, m.conn.version = fields[0], fields[1]
		row := stripANSI(m.welcomeLines(fields[2])[0])
		if got := m.screen.cells(row); got > 39 {
			t.Errorf("welcome used %d of 40 cells: %q", got, row)
		}
	}
}

func TestWelcomeDoesNotSplitDirectoryComponents(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m.conn.product = "dal"
	m.conn.version = "v1"
	m.conn.opts.Cwd = filepath.FromSlash("/projects/長い名前/e\u0301/界")
	want := filepath.FromSlash("dal v1 · .../e\u0301/界")
	m.screen.width = m.screen.cells(want) + 4
	if got := stripANSI(m.welcomeLines("")[0]); got != want {
		t.Fatalf("partial directory component: %q, want %q", got, want)
	}
}

func TestNewThreadMissingModelOffersModelAndPreset(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m.applyResult(resultMsg{op: "new", err: &rpc.RPCError{Code: -32600, Message: "agent: no model is configured; pick one with /model"}})
	if !strings.Contains(m.notice, "/model") || !strings.Contains(m.notice, "/preset") || strings.Contains(m.notice, "agent:") {
		t.Fatalf("missing model recovery: %q", m.notice)
	}
}

func TestFirstRunAPIKeySuccessOffersModelOrPresetWithoutReloginNotice(t *testing.T) {
	t.Parallel()
	m, caller, _ := firstRunPicker(t)
	m = typeText(t, m, "openai")
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	m = typeText(t, m, "sk-test-key")
	m, command := drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runPickCommand(t, m, command)
	if m.login != nil {
		t.Fatal("login panel stayed open after the provider accepted the key")
	}
	if strings.Contains(m.notice, "/login to sign in") {
		t.Fatalf("successful sign-in still asks to sign in: %q", m.notice)
	}
	assertContains(t, m.View().WindowTitle, "Setup")
	if strings.Contains(liveRowText(m), "Ready") || m.input.composer.Value() != "keep this draft" {
		t.Fatalf("draft lost or false readiness after sign-in: %q", m.input.composer.Value())
	}
	want := []string{"thread/start", rpc.MethodAuthProviders, rpc.MethodAuthStart, rpc.MethodAuthSubmit}
	if got := callMethods(caller.calls); !slices.Equal(got, want) {
		t.Fatalf("sign-in issued calls %q, want %q", got, want)
	}
	m, command = drive(t, m, newNotification(rpc.MethodAuthCompleted, []byte(`{"transactionId":"tx-1","target":{"kind":"provider","id":"openai"},"provider":"openai","state":"succeeded","success":true}`)))
	assertContains(t, m.notice, "Signed in to openai", "/model", "/preset")
	m = runCommand(t, m, command, "completed sign-in did not reload the model list")
	want = append(want, "model/list")
	if got := callMethods(caller.calls); !slices.Equal(got, want) || m.login != nil || m.input.composer.Value() != "keep this draft" {
		t.Fatalf("acknowledgement repeated work or lost the draft: %q, draft %q", got, m.input.composer.Value())
	}
}
