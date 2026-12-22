//go:build gui

package manage

import (
	"image"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func renderDocked(r *rig, p shell.Panel) layout.Context {
	r.t.Helper()
	r.now = r.now.Add(16 * time.Millisecond)
	ops := new(op.Ops)
	gtx := layout.Context{
		Ops:         ops,
		Now:         r.now,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(440, 900)),
		Source:      r.router.Source(),
	}
	env := r.env()
	env.Docked = true
	env.Modal = false
	p.Layout(gtx, env)
	r.router.Frame(ops)
	r.nodes = r.router.AppendSemantics(nil)
	return gtx
}

func assertDirtyFilesTabGuard(t *testing.T, r *rig, p *Files, nextTab shell.Route, points *int) {
	t.Helper()
	if !p.RequestLeave(nextTab) {
		t.Fatal("dirty Files.RequestLeave(changes) returned false")
	}
	renderDocked(r, p)
	r.mustShow("has unsaved changes")
	if *points != 0 {
		t.Fatalf("docked Files painted %d pointed buttons, want 0 (V03)", *points)
	}
	r.click(p, "Keep editing")
	renderDocked(r, p)
	if p.doc.text.Text() != "unsaved edits" || len(r.opened) != 0 {
		t.Fatalf("Cancel lost edits or navigated: text=%q opened=%+v", p.doc.text.Text(), r.opened)
	}
	if !p.RequestLeave(nextTab) {
		t.Fatal("second dirty RequestLeave returned false")
	}
	renderDocked(r, p)
	r.click(p, "Discard changes")
	renderDocked(r, p)
	if len(r.opened) != 1 || r.opened[0] != nextTab {
		t.Fatalf("Discard changes opened %+v, want %+v", r.opened, nextTab)
	}
}

func assertDockedFilesIdle(t *testing.T, r *rig, p *Files) {
	t.Helper()
	_, _ = r.router.WakeupTime()
	for i := range 4 {
		renderDocked(r, p)
		if wake, woke := r.router.WakeupTime(); woke {
			t.Fatalf("docked Files idle frame %d requested wakeup at %v", i, wake)
		}
	}
}

func assertFilesLeaseReleased(t *testing.T, r *rig, p *Files) {
	t.Helper()
	if p.phase != grantClosed {
		t.Fatalf("Files phase after leave = %v, want grantClosed", p.phase)
	}
	if p.watch != "" {
		t.Fatalf("Files watch after leave = %q, want empty", p.watch)
	}
	eventually(t, "workspace close and unwatch sent on leave", func() bool {
		return len(r.daemon.sent(rpc.MethodWorkspaceClose)) >= 1 && len(r.daemon.sent(rpc.MethodWorkspaceUnwatch)) >= 1
	})
}

func TestFilesDockedGuardTextInputZeroPointsAndZeroIdleFrames(t *testing.T) {
	r, p, _ := filesRig(t)

	points := 0
	prevHook := pointShown
	pointShown = func(layout.Context, action) { points++ }
	defer func() { pointShown = prevHook }()

	renderDocked(r, p)
	r.click(p, "File a.txt")
	r.settle(p, &p.work)
	r.typeInto(p, "File text", "unsaved edits")

	points = 0
	gtx := renderDocked(r, p)
	if !p.TextInputFocused(gtx) {
		t.Fatal("Files.TextInputFocused returned false while File text editor held focus")
	}
	assertDirtyFilesTabGuard(t, r, p, shell.Route{Panel: "changes", Thread: remoteThread}, &points)
	assertFilesLeaseReleased(t, r, p)
	assertDockedFilesIdle(t, r, p)
}

func TestHiddenFilesReleasesLateWorkspaceGrant(t *testing.T) {
	r := newRig(t)
	r.daemon.thread(remoteThread, "Remote name", "", "/work/remote")
	r.connect(localEndpoint, remoteEndpoint)
	r.open(remoteThread)
	r.thread = remoteThread
	newWorkspaceServer().install(r.daemon)
	p := r.panels.Files
	p.Opened(shell.Route{Panel: "files", Thread: remoteThread})
	gate := r.daemon.gate(rpc.MethodWorkspaceOpen)
	renderDocked(r, p)
	r.click(p, "Open workspace")
	eventually(t, "workspace open reached daemon", func() bool {
		return len(r.daemon.sent(rpc.MethodWorkspaceOpen)) == 1
	})
	blocked := p.RequestLeave(shell.Route{Panel: "changes", Thread: localThread})
	close(gate)
	if blocked {
		t.Fatal("clean Files blocked Back")
	}
	eventually(t, "hidden Files releases late grant without layout", func() bool {
		if settler, ok := any(p).(shell.Settler); ok {
			settler.Settle(r.env())
		}
		return len(r.daemon.sent(rpc.MethodWorkspaceClose)) == 1
	})
	if len(r.daemon.sent(rpc.MethodWorkspaceList)) != 0 {
		t.Fatal("hidden Files listed a workspace after departure")
	}
}

