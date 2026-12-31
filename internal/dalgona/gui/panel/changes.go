//go:build gui

package panel

import (
	"fmt"
	"image"
	"strconv"
	"strings"

	"github.com/gosuda/dalgona/internal/dalgona/gui/form"

	"gioui.org/io/key"
	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	changesEmptyText        = "No changed files in this thread yet."
	changesFilterEmptyText  = "Clear the filter to see all changed files: none match."
	changesFilterLabel      = "Filter changed files"
	changesFilterHint       = "Filter files…"
	changesDiffNotShownText = "Diff not shown."
	changesDiffEmptyText    = "No line changes reported."
	changesMissingText      = "This change is no longer available."
)

var changesFilterPolicy = textinput.Policy{
	Lines: textinput.SingleLine,
	Limit: textinput.Limit{Unit: textinput.Bytes, Max: lineLimit},
}

type Changes struct {
	frame Frame
	panel changesPanel
	open  bool
	out   []state.Intent
}

func NewChanges() *Changes {
	return &Changes{}
}

func (c *Changes) Opened(r shell.Route) {
	c.panel.release(&c.out)
	c.frame.Reset()
	c.open = true
	c.panel.open(r)
}

func (c *Changes) Layout(gtx layout.Context, env shell.Env) layout.Dimensions {
	s := &scene{env: env, frame: &c.frame, out: &c.out}
	s.close = func() { c.close(s) }
	c.flush(env)
	if !c.open {
		return layout.Dimensions{}
	}
	dims := c.panel.layout(gtx, s)
	c.flush(env)
	return dims
}

func (c *Changes) TextInputFocused(gtx layout.Context) bool {
	return c.open && c.panel.textInputFocused(gtx)
}

func (c *Changes) flush(env shell.Env) {
	for _, i := range c.out {
		env.Submit(i)
	}
	c.out = c.out[:0]
}

func (c *Changes) close(s *scene) {
	c.panel.release(&c.out)
	c.open = false
	c.flush(s.env)
	s.env.Close()
}

type changesPanel struct {
	thread          state.ThreadKey
	filter          form.Field
	selected        int
	chosen          changeKey
	split           bool
	detail          bool
	targetTurn      string
	targetPath      string
	targetPending   bool
	pageRequested   *state.ThreadView
	pendingRowFocus bool
	restoreTries    int
	prevBtn         form.Control
	nextBtn         form.Control
	unifiedBtn      form.Control
	splitBtn        form.Control
	blameBtn        form.Control
	callersBtn      form.Control
	quoteBtn        form.Control
	backBtn         form.Control
	fileClicks      []*fileRowControl
	asked           map[state.ContentKey]bool
}

type fileRowControl struct {
	form.Control
	key changeKey
}

func (c *changesPanel) open(r shell.Route) {
	c.pageRequested = nil
	c.thread = r.Thread
	c.selected, c.chosen = 0, changeKey{}
	c.pendingRowFocus = false
	c.restoreTries = 0
	c.asked = map[state.ContentKey]bool{}
	c.filter = form.Field{ID: "changes-filter", Label: changesFilterLabel, Placeholder: changesFilterHint, Policy: changesFilterPolicy}
	c.detail = r.Turn != "" || r.Context != ""
	c.targetTurn, c.targetPath, c.targetPending = r.Turn, r.Context, c.detail
}

func (c *changesPanel) release(*[]state.Intent) {
	c.clearTarget()
	c.detail = false
	c.asked = nil
}

func (c *changesPanel) clearTarget() {
	c.pageRequested = nil
	c.targetPending = false
	c.targetTurn = ""
	c.targetPath = ""
}

func (c *changesPanel) resolveTarget(tv *state.ThreadView, all []fileDiffEntry, loading bool, out *[]state.Intent) {
	if !c.targetPending {
		return
	}
	if idx := indexChangeTarget(all, c.targetTurn, c.targetPath); idx >= 0 {
		c.chosen = all[idx].key
		c.clearTarget()
		return
	}
	if tv == nil || loading {
		return
	}
	if !tv.HistoryComplete {
		c.requestOlder(tv, out)
		return
	}
	c.clearTarget()
	c.detail = false
}

