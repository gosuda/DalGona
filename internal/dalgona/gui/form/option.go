//go:build gui

package form

import (
	"cmp"
	"image"

	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type Option struct {
	ID          platform.NodeID
	Label       string
	Description string
	Marker      string
	Selected    bool
	Disabled    bool
	Content     layout.Widget
}

type optionKind uint8

const (
	kindRadio optionKind = iota
	kindCheck
	kindItem
	kindChip
)

type optionLayout struct {
	register func(event.Tag)
	env      Env
	option   Option
	kind     optionKind
	itemRole platform.Role
	off      bool
}

func (c *Control) Radio(gtx layout.Context, register func(event.Tag), env Env, o Option) layout.Dimensions {
	return c.mark(gtx, optionLayout{register: register, env: env, option: o, kind: kindRadio})
}

func (c *Control) chipRadio(gtx layout.Context, register func(event.Tag), env Env, o Option) layout.Dimensions {
	return c.mark(gtx, optionLayout{register: register, env: env, option: o, kind: kindChip})
}

func (c *Control) Check(gtx layout.Context, register func(event.Tag), env Env, o Option) layout.Dimensions {
	return c.mark(gtx, optionLayout{register: register, env: env, option: o, kind: kindCheck})
}

func (c *Control) Item(gtx layout.Context, register func(event.Tag), env Env, o Option) layout.Dimensions {
	return c.mark(gtx, optionLayout{register: register, env: env, option: o, kind: kindItem, itemRole: platform.RoleButton})
}

func (c *Control) MenuItem(gtx layout.Context, env Env, o Option) layout.Dimensions {
	return c.mark(gtx, optionLayout{env: env, option: o, kind: kindItem, itemRole: platform.RoleMenuItem})
}

func (c *Control) prepare(gtx layout.Context, spec optionLayout) optionLayout {
	spec.off = c.Disabled || c.Busy != "" || spec.option.Disabled || !gtx.Enabled()
	c.optionOff = spec.option.Disabled
	if spec.off {
		c.click = widget.Clickable{}
	}
	if !spec.off && spec.register != nil {
		spec.register(c.Tag())
	}
	spec.option.Label = textinput.Escaped(spec.option.Label)
	spec.option.Description = textinput.Escaped(spec.option.Description)
	return spec
}

func (c *Control) semantics(gtx layout.Context, spec optionLayout) {
	spec.class().Add(gtx.Ops)
	semantic.LabelOp(optionName(spec.option)).Add(gtx.Ops)
	semantic.SelectedOp(spec.option.Selected).Add(gtx.Ops)
	semantic.EnabledOp(!spec.off).Add(gtx.Ops)
	if spec.option.Description != "" {
		semantic.DescriptionOp(spec.option.Description).Add(gtx.Ops)
	}
}

func (c *Control) mark(gtx layout.Context, spec optionLayout) layout.Dimensions {
	spec = c.prepare(gtx, spec)
	p := spec.env.FormPalette()
	inner := gtx
	if spec.off {
		inner = gtx.Disabled()
	}
	dims := chrome.Clickable(inner, &c.click, p.Text, chrome.Dp(gtx, theme.RadiusTag), func(gtx layout.Context) layout.Dimensions {
		dims := c.row(gtx, spec)
		if spec.off {
			defer clip.Rect{Max: dims.Size}.Push(gtx.Ops).Pop()
		}
		if spec.kind == kindItem && !spec.off {
			pointer.CursorPointer.Add(gtx.Ops)
		}
		c.semantics(gtx, spec)
		return dims
	})
	access.Add(gtx, image.Rectangle{Max: dims.Size}, c.node(spec), access.Actions{Click: &c.click})
	return dims
}

func (s optionLayout) class() semantic.ClassOp {
	switch s.kind {
	case kindRadio, kindChip:
		return semantic.RadioButton
	case kindCheck:
		return semantic.CheckBox
	case kindItem:
	}
	return semantic.Button
}

func (s optionLayout) chip() bool {
	return s.kind == kindChip
}

func (c *Control) node(spec optionLayout) platform.SemanticNode {
	n := platform.SemanticNode{
		ID: spec.option.ID, Name: optionName(spec.option), Description: spec.option.Description,
		Disabled: spec.off, Action: "select",
	}
	if spec.off {
		n.Reason = cmp.Or(c.Reason, c.Busy)
	}
	switch spec.kind {
	case kindRadio, kindChip:
		n.Role, n.Checked = platform.RoleRadioButton, spec.option.Selected
	case kindCheck:
		n.Role, n.Checked = platform.RoleCheckBox, spec.option.Selected
	case kindItem:
		n.Role, n.Selectable, n.Selected = spec.itemRole, true, spec.option.Selected
	}
	return n
}

func optionName(o Option) string {
	if o.Marker == "" {
		return o.Label
	}
	return o.Label + " " + o.Marker
}

func (s optionLayout) markColumn(gtx layout.Context) int {
	if s.kind == kindItem {
		return 0
	}
	return chrome.Dp(gtx, theme.OptionMarkColumn) + chrome.Dp(gtx, theme.OptionGap)
}

func (s optionLayout) geometry(gtx layout.Context, dims image.Point, padX, padY int) (int, image.Point) {
	column := s.markColumn(gtx)
	height := max(dims.Y+2*padY, chrome.Dp(gtx, theme.TargetMin))
	width := gtx.Constraints.Max.X
	if s.chip() {
		width = min(width, column+2*padX+dims.X)
	}
	return column, image.Pt(width, height)
}

func (c *Control) decorate(gtx layout.Context, spec optionLayout, size, dims image.Point, padY int) {
	p := spec.env.FormPalette()
	bounds := image.Rectangle{Max: size}
	radius := chrome.Dp(gtx, theme.RadiusTag)
	switch {
	case spec.kind == kindItem && spec.option.Selected && !spec.off:
		chrome.FillRRect(gtx, p.Tone, bounds, radius)
		if spec.option.Content != nil {
			barTop := chrome.Dp(gtx, theme.Space1)
			chrome.FillRect(gtx, p.AccentText, image.Rect(0, barTop, chrome.Dp(gtx, theme.SelectionBarWidth), size.Y-barTop))
		}
	case !spec.off && c.click.Hovered():
		chrome.RowHover(gtx, p, bounds, radius, false)
	}
	if spec.kind != kindItem {
		markSize := chrome.Dp(gtx, theme.OptionMarkSize)
		c.drawMark(gtx, p, image.Pt(0, padY+(min(dims.Y, markSize*2)-markSize)/2), markShape{size: markSize, filled: spec.option.Selected, round: spec.kind == kindRadio || spec.chip()})
	}
}

func (c *Control) row(gtx layout.Context, spec optionLayout) layout.Dimensions {
	if spec.option.Content != nil {
		return c.contentRow(gtx, spec)
	}
	pad := chrome.Dp(gtx, theme.OptionPaddingBlock)
	column := spec.markColumn(gtx)
	inner := gtx
	inner.Constraints.Min = image.Point{}
	inner.Constraints.Max.X = max(0, gtx.Constraints.Max.X-column)
	text := func(gtx layout.Context) layout.Dimensions { return flexOptionText(gtx, spec) }
	if spec.chip() {
		text = func(gtx layout.Context) layout.Dimensions { return naturalOptionText(gtx, spec) }
	}
	call, dims := chrome.Record(inner, text)
	column, size := spec.geometry(gtx, dims.Size, 0, pad)
	c.decorate(gtx, spec, size, dims.Size, pad)
	chrome.Place(gtx, image.Pt(column, pad), call)
	return layout.Dimensions{Size: size}
}

func (c *Control) contentRow(gtx layout.Context, spec optionLayout) layout.Dimensions {
	o := spec.option
	padX := chrome.Dp(gtx, theme.Space3)
	padY := chrome.Dp(gtx, theme.Space2)
	column := spec.markColumn(gtx)
	inner := gtx
	inner.Constraints.Min = image.Point{}
	inner.Constraints.Max.X = max(0, gtx.Constraints.Max.X-column-2*padX)
	inner.Constraints.Max.Y = 1 << 24
	call, dims := chrome.Record(inner, o.Content)
	column, size := spec.geometry(gtx, dims.Size, padX, padY)
	c.decorate(gtx, spec, size, dims.Size, padY)
	chrome.Place(gtx, image.Pt(column+padX, padY), call)
	return layout.Dimensions{Size: size}
}

type markShape struct {
	size   int
	filled bool
	round  bool
}

func (c *Control) drawMark(gtx layout.Context, p theme.Palette, at image.Point, m markShape) {
	radius := chrome.Dp(gtx, theme.RadiusEdit)
	if m.round {
		radius = m.size / 2
	}
	r := image.Rectangle{Min: at, Max: at.Add(image.Pt(m.size, m.size))}
	chrome.StrokeRRect(gtx, p.Strong, r, radius, chrome.Dp(gtx, theme.BorderWidth))
	if !m.filled {
		return
	}
	inset := m.size / 4
	dot := image.Rectangle{Min: r.Min.Add(image.Pt(inset, inset)), Max: r.Max.Sub(image.Pt(inset, inset))}
	chrome.FillRRect(gtx, p.Text, dot, chrome.InnerRadius(radius, inset))
}

func bodyStyle(p theme.Palette, off bool) chrome.TextStyle {
	st := chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeBody, Leading: theme.LeadingBody, Tracking: theme.TrackingBody, Color: p.Text}
	if off {
		st.Color = p.Dim
	}
	return st
}

