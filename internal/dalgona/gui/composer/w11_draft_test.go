//go:build gui

package composer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestW11ShiftEnterInsertsNewlineWithoutSubmitting(t *testing.T) {
	for _, active := range []string{"", "turn-1"} {
		h := newHarness(t, Host{})
		h.view.openThread(active)
		h.focus()
		h.typeText("a")
		h.press(key.NameReturn, key.ModShift)
		if h.text() != "a\n" {
			t.Fatalf("active=%q Shift+Enter text = %q, want a newline", active, h.text())
		}
		if len(intentsOf[state.Send](h))+len(intentsOf[state.Steer](h))+len(intentsOf[state.Enqueue](h)) != 0 {
			t.Fatalf("active=%q Shift+Enter submitted: %+v", active, h.intents)
		}
	}
}

func TestW11RecipeCallIDsStayInTheirWindow(t *testing.T) {
	a := newHarness(t, Host{})
	a.view.openThread("")
	b := newHarness(t, Host{})
	b.view, b.env.view = a.view, a.view
	b.env.Window = "w2"
	for _, h := range []*harness{a, b} {
		h.focus()
		h.typeText("/run boost check it")
		h.press(key.NameReturn, 0)
	}
	ids := []state.CallID{}
	for _, h := range []*harness{a, b} {
		for _, c := range intentsOf[state.Call](h) {
			ids = append(ids, c.ID)
		}
	}
	if len(ids) != 2 {
		t.Fatalf("recipe calls = %v intents a=%+v b=%+v", ids, a.intents, b.intents)
	}
	if ids[0] == ids[1] {
		t.Fatalf("two windows share recipe call ID %q", ids[0])
	}
}

func TestW11TwoWindowDraftsIndependent(t *testing.T) {
	a := newHarness(t, Host{})
	a.view.openThread("")
	b := newHarness(t, Host{})
	b.view, b.env.view = a.view, a.view
	b.env.Window = "w2"
	applyPuts := func(h *harness) {
		for _, p := range intentsOf[state.PutDraft](h) {
			a.view.drafts[p.Key] = p.Draft
		}
	}
	a.focus()
	a.typeText("window one")
	applyPuts(a)
	b.focus()
	b.typeText("window two")
	applyPuts(b)
	a.frame()
	if a.text() != "window one" {
		t.Fatalf("window one text = %q", a.text())
	}
	b.frame()
	if b.text() != "window two" {
		t.Fatalf("window two text = %q", b.text())
	}
	keyB := state.DraftKey{Endpoint: testEndpoint, Window: "w2", Thread: testThread}
	if a.view.drafts[keyB].Text != "window two" || a.view.drafts[testKey].Text != "window one" {
		t.Fatalf("stored drafts = %v", a.view.drafts)
	}
}

