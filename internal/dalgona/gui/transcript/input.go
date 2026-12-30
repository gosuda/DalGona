//go:build gui

package transcript

import (
	"math"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"

	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	multiClick    = 400 * time.Millisecond
	dragStepLimit = 50 * time.Millisecond
	dragFrame     = 16 * time.Millisecond
)

type pressState struct {
	at       time.Time
	where    f32.Point
	count    int
	drag     bool
	dragAt   f32.Point
	dragTime time.Time
	link     document.Link
	linked   bool
}

func (t *Transcript) handleKeys(gtx layout.Context, env shell.Env, p *pane) {
	filters := []event.Filter{
		key.FocusFilter{Target: &t.focus},
		key.Filter{Focus: &t.focus, Name: "C", Required: key.ModShortcut},
		key.Filter{Focus: &t.focus, Name: "A", Required: key.ModShortcut},
		key.Filter{Focus: &t.focus, Name: "F", Required: key.ModShortcut},
		key.Filter{Focus: &t.focus, Name: key.NamePageUp},
		key.Filter{Focus: &t.focus, Name: key.NamePageDown},
		key.Filter{Focus: &t.focus, Name: key.NameLeftArrow, Optional: key.ModShortcut},
		key.Filter{Focus: &t.focus, Name: key.NameRightArrow, Optional: key.ModShortcut},
		key.Filter{Focus: &t.focus, Name: key.NameReturn},
		key.Filter{Focus: &t.focus, Name: key.NameEnter},
		key.Filter{Focus: &t.focus, Name: key.NameUpArrow},
		key.Filter{Focus: &t.focus, Name: key.NameDownArrow},
		key.Filter{Focus: &t.focus, Name: key.NameHome, Optional: key.ModShortcut},
		key.Filter{Focus: &t.focus, Name: key.NameEnd, Optional: key.ModShortcut},
		key.Filter{Focus: &t.focus, Name: key.NameLeftArrow, Required: key.ModShift, Optional: key.ModShortcut},
		key.Filter{Focus: &t.focus, Name: key.NameRightArrow, Required: key.ModShift, Optional: key.ModShortcut},
		key.Filter{Focus: &t.focus, Name: key.NameUpArrow, Required: key.ModShift},
		key.Filter{Focus: &t.focus, Name: key.NameDownArrow, Required: key.ModShift},
		key.Filter{Focus: &t.focus, Name: key.NameHome, Required: key.ModShift, Optional: key.ModShortcut},
		key.Filter{Focus: &t.focus, Name: key.NameEnd, Required: key.ModShift, Optional: key.ModShortcut},
		key.Filter{Focus: &t.focus, Name: key.NameEscape},
	}
	if t.find.open {
		filters = append(filters, key.Filter{Focus: &p.lastTag, Name: key.NameEscape})
	}
	if !env.Modal && !t.review.active() {
		filters = append(filters, key.Filter{Name: "O", Required: key.ModShortcut})
	}
	for {
		ev, ok := gtx.Event(filters...)
		if !ok {
			return
		}
		if e, ok := ev.(key.Event); ok && e.State == key.Press {
			t.key(gtx, env, p, e)
		}
	}
}

func (t *Transcript) key(gtx layout.Context, env shell.Env, p *pane, e key.Event) {
	if e.Modifiers.Contain(key.ModShift) {
		t.extendKey(gtx, env, p, e)
		return
	}
	switch e.Name { //nolint:exhaustive // key.Name includes arbitrary printable key names.
	case "O", "C", "A", "F":
		shortcuts[e.Name](t, gtx, p)
	case key.NameReturn, key.NameEnter:
		t.openCaretLink(p)
	case key.NameEscape:
		if t.find.open {
			t.closeFind(gtx)
			return
		}
		p.sel.Selected = false
	case key.NameLeftArrow, key.NameRightArrow:
		p.moveCaret(e.Name == key.NameRightArrow, e.Modifiers.Contain(key.ModShortcut))
	default:
		p.scrollKey(e.Name)
	}
}

var shortcuts = map[key.Name]func(*Transcript, layout.Context, *pane){
	"O": (*Transcript).openLatest,
	"C": (*Transcript).copySelection,
	"A": func(_ *Transcript, _ layout.Context, p *pane) { p.selectAll() },
	"F": func(t *Transcript, _ layout.Context, _ *pane) { t.OpenFind() },
}

func (p *pane) selectAll() {
	if all, err := p.scope.All(); err == nil {
		p.sel.Selection, p.sel.Selected = all, true
	}
}

