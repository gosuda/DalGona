//go:build gui

package shell

import (
	"cmp"
	"fmt"
	"image"
	"maps"
	"slices"
	"time"

	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	noticeAutoDismiss = 4 * time.Second
	errorsLabel       = "Errors"
	statusLabel       = "Status"
	openThreadAct     = "Open thread"
)

type noticeAction uint8

const (
	actDismiss noticeAction = iota
	actRetry
	actReconnect
	actCheck
	actRestore
	actOpen
	actReread
	actionCount
)

var actionLabels = [actionCount]string{
	actDismiss:   "Dismiss",
	actRetry:     "Retry",
	actReconnect: "Reconnect",
	actCheck:     "Check",
	actRestore:   "Restore message",
	actOpen:      openThreadAct,
	actReread:    retryLabel,
}

type noticeEntry struct {
	id       string
	text     string
	failure  bool
	actions  []noticeAction
	notice   uint64
	op       string
	endpoint client.EndpointID
	waiting  waitingTarget
	reread   state.Intent
	local    uint64
}

type localNotice struct {
	id      uint64
	text    string
	failure bool
	expires time.Time
}

type noticeStack struct {
	locals     []localNotice
	serial     uint64
	dismissed  map[string]bool
	clicks     map[string]*[actionCount]widget.Clickable
	announced  map[string]platform.Announcement
	arrived    map[string]uint64
	entries    []noticeEntry
	dismissing string
}

func newNoticeStack() noticeStack {
	return noticeStack{
		dismissed: map[string]bool{},
		clicks:    map[string]*[actionCount]widget.Clickable{},
		announced: map[string]platform.Announcement{},
		arrived:   map[string]uint64{},
	}
}

func (n *noticeStack) localError(text string) {
	n.addLocal(text, true, time.Time{})
}

func (n *noticeStack) transient(text string, now time.Time) {
	expires := time.Time{}
	if !now.IsZero() {
		expires = now.Add(noticeAutoDismiss)
	}
	n.addLocal(text, false, expires)
}

func (n *noticeStack) addLocal(text string, failure bool, expires time.Time) {
	for i := range n.locals {
		if n.locals[i].text == text {
			n.locals[i].expires = expires
		}
	}
	n.serial++
	entry := localNotice{id: n.serial, text: text, failure: failure, expires: expires}
	n.locals = state.AppendNotice(n.locals, entry, func(l localNotice) string { return l.text })
}

func (n *noticeStack) prune(now time.Time, s *Shell, v *state.View) {
	emptyStale := v.Incomplete() || len(v.WaitingFamilies()) != 0
	if emptyStale && s.channels.status == noWaitingText {
		s.channels.status = ""
	}
	n.locals = slices.DeleteFunc(n.locals, func(l localNotice) bool {
		return emptyStale && l.text == noWaitingText || !l.expires.IsZero() && !now.Before(l.expires)
	})
}

func (n *noticeStack) nextExpiry() time.Time {
	var soonest time.Time
	for _, l := range n.locals {
		if !l.expires.IsZero() && (soonest.IsZero() || l.expires.Before(soonest)) {
			soonest = l.expires
		}
	}
	return soonest
}

func (s *Shell) buildNotices(f frame) []noticeEntry {
	var out []noticeEntry
	out = append(out, waitingEntry(s, f)...)
	out = append(out, s.openFailureEntry(f)...)
	out = append(out, s.olderFailureEntry(f)...)
	out = append(out, connectionEntries(f.view, s.notices.dismissed)...)
	out = append(out, mutationEntries(f.view, s.window)...)
	for _, n := range f.view.Notices() {
		out = append(out, noticeEntry{id: fmt.Sprintf("notice:%d", n.ID), text: n.Text, failure: n.Tone == state.NoticeError, actions: []noticeAction{actDismiss}, notice: n.ID})
	}
	for _, l := range s.notices.locals {
		out = append(out, noticeEntry{id: fmt.Sprintf("local:%d", l.id), text: l.text, failure: l.failure, actions: []noticeAction{actDismiss}, local: l.id})
	}
	present := s.notices.byArrival(out)
	for i := range present {
		present[i].text = textinput.Escaped(present[i].text)
	}
	return present
}