func TestW11AttachmentFailureAndQueueAt320KeepDraft(t *testing.T) {
	h := newHarness(t, Host{})
	h.minimumWindow()
	h.view.openThread("turn-1")
	h.focus()
	h.typeText("draft")
	dir := t.TempDir()
	bad := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(bad, []byte("not an image"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.dock.Drop(h.dock.host.generation(), []string{bad}, nil)
	h.awaitWake()
	if h.text() != "draft" {
		t.Fatalf("attachment failure lost draft: %q", h.text())
	}
	if !strings.Contains(h.dock.notice.text, "shot.png") {
		t.Fatalf("attachment failure notice = %q, want it to name shot.png", h.dock.notice.text)
	}
	if len(h.dock.draft.chips) != 0 {
		t.Fatalf("attachment failure left chips = %+v, want empty", h.dock.draft.chips)
	}
	h.typeText(" more\ncontinued")
	h.press(key.NameReturn, key.ModAlt)
	qs := intentsOf[state.Enqueue](h)
	if len(qs) != 1 || qs[0].Key != testKey || qs[0].Draft.Text != "draft more\ncontinued" {
		t.Fatalf("Alt+Enter queued %+v", qs)
	}
	checkQueueRecovery(t, h)
}

func checkQueueRecovery(t *testing.T, h *harness) {
	t.Helper()
	if h.text() != "" || len(intentsOf[state.Send](h))+len(intentsOf[state.Steer](h)) != 0 {
		t.Fatalf("queueing left %q or also submitted the draft: %+v", h.text(), h.intents)
	}
	h.typeText("again")
	if h.text() != "again" {
		t.Fatalf("typing after queueing left %q", h.text())
	}
	requireMinimumDock(t, h)
}

func requireCompletionAboveDock(t *testing.T, h *harness, name string) {
	t.Helper()
	row, ok := h.node(name)
	if !ok || row.Desc.Bounds.Max.Y > h.top {
		t.Fatalf("completion %q at %v must be above dock top %d", name, row.Desc.Bounds, h.top)
	}
	h.requireInWindow(name, row.Desc.Bounds)
	send, ok := h.node("Send")
	if !ok {
		t.Fatal("missing Send action")
	}
	h.requireInWindow("Send", send.Desc.Bounds)
	requireMinimumDock(t, h)
}

func requireMinimumDock(t *testing.T, h *harness) {
	t.Helper()
	if min(h.size.X, h.size.Y) <= 0 || h.size.X > h.width || h.size.Y > int(theme.SmallZoomDockHeight) {
		t.Fatalf("dock size %v outside minimum window allocation", h.size)
	}
}

func TestW11HangulAndCompletionAt320(t *testing.T) {
	h := newHarness(t, Host{})
	h.minimumWindow()
	h.view.openThread("")
	h.focus()
	h.typeText("/")
	requireCompletionAboveDock(t, h, "/model")
	h.press(key.NameEscape, 0)
	if h.text() != "/" {
		t.Fatalf("Escape after completion changed text %q", h.text())
	}
	h.press(key.NameDeleteBackward, 0)
	if h.text() != "" {
		t.Fatalf("clearing slash left text %q", h.text())
	}
	h.typeText("a")
	if h.text() != "a" {
		t.Fatalf("ordinary draft = %q, want a", h.text())
	}
	h.router.Queue(
		key.EditEvent{Range: key.Range{Start: 1, End: 1}, Text: "한"},
		key.CompositionEvent{Start: 1, End: 2},
		key.SelectionEvent{Start: 2, End: 2},
	)
	h.frame()
	h.frame()
	if !h.dock.editor.Composing() {
		t.Fatal("Hangul preedit not active at 320")
	}
	h.press(key.NameReturn, 0)
	if len(intentsOf[state.Send](h)) != 0 {
		t.Fatalf("Enter during Hangul preedit submitted: %+v", h.intents)
	}
	commitHangulAndSend(t, h)
}

func commitHangulAndSend(t *testing.T, h *harness) {
	t.Helper()
	h.router.Queue(
		key.EditEvent{Range: key.Range{Start: 1, End: 2}, Text: "한글"},
		key.CompositionEvent{Start: -1, End: -1},
		key.SelectionEvent{Start: 3, End: 3},
	)
	h.frame()
	h.frame()
	if h.text() != "a한글" {
		t.Fatalf("committed Hangul text = %q", h.text())
	}
	h.press(key.NameReturn, 0)
	if sends := intentsOf[state.Send](h); len(sends) != 1 || sends[0].Draft.Text != "a한글" || len(sends[0].Draft.Attachments) != 0 {
		t.Fatalf("send after Hangul commit = %+v, want one exact a한글", sends)
	}
	if len(intentsOf[state.Steer](h)) != 0 || len(intentsOf[state.Enqueue](h)) != 0 {
		t.Fatalf("Hangul commit also steered or enqueued: %+v", h.intents)
	}
	if h.text() != "" {
		t.Fatalf("send after Hangul commit left text %q", h.text())
	}
	requireMinimumDock(t, h)
}
