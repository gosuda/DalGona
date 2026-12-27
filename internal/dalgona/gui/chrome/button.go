//go:build gui

package chrome

import (
	"cmp"
	"image"
	"image/color"
	"strings"

	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/text"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	pointHoverAlpha   uint8 = 0x14
	inlineKeycapAlpha uint8 = 0xd8
)

type ButtonKind uint8

const (
	ButtonQuiet ButtonKind = iota
	ButtonSecondary
	ButtonPoint
	ButtonDestructive
	ButtonDecision
)

type ButtonLook struct {
	Fill         color.NRGBA
	Edge         color.NRGBA
	Ink          color.NRGBA
	HoverOverlay color.NRGBA
	Inline       theme.Dp
}

func ControlHeightFor(coarse bool) theme.Dp {
	if coarse {
		return theme.ControlHeightCoarse
	}
	return theme.ControlHeight
}

func ResolveButtonLook(kind ButtonKind, disabled, hovered bool, p theme.Palette, hue theme.Hue) ButtonLook {
	if disabled {
		inline := restButtonLook(kind, p, hue).Inline
		return ButtonLook{Fill: p.Tone, Edge: p.Line, Ink: p.Dim, Inline: inline}
	}
	look := restButtonLook(kind, p, hue)
	if hovered {
		applyButtonHover(&look, kind, p, hue)
	}
	return look
}

func restButtonLook(kind ButtonKind, p theme.Palette, hue theme.Hue) ButtonLook {
	switch kind {
	case ButtonPoint:
		return ButtonLook{Fill: hue.Fill, Edge: hue.Fill, Ink: hue.Ink, Inline: theme.Space5}
	case ButtonSecondary:
		return ButtonLook{Fill: p.Tone, Edge: p.Strong, Ink: p.Text, Inline: theme.Space5}
	case ButtonDestructive:
		return ButtonLook{Edge: p.FailedText, Ink: p.FailedText, Inline: theme.Space5}
	case ButtonDecision:
		return ButtonLook{Edge: p.Strong, Ink: p.Text, Inline: theme.DecisionPadding}
	case ButtonQuiet:
	}
	return ButtonLook{Ink: p.Dim, Inline: theme.Space3}
}

func applyButtonHover(look *ButtonLook, kind ButtonKind, p theme.Palette, hue theme.Hue) {
	switch kind {
	case ButtonPoint:
		overlay := hue.Ink
		overlay.A = pointHoverAlpha
		look.HoverOverlay = overlay
	case ButtonSecondary:
		look.Edge = p.Text
	case ButtonDestructive:
		look.Fill = p.Tone
	case ButtonDecision:
		look.Fill, look.Edge = p.Tone, p.Text
	case ButtonQuiet:
		look.Fill, look.Ink = p.Tone, p.Text
	}
}

type ButtonBox struct {
	Click    *widget.Clickable
	Look     ButtonLook
	Size     image.Point
	Radius   int
	Disabled bool
	Still    bool
}

func PaintButtonBox(gtx layout.Context, box ButtonBox, content func(gtx layout.Context)) {
	scale := PressScale(gtx, box.Click, box.Disabled, box.Still)
	bounds := image.Rectangle{Max: box.Size}
	if !box.Disabled && box.Click != nil {
		Cursor(gtx, bounds, pointer.CursorPointer)
	}
	ScaleAround(gtx, box.Size, scale, func() {
		if box.Look.Fill.A > 0 {
			FillRRect(gtx, box.Look.Fill, bounds, box.Radius)
		}
		if box.Look.HoverOverlay.A > 0 {
			FillRRect(gtx, box.Look.HoverOverlay, bounds, box.Radius)
		}
		if box.Look.Edge.A > 0 {
			StrokeRRect(gtx, box.Look.Edge, bounds, box.Radius, Dp(gtx, theme.BorderWidth))
		}
		content(gtx)
	})
}

type TextButton struct {
	Click    *widget.Clickable
	Label    string
	Busy     string
	Reason   string
	Kind     ButtonKind
	Disabled bool
	Still    bool
	Coarse   bool
	Palette  theme.Palette
	Hue      theme.Hue
	Size     theme.Sp
	Height   theme.Dp
	Radius   theme.Dp
	Inline   theme.Dp
	MinWidth int
}

