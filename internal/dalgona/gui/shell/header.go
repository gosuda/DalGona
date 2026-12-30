//go:build gui

package shell

import (
	"cmp"
	"image"
	"slices"
	"strconv"
	"strings"
	"time"

	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/editor"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
	"github.com/gosuda/dalgona/internal/uilanguage"
)

const (
	menuLabel     = "Thread actions"
	renameRoute   = "rename"
	archiveRoute  = "archive"
	archivedRoute = "archived"
)

var menuEntries = [...]struct{ label, route string }{
	{"Rename", renameRoute},
	{"Archive", archiveRoute},
	{"Archived threads", archivedRoute},
	{"Status", statusRoute},
	{"Inspect", changesRoute},
}

type threadMenu struct {
	toggle    widget.Clickable
	items     [len(menuEntries)]widget.Clickable
	list      layout.List
	title     widget.Selectable
	titleDown bool
	open      bool
}

type menu struct {
	items  []button
	list   *layout.List
	bounds image.Rectangle
}

func (f frame) navigationTitle(key state.ThreadKey, fallback string) string {
	for _, t := range f.view.Navigation(key.Endpoint) {
		if t.ID == key.Thread {
			return t.Title()
		}
	}
	return fallback
}

func (s *Shell) openTitle(f frame) string {
	if f.open != nil && f.open.Thread.ID != "" {
		return f.open.Thread.Title()
	}
	return f.navigationTitle(s.open, s.open.Thread)
}

func (s *Shell) headerTag(f frame) (Tag, bool) {
	if f.open == nil || f.open.Opening {
		return Tag{}, false
	}
	if stalled(f.open) {
		return Tag{Word: uilanguage.Failed}, true
	}
	t := threadTag(f.open, f.endpoint.Phase)
	t.Point = t.Word == uilanguage.Working && !s.anyModal() && !f.env.Deciding
	return t, true
}

func (s *Shell) requestShowing() bool {
	return s.parts.Request != nil && s.parts.Request.Showing()
}

func (s *Shell) WindowTitle(fr Frame) string {
	if s.open.Thread == "" {
		return "dalgona"
	}
	f := s.prepare(fr)
	t, ok := s.headerTag(f)
	if !ok {
		return messages.StatusWindowTitle(textinput.Escaped(s.openTitle(f)))
	}
	return messages.StatusTaggedWindowTitle(textinput.Escaped(s.openTitle(f)), t.Name())
}

func (s *Shell) updateHeader(gtx layout.Context, f frame) {
	if parent := s.parentThread(f); pressed(gtx, &s.backTo, false) && parent.Thread != "" {
		s.returnFromRequest(parent)
	}
	s.updateHeaderMenu(gtx, f)
	s.updateInlineRename(gtx, f)
	if s.open.Thread != "" && f.open != nil {
		queued := len(f.view.FollowUps(s.draftKey(s.open)))
		s.band.update(gtx, s, statusValues(f.view, f.open, queued), func(route string, opener *widget.Clickable) {
			s.openPanel(Route{Panel: route, Thread: s.open}, opener)
		})
	}
	s.updateArchived(gtx)
}

func (s *Shell) updateHeaderMenu(gtx layout.Context, f frame) {
	if s.menu.toggle.Clicked(gtx) {
		s.menu.open, s.apps.open, s.band.folderOpen = !s.menu.open, false, false
		if s.menu.open {
			first := 0
			if f.endpoint.Phase != client.PhaseConnected {
				first = 1
			}
			s.focus.request(&s.menu.items[first])
		}
	}
	for i := range s.menu.items {
		if s.menu.items[i].Clicked(gtx) && (menuEntries[i].route != renameRoute || f.endpoint.Phase == client.PhaseConnected) {
			s.menu.open = false
			s.openPanelEntry(Route{Panel: menuEntries[i].route, Thread: s.open}, &s.menu.toggle, originEntry(&s.menu.items[i], gtx.Now))
		}
	}
}

func (s *Shell) renameFocused(gtx layout.Context) bool {
	return s.renaming && s.renameEd != nil && gtx.Focused(s.renameEd.Tag())
}

