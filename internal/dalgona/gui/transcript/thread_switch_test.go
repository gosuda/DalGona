//go:build gui

package transcript

import (
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func (h *harness) open(thread string) {
	h.t.Helper()
	h.d.mu.Lock()
	h.d.thread = thread
	h.d.mu.Unlock()
	h.key = state.ThreadKey{Endpoint: "local", Thread: thread}
	h.d.owner.Submit(state.OpenView{Window: "w1", Thread: h.key})
	h.settle()
}

func TestReopeningAThreadFollowsItsEnd(t *testing.T) {
	withTranscript(t, manyTurns, func(t *testing.T, h *harness) {
		first := h.key
		h.scroll(-400)
		p := h.tr.panes[first]
		if p.vp.Following() || !p.sel.Anchored {
			t.Fatalf("scrolling 400 dp up left following %v anchored %v", p.vp.Following(), p.sel.Anchored)
		}
		h.open("t2")
		if other := h.tr.panes[h.key]; other == nil || other == p || !other.vp.Following() {
			t.Fatalf("the second thread has pane %p beside %p", other, p)
		}
		h.open(first.Thread)
		if h.tr.panes[first] != p {
			t.Fatal("the first thread lost its pane")
		}
		checkFollowsEnd(t, h, p)
	})
}

func checkFollowsEnd(t *testing.T, h *harness, p *pane) {
	t.Helper()
	if !p.vp.Following() || p.vp.Unseen() != 0 {
		t.Fatalf("reopened thread has following %v unseen %d", p.vp.Following(), p.vp.Unseen())
	}
	if end := p.vp.Total() - 600; p.vp.Offset() != end {
		t.Fatalf("reopened thread shows offset %v, want its end at %v", p.vp.Offset(), end)
	}
	if _, ok := h.button("Jump to latest"); ok {
		t.Fatal("a reopened thread offers Jump to latest")
	}
	h.expect("reply 17")
}

func TestBackAcrossOpeningAndPendingPage(t *testing.T) {
	withTranscript(t, manyTurns, func(t *testing.T, h *harness) {
		first := h.key
		h.scroll(-417)
		h.settle()
		h.router.Source().Execute(key.FocusCmd{Tag: h.tr.FocusTag()})
		h.keyPress("A", key.ModShortcut)
		p := h.tr.panes[first]
		if p.vp.Following() || !p.sel.Anchored || !p.sel.Selected || p.sel.Selection.Collapsed() {
			t.Fatal("expected a detached reader with a selection")
		}
		check := detachedReaderCheck(t, h, first, p)
		h.open("t2")
		h.submit(state.CloseView{Window: "w1", Thread: first})
		h.frame()
		if _, ok := h.d.owner.View().Thread(first); ok {
			t.Fatal("old projection still mounted")
		}
		opened, paged := make(chan struct{}), make(chan struct{})
		h.d.mu.Lock()
		h.d.historyGate = map[string]<-chan struct{}{"dalgona/history/open": opened, "dalgona/history/page": paged}
		h.d.mu.Unlock()
		h.open(first.Thread)
		if tv, ok := h.d.owner.View().Thread(first); !ok || !tv.Opening {
			t.Fatal("expected opening frame")
		}
		check("opening")
		restoreBeforeFirstPage(t, h, first, opened)
		check("pending page")
		close(paged)
		h.settle()
		check("rehydrated")
		if _, ok := h.button("Jump to latest"); !ok {
			t.Fatal("Back lost the detached reader's jump action")
		}
	})
}

func detachedReaderCheck(t *testing.T, h *harness, first state.ThreadKey, p *pane) func(string) {
	t.Helper()
	anchor, selection, offset := p.sel.Anchor, p.sel.Selection, p.vp.Offset()
	return func(stage string) {
		t.Helper()
		if h.tr.panes[first] != p || p.vp.Following() || !p.sel.Anchored || p.sel.Anchor != anchor || !p.sel.Selected || p.sel.Selection != selection || p.vp.Offset() != offset {
			t.Errorf("%s: following=%v anchored=%v anchor=%+v selected=%v offset=%v, want %+v at %v with selection intact", stage, p.vp.Following(), p.sel.Anchored, p.sel.Anchor, p.sel.Selected, p.vp.Offset(), anchor, offset)
		}
	}
}

func restoreBeforeFirstPage(t *testing.T, h *harness, first state.ThreadKey, opened chan struct{}) {
	t.Helper()
	close(opened)
	h.wait()
	if tv, ok := h.d.owner.View().Thread(first); !ok || tv.Opening || tv.HistoryID == "" || tv.HistoryComplete || len(tv.Turns) != 0 {
		t.Fatal("expected admitted snapshot awaiting first page")
	}
	h.tr.RestoreReader(first)
	h.frame()
}

func TestAbandonedBackDoesNotRestoreOnOrdinaryReopening(t *testing.T) {
	withTranscript(t, manyTurns, func(t *testing.T, h *harness) {
		first := h.key
		h.scroll(-417)
		p := h.tr.panes[first]
		if p.vp.Following() || !p.sel.Anchored {
			t.Fatal("reader did not detach")
		}
		h.open("t2")
		h.tr.RestoreReader(first)
		h.open("t3")
		h.open(first.Thread)
		checkFollowsEnd(t, h, p)
	})
}
