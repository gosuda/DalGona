//go:build gui

package panel

import (
	"strconv"
	"strings"
	"unicode"

	"gioui.org/layout"
	"github.com/charmbracelet/x/ansi"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	blameContextMaxBytes  = 65536
	blameTargetFieldLabel = "File or path:L1-L2"
	blameTargetFieldHint  = "Leave empty for workspace status…"
)

type blameMode uint8

const (
	blameModeStatus blameMode = iota + 1
	blameModeSpans
	blameModeDetail
)

type blamePanel struct {
	thread      state.ThreadKey
	target      form.Field
	activeInput string
	mode        blameMode
	call        pending
	promptCall  pending
	diffCall    pending
	loaded      bool
	readErr     string
	contextErr  string
	quoteErr    string
	statusData  rpc.BlameStatusResult
	queryData   rpc.BlameQueryResult
	spanIdx     int
	candIdx     int
	detailData  rpc.ChangeReadResult
	promptCtx   *rpc.BlameContextReadResult
	diffCtx     *rpc.BlameContextReadResult
	refreshBtn  form.Control
	statusBtn   form.Control
	backBtn     form.Control
	prevCandBtn form.Control
	nextCandBtn form.Control
	promptBtn   form.Control
	diffBtn     form.Control
	quoteBtn    form.Control
	spanClicks  []form.Control
}

func (b *blamePanel) open(r shell.Route) {
	*b = blamePanel{
		thread: r.Thread,
		mode:   blameModeStatus,
		target: form.Field{Label: blameTargetFieldLabel, Placeholder: blameTargetFieldHint, Policy: linePolicy},
	}
	initial := strings.TrimSpace(r.Context)
	if initial != "" && initial != "status" {
		b.target.Set(initial)
		b.mode = blameModeSpans
	}
}

func (b *blamePanel) release(out *[]state.Intent) {
	b.call.release(out)
	b.promptCall.release(out)
	b.diffCall.release(out)
}

func (b *blamePanel) textInputFocused(gtx layout.Context) bool {
	return b.target.Focused(gtx)
}

func (b *blamePanel) startTopLoad(s *scene) {
	b.release(s.out)
	b.loaded = false
	b.readErr = ""
	b.contextErr = ""
	b.quoteErr = ""
	b.promptCtx = nil
	b.diffCtx = nil
	b.detailData = rpc.ChangeReadResult{}
	b.spanClicks = nil
	arg := strings.TrimSpace(b.target.Text())
	b.activeInput = arg
	if arg == "" || arg == "status" {
		b.mode = blameModeStatus
		b.queryData = rpc.BlameQueryResult{}
		params := rpc.BlameStatusParams{ThreadID: b.thread.Thread}
		b.call.startCall(s, func(id state.CallID) state.Call {
			return state.BlameStatusCall(id, b.thread.Endpoint, params)
		})
		return
	}
	b.mode = blameModeSpans
	b.statusData = rpc.BlameStatusResult{}
	params, badRange := parseBlameQueryTarget(b.thread.Thread, arg)
	if badRange != "" {
		b.readErr = messages.PanelBlameInvalidRange(sanitizeBlameLine(badRange))
		return
	}
	b.call.startCall(s, func(id state.CallID) state.Call {
		return state.BlameQueryCall(id, b.thread.Endpoint, params)
	})
}

func (b *blamePanel) openReceipt(s *scene, spanIdx, candIdx int) {
	if spanIdx < 0 || spanIdx >= len(b.queryData.Spans) {
		return
	}
	span := b.queryData.Spans[spanIdx]
	if candIdx < 0 || candIdx >= len(span.Attributions) {
		return
	}
	attr := span.Attributions[candIdx]
	b.release(s.out)
	b.mode = blameModeDetail
	b.spanIdx = spanIdx
	b.candIdx = candIdx
	b.loaded = false
	b.readErr = ""
	b.contextErr = ""
	b.quoteErr = ""
	b.detailData = rpc.ChangeReadResult{}
	b.promptCtx = nil
	b.diffCtx = nil
	params := rpc.ChangeReadParams{ApplicationID: attr.ApplicationID}
	b.call.startCall(s, func(id state.CallID) state.Call {
		return state.ChangeReadCall(id, b.thread.Endpoint, params)
	})
}