func TestFilesDockedCleanLeaveReleasesWorkspaceAndWatch(t *testing.T) {
	r, p, _ := filesRig(t)
	renderDocked(r, p)
	if p.phase != grantOpen {
		t.Fatalf("initial Files phase = %v, want grantOpen", p.phase)
	}
	if p.RequestLeave(shell.Route{Panel: "changes", Thread: remoteThread}) {
		t.Fatal("clean Files.RequestLeave(changes) unexpectedly blocked leave")
	}
	assertFilesLeaseReleased(t, r, p)
}

func TestFilesReportsPreeditBeforeBufferIsDirty(t *testing.T) {
	r, p, _ := filesRig(t)
	r.click(p, "File a.txt")
	r.settle(p, &p.work)
	renderDocked(r, p)
	r.press(r.editor("File text").Desc.Bounds)
	renderDocked(r, p)
	r.router.Queue(key.EditEvent{Text: "한"}, key.CompositionEvent{Start: 0, End: 1}, key.SelectionEvent{Start: 1, End: 1})
	renderDocked(r, p)
	if !p.doc.text.Ensure().Composing() || p.doc.dirty() {
		t.Fatal("expected a preedit without a committed file change")
	}
	owner, ok := any(p).(interface{ Composing() bool })
	if !ok || !owner.Composing() {
		t.Fatal("Files hid active file composition from window shortcuts")
	}
}

func TestDetourFilesThreadChange(t *testing.T) {
	r, p, _ := filesRig(t)
	r.click(p, "File a.txt")
	r.settle(p, &p.work)
	watch := p.watch
	if p.GuardThreadChange() || p.phase != grantOpen || p.watch != watch || p.doc.path == "" {
		t.Fatal("clean check blocked navigation or released the open file")
	}
}

func TestDetourFilesCancelThreadChange(t *testing.T) {
	r, p, _ := filesRig(t)
	r.click(p, "File a.txt")
	r.settle(p, &p.work)
	watch := p.watch
	r.typeInto(p, "File text", "unsaved edits")
	if !p.GuardThreadChange() {
		t.Fatal("initial dirty check allowed a thread change")
	}
	if !p.GuardThreadChange() {
		t.Fatal("dirty check allowed a thread change")
	}
	renderDocked(r, p)
	r.mustShow("has unsaved changes")
	r.click(p, "Keep editing")
	renderDocked(r, p)
	if p.doc.text.Text() != "unsaved edits" || p.target != remoteThread || p.watch != watch {
		t.Fatal("cancel lost the remote draft or its watch")
	}
	if r.closed != 0 || len(r.opened) != 0 {
		t.Fatal("cancel navigated away from the remote file")
	}
}

func TestDetourFilesDiscardThreadChange(t *testing.T) {
	r, p, _ := filesRig(t)
	r.click(p, "File a.txt")
	r.settle(p, &p.work)
	r.typeInto(p, "File text", "unsaved edits")
	if !p.GuardThreadChange() {
		t.Fatal("dirty check allowed a thread change")
	}
	renderDocked(r, p)
	r.click(p, "Discard changes")
	renderDocked(r, p)
	if r.closed != 1 || len(r.opened) != 0 || p.GuardThreadChange() {
		t.Fatalf("discard must only close and allow a fresh jump: closed=%d opened=%v", r.closed, r.opened)
	}
	assertFilesLeaseReleased(t, r, p)
}

func TestDetourFilesPreservesPendingRoute(t *testing.T) {
	r, p, _ := filesRig(t)
	r.click(p, "File a.txt")
	r.settle(p, &p.work)
	r.typeInto(p, "File text", "unsaved edits")
	next := shell.Route{Panel: "changes", Thread: localThread}
	if !p.RequestLeave(next) || !p.GuardThreadChange() {
		t.Fatal("dirty remote file did not guard the switch")
	}
	renderDocked(r, p)
	r.click(p, "Discard changes")
	renderDocked(r, p)
	if len(r.opened) != 1 || r.opened[0] != next {
		t.Fatalf("thread check replaced pending route: opened=%v, want %v", r.opened, next)
	}
}

func TestFilesDockedRequestLeaveGuardsClose(t *testing.T) {
	r, p, _ := filesRig(t)
	r.click(p, "File a.txt")
	r.settle(p, &p.work)
	r.typeInto(p, "File text", "changed")

	if !p.RequestLeave(shell.Route{}) {
		t.Fatal("dirty Files.RequestLeave(close) returned false")
	}
	renderDocked(r, p)
	r.mustShow("has unsaved changes")
	if r.closed != 0 {
		t.Fatalf("dirty close closed immediately (%d)", r.closed)
	}
	r.click(p, "Discard changes")
	renderDocked(r, p)
	if r.closed != 1 {
		t.Fatalf("Discard changes closed %d times, want 1", r.closed)
	}
	r.router.Queue(key.Event{Name: key.NameEscape, State: key.Press})
	renderDocked(r, p)
}

func renderShellDocked(r *rig, s *shell.Shell, v *state.View) {
	renderFilesWindow(r, s, v, image.Pt(1280, 900))
}

func renderFilesWindow(r *rig, s *shell.Shell, v *state.View, size image.Point) {
	r.t.Helper()
	r.now = r.now.Add(16 * time.Millisecond)
	ops := new(op.Ops)
	gtx := layout.Context{
		Ops:         ops,
		Now:         r.now,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(size),
		Source:      r.router.Source(),
	}
	s.Layout(gtx, shell.Frame{Theme: theme.Night, View: v, Still: true})
	r.router.Frame(ops)
	r.nodes = r.router.AppendSemantics(nil)
}