func (n *noticeStack) byArrival(entries []noticeEntry) []noticeEntry {
	present := make(map[string]bool, len(entries))
	for _, e := range entries {
		present[e.id] = true
		if _, ok := n.arrived[e.id]; !ok {
			n.serial++
			n.arrived[e.id] = n.serial
		}
	}
	maps.DeleteFunc(n.arrived, func(id string, _ uint64) bool { return !present[id] })
	slices.SortStableFunc(entries, func(a, b noticeEntry) int { return cmp.Compare(n.arrived[a.id], n.arrived[b.id]) })
	return entries
}

func boundNotices(entries []noticeEntry) []noticeEntry {
	kept := make([]noticeEntry, 0, min(len(entries), state.NoticeLimit))
	for _, e := range slices.Backward(entries) {
		if slices.ContainsFunc(kept, func(k noticeEntry) bool { return k.text == e.text }) {
			continue
		}
		kept = append(kept, e)
		if len(kept) == state.NoticeLimit {
			break
		}
	}
	slices.Reverse(kept)
	return kept
}

func waitingEntry(s *Shell, f frame) []noticeEntry {
	families := f.view.WaitingFamilies()
	var first *state.WaitingFamily
	count := 0
	for i := range families {
		family := &families[i]
		if family.Head == nil {
			break
		}
		if f.view.InBranch(s.open, family.Head.Key.Thread) || family.Head.Answered || !family.Head.Actionable {
			continue
		}
		if first == nil {
			first = family
		}
		count += family.ActionableCount
	}
	if first == nil {
		return nil
	}
	ep, _ := f.view.Endpoint(first.Target.Endpoint)
	text := messages.NoticeWaiting(count, threadName(f.view, first.Target), cmp.Or(ep.Label, string(ep.ID)))
	head := first.Head
	id := fmt.Sprintf("waiting:%q:%q:%d:%q:%q:%d", first.Target.Endpoint, first.Target.Thread,
		head.Link.Generation, head.Key.Thread.Thread, head.Key.Request, head.Arrival)
	return []noticeEntry{{
		id: id, text: text, actions: []noticeAction{actOpen},
		waiting: waitingTarget{thread: first.Target, generation: head.Link.Generation, request: head.Key, arrival: head.Arrival},
	}}
}

func (s *Shell) openFailureEntry(f frame) []noticeEntry {
	if !stalled(f.open) {
		return nil
	}
	retry := liveOrReconnect(f.endpoint.Phase == client.PhaseConnected, actReread)
	return []noticeEntry{{id: fmt.Sprintf("open:%s:%s", s.open.Endpoint, s.open.Thread), text: s.openFailure(f, f.open), failure: true, actions: []noticeAction{retry}, endpoint: s.open.Endpoint, reread: state.Refresh{Thread: s.open}}}
}

func (s *Shell) olderFailureEntry(f frame) []noticeEntry {
	if f.open == nil || f.open.OlderErr == nil || stalled(f.open) {
		return nil
	}
	retry := liveOrReconnect(f.endpoint.Phase == client.PhaseConnected, actReread)
	text := messages.NoticeOlderFailed(s.openTitle(f), cmp.Or(f.endpoint.Label, string(s.open.Endpoint)), fmt.Sprint(f.open.OlderErr))
	return []noticeEntry{{id: fmt.Sprintf("older:%s:%s", s.open.Endpoint, s.open.Thread), text: text, failure: true, actions: []noticeAction{retry}, endpoint: s.open.Endpoint, reread: state.LoadOlder{Thread: s.open}}}
}

