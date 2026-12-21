//go:build gui

package shell

import (
	"image"
	"slices"
	"testing"

	"gioui.org/io/key"
	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dalgona/gui/editor"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func admitSwitch(t *testing.T, h *harness, s state.Snapshot, from, to state.ThreadKey) {
	t.Helper()
	s.Windows = []state.WindowView{{ID: testWindow, Threads: []state.ThreadKey{from, to}}}
	h.settle(s.View())
	if got := h.take(); len(got) != 1 || got[0] != (state.CloseView{Window: testWindow, Thread: from}) || h.shell.Open() != to {
		t.Fatalf("admission to %v must release only %v: open %v, intents %v", to, from, h.shell.Open(), got)
	}
}

type composingFiles struct {
	*panelPart
	editor.Composer
}

type composingFind struct {
	*focusPart
	editor.Composer
}

func TestRequestShortcutLeavesPreeditWithItsOwner(t *testing.T) {
	for _, owner := range []string{"Files", "Find"} {
		t.Run(owner, func(t *testing.T) {
			h := newHarness(t)
			s := mirroredRequests()
			from := addRequestThread(&s, s.Endpoints[0].Link, "draft", "Local draft")
			h.shell.Adopt(from.Key)
			v := s.View()
			h.settle(v)
			find := &composingFind{focusPart: h.transcript}
			h.shell.parts.Transcript = find
			input := &find.Composer
			if owner == "Files" {
				files := &composingFiles{panelPart: h.panels[filesRoute]}
				h.shell.parts.Panels[filesRoute] = files
				h.shell.OpenDrawer(filesRoute)
				input = &files.Composer
			}
			h.settle(v)
			input.Compose("한")
			h.press(v, "A", key.ModShortcut|key.ModShift)
			if got := h.take(); len(got) != 0 || h.shell.Open() != from.Key {
				t.Fatalf("shortcut left composing %s: %v", owner, got)
			}
			input.Cancel()
			h.settle(v)
			h.press(v, "A", key.ModShortcut|key.ModShift)
			requireOnlyOpen(t, h, state.ThreadKey{Endpoint: remote, Thread: "build"})
		})
	}
}

type composingRequest struct{ *requestPart }

func (composingRequest) Composing() bool { return true }

func requireVisibleRequestJump(t *testing.T, h *harness, size image.Point) {
	t.Helper()
	jump, ok := h.button("Next request")
	if !ok || jump.Desc.Bounds.Empty() || !jump.Desc.Bounds.In(image.Rectangle{Max: size}) {
		t.Fatalf("no visible jump at %v: %+v", size, jump.Desc)
	}
}

type returningReader struct {
	*focusPart
	restored state.ThreadKey
	atBind   state.ThreadKey
}

func (r *returningReader) RestoreReader(thread state.ThreadKey) {
	r.restored = thread
}

func (r *returningReader) Layout(gtx layout.Context, env Env) layout.Dimensions {
	if len(r.envs) > 0 && r.envs[len(r.envs)-1].Thread != env.Thread {
		r.atBind, r.restored = r.restored, state.ThreadKey{}
	}
	return r.focusPart.Layout(gtx, env)
}

func TestRequestDetourBackBeforeAdmission(t *testing.T) {
	h := newHarness(t)
	reader := &returningReader{focusPart: h.transcript}
	h.shell.parts.Transcript = reader
	s := mirroredRequests()
	from := addRequestThread(&s, s.Endpoints[0].Link, "draft", "Local draft")
	target := state.ThreadKey{Endpoint: remote, Thread: "build"}
	h.shell.Adopt(from.Key)
	v := s.View()
	h.settle(v)
	filter := h.shell.sidebar.ensureFilter().Tag()
	h.focus(v, filter)
	h.press(v, "A", key.ModShortcut|key.ModShift)
	requireOnlyOpen(t, h, target)
	admitSwitch(t, h, s, from.Key, target)
	s.Windows = []state.WindowView{{ID: testWindow, Threads: []state.ThreadKey{target}}, {ID: "other", Threads: []state.ThreadKey{from.Key}}}
	v = s.View()
	h.settle(v)
	h.click(v, "Back to Local draft")
	h.settle(v)
	requireOnlyOpen(t, h, from.Key)
	if reader.envs[len(reader.envs)-1].Thread != from.Key || reader.atBind != from.Key {
		t.Errorf("loaded origin painted before reader restoration: %v", reader.atBind)
	}
	admitSwitch(t, h, s, target, from.Key)
	if !h.focused(filter) {
		t.Error("Back did not return keyboard input to the thread filter")
	}
}

