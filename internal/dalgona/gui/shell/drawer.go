//go:build gui

package shell

import (
	"cmp"
	"image"
	"math"

	"gioui.org/gesture"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	changesRoute  = "changes"
	filesRoute    = "files"
	terminalRoute = "terminal"

	drawerLabel       = "Inspection drawer"
	drawerToggleLabel = "Inspect"
	drawerHideLabel   = "Hide drawer"
)

var drawerTabs = [...]struct{ route, label string }{
	{changesRoute, "Changes"},
	{filesRoute, "Files"},
	{terminalRoute, "Terminal"},
}

type drawerState struct {
	width          int
	open           bool
	wide           bool
	sized          bool
	lastTab        string
	route          Route
	panel          Panel
	opener         event.Tag
	entry          overlayEntry
	pointerDismiss bool
	slide          chrome.Transition
	resize         gesture.Drag
	drag           dividerDrag
	toggle         widget.Clickable
	toggleTip      chrome.Tooltip
	hide           widget.Clickable
	hideTip        chrome.Tooltip
	tabs           [len(drawerTabs)]widget.Clickable
	onChange       func(width int)
}

func isDrawerRoute(name string) bool {
	return name == changesRoute || name == filesRoute || name == terminalRoute
}

func clampDrawerWidth(w int) int {
	if w <= 0 {
		return int(theme.DrawerDefaultWidth)
	}
	return min(max(w, int(theme.DrawerMinWidth)), int(theme.DrawerMaxWidth))
}

func newDrawerState(width int, onChange func(int)) drawerState {
	st := drawerState{
		width:    clampDrawerWidth(width),
		lastTab:  changesRoute,
		onChange: onChange,
	}
	st.slide.Jump(0)
	return st
}

func (s *Shell) DrawerWidth() int {
	return s.drawer.width
}

func (s *Shell) DrawerOpen() bool {
	return s.drawer.open
}

func (s *Shell) DrawerTab() string {
	if !s.drawer.open {
		return ""
	}
	return s.drawer.route.Panel
}

func (s *Shell) drawerDocked() bool {
	return s.drawer.open && s.drawer.wide
}

func (s *Shell) drawerCovered() bool {
	return s.drawer.open && s.distinctModal()
}

func (s *Shell) drawerTarget() float32 {
	if s.drawerDocked() {
		return 1
	}
	return 0
}

func (s *Shell) drawerModal() bool {
	return s.drawer.open && !s.drawer.wide && !s.transcriptModal()
}

func (s *Shell) syncDrawerViewport(gtx layout.Context) {
	wideNow := gtx.Constraints.Max.X >= chrome.Dp(gtx, theme.DrawerDockWidth)
	if !s.drawer.sized {
		s.drawer.wide, s.drawer.sized = wideNow, true
		s.snapDrawerSlide()
		return
	}
	if wideNow == s.drawer.wide {
		return
	}
	s.drawer.wide = wideNow
	if s.drawer.open {
		s.snapDrawerSlide()
		s.settleDrawerMotion()
	}
}

func (s *Shell) settleDrawerMotion() {
	if s.panel.motion.exiting || s.palette.open || s.panel.open || s.distinctModal() || s.transcriptModal() {
		return
	}
	s.panel.motion.begin(s.drawer.route.Panel, entrySettled)
}

func (s *Shell) snapDrawerSlide() {
	if s.drawer.open && s.drawer.wide {
		s.drawer.slide.Jump(1)
		return
	}
	s.drawer.slide.Jump(0)
}

func (s *Shell) ToggleDrawer() {
	s.toggleDrawer(nil, entrySettled)
}

func (s *Shell) OpenDrawer(tab string) {
	if !isDrawerRoute(tab) {
		tab = changesRoute
	}
	s.openDrawerRoute(Route{Panel: tab, Thread: s.open}, nil)
}

func (s *Shell) drawerRouteCurrent(p Panel, r Route) bool {
	if !s.drawer.open || s.drawer.panel != p {
		return false
	}
	if s.drawer.route == r {
		return true
	}
	if r.Turn != "" || r.Context != "" {
		return false
	}
	return s.drawer.route.Panel == r.Panel && s.drawer.route.Thread == r.Thread
}

