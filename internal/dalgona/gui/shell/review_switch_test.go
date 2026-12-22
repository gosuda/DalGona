//go:build gui

package shell

import (
	"testing"

	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

type threadReviewInput struct {
	reviewInput
	origin state.ThreadKey
}

func (p *threadReviewInput) Layout(gtx layout.Context, env Env) layout.Dimensions {
	if env.Thread != p.origin {
		p.modal, p.label = false, "Destination transcript"
	}
	return p.reviewInput.Layout(gtx, env)
}

func TestSidebarSwitchWithOpenReview(t *testing.T) {
	snap, from, to := queuedSnapshot()
	snap.FollowUps = nil
	checkReviewSwitch(t, snap, from, to)
}

func TestConfirmedDiscardWithOpenReview(t *testing.T) {
	snap, from, to := queuedSnapshot()
	checkReviewSwitch(t, snap, from, to)
}

func checkReviewSwitch(t *testing.T, snap state.Snapshot, from, to state.ThreadKey) {
	t.Helper()
	h := newHarness(t)
	discard := len(snap.FollowUps) != 0
	snap.Threads = append(snap.Threads, openThread(to, "Thread 1"))
	reader := &threadReviewInput{origin: from}
	reader.modal, reader.protected, reader.label = true, true, "Review document"
	h.shell.parts.Transcript = reader
	h.shell.Adopt(from)
	v := snap.View()
	h.settle(v)
	if !h.has("Review document") || !h.shell.transcriptModal() {
		t.Fatal("review was not open")
	}
	h.take()
	h.click(v, "Thread 1")
	if discard {
		h.click(v, discardLabel)
	}
	if got := h.take(); !containsIntent(got, state.OpenView{Window: testWindow, Thread: to}) || len(submitted[state.DiscardFollowUps](got)) != 0 {
		t.Fatalf("expected destination open without premature discard, got %v", got)
	}
	snap.Windows = []state.WindowView{{ID: testWindow, Threads: []state.ThreadKey{from, to}}}
	h.settle(snap.View())
	checkReviewDestination(t, h, to)
	if discard {
		got := h.take()
		key := state.DraftKey{Endpoint: local, Window: testWindow, Thread: from.Thread}
		if !containsIntent(got, state.DiscardFollowUps{Key: key}) || !containsIntent(got, state.CloseView{Window: testWindow, Thread: from}) {
			t.Fatalf("confirmed switch did not release the origin and queue: %v", got)
		}
	}
}

func checkReviewDestination(t *testing.T, h *harness, to state.ThreadKey) {
	t.Helper()
	if h.shell.Open() != to || h.shell.transcriptModal() || h.has("Review document") || !h.has("Destination transcript") {
		t.Fatalf("open %v, visible %v", h.shell.Open(), h.labels())
	}
}
