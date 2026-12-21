//go:build gui

package chrome

import (
	"image"
	"image/color"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/text"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type BannerTone uint8

const (
	BannerStatus BannerTone = iota
	BannerWarning
	BannerFailure
	BannerOtherThread
)

type Banner struct {
	Palette theme.Palette
	Tone    BannerTone
	Text    string
	Actions []layout.Widget
}

func (b Banner) colors() (ink, edge color.NRGBA) {
	p := b.Palette
	switch b.Tone {
	case BannerWarning:
		return p.WarningText, p.Strong
	case BannerFailure:
		return p.FailedText, p.Strong
	case BannerOtherThread:
		return p.Text, p.Strong
	case BannerStatus:
	}
	return p.Text, p.Line
}

func (b Banner) Layout(gtx layout.Context, shaper *text.Shaper) layout.Dimensions {
	ink, edge := b.colors()
	style := TextStyle{
		Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeSmall,
		Leading: theme.LeadingCode, Tracking: theme.TrackingBody, Color: ink,
	}
	if b.Tone == BannerFailure {
		style.Weight = theme.WeightStrong
	}
	pad := layout.Inset{Top: unit.Dp(theme.Space2), Bottom: unit.Dp(theme.Space2), Left: unit.Dp(theme.Space3), Right: unit.Dp(theme.Space3)}
	gtx.Constraints.Min.X = gtx.Constraints.Max.X
	body, dims := Record(gtx, func(gtx layout.Context) layout.Dimensions {
		return pad.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min = image.Point{}
			label := DrawText(gtx, shaper, style, b.Text)
			return placeActions(gtx, label.Size, b.Actions)
		})
	})
	bounds := image.Rectangle{Max: dims.Size}
	radius := Dp(gtx, theme.RadiusControl)
	FillRRect(gtx, b.Palette.Surface, bounds, radius)
	StrokeRRect(gtx, edge, bounds, radius, Dp(gtx, theme.BorderWidth))
	body.Add(gtx.Ops)
	return dims
}

func placeActions(gtx layout.Context, label image.Point, actions []layout.Widget) layout.Dimensions {
	gap := Dp(gtx, theme.Space3)
	avail := gtx.Constraints.Max.X
	x, y, height := label.X, 0, label.Y
	for _, action := range actions {
		call, dims := Record(gtx, action)
		w := min(dims.Size.X, avail)
		if x > 0 && x+gap+w > avail {
			x, y, height = 0, y+height+gap, 0
		}
		if x > 0 {
			x += gap
		}
		grow := 0
		if dims.Size.X <= avail {
			grow = FocusOutset(gtx)
		}
		placeClipped(gtx, image.Pt(x, y), image.Pt(w, dims.Size.Y), call, grow)
		x += w
		height = max(height, dims.Size.Y)
	}
	return layout.Dimensions{Size: image.Pt(avail, y+height)}
}

func placeClipped(gtx layout.Context, at, size image.Point, call op.CallOp, grow int) {
	offset := op.Offset(at).Push(gtx.Ops)
	clipped := clip.Rect{Min: image.Pt(-grow, -grow), Max: size.Add(image.Pt(grow, grow))}.Push(gtx.Ops)
	call.Add(gtx.Ops)
	clipped.Pop()
	offset.Pop()
}