func (c *changesPanel) requestOlder(tv *state.ThreadView, out *[]state.Intent) {
	if !tv.Live || tv.LoadingOlder || tv.OlderErr != nil || c.pageRequested == tv {
		return
	}
	c.pageRequested = tv
	*out = append(*out, state.LoadOlder{Thread: c.thread})
}

func (c *changesPanel) textInputFocused(gtx layout.Context) bool { return c.filter.Focused(gtx) }

func (c *changesPanel) layout(gtx layout.Context, s *scene) layout.Dimensions {
	if s.env.Docked && s.env.Thread != (state.ThreadKey{}) && s.env.Thread != c.thread {
		c.open(shell.Route{Panel: "changes", Thread: s.env.Thread})
	}
	if c.thread.Thread == "" {
		return noThread(gtx, s, "changes")
	}
	c.filter.Update(gtx, s.frame.RequestDismiss)
	tv, _ := s.env.View.Thread(c.thread)
	all, loading, readErr := c.collectChanges(tv, s.out)
	c.resolveTarget(tv, all, loading, s.out)
	filtered := filterFileDiffs(all, strings.TrimSpace(c.filter.Text()))
	c.resolveSelection(filtered, loading)
	c.handleControls(gtx, s, filtered)
	rowsWidgets := c.buildBody(s, all, filtered, loading, readErr)
	n, row := rows(rowsWidgets)
	var actions []layout.Widget
	if _, ok := c.activeChange(filtered); ok && !c.targetPending {
		actions = append(actions,
			func(gtx layout.Context) layout.Dimensions {
				c.blameBtn.Disabled = s.env.Open == nil
				return c.blameBtn.Button(gtx, s.frame.Focusable, s.env, "Blame", chrome.ButtonQuiet)
			},
			func(gtx layout.Context) layout.Dimensions {
				c.callersBtn.Disabled = s.env.Open == nil
				return c.callersBtn.Button(gtx, s.frame.Focusable, s.env, "Callers", chrome.ButtonQuiet)
			},
			func(gtx layout.Context) layout.Dimensions {
				c.quoteBtn.Disabled = s.env.Quote == nil
				return c.quoteBtn.Button(gtx, s.frame.Focusable, s.env, "Quote", chrome.ButtonSecondary)
			},
		)
	}
	dims := s.show(gtx, Content{
		Title:   titles["changes"],
		Context: ThreadContext(s.env.View, c.thread),
		Rows:    n,
		Row:     row,
		Actions: actions,
		Wide:    true,
	})
	c.restoreRowFocus(gtx, s, filtered)
	return dims
}

func selectedChange(files []fileDiffEntry, key changeKey) int {
	for i := range files {
		if files[i].key == key {
			return i
		}
	}
	return -1
}

func (c *changesPanel) resolveSelection(files []fileDiffEntry, loading bool) {
	idx := selectedChange(files, c.chosen)
	if idx < 0 && len(files) > 0 && !c.detail {
		idx = 0
		if c.chosen == (changeKey{}) && !loading {
			c.chosen = files[idx].key
		}
	}
	c.selected = idx
}

func (c *changesPanel) activeChange(files []fileDiffEntry) (fileDiffEntry, bool) {
	if c.selected < 0 || c.selected >= len(files) {
		return fileDiffEntry{}, false
	}
	active := files[c.selected]
	if !c.detail || active.key == c.chosen {
		return active, true
	}
	return fileDiffEntry{}, false
}

func (c *changesPanel) syncFileControls(files []fileDiffEntry) {
	if len(c.fileClicks) != len(files) {
		c.fileClicks = make([]*fileRowControl, len(files))
	}
	for i := range files {
		if c.fileClicks[i] == nil || c.fileClicks[i].key != files[i].key {
			c.fileClicks[i] = &fileRowControl{key: files[i].key}
		}
	}
}

func (c *changesPanel) selectFile(files []fileDiffEntry, index int) {
	c.selected, c.chosen = index, files[index].key
}

func (c *changesPanel) exitDetail(filtered []fileDiffEntry) {
	c.detail = false
	c.clearTarget()
	if c.selected < 0 && len(filtered) > 0 {
		c.selected = 0
	}
	c.pendingRowFocus = true
	c.restoreTries = 0
}

