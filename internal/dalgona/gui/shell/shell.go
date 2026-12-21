//go:build gui

package shell

import (
	"image"
	"image/color"
	"time"

	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/text"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/editor"
	"github.com/gosuda/dalgona/internal/dalgona/gui/figure"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	transcriptLabel = "Transcript"
	dockLabel       = "Composer dock"
	skipLabel       = "Skip to transcript"
	backPrefix      = "Back to "
	helpRoute       = "help"
)

type Widget interface {
	Layout(gtx layout.Context, env Env) layout.Dimensions
}

type Panel interface {
	Widget
	Opened(r Route)
}

type Focusable interface {
	Widget
	FocusTag() event.Tag
}

type Request interface {
	Widget
	Showing() bool
	FocusReleased() bool
}

type Settler interface {
	Settle(env Env)
}

type Parts struct {
	Transcript Focusable
	Request    Request
	Composer   Focusable
	Panels     map[string]Panel
	Settlers   []Settler
}

type Config struct {
	Shaper           *text.Shaper
	Window           state.WindowID
	Submit           func(state.Intent)
	Announce         func(platform.Announcement)
	Clipboard        func() platform.ClipboardReader
	Wake             func()
	NewWindow        func()
	CloseWindow      func()
	SidebarWidth     int
	SidebarCollapsed bool
	OnSidebarChange  func(width int, collapsed bool)
	DrawerWidth      int
	OnDrawerChange   func(width int)
	Parts            Parts
}

type Frame struct {
	Theme    theme.Name
	View     *state.View
	Still    bool
	Inactive bool
	Opaque   bool
}

type frame struct {
	theme    theme.Name
	palette  theme.Palette
	view     *state.View
	still    bool
	inactive bool
	opaque   bool
	lanes    []lane
	open     *state.ThreadView
	request  dockRequest
	endpoint state.EndpointView
	env      Env
}

type composerPlacement struct {
	viewport image.Rectangle
	thread   state.ThreadKey
	queued   int
}

type Shell struct {
	shaper        *text.Shaper
	window        state.WindowID
	submitTo      func(state.Intent)
	announced     func(platform.Announcement)
	clipboard     func() platform.ClipboardReader
	wake          func()
	newWindow     func()
	closeWindow   func()
	exitPrefix    string
	exitText      string
	commands      access.WindowCommands
	commandValues map[string]any
	tooltips      []*chrome.Tooltip
	parts         Parts
	view          *state.View

	open        state.ThreadKey
	back        returnPoint
	switching   switching
	nextRequest requestControl

	nav         navigator
	sidebar     sidebarState
	drawer      drawerState
	palette     commandPalette
	band        band
	notices     noticeStack
	subagents   subagentDock
	panel       panelHost
	focus       focusTrack
	channels    channels
	pendingFind bool

	headerList       layout.List
	headerBar        chrome.Scrollbar
	dock             layout.List
	dockOwner        dockRequest
	composerPosition composerPlacement
	composerDelta    int
	panelBody        layout.List
	noteList         layout.List
	emptyMark        *figure.Canvas
	titleBtn         widget.Clickable
	titleTip         chrome.Tooltip
	renaming         bool
	renameEd         *editor.Editor
	renameInput      *platform.EditorInput
	renameFor        state.ThreadKey
	renameSeq        uint64
	backTo           widget.Clickable
	skip             widget.Clickable
	start            widget.Clickable
	archived         widget.Clickable
	menu             threadMenu
	apps             appMenu
	context          string
	connects         map[client.EndpointID]*widget.Clickable
	now              time.Time
	still            bool

	composerUsable bool
	inspectW       int

	close       closeFlow
	keepOpen    widget.Clickable
	closeAnyway widget.Clickable
}

func New(c Config) *Shell {
	return &Shell{
		shaper:      c.Shaper,
		window:      c.Window,
		submitTo:    c.Submit,
		announced:   c.Announce,
		clipboard:   c.Clipboard,
		wake:        c.Wake,
		newWindow:   c.NewWindow,
		closeWindow: c.CloseWindow,
		parts:       c.Parts,
		nav:         newNavigator(),
		sidebar:     newSidebarState(c.SidebarWidth, c.SidebarCollapsed, c.OnSidebarChange),
		drawer:      newDrawerState(c.DrawerWidth, c.OnDrawerChange),
		notices:     newNoticeStack(),
		focus:       newFocusTrack(),
		headerList:  layout.List{Axis: layout.Vertical},
		dock:        layout.List{Axis: layout.Vertical},
		panelBody:   layout.List{Axis: layout.Vertical},
		noteList:    layout.List{Axis: layout.Vertical},
		connects:    map[client.EndpointID]*widget.Clickable{},
	}
}

