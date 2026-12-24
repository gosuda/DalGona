//go:build gui

package transcript

import (
	"cmp"
	"image"
	"image/color"
	"math"
	"sort"
	"strconv"
	"strings"

	"gioui.org/f32"
	giofont "gioui.org/font"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
	"github.com/gosuda/dalgona/internal/uilanguage"
)

const infinite = 1 << 24

type frame struct {
	gtx       layout.Context
	env       shell.Env
	pane      *pane
	row       *row
	ref       document.RowRef
	focusTags []event.Tag
	column    int
	y         int
}

func (f *frame) stack(w layout.Widget) layout.Dimensions {
	gtx := f.gtx
	gtx.Constraints = layout.Constraints{Max: image.Pt(f.column, infinite)}
	stack := op.Offset(image.Pt(0, f.y)).Push(gtx.Ops)
	dims := w(gtx)
	stack.Pop()
	f.y += dims.Size.Y
	return dims
}

func readingColumn(gtx layout.Context) (int, int) {
	size := gtx.Constraints.Max
	pad := chrome.Dp(gtx, theme.Space6)
	column := max(min(size.X-2*pad, chrome.Dp(gtx, theme.TranscriptMaxWidth)), chrome.Dp(gtx, theme.Space8))
	return (size.X - column) / 2, column
}

func rowFrame(gtx layout.Context, env shell.Env, p *pane, i int) (*frame, int, int) {
	ref := p.vp.Row(i)
	r := p.order[ref.Entry]
	x0, column := readingColumn(gtx)
	indent := 0
	if r.entry.Nested {
		indent = chrome.Dp(gtx, theme.Space5)
	}
	inner := chrome.Dp(gtx, theme.Space3)
	x0 += indent
	return &frame{gtx: gtx, env: env, pane: p, row: r, ref: ref, column: max(column-indent-2*inner, 1)}, x0, column
}

func (f *frame) addFocus(tag event.Tag) {
	if f.row.field != nil && f.gtx.Enabled() {
		f.focusTags = append(f.focusTags, tag)
	}
}

func (t *Transcript) layoutRow(gtx layout.Context, env shell.Env, p *pane, i int) placed {
	f, x0, column := rowFrame(gtx, env, p, i)
	ref, r := f.ref, f.row
	inner := chrome.Dp(gtx, theme.Space3)
	first := ref.Block <= 0 && ref.Row == 0
	last := segmentLast(p, r, ref)
	info := placed{index: i, ref: ref, row: r, block: ref.Block, last: last}
	gap := 0
	if first && ref.Entry > 0 && t.turnHead(p, r, ref) {
		gap = chrome.Dp(gtx, theme.Space4)
	}
	if r.hoverFrame != p.frame {
		r.hoverFrame = p.frame
		pollRowHover(gtx, r)
	}
	macro := op.Record(gtx.Ops)
	shift := op.Offset(image.Pt(x0+inner, gap)).Push(gtx.Ops)
	t.rowContents(f, &info, image.Pt(x0+inner, gap), first)
	shift.Pop()
	content := macro.Stop()
	height := gap + f.y
	cardArea := image.Rect(x0, gap, x0+f.column+2*inner, height)
	t.card(gtx, r, cardArea)
	if i == p.vp.Rows()-1 {
		t.lastFocus(gtx, p, image.Rect(x0, 0, x0+column, height))
	}
	content.Add(gtx.Ops)
	registerRowHover(gtx, r, cardArea)
	info.focusTags = f.focusTags
	info.height = height
	return info
}

func (t *Transcript) rowContents(f *frame, info *placed, at image.Point, first bool) {
	padY := userCardPadY(f.gtx, f.row)
	if first {
		f.y += padY
		f.stack(func(gtx layout.Context) layout.Dimensions { return t.header(gtx, f.env, f.pane, f.row) })
	}
	if f.ref.Block >= 0 && f.ref.Block < f.row.doc.Len() {
		t.text(f, info)
		info.text = info.text.Add(at)
	}
	if info.last {
		f.stack(func(gtx layout.Context) layout.Dimensions { return t.footer(gtx, f) })
		f.y += padY
	}
}

func userCardPadY(gtx layout.Context, r *row) int {
	if r.synth == synthNone && r.entry.Kind == KindUser {
		return chrome.Dp(gtx, theme.Space2)
	}
	return 0
}

func (t *Transcript) lastFocus(gtx layout.Context, p *pane, area image.Rectangle) {
	for {
		if _, ok := gtx.Event(key.FocusFilter{Target: &p.lastTag}); !ok {
			break
		}
	}
	box := clip.Rect(area).Push(gtx.Ops)
	event.Op(gtx.Ops, &p.lastTag)
	box.Pop()
	if gtx.Focused(&p.lastTag) {
		defer op.Offset(area.Min).Push(gtx.Ops).Pop()
		chrome.FocusRing(gtx, t.palette.Text, area.Size(), 0)
	}
}