func (b *blamePanel) backToSpans(s *scene) {
	b.release(s.out)
	b.detailData = rpc.ChangeReadResult{}
	b.promptCtx = nil
	b.diffCtx = nil
	b.readErr = ""
	b.contextErr = ""
	b.quoteErr = ""
	b.mode = blameModeSpans
	b.loaded = b.queryData.Path != "" || len(b.queryData.Spans) > 0
}

func (b *blamePanel) refresh(s *scene) {
	if strings.TrimSpace(b.target.Text()) != b.activeInput || b.mode != blameModeDetail {
		b.startTopLoad(s)
		return
	}
	b.openReceipt(s, b.spanIdx, b.candIdx)
}

func (b *blamePanel) startPromptContext(s *scene) {
	if b.mode != blameModeDetail || !b.loaded || b.detailData.ApplicationID == "" || b.promptCall.running() {
		return
	}
	b.contextErr = ""
	params := rpc.BlameContextReadParams{
		ApplicationID: b.detailData.ApplicationID,
		IncludePrompt: true,
		IncludePlan:   true,
		MaxBytes:      blameContextMaxBytes,
	}
	b.promptCall.startCall(s, func(id state.CallID) state.Call {
		return state.BlameContextReadCall(id, b.thread.Endpoint, params)
	})
}

func (b *blamePanel) startDiffContext(s *scene) {
	if b.mode != blameModeDetail || !b.loaded || b.detailData.ApplicationID == "" || b.diffCall.running() {
		return
	}
	b.contextErr = ""
	params := rpc.BlameContextReadParams{
		ApplicationID: b.detailData.ApplicationID,
		IncludeDiff:   true,
		MaxBytes:      blameContextMaxBytes,
	}
	b.diffCall.startCall(s, func(id state.CallID) state.Call {
		return state.BlameContextReadCall(id, b.thread.Endpoint, params)
	})
}

func (b *blamePanel) settle(s *scene) {
	b.settleMainCall(s)
	b.settlePromptCall(s)
	b.settleDiffCall(s)
}

func (b *blamePanel) settleMainCall(s *scene) {
	v, done := b.call.settle(s)
	if !done {
		return
	}
	switch b.mode {
	case blameModeStatus:
		res, err := decodeCall[rpc.BlameStatusResult](v)
		if err != nil {
			b.readErr = sanitizeBlameLine(err.Error())
			return
		}
		b.loaded, b.statusData = true, res
	case blameModeSpans:
		res, err := decodeCall[rpc.BlameQueryResult](v)
		if err != nil {
			b.readErr = sanitizeBlameLine(err.Error())
			return
		}
		b.loaded, b.queryData = true, res
		b.spanClicks = make([]form.Control, len(res.Spans))
	case blameModeDetail:
		res, err := decodeCall[rpc.ChangeReadResult](v)
		if err != nil {
			b.readErr = sanitizeBlameLine(err.Error())
			return
		}
		b.loaded, b.detailData = true, res
	}
}

func (b *blamePanel) settlePromptCall(s *scene) {
	v, done := b.promptCall.settle(s)
	if !done {
		return
	}
	res, err := decodeCall[rpc.BlameContextReadResult](v)
	if err != nil {
		if b.mode == blameModeDetail && b.loaded {
			b.contextErr = sanitizeBlameLine(err.Error())
		}
		return
	}
	if b.mode == blameModeDetail && b.loaded && res.ApplicationID == b.detailData.ApplicationID {
		b.promptCtx = &res
	}
}

