//go:build gui

package transcript

import (
	"context"
	"image"
	"strings"
	"sync"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func reviewTurn(d *daemon) []rpc.HistoryTurn {
	return []rpc.HistoryTurn{frozenTurn("u", rpc.StatusCompleted, d.header("cmd", rpc.KindCommand, map[string]any{"status": rpc.StatusCompleted}, fieldData{name: "command", data: "ls"}, fieldData{name: "aggregatedOutput", data: strings.Repeat("listed file\n", 128)}))}
}

func focusDetour(t *testing.T, h *harness) {
	t.Helper()
	var jump struct{ _ byte }
	request := true
	h.after = func(gtx layout.Context) { bindExternalFocusTag(gtx, &jump, &request) }
	h.frame()
	h.frame()
	if !h.router.Source().Focused(&jump) {
		t.Fatal("detour control failed to acquire focus")
	}
	h.after = nil
}

func returnFromDetour(t *testing.T, h *harness) {
	t.Helper()
	h.frame()
	if h.tr.ModalActive() || h.has("Full text") || h.tr.SuspendReview() {
		t.Fatal("suspended review still owns the window")
	}
	h.tr.ResumeReview(h.key)
	h.frame()
	h.frame()
}

func discardDetour(t *testing.T, h *harness) {
	t.Helper()
	if !h.tr.SuspendReview() {
		t.Fatal("could not suspend restored review")
	}
	h.tr.ForgetReview()
	h.tr.ResumeReview(h.key)
	if h.tr.ModalActive() {
		t.Fatal("discarded review reopened")
	}
}

func suspendSelection(t *testing.T, h *harness) {
	t.Helper()
	r := h.tr.review
	offset, selection, cursor := r.pane.vp.Offset(), r.pane.sel.Selection, r.fields[1].next
	if offset <= 0 || cursor == 0 || !r.pane.sel.Selected || !h.tr.SuspendReview() {
		t.Fatal("could not suspend a selected, scrolled review")
	}
	returnFromDetour(t, h)
	restored := h.tr.review
	if restored.pane.vp.Offset() != offset || !restored.pane.sel.Selected || restored.pane.sel.Selection != selection || restored.fields[1].next != cursor {
		t.Fatal("lost page, selection or offset")
	}
}

func TestFullTextDetour(t *testing.T) {
	withTranscript(t, reviewTurn, func(t *testing.T, h *harness) {
		h.keyPress("O", key.ModShortcut)
		h.settle()
		h.keyPress("A", key.ModShortcut)
		h.keyPress(key.NamePageDown, 0)
		h.keyPress("F", key.ModShortcut)
		h.router.Queue(key.EditEvent{Text: "listed"})
		h.frame()
		focusDetour(t, h)
		suspendSelection(t, h)
		restored := h.tr.review
		if !restored.active() || restored.find.Draft().Text != "listed" || !h.router.Source().Focused(restored.find.Tag()) {
			t.Fatal("lost query or focus")
		}
		discardDetour(t, h)
	})
}

func TestFullTextDetourInvalidReturn(t *testing.T) {
	withTranscript(t, reviewTurn, func(t *testing.T, h *harness) {
		h.keyPress("O", key.ModShortcut)
		h.settle()
		if !h.tr.SuspendReview() {
			t.Fatal("review did not suspend")
		}
		item := h.d.turns[0].Items[0]
		item.ItemRevision += "-updated"
		h.d.event(h.key.Thread, "item/completed", map[string]any{"turnId": h.d.turns[0].TurnID, "item": item})
		h.frame()
		h.tr.ResumeReview(h.key)
		h.frame()
		if h.tr.ModalActive() || h.has("Full text") || h.tr.notice != errRecordedSourceChanged.Error() {
			t.Fatal("changed source was not rejected and reported")
		}
	})
}

func TestFullTextDetourRefusal(t *testing.T) {
	withTranscript(t, reviewTurn, func(t *testing.T, h *harness) {
		h.keyPress("O", key.ModShortcut)
		h.settle()
		r := h.tr.review
		release := make(chan struct{})
		defer close(release)
		r.start("export", func(ctx context.Context, _ uint64) {
			select {
			case <-release:
			case <-ctx.Done():
			}
		})
		if h.tr.SuspendReview() || !r.running("export") || !r.active() {
			t.Fatal("detour interrupted export")
		}
	})
}

func TestFullTextDetourPreedit(t *testing.T) {
	withTranscript(t, reviewTurn, func(t *testing.T, h *harness) {
		h.keyPress("O", key.ModShortcut)
		h.settle()
		h.keyPress("F", key.ModShortcut)
		h.router.Queue(key.EditEvent{Text: "한"}, key.CompositionEvent{Start: 0, End: 1}, key.SelectionEvent{Start: 1, End: 1})
		h.frame()
		if h.tr.SuspendReview() || !h.tr.review.find.Composing() {
			t.Fatal("detour lost search composition")
		}
	})
}

func TestFullTextTrapsKeyboardAndRestoresOpener(t *testing.T) {
	turn := func(d *daemon) []rpc.HistoryTurn {
		return []rpc.HistoryTurn{frozenTurn("u", rpc.StatusCompleted, d.header("cmd", rpc.KindCommand, map[string]any{"status": rpc.StatusCompleted}))}
	}
	withTranscript(t, turn, checkReviewModal)
}

func checkReviewModal(t *testing.T, h *harness) {
	h.click("Details")
	h.settle()
	h.ax = accesstest.New()
	h.frame()
	opener := h.ax.Find(t, "Open full text", platform.RoleButton)
	clickReviewOnce(t, h, opener)
	r := h.tr.review
	openerTag := r.opener
	h.frame()
	h.ax.Find(t, "Full text", platform.RoleDialog)
	if _, ok := h.ax.Tree.Snapshot().Node(opener.ID); ok {
		t.Fatal("covered transcript opener remained accessible with the dialog mounted")
	}
	checkReviewTraversal(t, h)
	h.keyPress(key.NameEscape, 0)
	h.frame()
	checkReviewRestored(t, h, opener.ID, openerTag)
	h.click("Open full text")
	h.frame()
	h.click("Close")
	h.frame()
	checkReviewRestored(t, h, opener.ID, openerTag)
	checkPendingReviewRejectsChangedOpener(t, h, opener)
}

func checkPendingReviewRejectsChangedOpener(t *testing.T, h *harness, opener platform.SemanticNode) {
	t.Helper()
	clickReviewOnce(t, h, opener)
	item := h.d.turns[0].Items[0]
	item.ItemRevision += "-updated"
	h.d.event(h.key.Thread, "item/completed", map[string]any{"turnId": h.d.turns[0].TurnID, "item": item})
	h.frame()
	if h.tr.review.active() || h.has("Full text") {
		t.Fatal("the pending review activated for an obsolete item revision")
	}
}

func clickReviewOnce(t *testing.T, h *harness, opener platform.SemanticNode) {
	t.Helper()
	b, ok := h.button("Open full text")
	if !ok {
		t.Fatal("no pointer opener")
	}
	at := b.Desc.Bounds.Min.Add(b.Desc.Bounds.Size().Div(2))
	h.tap(f32.Pt(float32(at.X), float32(at.Y)))
	if !h.tr.review.active() {
		h.frame()
	}
	if !h.tr.review.active() {
		t.Fatal("pointer click did not request the review")
	}
	for _, n := range h.ax.Nodes {
		if n.Role == platform.RoleDialog {
			t.Fatal("pointer opening published the dialog before removing the backdrop")
		}
	}
	if _, ok := h.ax.Tree.Snapshot().Node(opener.ID); !ok {
		t.Fatal("the opening transition lost both the opener and the dialog")
	}
}

func checkReviewTraversal(t *testing.T, h *harness) {
	t.Helper()
	r := h.tr.review
	stop := []struct {
		name string
		tag  event.Tag
	}{
		{"Copy all", r.copyAll.Tag()},
		{"Export", r.export.Tag()},
		{"Close", r.close.Tag()},
		{"Find input", r.find.Tag()},
		{"Find", r.search.Tag()},
		{"Review text", &r.focus},
	}
	for _, target := range stop {
		h.keyPress(key.NameTab, 0)
		if !h.router.Source().Focused(target.tag) {
			t.Fatalf("Tab did not focus %s", target.name)
		}
	}
	for i := len(stop) - 2; i >= 0; i-- {
		h.keyPress(key.NameTab, key.ModShift)
		if !h.router.Source().Focused(stop[i].tag) {
			t.Fatalf("Shift+Tab did not focus %s", stop[i].name)
		}
	}
}

func checkReviewRestored(t *testing.T, h *harness, id platform.NodeID, tag event.Tag) {
	t.Helper()
	if h.tr.review.active() || !h.router.Source().Focused(tag) {
		t.Fatal("dismissing the review did not restore keyboard focus to its opener")
	}
	if got := h.ax.Tree.Snapshot().Focus(); got != id {
		t.Fatalf("accessibility focus after dismissal = %q, want %q", got, id)
	}
}

func bindExternalFocusTag(gtx layout.Context, tag event.Tag, request *bool) {
	event.Op(gtx.Ops, tag)
	for {
		if _, ok := gtx.Event(key.FocusFilter{Target: tag}); !ok {
			break
		}
	}
	if *request {
		gtx.Execute(key.FocusCmd{Tag: tag})
		*request = false
	}
}

func TestFullTextReviewDoesNotStealExternalFocus(t *testing.T) {
	turn := func(d *daemon) []rpc.HistoryTurn {
		return []rpc.HistoryTurn{frozenTurn("u", rpc.StatusCompleted, d.header("cmd", rpc.KindCommand, map[string]any{"status": rpc.StatusCompleted}))}
	}
	withTranscript(t, turn, func(t *testing.T, h *harness) {
		h.click("Details")
		h.settle()
		h.frame()
		h.click("Open full text")
		h.frame()
		if !h.tr.review.active() || !h.router.Source().Focused(&h.tr.review.focus) {
			t.Fatal("review did not open and acquire initial focus")
		}
		var externalTag struct{ _ byte }
		focusNow := true
		h.after = func(gtx layout.Context) {
			bindExternalFocusTag(gtx, &externalTag, &focusNow)
		}
		h.frame()
		if !h.router.Source().Focused(&externalTag) {
			t.Fatal("external tag did not acquire focus")
		}
		for i := range 3 {
			h.frame()
			if !h.router.Source().Focused(&externalTag) {
				t.Fatalf("frame %d: review stole external focus back to dialog", i)
			}
		}
	})
}

func checkFullTextTabSkipsExport(t *testing.T, h *harness) {
	t.Helper()
	r := h.tr.review
	seenCopyAll := false
	seenClose := false
	for range len(r.tags) + 2 {
		h.keyPress(key.NameTab, 0)
		if h.router.Source().Focused(r.export.Tag()) {
			t.Fatal("Tab focused the running Export button")
		}
		if h.router.Source().Focused(r.copyAll.Tag()) {
			seenCopyAll = true
		}
		if h.router.Source().Focused(r.close.Tag()) {
			seenClose = true
			break
		}
	}
	if !seenClose {
		t.Fatal("Tab did not focus Close")
	}
	if !seenCopyAll {
		t.Fatal("Tab did not focus Copy all")
	}
}

func checkFullTextRunningCopy(t *testing.T, h *harness) {
	t.Helper()
	r := h.tr.review
	release := blockReviewJob(t, r, "copy")
	defer release()
	h.keyPress(key.NameTab, 0)
	if h.router.Source().Focused(r.copyAll.Tag()) || !h.router.Source().Focused(r.close.Tag()) {
		t.Fatal("Tab focused Copy all or skipped Close for a running copy")
	}
}

func openFullTextWithRunningExport(t *testing.T, h *harness) *reviewer {
	t.Helper()
	r := openFullTextReview(t, h)
	blockReviewJob(t, r, "export")
	h.frame()
	h.frame()
	if !r.export.Disabled {
		t.Fatal("running export was not disabled")
	}
	return r
}

func previousReviewFocus(t *testing.T, r *reviewer) event.Tag {
	t.Helper()
	copyAllIndex := -1
	for i, tag := range r.tags {
		if tag == r.copyAll.Tag() {
			copyAllIndex = i
			break
		}
	}
	if copyAllIndex < 1 {
		t.Fatal("Copy all has no predecessor in review tags")
	}
	return r.tags[copyAllIndex-1]
}

func focusReviewTag(t *testing.T, h *harness, tag event.Tag) {
	t.Helper()
	h.after = func(gtx layout.Context) {
		gtx.Execute(key.FocusCmd{Tag: tag})
	}
	h.frame()
	h.after = nil
	if !h.router.Source().Focused(tag) {
		t.Fatal("the requested review control did not receive focus")
	}
}

func TestFullTextTabSkipsRunningExport(t *testing.T) {
	withTranscript(t, reviewTurn, func(t *testing.T, h *harness) {
		r := openFullTextWithRunningExport(t, h)
		checkFullTextTabSkipsExport(t, h)
		h.keyPress(key.NameTab, key.ModShift)
		if !h.router.Source().Focused(r.copyAll.Tag()) {
			t.Fatal("Shift+Tab did not focus Copy all, skipping the running Export button")
		}
		predecessor := previousReviewFocus(t, r)
		focusReviewTag(t, h, predecessor)
		checkFullTextRunningCopy(t, h)
	})
}

func openFullTextReview(t *testing.T, h *harness) *reviewer {
	t.Helper()
	h.keyPress("O", key.ModShortcut)
	h.settle()
	r := h.tr.review
	if !r.active() {
		t.Fatal("review did not open")
	}
	return r
}

func blockReviewJob(t *testing.T, r *reviewer, name string) func() {
	t.Helper()
	release := make(chan struct{})
	r.start(name, func(ctx context.Context, _ uint64) {
		select {
		case <-release:
		case <-ctx.Done():
		}
	})
	unblock := sync.OnceFunc(func() { close(release) })
	t.Cleanup(unblock)
	return unblock
}

func reviewJobCount(r *reviewer) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.jobs)
}

