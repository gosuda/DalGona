//go:build gui

package transcript

import (
	"image"
	"strings"
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestRefreshKeepsShownTurnsLaidOut(t *testing.T) {
	withTranscript(t, manyTurns, func(t *testing.T, h *harness) {
		h.expect("reply 17")
		opened := make(chan struct{})
		h.d.mu.Lock()
		h.d.historyGate = map[string]<-chan struct{}{"dalgona/history/open": opened}
		h.d.mu.Unlock()
		h.submit(state.Refresh{Thread: h.key})
		for range 50 {
			if tv, ok := h.d.owner.View().Thread(h.key); ok && tv.Opening {
				break
			}
			h.frame()
		}
		tv, ok := h.d.owner.View().Thread(h.key)
		if !ok || !tv.Opening || len(tv.Turns) == 0 {
			t.Fatal("expected an opening thread that still holds its turns")
		}
		h.frame()
		h.expect("reply 17")
		close(opened)
		h.settle()
		h.expect("reply 17")
	})
}

func TestFindMatchOnLaterWrappedLineStaysVisibleAfterShrink(t *testing.T) {
	text := "Start here\n\n" + strings.Repeat("word ", 1500) + "needle tail\n\nEnd"
	withTranscript(t, assistantTurn(text), func(t *testing.T, h *harness) {
		h.scroll(-100000)
		h.settle()
		h.tap(h.textPoint("Start"))
		h.keyPress("F", key.ModShortcut)
		h.frame()
		h.findQuery("needle")
		h.settle()
		if got := h.selectedText(); got != "needle" {
			t.Fatalf("find selected %q, want the match", got)
		}
		p := h.tr.panes[h.key]
		top, bottom, line := matchBox(t, p)
		if line == 0 || top < 0 || bottom > p.heightPx || bottom < p.heightPx-100 {
			t.Fatalf("match on line %d spans %d..%d in a %d px reader, want a later line at the bottom edge", line, top, bottom, p.heightPx)
		}
		resizeTranscript(t, h, h.metric, image.Pt(h.size.X, h.size.Y-150))
		top, bottom, _ = matchBox(t, p)
		if top < 0 || bottom > p.heightPx {
			t.Fatalf("after shrinking, the match spans %d..%d outside the %d px reader", top, bottom, p.heightPx)
		}
	})
}

func matchBox(t *testing.T, p *pane) (int, int, int) {
	t.Helper()
	pos := p.sel.Selection.Focus
	row, ok := p.vp.Locate(p.scope, pos)
	at, found := p.resolve(pos)
	if !ok || !found {
		t.Fatal("the match is not resolvable")
	}
	for _, item := range p.placed {
		if item.index != row {
			continue
		}
		flow := item.flow()
		if flow == nil {
			t.Fatal("the match row has no text flow")
		}
		_, top, bottom := caretPixels(flow, at.text, pos.Affinity)
		line := 0
		for i, l := range flow.Lines {
			if float32(top) >= l.Bottom {
				line = i + 1
			}
		}
		y := item.y + item.text.Y
		return y + top, y + bottom, line
	}
	t.Fatal("the match row is not placed")
	return 0, 0, 0
}
