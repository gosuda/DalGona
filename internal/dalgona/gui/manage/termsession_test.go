//go:build gui

package manage

import (
	"image"
	"strings"
	"testing"
	"time"

	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/terminal"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	expiredLine   = "Output retention expired; later output is unavailable. Collected output stays here."
	truncatedLine = "Output is truncated: draining stopped before the process's last output arrived."
)

const selectMods = key.ModCtrl | key.ModShift

func selectionViewport(t *testing.T, text string) (*Terminal, func(key.Name, key.Modifiers)) {
	t.Helper()
	pty := newPTY()
	pty.out = []byte(text)
	cp := pty.checkpointLocked()
	info, err := checkpointInfo(cp)
	if err != nil {
		t.Fatal(err)
	}
	replica, err := terminal.NewReplica(info, pty.bodies[cp.CheckpointID])
	if err != nil {
		t.Fatal(err)
	}
	s := &termSession{replica: replica, queue: make(chan []byte, unackedInputLimit)}
	s.attachment.WriterLease = pty.lease
	p := &Terminal{session: s, follow: true}
	var router input.Router
	gtx := layout.Context{Ops: new(op.Ops), Source: router.Source()}
	frame := func() {
		gtx.Reset()
		p.handleInput(gtx, s)
		p.top = s.window(&p.view, p.top, ptyRows, p.follow, p.sel)
		event.Op(gtx.Ops, &p.viewport)
		router.Frame(gtx.Ops)
	}
	frame()
	gtx.Execute(key.FocusCmd{Tag: &p.viewport})
	frame()
	return p, func(name key.Name, mods key.Modifiers) {
		router.Queue(key.Event{Name: name, Modifiers: mods, State: key.Press}, key.Event{Name: name, Modifiers: mods, State: key.Release})
		frame()
	}
}

func TestKeyboardSelectionCopiesWholeCellsAcrossWrapWithoutWriting(t *testing.T) {
	p, press := selectionViewport(t, strings.Repeat(".", ptyColumns-3)+"a界b\r")
	press(key.NameLeftArrow, selectMods)
	press("C", selectMods)
	if p.copied != "界b" || p.sel.Head != (terminal.Point{Column: ptyColumns - 2}) {
		t.Fatalf("left across wrap: %q, selection %+v", p.copied, p.sel)
	}
	press(key.NameLeftArrow, selectMods)
	press("C", selectMods)
	if p.copied != "a界b" {
		t.Fatalf("left over wide glyph: %q", p.copied)
	}
	press(key.NameRightArrow, selectMods)
	press(key.NameRightArrow, selectMods)
	press("C", selectMods)
	if p.copied != "b" || len(p.session.queue) != 0 {
		t.Fatalf("return to anchor: %q, queued %d writes", p.copied, len(p.session.queue))
	}
}

func TestKeyboardSelectionRevealsHeadAndClampsHistory(t *testing.T) {
	p, press := selectionViewport(t, "first\r\n"+strings.Repeat("x\r\n", ptyRows)+"last\r")
	for range ptyRows + 3 {
		press(key.NameUpArrow, selectMods)
	}
	if p.top != 0 || p.sel == nil || p.sel.Head.Line != 0 || p.follow {
		t.Fatalf("history start: top %d, selection %+v, follow %v", p.top, p.sel, p.follow)
	}
	press(key.NameEnd, selectMods)
	if p.sel.Head.Column != ptyColumns-1 {
		t.Fatalf("End: %+v", p.sel)
	}
	press(key.NameHome, selectMods)
	press("C", selectMods)
	if p.copied != "first\n"+strings.Repeat("x\n", ptyRows)+"l" {
		t.Fatalf("history copy: %q", p.copied)
	}
	returnSelectionToHistoryEnd(t, p, press)
}

func returnSelectionToHistoryEnd(t *testing.T, p *Terminal, press func(key.Name, key.Modifiers)) {
	t.Helper()
	for range ptyRows + 3 {
		press(key.NameDownArrow, selectMods)
	}
	if p.top != 2 || p.sel.Head != p.sel.Anchor || len(p.session.queue) != 0 {
		t.Fatalf("history end: top %d, selection %+v, writes %d", p.top, p.sel, len(p.session.queue))
	}
}