func (b TextButton) inactive(gtx layout.Context) bool {
	return !gtx.Enabled() || b.Disabled || b.Busy != ""
}

func (b TextButton) Clicked(gtx layout.Context) bool {
	if b.inactive(gtx) {
		gtx = gtx.Disabled()
	}
	return takeActivation(gtx, b.Click)
}

func takeActivation(gtx layout.Context, click *widget.Clickable) bool {
	clicked := false
	for click.Clicked(gtx) {
		clicked = true
	}
	return clicked && gtx.Enabled()
}

func (b TextButton) Layout(gtx layout.Context, shaper *text.Shaper) layout.Dimensions {
	busyFocus := b.Busy != "" && !b.Disabled && gtx.Focused(b.Click)
	if busyFocus {
		_, _ = gtx.Event(key.FocusFilter{Target: b.Click})
	}
	if b.inactive(gtx) {
		*b.Click = widget.Clickable{}
		gtx = gtx.Disabled()
	}
	radius := Dp(gtx, cmp.Or(b.Radius, theme.RadiusControl))
	dims := Clickable(gtx, b.Click, b.Palette.Text, radius, func(gtx layout.Context) layout.Dimensions {
		dims := b.face(gtx, shaper, paintTextInk)
		if !gtx.Enabled() {
			defer clip.Rect{Max: dims.Size}.Push(gtx.Ops).Pop()
			semantic.EnabledOp(false).Add(gtx.Ops)
		}
		semantic.Button.Add(gtx.Ops)
		semantic.LabelOp(b.Label).Add(gtx.Ops)
		if note := cmp.Or(b.Busy, b.Reason); note != "" {
			semantic.DescriptionOp(note).Add(gtx.Ops)
		}
		access.Add(gtx, image.Rectangle{Max: dims.Size}, platform.SemanticNode{Role: platform.RoleButton, Name: b.Label, Action: "activate", Description: b.Busy, Reason: b.Reason, Disabled: !gtx.Enabled()}, access.Actions{Click: b.Click})
		return dims
	})
	if busyFocus {
		clickFocus(gtx, b.Palette.Text, dims.Size, radius)
	}
	return dims
}

func TextButtonFace(gtx layout.Context, shaper *text.Shaper, spec TextButton) layout.Dimensions {
	return spec.face(gtx, shaper, PaintText)
}

func (b TextButton) targetDims(gtx layout.Context) (int, int) {
	height := Dp(gtx, cmp.Or(b.Height, ControlHeightFor(b.Coarse)))
	minWidth := b.MinWidth
	if b.Coarse {
		coarseMin := Dp(gtx, theme.ControlHeightCoarse)
		height = max(height, coarseMin)
		minWidth = max(minWidth, coarseMin)
	}
	return minWidth, height
}

func (b TextButton) face(gtx layout.Context, shaper *text.Shaper, label func(layout.Context, *text.Shaper, TextStyle, string) layout.Dimensions) layout.Dimensions {
	b.Disabled = b.inactive(gtx)
	hovered := b.Click != nil && !b.Disabled && b.Click.Hovered()
	look := ResolveButtonLook(b.Kind, b.Disabled, hovered, b.Palette, b.Hue)
	pad := Dp(gtx, cmp.Or(b.Inline, look.Inline))
	inner := gtx
	inner.Constraints.Min = image.Point{}
	inner.Constraints.Max.X = max(0, gtx.Constraints.Max.X-2*pad)
	st := TextStyle{
		Face: platform.TitleFace, Weight: theme.WeightControl, Size: cmp.Or(b.Size, theme.SizeLabel),
		Leading: theme.LeadingTight, Tracking: theme.TrackingBody, Color: look.Ink, MaxLines: 1,
	}
	call, dims := Record(inner, func(gtx layout.Context) layout.Dimensions {
		return label(gtx, shaper, st, b.Label)
	})
	minWidth, height := b.targetDims(gtx)
	size := image.Pt(min(gtx.Constraints.Max.X, max(minWidth, dims.Size.X+2*pad)), max(height, dims.Size.Y))
	if b.Busy != "" {
		inner.Constraints.Max.X = naturalMeasure
		busy, busyDims := Record(inner, func(gtx layout.Context) layout.Dimensions {
			return paintTextInk(gtx, shaper, st, b.Busy)
		})
		if busyDims.Size.X+2*Dp(gtx, theme.Space1) <= size.X && busyDims.Size.Y <= size.Y {
			call, dims = busy, busyDims
			pad = (size.X - dims.Size.X) / 2
		}
	}
	PaintButtonBox(gtx, ButtonBox{
		Click: b.Click, Look: look,
		Size: size, Radius: Dp(gtx, cmp.Or(b.Radius, theme.RadiusControl)), Disabled: b.Disabled, Still: b.Still,
	}, func(gtx layout.Context) {
		Place(gtx, image.Pt(pad, (size.Y-dims.Size.Y)/2), call)
	})
	return layout.Dimensions{Size: size}
}