func (s *Shell) Open() state.ThreadKey { return s.open }

func (s *Shell) Show(key state.ThreadKey) { s.beginSwitch(switchPlan{to: key}) }

func (s *Shell) Adopt(key state.ThreadKey) { s.open = key }

func (s *Shell) submit(i state.Intent) {
	if s.submitTo != nil {
		s.submitTo(i)
	}
}

func (s *Shell) draftKey(k state.ThreadKey) state.DraftKey {
	return state.DraftKey{Endpoint: k.Endpoint, Window: s.window, Thread: k.Thread}
}

func (s *Shell) prepare(fr Frame) frame {
	s.view = fr.View
	s.still = fr.Still
	s.settleSwitch()
	if s.nav.source != fr.View {
		clear(s.nav.entries[:cap(s.nav.entries)])
		s.nav.source = fr.View
		s.nav.prepared = projectLanes(fr.View)
		s.nav.prune()
	}
	return s.workspaceFrame(fr)
}

func (s *Shell) workspaceFrame(fr Frame) frame {
	f := frame{theme: fr.Theme, palette: fr.Theme.Palette(), view: fr.View, still: fr.Still, inactive: fr.Inactive, opaque: fr.Opaque, lanes: s.nav.prepared}
	s.clearMissing(f)
	if s.open.Thread != "" {
		if s.sidebar.firstThread {
			s.sidebar.firstThread = false
			s.sidebar.collapsed = true
			s.sidebar.wideSlide.Jump(0)
		}
		f.open, _ = fr.View.Thread(s.open)
		f.endpoint = endpointOf(fr.View, s.open.Endpoint)
	}
	f.request = s.currentRequest()
	f.env = Env{
		Theme: fr.Theme, Shaper: s.shaper, View: fr.View, Submit: s.submit, Window: s.window, Thread: s.open,
		Navigate:    func(k state.ThreadKey) { s.beginSwitch(switchPlan{to: k, child: true}) },
		Open:        func(r Route) { s.openPanel(r, nil) },
		Close:       s.closePanel,
		CloseWindow: s.exit,
		Quote:       s.quoteToComposer,
		Announce:    s.announce,
		Clipboard:   s.clipboard,
		Wake:        s.wake,
		Still:       fr.Still,
		Opaque:      fr.Opaque,
		Inactive:    fr.Inactive,
		Deciding:    f.request.key.Request != "",
	}
	s.composerUsable = usableComposer(f)
	return f
}

func (s *Shell) withWindowCommands(gtx layout.Context) layout.Context {
	if s.commandValues == nil {
		s.commandValues = map[string]any{access.WindowCommandsKey: &s.commands}
	}
	if gtx.Values == nil {
		gtx.Values = s.commandValues
	} else {
		gtx.Values[access.WindowCommandsKey] = &s.commands
	}
	gtx.Values[chrome.TooltipsKey] = &s.tooltips
	if s.commands.Focus == nil {
		s.commands.Focus = s.focus.focusedNow
	}
	return gtx
}

func (s *Shell) Layout(gtx layout.Context, fr Frame) bool {
	s.now = gtx.Now
	s.syncDrawerViewport(gtx)
	s.syncSidebarViewport(gtx)
	f := s.prepare(fr)
	gtx = s.withWindowCommands(gtx)
	s.focus.begin(gtx)
	for _, p := range s.parts.Settlers {
		p.Settle(f.env)
	}
	confirmed := s.update(gtx, f)
	if s.open != f.env.Thread {
		f = s.workspaceFrame(fr)
		gtx.Execute(op.InvalidateCmd{})
	}
	s.syncSidebarViewport(gtx)
	s.inspectW = s.inspectionWidth(gtx)
	if s.pendingFind {
		f.env.FindRequested = true
		s.pendingFind = false
	}
	f.env.Modal = s.modal()
	f.env.TextInputFocused = s.textInputFocused(gtx) || s.menuOpen()
	background := gtx
	if f.env.Modal {
		background = access.Hide(gtx)
	}
	chrome.FillRect(gtx, f.palette.Canvas, image.Rectangle{Max: gtx.Constraints.Max})
	s.layoutWorkspace(background, f)
	s.drawerEscape(gtx)
	s.overlay(gtx, f)
	if len(s.tooltips) > 0 {
		s.dismissTooltips(gtx)
	}
	s.focus.end(gtx, s.restoreTarget(), f.env.Modal || s.waitForDestination(&f))
	s.flushAnnouncements()
	if due := s.nextWakeup(gtx.Now); due.After(gtx.Now) {
		gtx.Execute(op.InvalidateCmd{At: due})
	}
	return confirmed
}