func connectionEntries(v *state.View, dismissed map[string]bool) []noticeEntry {
	var out []noticeEntry
	for _, ep := range v.Endpoints() {
		text, ok := connectionText(ep)
		id := fmt.Sprintf("connection:%s:%d:%d", ep.ID, ep.Link.Generation, ep.Phase)
		if !ok || dismissed[id] {
			continue
		}
		e := noticeEntry{id: id, text: text, failure: true, endpoint: ep.ID}
		if reconnectable(ep.Phase) {
			e.actions = append(e.actions, actReconnect)
		}
		e.actions = append(e.actions, actDismiss)
		out = append(out, e)
	}
	return out
}

func connectionText(ep state.EndpointView) (string, bool) {
	label := cmp.Or(ep.Label, string(ep.ID))
	switch ep.Phase {
	case client.PhaseOffline:
		return messages.NoticeOffline(label), true
	case client.PhaseFailed:
		return messages.NoticeConnectFailed(label, ep.Err), true
	case client.PhaseIncompatible:
		return messages.NoticeIncompatible(label, ep.Err), true
	case client.PhaseIdle, client.PhaseConnecting, client.PhaseConnected, client.PhaseReconnecting:
		return "", false
	}
	return "", false
}

var mutationActions = map[string]string{
	"turn/start":     "send the message",
	"turn/steer":     "steer the turn",
	"turn/interrupt": "interrupt the turn",
}

func mutationEntries(v *state.View, window state.WindowID) []noticeEntry {
	var out []noticeEntry
	for _, mu := range v.Mutations() {
		if mu.Key.Window != window {
			continue
		}
		ep := endpointOf(v, mu.Key.Endpoint)
		if e, ok := mutationEntry(mu, ep); ok {
			out = append(out, e)
		}
	}
	return out
}

func mutationEntry(mu state.MutationView, ep state.EndpointView) (noticeEntry, bool) {
	action := cmp.Or(mutationActions[mu.Method], mu.Method)
	label := cmp.Or(ep.Label, string(ep.ID))
	live := ep.Phase == client.PhaseConnected
	e := noticeEntry{id: fmt.Sprintf("op:%s", mu.OperationID), op: mu.OperationID, endpoint: mu.Key.Endpoint, failure: true}
	switch mu.State {
	case state.MutationFailed:
		if mu.Method == "turn/interrupt" {
			e.text = messages.InterruptFailed(fmt.Sprint(mu.Err))
		} else {
			e.text = messages.NoticeMutationFailed(action, label, fmt.Sprint(mu.Err))
		}
		e.actions = append(e.actions, liveOrReconnect(live, actRetry))
	case state.MutationUnknown:
		e.text, e.actions = unknownEntry(mu, action, label, live)
	case state.MutationReconciling:
		e.text, e.failure = messages.NoticeChecking(action, label), false
		return e, true
	case state.MutationWaiting:
		if live {
			return e, false
		}
		e.text, e.failure = messages.NoticeWaitingForConnection(label, action), false
		e.actions = append(e.actions, actReconnect)
	case state.MutationDispatched:
		return e, false
	default:
		return e, false
	}
	e.actions = appendRestoreAction(e.actions, mu)
	e.actions = append(e.actions, actDismiss)
	return e, true
}

func appendRestoreAction(actions []noticeAction, mu state.MutationView) []noticeAction {
	if mu.State != state.MutationUnknown && (mu.Payload.Text != "" || len(mu.Payload.Attachments) > 0) {
		return append(actions, actRestore)
	}
	return actions
}

func unknownEntry(mu state.MutationView, action, label string, live bool) (string, []noticeAction) {
	text := messages.Unconfirmed{Endpoint: label, Action: action}
	if !mu.Receipt {
		return text.CheckThread(), nil
	}
	return text.CheckReceipt(), []noticeAction{liveOrReconnect(live, actCheck)}
}

