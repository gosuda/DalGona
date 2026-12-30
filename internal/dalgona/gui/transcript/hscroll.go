//go:build gui

package transcript

import (
	"image"
	"math"

	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	hBarTrackHeight  = theme.ScrollTrackWidth
	hBarRestHeight   = theme.Space1
	hBarActiveHeight = theme.ScrollThumbActiveWidth
	hBarPad          = theme.ScrollInset
	hBarMinThumb     = theme.Space7
)

type hscroll struct {
	scrollX   float32
	maxWidth  float32
	viewWidth int
	hbar      widget.Scrollbar
}

type hScrollSpan struct {
	start float32
	end   float32
}

func (s *hscroll) scrollLimit() float32 { return max(s.maxWidth-float32(s.viewWidth), 0) }

func (s *hscroll) scrollHorizontal(dx float32) bool {
	maxScroll := s.scrollLimit()
	if maxScroll <= 0 {
		return false
	}
	next := min(max(s.scrollX+dx, 0), maxScroll)
	if next == s.scrollX {
		return false
	}
	s.scrollX = next
	return true
}

func (s *hscroll) ensureVisible(x float32) {
	maxScroll := s.scrollLimit()
	if maxScroll <= 0 || s.viewWidth <= 0 {
		return
	}
	view := float32(s.viewWidth)
	switch {
	case x < s.scrollX:
		s.scrollX = max(x, 0)
	case x > s.scrollX+view:
		s.scrollX = min(x-view, maxScroll)
	}
}

func (s *hscroll) ensureCellVisible(left, right, x float32) {
	maxScroll, view := s.scrollLimit(), float32(s.viewWidth)
	if maxScroll <= 0 || view <= 0 {
		return
	}
	if right-left > view {
		switch {
		case x < s.scrollX:
			s.scrollX = max(float32(math.Floor(float64(x))), 0)
		case x >= s.scrollX+view:
			s.scrollX = min(x+1-view, maxScroll)
		}
		return
	}
	switch {
	case left < s.scrollX:
		s.scrollX = max(left, 0)
	case right > s.scrollX+view:
		s.scrollX = min(right-view, maxScroll)
	}
}

func (s *hscroll) clampScroll() int {
	maxScroll := s.scrollLimit()
	s.scrollX = min(max(s.scrollX, 0), maxScroll)
	return int(math.Round(float64(s.scrollX)))
}

func (r *row) blockScroll(block int, kind document.Kind) *hscroll {
	switch kind {
	case document.KindCode:
		if buttons := r.sourceActions.code[block]; buttons != nil {
			return &buttons.hscroll
		}
	case document.KindTable:
		return r.sourceActions.tables[block]
	case document.KindParagraph, document.KindHeading, document.KindRule, document.KindHTML, document.KindFigure, document.KindMath, document.KindNotice, document.KindDiff:
	}
	return nil
}

func (r *row) tableScroll(block int) *hscroll {
	if r.sourceActions.tables == nil {
		r.sourceActions.tables = map[int]*hscroll{}
	}
	s, ok := r.sourceActions.tables[block]
	if !ok {
		s = new(hscroll)
		r.sourceActions.tables[block] = s
	}
	return s
}

func (t *Transcript) layoutHScrollBar(f *frame, s *hscroll, padX, viewWidth int) {
	maxW := s.maxWidth
	if maxW <= float32(viewWidth)+1 || viewWidth <= 0 {
		return
	}
	span := hScrollSpan{
		start: min(max(s.scrollX/maxW, 0), 1),
		end:   min(max((s.scrollX+float32(viewWidth))/maxW, 0), 1),
	}
	if span.end-span.start >= 1 {
		return
	}
	f.stack(func(gtx layout.Context) layout.Dimensions {
		trackH := chrome.Dp(gtx, hBarTrackHeight)
		trackSize := image.Pt(viewWidth, trackH)
		barGtx := gtx
		barGtx.Constraints = layout.Exact(trackSize)
		off := op.Offset(image.Pt(padX, 0)).Push(gtx.Ops)
		s.hbar.Update(barGtx, layout.Horizontal, span.start, span.end)
		paintHScrollTrack(barGtx, t.palette, s, trackSize, span)
		off.Pop()
		if delta := s.hbar.ScrollDistance(); delta != 0 && s.scrollHorizontal(delta*maxW) {
			gtx.Execute(op.InvalidateCmd{})
		}
		return layout.Dimensions{Size: image.Pt(f.column, trackH)}
	})
}

func paintHScrollTrack(gtx layout.Context, p theme.Palette, s *hscroll, size image.Point, span hScrollSpan) {
	area := image.Rectangle{Max: size}
	defer clip.Rect(area).Push(gtx.Ops).Pop()
	chrome.Cursor(gtx, area, pointer.CursorPointer)
	s.hbar.AddDrag(gtx.Ops)
	defer pointer.PassOp{}.Push(gtx.Ops).Pop()
	track := clip.Rect(area).Push(gtx.Ops)
	s.hbar.AddTrack(gtx.Ops)
	track.Pop()
	pad := chrome.Dp(gtx, hBarPad)
	trackLen := max(0, size.X-2*pad)
	if trackLen <= 0 {
		return
	}
	viewStart := int(math.Round(float64(span.start) * float64(trackLen)))
	viewEnd := int(math.Round(float64(span.end) * float64(trackLen)))
	thumbLen := min(trackLen, max(viewEnd-viewStart, chrome.Dp(gtx, hBarMinThumb)))
	thumbLeft := min(max(viewStart, 0), max(0, trackLen-thumbLen))
	active := s.hbar.Dragging() || s.hbar.IndicatorHovered() || s.hbar.TrackHovered()
	thumbH := chrome.Dp(gtx, hBarRestHeight)
	thumbColor := p.Line
	if active {
		thumbH = chrome.Dp(gtx, hBarActiveHeight)
		thumbColor = p.Strong
	}
	thumbY := max(0, size.Y-pad-thumbH)
	rect := image.Rect(pad+thumbLeft, thumbY, pad+thumbLeft+thumbLen, thumbY+thumbH)
	chrome.FillRRect(gtx, thumbColor, rect, max(1, thumbH/2))
	ind := clip.Rect(rect).Push(gtx.Ops)
	s.hbar.AddIndicator(gtx.Ops)
	ind.Pop()
}
