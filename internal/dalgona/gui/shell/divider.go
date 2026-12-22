//go:build gui

package shell

import (
	"image"
	"math"
	"strconv"

	"gioui.org/gesture"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type dividerDrag struct {
	origin        float32
	width         int
	startStored   int
	keyStart      int
	active, moved bool
	keyActive     bool
	cancelled     bool
}

func (d *dividerDrag) update(ev pointer.Event, scale float32, width int, direction int, stored int) (int, bool) {
	switch ev.Kind {
	case pointer.Press, pointer.Drag:
		if d.cancelled && ev.Kind == pointer.Drag {
			return 0, false
		}
		x := ev.Position.X / scale
		if ev.Kind == pointer.Press || !d.active {
			*d = dividerDrag{origin: x, width: width, active: true, startStored: stored, keyStart: d.keyStart, keyActive: d.keyActive}
			return 0, false
		}
		delta := int(math.Round(float64(x - d.origin)))
		d.moved = d.moved || delta != 0
		return d.width + direction*delta, d.moved
	case pointer.Release, pointer.Cancel:
		*d = dividerDrag{}
	case pointer.Move, pointer.Enter, pointer.Leave, pointer.Scroll:
	}
	return 0, false
}

func (d *dividerDrag) capture(stored int, focused bool) {
	if focused && !d.keyActive {
		d.keyStart = stored
		d.keyActive = true
	}
}

func (d *dividerDrag) escape() int {
	restored := d.startStored
	if d.keyActive && !d.active {
		restored = d.keyStart
	}
	d.keyActive = false
	d.active = false
	d.cancelled = true
	return restored
}

type dividerRange struct{ lower, upper, direction int }

func (r dividerRange) resize(gtx layout.Context, tag *gesture.Drag, drag *dividerDrag, stored, current int) int {
	width := r.width(gtx, tag, drag, stored, current)
	scale := max(gtx.Metric.PxPerDp, 0.01)
	for {
		ev, ok := tag.Update(gtx.Metric, gtx.Source, gesture.Horizontal)
		if !ok {
			return width
		}
		if next, moved := drag.update(ev, scale, width, r.direction, stored); moved {
			width = min(r.upper, max(r.lower, next))
		}
	}
}

func (r dividerRange) width(gtx layout.Context, tag *gesture.Drag, drag *dividerDrag, stored, width int) int {
	for {
		ev, ok := gtx.Event(r.keyFilters(tag, drag)...)
		if !ok {
			return width
		}
		if fe, ok := ev.(key.FocusEvent); ok && !fe.Focus {
			drag.keyActive = false
			continue
		}
		k, pressed := ev.(key.Event)
		if !pressed || k.State != key.Press {
			continue
		}
		next, done := r.editKey(k, drag, stored, width)
		if done {
			return next
		}
		width = next
	}
}

func (r dividerRange) keyFilters(tag *gesture.Drag, drag *dividerDrag) []event.Filter {
	filters := []event.Filter{
		key.FocusFilter{Target: tag},
		key.Filter{Focus: tag, Name: key.NameLeftArrow, Optional: key.ModShift},
		key.Filter{Focus: tag, Name: key.NameRightArrow, Optional: key.ModShift},
		key.Filter{Focus: tag, Name: key.NameHome},
		key.Filter{Focus: tag, Name: key.NameEnd},
	}
	if drag.active {
		filters = append(filters, key.Filter{Name: key.NameEscape})
	} else if drag.keyActive {
		filters = append(filters, key.Filter{Focus: tag, Name: key.NameEscape})
	}
	return filters
}

func (r dividerRange) editKey(k key.Event, drag *dividerDrag, stored, width int) (int, bool) {
	if k.Name == key.NameEscape {
		return drag.escape(), true
	}
	next := min(r.upper, max(r.lower, r.step(k, width)))
	if next != width {
		drag.capture(stored, true)
	}
	return next, false
}

func (r dividerRange) step(k key.Event, width int) int {
	if k.Name == key.NameHome {
		return r.lower
	}
	if k.Name == key.NameEnd {
		return r.upper
	}
	step := int(theme.Space2)
	if k.Modifiers.Contain(key.ModShift) {
		step = int(theme.Space8)
	}
	if k.Name == key.NameLeftArrow {
		step = -step
	}
	return width + r.direction*step
}

func (s *Shell) divider(gtx layout.Context, p theme.Palette, rect image.Rectangle, tag *gesture.Drag, name string) {
	if tag == &s.drawer.resize && s.drawerCovered() {
		return
	}
	s.focus.drawn(gtx, tag)
	if gtx.Focused(tag) {
		off := op.Offset(rect.Min).Push(gtx.Ops)
		chrome.FocusRing(gtx, p.Text, rect.Size(), 0)
		off.Pop()
	}
	defer clip.Rect(rect).Push(gtx.Ops).Pop()
	pointer.CursorColResize.Add(gtx.Ops)
	tag.Add(gtx.Ops)
	pixels := (rect.Min.X + rect.Max.X) / 2
	limits := s.liveDividerLimits(gtx)
	lower, limit := int(theme.RailMin), limits.sidebarMaximum
	adjust := s.adjustSidebar
	if tag == &s.drawer.resize {
		pixels = gtx.Constraints.Max.X - pixels
		lower, limit = int(theme.DrawerMinWidth), limits.drawerMaximum
		adjust = s.adjustDrawer
	}
	width := int(math.Round(float64(pixels) / float64(max(gtx.Metric.PxPerDp, 0.01))))
	width = min(limit, max(lower, width))
	value := strconv.Itoa(width)
	n := platform.SemanticNode{Role: platform.RoleSeparator, Name: name, Value: value, Focusable: true, Description: messages.WindowDivider(value, width >= limit)}
	n.Range = platform.ValueRange{Minimum: lower, Maximum: limit, Step: int(theme.Space2)}
	n.Add(gtx.Ops)
	access.Add(gtx, rect, n, access.Actions{Tag: tag, Adjust: adjust})
}

type columnGeometry struct {
	sidebarFull, sidebarShown, drawerFull int
	inspection, inspectionFull            int
	sidebarMaximum, drawerMaximum         int
	drawerDocked, modal                   bool
	sidebarActive, drawerActive           bool
}

func (s *Shell) liveModal(wide bool) bool {
	return s.panel.active() || s.palette.open || s.switching.asking() || s.close.asking() || (s.drawer.open && !wide && !s.transcriptModal())
}

func (s *Shell) distinctModal() bool {
	return s.panel.active() || s.palette.open || s.switching.asking() || s.close.asking() || s.transcriptModal()
}

func (s *Shell) columnGeometry(gtx layout.Context, progress float32) columnGeometry {
	total := gtx.Constraints.Max.X
	wide := total >= chrome.Dp(gtx, theme.DrawerDockWidth)
	scale := max(gtx.Metric.PxPerDp, 0.01)
	dp := float32(total) / scale
	available := int(dp) - int(theme.WorkspaceMinWidth)
	covered := s.drawer.open && s.distinctModal()
	geo := columnGeometry{drawerDocked: s.drawer.open && wide && !covered, modal: s.liveModal(wide), drawerMaximum: min(int(theme.DrawerMaxWidth), max(int(theme.DrawerMinWidth), available))}
	_, geo.drawerActive = s.drawer.slide.SampleTarget(gtx.Now, s.drawerTarget(), s.still)
	room := total - chrome.Dp(gtx, theme.WorkspaceMinWidth)
	var drawerWidth int
	if s.transcriptModal() && wide {
		geo.inspection = min(clampDrawerWidth(s.drawer.width), geo.drawerMaximum)
		geo.inspectionFull = min(room, chrome.Dp(gtx, theme.Dp(geo.inspection)))
		available -= geo.inspection
		room -= geo.inspectionFull
	} else {
		geo.drawerFull, drawerWidth, room = s.drawerExtent(gtx, geo, room, wide, covered)
		available -= drawerWidth
	}
	geo.sidebarMaximum = min(int(theme.RailMax), int(dp*theme.RailMaxFraction), available)
	if total <= chrome.Dp(gtx, theme.ShellStackWidth) || geo.sidebarMaximum < int(theme.RailMin) {
		geo.sidebarMaximum = 0
		return geo
	}
	width := min(s.sidebar.width, geo.sidebarMaximum)
	geo.sidebarFull = min(room, chrome.Dp(gtx, theme.Dp(width)))
	geo.sidebarShown = int(math.Round(float64(geo.sidebarFull) * float64(progress)))
	return geo
}

func (s *Shell) drawerExtent(gtx layout.Context, geo columnGeometry, room int, wide, covered bool) (int, int, int) {
	if !wide || covered || !s.drawer.open && !geo.drawerActive {
		return 0, 0, room
	}
	width := min(s.drawer.width, geo.drawerMaximum)
	full := min(room, chrome.Dp(gtx, theme.Dp(width)))
	return full, width, room - full
}

func (s *Shell) syncSidebarViewport(gtx layout.Context) {
	s.sidebar.narrow = s.columnGeometry(gtx, 0).sidebarMaximum == 0
	if !s.sidebar.narrow {
		s.sidebar.drawerOpen = false
	}
}

func (s *Shell) sidebarTarget() float32 {
	if s.sidebar.collapsed {
		return 0
	}
	return 1
}

func (s *Shell) liveDividerLimits(gtx layout.Context) columnGeometry {
	progress, active := s.sidebar.wideSlide.SampleTarget(gtx.Now, s.sidebarTarget(), s.still)
	geo := s.columnGeometry(gtx, progress)
	geo.sidebarActive = active
	return geo
}

func (s *Shell) adjustSidebar(gtx layout.Context, i platform.AccessibilityIntent) {
	limits := s.liveDividerLimits(gtx)
	if s.sidebar.collapsed || limits.sidebarActive || limits.sidebarMaximum == 0 || limits.modal {
		return
	}
	r := platform.ValueRange{Minimum: int(theme.RailMin), Maximum: limits.sidebarMaximum, Step: int(theme.Space2)}
	current := min(s.sidebar.width, r.Maximum)
	if next, ok := r.Adjust(current, i); ok && next != current {
		s.sidebar.drag.capture(s.sidebar.width, gtx.Focused(&s.sidebar.resize))
		s.setSidebarWidth(gtx, next)
	}
}

func (s *Shell) adjustDrawer(gtx layout.Context, i platform.AccessibilityIntent) {
	limits := s.liveDividerLimits(gtx)
	if !limits.drawerDocked || s.sidebar.drawerOpen || limits.modal || limits.drawerActive {
		return
	}
	r := platform.ValueRange{Minimum: int(theme.DrawerMinWidth), Maximum: limits.drawerMaximum, Step: int(theme.Space2)}
	current := min(max(s.drawer.width, int(theme.DrawerMinWidth)), r.Maximum)
	if next, ok := r.Adjust(current, i); ok && next != current {
		s.drawer.drag.capture(s.drawer.width, gtx.Focused(&s.drawer.resize))
		s.setDrawerWidth(gtx, next)
	}
}