func newDockedDrawerShell(r *rig) *shell.Shell {
	return filesWindow(r, r.panels.Files)
}

func filesWindow(r *rig, files shell.Panel) *shell.Shell {
	return shell.New(shell.Config{
		Shaper: r.shaper,
		Window: "window-1",
		Submit: r.owner.Submit,
		Parts: shell.Parts{
			Panels: map[string]shell.Panel{
				"files":    files,
				"terminal": r.panels.Terminal,
			},
		},
	})
}

type observedFiles struct {
	*Files
	opens   int
	layouts int
}

func (p *observedFiles) Layout(gtx layout.Context, host shell.Env) layout.Dimensions {
	p.layouts++
	return p.Files.Layout(gtx, host)
}

func (p *observedFiles) Opened(route shell.Route) {
	p.opens++
	p.Files.Opened(route)
}

func TestFilesDirtyBreakpoint(t *testing.T) {
	t.Run("saveFailureKeep", func(t *testing.T) {
		w := openDirtyFilesGuard(t)
		w.r.daemon.onAt(remoteEndpoint, rpc.MethodWorkspaceWrite, func(call) (any, error) {
			return nil, &rpc.RPCError{Code: -32010, Message: "write rejected"}
		})
		w.click("Save changes")
		eventually(t, "save rejected", func() bool { w.frame(); return w.p.doc.op.state == outcomeFailed })
		w.guarded()
		writes := w.r.daemon.sent(rpc.MethodWorkspaceWrite)
		if len(writes) != 1 || writes[0].link != w.original.link {
			t.Fatalf("unexpected writes: %+v", writes)
		}
		if begin := params[rpc.WorkspaceWriteBeginParams](t, writes[0]); begin.Stage != "begin" || begin.WorkspaceID != w.original.grant.WorkspaceID || begin.Path != "a.txt" || begin.ExpectedRevision != "r1" {
			t.Fatalf("wrong save target: %+v", begin)
		}
		w.click("Keep editing")
		w.editing()
	})
	t.Run("discard", discardDirtyFilesAtBreakpoint)
}

func discardDirtyFilesAtBreakpoint(t *testing.T) {
	w := openDirtyFilesGuard(t)
	w.click("Discard changes")
	assertFilesLeaseReleased(t, w.r, w.p.Files)
	if w.s.DrawerOpen() || w.p.doc.dirty() || w.p.opens != 1 || len(w.r.daemon.sent(rpc.MethodWorkspaceWrite)) != 0 {
		t.Fatal("discard retained or saved the draft or reopened Files")
	}
	closes := w.r.daemon.sent(rpc.MethodWorkspaceClose)
	if len(closes) != 1 || closes[0].link != w.original.link || params[rpc.WorkspaceCloseParams](t, closes[0]).WorkspaceID != w.original.grant.WorkspaceID {
		t.Fatalf("wrong workspace close: %+v", closes)
	}
}

type dirtyFilesWindow struct {
	r                       *rig
	p                       *observedFiles
	s                       *shell.Shell
	original                lease
	click                   func(string)
	frame, editing, guarded func()
}

func (w dirtyFilesWindow) draftGuard(t *testing.T, width *int) func() {
	t.Helper()
	p := w.p
	draft := p.doc.text.Ensure().Draft()
	if draft.Text != "unsaved draft" || draft.Selection.Start == draft.Selection.End {
		t.Fatalf("expected selected draft, got %+v", draft)
	}
	watch := p.watch
	return func() {
		t.Helper()
		w.checkDrawer(t, *width)
		w.checkLease(t, watch, *width)
		if got := p.doc.text.Ensure().Draft(); got.Text != draft.Text || got.Selection != draft.Selection || !p.doc.dirty() || p.doc.path != "a.txt" {
			t.Fatalf("width %d: changed draft %q: %+v", *width, p.doc.path, got)
		}
	}
}

func (w dirtyFilesWindow) checkDrawer(t *testing.T, width int) {
	t.Helper()
	checkWorkspaceOpen(t, w.r)
	p := w.p
	if !w.s.DrawerOpen() || w.s.DrawerTab() != "files" || p.opens != 1 || p.phase != grantOpen || p.target != remoteThread {
		t.Fatalf("width %d: lost remote drawer: opens=%d target=%v phase=%v", width, p.opens, p.target, p.phase)
	}
}

func (w dirtyFilesWindow) checkLease(t *testing.T, watch string, width int) {
	t.Helper()
	p := w.p
	if p.lease.link != w.original.link || p.lease.key != w.original.key || p.lease.grant.WorkspaceID != w.original.grant.WorkspaceID || p.watch != watch || len(w.r.daemon.sent(rpc.MethodWorkspaceClose)) != 0 || len(w.r.daemon.sent(rpc.MethodWorkspaceUnwatch)) != 0 {
		t.Fatalf("width %d: lost remote lease: opens=%d target=%v lease=%+v watch=%q", width, p.opens, p.target, p.lease, p.watch)
	}
}

