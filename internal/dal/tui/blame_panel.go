package tui

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const blameDefaultMaxBytes = 65536

type blameMode int

const (
	blameModeStatus blameMode = iota + 1
	blameModeSpans
	blameModeDetail
)

type blamePanelState struct {
	mode          blameMode
	targetArg     string
	queryParams   rpc.BlameQueryParams
	statusResult  *rpc.BlameStatusResult
	queryResult   *rpc.BlameQueryResult
	spanCursor    int
	candIdx       int
	changeResult  *rpc.ChangeReadResult
	promptContext *rpc.BlameContextReadResult
	diffContext   *rpc.BlameContextReadResult
	promptLoaded  bool
	diffLoaded    bool
	pendingPrompt bool
	pendingDiff   bool
}

func (m *model) blameCommand(argument string) tea.Cmd {
	arg := strings.TrimSpace(argument)
	if arg == "" || arg == "status" {
		return m.openBlameStatus()
	}
	return m.openBlameTarget(arg)
}

func (m *model) openBlameStatus() tea.Cmd {
	seq := m.nextInfoSeq()
	st := &blamePanelState{mode: blameModeStatus}
	m.openInfo(&infoPanel{
		kind:    infoBlame,
		title:   "Agent blame · status",
		actions: []string{"o open file · r refresh · Esc close"},
		cursor:  -1,
		loading: true,
		seq:     seq,
		blame:   st,
	})
	params := rpc.BlameStatusParams{WorkspaceRoot: m.workDir(), ThreadID: m.thread.id}
	return m.callSeq(seq, "blameStatus", rpc.MethodBlameStatus, params, new(rpc.BlameStatusResult))
}

func (m *model) openBlameTarget(arg string) tea.Cmd {
	params, err := parseBlameTargetParams(m.workDir(), m.thread.id, arg)
	if err != nil {
		m.openInfo(&infoPanel{
			kind:    infoBlame,
			title:   "Agent blame",
			actions: []string{"o open file · s status · Esc close"},
			cursor:  -1,
			err:     sanitizeText(err.Error()),
			body:    []string{m.screen.dockTheme().paint(roleDim, "Press o to enter a valid path or path:L1-L2 target.")},
			blame:   &blamePanelState{mode: blameModeStatus},
		})
		return nil
	}
	seq := m.nextInfoSeq()
	st := &blamePanelState{mode: blameModeSpans, targetArg: arg, queryParams: params}
	m.openInfo(&infoPanel{
		kind:    infoBlame,
		title:   "Agent blame · " + sanitizeText(params.Path),
		actions: []string{"Esc close"},
		cursor:  -1,
		loading: true,
		seq:     seq,
		blame:   st,
	})
	return m.callSeq(seq, "blameQuery", rpc.MethodBlameQuery, params, new(rpc.BlameQueryResult))
}

func parseBlameTargetParams(cwd, threadID, arg string) (rpc.BlameQueryParams, error) {
	path, lineSpan, err := splitBlamePathAndLines(strings.TrimSpace(arg))
	if err != nil {
		return rpc.BlameQueryParams{}, err
	}
	if path == "" {
		return rpc.BlameQueryParams{}, fmt.Errorf("usage: /blame [path[:L1-L2]]")
	}
	params := rpc.BlameQueryParams{
		WorkspaceRoot: cwd,
		ThreadID:      threadID,
		Path:          path,
	}
	if lineSpan[0] > 0 {
		start, end := lineSpan[0], lineSpan[1]
		params.StartLine, params.EndLine = &start, &end
	}
	return params, nil
}

func hasWindowsDrivePrefix(raw string) bool {
	if len(raw) < 2 || raw[1] != ':' || !isASCIIAlphaByte(raw[0]) {
		return false
	}
	return len(raw) == 2 || raw[2] == '\\' || raw[2] == '/'
}

func isASCIIAlphaByte(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')
}

