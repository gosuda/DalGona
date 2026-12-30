//go:build gui

package composer

import (
	"image"
	"image/color"
	"slices"

	giofont "gioui.org/font"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/editor"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	labelMessage     = "Message"
	labelShell       = "Shell command"
	labelFiles       = "Files"
	labelCommand     = "Commands"
	labelUnsaved     = "Unsaved"
	placeholderMsg   = "Message the agent…"
	placeholderShell = "Run a workspace shell command…"
	helpIdle         = "Enter to send · Shift+Enter for a new line"
	helpRunning      = "Enter to steer · Shift+Enter for a new line · Alt+Enter to queue"
	helpArmed        = "Esc again to interrupt"

	fieldGrowth      = 4
	previewLineLimit = 40
	previewByteLimit = 16 << 10
)

const noticeTurnStarted = "A new turn started. Check the message and try again."

type dockWidgets struct {
	shown        actionTarget
	primary      form.Control
	queue        form.Control
	attach       form.Control
	correct      form.Control
	copyRejected form.Control
	tools        popupList
	queueShown   bool
	caption      layout.List
}

type actionTarget struct {
	key      state.DraftKey
	turn     string
	text     string
	revision uint64
}

func (d *Dock) actionTarget(env frame) actionTarget {
	return actionTarget{key: d.key, turn: activeTurn(env), text: d.editor.Draft().Text, revision: d.draft.revision}
}

func (a actionTarget) interrupt() bool {
	return a.turn != "" && whitespaceOnly(a.text)
}

func (d *Dock) rememberActions(env frame) {
	next := d.actionTarget(env)
	if next == d.ui.shown {
		return
	}
	if next.turn != d.ui.shown.turn {
		for _, c := range d.queue.steer {
			*c = form.Control{}
		}
	}
	d.ui.primary, d.ui.queue = form.Control{}, form.Control{}
	d.ui.shown = next
}

func (d *Dock) acceptsTurn(env frame) bool {
	shown := d.ui.shown
	if shown.key != d.key {
		return false
	}
	if shown.turn != activeTurn(env) {
		d.notice.fail(staleTurnNotice(shown.turn))
		return false
	}
	if d.notice.text == messages.EndpointTurnEnded || d.notice.text == noticeTurnStarted {
		d.notice.clear()
	}
	return true
}

func staleTurnNotice(shown string) string {
	if shown == "" {
		return noticeTurnStarted
	}
	return messages.EndpointTurnEnded
}

func (d *Dock) activateAction(gtx layout.Context, env frame, queue bool) {
	if !d.acceptsTurn(env) {
		return
	}
	shown := &d.ui.shown
	if shown.revision != d.draft.revision || shown.text != d.editor.Draft().Text {
		d.notice.fail(messages.EndpointDraftChanged)
		return
	}
	env.clickedTurn = &shown.turn
	if !queue && shown.interrupt() {
		d.interruptTurn(env, shown.turn)
		return
	}
	if !d.actionEnabled(env, queue) {
		return
	}
	d.act(env, queue)
	gtx.Execute(focusEditor(d))
}

func (d *Dock) actionEnabled(env frame, queue bool) bool {
	if queue {
		return running(env) && d.editor.Draft().Text != exitText && sendBlock(env) == ""
	}
	return d.primaryControl(env).reason == ""
}

func focusEditor(d *Dock) key.FocusCmd { return key.FocusCmd{Tag: d.editor.Tag()} }

func (d *Dock) handleClicks(gtx layout.Context, env frame) {
	d.queue.update(gtx, d, env)
	d.attach.rows.update(gtx, d, env)
	d.shell.update(gtx, d, env)
	d.selectors.update(gtx, d, env)
	owner := d.popupOwner()
	if i, ok := d.palette.rows.clicked(gtx); ok && owner == commandPopup {
		d.chooseCommand(env, i)
	}
	if i, ok := d.files.rows.clicked(gtx); ok && owner == filePopup && i < len(d.files.shown) {
		d.files.active = i
		d.files.insert(d, env)
		gtx.Execute(focusEditor(d))
	}
	d.actionClicks(gtx, env)
}