func (s *Shell) dismissTooltips(gtx layout.Context) {
	if readEscape(gtx) {
		for _, tip := range s.tooltips {
			tip.Dismiss()
		}
		gtx.Execute(op.InvalidateCmd{})
	}
	clear(s.tooltips)
	s.tooltips = s.tooltips[:0]
}

func (s *Shell) nextWakeup(now time.Time) time.Time {
	due := s.channels.announcer.Due()
	if exp := s.notices.nextExpiry(); !exp.IsZero() && (due.IsZero() || exp.Before(due)) {
		due = exp
	}
	if sub := s.subagents.nextDue(now); !sub.IsZero() && (due.IsZero() || sub.Before(due)) {
		due = sub
	}
	if due.After(now) {
		return due
	}
	return time.Time{}
}

func (s *Shell) update(gtx layout.Context, f frame) bool {
	s.readExit(gtx)
	s.commands.Focus = nil
	s.trackContext(gtx)
	s.updateSidebar(gtx)
	s.updateSidebarResize(gtx)
	s.updateDrawer(gtx)
	s.updatePalette(gtx, f)
	s.updateLanes(gtx, f.lanes)
	s.updateHeader(gtx, f)
	s.updateAppMenu(gtx)
	s.updateWorkspace(gtx)
	s.updateRequestControl(gtx, f)
	confirmed := s.updateModals(gtx)
	s.updateKeys(gtx, f)
	s.notices.update(gtx, s, f)
	s.subagents.update(gtx, s, f)
	if s.parts.Request != nil && s.parts.Request.FocusReleased() && !s.focus.restoring && s.open == f.env.Thread {
		s.focus.request(s.restoreTarget())
	}
	return confirmed
}

func (s *Shell) shellEscape(gtx layout.Context) bool {
	owned := s.close.asking() || s.switching.asking() || s.panel.showingBuiltin() || s.menuOpen() && !s.panel.active() && !s.transcriptModal()
	return owned && readEscape(gtx)
}

func (s *Shell) menuOpen() bool { return s.menu.open || s.apps.open || s.band.folderOpen }

func (s *Shell) updateModals(gtx layout.Context) bool {
	escape := s.shellEscape(gtx)
	closing, asking, status := s.close.asking(), s.switching.asking(), s.panel.showingBuiltin()
	confirmed := s.updateClose(gtx, escape && closing)
	s.updateSwitch(gtx, escape && !closing)
	s.updateStatusPanel(gtx, escape && !closing && !asking)
	if escape && !closing && !asking && !status {
		s.dismissMenus()
	}
	s.sidebarEscape(gtx)
	return confirmed
}

func usableComposer(f frame) bool {
	return f.open != nil && f.endpoint.Phase == client.PhaseConnected
}

func textInputOwnerFocused(gtx layout.Context, target any) bool {
	owner, ok := target.(TextInputOwner)
	return ok && owner.TextInputFocused(gtx)
}

func (s *Shell) textInputFocused(gtx layout.Context) bool {
	return s.composerFocused(gtx) || s.sidebar.filterFocused(gtx) || s.palette.focused(gtx) || s.renameFocused(gtx) || s.panelTextInputFocused(gtx) || s.partTextInputFocused(gtx)
}

func (s *Shell) partTextInputFocused(gtx layout.Context) bool {
	return textInputOwnerFocused(gtx, s.parts.Transcript) || textInputOwnerFocused(gtx, s.parts.Request) || textInputOwnerFocused(gtx, s.parts.Composer)
}

func (s *Shell) panelTextInputFocused(gtx layout.Context) bool {
	if s.drawer.open && textInputOwnerFocused(gtx, s.drawer.panel) {
		return true
	}
	return s.panel.open && textInputOwnerFocused(gtx, s.panel.panel)
}

func (s *Shell) updateKeys(gtx layout.Context, f frame) {
	if s.updateGlobalShortcuts(gtx, f) {
		return
	}
	if s.anyModal() || s.textInputFocused(gtx) {
		return
	}
	for {
		e, ok := gtx.Event(key.Filter{Name: "?", Optional: key.ModShift})
		if !ok {
			return
		}
		if k, isKey := e.(key.Event); isKey && k.State == key.Press {
			s.openPanel(Route{Panel: helpRoute, Thread: s.open, Context: s.helpContext(gtx)}, nil)
			return
		}
	}
}