func (t *Transcript) card(gtx layout.Context, r *row, area image.Rectangle) {
	if r.synth != synthNone {
		return
	}
	switch r.entry.Kind {
	case KindUser:
		area.Max.X = area.Min.X + chrome.Dp(gtx, theme.SelectionBarWidth)
		chrome.FillRect(gtx, t.palette.Strong, area)
	case KindAdvisor:
		edge := area
		edge.Max.X = edge.Min.X + chrome.Dp(gtx, theme.SelectionBarWidth)
		chrome.FillRect(gtx, advisorEdge(t.palette, r.sheet.severity), edge)
	case KindCommand, KindTool, KindFileChange, KindThinking:
		edge := area
		edge.Max.X = edge.Min.X + chrome.Dp(gtx, theme.BorderWidth)
		chrome.FillRect(gtx, t.palette.Line, edge)
	case KindAssistant, KindPlanItem, KindCompaction, KindOther:
	}
}

func advisorEdge(p theme.Palette, severity string) color.NRGBA {
	switch severity {
	case "concern":
		return p.AccentText
	case "blocker":
		return p.FailedText
	}
	return p.Strong
}

func (t *Transcript) text(f *frame, info *placed) {
	gtx, r, ref := f.gtx, f.row, f.ref
	b := r.doc.Block(ref.Block)
	if ref.Row == 0 && ref.Block > 0 {
		f.y += blockSpacing(gtx, b)
	}
	if dims, ok := t.special(f, b); ok {
		f.y += dims.Size.Y
		return
	}
	line := r.lineOf(b, ref.Row)
	if r.sheet.source == "" && r.sheet.replica == nil && r.doc.Len() == 1 {
		return
	}
	if b.Kind == document.KindCode {
		t.paintCodeRow(f, info, b, line)
		return
	}
	diff := r.diffLine(line)
	t.textActions(f, b, diff, line)
	if diff.pair {
		info.split, info.text = t.paintSplit(f, b, diff)
		return
	}
	t.paintText(f, info, b, diff, line)
}

func blockSpacing(gtx layout.Context, b document.Block) int {
	switch b.Kind {
	case document.KindHeading:
		if b.Level <= 2 {
			return chrome.Dp(gtx, theme.Space4)
		}
		return chrome.Dp(gtx, theme.Space3)
	case document.KindCode, document.KindTable:
		return chrome.Dp(gtx, theme.Space3)
	case document.KindParagraph, document.KindRule, document.KindHTML, document.KindFigure, document.KindMath, document.KindNotice, document.KindDiff:
	}
	return chrome.Dp(gtx, theme.Space2)
}

func (t *Transcript) textActions(f *frame, b document.Block, diff diffLine, line int) {
	if (diff.role == roleFile || diff.role == roleHunk) && diff.start == b.Span.Start+b.Rows[f.ref.Row].Start {
		t.diffToolbar(f, line)
	}
}

func (t *Transcript) paintText(f *frame, info *placed, b document.Block, diff diffLine, line int) {
	gtx, r, ref := f.gtx, f.row, f.ref
	role := r.role(line)
	at := image.Pt(0, f.y)
	width := t.textWidth(f, diff, line)
	at.X = gutterWidth(gtx, diff)
	t.diffGutter(gtx, f.env, image.Pt(0, f.y), diff.old, 0)
	t.diffGutter(gtx, f.env, image.Pt(gutterCell(gtx), f.y), diff.new, 1)
	cgtx := textContext(gtx, width)
	rl := t.shape(cgtx, f, b, role)
	inset := int(rl.Inset)
	scroll := f.row.tableOverflow(f.ref.Block, b, rl.Size().X, width, inset)
	stack := op.Offset(at).Push(gtx.Ops)
	area := clip.Rect{Max: rl.Size()}.Push(gtx.Ops)
	span := b.Rows[ref.Row]
	rowLabel(gtx, b, rl, span)
	t.rowSemantics(gtx, r, line, role)
	area.Pop()
	ink := roleColor(t.palette, role)
	rl.SetTokens(t.codeTokens(f, b))
	if scroll == nil {
		t.paintRow(cgtx, f, b, rl, ink)
	} else {
		x := scroll.clampScroll()
		rl.SetVisible(float32(x+inset), max(width-inset, 0))
		palette := documentPalette(t.palette, ink)
		rl.PaintChrome(cgtx, f.env.Shaper, palette)
		view := clip.Rect{Min: image.Pt(inset, 0), Max: image.Pt(width, rl.Size().Y)}.Push(gtx.Ops)
		shift := op.Offset(image.Pt(-x, 0)).Push(gtx.Ops)
		t.paintContent(cgtx, f, b, rl, ink)
		shift.Pop()
		view.Pop()
		info.scroll, info.scrollX, info.clipLeft, info.clipWidth = scroll, x, inset, width
	}
	stack.Pop()
	t.extras(f, line, rl.Size().Y, width+at.X)
	f.y += rl.Size().Y
	if scroll != nil && (ref.Row == len(b.Rows)-1 || ref.Hidden > 0) {
		t.layoutHScrollBar(f, scroll, inset, width-inset)
	}
	t.foldNote(f)
	info.layout, info.text = rl, at
}