func waitReviewJobDone(t *testing.T, h *harness, r *reviewer, name string) {
	t.Helper()
	h.frame()
	if r.running(name) {
		t.Fatalf("job %s did not finish", name)
	}
}

func tabUntilFocused(t *testing.T, h *harness, r *reviewer, tag event.Tag, label string) {
	t.Helper()
	for range len(r.tags) + 2 {
		if h.router.Source().Focused(tag) {
			return
		}
		h.keyPress(key.NameTab, 0)
	}
	if !h.router.Source().Focused(tag) {
		t.Fatalf("Tab cycle did not focus %s", label)
	}
}

func TestFullTextBusyControlFocusRescue(t *testing.T) {
	cases := []struct {
		job     string
		control func(*reviewer) *form.Control
	}{
		{"find", func(r *reviewer) *form.Control { return &r.search }},
		{"copy", func(r *reviewer) *form.Control { return &r.copyAll }},
		{"export", func(r *reviewer) *form.Control { return &r.export }},
	}
	for _, tc := range cases {
		t.Run(tc.job, func(t *testing.T) {
			withTranscript(t, reviewTurn, func(t *testing.T, h *harness) {
				r := openFullTextReview(t, h)
				control := tc.control(r)
				focusReviewTag(t, h, control.Tag())
				release := blockReviewJob(t, r, tc.job)
				h.frame()
				h.frame()
				if h.tr.review != r || !r.running(tc.job) || !control.Disabled {
					t.Fatalf("busy %s was not disabled on the live reviewer", tc.job)
				}
				checkRescuedFocus(t, h, r, control.Tag())
				release()
				waitReviewJobDone(t, h, r, tc.job)
				if control.Disabled {
					t.Fatal("completed job left its control disabled")
				}
				tabUntilFocused(t, h, r, control.Tag(), tc.job)
			})
		})
	}
}