func noteStyle(p theme.Palette) chrome.TextStyle {
	return chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeSmall, Leading: theme.LeadingDescription, Tracking: theme.TrackingBody, Color: p.Dim}
}

func flexOptionText(gtx layout.Context, spec optionLayout) layout.Dimensions {
	p := spec.env.FormPalette()
	o := spec.option
	label := bodyStyle(p, spec.off)
	children := []layout.FlexChild{layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Alignment: layout.Baseline}.Layout(gtx,
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				return chrome.PaintText(gtx, spec.env.FormShaper(), label, o.Label)
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return marker(gtx, spec.env, o.Marker) }),
		)
	})}
	if o.Description != "" {
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return chrome.PaintText(gtx, spec.env.FormShaper(), noteStyle(p), o.Description)
		}))
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

func naturalOptionText(gtx layout.Context, spec optionLayout) layout.Dimensions {
	p := spec.env.FormPalette()
	o := spec.option
	avail := gtx.Constraints.Max.X
	markerInner := gtx
	markerInner.Constraints.Min = image.Point{}
	markerCall, markerDims := chrome.Record(markerInner, func(gtx layout.Context) layout.Dimensions {
		return marker(gtx, spec.env, o.Marker)
	})
	labelInner := gtx
	labelInner.Constraints.Min = image.Point{}
	labelInner.Constraints.Max.X = max(0, avail-markerDims.Size.X)
	labelCall, labelDims := chrome.Record(labelInner, func(gtx layout.Context) layout.Dimensions {
		return chrome.PaintText(gtx, spec.env.FormShaper(), bodyStyle(p, spec.off), o.Label)
	})
	hasMarker := markerDims.Size != image.Point{}
	markerY := 0
	height := labelDims.Size.Y
	if hasMarker {
		markerY = max(0, labelDims.Baseline-markerDims.Baseline)
		height = max(height, markerY+markerDims.Size.Y)
	}
	width := labelDims.Size.X + markerDims.Size.X
	chrome.Place(gtx, image.Pt(0, 0), labelCall)
	if hasMarker {
		chrome.Place(gtx, image.Pt(labelDims.Size.X, markerY), markerCall)
	}
	if o.Description != "" {
		descInner := gtx
		descInner.Constraints.Min = image.Point{}
		descCall, descDims := chrome.Record(descInner, func(gtx layout.Context) layout.Dimensions {
			return chrome.PaintText(gtx, spec.env.FormShaper(), noteStyle(p), o.Description)
		})
		chrome.Place(gtx, image.Pt(0, height), descCall)
		width = max(width, descDims.Size.X)
		height += descDims.Size.Y
	}
	return layout.Dimensions{Size: image.Pt(min(width, avail), height), Baseline: labelDims.Baseline}
}

func marker(gtx layout.Context, env Env, text string) layout.Dimensions {
	if text == "" {
		return layout.Dimensions{}
	}
	return layout.Inset{Left: unit.Dp(theme.Space3)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		st := noteStyle(env.FormPalette())
		st.Size, st.Tracking = theme.SizeCaption, theme.TrackingCaption
		return chrome.PaintText(gtx, env.FormShaper(), st, text)
	})
}