func rowLabel(gtx layout.Context, b document.Block, rl *document.RowLayout, span document.Span) {
	text := strings.TrimRight(b.Projection.Text[span.Start:span.End], "\n")
	if rl == nil || len(rl.Lines) == 0 || !strings.Contains(text, "\n") {
		semantic.LabelOp(text).Add(gtx.Ops)
		return
	}
	for _, ln := range rl.Lines {
		if ln.Text.Start < span.Start || ln.Text.End > span.End || ln.Text.Start > ln.Text.End {
			continue
		}
		lineText := strings.TrimRight(b.Projection.Text[ln.Text.Start:ln.Text.End], "\n")
		if strings.TrimSpace(lineText) == "" {
			continue
		}
		line := clip.Rect{Min: image.Pt(0, int(ln.Top)), Max: image.Pt(rl.Size().X, int(ln.Bottom))}.Push(gtx.Ops)
		semantic.LabelOp(lineText).Add(gtx.Ops)
		line.Pop()
	}
}

func (t *Transcript) paintRow(gtx layout.Context, f *frame, b document.Block, rl *document.RowLayout, ink color.NRGBA) {
	palette := documentPalette(t.palette, ink)
	rl.PaintChrome(gtx, f.env.Shaper, palette)
	t.paintContent(gtx, f, b, rl, ink)
}

func (t *Transcript) paintContent(gtx layout.Context, f *frame, b document.Block, rl *document.RowLayout, ink color.NRGBA) {
	palette := documentPalette(t.palette, ink)
	rl.PaintContent(gtx, f.env.Shaper, palette, f.pane.selectedSpan(f.row, f.ref.Block, b.Rows[f.ref.Row]))
	t.paintFormulas(gtx, b, rl, ink)
	t.underline(f.gtx, f.row, b, f.ref.Row, rl)
}

func (r *row) tableOverflow(block int, b document.Block, rowWidth, width, inset int) *hscroll {
	if b.Kind != document.KindTable || rowWidth <= width {
		return nil
	}
	s := r.tableScroll(block)
	s.viewWidth, s.maxWidth = width-inset, float32(rowWidth-inset)
	return s
}

func textContext(gtx layout.Context, width int) layout.Context {
	gtx.Constraints = layout.Constraints{Max: image.Pt(max(width, 1), infinite)}
	return gtx
}

const (
	proseLineClusters = 75
	proseLineEm       = 40
)

func (t *Transcript) textWidth(f *frame, d diffLine, line int) int {
	ref := f.ref
	if b := f.row.doc.Block(ref.Block); b.Kind == document.KindTable {
		ref.Row = 0
		line = f.row.lineOf(b, 0)
	}
	return f.column - t.extrasWidth(f, ref, line) - gutterWidth(f.gtx, d)
}

func proseBlock(b document.Block) bool {
	switch b.Kind {
	case document.KindParagraph, document.KindHeading, document.KindNotice:
		return true
	case document.KindCode, document.KindTable, document.KindRule, document.KindHTML, document.KindFigure, document.KindMath, document.KindDiff:
		return false
	}
	return false
}

func proseCandidate(rl *document.RowLayout, inset, emBound float32) (int, bool) {
	candText := float32(math.MaxFloat32)
	violated := false
	for _, ln := range rl.Lines {
		switch {
		case ln.Clusters.Len() > proseLineClusters:
			sum := float32(0)
			for _, ci := range rl.Order[ln.Clusters.Start : ln.Clusters.Start+proseLineClusters-1] {
				sum += rl.Clusters[ci].Advance
			}
			candText = min(candText, sum)
			violated = true
		case emBound > 0 && ln.Width > emBound:
			candText = min(candText, emBound)
			violated = true
		}
	}
	if !violated {
		return 0, false
	}
	return int(math.Ceil(float64(inset+candText))) - 1, true
}

func capProse(gtx layout.Context, f *frame, b document.Block, typo document.Typography, rl *document.RowLayout) *document.RowLayout {
	inset := proseInsetPx(gtx, b)
	emBound := float32(proseLineEm) * proseEmPx(gtx, b)
	width := gtx.Constraints.Max.X
	for {
		cand, violated := proseCandidate(rl, inset, emBound)
		if !violated || width <= 1 {
			return rl
		}
		if cand < 1 || cand >= width {
			return rl
		}
		width = cand
		cgtx := gtx
		cgtx.Constraints.Max.X = width
		rl = document.ShapeRow(cgtx, f.env.Shaper, b, f.ref.Row, typo)
	}
}

func segmentLast(p *pane, r *row, ref document.RowRef) bool {
	if r.doc == nil || r.doc.Len() == 0 {
		return true
	}
	if ref.Hidden > 0 {
		return foldTailLast(p, r, ref)
	}
	last := docLastRow(r.doc)
	return ref.Block == last.Block && ref.Row == last.Row && ref.Hidden == 0
}

func docLastRow(d *document.Document) document.RowRef {
	for b := d.Len() - 1; b >= 0; b-- {
		if rows := d.Block(b).Rows; len(rows) > 0 {
			return document.RowRef{Block: b, Row: len(rows) - 1}
		}
	}
	return document.RowRef{}
}