func (b *blamePanel) settleDiffCall(s *scene) {
	v, done := b.diffCall.settle(s)
	if !done {
		return
	}
	res, err := decodeCall[rpc.BlameContextReadResult](v)
	if err != nil {
		if b.mode == blameModeDetail && b.loaded {
			b.contextErr = sanitizeBlameLine(err.Error())
		}
		return
	}
	if b.mode == blameModeDetail && b.loaded && res.ApplicationID == b.detailData.ApplicationID {
		b.diffCtx = &res
	}
}

func (b *blamePanel) layout(gtx layout.Context, s *scene) layout.Dimensions {
	if b.thread.Thread == "" {
		return noThread(gtx, s, "blame")
	}
	if !b.loaded && b.readErr == "" && !b.call.running() {
		b.startTopLoad(s)
	}
	b.settle(s)
	ev := b.target.Update(gtx, s.frame.RequestDismiss)
	b.handleEvents(gtx, s, ev.Submit)
	b.syncBusy()
	content := b.body(s)
	n, row := rows(content)
	actions := []layout.Widget{func(gtx layout.Context) layout.Dimensions {
		return b.refreshBtn.Button(gtx, s.frame.Focusable, s.env, "Refresh", chrome.ButtonSecondary)
	}}
	return s.show(gtx, Content{
		Title:   titles["blame"],
		Context: ThreadContext(s.env.View, b.thread),
		Rows:    n,
		Row:     row,
		Actions: actions,
		Wide:    true,
		Reserve: fieldReserve(gtx),
	})
}

func (b *blamePanel) syncBusy() {
	b.refreshBtn.Busy = ""
	if b.call.running() {
		b.refreshBtn.Busy = "Checking"
	}
	b.promptBtn.Busy = ""
	if b.promptCall.running() {
		b.promptBtn.Busy = "Loading"
	}
	b.diffBtn.Busy = ""
	if b.diffCall.running() {
		b.diffBtn.Busy = "Loading"
	}
}

func (b *blamePanel) handleEvents(gtx layout.Context, s *scene, submit bool) {
	if b.handleTopActions(gtx, s, submit) {
		return
	}
	switch b.mode {
	case blameModeStatus:
	case blameModeSpans:
		b.handleSpanClicks(gtx, s)
	case blameModeDetail:
		b.handleDetailClicks(gtx, s)
	}
}

func (b *blamePanel) handleTopActions(gtx layout.Context, s *scene, submit bool) bool {
	if b.call.running() {
		return false
	}
	if submit {
		b.startTopLoad(s)
		return true
	}
	if b.refreshBtn.Clicked(gtx) {
		b.refresh(s)
		return true
	}
	if b.statusBtn.Clicked(gtx) {
		b.target.Clear()
		b.startTopLoad(s)
		return true
	}
	return false
}

func (b *blamePanel) handleSpanClicks(gtx layout.Context, s *scene) {
	if b.call.running() {
		return
	}
	for i := range min(len(b.spanClicks), len(b.queryData.Spans)) {
		if b.spanClicks[i].Clicked(gtx) && len(b.queryData.Spans[i].Attributions) > 0 {
			b.openReceipt(s, i, 0)
			return
		}
	}
}

func (b *blamePanel) handleDetailClicks(gtx layout.Context, s *scene) {
	if b.backBtn.Clicked(gtx) {
		b.backToSpans(s)
		return
	}
	if b.call.running() || b.handleCandidateClicks(gtx, s) {
		return
	}
	b.handleContextClicks(gtx, s)
}

func (b *blamePanel) handleCandidateClicks(gtx layout.Context, s *scene) bool {
	if b.prevCandBtn.Clicked(gtx) {
		b.openReceipt(s, b.spanIdx, b.candIdx-1)
		return true
	}
	if b.nextCandBtn.Clicked(gtx) {
		b.openReceipt(s, b.spanIdx, b.candIdx+1)
		return true
	}
	return false
}

