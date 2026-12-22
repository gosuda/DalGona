//go:build gui

package decision

import (
	"image"

	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const detailsLabel = "Request details"

type frame struct {
	pending       pending
	card          *card
	actions       []action
	total         int
	unknown       []pending
	focus         bool
	animate       bool
	held          bool
	warning       *warningNote
	narrow, short bool
}

func (d *Dock) layoutCard(gtx layout.Context, ps paints, f frame) layout.Dimensions {
	budget := gtx.Constraints.Max.Y
	gtx.Constraints.Min = image.Point{}
	if f.card.ask != nil {
		return d.askPanel(gtx, ps, f)
	}
	f.narrow = gtx.Constraints.Max.X <= chrome.Dp(gtx, theme.WindowMinWidth)
	f.short = f.narrow || budget < chrome.Dp(gtx, theme.RequestViewportHeight+theme.RequestFooterHeight) || gtx.Metric.PxPerSp > gtx.Metric.PxPerDp
	return d.outerBar.LayoutList(gtx, ps.palette, &d.outer, 1, func(gtx layout.Context, _ int) layout.Dimensions {
		return d.cardFrame(gtx, ps, f, budget)
	})
}

func (d *Dock) actionPage(gtx layout.Context, f frame) bool {
	c := f.card
	if c.showActions {
		if f.narrow && !c.backRequested(gtx) {
			return false
		}
		d.details.Position = c.evidence
		c.showActions = false
	} else if f.narrow {
		editing := f.editingDecline(gtx)
		if !editing && !c.more.Clicked(gtx) {
			return false
		}
		c.evidence = d.details.Position
		d.details.Position = layout.Position{}
		c.showActions = true
		if editing {
			return true
		}
	}
	if f.returnToTitle(gtx) {
		gtx.Execute(key.FocusCmd{Tag: &c.title})
	}
	return false
}

func (f frame) editingDecline(gtx layout.Context) bool {
	return f.card.declineFieldFocused(gtx) && f.card.open(f.pending)
}

func (c *card) backRequested(gtx layout.Context) bool {
	return c.back.Clicked(gtx) && !c.composing()
}

func (f frame) returnToTitle(gtx layout.Context) bool {
	return f.focus && (f.narrow || gtx.Focused(f.card.back.Tag()) || gtx.Focused(f.card.more.Tag()))
}

func (d *Dock) cardFrame(gtx layout.Context, ps paints, f frame, budget int) layout.Dimensions {
	revealNote := d.actionPage(gtx, f)
	items := d.visibleItems(ps, f)
	if revealNote {
		d.details.ScrollTo(len(items) - 1)
	}
	pad, gap := chrome.Dp(gtx, theme.Space5), chrome.Dp(gtx, theme.Space4)
	if f.short {
		pad, gap = chrome.Dp(gtx, theme.Space1), chrome.Dp(gtx, theme.Space1)
	} else if f.card.details.approval() {
		pad, gap = chrome.Dp(gtx, theme.Space4), chrome.Dp(gtx, theme.Space2)
	}
	width := gtx.Constraints.Max.X
	inner := gtx
	inner.Constraints = layout.Constraints{Max: image.Pt(max(0, width-2*pad), budget)}
	headCall, head := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions { return d.header(gtx, ps, f) })
	footCall, foot := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions { return d.footer(gtx, ps, f) })
	top, bottom := pad+head.Size.Y+gap, pad+foot.Size.Y+gap
	if f.narrow && !f.card.showActions {
		bottom = max(bottom, chrome.Dp(gtx, theme.RequestFooterHeight))
	}
	room := budget - top - bottom
	body := inner
	body.Constraints = layout.Constraints{
		Min: image.Pt(inner.Constraints.Max.X, 0),
		Max: image.Pt(inner.Constraints.Max.X, max(room, chrome.Dp(gtx, theme.RequestEvidenceHeight))),
	}
	bodyCall, bodyDims := chrome.Record(body, func(gtx layout.Context) layout.Dimensions { return d.layoutDetails(gtx, ps, items) })
	size := image.Pt(width, top+bodyDims.Size.Y+bottom)
	radius := chrome.Dp(gtx, theme.RadiusCard)
	opacity, scale := d.sampledEnter(gtx, ps.still || !f.animate)
	chrome.ScaleAround(gtx, size, scale, func() {
		if opacity < 1 {
			defer paint.PushOpacity(gtx.Ops, opacity).Pop()
		}
		chrome.PaintCard(gtx, ps.theme, image.Rectangle{Max: size}, radius)
		chrome.Place(gtx, image.Pt(pad, pad), headCall)
		chrome.Place(gtx, image.Pt(pad, top), bodyCall)
		chrome.Place(gtx, image.Pt(pad, size.Y-pad-foot.Size.Y), footCall)
	})
	return layout.Dimensions{Size: size}
}

