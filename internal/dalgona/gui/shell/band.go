//go:build gui

package shell

import (
	"cmp"
	"fmt"
	"image"
	"math"
	"slices"
	"strings"

	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/figure"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
	"github.com/gosuda/dalgona/internal/uilanguage"
)

const (
	glyphFolder   = "\U000F0256"
	glyphQueue    = "\U000F051F"
	glyphReadOnly = "\U000F0341"
	glyphSandbox  = "\U000F03D7"
	glyphNoBox    = "\U000F002A"
	moonFirst     = 0xE38D
	moonSteps     = 14
	chooseModel   = "Choose a model"
	statusRoute   = "status"
	sandboxRoute  = "sandbox"
	modelRoute    = "model"
	markBandSize  = 24
	bandItemCount = 9
)

var effortGlyphs = [...]string{"\U000F0873", "\U000F0875", "\U000F029A", "\U000F0874"}

type bandID uint8

const (
	bandModel bandID = iota
	bandEffort
	bandApproval
	bandSandbox
	bandFolder
	bandQueue
	bandContext
	bandMark
	bandStatus
)

var bandNames = [...]string{"model", "effort", "approval", "sandbox", "folder", "queue", "context", "mark", "status"}

var bandDrops = map[bandID]theme.Dp{
	bandFolder: theme.StatusDropFolderWidth,
	bandQueue:  theme.StatusDropQueueWidth,
	bandEffort: theme.StatusDropEffortWidth,
	bandMark:   theme.StatusDropMarkWidth,
}

type bandItem struct {
	id      bandID
	glyph   string
	label   string
	count   string
	display string
	detail  string
	candy   CandyState
}

type bandValues struct {
	model         string
	live          bool
	items         []bandItem
	detailOf      map[bandID]string
	cwd           string
	thread        *state.ThreadView
	endpointLabel string
	phase         client.Phase
	modelDisplay  string
}

func statusValues(v *state.View, tv *state.ThreadView, queued int) bandValues {
	ep := endpointOf(v, tv.Key.Endpoint)
	hidden := ep.StatusHide
	model := cmp.Or(tv.Model, tv.Thread.Model)
	b := bandValues{model: textinput.Escaped(model), live: tv.Live, cwd: tv.Thread.Cwd, detailOf: map[bandID]string{}}
	b.detailOf[bandModel] = messages.BandModelDetail(cmp.Or(b.model, "default"))
	b.thread, b.endpointLabel, b.phase = tv, textinput.Escaped(cmp.Or(ep.Label, string(ep.ID))), ep.Phase
	add := func(it bandItem, ok bool) {
		if ok && !slices.Contains(hidden, bandNames[it.id]) {
			b.items = append(b.items, it)
			b.detailOf[it.id] = it.detail
		}
	}
	add(effortItem(ep.Models, model, tv.Effort, tv.TurnEffort))
	add(approvalItem(tv.Approval), tv.Approval != "")
	outer := tv.OuterSandbox || ep.Capabilities.Sandbox.Reported && ep.Capabilities.Sandbox.OuterSandbox
	add(sandboxItem(tv.EffectiveSandbox, outer))
	add(folderItem(textinput.Escaped(tv.Thread.Cwd)))
	if queued > 0 {
		queue := messages.FollowUps(queued)
		add(bandItem{id: bandQueue, glyph: glyphQueue, label: queue, count: fmt.Sprint(queued), detail: queue}, true)
	}
	add(contextItem(tv.Usage))
	candy, candyWord := CandyStatusFor(tv)
	mark := messages.StatusMark{Variant: candy.String(), Word: candyWord}
	add(bandItem{
		id:     bandMark,
		label:  markDescription,
		count:  candyWord,
		detail: mark.MarkDetail(),
		candy:  candy,
	}, true)
	statusItem := bandItem{
		id:     bandStatus,
		label:  messages.StatusLabel(candyWord),
		count:  candyWord,
		detail: mark.StatusDetail(),
		candy:  candy,
	}
	b.items = append(b.items, statusItem)
	b.detailOf[bandStatus] = statusItem.detail
	return b
}

func effortItem(models []rpc.Model, model, effort string, pick *state.TurnEffort) (bandItem, bool) {
	i := slices.IndexFunc(models, func(m rpc.Model) bool { return m.ID == model || m.Model == model })
	if i < 0 || len(models[i].SupportedReasoningEfforts) < 2 {
		return bandItem{}, false
	}
	label, level := pick.Display(cmp.Or(effort, models[i].DefaultReasoningEffort))
	glyph := effortGlyph(models[i].SupportedReasoningEfforts, level)
	name, detail := messages.BandEffort(label)
	it := bandItem{id: bandEffort, glyph: glyph, label: name, detail: detail}
	if label != level {
		it.count = label
	}
	return it, glyph != "" || it.count != ""
}

