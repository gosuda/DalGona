//go:build gui

package decision

import (
	"cmp"
	"fmt"
	"image"
	"slices"
	"strings"

	giofont "gioui.org/font"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type askView struct {
	frame
	paints
	dock          *Dock
	rows          []layout.Widget
	primary, side layout.Widget
	skip, dismiss layout.Widget
	leading       int
}

func (d *Dock) askPanel(gtx layout.Context, ps paints, f frame) layout.Dimensions {
	v := askView{frame: f, paints: ps, dock: d}
	s := f.card.ask
	s.controls = append(s.controls[:0], askControl{tag: &f.card.title, row: -1})
	v.contents(gtx)
	if !f.focus {
		gtx = gtx.Disabled()
	}
	call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Inset{Left: unit.Dp(theme.Space2), Right: unit.Dp(theme.Space2)}.Layout(gtx, v.surface)
	})
	chrome.PaintCard(gtx, ps.theme, image.Rectangle{Max: dims.Size}, chrome.Dp(gtx, theme.RadiusCard))
	call.Add(gtx.Ops)
	return dims
}

func (v *askView) surface(gtx layout.Context) layout.Dimensions {
	gtx.Constraints.Min.X = gtx.Constraints.Max.X
	var footer op.CallOp
	var action layout.Dimensions
	gaps := 2
	if v.primary != nil {
		footer, action = chrome.Record(gtx, v.primary)
		gtx.Constraints.Max.Y = max(0, gtx.Constraints.Max.Y-action.Size.Y)
		gaps++
	}
	minBody := chrome.Dp(gtx, theme.FieldHeight) + chrome.Dp(gtx, theme.Space2)
	if v.skip != nil {
		minBody = chrome.Dp(gtx, theme.RequestEvidenceHeight+theme.RequestFooterHeight) - action.Size.Y
	}
	header, head := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
		return v.header(gtx, gtx.Constraints.Max.Y-minBody)
	})
	room := gtx.Constraints.Max.Y - head.Size.Y
	pad := min(chrome.Dp(gtx, theme.Space2), max(0, room-minBody)/gaps)
	if v.skip != nil {
		pad = max(pad, chrome.Dp(gtx, theme.FocusOffset+theme.FocusWidth))
	}
	gtx.Constraints.Max.Y = max(0, room-gaps*pad)
	body, content := chrome.Record(gtx, v.body)
	chrome.Place(gtx, image.Pt(0, pad), header)
	chrome.Place(gtx, image.Pt(0, pad+head.Size.Y), body)
	height := head.Size.Y + content.Size.Y + action.Size.Y + gaps*pad
	if v.primary != nil {
		chrome.Place(gtx, image.Pt(0, height-pad-action.Size.Y), footer)
	}
	return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, height)}
}

func (v *askView) headingLines(gtx layout.Context, kicker, status string, room int) layout.Dimensions {
	var title layout.Widget = func(gtx layout.Context) layout.Dimensions {
		return chrome.DrawText(gtx, v.shaper, label(v.palette.Dim), kicker)
	}
	var notice layout.Widget = func(gtx layout.Context) layout.Dimensions {
		return chrome.DrawText(gtx, v.shaper, label(v.palette.Dim), v.card.timeoutNotice())
	}
	clock, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
		style := mono(v.palette.Text, theme.SizeCaption)
		style.Tracking = theme.TrackingCaption
		return chrome.DrawText(gtx, v.shaper, style, status)
	})
	line, size := chrome.Record(gtx, title)
	if size.Size.Y+dims.Size.Y > room {
		v.rows = slices.Insert(v.rows, 0, title)
		v.leading = 1
		v.rows = append(v.rows, notice)
		clock.Add(gtx.Ops)
		return dims
	}
	line.Add(gtx.Ops)
	chrome.Place(gtx, image.Pt(0, size.Size.Y), clock)
	dims.Size.Y += size.Size.Y
	line, size = chrome.Record(gtx, notice)
	if dims.Size.Y+size.Size.Y > room {
		v.rows = append(v.rows, notice)
	} else {
		chrome.Place(gtx, image.Pt(0, dims.Size.Y), line)
		dims.Size.Y += size.Size.Y
	}
	return dims
}

