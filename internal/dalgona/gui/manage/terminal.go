//go:build gui

package manage

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"image"
	"image/color"
	"io"
	"strings"

	"gioui.org/font"
	"gioui.org/io/clipboard"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/panel"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/terminal"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	terminalRows   = 24
	pasteLimit     = 1 << 20
	terminalTarget = "the runner's interactive shell: $SHELL or /bin/sh on Unix, %ComSpec% on Windows"
)

var (
	terminalRights = []string{"terminal"}
	keyMap         = map[key.Name]terminal.Key{
		key.NameUpArrow: terminal.KeyUp, key.NameDownArrow: terminal.KeyDown, key.NameRightArrow: terminal.KeyRight, key.NameLeftArrow: terminal.KeyLeft,
		key.NameHome: terminal.KeyHome, key.NameEnd: terminal.KeyEnd, key.NameDeleteForward: terminal.KeyDelete, key.NamePageUp: terminal.KeyPageUp,
		key.NamePageDown: terminal.KeyPageDown, key.NameReturn: terminal.KeyEnter, key.NameEnter: terminal.KeyEnter, key.NameTab: terminal.KeyTab,
		key.NameDeleteBackward: terminal.KeyBackspace, key.NameEscape: terminal.KeyEscape,
		key.NameF1: terminal.KeyF1, key.NameF2: terminal.KeyF2, key.NameF3: terminal.KeyF3, key.NameF4: terminal.KeyF4, key.NameF5: terminal.KeyF5,
		key.NameF6: terminal.KeyF6, key.NameF7: terminal.KeyF7, key.NameF8: terminal.KeyF8, key.NameF9: terminal.KeyF9, key.NameF10: terminal.KeyF10,
		key.NameF11: terminal.KeyF11, key.NameF12: terminal.KeyF12,
	}
	selModes = []struct {
		mode  terminal.SelectionMode
		label string
	}{
		{terminal.SelectCharacters, "characters"},
		{terminal.SelectWords, "words"},
		{terminal.SelectLines, "lines"},
		{terminal.SelectRectangle, "rectangle"},
	}
)

type Terminal struct {
	base
	target      state.ThreadKey
	phase       grantPhase
	lease       lease
	openErr     error
	openBtn     form.Control
	listing     []rpc.TerminalListing
	listBusy    bool
	listErr     error
	listBtn     form.Control
	attach      []form.Control
	startBtn    form.Control
	starting    mutation
	startGen    uint64
	session     *termSession
	rejoin      *rejoinState
	startErr    error
	stopBtn     form.Control
	stopping    mutation
	detachBtn   form.Control
	hideBtn     form.Control
	detaching   bool
	detachErr   error
	newBtn      form.Control
	copyBtn     form.Control
	pasteBtn    form.Control
	search      form.Field
	searchQuery string
	searchFound terminal.SearchResult
	searchAt    int
	findNext    form.Control
	selMode     terminal.SelectionMode
	modePick    []form.Control
	painter     terminal.Painter
	view        terminal.View
	top         int64
	scrollCarry float32
	follow      bool
	sel         *terminal.Selection
	viewport    int
	cell        image.Point
	asked       image.Point
	notice      string
	copied      string
	pasteAsked  bool
	closeAfter  bool
	retried     client.Link
}

type rejoinState struct {
	offset  uint64
	ordinal uint64
	gaps    int
}

func newTerminal(h *Hub) *Terminal {
	t := &Terminal{follow: true, search: form.Field{Policy: pathPolicy}}
	t.init(h)
	return t
}

func (t *Terminal) ActiveSession() bool {
	return t.session != nil
}

func (t *Terminal) TextInputFocused(gtx layout.Context) bool {
	return gtx.Focused(&t.viewport) || fieldFocused(gtx, &t.search)
}