func (c *changesPanel) restoreRowFocus(gtx layout.Context, s *scene, filtered []fileDiffEntry) {
	if !c.pendingRowFocus || c.detail {
		return
	}
	if len(filtered) > 1 && len(c.fileClicks) == len(filtered) && c.selected >= 0 && c.selected < len(filtered) {
		tag := c.fileClicks[c.selected].Tag()
		s.frame.Focus(gtx, tag)
		if _, ok := s.frame.rowOf(tag); ok {
			c.pendingRowFocus = false
			c.restoreTries = 0
			return
		}
		c.restoreTries++
		if c.restoreTries < 3 {
			return
		}
	}
	c.pendingRowFocus = false
	c.restoreTries = 0
	s.frame.Focus(gtx, c.filter.Ensure().Tag())
}

func (c *changesPanel) handleControls(gtx layout.Context, s *scene, filtered []fileDiffEntry) {
	if c.detail && c.backBtn.Clicked(gtx) {
		c.exitDetail(filtered)
	}
	if c.targetPending {
		return
	}
	if c.unifiedBtn.Clicked(gtx) {
		c.split = false
	}
	if c.splitBtn.Clicked(gtx) {
		c.split = true
	}
	c.handleFileNav(gtx, s, filtered)
	c.handleActions(gtx, s, filtered)
}

func (c *changesPanel) handleActions(gtx layout.Context, s *scene, filtered []fileDiffEntry) {
	blame := c.blameBtn.Clicked(gtx)
	callers := c.callersBtn.Clicked(gtx)
	quote := c.quoteBtn.Clicked(gtx)
	active, ok := c.activeChange(filtered)
	if !ok {
		return
	}
	if blame && s.env.Open != nil {
		s.env.Open(shell.Route{Panel: "blame", Thread: c.thread, Context: active.path})
	}
	if callers && s.env.Open != nil {
		s.env.Open(shell.Route{Panel: "flow", Thread: c.thread, Context: active.path})
	}
	if quote && s.env.Quote != nil {
		s.env.Quote(formatDiffQuote(active))
	}
}

func (c *changesPanel) handleFileNav(gtx layout.Context, s *scene, files []fileDiffEntry) {
	if len(files) > 1 {
		if c.prevBtn.Clicked(gtx) {
			c.stepSelection(-1, files)
			gtx.Execute(key.FocusCmd{Tag: c.prevBtn.Tag()})
		}
		if c.nextBtn.Clicked(gtx) {
			c.stepSelection(1, files)
			gtx.Execute(key.FocusCmd{Tag: c.nextBtn.Tag()})
		}
		c.pollArrows(gtx, s, files)
	}
	if c.detail || len(files) <= 1 {
		return
	}
	c.syncFileControls(files)
	for i := range files {
		if !c.fileClicks[i].Clicked(gtx) {
			continue
		}
		c.selectFile(files, i)
		c.detail = true
		gtx.Execute(key.FocusCmd{Tag: c.backBtn.Tag()})
		break
	}
}

func (c *changesPanel) stepSelection(delta int, files []fileDiffEntry) {
	if len(files) == 0 {
		return
	}
	if c.selected < 0 || c.selected >= len(files) {
		if delta < 0 {
			c.selectFile(files, len(files)-1)
		} else {
			c.selectFile(files, 0)
		}
		return
	}
	c.selectFile(files, (c.selected+delta+len(files))%len(files))
}

func (c *changesPanel) canPollArrows(gtx layout.Context, s *scene) bool {
	if c.textInputFocused(gtx) || s.env.TextInputFocused {
		return false
	}
	if !s.env.Docked {
		return true
	}
	return !s.env.Modal && s.frame.hasFocus(gtx)
}

func arrowKeyDelta(ev any) (int, bool) {
	k, ok := ev.(key.Event)
	if !ok || k.State != key.Press {
		return 0, false
	}
	if k.Name == key.NameLeftArrow {
		return -1, true
	}
	return 1, true
}

func (c *changesPanel) pollArrows(gtx layout.Context, s *scene, files []fileDiffEntry) {
	if !c.canPollArrows(gtx, s) {
		return
	}
	for {
		ev, ok := gtx.Event(
			key.Filter{Name: key.NameLeftArrow},
			key.Filter{Name: key.NameRightArrow},
		)
		if !ok {
			return
		}
		if delta, ok := arrowKeyDelta(ev); ok {
			c.stepSelection(delta, files)
		}
	}
}

