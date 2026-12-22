//go:build gui

package composer

import (
	"io"
	"strings"
	"testing"

	"gioui.org/io/key"
	"gioui.org/io/transfer"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestDetourDraftPosition(t *testing.T) {
	h := idleHarness(t, Host{})
	t.Cleanup(h.dock.Close)
	h.ax = accesstest.New()
	h.typeText("éx!")
	original := lastPut(h)
	h.view.drafts[testKey] = original
	for _, away := range []state.DraftKey{{Endpoint: testEndpoint, Window: testWindow, Thread: "other"}, {Endpoint: "remote", Window: testWindow, Thread: testThread}, {Endpoint: testEndpoint, Window: "other", Thread: testThread}} {
		h.router.Queue(key.SelectionEvent{Start: 1, End: 2})
		h.frame()
		h.view.drafts[away] = original
		h.env.Thread = state.ThreadKey{Endpoint: away.Endpoint, Thread: away.Thread}
		h.env.Window = away.Window
		h.frame()
		requireUnsentMessage(h, "éx!", 4, 4)
		h.router.Queue(key.SelectionEvent{Start: 1, End: 1})
		h.frame()
		h.env.Thread, h.env.Window = testThreadKey, testWindow
		h.frame()
		requireUnsentMessage(h, "éx!", 2, 3)
		h.env.Thread.Thread = "elsewhere"
		h.frame()
		h.env.Thread = state.ThreadKey{Endpoint: away.Endpoint, Thread: away.Thread}
		h.env.Window = away.Window
		h.frame()
		requireUnsentMessage(h, "éx!", 2, 2)
		h.env.Thread, h.env.Window = testThreadKey, testWindow
		h.frame()
	}
}

func TestDetourExternalDraft(t *testing.T) {
	for _, next := range []state.Draft{{Text: "éx!", Revision: 6}, {Text: "éy!", Revision: 5}, {Revision: 6}} {
		h := idleHarness(t, Host{})
		t.Cleanup(h.dock.Close)
		h.view.drafts[testKey] = state.Draft{Text: "éx!", Revision: 5}
		h.frame()
		h.router.Queue(key.SelectionEvent{Start: 1, End: 2})
		h.frame()
		h.env.Thread.Thread = "away"
		h.frame()
		h.view.drafts[testKey] = next
		h.env.Thread = testThreadKey
		h.frame()
		end := len(next.Text)
		if got := h.dock.editor.Draft(); got.Text != next.Text || got.Selection != (textinput.Range{Start: end, End: end}) {
			t.Fatalf("return to %+v yielded %+v", next, got)
		}
	}
}

func TestDetourPreeditGuard(t *testing.T) {
	h := composingMessage(t)
	guard, ok := any(h.dock).(interface{ Composing() bool })
	if !ok || !guard.Composing() {
		t.Fatal("message preedit did not guard navigation")
	}
	h.router.Queue(key.EditEvent{Range: key.Range{Start: 1, End: 3}, Text: "漢"}, key.CompositionEvent{Start: -1, End: -1}, key.SelectionEvent{Start: 2, End: 2})
	h.frame()
	requireUnsentMessage(h, "é漢!", 5, 5)
	if guard.Composing() {
		t.Fatal("navigation still guarded after commit")
	}
}

func composingMessage(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t, Host{})
	t.Cleanup(h.dock.Close)
	h.ax = accesstest.New()
	h.view.openThread("")
	h.focus()
	h.typeText("éx!")
	h.router.Queue(key.SelectionEvent{Start: 1, End: 2})
	h.frame()
	h.router.Queue(
		key.EditEvent{Range: key.Range{Start: 1, End: 2}, Text: "かん"},
		key.CompositionEvent{Start: 1, End: 3},
		key.SelectionEvent{Start: 3, End: 3},
		key.SnippetEvent{Start: 0, End: 4},
	)
	h.frame()
	if shown := h.router.EditorState().Snippet.Text; shown != "éかん!" {
		t.Fatalf("IME surrounding text = %q, want the marked replacement", shown)
	}
	return h
}