func (s *Shell) dismissCompetingOverlays() {
	s.menu.open, s.apps.open, s.palette.open, s.band.folderOpen = false, false, false, false
	s.focus.cancelRestore()
	if s.panel.open {
		s.panel.open, s.panel.panel = false, nil
	}
}

func (s *Shell) openDrawerRoute(r Route, opener event.Tag) {
	s.openDrawerEntry(r, opener, originEntry(opener, s.now))
}

func (s *Shell) openDrawerEntry(r Route, opener event.Tag, activation overlayEntry) {
	p, ok := s.parts.Panels[r.Panel]
	if !ok {
		s.notices.localError(messages.StatusPanelUnavailable(r.Panel))
		return
	}
	if s.drawerRouteCurrent(p, r) {
		s.dismissCompetingOverlays()
		if opener != nil {
			s.drawer.opener = opener
		}
		return
	}
	if s.drawer.open && s.drawer.route.Panel != r.Panel && s.guardDrawerLeave(r) {
		return
	}
	alreadyOpen := s.drawer.open
	s.dismissCompetingOverlays()
	s.drawer.open = true
	s.drawer.lastTab = r.Panel
	s.drawer.route = r
	s.drawer.panel = p
	s.drawer.entry = activation
	if opener != nil || !alreadyOpen {
		s.drawer.opener = opener
	}
	p.Opened(r)
}

func (s *Shell) syncDrawerThread(target state.ThreadKey) {
	if !s.drawer.open || s.drawer.panel == nil || s.drawer.route.Thread == target {
		return
	}
	s.drawer.route = Route{Panel: s.drawer.route.Panel, Thread: target}
	s.drawer.panel.Opened(s.drawer.route)
}

func (s *Shell) guardDrawerLeave(next Route) bool {
	guard, ok := s.drawer.panel.(LeaveGuard)
	return ok && guard.RequestLeave(next)
}

func (s *Shell) requestCloseDrawer() {
	if !s.drawer.open {
		return
	}
	if s.guardDrawerLeave(Route{}) {
		return
	}
	s.closeDrawerImmediate()
}

func (s *Shell) closeDrawerImmediate() {
	if !s.drawer.open {
		return
	}
	opener := s.drawer.opener
	s.drawer.open = false
	s.drawer.opener = nil
	if !s.drawer.wide {
		s.drawer.slide.Jump(0)
	}
	s.focus.restore(opener)
}

func (s *Shell) finishExternalDrawer() {
	pointerDismiss := s.drawer.pointerDismiss
	s.drawer.pointerDismiss = false
	if pointerDismiss && !s.drawer.open && (s.drawer.route.Panel != terminalRoute || !s.terminalActive()) {
		s.panel.motion.beginExit(s.panel.motion.id)
	}
}

func (s *Shell) terminalActive() bool {
	p, ok := s.parts.Panels[terminalRoute]
	if !ok {
		return false
	}
	ind, ok := p.(SessionIndicator)
	return ok && ind.ActiveSession()
}

func (s *Shell) updateDrawer(gtx layout.Context) {
	if s.drawerCovered() {
		s.drawer.toggle.Clicked(gtx)
		s.drawer.hide.Clicked(gtx)
		for i := range s.drawer.tabs {
			s.drawer.tabs[i].Clicked(gtx)
		}
		s.updateDrawerResize(gtx)
		return
	}
	if s.drawer.toggle.Clicked(gtx) {
		s.toggleDrawer(&s.drawer.toggle, originEntry(&s.drawer.toggle, gtx.Now))
		gtx.Execute(op.InvalidateCmd{})
	}
	if s.drawer.hide.Clicked(gtx) {
		s.requestCloseDrawer()
		gtx.Execute(op.InvalidateCmd{})
	}
	s.updateDrawerTabs(gtx)
	s.updateDrawerResize(gtx)
}

func (s *Shell) toggleDrawer(opener event.Tag, activation overlayEntry) {
	if s.drawer.open {
		s.requestCloseDrawer()
		return
	}
	if s.open.Thread == "" {
		s.notices.transient(ReasonNeedsThread, s.now)
		return
	}
	tab := cmp.Or(s.drawer.lastTab, changesRoute)
	s.openDrawerEntry(Route{Panel: tab, Thread: s.open}, opener, activation)
}

