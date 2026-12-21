//go:build gui

package panel

import (
	"cmp"
	"image"
	"slices"

	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"

	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
)

type focusRow struct{ index, start, end int }

type panelFocus struct {
	ring, ordered                        []event.Tag
	rows                                 []focusRow
	rowCount, footerAt, prevRowCount     int
	seekIndex, seekStep                  int
	focusedRow, revealRow                int
	focused, reveal, recovery, stepFocus event.Tag
	settle, clipped, clippedManual       bool
	focusedRowOK, revealRowOK            bool
	revealAuto, driven                   bool
	viewport                             image.Point
}

func (f *panelFocus) orderBody(footer int) {
	slices.SortFunc(f.rows, func(a, b focusRow) int { return cmp.Compare(a.index, b.index) })
	f.ordered = f.ordered[:0]
	for i, row := range f.rows {
		f.rows[i].start = len(f.ordered)
		f.ordered = append(f.ordered, f.ring[row.start:row.end]...)
		f.rows[i].end = len(f.ordered)
	}
	f.footerAt = len(f.ordered)
	f.ordered = append(f.ordered, f.ring[:footer]...)
	f.ring, f.ordered = f.ordered, f.ring
}

func (f *panelFocus) rowOf(tag event.Tag) (int, bool) {
	if tag == nil {
		return 0, false
	}
	at := slices.Index(f.ring, tag)
	if at < 0 {
		return 0, false
	}
	for _, row := range f.rows {
		if at >= row.start && at < row.end {
			return row.index, true
		}
	}
	return 0, false
}

func (f *Frame) syncRows() {
	if f.focused == nil {
		f.focusedRowOK = false
	} else if row, ok := f.rowOf(f.focused); ok {
		first, end := wholeRows(f.body.Position)
		f.focusedRow, f.focusedRowOK = row, first <= row && row < end
	} else if slices.Contains(f.ring[f.footerAt:], f.focused) {
		f.focusedRowOK = false
	}
	if row, ok := f.rowOf(f.reveal); ok {
		f.revealRow, f.revealRowOK = row, true
	}
}

func (f *panelFocus) shiftTargetRows(delta int) {
	if f.focusedRowOK {
		f.focusedRow = max(0, f.focusedRow+delta)
	}
	if f.revealRowOK {
		f.revealRow = max(0, f.revealRow+delta)
	}
}

func (f *panelFocus) hasFocus(gtx layout.Context) bool {
	return slices.IndexFunc(f.ring, gtx.Focused) >= 0
}

func (f *Frame) steppedTo(tag event.Tag) bool {
	return tag != nil && f.stepFocus == tag
}

func (f *Frame) traverse(gtx layout.Context) {
	for {
		e, ok := gtx.Event(key.Filter{Name: key.NameTab, Optional: key.ModShift})
		if !ok {
			return
		}
		press, isKey := e.(key.Event)
		if !isKey || press.State != key.Press {
			continue
		}
		step := 1
		if press.Modifiers.Contain(key.ModShift) {
			step = -1
		}
		f.Step(gtx, step)
	}
}

func (f *Frame) Step(gtx layout.Context, step int) {
	if len(f.ring) == 0 {
		return
	}
	at := slices.IndexFunc(f.ring, gtx.Focused)
	if len(f.rows) != 0 {
		index := f.adjacentRow(at, step)
		if index >= 0 && index < f.rowCount {
			f.seek(gtx, index, step)
			return
		}
	}
	if at < 0 && step < 0 {
		at = 0
	}
	f.focusAt(gtx, (at+step+len(f.ring))%len(f.ring))
}

func (f *Frame) adjacentRow(at, step int) int {
	pos := f.body.Position
	end := pos.First + pos.Count
	if step > 0 {
		if at == len(f.ring)-1 && pos.First > 0 {
			return 0
		}
		if at == f.footerAt-1 {
			return max(end, f.rows[len(f.rows)-1].index+1)
		}
		return -1
	}
	if at == f.footerAt && end < f.rowCount {
		return f.rowCount - 1
	}
	if at == 0 {
		return min(pos.First, f.rows[0].index) - 1
	}
	return -1
}