func (c *changesPanel) buildBody(s *scene, all, filtered []fileDiffEntry, loading bool, readErr error) []layout.Widget {
	if readErr != nil {
		return c.bodyError(s, readErr)
	}
	if c.targetPending {
		return []layout.Widget{c.backWidget(s), s.note("Loading file changes…")}
	}
	if c.detail {
		_, exact := c.activeChange(filtered)
		present := exact || selectedChange(all, c.chosen) >= 0
		if !present {
			if loading {
				return []layout.Widget{c.backWidget(s), s.note("Loading file changes…")}
			}
			return []layout.Widget{c.backWidget(s), c.missingChange(s)}
		}
		return c.bodyDetail(s, filtered)
	}
	if len(all) == 0 {
		return c.bodyEmpty(s, loading)
	}
	return c.bodyList(s, filtered)
}

func (c *changesPanel) backWidget(s *scene) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		return c.backBtn.Button(gtx, s.frame.Focusable, s.env, "Back", chrome.ButtonQuiet)
	}
}

func (c *changesPanel) bodyError(s *scene, readErr error) []layout.Widget {
	out := []layout.Widget{s.alert(messages.PanelFileChangesFailed(readErr.Error()))}
	if c.detail {
		out = append([]layout.Widget{c.backWidget(s)}, out...)
	}
	return out
}

func (c *changesPanel) bodyEmpty(s *scene, loading bool) []layout.Widget {
	text := changesEmptyText
	if loading || c.targetPending {
		text = "Loading file changes…"
	}
	out := []layout.Widget{s.note(text)}
	if c.detail {
		out = append([]layout.Widget{c.backWidget(s)}, out...)
	}
	return out
}

func (c *changesPanel) bodyDetail(s *scene, filtered []fileDiffEntry) []layout.Widget {
	out := []layout.Widget{
		c.backWidget(s),
		func(gtx layout.Context) layout.Dimensions { return c.layoutToolbar(gtx, s, len(filtered)) },
	}
	if c.selected < 0 || c.selected >= len(filtered) || filtered[c.selected].key != c.chosen {
		return append(out, s.note(changesFilterEmptyText))
	}
	active := filtered[c.selected]
	out = append(out, func(gtx layout.Context) layout.Dimensions { return c.layoutDiffCard(gtx, s, active) })
	return out
}

func (c *changesPanel) missingChange(s *scene) layout.Widget {
	note := s.note(changesMissingText)
	return func(gtx layout.Context) layout.Dimensions {
		dims := note(gtx)
		if access.Enabled(gtx) {
			access.Add(gtx, image.Rectangle{Max: dims.Size}, platform.SemanticNode{
				ID:   "changes-unavailable",
				Role: platform.RoleStatus,
				Name: changesMissingText,
			}, access.Actions{})
		}
		return dims
	}
}

func (c *changesPanel) bodyList(s *scene, filtered []fileDiffEntry) []layout.Widget {
	out := []layout.Widget{
		func(gtx layout.Context) layout.Dimensions { return c.filter.Layout(gtx, s.frame.Focusable, s.env) },
		func(gtx layout.Context) layout.Dimensions { return c.layoutToolbar(gtx, s, len(filtered)) },
	}
	if len(filtered) == 0 {
		return append(out, s.note(changesFilterEmptyText))
	}
	if len(filtered) > 1 {
		out = append(out, func(gtx layout.Context) layout.Dimensions { return c.layoutFileList(gtx, s, filtered) })
	}
	active, ok := c.activeChange(filtered)
	if !ok {
		return out
	}
	out = append(out, func(gtx layout.Context) layout.Dimensions { return c.layoutDiffCard(gtx, s, active) })
	return out
}

