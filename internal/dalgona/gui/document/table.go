//go:build gui

package document

import (
	"image"
	"image/color"
	"sort"

	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/text"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	tableMeasureRows   = 24
	tableCellPadX      = unit.Dp(theme.Space3)
	tableCellPadY      = unit.Dp(theme.TableCellPadY)
	tableMinColWidth   = unit.Dp(theme.TableMinColWidth)
	tableBorderDefault = unit.Dp(theme.BorderWidth)
)

func (r *RowLayout) TableColumns() []float32 {
	if r.table == nil {
		return nil
	}
	out := make([]float32, len(r.table.cols))
	copy(out, r.table.cols)
	return out
}

func MeasureTableColumns(gtx layout.Context, shaper *text.Shaper, b Block, t Typography) []float32 {
	inset := float32(len(b.Containers) * gtx.Dp(t.Indent))
	avail := max(float32(gtx.Constraints.Max.X)-inset, 1)
	return tableColumnEdges(gtx, shaper, b, t, avail)
}

func (r *RowLayout) shapeTableRow(gtx layout.Context, shaper *text.Shaper, t Typography, inset float32) *RowLayout {
	avail := max(r.width-inset, 1)
	padX := float32(gtx.Dp(tableCellPadX))
	padY := float32(gtx.Dp(tableCellPadY))
	cols := t.TableColumns
	if len(cols) <= max(1, len(r.block.Alignments)) {
		cols = tableColumnEdges(gtx, shaper, r.block, t, avail)
	}
	rowTypo := tableTypography(t, r.row == 0)
	span := r.block.Rows[r.row]
	var clusters []Cluster
	for _, s := range segments(r.block.Projection, span) {
		clusters = r.shapeSegment(gtx, shaper, rowTypo, s, clusters)
	}
	measure := Measure{
		MaxWidth:   avail,
		LineHeight: float32(gtx.Sp(t.sizeFor(r.block, 0))) * t.LineHeight,
		Inset:      inset,
		NoWrap:     true,
	}
	r.Flow = Arrange(r.block.Projection.Text, span, clusters, measure)
	r.table = &tableRowLayout{cols: cols}
	r.tableBorder = float32(max(gtx.Dp(tableBorderDefault), 1))
	r.alignTableCells(padX, padY)
	r.width = max(r.width, cols[len(cols)-1]+inset)
	return r
}

func tableTypography(t Typography, header bool) Typography {
	if !header {
		return t
	}
	t.Body.Weight = t.Heading.Weight
	return t
}

func tableColumnEdges(gtx layout.Context, shaper *text.Shaper, b Block, t Typography, avail float32) []float32 {
	ncols := tableColumnCount(b)
	widths := make([]float32, ncols)
	padX := float32(gtx.Dp(tableCellPadX))
	minCol := float32(gtx.Dp(tableMinColWidth))
	limit := min(len(b.Rows), tableMeasureRows)
	for row := range limit {
		rowTypo := tableTypography(t, row == 0)
		measured := measureTableRowCells(gtx, shaper, b, row, rowTypo)
		for col, w := range measured {
			if col < ncols {
				widths[col] = max(widths[col], w+2*padX)
			}
		}
	}
	for col := range widths {
		widths[col] = max(widths[col], minCol)
	}
	fitTableColumns(widths, avail, minCol)
	edges := make([]float32, ncols+1)
	for col, w := range widths {
		edges[col+1] = edges[col] + w
	}
	return edges
}

func (p Projection) tableSeparator(at int) bool {
	kind := p.Runs[p.runAt(at)].Kind
	return kind == Break || kind == Generated
}

func (r *RowLayout) inlineTableControl(span Span) bool {
	if r.block.Kind != KindTable {
		return false
	}
	p := r.block.Projection
	if p.Text[span.Start] == '\t' {
		return !p.tableSeparator(span.Start)
	}
	return span.End != r.block.Rows[r.row].End || r.row+1 == len(r.block.Rows)
}

func tableColumnCount(b Block) int {
	ncols := max(len(b.Alignments), 1)
	limit := min(len(b.Rows), tableMeasureRows)
	for row := range limit {
		span := b.Rows[row]
		tabs := 0
		for i := span.Start; i < span.End; i++ {
			if b.Projection.Text[i] == '\t' && b.Projection.tableSeparator(i) {
				tabs++
			}
		}
		ncols = max(ncols, tabs+1)
	}
	return ncols
}