func (d *Dock) chooseCommand(env frame, i int) {
	matches := d.palette.matches(d)
	if i >= len(matches) {
		query, _ := d.palette.current(d)
		d.notice.fail(unknownCommand(query))
		return
	}
	d.palette.active = i
	d.openCommand(env, matches[i])
}

func (d *Dock) syncControlDisabled(env frame) {
	d.ui.attach.Disabled = d.host.PickImages == nil || d.attachBlock(env) != ""
	d.ui.correct.Disabled = !imagesRefused(env, d.draft.chips)
	d.ui.copyRejected.Disabled = d.notice.rejected == ""
}

func (d *Dock) actionClicks(gtx layout.Context, env frame) {
	d.syncControlDisabled(env)
	if d.ui.primary.Clicked(gtx) {
		d.activateAction(gtx, env, false)
	}
	if d.ui.queue.Clicked(gtx) {
		d.activateAction(gtx, env, true)
	}
	if d.ui.attach.Clicked(gtx) {
		d.pickImages(env)
	}
	if d.ui.correct.Clicked(gtx) {
		env.Open(shell.Route{Panel: "model", Thread: env.Thread})
	}
	if d.ui.copyRejected.Clicked(gtx) {
		d.copyRejected(gtx)
	}
}

func (d *Dock) copyRejected(gtx layout.Context) {
	if d.notice.rejected == "" {
		return
	}
	if err := platform.WriteText(gtx.Source, d.notice.rejected); err != nil {
		d.notice.fail(err.Error())
	}
}

func (d *Dock) pickImages(env frame) {
	if env.Thread != (state.ThreadKey{}) {
		if accepts, known := env.view.AcceptsImages(env.Thread); known && !accepts {
			d.notice.fail(string(errImagesRefused))
			return
		}
	}
	d.attach.pick(d)
}

func (d *Dock) layout(gtx layout.Context, env frame) layout.Dimensions {
	look := dockLook{theme: env.Theme, shaper: env.Shaper, palette: env.Theme.Palette(), point: env.Theme.Point(env.Thread.Thread), still: env.Still}
	path := access.Path("composer", string(env.Thread.Endpoint), env.Thread.Thread)
	n := platform.SemanticNode{ID: platform.NodeID(path), Role: platform.RoleDocument, Name: "Composer"}
	dims := access.Group(gtx, n, access.Actions{}, func(gtx layout.Context) layout.Dimensions {
		card := func(gtx layout.Context) layout.Dimensions { return d.composerCard(gtx, env, look) }
		if compactDock(gtx, env) {
			return column(gtx, 0, card, func(gtx layout.Context) layout.Dimensions {
				return layout.Inset{Top: unit.Dp(theme.Space1)}.Layout(gtx, d.metadata(env, look))
			}, d.noticePart(env, look))
		}
		return column(gtx, theme.Space2, card, d.metadata(env, look), d.noticePart(env, look))
	})
	if popup := d.listPart(env, look); !env.Modal && popup != nil {
		access.Scope(gtx, path, func(gtx layout.Context) layout.Dimensions {
			d.deferPopupAbove(gtx, popup, env.CompletionHeight)
			return layout.Dimensions{}
		})
	}
	return dims
}

func compactDock(gtx layout.Context, env frame) bool {
	return gtx.Constraints.Max.X <= chrome.Dp(gtx, theme.StatusCompactWidth) ||
		env.ComposerHeight > 0 && env.ComposerHeight <= chrome.Dp(gtx, theme.SmallZoomDockHeight)
}

type metadataSegment struct {
	text  string
	style chrome.TextStyle
}