func (t *Terminal) Opened(route shell.Route) {
	t.reopen()
	if route.Thread == t.target {
		return
	}
	if t.session != nil {
		t.notice = messages.ManageStillAttached(t.session.identity.TerminalID, string(t.target.Endpoint))
		return
	}
	t.releaseLease()
	t.detachErr = nil
	t.startGen++
	t.target, t.phase, t.openErr, t.listing, t.listErr, t.startErr, t.notice = route.Thread, grantClosed, nil, nil, nil, nil, ""
	t.scrollCarry = 0
	t.starting.state, t.starting.err = outcomeIdle, nil
	t.stopping.state, t.stopping.err = outcomeIdle, nil
	t.retried = client.Link{}
}

func (t *Terminal) releaseLease() {
	if t.phase == grantOpen {
		t.hub.workspaces.release(t.lease)
	}
	t.phase = grantClosed
}

func (t *Terminal) Layout(gtx layout.Context, host shell.Env) layout.Dimensions {
	env := t.scene(host)
	t.work.settle()
	b := bind(env.View, t.target.Endpoint)
	gate := b.gate(rpc.FeatureTerminal, "interactive terminals")
	t.updateLaunch(gtx, b, gate)
	t.updateSession(gtx, b, env.View)
	if clicked(gtx, &t.hideBtn, false) {
		env.Close()
	}
	if t.closeAfter {
		t.closeAfter = false
		env.Close()
	}
	t.flushClipboard(gtx, env)
	t.flush(env)
	return t.show(gtx, env, page{
		title:   "Terminal",
		context: panel.ThreadContext(env.View, t.target),
		body:    t.body(env, b, gate),
		footer:  t.footer(gate),
		dismiss: func() { t.dismiss(env) },
	})
}

func (t *Terminal) dismiss(env scene) {
	if t.session == nil || env.Docked {
		env.Close()
		return
	}
	t.detachAndClose()
}

func (t *Terminal) footer(gate string) []action {
	if t.session != nil {
		return []action{
			{ctl: &t.detachBtn, label: "Detach and close", kind: chrome.ButtonSecondary, off: t.detaching},
			{ctl: &t.hideBtn, label: "Hide", kind: chrome.ButtonQuiet},
		}
	}
	actions := []action{{
		ctl:   &t.startBtn,
		label: "Start terminal",
		kind:  chrome.ButtonPoint,
		off:   gate != "" || t.phase == grantOpening || t.starting.running(),
	}}
	if t.phase != grantOpen {
		actions = append(actions, action{
			ctl:   &t.openBtn,
			label: "Browse running terminals",
			kind:  chrome.ButtonQuiet,
			off:   gate != "" || t.phase == grantOpening,
		})
	}
	return actions
}

func (t *Terminal) updateLaunch(gtx layout.Context, b binding, gate string) {
	t.launchGrant(gtx, b, gate)
	t.launchList(gtx, b)
	t.launchStart(gtx, b, gate)
	t.launchAttach(gtx, b)
	t.launchReplace(gtx, b)
}

func (t *Terminal) launchGrant(gtx layout.Context, b binding, gate string) {
	if t.phase == grantOpen && b.link != t.lease.link && t.session == nil {
		t.hub.workspaces.release(t.lease)
		t.phase = grantClosed
	}
	if clicked(gtx, &t.openBtn, gate != "" || t.phase == grantOpening || t.phase == grantOpen) {
		t.acquire(b, nil)
	}
}

func (t *Terminal) launchList(gtx layout.Context, b binding) {
	if clicked(gtx, &t.listBtn, t.phase != grantOpen || t.listBusy) {
		t.list(b)
	}
}

func (t *Terminal) launchStart(gtx layout.Context, b binding, gate string) {
	if clicked(gtx, &t.startBtn, gate != "" || t.phase == grantOpening || t.starting.running() || t.session != nil) {
		if t.phase == grantOpen {
			t.open(b)
			return
		}
		t.acquire(b, func() { t.open(b) })
	}
}

func (t *Terminal) launchAttach(gtx layout.Context, b binding) {
	at := pickedControl(gtx, t.attach, len(t.listing))
	if at >= 0 && t.session == nil && !t.starting.running() {
		t.attachTo(b, t.listing[at], "", true)
	}
}