func foldTailLast(p *pane, r *row, ref document.RowRef) bool {
	last := docLastRow(r.doc)
	folds := r.folds.list(r.doc)
	i := sort.Search(len(folds), func(i int) bool { return folds[i].Blocks.Start >= ref.Block })
	for ; i < len(folds) && folds[i].Blocks.Start == ref.Block; i++ {
		f := folds[i]
		if f.Rows-1 == ref.Hidden && p.scope.Folded(f.Key) {
			return f.Blocks.Start <= last.Block && last.Block < f.Blocks.End
		}
	}
	return false
}

func (t *Transcript) turnHead(p *pane, r *row, ref document.RowRef) bool {
	if ref.Entry <= 0 || ref.Entry >= len(p.order) {
		return false
	}
	if p.order[ref.Entry-1].id.Turn == r.id.Turn || p.order[ref.Entry-1].synth == synthHistory || r.synth != synthNone {
		return false
	}
	for _, it := range r.turn.Items {
		if owner, ok := nestedOwner(it.Key.Item); ok && r.hasTurnItem(owner) {
			continue
		}
		return it.Key.Item == r.id.Item
	}
	return false
}

func (r *row) hasTurnItem(id string) bool {
	for _, it := range r.turn.Items {
		if it.Key.Item == id {
			return true
		}
	}
	return false
}

func (t *Transcript) navigationLayout(gtx layout.Context, env shell.Env, p *pane, i int, measured map[int]laid) (*document.Flow, int, bool) {
	f, _, _ := rowFrame(gtx, env, p, i)
	if f.ref.Block < 0 || f.ref.Block >= f.row.doc.Len() {
		return nil, 0, false
	}
	if l, ok := measured[i]; ok {
		if flow := l.info.flow(); flow != nil {
			return flow, l.info.text.Y, true
		}
	}
	b := f.row.doc.Block(f.ref.Block)
	line := f.row.lineOf(b, f.ref.Row)
	d := f.row.diffLine(line)
	if d.pair {
		return t.splitGeometry(f, b, d).flow(), 0, true
	}
	rl := t.shape(textContext(gtx, t.navRowWidth(f, b, d, line)), f, b, f.row.role(line))
	return &rl.Flow, placedTextY(p.placed, i, rl), true
}

func (t *Transcript) navRowWidth(f *frame, b document.Block, d diffLine, line int) int {
	if b.Kind == document.KindCode {
		return max(f.column-2*chrome.Dp(f.gtx, theme.Space3), 1)
	}
	return t.textWidth(f, d, line)
}

func placedTextY(items []placed, i int, rl *document.RowLayout) int {
	for _, pl := range items {
		if pl.index == i && pl.layout == rl {
			return pl.text.Y
		}
	}
	return 0
}

func (t *Transcript) foldNote(f *frame) {
	if f.ref.Hidden <= 0 {
		return
	}
	f.stack(func(gtx layout.Context) layout.Dimensions {
		return chrome.DrawText(gtx, f.env.Shaper, caption(t.palette.Dim), messages.FoldedLines(f.ref.Hidden))
	})
}

func geometryKey(d *document.Document, block, row int) document.GeometryKey {
	key := document.NewGeometryKey(d, block, row)
	key.Fonts = platform.FacesDigest()
	return key
}

func (t *Transcript) shape(gtx layout.Context, f *frame, b document.Block, role lineRole) *document.RowLayout {
	ref := f.ref
	key := geometryKey(f.row.doc, ref.Block, ref.Row)
	key.Width, key.Scale, key.TextScale, key.Roles = gtx.Constraints.Max.X, gtx.Metric.PxPerDp, gtx.Metric.PxPerSp, uint32(role)
	typo := typography()
	if t.mathReady() {
		typo.Inline = t.inlineBox(gtx)
		key.Inline = formulaBoxes(typo.Inline, b, b.Rows[ref.Row])
	}
	if rl, ok := t.geometry.Get(key); ok {
		return rl
	}
	if role == roleFile {
		typo.Mono.Weight = giofont.Bold
	}
	if role == roleFailed {
		typo.Body.Weight = giofont.Bold
	}
	if b.Kind == document.KindTable {
		typo.TableColumns = cachedTableColumns(gtx, f, b, typo)
	}
	rl := document.ShapeRow(gtx, f.env.Shaper, b, ref.Row, typo)
	if proseBlock(b) {
		rl = capProse(gtx, f, b, typo, rl)
	}
	t.geometry.Put(key, rl, rl.Bytes())
	return rl
}

func cachedTableColumns(gtx layout.Context, f *frame, b document.Block, typo document.Typography) []float32 {
	ck := tableColKey{block: b.Key, fingerprint: b.Fingerprint, width: gtx.Constraints.Max.X, scale: gtx.Metric.PxPerDp, textScale: gtx.Metric.PxPerSp}
	if cols, ok := f.row.tableCols[ck]; ok {
		return cols
	}
	if f.row.tableCols == nil || len(f.row.tableCols) >= 32 {
		f.row.tableCols = map[tableColKey][]float32{}
	}
	cols := document.MeasureTableColumns(gtx, f.env.Shaper, b, typo)
	f.row.tableCols[ck] = cols
	return cols
}