func (s *Shell) startInlineRename(f frame) {
	if s.open.Thread == "" || f.endpoint.Phase != client.PhaseConnected {
		return
	}
	if s.renameEd == nil {
		source := platform.NewEditorInput()
		ed, err := editor.New(textinput.Policy{
			Lines: textinput.SingleLine,
			Limit: textinput.Limit{Unit: textinput.Bytes, Max: filterByteLimit},
		}, textinput.Draft{}, source)
		if err != nil {
			return
		}
		s.renameEd, s.renameInput = ed, source
	}
	full := s.openTitle(f)
	_ = s.renameEd.SetDraft(textinput.Draft{Text: full, Selection: textinput.Range{Start: 0, End: len(full)}})
	s.renaming = true
	s.renameFor = s.open
	s.focus.request(s.renameEd.Tag())
}

func (s *Shell) updateInlineRename(gtx layout.Context, f frame) {
	if s.renaming && (s.renameFor != s.open || f.endpoint.Phase != client.PhaseConnected) {
		s.renaming = false
	}
	if !s.renaming && s.titleRenameClicked(gtx) {
		s.startInlineRename(f)
		return
	}
	if !s.renaming || s.renameEd == nil {
		return
	}
	s.renameInput.Clipboard, s.renameInput.Wake = s.clipboard, s.wake
	s.drainRenameEditor(gtx)
}

func (s *Shell) titleRenameClicked(gtx layout.Context) bool {
	s.menu.title.Update(gtx)
	pointerClick := s.menu.titleDown
	clicked := false
	for {
		_, ok := s.titleBtn.Update(gtx)
		if !ok {
			break
		}
		if !clicked {
			pointerClick = pointerClick || titlePointerClick(s.titleBtn.History(), gtx.Now)
		}
		clicked = true
	}
	s.menu.titleDown = s.titleBtn.Pressed()
	if !clicked {
		return false
	}
	if pointerClick && s.menu.title.SelectionLen() != 0 {
		return false
	}
	return true
}

func titlePointerClick(history []widget.Press, now time.Time) bool {
	for _, press := range history {
		if !press.Cancelled && !press.End.IsZero() && press.End.Equal(now) {
			return true
		}
	}
	return false
}

func (s *Shell) drainRenameEditor(gtx layout.Context) {
	for {
		ev, ok := s.renameEd.Update(gtx)
		if !ok {
			return
		}
		switch ev.Kind {
		case editor.Cancel:
			s.renaming = false
			s.focus.request(s.restoreTarget())
			return
		case editor.Submit:
			s.commitInlineRename()
			return
		case editor.Change, editor.Key, editor.Rejected:
		}
	}
}

func (s *Shell) commitInlineRename() {
	name := strings.TrimSpace(s.renameEd.Draft().Text)
	s.renaming = false
	s.focus.request(s.restoreTarget())
	if name == "" || s.open.Thread == "" {
		return
	}
	s.renameSeq++
	id := state.CallID("shell-rename-" + strconv.FormatUint(s.renameSeq, 10))
	s.submit(state.Call{ID: id, Endpoint: s.open.Endpoint, Method: "thread/name/set", Params: rpc.ThreadNameSetParams{ThreadID: s.open.Thread, Name: name}})
	s.submit(state.Refresh{Thread: s.open})
	s.notices.transient(messages.StatusRenamed(name), s.now)
}

func readEscape(gtx layout.Context) bool {
	pressed := false
	for {
		e, ok := gtx.Event(key.Filter{Name: key.NameEscape})
		if !ok {
			return pressed
		}
		if k, isKey := e.(key.Event); isKey && k.State == key.Press {
			pressed = true
		}
	}
}

func (s *Shell) header(gtx layout.Context, f frame) layout.Dimensions {
	if s.open.Thread == "" {
		return s.emptyTopBar(gtx, f)
	}
	width := gtx.Constraints.Max.X
	compact := width <= chrome.Dp(gtx, theme.StatusCompactWidth) || width < gtx.Sp(unit.Sp(theme.StatusCompactWidth))
	block, inline := logical(theme.Space1), logical(theme.Space2)
	if !compact {
		inline = logical(theme.Space4)
	}
	if compact && gtx.Metric.PxPerSp > gtx.Metric.PxPerDp {
		block = 0
		inline = logical(theme.Space1)
	}
	return chrome.FrostedBar(gtx, chrome.BarStyle{Theme: f.theme, Edge: chrome.BarBottom, Opaque: f.opaque}, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return layout.Inset{Top: block, Bottom: block, Left: inline, Right: inline}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			if compact {
				return s.headerContent(gtx, f, true)
			}
			return layout.N.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				guide := max(chrome.Dp(gtx, theme.TranscriptMaxWidth), gtx.Sp(unit.Sp(theme.TranscriptMaxWidth)))
				gtx.Constraints.Max.X = min(gtx.Constraints.Max.X, guide)
				gtx.Constraints.Min.X = gtx.Constraints.Max.X
				return s.headerContent(gtx, f, false)
			})
		})
	})
}

