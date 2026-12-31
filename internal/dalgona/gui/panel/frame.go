//go:build gui

package panel

import (
	"image"
	"slices"
	"time"

	"gioui.org/gesture"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const clearanceCut = 4

var wideModalTitles = map[string]bool{
	"Changes":                true,
	"Files":                  true,
	"Terminal":               true,
	"Diagnostics":            true,
	"Failures and reporting": true,
	"Review changes":         true,
	"Endpoints":              true,
	"MCP servers":            true,
	"Runner":                 true,
	"Archived threads":       true,
	"Open an earlier thread": true,
	"Usage":                  true,
	"Callers":                true,
	"Agent blame":            true,
	"Agents":                 true,
	"Side question":          true,
	"Report a bug":           true,
	"Handoff":                true,
	"Keywords":               true,
}

var backdropBlockedTitles = map[string]bool{
	"Log in":   true,
	"Terminal": true,
}

type Frame struct {
	body           layout.List
	viewportBody   layout.Widget
	bar            chrome.Scrollbar
	enter          chrome.EnterMotion
	scrim          gesture.Click
	cardGuard      int
	dismiss        form.Control
	dismissPending bool
	dismissPointer bool
	contextRow     bool
	panelFocus
}

type Content struct {
	Title      string
	Context    string
	Rows       int
	Row        layout.ListElement
	Actions    []layout.Widget
	Dismiss    string
	OnDismiss  func()
	Wide       bool
	Reserve    int
	guardScrim bool
}

func (f *Frame) Reset() {
	*f = Frame{body: layout.List{Axis: layout.Vertical}, settle: true}
	f.enter.Trigger()
}

func (f *Frame) RequestDismiss() {
	if f != nil {
		f.dismissPending = true
	}
}

func (f *Frame) Focusable(tag event.Tag) {
	f.ring = append(f.ring, tag)
}

func (f *Frame) Viewport(gtx layout.Context, env shell.Env, c Content, body layout.Widget) layout.Dimensions {
	f.viewportBody = body
	defer func() { f.viewportBody = nil }()
	return f.Layout(gtx, env, c)
}

func (f *Frame) Layout(gtx layout.Context, env shell.Env, c Content) layout.Dimensions {
	f.body.Axis = layout.Vertical
	active := !env.Docked || !env.Modal
	if active && !env.Docked && f.viewportBody == nil {
		f.traverse(gtx)
	}
	f.ring = f.ring[:0]
	wantDismiss := active && f.dismiss.Clicked(gtx)
	f.dismissPointer = pointerButtonDismiss(&f.dismiss, c.Title, wantDismiss, gtx.Now)
	size := gtx.Constraints.Max
	if env.Docked {
		f.dockedCard(gtx, env, c)
	} else {
		progress := f.enterProgress(gtx, env)
		if f.backdropDismissed(gtx, c) {
			wantDismiss = true
			f.dismissPointer = true
		}
		f.paintScrim(gtx, env, size, progress)
		dialog := platform.SemanticNode{ID: "panel", Role: platform.RoleDialog, Name: c.Title, Description: c.Context}
		access.Group(gtx, dialog, access.Actions{}, func(gtx layout.Context) layout.Dimensions {
			f.card(gtx, env, c, progress)
			return layout.Dimensions{Size: size}
		})
	}
	if active {
		f.finish(gtx, env, c, wantDismiss)
	}
	return layout.Dimensions{Size: size}
}

func (f *Frame) finish(gtx layout.Context, env shell.Env, c Content, wantDismiss bool) {
	if f.escapePressed(gtx) || f.dismissPending || wantDismiss {
		f.dismissPending = false
		if f.dismissPointer && env.PointerDismiss != nil {
			env.PointerDismiss()
		}
		if c.OnDismiss != nil {
			c.OnDismiss()
		} else {
			env.Close()
		}
		gtx.Execute(op.InvalidateCmd{})
	}
	if env.Docked {
		f.settle = false
	}
	f.restore(gtx)
}

func (f *Frame) enterProgress(gtx layout.Context, env shell.Env) float32 {
	if env.EnterProgress != nil {
		return *env.EnterProgress
	}
	return f.enter.Opacity(gtx, env.Still)
}

func pointerButtonDismiss(c *form.Control, title string, want bool, now time.Time) bool {
	return want && !backdropBlockedTitles[title] && controlPointer(c, now)
}

func controlPointer(c *form.Control, now time.Time) bool {
	return shell.PointerOrigin(c.Tag(), now)
}

func (f *Frame) dockedCard(gtx layout.Context, env shell.Env, c Content) {
	p := env.Theme.Palette()
	size := gtx.Constraints.Max
	chrome.FillRect(gtx, p.Surface, image.Rectangle{Max: size})
	pad := chrome.Dp(gtx, theme.Space3)
	ctxPad := chrome.Dp(gtx, theme.Space2)
	border := chrome.Dp(gtx, theme.BorderWidth)
	width := max(0, size.X-2*pad)
	inner := gtx
	inner.Constraints = layout.Constraints{Max: image.Pt(width, size.Y)}
	foot, footSize := recordSize(inner, func(gtx layout.Context) layout.Dimensions { return f.footer(gtx, env, c) })
	bottom := size.Y
	if footSize.Y > 0 {
		bottom = max(0, bottom-footSize.Y-2*pad-border)
		chrome.FillRect(gtx, p.Line, image.Rect(0, bottom, size.X, bottom+border))
		chrome.Place(gtx, image.Pt(pad+max(0, width-footSize.X), bottom+border+pad), foot)
	}
	top := 0
	if c.Context != "" {
		context, dims := recordSize(inner, func(gtx layout.Context) layout.Dimensions {
			return chrome.DrawText(gtx, env.Shaper, noteText(p), c.Context)
		})
		height := dims.Y + 2*ctxPad + border
		if bottom-height-2*pad >= max(bodyReserve(gtx), c.Reserve) {
			top = height
			chrome.Place(gtx, image.Pt(pad, ctxPad), context)
			chrome.FillRect(gtx, p.Line, image.Rect(0, top-border, size.X, top))
			c.Context = ""
		}
	}
	body, _ := f.layoutBody(inner, env, c, bottom-top-2*pad)
	chrome.Place(gtx, image.Pt(pad, top+pad), body)
}

func (f *Frame) scrimClicked(gtx layout.Context) bool {
	clicked := false
	for {
		ev, ok := f.scrim.Update(gtx.Source)
		if !ok {
			return clicked
		}
		clicked = clicked || ev.Kind == gesture.KindClick
	}
}

func (f *Frame) paintScrim(gtx layout.Context, env shell.Env, size image.Point, progress float32) {
	bounds := image.Rectangle{Max: size}
	fill := chrome.ScrimFill(env.Theme, env.Opaque)
	if !chrome.OpaqueChrome(env.Theme, env.Opaque) {
		fill.A = uint8(float32(fill.A) * progress)
	}
	chrome.FillRect(gtx, fill, bounds)
	stack := clip.Rect(bounds).Push(gtx.Ops)
	f.scrim.Add(gtx.Ops)
	stack.Pop()
}

func (f *Frame) backdropDismissed(gtx layout.Context, c Content) bool {
	if !f.scrimClicked(gtx) || c.guardScrim || backdropBlockedTitles[c.Title] {
		return false
	}
	return c.Dismiss == "" || c.Dismiss == "Close" || c.Title == "Choose a model"
}

func modalMaxWidth(c Content) theme.Dp {
	if c.Wide || wideModalTitles[c.Title] {
		return theme.ModalMaxWidth
	}
	return theme.StatusCompactWidth
}

func clearance(gtx layout.Context, size image.Point) int {
	spare := (min(size.X, size.Y) - chrome.Dp(gtx, theme.PanelCompactSpan)) / clearanceCut
	return min(max(spare, chrome.Dp(gtx, theme.Space2)), chrome.Dp(gtx, theme.Space8))
}

type cardParts struct {
	title, body, footer              op.CallOp
	titleSize, bodySize, footSize    image.Point
	pad, innerWidth, spacing, border int
}

func bodyReserve(gtx layout.Context) int {
	text := gtx.Sp(unit.Sp(float32(theme.SizeBody) * theme.LeadingBody))
	return max(chrome.Dp(gtx, theme.ControlHeight), text+2*chrome.Dp(gtx, theme.OptionPaddingBlock)) + 2*chrome.FocusOutset(gtx)
}

func fieldReserve(gtx layout.Context) int {
	label := gtx.Sp(unit.Sp(float32(theme.SizeLabel) * theme.LeadingLabel))
	return label + bodyReserve(gtx) + chrome.FocusOutset(gtx)
}

func recoveryReserve(gtx layout.Context) int {
	action := chrome.Dp(gtx, theme.ControlHeight) + 2*chrome.FocusOutset(gtx)
	return fieldReserve(gtx) + chrome.Dp(gtx, theme.Space3) + action
}

func (f *Frame) card(gtx layout.Context, env shell.Env, c Content, progress float32) {
	size := gtx.Constraints.Max
	margin := clearance(gtx, size)
	parts := cardParts{pad: chrome.Dp(gtx, theme.Space4), spacing: chrome.Dp(gtx, theme.Space3), border: chrome.Dp(gtx, theme.BorderWidth)}
	if size.Y < gtx.Sp(unit.Sp(theme.PanelCompactTextHeight)) {
		margin = chrome.Dp(gtx, theme.Space1)
		parts.pad, parts.spacing = margin, margin
	}
	width := max(0, min(chrome.Dp(gtx, modalMaxWidth(c)), size.X-2*margin))
	parts.innerWidth = max(0, width-2*parts.pad)
	inner := gtx
	inner.Constraints = layout.Constraints{Max: image.Pt(parts.innerWidth, size.Y)}
	parts.footer, parts.footSize = recordSize(inner, func(gtx layout.Context) layout.Dimensions { return f.footer(gtx, env, c) })
	fixed := 2*(parts.pad+parts.spacing+parts.border) + parts.footSize.Y
	room := max(0, size.Y-2*margin-fixed)
	parts.title, parts.titleSize = recordSize(inner, func(gtx layout.Context) layout.Dimensions { return header(gtx, env, c) })
	if room-parts.titleSize.Y < max(bodyReserve(gtx), c.Reserve) {
		parts.title, parts.titleSize = recordSize(inner, func(gtx layout.Context) layout.Dimensions {
			return header(gtx, env, Content{Title: c.Title})
		})
	} else {
		c.Context = ""
	}
	parts.body, parts.bodySize = f.layoutBody(inner, env, c, room-parts.titleSize.Y)
	height := fixed + parts.titleSize.Y + parts.bodySize.Y
	origin := image.Pt((size.X-width)/2, max(0, (size.Y-height)/2))
	defer op.Offset(origin).Push(gtx.Ops).Pop()
	box := image.Rectangle{Max: image.Pt(width, height)}
	if env.CaptureEnter != nil {
		env.CaptureEnter(image.Rectangle{Min: origin, Max: origin.Add(box.Size())}, image.Rectangle{Max: size})
	}
	f.drainCardGuard(gtx, box)
	func() {
		stack := paint.PushOpacity(gtx.Ops, progress)
		defer stack.Pop()
		chrome.ScaleAround(gtx, box.Size(), theme.EnterScale+(1-theme.EnterScale)*progress, func() {
			chrome.PaintCard(gtx, env.Theme, box, chrome.Dp(gtx, theme.RadiusCard))
			parts.place(gtx, env.Theme.Palette())
		})
	}()
}

func (m cardParts) place(gtx layout.Context, p theme.Palette) {
	half, rest := m.spacing/2, m.spacing-m.spacing/2
	y := m.pad
	chrome.Place(gtx, image.Pt(m.pad, y), m.title)
	y += m.titleSize.Y + half
	chrome.FillRect(gtx, p.Line, image.Rect(m.pad, y, m.pad+m.innerWidth, y+m.border))
	y += m.border + rest
	chrome.Place(gtx, image.Pt(m.pad, y), m.body)
	y += m.bodySize.Y + half
	chrome.FillRect(gtx, p.Line, image.Rect(m.pad, y, m.pad+m.innerWidth, y+m.border))
	y += m.border + rest
	chrome.Place(gtx, image.Pt(m.pad+max(0, m.innerWidth-m.footSize.X), y), m.footer)
}

func (f *Frame) drainCardGuard(gtx layout.Context, box image.Rectangle) {
	for {
		if _, ok := gtx.Event(pointer.Filter{Target: &f.cardGuard, Kinds: pointer.Press | pointer.Release}); !ok {
			break
		}
	}
	stack := clip.Rect(box).Push(gtx.Ops)
	event.Op(gtx.Ops, &f.cardGuard)
	stack.Pop()
}

func header(gtx layout.Context, env shell.Env, c Content) layout.Dimensions {
	p := env.Theme.Palette()
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return headerText(gtx, env, c)
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Left: dpUnit(theme.Space3)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return chrome.Keycap(gtx, env.Shaper, p, "Esc")
			})
		}),
	)
}