func (t *Terminal) launchReplace(gtx layout.Context, b binding) {
	if clicked(gtx, &t.newBtn, t.session == nil || t.starting.running()) {
		t.replace(b)
	}
}

func (t *Terminal) acquire(b binding, then func()) {
	t.phase, t.openErr = grantOpening, nil
	gen := t.startGen
	t.hub.workspaces.acquire(b, t.target.Thread, terminalRights, func(l lease, err error) {
		t.work.post(func() {
			t.acquired(b, gen, then, l, err)
		})
	})
}

func (t *Terminal) acquired(b binding, gen uint64, then func(), l lease, err error) {
	if t.startGen != gen || t.phase != grantOpening {
		if err == nil {
			t.hub.workspaces.release(l)
		}
		return
	}
	if err != nil {
		t.phase, t.openErr = grantFailed, err
		return
	}
	t.phase, t.lease = grantOpen, l
	if then != nil {
		then()
		return
	}
	t.list(b)
}

func (t *Terminal) list(b binding) {
	t.listBusy, t.listErr = true, nil
	workspace, gen := t.lease.grant.WorkspaceID, t.startGen
	t.work.spawn(func() func() {
		var res rpc.TerminalListResult
		err := t.hub.call(b, metadataDeadline, rpc.MethodTerminalList, rpc.TerminalListParams{WorkspaceID: workspace}, &res)
		return func() {
			if t.startGen != gen {
				return
			}
			t.listBusy, t.listErr = false, err
			if err == nil {
				t.listing = res.Terminals
			}
		}
	})
}

func (t *Terminal) grid() (columns, rows int) {
	columns = terminal.MaxColumns
	if t.cell.X > 0 && t.viewport > 0 {
		columns = t.viewport / t.cell.X
	}
	return max(terminal.MinColumns, min(columns, terminal.MaxColumns)), terminalRows
}

func (t *Terminal) open(b binding) {
	id := t.starting.begin(rpc.MethodTerminalOpen, b, true)
	gen := t.startGen
	columns, rows := t.grid()
	params := rpc.TerminalOpenParams{WorkspaceID: t.lease.grant.WorkspaceID, Columns: columns, Rows: rows, OperationID: id}
	l := t.lease
	t.startErr = nil
	t.work.spawn(func() func() {
		var opened rpc.TerminalOpenedResult
		err := t.hub.call(b, pageDeadline, rpc.MethodTerminalOpen, params, &opened)
		var s *termSession
		if err == nil {
			s, err = startSession(t.hub, b, l, opened, t.hub.deps.Invalidate)
		}
		return func() { t.started(gen, id, s, err) }
	})
}

func (t *Terminal) started(gen uint64, id string, s *termSession, err error) {
	if t.startGen != gen || t.starting.id != id {
		t.discardStale(s)
		return
	}
	t.starting.settle(err)
	t.startErr = err
	if err != nil {
		t.rejoin = nil
		return
	}
	if old := t.session; old != nil && old != s {
		t.work.spawn(func() func() {
			old.stopWorkers()
			return nil
		})
	}
	t.adoptRejoin(s)
	t.detachErr = nil
	t.session, t.follow, t.scrollCarry, t.sel, t.asked, t.stopping.state = s, true, 0, nil, image.Point{}, outcomeIdle
	t.announce(platform.AnnounceCompletion, messages.ManageTerminalAttached(string(t.target.Endpoint)))
}

func (t *Terminal) discardStale(s *termSession) {
	if s == nil {
		return
	}
	go func() { _ = s.detach() }()
}

func (t *Terminal) adoptRejoin(s *termSession) {
	rj := t.rejoin
	t.rejoin = nil
	if rj == nil {
		return
	}
	next, ordinal := s.offsets()
	s.gaps = rj.gaps
	if next > rj.offset || ordinal > rj.ordinal {
		s.gaps++
	}
}