func (d *Dock) metadata(env frame, look dockLook) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		help, keywords := d.help(gtx, env), d.keywordLine(env)
		unsaved := env.view.Unsaved(d.key)
		st := caption(look.palette.Dim)
		st.MaxLines = 1
		warn := caption(look.palette.WarningText)
		warn.Weight = theme.WeightControl
		warn.MaxLines = 1
		d.ui.caption.Axis = layout.Horizontal
		return d.ui.caption.Layout(gtx, 1, func(gtx layout.Context, _ int) layout.Dimensions {
			if keywords == "" && !unsaved {
				return chrome.PaintText(gtx, look.shaper, st, help)
			}
			parts := metadataSegments(help, keywords, unsaved, st, warn)
			return d.layoutMetadataSegments(gtx, env, parts)
		})
	}
}

func metadataSegments(help, keywords string, unsaved bool, dim, warn chrome.TextStyle) []metadataSegment {
	var parts []metadataSegment
	add := func(txt string, style chrome.TextStyle) {
		if txt != "" {
			parts = append(parts, metadataSegment{text: txt, style: style})
		}
	}
	if unsaved {
		add(labelUnsaved, warn)
	}
	if help == helpIdle && keywords != "" {
		add(keywords, dim)
		add(help, dim)
		return parts
	}
	add(help, dim)
	add(keywords, dim)
	return parts
}

func (d *Dock) layoutMetadataSegments(gtx layout.Context, env frame, parts []metadataSegment) layout.Dimensions {
	children := make([]layout.FlexChild, 0, len(parts)*2)
	for i, part := range parts {
		if i > 0 {
			children = append(children, layout.Rigid(layout.Spacer{Width: unit.Dp(theme.Space3)}.Layout))
		}
		children = append(children, layout.Rigid(d.textPart(env, part.text, part.style)))
	}
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx, children...)
}

func (d *Dock) composerCard(gtx layout.Context, env frame, look dockLook) layout.Dimensions {
	radius := chrome.Dp(gtx, theme.RadiusField)
	call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
		return d.cardBody(gtx, env, look)
	})
	size := image.Pt(gtx.Constraints.Max.X, dims.Size.Y)
	bounds := image.Rectangle{Max: size}
	chrome.FillRRect(gtx, look.palette.Surface, bounds, radius)
	call.Add(gtx.Ops)
	edge, stroke := d.cardBorder(gtx, env, look.palette)
	chrome.StrokeRRect(gtx, edge, bounds, radius, stroke)
	if gtx.Focused(d.editor.Tag()) {
		chrome.FocusRing(gtx, look.palette.Text, size, radius)
	}
	return layout.Dimensions{Size: size}
}

func (d *Dock) cardBorder(gtx layout.Context, env frame, p theme.Palette) (color.NRGBA, int) {
	w := chrome.Dp(gtx, theme.BorderWidth)
	switch {
	case d.noticeText(env) != "":
		return p.FailedText, w
	case d.dragOver:
		return p.AccentText, max(w*2, 2)
	}
	return p.Strong, w
}

func (d *Dock) deferPopupAbove(gtx layout.Context, popup layout.Widget, height int) {
	popGtx := gtx
	popGtx.Constraints.Min = image.Point{}
	gap := chrome.Dp(gtx, theme.Space2)
	if height > 0 {
		popGtx.Constraints.Max.Y = max(0, height-gap)
	}
	popCall, popDims := chrome.Record(popGtx, popup)
	rec := op.Record(gtx.Ops)
	chrome.Place(gtx, image.Pt(0, -popDims.Size.Y-gap), popCall)
	op.Defer(gtx.Ops, rec.Stop())
}

