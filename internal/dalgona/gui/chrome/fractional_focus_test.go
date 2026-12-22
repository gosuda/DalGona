//go:build gui

package chrome

import (
	"image"
	"testing"

	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/record"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestBannerPreservesEveryFocusPixelAtFractionalScale(t *testing.T) {
	configureHeadlessTestEnv(t)
	p := theme.Day.Palette()
	for _, scale := range []float32{1.25, 1.5, 1.75} {
		r := newRig(t)
		metric := unit.Metric{PxPerDp: scale, PxPerSp: scale}
		retry := TextButton{Click: new(widget.Clickable), Label: "Retry", Kind: ButtonSecondary, Palette: p}
		b := Banner{Palette: p, Text: "Connection lost.", Actions: []layout.Widget{
			func(gtx layout.Context) layout.Dimensions { return retry.Layout(gtx, r.shaper) },
		}}
		draw := func(gtx layout.Context) layout.Dimensions {
			gtx.Metric = metric
			return b.Layout(gtx, r.shaper)
		}
		r.frame(draw)
		r.router.Source().Execute(key.FocusCmd{Tag: retry.Click})
		r.frame(draw)
		img, dims := renderBanner(t, r, draw, p.Canvas)
		regions := bannerRegions(t, r, []string{b.Text, retry.Label}, image.Rectangle{Max: dims.Size})
		box := regionBox(t, regions, retry.Label)
		x := box.Min.X + box.Dx()/2
		end := box.Min.Y - metric.Dp(unit.Dp(theme.FocusOffset))
		start := end - metric.Dp(unit.Dp(theme.FocusWidth))
		for y := start - 1; y <= end; y++ {
			want := p.Text
			if y < start || y == end {
				want = p.Surface
			}
			if got := img.RGBAAt(x, y); !record.BorderColorMatches(got, want) {
				t.Fatalf("scale %g, stroke [%d, %d): pixel (%d, %d) is %v, want %v", scale, start, end, x, y, got, want)
			}
		}
	}
}
