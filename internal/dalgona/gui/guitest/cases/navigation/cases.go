//go:build gui

package navigation

import (
	"image"
	"strings"
	"testing"
	"unicode/utf8"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

func Cases() []cases.Case {
	active := guitest.Scene{Setup: threadsOnly}
	panel := guitest.Scene{Panel: "keywords", Label: "Active keywords (1)", Setup: matchKeywords}
	out := []cases.Case{
		{Component: 2, Route: "threads", State: "empty", Step: "connected", Scene: guitest.Scene{Empty: true}, Exercise: emptyLane},
		{Component: 2, Route: "threads", State: "loading", Step: "first-page", Scene: guitest.Scene{Empty: true, Setup: loadingThreads}, Exercise: loadingLane},
		{Component: 2, Route: "threads", State: "ready", Step: "selected", Scene: active, Exercise: readyThreads},
		{Component: 2, Route: "threads", State: "ready", Step: "keyboard-switch", Scene: active, Exercise: traverseThreads},
		{Component: 2, Route: "threads", State: "filtered", Step: "active-hit", Scene: active, Exercise: activeHit},
		{Component: 2, Route: "threads", State: "filtered", Step: "working-hit", Scene: active, Exercise: workingHit},
		{Component: 2, Route: "threads", State: "filtered", Step: "no-match", Scene: active, Exercise: noHit},
		{Component: 2, Route: "threads", State: "waiting", Step: "filtered-family", Scene: guitest.Scene{Setup: waitingThreads}, Exercise: waitingFamily},
		{Component: 2, Route: "threads", State: "waiting", Step: "next-request", Scene: guitest.Scene{Setup: waitingThreads}, Exercise: nextWaiting},
		{Component: 2, Route: "threads", State: "paging", Step: "busy", Scene: guitest.Scene{Empty: true, Setup: busyPage}, Exercise: loadingMore},
		{Component: 2, Route: "threads", State: "paging", Step: "failed", Scene: guitest.Scene{Empty: true, Setup: failedPage}, Exercise: failedMore},
		{Component: 2, Route: "threads", State: "paging", Step: "retry", Scene: guitest.Scene{Empty: true, Setup: failedPage}, Exercise: retryMore},
		{Component: 2, Route: "threads", State: "offline", Step: "reconnect", Scene: guitest.Scene{Setup: twoLanes}, Exercise: reconnect},
		{Component: 10, Route: "palette", State: "menu", Step: "open", Scene: active, Exercise: openMenu},
		{Component: 10, Route: "palette", State: "global", Step: "open", Scene: active, Exercise: openPalette},
		{Component: 10, Route: "palette", State: "global", Step: "move-down", Scene: active, Exercise: movePalette},
		{Component: 10, Route: "palette", State: "query", Step: "command-hit", Scene: active, Exercise: commandHit},
		{Component: 10, Route: "palette", State: "query", Step: "invoke-keywords", Scene: active, Exercise: invokeKeywords},
		{Component: 10, Route: "palette", State: "query", Step: "no-match", Scene: active, Exercise: emptyPalette},
		{Component: 10, Route: "palette", State: "query", Step: "disabled", Scene: guitest.Scene{Empty: true}, Exercise: disabledCommand},
		{Component: 10, Route: "palette", State: "query", Step: "open-thread", Scene: active, Exercise: chooseThread},
		{Component: 10, Route: "palette", State: "slash", Step: "ranked", Scene: active, Exercise: slashMatches},
		{Component: 14, Route: "keywords", State: "configured", Step: "open", Scene: panel, Exercise: keywordPanel},
		{Component: 14, Route: "keywords", State: "preview", Step: "match", Scene: panel, Exercise: previewHit},
		{Component: 14, Route: "keywords", State: "preview", Step: "no-match", Scene: panel, Exercise: previewMiss},
		{Component: 14, Route: "keywords", State: "draft", Step: "matched", Scene: guitest.Scene{Setup: matchKeywords}, Exercise: matchedDraft},
		{Component: 14, Route: "keywords", State: "message", Step: "highlight", Scene: guitest.Scene{Setup: markedMessage}, Exercise: highlighted},
		{Component: 14, Route: "keywords", State: "message", Step: "selection", Scene: guitest.Scene{Setup: markedMessage}, Exercise: selectedKeyword},
		{Component: 14, Route: "keywords", State: "message", Step: "invalid-range", Scene: guitest.Scene{Setup: invalidMessage}, Exercise: invalidRange},
	}
	for _, phase := range []endpointPhase{
		{client.PhaseIdle, "Idle"},
		{client.PhaseConnecting, "Connecting"},
		{client.PhaseConnected, "Connected"},
		{client.PhaseReconnecting, "Reconnecting"},
		{client.PhaseOffline, "Offline"},
		{client.PhaseFailed, "Failed"},
		{client.PhaseIncompatible, "Incompatible"},
	} {
		out = append(out, cases.Case{
			Component: 2, Route: "threads", State: strings.ToLower(phase.word), Step: "lane",
			Scene: guitest.Scene{Setup: twoLanes}, Exercise: phase.show,
		})
	}
	return out
}

func require(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func visible(t *testing.T, r *guitest.Rig, name string, role platform.Role) platform.SemanticNode {
	t.Helper()
	n := r.Access.Find(t, name, role)
	if n.Bounds.Empty() || !n.Bounds.In(image.Rectangle{Max: r.Size}) {
		t.Fatalf("%q has no in-window bounds: %v in %v", name, n.Bounds, r.Size)
	}
	return n
}

func threadsOnly(f *guitest.Fixture) error {
	f.Turns = nil
	return nil
}

func typeDraft(t *testing.T, r *guitest.Rig, text string) {
	t.Helper()
	field := visible(t, r, "Message", platform.RoleTextField)
	r.Access.Request(t, field, platform.ActionFocus)
	require(t, r.Advance(0))
	end := utf8.RuneCountInString(text)
	require(t, r.Input(key.EditEvent{Text: text}, key.SelectionEvent{Start: end, End: end}))
	require(t, r.Until("committed message draft", func() bool { return r.View.Draft(messageKey).Text == text }))
	field = visible(t, r, "Message", platform.RoleTextField)
	if field.Value != text || r.Access.Tree.Snapshot().Focus() != field.ID {
		t.Fatalf("expected focused message %q, got %+v", text, field)
	}
}