func splitBlamePathAndLines(raw string) (string, [2]int, error) {
	idx := strings.LastIndexByte(raw, ':')
	if idx <= 0 || (idx == 1 && hasWindowsDrivePrefix(raw)) {
		return raw, [2]int{}, nil
	}
	tail := strings.TrimSpace(raw[idx+1:])
	if tail == "" {
		return raw[:idx], [2]int{}, nil
	}
	start, end, ok := parseOptionalLineTail(tail)
	if !ok {
		return "", [2]int{}, fmt.Errorf("invalid line range %q; use path:L1-L2", tail)
	}
	return raw[:idx], [2]int{start, end}, nil
}

func parseOptionalLineTail(tail string) (int, int, bool) {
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

func (m *model) submitBlamePath(text string) tea.Cmd {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return m.openBlameStatus()
	}
	return m.openBlameTarget(trimmed)
}

func (m *model) applyBlameInfoResult(msg resultMsg) bool {
	switch msg.op {
	case "blameStatus":
		m.applyBlameStatus(msg)
	case "blameQuery":
		m.applyBlameQuery(msg)
	case "blameChange":
		m.applyBlameChange(msg)
	case "blameContext":
		m.applyBlameContext(msg)
	default:
		return false
	}
	return true
}

func (m *model) applyBlameStatus(msg resultMsg) {
	res, ok := decodeInfoReply[rpc.BlameStatusResult](m, infoBlame, msg, "Blame status failed", "Blame status")
	if !ok {
		return
	}
	st := m.ensureBlameState()
	st.mode = blameModeStatus
	st.statusResult = res
	m.info.status = ""
	m.info.title = "Agent blame · status"
	m.info.cursor = -1
	m.info.scroll = 0
	m.info.body = m.renderBlameStatusBody(res)
	m.info.actions = []string{"o open file · r refresh · Esc close"}
}

func (m *model) applyBlameQuery(msg resultMsg) {
	if m.staleInfoReply(infoBlame, msg.seq) {
		return
	}
	res, ok := decodeInfoReply[rpc.BlameQueryResult](m, infoBlame, msg, "Blame query failed", "Blame query")
	if !ok {
		m.info.status = ""
		m.info.actions = []string{"o open file · s status · Esc close"}
		return
	}
	m.info.status = ""
	st := m.ensureBlameState()
	st.mode = blameModeSpans
	st.queryResult = res
	st.changeResult = nil
	st.promptContext = nil
	st.diffContext = nil
	st.promptLoaded = false
	st.diffLoaded = false
	st.pendingPrompt = false
	st.pendingDiff = false
	m.showBlameSpanList(0)
}

func (m *model) showBlameSpanList(cursor int) {
	st := m.ensureBlameState()
	res := st.queryResult
	if res == nil {
		return
	}
	st.mode = blameModeSpans
	target := cmp.Or(sanitizeText(res.Path), sanitizeText(res.VersionID))
	m.info.title = fmt.Sprintf("Agent blame · %s (%s, %d lines, policy %s)",
		target, sanitizeText(res.TargetKind), res.TotalLines, sanitizeText(res.CapturePolicy))
	m.info.scroll = 0
	if len(res.Spans) == 0 {
		m.info.cursor = -1
		m.info.body = []string{m.screen.dockTheme().paint(roleDim, "No provenance spans recorded for this target.")}
		m.info.actions = []string{"o open file · s status · r refresh · Esc close"}
		return
	}
	m.info.body = m.renderBlameSpanRows(res.Spans)
	m.info.cursor = min(max(cursor, 0), len(res.Spans)-1)
	m.info.actions = []string{"↑/↓ choose · Enter receipt · c copy id · o open file · s status · r refresh · Esc close"}
}