func (s *Shell) helpContext(gtx layout.Context) string {
	switch {
	case s.requestShowing():
		return contextRequest
	case s.parts.Transcript != nil && gtx.Focused(s.parts.Transcript.FocusTag()), s.open.Thread != "":
		return contextTranscript
	}
	return ""
}

func (s *Shell) composerFocused(gtx layout.Context) bool {
	return s.parts.Composer != nil && gtx.Focused(s.parts.Composer.FocusTag())
}

func (s *Shell) modal() bool {
	return s.liveModal(s.drawer.wide)
}

func (s *Shell) transcriptModal() bool {
	owner, ok := s.parts.Transcript.(ModalOwner)
	return ok && owner.ModalActive()
}

func (s *Shell) inspectionWidth(gtx layout.Context) int {
	if !s.transcriptModal() || !s.drawer.wide {
		return 0
	}
	return s.liveDividerLimits(gtx).inspectionFull
}

func (s *Shell) reviewInspection() int {
	return s.inspectW
}

func (s *Shell) nextRequestWidget(f frame) func(layout.Context) (layout.Dimensions, event.Tag) {
	if s.parts.Request == nil {
		return nil
	}
	return func(gtx layout.Context) (layout.Dimensions, event.Tag) {
		dims := s.nextRequestButton(gtx, f)
		if s.nextRequest.click == nil || dims.Size.X <= 0 || dims.Size.Y <= 0 || !gtx.Enabled() {
			return dims, nil
		}
		return dims, s.nextRequest.click
	}
}

func (s *Shell) anyModal() bool {
	return s.modal() || s.transcriptModal()
}

func (s *Shell) updateWorkspace(gtx layout.Context) {
	if pressed(gtx, &s.skip, false) && s.parts.Transcript != nil {
		gtx.Execute(key.FocusCmd{Tag: s.parts.Transcript.FocusTag()})
	}
	if pressed(gtx, &s.start, s.panel.showing(newRoute)) {
		s.openPanel(Route{Panel: newRoute}, &s.start)
	}
	for id, c := range s.connects {
		if c.Clicked(gtx) {
			s.submit(state.Connect{Endpoint: id})
		}
	}
}

func (s *Shell) layoutColumns(gtx layout.Context, f frame) {
	size := gtx.Constraints.Max
	s.sidebar.wideSlide.Set(s.sidebarTarget(), f.still)
	progress := s.sidebar.wideSlide.Value(gtx, f.still)
	w := s.drawerLayoutWidths(gtx, progress)
	layout.Flex{Axis: layout.Horizontal}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return s.sidebarColumn(gtx, f, w.sidebarFull, w.sidebarShown, size.Y)
		}),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return s.workspaceColumn(gtx, f)
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return s.drawerColumn(gtx, f, w.drawerFull, w.drawerShown, size.Y)
		}),
	)
	if !s.sidebar.collapsed && progress >= 1 && w.sidebarShown > 0 {
		s.paintResizeEdge(gtx, f.palette, w.sidebarShown, size.Y)
	}
	if s.drawerDocked() && !s.drawer.slide.Active() && w.drawerShown > 0 {
		s.paintDrawerResizeEdge(gtx, f.palette, size.X-w.drawerShown, size.Y)
	}
}

func (s *Shell) sidebarColumn(gtx layout.Context, f frame, fullW, shownW, height int) layout.Dimensions {
	if shownW <= 0 {
		return layout.Dimensions{}
	}
	box := clip.Rect(image.Rect(0, 0, shownW, height)).Push(gtx.Ops)
	off := op.Offset(image.Pt(shownW-fullW, 0)).Push(gtx.Ops)
	navGtx := gtx
	navGtx.Constraints = layout.Exact(image.Pt(fullW, height))
	s.navigation(navGtx, f, height)
	off.Pop()
	box.Pop()
	return layout.Dimensions{Size: image.Pt(shownW, height)}
}

func (s *Shell) workspaceHeader(gtx layout.Context, f frame, limit int, call op.CallOp, header layout.Dimensions) layout.Dimensions {
	if header.Size.Y <= limit {
		s.headerList.Position = layout.Position{}
		call.Add(gtx.Ops)
		return header
	}
	gtx.Constraints.Max.Y = limit
	return s.headerBar.LayoutList(gtx, f.palette, &s.headerList, 1, func(gtx layout.Context, _ int) layout.Dimensions {
		call.Add(gtx.Ops)
		return header
	})
}