func (t *Transcript) rowSemantics(gtx layout.Context, r *row, line int, role lineRole) {
	if r.synth == synthPlan && role == roleCurrent {
		semantic.SelectedOp(true).Add(gtx.Ops)
		semantic.DescriptionOp("current step").Add(gtx.Ops)
	}
	if line < len(r.sheet.roles) && (role == roleAdd || role == roleDelete) {
		semantic.DescriptionOp(map[lineRole]string{roleAdd: "added line", roleDelete: "removed line"}[role]).Add(gtx.Ops)
	}
}

func (r *row) lineOf(b document.Block, rowIndex int) int {
	start := b.Span.Start + b.Rows[rowIndex].Start
	src := r.doc.Source()
	if len(r.sheet.diffLines) > 0 {
		return sort.Search(len(r.sheet.diffLines), func(i int) bool { return r.sheet.diffLines[i].start > start }) - 1
	}
	if r.doc.Format() == document.FormatReplica {
		return 0
	}
	return strings.Count(src[:min(start, len(src))], "\n")
}

func (r *row) role(line int) lineRole {
	if line < len(r.sheet.roles) {
		return r.sheet.roles[line]
	}
	return roleText
}

func (p *pane) selectedSpan(r *row, block int, rowSpan document.Span) document.Span {
	if !p.sel.Selected || p.sel.Selection.Collapsed() {
		return document.Span{}
	}
	e, ok := p.scope.Index(r.id)
	if !ok {
		return document.Span{}
	}
	a, okA := p.resolve(p.sel.Selection.Anchor)
	z, okZ := p.resolve(p.sel.Selection.Focus)
	if !okA || !okZ {
		return document.Span{}
	}
	if less(z, a) {
		a, z = z, a
	}
	return clipSelection(spot{entry: e, block: block}, rowSpan, a, z)
}

func clipSelection(here spot, rowSpan document.Span, a, z spot) document.Span {
	first, last := spot{entry: a.entry, block: a.block}, spot{entry: z.entry, block: z.block}
	start, end := rowSpan.Start, rowSpan.End
	switch {
	case less(here, first):
		return document.Span{}
	case here == first:
		start = max(start, a.text)
	}
	switch {
	case less(last, here):
		return document.Span{}
	case here == last:
		end = min(end, z.text)
	}
	if start >= end {
		return document.Span{}
	}
	return document.Span{Start: start, End: end}
}

type spot struct {
	entry, block, text int
}

func less(a, b spot) bool {
	if a.entry != b.entry {
		return a.entry < b.entry
	}
	if a.block != b.block {
		return a.block < b.block
	}
	return a.text < b.text
}

func (p *pane) resolve(pos document.Position) (spot, bool) {
	e, ok := p.scope.Index(pos.Document)
	if !ok {
		return spot{}, false
	}
	doc, ok := p.scope.Loaded(e)
	if !ok {
		return spot{}, false
	}
	key, t, err := doc.TextOffset(pos, textinput.Bytes)
	if err != nil {
		return spot{}, false
	}
	b := sort.Search(doc.Len(), func(i int) bool { return doc.Block(i).Span.End > pos.Offset })
	for i := max(b-1, 0); i < min(b+2, doc.Len()); i++ {
		if doc.Block(i).Key == key {
			return spot{entry: e, block: i, text: t}, true
		}
	}
	return spot{}, false
}

func (t *Transcript) underline(gtx layout.Context, r *row, b document.Block, rowIndex int, rl *document.RowLayout) {
	rowSpan := b.Rows[rowIndex]
	thick := max(chrome.Dp(gtx, theme.BorderWidth), 1)
	for _, mark := range r.sheet.keywordMarks {
		span := document.Span{Start: max(mark.Start-b.Span.Start, rowSpan.Start), End: min(mark.End-b.Span.Start, rowSpan.End)}
		if span.Start >= span.End {
			continue
		}
		for _, rect := range rl.Highlight(span) {
			chrome.FillRect(gtx, t.palette.AccentText, image.Rect(int(rect.X0), int(rect.Y1)-thick, int(rect.X1+0.5), int(rect.Y1)))
		}
	}
}

type rowAction struct {
	click *form.Control
	name  string
	act   func(f *frame)
}

func (r *row) action(ref document.RowRef, line int, scope *document.Scope) (rowAction, bool) {
	if r.synth == synthChildren && line < len(r.children) {
		link := r.children[line]
		return rowAction{click: &link.open, name: "Open", act: func(f *frame) { f.env.Navigate(link.key) }}, true
	}
	if ref.Block >= 0 && ref.Block < r.doc.Len() && r.doc.Block(ref.Block).Kind == document.KindCode {
		return rowAction{}, false
	}
	return r.foldAction(ref, scope)
}

func (t *Transcript) extrasWidth(f *frame, ref document.RowRef, line int) int {
	if _, ok := f.row.action(ref, line, f.pane.scope); ok {
		return chrome.Dp(f.gtx, theme.QuestionActionWidth)
	}
	return 0
}

func (t *Transcript) extras(f *frame, line, height, width int) {
	a, ok := f.row.action(f.ref, line, f.pane.scope)
	if !ok {
		return
	}
	if a.click.Clicked(f.gtx) {
		a.act(f)
	}
	gtx := f.gtx
	gtx.Constraints = layout.Constraints{Max: image.Pt(f.column-width, max(height, chrome.Dp(gtx, theme.TargetMin)))}
	stack := op.Offset(image.Pt(width, f.y)).Push(gtx.Ops)
	t.ctrl.button(gtx, a.click, a.name, false)
	stack.Pop()
}