func (m *model) applyBlameChange(msg resultMsg) {
	if m.staleInfoReply(infoBlame, msg.seq) {
		return
	}
	res, ok := decodeInfoReply[rpc.ChangeReadResult](m, infoBlame, msg, "Edit receipt failed", "Change receipt")
	if !ok {
		m.info.status = ""
		m.info.actions = []string{"b spans · o open file · s status · Esc close"}
		return
	}
	m.info.status = ""
	st := m.ensureBlameState()
	st.mode = blameModeDetail
	st.changeResult = res
	m.refreshBlameDetailView(false)
}

func (m *model) applyBlameContext(msg resultMsg) {
	if m.staleInfoReply(infoBlame, msg.seq) {
		return
	}
	res, ok := decodeInfoReply[rpc.BlameContextReadResult](m, infoBlame, msg, "Blame context failed", "Blame context")
	st := m.ensureBlameState()
	if !ok {
		st.pendingPrompt = false
		st.pendingDiff = false
		m.info.status = ""
		m.info.actions = blameDetailActions(st)
		return
	}
	m.info.status = ""
	if st.changeResult == nil || res.ApplicationID != st.changeResult.ApplicationID {
		return
	}
	storeLoadedBlameSection(st, res)
	m.refreshBlameDetailView(true)
}

func storeLoadedBlameSection(st *blamePanelState, res *rpc.BlameContextReadResult) {
	if st.pendingPrompt {
		st.promptContext = res
		st.promptLoaded = true
	}
	if st.pendingDiff {
		st.diffContext = res
		st.diffLoaded = true
	}
	st.pendingPrompt = false
	st.pendingDiff = false
}

func (m *model) refreshBlameDetailView(scrollToBottom bool) {
	st := m.ensureBlameState()
	if st.changeResult == nil {
		return
	}
	m.info.title = "Edit receipt · " + sanitizeText(st.changeResult.ApplicationID)
	m.info.cursor = -1
	m.info.scroll = 0
	m.info.body = m.renderBlameDetailBody(st)
	m.info.actions = blameDetailActions(st)
	if scrollToBottom {
		m.info.scroll = m.screen.scrolled(m.infoView(), max(len(m.info.body), 1))
	}
}

func blameDetailActions(st *blamePanelState) []string {
	var parts []string
	if !st.promptLoaded {
		parts = append(parts, "p load prompt/plan")
	}
	if !st.diffLoaded {
		parts = append(parts, "d load diff")
	}
	if len(st.activeSpanAttributions()) > 1 {
		parts = append(parts, "[/] candidate")
	}
	parts = append(parts, "c copy id", "b spans", "Esc close")
	return []string{strings.Join(parts, " · ")}
}

func (m *model) ensureBlameState() *blamePanelState {
	if m.info.blame == nil {
		m.info.blame = &blamePanelState{mode: blameModeStatus}
	}
	return m.info.blame
}

func (m *model) blameKey(key string) tea.Cmd {
	if m.info == nil || m.info.loading {
		return nil
	}
	if key == "o" {
		m.activateBlamePathPrompt()
		return nil
	}
	st := m.ensureBlameState()
	switch st.mode {
	case blameModeStatus:
		return m.blameStatusKey(key)
	case blameModeSpans:
		return m.blameSpansKey(key, st)
	case blameModeDetail:
		return m.blameDetailKey(key, st)
	}
	return nil
}

func (m *model) activateBlamePathPrompt() {
	m.info.inputActive = true
	m.info.inputLabel = "path: "
	m.info.err = ""
	m.info.status = ""
	m.info.actions = []string{"Enter inspect · Esc close"}
	m.input.field = textField{}
}

func (m *model) blameStatusKey(key string) tea.Cmd {
	if key == "r" || key == "s" {
		return m.openBlameStatus()
	}
	return nil
}

func (m *model) blameSpansKey(key string, st *blamePanelState) tea.Cmd {
	switch key {
	case "s":
		return m.openBlameStatus()
	case "r":
		return m.openBlameTarget(st.targetArg)
	case "c":
		return m.copySelectedSpanAppID(st)
	case "enter":
		return m.drillIntoSelectedSpan(st)
	}
	return nil
}