func (s *Shell) readerInset(gtx layout.Context, f frame) int {
	if f.env.Deciding {
		return 0
	}
	if reader, ok := s.parts.Transcript.(ReaderControls); ok && s.open.Thread != "" {
		return reader.ReaderInset(gtx)
	}
	return 0
}

func (s *Shell) reviewColumn(gtx layout.Context, f frame) layout.Dimensions {
	if s.parts.Request != nil {
		env := f.env
		env.Modal = true
		_, _ = chrome.Record(access.Hide(gtx.Disabled()), func(gtx layout.Context) layout.Dimensions { return s.parts.Request.Layout(gtx, env) })
	}
	env := f.env
	env.Docked, env.InspectionWidth = false, 0
	env.NextRequest = s.nextRequestWidget(f)
	if s.parts.Transcript == nil {
		return layout.Dimensions{}
	}
	return s.parts.Transcript.Layout(gtx, env)
}

func (s *Shell) workspaceColumn(gtx layout.Context, f frame) layout.Dimensions {
	size := gtx.Constraints.Max
	readerW := max(0, size.X-s.reviewInspection())
	slots := f.slots(gtx)
	head := gtx
	head.Constraints.Min = image.Pt(readerW, 0)
	head.Constraints.Max.X = readerW
	if s.open.Thread != "" && readerW <= chrome.Dp(gtx, theme.WindowMinWidth) && size.Y <= chrome.Dp(gtx, theme.WindowMinHeight) {
		head.Constraints.Min.Y = slots.header
	}
	if f.env.Deciding {
		head.Constraints.Max.Y = slots.header
	}
	call, natural := chrome.Record(head, func(gtx layout.Context) layout.Dimensions { return s.header(gtx, f) })
	limit := min(slots.header, natural.Size.Y)
	inset := s.readerInset(gtx, f)
	dockGtx := gtx
	available := max(0, size.Y-limit-slots.reader)
	dockHeight := min(available, max(chrome.Dp(gtx, theme.ControlHeight), available-inset))
	dockGtx.Constraints = layout.Constraints{Max: image.Pt(readerW, dockHeight)}
	dockCall, dock := chrome.Record(dockGtx, func(gtx layout.Context) layout.Dimensions {
		return chrome.FrostedBar(gtx, chrome.BarStyle{Theme: f.theme, Edge: chrome.BarTop, Opaque: f.opaque}, func(gtx layout.Context) layout.Dimensions {
			return s.dockRegion(gtx, f, color.NRGBA{})
		})
	})
	limit = min(limit, max(chrome.Dp(gtx, theme.ControlHeight), size.Y-slots.reader-dock.Size.Y-inset))
	header := s.workspaceHeader(head, f, limit, call, natural)
	surface := gtx
	surface.Constraints = layout.Exact(image.Pt(size.X, max(0, size.Y-header.Size.Y-dock.Size.Y)))
	func() {
		defer op.Offset(image.Pt(0, header.Size.Y)).Push(gtx.Ops).Pop()
		landmark(surface, transcriptLabel, f.palette.Canvas, func(gtx layout.Context) layout.Dimensions {
			return s.transcript(gtx, f)
		})
	}()
	chrome.Place(gtx, image.Pt(0, size.Y-dock.Size.Y), dockCall)
	if s.readerInset(gtx, f) != inset {
		gtx.Execute(op.InvalidateCmd{})
	}
	return layout.Dimensions{Size: size}
}

func (s *Shell) layoutWorkspace(gtx layout.Context, f frame) {
	s.apps.ground, s.apps.window = 0, gtx.Constraints.Max
	if s.transcriptModal() && !s.drawer.wide {
		s.reviewColumn(gtx, f)
		return
	}
	if s.sidebar.narrow && !s.drawer.wide {
		s.workspaceColumn(gtx, f)
	} else {
		s.layoutColumns(gtx, f)
	}
	if s.sidebar.narrow {
		s.layoutNarrowDrawer(gtx, f)
	}
}