func (t *Transcript) meta(env shell.Env, words ...string) layout.FlexChild {
	text := strings.Join(nonEmpty(words), " · ")
	return layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		if text == "" {
			return layout.Dimensions{}
		}
		return layout.Inset{Left: unit.Dp(theme.Space2)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return chrome.DrawText(gtx, env.Shaper, caption(t.palette.Dim), text)
		})
	})
}

func nonEmpty(words []string) []string {
	out := words[:0:0]
	for _, w := range words {
		if w != "" {
			out = append(out, w)
		}
	}
	return out
}

func (t *Transcript) tag(env shell.Env, status string) layout.FlexChild {
	return layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		if status == "" {
			return layout.Dimensions{}
		}
		return layout.Inset{Left: unit.Dp(theme.Space2)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return shell.ItemTag(status).Layout(gtx, env)
		})
	})
}

func (t *Transcript) header(gtx layout.Context, env shell.Env, p *pane, r *row) layout.Dimensions {
	if r.synth == synthNone && toolKind(r.entry.Kind) {
		return t.toolHeader(gtx, env, p, r)
	}
	if r.synth == synthNone && r.entry.Kind == KindThinking {
		return t.collapsibleHeader(gtx, env, p, r)
	}
	title := headerTitle(r)
	if isMessageRow(r) {
		return t.messageHeader(gtx, env, r, title)
	}
	if r.synth == synthNone && r.entry.Kind == KindOther {
		return layout.Flex{}.Layout(gtx, t.tag(env, r.entry.status()))
	}
	if title == "" {
		return layout.Dimensions{}
	}
	return layout.Inset{Bottom: unit.Dp(theme.Space1)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return chrome.DrawText(gtx, env.Shaper, caption(t.palette.Dim), title)
	})
}

func (t *Transcript) collapsibleHeader(gtx layout.Context, env shell.Env, p *pane, r *row) layout.Dimensions {
	left := t.collapsibleLeft(env, p, r)
	header := layout.Flex{Alignment: layout.Middle}
	leading := func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.X = 0
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx, left...)
	}
	first := layout.Flexed(1, leading)
	if r.sheet.full && gtx.Constraints.Max.X < gtx.Sp(unit.Sp(theme.SizeSmall*15)) {
		header = layout.Flex{Axis: layout.Vertical}
		first = layout.Rigid(leading)
	}
	rowChildren := []layout.FlexChild{first}
	if r.sheet.full {
		rowChildren = append(rowChildren, t.headerOpenAction(r))
	}
	bottom := unit.Dp(0)
	if r.sheet.source != "" {
		bottom = unit.Dp(theme.Space1)
	}
	return layout.Inset{Bottom: bottom}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return header.Layout(gtx, rowChildren...)
	})
}

func (t *Transcript) collapsibleLeft(env shell.Env, p *pane, r *row) []layout.FlexChild {
	left := []layout.FlexChild{layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return t.toggleButton(gtx, p, r, "Thinking")
	})}
	if r.sheet.thinkingLines > 0 {
		left = append(left, t.meta(env, countLabel(r.sheet.thinkingLines, "line", "lines")))
	}
	if dur := durationWord(r.entry); dur != "" {
		left = append(left, t.tabularMeta(env, dur))
	}
	return left
}

func (t *Transcript) tabularMeta(env shell.Env, text string) layout.FlexChild {
	return layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return layout.Inset{Left: unit.Dp(theme.Space2)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return chrome.DrawText(gtx, env.Shaper, mono(t.palette.Dim), text)
		})
	})
}

func (t *Transcript) headerOpenAction(r *row) layout.FlexChild {
	return layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		if r.open.Clicked(gtx) {
			t.openReview(gtx, r, &r.open)
		}
		return layout.Inset{Left: unit.Dp(theme.Space2)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return t.ctrl.quietButton(gtx, quietButtonSpec{
				click:      &r.open,
				label:      "Full text",
				semantic:   "Open full text",
				tooltip:    "Open full text",
				tip:        &r.openTip,
				alignRight: true,
			})
		})
	})
}

func headerTitle(r *row) string {
	switch r.synth {
	case synthPlan:
		return "Plan"
	case synthChildren:
		return "Subagents"
	case synthField:
		return strings.Join(nonEmpty([]string{r.field.title, r.field.meta}), " · ")
	case synthNone:
		return entryHeaderTitle(r)
	case synthHistory, synthOutcome, synthReview:
		return ""
	}
	return ""
}

var entryTitles = map[Kind]string{
	KindUser:       "You",
	KindAssistant:  "dalgona",
	KindCommand:    "Shell",
	KindFileChange: "Edit",
	KindPlanItem:   "Plan",
}

func entryHeaderTitle(r *row) string {
	switch {
	case r.entry.privateAsk():
		return "Ask"
	case r.entry.Kind == KindTool:
		return summaryText(cmp.Or(r.entry.Facts.tool, kindLabel(r.entry.Item.Header.Type)))
	case r.entry.Kind == KindAdvisor:
		return advisorLabel(r.sheet.advisor, r.sheet.severity)
	}
	return entryTitles[r.entry.Kind]
}

