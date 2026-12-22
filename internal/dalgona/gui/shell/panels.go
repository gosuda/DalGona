//go:build gui

package shell

import (
	"cmp"
	"image"
	"slices"

	"gioui.org/gesture"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const closeLabel = "Close"

type panelHost struct {
	route          Route
	panel          Panel
	opener         event.Tag
	entry          overlayEntry
	open           bool
	scrim          int
	scrimClick     gesture.Click
	cardGuard      int
	motion         overlayHost
	pointerDismiss bool
	bodyBar        chrome.Scrollbar
	done           widget.Clickable
	folder         widget.Selectable
}

func (h *panelHost) active() bool { return h.open }

func (h *panelHost) showing(name string) bool { return h.open && h.route.Panel == name }

func (h *panelHost) showingBuiltin() bool {
	return h.showing(statusRoute) || h.showing(sandboxRoute)
}

func (s *Shell) OpenPanel(r Route) {
	s.openPanel(r, nil)
}

func (s *Shell) openPanel(r Route, opener event.Tag) {
	s.openPanelEntry(r, opener, originEntry(opener, s.now))
}

func (s *Shell) openPanelEntry(r Route, opener event.Tag, activation overlayEntry) {
	if isDrawerRoute(r.Panel) {
		s.openDrawerEntry(r, opener, activation)
		return
	}
	if r.Panel == statusRoute || r.Panel == sandboxRoute {
		s.menu.open, s.apps.open, s.palette.open, s.band.folderOpen = false, false, false, false
		s.focus.cancelRestore()
		s.panel = panelHost{route: r, opener: opener, open: true, folder: s.panel.folder, motion: s.panel.motion}
		s.panel.motion.beginEntry(r.Panel, activation)
		s.focus.request(&s.panel.done)
		return
	}
	p, ok := s.parts.Panels[r.Panel]
	if !ok {
		s.notices.localError(messages.StatusPanelUnavailable(r.Panel))
		return
	}
	s.menu.open, s.apps.open, s.palette.open, s.band.folderOpen = false, false, false, false
	s.focus.cancelRestore()
	s.panel = panelHost{route: r, panel: p, opener: opener, open: true, entry: activation, folder: s.panel.folder, motion: s.panel.motion}
	s.panel.motion.beginEntry(r.Panel, activation)
	p.Opened(r)
}

func (s *Shell) closeModalPanel() {
	if !s.panel.open {
		return
	}
	s.focus.restore(s.panel.opener)
	s.panel.open, s.panel.panel = false, nil
}

func (s *Shell) closePanel() {
	if s.panel.open {
		s.closeModalPanel()
		return
	}
	s.requestCloseDrawer()
}

func (s *Shell) restoreTarget() event.Tag {
	switch {
	case s.open.Thread == "":
		return &s.start
	case s.parts.Composer != nil && s.composerUsable:
		return s.parts.Composer.FocusTag()
	case s.parts.Transcript != nil:
		return s.parts.Transcript.FocusTag()
	}
	return nil
}

func (s *Shell) updateStatusPanel(gtx layout.Context, escape bool) {
	if !s.panel.showingBuiltin() {
		return
	}
	done := s.panel.done.Clicked(gtx)
	pointerDismiss := s.panelScrimClicked(gtx)
	if done && PointerOrigin(&s.panel.done, gtx.Now) {
		pointerDismiss = true
	}
	if pointerDismiss {
		s.panel.motion.beginExit(s.panel.route.Panel)
	}
	if pointerDismiss || done || escape {
		s.closePanel()
	}
}

func (s *Shell) panelScrimClicked(gtx layout.Context) bool {
	scrimClicked := false
	for {
		ev, ok := s.panel.scrimClick.Update(gtx.Source)
		if !ok {
			break
		}
		if ev.Kind == gesture.KindClick {
			scrimClicked = true
		}
	}
	return scrimClicked
}

func (s *Shell) overlay(gtx layout.Context, f frame) {
	live := s.liveOverlayID()
	if live == "" {
		s.paintOverlayExit(gtx, f)
		return
	}
	id := s.liveMotionID(live)
	if s.panel.motion.exiting && s.panel.motion.id != id {
		s.panel.motion.reset()
	}
	s.block(gtx)
	if live == panelOverlayID || live == drawerOverlayID {
		s.panel.motion.begin(id, s.externalEntry(live))
		s.layoutExternalPanel(gtx, f)
		return
	}
	entry := entrySettled
	if live == switchOverlayID {
		entry = s.switching.ask.entry
	}
	s.panel.motion.begin(live, entry)
	s.layoutCardOwner(gtx, f, live)
}

func (s *Shell) externalEntry(live string) overlayEntry {
	if live == panelOverlayID {
		return s.panel.entry
	}
	return s.drawer.entry
}

func (s *Shell) paintOverlayExit(gtx layout.Context, f frame) {
	if s.panel.motion.exiting {
		s.panel.motion.paintExit(gtx, f)
	} else if !s.drawer.open {
		s.panel.motion.reset()
	}
}

func (s *Shell) layoutCardOwner(gtx layout.Context, f frame, live string) {
	switch live {
	case closeOverlayID:
		s.card(gtx, f, s.closeSpec(f))
	case switchOverlayID:
		s.card(gtx, f, s.switchSpec(f))
	case paletteOverlayID:
		s.layoutPalette(gtx, f)
	default:
		s.builtinCard(gtx, f)
	}
}

func (s *Shell) layoutExternalPanel(gtx layout.Context, f frame) {
	if s.panel.open {
		r := s.panel.route
		path := access.Path("panel", r.Panel, string(r.Thread.Endpoint), string(r.Thread.Thread), r.Turn)
		env := s.externalEnv(gtx, f)
		env.Close = s.closeModalPanel
		env.PointerDismiss = func() { s.panel.pointerDismiss = true }
		access.Scope(gtx, path, func(gtx layout.Context) layout.Dimensions { return s.panel.panel.Layout(gtx, env) })
		s.finishExternalPanel()
		return
	}
	r := s.drawer.route
	path := access.Path("panel", r.Panel, string(r.Thread.Endpoint), string(r.Thread.Thread), r.Turn)
	env := s.drawerEnv(s.externalEnv(gtx, f), false)
	env.PointerDismiss = func() { s.drawer.pointerDismiss = true }
	access.Scope(gtx, path, func(gtx layout.Context) layout.Dimensions {
		return s.drawer.panel.Layout(gtx, env)
	})
	s.finishExternalDrawer()
}

func (s *Shell) externalEnv(gtx layout.Context, f frame) Env {
	env := f.env
	progress := s.panel.motion.sample(gtx, f.still)
	env.EnterProgress = &progress
	env.CaptureEnter = s.panel.motion.capture
	return env
}

func (s *Shell) finishExternalPanel() {
	pointerDismiss := s.panel.pointerDismiss
	s.panel.pointerDismiss = false
	if pointerDismiss && !s.panel.open {
		s.panel.motion.beginExit(s.panel.motion.id)
	}
}

func (s *Shell) builtinCard(gtx layout.Context, f frame) {
	if s.panel.route.Panel == statusRoute {
		s.card(gtx, f, s.statusSpec(f))
		return
	}
	s.card(gtx, f, s.sandboxSpec(f))
}

func (s *Shell) block(gtx layout.Context) {
	tag := &s.panel.scrim
	for {
		if _, ok := gtx.Event(pointer.Filter{Target: tag, Kinds: pointer.Press | pointer.Release | pointer.Move | pointer.Drag | pointer.Scroll, ScrollY: pointer.ScrollRange{Min: -1 << 20, Max: 1 << 20}, ScrollX: pointer.ScrollRange{Min: -1 << 20, Max: 1 << 20}}); !ok {
			break
		}
	}
	defer clip.Rect{Max: gtx.Constraints.Max}.Push(gtx.Ops).Pop()
	event.Op(gtx.Ops, tag)
}

func (s *Shell) statusSpec(f frame) cardSpec {
	lines := []string{"No thread is open."}
	cwd := ""
	if f.open != nil {
		values := statusValues(f.view, f.open, s.queued(s.open))
		lines = values.details()
		if _, ok := values.detailOf[bandFolder]; ok {
			cwd = values.cwd
		}
	}
	var field event.Tag
	if cwd != "" {
		field = &s.panel.folder
	}
	return cardSpec{
		title:           "Status",
		lines:           lines,
		extra:           s.folderField(f, cwd),
		field:           field,
		backdropDismiss: true,
		buttons:         []button{{click: &s.panel.done, label: closeLabel, variant: pointed, hue: f.theme.Point(s.open.Thread)}},
	}
}

func (s *Shell) sandboxSpec(f frame) cardSpec {
	ep, hasEp := f.view.Endpoint(s.open.Endpoint)
	if eps := f.view.Endpoints(); !hasEp && len(eps) > 0 {
		ep = eps[0]
	}
	sb := ep.Capabilities.Sandbox
	effective, requested := "unknown", ep.DraftSandbox
	if f.open != nil {
		requested = f.open.Sandbox
		if f.open.EffectiveSandbox != "" {
			effective = normalizeSandboxMode(f.open.EffectiveSandbox)
		}
	} else if sb.Reported && !sb.Available {
		effective = "off"
	}
	lines := make([]string, 1, 4)
	lines[0] = messages.StatusSandboxMode(effective)
	if mode := cmp.Or(requested, ep.Config.SandboxMode); mode != "" {
		lines = append(lines, messages.StatusRequestedMode(normalizeSandboxMode(mode)))
	}
	backend, outer := sandboxCapabilitiesSummary(sb, f.open != nil && f.open.OuterSandbox)
	return cardSpec{
		title:           "Sandbox",
		lines:           append(lines, backend, outer),
		backdropDismiss: true,
		buttons:         []button{{click: &s.panel.done, label: closeLabel, variant: pointed, hue: f.theme.Point(s.open.Thread)}},
	}
}

func sandboxCapabilitiesSummary(sb state.SandboxFacts, threadOuter bool) (backend, outer string) {
	if !sb.Reported {
		return "backend: unknown", messages.StatusOuterSandbox(threadOuter, "")
	}
	backend = messages.StatusBackend(cmp.Or(sb.Backend, "unknown"), sb.Available, sb.UnavailableCause)
	reason := ""
	if sb.OuterSandbox {
		reason = sb.OuterSandboxReason
	}
	return backend, messages.StatusOuterSandbox(threadOuter || sb.OuterSandbox, reason)
}

func (s *Shell) folderField(f frame, cwd string) layout.Widget {
	if cwd == "" {
		return nil
	}
	return func(gtx layout.Context) layout.Dimensions {
		p := f.palette
		if s.panel.folder.Text() != cwd {
			s.panel.folder.SetText(cwd)
		}
		return labelled(gtx, messages.StatusWorkingDirectory(cwd), func(gtx layout.Context) layout.Dimensions {
			return s.panel.folder.Layout(gtx, s.shaper, font(platform.CodeFace, theme.WeightText), unit.Sp(theme.SizeSmall), chrome.Material(gtx, p.Text), chrome.Material(gtx, p.Tone))
		})
	}
}

type cardSpec struct {
	title           string
	lines           []string
	extra           layout.Widget
	field           event.Tag
	backdropDismiss bool
	buttons         []button
}

func (c cardSpec) ring() []event.Tag {
	var ring []event.Tag
	if c.field != nil {
		ring = append(ring, c.field)
	}
	for _, b := range c.buttons {
		ring = append(ring, b.click)
	}
	return ring
}

func traverse(gtx layout.Context, ring []event.Tag) {
	for {
		e, ok := gtx.Event(key.Filter{Name: key.NameTab, Optional: key.ModShift})
		if !ok {
			return
		}
		press, isKey := e.(key.Event)
		if !isKey || press.State != key.Press || len(ring) == 0 {
			continue
		}
		at, step := slices.IndexFunc(ring, gtx.Focused), 1
		if press.Modifiers.Contain(key.ModShift) {
			at, step = max(at, 0), -1
		}
		gtx.Execute(key.FocusCmd{Tag: ring[(at+step+len(ring))%len(ring)]})
	}
}

func (s *Shell) card(gtx layout.Context, f frame, spec cardSpec) {
	traverse(gtx, spec.ring())
	p := f.palette
	size := gtx.Constraints.Max
	scrim := image.Rectangle{Max: size}
	progress := s.panel.motion.sample(gtx, f.still)
	paintScrimProgress(gtx, f, scrim, progress)
	if spec.backdropDismiss {
		scrimStack := clip.Rect(scrim).Push(gtx.Ops)
		s.panel.scrimClick.Add(gtx.Ops)
		scrimStack.Pop()
	}
	clearance := min(chrome.Dp(gtx, theme.Space8), size.X/8, size.Y/8)
	pad := chrome.Dp(gtx, theme.Space5)
	if size.Y < gtx.Sp(unit.Sp(theme.PanelCompactTextHeight)) {
		clearance = chrome.Dp(gtx, theme.Space1)
		pad = chrome.Dp(gtx, theme.Space2)
	}
	width := min(chrome.Dp(gtx, theme.StatusCompactWidth), size.X-2*clearance)
	inner := gtx
	inner.Constraints = layout.Constraints{
		Min: image.Pt(max(0, width-2*pad), 0),
		Max: image.Pt(max(0, width-2*pad), max(0, size.Y-2*clearance-2*pad)),
	}
	title, titleDims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
		return s.cardHeader(gtx, p, spec.title)
	})
	footer, footerDims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions { return s.cardButtons(gtx, p, spec.buttons) })
	gap := min(pad, chrome.Dp(gtx, theme.Space4))
	bodyGtx := inner
	bodyGtx.Constraints.Max.Y = max(0, inner.Constraints.Max.Y-titleDims.Size.Y-footerDims.Size.Y-2*gap)
	body, bodyDims := chrome.Record(bodyGtx, func(gtx layout.Context) layout.Dimensions { return s.cardBody(gtx, p, spec) })
	height := 2*pad + titleDims.Size.Y + bodyDims.Size.Y + footerDims.Size.Y + 2*gap
	origin := image.Pt((size.X-width)/2, max(clearance, (size.Y-height)/2))
	defer op.Offset(origin).Push(gtx.Ops).Pop()
	frameRect := image.Rect(0, 0, width, height)
	s.panel.motion.capture(image.Rectangle{Min: origin, Max: origin.Add(frameRect.Size())}, scrim)
	drainPointerGuard(gtx, &s.panel.cardGuard, frameRect)
	scale := theme.EnterScale + (1-theme.EnterScale)*progress
	func() {
		defer paint.PushOpacity(gtx.Ops, progress).Pop()
		chrome.ScaleAround(gtx, frameRect.Size(), scale, func() {
			chrome.PaintCard(gtx, f.theme, frameRect, chrome.Dp(gtx, theme.RadiusCard))
			chrome.Place(gtx, image.Pt(pad, pad), title)
			chrome.Place(gtx, image.Pt(pad, pad+titleDims.Size.Y+gap), body)
			chrome.Place(gtx, image.Pt(pad, pad+titleDims.Size.Y+gap+bodyDims.Size.Y+gap), footer)
		})
	}()
}