func (d *Dock) cardBody(gtx layout.Context, env frame, look dockLook) layout.Dimensions {
	hasQueue := len(env.view.FollowUps(d.key)) > 0
	hasShell := len(env.view.ShellRuns(d.key)) > 0
	hasChips := len(d.draft.chips) > 0
	isShell := d.entry().kind == entryShell
	parts := []layout.Widget{
		d.part(hasQueue, func(gtx layout.Context) layout.Dimensions { return d.queue.layout(gtx, d, env, look) }),
		d.part(d.search.open, func(gtx layout.Context) layout.Dimensions { return d.search.layout(gtx, look) }),
		d.part(isShell, func(gtx layout.Context) layout.Dimensions { return d.shellModeHeader(gtx, look) }),
		d.part(hasShell, func(gtx layout.Context) layout.Dimensions {
			return d.cardInset(gtx, func(gtx layout.Context) layout.Dimensions { return d.shell.layout(gtx, d, env, look) })
		}),
		d.part(hasChips, func(gtx layout.Context) layout.Dimensions {
			return d.cardInset(gtx, func(gtx layout.Context) layout.Dimensions { return d.attach.rows.layout(gtx, d, env, look) })
		}),
		func(gtx layout.Context) layout.Dimensions { return d.editorArea(gtx, env, look) },
		func(gtx layout.Context) layout.Dimensions { return d.cardFooter(gtx, env, look) },
	}
	return column(gtx, 0, parts...)
}

func (d *Dock) cardInset(gtx layout.Context, w layout.Widget) layout.Dimensions {
	return layout.Inset{Top: unit.Dp(theme.Space2), Left: unit.Dp(theme.Space4), Right: unit.Dp(theme.Space4)}.Layout(gtx, w)
}

func (d *Dock) shellModeHeader(gtx layout.Context, look dockLook) layout.Dimensions {
	title := labelShell
	if d.entry().excludeContext {
		title = "Local shell (excluded from context)"
	}
	return d.cardInset(gtx, func(gtx layout.Context) layout.Dimensions {
		st := caption(look.palette.AccentText)
		st.Weight = theme.WeightStrong
		return chrome.PaintText(gtx, look.shaper, st, title)
	})
}

func (d *Dock) editorArea(gtx layout.Context, env frame, look dockLook) layout.Dimensions {
	inset := layout.Inset{Top: unit.Dp(theme.Space3), Bottom: unit.Dp(theme.Space1), Left: unit.Dp(theme.Space4), Right: unit.Dp(theme.Space4)}
	if compactDock(gtx, env) {
		inset.Top, inset.Left, inset.Right = unit.Dp(theme.Space1), unit.Dp(theme.Space2), unit.Dp(theme.Space2)
		inset.Bottom = 0
		gtx.Constraints.Max.Y = min(gtx.Constraints.Max.Y, chrome.Dp(gtx, theme.FieldActionHeight-theme.Space1))
	}
	return inset.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return d.editorView(gtx, env, look)
	})
}

func (d *Dock) cardFooter(gtx layout.Context, env frame, look dockLook) layout.Dimensions {
	inset := layout.Inset{Top: unit.Dp(theme.Space1), Bottom: unit.Dp(theme.Space2), Left: unit.Dp(theme.Space3), Right: unit.Dp(theme.Space2)}
	if compactDock(gtx, env) {
		return layout.Inset{Left: unit.Dp(theme.Space1), Right: unit.Dp(theme.Space1), Bottom: unit.Dp(theme.Space1)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return d.compactFooter(gtx, env, look)
		})
	}
	return inset.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		left := d.footerLeftWidgets(env, look)
		right := d.footerRightWidgets(env, look)
		return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(gtx,
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Min.X = 0
				return flow(gtx, theme.Space1, left...)
			}),
			layout.Rigid(layout.Spacer{Width: unit.Dp(theme.Space2)}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Min.X = 0
				return flow(gtx, theme.Space2, right...)
			}),
		)
	})
}