func TestRequestDetourReturnsToTheOriginAcrossEndpoints(t *testing.T) {
	for _, size := range []image.Point{image.Pt(320, 320), image.Pt(1280, 800)} {
		t.Run(size.String(), func(t *testing.T) {
			h := newHarness(t)
			h.size, h.metric.PxPerSp = size, 2
			s := mirroredRequests()
			from := addRequestThread(&s, s.Endpoints[0].Link, "draft", "Local draft")
			v := s.View()
			h.shell.Adopt(from.Key)
			h.settle(v)
			h.focus(v, h.transcript.FocusTag())
			requireVisibleRequestJump(t, h, size)
			h.click(v, "Next request")
			h.settle(v)
			target := state.ThreadKey{Endpoint: remote, Thread: "build"}
			requireOnlyOpen(t, h, target)
			admitSwitch(t, h, s, from.Key, target)
			s.Windows = []state.WindowView{{ID: testWindow, Threads: []state.ThreadKey{target}}}
			v = s.View()
			h.settle(v)
			h.shell.parts.Request = composingRequest{h.request}
			h.click(v, "Back to Local draft")
			h.settle(v)
			if got := h.take(); len(got) != 0 || h.shell.Open() != target || !h.has("Back to Local draft") {
				t.Fatalf("composing Back changed location: %v %v", h.shell.Open(), got)
			}
			h.shell.parts.Request = h.request
			h.click(v, "Back to Local draft")
			h.settle(v)
			requireOnlyOpen(t, h, from.Key)
			admitSwitch(t, h, s, target, from.Key)
			if h.shell.Open() != from.Key || !h.focused(h.transcript.FocusTag()) {
				t.Fatalf("Back did not restore the local reader: %v, focus %v", h.shell.Open(), h.focused(h.transcript.FocusTag()))
			}
		})
	}
}

func TestRequestDetourRetiresThePressedReceipt(t *testing.T) {
	before, _ := waitingRouteSnapshot(1, "original")
	after, tv := waitingRouteSnapshot(1, "original")
	tv.Requests[0].Arrival, tv.Requests[1].Arrival = 4, 5
	h := newHarness(t)
	h.settle(before.View())
	press, release := waitingButtonEvents(t, h, "Next request")
	h.router.Queue(press)
	h.frame(before.View())
	h.frame(after.View())
	h.router.Queue(release)
	h.settle(after.View())
	requireWaitingMoved(t, h)
	h.click(after.View(), "Next request")
	h.settle(after.View())
	requireOnlyOpen(t, h, tv.Key)
}

func TestRequestDetourRechecksTheHeadAfterDiscardConsent(t *testing.T) {
	s, _ := waitingRouteSnapshot(1, "initial")
	from := addRequestThread(&s, s.Endpoints[0].Link, "draft", "Here")
	k := state.DraftKey{Window: testWindow, Endpoint: local, Thread: from.Key.Thread}
	s.FollowUps = map[state.DraftKey][]state.FollowUp{k: {{ID: 1, Text: "Keep this"}}}
	h := newHarness(t)
	h.shell.Adopt(from.Key)
	h.settle(s.View())
	h.press(s.View(), "A", key.ModShortcut|key.ModShift)
	h.settle(s.View())
	s.Threads[0].Requests = s.Threads[0].Requests[1:]
	h.click(s.View(), discardLabel)
	h.settle(s.View())
	if got := h.take(); len(got) != 0 || h.shell.Open() != from.Key || !h.has(waitingMovedText) {
		t.Fatalf("replacement took the original consent: open %v, intents %v, labels %v", h.shell.Open(), got, h.labels())
	}
}

func TestFirstRequestRefusalAllowsRetryFromEmptyWindow(t *testing.T) {
	s := requestLanes()
	row := summary("pending", "Pending", "")
	row.Status = state.ThreadStatus{Type: "active", Wait: state.AnswerWait}
	s.Lanes[remote] = loaded(row)
	target := state.ThreadKey{Endpoint: remote, Thread: row.ID}
	h := newHarness(t)
	h.settle(s.View())
	h.click(s.View(), "Next request")
	requireOnlyOpen(t, h, target)
	s.Windows = []state.WindowView{{ID: testWindow, Refusal: state.OpenRefusal{ID: 1, Thread: target}}}
	v := s.View()
	h.settle(v)
	if got := h.take(); len(got) != 0 || h.shell.Open().Thread != "" || !h.has("did not open") {
		t.Fatalf("refusal did not restore empty window: open %v, intents %v", h.shell.Open(), got)
	}
	h.click(v, "Next request")
	requireOnlyOpen(t, h, target)
}