func (d *Dock) header(gtx layout.Context, ps paints, f frame) layout.Dimensions {
	kicker := kickerLine(f.card.details.kicker(), f.total, f.pending.endpoint)
	if f.narrow {
		return d.title(gtx, ps, f, kicker)
	}
	title := func(gtx layout.Context) layout.Dimensions { return d.title(gtx, ps, f, kicker) }
	scope := func(gtx layout.Context) layout.Dimensions {
		return chrome.PaintText(gtx, ps.shaper, label(ps.palette.Dim), kicker)
	}
	if f.card.details.approval() {
		return column(gtx, theme.Space1, title, scope)
	}
	return column(gtx, theme.Space1, scope, title)
}

func (d *Dock) title(gtx layout.Context, ps paints, f frame, kicker string) layout.Dimensions {
	c := f.card
	heading := c.details.title()
	st := chrome.TextStyle{
		Face: platform.TitleFace, Weight: theme.WeightTitle, Size: theme.SizeTitle,
		Leading: theme.LeadingCardTitle, Tracking: theme.TrackingDisplay, Color: ps.palette.Text,
	}
	if !c.details.approval() {
		st.Size, st.Leading, st.Tracking = theme.SizeHeading, theme.LeadingQuestion, theme.TrackingTitle
	}
	caption := heading
	if f.narrow {
		caption = c.details.kicker()
		st = label(ps.palette.Text)
	}
	call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions { return chrome.PaintText(gtx, ps.shaper, st, caption) })
	area := clip.Rect{Max: dims.Size}.Push(gtx.Ops)
	event.Op(gtx.Ops, &c.title)
	for {
		if _, ok := gtx.Event(key.FocusFilter{Target: &c.title}); !ok {
			break
		}
	}
	n := platform.SemanticNode{ID: "heading", Role: platform.RoleHeading, Level: 2, Name: heading, Description: kicker}
	n.Add(gtx.Ops)
	access.Add(gtx, image.Rectangle{Max: dims.Size}, n, access.Actions{Tag: &c.title})
	if d.wantFocus && f.focus {
		gtx.Execute(key.FocusCmd{Tag: &c.title})
		d.wantFocus = false
	}
	call.Add(gtx.Ops)
	area.Pop()
	if gtx.Focused(&c.title) {
		chrome.FocusRing(gtx, ps.palette.Text, dims.Size, chrome.Dp(gtx, theme.RadiusEdit))
	}
	return dims
}

