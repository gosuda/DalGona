//go:build gui

package composer

import (
	"image"

	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/unit"

	ranker "github.com/gosuda/dalgona/internal/dal/completion"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const choiceVisibleRows = 6

type listRow struct {
	match     ranker.Match
	offset    int
	primary   string
	secondary string
	reason    string
}

type popupList struct {
	list layout.List
	bar  chrome.Scrollbar
}

type choiceList struct {
	clicks       []form.Control
	popup        popupList
	active       int
	summaryLines int
}

func (c *choiceList) clicked(gtx layout.Context) (int, bool) {
	for i := range c.clicks {
		if c.clicks[i].Clicked(gtx) {
			return i, true
		}
	}
	return 0, false
}

func (p *popupList) layout(gtx layout.Context, look dockLook, count int, row layout.ListElement) layout.Dimensions {
	p.list.Axis = layout.Vertical
	if count > 0 && p.list.Position.First >= count {
		p.list.ScrollTo(0)
	}
	dims := p.bar.LayoutList(gtx, look.palette, &p.list, count, func(gtx layout.Context, i int) layout.Dimensions {
		return access.Scrollable(gtx, &p.list, i, func(gtx layout.Context) layout.Dimensions {
			return row(gtx, i)
		})
	})
	access.Place(gtx, image.Rectangle{Max: dims.Size}, &p.list)
	return dims
}

func (c *choiceList) layout(gtx layout.Context, look dockLook, label string, rows []listRow, active int) layout.Dimensions {
	if len(c.clicks) != len(rows) {
		c.clicks = make([]form.Control, len(rows))
	}
	if active != c.active {
		c.active = active
		c.popup.list.ScrollTo(active)
	}
	rowH := chrome.Dp(gtx, theme.ChoiceRowHeight)
	peekCap := rowH*choiceVisibleRows + rowH/2
	gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, 0)
	gtx.Constraints.Max.Y = min(gtx.Constraints.Max.Y, max(chrome.Dp(gtx, theme.ControlHeight), peekCap))
	line := gtx.Sp(unit.Sp(theme.SizeSmall) * unit.Sp(theme.LeadingWrapped))
	room := gtx.Constraints.Max.Y - chrome.Dp(gtx, 3*theme.Space2+theme.Space3)
	c.summaryLines = max(1, room/max(1, line)-2)
	return chrome.Card(gtx, look.theme, theme.RadiusCard, func(gtx layout.Context) layout.Dimensions {
		semantic.LabelOp(label).Add(gtx.Ops)
		return c.popup.layout(gtx, look, len(rows), func(gtx layout.Context, i int) layout.Dimensions {
			return access.Scope(gtx, access.Path("suggestions", label), func(gtx layout.Context) layout.Dimensions { return c.row(gtx, look, rows[i], i) })
		})
	})
}

func (c *choiceList) row(gtx layout.Context, look dockLook, r listRow, i int) layout.Dimensions {
	active, p := i == c.active, look.palette
	c.clicks[i].Disabled = r.reason != ""
	c.clicks[i].Reason = r.reason
	node := platform.SemanticNode{ID: platform.NodeID(access.Path(r.primary, r.secondary)), Role: platform.RoleButton, Name: r.primary, Description: r.secondary, Reason: r.reason, Disabled: r.reason != "", Selectable: true, Selected: active, Action: "select"}
	return c.clicks[i].Custom(gtx, form.CustomFace{Ring: p.Text, Radius: chrome.Dp(gtx, theme.RadiusTag), Node: node}, func(gtx layout.Context, hovered bool) layout.Dimensions {
		semantic.SelectedOp(active).Add(gtx.Ops)
		inset := layout.Inset{Top: unit.Dp(theme.Space2), Bottom: unit.Dp(theme.Space2), Left: unit.Dp(theme.Space3), Right: unit.Dp(theme.Space3)}
		call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
			return inset.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return flow(gtx, theme.Space3,
					func(gtx layout.Context) layout.Dimensions {
						st := small(p.Text)
						st.Face, st.Weight, st.Tracking = platform.CodeFace, theme.WeightStrong, 0
						return look.paintChoice(gtx, st, r.match.Runs(0, r.primary, r.offset))
					},
					func(gtx layout.Context) layout.Dimensions {
						st := small(p.Dim)
						st.MaxLines = c.summaryLines
						return look.paintChoice(gtx, st, r.match.Runs(1, rowDescription(r), 0))
					},
				)
			})
		})
		size := image.Pt(gtx.Constraints.Max.X, dims.Size.Y)
		box := image.Rectangle{Max: size}
		switch {
		case active:
			chrome.FillRect(gtx, p.Tone, box)
			chrome.FillRect(gtx, p.Text, image.Rectangle{Max: image.Pt(chrome.Dp(gtx, theme.SelectionBarWidth), size.Y)})
		case r.reason == "" && hovered:
			chrome.RowHover(gtx, p, box, 0, false)
		}
		if r.reason == "" {
			chrome.Cursor(gtx, box, pointer.CursorPointer)
		}
		call.Add(gtx.Ops)
		return layout.Dimensions{Size: size}
	})
}

func rowDescription(r listRow) string {
	if r.reason == "" {
		return r.secondary
	}
	return r.secondary + " · " + r.reason
}
