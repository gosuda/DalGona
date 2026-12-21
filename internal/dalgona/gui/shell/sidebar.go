//go:build gui

package shell

import (
	"image"
	"math"
	"slices"
	"strings"

	"gioui.org/gesture"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/editor"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	sidebarToggleLabel    = "Show sidebar"
	sidebarCollapseLabel  = "Hide sidebar"
	waitingFilterLabel    = "Waiting"
	noWaitingText         = "No threads are waiting for input."
	incompleteWaitingText = "Only loaded threads were checked for waiting requests."
	waitingMovedText      = "The waiting list changed. Choose the next thread again."
	filterFieldLabel      = "Filter threads"
	filterPlaceholder     = "Filter threads…"
	filterByteLimit       = 256
)

type sidebarState struct {
	width       int
	collapsed   bool
	firstThread bool
	drawerOpen  bool
	narrow      bool
	wideSlide   chrome.Transition
	drawerSlide chrome.Transition
	resize      gesture.Drag
	drag        dividerDrag
	scrim       gesture.Click
	guard       int
	toggle      widget.Clickable
	toggleTip   chrome.Tooltip
	collapse    widget.Clickable
	collapseTip chrome.Tooltip
	waitingBtn  widget.Clickable
	waitingOnly bool
	filter      *editor.Editor
	filterInput *platform.EditorInput
	onChange    func(width int, collapsed bool)
}

func newSidebarState(width int, collapsed bool, onChange func(int, bool)) sidebarState {
	w := clampSidebarWidth(width)
	st := sidebarState{
		width:       w,
		firstThread: width == 0 && !collapsed,
		collapsed:   collapsed,
		onChange:    onChange,
	}
	if collapsed {
		st.wideSlide.Jump(0)
	} else {
		st.wideSlide.Jump(1)
	}
	st.drawerSlide.Jump(0)
	return st
}

func clampSidebarWidth(w int) int {
	if w <= 0 {
		return int(theme.RailDefault)
	}
	return min(max(w, int(theme.RailMin)), int(theme.RailMax))
}

func (st *sidebarState) ensureFilter() *editor.Editor {
	if st.filter != nil {
		return st.filter
	}
	source := platform.NewEditorInput()
	ed, err := editor.New(textinput.Policy{
		Lines: textinput.SingleLine,
		Limit: textinput.Limit{Unit: textinput.Bytes, Max: filterByteLimit},
	}, textinput.Draft{}, source)
	if err == nil {
		st.filter, st.filterInput = ed, source
	}
	return st.filter
}

func (st *sidebarState) query() string {
	if st.filter == nil {
		return ""
	}
	return strings.TrimSpace(st.filter.Draft().Text)
}

func (st *sidebarState) filterFocused(gtx layout.Context) bool {
	return st.filter != nil && gtx.Focused(st.filter.Tag())
}

func (s *Shell) SidebarState() (width int, collapsed bool) {
	return s.sidebar.width, s.sidebar.collapsed
}

func (s *Shell) ToggleSidebar() {
	if s.sidebar.narrow {
		s.sidebar.drawerOpen = !s.sidebar.drawerOpen
		return
	}
	s.sidebar.collapsed = !s.sidebar.collapsed
	s.notifySidebar()
}

func (s *Shell) notifySidebar() {
	s.sidebar.firstThread = false
	if s.sidebar.onChange != nil {
		s.sidebar.onChange(s.sidebar.width, s.sidebar.collapsed)
	}
}

func (s *Shell) updateSidebar(gtx layout.Context) {
	if s.sidebar.toggle.Clicked(gtx) {
		s.ToggleSidebar()
		gtx.Execute(op.InvalidateCmd{})
	}
	if s.sidebar.collapse.Clicked(gtx) {
		if s.sidebar.narrow {
			s.sidebar.drawerOpen = false
		} else {
			s.sidebar.collapsed = true
			s.notifySidebar()
		}
		gtx.Execute(op.InvalidateCmd{})
	}
	if s.sidebar.waitingBtn.Clicked(gtx) {
		s.sidebar.waitingOnly = !s.sidebar.waitingOnly
	}
	s.updateFilterEditor(gtx)
	s.updateDrawerScrim(gtx)
}