func effortGlyph(levels []rpc.ReasoningEffortOption, level string) string {
	if levels[0].ReasoningEffort == "auto" {
		levels = levels[1:]
	}
	rank := slices.IndexFunc(levels, func(o rpc.ReasoningEffortOption) bool { return o.ReasoningEffort == level })
	if rank < 0 {
		return ""
	}
	return effortGlyphs[int(math.Round(float64(rank*3)/float64(max(1, len(levels)-1))))]
}

func approvalItem(mode string) bandItem {
	word := messages.Approval(mode)
	label, detail := messages.BandApproval(word)
	it := bandItem{id: bandApproval, label: label, detail: detail}
	switch mode {
	case "ask", "untrusted":
		it.glyph = "\U000F0E47"
	case "auto", "on-request", "on-failure":
		it.glyph = "\U000F167A"
	case "yolo", "never":
		it.glyph = "\U000F0238"
	default:
		it.count = word
	}
	return it
}

func normalizeSandboxMode(mode string) string {
	switch mode {
	case "read-only", "readOnly":
		return "read-only"
	case "workspace-write", "workspaceWrite", "workspace":
		return "workspace-write"
	case "danger-full-access", "dangerFullAccess", "off", "accept", "dangerously_accept", "dangerouslyAccept":
		return "off"
	default:
		return "unknown"
	}
}

func sandboxItem(mode string, outer bool) (bandItem, bool) {
	normalized := normalizeSandboxMode(mode)
	if normalized == "unknown" {
		return bandItem{}, false
	}
	glyph := glyphNoBox
	switch normalized {
	case "read-only":
		glyph = glyphReadOnly
	case "workspace-write":
		glyph = glyphSandbox
	}
	label, detail := messages.BandSandbox(messages.Sandbox(normalized), outer)
	item := bandItem{id: bandSandbox, glyph: glyph, label: label, detail: detail}
	if outer {
		item.count = "outer"
	}
	return item, true
}

func folderItem(cwd string) (bandItem, bool) {
	parts := strings.FieldsFunc(cwd, func(r rune) bool { return r == '/' || r == '\\' })
	if len(parts) == 0 {
		return bandItem{}, false
	}
	folder := parts[len(parts)-1]
	return bandItem{id: bandFolder, glyph: glyphFolder, label: folder, detail: messages.BandFolder(cwd)}, true
}

func contextFraction(u *rpc.ThreadTokenUsage) (float64, bool) {
	if u == nil || u.ModelContextWindow <= 0 {
		return 0, false
	}
	used := u.Last.InputTokens + u.Last.CachedInputTokens + u.Last.CacheWriteInputTokens + u.Last.OutputTokens
	if u.EstimatedContextTokens != nil {
		used = *u.EstimatedContextTokens
	}
	return min(1, max(0, float64(used)/float64(u.ModelContextWindow))), true
}

func contextItem(u *rpc.ThreadTokenUsage) (bandItem, bool) {
	f, ok := contextFraction(u)
	if !ok {
		return bandItem{}, false
	}
	percent := fmt.Sprintf("%d%%", int(math.Round(f*100)))
	step := int(math.Round(f * moonSteps))
	if step < 0 || step > moonSteps {
		return bandItem{}, false
	}
	glyph := string(rune(moonFirst + step))
	label, detail := messages.BandContext(percent)
	return bandItem{id: bandContext, glyph: glyph, label: label, count: percent, detail: detail}, true
}

func (v bandValues) details() []string {
	outcome := threadTag(v.thread, v.phase).Label()
	if stalled(v.thread) {
		outcome = uilanguage.Failed.Label().Word
	}
	lines := []string{v.detailOf[bandModel], textinput.Escaped(v.thread.Thread.Title()), messages.StatusEndpoint(v.endpointLabel, state.PhaseName(v.phase)), outcome}
	for _, it := range v.items {
		lines = append(lines, it.detail)
	}
	return lines
}

type band struct {
	model        widget.Clickable
	modelTip     chrome.Tooltip
	items        [bandItemCount]widget.Clickable
	tips         [bandItemCount]chrome.Tooltip
	marks        [3]*figure.Canvas
	folderOpen   bool
	folderCopy   widget.Clickable
	folderStatus widget.Clickable
	folderText   widget.Selectable
}