func (c *changesPanel) layoutToolbar(gtx layout.Context, s *scene, count int) layout.Dimensions {
	p := s.env.Theme.Palette()
	indexText := "0/0"
	if count > 0 && c.selected >= 0 {
		indexText = fmt.Sprintf("%d/%d", c.selected+1, count)
	}
	unifiedKind, splitKind := chrome.ButtonSecondary, chrome.ButtonQuiet
	if c.split {
		unifiedKind, splitKind = chrome.ButtonQuiet, chrome.ButtonSecondary
	}
	c.prevBtn.Disabled = count <= 1
	c.nextBtn.Disabled = count <= 1
	widgets := []layout.Widget{
		func(gtx layout.Context) layout.Dimensions {
			return c.prevBtn.Button(gtx, s.frame.Focusable, s.env, "Prev", chrome.ButtonQuiet)
		},
		func(gtx layout.Context) layout.Dimensions {
			st := codeText(p)
			st.Color = p.Dim
			st.MaxLines = 1
			inner := gtx
			inner.Constraints.Min = image.Point{}
			call, dims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
				return chrome.PaintText(gtx, s.env.Shaper, st, indexText)
			})
			h := max(dims.Size.Y, chrome.Dp(gtx, theme.ControlHeight))
			chrome.Place(gtx, image.Pt(0, (h-dims.Size.Y)/2), call)
			return layout.Dimensions{Size: image.Pt(dims.Size.X, h)}
		},
		func(gtx layout.Context) layout.Dimensions {
			return c.nextBtn.Button(gtx, s.frame.Focusable, s.env, "Next", chrome.ButtonQuiet)
		},
		func(gtx layout.Context) layout.Dimensions {
			return c.unifiedBtn.Button(gtx, s.frame.Focusable, s.env, "Unified", unifiedKind)
		},
		func(gtx layout.Context) layout.Dimensions {
			return c.splitBtn.Button(gtx, s.frame.Focusable, s.env, "Split", splitKind)
		},
	}
	return form.Flow(gtx, theme.Space3, widgets...)
}

func (c *changesPanel) layoutFileList(gtx layout.Context, s *scene, files []fileDiffEntry) layout.Dimensions {
	children := make([]layout.FlexChild, 0, len(files))
	for i, entry := range files {
		idx, item := i, entry
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return c.layoutFileRow(gtx, s, idx, item)
		}))
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

func (c *changesPanel) layoutFileRow(gtx layout.Context, s *scene, idx int, item fileDiffEntry) layout.Dimensions {
	return c.fileClicks[idx].Item(gtx, s.frame.Focusable, s.env, form.Option{
		ID:          platform.NodeID(access.Path("changes-file", strconv.Itoa(idx))),
		Label:       textinput.ApprovalText(item.path),
		Description: textinput.ApprovalText(fileSummaryText(item)),
		Selected:    idx == c.selected,
		Content: func(gtx layout.Context) layout.Dimensions {
			return layoutFileSummaryRow(gtx, s, s.env.Theme.Palette(), item, false)
		},
	})
}

func layoutFileSummaryRow(gtx layout.Context, s *scene, p theme.Palette, item fileDiffEntry, strong bool) layout.Dimensions {
	pathStyle := codeText(p)
	pathStyle.MaxLines = 1
	if strong {
		pathStyle.Weight = theme.WeightControl
	}
	children := []layout.FlexChild{
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return chrome.DrawText(gtx, s.env.Shaper, pathStyle, textinput.ApprovalText(item.path))
		}),
		layout.Rigid(layout.Spacer{Width: dpUnit(theme.Space2)}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return drawChangeCounts(gtx, s, p, item)
		}),
	}
	return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx, children...)
}

func drawChangeCounts(gtx layout.Context, s *scene, p theme.Palette, item fileDiffEntry) layout.Dimensions {
	kindStyle := chrome.TextStyle{
		Face: platform.TitleFace, Weight: theme.WeightText, Size: theme.SizeCaption,
		Leading: theme.LeadingTight, Tracking: theme.TrackingCaption, Color: p.Dim, MaxLines: 1,
	}
	children := []layout.FlexChild{
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return chrome.PaintText(gtx, s.env.Shaper, kindStyle, textinput.ApprovalText(changeKindLabel(item.kind)))
		}),
	}
	if item.counted {
		addSt := chrome.TextStyle{Face: platform.CodeFace, Weight: theme.WeightStrong, Size: theme.SizeCaption, Leading: theme.LeadingTight, Color: p.AddedText, MaxLines: 1}
		delSt := chrome.TextStyle{Face: platform.CodeFace, Weight: theme.WeightText, Size: theme.SizeCaption, Leading: theme.LeadingTight, Color: p.FailedText, MaxLines: 1}
		children = append(children,
			layout.Rigid(layout.Spacer{Width: dpUnit(theme.Space2)}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return chrome.PaintText(gtx, s.env.Shaper, addSt, "+"+strconv.Itoa(item.additions))
			}),
			layout.Rigid(layout.Spacer{Width: dpUnit(theme.Space1)}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return chrome.PaintText(gtx, s.env.Shaper, delSt, "−"+strconv.Itoa(item.deletions))
			}),
		)
	}
	return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx, children...)
}