func (s *Shell) updateFilterEditor(gtx layout.Context) {
	ed := s.sidebar.filter
	if ed == nil {
		return
	}
	s.sidebar.filterInput.Clipboard, s.sidebar.filterInput.Wake = s.clipboard, s.wake
	for {
		ev, ok := ed.Update(gtx)
		if !ok {
			return
		}
		if ev.Kind == editor.Cancel {
			_ = ed.SetDraft(textinput.Draft{})
			s.focus.request(s.restoreTarget())
		}
	}
}

func (s *Shell) updateDrawerScrim(gtx layout.Context) {
	for {
		ev, ok := s.sidebar.scrim.Update(gtx.Source)
		if !ok {
			return
		}
		if ev.Kind == gesture.KindClick && s.sidebar.drawerOpen {
			s.sidebar.drawerOpen = false
			gtx.Execute(op.InvalidateCmd{})
		}
	}
}

func (s *Shell) updateSidebarResize(gtx layout.Context) {
	geo := s.liveDividerLimits(gtx)
	if s.sidebar.collapsed || geo.sidebarActive || geo.modal || geo.sidebarMaximum == 0 {
		s.sidebar.drag = dividerDrag{}
		return
	}
	limits := dividerRange{int(theme.RailMin), geo.sidebarMaximum, 1}
	current := min(s.sidebar.width, limits.upper)
	if next := limits.resize(gtx, &s.sidebar.resize, &s.sidebar.drag, s.sidebar.width, current); next != current {
		s.setSidebarWidth(gtx, next)
	}
}

func (s *Shell) setSidebarWidth(gtx layout.Context, width int) {
	if next := clampSidebarWidth(width); next != s.sidebar.width {
		s.sidebar.width = next
		s.notifySidebar()
		gtx.Execute(op.InvalidateCmd{})
	}
}

func (s *Shell) paintResizeEdge(gtx layout.Context, p theme.Palette, x, height int) {
	edgeW := chrome.Dp(gtx, theme.ResizeEdgeWidth)
	left := max(0, x-edgeW/2)
	rect := image.Rect(left, 0, left+edgeW, height)
	s.divider(gtx, p, rect, &s.sidebar.resize, "Sidebar width")
	defer clip.Rect(rect).Push(gtx.Ops).Pop()
	if s.sidebar.drag.active {
		chrome.FillRect(gtx, p.Strong, image.Rect(x-chrome.Dp(gtx, theme.BorderWidth), 0, x+chrome.Dp(gtx, theme.BorderWidth), height))
	}
}

