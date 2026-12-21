//go:build gui

package chrome

import (
	"image"
	"testing"

	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestRevealKeepsFocusedRowsReachable(t *testing.T) {
	for _, tall := range []int{-1, 3, 10} {
		exerciseReveal(t, tall)
	}
}

func exerciseReveal(t *testing.T, tall int) {
	t.Helper()
	r := newRig(t)
	r.size = image.Pt(200, 100)
	var bar Scrollbar
	list := layout.List{Axis: layout.Vertical}
	count := 20
	height := func(row int) int {
		if row == tall {
			return 200
		}
		return 30
	}
	paint := func(gtx layout.Context) layout.Dimensions {
		return bar.LayoutList(gtx, theme.Day.Palette(), &list, count, func(gtx layout.Context, i int) layout.Dimensions {
			return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, height(i))}
		})
	}
	r.frame(paint)
	for _, target := range []int{1, 3, 0, 4, 19, 7, 10, 5, 2, 19} {
		before := list.Position
		y := revealOffset(before, target, height)
		visible := y >= 0 && y+height(target) <= r.size.Y
		bar.RevealListItem(&list, target, count)
		bar.RevealListItem(&list, target, count)
		r.frame(paint)
		r.frame(paint)
		r.checkRevealPoint(list.Position, target, height)
		if visible && before != list.Position {
			t.Fatalf("already-visible row %d moved: %+v to %+v", target, before, list.Position)
		}
		at := list.Position
		bar.RevealListItem(&list, target, count)
		if _, woke := r.frame(paint); woke || list.Position != at {
			t.Fatalf("repeated reveal of row %d was not stable", target)
		}
	}
	count = 5
	r.frame(paint)
	checkStaleReveal(t, &bar, &list, count)
}

func TestRevealPendingKeepsTallRowVisibleAfterShrink(t *testing.T) {
	r := newRig(t)
	r.size = image.Pt(200, 100)
	var bar Scrollbar
	list := layout.List{Axis: layout.Vertical}
	count := 20
	height := func(row int) int {
		if row == 3 {
			return 200
		}
		return 30
	}
	paint := func(gtx layout.Context) layout.Dimensions {
		return bar.LayoutList(gtx, theme.Day.Palette(), &list, count, func(gtx layout.Context, i int) layout.Dimensions {
			return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, height(i))}
		})
	}
	r.frame(paint)
	if !bar.RevealListItem(&list, 3, count) {
		t.Fatalf("reveal of row 3 did not arm pending reveal")
	}
	r.size = image.Pt(200, 60)
	r.frame(paint)
	r.frame(paint)
	r.checkRevealPoint(list.Position, 3, height)
	at := list.Position
	bar.RevealListItem(&list, 3, count)
	r.frame(paint)
	if list.Position != at {
		t.Fatalf("repeated reveal of row 3 was not stable: %+v to %+v", at, list.Position)
	}
}

func checkStaleReveal(t *testing.T, bar *Scrollbar, list *layout.List, count int) {
	t.Helper()
	last := list.Position
	for _, stale := range []int{-1, count, 19} {
		if bar.RevealListItem(list, stale, count) || last != list.Position {
			t.Errorf("stale index %d moved a %d-row list", stale, count)
		}
	}
}

func (r *testRig) checkRevealPoint(pos layout.Position, target int, height func(int) int) {
	r.t.Helper()
	y := revealOffset(pos, target, height)
	if y < 0 || y+min(height(target), r.size.Y) > r.size.Y {
		r.t.Fatalf("target=%d: focus at %d with height %d in %dpx viewport", target, y, height(target), r.size.Y)
	}
}

func revealOffset(pos layout.Position, row int, height func(int) int) int {
	y := -pos.Offset
	for i := pos.First; i < row; i++ {
		y += height(i)
	}
	for i := row; i < pos.First; i++ {
		y -= height(i)
	}
	return y
}