func (t *Terminal) attachTo(b binding, entry rpc.TerminalListing, resume string, hadWriter bool) {
	access := "write"
	if wantReadAccess(entry, resume, hadWriter) {
		access = "read"
	}
	id := t.starting.begin(rpc.MethodTerminalAttach, b, false)
	gen := t.startGen
	params := rpc.TerminalAttachParams{WorkspaceID: t.lease.grant.WorkspaceID, TerminalID: entry.Identity.TerminalID, Access: access, ResumeLease: resume}
	l := t.lease
	t.work.spawn(func() func() {
		var opened rpc.TerminalOpenedResult
		err := t.hub.call(b, pageDeadline, rpc.MethodTerminalAttach, params, &opened)
		var s *termSession
		if err == nil {
			s, err = startSession(t.hub, b, l, opened, t.hub.deps.Invalidate)
		}
		return func() { t.started(gen, id, s, err) }
	})
}

func wantReadAccess(entry rpc.TerminalListing, resume string, hadWriter bool) bool {
	if entry.Status.State == terminalStateExit || entry.Status.State == terminalStateClose {
		return true
	}
	if resume != "" {
		return !hadWriter
	}
	return entry.WriterPresent
}

func (t *Terminal) replace(b binding) {
	old := t.session
	snap := old.snapshot()
	if snap.reading && !snap.uncertain && snap.end == endNone {
		return
	}
	t.session = nil
	t.detaching = true
	t.work.spawn(func() func() {
		err := old.detach()
		return func() {
			t.detaching, t.detachErr = false, err
			t.acquire(b, func() { t.open(b) })
		}
	})
}

func (t *Terminal) updateSession(gtx layout.Context, b binding, v *state.View) {
	s := t.session
	if s == nil {
		return
	}
	t.handleInput(gtx, s)
	snap := s.snapshot()
	if clicked(gtx, &t.stopBtn, t.stopping.running() || snap.status.State != "running" && snap.status.State != "") {
		t.stop(b)
	}
	t.hub.checkOutcome(gtx, &t.work, v, &t.stopping, nil)
	t.hub.checkOutcome(gtx, &t.work, v, &t.starting, func(jsontext.Value) { t.list(b) })
	if clicked(gtx, &t.detachBtn, t.detaching) {
		t.detachAndClose()
	}
	if clicked(gtx, &t.copyBtn, t.sel == nil) {
		t.copied = s.selected(*t.sel)
	}
	if clicked(gtx, &t.pasteBtn, !snap.writer || snap.uncertain) {
		t.pasteAsked = true
	}
	t.updateSearch(gtx, s)
	t.updateMode(gtx)
	t.reattach(b, s, snap)
}

func (t *Terminal) reattach(b binding, s *termSession, snap termSnapshot) {
	if snap.end != endLost || !b.live || b.link == s.b.link || b.link == t.retried || t.starting.running() {
		return
	}
	resume := s.attachment.WriterLease
	hadWriter := resume != ""
	entry := rpc.TerminalListing{Identity: snap.identity, Status: snap.status}
	next, ordinal := s.offsets()
	t.rejoin = &rejoinState{offset: next, ordinal: ordinal, gaps: snap.gaps}
	t.retried = b.link
	t.hub.workspaces.release(s.lease)
	t.phase = grantClosed
	t.acquire(b, func() {
		t.attachTo(b, entry, resume, hadWriter)
	})
}

func (t *Terminal) stop(b binding) {
	s := t.session
	id := t.stopping.begin(rpc.MethodTerminalClose, b, true)
	params := rpc.TerminalCloseParams{TerminalID: s.identity.TerminalID, OperationID: id}
	t.work.spawn(func() func() {
		var res rpc.TerminalCloseResult
		err := t.hub.call(b, pageDeadline, rpc.MethodTerminalClose, params, &res)
		return func() {
			if t.stopping.id != id {
				return
			}
			t.stopping.settle(err)
			if err == nil {
				s.mu.Lock()
				s.status = res.Status
				s.mu.Unlock()
				t.announce(platform.AnnounceCompletion, messages.ManageTerminalStopped(string(t.target.Endpoint)))
			}
		}
	})
}