func TestRequestDetourRefusalKeepsTheOriginalSubscription(t *testing.T) {
	s := requestLanes()
	from := addRequestThread(&s, s.Endpoints[0].Link, "draft", "Local draft")
	row := summary("pending", "Pending", "")
	row.Status = state.ThreadStatus{Type: "active", Wait: state.AnswerWait}
	s.Lanes[remote] = loaded(row)
	h := newHarness(t)
	h.shell.Adopt(from.Key)
	h.settle(s.View())
	h.press(s.View(), "A", key.ModShortcut|key.ModShift)
	requireOnlyOpen(t, h, state.ThreadKey{Endpoint: remote, Thread: row.ID})
	s.Windows = []state.WindowView{{ID: testWindow, Threads: []state.ThreadKey{from.Key}, Refusal: state.OpenRefusal{ID: 1, Thread: state.ThreadKey{Endpoint: remote, Thread: row.ID}}}}
	h.settle(s.View())
	if got := h.take(); len(got) != 0 || h.shell.Open() != from.Key || !h.has("did not open") {
		t.Fatalf("refusal displaced the active view: open %v, intents %v, labels %v", h.shell.Open(), got, h.labels())
	}
}

type terminalInput struct{ *panelPart }

func (p terminalInput) TextInputFocused(gtx layout.Context) bool { return gtx.Focused(&p.done) }

func TestRequestDetourLoadedRefusalPreservesQueue(t *testing.T) {
	s, tv := waitingRouteSnapshot(1, "initial")
	from := addRequestThread(&s, s.Endpoints[0].Link, "draft", "Here").Key
	k := state.DraftKey{Window: testWindow, Endpoint: local, Thread: from.Thread}
	s.FollowUps = map[state.DraftKey][]state.FollowUp{k: {{ID: 1, Text: "Keep this"}}}
	s.Windows = []state.WindowView{{ID: testWindow, Threads: []state.ThreadKey{from}}, {ID: "other", Threads: []state.ThreadKey{tv.Key}}}
	h := newHarness(t)
	h.shell.Adopt(from)
	v := s.View()
	h.settle(v)
	h.press(v, "A", key.ModShortcut|key.ModShift)
	h.settle(v)
	h.click(v, discardLabel)
	h.settle(v)
	requireOnlyOpen(t, h, tv.Key)
	s.Windows = []state.WindowView{{ID: testWindow, Threads: []state.ThreadKey{from}, Refusal: state.OpenRefusal{ID: 1, Thread: tv.Key}}}
	h.settle(s.View())
	if got := h.take(); len(got) != 0 || h.shell.Open() != from || !h.has("did not open") {
		t.Fatalf("refusal lost source or queue: %v %v %v", h.shell.Open(), got, h.labels())
	}
	h.press(s.View(), "A", key.ModShortcut|key.ModShift)
	h.settle(s.View())
	assertButtons(t, h, true, cancelLabel, discardLabel)
}

func failRequestBackAdmission(t *testing.T, h *harness, s *state.Snapshot, from *state.ThreadView, failure string) {
	t.Helper()
	ep := &s.Endpoints[0]
	requireOnlyOpen(t, h, from.Key)
	if failure != "before admission" {
		s.Windows[0].Threads = append(s.Windows[0].Threads, from.Key)
	}
	switch failure {
	case "before admission", "disconnected":
		ep.Live = false
		ep.Offline = true
		from.Live = false
		from.Offline = true
	case "generation":
		ep.Link.Generation++
		from.Link = ep.Link
	case "missing":
		from.Missing = true
	}
	h.settle(s.View())
	if got := h.take(); len(got) != 1 || got[0] != (state.CloseView{Window: testWindow, Thread: from.Key}) {
		t.Fatalf("failed Back must release only its target: %v", got)
	}
}

func requireRequestChildSwitch(t *testing.T, h *harness, from, tv *state.ThreadView) {
	t.Helper()
	if got := h.take(); len(got) != 2 || got[0] != (state.OpenView{Window: testWindow, Thread: tv.Key}) || got[1] != (state.CloseView{Window: testWindow, Thread: from.Key}) {
		t.Fatalf("child navigation: %v", got)
	}
}

func TestRequestDetourBackSurvivesLostAdmission(t *testing.T) {
	for _, failure := range []string{"offline", "before admission", "disconnected", "generation", "missing"} {
		t.Run(failure, func(t *testing.T) {
			s, tv := waitingRouteSnapshot(1, "initial")
			from := addRequestThread(&s, s.Endpoints[0].Link, "draft", "Here")
			h := newHarness(t)
			h.shell.Adopt(from.Key)
			v := s.View()
			h.settle(v)
			h.transcript.envs[len(h.transcript.envs)-1].Navigate(tv.Key)
			h.settle(v)
			requireRequestChildSwitch(t, h, from, tv)
			s.Windows = []state.WindowView{{ID: testWindow, Threads: []state.ThreadKey{tv.Key}}}
			ep := &s.Endpoints[0]
			original := *ep
			if failure == "offline" {
				ep.Live = false
				ep.Offline = true
				s.Threads = s.Threads[:1]
			}
			v = s.View()
			h.settle(v)
			h.click(v, "Back to Here")
			h.settle(v)
			if failure != "offline" {
				failRequestBackAdmission(t, h, &s, from, failure)
			}
			if got := h.take(); len(got) != 0 || h.shell.Open() != tv.Key || !h.has("did not open") {
				t.Fatalf("Back lost the request: %v %v %v", h.shell.Open(), got, h.labels())
			}
			*ep = original
			from.Live, from.Offline, from.Missing, from.Link = true, false, false, ep.Link
			s.Threads = []*state.ThreadView{tv, from}
			s.Windows[0].Threads = []state.ThreadKey{tv.Key}
			v = s.View()
			h.settle(v)
			h.click(v, "Back to Here")
			h.settle(v)
			requireOnlyOpen(t, h, from.Key)
			admitSwitch(t, h, s, tv.Key, from.Key)
		})
	}
}