func (m *model) copySelectedSpanAppID(st *blamePanelState) tea.Cmd {
	attrs := st.spanAttributionsAt(m.info.cursor)
	if len(attrs) == 0 || attrs[0].ApplicationID == "" {
		m.info.status = "Selected span has no application id"
		return nil
	}
	m.info.status = "Copied application id to clipboard"
	return tea.SetClipboard(attrs[0].ApplicationID)
}

func (m *model) drillIntoSelectedSpan(st *blamePanelState) tea.Cmd {
	attrs := st.spanAttributionsAt(m.info.cursor)
	if len(attrs) == 0 {
		m.info.status = "Selected span has no durable edit attribution"
		return nil
	}
	st.spanCursor = m.info.cursor
	st.candIdx = 0
	return m.fetchBlameCandidate(st, attrs[0])
}

func (m *model) fetchBlameCandidate(st *blamePanelState, attr rpc.BlameAttribution) tea.Cmd {
	st.changeResult = nil
	st.promptContext = nil
	st.diffContext = nil
	st.promptLoaded = false
	st.diffLoaded = false
	st.pendingPrompt = false
	st.pendingDiff = false
	seq := m.nextInfoSeq()
	m.info.seq = seq
	m.info.loading = true
	m.info.err = ""
	m.info.status = "Loading receipt" + m.iconSet().ellipsis
	params := rpc.ChangeReadParams{ApplicationID: attr.ApplicationID, EditID: attr.EditID}
	return m.callSeq(seq, "blameChange", rpc.MethodChangeRead, params, new(rpc.ChangeReadResult))
}

func (m *model) blameDetailKey(key string, st *blamePanelState) tea.Cmd {
	switch key {
	case "b", "backspace":
		m.info.err = ""
		m.info.status = ""
		m.showBlameSpanList(st.spanCursor)
		return nil
	case "s":
		return m.openBlameStatus()
	case "c":
		return m.copyDetailAppID(st)
	case "p":
		return m.requestBlameSection(st, true)
	case "d":
		return m.requestBlameSection(st, false)
	case "[", "]":
		return m.stepBlameCandidate(st, key == "]")
	}
	return nil
}

func (m *model) copyDetailAppID(st *blamePanelState) tea.Cmd {
	if st.changeResult == nil || st.changeResult.ApplicationID == "" {
		return nil
	}
	m.info.status = "Copied application id to clipboard"
	return tea.SetClipboard(st.changeResult.ApplicationID)
}

func (m *model) requestBlameSection(st *blamePanelState, promptSection bool) tea.Cmd {
	if st.changeResult == nil {
		return nil
	}
	if (promptSection && st.promptLoaded) || (!promptSection && st.diffLoaded) {
		return nil
	}
	st.pendingPrompt = promptSection
	st.pendingDiff = !promptSection
	seq := m.nextInfoSeq()
	m.info.seq = seq
	m.info.loading = true
	m.info.err = ""
	m.info.status = "Loading context" + m.iconSet().ellipsis
	params := rpc.BlameContextReadParams{
		ApplicationID: st.changeResult.ApplicationID,
		EditID:        st.changeResult.EditID,
		IncludePrompt: promptSection,
		IncludePlan:   promptSection,
		IncludeDiff:   !promptSection,
		MaxBytes:      blameDefaultMaxBytes,
	}
	return m.callSeq(seq, "blameContext", rpc.MethodBlameContextRead, params, new(rpc.BlameContextReadResult))
}

func (m *model) stepBlameCandidate(st *blamePanelState, forward bool) tea.Cmd {
	attrs := st.activeSpanAttributions()
	if len(attrs) <= 1 {
		return nil
	}
	delta := -1
	if forward {
		delta = 1
	}
	st.candIdx = (st.candIdx + delta + len(attrs)) % len(attrs)
	return m.fetchBlameCandidate(st, attrs[st.candIdx])
}