func (s *Shell) headerContent(gtx layout.Context, f frame, compact bool) layout.Dimensions {
	if f.env.Deciding && gtx.Constraints.Max.Y <= chrome.Dp(gtx, theme.RequestToolbarHeight) {
		return s.requestHeader(gtx, f)
	}
	if s.nextRequest.click != nil && gtx.Constraints.Max.X <= chrome.Dp(gtx, theme.StatusCompactWidth) {
		return s.waitingHeader(gtx, f)
	}
	if s.tightLiveHeader(gtx, f) {
		return s.liveHeader(gtx, f)
	}
	band := func(gtx layout.Context) layout.Dimensions {
		return s.statusBand(gtx, f, compact)
	}
	title := func(gtx layout.Context) layout.Dimensions { return s.titleRow(gtx, f, compact) }
	if compact {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(title),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if !splitState(gtx) {
					return band(gtx)
				}
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx, layout.Rigid(func(gtx layout.Context) layout.Dimensions { return s.stateLine(gtx, f) }), layout.Flexed(1, band))
			}),
		)
	}
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Flexed(1, title),
				layout.Rigid(layout.Spacer{Width: logical(theme.Space4)}.Layout),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					gtx.Constraints.Max.X = max(chrome.Dp(gtx, theme.BandMinWidth), gtx.Constraints.Max.X-chrome.Dp(gtx, theme.TitleBasis))
					return band(gtx)
				}),
			)
		}),
		layout.Rigid(layout.Spacer{Width: logical(theme.Space2)}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return s.drawerToggleButton(gtx, f.palette) }),
	)
}

func (s *Shell) tightLiveHeader(gtx layout.Context, f frame) bool {
	if gtx.Metric.PxPerSp <= gtx.Metric.PxPerDp || gtx.Constraints.Max.X > gtx.Sp(unit.Sp(16*theme.SizeCaption)) {
		return false
	}
	tag, ok := s.headerTag(f)
	return ok && tag.Word == uilanguage.Working
}

func (s *Shell) liveHeader(gtx layout.Context, f frame) layout.Dimensions {
	values := bandValues{model: textinput.Escaped(cmp.Or(f.open.Model, f.open.Thread.Model)), live: f.open.Live, modelDisplay: "Model"}
	model := func(gtx layout.Context) layout.Dimensions {
		s.focus.drawn(gtx, &s.band.model)
		return s.band.modelButton(gtx, s.shaper, f.theme, s.still, values)
	}
	live := func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.X = 0
		return s.stateLineContent(gtx, f, tagDraw{compact: true})
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return s.titleRow(gtx, f, true) }),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx, layout.Flexed(1, live), layout.Rigid(model))
		}),
	)
}

func (s *Shell) headerStatus(f frame) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		if f.open == nil || f.open.Opening {
			return layout.Dimensions{}
		}
		candy, word := CandyStatusFor(f.open)
		s.focus.drawn(gtx, &s.band.items[bandStatus])
		return s.band.layoutBandButton(gtx, s.shaper, f.theme, bandItem{id: bandStatus, label: messages.StatusLabel(word), count: word, display: "Status", candy: candy}, false)
	}
}

func (s *Shell) requestHeader(gtx layout.Context, f frame) layout.Dimensions {
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			if s.needsSidebarToggle() {
				return s.compactSidebarToggle(gtx, f)
			}
			return layout.Dimensions{}
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			if parent := s.parentThread(f); parent.Thread != "" {
				return s.backNavigationBar(gtx, f, parent)
			}
			return layout.Dimensions{}
		}),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return s.titleText(gtx, f) }),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			if s.nextRequest.click != nil {
				return s.nextRequestButton(gtx, f)
			}
			return s.headerStatus(f)(gtx)
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return s.menuButton(gtx, f) }),
	)
}