func (b *blamePanel) handleContextClicks(gtx layout.Context, s *scene) {
	if b.promptBtn.Clicked(gtx) {
		b.startPromptContext(s)
	}
	if b.diffBtn.Clicked(gtx) {
		b.startDiffContext(s)
	}
	if b.quoteBtn.Clicked(gtx) && b.loaded && s.env.Quote != nil {
		b.quoteCurrentReceipt(s)
	}
}

func (b *blamePanel) quoteCurrentReceipt(s *scene) {
	spanLoc := ""
	if b.spanIdx >= 0 && b.spanIdx < len(b.queryData.Spans) {
		sp := b.queryData.Spans[b.spanIdx]
		spanLoc = messages.PanelBlameMentionRange(sp.StartLine, sp.EndLine)
	}
	tool := sanitizeBlameLine(b.detailData.Tool)
	appID := sanitizeBlameLine(b.detailData.ApplicationID)
	quote, ok := messages.PanelInspectBlame(b.rawReceiptPath(), spanLoc, tool, appID)
	if !ok {
		b.quoteErr = messages.PanelBlameQuoteRefused
		return
	}
	b.quoteErr = ""
	s.env.Quote(quote)
	s.close()
}

func (b *blamePanel) rawReceiptPath() string {
	if b.queryData.Path != "" {
		return b.queryData.Path
	}
	if len(b.detailData.Paths) > 0 {
		return b.detailData.Paths[0].Path
	}
	return ""
}

func (b *blamePanel) body(s *scene) []layout.Widget {
	out := []layout.Widget{func(gtx layout.Context) layout.Dimensions {
		return b.target.Layout(gtx, s.frame.Focusable, s.env)
	}}
	if b.mode != blameModeStatus {
		out = append(out, b.navRow(s))
	}
	if b.readErr != "" {
		return append(out, s.alert(messages.PanelBlameFailed(b.readErr)))
	}
	if !b.loaded {
		return append(out, s.note(b.loadingNote()))
	}
	switch b.mode {
	case blameModeStatus:
		return append(out, b.statusWidgets(s)...)
	case blameModeSpans:
		return append(out, b.spansWidgets(s)...)
	case blameModeDetail:
		return append(out, b.detailWidgets(s)...)
	}
	return out
}

func (b *blamePanel) loadingNote() string {
	switch b.mode {
	case blameModeStatus:
		return "Reading workspace provenance status…"
	case blameModeSpans:
		return "Inspecting file attribution spans…"
	case blameModeDetail:
		return "Reading edit receipt…"
	}
	return "Checking…"
}

func (b *blamePanel) navRow(s *scene) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		var buttons []layout.Widget
		if b.mode == blameModeDetail {
			buttons = append(buttons, func(gtx layout.Context) layout.Dimensions {
				return b.backBtn.Button(gtx, s.frame.Focusable, s.env, "Back to spans", chrome.ButtonSecondary)
			})
		}
		b.statusBtn.Disabled = b.call.running()
		buttons = append(buttons, func(gtx layout.Context) layout.Dimensions {
			return b.statusBtn.Button(gtx, s.frame.Focusable, s.env, "Workspace status", chrome.ButtonQuiet)
		})
		return form.Flow(gtx, theme.Space2, buttons...)
	}
}

func (b *blamePanel) statusWidgets(s *scene) []layout.Widget {
	d := b.statusData
	out := []layout.Widget{
		s.legend("Provenance index"),
		s.para(messages.PanelBlameStatusSummary(d.EditCount, d.InstalledApplicationCount, d.ApplicationCount, d.FileCount)),
		s.note(messages.PanelBlameStatusWatermarks(d.ThreadCount, d.DamagedThreadCount, d.AliasCount, d.ExcludedPathCount)),
	}
	if len(d.Threads) == 0 {
		return append(out, s.note("No verified thread journals recorded in this workspace yet."))
	}
	for _, tw := range d.Threads {
		line := messages.PanelBlameThreadWatermark(sanitizeBlameLine(tw.ThreadID), sanitizeBlameLine(tw.Status), tw.VerifiedSeq, tw.HeadSeq)
		out = append(out, s.code(line))
	}
	return out
}