func (st *blamePanelState) spanAttributionsAt(idx int) []rpc.BlameAttribution {
	if st == nil || st.queryResult == nil || idx < 0 || idx >= len(st.queryResult.Spans) {
		return nil
	}
	return st.queryResult.Spans[idx].Attributions
}

func (st *blamePanelState) activeSpanAttributions() []rpc.BlameAttribution {
	return st.spanAttributionsAt(st.spanCursor)
}

func (m *model) renderBlameStatusBody(r *rpc.BlameStatusResult) []string {
	th := m.screen.dockTheme()
	sep := m.iconSet().separator
	dmgRole := roleAddedText
	if r.DamagedThreadCount > 0 {
		dmgRole = roleFailedText
	}
	lines := []string{
		th.paint(roleDim, "Threads:      ") + th.paintBold(roleText, strconv.Itoa(r.ThreadCount)) + sep + th.paint(dmgRole, fmt.Sprintf("%d damaged", r.DamagedThreadCount)),
		th.paint(roleDim, "Edits:        ") + th.paintBold(roleText, strconv.Itoa(r.EditCount)),
		th.paint(roleDim, "Applications: ") + th.paintBold(roleText, strconv.Itoa(r.ApplicationCount)) + sep + th.paint(roleDim, fmt.Sprintf("%d installed, %d legacy", r.InstalledApplicationCount, r.LegacyApplicationCount)),
		th.paint(roleDim, "Versions:     ") + th.paintBold(roleText, strconv.Itoa(r.VersionCount)) + sep + th.paint(roleDim, fmt.Sprintf("%d files, %d excluded", r.FileCount, r.ExcludedPathCount)),
		th.paint(roleDim, "Aliases:      ") + th.paintBold(roleText, strconv.Itoa(r.AliasCount)) + sep + th.paint(watermarkRole(r.AliasWatermark.Status, r.AliasWatermark.DamagedSeq), fmt.Sprintf("watermark %s (seq %d)", sanitizeText(r.AliasWatermark.Status), r.AliasWatermark.VerifiedSeq)),
	}
	return append(lines, m.renderDamagedThreads(r.Threads)...)
}

func (m *model) renderDamagedThreads(threads []rpc.BlameThreadWatermark) []string {
	th := m.screen.dockTheme()
	var out []string
	for _, tw := range threads {
		if tw.DamagedSeq == 0 && tw.Status == "ok" {
			continue
		}
		if len(out) == 0 {
			out = append(out, "", th.paintBold(roleWarningText, "Thread watermarks needing attention"))
		}
		row := fmt.Sprintf("  %s · %s (verified %d, damaged %d)",
			sanitizeText(tw.ThreadID), sanitizeText(tw.Status), tw.VerifiedSeq, tw.DamagedSeq)
		out = append(out, th.paint(watermarkRole(tw.Status, tw.DamagedSeq), row))
	}
	return out
}

func watermarkRole(status string, damagedSeq uint64) role {
	if damagedSeq > 0 || status == "damaged" {
		return roleFailedText
	}
	if status != "ok" && status != "" {
		return roleWarningText
	}
	return roleAddedText
}

func (m *model) renderBlameSpanRows(spans []rpc.BlameSpan) []string {
	rows := make([]string, len(spans))
	for i, sp := range spans {
		rows[i] = m.renderBlameSpanRow(sp)
	}
	return rows
}

func (m *model) renderBlameSpanRow(sp rpc.BlameSpan) string {
	th := m.screen.dockTheme()
	sep := m.iconSet().separator
	loc := fmt.Sprintf("B%d:%d", sp.StartByte, sp.EndByte)
	if sp.StartLine > 0 && sp.EndLine > 0 {
		loc = fmt.Sprintf("L%d-%d", sp.StartLine, sp.EndLine)
	}
	state := sanitizeText(sp.State)
	badge := th.paintBold(blameSpanStateRole(state), "["+state+"]")
	head := th.paintBold(roleText, fmt.Sprintf("%-8s", loc)) + " " + badge + sep + th.paint(roleDim, sanitizeText(sp.Evidence))
	return head + m.renderSpanAttributionTail(sp)
}