func checkRescuedFocus(t *testing.T, h *harness, r *reviewer, tag event.Tag) {
	t.Helper()
	if !h.router.Source().Focused(&r.focus) {
		t.Fatal("busy control dropped or kept focus instead of yielding it to the review text")
	}
	h.keyPress(key.NameTab, 0)
	if h.router.Source().Focused(tag) || h.router.Source().Focused(&r.focus) {
		t.Fatal("Tab from rescued focus did not move to an enabled target")
	}
	h.keyPress(key.NameTab, key.ModShift)
	if !h.router.Source().Focused(&r.focus) {
		t.Fatal("Shift+Tab did not return to the review text")
	}
}

func TestFullTextFindEditorBusyBoundary(t *testing.T) {
	withTranscript(t, reviewTurn, func(t *testing.T, h *harness) {
		r := openFullTextReview(t, h)
		focusReviewTag(t, h, r.find.Tag())
		release := blockReviewJob(t, r, "find")
		h.frame()
		h.frame()
		if !h.router.Source().Focused(r.find.Tag()) || !r.search.Disabled || !r.running("find") {
			t.Fatal("running find disabled the editor or left Search enabled")
		}
		h.router.Queue(key.EditEvent{Text: "listed"})
		h.frame()
		if got := r.find.Draft().Text; got != "listed" {
			t.Fatalf("query typed during find = %q, want %q", got, "listed")
		}
		h.keyPress(key.NameReturn, 0)
		if n := reviewJobCount(r); n != 1 {
			t.Fatalf("Enter during running find started another job: %d jobs", n)
		}
		h.keyPress(key.NameTab, 0)
		if !h.router.Source().Focused(&r.focus) {
			t.Fatal("Tab from the find editor did not skip the running Search button")
		}
		release()
		waitReviewJobDone(t, h, r, "find")
		if r.search.Disabled {
			t.Fatal("completed find left Search disabled")
		}
		tabUntilFocused(t, h, r, r.search.Tag(), "Find")
	})
}