func (s *Shell) transcript(gtx layout.Context, f frame) layout.Dimensions {
	gtx.Constraints.Min.X = gtx.Constraints.Max.X
	call, _ := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions { return s.skipLink(gtx, f) })
	defer call.Add(gtx.Ops)
	if stalled(f.open) && f.open.HistoryID == "" {
		dims := s.workspaceText(gtx, f, workspaceNote{kicker: "THREAD NOT OPEN", title: messages.CommandThreadDidNotOpen(textinput.Escaped(s.openTitle(f)))})
		dims.Size = gtx.Constraints.Constrain(dims.Size)
		return dims
	}
	if s.open.Thread != "" && s.parts.Transcript != nil {
		if !f.env.Modal {
			s.focus.drawn(gtx, s.parts.Transcript.FocusTag())
		}
		env := f.env
		if iw := s.reviewInspection(); iw > 0 && !f.env.Modal {
			env.Docked = true
			env.InspectionWidth = iw
			env.Modal = false
		}
		dims := s.parts.Transcript.Layout(gtx, env)
		dims.Size = gtx.Constraints.Constrain(dims.Size)
		return dims
	}
	return s.noteList.Layout(gtx, 1, func(gtx layout.Context, _ int) layout.Dimensions {
		return s.workspaceText(gtx, f, workspaceNote{kicker: "NO THREAD OPEN", title: "Pick a thread or start a new one", explanation: emptyExplanation(f), showMark: true, actions: func(gtx layout.Context) layout.Dimensions { return s.emptyActions(gtx, f) }})
	})
}

func (s *Shell) skipLink(gtx layout.Context, f frame) layout.Dimensions {
	if s.parts.Transcript == nil {
		return layout.Dimensions{}
	}
	gtx.Constraints.Min = image.Point{}
	if gtx.Focused(&s.skip) {
		return s.control(gtx, f.palette, button{click: &s.skip, label: skipLabel, variant: secondary})
	}
	s.focus.drawn(gtx, &s.skip)
	dims := s.skip.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		semantic.Button.Add(gtx.Ops)
		semantic.LabelOp(skipLabel).Add(gtx.Ops)
		return layout.Dimensions{Size: image.Pt(chrome.Dp(gtx, theme.TargetMin), 1)}
	})
	access.Add(gtx, image.Rectangle{Max: dims.Size}, platform.SemanticNode{Role: platform.RoleButton, Name: skipLabel, Action: "activate"}, access.Actions{Click: &s.skip})
	return dims
}

type workspaceNote struct {
	kicker, title, explanation string
	showMark                   bool
	actions                    layout.Widget
}

func (s *Shell) workspaceText(gtx layout.Context, f frame, n workspaceNote) layout.Dimensions {
	p := f.palette
	kicker := chrome.TextStyle{Face: platform.TitleFace, Weight: theme.WeightControl, Size: theme.SizeCaption, Leading: theme.LeadingLabel, Tracking: theme.TrackingCaption, Color: p.Dim}
	heading := chrome.TextStyle{Face: platform.TitleFace, Weight: theme.WeightTitle, Size: theme.SizeTitle, Leading: theme.LeadingCardTitle, Tracking: theme.TrackingDisplay, Color: p.Text}
	note := chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeBody, Leading: theme.LeadingBody, Tracking: theme.TrackingBody, Color: p.Dim}
	laneX, laneW := s.workspaceLane(gtx)
	defer op.Offset(image.Pt(laneX, 0)).Push(gtx.Ops).Pop()
	gtx.Constraints.Min.X, gtx.Constraints.Max.X = laneW, laneW
	return layout.Inset{Top: logical(theme.Space8)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		var children []layout.FlexChild
		if n.showMark {
			children = append(children,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return row(gtx, theme.Space3,
						func(gtx layout.Context) layout.Dimensions {
							return drawMark(gtx, s.shaper, f.theme, Mark{Size: theme.EmptyMarkSize, State: CandyIntact, Status: candyWordReady}, &s.emptyMark)
						},
						func(gtx layout.Context) layout.Dimensions {
							return chrome.PaintText(gtx, s.shaper, note, candyWordReady)
						},
					)
				}),
				layout.Rigid(layout.Spacer{Height: logical(theme.Space4)}.Layout),
			)
		}
		children = append(children,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return chrome.DrawText(gtx, s.shaper, kicker, n.kicker) }),
			layout.Rigid(layout.Spacer{Height: logical(theme.Space3)}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return chrome.DrawText(gtx, s.shaper, heading, n.title) }),
		)
		if n.actions != nil {
			children = append(children,
				layout.Rigid(layout.Spacer{Height: logical(theme.Space4)}.Layout),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions { return chrome.DrawText(gtx, s.shaper, note, n.explanation) }),
				layout.Rigid(layout.Spacer{Height: logical(theme.Space6)}.Layout),
				layout.Rigid(n.actions),
			)
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
	})
}