func (c *changesPanel) layoutDiffCard(gtx layout.Context, s *scene, item fileDiffEntry) layout.Dimensions {
	p := s.env.Theme.Palette()
	children := []layout.FlexChild{
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layoutFileSummaryRow(gtx, s, p, item, true)
		}),
	}
	if item.astSummary != nil {
		children = append(children,
			layout.Rigid(layout.Spacer{Height: dpUnit(theme.Space1)}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return chrome.DrawText(gtx, s.env.Shaper, noteText(p), formatChangesASTHeader(item.astSummary))
			}),
		)
	}
	children = append(children,
		layout.Rigid(layout.Spacer{Height: dpUnit(theme.Space2)}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return c.layoutDiffBox(gtx, s, p, item)
		}),
	)
	dims := layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
	if access.Enabled(gtx) {
		access.Add(gtx, image.Rectangle{Max: dims.Size}, platform.SemanticNode{
			ID:          "changes-preview",
			Role:        platform.RoleCode,
			Name:        textinput.ApprovalText(item.path),
			Description: textinput.ApprovalText(fileSummaryText(item)),
			Value:       changesPreviewValue(item),
		}, access.Actions{})
	}
	return dims
}

func changesPreviewValue(item fileDiffEntry) string {
	if item.omitted {
		return changesDiffNotShownText
	}
	if strings.TrimSpace(item.diff) == "" {
		return changesDiffEmptyText
	}
	return textinput.ApprovalText(item.diff)
}

func changesSymbolChangeLabel(change string) string {
	if change == "signature" {
		return "signature changed"
	}
	return change
}

func pluralCount(n int, singular, plural string) string {
	if n == 1 {
		return "1 " + singular
	}
	return fmt.Sprintf("%d %s", n, plural)
}

func formatChangesASTHeader(sum *rpc.ASTDiffSummary) string {
	parts := []string{"AST"}
	if sum.Language != "" {
		parts = append(parts, sum.Language)
	}
	if len(sum.Symbols) > 0 {
		names := make([]string, 0, min(len(sum.Symbols), 3))
		for i := range min(len(sum.Symbols), 3) {
			names = append(names, changesSymbolChangeLabel(sum.Symbols[i].Change)+" "+sum.Symbols[i].Name)
		}
		symText := strings.Join(names, ", ")
		if len(sum.Symbols) > 3 {
			symText += messages.PanelMoreSymbols(len(sum.Symbols) - 3)
		}
		parts = append(parts, symText)
	}
	if n := len(sum.ImportsAdded) + len(sum.ImportsRemoved); n > 0 {
		parts = append(parts, pluralCount(n, "import edit", "import edits"))
	}
	if len(sum.CallsChanged) > 0 {
		parts = append(parts, pluralCount(len(sum.CallsChanged), "call", "calls"))
	}
	return strings.Join(parts, " · ")
}

func (c *changesPanel) layoutDiffBox(gtx layout.Context, s *scene, p theme.Palette, item fileDiffEntry) layout.Dimensions {
	pad := chrome.Dp(gtx, theme.DiffPadding)
	inner := gtx
	inner.Constraints = layout.Constraints{
		Min: image.Pt(max(0, gtx.Constraints.Max.X-2*pad), 0),
		Max: image.Pt(max(0, gtx.Constraints.Max.X-2*pad), gtx.Constraints.Max.Y),
	}
	call, dims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
		return c.layoutDiffBody(gtx, s, p, item)
	})
	size := image.Pt(gtx.Constraints.Max.X, dims.Size.Y+2*pad)
	box := image.Rectangle{Max: size}
	radius := chrome.Dp(gtx, theme.RadiusControl)
	chrome.FillRRect(gtx, p.Canvas, box, radius)
	chrome.StrokeRRect(gtx, p.Line, box, radius, chrome.Dp(gtx, theme.BorderWidth))
	chrome.Place(gtx, image.Pt(pad, pad), call)
	return layout.Dimensions{Size: size}
}