func (m *model) renderSpanAttributionTail(sp rpc.BlameSpan) string {
	th := m.screen.dockTheme()
	sep := m.iconSet().separator
	if len(sp.Attributions) == 0 {
		if sp.Reason != "" {
			return sep + th.paint(roleDim, sanitizeText(sp.Reason))
		}
		return ""
	}
	first := sp.Attributions[0]
	idLabel := sanitizeText(first.ApplicationID)
	if extra := len(sp.Attributions) - 1; extra > 0 {
		idLabel += fmt.Sprintf(" +%d more", extra)
	}
	summary := fmt.Sprintf("%s (%s · thread %s · seq %d)",
		idLabel, sanitizeText(first.Tool), truncateBlameID(first.Origin.ThreadID), first.Origin.StartSeq)
	return sep + th.paint(roleText, summary)
}

func blameSpanStateRole(state string) role {
	switch state {
	case "exact":
		return roleAddedText
	case "candidate", "ambiguous", "partial", "drifted":
		return roleWarningText
	case "withheld", "damaged":
		return roleFailedText
	default:
		return roleDim
	}
}

func truncateBlameID(raw string) string {
	clean := sanitizeText(raw)
	if len(clean) > 12 {
		return clean[:12]
	}
	return clean
}

func (m *model) renderBlameDetailBody(st *blamePanelState) []string {
	th := m.screen.dockTheme()
	c := st.changeResult
	var lines []string
	if attrs := st.activeSpanAttributions(); len(attrs) > 1 {
		lines = append(lines, th.paintBold(roleWarningText, fmt.Sprintf("Candidate %d of %d (use [ or ] to switch)", st.candIdx+1, len(attrs))))
	}
	toolLine := sanitizeText(c.Tool)
	if c.Style != "" {
		toolLine += " (" + sanitizeText(c.Style) + ")"
	}
	lines = append(lines,
		th.paint(roleDim, "Receipt: ")+th.paintBold(roleText, sanitizeText(c.ApplicationID))+" · edit "+th.paint(roleText, sanitizeText(c.EditID)),
		th.paint(roleDim, "Tool:    ")+th.paint(roleText, fmt.Sprintf("%s · %s (commit %s, installed %t)", toolLine, sanitizeText(c.Outcome), sanitizeText(c.CommitState), c.Installed)),
		th.paint(roleDim, "Origin:  ")+th.paint(roleText, fmt.Sprintf("thread %s · turn %s · call %s · seq %d",
			sanitizeText(c.Origin.ThreadID), cmp.Or(sanitizeText(c.Origin.TurnID), "-"), cmp.Or(sanitizeText(c.Origin.CallID), "-"), c.Origin.StartSeq)),
	)
	lines = append(lines, m.renderDetailLineage(c)...)
	lines = append(lines, m.renderDetailPaths(c.Paths)...)
	return append(lines, m.renderDetailContext(st)...)
}

func (m *model) renderDetailLineage(c *rpc.ChangeReadResult) []string {
	th := m.screen.dockTheme()
	var out []string
	if c.Legacy {
		out = append(out, th.paint(roleWarningText, "Lineage: legacy journal import"))
	}
	if c.Interference != "" {
		out = append(out, th.paint(roleWarningText, "Conflict: "+sanitizeText(c.Interference)))
	}
	if c.SupersededBy != "" {
		out = append(out, th.paint(roleDim, "Superseded: "+sanitizeText(c.SupersededBy)))
	}
	if c.RestoresApplicationID != "" {
		out = append(out, th.paint(roleAddedText, "Restores: "+sanitizeText(c.RestoresApplicationID)))
	}
	return out
}