func headerText(gtx layout.Context, env shell.Env, c Content) layout.Dimensions {
	p := env.Theme.Palette()
	title := titleText(p)
	if gtx.Constraints.Max.Y < gtx.Sp(unit.Sp(theme.PanelCompactTextHeight)) {
		title.MaxLines = 1
	}
	if c.Context == "" {
		return chrome.DrawText(gtx, env.Shaper, title, c.Title)
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return chrome.DrawText(gtx, env.Shaper, title, c.Title)
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: dpUnit(theme.Space1)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return chrome.DrawText(gtx, env.Shaper, noteText(p), c.Context)
			})
		}),
	)
}

func recordSize(gtx layout.Context, w layout.Widget) (op.CallOp, image.Point) {
	call, dims := chrome.Record(gtx, w)
	return call, dims.Size
}

func (f *Frame) placeContext(env shell.Env, c *Content) {
	moved := c.Context != ""
	if moved != f.contextRow {
		pos := f.body.Position
		switch {
		case moved:
			pos.First++
			f.shiftTargetRows(1)
		case pos.First > 0:
			pos.First--
			f.shiftTargetRows(-1)
		default:
			pos.Offset = 0
			f.shiftTargetRows(-1)
		}
		f.body.ScrollTo(pos.First)
		f.driven = true
		f.body.Position.Offset = pos.Offset
		f.contextRow = moved
	}
	if !moved {
		return
	}
	row, context := c.Row, c.Context
	c.Rows++
	c.Row = func(gtx layout.Context, i int) layout.Dimensions {
		if i == 0 {
			return chrome.DrawText(gtx, env.Shaper, noteText(env.Theme.Palette()), context)
		}
		return row(gtx, i-1)
	}
}

