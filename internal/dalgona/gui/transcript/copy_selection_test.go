//go:build gui

package transcript

import (
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/io/key"
)

func TestMixedSpillSelectionDoesNotBlockTheFrameOnDocumentSource(t *testing.T) {
	withTranscriptLive(t, Deps{}, spillAndMessage, func(t *testing.T, h *harness) {
		h.click("Details")
		h.settleUntil("Showing the last 10 of 30000 lines.")
		requireMixedTypedRow(t, h)
		h.tap(h.textPoint("row 30000"))
		h.keyPress("A", key.ModShortcut)
		contentID := h.d.textContentID("after")
		closeGate := installReadGate(h, contentID)
		defer closeGate()

		h.keyPress("C", key.ModShortcut)
		requireFrameNotBlocked(t, h.frame, closeGate, "mixed selection copy blocked the frame on a document source response")
		if h.tr.pendingCopy == nil {
			t.Fatal("mixed selection copy did not continue asynchronously")
		}
		closeGate()
		h.settleUntil("Copied the selection.")
		_, copied, ok := h.router.WriteClipboard()
		if !ok || !strings.Contains(string(copied), "ordinary sentinel") {
			t.Fatalf("mixed selection copy published %q", copied)
		}
	})
}

func TestCopySelectionDoesNotBlockTheFrameOnDocumentSource(t *testing.T) {
	withTranscriptLive(t, Deps{}, assistantTurn("typed assistant reply"), func(t *testing.T, h *harness) {
		h.settle()
		h.tap(h.textPoint("typed assistant"))
		h.keyPress("A", key.ModShortcut)
		contentID := h.d.turns[0].Items[0].Contents[0].ContentID
		closeGate := installReadGate(h, contentID)
		defer closeGate()

		h.router.Queue(key.Event{Name: "C", Modifiers: key.ModShortcut, State: key.Press})
		requireFrameNotBlocked(t, h.frame, closeGate, "selection copy blocked the frame on a document source response")
		if h.tr.pendingSelectionCopy == nil {
			t.Fatal("selection copy did not continue asynchronously")
		}
		closeGate()
		h.settleUntil("Copied the selection.")
	})
}

func requireMixedTypedRow(t *testing.T, h *harness) {
	t.Helper()
	p := h.tr.panes[h.key]
	row := p.rows[identity(h.key, "u1", "after")]
	for range 12 {
		if row.doc != nil {
			if _, typed := row.doc.Typed(); typed {
				break
			}
		}
		h.frame()
	}
	if row.doc == nil {
		t.Fatal("mixed assistant row did not load")
	}
	if _, typed := row.doc.Typed(); !typed {
		t.Fatal("mixed assistant row did not become typed")
	}
}

func installReadGate(h *harness, contentID string) func() {
	gate := make(chan struct{})
	var once sync.Once
	h.d.mu.Lock()
	h.d.readGate = map[readCall]<-chan struct{}{{content: contentID, offset: 0}: gate}
	h.d.mu.Unlock()
	return func() { once.Do(func() { close(gate) }) }
}

func requireFrameNotBlocked(t *testing.T, frame func(), closeGate func(), failure string) {
	t.Helper()
	frameDone := make(chan struct{})
	go func() {
		frame()
		close(frameDone)
	}()
	select {
	case <-frameDone:
	case <-time.After(500 * time.Millisecond):
		closeGate()
		<-frameDone
		t.Fatal(failure)
	}
}