func (b *blamePanel) spansWidgets(s *scene) []layout.Widget {
	d := b.queryData
	header := messages.PanelBlameFileHeader(sanitizeBlameLine(d.Path), d.TotalLines, d.TotalBytes, sanitizeBlameLine(d.CapturePolicy))
	out := []layout.Widget{
		s.code(header),
		s.legend(messages.PanelBlameSpansHeading(len(d.Spans))),
	}
	if len(d.Spans) == 0 {
		return append(out, s.note("No attribution spans recorded for this target."))
	}
	for i := range d.Spans {
		idx := i
		sp := d.Spans[idx]
		var btn *form.Control
		if len(sp.Attributions) > 0 && idx < len(b.spanClicks) {
			btn = &b.spanClicks[idx]
		}
		out = append(out, b.spanRow(s, sp, btn))
	}
	return out
}

func (b *blamePanel) spanRow(s *scene, sp rpc.BlameSpan, inspectBtn *form.Control) layout.Widget {
	loc := messages.PanelBlameSpanRange(sp.StartLine, sp.EndLine, sp.StartByte, sp.EndByte)
	headline := spanAttributionHeadline(sp.Attributions)
	head := messages.PanelBlameSpanLine(loc, sanitizeBlameLine(sp.State), sanitizeBlameLine(sp.Evidence), headline)
	reason := sanitizeBlameLine(sp.Reason)
	return func(gtx layout.Context) layout.Dimensions {
		children := []layout.FlexChild{
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				if reason == "" {
					return s.code(head)(gtx)
				}
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(s.code(head)),
					layout.Rigid(s.note(messages.PanelBlameReason(reason))),
				)
			}),
		}
		if inspectBtn != nil {
			children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return inspectBtn.Button(gtx, s.frame.Focusable, s.env, "Inspect", chrome.ButtonQuiet)
			}))
		}
		return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx, children...)
	}
}

func spanAttributionHeadline(attrs []rpc.BlameAttribution) string {
	if len(attrs) == 0 {
		return "Unattributed"
	}
	primary := attrs[0]
	return messages.PanelBlameAttributionHeadline(
		sanitizeBlameLine(primary.Tool),
		sanitizeBlameLine(primary.ApplicationID),
		len(attrs)-1,
	)
}

func (b *blamePanel) detailWidgets(s *scene) []layout.Widget {
	d := b.detailData
	totalCands := b.currentCandidateCount()
	out := []layout.Widget{
		s.legend(messages.PanelBlameCandidateHeading(b.candIdx+1, max(1, totalCands))),
		s.para(messages.PanelBlameReceiptSummary(
			sanitizeBlameLine(d.Tool),
			sanitizeBlameLine(d.Outcome),
			sanitizeBlameLine(d.CommitState),
			d.Installed,
		)),
		s.code(messages.PanelBlameReceiptIDs(sanitizeBlameLine(d.ApplicationID), sanitizeBlameLine(d.EditID))),
		s.note(messages.PanelBlameReceiptOrigin(
			sanitizeBlameLine(d.Origin.ThreadID),
			sanitizeBlameLine(d.Origin.TurnID),
			sanitizeBlameLine(d.Origin.CallID),
		)),
	}
	if flags := messages.PanelBlameReceiptFlags(
		d.Legacy,
		sanitizeBlameLine(d.Interference),
		sanitizeBlameLine(d.SupersededBy),
		sanitizeBlameLine(d.RestoresApplicationID),
	); flags != "" {
		out = append(out, s.note(flags))
	}
	if totalCands > 1 {
		out = append(out, b.candidateSwitchRow(s, totalCands))
	}
	out = append(out, b.detailPathsWidgets(s, d.Paths)...)
	out = append(out, b.detailActionsRow(s))
	if b.quoteErr != "" {
		out = append(out, s.alert(b.quoteErr))
	}
	if b.contextErr != "" {
		out = append(out, s.alert(messages.PanelBlameContextFailed(b.contextErr)))
	}
	out = append(out, b.promptPlanWidgets(s)...)
	out = append(out, b.diffContextWidgets(s)...)
	return out
}