func (c *card) timeoutNotice() string {
	return messages.DecisionTimeoutNotice(slices.ContainsFunc(c.details.questions.Questions, func(q rpc.ToolRequestUserInputQuestion) bool {
		return q.Default != nil && (len(q.Default.Picks) > 0 || q.Default.Text != "")
	}))
}

func (v *askView) header(gtx layout.Context, room int) layout.Dimensions {
	c := v.card
	kicker := kickerLine(c.details.kicker(), v.total, v.pending.endpoint)
	status := c.progress(v.pending) + " · " + v.pending.countdown(gtx)
	dims := v.headingLines(gtx, kicker, status, room)
	defer clip.Rect{Max: dims.Size}.Push(gtx.Ops).Pop()
	event.Op(gtx.Ops, &c.title)
	for {
		if _, ok := gtx.Event(key.FocusFilter{Target: &c.title}); !ok {
			break
		}
	}
	n := platform.SemanticNode{ID: "heading", Role: platform.RoleHeading, Level: 2, Name: c.askTitle(), Description: messages.DecisionHeadingDescription(kicker, status, c.timeoutNotice())}
	n.Add(gtx.Ops)
	access.Add(gtx, image.Rectangle{Max: dims.Size}, n, access.Actions{Tag: &c.title})
	if gtx.Focused(&c.title) {
		chrome.StrokeRRect(gtx, v.palette.Text, image.Rectangle{Max: dims.Size}, chrome.Dp(gtx, theme.RadiusEdit), chrome.Dp(gtx, theme.FocusWidth))
	}
	return dims
}

func (v *askView) body(gtx layout.Context) layout.Dimensions {
	gtx.Constraints.Min.Y = 0
	if v.side == nil {
		return v.scroll(gtx)
	}
	return layout.Flex{Axis: layout.Horizontal}.Layout(gtx,
		layout.Flexed(1, v.scroll),
		layout.Rigid(layout.Spacer{Width: unit.Dp(theme.Space3)}.Layout),
		layout.Flexed(1, v.side),
	)
}

func (v *askView) scroll(gtx layout.Context) layout.Dimensions {
	n := platform.SemanticNode{ID: platform.NodeID(access.Path("page", v.card.progress(v.pending))), Role: platform.RoleDocument, Name: v.card.askTitle()}
	return access.Group(gtx, n, access.Actions{}, func(gtx layout.Context) layout.Dimensions {
		if v.skip == nil {
			return v.evidence(gtx)
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Flexed(1, v.evidence),
			layout.Rigid(layout.Spacer{Height: unit.Dp(theme.Space2)}.Layout),
			layout.Rigid(v.navigationRow),
		)
	})
}

func (v *askView) navigationRow(gtx layout.Context) layout.Dimensions {
	return layout.Flex{}.Layout(gtx,
		layout.Flexed(1, v.skip),
		layout.Rigid(layout.Spacer{Width: unit.Dp(theme.Space2)}.Layout),
		layout.Rigid(v.dismiss),
	)
}

func (v *askView) evidence(gtx layout.Context) layout.Dimensions {
	if s := v.card.ask; s.restorePage {
		v.dock.details.Position = s.beforeDismiss
		s.restorePage = false
	} else if !s.waiting {
		v.reveal(gtx)
	}
	d := v.dock
	d.items, d.viewport = len(v.rows), gtx.Constraints.Max.Y
	dims := d.detailsBar.LayoutList(gtx, v.palette, &d.details, d.items, func(gtx layout.Context, i int) layout.Dimensions {
		return layout.Inset{Top: unit.Dp(theme.Space2), Right: unit.Dp(theme.Space3), Left: unit.Dp(theme.Space1)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return access.Scrollable(gtx, &d.details, i, v.rows[i])
		})
	})
	access.Place(gtx, image.Rectangle{Max: dims.Size}, &d.details)
	return dims
}