func (w dirtyFilesWindow) focusSaveChanges() {
	for range 12 {
		if w.r.focused(w.p.saveFirst.Tag()) {
			break
		}
		w.r.router.Queue(key.Event{Name: key.NameTab, State: key.Press}, key.Event{Name: key.NameTab, State: key.Release})
		w.frame()
	}
}

func openDirtyFilesGuard(t *testing.T) dirtyFilesWindow {
	t.Helper()
	r := newRig(t)
	r.daemon.thread(remoteThread, "Remote name", "", "/work/remote")
	r.daemon.thread(localThread, "Local name", "", "/work/local")
	r.connect(localEndpoint, remoteEndpoint)
	r.open(localThread)
	r.open(remoteThread)
	server := newWorkspaceServer()
	server.install(r.daemon)
	p := &observedFiles{Files: r.panels.Files}
	s := filesWindow(r, p)
	s.Adopt(remoteThread)
	s.OpenDrawer("files")
	width := 1119
	frame := func() { renderFilesWindow(r, s, r.owner.View(), image.Pt(width, 1400)) }
	click := func(label string) {
		t.Helper()
		r.press(r.button(label).Desc.Bounds)
		frame()
		frame()
	}
	frame()
	click("Open workspace")
	eventually(t, "remote files listed and watched", func() bool {
		frame()
		_, ok := r.find("File a.txt")
		return ok && p.watch != ""
	})
	click("File a.txt")
	eventually(t, "remote document loaded", func() bool {
		frame()
		return p.doc.text.Text() == "hello world"
	})
	r.press(r.editor("File text").Desc.Bounds)
	frame()
	r.router.Queue(key.EditEvent{Range: key.Range{End: 11}, Text: "unsaved draft"})
	frame()
	r.router.Queue(key.Event{Name: key.NameLeftArrow, Modifiers: key.ModShift, State: key.Press})
	frame()
	frame()
	w := dirtyFilesWindow{r: r, p: p, s: s, original: p.lease, click: click, frame: frame}
	check := w.draftGuard(t, &width)
	editing := func() {
		check()
		r.mustHide("has unsaved changes")
		if !r.focused(p.doc.text.Ensure().Tag()) {
			t.Fatalf("width %d: lost editor focus", width)
		}
	}
	guarded := func() {
		check()
		r.mustShow("has unsaved changes")
		for _, label := range []string{"Save changes", "Discard changes", "Keep editing"} {
			r.button(label)
		}
		if p.moving != moveClose {
			t.Fatalf("width %d: pending move %v", width, p.moving)
		}
	}
	resize := func(assert func()) {
		for _, width = range []int{1119, 1120, 1121, 1119} {
			frame()
			assert()
		}
	}
	resize(editing)
	click("Close")
	w.focusSaveChanges()
	resize(func() {
		guarded()
		if !r.focused(p.saveFirst.Tag()) {
			t.Fatalf("width %d: lost Save changes focus", width)
		}
	})
	t.Cleanup(func() {
		if server.content("a.txt") != "hello world" {
			t.Error("remote file changed")
		}
	})
	w.editing, w.guarded = editing, guarded
	return w
}

func TestDockedDrawerCleanFilesRebindsAndReleasesLeaseOnThreadSwitch(t *testing.T) {
	r, p, _ := filesRig(t)
	r.daemon.thread(localThread, "Local name", "", "/work/local")
	r.open(localThread)
	s := newDockedDrawerShell(r)
	s.Adopt(remoteThread)
	s.OpenDrawer("files")
	renderShellDocked(r, s, r.owner.View())
	if p.phase != grantOpen {
		t.Fatalf("Files phase before switch = %v, want grantOpen", p.phase)
	}

	s.Show(localThread)
	renderShellDocked(r, s, r.owner.View())
	if p.target != localThread {
		t.Fatalf("Files target after thread switch = %v, want %v", p.target, localThread)
	}
	assertFilesLeaseReleased(t, r, p)
}

func TestDockedDrawerDirtyFilesPromptsGuardOnThreadSwitch(t *testing.T) {
	r, p, _ := filesRig(t)
	r.daemon.thread(localThread, "Local name", "", "/work/local")
	r.open(localThread)
	renderDocked(r, p)
	r.click(p, "File a.txt")
	r.settle(p, &p.work)
	r.typeInto(p, "File text", "unsaved edits")

	s := newDockedDrawerShell(r)
	s.Adopt(remoteThread)
	s.OpenDrawer("files")
	renderShellDocked(r, s, r.owner.View())

	s.Show(localThread)
	renderShellDocked(r, s, r.owner.View())
	r.mustShow("has unsaved changes")
	if p.target != remoteThread || p.doc.text.Text() != "unsaved edits" {
		t.Fatalf("dirty switch lost buffer or target: target=%v text=%q", p.target, p.doc.text.Text())
	}
	if len(r.daemon.sent(rpc.MethodWorkspaceClose)) != 0 {
		t.Fatal("dirty switch closed workspace before Discard/Save")
	}

	clickShellDocked(r, s, r.owner.View(), "Discard changes")
	renderShellDocked(r, s, r.owner.View())
	if p.target != localThread {
		t.Fatalf("Files target after Discard = %v, want %v", p.target, localThread)
	}
	assertFilesLeaseReleased(t, r, p)
}