func (t *Terminal) detachAndClose() {
	s := t.session
	if s == nil || t.detaching {
		return
	}
	t.detaching = true
	t.work.spawn(func() func() {
		err := s.detach()
		return func() {
			t.detaching, t.detachErr = false, err
			if t.session == s {
				t.session = nil
			}
			t.phase = grantClosed
			t.closeAfter = err == nil
			if err == nil {
				t.announce(platform.AnnounceCompletion, "Terminal detached; the process keeps running until it exits or its lease ends")
			} else {
				t.announce(platform.AnnounceFailure, messages.ManageDetachFailed(explain(err)))
			}
		}
	})
}

func (t *Terminal) AttachedSession() (terminalID string, thread state.ThreadKey, ok bool) {
	if t.session == nil {
		return "", state.ThreadKey{}, false
	}
	return t.session.identity.TerminalID, t.target, true
}

func (t *Terminal) CloseSessions() {
	s := t.session
	t.session, t.phase = nil, grantClosed
	if s == nil {
		return
	}
	s.stopWorkers()
	t.work.spawn(func() func() {
		err := s.detach()
		return func() {
			t.detachErr = err
		}
	})
}

func (t *Terminal) flushClipboard(gtx layout.Context, env scene) {
	if t.copied != "" {
		gtx.Execute(clipboard.WriteCmd{Type: "application/text", Data: io.NopCloser(strings.NewReader(t.copied))})
		t.copied = ""
		t.notice = "Copied the selection."
	}
	if t.pasteAsked {
		t.pasteAsked = false
		t.requestPaste(gtx, env)
	}
}

func (t *Terminal) requestPaste(gtx layout.Context, env scene) {
	var reader platform.ClipboardReader
	if env.Clipboard != nil {
		reader = env.Clipboard()
	}
	if reader == nil {
		gtx.Execute(clipboard.ReadCmd{Tag: &t.viewport})
		return
	}
	s := t.session
	t.work.spawn(func() func() {
		ctx, cancel := context.WithTimeout(t.hub.ctx, metadataDeadline)
		content, err := reader.ReadClipboard(ctx, platform.PasteOrdinary)
		cancel()
		if err == nil && (len(content.Image) > 0 || len(content.Files) > 0) {
			err = platform.ErrUnsupportedPaste
		}
		return func() {
			if t.session == s && s != nil {
				t.pasteText(s, content.Text, err)
			}
		}
	})
}

func (t *Terminal) body(env scene, b binding, gate string) []layout.Widget {
	var body []layout.Widget
	if t.notice != "" {
		body = append(body, sayer(env, toneDim, t.notice))
	}
	if t.detachErr != nil {
		body = append(body, sayer(env, toneFailed, messages.ManageDetachFailed(explain(t.detachErr))))
	}
	if t.session != nil {
		return append(body, t.sessionWidgets(env, b)...)
	}
	body = append(body, t.launchInfo(env)...)
	if gate != "" {
		return append(body, sayer(env, toneWarning, gate))
	}
	return append(body, t.launchState(env)...)
}

func (t *Terminal) launchInfo(env scene) []layout.Widget {
	sandbox := "unknown"
	if tv, ok := env.View.Thread(t.target); ok && tv.EffectiveSandbox != "" {
		sandbox = tv.EffectiveSandbox
	}
	return []layout.Widget{
		sayer(env, toneBody, messages.ManageEndpoint(string(t.target.Endpoint))),
		sayer(env, toneBody, "Shell: "+terminalTarget),
		sayer(env, toneCode, messages.ManageWorkspaceRoot(cmp.Or(t.lease.grant.Root, threadCwd(env.View, t.target), "unknown"))),
		sayer(env, toneBody, messages.ManageSandbox(sandbox)),
		sayer(env, toneDim, "Terminal input and output are raw and unmasked; they never enter the transcript."),
	}
}