func (p *pane) scrollKey(name key.Name) {
	height := float64(p.heightPx) / float64(p.pxPerDp)
	page := height * 0.9
	step := float64(theme.RequestScrollStep)
	if !p.vp.Following() {
		step = min(step, height/4)
	}
	switch name { //nolint:exhaustive // key.Name includes arbitrary printable key names
	case key.NamePageUp:
		p.scrolled -= page
	case key.NamePageDown:
		p.scrolled += page
	case key.NameUpArrow:
		p.scrolled -= step
	case key.NameDownArrow:
		p.scrolled += step
	case key.NameHome:
		p.scrolled = 0
		p.vp.ScrollBy(-p.vp.Total())
		p.pinTop = p.vp.Following() && p.vp.Total() > height
	case key.NameEnd:
		p.scrolled += p.vp.Total()
	}
}

func (t *Transcript) extendKey(gtx layout.Context, env shell.Env, p *pane, e key.Event) {
	if !p.sel.Selected {
		return
	}
	far := e.Modifiers.Contain(key.ModShortcut)
	flow := func(i int) (*document.Flow, bool) {
		f, _, ok := t.navigationLayout(gtx, env, p, i, nil)
		return f, ok
	}
	before := p.sel.Selection.Focus
	switch e.Name { //nolint:exhaustive // key.Name includes arbitrary printable key names
	case key.NameUpArrow, key.NameDownArrow:
		p.extendLine(e.Name == key.NameDownArrow, flow)
	case key.NameHome, key.NameEnd:
		p.extendEdge(e.Name == key.NameEnd, far, flow)
	default:
		p.extend(e.Name == key.NameRightArrow, far)
	}
	if e.Name != key.NameUpArrow && e.Name != key.NameDownArrow {
		p.goalSet = false
	}
	p.revealCaret = p.revealCaret || p.sel.Selection.Focus != before
}

func (p *pane) fitMatch(height int) {
	pos := p.sel.Selection.Focus
	row, ok := p.vp.Locate(p.scope, pos)
	at, found := p.resolve(pos)
	if !ok || !found || p.vp.Following() {
		return
	}
	for _, item := range p.placed {
		if item.index != row {
			continue
		}
		flow := item.flow()
		if flow == nil {
			return
		}
		_, top, bottom := caretPixels(flow, at.text, pos.Affinity)
		y := item.y + item.text.Y
		if y+top < p.heightPx && y+bottom > height {
			p.sel.Anchor = document.Anchor{Position: pos, Displacement: float32(height-item.text.Y-bottom+top) / p.pxPerDp}
			p.pinTop = false
		}
		return
	}
}

func caretPixels(flow *document.Flow, at int, affinity document.Affinity) (float32, int, int) {
	x, top, bottom := flow.Caret(min(max(at, flow.Row.Start), flow.Row.End), affinity)
	return x, int(math.Floor(float64(top))), int(math.Ceil(float64(bottom)))
}

func (t *Transcript) scrollCaret(gtx layout.Context, env shell.Env, p *pane, measured map[int]laid) *hscroll {
	focus := p.sel.Selection.Focus
	i, ok := p.vp.Locate(p.scope, focus)
	if !ok {
		return nil
	}
	var moved *hscroll
	y := p.vp.RowTop(i)
	end := y + float64(p.vp.Height(i))
	if flow, offset, ok := t.navigationLayout(gtx, env, p, i, measured); ok {
		if s, ok := p.resolve(focus); ok {
			x, top, bottom := caretPixels(flow, s.text, focus.Affinity)
			y += float64(offset+top) / float64(p.pxPerDp)
			end = y + float64(bottom-top)/float64(p.pxPerDp)
			moved = p.revealX(i, x+flow.Inset, flow)
		}
	}
	top := p.vp.Offset()
	height := float64(gtx.Constraints.Max.Y) / float64(p.pxPerDp)
	switch {
	case y < top:
		p.vp.ScrollBy(y - top)
	case end > top+height:
		p.vp.ScrollBy(end - top - height)
	}
	p.pinTop = false
	p.captureAnchor()
	return moved
}

func (p *pane) moveCaret(forward, word bool) {
	if p.scope.Len() == 0 {
		return
	}
	if !p.sel.Selected {
		edge := p.scope.Edge(0, false)
		if !forward {
			edge = p.scope.Edge(p.scope.Len()-1, true)
		}
		p.sel.Selection, p.sel.Selected = document.Caret(edge), true
	} else {
		p.extend(forward, word)
		p.sel.Selection = document.Caret(p.sel.Selection.Focus)
	}
	p.goalSet, p.revealCaret = false, true
}

