//go:build gui

package shell

import (
	"cmp"
	"slices"

	"gioui.org/io/event"
	"gioui.org/layout"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const (
	discardLabel = "Discard follow-ups and open"
	cancelLabel  = "Keep thread"
)

type switchPlan struct {
	to        state.ThreadKey
	child     bool
	request   waitingTarget
	returning *returnPoint
	entry     overlayEntry
	origin    returnPoint
}

type switchAsk struct {
	switchPlan
	count int
}

type pendingSwitch struct {
	from      returnPoint
	to        state.ThreadKey
	back      returnPoint
	returning *returnPoint
	refusal   uint64
	discard   bool
	link      client.Link
}

type switching struct {
	ask     *switchAsk
	pending *pendingSwitch
	discard widget.Clickable
	cancel  widget.Clickable
	focused event.Tag
}

func (w switching) asking() bool { return w.ask != nil }

func (s *Shell) queued(key state.ThreadKey) int {
	if s.view == nil || key.Thread == "" {
		return 0
	}
	return len(s.view.FollowUps(s.draftKey(key)))
}

func (s *Shell) showEntry(key state.ThreadKey, entry overlayEntry) {
	s.beginSwitch(switchPlan{to: key, entry: entry})
}

func (s *Shell) canBeginSwitch(to state.ThreadKey) bool {
	return to != s.open && to.Thread != "" && s.switching.pending == nil && !s.switching.asking()
}

func (s *Shell) beginSwitch(plan switchPlan) {
	if !s.canBeginSwitch(plan.to) {
		return
	}
	if (plan.request.thread.Thread != "" || plan.returning != nil || s.transcriptModal()) && s.guardThreadChange() {
		return
	}
	if plan.origin.thread.Thread == "" {
		plan.origin = s.location()
	}
	ask := switchAsk{switchPlan: plan, count: s.queued(s.open)}
	if ask.count > 0 {
		s.menu.open, s.apps.open, s.band.folderOpen = false, false, false
		s.switching.ask = &ask
		s.focus.request(&s.switching.cancel)
		return
	}
	s.switchTo(ask)
}

func (ask switchAsk) holdsOrigin() bool {
	return ask.count > 0 || ask.returning != nil || ask.requestDetour()
}

func (ask switchAsk) requestDetour() bool {
	return ask.request.thread.Thread != ""
}

func liveSwitchLink(v *state.View, id client.EndpointID) (client.Link, bool) {
	ep, ok := v.Endpoint(id)
	return ep.Link, ok && ep.Live && !ep.Offline
}

func (s *Shell) switchLink(ask switchAsk, wait bool) (client.Link, bool) {
	var link client.Link
	if !wait {
		return link, true
	}
	var ok bool
	link, ok = liveSwitchLink(s.view, ask.to.Endpoint)
	if !ok {
		s.notices.localError("The thread did not open. The current view is unchanged.")
		return link, false
	}
	return link, true
}

func (s *Shell) restoreInspector(route Route) {
	s.drawer.open = true
	if s.drawer.route != route {
		s.drawer.route = route
		s.drawer.lastTab = route.Panel
		s.drawer.panel = s.parts.Panels[route.Panel]
		s.drawer.panel.Opened(route)
	}
}

func (s *Shell) placeSwitch(ask switchAsk, from returnPoint, link client.Link) pendingSwitch {
	suspend := ask.requestDetour() || ask.returning != nil
	if s.drawer.open && suspend {
		from.inspector = s.drawer.route
	}
	move := pendingSwitch{from: from, back: s.back, to: ask.to, refusal: s.openRefusal().ID, discard: ask.count > 0, returning: ask.returning, link: link}
	s.back = returnPoint{}
	if ask.child || ask.request.thread.Thread != "" {
		s.back = from
		s.focus.opener = nil
	}
	s.open = ask.to
	s.menu.open, s.apps.open, s.band.folderOpen = false, false, false
	if suspend {
		s.drawer.open = false
	} else {
		s.syncDrawerThread(ask.to)
	}
	return move
}

func (s *Shell) switchTo(ask switchAsk) {
	wait := ask.holdsOrigin()
	link, ok := s.switchLink(ask, wait)
	if !ok {
		return
	}
	from, allowed := s.depart(ask.switchPlan)
	if !allowed {
		return
	}
	move := s.placeSwitch(ask, from, link)
	if move.returning != nil {
		s.restoreReader(move.to)
	}
	s.submit(state.OpenView{Window: s.window, Thread: ask.to})
	if ask.request.thread.Thread != "" {
		s.focusDecision(ask.request)
	}
	if wait {
		s.switching.pending = &move
		return
	}
	s.finishSwitch(&move)
}

func (s *Shell) commitInspector(move *pendingSwitch) {
	from, to := move.from.inspector, move.returning.inspector
	if to.Panel == "" {
		s.drawer.open = from.Panel != ""
		s.syncDrawerThread(move.to)
		return
	}
	if from.Panel != "" && from.Panel != to.Panel && s.guardDrawerLeave(to) {
		s.drawer.open = true
		return
	}
	s.restoreInspector(to)
}

func (s *Shell) abandonInspector(route Route) {
	if route.Panel == "" || route.Panel == s.back.inspector.Panel || s.drawer.open && s.drawer.route.Panel == route.Panel {
		return
	}
	if guard, ok := s.parts.Panels[route.Panel].(LeaveGuard); ok {
		guard.RequestLeave(Route{})
	}
}

func (s *Shell) finishSwitch(move *pendingSwitch) {
	if move.returning != nil {
		s.commitInspector(move)
		s.restoreAttention(*move.returning)
	} else {
		s.leaveReview(move.back)
		s.abandonInspector(move.back.inspector)
	}
	if move.discard {
		s.submit(state.DiscardFollowUps{Key: s.draftKey(move.from.thread)})
	}
	if move.from.thread.Thread != "" {
		s.submit(state.CloseView{Window: s.window, Thread: move.from.thread})
	}
}

func (s *Shell) openRefusal() state.OpenRefusal {
	if s.view == nil {
		return state.OpenRefusal{}
	}
	for _, w := range s.view.Windows() {
		if w.ID == s.window {
			return w.Refusal
		}
	}
	return state.OpenRefusal{}
}

func opened(tv *state.ThreadView) bool {
	return !tv.Opening && tv.Err == nil && !tv.Missing && (tv.HistoryID != "" || tv.Thread.ID != "")
}

func (s *Shell) waitForDestination(f *frame) bool {
	if !s.focus.restoring || s.focus.opener != nil || f.env.Thread.Thread == "" {
		return false
	}
	switch {
	case s.focus.redirected():
		s.focus.cancelRestore()
	case f.open == nil || f.open.Opening:
		return f.endpoint.Phase == client.PhaseConnected
	case f.open.Err != nil && f.open.HistoryID == "":
		s.focusOpenRecovery()
	}
	return false
}

func (s *Shell) focusOpenRecovery() {
	for _, entry := range s.notices.entries {
		if refresh, ok := entry.reread.(state.Refresh); ok && refresh.Thread == s.open {
			s.focus.opener = &s.notices.controls(entry.id)[entry.actions[0]]
			return
		}
	}
}

func stalled(tv *state.ThreadView) bool {
	return tv != nil && !tv.Opening && tv.Err != nil
}

func (s *Shell) openFailure(f frame, tv *state.ThreadView) string {
	return messages.NoticeOpenFailed(s.openTitle(f), cmp.Or(f.endpoint.Label, string(s.open.Endpoint)), tv.Err)
}

func (s *Shell) clearMissing(f frame) {
	if s.switching.pending != nil {
		return
	}
	tv, ok := f.view.Thread(s.open)
	if !ok || tv.Opening || !tv.Missing {
		return
	}
	f.endpoint = endpointOf(f.view, s.open.Endpoint)
	s.notices.localError(messages.NoticeOpenFailedClosed(s.openTitle(f), cmp.Or(f.endpoint.Label, string(s.open.Endpoint)), tv.Err))
	s.submit(state.CloseView{Window: s.window, Thread: s.open})
	if s.drawer.open && s.drawer.route.Thread == s.open {
		s.requestCloseDrawer()
	}
	at := s.back
	s.leaveReview(at)
	s.open, s.back, s.menu.open = state.ThreadKey{}, returnPoint{}, false
	s.abandonInspector(at.inspector)
}

func (p *pendingSwitch) admitted(v *state.View, window state.WindowID) bool {
	return slices.ContainsFunc(v.Windows(), func(w state.WindowView) bool {
		return w.ID == window && slices.Contains(w.Threads, p.to)
	})
}

func (p *pendingSwitch) connected(v *state.View) bool {
	link, ok := liveSwitchLink(v, p.to.Endpoint)
	return ok && link == p.link
}

func (s *Shell) settleSwitch() {
	p := s.switching.pending
	if p == nil {
		return
	}
	connected := p.connected(s.view)
	if !p.admitted(s.view, s.window) {
		if r := s.openRefusal(); r.ID > p.refusal && r.Thread == p.to {
			s.revertSwitch(p, nil)
			return
		}
		if connected {
			return
		}
	}
	if connected {
		if tv, ok := s.view.Thread(p.to); ok {
			s.settleDestination(p, tv)
			return
		}
	}
	s.abortSwitch(p, nil)
}

func (s *Shell) settleDestination(p *pendingSwitch, tv *state.ThreadView) {
	if tv.Opening && !tv.Offline {
		return
	}
	if tv.Live && !tv.Offline && tv.Link == p.link && opened(tv) {
		s.finishSwitch(p)
		s.switching.pending = nil
		return
	}
	s.abortSwitch(p, tv.Err)
}

func (s *Shell) abortSwitch(p *pendingSwitch, cause error) {
	s.submit(state.CloseView{Window: s.window, Thread: p.to})
	s.revertSwitch(p, cause)
}

func (s *Shell) revertSwitch(p *pendingSwitch, cause error) {
	s.switching.pending = nil
	if s.open == p.to {
		s.open, s.back = p.from.thread, p.back
		switch {
		case p.from.inspector.Panel != "":
			s.restoreInspector(p.from.inspector)
		case p.returning != nil && p.back.inspector.Panel != "":
			s.drawer.open = false
		default:
			s.syncDrawerThread(p.from.thread)
		}
		s.restoreReader(p.from.thread)
		s.restoreAttention(p.from)
	}
	if !p.discard {
		s.notices.localError("The thread did not open. The current view is unchanged.")
		return
	}
	s.notices.localError(messages.NoticeSwitchReverted(cause))
}

func (s *Shell) updateSwitch(gtx layout.Context, escape bool) {
	ask := s.switching.ask
	if ask == nil {
		return
	}
	if s.switching.discard.Clicked(gtx) {
		s.switching.ask = nil
		if ask.request.thread.Thread != "" && !ask.request.current(s.view) {
			s.notices.transient(waitingMovedText, s.now)
			s.focus.restore(ask.origin.focus)
			return
		}
		if ask.count != s.queued(s.open) {
			s.beginSwitch(ask.switchPlan)
			return
		}
		s.switchTo(*ask)
		return
	}
	if s.switching.cancel.Clicked(gtx) || escape {
		s.switching.ask = nil
	}
}

func (s *Shell) switchSpec(f frame) cardSpec {
	ask := s.switching.ask
	target := ask.to.Thread
	if tv, ok := f.view.Thread(ask.to); ok && tv.Thread.ID != "" {
		target = tv.Thread.Title()
	}
	target = f.navigationTitle(ask.to, target)
	body := messages.NoticeSwitchDiscard(s.openTitle(f), ask.count, target)
	return cardSpec{
		title: "Discard queued follow-ups?",
		lines: []string{textinput.Escaped(body)},
		buttons: []button{
			{click: &s.switching.discard, label: discardLabel, variant: destructive},
			{click: &s.switching.cancel, label: cancelLabel, variant: pointed, hue: f.theme.Point(s.open.Thread)},
		},
	}
}
