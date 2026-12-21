//go:build gui

package chrome

import (
	"fmt"
	"image"

	giofont "gioui.org/font"
	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/editinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/editor"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type Field struct {
	Palette     theme.Palette
	ID          platform.NodeID
	Label       string
	Placeholder string
	Hint        string
	Error       string
	DragTarget  bool
}

func (f Field) Layout(gtx layout.Context, shaper *text.Shaper, input *editor.Editor, rejected func(error)) layout.Dimensions {
	style := f.style(gtx, shaper)
	role := platform.RoleTextField
	if input.Mask != 0 {
		role = platform.RoleSecureField
	}
	tagID := tagIdentity(input.Tag())
	return f.layout(gtx, shaper, input.Tag(), func(gtx layout.Context) layout.Dimensions {
		dims := f.box(gtx, input.Tag(), func(gtx layout.Context) layout.Dimensions {
			return input.Layout(gtx, style)
		})
		node := f.node(role, "edit", tagID)
		node.Disabled = !gtx.Enabled()
		access.Add(gtx, image.Rectangle{Max: dims.Size}, node, access.Actions{Editor: input, Rejected: rejected})
		return dims
	})
}

func (f Field) ReadOnly(gtx layout.Context, shaper *text.Shaper, input *widget.Selectable) layout.Dimensions {
	style := f.style(gtx, shaper)
	tagID := tagIdentity(input)
	return f.layout(gtx, shaper, input, func(gtx layout.Context) layout.Dimensions {
		dims := f.box(gtx, input, func(gtx layout.Context) layout.Dimensions {
			return input.Layout(gtx, shaper, style.Font, style.Size, style.Text, style.Selection)
		})
		node := f.node(platform.RoleTextField, "select", tagID)
		node.Value = input.Text()
		start, end := input.Selection()
		node.Selection = editinput.RangeBytes(node.Value, key.Range{Start: start, End: end})
		node.Disabled = !gtx.Enabled()
		access.Add(gtx, image.Rectangle{Max: dims.Size}, node, access.Actions{Tag: input})
		return dims
	})
}

func (f Field) identity(tagID string) platform.NodeID {
	if f.ID != "" {
		return f.ID
	}
	return platform.NodeID(access.Path("field", tagID))
}

func (f Field) node(role platform.Role, action string, tagID string) platform.SemanticNode {
	return platform.SemanticNode{ID: f.identity(tagID), Role: role, Name: f.Label, Placeholder: f.Placeholder, Description: f.description(), Action: action}
}

func tagIdentity(tag event.Tag) string { return fmt.Sprintf("%p", tag) }

func (f Field) description() string {
	if f.Hint == "" {
		return f.Error
	}
	if f.Error == "" {
		return f.Hint
	}
	return f.Error + " " + f.Hint
}

func (f Field) style(gtx layout.Context, shaper *text.Shaper) editor.Style {
	selection := f.Palette.Strong
	selection.A = 0x66
	style := editor.Style{
		Shaper: shaper, Font: giofont.Font{Typeface: platform.ProseFace, Weight: platform.FontWeight(theme.WeightText)},
		Size: unit.Sp(theme.InputTextSize), Text: Material(gtx, f.Palette.Text), Selection: Material(gtx, selection),
	}
	if f.Placeholder != "" {
		style.Placeholder, style.PlaceholderText = f.Placeholder, Material(gtx, f.Palette.Dim)
	}
	return style
}