func requireUnsentMessage(h *harness, text string, start, end int) {
	h.t.Helper()
	if sends := intentsOf[state.Send](h); len(sends) != 0 {
		h.t.Fatalf("editing submitted the message: %+v", sends)
	}
	if stored := lastPut(h).Text; stored != text || h.text() != text {
		h.t.Fatalf("stored %q, field %q, want %q", stored, h.text(), text)
	}
	n := h.ax.Find(h.t, "Message", platform.RoleTextField)
	if n.Value != text || n.Selection != (textinput.Range{Start: start, End: end}) {
		h.t.Fatalf("accessible message %q at %+v, want %q at bytes %d..%d", n.Value, n.Selection, text, start, end)
	}
	if h.ax.Tree.Snapshot().Focus() != n.ID || !h.router.Source().Focused(h.dock.FocusTag()) {
		h.t.Fatal("the message lost accessibility or keyboard focus")
	}
}

func TestComposerCommitReturnDoesNotSendAndOneUndoRestoresSelection(t *testing.T) {
	h := composingMessage(t)
	requireUnsentMessage(h, "éx!", 2, 3)
	h.router.Queue(
		key.EditEvent{Range: key.Range{Start: 1, End: 3}, Text: "漢"},
		key.CompositionEvent{Start: -1, End: -1},
		key.SelectionEvent{Start: 2, End: 2},
		key.Event{Name: key.NameReturn, State: key.Press},
	)
	h.frame()
	requireUnsentMessage(h, "é漢!", 5, 5)
	h.press("Z", key.ModShortcut)
	requireUnsentMessage(h, "éx!", 2, 3)
	h.press(key.NameReturn, 0)
	if sends := intentsOf[state.Send](h); len(sends) != 1 || sends[0].Draft.Text != "éx!" {
		t.Fatalf("a later Return should send only the restored draft, got %+v", sends)
	}
}

func TestComposerCancelRestoresPasteTargetAndRejectedCommitPreservesUndo(t *testing.T) {
	h := composingMessage(t)
	requireUnsentMessage(h, "éx!", 2, 3)
	h.router.Queue(
		key.EditEvent{Range: key.Range{Start: 1, End: 3}},
		key.CompositionEvent{Start: -1, End: -1},
		key.SelectionEvent{Start: 1, End: 1},
		key.Event{Name: key.NameEscape, State: key.Press},
	)
	h.frame()
	requireUnsentMessage(h, "éx!", 2, 3)
	h.press("V", key.ModShortcut)
	if !h.router.ClipboardRequested() {
		t.Fatal("ordinary paste did not request text")
	}
	h.router.Queue(transfer.DataEvent{Type: "application/text", Open: func() io.ReadCloser {
		return io.NopCloser(strings.NewReader("π\r\nz"))
	}})
	h.frame()
	requireUnsentMessage(h, "éπ\nz!", 6, 6)
	h.router.Queue(
		key.EditEvent{Range: key.Range{Start: 4, End: 4}, Text: "は"},
		key.CompositionEvent{Start: 4, End: 5},
		key.SelectionEvent{Start: 5, End: 5},
	)
	h.frame()
	requireUnsentMessage(h, "éπ\nz!", 6, 6)
	h.router.Queue(
		key.EditEvent{Range: key.Range{Start: 4, End: 5}, Text: "葉\x00末"},
		key.CompositionEvent{Start: -1, End: -1},
		key.SelectionEvent{Start: 7, End: 7},
		key.Event{Name: key.NameReturn, State: key.Press},
	)
	h.frame()
	requireUnsentMessage(h, "éπ\nz!", 6, 6)
	h.ax.Find(t, "Copy rejected text", platform.RoleButton)
	h.press("Z", key.ModShortcut)
	requireUnsentMessage(h, "éx!", 2, 3)
}
