//go:build gui

package transcript

import (
	"image"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type noticeViewport struct {
	message string
	list    layout.List
	bar     chrome.Scrollbar
}

func noticeLineHeight(gtx layout.Context) int {
	return gtx.Sp(unit.Sp(float32(theme.SizeSmall)*theme.LeadingCode)) + 2*chrome.Dp(gtx, theme.Space2)
}

func (t *Transcript) ReaderInset(gtx layout.Context) int {
	t.linkMu.Lock()
	pending := t.linkPending != nil
	t.linkMu.Unlock()
	height := 0
	if t.notice != "" || pending {
		height += noticeLineHeight(gtx)
	}
	if t.find.open {
		height += chrome.Dp(gtx, theme.FieldHeight+2*theme.Space2) + noticeLineHeight(gtx)
		if findWidth(gtx) < chrome.Dp(gtx, theme.FindBarWidth) {
			height += chrome.Dp(gtx, theme.ControlHeight) + chrome.FocusOutset(gtx)
		}
	}
	return height
}

func (v *noticeViewport) layout(gtx layout.Context, p theme.Palette, message string, content layout.Widget) layout.Dimensions {
	if v.message != message {
		*v = noticeViewport{message: message, list: layout.List{Axis: layout.Vertical}}
	}
	if message == "" || gtx.Constraints.Max.Y <= 0 || gtx.Constraints.Max.X <= 0 {
		return layout.Dimensions{}
	}
	return v.bar.LayoutList(gtx, p, &v.list, 1, func(gtx layout.Context, _ int) layout.Dimensions {
		return layout.Inset{Right: unit.Dp(theme.ScrollTrackWidth)}.Layout(gtx, content)
	})
}

func (t *Transcript) layoutNotice(gtx layout.Context, room image.Point) (image.Point, op.CallOp) {
	if t.notice == "" && t.feedback.message == "" {
		return room, op.CallOp{}
	}
	limit := room.Y / 2
	if t.find.open {
		limit = min(limit, noticeLineHeight(gtx))
	}
	gtx.Constraints = layout.Constraints{Min: image.Pt(room.X, 0), Max: image.Pt(room.X, limit)}
	banner := chrome.Banner{Palette: t.palette, Text: t.notice}
	call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
		return t.feedback.layout(gtx, t.palette, t.notice, func(gtx layout.Context) layout.Dimensions {
			return banner.Layout(gtx, t.env.Shaper)
		})
	})
	if dims.Size.Y == 0 {
		return room, op.CallOp{}
	}
	room.Y -= dims.Size.Y
	defer op.Offset(image.Pt(0, room.Y)).Push(gtx.Ops).Pop()
	access.Add(gtx, image.Rectangle{Max: dims.Size}, platform.SemanticNode{ID: "transcript-notice", Role: platform.RoleStatus, Name: t.notice}, access.Actions{})
	return room, call
}
