//go:build gui

package chrome

import (
	"image"
	"testing"

	"gioui.org/layout"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestNativeBannerActivatesOnlyTheAvailableRequestedButton(t *testing.T) {
	r := newRig(t)
	ax := accesstest.New()
	p := theme.Day.Palette()
	retry := TextButton{Click: new(widget.Clickable), Label: "Retry", Palette: p}
	settings := TextButton{Click: new(widget.Clickable), Label: "Open Settings", Palette: p}
	banner := Banner{Text: "Connection interrupted.", Palette: p, Actions: []layout.Widget{
		func(gtx layout.Context) layout.Dimensions { return retry.Layout(gtx, r.shaper) },
		func(gtx layout.Context) layout.Dimensions { return settings.Layout(gtx, r.shaper) },
	}}
	var hits int
	draw := func(gtx layout.Context) layout.Dimensions {
		gtx = ax.Begin(gtx)
		if retry.Clicked(gtx) {
			t.Fatal("activating Settings retried the connection")
		}
		if settings.Clicked(gtx) {
			hits++
		}
		dims := banner.Layout(gtx, r.shaper)
		ax.End(t, gtx)
		return dims
	}
	dims, _ := r.frame(draw)
	bounds := image.Rectangle{Max: dims.Size}
	first := ax.Find(t, retry.Label, platform.RoleButton)
	second := ax.Find(t, settings.Label, platform.RoleButton)
	checkBannerButtons(t, bounds, first, second)
	ax.Request(t, second, platform.ActionActivate)
	r.frame(draw)
	if hits != 1 {
		t.Fatalf("native activation started %d operations", hits)
	}
	settings.Busy = "Opening settings…"
	r.frame(draw)
	busy := ax.Find(t, settings.Label, platform.RoleButton)
	if !busy.Disabled || busy.Description != settings.Busy || busy.ID != second.ID {
		t.Fatalf("lost busy operation: %+v", busy)
	}
	ax.Request(t, busy, platform.ActionActivate)
	r.frame(draw)
	if hits != 1 {
		t.Fatalf("one eligible request triggered %d operations", hits)
	}
}

func checkBannerButtons(t *testing.T, bounds image.Rectangle, first, second platform.SemanticNode) {
	t.Helper()
	for _, n := range []platform.SemanticNode{first, second} {
		if n.Disabled || n.Bounds.Empty() || !n.Bounds.In(bounds) {
			t.Fatalf("inaccessible banner action %q in %v: %+v", n.Name, bounds, n)
		}
	}
	if first.Bounds.Overlaps(second.Bounds) {
		t.Fatal("the two native actions share a target")
	}
}