func anyConnected(f frame) bool {
	for _, ep := range f.view.Endpoints() {
		if ep.Phase == client.PhaseConnected {
			return true
		}
	}
	return false
}

func emptyExplanation(f frame) string {
	if anyConnected(f) {
		return "Select a thread in the list to continue."
	}
	return "No endpoint has a live connection. Connect one to see its threads."
}

func (s *Shell) emptyActions(gtx layout.Context, f frame) layout.Dimensions {
	p := f.palette
	busy := s.panel.showing(newRoute)
	items := []layout.Widget{func(gtx layout.Context) layout.Dimensions {
		return s.control(gtx, p, button{click: &s.start, label: startLabel, variant: s.startVariant(), hue: f.theme.Point(""), busy: busy, note: busyNote(busy)})
	}}
	if !anyConnected(f) {
		items = append(items, s.connectButtons(f)...)
	}
	return wrapRow(gtx, theme.Space3, items...)
}

func (s *Shell) startVariant() variant {
	if s.modal() {
		return secondary
	}
	return pointed
}

func (s *Shell) connectButtons(f frame) []layout.Widget {
	var items []layout.Widget
	for _, l := range f.lanes {
		ep := l.endpoint
		if !reconnectable(ep.Phase) && ep.Phase != client.PhaseIdle {
			continue
		}
		c, ok := s.connects[ep.ID]
		if !ok {
			c = new(widget.Clickable)
			s.connects[ep.ID] = c
		}
		label := messages.CommandConnectEndpoint(ep.Label)
		items = append(items, func(gtx layout.Context) layout.Dimensions {
			return s.control(gtx, f.palette, button{click: c, label: label, variant: secondary})
		})
	}
	return items
}

func (s *Shell) dockRegion(gtx layout.Context, f frame, ground color.NRGBA) layout.Dimensions {
	if s.dockOwner != f.request {
		s.dockOwner = f.request
		s.dock.Position = layout.Position{}
	}
	return landmark(gtx, dockLabel, ground, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		budget := gtx.Constraints.Max.Y
		s.composerDelta = 0
		before := s.dock.Position.Offset
		dims := s.dock.Layout(gtx, 1, func(gtx layout.Context, _ int) layout.Dimensions { return s.dockContent(gtx, f, budget) })
		pos := &s.dock.Position
		if s.composerDelta != 0 && before == pos.Offset {
			delta := max(-pos.Offset, min(s.composerDelta, max(0, -pos.OffsetLast)))
			if delta != 0 {
				pos.Offset += delta
				pos.BeforeEnd = true
				gtx.Execute(op.InvalidateCmd{})
			}
		}
		return dims
	})
}

func (s *Shell) dockPaddingX(gtx layout.Context) int {
	if s.sidebar.narrow {
		return chrome.Dp(gtx, theme.Space3)
	}
	return chrome.Dp(gtx, theme.Space6)
}

func (s *Shell) workspaceLane(gtx layout.Context) (int, int) {
	width := gtx.Constraints.Max.X
	lane := min(max(0, width-2*s.dockPaddingX(gtx)), chrome.Dp(gtx, theme.TranscriptMaxWidth))
	return (width - lane) / 2, lane
}

type dockBudget struct {
	padTop, padBottom int
	above, gap        int
	requestHeight     int
	requestFirst      bool
}

func (s *Shell) sizeDock(gtx layout.Context, env *Env, b *dockBudget, budget, subHeight int) {
	if subHeight > 0 {
		b.above += subHeight + chrome.Dp(gtx, theme.Space2)
	}
	env.Modal = s.anyModal()
	env.CompletionHeight = max(0, s.apps.window.Y-budget)
	b.gap = chrome.Dp(gtx, theme.Space3)
	if !env.Deciding {
		env.ComposerHeight = max(0, budget-b.padTop-b.padBottom)
		b.requestHeight = max(0, env.ComposerHeight-b.above)
		return
	}
	env.ComposerHeight = max(0, minimumDockHeight(gtx)-b.padTop-b.padBottom)
	if s.parts.Composer == nil {
		env.ComposerHeight, b.gap = 0, 0
	}
	var padding int
	b.requestHeight, padding, b.requestFirst = requestSpace(gtx, budget, b.above, env.ComposerHeight+b.gap)
	if !b.requestFirst {
		b.padTop = min(b.padTop, padding/2)
		b.padBottom = padding - b.padTop
	}
}