func (b *blamePanel) currentCandidateCount() int {
	if b.spanIdx < 0 || b.spanIdx >= len(b.queryData.Spans) {
		return 1
	}
	return max(1, len(b.queryData.Spans[b.spanIdx].Attributions))
}

func (b *blamePanel) candidateSwitchRow(s *scene, total int) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		b.prevCandBtn.Disabled = b.candIdx <= 0 || b.call.running()
		b.nextCandBtn.Disabled = b.candIdx+1 >= total || b.call.running()
		return form.Flow(gtx, theme.Space2,
			func(gtx layout.Context) layout.Dimensions {
				return b.prevCandBtn.Button(gtx, s.frame.Focusable, s.env, "Previous candidate", chrome.ButtonQuiet)
			},
			func(gtx layout.Context) layout.Dimensions {
				return b.nextCandBtn.Button(gtx, s.frame.Focusable, s.env, "Next candidate", chrome.ButtonQuiet)
			},
		)
	}
}

func (b *blamePanel) detailPathsWidgets(s *scene, paths []rpc.ChangePathDetail) []layout.Widget {
	out := []layout.Widget{s.legend(messages.PanelBlamePathsHeading(len(paths)))}
	if len(paths) == 0 {
		return append(out, s.note("No path records attached to this receipt."))
	}
	for _, p := range paths {
		row := messages.PanelBlamePathRow(
			sanitizeBlameLine(p.Path),
			sanitizeBlameLine(p.Op),
			sanitizeBlameLine(p.PathState),
			len(p.Splices),
		)
		out = append(out, s.code(row))
	}
	return out
}

func (b *blamePanel) detailActionsRow(s *scene) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		buttons := []layout.Widget{
			func(gtx layout.Context) layout.Dimensions {
				b.promptBtn.Disabled = b.call.running() || b.promptCtx != nil
				return b.promptBtn.Button(gtx, s.frame.Focusable, s.env, "Load prompt and plan", chrome.ButtonSecondary)
			},
			func(gtx layout.Context) layout.Dimensions {
				b.diffBtn.Disabled = b.call.running() || b.diffCtx != nil
				return b.diffBtn.Button(gtx, s.frame.Focusable, s.env, "Load diff", chrome.ButtonSecondary)
			},
		}
		if s.env.Quote != nil {
			buttons = append(buttons, func(gtx layout.Context) layout.Dimensions {
				return b.quoteBtn.Button(gtx, s.frame.Focusable, s.env, "Quote", chrome.ButtonQuiet)
			})
		}
		return form.Flow(gtx, theme.Space2, buttons...)
	}
}

func (b *blamePanel) promptPlanWidgets(s *scene) []layout.Widget {
	if b.promptCtx == nil {
		return nil
	}
	pr := b.promptCtx.PromptRef
	out := []layout.Widget{s.legend(messages.PanelBlamePromptHeading(pr.Truncated))}
	if !pr.Available || strings.TrimSpace(pr.Text) == "" {
		out = append(out, s.note("Prompt text unavailable for this receipt."))
	} else {
		out = append(out, s.para(sanitizeBlameBlock(pr.Text)))
	}
	pl := b.promptCtx.PlanRef
	out = append(out, s.legend(messages.PanelBlamePlanHeading(len(pl.Items), pl.Truncated)))
	if !pl.Available || len(pl.Items) == 0 {
		return append(out, s.note("No plan items recorded for this receipt."))
	}
	for _, it := range pl.Items {
		out = append(out, s.note(messages.PanelBlamePlanItem(sanitizeBlameLine(it.Status), sanitizeBlameLine(it.Text))))
	}
	return out
}