func (c *changesPanel) layoutDiffBody(gtx layout.Context, s *scene, p theme.Palette, item fileDiffEntry) layout.Dimensions {
	if item.omitted {
		return chrome.DrawText(gtx, s.env.Shaper, noteText(p), changesDiffNotShownText)
	}
	lines := parseUnifiedLines(item.diff)
	if len(lines) == 0 {
		return chrome.DrawText(gtx, s.env.Shaper, noteText(p), changesDiffEmptyText)
	}
	if c.split {
		return layoutSplitDiff(gtx, s, p, buildSplitPairs(lines))
	}
	return layoutUnifiedDiff(gtx, s, p, lines)
}

func layoutUnifiedDiff(gtx layout.Context, s *scene, p theme.Palette, lines []parsedDiffLine) layout.Dimensions {
	children := make([]layout.FlexChild, 0, len(lines))
	for _, line := range lines {
		ln := line
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return drawUnifiedLine(gtx, s, p, ln)
		}))
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

func drawUnifiedLine(gtx layout.Context, s *scene, p theme.Palette, ln parsedDiffLine) layout.Dimensions {
	if ln.kind == diffHunk || ln.kind == diffMeta {
		st := codeText(p)
		st.Size = theme.SizeCaption
		st.Color = p.Dim
		if ln.kind == diffHunk {
			st.Weight, st.Color = theme.WeightControl, p.AccentText
		}
		return layout.Inset{Top: dpUnit(theme.Space1), Bottom: dpUnit(theme.Space1)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return chrome.DrawText(gtx, s.env.Shaper, st, ln.text)
		})
	}
	numW := chrome.Dp(gtx, theme.DiffNumberWidth)
	signW := chrome.Dp(gtx, theme.DiffSignWidth)
	return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Start}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return drawLineNumber(gtx, s, p, ln.old, numW) }),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return drawLineNumber(gtx, s, p, ln.new, numW) }),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return drawDiffSign(gtx, s, p, ln.kind, signW) }),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return drawDiffCode(gtx, s, p, ln.kind, ln.text) }),
	)
}

func layoutSplitDiff(gtx layout.Context, s *scene, p theme.Palette, pairs []splitDiffPair) layout.Dimensions {
	children := make([]layout.FlexChild, 0, len(pairs))
	for _, pair := range pairs {
		pr := pair
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return drawSplitPair(gtx, s, p, pr)
		}))
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

func drawSplitPair(gtx layout.Context, s *scene, p theme.Palette, pr splitDiffPair) layout.Dimensions {
	if pr.hunk || pr.meta {
		kind := diffMeta
		if pr.hunk {
			kind = diffHunk
		}
		return drawUnifiedLine(gtx, s, p, parsedDiffLine{kind: kind, text: pr.text})
	}
	border := chrome.Dp(gtx, theme.BorderWidth)
	gap := chrome.Dp(gtx, theme.Space1)
	paneW := max(0, (gtx.Constraints.Max.X-border-2*gap)/2)
	leftGtx := gtx
	leftGtx.Constraints = layout.Constraints{Min: image.Pt(paneW, 0), Max: image.Pt(paneW, gtx.Constraints.Max.Y)}
	rightGtx := leftGtx
	leftCall, leftDims := chrome.Record(leftGtx, func(gtx layout.Context) layout.Dimensions {
		return drawSplitHalf(gtx, s, p, pr.left, true)
	})
	rightCall, rightDims := chrome.Record(rightGtx, func(gtx layout.Context) layout.Dimensions {
		return drawSplitHalf(gtx, s, p, pr.right, false)
	})
	h := max(leftDims.Size.Y, rightDims.Size.Y)
	chrome.Place(gtx, image.Point{}, leftCall)
	chrome.FillRect(gtx, p.Line, image.Rect(paneW+gap, 0, paneW+gap+border, h))
	chrome.Place(gtx, image.Pt(paneW+2*gap+border, 0), rightCall)
	return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, h)}
}