func (d *Dock) compactFooter(gtx layout.Context, env frame, look dockLook) layout.Dimensions {
	look.compact = true
	right := d.footerRightWidgets(env, look)
	if shown := running(env) && d.editor.Draft().Text != exitText; shown != d.ui.queueShown {
		d.ui.queueShown = shown
		d.ui.tools.list.ScrollTo(0)
	}
	tools := right[: len(right)-1 : len(right)-1]
	tools = append(tools, d.footerLeftWidgets(env, look)...)
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Max.Y = chrome.Dp(gtx, theme.FieldActionHeight)
			return d.ui.tools.layout(gtx, look, 1, func(gtx layout.Context, _ int) layout.Dimensions {
				gtx.Constraints.Min.X = 0
				gtx.Constraints.Max.X = max(0, gtx.Constraints.Max.X-chrome.Dp(gtx, theme.ScrollTrackWidth))
				return column(gtx, theme.Space1, tools...)
			})
		}),
		layout.Rigid(layout.Spacer{Width: unit.Dp(theme.Space1)}.Layout),
		layout.Rigid(right[len(right)-1]),
	)
}

func (d *Dock) footerLeftWidgets(env frame, look dockLook) []layout.Widget {
	var items []layout.Widget
	if d.host.PickImages != nil {
		attach := control{ctl: &d.ui.attach, label: "Attach image", variant: variantQuiet, reason: d.attachBlock(env), height: theme.TagHeight}
		items = append(items, func(gtx layout.Context) layout.Dimensions { return attach.layout(gtx, look) })
	}
	items = append(items, d.selectors.widgets(env, look)...)
	return items
}

func (d *Dock) footerRightWidgets(env frame, look dockLook) []layout.Widget {
	var items []layout.Widget
	if imagesRefused(env, d.draft.chips) {
		correct := control{ctl: &d.ui.correct, label: "Change model", describe: string(errImagesRefused), variant: variantSecondary, height: theme.FieldActionHeight}
		items = append(items, func(gtx layout.Context) layout.Dimensions { return correct.layout(gtx, look) })
	}
	if running(env) && d.editor.Draft().Text != exitText {
		queue := control{ctl: &d.ui.queue, label: "Queue follow-up", describe: "Alt+Enter", variant: variantQuiet, reason: sendBlock(env), height: theme.FieldActionHeight}
		items = append(items, func(gtx layout.Context) layout.Dimensions { return queue.layout(gtx, look) })
	}
	primary := d.primaryControl(env)
	items = append(items, func(gtx layout.Context) layout.Dimensions { return primary.layout(gtx, look) })
	return items
}

func (d *Dock) part(shown bool, w layout.Widget) layout.Widget {
	if !shown {
		return nil
	}
	return w
}

func (d *Dock) textPart(env frame, txt string, st chrome.TextStyle) layout.Widget {
	if txt == "" {
		return nil
	}
	return func(gtx layout.Context) layout.Dimensions { return chrome.PaintText(gtx, env.Shaper, st, txt) }
}

func (d *Dock) entry() entry { return parseEntry(d.editor.Draft().Text) }

func (d *Dock) label() string {
	if d.entry().kind == entryShell {
		return labelShell
	}
	return labelMessage
}

func (d *Dock) placeholder() string {
	if d.entry().kind == entryShell {
		return placeholderShell
	}
	return placeholderMsg
}

func (d *Dock) help(gtx layout.Context, env frame) string {
	switch {
	case d.editor.Draft().Text == exitText:
		return "Enter to close this window. The daemon keeps running."
	case d.guard.armed(gtx.Now) && running(env):
		return helpArmed
	case d.entry().kind == entryShell:
		if d.entry().excludeContext {
			return messages.ComposerShellHelpLocal(d.shellRoot(env))
		}
		return messages.ComposerShellHelp(d.shellRoot(env))
	case running(env):
		return helpRunning
	}
	return helpIdle
}

