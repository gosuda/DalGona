//go:build gui

package composer

import (
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestSlashRunQuotesLiteralTargetWithoutExpandingUsageSlot(t *testing.T) {
	h := idleHarness(t, Host{})
	const typed = "/run bad\"{usage} prompt"
	const want = "Unknown recipe \"bad\\\"{usage}\". Usage: /run <boost|teamwork|swarm|path.star> [prompt]"
	assertSlashRunRefused(t, h, typed, want)
	if h.dock.notice.text != want {
		t.Fatalf("recipe refusal = %q, want %q", h.dock.notice.text, want)
	}
}

func TestSandboxCommandRefusesAmbiguousDraftEndpoint(t *testing.T) {
	h := quickSelectorHarness(t)
	h.env.Thread = state.ThreadKey{}
	h.view.endpoints = append(h.view.endpoints, state.EndpointView{ID: "box", Phase: client.PhaseConnected, Live: true})
	h.frame()
	const typed = "/sandbox read-only"
	h.typeText(typed)
	h.press(key.NameReturn, 0)
	if got := intentsOf[state.SetThreadSandbox](h); len(got) != 0 {
		t.Fatalf("ambiguous sandbox selection submitted %+v", got)
	}
	if h.text() != typed || !h.showsPrefix("Open a thread on the intended endpoint") {
		t.Fatalf("draft %q, notice %q", h.text(), h.dock.notice.text)
	}
}

func TestBlameCommandDispatchesTargetAndEnforcesOpenThread(t *testing.T) {
	h := idleHarness(t, Host{})
	h.typeText("/blame internal/a.go:L10-L20")
	h.press(key.NameReturn, 0)
	want := shell.Route{Panel: "blame", Thread: testThreadKey, Context: "internal/a.go:L10-L20"}
	if len(h.routes) != 1 || h.routes[0] != want || h.text() != "" {
		t.Fatalf("routes=%+v text=%q, want %+v and cleared editor", h.routes, h.text(), want)
	}
	h.env.Thread = state.ThreadKey{}
	h.frame()
	h.typeText("/blame internal/a.go")
	h.press(key.NameReturn, 0)
	if len(h.routes) != 1 || h.text() != "/blame internal/a.go" || h.dock.notice.text != shell.ReasonNeedsThread {
		t.Fatalf("without thread: routes=%+v text=%q notice=%q", h.routes, h.text(), h.dock.notice.text)
	}
}