func TestKeyboardSelectionExtendsPointerModeAndPreservesPTYBytes(t *testing.T) {
	p, press := selectionViewport(t, "one two three")
	p.selMode = terminal.SelectWords
	p.selectAt(layout.Context{Source: new(input.Router).Source()}, terminal.Point{Column: 1}, pointer.Press)
	p.selectAt(layout.Context{}, terminal.Point{Column: 3}, pointer.Drag)
	p.selectAt(layout.Context{}, terminal.Point{}, pointer.Release)
	press(key.NameRightArrow, selectMods)
	press("C", selectMods)
	if p.copied != "one two" {
		t.Fatalf("extended word copy: %q", p.copied)
	}
	press(key.NameUpArrow, key.ModShift)
	press(key.NameEnd, selectMods|key.ModAlt)
	press(key.NameReturn, 0)
	press(key.NameEscape, 0)
	press(key.NameTab, 0)
	press(key.NameTab, key.ModShift)
	var got strings.Builder
	for len(p.session.queue) != 0 {
		got.Write(<-p.session.queue)
	}
	if got.String() != "\x1b[1;2A\x1b[1;8F\r\x1b\t\x1b[Z" {
		t.Fatalf("PTY bytes: %q", got.String())
	}
}

func TestKeyboardSelectionUsesFirstVisibleCellWhenCursorHidden(t *testing.T) {
	p, press := selectionViewport(t, "old\r\nabc"+strings.Repeat("\r\n", ptyRows-1)+"\x1b[?25l")
	press(key.NameLeftArrow, selectMods)
	press(key.NameRightArrow, selectMods)
	press(key.NameRightArrow, selectMods)
	press("C", selectMods)
	if p.copied != "ab" || p.sel.Anchor != (terminal.Point{Line: 1}) || len(p.session.queue) != 0 {
		t.Fatalf("hidden cursor: %q, selection %+v", p.copied, p.sel)
	}
}

func TestTerminalBreakpointKeepsOutstandingReadAndWriterUntilDetach(t *testing.T) {
	r, p, pty := terminalRig(t)
	gate := r.daemon.gate(rpc.MethodTerminalRead)
	s := r.startTerminal(p)
	waitSent(t, r.daemon, rpc.MethodTerminalRead, 1)
	window := newDockedDrawerShell(r)
	window.Adopt(remoteThread)
	window.OpenDrawer("terminal")
	width := 1119
	frame := func() {
		r.now = r.now.Add(16 * time.Millisecond)
		gtx := layout.Context{
			Ops: new(op.Ops), Now: r.now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(width, 900)), Source: r.router.Source(),
		}
		window.Layout(gtx, shell.Frame{Theme: theme.Night, View: r.owner.View(), Still: true})
		r.router.Frame(gtx.Ops)
		r.nodes = r.router.AppendSemantics(nil)
	}
	press := func(name key.Name, mods key.Modifiers) {
		r.router.Queue(key.Event{Name: name, Modifiers: mods, State: key.Press}, key.Event{Name: name, Modifiers: mods, State: key.Release})
		frame()
		frame()
	}
	focus := func() {
		t.Helper()
		node, ok := r.find(messages.ManageTerminal("term-1"))
		if !ok {
			t.Fatalf("no viewport at %d: %s", width, r.labels())
		}
		r.press(node.Desc.Bounds)
		frame()
		frame()
		if !r.focused(&p.viewport) {
			t.Fatalf("viewport click did not focus at %d", width)
		}
	}
	frame()
	frame()
	focus()
	var writes []string
	for _, width = range []int{1119, 1120, 1121, 1120, 1119} {
		frame()
		frame()
		press(key.NameEscape, 0)
		if !window.DrawerOpen() || !r.focused(&p.viewport) || p.session != s {
			t.Fatalf("focused Escape lost terminal at %d: open=%v focused=%v", width, window.DrawerOpen(), r.focused(&p.viewport))
		}
		writes = append(writes, "\x1b")
		r.awaitWrites(pty, writes...)
	}
	press(key.NameTab, key.ModCtrl)
	if !r.focused(p.pasteBtn.Tag()) {
		t.Fatal("Ctrl+Tab did not leave the viewport for Paste")
	}
	r.press(r.button("Hide").Desc.Bounds)
	frame()
	frame()
	requireHiddenTerminalReader(t, r, p, s, window.DrawerOpen())
	window.OpenDrawer("terminal")
	frame()
	frame()
	focus()
	press(key.NameReturn, 0)
	r.awaitWrites(pty, append(writes, "\r")...)
	requireOriginalTerminalRead(t, r, p, s)
	pty.emit("after reflow\r\n")
	close(gate)
	eventually(t, "original reader receives output", func() bool { return len(s.search("after reflow").Matches) == 1 })
	frame()
	r.press(r.button("Detach and close").Desc.Bounds)
	frame()
	p.work.running.Wait()
	frame()
	frame()
	waitSent(t, r.daemon, rpc.MethodWorkspaceClose, 1)
	requireDetachedTerminal(t, p, s, window.DrawerOpen())
	requireDetachedTerminalCounts(t, r, len(writes)+1)
	pty.check(t)
}