func (s *Shell) sidebarHeader(gtx layout.Context, f frame) layout.Dimensions {
	p := f.palette
	title := chrome.TextStyle{
		Face: platform.TitleFace, Weight: theme.WeightTitle, Size: theme.SizeHeading,
		Leading: theme.LeadingTight, Tracking: theme.TrackingTitle, Color: p.Text, MaxLines: 1,
	}
	gap := theme.Space2
	if s.nav.compact {
		gap = theme.Space1
	}
	space := layout.Rigid(layout.Spacer{Height: logical(gap)}.Layout)
	sep := layout.Rigid(layout.Spacer{Width: logical(theme.Space1)}.Layout)
	brand := layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
		return layout.Inset{Left: logical(theme.Space2)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return chrome.DrawText(gtx, s.shaper, title, "dalgona")
		})
	})
	collapse := layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return s.collapseButton(gtx, p)
	})
	palette := layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return s.paletteTriggerButton(gtx, p)
	})
	start := func(gtx layout.Context) layout.Dimensions {
		return s.control(gtx, p, button{
			click:   &s.nav.start,
			label:   startLabel,
			display: "+ " + startLabel,
			variant: secondary,
			wide:    gtx.Constraints.Max.X,
		})
	}
	filter := func(gtx layout.Context) layout.Dimensions {
		return s.filterField(gtx, p)
	}
	waiting := layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return s.waitingPill(gtx, p, f.view.KnownRequests())
	})
	row := layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}
	column := layout.Flex{Axis: layout.Vertical}
	trailing := 0
	menu := layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		d := s.appMenuButton(gtx, f)
		trailing = d.Size.X
		return d
	})
	if gtx.Constraints.Max.X < gtx.Sp(unit.Sp(theme.RailDefault-2*navInline)) {
		identity := layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return row.Layout(gtx, brand, collapse)
		})
		tools := layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(gtx, palette, menu)
		})
		top := layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			d := column.Layout(gtx, identity, space, tools)
			s.anchorAppMenu(gtx, d.Size, trailing)
			return d
		})
		return column.Layout(gtx, top, space, layout.Rigid(start), space, layout.Rigid(filter), space, waiting)
	}
	tools := layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		d := row.Layout(gtx, menu, sep, collapse)
		trailing = d.Size.X
		return d
	})
	top := layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		d := row.Layout(gtx, brand, tools)
		s.anchorAppMenu(gtx, d.Size, trailing)
		return d
	})
	create := layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return row.Layout(gtx, layout.Flexed(1, start), sep, palette)
	})
	triage := layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return row.Layout(gtx, layout.Flexed(1, filter), layout.Rigid(layout.Spacer{Width: logical(theme.Space2)}.Layout), waiting)
	})
	return column.Layout(gtx, top, space, create, space, triage)
}

func (s *Shell) collapseButton(gtx layout.Context, p theme.Palette) layout.Dimensions {
	tip := messages.StatusHideSidebar(shortcutText("Mod+B"))
	return s.sidebar.collapseTip.Layout(gtx, chrome.TooltipSpec{
		Shaper: s.shaper, Palette: p, Text: tip, Hovered: s.sidebar.collapse.Hovered(), Focused: gtx.Focused(&s.sidebar.collapse), AlignRight: true,
	}, func(gtx layout.Context) layout.Dimensions {
		return s.control(gtx, p, button{
			click:   &s.sidebar.collapse,
			label:   sidebarCollapseLabel,
			display: "«",
			variant: quiet,
		})
	})
}

func (s *Shell) sidebarToggleButton(gtx layout.Context, p theme.Palette) layout.Dimensions {
	tip := messages.StatusShowSidebar(shortcutText("Mod+B"))
	return s.sidebar.toggleTip.Layout(gtx, chrome.TooltipSpec{
		Shaper: s.shaper, Palette: p, Text: tip, Hovered: s.sidebar.toggle.Hovered(), Focused: gtx.Focused(&s.sidebar.toggle),
	}, func(gtx layout.Context) layout.Dimensions {
		return s.control(gtx, p, button{
			click:   &s.sidebar.toggle,
			label:   sidebarToggleLabel,
			display: "☰",
			variant: quiet,
		})
	})
}