func (d *Dock) shellRoot(env frame) string {
	runs := env.view.ShellRuns(d.key)
	for _, run := range slices.Backward(runs) {
		if run.Root != "" {
			return run.Root
		}
	}
	if fs := env.view.FileSearch(d.key); fs.Root != "" {
		return fs.Root
	}
	if tv, ok := threadOf(env); ok && tv.Thread.Cwd != "" {
		return tv.Thread.Cwd
	}
	return "the thread's runner workspace"
}

type popupOwner uint8

const (
	noPopup popupOwner = iota
	selectorPopup
	commandPopup
	filePopup
)

func (d *Dock) popupOwner() popupOwner {
	switch {
	case d.selectors.isOpen():
		return selectorPopup
	case d.palette.open(d):
		return commandPopup
	case d.files.requested():
		return filePopup
	default:
		return noPopup
	}
}

func (d *Dock) listPart(env frame, look dockLook) layout.Widget {
	switch d.popupOwner() {
	case selectorPopup:
		return func(gtx layout.Context) layout.Dimensions { return d.selectors.popover(gtx, env, look) }
	case commandPopup:
		return func(gtx layout.Context) layout.Dimensions { return d.paletteView(gtx, env, look) }
	case filePopup:
		return func(gtx layout.Context) layout.Dimensions { return d.filesView(gtx, env, look) }
	case noPopup:
	}
	return nil
}

func (d *Dock) paletteView(gtx layout.Context, env frame, look dockLook) layout.Dimensions {
	rows := d.paletteRows(env)
	if len(rows) == 0 {
		query, _ := d.palette.current(d)
		return d.popupNoteCard(gtx, look, unknownCommand(query))
	}
	return d.palette.rows.layout(gtx, look, labelCommand, rows, min(d.palette.active, len(rows)-1))
}

func (d *Dock) filesView(gtx layout.Context, env frame, look dockLook) layout.Dimensions {
	status := d.files.status(env)
	list := func(gtx layout.Context) layout.Dimensions {
		return d.files.rows.layout(gtx, look, d.files.heading(), completionRows(d.files.shown), min(d.files.active, len(d.files.shown)-1))
	}
	note := func(gtx layout.Context) layout.Dimensions {
		return d.popupNoteCard(gtx, look, status)
	}
	switch {
	case len(d.files.shown) == 0:
		return note(gtx)
	case status == "":
		return list(gtx)
	}
	return column(gtx, theme.Space1, list, note)
}

func (d *Dock) popupNoteCard(gtx layout.Context, look dockLook, text string) layout.Dimensions {
	return chrome.Card(gtx, look.theme, theme.RadiusCard, func(gtx layout.Context) layout.Dimensions {
		return layout.Inset{Top: unit.Dp(theme.Space2), Bottom: unit.Dp(theme.Space2), Left: unit.Dp(theme.Space3), Right: unit.Dp(theme.Space3)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return chrome.PaintText(gtx, look.shaper, caption(look.palette.Dim), text)
		})
	})
}

func (d *Dock) noticeText(env frame) string {
	if d.notice.text == "" && imagesRefused(env, d.draft.chips) {
		return string(errImagesRefused)
	}
	if tv, ok := threadOf(env); ok && d.notice.text == "" {
		return tv.Warning
	}
	return d.notice.text
}

func (d *Dock) noticePart(env frame, look dockLook) layout.Widget {
	message := d.noticeText(env)
	if message == "" {
		return nil
	}
	return func(gtx layout.Context) layout.Dimensions {
		text := func(gtx layout.Context) layout.Dimensions {
			call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
				return chrome.PaintText(gtx, env.Shaper, small(look.palette.FailedText), message)
			})
			defer clip.Rect{Max: dims.Size}.Push(gtx.Ops).Pop()
			n := platform.SemanticNode{ID: "validation", Role: platform.RoleError, Name: message, Target: access.ID(gtx, "message")}
			n.Add(gtx.Ops)
			access.Add(gtx, image.Rectangle{Max: dims.Size}, n, access.Actions{})
			call.Add(gtx.Ops)
			return dims
		}
		if d.notice.rejected == "" {
			return text(gtx)
		}
		copyText := control{ctl: &d.ui.copyRejected, label: "Copy rejected text", variant: variantSecondary}
		return flow(gtx, theme.Space3, text, func(gtx layout.Context) layout.Dimensions {
			return copyText.layout(gtx, look)
		})
	}
}