func requireHiddenTerminalReader(t *testing.T, r *rig, p *Terminal, s *termSession, drawerOpen bool) {
	t.Helper()
	if drawerOpen || p.session != s || !s.snapshot().reading {
		t.Fatal("Hide did not collapse the drawer with its reader intact")
	}
	wantInterests(t, r, 1)
}

func requireOriginalTerminalRead(t *testing.T, r *rig, p *Terminal, s *termSession) {
	t.Helper()
	reads := r.daemon.sent(rpc.MethodTerminalRead)
	if len(reads) != 1 || params[rpc.TerminalReadParams](t, reads[0]).AttachmentID != "att-1" || p.session != s {
		t.Fatalf("reflow or Hide replaced the outstanding read: %d calls", len(reads))
	}
}

func requireDetachedTerminal(t *testing.T, p *Terminal, s *termSession, drawerOpen bool) {
	t.Helper()
	if drawerOpen || p.ActiveSession() || s.snapshot().end != endReleased {
		t.Fatal("explicit Detach left the drawer or terminal active")
	}
}

func requireDetachedTerminalCounts(t *testing.T, r *rig, writeCount int) {
	t.Helper()
	for method, want := range map[string]int{
		rpc.MethodTerminalOpen: 1, rpc.MethodTerminalAttach: 0, rpc.MethodTerminalDetach: 1,
		rpc.MethodTerminalClose: 0, rpc.MethodWorkspaceClose: 1, rpc.MethodTerminalWrite: writeCount,
	} {
		if got := len(r.daemon.sent(method)); got != want {
			t.Fatalf("%s sent %d times, want %d", method, got, want)
		}
	}
}

func secondWindowTerminal(t *testing.T, r *rig) *Terminal {
	t.Helper()
	p := newTerminal(r.hub)
	t.Cleanup(func() {
		if s := p.session; s != nil {
			s.stopReading()
			<-s.readerDone
		}
	})
	p.Opened(shell.Route{Panel: "terminal", Thread: remoteThread})
	r.frame(p)
	r.openWorkspace(p, &p.work, "Browse running terminals", func() bool { return p.phase == grantOpen })
	return p
}

func wantInterests(t *testing.T, r *rig, want int) {
	t.Helper()
	rec, ok := r.hub.workspaces.remoteRecord()
	if !ok || rec.closing || rec.interests != want {
		t.Fatalf("workspace record %+v present=%v, want %d open interests", rec, ok, want)
	}
}

func TestTerminalExpiryReleasesItsWorkspaceInterestOnce(t *testing.T) {
	r, p, pty := terminalRig(t)
	other := secondWindowTerminal(t, r)
	pty.emit("motd\r\n$ ")
	r.frame(p)
	s := r.startTerminal(p)
	r.frame(other)
	kept := r.startTerminal(other)
	wantInterests(t, r, 2)
	expired := s.attachment.AttachmentID
	r.daemon.onAt(remoteEndpoint, rpc.MethodTerminalRead, func(c call) (any, error) {
		if params[rpc.TerminalReadParams](t, c).AttachmentID == expired {
			return nil, rpc.NativeKind(rpc.ErrorExpired)
		}
		return pty.read(c)
	})
	eventually(t, "the first terminal's retention expires", func() bool { return s.snapshot().end == endExpired })
	r.frame(p)
	r.mustShow(expiredLine)
	if n := len(s.search("motd").Matches); n != 1 {
		t.Fatalf("expiry kept %d matches of the collected output, want 1", n)
	}
	wantInterests(t, r, 1)
	r.click(p, "Detach and close")
	r.settle(p, &p.work)
	waitSent(t, r.daemon, rpc.MethodTerminalDetach, 1)
	wantInterests(t, r, 1)
	if n := len(r.daemon.sent(rpc.MethodWorkspaceClose)); n != 0 || !kept.snapshot().reading {
		t.Fatalf("the expired terminal closed the shared workspace %d times or stopped the other window's terminal", n)
	}
	r.frame(other)
	r.click(other, "Detach and close")
	r.settle(other, &other.work)
	waitSent(t, r.daemon, rpc.MethodWorkspaceClose, 1)
	pty.check(t)
}