func (s *Shell) updateDrawerTabs(gtx layout.Context) {
	for i, tab := range drawerTabs {
		if !s.drawer.tabs[i].Clicked(gtx) {
			continue
		}
		if !s.drawer.open || s.drawer.route.Panel == tab.route {
			continue
		}
		s.openDrawerRoute(Route{Panel: tab.route, Thread: s.open}, s.drawer.opener)
		gtx.Execute(op.InvalidateCmd{})
	}
}

func (s *Shell) updateDrawerResize(gtx layout.Context) {
	if s.drawerCovered() {
		s.drawer.drag = dividerDrag{}
		for {
			if _, ok := s.drawer.resize.Update(gtx.Metric, gtx.Source, gesture.Horizontal); !ok {
				break
			}
		}
		return
	}
	geo := s.liveDividerLimits(gtx)
	if !geo.drawerDocked || geo.modal || geo.drawerActive || s.sidebar.drawerOpen {
		s.drawer.drag = dividerDrag{}
		return
	}
	limits := dividerRange{int(theme.DrawerMinWidth), geo.drawerMaximum, -1}
	current := min(s.drawer.width, limits.upper)
	if next := limits.resize(gtx, &s.drawer.resize, &s.drawer.drag, s.drawer.width, current); next != current {
		s.setDrawerWidth(gtx, next)
	}
}

func (s *Shell) setDrawerWidth(gtx layout.Context, width int) {
	s.drawer.width = width
	s.notifyDrawer()
	gtx.Execute(op.InvalidateCmd{})
}

func (s *Shell) notifyDrawer() {
	if s.drawer.onChange != nil {
		s.drawer.onChange(s.drawer.width)
	}
}

type columnWidths struct {
	sidebarFull  int
	sidebarShown int
	drawerFull   int
	drawerShown  int
}

func (s *Shell) drawerLayoutWidths(gtx layout.Context, sidebarProgress float32) columnWidths {
	s.drawer.slide.Set(s.drawerTarget(), s.still)
	progress := s.drawer.slide.Value(gtx, s.still)
	geo := s.columnGeometry(gtx, sidebarProgress)
	return columnWidths{sidebarFull: geo.sidebarFull, sidebarShown: geo.sidebarShown, drawerFull: geo.drawerFull, drawerShown: int(math.Round(float64(geo.drawerFull) * float64(progress)))}
}

func (s *Shell) paintDrawerResizeEdge(gtx layout.Context, p theme.Palette, leftX, height int) {
	if s.drawerCovered() {
		return
	}
	edgeW := chrome.Dp(gtx, theme.ResizeEdgeWidth)
	left := max(0, leftX-edgeW/2)
	rect := image.Rect(left, 0, left+edgeW, height)
	s.divider(gtx, p, rect, &s.drawer.resize, "Inspection drawer width")
	defer clip.Rect(rect).Push(gtx.Ops).Pop()
	if s.drawer.drag.active {
		border := chrome.Dp(gtx, theme.BorderWidth)
		chrome.FillRect(gtx, p.Strong, image.Rect(leftX-border, 0, leftX+border, height))
	}
}

func (s *Shell) drawerEnv(base Env, docked bool) Env {
	env := base
	env.Docked = docked
	if docked {
		env.Modal = base.Modal || s.transcriptModal()
	}
	env.Close = s.requestCloseDrawer
	env.Quote = s.quoteToComposer
	return env
}

func (s *Shell) drawerColumn(gtx layout.Context, f frame, fullW, shownW, height int) layout.Dimensions {
	if s.drawerCovered() {
		return layout.Dimensions{}
	}
	if shownW <= 0 {
		return layout.Dimensions{}
	}
	box := clip.Rect(image.Rect(0, 0, shownW, height)).Push(gtx.Ops)
	defer box.Pop()
	chrome.FillRect(gtx, f.palette.Surface, image.Rect(0, 0, shownW, height))
	border := chrome.Dp(gtx, theme.BorderWidth)
	chrome.FillRect(gtx, f.palette.Line, image.Rect(0, 0, border, height))
	if !s.drawer.open || s.drawer.panel == nil {
		return layout.Dimensions{Size: image.Pt(shownW, height)}
	}
	colGtx := gtx
	colGtx.Constraints = layout.Exact(image.Pt(fullW, height))
	s.layoutDockedDrawer(colGtx, f, border)
	return layout.Dimensions{Size: image.Pt(shownW, height)}
}