func (b *band) update(gtx layout.Context, s *Shell, values bandValues, open func(string, *widget.Clickable)) {
	if b.model.Clicked(gtx) && values.live {
		b.folderOpen = false
		open(modelRoute, &b.model)
	}
	b.updateFolderPopover(gtx, s, values, open)
	for _, it := range values.items {
		if b.items[it.id].Clicked(gtx) {
			b.clickItem(s, values, it.id, open)
		}
	}
}

func (b *band) updateFolderPopover(gtx layout.Context, s *Shell, values bandValues, open func(string, *widget.Clickable)) {
	if !b.folderOpen {
		return
	}
	if b.folderCopy.Clicked(gtx) && values.cwd != "" {
		b.folderOpen = false
		if err := platform.WriteText(gtx.Source, values.cwd); err == nil {
			s.notices.transient(messages.FolderCopied, gtx.Now)
		} else {
			s.notices.localError(messages.BandFolderCopyFailed(err.Error()))
		}
	}
	if b.folderStatus.Clicked(gtx) {
		b.folderOpen = false
		open(statusRoute, &b.items[bandFolder])
	}
}

func (b *band) clickItem(s *Shell, values bandValues, id bandID, open func(string, *widget.Clickable)) {
	if id == bandFolder && values.cwd != "" {
		b.folderOpen = !b.folderOpen
		s.menu.open, s.apps.open = false, false
		return
	}
	b.folderOpen = false
	open(statusRoute, &b.items[id])
}

func (b *band) layout(gtx layout.Context, s *Shell, name theme.Name, values bandValues, compact bool) layout.Dimensions {
	model := func(gtx layout.Context) layout.Dimensions {
		s.focus.drawn(gtx, &b.model)
		return b.modelButton(gtx, s.shaper, name, s.still, values)
	}
	item := func(it bandItem) layout.Widget {
		return func(gtx layout.Context) layout.Dimensions {
			s.focus.drawn(gtx, &b.items[it.id])
			return b.itemWidget(s, name, values, it, !compact)(gtx)
		}
	}
	width := gtx.Constraints.Max.X
	gap := chrome.Dp(gtx, theme.Space1)
	status := values.items[len(values.items)-1]
	measure := func(it bandItem) int {
		inner := gtx
		inner.Constraints = layout.Constraints{Max: image.Pt(chrome.Dp(gtx, theme.WindowDefaultWidth), gtx.Constraints.Max.Y)}
		_, dims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
			return b.itemContent(gtx, s.shaper, name, it)
		})
		return max(dims.Size.X, chrome.Dp(gtx, theme.TargetMin))
	}
	room := width - gap - measure(status)
	modelWidth := values.modelWidth(gtx, s.shaper, name.Palette(), room)
	if modelWidth > room {
		status.display = "Status"
		room = width - gap - measure(status)
	}
	modelRoom := max(0, room)
	room -= modelWidth
	secondary := values.items[:len(values.items)-1]
	var widths [bandItemCount]int
	for _, it := range secondary {
		if compact && width <= chrome.Dp(gtx, bandDrops[it.id]) {
			continue
		}
		widths[it.id] = gap + measure(it)
		room -= widths[it.id]
	}
	for _, id := range [...]bandID{bandFolder, bandQueue, bandEffort, bandMark, bandSandbox, bandApproval, bandContext} {
		if room >= 0 {
			break
		}
		room += widths[id]
		widths[id] = 0
	}
	widgets := make([]layout.Widget, 0, len(secondary)+2)
	widgets = append(widgets, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Max.X = min(gtx.Constraints.Max.X, modelRoom)
		return model(gtx)
	})
	for _, it := range secondary {
		if widths[it.id] != 0 {
			widgets = append(widgets, item(it))
		}
	}
	return row(gtx, theme.Space1, append(widgets, item(status))...)
}

func (v *bandValues) modelWidth(gtx layout.Context, shaper *text.Shaper, p theme.Palette, room int) int {
	face := button{label: cmp.Or(v.model, chooseModel)}
	width := face.width(gtx, shaper, p)
	if width <= room {
		return width
	}
	face.display = "Model"
	v.modelDisplay = face.display
	return face.width(gtx, shaper, p)
}