func clickShellDocked(r *rig, s *shell.Shell, v *state.View, label string) {
	r.t.Helper()
	for _, n := range r.nodes {
		if n.Desc.Class == semantic.Button && n.Desc.Label == label {
			b := n.Desc.Bounds
			at := f32.Pt(float32(b.Min.X+b.Max.X)/2, float32(b.Min.Y+b.Max.Y)/2)
			r.router.Queue(
				pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at},
				pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at},
			)
			renderShellDocked(r, s, v)
			return
		}
	}
	r.t.Fatalf("no button %q in docked shell frame", label)
}

func TestDockedDrawerTerminalRebindsIdleAndProtectsLiveSessionOnSwitch(t *testing.T) {
	t.Run("idleTerminal", func(t *testing.T) {
		r, p, _ := terminalRig(t)
		r.daemon.thread(localThread, "Local name", "", "/work/local")
		r.open(localThread)
		s := newDockedDrawerShell(r)
		s.Adopt(remoteThread)
		s.OpenDrawer("terminal")
		renderShellDocked(r, s, r.owner.View())
		if p.phase != grantOpen {
			t.Fatalf("idle Terminal phase before switch = %v, want grantOpen", p.phase)
		}

		s.Show(localThread)
		renderShellDocked(r, s, r.owner.View())
		if p.target != localThread || p.phase != grantClosed {
			t.Fatalf("idle Terminal after switch = (target=%v, phase=%v), want (%v, grantClosed)", p.target, p.phase, localThread)
		}
		eventually(t, "idle Terminal workspace closed on switch", func() bool {
			return len(r.daemon.sent(rpc.MethodWorkspaceClose)) >= 1
		})
	})

	t.Run("attachedTerminal", func(t *testing.T) {
		r, p, _ := terminalRig(t)
		r.daemon.thread(localThread, "Local name", "", "/work/local")
		r.open(localThread)
		r.startTerminal(p)
		s := newDockedDrawerShell(r)
		s.Adopt(remoteThread)
		s.OpenDrawer("terminal")
		renderShellDocked(r, s, r.owner.View())

		s.Show(localThread)
		renderShellDocked(r, s, r.owner.View())
		if !p.ActiveSession() || p.target != remoteThread {
			t.Fatalf("attached Terminal broken on switch: active=%v target=%v", p.ActiveSession(), p.target)
		}
		if len(r.daemon.sent(rpc.MethodTerminalDetach)) != 0 {
			t.Fatal("thread switch detached live Terminal session")
		}
		r.mustShow("is still attached; detach it before switching threads.")
	})
}

func missingRemoteSnapshot(r *rig) state.Snapshot {
	r.t.Helper()
	ep, ok := r.owner.View().Endpoint(remoteEndpoint)
	if !ok || !ep.Live {
		r.t.Fatal("expected a live remote endpoint before removing the thread")
	}
	return state.Snapshot{
		Endpoints: []state.EndpointView{ep},
		Threads:   []*state.ThreadView{{Key: remoteThread, Link: ep.Link, Missing: true, Thread: state.ThreadSummary{ID: remoteThread.Thread, Name: "Remote name"}}},
	}
}

func TestDockedDrawerClearMissingClosesCleanFilesAndGuardsDirtyFiles(t *testing.T) {
	t.Run("cleanFiles", func(t *testing.T) {
		r, p, _ := filesRig(t)
		s := newDockedDrawerShell(r)
		s.Adopt(remoteThread)
		s.OpenDrawer("files")
		renderShellDocked(r, s, r.owner.View())

		missingSnap := missingRemoteSnapshot(r)
		renderShellDocked(r, s, missingSnap.View())
		if s.DrawerOpen() {
			t.Fatal("clearMissing left clean docked Files drawer open")
		}
		assertFilesLeaseReleased(t, r, p)
	})

	t.Run("dirtyFiles", func(t *testing.T) {
		r, p, _ := filesRig(t)
		renderDocked(r, p)
		r.click(p, "File a.txt")
		r.settle(p, &p.work)
		r.typeInto(p, "File text", "unsaved edits")

		s := newDockedDrawerShell(r)
		s.Adopt(remoteThread)
		s.OpenDrawer("files")
		renderShellDocked(r, s, r.owner.View())

		missingSnap := missingRemoteSnapshot(r)
		renderShellDocked(r, s, missingSnap.View())
		renderShellDocked(r, s, missingSnap.View())
		if !s.DrawerOpen() {
			t.Fatal("clearMissing closed dirty docked Files drawer")
		}
		r.mustShow("has unsaved changes")
		if p.doc.text.Text() != "unsaved edits" {
			t.Fatalf("clearMissing lost unsaved buffer: %q", p.doc.text.Text())
		}
	})
}