func (f *Frame) layoutBody(gtx layout.Context, env shell.Env, c Content, room int) (op.CallOp, image.Point) {
	if f.viewportBody != nil {
		width := gtx.Constraints.Max.X
		gtx.Constraints = layout.Constraints{Min: image.Pt(width, max(0, room)), Max: image.Pt(width, max(0, room))}
		footer := len(f.ring)
		f.rows = f.rows[:0]
		f.rowCount = 0
		f.contextRow = false
		call, dims := chrome.Record(gtx, f.viewportBody)
		f.footerLast(0, footer)
		f.footerAt = len(f.ring) - footer
		f.ordered = append(f.ordered[:0], f.ring...)
		f.syncRows()
		return call, dims.Size
	}
	f.placeContext(env, &c)
	width := gtx.Constraints.Max.X
	content := max(0, width-chrome.Dp(gtx, theme.ScrollTrackWidth))
	gtx.Constraints = layout.Constraints{Min: image.Pt(width, 0), Max: image.Pt(width, max(0, room))}
	before := f.body.Position
	driven := f.driven
	f.driven = false
	footer := len(f.ring)
	f.rows = f.rows[:0]
	f.body.Gap = chrome.Dp(gtx, theme.Space3)
	f.rowCount = c.Rows
	call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
		viewport := f.bar.LayoutList(gtx, env.Theme.Palette(), &f.body, c.Rows, func(gtx layout.Context, i int) layout.Dimensions {
			start := len(f.ring)
			gtx.Constraints.Min.X, gtx.Constraints.Max.X = content, content
			row := access.Scrollable(gtx, &f.body, i, func(gtx layout.Context) layout.Dimensions {
				return c.Row(gtx, i)
			})
			if start < len(f.ring) {
				f.rows = append(f.rows, focusRow{i, start, len(f.ring)})
			}
			return row
		})
		access.Place(gtx, image.Rectangle{Max: viewport.Size}, &f.body)
		return viewport
	})
	f.orderBody(footer)
	if tag := access.RequestedReveal(gtx); tag != nil && slices.Contains(f.ring[:f.footerAt], tag) {
		f.reveal = tag
		f.revealAuto = false
		f.revealRowOK = false
	}
	f.syncRows()
	f.noteBodyVisibility(gtx, before, call, dims.Size, driven)
	return call, dims.Size
}

func (f *Frame) footerLast(start, split int) {
	slices.Reverse(f.ring[start:split])
	slices.Reverse(f.ring[split:])
	slices.Reverse(f.ring[start:])
}

func (f *Frame) footer(gtx layout.Context, env shell.Env, c Content) layout.Dimensions {
	label := c.Dismiss
	if label == "" && !env.Docked {
		label = "Close"
	}
	widgets := c.Actions
	if label != "" && f.viewportBody == nil {
		widgets = append(slices.Clip(widgets), func(gtx layout.Context) layout.Dimensions {
			return f.dismiss.Button(gtx, f.Focusable, env, label, chrome.ButtonQuiet)
		})
	}
	return form.Flow(gtx, theme.Space3, widgets...)
}

func (f *Frame) escapePressed(gtx layout.Context) bool {
	pressed := false
	for {
		e, ok := gtx.Event(key.Filter{Name: key.NameEscape})
		if !ok {
			return pressed
		}
		if press, isKey := e.(key.Event); isKey && press.State == key.Press {
			pressed = true
		}
	}
}