func (t *Terminal) launchState(env scene) []layout.Widget {
	switch t.phase {
	case grantClosed:
		return []layout.Widget{sayer(env, toneBody, "Starting a terminal asks you to allow workspace terminal access for this thread's runner.")}
	case grantOpening:
		return []layout.Widget{sayer(env, toneDim, "Waiting for your workspace decision…")}
	case grantFailed:
		return []layout.Widget{sayer(env, toneFailed, openFailure(t.openErr))}
	case grantOpen:
	}
	out := []layout.Widget{t.starting.line(env)}
	if t.startErr != nil {
		out = append(out, sayer(env, toneFailed, messages.ManageTerminalStartFailed(explain(t.startErr))))
	}
	out = append(out, buttons(env, action{ctl: &t.listBtn, label: "Refresh running terminals", kind: chrome.ButtonQuiet, off: t.listBusy}))
	if t.listErr != nil {
		out = append(out, sayer(env, toneFailed, messages.ManageTerminalsFailed(explain(t.listErr))))
	}
	t.attach = fitControls(t.attach, len(t.listing))
	for i, entry := range t.listing {
		out = append(out, t.listingRow(env, i, entry))
	}
	return out
}

func (t *Terminal) listingRow(env scene, i int, entry rpc.TerminalListing) layout.Widget {
	access := "write"
	if entry.WriterPresent {
		access = "read only; another attachment is typing"
	}
	label := messages.ManageAttach(entry.Identity.TerminalID)
	return func(gtx layout.Context) layout.Dimensions {
		return stack(gtx, theme.Space1,
			sayer(env, toneBody, messages.ManageTerminalListing(entry.Identity.TerminalID, statusWord(entry.Status), access)),
			buttons(env, action{ctl: &t.attach[i], label: label, kind: chrome.ButtonSecondary, off: t.starting.running()}))
	}
}

func statusWord(s rpc.TerminalStatus) string {
	switch s.State {
	case terminalStateExit:
		if s.ExitCode != nil {
			return messages.ManageExited(*s.ExitCode)
		}
		return "exited without an exit code"
	case terminalStateClose:
		return "closed"
	}
	return "running"
}

func (t *Terminal) sessionWidgets(env scene, b binding) []layout.Widget {
	s := t.session
	snap := s.snapshot()
	out := []layout.Widget{
		sayer(env, toneCode, messages.ManageTerminalSession(snap.identity.TerminalID, cmp.Or(snap.identity.RunnerID, "local"), snap.identity.Root)),
		sayer(env, toneCode, messages.ManageShell(snap.launch.Shell)),
		appliedSandbox(env, snap.launch.Sandbox),
	}
	out = append(out, t.statusLines(env, b, snap)...)
	if t.startErr != nil {
		out = append(out, sayer(env, toneFailed, messages.ManageTerminalStartFailed(explain(t.startErr))))
	}
	out = append(out, func(gtx layout.Context) layout.Dimensions { return t.viewportWidget(gtx, env, s, snap) })
	out = append(out, buttons(env, t.sessionActions(snap)...), t.stopping.line(env))
	out = append(out, t.searchWidgets(env, s)...)
	out = append(out, t.modeWidgets(env))
	return out
}

func appliedSandbox(env scene, mode string) layout.Widget {
	if mode == sandboxOff {
		return sayer(env, toneWarning, "Sandbox: off. Commands in this terminal can change files outside the workspace.")
	}
	return sayer(env, toneBody, "Sandbox: workspace-write. Commands in this terminal can write only inside the workspace and the sandbox's writable roots.")
}

func (t *Terminal) sessionActions(snap termSnapshot) []action {
	actions := []action{
		{ctl: &t.copyBtn, label: "Copy selection", kind: chrome.ButtonQuiet, off: t.sel == nil},
		{ctl: &t.pasteBtn, label: "Paste", kind: chrome.ButtonQuiet, off: !snap.writer || snap.uncertain},
	}
	if snap.status.State == "running" || snap.status.State == "" {
		actions = append(actions, action{ctl: &t.stopBtn, label: "Stop terminal", kind: chrome.ButtonDestructive, off: t.stopping.running()})
	}
	if snap.uncertain || snap.end != endNone || snap.status.State != "running" {
		actions = append(actions, action{ctl: &t.newBtn, label: "New terminal", kind: chrome.ButtonSecondary, off: t.starting.running() || snap.reading && !snap.uncertain})
	}
	return actions
}