func TestFilesCloseReleasesWorkspaceAndStopsWatch(t *testing.T) {
	r, p, _ := filesRig(t)
	renderDocked(r, p)
	r.click(p, "File a.txt")
	r.settle(p, &p.work)
	r.typeInto(p, "File text", "unsaved edits")
	if p.phase != grantOpen || p.watch == "" {
		t.Fatalf("Files state before Close = (phase=%v, watch=%q), want open and watching", p.phase, p.watch)
	}

	p.Close()
	assertFilesLeaseReleased(t, r, p)
	if p.doc.dirty() || p.routePath != "" || p.moving != moveNone {
		t.Fatalf("Files state after Close not reset: dirty=%v routePath=%q moving=%v", p.doc.dirty(), p.routePath, p.moving)
	}
	p.Close()
	if got := len(r.daemon.sent(rpc.MethodWorkspaceClose)); got != 1 {
		t.Fatalf("second Close sent %d workspace closes, want 1", got)
	}
}

type occludingTranscript struct {
	modal bool
	tag   widget.Clickable
}

func (p *occludingTranscript) Layout(gtx layout.Context, _ shell.Env) layout.Dimensions {
	return p.tag.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		semantic.LabelOp("Review").Add(gtx.Ops)
		return layout.Dimensions{Size: gtx.Constraints.Max}
	})
}

func (p *occludingTranscript) FocusTag() event.Tag { return &p.tag }

func (p *occludingTranscript) ModalActive() bool { return p.modal }

type occludedDirtyFiles struct {
	r              *rig
	p              *observedFiles
	s              *shell.Shell
	tr             *occludingTranscript
	server         *workspaceServer
	original       lease
	watch          string
	draft          string
	selStart       int
	selEnd         int
	width          int
	layoutsAtCover int
}

func (w *occludedDirtyFiles) frame() {
	renderFilesWindow(w.r, w.s, w.r.owner.View(), image.Pt(w.width, 1400))
}

func (w *occludedDirtyFiles) click(label string) {
	w.r.t.Helper()
	w.r.press(w.r.button(label).Desc.Bounds)
	w.frame()
	w.frame()
}

func (w *occludedDirtyFiles) dismiss() {
	w.click(w.dismissLabel())
}

func (w *occludedDirtyFiles) dismissLabel() string {
	if w.width >= int(theme.DrawerDockWidth) {
		return "Hide drawer"
	}
	return "Close"
}

func (w *occludedDirtyFiles) assertMoveClose(t *testing.T) {
	t.Helper()
	if w.p.moving != moveClose {
		t.Fatalf("pending move = %v, want %v", w.p.moving, moveClose)
	}
}

func (w *occludedDirtyFiles) cover(t *testing.T) {
	t.Helper()
	w.tr.modal = true
	w.layoutsAtCover = w.p.layouts
	w.frame()
	w.assertCovered(t)
}

func (w *occludedDirtyFiles) assertCovered(t *testing.T) {
	t.Helper()
	if w.p.layouts != w.layoutsAtCover {
		t.Fatalf("Files laid out %d times under modal cover, want 0", w.p.layouts-w.layoutsAtCover)
	}
	w.r.mustHide("Inspection drawer")
	w.r.mustHide("Hide drawer")
	w.r.mustHide("has unsaved changes")
}

func (w *occludedDirtyFiles) uncover() {
	w.tr.modal = false
	w.frame()
}

func (w *occludedDirtyFiles) assertReleasedOnce(t *testing.T) {
	t.Helper()
	eventually(t, "exactly one workspace close and unwatch", func() bool {
		return len(w.r.daemon.sent(rpc.MethodWorkspaceClose)) == 1 &&
			len(w.r.daemon.sent(rpc.MethodWorkspaceUnwatch)) == 1
	})
	closes := w.r.daemon.sent(rpc.MethodWorkspaceClose)
	unwatches := w.r.daemon.sent(rpc.MethodWorkspaceUnwatch)
	if closes[0].link != w.original.link || unwatches[0].link != w.original.link || params[rpc.WorkspaceCloseParams](t, closes[0]).WorkspaceID != w.original.grant.WorkspaceID {
		t.Fatalf("wrong workspace close/unwatch: closes=%+v unwatches=%+v, want link %v workspace %v",
			closes, unwatches, w.original.link, w.original.grant.WorkspaceID)
	}
}

func (w *occludedDirtyFiles) intact(t *testing.T) {
	t.Helper()
	w.intactDraft(t)
	w.intactDrawer(t)
	w.intactLease(t)
	w.intactNoRelease(t)
}

func (w *occludedDirtyFiles) intactDraft(t *testing.T) {
	t.Helper()
	p := w.p
	draft := p.doc.text.Ensure().Draft()
	if draft.Text != w.draft || draft.Selection.Start != w.selStart || draft.Selection.End != w.selEnd {
		t.Fatalf("occluded Files draft changed: text=%q selection=%d-%d, want %q %d-%d", draft.Text, draft.Selection.Start, draft.Selection.End, w.draft, w.selStart, w.selEnd)
	}
	if p.doc.path != "a.txt" || !p.doc.dirty() {
		t.Fatalf("occluded Files lost dirty document: path=%q dirty=%v", p.doc.path, p.doc.dirty())
	}
}

func (w *occludedDirtyFiles) intactDrawer(t *testing.T) {
	t.Helper()
	checkWorkspaceOpen(t, w.r)
	p := w.p
	if !w.s.DrawerOpen() || w.s.DrawerTab() != "files" || p.opens != 1 || p.phase != grantOpen || p.target != remoteThread {
		t.Fatalf("occluded Files lost remote drawer: drawerOpen=%v tab=%q opens=%d phase=%v target=%v", w.s.DrawerOpen(), w.s.DrawerTab(), p.opens, p.phase, p.target)
	}
}