func (b *band) modelButton(gtx layout.Context, shaper *text.Shaper, name theme.Name, still bool, values bandValues) layout.Dimensions {
	p := name.Palette()
	label := cmp.Or(values.model, chooseModel)
	return b.modelTip.Layout(gtx, chrome.TooltipSpec{
		Shaper: shaper, Palette: p, Text: messages.BandModel(label), Hovered: b.model.Hovered(), Focused: gtx.Focused(&b.model), AlignRight: true,
	}, func(gtx layout.Context) layout.Dimensions {
		face := button{click: &b.model, label: label, display: values.modelDisplay, id: "status-model", busy: !values.live, still: still, note: "Model"}
		if face.display != "" && gtx.Metric.PxPerSp > gtx.Metric.PxPerDp {
			return compactHeaderButton(gtx, shaper, p, face)
		}
		return drawButton(gtx, shaper, p, face)
	})
}

func (b *band) itemWidget(s *Shell, name theme.Name, values bandValues, it bandItem, alignRight bool) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		p := name.Palette()
		click := &b.items[it.id]
		folderOpen := it.id == bandFolder && b.folderOpen
		hovered := click.Hovered() && !folderOpen
		return b.tips[it.id].Layout(gtx, chrome.TooltipSpec{
			Shaper: s.shaper, Palette: p, Text: bandTooltip(it), Hovered: hovered, Focused: !folderOpen && gtx.Focused(click), AlignRight: alignRight,
		}, func(gtx layout.Context) layout.Dimensions {
			dims := b.layoutBandButton(gtx, s.shaper, name, it, folderOpen)
			if folderOpen && !s.anyModal() && values.cwd != "" {
				b.deferFolderPopover(gtx, s, name, textinput.Escaped(values.cwd), dims.Size)
			}
			return dims
		})
	}
}

func (b *band) layoutBandButton(gtx layout.Context, shaper *text.Shaper, name theme.Name, it bandItem, active bool) layout.Dimensions {
	p := name.Palette()
	click := &b.items[it.id]
	radius := chrome.Dp(gtx, theme.RadiusTag)
	return chrome.Clickable(gtx, click, p.Text, radius, func(gtx layout.Context) layout.Dimensions {
		target := chrome.Dp(gtx, theme.TargetMin)
		gtx.Constraints.Min = gtx.Constraints.Constrain(image.Pt(target, target))
		semantic.Button.Add(gtx.Ops)
		semantic.LabelOp(it.label).Add(gtx.Ops)
		desc := bandItemDescription(it)
		semantic.DescriptionOp(desc).Add(gtx.Ops)
		call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min = image.Point{}
			return b.itemContent(gtx, shaper, name, it)
		})
		box := image.Rectangle{Max: gtx.Constraints.Constrain(dims.Size)}
		chrome.Cursor(gtx, box, pointer.CursorPointer)
		if click.Hovered() || active {
			chrome.RowHover(gtx, p, box, radius, false)
		}
		chrome.Place(gtx, box.Max.Sub(dims.Size).Div(2), call)
		access.Add(gtx, box, platform.SemanticNode{ID: platform.NodeID("status-" + bandNames[it.id]), Role: platform.RoleButton, Name: it.label, Description: desc, Action: "activate"}, access.Actions{Click: click})
		return layout.Dimensions{Size: box.Max}
	})
}

func (b *band) deferFolderPopover(gtx layout.Context, s *Shell, name theme.Name, cwd string, anchor image.Point) {
	p := name.Palette()
	pad := chrome.Dp(gtx, theme.Space3)
	maxW := chrome.Dp(gtx, theme.FolderPopoverWidth)
	if b.folderText.Text() != cwd {
		b.folderText.SetText(cwd)
	}
	inner := gtx
	inner.Constraints = layout.Constraints{Max: image.Pt(max(0, maxW-2*pad), gtx.Constraints.Max.Y)}
	call, dims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				st := chrome.TextStyle{Face: platform.TitleFace, Weight: theme.WeightControl, Size: theme.SizeCaption, Leading: theme.LeadingLabel, Tracking: theme.TrackingCaption, Color: p.Dim}
				return chrome.DrawText(gtx, s.shaper, st, "WORKSPACE FOLDER")
			}),
			layout.Rigid(layout.Spacer{Height: logical(theme.Space1)}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return labelled(gtx, messages.StatusWorkingDirectory(cwd), func(gtx layout.Context) layout.Dimensions {
					return b.folderText.Layout(gtx, s.shaper, font(platform.CodeFace, theme.WeightText), unit.Sp(theme.SizeSmall), chrome.Material(gtx, p.Text), chrome.Material(gtx, p.Tone))
				})
			}),
			layout.Rigid(layout.Spacer{Height: logical(theme.Space2)}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return row(gtx, theme.Space2,
					func(gtx layout.Context) layout.Dimensions {
						return s.control(gtx, p, button{click: &b.folderCopy, label: "Copy path", variant: secondary})
					},
					func(gtx layout.Context) layout.Dimensions {
						return s.control(gtx, p, button{click: &b.folderStatus, label: "Status details", variant: quiet})
					},
				)
			}),
		)
	})
	size := dims.Size.Add(image.Pt(2*pad, 2*pad))
	x := min(0, anchor.X-size.X)
	y := anchor.Y + chrome.Dp(gtx, theme.Space1)
	macro := op.Record(gtx.Ops)
	off := op.Offset(image.Pt(x, y)).Push(gtx.Ops)
	chrome.PaintCard(gtx, name, image.Rectangle{Max: size}, chrome.Dp(gtx, theme.RadiusCard))
	chrome.Place(gtx, image.Pt(pad, pad), call)
	off.Pop()
	op.Defer(gtx.Ops, macro.Stop())
}