func (t *Terminal) statusLines(env scene, b binding, snap termSnapshot) []layout.Widget {
	out := []layout.Widget{sayer(env, statusTone(snap), terminalState(snap, b))}
	out = append(out, t.inputLines(env, snap)...)
	if snap.status.OutputTruncated {
		out = append(out, sayer(env, toneWarning, "Output is truncated: draining stopped before the process's last output arrived."))
	}
	if snap.gaps > 0 {
		out = append(out, sayer(env, toneWarning, messages.ManageOutputGap(snap.gaps)))
	}
	if snap.dropped > 0 {
		out = append(out, sayer(env, toneDim, messages.ManageDroppedRows(snap.dropped)))
	}
	if snap.pending > 0 {
		out = append(out, sayer(env, toneDim, messages.ManagePendingWrites(snap.pending)))
	}
	return out
}

func (t *Terminal) inputLines(env scene, snap termSnapshot) []layout.Widget {
	if snap.uncertain {
		return []layout.Widget{sayer(env, toneWarning, errInputUncertain.Error())}
	}
	if snap.inputErr != nil {
		return []layout.Widget{sayer(env, toneFailed, messages.ManageInputFailed(explain(snap.inputErr)))}
	}
	return nil
}

func (t *Terminal) updateSearch(gtx layout.Context, s *termSession) {
	t.search.Update(gtx, t.frame.RequestDismiss)
	q := t.search.Text()
	if q != t.searchQuery {
		t.searchQuery = q
		t.searchFound, t.searchAt = s.search(q), 0
		if len(t.searchFound.Matches) > 0 {
			t.top, t.follow = t.searchFound.Matches[0].Start.Line, false
		}
	}
	if clicked(gtx, &t.findNext, q == "" || len(t.searchFound.Matches) == 0) {
		t.searchAt = (t.searchAt + 1) % len(t.searchFound.Matches)
		t.top, t.follow = t.searchFound.Matches[t.searchAt].Start.Line, false
	}
}

func (t *Terminal) searchWidgets(env scene, s *termSession) []layout.Widget {
	first, end := s.history()
	matches := len(t.searchFound.Matches)
	return []layout.Widget{
		sayer(env, toneDim, messages.ManageHistory(first, end)),
		func(gtx layout.Context) layout.Dimensions {
			return fieldLayout(gtx, env, &t.search, "Search terminal output")
		},
		buttons(env, action{ctl: &t.findNext, label: messages.FindNext(matches), kind: chrome.ButtonQuiet, off: t.searchQuery == "" || matches == 0}),
	}
}

func (t *Terminal) updateMode(gtx layout.Context) {
	at := pickedControl(gtx, t.modePick, len(selModes))
	if at >= 0 {
		t.selMode = selModes[at].mode
		t.sel = nil
	}
}

func (t *Terminal) modeWidgets(env scene) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		t.modePick = fitControls(t.modePick, len(selModes))
		items := make([]layout.Widget, len(selModes))
		for i, m := range selModes {
			items[i] = func(gtx layout.Context) layout.Dimensions {
				return t.modePick[i].Item(gtx, env.owner.frame.Focusable, env.Env, form.Option{Label: messages.ManageSelectBy(m.label), Selected: t.selMode == m.mode, Content: sayer(env, toneBody, messages.ManageSelectBy(m.label))})
			}
		}
		return stack(gtx, theme.Space2, sayer(env, toneDim, "Selection:"), func(gtx layout.Context) layout.Dimensions { return form.Flow(gtx, theme.Space2, items...) })
	}
}

func statusTone(snap termSnapshot) tone {
	switch snap.end {
	case endFailed, endLost:
		return toneFailed
	case endExpired:
		return toneWarning
	case endNone, endCollected, endReleased:
		return toneBody
	}
	return toneBody
}