func exitWord(e Entry) string {
	if e.Kind != KindCommand || e.Facts.exit == nil {
		return ""
	}
	return messages.ReaderExit(*e.Facts.exit)
}

func durationWord(e Entry) string {
	if e.Facts.duration == nil || *e.Facts.duration < 0 || e.privateAsk() {
		return ""
	}
	if ms := *e.Facts.duration; toolKind(e.Kind) && ms < 60_000 && ms%1000 != 0 {
		return messages.ReaderMilliseconds(ms)
	}
	return formatDuration(*e.Facts.duration)
}

func (t *Transcript) displayStatus(e Entry) string {
	id := identity(e.Thread, e.Turn, e.Item.Key.Item)
	if t.waiting[id] {
		return statusAwaiting
	}
	resolution := t.observed[id].resolution
	if resolution == statusTimedOut {
		return statusTimedOut
	}
	if e.privateAsk() {
		switch resolution {
		case "answered":
			return "Answered"
		case "cancelled":
			return "Dismissed"
		case "interrupted", "declined":
			return resolution
		default:
			return uilanguage.Status(e.status()).Label().Word
		}
	}
	return summaryText(e.status())
}

func (t *Transcript) toggleButton(gtx layout.Context, p *pane, r *row, name string) layout.Dimensions {
	expanded := rowExpanded(p, r)
	if r.toggle.Clicked(gtx) {
		expanded = !expanded
		p.expanded[r.id] = expanded
		gtx.Execute(op.InvalidateCmd{})
	}
	radius := chrome.Dp(gtx, theme.RadiusEdit)
	n := platform.SemanticNode{Role: platform.RoleButton, Name: name, Selected: expanded, Expandable: true, Expanded: expanded, Action: "toggle"}
	if toolKind(r.entry.Kind) {
		n.Description = strings.Join(nonEmpty([]string{entryHeaderTitle(r), r.sheet.target, stateWord(t.displayStatus(r.entry))}), " · ")
	}
	return r.toggle.Custom(gtx, form.CustomFace{Ring: t.palette.Text, Radius: radius, Node: n}, func(gtx layout.Context, hovered bool) layout.Dimensions {
		semantic.SelectedOp(expanded).Add(gtx.Ops)
		mark := "▸ "
		if expanded {
			mark = "▾ "
		}
		pad := layout.Inset{Top: unit.Dp(theme.Space1 / 2), Bottom: unit.Dp(theme.Space1 / 2), Left: unit.Dp(theme.Space1), Right: unit.Dp(theme.Space1)}
		macro := op.Record(gtx.Ops)
		dims := pad.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return chrome.PaintText(gtx, t.env.Shaper, caption(t.palette.Dim), mark+name)
		})
		call := macro.Stop()
		if hovered {
			chrome.FillRRect(gtx, t.palette.Tone, image.Rectangle{Max: dims.Size}, radius)
		}
		call.Add(gtx.Ops)
		chrome.Cursor(gtx, image.Rectangle{Max: dims.Size}, pointer.CursorPointer)
		return dims
	})
}

func (r *row) diffLine(i int) diffLine {
	if i < 0 || i >= len(r.sheet.diffLines) {
		return diffLine{}
	}
	return r.sheet.diffLines[i]
}

func gutterCell(gtx layout.Context) int {
	return chrome.Dp(gtx, theme.Space8+theme.Space4)
}

func gutterWidth(gtx layout.Context, d diffLine) int {
	if d.old == 0 && d.new == 0 {
		return 0
	}
	return 2 * gutterCell(gtx)
}

func (t *Transcript) diffGutter(gtx layout.Context, env shell.Env, at image.Point, number, side int) {
	if number == 0 {
		return
	}
	defer op.Offset(at).Push(gtx.Ops).Pop()
	gtx = textContext(gtx, gutterCell(gtx))
	word := strconv.Itoa(number)
	dims := chrome.PaintText(gtx, env.Shaper, mono(t.palette.Dim), word)
	defer clip.Rect{Max: dims.Size}.Push(gtx.Ops).Pop()
	if side == 1 {
		semantic.LabelOp(messages.ReaderNewLine(number)).Add(gtx.Ops)
	} else {
		semantic.LabelOp(messages.ReaderOldLine(number)).Add(gtx.Ops)
	}
}

type splitCell struct {
	layout            *document.RowLayout
	at, width, scroll int
	role              lineRole
}

type splitLayout struct {
	cells         [2]splitCell
	span          document.Span
	width, height int
}

func (s *splitLayout) hit(at f32.Point) (int, document.Affinity) {
	i := 0
	if int(at.X) >= s.width/2 {
		i = 1
	}
	c := s.cells[i]
	if c.layout == nil {
		c = s.cells[1-i]
	}
	if c.layout == nil {
		return s.span.Start, document.After
	}
	x := min(max(int(at.X)-c.at, 0), c.width)
	return c.layout.Hit(f32.Pt(float32(x+c.scroll), at.Y))
}

