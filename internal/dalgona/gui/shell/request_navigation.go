//go:build gui

package shell

import (
	"gioui.org/io/event"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const nextRequestLabel = "Next request"

type requestControl struct {
	shown waitingTarget
	click *widget.Clickable
}

type returnPoint struct {
	thread    state.ThreadKey
	focus     event.Tag
	review    bool
	inspector Route
}

type reviewOwner interface {
	ReviewBusy() bool
	SuspendReview() bool
	ResumeReview(state.ThreadKey)
	ForgetReview()
}

func (s *Shell) location() returnPoint {
	tag := s.switching.focused
	if tag == nil {
		tag = s.restoreTarget()
	}
	return returnPoint{thread: s.open, focus: tag}
}

func (s *Shell) reviewBusy() bool {
	owner, ok := s.parts.Transcript.(reviewOwner)
	return ok && owner.ReviewBusy()
}

func (s *Shell) depart(plan switchPlan) (returnPoint, bool) {
	at := plan.origin
	if plan.returning != nil {
		return at, !s.reviewBusy()
	}
	if plan.request.thread.Thread == "" || !s.transcriptModal() {
		return at, true
	}
	owner, ok := s.parts.Transcript.(reviewOwner)
	if !ok || !owner.SuspendReview() {
		return at, false
	}
	at.review = true
	return at, true
}

func (s *Shell) leaveReview(at returnPoint) {
	if at.review {
		s.parts.Transcript.(reviewOwner).ForgetReview()
	}
}

func (s *Shell) returnFromRequest(parent state.ThreadKey) {
	if s.composing() || s.reviewBusy() {
		return
	}
	at := s.back
	at.thread = parent
	if at.thread == s.open && at.review {
		if s.transcriptModal() {
			return
		}
		s.back = returnPoint{}
		s.restoreAttention(at)
		return
	}
	s.beginSwitch(switchPlan{to: parent, returning: &at})
}

func (s *Shell) restoreReader(thread state.ThreadKey) {
	if reader, ok := s.parts.Transcript.(interface{ RestoreReader(state.ThreadKey) }); ok {
		reader.RestoreReader(thread)
	}
}

func (s *Shell) restoreAttention(at returnPoint) {
	if at.review {
		s.focus.cancelRestore()
		s.parts.Transcript.(reviewOwner).ResumeReview(at.thread)
		return
	}
	s.focus.restore(at.focus)
}

func (s *Shell) focusDecision(target waitingTarget) {
	s.focus.cancelRestore()
	s.dock.Position = layout.Position{}
	if owner, ok := s.parts.Request.(interface {
		FocusRequest(state.RequestKey, client.Link, uint64)
	}); ok && target.request.Request != "" {
		if ep, live := s.view.Endpoint(target.thread.Endpoint); live && ep.Link.Generation == target.generation {
			owner.FocusRequest(target.request, ep.Link, target.arrival)
		}
	}
}

func composing(owner any) bool {
	input, ok := owner.(interface{ Composing() bool })
	return ok && input.Composing()
}

func (s *Shell) composing() bool {
	return composing(s.parts.Composer) || composing(s.parts.Request) ||
		composing(s.parts.Transcript) || s.drawer.open && composing(s.drawer.panel) ||
		s.renaming && s.renameEd.Composing() || s.sidebar.filter != nil && s.sidebar.filter.Composing()
}

func (s *Shell) guardThreadChange() bool {
	if !s.drawer.open {
		return false
	}
	files, ok := s.drawer.panel.(interface{ GuardThreadChange() bool })
	return ok && files.GuardThreadChange()
}

func targetFor(v *state.View, family state.WaitingFamily) waitingTarget {
	if family.Head == nil {
		ep, ok := v.Endpoint(family.Target.Endpoint)
		if !ok {
			return waitingTarget{}
		}
		return waitingTarget{thread: family.Target, generation: ep.Link.Generation}
	}
	if family.Head.Answered {
		return waitingTarget{}
	}
	return waitingTarget{
		thread: family.Target, generation: family.Head.Link.Generation,
		request: family.Head.Key, arrival: family.Head.Arrival,
	}
}

func (target waitingTarget) current(v *state.View) bool {
	for _, family := range v.WaitingFamilies() {
		if family.Target == target.thread {
			return target == targetFor(v, family)
		}
	}
	return false
}

func (s *Shell) nextRequestControlTarget(f frame) waitingTarget {
	next, _ := nextWaiting(f.view, s.open)
	if !s.transcriptModal() && next.thread == s.open && f.request.key == next.request {
		return waitingTarget{}
	}
	return next
}

func (s *Shell) updateRequestControl(gtx layout.Context, f frame) {
	button := &s.nextRequest
	next := s.nextRequestControlTarget(f)
	if button.click != nil {
		clicked := button.click.Clicked(gtx)
		if next == button.shown {
			if clicked && !s.modal() {
				s.jumpNextWaitingEntry(next, "", originEntry(button.click, gtx.Now))
			}
			return
		}
		if clicked || button.click.Pressed() {
			s.notices.transient(waitingMovedText, s.now)
			gtx.Execute(op.InvalidateCmd{})
		}
	}
	*button = requestControl{shown: next}
	if next.thread.Thread != "" {
		button.click = new(widget.Clickable)
	}
}

func (s *Shell) nextRequestButton(gtx layout.Context, f frame) layout.Dimensions {
	c := s.nextRequest
	if c.click == nil || s.modal() {
		return layout.Dimensions{}
	}
	id := paletteTarget{id: "next-request", waiting: c.shown}
	b := button{
		click: c.click, label: nextRequestLabel, id: platform.NodeID(id.activationKey()),
		note: messages.RequestCoverage(f.view.KnownRequests(), f.view.Incomplete()),
	}
	if gtx.Constraints.Max.X <= chrome.Dp(gtx, theme.StatusCompactWidth) {
		b.display, b.still = nextRequestLabel, f.still
		s.focus.drawn(gtx, b.click)
		return compactHeaderButton(gtx, s.shaper, f.palette, b)
	}
	return s.control(gtx, f.palette, b)
}

func (s *Shell) waitingHeader(gtx layout.Context, f frame) layout.Dimensions {
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return s.waitingToolbar(gtx, f) }),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions { return s.stateLine(gtx, f) }),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return s.statusBand(gtx, f, true) }),
			)
		}),
	)
}

func (s *Shell) waitingToolbar(gtx layout.Context, f frame) layout.Dimensions {
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			if back := s.parentThread(f); back.Thread != "" {
				return s.backNavigationBar(gtx, f, back)
			}
			return s.compactSidebarToggle(gtx, f)
		}),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return s.titleText(gtx, f) }),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return s.nextRequestButton(gtx, f) }),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return s.menuButton(gtx, f) }),
	)
}
