//go:build gui

package transcript

import (
	"image/color"

	giofont "gioui.org/font"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/text"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document/code"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type quietButtonSpec struct {
	click      *form.Control
	label      string
	semantic   string
	tooltip    string
	tip        *chrome.Tooltip
	ink        color.NRGBA
	above      bool
	alignRight bool
	disabled   bool
	hidden     bool
}

func prose(c color.NRGBA) chrome.TextStyle {
	return chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeBody, Leading: theme.LeadingBody, Tracking: theme.TrackingBody, Color: c}
}

func caption(c color.NRGBA) chrome.TextStyle {
	return chrome.TextStyle{Face: platform.TitleFace, Weight: theme.WeightTitle, Size: theme.SizeSmall, Leading: theme.LeadingLabel, Tracking: theme.TrackingBody, Color: c}
}

func mono(c color.NRGBA) chrome.TextStyle {
	return chrome.TextStyle{Face: platform.CodeFace, Weight: theme.WeightText, Size: theme.SizeSmall, Leading: theme.LeadingCode, Color: c}
}

type control struct {
	shaper  *text.Shaper
	palette theme.Palette
	still   bool
}

func (c control) button(gtx layout.Context, click *form.Control, name string, busy bool) layout.Dimensions {
	return c.formButton(gtx, click, name, busy)
}

func (c control) formButton(gtx layout.Context, ctl *form.Control, name string, busy bool) layout.Dimensions {
	ctl.Disabled = busy
	ctl.Reason = ""
	if busy {
		ctl.Reason = "Busy"
	}
	return c.actionFace(gtx, ctl, name)
}

func (c control) actionFace(gtx layout.Context, ctl *form.Control, name string) layout.Dimensions {
	return ctl.ButtonFace(gtx, c.shaper, chrome.TextButton{
		Label: name, Kind: chrome.ButtonSecondary, Still: c.still, Palette: c.palette,
		Size: theme.SizeSmall, Height: theme.TargetMin, Inline: theme.Space2,
	}, "")
}

func (c control) quietButton(gtx layout.Context, spec quietButtonSpec) layout.Dimensions {
	semName := spec.semantic
	if semName == "" {
		semName = spec.label
	}
	pal := c.palette
	if spec.ink.A > 0 {
		pal.Dim, pal.Text = spec.ink, spec.ink
	}
	return c.drawQuietButton(gtx, spec, semName, pal)
}

func (c control) drawQuietButton(gtx layout.Context, spec quietButtonSpec, semName string, pal theme.Palette) layout.Dimensions {
	ctl := spec.click
	ctl.Disabled = spec.disabled
	ctl.Reason = ""
	ring := pal.Text
	if spec.hidden {
		ring = color.NRGBA{}
	}
	dims := ctl.Custom(gtx, form.CustomFace{
		Ring:   ring,
		Radius: chrome.Dp(gtx, theme.RadiusEdit),
		Node:   platform.SemanticNode{Role: platform.RoleButton, Name: semName, Disabled: spec.disabled, Action: "activate"},
	}, func(gtx layout.Context, hovered bool) layout.Dimensions {
		face := func(gtx layout.Context) layout.Dimensions {
			macro := op.Record(gtx.Ops)
			dims := ctl.TextFace(gtx, c.shaper, chrome.TextButton{
				Label:    spec.label,
				Kind:     chrome.ButtonQuiet,
				Disabled: spec.disabled,
				Still:    c.still || spec.hidden,
				Palette:  pal,
				Size:     theme.SizeCaption,
				Height:   theme.TargetMin,
				Radius:   theme.RadiusEdit,
				Inline:   theme.Space2,
			})
			call := macro.Stop()
			if !spec.hidden {
				call.Add(gtx.Ops)
			}
			return dims
		}
		if spec.tip == nil || spec.tooltip == "" || spec.hidden {
			return face(gtx)
		}
		return spec.tip.Layout(gtx, chrome.TooltipSpec{
			Shaper:     c.shaper,
			Palette:    c.palette,
			Text:       spec.tooltip,
			Hovered:    hovered,
			Focused:    !spec.disabled && gtx.Focused(ctl.Tag()),
			Above:      spec.above,
			AlignRight: spec.alignRight,
		}, face)
	})
	return dims
}

func typography() document.Typography {
	return document.Typography{
		Body:              giofont.Font{Typeface: platform.ProseFace},
		Heading:           giofont.Font{Typeface: platform.TitleFace, Weight: platform.FontWeight(theme.WeightTitle)},
		Mono:              giofont.Font{Typeface: platform.CodeFace},
		Size:              unit.Sp(theme.SizeBody),
		CodeSize:          unit.Sp(theme.SizeSmall),
		Headings:          [6]unit.Sp{unit.Sp(theme.SizeHeading), unit.Sp((theme.SizeHeading + theme.InputTextSize) / 2), unit.Sp(theme.InputTextSize), unit.Sp(theme.SizeBody), unit.Sp(theme.SizeBody), unit.Sp(theme.SizeBody)},
		LineHeight:        theme.LeadingBody,
		HeadingLineHeight: theme.LeadingQuestion,
		TabSpaces:         4,
		Indent:            unit.Dp(theme.Space5),
		NoWrapCode:        true,
	}
}

func proseSize(b document.Block) unit.Sp {
	typo := typography()
	if b.Kind == document.KindHeading && b.Level >= 1 && b.Level <= len(typo.Headings) {
		return typo.Headings[b.Level-1]
	}
	return typo.Size
}

func proseEmPx(gtx layout.Context, b document.Block) float32 {
	return float32(proseSize(b)) * gtx.Metric.PxPerSp
}

func proseInsetPx(gtx layout.Context, b document.Block) float32 {
	return float32(len(b.Containers) * gtx.Dp(typography().Indent))
}

func documentPalette(p theme.Palette, text color.NRGBA) document.Palette {
	selection := p.AccentText
	selection.A = 0x48
	pal := document.Palette{
		Text: text, Muted: p.Dim, Link: p.AccentText, Code: text,
		CodeBackground: p.Tone, TableHeader: p.Tone, TableSurface: p.Surface,
		Selection: selection, Rule: p.Line,
	}
	pal.Token = func(kind code.Kind) color.NRGBA { return kind.Color(p) }
	return pal
}

func roleColor(p theme.Palette, role lineRole) color.NRGBA {
	switch role {
	case roleAdd:
		return p.AddedText
	case roleDelete, roleFailed:
		return p.FailedText
	case roleWarning:
		return p.WarningText
	case roleHunk, roleMeta, roleNote, roleDim, roleOmitted:
		return p.Dim
	case roleCurrent:
		return p.AccentText
	case roleText, roleFile, roleStrong:
	}
	return p.Text
}