func (s *Shell) layoutDockedDrawer(gtx layout.Context, f frame, border int) {
	r := s.drawer.route
	path := access.Path("drawer", r.Panel, string(r.Thread.Endpoint), string(r.Thread.Thread))
	access.Scope(gtx, path, func(gtx layout.Context) layout.Dimensions {
		return landmark(gtx, drawerLabel, f.palette.Surface, func(gtx layout.Context) layout.Dimensions {
			size := gtx.Constraints.Max
			chrome.FillRect(gtx, f.palette.Line, image.Rect(0, 0, border, size.Y))
			innerGtx := gtx
			innerGtx.Constraints = layout.Exact(image.Pt(max(0, size.X-border), size.Y))
			off := op.Offset(image.Pt(border, 0)).Push(gtx.Ops)
			defer off.Pop()
			layout.Flex{Axis: layout.Vertical}.Layout(innerGtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return s.drawerHeader(gtx, f.palette)
				}),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					chrome.FillRect(gtx, f.palette.Line, image.Rect(0, 0, gtx.Constraints.Max.X, border))
					return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, border)}
				}),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
					return s.drawer.panel.Layout(gtx, s.drawerEnv(f.env, true))
				}),
			)
			return layout.Dimensions{Size: size}
		})
	})
}

func (s *Shell) drawerHeader(gtx layout.Context, p theme.Palette) layout.Dimensions {
	padX, padY := logical(theme.Space3), logical(theme.Space2)
	return layout.Inset{Top: padY, Bottom: padY, Left: padX, Right: padX}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				return s.drawerTabStrip(gtx, p)
			}),
			layout.Rigid(layout.Spacer{Width: logical(theme.Space2)}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return s.drawerHideButton(gtx, p)
			}),
		)
	})
}

type drawerTabSpec struct {
	idx     int
	route   string
	label   string
	active  bool
	showDot bool
}

func (s *Shell) drawerTabStrip(gtx layout.Context, p theme.Palette) layout.Dimensions {
	activePTY := s.terminalActive()
	items := make([]layout.Widget, 0, len(drawerTabs))
	for i, tab := range drawerTabs {
		spec := drawerTabSpec{
			idx:     i,
			route:   tab.route,
			label:   tab.label,
			active:  s.drawer.open && s.drawer.route.Panel == tab.route,
			showDot: tab.route == terminalRoute && activePTY,
		}
		items = append(items, func(gtx layout.Context) layout.Dimensions {
			return s.drawerTabButton(gtx, p, spec)
		})
	}
	return row(gtx, theme.Space1, items...)
}

func (s *Shell) drawerTabButton(gtx layout.Context, p theme.Palette, spec drawerTabSpec) layout.Dimensions {
	click := &s.drawer.tabs[spec.idx]
	s.focus.drawn(gtx, click)
	desc := ""
	if spec.showDot {
		desc = "Terminal session active"
	}
	dims := chrome.Clickable(gtx, click, p.Text, chrome.Dp(gtx, theme.RadiusTag), func(gtx layout.Context) layout.Dimensions {
		semantic.Button.Add(gtx.Ops)
		semantic.LabelOp(spec.label).Add(gtx.Ops)
		semantic.SelectedOp(spec.active).Add(gtx.Ops)
		if desc != "" {
			semantic.DescriptionOp(desc).Add(gtx.Ops)
		}
		return s.paintDrawerTab(gtx, p, click, spec)
	})
	access.Add(gtx, image.Rectangle{Max: dims.Size}, platform.SemanticNode{
		ID: platform.NodeID("drawer-tab-" + spec.route), Role: platform.RoleButton, Name: spec.label,
		Description: desc, Selectable: true, Selected: spec.active, Action: "activate",
	}, access.Actions{Click: click})
	return dims
}