func (f *Frame) seek(gtx layout.Context, index, step int) {
	f.seekIndex, f.seekStep = index, step
	f.driven = true
	f.body.ScrollTo(index)
	gtx.Execute(op.InvalidateCmd{})
}

func (f *panelFocus) entryAt(index, step int) (int, bool) {
	i, found := slices.BinarySearchFunc(f.rows, index, func(row focusRow, target int) int {
		return cmp.Compare(row.index, target)
	})
	if step < 0 && !found {
		i--
	}
	if i < 0 || i >= len(f.rows) {
		return 0, false
	}
	if step < 0 {
		return f.rows[i].end - 1, true
	}
	return f.rows[i].start, true
}

func (f *Frame) finishSeek(gtx layout.Context) {
	index, step := f.seekIndex, f.seekStep
	f.seekStep = 0
	if at, ok := f.entryAt(index, step); ok {
		f.focusAt(gtx, at)
		return
	}
	pos := f.body.Position
	next, footer := max(index+1, pos.First+pos.Count), f.footerAt
	if step < 0 {
		next, footer = min(index, pos.First)-1, len(f.ring)-1
	}
	if next >= 0 && next < f.rowCount {
		f.seek(gtx, next, step)
		return
	}
	if f.footerAt < len(f.ring) {
		f.focusAt(gtx, footer)
	}
}

func (f *Frame) focusAt(gtx layout.Context, at int) {
	f.Focus(gtx, f.ring[at])
	f.stepFocus = f.focused
}

func (f *Frame) Focus(gtx layout.Context, tag event.Tag) {
	f.focused = tag
	f.reveal = tag
	f.stepFocus = nil
	f.revealAuto, f.revealRowOK = false, false
	f.syncRows()
	gtx.Execute(key.FocusCmd{Tag: tag})
}

func wholeRows(pos layout.Position) (int, int) {
	first, end := pos.First, pos.First+pos.Count
	if pos.Offset > 0 {
		first++
	}
	if pos.OffsetLast < 0 {
		end--
	}
	return first, end
}

func (f *panelFocus) visibleTarget(pos layout.Position) event.Tag {
	first, end := wholeRows(pos)
	for _, row := range f.rows {
		if row.index >= first && row.index < end {
			return f.ring[row.start]
		}
	}
	if f.footerAt < len(f.ring) {
		return f.ring[len(f.ring)-1]
	}
	return nil
}

func (f *panelFocus) opening() bool { return f.settle && len(f.ring) != 0 }

func (f *Frame) trackViewport(gtx layout.Context, size image.Point, manual bool) {
	resized := f.viewport.X != size.X || f.viewport.Y > size.Y
	f.viewport = size
	if f.reveal != nil {
		return
	}
	if f.opening() {
		f.reveal = f.ring[0]
		f.revealAuto, f.revealRowOK = false, false
		f.syncRows()
	} else if resized && !manual && f.focused != nil && gtx.Focused(f.focused) {
		f.reveal = f.focused
		f.revealAuto = true
		f.revealRow = f.focusedRow
		f.revealRowOK = f.focusedRowOK && f.focused == f.stepFocus
	}
}

func (f *Frame) userScrolled(before layout.Position, driven bool) bool {
	posNow := f.body.Position
	return (posNow.First != before.First || posNow.Offset != before.Offset) && !driven
}

func (f *Frame) noteBodyVisibility(gtx layout.Context, before layout.Position, body op.CallOp, size image.Point, driven bool) {
	manual := f.userScrolled(before, driven)
	rowsChanged := f.prevRowCount != f.rowCount
	f.prevRowCount = f.rowCount
	if manual && f.revealAuto {
		f.reveal, f.revealAuto, f.revealRowOK = nil, false, false
	}
	if f.seekStep != 0 {
		f.finishSeek(gtx)
	}
	f.trackViewport(gtx, size, manual)
	pos := f.body.Position
	f.recovery, f.clipped, f.clippedManual = f.visibleTarget(pos), false, false
	if f.reveal != nil {
		f.revealTarget(gtx, body, size)
		return
	}
	if pos == before {
		return
	}
	if f.focused != nil && slices.Contains(f.ring[:f.footerAt], f.focused) {
		f.clipped = chrome.FocusScroll(body, image.Rectangle{Max: size}, f.focused) != 0
		f.clippedManual = manual && !rowsChanged
	}
}