func (s *splitLayout) flow() *document.Flow {
	f := &document.Flow{Row: s.span, Height: float32(s.height), Width: float32(s.width)}
	for i, c := range s.cells {
		if c.layout == nil || i == 1 && s.cells[0].layout != nil && c.layout.Row == s.cells[0].layout.Row {
			continue
		}
		l := c.layout
		f.Text = l.Text
		base := len(f.Clusters)
		f.Clusters = append(f.Clusters, l.Clusters...)
		for _, x := range l.X {
			f.X = append(f.X, x+float32(c.at-c.scroll))
		}
		for _, j := range l.Order {
			f.Order = append(f.Order, j+base)
		}
	}
	f.Lines = []document.Line{{Text: s.span, Clusters: document.Span{End: len(f.Order)}, Bottom: f.Height, Width: f.Width}}
	return f
}

func (s *splitLayout) semanticLines(span document.Span) []platform.TextLine {
	var out []platform.TextLine
	for i, c := range s.cells {
		if c.layout == nil || i == 1 && s.cells[0].layout != nil && c.layout.Row == s.cells[0].layout.Row {
			continue
		}
		for _, line := range c.layout.SemanticLines(span) {
			line.Bounds = line.Bounds.Add(image.Pt(c.at-c.scroll, 0))
			left, right := c.at, c.at+c.width
			line.Bounds.Min.X = min(max(line.Bounds.Min.X, left), right)
			line.Bounds.Max.X = min(max(line.Bounds.Max.X, left), right)
			for j := range line.Clusters {
				cluster := &line.Clusters[j]
				cluster.Left = min(max(cluster.Left+c.at-c.scroll, left), right)
				cluster.Right = min(max(cluster.Right+c.at-c.scroll, left), right)
			}
			out = append(out, line)
		}
	}
	return out
}

func (t *Transcript) splitGeometry(f *frame, b document.Block, d diffLine) *splitLayout {
	ref, r := f.ref, f.row
	span := b.Rows[ref.Row]
	s := &splitLayout{span: span, width: f.column}
	endOld := d.start + d.cut - b.Span.Start
	for i, number := range [...]int{d.old, d.new} {
		half := f.column / 2
		gutter := min(gutterCell(f.gtx), half/2)
		c := &s.cells[i]
		c.at, c.width = i*half+gutter, max(half-gutter, 1)
		sub := span
		switch {
		case d.context:
			c.role = roleText
		case i == 0:
			c.role, sub.End = roleDelete, min(sub.End, endOld)
		case i == 1:
			c.role = roleAdd
			if d.cut > 0 {
				sub.Start = max(sub.Start, endOld+1)
			}
		}
		if number == 0 || sub.Len() <= 0 {
			continue
		}
		key := geometryKey(r.doc, ref.Block, ref.Row)
		key.Width, key.Scale, key.TextScale, key.Roles = infinite, f.gtx.Metric.PxPerDp, f.gtx.Metric.PxPerSp, uint32(1<<20+i)
		rl, ok := t.geometry.Get(key)
		if !ok {
			part := b
			part.Rows = []document.Span{sub}
			rl = document.ShapeRow(textContext(f.gtx, infinite), f.env.Shaper, part, 0, typography())
			t.geometry.Put(key, rl, rl.Bytes())
		}
		c.layout = rl
		r.diffActions.maxWidth[i] = max(r.diffActions.maxWidth[i], rl.Width)
		c.scroll = int(min(r.diffActions.horizontal[i], max(r.diffActions.maxWidth[i]-float32(c.width), 0)))
		s.height = max(s.height, rl.Size().Y)
	}
	return s
}

func (t *Transcript) paintSplit(f *frame, b document.Block, d diffLine) (*splitLayout, image.Point) {
	s := t.splitGeometry(f, b, d)
	gtx := f.gtx
	at := image.Pt(0, f.y)
	selected := f.pane.selectedSpan(f.row, f.ref.Block, b.Rows[f.ref.Row])
	chrome.FillRect(gtx, t.palette.Line, image.Rect(s.width/2, f.y, s.width/2+chrome.Dp(gtx, theme.BorderWidth), f.y+s.height))
	for i, c := range s.cells {
		if c.layout == nil {
			continue
		}
		t.diffGutter(gtx, f.env, image.Pt(i*s.width/2, f.y), [...]int{d.old, d.new}[i], i)
		t.paintSplitCell(gtx, f.env, c, f.y, selected)
	}
	f.y += s.height
	return s, at
}

func (t *Transcript) paintSplitCell(gtx layout.Context, env shell.Env, c splitCell, y int, selected document.Span) {
	defer op.Offset(image.Pt(c.at, y)).Push(gtx.Ops).Pop()
	defer clip.Rect{Max: image.Pt(c.width, c.layout.Size().Y)}.Push(gtx.Ops).Pop()
	semantic.LabelOp(strings.TrimRight(c.layout.Text[c.layout.Row.Start:c.layout.Row.End], "\n")).Add(gtx.Ops)
	defer op.Offset(image.Pt(-c.scroll, 0)).Push(gtx.Ops).Pop()
	c.layout.Paint(gtx, env.Shaper, documentPalette(t.palette, roleColor(t.palette, c.role)), selected)
}