func (s *Shell) filterField(gtx layout.Context, p theme.Palette) layout.Dimensions {
	ed := s.sidebar.ensureFilter()
	if ed == nil {
		return layout.Dimensions{}
	}
	s.focus.drawn(gtx, ed.Tag())
	focused := gtx.Focused(ed.Tag())
	padX, padY := chrome.Dp(gtx, theme.Space2), chrome.Dp(gtx, theme.Space1)
	minH := chrome.Dp(gtx, theme.ControlHeight)
	inner := gtx
	inner.Constraints = layout.Constraints{
		Min: image.Pt(max(0, gtx.Constraints.Max.X-2*padX), 0),
		Max: image.Pt(max(0, gtx.Constraints.Max.X-2*padX), gtx.Constraints.Max.Y),
	}
	call, edDims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
		return ed.Layout(gtx, editor.Style{
			Shaper:          s.shaper,
			Font:            font(platform.ProseFace, theme.WeightText),
			Size:            unit.Sp(theme.SizeSmall),
			Text:            chrome.Material(gtx, p.Text),
			Selection:       chrome.Material(gtx, p.Tone),
			Placeholder:     filterPlaceholder,
			PlaceholderText: chrome.Material(gtx, p.Dim),
		})
	})
	size := image.Pt(gtx.Constraints.Max.X, max(minH, edDims.Size.Y+2*padY))
	box := image.Rectangle{Max: size}
	radius := chrome.Dp(gtx, theme.RadiusControl)
	chrome.FillRRect(gtx, p.Surface, box, radius)
	chrome.StrokeRRect(gtx, p.Strong, box, radius, chrome.Dp(gtx, theme.BorderWidth))
	chrome.Place(gtx, image.Pt(padX, (size.Y-edDims.Size.Y)/2), call)
	if focused {
		chrome.FocusRing(gtx, p.Text, size, radius)
	}
	access.Add(gtx, box, platform.SemanticNode{
		ID: "sidebar-filter", Role: platform.RoleTextField, Name: filterFieldLabel, Placeholder: filterPlaceholder, Action: "edit",
	}, access.Actions{Editor: ed})
	return layout.Dimensions{Size: size}
}

func (s *Shell) waitingPill(gtx layout.Context, p theme.Palette, count int) layout.Dimensions {
	display := waitingFilterLabel
	if count > 0 {
		display = messages.StatusWaitingCount(count)
	}
	v := quiet
	if s.sidebar.waitingOnly {
		v = secondary
	}
	return s.control(gtx, p, button{
		click:   &s.sidebar.waitingBtn,
		label:   waitingFilterLabel,
		display: display,
		variant: v,
		note:    messages.StatusWaitingFilter(s.sidebar.waitingOnly, count),
	})
}

type waitingTarget struct {
	thread     state.ThreadKey
	generation client.Generation
	request    state.RequestKey
	arrival    uint64
}

func nextWaiting(v *state.View, current state.ThreadKey) (waitingTarget, string) {
	waiting := v.WaitingFamilies()
	open := v.Family(current)
	start := 1 + slices.IndexFunc(waiting, func(w state.WaitingFamily) bool { return w.Root == open })
	for i := range waiting {
		if next := targetFor(v, waiting[(start+i)%len(waiting)]); next.thread.Thread != "" {
			return next, ""
		}
	}
	if len(waiting) > 0 {
		return waitingTarget{}, "Sent responses are awaiting confirmation."
	}
	if v.Incomplete() {
		return waitingTarget{}, incompleteWaitingText
	}
	return waitingTarget{}, noWaitingText
}

func (s *Shell) jumpNextWaiting(next waitingTarget, reason string) {
	s.jumpNextWaitingEntry(next, reason, entrySettled)
}

func (s *Shell) jumpNextWaitingEntry(next waitingTarget, reason string, entry overlayEntry) {
	if reason != "" {
		s.notices.transient(reason, s.now)
		return
	}
	if s.switching.pending != nil || s.composing() {
		return
	}
	if !next.current(s.view) {
		s.notices.transient(waitingMovedText, s.now)
		return
	}
	if next.thread == s.open {
		if s.transcriptModal() {
			at, ok := s.depart(switchPlan{to: next.thread, request: next, origin: s.location()})
			if !ok {
				return
			}
			s.back = at
		}
		s.focusDecision(next)
		return
	}
	s.beginSwitch(switchPlan{to: next.thread, request: next, entry: entry})
}