func (v *askView) reveal(gtx layout.Context) {
	s := v.card.ask
	target := s.target
	if target == nil && v.focus && (v.dock.viewport != gtx.Constraints.Max.Y || v.dock.items != len(v.rows)) {
		target = s.focused(gtx)
	}
	if target == &v.card.title {
		v.dock.details.Position = layout.Position{}
		return
	}
	for _, control := range s.controls {
		if control.tag == target && control.row >= 0 {
			v.dock.details.ScrollTo(v.leading + control.row)
			return
		}
	}
}

func (v *askView) contents(gtx layout.Context) {
	c, s := v.card, v.card.ask
	v.rows = append(v.rows, compact(v.dock.childItem(v.paints, v.frame), v.dock.waitingAsks(v.paints), v.dock.unsupportedLine(v.paints, v.unknown))...)
	if !c.open(v.pending) {
		v.status(c.status(v.pending))
		return
	}
	v.notices()
	switch {
	case s.confirming:
		v.status("Dismiss all questions without sending these answers or notes?")
		v.action(&s.keep, "Keep editing", variantSecondary)
		v.action(&s.confirm, "Confirm dismissal", variantDestructive)
	case s.page == len(c.answers):
		v.review()
		v.navigation(gtx)
		v.action(&s.submit, "Submit", variantPoint)
	default:
		v.question(gtx)
		v.navigation(gtx)
		label := "Next"
		if s.page+1 == len(c.answers) {
			label = "Review"
		}
		v.action(&s.next, label, variantPoint)
	}
}

func (v *askView) notices() {
	c := v.card
	s := c.ask
	if w := v.pending.view.Warning; s.waiting && w != nil && w != s.warning {
		v.status(textinput.DisplayLine(w.Message))
	} else {
		v.status(s.message)
	}
	if !s.waiting {
		v.status(c.locked)
	}
}

func (v *askView) navigation(gtx layout.Context) {
	s := v.card.ask
	if s.page > 0 {
		v.action(&s.back, "Back", variantQuiet)
	}
	if s.page < len(v.card.answers) {
		if gtx.Constraints.Max.Y >= chrome.Dp(gtx, theme.RequestViewportHeight) {
			v.skip = v.pinned(decision(&s.skip, "Skip", shortcut{}, variantQuiet))
			v.dismiss = v.pinned(decision(&s.dismiss, "Dismiss", shortcut{}, variantQuiet))
			return
		}
		v.action(&s.skip, "Skip", variantQuiet)
	}
	v.action(&s.dismiss, "Dismiss", variantQuiet)
}

func (v *askView) pinned(b button) layout.Widget {
	b.wrap = true
	if v.card.ask.waiting {
		b.reason = askWaiting
	} else {
		v.control(askControl{tag: b.click.Tag(), row: -1})
	}
	return func(gtx layout.Context) layout.Dimensions { return b.layout(gtx, v.paints) }
}

func (v *askView) action(click *form.Control, name string, kind variant) {
	b := decision(click, name, shortcut{}, kind)
	b.stretch = true
	b.wrap = true
	if v.card.ask.waiting {
		b.reason = askWaiting
	} else if click == &v.card.ask.next {
		b.reason = v.card.locked
	}
	row := len(v.rows)
	w := func(gtx layout.Context) layout.Dimensions { return b.layout(gtx, v.paints) }
	if kind == variantPoint || kind == variantDestructive {
		row, v.primary = -1, w
	} else {
		v.rows = append(v.rows, w)
	}
	if b.reason == "" {
		v.control(askControl{tag: click.Tag(), row: row})
	}
}

func (v *askView) control(control askControl) {
	s := v.card.ask
	s.controls = append(s.controls, control)
}

func (v *askView) status(message string) {
	if message == "" {
		return
	}
	n := platform.SemanticNode{ID: platform.NodeID(fmt.Sprintf("status-%d", len(v.rows))), Role: platform.RoleStatus, Name: message}
	notice := announced(v.paints, small(v.palette.WarningText), n.Role, n.Name)
	v.rows = append(v.rows, func(gtx layout.Context) layout.Dimensions {
		dims := notice(gtx)
		access.Add(gtx, image.Rectangle{Max: dims.Size}, n, access.Actions{})
		return dims
	})
}