func drawSplitHalf(gtx layout.Context, s *scene, p theme.Palette, ln *parsedDiffLine, useOld bool) layout.Dimensions {
	if ln == nil {
		return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, chrome.Dp(gtx, theme.DiffLineHeight))}
	}
	num := ln.new
	if useOld {
		num = ln.old
	}
	numW := chrome.Dp(gtx, theme.DiffNumberWidth)
	signW := chrome.Dp(gtx, theme.DiffSignWidth)
	return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Start}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return drawLineNumber(gtx, s, p, num, numW) }),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return drawDiffSign(gtx, s, p, ln.kind, signW) }),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return drawDiffCode(gtx, s, p, ln.kind, ln.text) }),
	)
}

func drawLineNumber(gtx layout.Context, s *scene, p theme.Palette, num, width int) layout.Dimensions {
	st := codeText(p)
	st.Size, st.Color, st.MaxLines = theme.SizeCaption, p.Dim, 1
	h := chrome.Dp(gtx, theme.DiffLineHeight)
	if num <= 0 {
		return layout.Dimensions{Size: image.Pt(width, h)}
	}
	inner := gtx
	inner.Constraints = layout.Constraints{Max: image.Pt(width, gtx.Constraints.Max.Y)}
	call, dims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
		return chrome.PaintText(gtx, s.env.Shaper, st, strconv.Itoa(num))
	})
	rowH := max(dims.Size.Y, h)
	padRight := chrome.Dp(gtx, theme.Space1)
	x := max(0, width-dims.Size.X-padRight)
	chrome.Place(gtx, image.Pt(x, (rowH-dims.Size.Y)/2), call)
	return layout.Dimensions{Size: image.Pt(width, rowH)}
}

func drawDiffSign(gtx layout.Context, s *scene, p theme.Palette, kind diffLineKind, width int) layout.Dimensions {
	sign, col, weight := " ", p.Dim, theme.WeightText
	switch kind {
	case diffAdd:
		sign, col, weight = "+", p.AddedText, theme.WeightStrong
	case diffDelete:
		sign, col = "−", p.FailedText
	case diffContext, diffHunk, diffMeta:
	}
	st := codeText(p)
	st.Size, st.Color, st.Weight, st.MaxLines = theme.SizeCaption, col, weight, 1
	inner := gtx
	inner.Constraints = layout.Constraints{Max: image.Pt(width, gtx.Constraints.Max.Y)}
	call, dims := chrome.Record(inner, func(gtx layout.Context) layout.Dimensions {
		return chrome.PaintText(gtx, s.env.Shaper, st, sign)
	})
	rowH := max(dims.Size.Y, chrome.Dp(gtx, theme.DiffLineHeight))
	chrome.Place(gtx, image.Pt(max(0, (width-dims.Size.X)/2), (rowH-dims.Size.Y)/2), call)
	return layout.Dimensions{Size: image.Pt(width, rowH)}
}

func drawDiffCode(gtx layout.Context, s *scene, p theme.Palette, kind diffLineKind, text string) layout.Dimensions {
	col := p.Text
	switch kind {
	case diffAdd:
		col = p.AddedText
	case diffDelete:
		col = p.FailedText
	case diffContext, diffHunk, diffMeta:
	}
	st := codeText(p)
	st.Size, st.Color = theme.SizeCaption, col
	call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
		return chrome.DrawText(gtx, s.env.Shaper, st, strings.ReplaceAll(text, "\t", "    "))
	})
	rowH := max(dims.Size.Y, chrome.Dp(gtx, theme.DiffLineHeight))
	chrome.Place(gtx, image.Pt(0, (rowH-dims.Size.Y)/2), call)
	return layout.Dimensions{Size: image.Pt(dims.Size.X, rowH)}
}

func formatDiffQuote(entry fileDiffEntry) string {
	body := strings.TrimSuffix(entry.diff, "\n")
	if strings.TrimSpace(body) == "" {
		return fmt.Sprintf("`%s` (%s)", entry.path, fileSummaryText(entry))
	}
	return fmt.Sprintf("`%s`\n```diff\n%s\n```", entry.path, body)
}