func (s *Shell) paintDrawerTab(gtx layout.Context, p theme.Palette, click *widget.Clickable, spec drawerTabSpec) layout.Dimensions {
	padX, padY := chrome.Dp(gtx, theme.Space2), chrome.Dp(gtx, theme.Space1)
	ink := p.Dim
	if spec.active {
		ink = p.Text
	}
	st := chrome.TextStyle{
		Face: platform.TitleFace, Weight: theme.WeightControl, Size: theme.SizeSmall,
		Leading: theme.LeadingTight, Tracking: theme.TrackingBody, Color: ink, MaxLines: 1,
	}
	inner := gtx
	inner.Constraints.Min = image.Point{}
	call, textDims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
		return chrome.PaintText(gtx, s.shaper, st, spec.label)
	})
	dotSize := chrome.Dp(gtx, theme.DotSize)
	dotGap := chrome.Dp(gtx, theme.Space1)
	extraW := 0
	if spec.showDot {
		extraW = dotGap + dotSize
	}
	size := image.Pt(textDims.Size.X+extraW+2*padX, max(chrome.Dp(gtx, theme.ControlHeight), textDims.Size.Y+2*padY))
	box := image.Rectangle{Max: size}
	radius := chrome.Dp(gtx, theme.RadiusTag)
	chrome.Cursor(gtx, box, pointer.CursorPointer)
	if !spec.active && click.Hovered() {
		chrome.RowHover(gtx, p, box, radius, false)
	}
	chrome.Place(gtx, image.Pt(padX, (size.Y-textDims.Size.Y)/2), call)
	if spec.showDot {
		dotX := padX + textDims.Size.X + dotGap
		dotY := (size.Y - dotSize) / 2
		chrome.FillRRect(gtx, p.AccentText, image.Rect(dotX, dotY, dotX+dotSize, dotY+dotSize), dotSize/2)
	}
	if spec.active {
		barH := chrome.Dp(gtx, theme.SelectionBarWidth)
		chrome.FillRect(gtx, p.AccentText, image.Rect(padX, size.Y-barH, size.X-padX, size.Y))
	}
	return layout.Dimensions{Size: size}
}

func (s *Shell) drawerHideButton(gtx layout.Context, p theme.Palette) layout.Dimensions {
	tip := messages.StatusHideDrawer(shortcutText("Mod+Shift+D"))
	return s.drawer.hideTip.Layout(gtx, chrome.TooltipSpec{
		Shaper: s.shaper, Palette: p, Text: tip, Hovered: s.drawer.hide.Hovered(), Focused: gtx.Focused(&s.drawer.hide), AlignRight: true,
	}, func(gtx layout.Context) layout.Dimensions {
		return s.control(gtx, p, button{
			click:   &s.drawer.hide,
			label:   drawerHideLabel,
			display: "Hide",
			variant: quiet,
		})
	})
}

func (s *Shell) drawerToggleButton(gtx layout.Context, p theme.Palette) layout.Dimensions {
	activePTY := s.terminalActive()
	tip := messages.StatusShowInspectionDrawer(shortcutText("Mod+Shift+D"), activePTY)
	if s.drawer.open {
		tip = messages.StatusHideInspectionDrawer(shortcutText("Mod+Shift+D"), activePTY)
	}
	return s.drawer.toggleTip.Layout(gtx, chrome.TooltipSpec{
		Shaper: s.shaper, Palette: p, Text: tip, Hovered: s.drawer.toggle.Hovered(), Focused: gtx.Focused(&s.drawer.toggle), AlignRight: true,
	}, func(gtx layout.Context) layout.Dimensions {
		return s.paintDrawerToggle(gtx, p, activePTY)
	})
}