func (b dockBudget) composerGap(requestHeight, composerHeight int) int {
	if requestHeight > 0 && composerHeight > 0 && !b.requestFirst {
		return b.gap
	}
	return 0
}

func (s *Shell) dockContent(gtx layout.Context, f frame, budget int) layout.Dimensions {
	width := gtx.Constraints.Max.X
	laneX, laneW := s.workspaceLane(gtx)
	b := dockBudget{
		padTop:    chrome.Dp(gtx, theme.Space3),
		padBottom: chrome.Dp(gtx, theme.Space4),
	}
	laneMaxY := max(0, gtx.Constraints.Max.Y-b.padTop-b.padBottom)
	laneGtx := gtx
	laneGtx.Constraints = layout.Constraints{Min: image.Pt(laneW, 0), Max: image.Pt(laneW, laneMaxY)}
	alerts := s.notices.measure(laneGtx, s, f, platform.RoleAlert)
	statusGtx := laneGtx
	statusGtx.Constraints.Max.Y = max(0, laneMaxY-alerts.size.Y)
	status := s.notices.measure(statusGtx, s, f, platform.RoleStatus)
	subCall, sub := chrome.Record(laneGtx, func(gtx layout.Context) layout.Dimensions { return s.subagents.layout(gtx, s, f) })
	notices := alerts.size.Y + status.size.Y
	dockEnv := f.env
	b.above = notices
	s.sizeDock(gtx, &dockEnv, &b, budget, sub.Size.Y)
	requestGtx := laneGtx
	requestGtx.Constraints.Max.Y = b.requestHeight
	subTop := b.padTop + notices
	y := b.padTop + b.above
	requestCall, request := chrome.Record(requestGtx, func(gtx layout.Context) layout.Dimensions { return s.layoutPart(gtx, dockEnv, s.parts.Request) })
	if dockEnv.Deciding {
		dockEnv.ComposerHeight = max(dockEnv.ComposerHeight, budget-y-b.padBottom-request.Size.Y-b.gap)
	}
	composerCall, composer := chrome.Record(laneGtx, func(gtx layout.Context) layout.Dimensions { return s.layoutPart(gtx, dockEnv, s.parts.Composer) })
	s.flushAnnouncements()
	requestTop := y
	if b.requestFirst {
		requestTop = 0
		b.padTop += request.Size.Y
		subTop += request.Size.Y
	}
	alerts.place(gtx, image.Pt(laneX, b.padTop), s.channels.alert)
	status.place(gtx, image.Pt(laneX, b.padTop+alerts.size.Y), s.channels.status)
	if sub.Size.Y > 0 {
		chrome.Place(gtx, image.Pt(laneX, subTop), subCall)
	}
	if s.parts.Composer != nil && !dockEnv.Modal {
		s.focus.drawn(gtx, s.parts.Composer.FocusTag())
	}
	if request.Size.Y > 0 {
		chrome.Place(gtx, image.Pt(laneX, requestTop), requestCall)
		y += request.Size.Y
	}
	y += b.composerGap(request.Size.Y, composer.Size.Y)
	s.revealComposer(gtx, dockEnv, composerCall, image.Rect(0, -y, laneW, budget-y))
	chrome.Place(gtx, image.Pt(laneX, y), composerCall)
	y += composer.Size.Y + b.padBottom
	return layout.Dimensions{Size: image.Pt(width, y)}
}

func (s *Shell) revealComposer(gtx layout.Context, env Env, call op.CallOp, viewport image.Rectangle) {
	if env.Modal || env.Deciding || s.notices.dismissing != "" || !s.composerFocused(gtx) {
		s.composerPosition = composerPlacement{}
		return
	}
	current := composerPlacement{viewport: viewport, thread: env.Thread, queued: s.queued(env.Thread)}
	if current == s.composerPosition {
		return
	}
	s.composerPosition = current
	visible := viewport.Add(image.Pt(0, s.dock.Position.Offset))
	s.composerDelta = chrome.FocusScroll(call, visible.Inset(chrome.FocusOutset(gtx)), chrome.FocusBoundsTag(s.parts.Composer.FocusTag()))
}

func (s *Shell) layoutPart(gtx layout.Context, env Env, w Widget) layout.Dimensions {
	if w == nil {
		return layout.Dimensions{}
	}
	return w.Layout(gtx, env)
}

func (s *Shell) control(gtx layout.Context, p theme.Palette, b button) layout.Dimensions {
	b.still = s.still
	s.focus.drawn(gtx, b.click)
	return drawButton(gtx, s.shaper, p, b)
}