func TestRequestDetourLeavesTerminalKeysWithTheViewport(t *testing.T) {
	h := newHarness(t)
	s := mirroredRequests()
	from := addRequestThread(&s, s.Endpoints[0].Link, "draft", "Local draft")
	v := s.View()
	h.shell.Adopt(from.Key)
	terminal := terminalInput{h.panels[terminalRoute]}
	h.shell.parts.Panels[terminalRoute] = terminal
	h.shell.OpenDrawer(terminalRoute)
	h.settle(v)
	h.focus(v, &terminal.done)
	h.press(v, "A", key.ModShortcut|key.ModShift)
	h.settle(v)
	if got := h.take(); len(got) != 0 || h.shell.Open() != from.Key || !h.focused(&terminal.done) {
		t.Fatalf("terminal key escaped its owner: open %v, intents %v", h.shell.Open(), got)
	}
	h.focus(v, h.composer.FocusTag())
	h.press(v, "A", key.ModShortcut|key.ModShift)
	if h.shell.Open().Endpoint != remote {
		t.Fatalf("shortcut stayed disabled after the terminal lost focus: %v", h.shell.Open())
	}
}

type reviewInput struct {
	modalTranscriptPart
	protected bool
	resumed   state.ThreadKey
}

func (p *reviewInput) Layout(gtx layout.Context, env Env) layout.Dimensions {
	if env.Docked || env.NextRequest == nil {
		return p.focusPart.Layout(gtx, env)
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			dims, _ := env.NextRequest(gtx)
			return dims
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return p.focusPart.Layout(gtx, env)
		}),
	)
}

func (p *reviewInput) ReviewBusy() bool { return p.protected }

func (p *reviewInput) SuspendReview() bool {
	if p.protected {
		return false
	}
	p.modal = false
	return true
}

func (p *reviewInput) ResumeReview(thread state.ThreadKey) {
	p.modal, p.resumed = true, thread
}

func (p *reviewInput) ForgetReview() {
	p.resumed = state.ThreadKey{}
}

func suspendRequestReview(t *testing.T, h *harness, v *state.View, reader *reviewInput, tv *state.ThreadView) {
	t.Helper()
	h.click(v, "Next request")
	h.settle(v)
	if !h.has("Review document") || !h.has("Next request") || !reader.modal {
		t.Fatalf("a protected review yielded its place: %v", h.labels())
	}
	reader.protected = false
	h.press(v, "A", key.ModShortcut|key.ModShift)
	h.settle(v)
	if reader.modal || h.shell.Open() != tv.Key || len(h.take()) != 0 {
		t.Fatal("same-thread detour did not yield exactly the review")
	}
}

func TestCrossThreadBackWaitsForDockedOperation(t *testing.T) {
	h := newHarness(t)
	h.size = image.Pt(1600, 900)
	reader := &reviewInput{}
	reader.label = "Review document"
	h.shell.parts.Transcript = reader
	s := mirroredRequests()
	from := addRequestThread(&s, s.Endpoints[0].Link, "draft", "Local draft")
	target := state.ThreadKey{Endpoint: remote, Thread: "build"}
	h.shell.Adopt(from.Key)
	v := s.View()
	h.settle(v)
	h.press(v, "A", key.ModShortcut|key.ModShift)
	requireOnlyOpen(t, h, target)
	admitSwitch(t, h, s, from.Key, target)
	s.Windows = []state.WindowView{{ID: testWindow, Threads: []state.ThreadKey{target}}}
	v = s.View()
	reader.modal, reader.protected = true, true
	h.settle(v)
	h.click(v, "Back to Local draft")
	h.settle(v)
	if h.shell.Open() != target || len(h.take()) != 0 || !h.has("Back to Local draft") {
		t.Fatal("Back switched threads during a docked operation")
	}
	reader.protected = false
	h.click(v, "Back to Local draft")
	h.settle(v)
	requireOnlyOpen(t, h, from.Key)
}