func (w *occludedDirtyFiles) intactLease(t *testing.T) {
	t.Helper()
	p := w.p
	if p.lease.link != w.original.link || p.lease.key != w.original.key || p.lease.grant.WorkspaceID != w.original.grant.WorkspaceID {
		t.Fatalf("occluded Files lost remote lease: lease=%+v, want %+v", p.lease, w.original)
	}
	if p.watch != w.watch {
		t.Fatalf("occluded Files lost watch: watch=%q, want %q", p.watch, w.watch)
	}
}

func (w *occludedDirtyFiles) intactNoRelease(t *testing.T) {
	t.Helper()
	if closes := len(w.r.daemon.sent(rpc.MethodWorkspaceClose)); closes != 0 {
		t.Fatalf("occluded Files sent %d workspace closes, want 0", closes)
	}
	if unwatches := len(w.r.daemon.sent(rpc.MethodWorkspaceUnwatch)); unwatches != 0 {
		t.Fatalf("occluded Files sent %d workspace unwatches, want 0", unwatches)
	}
}

func openOccludedDirtyFiles(t *testing.T) *occludedDirtyFiles {
	t.Helper()
	r := newRig(t)
	r.daemon.thread(remoteThread, "Remote name", "", "/work/remote")
	r.daemon.thread(localThread, "Local name", "", "/work/local")
	r.connect(localEndpoint, remoteEndpoint)
	r.open(localThread)
	r.open(remoteThread)
	server := newWorkspaceServer()
	server.install(r.daemon)
	tr := &occludingTranscript{}
	p := &observedFiles{Files: r.panels.Files}
	s := shell.New(shell.Config{
		Shaper: r.shaper,
		Window: "window-1",
		Submit: r.owner.Submit,
		Parts: shell.Parts{
			Transcript: tr,
			Panels: map[string]shell.Panel{
				"files":    p,
				"terminal": r.panels.Terminal,
			},
		},
	})
	s.Adopt(remoteThread)
	s.OpenDrawer("files")
	w := &occludedDirtyFiles{r: r, p: p, s: s, tr: tr, server: server, width: 1280}
	w.frame()
	w.click("Open workspace")
	eventually(t, "remote files listed and watched", func() bool {
		w.frame()
		_, ok := r.find("File a.txt")
		return ok && p.watch != ""
	})
	w.click("File a.txt")
	eventually(t, "remote document loaded", func() bool {
		w.frame()
		return p.doc.text.Text() == "hello world"
	})
	r.press(r.editor("File text").Desc.Bounds)
	w.frame()
	r.router.Queue(key.EditEvent{Range: key.Range{End: 11}, Text: "unsaved draft"})
	w.frame()
	r.router.Queue(key.Event{Name: key.NameLeftArrow, Modifiers: key.ModShift, State: key.Press})
	w.frame()
	w.frame()
	draft := p.doc.text.Ensure().Draft()
	w.original = p.lease
	w.watch = p.watch
	w.draft = draft.Text
	w.selStart = draft.Selection.Start
	w.selEnd = draft.Selection.End
	w.intact(t)
	return w
}

func (w *occludedDirtyFiles) guardByDismiss(t *testing.T) {
	t.Helper()
	w.dismiss()
	w.r.mustShow("has unsaved changes")
	w.assertMoveClose(t)
}

func (w *occludedDirtyFiles) coveredWidths(t *testing.T) {
	t.Helper()
	w.cover(t)
	for _, w.width = range []int{1280, 1119, 1120, 1119} {
		w.frame()
		w.intact(t)
		w.assertCovered(t)
		w.assertMoveClose(t)
	}
}

func (w *occludedDirtyFiles) detourWhileCovered(t *testing.T) {
	t.Helper()
	w.s.Show(localThread)
	w.frame()
	w.intact(t)
	w.assertCovered(t)
	if got := w.s.Open(); got != remoteThread {
		t.Fatalf("open thread = %v, want %v", got, remoteThread)
	}
}

func (w *occludedDirtyFiles) uncoveredWidths(t *testing.T) {
	t.Helper()
	w.uncover()
	w.frame()
	if w.p.layouts <= w.layoutsAtCover {
		t.Fatalf("Files laid out %d times after uncover, want at least 1", w.p.layouts-w.layoutsAtCover)
	}
	w.r.mustShow("has unsaved changes")
	w.intact(t)
	for _, w.width = range []int{1120, 1121, 1119} {
		w.frame()
		w.intact(t)
		w.r.mustShow("has unsaved changes")
		w.assertMoveClose(t)
	}
}

func (w *occludedDirtyFiles) keepEditing(t *testing.T) {
	t.Helper()
	w.click("Keep editing")
	w.intact(t)
	w.r.mustHide("has unsaved changes")
	if !w.r.focused(w.p.doc.text.Ensure().Tag()) {
		t.Fatal("Keep editing did not restore editor focus")
	}
}