func (b *blamePanel) diffContextWidgets(s *scene) []layout.Widget {
	if b.diffCtx == nil {
		return nil
	}
	diffs := b.diffCtx.Diffs
	out := []layout.Widget{s.legend(messages.PanelBlameDiffsHeading(len(diffs)))}
	if len(diffs) == 0 {
		return append(out, s.note("No diff entries recorded for this receipt."))
	}
	for _, entry := range diffs {
		head := messages.PanelBlameDiffRowHeader(
			sanitizeBlameLine(entry.Path),
			sanitizeBlameLine(entry.Op),
			sanitizeBlameLine(entry.CapturePolicy),
			entry.Truncated,
		)
		out = append(out, s.code(head), b.diffEntryBody(s, entry))
	}
	return out
}

func (b *blamePanel) diffEntryBody(s *scene, entry rpc.BlameDiffEntry) layout.Widget {
	switch {
	case entry.Withheld:
		return s.note("Diff withheld by capture policy.")
	case entry.Unavailable || strings.TrimSpace(entry.Diff) == "":
		return s.note("Diff unavailable for this path.")
	default:
		return s.code(sanitizeBlameBlock(entry.Diff))
	}
}

func parseBlameQueryTarget(threadID, raw string) (rpc.BlameQueryParams, string) {
	path, span, bad := splitBlameTarget(strings.TrimSpace(raw))
	if bad != "" {
		return rpc.BlameQueryParams{}, bad
	}
	params := rpc.BlameQueryParams{
		ThreadID: threadID,
		Path:     path,
	}
	if span[0] > 0 {
		start, end := span[0], span[1]
		params.StartLine, params.EndLine = &start, &end
	}
	return params, ""
}

func splitBlameTarget(raw string) (string, [2]int, string) {
	idx := strings.LastIndexByte(raw, ':')
	if idx <= 0 || (idx == 1 && isWindowsDrivePath(raw)) {
		return raw, [2]int{}, ""
	}
	base := strings.TrimSpace(raw[:idx])
	tail := strings.TrimSpace(raw[idx+1:])
	if tail == "" {
		return base, [2]int{}, ""
	}
	if base == "" {
		return "", [2]int{}, raw
	}
	start, end, ok := parseBlameLineRange(tail)
	if !ok {
		return "", [2]int{}, tail
	}
	return base, [2]int{start, end}, ""
}

func isWindowsDrivePath(raw string) bool {
	if len(raw) < 2 || raw[1] != ':' {
		return false
	}
	ch := raw[0]
	alpha := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')
	return alpha && (len(raw) == 2 || raw[2] == '\\' || raw[2] == '/')
}

func parseBlameLineRange(tail string) (int, int, bool) {
	trimmed := strings.TrimPrefix(strings.TrimPrefix(tail, "L"), "l")
	sep := "-"
	if strings.Contains(trimmed, ",") {
		sep = ","
	}
	left, right, hasSep := strings.Cut(trimmed, sep)
	start, err := strconv.Atoi(left)
	if err != nil || start < 1 {
		return 0, 0, false
	}
	if !hasSep {
		return start, start, true
	}
	end, err := strconv.Atoi(strings.TrimPrefix(strings.TrimPrefix(right, "L"), "l"))
	if err != nil || end < start {
		return 0, 0, false
	}
	return start, end, true
}

func sanitizeBlameLine(s string) string {
	if strings.ContainsRune(s, '\x1b') {
		s = ansi.Strip(s)
	}
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s))
}

func sanitizeBlameBlock(s string) string {
	if strings.ContainsRune(s, '\x1b') {
		s = ansi.Strip(s)
	}
	normalized := strings.ReplaceAll(s, "\r\n", "\n")
	return strings.TrimRight(strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r == '\r' {
			return '\n'
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, normalized), "\n")
}
