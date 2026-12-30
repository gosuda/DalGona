//go:build gui

package transcript

import (
	"testing"
	"time"

	"gioui.org/io/key"
)

func TestCopySelectionDoesNotBlockTheFrameOnDocumentSource(t *testing.T) {
	withTranscriptLive(t, Deps{}, assistantTurn("typed assistant reply"), func(t *testing.T, h *harness) {
		h.settle()
		h.tap(h.textPoint("typed assistant"))
		h.keyPress("A", key.ModShortcut)
		contentID := h.d.turns[0].Items[0].Contents[0].ContentID
		gate := make(chan struct{})
		closed := false
		closeGate := func() {
			if !closed {
				closed = true
				close(gate)
			}
		}
		defer closeGate()
		h.d.mu.Lock()
		h.d.readGate = map[readCall]<-chan struct{}{{content: contentID, offset: 0}: gate}
		h.d.mu.Unlock()

		h.router.Queue(key.Event{Name: "C", Modifiers: key.ModShortcut, State: key.Press})
		frameDone := make(chan struct{})
		go func() {
			h.frame()
			close(frameDone)
		}()
		select {
		case <-frameDone:
		case <-time.After(500 * time.Millisecond):
			closeGate()
			<-frameDone
			t.Fatal("selection copy blocked the frame on a document source response")
		}
		if h.tr.pendingSelectionCopy == nil {
			t.Fatal("selection copy did not continue asynchronously")
		}
		closeGate()
		h.settleUntil("Copied the selection.")
	})
}