func (f Field) layout(gtx layout.Context, shaper *text.Shaper, tag event.Tag, input layout.Widget) layout.Dimensions {
	p := f.Palette
	label := TextStyle{Face: platform.TitleFace, Weight: theme.WeightTitle, Size: theme.SizeLabel, Leading: theme.LeadingLabel, Tracking: theme.TrackingBody, Color: p.Text}
	children := []layout.FlexChild{
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return paintTextInk(gtx, shaper, label, f.Label) }),
		layout.Rigid(input),
	}
	if f.Error != "" {
		tagID := tagIdentity(tag)
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			st := TextStyle{Face: platform.ProseFace, Weight: theme.WeightStrong, Size: theme.SizeBody, Leading: theme.LeadingBody, Tracking: theme.TrackingBody, Color: p.FailedText}
			dims := DrawText(gtx, shaper, st, f.Error)
			access.Add(gtx, image.Rectangle{Max: dims.Size}, platform.SemanticNode{
				ID: platform.NodeID(access.Path("error", tagID)), Role: platform.RoleError, Name: f.Error, Target: access.ID(gtx, string(f.identity(tagID))),
			}, access.Actions{})
			return dims
		}))
	}
	if f.Hint != "" {
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			st := TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeSmall, Leading: theme.LeadingDescription, Tracking: theme.TrackingBody, Color: p.Dim}
			return DrawText(gtx, shaper, st, f.Hint)
		}))
	}
	clearance := FocusOutset(gtx)
	return layout.UniformInset(gtx.Metric.PxToDp(clearance)).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		dims := layout.Flex{Axis: layout.Vertical, Gap: clearance}.Layout(gtx, children...)
		defer pointer.PassOp{}.Push(gtx.Ops).Pop()
		defer clip.Rect{Max: dims.Size}.Push(gtx.Ops).Pop()
		event.Op(gtx.Ops, fieldBounds{tag})
		return dims
	})
}

type fieldBounds struct{ tag event.Tag }

func FocusScroll(body op.CallOp, viewport image.Rectangle, tag event.Tag) int {
	var geometry input.Router
	var ops op.Ops
	scroll := pointer.Filter{Target: tag, Kinds: pointer.Scroll, ScrollY: pointer.ScrollRange{Min: -1 << 24, Max: 1 << 24}}
	_, _ = geometry.Event(key.FocusFilter{Target: tag}, scroll)
	geometry.Source().Execute(key.FocusCmd{Tag: tag})
	body.Add(&ops)
	geometry.Frame(&ops)
	geometry.RevealFocus(viewport)
	for {
		ev, ok := geometry.Event(scroll)
		if !ok {
			return 0
		}
		if e, ok := ev.(pointer.Event); ok && e.Kind == pointer.Scroll {
			return int(e.Scroll.Y)
		}
	}
}

func FocusBoundsTag(tag event.Tag) event.Tag {
	switch tag.(type) {
	case *widget.Editor, *widget.Selectable:
		return fieldBounds{tag}
	default:
		return tag
	}
}

func (f Field) box(gtx layout.Context, tag event.Tag, input layout.Widget) layout.Dimensions {
	p := f.Palette
	pad := layout.Inset{Top: unit.Dp(theme.Space2), Bottom: unit.Dp(theme.Space2), Left: unit.Dp(theme.Space3), Right: unit.Dp(theme.Space3)}
	gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, min(Dp(gtx, theme.ControlHeight), gtx.Constraints.Max.Y))
	call, dims := Record(gtx, func(gtx layout.Context) layout.Dimensions {
		return pad.Layout(gtx, input)
	})
	size := dims.Size
	bounds := image.Rectangle{Max: size}
	radius := Dp(gtx, theme.RadiusControl)
	ink := p.Strong
	if f.Error != "" {
		ink = p.FailedText
	}
	if f.DragTarget {
		ink = p.AccentText
	}
	FillRRect(gtx, p.Canvas, bounds, radius)
	StrokeRRect(gtx, ink, bounds, radius, Dp(gtx, theme.BorderWidth))
	scope := clip.Rect(bounds).Push(gtx.Ops)
	semantic.Editor.Add(gtx.Ops)
	semantic.LabelOp(f.Label).Add(gtx.Ops)
	semantic.DescriptionOp(f.description()).Add(gtx.Ops)
	semantic.EnabledOp(gtx.Enabled()).Add(gtx.Ops)
	call.Add(gtx.Ops)
	scope.Pop()
	if gtx.Focused(tag) {
		FocusRing(gtx, p.Text, size, radius)
	}
	return dims
}