func TestSameThreadBackWaitsForNonmodalCopy(t *testing.T) {
	h := newHarness(t)
	s, tv := waitingRouteSnapshot(0, "here")
	v := s.View()
	reader := &reviewInput{protected: true}
	reader.modal, reader.label = true, "Review document"
	h.shell.parts.Transcript = reader
	h.shell.Adopt(tv.Key)
	h.settle(v)
	suspendRequestReview(t, h, v, reader, tv)
	reader.protected = true
	h.click(v, "Back to Deploy")
	h.settle(v)
	if reader.resumed.Thread != "" || !h.has("Back to Deploy") {
		t.Fatal("Back consumed the return point during a nonmodal copy")
	}
	reader.protected = false
	h.click(v, "Back to Deploy")
	h.settle(v)
	if reader.resumed != tv.Key {
		t.Fatal("Back did not resume after the copy finished")
	}
}

func TestBackRetainsSuspendedReviewWhileAnotherReviewIsActive(t *testing.T) {
	h := newHarness(t)
	h.size = image.Pt(1600, 900)
	s, tv := waitingRouteSnapshot(0, "here")
	v := s.View()
	reader := &reviewInput{protected: true}
	reader.modal, reader.label = true, "Review document"
	h.shell.parts.Transcript = reader
	h.shell.Adopt(tv.Key)
	h.settle(v)
	suspendRequestReview(t, h, v, reader, tv)
	reader.modal, reader.protected = true, false
	h.settle(v)
	h.click(v, "Back to Deploy")
	h.settle(v)
	if !reader.modal || reader.resumed.Thread != "" || !h.has("Back to Deploy") {
		t.Fatal("Back consumed the suspended review during another review")
	}
	reader.modal, reader.protected = false, false
	h.settle(v)
	h.click(v, "Back to Deploy")
	h.settle(v)
	if reader.resumed != tv.Key || !reader.modal {
		t.Fatal("Back did not resume the original review after dismissal")
	}
}

func TestRequestDetourResumesTheSameThreadReviewWithoutOpeningAnotherView(t *testing.T) {
	h := newHarness(t)
	h.size, h.metric.PxPerSp = image.Pt(320, 320), 2
	s, tv := waitingRouteSnapshot(0, "here")
	v := s.View()
	reader := &reviewInput{protected: true}
	reader.modal, reader.label = true, "Review document"
	h.shell.parts.Transcript = reader
	h.shell.Adopt(tv.Key)
	h.settle(v)
	suspendRequestReview(t, h, v, reader, tv)
	h.shell.parts.Request = composingRequest{h.request}
	h.click(v, "Back to Deploy")
	h.settle(v)
	if reader.modal || reader.resumed.Thread != "" || len(h.take()) != 0 || !h.has("Back to Deploy") {
		t.Fatal("composing Back consumed the review")
	}
	h.shell.parts.Request = h.request
	h.click(v, "Back to Deploy")
	h.settle(v)
	if !reader.modal || reader.resumed != tv.Key || len(h.take()) != 0 {
		t.Fatalf("Back lost the source view or submitted an intent: %v", reader.resumed)
	}
}

type blockingFilesPanel struct {
	*panelPart
	dirty   bool
	guards  int
	layouts int
}

func (p *blockingFilesPanel) GuardThreadChange() bool {
	p.guards++
	return p.dirty
}

func (p *blockingFilesPanel) Layout(gtx layout.Context, env Env) layout.Dimensions {
	p.layouts++
	return p.panelPart.Layout(gtx, env)
}

func openFilesDrawer(t *testing.T, h *harness, v *state.View, origin state.ThreadKey, dirty bool) *blockingFilesPanel {
	t.Helper()
	panel := &blockingFilesPanel{panelPart: h.panels[filesRoute], dirty: dirty}
	h.shell.parts.Panels[filesRoute] = panel
	h.shell.OpenDrawer(filesRoute)
	h.settle(v)
	if len(panel.opened) != 1 || panel.opened[0] != (Route{Panel: filesRoute, Thread: origin}) || !h.shell.DrawerOpen() || h.shell.DrawerTab() != filesRoute || h.shell.drawer.route.Thread != origin {
		t.Fatalf("files drawer did not open on %v: opened %v, open %v, tab %v, route %v", origin, panel.opened, h.shell.DrawerOpen(), h.shell.DrawerTab(), h.shell.drawer.route)
	}
	return panel
}

func requireOriginInspectorKept(t *testing.T, h *harness, panel *blockingFilesPanel, origin state.ThreadKey, open bool) {
	t.Helper()
	if len(panel.opened) != 1 || panel.opened[0] != (Route{Panel: filesRoute, Thread: origin}) || h.shell.DrawerOpen() != open || h.shell.drawer.route.Thread != origin {
		t.Fatalf("origin inspector was not kept on %v: opened %v, open %v, tab %v, route %v", origin, panel.opened, h.shell.DrawerOpen(), h.shell.DrawerTab(), h.shell.drawer.route)
	}
}

