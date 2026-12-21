//go:build gui

package form

import (
	"cmp"
	"image"
	"image/color"

	"gioui.org/io/event"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/text"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type Env interface {
	FormPalette() theme.Palette
	FormHue() theme.Hue
	FormShaper() *text.Shaper
	FormClipboard() func() platform.ClipboardReader
	FormWake() func()
	FormStill() bool
	FormDocked() bool
}

type Control struct {
	Busy     string
	Disabled bool
	Reason   string

	click     widget.Clickable
	optionOff bool
}

func (c *Control) Tag() event.Tag {
	return &c.click
}

func (c *Control) inert() bool {
	return c.Disabled || c.Busy != "" || c.optionOff
}

func (c *Control) Clicked(gtx layout.Context) bool {
	return chrome.TextButton{Click: &c.click, Disabled: c.inert()}.Clicked(gtx)
}

func (c *Control) Button(gtx layout.Context, register func(event.Tag), env Env, label string, kind chrome.ButtonKind) layout.Dimensions {
	c.optionOff = false
	if env.FormDocked() && kind == chrome.ButtonPoint {
		kind = chrome.ButtonSecondary
	}
	if register != nil && !c.Disabled && (c.Busy == "" || gtx.Focused(c.Tag())) {
		register(c.Tag())
	}
	return chrome.TextButton{
		Click:    &c.click,
		Label:    label,
		Busy:     c.Busy,
		Reason:   c.Reason,
		Kind:     kind,
		Disabled: c.Disabled,
		Still:    env.FormStill(),
		Palette:  env.FormPalette(),
		Hue:      env.FormHue(),
	}.Layout(gtx, env.FormShaper())
}

type CustomFace struct {
	Ring   color.NRGBA
	Radius int
	Node   platform.SemanticNode
}

func (c *Control) ButtonFace(gtx layout.Context, shaper *text.Shaper, face chrome.TextButton, description string) layout.Dimensions {
	face.Click = &c.click
	face.Disabled, face.Busy, face.Reason = c.Disabled, c.Busy, c.Reason
	f := CustomFace{
		Ring:   face.Palette.Text,
		Radius: chrome.Dp(gtx, cmp.Or(face.Radius, theme.RadiusControl)),
		Node:   platform.SemanticNode{Role: platform.RoleButton, Name: face.Label, Description: description, Action: "activate"},
	}
	return c.Custom(gtx, f, func(gtx layout.Context, _ bool) layout.Dimensions {
		return chrome.TextButtonFace(gtx, shaper, face)
	})
}

func (c *Control) TextFace(gtx layout.Context, shaper *text.Shaper, face chrome.TextButton) layout.Dimensions {
	face.Click = &c.click
	face.Disabled, face.Busy, face.Reason = c.Disabled, c.Busy, c.Reason
	return chrome.TextButtonFace(gtx, shaper, face)
}

func (c *Control) PaintBox(gtx layout.Context, box chrome.ButtonBox, content func(layout.Context)) {
	box.Click = &c.click
	chrome.PaintButtonBox(gtx, box, content)
}

func (c *Control) Custom(gtx layout.Context, f CustomFace, w func(layout.Context, bool) layout.Dimensions) layout.Dimensions {
	c.optionOff = f.Node.Disabled
	off := c.inert() || !gtx.Enabled()
	if off {
		c.click = widget.Clickable{}
		gtx = gtx.Disabled()
		f.Node.Disabled = true
		f.Node.Reason = cmp.Or(f.Node.Reason, c.Reason, c.Busy)
	}
	return chrome.Clickable(gtx, &c.click, f.Ring, f.Radius, func(gtx layout.Context) layout.Dimensions {
		dims := w(gtx, !off && c.click.Hovered())
		if off {
			defer clip.Rect{Max: dims.Size}.Push(gtx.Ops).Pop()
		}
		f.Node.Add(gtx.Ops)
		access.Add(gtx, image.Rectangle{Max: dims.Size}, f.Node, access.Actions{Click: &c.click})
		return dims
	})
}