func (p *pane) extendLine(down bool, flow document.Layout) {
	focus := p.sel.Selection.Focus
	if !p.goalSet {
		x, err := p.vp.CaretX(p.scope, focus, flow)
		if err != nil {
			return
		}
		p.goal, p.goalSet = x, true
	}
	move := p.vp.LineUp
	if down {
		move = p.vp.LineDown
	}
	if next, moved, err := move(p.scope, focus, p.goal, flow); err == nil && moved {
		p.sel.Selection = p.sel.Selection.Extend(next)
	}
}

func (p *pane) extendEdge(end, whole bool, flow document.Layout) {
	focus := p.sel.Selection.Focus
	var next document.Position
	var err error
	switch {
	case whole && end:
		next = p.scope.Edge(p.scope.Len()-1, true)
	case whole:
		next = p.scope.Edge(0, false)
	case end:
		next, err = p.vp.LineEnd(p.scope, focus, flow)
	default:
		next, err = p.vp.LineStart(p.scope, focus, flow)
	}
	if err == nil {
		p.sel.Selection = p.sel.Selection.Extend(next)
	}
}

func (p *pane) extend(forward, word bool) {
	if !p.sel.Selected {
		return
	}
	focus := p.sel.Selection.Focus
	e, ok := p.scope.Index(focus.Document)
	if !ok {
		return
	}
	doc, _ := p.scope.Loaded(e)
	step := document.StepGrapheme
	if word {
		step = document.StepWord
	}
	move := doc.Previous
	if forward {
		move = doc.Next
	}
	next, moved, err := move(focus, step)
	if err != nil {
		return
	}
	if !moved {
		next, moved = p.crossDocument(e, forward)
	}
	if moved {
		p.sel.Selection = p.sel.Selection.Extend(next)
	}
}

func (p *pane) crossDocument(e int, forward bool) (document.Position, bool) {
	step := -1
	if forward {
		step = 1
	}
	for at := e + step; at >= 0 && at < p.scope.Len(); at += step {
		doc, ok := p.scope.Loaded(at)
		if !ok || doc.Len() == 0 {
			continue
		}
		if forward {
			start, err := doc.Start()
			return start, err == nil
		}
		end, err := doc.End()
		return end, err == nil
	}
	return document.Position{}, false
}

func (t *Transcript) pointerFor(gtx layout.Context, p *pane, tag event.Tag) {
	filter := pointer.Filter{
		Target: tag, Kinds: pointer.Press | pointer.Drag | pointer.Release | pointer.Scroll,
		ScrollX: pointer.ScrollRange{Min: -1 << 24, Max: 1 << 24},
		ScrollY: pointer.ScrollRange{Min: -1 << 24, Max: 1 << 24},
	}
	for {
		ev, ok := gtx.Event(filter)
		if !ok {
			return
		}
		if e, ok := ev.(pointer.Event); ok {
			t.handlePointer(gtx, p, tag, e)
		}
	}
}

func (t *Transcript) handlePointer(gtx layout.Context, p *pane, tag event.Tag, e pointer.Event) {
	switch e.Kind {
	case pointer.Scroll:
		t.scrollPointer(p, e)
	case pointer.Press:
		gtx.Execute(key.FocusCmd{Tag: tag})
		t.press(gtx, p, e)
	case pointer.Drag:
		t.drag(gtx, p, e)
	case pointer.Release:
		t.release(p, e)
	case pointer.Cancel:
		p.press = pressState{}
	case pointer.Move, pointer.Enter, pointer.Leave:
	}
}

func (t *Transcript) scrollPointer(p *pane, e pointer.Event) {
	if t.scrollHorizontalTarget(p, e) {
		return
	}
	p.scrolled += float64(e.Scroll.Y / p.pxPerDp)
}

func (t *Transcript) scrollHorizontalTarget(p *pane, e pointer.Event) bool {
	if e.Scroll.X == 0 && !e.Modifiers.Contain(key.ModShift) {
		return false
	}
	pl, local, ok := p.placedAt(e.Position)
	if !ok {
		return false
	}
	dx := e.Scroll.X
	if dx == 0 {
		dx = e.Scroll.Y
	}
	if pl.split != nil {
		side := 0
		if local.X >= float32(pl.split.width/2) {
			side = 1
		}
		pl.row.diffActions.scroll(side, dx, float32(pl.split.cells[side].width))
		return true
	}
	return pl.scroll != nil && pl.scroll.scrollHorizontal(dx)
}

func (p *pane) clicks(now time.Time, at f32.Point) int {
	near := at.Sub(p.press.where)
	if now.Sub(p.press.at) < multiClick && near.X*near.X+near.Y*near.Y < 64 {
		return p.press.count + 1
	}
	return 1
}