func TestRequestDetourKeepsTheOriginInspectorAttached(t *testing.T) {
	h := newHarness(t)
	s := mirroredRequests()
	from := addRequestThread(&s, s.Endpoints[0].Link, "draft", "Local draft")
	v := s.View()
	h.shell.Adopt(from.Key)
	h.settle(v)
	files := openFilesDrawer(t, h, v, from.Key, false)
	h.focus(v, h.transcript.FocusTag())
	h.click(v, "Next request")
	h.settle(v)
	target := state.ThreadKey{Endpoint: remote, Thread: "build"}
	requireOnlyOpen(t, h, target)
	requireOriginInspectorKept(t, h, files, from.Key, false)
	admitSwitch(t, h, s, from.Key, target)
	requireOriginInspectorKept(t, h, files, from.Key, false)
	layouts := files.layouts
	s.Windows = []state.WindowView{{ID: testWindow, Threads: []state.ThreadKey{target}}}
	v = s.View()
	h.settle(v)
	if files.layouts != layouts {
		t.Fatalf("suspended panel layout ran during the admitted detour: %v != %v", files.layouts, layouts)
	}
	h.click(v, "Back to Local draft")
	h.settle(v)
	requireOnlyOpen(t, h, from.Key)
	admitSwitch(t, h, s, target, from.Key)
	requireOriginInspectorKept(t, h, files, from.Key, true)
	if files.layouts <= layouts {
		t.Fatalf("suspended panel layout did not resume on return: %v <= %v", files.layouts, layouts)
	}
	if !h.focused(h.transcript.FocusTag()) {
		t.Fatalf("Back did not restore the local reader: %v, focus %v", h.shell.Open(), h.focused(h.transcript.FocusTag()))
	}
	v = s.View()
	h.settle(v)
	h.click(v, "Publish notes")
	h.settle(v)
	published := state.ThreadKey{Endpoint: local, Thread: "publish"}
	if h.shell.Open() != published || h.shell.drawer.route.Thread != published || len(files.opened) != 2 || files.opened[1] != (Route{Panel: filesRoute, Thread: published}) {
		t.Fatalf("Publish notes did not retarget the inspector: open %v, route %v, opened %v", h.shell.Open(), h.shell.drawer.route, files.opened)
	}
}

func TestRequestDetourRefusalRestoresTheOriginInspectorOnce(t *testing.T) {
	s := requestLanes()
	from := addRequestThread(&s, s.Endpoints[0].Link, "draft", "Local draft")
	row := summary("pending", "Pending", "")
	row.Status = state.ThreadStatus{Type: "active", Wait: state.AnswerWait}
	s.Lanes[remote] = loaded(row)
	h := newHarness(t)
	h.shell.Adopt(from.Key)
	v := s.View()
	h.settle(v)
	files := openFilesDrawer(t, h, v, from.Key, false)
	h.focus(v, h.transcript.FocusTag())
	h.press(v, "A", key.ModShortcut|key.ModShift)
	target := state.ThreadKey{Endpoint: remote, Thread: row.ID}
	requireOnlyOpen(t, h, target)
	requireOriginInspectorKept(t, h, files, from.Key, false)
	s.Windows = []state.WindowView{{ID: testWindow, Threads: []state.ThreadKey{from.Key}, Refusal: state.OpenRefusal{ID: 1, Thread: state.ThreadKey{Endpoint: remote, Thread: row.ID}}}}
	h.settle(s.View())
	if got := h.take(); len(got) != 0 || h.shell.Open() != from.Key || !h.has("did not open") {
		t.Fatalf("refusal did not restore the origin view: open %v, intents %v, labels %v", h.shell.Open(), got, h.labels())
	}
	requireOriginInspectorKept(t, h, files, from.Key, true)
	if !h.focused(h.transcript.FocusTag()) {
		t.Fatalf("refusal did not restore reader focus: %v, focus %v", h.shell.Open(), h.focused(h.transcript.FocusTag()))
	}
	h.settle(s.View())
	requireOriginInspectorKept(t, h, files, from.Key, true)
}

func TestRequestDetourDirtyFilesBlockTheJumpWithoutRebinding(t *testing.T) {
	h := newHarness(t)
	s := mirroredRequests()
	from := addRequestThread(&s, s.Endpoints[0].Link, "draft", "Local draft")
	v := s.View()
	h.shell.Adopt(from.Key)
	h.settle(v)
	files := openFilesDrawer(t, h, v, from.Key, true)
	h.press(v, "A", key.ModShortcut|key.ModShift)
	h.settle(v)
	if got := h.take(); len(got) != 0 || h.shell.Open() != from.Key || files.guards != 1 {
		t.Fatalf("dirty files did not block the jump exactly once: open %v, intents %v, guards %v", h.shell.Open(), got, files.guards)
	}
	requireOriginInspectorKept(t, h, files, from.Key, true)
}

