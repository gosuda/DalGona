//go:build gui

package shell

import (
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func unsavedFinalDraftView(unsaved bool) *state.View {
	a := state.ThreadKey{Endpoint: local, Thread: "fix"}
	typed := state.DraftKey{Endpoint: local, Window: testWindow, Thread: "fix"}
	snap := state.Snapshot{
		Endpoints: []state.EndpointView{endpoint(local, "local", client.PhaseConnected)},
		Lanes:     map[client.EndpointID]state.LaneView{local: loaded()},
		Threads:   []*state.ThreadView{openThread(a, "Fix the parser")},
		Drafts:    map[state.DraftKey]state.Draft{typed: {Text: "pending manifest commit", Revision: 1}},
		Unsaved:   map[state.DraftKey]bool{typed: unsaved},
	}
	return snap.View()
}

func TestFinalCloseRequestsDecisionOnlyWhenDraftIsUnsavedAndExitRemainsUnconditional(t *testing.T) {
	h := newHarness(t)
	dirty := unsavedFinalDraftView(true)
	h.settle(dirty)
	if !h.shell.Closing(dirty, CloseScope{Final: true}) {
		t.Fatal("ordinary final close did not ask for a decision while draft manifest commit was still unsaved")
	}
	h.frame(dirty)
	if !h.has("unsent draft in Fix the parser") || !h.has("do not survive closing dalgona") {
		t.Fatalf("final close prompt missing unsaved draft details: %v", h.labels())
	}
	h.click(dirty, keepOpenLabel)
	committed := unsavedFinalDraftView(false)
	if h.shell.Closing(committed, CloseScope{Final: true}) {
		t.Fatal("ordinary final close asked after manifest committed the draft revision")
	}

	hExit := newHarness(t)
	hExit.shell.closeWindow = func() {
		if !hExit.shell.Closing(dirty, CloseScope{Final: true}) {
			hExit.windows.closed++
		}
	}
	hExit.settle(dirty)
	hExit.press(dirty, "K", key.ModShortcut)
	setPaletteQuery(t, hExit, dirty, "/exit")
	hExit.press(dirty, key.NameReturn, 0)
	hExit.settle(dirty)
	if hExit.windows.closed != 1 || hExit.shell.close.asking() {
		t.Fatalf("/exit closed=%d asking=%t, want unconditional close", hExit.windows.closed, hExit.shell.close.asking())
	}
}