func measureTableRowCells(gtx layout.Context, shaper *text.Shaper, b Block, row int, t Typography) []float32 {
	probe := &RowLayout{block: b, row: row}
	widths := make([]float32, 1, max(len(b.Alignments), 1))
	col := 0
	for _, s := range segments(b.Projection, b.Rows[row]) {
		if b.Projection.Text[s.text.Start] == '\t' && b.Projection.tableSeparator(s.text.Start) {
			col++
			widths = append(widths, 0)
			continue
		}
		var clusters []Cluster
		clusters = probe.shapeSegment(gtx, shaper, t, s, clusters)
		for _, c := range clusters {
			widths[col] += c.Advance
		}
	}
	return widths
}

func fitTableColumns(widths []float32, avail, minCol float32) {
	total := sumFloat32(widths)
	if total <= avail || total <= 0 || float32(len(widths))*minCol >= avail {
		return
	}
	scale := avail / total
	for i := range widths {
		widths[i] = max(widths[i]*scale, minCol)
	}
	excess := sumFloat32(widths) - avail
	if excess <= 0 {
		return
	}
	shrinkAboveMin(widths, minCol, excess)
}

func shrinkAboveMin(widths []float32, minCol, excess float32) {
	slack := float32(0)
	for _, w := range widths {
		slack += max(w-minCol, 0)
	}
	if slack <= 0 {
		return
	}
	for i := range widths {
		extra := max(widths[i]-minCol, 0)
		widths[i] -= excess * (extra / slack)
	}
}

func sumFloat32(values []float32) float32 {
	total := float32(0)
	for _, v := range values {
		total += v
	}
	return total
}

func (r *RowLayout) alignTableCells(padX, padY float32) {
	if len(r.Lines) == 0 {
		return
	}
	line := &r.Lines[0]
	line.Top = 0
	line.Baseline += padY
	line.Bottom += 2 * padY
	r.Height = line.Bottom
	cols := r.table.cols
	r.Width = cols[len(cols)-1]
	line.Width = r.Width
	r.table.cells = make([]flowCell, 0, len(cols)-1)
	r.placeTableOrder(*line, padX)
	r.table.view.End = len(r.table.cells)
}

func (r *RowLayout) placeTableOrder(line Line, padX float32) {
	cols := r.table.cols
	order := r.Order[:line.Clusters.End]
	col := 0
	prevEnd := cols[0] + padX
	textStart := line.Text.Start
	for start := line.Clusters.Start; ; {
		end := r.tableCellEnd(order, start)
		textEnd := line.Text.End
		if end < len(order) {
			textEnd = r.Clusters[order[end]].Text.Start
		}
		bounds := r.tableCellClip(col)
		left, right := float32(bounds.Min.X), float32(bounds.Max.X)
		if left == right {
			left = (cols[col] + cols[col+1]) / 2
			right = left
		}
		r.table.cells = append(r.table.cells, flowCell{
			order: Span{Start: start, End: end},
			text:  Span{Start: textStart, End: textEnd},
			left:  left,
			right: right,
		})
		if start < end {
			prevEnd = r.alignCellSlice(order[start:end], cols[col], cols[col+1], padX, r.cellAlignment(col))
			r.syncPrevTabAdvance(order, start)
		}
		if end == len(order) {
			return
		}
		separator := order[end]
		if r.newline(separator) {
			r.X[separator] = prevEnd
			return
		}
		col, prevEnd = r.placeTableTab(separator, cols, padX, col, prevEnd)
		textStart = r.Clusters[separator].Text.End
		start = end + 1
	}
}

func (r *RowLayout) placeTableTab(tabIdx int, cols []float32, padX float32, col int, prevEnd float32) (int, float32) {
	r.X[tabIdx] = prevEnd
	if col+1 < len(cols)-1 {
		col++
	}
	nextStart := cols[col] + padX
	r.Clusters[tabIdx].Advance = max(nextStart-prevEnd, 0)
	return col, nextStart
}

func (r *RowLayout) tableCellEnd(order []int, start int) int {
	end := start
	for end < len(order) && !r.tab(order[end]) && !r.newline(order[end]) {
		end++
	}
	return end
}

func (r *RowLayout) syncPrevTabAdvance(order []int, start int) {
	if start > 0 && r.tab(order[start-1]) {
		tabIdx := order[start-1]
		r.Clusters[tabIdx].Advance = max(r.X[order[start]]-r.X[tabIdx], 0)
	}
}

func (r *RowLayout) cellAlignment(col int) Alignment {
	if col >= 0 && col < len(r.block.Alignments) {
		return r.block.Alignments[col]
	}
	return AlignNone
}