func (s *Shell) statusBand(gtx layout.Context, f frame, compact bool) layout.Dimensions {
	if f.open == nil || f.open.Opening {
		return layout.Dimensions{}
	}
	queued := len(f.view.FollowUps(s.draftKey(s.open)))
	gtx.Constraints.Min.X = 0
	return s.band.layout(gtx, s, f.theme, statusValues(f.view, f.open, queued), compact)
}

func splitState(gtx layout.Context) bool {
	return gtx.Constraints.Max.X <= chrome.Dp(gtx, theme.WindowMinWidth) || gtx.Metric.PxPerSp > gtx.Metric.PxPerDp
}

func (s *Shell) titleNavigation(f frame, gap unit.Dp) []layout.FlexChild {
	var children []layout.FlexChild
	if s.needsSidebarToggle() {
		sidebar := func(gtx layout.Context) layout.Dimensions { return s.sidebarToggleButton(gtx, f.palette) }
		if gap == 0 {
			sidebar = func(gtx layout.Context) layout.Dimensions { return s.compactSidebarToggle(gtx, f) }
		}
		children = append(children,
			layout.Rigid(sidebar),
			layout.Rigid(layout.Spacer{Width: gap}.Layout),
		)
	}
	if parent := s.parentThread(f); parent.Thread != "" {
		children = append(children,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return s.backNavigationBar(gtx, f, parent) }),
			layout.Rigid(layout.Spacer{Width: gap}.Layout),
		)
	}
	return children
}

func (s *Shell) titleRow(gtx layout.Context, f frame, compact bool) layout.Dimensions {
	tight := compact && s.tightLiveHeader(gtx, f)
	compactSplit := compact && splitState(gtx)
	gap := logical(theme.Space2)
	if compactSplit {
		gap = 0
	}
	children := s.titleNavigation(f, gap)
	children = append(children, layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
		dims := s.titleText(gtx, f)
		dims.Size = gtx.Constraints.Constrain(dims.Size)
		return dims
	}))
	stateRow := layout.Rigid(func(gtx layout.Context) layout.Dimensions { return s.stateLine(gtx, f) })
	if !compactSplit {
		children = append(children, stateRow)
	}
	if tight {
		space := layout.Rigid(layout.Spacer{Width: logical(theme.Space2)}.Layout)
		children = append(children, space, layout.Rigid(s.headerStatus(f)), space)
	}
	if compact && (!tight || s.terminalActive()) {
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions { return s.drawerToggleButton(gtx, f.palette) }))
	}
	children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions { return s.nextRequestButton(gtx, f) }))
	children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions { return s.menuButton(gtx, f) }))
	return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx, children...)
}

func (s *Shell) backNavigationBar(gtx layout.Context, f frame, parent state.ThreadKey) layout.Dimensions {
	return s.control(gtx, f.palette, button{
		click:   &s.backTo,
		label:   messages.StatusBackTo(textinput.Escaped(s.backTitle(f, parent))),
		display: "←",
		id:      "thread-back-parent",
	})
}

func (s *Shell) parentThread(f frame) state.ThreadKey {
	if s.open.Thread == "" {
		return state.ThreadKey{}
	}
	if s.back.thread.Thread != "" && (s.back.review || s.back.thread != s.open) {
		return s.back.thread
	}
	if id := declaredParentID(f, s.open); id != "" && id != s.open.Thread {
		return state.ThreadKey{Endpoint: s.open.Endpoint, Thread: id}
	}
	if parent, ok := findParentByChildren(f.view, s.open); ok {
		return parent
	}
	return state.ThreadKey{}
}

func declaredParentID(f frame, open state.ThreadKey) string {
	if f.open != nil && f.open.Thread.ParentThreadID != "" {
		return f.open.Thread.ParentThreadID
	}
	if sum, ok := f.view.Summary(open); ok {
		return sum.ParentThreadID
	}
	return ""
}

func findParentByChildren(v *state.View, child state.ThreadKey) (state.ThreadKey, bool) {
	hasChild := func(c state.Child) bool { return c.Thread == child }
	for _, key := range v.Threads() {
		if key.Endpoint != child.Endpoint || key == child {
			continue
		}
		if tv, ok := v.Thread(key); ok && slices.ContainsFunc(tv.Children, hasChild) {
			return key, true
		}
	}
	return state.ThreadKey{}, false
}