func (w *occludedDirtyFiles) discardGuard(t *testing.T) {
	t.Helper()
	w.dismiss()
	w.r.mustShow("has unsaved changes")
	w.width = 1120
	w.frame()
	w.intact(t)
	w.r.mustShow("has unsaved changes")
	w.click("Discard changes")
	w.frame()
	if w.s.DrawerOpen() || w.p.opens != 1 || w.p.doc.dirty() || len(w.r.daemon.sent(rpc.MethodWorkspaceWrite)) != 0 {
		t.Fatalf("Discard changes kept drawer/draft or wrote workspace: drawerOpen=%v opens=%d dirty=%v writes=%d",
			w.s.DrawerOpen(), w.p.opens, w.p.doc.dirty(), len(w.r.daemon.sent(rpc.MethodWorkspaceWrite)))
	}
	assertFilesLeaseReleased(t, w.r, w.p.Files)
	w.assertReleasedOnce(t)
	if got := w.server.content("a.txt"); got != "hello world" {
		t.Fatalf("remote file content = %q, want %q", got, "hello world")
	}
}

func TestFilesDirtyGuardSurvivesOcclusionResizeAndDetour(t *testing.T) {
	w := openOccludedDirtyFiles(t)
	w.guardByDismiss(t)
	w.coveredWidths(t)
	w.detourWhileCovered(t)
	w.uncoveredWidths(t)
	w.keepEditing(t)
	w.discardGuard(t)
}

func (w *occludedDirtyFiles) beginGatedSave(t *testing.T) func() {
	t.Helper()
	gate := w.r.daemon.gate(rpc.MethodWorkspaceWrite)
	released := false
	release := func() {
		if !released {
			released = true
			close(gate)
		}
	}
	w.click("Save changes")
	eventually(t, "save begun on the original lease", func() bool {
		w.frame()
		return len(writeStages(t, w.r.daemon, "begin")) == 1
	})
	w.assertSaveBegin(t)
	return release
}

func (w *occludedDirtyFiles) assertSaveBegin(t *testing.T) {
	t.Helper()
	begins := writeStages(t, w.r.daemon, "begin")
	if len(begins) != 1 {
		t.Fatalf("save began %d times, want 1", len(begins))
	}
	if begins[0].link != w.original.link {
		t.Fatalf("save began on a replacement lease: %+v", begins[0])
	}
	if begin := params[rpc.WorkspaceWriteBeginParams](t, begins[0]); begin.Stage != "begin" || begin.WorkspaceID != w.original.grant.WorkspaceID || begin.Path != "a.txt" || begin.ExpectedRevision != "r1" {
		t.Fatalf("save targeted wrong workspace/path/revision: %+v", begin)
	}
}

func (w *occludedDirtyFiles) duplicateSaveIntents(t *testing.T) {
	t.Helper()
	w.width = 1119
	w.frame()
	w.click("Save changes")
	w.click("Discard changes")
	if got := len(writeStages(t, w.r.daemon, "begin")); got != 1 {
		t.Fatalf("pending save accepted duplicate intent: %d begins", got)
	}
	if !w.p.doc.dirty() || w.p.moving != moveClose {
		t.Fatalf("pending save lost guard: dirty=%v moving=%v", w.p.doc.dirty(), w.p.moving)
	}
}

func (w *occludedDirtyFiles) saveLandsWhileCovered(t *testing.T, release func()) {
	t.Helper()
	w.width = 1120
	w.cover(t)
	w.intact(t)
	release()
	eventually(t, "gated save lands on the daemon", func() bool {
		w.frame()
		return w.server.content("a.txt") == "unsaved draft"
	})
	if w.p.phase != grantOpen || !w.s.DrawerOpen() || len(w.r.daemon.sent(rpc.MethodWorkspaceClose)) != 0 {
		t.Fatalf("save finished while occluded: phase=%v drawerOpen=%v", w.p.phase, w.s.DrawerOpen())
	}
	w.assertCovered(t)
	w.intact(t)
}

func (w *occludedDirtyFiles) finishDeferredSave(t *testing.T) {
	t.Helper()
	w.width = 1119
	w.uncover()
	eventually(t, "deferred save closes drawer once", func() bool {
		w.frame()
		return !w.s.DrawerOpen()
	})
	w.frame()
	w.frame()
	if got := w.server.content("a.txt"); got != "unsaved draft" {
		t.Fatalf("saved content = %q, want %q", got, "unsaved draft")
	}
	if got := len(writeStages(t, w.r.daemon, "begin")); got != 1 {
		t.Fatalf("save began %d times, want 1", got)
	}
	if got := len(writeStages(t, w.r.daemon, "commit")); got != 1 {
		t.Fatalf("save committed %d times, want 1", got)
	}
	assertFilesLeaseReleased(t, w.r, w.p.Files)
	w.assertReleasedOnce(t)
	if w.p.opens != 1 || w.p.doc.dirty() {
		t.Fatalf("save reopened Files or stayed dirty: opens=%d dirty=%v", w.p.opens, w.p.doc.dirty())
	}
}

func TestFilesPendingSaveSurvivesOcclusionAndResize(t *testing.T) {
	w := openOccludedDirtyFiles(t)
	w.guardByDismiss(t)
	release := w.beginGatedSave(t)
	defer release()
	w.duplicateSaveIntents(t)
	w.saveLandsWhileCovered(t, release)
	w.finishDeferredSave(t)
}