func (d *Dock) primaryControl(env frame) control {
	target := d.actionTarget(env)
	c := control{
		ctl: &d.ui.primary, label: "Send", variant: variantPoint,
		height: theme.FieldActionHeight, radius: chrome.InnerRadiusDp(theme.RadiusField, theme.Space2),
	}
	switch {
	case target.text == exitText:
		c.label, c.variant = "Close window", variantSecondary
	case d.entry().kind == entryShell:
		c.label, c.variant = "Run", variantSecondary
		c.reason = d.refuseShellReason(env)
	case target.interrupt():
		c.label, c.variant = "Interrupt", variantDestructive
		c.describe = "Interrupt active turn"
	case target.turn != "":
		c.label, c.variant = "Steer", variantSecondary
		c.reason = sendBlock(env)
	default:
		c.reason = sendBlock(env)
	}
	if c.variant == variantPoint && (env.Deciding || env.Modal) {
		c.variant = variantSecondary
	}
	return c
}

func (d *Dock) refuseShellReason(env frame) string {
	if tv, ok := threadOf(env); !ok || tv.Thread.Cwd == "" {
		return noticeShellNone
	}
	return ""
}

func (d *Dock) editorView(gtx layout.Context, env frame, look dockLook) layout.Dimensions {
	gtx.Constraints.Min.X = gtx.Constraints.Max.X
	gtx.Constraints.Min.Y = chrome.Dp(gtx, theme.TagHeight)
	gtx.Constraints.Max.Y = min(gtx.Constraints.Max.Y, chrome.Dp(gtx, theme.FieldHeight)*fieldGrowth)
	call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
		return d.editor.Layout(gtx, editor.Style{
			Shaper:          env.Shaper,
			Font:            giofont.Font{Typeface: platform.ProseFace, Weight: platform.FontWeight(theme.WeightText)},
			Size:            unit.Sp(theme.InputTextSize),
			Text:            chrome.Material(gtx, look.palette.Text),
			Selection:       chrome.Material(gtx, look.palette.Line),
			Placeholder:     d.placeholder(),
			PlaceholderText: chrome.Material(gtx, look.palette.Dim),
		})
	})
	defer clip.Rect{Max: dims.Size}.Push(gtx.Ops).Pop()
	semantic.LabelOp(d.label()).Add(gtx.Ops)
	semantic.DescriptionOp(d.help(gtx, env)).Add(gtx.Ops)
	event.Op(gtx.Ops, &d.attach.pasteTag)
	call.Add(gtx.Ops)
	d.recordEditor(gtx, dims.Size, env)
	return dims
}

func (d *Dock) recordEditor(gtx layout.Context, size image.Point, env frame) {
	n := platform.SemanticNode{ID: "message", Role: platform.RoleTextField, Name: d.label(), Description: d.help(gtx, env), Placeholder: d.placeholder(), Action: "edit"}
	access.Add(gtx, image.Rectangle{Max: size}, n, access.Actions{Editor: d.editor, Rejected: func(err error) { d.notice.fail(rejectionText(err)) }})
	defer pointer.PassOp{}.Push(gtx.Ops).Pop()
	event.Op(gtx.Ops, chrome.FocusBoundsTag(d.editor.Tag()))
}

func (d *Dock) attachBlock(env frame) string {
	if env.Thread == (state.ThreadKey{}) {
		return ""
	}
	if accepts, known := env.view.AcceptsImages(env.Thread); known && !accepts {
		return string(errImagesRefused)
	}
	return ""
}