func (v *askView) text(id, name, value string, style chrome.TextStyle) {
	if value == "" {
		return
	}
	n := platform.SemanticNode{ID: platform.NodeID(id), Role: platform.RoleDocument, Name: name, Value: value}
	v.rows = append(v.rows, func(gtx layout.Context) layout.Dimensions { return semanticText(gtx, v.paints, style, n) })
}

func (v *askView) review() {
	for i, q := range v.card.asked {
		a := &v.card.answers[i]
		v.text(q.ID+"-title", "Question", a.shown.header, label(v.palette.Text))
		v.text(q.ID, messages.DecisionDraftFor(a.shown.header), a.review(q), prose(v.palette.Text))
		v.action(&a.edit, messages.DecisionEditLabel(a.shown.header), variantSecondary)
	}
}

func (v *askView) question(gtx layout.Context) {
	i := v.card.ask.page
	a, q := &v.card.answers[i], v.card.asked[i]
	v.text("title", "Question", a.shown.header, chrome.TextStyle{Face: platform.TitleFace, Weight: theme.WeightTitle, Size: theme.SizeHeading, Leading: theme.LeadingQuestion, Color: v.palette.Text})
	v.text("question", "Prompt", a.shown.question, prose(v.palette.Text))
	v.text("context", "Context", textinput.DisplayBlock(q.Context), small(v.palette.Dim))
	if a.skipped {
		v.status("Skipped. Edit the answer to include it.")
	}
	for j := range q.Options {
		v.choice(q, a, j)
	}
	if fieldShown(q) {
		v.answerEditor(q, a)
	}
	v.field("note", &a.note, fieldLook{name: messages.DecisionNoteFor(a.shown.header), hint: "Optional note", role: platform.RoleTextField})
	v.preview(gtx, a)
}

func (v *askView) choice(q rpc.ToolRequestUserInputQuestion, a *answer, i int) {
	row := choiceRow{source: q.ID + "." + q.Options[i].ID, label: a.shown.labels[i], about: a.shown.descriptions[i], click: &a.picks[i], role: platform.RoleRadioButton, picked: a.picked[i], recommended: slices.Contains(q.Default.Picks, q.Options[i].ID), editable: v.card.editable(v.pending)}
	if i < len(digitKeys) {
		row.number = string(digitKeys[i])
	}
	if q.MultiSelect {
		row.role = platform.RoleCheckBox
	}
	if row.editable {
		v.control(askControl{tag: row.click.Tag(), row: len(v.rows)})
	}
	v.rows = append(v.rows, func(gtx layout.Context) layout.Dimensions { return v.dock.option(gtx, v.paints, row) })
	if row.picked {
		e := &a.optionNotes[i]
		if e.field == nil {
			e.prepareAskField("", q.IsSecret)
		}
		v.field(messages.DecisionOptionNoteField(row.source), e, fieldLook{name: messages.DecisionNoteFor(row.label), hint: "Optional option note", role: platform.RoleTextField})
	}
}

var askInputs = map[string]string{"text": "Text", "textarea": "Long text", "date": "Date", "email": "Email", "url": "URL", "number": "Number", "range": "Range"}

func (v *askView) answerEditor(q rpc.ToolRequestUserInputQuestion, a *answer) {
	look := fieldLookOf(q, a.shown.header)
	if name := askInputs[q.Input]; name != "" {
		look.name = messages.DecisionInputFor(name, a.shown.header)
		look.hint = name
	}
	look.hint = cmp.Or(textinput.DisplayLine(q.Placeholder), look.hint)
	v.text("constraints", "Input format", editorFormat(q), small(v.palette.Dim))
	if q.Default.Text != "" {
		v.text("recommendation", "Recommended", messages.DecisionRecommendedValue(reviewText(q, q.Default.Text)), label(v.palette.Text))
	}
	if q.IsOther && a.text() != "" && !a.useOther {
		v.status("Other is not selected. Edit it to use it instead.")
	}
	v.field("value", &a.entry, look)
}