func (d *Dock) footer(gtx layout.Context, ps paints, f frame) layout.Dimensions {
	if f.narrow {
		c := f.card
		env := shell.Env{Shaper: ps.shaper, Theme: ps.theme, Still: ps.still}
		if c.showActions {
			return column(gtx, theme.Space2, d.retryButton(ps, f), func(gtx layout.Context) layout.Dimensions {
				return c.back.Button(gtx, nil, env, "Back", chrome.ButtonSecondary)
			})
		}
		primary := func(gtx layout.Context) layout.Dimensions {
			b := f.actionButton(0)
			b.stretch = true
			return b.layout(gtx, ps)
		}
		if retry := d.retryButton(ps, f); retry != nil {
			primary = retry
		}
		return column(gtx, theme.Space2, primary, func(gtx layout.Context) layout.Dimensions {
			return c.more.Button(gtx, nil, env, "More actions", chrome.ButtonSecondary)
		})
	}
	if f.short {
		return column(gtx, theme.Space2, d.retryButton(ps, f), func(gtx layout.Context) layout.Dimensions { return d.actionGrid(gtx, ps, f) }, d.declineSection(ps, f))
	}
	status := f.card.status(f.pending)
	return column(gtx, theme.Space3,
		d.statusLine(ps, f, status),
		d.retryButton(ps, f),
		func(gtx layout.Context) layout.Dimensions { return d.actionGrid(gtx, ps, f) },
		d.declineSection(ps, f),
		d.unsupportedLine(ps, f.unknown),
	)
}

func (d *Dock) statusLine(ps paints, f frame, status string) layout.Widget {
	if status == "" {
		return nil
	}
	ink, role := ps.palette.Dim, platform.RoleStatus
	if f.pending.view.Err != nil {
		ink, role = ps.palette.FailedText, platform.RoleError
	}
	return announced(ps, small(ink), role, status)
}

func announced(ps paints, st chrome.TextStyle, role platform.Role, content string) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions { return chrome.PaintText(gtx, ps.shaper, st, content) })
		defer clip.Rect{Max: dims.Size}.Push(gtx.Ops).Pop()
		platform.SemanticNode{Role: role, Name: content}.Add(gtx.Ops)
		call.Add(gtx.Ops)
		return dims
	}
}

func (d *Dock) retryButton(ps paints, f frame) layout.Widget {
	if f.pending.view.Err == nil {
		return nil
	}
	b := button{click: &f.card.retry, label: "Retry", variant: variantSecondary, height: theme.ControlHeight, size: theme.SizeLabel}
	return func(gtx layout.Context) layout.Dimensions { return b.layout(sized(gtx), ps) }
}

func (f frame) actionButton(i int) button {
	a := f.actions[i]
	b := decision(&f.card.clicks[i], a.label, a.key, a.variant)
	b.reason = a.reason
	b.wrap = f.short || f.card.details.approval() && len(f.actions) == 4
	if f.card.details.kind == kindQuestion {
		b.height, b.size = theme.QuestionActionHeight, theme.SizeSmall
		if a.variant == variantPoint {
			b.size = theme.SizeLabel
		}
	}
	return b
}

func (d *Dock) actionGrid(gtx layout.Context, ps paints, f frame) layout.Dimensions {
	buttons := make([]button, len(f.actions))
	for i := range buttons {
		buttons[i] = f.actionButton(i)
	}
	columns := len(buttons)
	if f.short || f.card.details.approval() && columns == 4 {
		columns = 2
	}
	return grid(gtx, ps, columns, buttons)
}

func grid(gtx layout.Context, ps paints, columns int, buttons []button) layout.Dimensions {
	gap, width := chrome.Dp(gtx, theme.Space2), gtx.Constraints.Max.X
	cell := (width - gap*(columns-1)) / columns
	for _, b := range buttons {
		if !b.wrap && b.natural(gtx, ps) > cell {
			columns, cell = 1, width
			break
		}
	}
	y, row := 0, 0
	for i, b := range buttons {
		col := i % columns
		if col == 0 && i > 0 {
			y += row + gap
			row = 0
		}
		b.stretch = true
		cellGtx := gtx
		cellGtx.Constraints = layout.Constraints{Min: image.Pt(cell, 0), Max: image.Pt(cell, gtx.Constraints.Max.Y)}
		call, dims := chrome.Record(cellGtx, func(gtx layout.Context) layout.Dimensions { return b.layout(gtx, ps) })
		chrome.Place(gtx, image.Pt(col*(cell+gap), y), call)
		row = max(row, dims.Size.Y)
	}
	return layout.Dimensions{Size: image.Pt(width, y+row)}
}