func (s *Shell) layoutNarrowDrawer(gtx layout.Context, f frame) {
	target := float32(0)
	if s.sidebar.drawerOpen {
		target = 1
	}
	s.sidebar.drawerSlide.Set(target, f.still)
	progress := s.sidebar.drawerSlide.Value(gtx, f.still)
	if progress <= 0 {
		return
	}
	size := gtx.Constraints.Max
	scrim := image.Rectangle{Max: size}
	fill := chrome.ScrimFill(f.theme, f.opaque)
	if !chrome.OpaqueChrome(f.theme, f.opaque) {
		fill.A = uint8(math.Round(float64(fill.A) * float64(progress)))
	}
	chrome.FillRect(gtx, fill, scrim)
	scrimStack := clip.Rect(scrim).Push(gtx.Ops)
	s.sidebar.scrim.Add(gtx.Ops)
	scrimStack.Pop()
	drawerW := min(chrome.Dp(gtx, theme.ThreadListStackCap), max(chrome.Dp(gtx, theme.RailMin), size.X-chrome.Dp(gtx, theme.Space8)))
	drawerW = min(drawerW, size.X)
	shownW := int(math.Round(float64(drawerW) * float64(progress)))
	if shownW <= 0 {
		return
	}
	s.apps.ground, s.apps.window = 0, size
	drawerClip := clip.Rect(image.Rect(0, 0, shownW, size.Y)).Push(gtx.Ops)
	off := op.Offset(image.Pt(shownW-drawerW, 0)).Push(gtx.Ops)
	drainPointerGuard(gtx, &s.sidebar.guard, image.Rect(0, 0, drawerW, size.Y))
	navGtx := gtx
	navGtx.Constraints = layout.Exact(image.Pt(drawerW, size.Y))
	s.navigation(navGtx, f, size.Y)
	off.Pop()
	drawerClip.Pop()
}

func (s *Shell) filterRowMatches(l lane, r laneRow, query string) bool {
	if r.attention {
		return true
	}
	if s.sidebar.waitingOnly {
		return false
	}
	if query == "" {
		return true
	}
	q := strings.ToLower(query)
	fields := []string{r.title, r.preview, r.cwd, r.model, r.tag.Label(), l.endpoint.Label}
	for _, field := range fields {
		if strings.Contains(strings.ToLower(field), q) {
			return true
		}
	}
	return false
}

func (s *Shell) emptyTopBar(gtx layout.Context, f frame) layout.Dimensions {
	if !s.needsSidebarToggle() && s.nextRequest.click == nil {
		return layout.Dimensions{}
	}
	return layout.Inset{Top: logical(theme.Space3), Left: logical(theme.Space4), Right: logical(theme.Space4)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if s.needsSidebarToggle() {
					return s.sidebarToggleButton(gtx, f.palette)
				}
				return layout.Dimensions{}
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return s.nextRequestButton(gtx, f)
			}),
		)
	})
}

func (s *Shell) needsSidebarToggle() bool {
	return s.sidebar.narrow || s.sidebar.collapsed
}

func (s *Shell) sidebarEscape(gtx layout.Context) bool {
	if !s.sidebar.drawerOpen || s.anyModal() || s.menuOpen() {
		return false
	}
	if readEscape(gtx) {
		s.sidebar.drawerOpen = false
		return true
	}
	return false
}

func (s *Shell) globalShortcutsBlocked(gtx layout.Context) bool {
	if s.composing() || s.drawer.open && s.drawer.route.Panel == terminalRoute && textInputOwnerFocused(gtx, s.drawer.panel) {
		return true
	}
	return s.close.asking() || s.switching.asking() || s.panel.active()
}

func (s *Shell) updateGlobalShortcuts(gtx layout.Context, f frame) bool {
	if f.inactive || s.globalShortcutsBlocked(gtx) {
		return false
	}
	if s.drawerModal() {
		return s.pollDrawerToggle(gtx)
	}
	if s.transcriptModal() {
		return s.pollWindowShortcuts(gtx, f)
	}
	if s.pollPaletteToggle(gtx) {
		return true
	}
	if s.palette.open {
		return false
	}
	return s.pollWindowShortcuts(gtx, f)
}

func (s *Shell) pollPaletteToggle(gtx layout.Context) bool {
	filters := []event.Filter{
		key.Filter{Name: "K", Required: key.ModShortcut},
		key.Filter{Name: "P", Required: key.ModShortcut | key.ModShift},
	}
	for {
		ev, ok := gtx.Event(filters...)
		if !ok {
			return false
		}
		if k, isKey := ev.(key.Event); isKey && k.State == key.Press {
			s.togglePalette(nil)
			return true
		}
	}
}