func (r *RowLayout) alignCellSlice(indices []int, left, right, padX float32, align Alignment) float32 {
	cellW := float32(0)
	for _, i := range indices {
		cellW += r.Clusters[i].Advance
	}
	inner := max(right-left-2*padX, 0)
	x := left + padX
	switch align {
	case AlignCenter:
		x += max((inner-cellW)/2, 0)
	case AlignRight:
		x += max(inner-cellW, 0)
	case AlignNone, AlignLeft:
	}
	for _, i := range indices {
		r.X[i] = x
		x += r.Clusters[i].Advance
	}
	return x
}

func (r *RowLayout) paintTable(gtx layout.Context, shaper *text.Shaper, p Palette, selected Span) {
	t := r.table
	w := t.cols[len(t.cols)-1]
	h := r.Height
	r.paintTableSurface(gtx, p, w, h)
	for _, rect := range r.Highlight(selected) {
		fill(gtx, p.Selection, rect)
	}
	if len(r.Lines) > 0 {
		r.paintTableLine(gtx, shaper, p, r.Lines[0])
	}
	r.paintTableBorders(gtx, p, w, h, r.tableBorder)
}

func (r *RowLayout) paintTableSurface(gtx layout.Context, p Palette, w, h float32) {
	bg := p.TableSurface
	if r.row == 0 {
		bg = tableHeaderColor(p)
	}
	if bg.A > 0 {
		fill(gtx, bg, Rect{X0: 0, Y0: 0, X1: w, Y1: h})
	}
}

func tableHeaderColor(p Palette) color.NRGBA {
	if p.TableHeader.A > 0 {
		return p.TableHeader
	}
	return p.CodeBackground
}

func (r *RowLayout) paintTableBorders(gtx layout.Context, p Palette, w, h, border float32) {
	if r.row == 0 {
		fill(gtx, p.Rule, Rect{X0: 0, Y0: 0, X1: w, Y1: border})
	}
	fill(gtx, p.Rule, Rect{X0: 0, Y0: max(h-border, 0), X1: w, Y1: h})
	for i := r.table.view.Start; i <= min(r.table.view.End, len(r.table.cols)-1); i++ {
		x := r.table.cols[i]
		x0 := x
		if i == len(r.table.cols)-1 {
			x0 = max(x-border, 0)
		}
		fill(gtx, p.Rule, Rect{X0: x0, Y0: 0, X1: x0 + border, Y1: h})
	}
}

func (r *RowLayout) TableCellBounds(column int) image.Rectangle {
	if r.table == nil || column < 0 || column >= len(r.table.cols)-1 {
		return image.Rectangle{}
	}
	return r.tableCellClip(column).Add(image.Pt(int(r.Inset), 0))
}

func (r *RowLayout) SetVisible(x float32, width int) {
	if r.table == nil {
		return
	}
	t := r.table
	x -= r.Inset
	end := x + float32(width)
	t.view = Span{
		Start: sort.Search(len(t.cells), func(i int) bool { return t.cells[i].right > x }),
		End:   sort.Search(len(t.cells), func(i int) bool { return t.cells[i].left >= end }),
	}
}

func (r *RowLayout) PaintedCells() int {
	return r.painted
}

func (r *RowLayout) tableCellClip(col int) image.Rectangle {
	t := r.table
	left := int(t.cols[col] + r.tableBorder)
	right := max(int(t.cols[col+1]-r.tableBorder), left)
	return image.Rect(left, 0, right, int(r.Height+0.5))
}

func (r *RowLayout) paintTableLine(gtx layout.Context, shaper *text.Shaper, p Palette, line Line) {
	r.painted = 0
	for _, cell := range r.table.cells[r.table.view.Start:r.table.view.End] {
		if cell.order.Len() == 0 || cell.left == cell.right {
			continue
		}
		bounds := image.Rect(int(cell.left), 0, int(cell.right), int(r.Height+0.5))
		area := clip.Rect(bounds).Push(gtx.Ops)
		r.paintTableCellClusters(gtx, shaper, p, line, r.Order[cell.order.Start:cell.order.End])
		area.Pop()
		r.painted++
	}
}

func (r *RowLayout) paintTableCellClusters(gtx layout.Context, shaper *text.Shaper, p Palette, line Line, clusters []int) {
	for start := 0; start < len(clusters); {
		style := r.Clusters[clusters[start]].Style
		end := start + 1
		for end < len(clusters) && r.Clusters[clusters[end]].Style == style {
			end++
		}
		r.paintPiece(gtx, shaper, p, line, clusters[start:end])
		start = end
	}
}