func Keycap(gtx layout.Context, shaper *text.Shaper, p theme.Palette, label string) layout.Dimensions {
	padX, padY := Dp(gtx, theme.Space2), Dp(gtx, theme.Space1)
	inner := gtx
	inner.Constraints.Min = image.Point{}
	inner.Constraints.Max.X = max(0, gtx.Constraints.Max.X-2*padX)
	st := TextStyle{
		Face: platform.CodeFace, Weight: theme.WeightTitle, Size: theme.SizeCaption,
		Leading: theme.LeadingTight, Tracking: theme.TrackingCaption, Color: p.Text, MaxLines: 1,
	}
	call, dims := Record(inner, func(gtx layout.Context) layout.Dimensions {
		return PaintText(gtx, shaper, st, label)
	})
	size := dims.Size.Add(image.Pt(2*padX, 2*padY))
	bounds := image.Rectangle{Max: size}
	radius := Dp(gtx, theme.RadiusEdit)
	FillRRect(gtx, p.Tone, bounds, radius)
	StrokeRRect(gtx, p.Strong, bounds, radius, Dp(gtx, theme.BorderWidth))
	Place(gtx, image.Pt(padX, padY), call)
	return layout.Dimensions{Size: size, Baseline: dims.Baseline + padY}
}

func InlineKeycap(gtx layout.Context, shaper *text.Shaper, ink color.NRGBA, label string) layout.Dimensions {
	padX, padY := Dp(gtx, theme.Space1), Dp(gtx, theme.BorderWidth)*2
	inner := gtx
	inner.Constraints.Min = image.Point{}
	inner.Constraints.Max.X = max(0, gtx.Constraints.Max.X-2*padX)
	st := TextStyle{
		Face: platform.CodeFace, Weight: theme.WeightText, Size: theme.SizeCaption,
		Leading: theme.LeadingTight, Tracking: theme.TrackingCaption, Color: ink, MaxLines: 1,
	}
	call, dims := Record(inner, func(gtx layout.Context) layout.Dimensions {
		return PaintText(gtx, shaper, st, label)
	})
	size := dims.Size.Add(image.Pt(2*padX, 2*padY))
	edge := ink
	edge.A = inlineKeycapAlpha
	StrokeRRect(gtx, edge, image.Rectangle{Max: size}, Dp(gtx, theme.RadiusEdit), Dp(gtx, theme.BorderWidth))
	Place(gtx, image.Pt(padX, padY), call)
	return layout.Dimensions{Size: size, Baseline: dims.Baseline + padY}
}

func KeySequence(gtx layout.Context, shaper *text.Shaper, p theme.Palette, seq string) layout.Dimensions {
	parts := strings.Split(seq, ", ")
	if len(parts) == 1 {
		return Keycap(gtx, shaper, p, parts[0])
	}
	gap := Dp(gtx, theme.Space1)
	limit := gtx.Constraints.Max.X
	child := gtx
	child.Constraints.Min = image.Point{}
	type placedCap struct {
		call op.CallOp
		at   image.Point
	}
	placed := make([]placedCap, 0, len(parts))
	var x, y, line, width int
	for _, part := range parts {
		call, dims := Record(child, func(gtx layout.Context) layout.Dimensions {
			return Keycap(gtx, shaper, p, part)
		})
		if x > 0 && x+dims.Size.X > limit {
			x, y, line = 0, y+line+gap, 0
		}
		placed = append(placed, placedCap{call: call, at: image.Pt(x, y)})
		x += dims.Size.X + gap
		line = max(line, dims.Size.Y)
		width = max(width, x-gap)
	}
	for _, pc := range placed {
		Place(gtx, pc.at, pc.call)
	}
	return layout.Dimensions{Size: image.Pt(width, y+line)}
}