func (s *Shell) windowOwnsTranscriptFind(gtx layout.Context) bool {
	return s.open.Thread != "" && s.parts.Transcript != nil && !gtx.Focused(s.parts.Transcript.FocusTag())
}

func (s *Shell) pollWindowShortcuts(gtx layout.Context, f frame) bool {
	filters := []event.Filter{
		key.Filter{Name: "A", Required: key.ModShortcut | key.ModShift},
	}
	if !s.transcriptModal() {
		filters = append(filters,
			key.Filter{Name: "N", Required: key.ModShortcut},
			key.Filter{Name: ",", Required: key.ModShortcut},
			key.Filter{Name: "B", Required: key.ModShortcut},
			key.Filter{Name: "D", Required: key.ModShortcut | key.ModShift},
		)
		if s.windowOwnsTranscriptFind(gtx) {
			filters = append(filters, key.Filter{Name: "F", Required: key.ModShortcut})
		}
	}
	for {
		ev, ok := gtx.Event(filters...)
		if !ok {
			return false
		}
		k, isKey := ev.(key.Event)
		if !isKey || k.State != key.Press {
			continue
		}
		if s.dispatchWindowShortcut(gtx, f, k.Name) {
			return true
		}
	}
}

func (s *Shell) dispatchWindowShortcut(gtx layout.Context, f frame, name key.Name) bool {
	switch string(name) {
	case "N":
		s.openPanel(s.startRoute(s.open.Endpoint), nil)
	case ",":
		s.openPanel(Route{Panel: settingsRoute, Thread: s.open}, nil)
	case "B":
		s.ToggleSidebar()
	case "D":
		s.ToggleDrawer()
	case "A":
		s.jumpNextWaiting(nextWaiting(f.view, s.open))
	case "F":
		s.triggerTranscriptFind()
		if s.parts.Transcript != nil {
			gtx.Execute(key.FocusCmd{Tag: s.parts.Transcript.FocusTag()})
		}
	default:
		return false
	}
	return true
}

func (s *Shell) triggerTranscriptFind() {
	if s.open.Thread == "" || s.parts.Transcript == nil {
		return
	}
	s.pendingFind = true
	if opener, ok := s.parts.Transcript.(FindOpener); ok {
		opener.OpenFind()
	}
	s.focus.request(s.parts.Transcript.FocusTag())
}

func attentionBadge(gtx layout.Context, shaper *text.Shaper, p theme.Palette, text string) layout.Dimensions {
	padX, padY := chrome.Dp(gtx, theme.Space2), chrome.Dp(gtx, theme.BorderWidth)*2
	st := chrome.TextStyle{
		Face: platform.TitleFace, Weight: theme.WeightControl, Size: theme.SizeCaption,
		Leading: theme.LeadingTight, Tracking: theme.TrackingCaption, Color: p.WarningText, MaxLines: 1,
	}
	inner := gtx
	inner.Constraints.Max.X = max(0, gtx.Constraints.Max.X-2*padX)
	inner.Constraints.Min.X = 0
	call, dims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
		return chrome.PaintText(gtx, shaper, st, text)
	})
	size := dims.Size.Add(image.Pt(2*padX, 2*padY))
	box := image.Rectangle{Max: size}
	radius := chrome.Dp(gtx, theme.RadiusTag)
	chrome.StrokeRRect(gtx, p.WarningText, box, radius, chrome.Dp(gtx, theme.BorderWidth))
	chrome.Place(gtx, image.Pt(padX, padY), call)
	return layout.Dimensions{Size: size}
}

func folderLabel(cwd string) string {
	parts := strings.FieldsFunc(cwd, func(r rune) bool { return r == '/' || r == '\\' })
	if len(parts) == 0 {
		return ""
	}
	return parts[len(parts)-1]
}