func (s *Shell) backTitle(f frame, parent state.ThreadKey) string {
	if tv, ok := f.view.Thread(parent); ok && tv.Thread.ID != "" {
		return tv.Thread.Title()
	}
	if sum, ok := f.view.Summary(parent); ok {
		return sum.Title()
	}
	return f.navigationTitle(parent, cmp.Or(parent.Thread, "parent thread"))
}

func (s *Shell) titleText(gtx layout.Context, f frame) layout.Dimensions {
	if s.renaming && s.renameEd != nil {
		return s.inlineRenameField(gtx, f.palette)
	}
	p := f.palette
	full := textinput.Escaped(s.openTitle(f))
	st := chrome.TextStyle{
		Face: platform.TitleFace, Weight: theme.WeightControl, Size: theme.SizeHeading,
		Leading: theme.LeadingQuestion, Tracking: theme.TrackingTitle, Color: p.Text, MaxLines: 1,
	}
	if gtx.Metric.PxPerSp > gtx.Metric.PxPerDp {
		st.Size, st.Leading = theme.SizeSmall, theme.LeadingTight
	}
	if s.tightLiveHeader(gtx, f) {
		st.Size = theme.SizeCaption
	}
	tipText := full
	if f.endpoint.Phase == client.PhaseConnected {
		tipText = messages.StatusRenameHint(full)
	}
	return s.titleTip.Layout(gtx, chrome.TooltipSpec{
		Shaper: s.shaper, Palette: p, Text: tipText, Hovered: s.titleBtn.Hovered(), Focused: gtx.Focused(&s.titleBtn),
	}, func(gtx layout.Context) layout.Dimensions {
		return s.titleBtn.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return s.layoutHeaderTitleButton(gtx, f, st, full)
		})
	})
}

func (s *Shell) layoutHeaderTitleButton(gtx layout.Context, f frame, st chrome.TextStyle, full string) layout.Dimensions {
	p := f.palette
	canRename := f.endpoint.Phase == client.PhaseConnected
	padX, padY := chrome.Dp(gtx, theme.Space1), chrome.Dp(gtx, theme.Space1)/2
	inner := gtx
	inner.Constraints.Min = image.Point{}
	inner.Constraints.Max.X = max(0, gtx.Constraints.Max.X-2*padX)
	call, dims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
		title := &s.menu.title
		title.MaxLines = 1
		if title.Text() != full {
			title.SetText(full)
		}
		return title.Layout(gtx, s.shaper, font(st.Face, st.Weight), unit.Sp(st.Size), chrome.Material(gtx, p.Text), chrome.Material(gtx, p.Tone))
	})
	size := dims.Size.Add(image.Pt(2*padX, 2*padY))
	box := image.Rectangle{Max: size}
	if canRename && s.titleBtn.Hovered() {
		chrome.RowHover(gtx, p, box, chrome.Dp(gtx, theme.RadiusControl), false)
	}
	if canRename {
		chrome.Cursor(gtx, box, pointer.CursorPointer)
	}
	defer clip.Rect(box).Push(gtx.Ops).Pop()
	semantic.LabelOp(full).Add(gtx.Ops)
	chrome.Place(gtx, image.Pt(padX, padY), call)
	if canRename {
		access.Add(gtx, box, platform.SemanticNode{
			ID: "thread-title-rename", Role: platform.RoleButton, Name: messages.StatusRename(full), Action: "activate",
		}, access.Actions{Click: &s.titleBtn})
	}
	return layout.Dimensions{Size: size}
}

