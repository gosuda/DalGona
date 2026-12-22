//go:build gui

package chrome

import (
	"image"
	"testing"
	"time"

	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestTooltipDepartureNotTextRestoresIt(t *testing.T) {
	r := newRig(t)
	var tip Tooltip
	spec := TooltipSpec{Shaper: r.shaper, Palette: theme.Night.Palette(), Text: "Local", Focused: true}
	draw := func(gtx layout.Context) layout.Dimensions {
		return tip.Layout(gtx, spec, func(layout.Context) layout.Dimensions {
			return layout.Dimensions{Size: image.Pt(80, 28)}
		})
	}
	check := func(label string, visible bool, due time.Time) {
		t.Helper()
		_, at, woke := r.frameAt(draw)
		r.wantTip(label, woke, !due.IsZero(), tip.Visible(), visible)
		if woke && !at.Equal(due) {
			t.Fatalf("%s wake at %v, want %v", label, at, due)
		}
	}
	var idle time.Time
	check("focus", true, idle)
	tip.Dismiss()
	spec.Hovered = true
	for _, label := range []string{"Local offline", "", "Local connected"} {
		spec.Text = label
		r.now = r.now.Add(TooltipDelay)
		check("dismissed on changing label", false, idle)
		spec.Focused = false
		check("pointer remains", false, idle)
	}
	spec.Hovered = false
	check("departure", false, idle)
	spec.Hovered = true
	due := r.now.Add(TooltipDelay)
	check("new hover", false, due)
	r.now = due.Add(-time.Millisecond)
	spec.Text = "Updated"
	check("same target", false, due)
	r.now = due
	check("original deadline", true, idle)
	spec.Text = ""
	check("no label", false, idle)
	spec.Text = "Available"
	check("label returns", true, idle)
}