func editorFormat(q rpc.ToolRequestUserInputQuestion) string {
	if q.Input == "date" {
		return "YYYY-MM-DD"
	}
	var parts []string
	if q.Min != nil {
		parts = append(parts, messages.DecisionMinimum(*q.Min))
	}
	if q.Max != nil {
		parts = append(parts, messages.DecisionMaximum(*q.Max))
	}
	return strings.Join(parts, " · ")
}

func (v *askView) field(id string, e *entry, look fieldLook) {
	if e.field == nil {
		v.status(e.fault)
		return
	}
	if e.field.Mask != 0 {
		look.role = platform.RoleSecureField
	}
	editable := v.card.editable(v.pending)
	v.text("label-"+id, "Field", look.name, label(v.palette.Text))
	if editable {
		v.control(askControl{tag: e.field.Tag(), editor: e, row: len(v.rows)})
	}
	paint := v.dock.editorField(v.paints, e, look, editable, e.fault)
	cappedPaint := func(gtx layout.Context) layout.Dimensions {
		height := max(chrome.Dp(gtx, theme.FieldHeight), v.dock.viewport/2)
		visible := max(0, v.dock.viewport-chrome.Dp(gtx, 3*theme.Space2+theme.FocusWidth+theme.FocusOffset))
		gtx.Constraints.Max.Y = min(gtx.Constraints.Max.Y, height, visible)
		return paint(gtx)
	}
	v.rows = append(v.rows, func(gtx layout.Context) layout.Dimensions {
		return access.Scope(gtx, access.Path(v.card.asked[v.card.ask.page].ID, id), cappedPaint)
	})
	if e.fault != "" {
		v.rows = append(v.rows, announced(v.paints, small(v.palette.FailedText), platform.RoleError, e.fault))
	}
	if editable && e.rejected != "" && e.field.Mask == 0 {
		v.action(&e.copy, copyRejectedLabel, variantSecondary)
	}
}

func (v *askView) preview(gtx layout.Context, a *answer) {
	if !slices.ContainsFunc(a.shown.previews, func(value string) bool { return value != "" }) {
		return
	}
	s := v.card.ask
	content := cmp.Or(a.shown.previews[a.previewIndex], "No preview")
	name := messages.DecisionPreviewName(a.shown.labels[a.previewIndex])
	if s.selection.Text() != content {
		s.selection.SetText(content)
		s.preview.Position = layout.Position{}
	}
	s.preview.Axis = layout.Vertical
	w := func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Max.Y = min(gtx.Constraints.Max.Y, chrome.Dp(gtx, theme.ThreadListStackCap))
		return s.previewBar.LayoutList(gtx, v.palette, &s.preview, 1, func(gtx layout.Context, _ int) layout.Dimensions {
			return column(gtx, theme.Space1,
				func(gtx layout.Context) layout.Dimensions {
					return chrome.PaintText(gtx, v.shaper, label(v.palette.Dim), name)
				},
				func(gtx layout.Context) layout.Dimensions { return v.previewCode(gtx, name, content) },
			)
		})
	}
	if gtx.Constraints.Max.X >= chrome.Dp(gtx, theme.StatusCompactWidth) {
		v.side = w
	} else {
		v.rows = append(v.rows, w)
	}
}

func (v *askView) previewCode(gtx layout.Context, name, content string) layout.Dimensions {
	s := v.card.ask
	dims := s.selection.Layout(gtx, v.shaper, giofont.Font{Typeface: platform.CodeFace}, unit.Sp(theme.SizeCaption), chrome.Material(gtx, v.palette.Text), chrome.Material(gtx, selectionTint(v.palette)))
	defer clip.Rect{Max: dims.Size}.Push(gtx.Ops).Pop()
	semantic.LabelOp(content).Add(gtx.Ops)
	semantic.DescriptionOp(name).Add(gtx.Ops)
	n := platform.SemanticNode{ID: "preview", Role: platform.RoleCode, Name: name, Value: content}
	access.Add(gtx, image.Rectangle{Max: dims.Size}, n, access.Actions{Tag: &s.selection})
	return dims
}
