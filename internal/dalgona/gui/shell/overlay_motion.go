//go:build gui

package shell

import (
	"image"
	"time"

	"gioui.org/io/event"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/paint"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	paletteOverlayID = "palette"
	closeOverlayID   = "window-close"
	switchOverlayID  = "window-switch"
	panelOverlayID   = "panel"
	drawerOverlayID  = "drawer"
)

type overlayEntry uint8

const (
	entrySettled overlayEntry = iota
	entryAnimated
)

func originEntry(tag event.Tag, now time.Time) overlayEntry {
	if PointerOrigin(tag, now) {
		return entryAnimated
	}
	return entrySettled
}

type overlayHost struct {
	id      string
	motion  chrome.EnterMotion
	entry   overlayEntry
	exiting bool
	card    image.Rectangle
	cardOK  bool
	scrim   image.Rectangle
}

func (h *overlayHost) reset() {
	*h = overlayHost{}
}

func (h *overlayHost) begin(id string, entry overlayEntry) {
	if h.id == id && h.exiting {
		h.exiting = false
		h.cardOK = false
		h.motion.Trigger()
		h.entry = entry
		return
	}
	if h.id == id {
		return
	}
	*h = overlayHost{id: id, entry: entry}
	h.motion.Trigger()
}

func (h *overlayHost) beginEntry(id string, entry overlayEntry) {
	if h.id == id && !h.exiting {
		h.reset()
	}
	h.begin(id, entry)
}

func (h *overlayHost) sample(gtx layout.Context, still bool) float32 {
	progress := h.motion.Opacity(gtx, still || h.entry == entrySettled)
	h.entry = entryAnimated
	return progress
}

func (h *overlayHost) beginExit(id string) {
	if h.id != id || !h.cardOK {
		return
	}
	h.exiting = true
	h.entry = entryAnimated
}

func (h *overlayHost) capture(card, scrim image.Rectangle) {
	if h.exiting {
		return
	}
	h.card, h.scrim, h.cardOK = card, scrim, true
}

func (s *Shell) liveOverlayID() string {
	switch {
	case s.close.asking():
		return closeOverlayID
	case s.switching.asking():
		return switchOverlayID
	case s.palette.open:
		return paletteOverlayID
	case s.panel.showingBuiltin():
		return s.panel.route.Panel
	case s.panel.open:
		return panelOverlayID
	case s.drawerModal():
		return drawerOverlayID
	default:
		return ""
	}
}

func (s *Shell) liveMotionID(live string) string {
	switch live {
	case panelOverlayID:
		return s.panel.route.Panel
	case drawerOverlayID:
		return s.drawer.route.Panel
	default:
		return live
	}
}

func paintScrimProgress(gtx layout.Context, f frame, bounds image.Rectangle, progress float32) {
	if bounds.Empty() {
		return
	}
	fill := chrome.ScrimFill(f.theme, f.opaque)
	if !chrome.OpaqueChrome(f.theme, f.opaque) {
		fill.A = uint8(float32(fill.A) * progress)
	}
	if fill.A == 0 {
		return
	}
	chrome.FillRect(gtx, fill, bounds)
}

func (h *overlayHost) paintExit(gtx layout.Context, f frame) {
	progress := h.motion.Exit(gtx, f.still)
	if progress <= 0 {
		h.reset()
		return
	}
	size := image.Rectangle{Max: gtx.Constraints.Max}
	paintScrimProgress(gtx, f, h.scrim.Intersect(size), progress)
	if !h.cardOK {
		return
	}
	card := h.card.Intersect(size)
	if card.Empty() {
		return
	}
	box := image.Rectangle{Max: card.Size()}
	scale := theme.EnterScale + (1-theme.EnterScale)*progress
	defer paint.PushOpacity(gtx.Ops, progress).Pop()
	defer op.Offset(card.Min).Push(gtx.Ops).Pop()
	chrome.ScaleAround(gtx, box.Size(), scale, func() {
		chrome.PaintCard(gtx, f.theme, box, chrome.Dp(gtx, theme.RadiusCard))
	})
}

func PointerOrigin(tag event.Tag, now time.Time) bool {
	click, ok := tag.(*widget.Clickable)
	if !ok {
		return false
	}
	history := click.History()
	if len(history) == 0 {
		return false
	}
	last := history[len(history)-1]
	return last.End.Equal(now) && !last.Cancelled
}