func TestTerminalReportsATruncatedDrainAndExpiredRetention(t *testing.T) {
	r, p, pty := terminalRig(t)
	s := r.startTerminal(p)
	r.mustHide(truncatedLine)
	r.mustHide(expiredLine)
	pty.mu.Lock()
	pty.status.OutputTruncated, pty.status.OutputExpiresAt = true, "2000-01-01T00:00:00.000Z"
	pty.out = append(pty.out, "partial"...)
	pty.mu.Unlock()
	eventually(t, "the retention deadline passes", func() bool { return s.snapshot().end == endExpired })
	r.frame(p)
	r.mustShow(truncatedLine)
	r.mustShow(expiredLine)
	if n := len(s.search("partial").Matches); n != 1 {
		t.Fatalf("expiry kept %d matches of the collected output, want 1", n)
	}
	waitSent(t, r.daemon, rpc.MethodWorkspaceClose, 1)
	r.click(p, "Detach and close")
	r.settle(p, &p.work)
	waitSent(t, r.daemon, rpc.MethodTerminalDetach, 1)
	if n := len(r.daemon.sent(rpc.MethodWorkspaceClose)); n != 1 {
		t.Fatalf("workspace/close sent %d times for one expired terminal, want 1", n)
	}
	pty.check(t)
}

func TestTerminalDetachRunsOnceUnderOverlappingDismissals(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		err                   error
		end                   termEnd
		closed, confirmations int
	}{
		{"success", nil, endReleased, 2, 1},
		{"unavailable", rpc.NativeKind(rpc.ErrorUnavailable), endFailed, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, p, pty := terminalRig(t)
			s := r.startTerminal(p)
			checkPassiveTerminalHide(t, r, p, s)
			if tc.err != nil {
				r.daemon.onAt(remoteEndpoint, rpc.MethodTerminalDetach, func(call) (any, error) {
					return nil, tc.err
				})
			}
			dismissDuringDetach(t, r, p)
			if r.closed != tc.closed || s.snapshot().end != tc.end || p.ActiveSession() {
				t.Fatalf("closed=%d end=%v active=%v, want %d, %v and no local attachment", r.closed, s.snapshot().end, p.ActiveSession(), tc.closed, tc.end)
			}
			if (p.detachErr == nil) != (tc.err == nil) || detachedAnnouncements(r) != tc.confirmations {
				t.Fatalf("detach error=%v, confirmations=%d, want error=%v and %d confirmations", p.detachErr, detachedAnnouncements(r), tc.err, tc.confirmations)
			}
			pty.check(t)
		})
	}
}

func checkPassiveTerminalHide(t *testing.T, r *rig, p *Terminal, s *termSession) {
	t.Helper()
	r.click(p, "Hide")
	if p.session != s || !s.snapshot().reading || len(r.daemon.sent(rpc.MethodTerminalDetach)) != 0 {
		t.Fatal("Hide changed the attachment or stopped its reader")
	}
}

func dismissDuringDetach(t *testing.T, r *rig, p *Terminal) {
	t.Helper()
	gate := r.daemon.gate(rpc.MethodTerminalDetach)
	r.click(p, "Detach and close")
	waitSent(t, r.daemon, rpc.MethodTerminalDetach, 1)
	r.focus(p, &p.detachBtn)
	r.key(p, key.NameEscape, 0)
	r.key(p, key.NameEscape, 0)
	p.CloseSessions()
	close(gate)
	r.settle(p, &p.work)
	r.frame(p)
	waitSent(t, r.daemon, rpc.MethodWorkspaceClose, 1)
	for method, want := range map[string]int{
		rpc.MethodTerminalDetach: 1, rpc.MethodWorkspaceClose: 1, rpc.MethodTerminalClose: 0,
	} {
		if got := len(r.daemon.sent(method)); got != want {
			t.Fatalf("%s sent %d times, want %d", method, got, want)
		}
	}
}

func detachedAnnouncements(r *rig) int {
	announcements := 0
	for _, a := range r.announced {
		if strings.Contains(a.Text, "Terminal detached") {
			announcements++
		}
	}
	return announcements
}