func liveOrReconnect(live bool, action noticeAction) noticeAction {
	if live {
		return action
	}
	return actReconnect
}

func (n *noticeStack) controls(id string) *[actionCount]widget.Clickable {
	c, ok := n.clicks[id]
	if !ok {
		c = new([actionCount]widget.Clickable)
		n.clicks[id] = c
	}
	return c
}

func (n *noticeStack) update(gtx layout.Context, s *Shell, f frame) {
	n.prune(gtx.Now, s, f.view)
	present := s.buildNotices(f)
	n.entries = boundNotices(present)
	n.settleDismissal()
	live := map[string]bool{}
	for _, e := range n.entries {
		live[e.id] = true
		c := n.controls(e.id)
		for _, a := range e.actions {
			if c[a].Clicked(gtx) {
				s.act(e, a, originEntry(&c[a], gtx.Now))
			}
		}
	}
	n.retireControls(gtx, live)
	for _, e := range present {
		n.announce(s, e)
	}
	maps.DeleteFunc(n.announced, func(id string, _ platform.Announcement) bool {
		_, ok := n.arrived[id]
		return !ok
	})
	n.discardRetired(s)
}

func (n *noticeStack) settleDismissal() {
	if n.dismissing == "" {
		return
	}
	for _, e := range n.entries {
		if e.id == n.dismissing && slices.Contains(e.actions, actDismiss) {
			return
		}
	}
	n.dismissing = ""
}

func (n *noticeStack) retireControls(gtx layout.Context, live map[string]bool) {
	for id, buttons := range n.clicks {
		if live[id] {
			continue
		}
		if open := &buttons[actOpen]; open.Clicked(gtx) || open.Pressed() {
			n.transient(waitingMovedText, gtx.Now)
			gtx.Execute(op.InvalidateCmd{})
		}
		delete(n.clicks, id)
	}
}

func (e noticeEntry) announcementKind() platform.AnnouncementKind {
	switch {
	case e.failure:
		return platform.AnnounceFailure
	case slices.Contains(e.actions, actOpen):
		return platform.AnnounceDecision
	default:
		return platform.AnnounceProgress
	}
}

func (n *noticeStack) shown(text string) bool {
	return slices.ContainsFunc(n.entries, func(k noticeEntry) bool { return k.text == text })
}

func (n *noticeStack) discardRetired(s *Shell) {
	id := s.channels.pendingNotice
	if id == "" {
		return
	}
	if pending, live := n.announced[id]; live && n.shown(pending.Text) {
		return
	}
	delete(n.announced, id)
	n.discardPending(s)
}

func (n *noticeStack) discardPending(s *Shell) {
	s.channels.announcer.DiscardProgress()
	s.channels.pendingNotice = ""
}

func (n *noticeStack) announce(s *Shell, e noticeEntry) {
	message := platform.Announcement{Kind: e.announcementKind(), Text: e.text}
	if n.announced[e.id] == message || e.id == n.dismissing {
		return
	}
	if message.Kind == platform.AnnounceProgress && !n.shown(e.text) {
		return
	}
	s.announce(message)
	n.announced[e.id] = message
	if !s.channels.announcer.Due().IsZero() {
		s.channels.pendingNotice = e.id
	}
}

func (s *Shell) act(e noticeEntry, a noticeAction, entry overlayEntry) {
	switch a {
	case actRetry:
		s.submit(state.Retry{OperationID: e.op})
	case actReread:
		s.submit(e.reread)
	case actReconnect:
		s.submit(state.Connect{Endpoint: e.endpoint})
	case actCheck:
		s.submit(state.Check{OperationID: e.op})
	case actRestore:
		s.submit(state.Restore{OperationID: e.op})
		s.focus.request(s.restoreTarget())
	case actOpen:
		s.jumpNextWaitingEntry(e.waiting, "", entry)
	case actDismiss:
		s.dismiss(e)
	case actionCount:
		return
	}
}