func (t *Transcript) press(gtx layout.Context, p *pane, e pointer.Event) {
	pos, ok := p.hit(e.Position)
	p.press = pressState{at: gtx.Now, where: e.Position, count: p.clicks(gtx.Now, e.Position), drag: ok}
	p.goalSet = false
	if !ok {
		p.sel.Selected = false
		return
	}
	if p.press.count == 1 && e.Modifiers == 0 {
		p.press.link, p.press.linked = p.linkAt(e.Position)
	}
	switch {
	case e.Modifiers.Contain(key.ModShift) && p.sel.Selected:
		p.sel.Selection = p.sel.Selection.Extend(pos)
	case p.press.count == 2:
		p.selectWith(pos, (*document.Document).Word)
	case p.press.count >= 3:
		p.selectLine(e.Position)
	default:
		p.sel.Selection, p.sel.Selected = document.Caret(pos), true
	}
}

func (p *pane) selectWith(pos document.Position, pick func(*document.Document, document.Position) (document.Selection, error)) {
	e, ok := p.scope.Index(pos.Document)
	if !ok {
		return
	}
	doc, _ := p.scope.Loaded(e)
	if sel, err := pick(doc, pos); err == nil {
		p.sel.Selection, p.sel.Selected = sel, true
	}
}

func (t *Transcript) drag(gtx layout.Context, p *pane, e pointer.Event) {
	if !p.press.drag || !p.sel.Selected {
		return
	}
	p.press.linked = false
	p.press.dragAt = e.Position
	if e.Position.Y < 0 || e.Position.Y >= float32(p.heightPx) {
		if p.press.dragTime.IsZero() {
			p.press.dragTime = gtx.Now
		}
		return
	}
	p.press.dragTime = time.Time{}
	if pos, ok := p.hit(e.Position); ok {
		p.sel.Selection = p.sel.Selection.Extend(pos)
	}
}

func (t *Transcript) scrollDrag(gtx layout.Context, p *pane) {
	if !p.press.drag || p.press.dragTime.IsZero() {
		return
	}
	before := p.vp.Offset()
	elapsed := min(max(gtx.Now.Sub(p.press.dragTime), 0), dragStepLimit)
	p.press.dragTime = gtx.Now
	p.vp.DragScroll(float64(p.press.dragAt.Y/p.pxPerDp), elapsed.Seconds())
	p.pinTop = false
	p.captureAnchor()
	if elapsed == 0 || p.vp.Offset() != before {
		gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(dragFrame)})
	}
}

func (t *Transcript) selectDragEdge(gtx layout.Context, p *pane) {
	if !p.press.drag || p.press.dragTime.IsZero() {
		return
	}
	at := p.press.dragAt
	after := at.Y >= 0
	if after {
		at.Y = float32(gtx.Constraints.Max.Y - 1)
	} else {
		at.Y = 0
	}
	if pos, ok := p.hit(at); ok {
		p.sel.Selection = p.sel.Selection.Extend(pos)
		return
	}
	nearest := p.dragEdgeRow(int(at.Y), after)
	if nearest == nil {
		return
	}
	top := float32(nearest.y + nearest.text.Y)
	local := f32.Pt(at.X-float32(nearest.text.X), min(max(at.Y-top, 0), float32(nearest.size().Y-1)))
	if pos, ok := nearest.hit(local); ok {
		p.sel.Selection = p.sel.Selection.Extend(pos)
	}
}

func (p *pane) dragEdgeRow(y int, bottom bool) *placed {
	var nearest *placed
	for i := range p.placed {
		pl := &p.placed[i]
		height := pl.size().Y
		if height == 0 {
			continue
		}
		top := pl.y + pl.text.Y
		if bottom && top <= y {
			nearest = pl
		}
		if !bottom && top+height > y {
			return pl
		}
	}
	return nearest
}

func (p *pane) placedAt(at f32.Point) (placed, f32.Point, bool) {
	for _, pl := range p.placed {
		top := float32(pl.y + pl.text.Y)
		if at.Y < top || at.Y >= top+float32(pl.size().Y) {
			continue
		}
		return pl, f32.Pt(at.X-float32(pl.text.X), at.Y-top), true
	}
	return placed{}, f32.Point{}, false
}

func (p *pane) hit(at f32.Point) (document.Position, bool) {
	pl, local, ok := p.placedAt(at)
	if !ok {
		return document.Position{}, false
	}
	return pl.hit(local)
}

func (p *pane) selectLine(at f32.Point) {
	pl, local, ok := p.placedAt(at)
	if !ok {
		return
	}
	if sel, err := pl.row.doc.LineSelection(pl.block, pl.flow(), local.Y); err == nil {
		p.sel.Selection, p.sel.Selected = sel, true
	}
}