func (s *Shell) inlineRenameField(gtx layout.Context, p theme.Palette) layout.Dimensions {
	padX, padY := chrome.Dp(gtx, theme.Space2), chrome.Dp(gtx, theme.Space1)
	inner := gtx
	inner.Constraints = layout.Constraints{
		Min: image.Pt(max(0, gtx.Constraints.Max.X-2*padX), 0),
		Max: image.Pt(max(0, gtx.Constraints.Max.X-2*padX), gtx.Constraints.Max.Y),
	}
	call, edDims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
		return s.renameEd.Layout(gtx, editor.Style{
			Shaper:    s.shaper,
			Font:      font(platform.TitleFace, theme.WeightControl),
			Size:      unit.Sp(theme.SizeHeading),
			Text:      chrome.Material(gtx, p.Text),
			Selection: chrome.Material(gtx, p.Tone),
		})
	})
	size := image.Pt(gtx.Constraints.Max.X, max(chrome.Dp(gtx, theme.ControlHeight), edDims.Size.Y+2*padY))
	box := image.Rectangle{Max: size}
	radius := chrome.Dp(gtx, theme.RadiusControl)
	chrome.FillRRect(gtx, p.Surface, box, radius)
	chrome.StrokeRRect(gtx, p.Strong, box, radius, chrome.Dp(gtx, theme.BorderWidth))
	chrome.Place(gtx, image.Pt(padX, (size.Y-edDims.Size.Y)/2), call)
	access.Add(gtx, box, platform.SemanticNode{
		ID: "rename-thread-inline", Role: platform.RoleTextField, Name: "Rename thread", Action: "edit",
	}, access.Actions{Editor: s.renameEd})
	return layout.Dimensions{Size: size}
}

func (s *Shell) stateLine(gtx layout.Context, f frame) layout.Dimensions {
	gtx.Constraints.Max.X = min(gtx.Constraints.Max.X/2, chrome.Dp(gtx, theme.TitleBasis))
	return s.stateLineContent(gtx, f, tagDraw{})
}

func (s *Shell) stateLineContent(gtx layout.Context, f frame, a tagDraw) layout.Dimensions {
	p := f.palette
	items := []layout.Widget{}
	if t, ok := s.headerTag(f); ok {
		items = append(items, func(gtx layout.Context) layout.Dimensions {
			a.shaper, a.name, a.hue = s.shaper, f.theme, f.theme.Point(s.open.Thread)
			a.tag, a.still, a.inactive = t, f.still, f.inactive
			return drawTag(gtx, a)
		})
	}
	if line := endpointLine(f); line != "" {
		st := chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeSmall, Leading: theme.LeadingCode, Tracking: theme.TrackingBody, Color: phaseColor(p, f.endpoint.Phase), MaxLines: 1}
		items = append(items, func(gtx layout.Context) layout.Dimensions { return chrome.DrawText(gtx, s.shaper, st, line) })
	}
	return row(gtx, theme.Space1, items...)
}

func endpointLine(f frame) string {
	label := cmp.Or(f.endpoint.Label, string(f.endpoint.ID))
	if f.endpoint.Phase != client.PhaseConnected {
		return messages.StatusEndpoint(label, state.PhaseName(f.endpoint.Phase))
	}
	if len(f.view.Endpoints()) > 1 {
		return label
	}
	return ""
}

func (s *Shell) compactSidebarToggle(gtx layout.Context, f frame) layout.Dimensions {
	click := &s.sidebar.toggle
	s.focus.drawn(gtx, click)
	tip := messages.StatusShowSidebar(shortcutText("Mod+B"))
	return s.sidebar.toggleTip.Layout(gtx, chrome.TooltipSpec{Shaper: s.shaper, Palette: f.palette, Text: tip, Hovered: click.Hovered(), Focused: gtx.Focused(click)}, func(gtx layout.Context) layout.Dimensions {
		return compactHeaderButton(gtx, s.shaper, f.palette, button{click: click, label: sidebarToggleLabel, display: "☰", still: f.still})
	})
}

func compactHeaderButton(gtx layout.Context, shaper *text.Shaper, p theme.Palette, b button) layout.Dimensions {
	dims := chrome.Clickable(gtx, b.click, p.Text, chrome.Dp(gtx, theme.RadiusControl), func(gtx layout.Context) layout.Dimensions {
		semantic.Button.Add(gtx.Ops)
		semantic.LabelOp(b.label).Add(gtx.Ops)
		semantic.EnabledOp(!b.off()).Add(gtx.Ops)
		if b.note != "" {
			semantic.DescriptionOp(b.note).Add(gtx.Ops)
		}
		return chrome.TextButtonFace(gtx, shaper, chrome.TextButton{Click: b.click, Label: b.display, Kind: b.variant.chromeKind(), Disabled: b.off(), Still: b.still, Palette: p, Size: theme.SizeCaption, Height: theme.TargetMin, Inline: theme.Space1, MinWidth: chrome.Dp(gtx, theme.TargetMin)})
	})
	access.Add(gtx, image.Rectangle{Max: dims.Size}, b.semantic(), access.Actions{Click: b.click})
	return dims
}