func (m *model) renderDetailPaths(paths []rpc.ChangePathDetail) []string {
	th := m.screen.dockTheme()
	out := []string{th.paintBold(roleText, fmt.Sprintf("Paths (%d)", len(paths)))}
	for _, p := range paths {
		row := fmt.Sprintf("  %s · %s · state %s · %d bytes · policy %s",
			sanitizeText(p.Path), sanitizeText(p.Op), sanitizeText(p.PathState), p.TotalBytes, sanitizeText(p.CapturePolicy))
		out = append(out, th.paint(roleText, row))
	}
	return out
}

func (m *model) renderDetailContext(st *blamePanelState) []string {
	th := m.screen.dockTheme()
	var out []string
	if !st.promptLoaded {
		out = append(out, th.paint(roleDim, "Prompt/plan: press p to load"))
	} else if st.promptContext != nil {
		out = append(out, m.renderPromptAndPlan(st.promptContext)...)
	}
	if !st.diffLoaded {
		out = append(out, th.paint(roleDim, "Unified diff: press d to load"))
	} else if st.diffContext != nil {
		out = append(out, m.renderDiffEntries(st.diffContext.Diffs)...)
	}
	return out
}

func (m *model) renderPromptAndPlan(ctxRes *rpc.BlameContextReadResult) []string {
	th := m.screen.dockTheme()
	width := max(20, panelBodyWidth(&m.screen))
	var out []string
	out = append(out, th.paintBold(roleAccentText, formatPromptHeading(ctxRes.PromptRef)))
	if !ctxRes.PromptRef.Available || ctxRes.PromptRef.Text == "" {
		out = append(out, th.paint(roleDim, "  (unavailable)"))
	} else {
		for _, raw := range textLines(sanitizeText(ctxRes.PromptRef.Text)) {
			out = append(out, m.screen.wrap("  "+raw, width)...)
		}
	}
	if len(ctxRes.PlanRef.Items) > 0 {
		out = append(out, th.paintBold(roleAccentText, fmt.Sprintf("Plan (%d items)", ctxRes.PlanRef.ItemCount)))
		for _, item := range ctxRes.PlanRef.Items {
			out = append(out, fmt.Sprintf("  [%s] %s", sanitizeText(item.Status), sanitizeText(item.Text)))
		}
	}
	return out
}

func formatPromptHeading(ref rpc.BlamePromptRef) string {
	head := fmt.Sprintf("Prompt (%d bytes)", ref.Bytes)
	if ref.Truncated {
		head += " [truncated]"
	}
	return head
}

func (m *model) renderDiffEntries(diffs []rpc.BlameDiffEntry) []string {
	th := m.screen.dockTheme()
	if len(diffs) == 0 {
		return []string{th.paint(roleDim, "Unified diff: none captured")}
	}
	var out []string
	for _, d := range diffs {
		out = append(out, m.renderOneDiffEntry(d)...)
	}
	return out
}

func (m *model) renderOneDiffEntry(d rpc.BlameDiffEntry) []string {
	th := m.screen.dockTheme()
	head := fmt.Sprintf("Diff · %s (%s)", sanitizeText(d.Path), sanitizeText(d.Op))
	if d.Truncated {
		head += " [truncated]"
	}
	out := []string{th.paintBold(roleAccentText, head)}
	switch {
	case d.Withheld:
		return append(out, th.paint(roleFailedText, fmt.Sprintf("  [withheld by %s policy]", sanitizeText(d.CapturePolicy))))
	case d.Unavailable:
		return append(out, th.paint(roleDim, "  [unavailable]"))
	default:
		for _, raw := range textLines(sanitizeText(d.Diff)) {
			out = append(out, colorizeBlameDiffLine(th, raw))
		}
		return out
	}
}

func colorizeBlameDiffLine(th theme, line string) string {
	switch {
	case strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"):
		return th.paint(roleAddedText, "  "+line)
	case strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---"):
		return th.paint(roleFailedText, "  "+line)
	case strings.HasPrefix(line, "@@"):
		return th.paint(roleAccentText, "  "+line)
	default:
		return "  " + line
	}
}