func (s *Shell) paintDrawerToggle(gtx layout.Context, p theme.Palette, activePTY bool) layout.Dimensions {
	click := &s.drawer.toggle
	s.focus.drawn(gtx, click)
	kind := chrome.ButtonQuiet
	if s.drawer.open {
		kind = chrome.ButtonSecondary
	}
	note := "Toggle inspection drawer"
	if activePTY {
		note = "Toggle inspection drawer · Terminal session active"
	}
	dims := chrome.Clickable(gtx, click, p.Text, chrome.Dp(gtx, theme.RadiusControl), func(gtx layout.Context) layout.Dimensions {
		semantic.Button.Add(gtx.Ops)
		semantic.LabelOp(drawerToggleLabel).Add(gtx.Ops)
		semantic.DescriptionOp(note).Add(gtx.Ops)
		return s.drawDrawerToggleFace(gtx, p, kind, activePTY)
	})
	access.Add(gtx, image.Rectangle{Max: dims.Size}, platform.SemanticNode{
		ID: "drawer-toggle", Role: platform.RoleButton, Name: drawerToggleLabel,
		Description: note, Expandable: true, Expanded: s.drawer.open, Action: "activate",
	}, access.Actions{Click: click})
	return dims
}

func (s *Shell) drawDrawerToggleFace(gtx layout.Context, p theme.Palette, kind chrome.ButtonKind, activePTY bool) layout.Dimensions {
	if !activePTY {
		return chrome.TextButtonFace(gtx, s.shaper, chrome.TextButton{
			Click:   &s.drawer.toggle,
			Label:   drawerToggleLabel,
			Kind:    kind,
			Still:   s.still,
			Palette: p,
		})
	}
	dotSize := chrome.Dp(gtx, theme.DotSize)
	dotGap := chrome.Dp(gtx, theme.Space1)
	look := chrome.ResolveButtonLook(kind, false, s.drawer.toggle.Hovered(), p, theme.Hue{})
	padX := chrome.Dp(gtx, look.Inline)
	st := chrome.TextStyle{
		Face: platform.TitleFace, Weight: theme.WeightControl, Size: theme.SizeLabel,
		Leading: theme.LeadingTight, Tracking: theme.TrackingBody, Color: look.Ink, MaxLines: 1,
	}
	inner := gtx
	inner.Constraints.Min = image.Point{}
	call, textDims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
		return chrome.PaintText(gtx, s.shaper, st, drawerToggleLabel)
	})
	size := image.Pt(textDims.Size.X+dotGap+dotSize+2*padX, chrome.Dp(gtx, theme.ControlHeight))
	box := image.Rectangle{Max: size}
	radius := chrome.Dp(gtx, theme.RadiusControl)
	chrome.Cursor(gtx, box, pointer.CursorPointer)
	if look.Fill.A > 0 {
		chrome.FillRRect(gtx, look.Fill, box, radius)
	}
	if look.Edge.A > 0 {
		chrome.StrokeRRect(gtx, look.Edge, box, radius, chrome.Dp(gtx, theme.BorderWidth))
	}
	chrome.Place(gtx, image.Pt(padX, (size.Y-textDims.Size.Y)/2), call)
	dotX := padX + textDims.Size.X + dotGap
	dotY := (size.Y - dotSize) / 2
	chrome.FillRRect(gtx, p.AccentText, image.Rect(dotX, dotY, dotX+dotSize, dotY+dotSize), dotSize/2)
	return layout.Dimensions{Size: size}
}

func (s *Shell) drawerEscape(gtx layout.Context) {
	if !s.drawerDocked() || s.anyModal() || s.menuOpen() || s.sidebar.drawerOpen {
		return
	}
	if readEscape(gtx) {
		s.requestCloseDrawer()
		gtx.Execute(op.InvalidateCmd{})
	}
}

func (s *Shell) pollDrawerToggle(gtx layout.Context) bool {
	if s.drawerCovered() {
		return false
	}
	for {
		ev, ok := gtx.Event(key.Filter{Name: "D", Required: key.ModShortcut | key.ModShift})
		if !ok {
			return false
		}
		if k, isKey := ev.(key.Event); isKey && k.State == key.Press {
			s.ToggleDrawer()
			return true
		}
	}
}

func (s *Shell) quoteToComposer(snippet string) {
	if snippet == "" || s.parts.Composer == nil {
		return
	}
	if q, ok := s.parts.Composer.(Quoter); ok {
		q.InsertQuote(snippet)
	}
	if !s.drawer.wide && s.drawer.open {
		s.closeDrawerImmediate()
	}
	s.focus.request(s.parts.Composer.FocusTag())
	s.notices.transient("Quoted diff in composer.", s.now)
	if s.wake != nil {
		s.wake()
	}
}