func (n *noticeStack) dismissLocal(e noticeEntry) {
	n.locals = slices.DeleteFunc(n.locals, func(l localNotice) bool { return l.id <= e.local && textinput.Escaped(l.text) == e.text })
}

func (s *Shell) dismiss(e noticeEntry) {
	if e.id == s.channels.pendingNotice && e.id != "" {
		s.notices.discardPending(s)
	}
	if e.notice != 0 || e.op != "" {
		s.notices.dismissing = e.id
	}
	switch {
	case e.notice != 0:
		s.submit(state.DismissNotice{ID: e.notice})
	case e.op != "":
		s.submit(state.Dismiss{OperationID: e.op})
	case e.local != 0:
		s.notices.dismissLocal(e)
	default:
		s.notices.dismissed[e.id] = true
	}
	s.focus.request(s.restoreTarget())
}

type noticeBand struct {
	call   op.CallOp
	size   image.Point
	region access.LiveRegion
	label  string
}

func (n *noticeStack) measure(gtx layout.Context, s *Shell, f frame, role platform.Role) noticeBand {
	node := platform.SemanticNode{ID: "status-channel", Name: statusLabel, Role: role}
	if role == platform.RoleAlert {
		node.ID, node.Name = "alert-channel", errorsLabel
	}
	region := access.ReserveLiveRegion(gtx, node)
	gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, 0)
	var children []layout.FlexChild
	for _, e := range n.entries {
		if e.failure == (role == platform.RoleAlert) {
			children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions { return n.row(gtx, s, f, e) }))
		}
	}
	call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
	})
	return noticeBand{call: call, size: image.Pt(gtx.Constraints.Max.X, max(dims.Size.Y, 1)), region: region, label: node.Name}
}

func (b noticeBand) place(gtx layout.Context, at image.Point, latest string) {
	defer op.Offset(at).Push(gtx.Ops).Pop()
	bounds := image.Rectangle{Max: b.size}
	defer clip.Rect(bounds).Push(gtx.Ops).Pop()
	label := b.label
	if latest != "" {
		label = messages.NoticeChannel(label, latest)
	}
	semantic.LabelOp(label).Add(gtx.Ops)
	b.call.Add(gtx.Ops)
	b.region.Place(gtx, bounds, latest)
}

func (n *noticeStack) row(gtx layout.Context, s *Shell, f frame, e noticeEntry) layout.Dimensions {
	p := f.palette
	st := chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeSmall, Leading: theme.LeadingCode, Tracking: theme.TrackingBody, Color: p.Text}
	edge := p.Line
	if e.failure {
		st.Color = p.FailedText
		edge = p.FailedText
	}
	c := n.controls(e.id)
	items := []layout.Widget{func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Max.X = min(gtx.Constraints.Max.X, chrome.Dp(gtx, theme.TranscriptMaxWidth))
		return chrome.DrawText(gtx, s.shaper, st, e.text)
	}}
	for _, a := range e.actions {
		items = append(items, func(gtx layout.Context) layout.Dimensions {
			return s.control(gtx, p, button{click: &c[a], label: actionLabels[a]})
		})
	}
	outer := layout.Inset{Bottom: logical(theme.Space2)}
	return outer.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
			pad := layout.Inset{Top: logical(theme.Space2), Bottom: logical(theme.Space2), Left: logical(theme.Space3), Right: logical(theme.Space3)}
			return pad.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return wrapRow(gtx, theme.Space3, items...)
			})
		})
		size := image.Pt(gtx.Constraints.Max.X, dims.Size.Y)
		box := image.Rectangle{Max: size}
		radius := chrome.Dp(gtx, theme.RadiusControl)
		chrome.FillRRect(gtx, p.Surface, box, radius)
		chrome.StrokeRRect(gtx, edge, box, radius, chrome.Dp(gtx, theme.BorderWidth))
		call.Add(gtx.Ops)
		return layout.Dimensions{Size: size}
	})
}