func (s *Shell) menuButton(gtx layout.Context, f frame) layout.Dimensions {
	toggle := button{click: &s.menu.toggle, label: menuLabel, display: "…", id: "thread-commands", expandable: true, expanded: s.menu.open}
	if !s.menu.open {
		return s.dropdown(gtx, f, toggle, menu{})
	}
	items := make([]button, len(menuEntries))
	for i, e := range menuEntries {
		items[i] = button{click: &s.menu.items[i], label: e.label, role: platform.RoleMenuItem}
		if e.route == renameRoute && f.endpoint.Phase != client.PhaseConnected {
			items[i].reason = state.PhaseName(f.endpoint.Phase)
		}
	}
	return s.dropdown(gtx, f, toggle, menu{items: items, list: &s.menu.list, bounds: image.Rect(-chrome.Dp(gtx, theme.TitleBasis), 0, chrome.Dp(gtx, theme.ControlHeight), s.apps.window.Y-chrome.Dp(gtx, theme.HeaderCompactMaxHeight))})
}

func (s *Shell) dropdown(gtx layout.Context, f frame, toggle button, m menu) layout.Dimensions {
	var dims layout.Dimensions
	if toggle.click == &s.menu.toggle && s.tightLiveHeader(gtx, f) {
		s.focus.drawn(gtx, toggle.click)
		toggle.still = f.still
		dims = compactHeaderButton(gtx, s.shaper, f.palette, toggle)
	} else {
		dims = s.control(gtx, f.palette, toggle)
	}
	if len(m.items) == 0 || s.anyModal() {
		return dims
	}
	card := op.Record(gtx.Ops)
	func() {
		defer op.Offset(image.Pt(0, dims.Size.Y+chrome.Dp(gtx, theme.Space1))).Push(gtx.Ops).Pop()
		s.menuCard(gtx, f, m)
	}()
	op.Defer(gtx.Ops, card.Stop())
	return dims
}

func (s *Shell) menuCard(gtx layout.Context, f frame, m menu) layout.Dimensions {
	p := f.palette
	pad := chrome.Dp(gtx, theme.Space2)
	inner := gtx
	inner.Constraints.Min = image.Point{}
	if !m.bounds.Empty() {
		inner.Constraints.Max = image.Pt(max(0, m.bounds.Dx()-2*pad), max(chrome.Dp(gtx, theme.ControlHeight), m.bounds.Max.Y-2*pad))
	}
	wide := 0
	for _, b := range m.items {
		wide = max(wide, b.width(inner, s.shaper, p))
	}
	itemRadius := chrome.InnerRadiusDp(theme.RadiusCard, theme.Space2)
	m.list.Axis = layout.Vertical
	call, dims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
		return m.list.Layout(gtx, len(m.items), func(gtx layout.Context, i int) layout.Dimensions {
			b := m.items[i]
			b.wide, b.radius = wide, itemRadius
			return access.Scrollable(gtx, m.list, i, func(gtx layout.Context) layout.Dimensions { return s.control(gtx, p, b) })
		})
	})
	size := dims.Size.Add(image.Pt(2*pad, 2*pad))
	if !m.bounds.Empty() {
		defer op.Offset(image.Pt(max(m.bounds.Min.X, min(0, m.bounds.Max.X-size.X)), 0)).Push(gtx.Ops).Pop()
	}
	card := image.Rectangle{Max: size}
	chrome.PaintCard(gtx, f.theme, card, chrome.Dp(gtx, theme.RadiusCard))
	chrome.Place(gtx, image.Pt(pad, pad), call)
	return layout.Dimensions{Size: size}
}

func (s *Shell) archivedEntry(f frame) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		return layout.Inset{Top: logical(theme.Space4)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return s.control(gtx, f.palette, button{click: &s.archived, label: "Archived threads"})
		})
	}
}

func (s *Shell) updateArchived(gtx layout.Context) {
	if pressed(gtx, &s.archived, false) {
		s.openPanel(Route{Panel: archivedRoute, Thread: state.ThreadKey{}}, &s.archived)
	}
}