func (d *Dock) actionItems(ps paints, f frame) []layout.Widget {
	var rows []layout.Widget
	status := f.card.status(f.pending)
	if status != f.card.actionStatus {
		d.details.Position = layout.Position{}
		f.card.actionStatus = status
	}
	if status != "" {
		rows = append(rows, d.statusLine(ps, f, status))
	}
	inset := layout.Inset{Top: unit.Dp(theme.Space1), Bottom: unit.Dp(theme.Space1), Left: unit.Dp(theme.Space1), Right: unit.Dp(theme.ScrollTrackWidth + theme.Space1)}
	for i := range f.actions {
		b := f.actionButton(i)
		b.stretch = true
		rows = append(rows, func(gtx layout.Context) layout.Dimensions {
			return inset.Layout(gtx, func(gtx layout.Context) layout.Dimensions { return b.layout(gtx, ps) })
		})
	}
	if note := d.declineSection(ps, f); note != nil {
		rows = append(rows, func(gtx layout.Context) layout.Dimensions { return inset.Layout(gtx, note) })
	}
	return rows
}

func (d *Dock) visibleItems(ps paints, f frame) []layout.Widget {
	if f.card.showActions {
		return d.actionItems(ps, f)
	}
	items := d.detailItems(ps, f)
	if !f.short {
		return items
	}
	var first layout.Widget
	if f.narrow {
		context := kickerLine(f.card.details.kicker(), f.total, f.pending.endpoint)
		first = func(gtx layout.Context) layout.Dimensions {
			return column(gtx, theme.Space1, func(gtx layout.Context) layout.Dimensions {
				return chrome.PaintText(gtx, ps.shaper, prose(ps.palette.Text), f.card.details.title())
			}, func(gtx layout.Context) layout.Dimensions {
				return chrome.PaintText(gtx, ps.shaper, label(ps.palette.Dim), context)
			})
		}
	}
	prefix := compact(d.statusLine(ps, f, f.card.status(f.pending)), first, d.unsupportedLine(ps, f.unknown))
	return append(prefix, items...)
}

func (d *Dock) layoutDetails(gtx layout.Context, ps paints, items []layout.Widget) layout.Dimensions {
	d.items = len(items)
	call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
		return d.detailsBar.LayoutList(gtx, ps.palette, &d.details, len(items), func(gtx layout.Context, i int) layout.Dimensions {
			return access.Scrollable(gtx, &d.details, i, items[i])
		})
	})
	d.viewport = dims.Size.Y
	defer clip.Rect{Max: dims.Size}.Push(gtx.Ops).Pop()
	semantic.LabelOp(detailsLabel).Add(gtx.Ops)
	call.Add(gtx.Ops)
	return dims
}

func (d *Dock) layoutUnsupported(gtx layout.Context, env shell.Env, unknown []pending) layout.Dimensions {
	w := d.unsupportedLine(paints{shaper: env.Shaper, theme: env.Theme, palette: env.Theme.Palette(), still: env.Still}, unknown)
	if w == nil {
		return layout.Dimensions{}
	}
	return layout.UniformInset(unit.Dp(theme.Space2)).Layout(gtx, w)
}

func (d *Dock) unsupportedLine(ps paints, unknown []pending) layout.Widget {
	if len(unknown) == 0 {
		return nil
	}
	methods := make([]string, 0, len(unknown))
	for _, p := range unknown {
		methods = append(methods, messages.DecisionUnsupportedMethod(p.view.Method, p.endpoint))
	}
	text := messages.DecisionUnsupported(methods)
	return announced(ps, small(ps.palette.WarningText), platform.RoleStatus, text)
}