func requireDrawerOn(t *testing.T, h *harness, thread state.ThreadKey) {
	t.Helper()
	if !h.shell.DrawerOpen() || h.shell.drawer.route.Thread != thread {
		t.Fatalf("inspector did not retarget %v: open %v, drawer open %v, route %v", thread, h.shell.Open(), h.shell.DrawerOpen(), h.shell.drawer.route)
	}
}

func requireFilesOpened(t *testing.T, files *blockingFilesPanel, want []state.ThreadKey) {
	t.Helper()
	routes := make([]Route, len(want))
	for i, thread := range want {
		routes[i] = Route{Panel: filesRoute, Thread: thread}
	}
	if !slices.Equal(files.opened, routes) {
		t.Fatalf("files did not retarget cleanly: opened %v, want %v", files.opened, routes)
	}
}

func TestChildVisitRetargetsCleanFilesLikeOrdinaryNavigation(t *testing.T) {
	s, tv := waitingRouteSnapshot(1, "initial")
	from := addRequestThread(&s, s.Endpoints[0].Link, "draft", "Here")
	h := newHarness(t)
	h.shell.Adopt(from.Key)
	v := s.View()
	h.settle(v)
	files := openFilesDrawer(t, h, v, from.Key, false)
	h.transcript.envs[len(h.transcript.envs)-1].Navigate(tv.Key)
	h.settle(v)
	requireRequestChildSwitch(t, h, from, tv)
	if h.shell.Open() != tv.Key {
		t.Fatalf("child visit did not open %v: open %v", tv.Key, h.shell.Open())
	}
	requireDrawerOn(t, h, tv.Key)
	requireFilesOpened(t, files, []state.ThreadKey{from.Key, tv.Key})
	s.Windows = []state.WindowView{{ID: testWindow, Threads: []state.ThreadKey{tv.Key}}}
	v = s.View()
	h.settle(v)
	h.click(v, "Back to Here")
	h.settle(v)
	requireOnlyOpen(t, h, from.Key)
	admitSwitch(t, h, s, tv.Key, from.Key)
	requireDrawerOn(t, h, from.Key)
	requireFilesOpened(t, files, []state.ThreadKey{from.Key, tv.Key, from.Key})
}

func TestSameThreadRequestDetourKeepsTheInspectorWhileReviewSuspends(t *testing.T) {
	h := newHarness(t)
	s, tv := waitingRouteSnapshot(0, "here")
	v := s.View()
	reader := &reviewInput{protected: true}
	reader.modal, reader.label = true, "Review document"
	h.shell.parts.Transcript = reader
	h.shell.Adopt(tv.Key)
	h.settle(v)
	files := openFilesDrawer(t, h, v, tv.Key, false)
	suspendRequestReview(t, h, v, reader, tv)
	requireOriginInspectorKept(t, h, files, tv.Key, true)
	h.click(v, "Back to Deploy")
	h.settle(v)
	if !reader.modal || reader.resumed != tv.Key || len(h.take()) != 0 || !h.has("Review document") {
		t.Fatalf("Back did not resume the review on %v: modal %v, resumed %v, labels %v", tv.Key, reader.modal, reader.resumed, h.labels())
	}
	requireOriginInspectorKept(t, h, files, tv.Key, true)
}

func TestRefusedBackWithoutOriginInspectorKeepsRequestFiles(t *testing.T) {
	h := newHarness(t)
	s := mirroredRequests()
	from := addRequestThread(&s, s.Endpoints[0].Link, "draft", "Local draft")
	target := state.ThreadKey{Endpoint: remote, Thread: "build"}
	h.shell.Adopt(from.Key)
	v := s.View()
	h.settle(v)
	h.click(v, "Next request")
	requireOnlyOpen(t, h, target)
	admitSwitch(t, h, s, from.Key, target)
	s.Windows = []state.WindowView{{ID: testWindow, Threads: []state.ThreadKey{target}}}
	v = s.View()
	files := openFilesDrawer(t, h, v, target, false)
	h.click(v, "Back to Local draft")
	requireOnlyOpen(t, h, from.Key)
	s.Windows[0].Refusal = state.OpenRefusal{ID: 1, Thread: from.Key}
	v = s.View()
	h.settle(v)
	requireOriginInspectorKept(t, h, files, target, true)
	h.click(v, "Back to Local draft")
	requireOnlyOpen(t, h, from.Key)
	admitSwitch(t, h, s, target, from.Key)
	requireFilesOpened(t, files, []state.ThreadKey{target, from.Key})
}

