package tui

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestStartupDockAndWelcomeAtInitialize(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		em, run := startInitialized(100, 24)
		defer run.stop()
		bandAtBottom(t, run, em, 24, "initialize alone")
		run.send(func(m *model) { m.commit("early", []string{"early output"}) })
		run.waitFor(t, "welcome before early output", func(h, s string) bool {
			before, _, found := strings.Cut(h+s, "early output")
			return found && strings.Contains(before, "dalgona test")
		})
	})
}

func TestFirstRunMissingModelOpensProviderListOnceAtFortyColumns(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		_, run := startInitialized(40, 12)
		defer run.stop()
		run.send(func(m *model) {
			m.conn.startup = startupInitial
			m.input.composer.SetValue("frame draft")
		})
		run.send(resultMsg{op: "new", err: &rpc.RPCError{Code: -32600, Message: "agent: no model is configured; pick one with /model"}})
		run.waitFor(t, "no model provider list", func(_, s string) bool {
			return strings.Contains(s, "No model yet") && strings.Contains(s, "choose a provider")
		})
		run.send(press(tea.KeyEscape, 0, ""))
		run.waitFor(t, "login notice with draft kept", func(h, s string) bool {
			return strings.Contains(h+s, "/login to sign in") && strings.Contains(s, "frame draft")
		})
		time.Sleep(time.Second)
		synctest.Wait()
		if screen := run.screen(); strings.Contains(screen, "No model yet") || !strings.Contains(screen, "frame draft") {
			t.Fatalf("provider list reopened or draft lost after cancel:\n%s", screen)
		}
	})
}