func (s *Shell) cardHeader(gtx layout.Context, p theme.Palette, title string) layout.Dimensions {
	st := chrome.TextStyle{Face: platform.TitleFace, Weight: theme.WeightTitle, Size: theme.SizeHeading, Leading: theme.LeadingQuestion, Tracking: theme.TrackingTitle, Color: p.Text}
	return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return labelled(gtx, title, func(gtx layout.Context) layout.Dimensions {
				return chrome.PaintText(gtx, s.shaper, st, title)
			})
		}),
		layout.Rigid(layout.Spacer{Width: logical(theme.Space3)}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return chrome.Keycap(gtx, s.shaper, p, "Esc")
		}),
	)
}

func (s *Shell) cardBody(gtx layout.Context, p theme.Palette, spec cardSpec) layout.Dimensions {
	prose := chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeBody, Leading: theme.LeadingBody, Tracking: theme.TrackingBody, Color: p.Text}
	count := len(spec.lines)
	if spec.extra != nil {
		count++
	}
	return s.panel.bodyBar.LayoutList(gtx, p, &s.panelBody, count, func(gtx layout.Context, i int) layout.Dimensions {
		return layout.Inset{Bottom: logical(theme.Space2)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			if i == len(spec.lines) {
				return spec.extra(gtx)
			}
			return chrome.DrawText(gtx, s.shaper, prose, spec.lines[i])
		})
	})
}

func (s *Shell) cardButtons(gtx layout.Context, p theme.Palette, buttons []button) layout.Dimensions {
	gap := chrome.Dp(gtx, theme.Space3)
	room := gtx.Constraints.Max.X
	child := gtx
	child.Constraints.Min = image.Point{}
	calls := make([]op.CallOp, len(buttons))
	sizes := make([]image.Point, len(buttons))
	total, tallest := 0, 0
	for i, b := range buttons {
		call, dims := chrome.Record(child, func(gtx layout.Context) layout.Dimensions { return s.control(gtx, p, b) })
		calls[i], sizes[i] = call, dims.Size
		total += dims.Size.X
		tallest = max(tallest, dims.Size.Y)
	}
	total += gap * max(0, len(buttons)-1)
	if total <= room {
		x := room - total
		for i := range calls {
			chrome.Place(gtx, image.Pt(x, 0), calls[i])
			x += sizes[i].X + gap
		}
		return layout.Dimensions{Size: image.Pt(room, tallest)}
	}
	y := 0
	for i, call := range slices.Backward(calls) {
		chrome.Place(gtx, image.Pt(0, y), call)
		y += sizes[i].Y + gap
	}
	return layout.Dimensions{Size: image.Pt(room, max(0, y-gap))}
}