func terminalState(snap termSnapshot, b binding) string {
	if text, done := endStateText(snap, b); done {
		return text
	}
	if snap.status.State == terminalStateExit || snap.status.State == terminalStateClose {
		return messages.ManageCollecting(statusWord(snap.status))
	}
	if !snap.writer {
		return "Running · read only"
	}
	return "Running · keys go to the terminal while it has focus"
}

func endStateText(snap termSnapshot, b binding) (string, bool) {
	switch snap.end {
	case endLost:
		return messages.ManageDisconnected(string(b.endpoint)), true
	case endExpired:
		return "Output retention expired; later output is unavailable. Collected output stays here.", true
	case endFailed:
		return messages.ManageReadingStopped(explain(snap.endErr)), true
	case endCollected:
		return messages.ManageCollected(statusWord(snap.status)), true
	case endReleased:
		return "Detached.", true
	case endNone:
		return "", false
	}
	return "", false
}

func (t *Terminal) viewportWidget(gtx layout.Context, env scene, s *termSession, snap termSnapshot) layout.Dimensions {
	p := env.Theme.Palette()
	t.painter = terminal.Painter{Shaper: env.Shaper, Palette: terminalPalette(p), Font: font.Font{Typeface: platform.CodeFace}, TextSize: unit.Sp(theme.SizeSmall)}
	t.viewport = gtx.Constraints.Max.X
	t.top = s.window(&t.view, t.top, snap.rows, t.follow, t.sel)
	call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions { return t.painter.Layout(gtx, &t.view) })
	if snap.columns > 0 && len(t.view.Lines) > 0 {
		t.cell = image.Pt(max(1, dims.Size.X/snap.columns), max(1, dims.Size.Y/len(t.view.Lines)))
	}
	t.resizeTo(s, snap)
	area := clip.Rect{Max: dims.Size}.Push(gtx.Ops)
	semantic.LabelOp(messages.ManageTerminal(snap.identity.TerminalID)).Add(gtx.Ops)
	event.Op(gtx.Ops, &t.viewport)
	call.Add(gtx.Ops)
	area.Pop()
	env.owner.frame.Focusable(&t.viewport)
	t.registerTerminal(gtx, s, snap.identity.TerminalID, dims.Size)
	if gtx.Focused(&t.viewport) {
		chrome.FocusRing(gtx, p.Text, dims.Size, 0)
	}
	return dims
}

func (t *Terminal) registerTerminal(gtx layout.Context, s *termSession, id string, size image.Point) {
	if !access.Enabled(gtx) {
		return
	}
	s.readout().Register(gtx, terminal.OutputRegion{ID: id, Size: size, Tag: &t.viewport, Reveal: func(line int64) {
		t.top, t.follow = line, false
	}})
}

func terminalPalette(p theme.Palette) terminal.Palette {
	return terminal.Palette{
		Foreground: p.Text, Background: p.Canvas, Cursor: p.Text, Selection: p.Tone, Boundary: p.Line,
		ANSI: [16]color.NRGBA{
			p.Canvas, p.FailedText, p.AddedText, p.WarningText, p.Dim, p.AccentText, p.Text, p.Text,
			p.Dim, p.FailedText, p.AddedText, p.WarningText, p.Dim, p.AccentText, p.Text, p.Text,
		},
	}
}

func (t *Terminal) resizeTo(s *termSession, snap termSnapshot) {
	columns, rows := t.grid()
	want := image.Pt(columns, rows)
	if !snap.writer || want == t.asked || want == image.Pt(snap.columns, snap.rows) {
		return
	}
	t.asked = want
	s.resize(columns, rows)
}

func (t *Terminal) pasteText(s *termSession, text string, err error) {
	switch {
	case err != nil:
		t.notice = messages.ManagePasteFailed(err.Error())
	case len(text) > pasteLimit:
		t.notice = "Paste refused: the clipboard holds more than 1 MiB of text."
	default:
		t.input(s, s.encodePaste(text))
	}
}