func (f *Frame) revealTarget(gtx layout.Context, body op.CallOp, size image.Point) {
	tag := f.reveal
	f.reveal = nil
	index, found := f.rowOf(tag)
	if !found {
		f.revealMissing(gtx, tag)
		return
	}
	f.revealAuto, f.revealRowOK = false, false
	pos := f.body.Position
	if index < pos.First || index >= pos.First+pos.Count {
		f.revealRow, f.revealRowOK = index, true
		f.seekTarget(gtx, tag, index)
		return
	}
	first, end := wholeRows(pos)
	if index < first || index >= end {
		viewport := image.Rectangle{Max: size}.Inset(chrome.FocusOutset(gtx))
		f.adjustScroll(gtx, chrome.FocusScroll(body, viewport, chrome.FocusBoundsTag(tag)))
	}
}

func (f *Frame) revealMissing(gtx layout.Context, tag event.Tag) {
	if f.revealRowOK && f.revealRow >= 0 && f.revealRow < f.rowCount && f.body.Position.First != f.revealRow {
		f.revealRowOK = false
		f.seekTarget(gtx, tag, f.revealRow)
		return
	}
	f.revealAuto, f.revealRowOK = false, false
}

func (f *Frame) seekTarget(gtx layout.Context, tag event.Tag, index int) {
	f.reveal, f.driven = tag, true
	f.body.ScrollTo(index)
	gtx.Execute(op.InvalidateCmd{})
}

func (f *Frame) adjustScroll(gtx layout.Context, delta int) {
	pos := &f.body.Position
	if pos.First == 0 {
		delta = max(delta, -pos.Offset)
	}
	if pos.First+pos.Count == f.rowCount {
		delta = min(delta, max(0, -pos.OffsetLast))
	}
	if delta != 0 {
		pos.Offset += delta
		pos.BeforeEnd = true
		f.driven = true
		gtx.Execute(op.InvalidateCmd{})
	}
}

func (f *Frame) restoreOpening(gtx layout.Context) bool {
	if !f.opening() {
		return false
	}
	f.settle = false
	f.focused = f.ring[0]
	f.stepFocus = nil
	f.syncRows()
	gtx.Execute(key.FocusCmd{Tag: f.focused})
	return true
}

func (f *Frame) restoreStepped(gtx layout.Context) bool {
	if at := slices.IndexFunc(f.ring, gtx.Focused); at >= 0 && f.clipped && !f.clippedManual && f.ring[at] == f.stepFocus {
		f.focused = f.ring[at]
		f.reveal = f.focused
		f.syncRows()
		return true
	}
	return false
}

func (f *Frame) restoreVisible(gtx layout.Context) bool {
	if at := slices.IndexFunc(f.ring, gtx.Focused); at >= 0 && !f.clipped {
		f.focused = f.ring[at]
		f.syncRows()
		return true
	}
	return false
}

func (f *Frame) restore(gtx layout.Context) {
	if f.seekStep != 0 {
		return
	}
	if f.restoreOpening(gtx) {
		return
	}
	if f.restoreVisible(gtx) {
		return
	}
	if f.reveal != nil {
		return
	}
	if f.restoreStepped(gtx) {
		return
	}
	if f.focused != nil && (gtx.Focused(f.focused) || gtx.Focused(nil)) {
		f.focused = f.recovery
		f.stepFocus = nil
		f.syncRows()
		gtx.Execute(key.FocusCmd{Tag: f.focused})
		return
	}
	f.focused = nil
	f.stepFocus = nil
	f.syncRows()
}