func TestFullTextBusyStartDoesNotStealExternalFocus(t *testing.T) {
	withTranscript(t, reviewTurn, func(t *testing.T, h *harness) {
		r := openFullTextReview(t, h)
		var externalTag struct{ _ byte }
		focusNow := true
		h.after = func(gtx layout.Context) { bindExternalFocusTag(gtx, &externalTag, &focusNow) }
		h.frame()
		if !h.router.Source().Focused(&externalTag) {
			t.Fatal("external tag did not acquire focus")
		}
		release := blockReviewJob(t, r, "export")
		for range 3 {
			h.frame()
			if !h.router.Source().Focused(&externalTag) {
				t.Fatal("busy export stole external focus")
			}
		}
		if h.tr.review != r || !r.running("export") || !r.export.Disabled {
			t.Fatal("busy export was not disabled on the live reviewer")
		}
		release()
		waitReviewJobDone(t, h, r, "export")
		if !h.router.Source().Focused(&externalTag) {
			t.Fatal("completed export stole external focus")
		}
	})
}

type retainedReview struct {
	offset    float64
	selection document.Selection
	cursor    uint64
}

func TestFullTextResizeRetainsSelectionSearchPageAndFocus(t *testing.T) {
	withTranscript(t, reviewTurn, func(t *testing.T, h *harness) {
		checkFullTextResizeRetainsSelection(t, h)
	})
}

