//go:build gui

package chrome

import (
	"image"
	"image/color"
	"math"
	"slices"

	"gioui.org/f32"
	giofont "gioui.org/font"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"golang.org/x/image/math/fixed"

	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const naturalMeasure = 1 << 24

type TextStyle struct {
	Face     giofont.Typeface
	Weight   theme.Weight
	Size     theme.Sp
	Leading  float32
	Tracking float32
	Color    color.NRGBA
	MaxLines int
	Align    text.Alignment
	Wrap     text.WrapPolicy
}

func TrackingFor(size theme.Sp) float32 {
	switch {
	case size >= theme.SizeTitle:
		return theme.TrackingDisplay
	case size >= theme.SizeHeading:
		return theme.TrackingTitle
	case size <= theme.SizeCaption:
		return theme.TrackingCaption
	default:
		return theme.TrackingBody
	}
}

func PaintText(gtx layout.Context, shaper *text.Shaper, st TextStyle, txt string) layout.Dimensions {
	dims := paintTextInk(gtx, shaper, st, txt)
	bounds := clip.Rect{Max: dims.Size}.Push(gtx.Ops)
	semantic.LabelOp(txt).Add(gtx.Ops)
	bounds.Pop()
	return dims
}

func paintTextInk(gtx layout.Context, shaper *text.Shaper, st TextStyle, txt string) layout.Dimensions {
	px := gtx.Sp(unit.Sp(st.Size))
	if st.MaxLines != 1 && px > 0 {
		minimum := math.Ceil(float64(px) * float64(theme.LeadingWrapped))
		st.Leading = max(st.Leading, float32(minimum)/float32(px))
	}
	face := giofont.Font{Typeface: st.Face, Weight: platform.FontWeight(st.Weight)}
	pxPerEm := fixed.I(px)
	step := fixed.Int26_6(math.Round(float64(pxPerEm) * float64(st.Tracking)))
	return paintTracked(gtx, shaper, trackedParams{style: st, face: face, pxPerEm: pxPerEm, step: step, text: txt})
}

func DrawText(gtx layout.Context, shaper *text.Shaper, st TextStyle, txt string) layout.Dimensions {
	defer clip.Rect{Max: gtx.Constraints.Max}.Push(gtx.Ops).Pop()
	return PaintText(gtx, shaper, st, txt)
}

type trackedParams struct {
	style   TextStyle
	face    giofont.Font
	pxPerEm fixed.Int26_6
	step    fixed.Int26_6
	text    string
}

type trackedMetrics struct {
	bottomLimit int
	padding     image.Rectangle
	top, bottom int
	left, right fixed.Int26_6
	baseline    int
	first       bool
	lines       int
}

func paintTracked(gtx layout.Context, shaper *text.Shaper, p trackedParams) layout.Dimensions {
	cs := gtx.Constraints
	p.layout(gtx, shaper)
	material := Material(gtx, p.style.Color)
	m := op.Record(gtx.Ops)
	metrics := trackedMetrics{bottomLimit: cs.Max.Y}
	metrics.draw(gtx, shaper, material, p)
	call := m.Stop()
	extent := image.Pt((metrics.right - metrics.left).Ceil(), metrics.bottom-metrics.top)
	dims := layout.Dimensions{Size: cs.Constrain(extent)}
	dims.Baseline = dims.Size.Y - metrics.baseline
	vp := image.Rectangle{Min: metrics.padding.Min, Max: dims.Size.Add(metrics.padding.Max)}
	defer clip.Rect(vp).Push(gtx.Ops).Pop()
	dx := -metrics.left
	if cs.Min.X >= extent.X && cs.Min.X > 0 {
		dx += p.style.Align.Align(gtx.Locale.Direction, metrics.right-metrics.left, dims.Size.X)
	}
	if dx != 0 {
		defer op.Affine(f32.AffineId().Offset(f32.Pt(float32(dx)/64, 0))).Push(gtx.Ops).Pop()
	}
	call.Add(gtx.Ops)
	return dims
}

func (p trackedParams) layout(gtx layout.Context, shaper *text.Shaper) {
	cs := gtx.Constraints
	params := text.Parameters{
		Font:            p.face,
		PxPerEm:         p.pxPerEm,
		Alignment:       p.style.Align,
		WrapPolicy:      p.style.Wrap,
		MaxWidth:        naturalMeasure,
		MinWidth:        cs.Min.X,
		Locale:          gtx.Locale,
		LineHeightScale: p.style.Leading,
	}
	display := p.display(gtx, shaper, params)
	shaper.LayoutString(params, display)
}

func (m *trackedMetrics) draw(gtx layout.Context, shaper *text.Shaper, material op.CallOp, p trackedParams) {
	var buf [64]text.Glyph
	line := buf[:0]
	for g, ok := shaper.NextGlyph(); ok; g, ok = shaper.NextGlyph() {
		if len(line) > 0 && g.Y != line[0].Y {
			if !m.flush(gtx, shaper, material, p, line) {
				line = line[:0]
				break
			}
			line = line[:0]
		}
		line = append(line, g)
		if g.Flags&text.FlagLineBreak != 0 {
			if !m.flush(gtx, shaper, material, p, line) {
				line = line[:0]
				break
			}
			line = line[:0]
		}
	}
	if len(line) > 0 {
		m.flush(gtx, shaper, material, p, line)
	}
}

func (m *trackedMetrics) flush(gtx layout.Context, shaper *text.Shaper, material op.CallOp, p trackedParams, line []text.Glyph) bool {
	if p.style.MaxLines > 0 && m.lines >= p.style.MaxLines {
		return false
	}
	m.lines++
	applyLineTracking(line, p.step, p.style.Align)
	visible := m.measureLine(line)
	if visible {
		drawGlyphRun(gtx, shaper, material, line)
	}
	return p.style.MaxLines == 0 || m.lines < p.style.MaxLines
}

func applyLineTracking(line []text.Glyph, step fixed.Int26_6, align text.Alignment) {
	if step == 0 || len(line) <= 1 {
		return
	}
	shift := shiftLineClusters(line, step)
	alignTrackedLine(line, shift, align)
}

func shiftLineClusters(line []text.Glyph, step fixed.Int26_6) fixed.Int26_6 {
	if slices.ContainsFunc(line, func(g text.Glyph) bool { return g.Flags&text.FlagTowardOrigin != 0 }) {
		return shiftVisualClusters(line, step)
	}
	var shift fixed.Int26_6
	last := len(line) - 1
	for i := range line {
		line[i].X += shift
		if i < last && line[i].Flags&text.FlagClusterBreak != 0 && line[i+1].Flags&text.FlagParagraphBreak == 0 {
			shift += step
		}
	}
	return shift
}

func shiftVisualClusters(line []text.Glyph, step fixed.Int26_6) fixed.Int26_6 {
	var storage [64]int
	starts := storage[:0]
	for i, glyph := range line {
		if glyph.Flags&text.FlagParagraphBreak == 0 && (i == 0 || line[i-1].Flags&text.FlagClusterBreak != 0) {
			starts = append(starts, i)
		}
	}
	slices.SortStableFunc(starts, func(a, b int) int { return int(line[a].X) - int(line[b].X) })
	var shift fixed.Int26_6
	for rank, start := range starts {
		if rank != 0 {
			shift += step
		}
		for i := start; i < len(line); i++ {
			line[i].X += shift
			if line[i].Flags&text.FlagClusterBreak != 0 {
				break
			}
		}
	}
	return shift
}

func alignTrackedLine(line []text.Glyph, shift fixed.Int26_6, align text.Alignment) {
	if shift == 0 {
		return
	}
	var offset fixed.Int26_6
	switch align {
	case text.End:
		offset = -shift
	case text.Middle:
		offset = -shift / 2
	case text.Start:
		return
	}
	for i := range line {
		line[i].X += offset
	}
}

func (m *trackedMetrics) measureLine(line []text.Glyph) bool {
	visible := false
	for _, g := range line {
		m.expandPadding(g)
		top, bottom := int(g.Y)-g.Ascent.Ceil(), int(g.Y)+g.Descent.Ceil()
		if !m.first {
			m.first = true
			m.left, m.right = g.X, g.X+g.Advance
			m.baseline = int(g.Y)
			m.top, m.bottom = top, bottom
		}
		if bottom >= 0 && top <= m.bottomLimit {
			visible = true
			m.top, m.bottom = min(m.top, top), max(m.bottom, bottom)
			m.left, m.right = min(m.left, g.X), max(m.right, g.X+g.Advance)
		}
	}
	return visible
}

func (m *trackedMetrics) expandPadding(g text.Glyph) {
	m.padding.Min.X = min(m.padding.Min.X, g.Bounds.Min.X.Floor())
	m.padding.Max.X = max(m.padding.Max.X, (g.Bounds.Max.X - g.Advance).Ceil())
	m.padding.Min.Y = min(m.padding.Min.Y, (g.Bounds.Min.Y + g.Ascent).Floor())
	m.padding.Max.Y = max(m.padding.Max.Y, (g.Bounds.Max.Y - g.Descent).Ceil())
}

func drawGlyphRun(gtx layout.Context, shaper *text.Shaper, material op.CallOp, line []text.Glyph) {
	at := f32.Pt(float32(line[0].X)/64, float32(line[0].Y))
	t := op.Affine(f32.AffineId().Offset(at)).Push(gtx.Ops)
	path := shaper.Shape(line)
	outline := clip.Outline{Path: path}.Op().Push(gtx.Ops)
	material.Add(gtx.Ops)
	paint.PaintOp{}.Add(gtx.Ops)
	outline.Pop()
	if call := shaper.Bitmaps(line); call != (op.CallOp{}) {
		call.Add(gtx.Ops)
	}
	t.Pop()
}
