//go:build gui

package manage

import (
	"image"
	"slices"

	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type tone uint8

const (
	toneBody tone = iota
	toneDim
	toneHeading
	toneCode
	toneFailed
	toneWarning
	toneAdded
)

var pointShown func(gtx layout.Context, a action)

type action struct {
	ctl   *form.Control
	label string
	kind  chrome.ButtonKind
	off   bool
}

func styleFor(p theme.Palette, t tone) chrome.TextStyle {
	body := chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeBody, Leading: theme.LeadingBody, Tracking: theme.TrackingBody, Color: p.Text}
	switch t {
	case toneDim:
		body.Size, body.Leading, body.Color = theme.SizeSmall, theme.LeadingDescription, p.Dim
	case toneHeading:
		body = chrome.TextStyle{Face: platform.TitleFace, Weight: theme.WeightControl, Size: theme.SizeLabel, Leading: theme.LeadingLabel, Tracking: theme.TrackingBody, Color: p.Text}
	case toneCode:
		body = chrome.TextStyle{Face: platform.CodeFace, Weight: theme.WeightText, Size: theme.SizeSmall, Leading: theme.LeadingCode, Color: p.Text}
	case toneFailed:
		body.Weight, body.Color = theme.WeightStrong, p.FailedText
	case toneWarning:
		body.Color = p.WarningText
	case toneAdded:
		body.Color = p.AddedText
	case toneBody:
	}
	return body
}

func say(gtx layout.Context, env scene, t tone, s string) layout.Dimensions {
	gtx.Constraints.Min = image.Point{}
	return chrome.DrawText(gtx, env.Shaper, styleFor(env.Theme.Palette(), t), s)
}

func sayer(env scene, t tone, s string) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions { return say(gtx, env, t, s) }
}

func button(gtx layout.Context, env scene, a action) layout.Dimensions {
	a.ctl.Disabled = a.off
	if pointShown != nil && a.kind == chrome.ButtonPoint && !a.off && !env.Docked {
		pointShown(gtx, a)
	}
	return a.ctl.Button(gtx, env.owner.frame.Focusable, env.Env, a.label, a.kind)
}

func clicked(gtx layout.Context, c *form.Control, off bool) bool {
	c.Disabled = off
	return c.Clicked(gtx)
}

func fitControls(controls []form.Control, n int) []form.Control {
	if n < len(controls) {
		clear(controls[n:])
		return controls[:n]
	}
	return slices.Grow(controls, n-len(controls))[:n]
}

func pickedControl(gtx layout.Context, controls []form.Control, count int) int {
	at := -1
	for i := range min(len(controls), count) {
		if controls[i].Clicked(gtx) {
			at = i
		}
	}
	return at
}

func endpointChoiceWidget(env scene, picks *[]form.Control, selected client.EndpointID, label func(state.EndpointView) string) layout.Widget {
	eps := env.View.Endpoints()
	*picks = fitControls(*picks, len(eps))
	controls := *picks
	return func(gtx layout.Context) layout.Dimensions {
		items := make([]layout.Widget, 0, len(eps))
		for i, e := range eps {
			text := label(e)
			items = append(items, func(gtx layout.Context) layout.Dimensions {
				return controls[i].Item(gtx, env.owner.frame.Focusable, env.Env, form.Option{ID: platform.NodeID(access.Path("endpoint-choice", string(e.ID))), Label: text, Selected: e.ID == selected, Content: sayer(env, toneBody, text)})
			})
		}
		return form.Flow(gtx, theme.Space2, items...)
	}
}

func buttons(env scene, actions ...action) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		items := make([]layout.Widget, 0, len(actions))
		for _, a := range actions {
			if a.ctl == nil {
				continue
			}
			items = append(items, func(gtx layout.Context) layout.Dimensions { return button(gtx, env, a) })
		}
		return form.Flow(gtx, theme.Space3, items...)
	}
}

func stack(gtx layout.Context, gap theme.Dp, items ...layout.Widget) layout.Dimensions {
	space := chrome.Dp(gtx, gap)
	child := gtx
	child.Constraints.Min = image.Point{}
	child.Constraints.Max.Y = 1 << 24
	y, width := 0, 0
	for _, w := range items {
		if w == nil {
			continue
		}
		if y > 0 {
			y += space
		}
		call, dims := chrome.Record(child, w)
		chrome.Place(gtx, image.Pt(0, y), call)
		y += dims.Size.Y
		width = max(width, dims.Size.X)
	}
	return layout.Dimensions{Size: image.Pt(width, y)}
}

func fieldLayout(gtx layout.Context, env scene, f *form.Field, label string) layout.Dimensions {
	return layoutField(gtx, env, f, label, false)
}

func disabledFieldLayout(gtx layout.Context, env scene, f *form.Field, label string) layout.Dimensions {
	return layoutField(gtx, env, f, label, true)
}

func layoutField(gtx layout.Context, env scene, f *form.Field, label string, off bool) layout.Dimensions {
	f.Label = label
	if off {
		gtx = gtx.Disabled()
	}
	return f.Layout(gtx, env.owner.frame.Focusable, env.Env)
}