func bandTooltip(it bandItem) string {
	if it.id == bandFolder && strings.HasPrefix(it.detail, "folder ") {
		return strings.TrimPrefix(it.detail, "folder ")
	}
	if it.id == bandMark && it.count != "" {
		return messages.BandMarkTooltip(it.count, it.label)
	}
	return it.label
}

func bandItemDescription(it bandItem) string {
	if (it.id == bandMark || it.id == bandStatus) && it.count != "" {
		return messages.StatusMark{Variant: it.candy.String(), Word: it.count}.Description(bandNames[it.id])
	}
	return bandNames[it.id]
}

func statusWordStyle(p theme.Palette, c CandyState) chrome.TextStyle {
	ink := p.Dim
	switch c {
	case CandyHairlineCrack:
		ink = p.WarningText
	case CandyStampedClean:
		ink = p.AddedText
	case CandyIntact:
	}
	return chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeSmall, Leading: theme.LeadingTight, Tracking: theme.TrackingBody, Color: ink, MaxLines: 1}
}

func (b *band) itemContent(gtx layout.Context, shaper *text.Shaper, name theme.Name, it bandItem) layout.Dimensions {
	p := name.Palette()
	switch it.id {
	case bandMark:
		return drawMark(gtx, shaper, name, Mark{Size: markBandSize, State: it.candy, Decorative: true}, &b.marks[it.candy])
	case bandStatus:
		st := statusWordStyle(p, it.candy)
		if it.display == "Status" {
			st.Size = theme.SizeCaption
		}
		return chrome.PaintText(gtx, shaper, st, cmp.Or(it.display, it.count))
	case bandModel, bandEffort, bandApproval, bandSandbox, bandFolder, bandQueue, bandContext:
	}
	icon := chrome.TextStyle{Face: platform.IconFace, Weight: theme.WeightText, Size: theme.SizeBody, Leading: theme.LeadingTight, Color: p.Dim, MaxLines: 1}
	count := chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeSmall, Leading: theme.LeadingTight, Tracking: theme.TrackingBody, Color: p.Dim, MaxLines: 1}
	if it.id == bandEffort && it.count != "" {
		return autoEffortContent(gtx, shaper, it, icon, count)
	}
	if it.glyph == "" {
		return chrome.PaintText(gtx, shaper, count, it.count)
	}
	parts := []layout.Widget{func(gtx layout.Context) layout.Dimensions { return chrome.PaintText(gtx, shaper, icon, it.glyph) }}
	if it.count != "" {
		parts = append(parts, func(gtx layout.Context) layout.Dimensions { return chrome.PaintText(gtx, shaper, count, it.count) })
	}
	return row(gtx, theme.Space1, parts...)
}

func autoEffortContent(gtx layout.Context, shaper *text.Shaper, it bandItem, icon, count chrome.TextStyle) layout.Dimensions {
	return row(gtx, theme.Space1, func(gtx layout.Context) layout.Dimensions {
		width := gtx.Sp(unit.Sp(icon.Size))
		gtx.Constraints.Min.X = min(width, gtx.Constraints.Max.X)
		if it.glyph == "" {
			return layout.Dimensions{Size: gtx.Constraints.Min}
		}
		return chrome.PaintText(gtx, shaper, icon, it.glyph)
	}, func(gtx layout.Context) layout.Dimensions {
		_, budget := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
			return chrome.PaintText(gtx, shaper, count, "auto · medium")
		})
		gtx.Constraints.Min.X = budget.Size.X
		return chrome.PaintText(gtx, shaper, count, it.count)
	})
}