func TestSidebarDepartureReleasesSuspendedRequestFiles(t *testing.T) {
	h := newHarness(t)
	s := mirroredRequests()
	from := addRequestThread(&s, s.Endpoints[0].Link, "draft", "Local draft")
	target := state.ThreadKey{Endpoint: remote, Thread: "build"}
	h.shell.Adopt(from.Key)
	v := s.View()
	h.settle(v)
	files := &countingDrawerPanel{panelPart: panelPart{name: filesRoute}}
	h.shell.parts.Panels[filesRoute] = files
	h.shell.OpenDrawer(filesRoute)
	h.settle(v)
	h.click(v, "Next request")
	requireOnlyOpen(t, h, target)
	admitSwitch(t, h, s, from.Key, target)
	if len(files.leaveRoutes) != 0 {
		t.Fatal("jump released the suspended return target")
	}
	s.Windows = []state.WindowView{{ID: testWindow, Threads: []state.ThreadKey{target}}}
	v = s.View()
	h.settle(v)
	h.click(v, "Publish notes")
	h.settle(v)
	if h.shell.Open() != (state.ThreadKey{Endpoint: local, Thread: "publish"}) || !slices.Equal(files.leaveRoutes, []Route{{}}) {
		t.Fatalf("sidebar opened %v with suspended Files leaves %v", h.shell.Open(), files.leaveRoutes)
	}
}

func TestRequestBackReleasesFilesOnlyAfterAdmission(t *testing.T) {
	h := newHarness(t)
	s := mirroredRequests()
	from := addRequestThread(&s, s.Endpoints[0].Link, "draft", "Local draft")
	target := state.ThreadKey{Endpoint: remote, Thread: "build"}
	h.shell.Adopt(from.Key)
	v := s.View()
	h.settle(v)
	h.shell.OpenDrawer(changesRoute)
	h.settle(v)
	origin := h.shell.drawer.route
	h.click(v, "Next request")
	requireOnlyOpen(t, h, target)
	admitSwitch(t, h, s, from.Key, target)
	s.Windows = []state.WindowView{{ID: testWindow, Threads: []state.ThreadKey{target}}}
	v = s.View()
	files := &countingDrawerPanel{panelPart: panelPart{name: filesRoute}}
	h.shell.parts.Panels[filesRoute] = files
	h.shell.OpenDrawer(filesRoute)
	h.settle(v)
	h.click(v, "Back to Local draft")
	requireOnlyOpen(t, h, from.Key)
	s.Windows[0].Refusal = state.OpenRefusal{ID: 1, Thread: from.Key}
	v = s.View()
	h.settle(v)
	if h.shell.drawer.panel != files || len(files.leaveRoutes) != 0 {
		t.Fatalf("refused Back dropped Files: %v", files.leaveRoutes)
	}
	h.click(v, "Back to Local draft")
	requireOnlyOpen(t, h, from.Key)
	admitSwitch(t, h, s, target, from.Key)
	if h.shell.drawer.route != origin || !slices.Equal(files.leaveRoutes, []Route{origin}) {
		t.Fatalf("Back restored %v with Files leaves %v", h.shell.drawer.route, files.leaveRoutes)
	}
}

func TestRequestDetourBackRefusalKeepsTheInspectorSuspended(t *testing.T) {
	h := newHarness(t)
	s := mirroredRequests()
	from := addRequestThread(&s, s.Endpoints[0].Link, "draft", "Local draft")
	v := s.View()
	h.shell.Adopt(from.Key)
	h.settle(v)
	files := openFilesDrawer(t, h, v, from.Key, false)
	h.focus(v, h.transcript.FocusTag())
	h.click(v, "Next request")
	h.settle(v)
	target := state.ThreadKey{Endpoint: remote, Thread: "build"}
	requireOnlyOpen(t, h, target)
	admitSwitch(t, h, s, from.Key, target)
	s.Windows = []state.WindowView{{ID: testWindow, Threads: []state.ThreadKey{target}}}
	v = s.View()
	h.settle(v)
	h.click(v, "Back to Local draft")
	h.settle(v)
	requireOnlyOpen(t, h, from.Key)
	s.Windows[0].Refusal = state.OpenRefusal{ID: 1, Thread: from.Key}
	h.settle(s.View())
	if got := h.take(); len(got) != 0 || h.shell.Open() != target || !h.has("did not open") {
		t.Fatalf("Back refusal did not keep the request: open %v, intents %v, labels %v", h.shell.Open(), got, h.labels())
	}
	requireOriginInspectorKept(t, h, files, from.Key, false)
	layouts := files.layouts
	h.settle(s.View())
	if files.layouts != layouts {
		t.Fatalf("Back refusal resumed the suspended inspector: %v != %v", files.layouts, layouts)
	}
	requireOriginInspectorKept(t, h, files, from.Key, false)
}