func checkFullTextResizeRetainsSelection(t *testing.T, h *harness) {
	t.Helper()
	h.ax = accesstest.New()
	h.keyPress("O", key.ModShortcut)
	h.settle()
	r := h.tr.review
	if !r.active() {
		t.Fatal("review did not open")
	}
	h.keyPress("A", key.ModShortcut)
	h.keyPress(key.NamePageDown, 0)
	h.keyPress("F", key.ModShortcut)
	h.router.Queue(key.EditEvent{Text: "listed"})
	h.frame()
	want := captureRetainedReview(t, h, r)
	for _, width := range []int{1119, 1120, 800} {
		h.size = image.Pt(width, 600)
		h.frame()
		h.frame()
		assertRetainedReview(t, h, r, want, width)
	}
}

func captureRetainedReview(t *testing.T, h *harness, r *reviewer) retainedReview {
	t.Helper()
	want := retainedReview{offset: r.pane.vp.Offset(), selection: r.pane.sel.Selection, cursor: r.fields[1].next}
	if want.offset <= 0 {
		t.Fatal("could not prepare a scrolled review for resize")
	}
	if want.cursor == 0 {
		t.Fatal("could not prepare a loaded review for resize")
	}
	if !r.pane.sel.Selected {
		t.Fatal("could not prepare a selected review for resize")
	}
	if !h.router.Source().Focused(r.find.Tag()) {
		t.Fatal("could not prepare a focused review for resize")
	}
	return want
}

func assertRetainedReview(t *testing.T, h *harness, r *reviewer, want retainedReview, width int) {
	t.Helper()
	if h.tr.review != r {
		t.Fatalf("resize to %d replaced the review", width)
	}
	if !r.active() {
		t.Fatalf("resize to %d closed the review", width)
	}
	if r.pane.vp.Offset() != want.offset {
		t.Fatalf("resize to %d lost the review page offset", width)
	}
	if !r.pane.sel.Selected {
		t.Fatalf("resize to %d lost the review selection", width)
	}
	if r.pane.sel.Selection != want.selection {
		t.Fatalf("resize to %d changed the review selection", width)
	}
	if r.fields[1].next != want.cursor {
		t.Fatalf("resize to %d changed the loaded review source", width)
	}
	assertRetainedFindEditor(t, h, width)
}

func assertRetainedFindEditor(t *testing.T, h *harness, width int) {
	t.Helper()
	editor := h.ax.Find(t, "Find in full text", platform.RoleTextField)
	if editor.Bounds.Empty() {
		t.Fatalf("resize to %d lost the visible Find editor", width)
	}
	if editor.Value != "listed" {
		t.Fatalf("resize to %d lost the Find query %q", width, editor.Value)
	}
	if editor.Bounds.Min.X != int(theme.Space8)+int(theme.Space4) {
		t.Fatalf("resize to %d moved the Find editor to %v, want modal clearance plus card padding at %d", width, editor.Bounds.Min.X, int(theme.Space8)+int(theme.Space4))
	}
	if !h.router.Source().Focused(h.tr.review.find.Tag()) {
		t.Fatalf("resize to %d lost Find editor focus", width)
	}
}
