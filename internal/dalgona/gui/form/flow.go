//go:build gui

package form

import (
	"image"

	"gioui.org/io/event"
	"gioui.org/layout"
	"gioui.org/op"

	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func Flow(gtx layout.Context, gap theme.Dp, widgets ...layout.Widget) layout.Dimensions {
	return flowRows(gtx, chrome.Dp(gtx, gap), 0, widgets)
}

func Segments(gtx layout.Context, register func(event.Tag), env Env, controls []Control, options []Option) layout.Dimensions {
	n := min(len(controls), len(options))
	widgets := make([]layout.Widget, 0, n)
	for i := range n {
		control := &controls[i]
		option := options[i]
		widgets = append(widgets, func(gtx layout.Context) layout.Dimensions {
			return control.chipRadio(gtx, register, env, option)
		})
	}
	return flowRows(gtx, chrome.Dp(gtx, theme.Space3), chrome.FocusOutset(gtx), widgets)
}

type flowPiece struct {
	call op.CallOp
	at   image.Point
}

func flowRows(gtx layout.Context, gap int, outset int, widgets []layout.Widget) layout.Dimensions {
	room := max(0, gtx.Constraints.Max.X-2*outset)
	child := gtx
	child.Constraints.Min = image.Point{}
	child.Constraints.Max.X = room
	child.Constraints.Max.Y = max(0, gtx.Constraints.Max.Y-2*outset)
	pieces := make([]flowPiece, 0, len(widgets))
	x, y, line, width := 0, 0, 0, 0
	for _, w := range widgets {
		if w == nil {
			continue
		}
		call, dims := chrome.Record(child, w)
		if x > 0 && x+dims.Size.X > room {
			x, y, line = 0, y+line+gap, 0
		}
		pieces = append(pieces, flowPiece{call: call, at: image.Pt(x+outset, y+outset)})
		width = max(width, x+dims.Size.X)
		x += dims.Size.X + gap
		line = max(line, dims.Size.Y)
	}
	inset := 0
	if len(pieces) > 0 {
		inset = outset
	}
	for _, piece := range pieces {
		chrome.Place(gtx, piece.at, piece.call)
	}
	return layout.Dimensions{Size: image.Pt(width+2*inset, y+line+2*inset)}
}
