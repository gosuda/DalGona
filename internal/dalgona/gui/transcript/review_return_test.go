//go:build gui

package transcript

import (
	"errors"
	"testing"
	"time"

	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestReviewReturnWaitsForHistory(t *testing.T) {
	withTranscript(t, reviewTurn, func(t *testing.T, h *harness) {
		h.keyPress("O", key.ModShortcut)
		h.settle()
		if !h.tr.SuspendReview() {
			t.Fatal("review did not suspend")
		}
		h.frame()
		h.tr.ResumeReview(h.key)
		r := h.tr.review
		tv, _ := h.d.owner.View().Thread(h.key)
		loading := &state.ThreadView{Link: tv.Link}
		if r.prepare(layout.Context{}, h.tr.env, loading) || !r.active() || h.tr.notice == errRecordedSourceChanged.Error() {
			t.Fatal("review mounted or rejected its source before history arrived")
		}
		frame := r.pane.frame
		h.frame()
		if !r.active() || r.pane.frame == frame {
			t.Fatal("review did not return with the source page")
		}
	})
}

func returningReview(t *testing.T, h *harness) *reviewer {
	t.Helper()
	h.keyPress("O", key.ModShortcut)
	h.settle()
	if !h.tr.SuspendReview() {
		t.Fatal("review did not suspend")
	}
	h.tr.ResumeReview(h.key)
	return h.tr.review
}

func TestReviewReturnPageFailure(t *testing.T) {
	withTranscript(t, reviewTurn, func(t *testing.T, h *harness) {
		r := returningReview(t, h)
		original, _ := h.d.owner.View().Thread(h.key)
		tv := &state.ThreadView{Key: h.key, Link: original.Link, Live: true, OlderErr: errors.New("page unavailable")}
		if r.prepare(layout.Context{Ops: new(op.Ops)}, h.tr.env, tv) || r.active() || h.tr.notice == errRecordedSourceChanged.Error() {
			t.Fatal("failed history blocked recovery or reported a source change")
		}
	})
}

func TestReviewReturnLoadsMissingTurn(t *testing.T) {
	withTranscript(t, reviewTurn, func(t *testing.T, h *harness) {
		r := returningReview(t, h)
		original, _ := h.d.owner.View().Thread(h.key)
		tv := &state.ThreadView{Key: h.key, Link: original.Link, Turns: []state.TurnView{{ID: "newer"}}}
		env := h.tr.env
		var requested state.Intent
		env.Submit = func(i state.Intent) { requested = i }
		if r.prepare(layout.Context{Ops: new(op.Ops)}, env, tv) || !r.active() || requested != (state.LoadOlder{Thread: h.key}) {
			t.Fatal("return did not request the missing turn")
		}
		tv.LoadingOlder = true
		requested = nil
		if r.prepare(layout.Context{Ops: new(op.Ops)}, env, tv) || requested != nil || !r.active() {
			t.Fatal("return submitted a duplicate request while loading")
		}
		h.settle()
		if !r.active() || r.returning {
			t.Fatal("review did not resume after its turn arrived")
		}
	})
}

func TestSuspendReviewReleasesHighlight(t *testing.T) {
	withTranscript(t, reviewTurn, func(t *testing.T, h *harness) {
		h.keyPress("O", key.ModShortcut)
		h.settle()
		p := h.tr.review.pane
		for _, row := range p.rows {
			row.highlights = map[document.Key]*codeHighlight{{}: {job: 1}}
			if !h.tr.SuspendReview() || (row.highlights[document.Key{}] != nil && row.highlights[document.Key{}].job != 0) {
				t.Fatal("suspended review retained a pending highlight")
			}
			return
		}
		t.Fatal("review had no rows")
	})
}

func TestReviewReturnHonorsFirstScroll(t *testing.T) {
	withTranscript(t, reviewTurn, func(t *testing.T, h *harness) {
		h.keyPress("O", key.ModShortcut)
		h.settle()
		h.keyPress(key.NamePageDown, 0)
		p := h.tr.review.pane
		before := p.vp.Offset()
		if before <= 0 || !h.tr.SuspendReview() {
			t.Fatal("could not suspend a scrolled review")
		}
		h.frame()
		h.tr.ResumeReview(h.key)
		p.scrollKey(key.NamePageUp)
		h.frame()
		h.frame()
		if p.vp.Offset() >= before {
			t.Fatal("return focus restored the old position over Page Up")
		}
	})
}

func TestLeavingThreadReleasesSelectionRead(t *testing.T) {
	withTranscript(t, spilled, func(t *testing.T, h *harness) {
		h.click("Details")
		h.settleUntil("Showing the last 10 of 9600 lines.")
		h.after = func(gtx layout.Context) {
			tr := h.tr
			tr.env.View = h.d.owner.View()
			p := tr.panes[h.key]
			p.selectAll()
			tr.copySelection(gtx, p)
			if tr.pendingCopy == nil || tr.review != nil && tr.review.spill != nil {
				t.Fatal("expected a pending non-spill selection read")
			}
			tr.leaveReaderThread()
			if tr.pendingCopy != nil || tr.notice != messages.ReaderCopyThreadChanged {
				t.Fatalf("thread change retained selection read: %q", tr.notice)
			}
		}
		h.frame()
		h.after = nil
	})
}

func TestDockedCopyAllWaitsForSelection(t *testing.T) {
	withTranscript(t, reviewTurn, func(t *testing.T, h *harness) {
		r := openFullTextReview(t, h)
		defer r.cancelJobs()
		h.after = func(gtx layout.Context) {
			tr := h.tr
			tr.env.View = h.d.owner.View()
			tr.env.Docked, tr.env.InspectionWidth = true, 400
			tr.pendingCopy = &pendingCopy{pane: tr.panes[h.key], all: true}
			r.commandWidget(&r.copyAll, "Copy all", "copy")(gtx)
			if !r.copyAll.Disabled {
				t.Error("Copy all enabled during selection read")
			}
			r.pane.selectAll()
			r.copyKeys(gtx)
			if r.busy() {
				t.Fatal("shortcut started Copy all during selection read")
			}
		}
		h.frame()
		h.after = nil
	})
}

func TestResumeRetainsReviewDuringSpillCopy(t *testing.T) {
	withTranscript(t, spillTurn, func(t *testing.T, h *harness) {
		h.click("Details")
		h.settleUntil("Showing the last 10 of 30000 lines.")
		h.tap(h.textPoint("row 30000"))
		original := openFullTextReview(t, h)
		if !h.tr.SuspendReview() {
			t.Fatal("review did not suspend")
		}
		h.after = func(gtx layout.Context) {
			tr := h.tr
			tr.env.View = h.d.owner.View()
			p := tr.panes[h.key]
			p.selectAll()
			tr.copySelection(gtx, p)
			r := tr.review
			defer r.cancelJobs()
			if r.spill != p || r.active() {
				t.Fatal("expected a nonmodal spill copy")
			}
			tr.ResumeReview(h.key)
			if r.suspended != original || tr.notice == errRecordedSourceChanged.Error() {
				t.Fatal("spill copy discarded the suspended review")
			}
			r.settleSpill(gtx, tr.env, nil)
			tr.ResumeReview(h.key)
			if tr.review != original || !original.active() {
				t.Fatal("original review could not resume after the copy stopped")
			}
		}
		h.frame()
		h.after = nil
	})
}

func TestDockedDisconnectReleasesSpillCopy(t *testing.T) {
	withTranscript(t, spillTurn, func(t *testing.T, h *harness) {
		h.click("Details")
		h.settleUntil("Showing the last 10 of 30000 lines.")
		h.tap(h.textPoint("row 30000"))
		r := openFullTextReview(t, h)
		h.after = func(gtx layout.Context) {
			tr := h.tr
			tr.env.View = h.d.owner.View()
			tr.env.Docked, tr.env.InspectionWidth = true, 400
			p := tr.panes[h.key]
			p.selectAll()
			tr.copySelection(gtx, p)
			if r.spill != p || tr.pendingCopy == nil || r.link == nil {
				t.Fatal("spill copy did not start on the connected thread")
			}
			r.prepareSource(gtx, tr.env, &state.ThreadView{})
			if r.spill != nil || tr.pendingCopy != nil || tr.notice != messages.ReaderCopyThreadChanged {
				t.Fatalf("disconnect did not release and report the stopped copy: %q", tr.notice)
			}
		}
		h.frame()
		h.after = nil
	})
}

func TestDockedReplacementPreservesExport(t *testing.T) {
	withTranscript(t, reviewTurn, func(t *testing.T, h *harness) {
		r := openFullTextReview(t, h)
		defer blockReviewJob(t, r, "export")()
		original := r.pane
		h.after = func(gtx layout.Context) {
			tr := h.tr
			tr.env.View = h.d.owner.View()
			tr.env.Docked, tr.env.InspectionWidth = true, 400
			tr.openReview(gtx, tr.panes[h.key].placed[0].row, nil)
			if !r.running("export") || tr.review.pane != original {
				t.Fatal("reopening Full text interrupted export")
			}
		}
		h.frame()
		h.after = nil
	})
}

func TestDockedReviewCloseReleasesTranscriptCopy(t *testing.T) {
	withTranscript(t, spillTurn, func(t *testing.T, h *harness) {
		h.click("Details")
		h.settleUntil("Showing the last 10 of 30000 lines.")
		h.tap(h.textPoint("row 30000"))
		h.keyPress("O", key.ModShortcut)
		h.settle()
		h.after = func(gtx layout.Context) {
			tr := h.tr
			tr.env.View = h.d.owner.View()
			tr.env.Docked, tr.env.InspectionWidth = true, 400
			p := tr.panes[h.key]
			p.selectAll()
			tr.review.startCopy()
			tr.copySelection(gtx, p)
			if !tr.review.running("copy") || tr.pendingCopy != nil {
				t.Fatal("transcript selection competed with Copy all")
			}
			tr.review.cancelJobs()
			tr.copySelection(gtx, p)
			if !tr.review.active() || tr.pendingCopy == nil {
				t.Fatal("main selection did not start copying alongside review")
			}
			tr.review.shut(gtx)
			if tr.pendingCopy != nil || tr.review.spill != nil {
				t.Fatal("closed review left the transcript copy pending")
			}
		}
		h.frame()
		h.after = nil
	})
}

func TestDockedReviewAllowsTranscriptLinkActivation(t *testing.T) {
	opened := make(chan string, 1)
	tr := &Transcript{deps: Deps{OpenLink: func(target string) error {
		opened <- target
		return nil
	}}}
	tr.review = &reviewer{opened: true, pane: &pane{}}
	tr.env.Docked, tr.env.InspectionWidth = true, 400
	const target = "https://example.com/guide"
	var actions access.Actions
	tr.bindLinkAccess(&pane{}, &textObject{link: linkOf(t, target)}, &actions)
	actions.Activate()
	select {
	case got := <-opened:
		if got != target {
			t.Fatalf("opened %q, want %q", got, target)
		}
	case <-time.After(time.Second):
		t.Fatal("docked review blocked the transcript link")
	}
}
