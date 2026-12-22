package tui

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/uilanguage"
)

const (
	liveTagCells   = 10
	liveStateCells = 8
	elapsedCells   = 7
	liveCallsCells = 7
	livePlanCells  = 12
	liveQueueCells = 10
	liveTextCells  = 22
)

const (
	stopHintText      = "Esc Esc stops"
	steerAcceptedText = "New instruction accepted"
	keysHintText      = "F1 keys"
)

type liveField struct {
	text  string
	cells int
	tight bool
	slot  liveSlotKind
	blank bool
}

func stateWord(state, lastTurnStatus string) string {
	switch state {
	case stateUnknown:
		return "Unknown"
	case stateRunning:
		return uilanguage.Working.Label().Word
	case stateAwaitingApproval, stateAwaitingInput:
		return uilanguage.Waiting.Label().Word
	case stateInterrupted:
		return uilanguage.Stopped.Label().Word
	case stateFailed:
		return uilanguage.Failed.Label().Word
	case stateDisconnected:
		return uilanguage.Offline.Label().Word
	case stateIdle:
		if lastTurnStatus == stateIdle {
			return uilanguage.Done.Label().Word
		}
		return uilanguage.Ready.Label().Word
	}
	return ""
}

func (m *model) liveRow() string {
	width := terminalWidth(m.screen.width)
	if status := m.askLiveStatus(); status != "" {
		return m.screen.fit(m.screen.dockTheme().paint(roleDim, status), width)
	}
	layout := m.layoutLive(width)
	afterContent := m.stopAfterContent()
	var w liveRowWriter
	m.writeLiveFields(&w, layout, afterContent)
	m.writeLiveText(&w, layout, afterContent)
	m.writeStopSuffix(&w, layout, width, afterContent)
	return m.screen.truncate(w.builder.String(), width, "")
}

type liveRowWriter struct {
	builder   strings.Builder
	endsSpace bool
}

func (w *liveRowWriter) write(text string) {
	if text == "" {
		return
	}
	w.builder.WriteString(text)
	w.endsSpace = strings.HasSuffix(ansi.Strip(text), " ")
}

func (m *model) writeLiveFields(w *liveRowWriter, layout liveLayout, afterContent bool) {
	for _, field := range layout.fields {
		if afterContent && field.blank {
			continue
		}
		if !field.tight && w.builder.Len() > 0 {
			w.write(" ")
		}
		w.write(field.text)
	}
}

func (m *model) writeLiveText(w *liveRowWriter, layout liveLayout, afterContent bool) {
	w.write(strings.Repeat(" ", layout.gap))
	required := layout.decision.kind.message() && layout.decision.kind != liveKindNotice
	text := m.screen.cutText(m.styledLive(layout), layout.free, required)
	if afterContent && text != "" && w.builder.Len() > 0 && !w.endsSpace {
		w.write(" ")
	}
	w.write(text)
}

func (m *model) writeStopSuffix(w *liveRowWriter, layout liveLayout, width int, afterContent bool) {
	if layout.suffix == "" {
		return
	}
	if afterContent {
		if w.builder.Len() > 0 && !w.endsSpace {
			w.write(" ")
		}
	} else {
		end := width - m.screen.cells(layout.suffix)
		if pad := end - m.screen.cells(w.builder.String()); pad > 0 {
			w.write(strings.Repeat(" ", pad))
		}
	}
	w.write(m.screen.dockTheme().paint(roleDim, layout.suffix))
}

type liveKind int

const (
	liveKindNone liveKind = iota
	liveKindHint
	liveKindSettings
	liveKindRetry
	liveKindNotice
	liveKindDecision
	liveKindCompose
	liveKindSteer
	liveKindHeld
	liveKindActivity
)

func (kind liveKind) message() bool {
	return kind == liveKindHint || kind == liveKindSettings || kind == liveKindRetry || kind == liveKindNotice || kind == liveKindDecision
}

type liveDecision struct {
	kind  liveKind
	plain string
}

func (m *model) decideLive(width int) liveDecision {
	if decision, ok := m.coverDecision(width); ok {
		return decision
	}
	switch {
	case m.notice != "":
		return liveDecision{kind: liveKindNotice, plain: m.noticeLine()}
	case m.decisionPending():
		return liveDecision{kind: liveKindDecision, plain: m.decisionText()}
	}
	if phrase, ok := m.composeHint(); ok && !m.composeMoved(width, phrase) {
		return liveDecision{kind: liveKindCompose, plain: phrase}
	}
	return m.tailDecision()
}

func (m *model) coverDecision(width int) (liveDecision, bool) {
	switch {
	case m.hint.text != "":
		plain := m.hint.text
		if m.screen.cells(plain) > width {
			plain = m.shortHint(plain, width)
		}
		return liveDecision{kind: liveKindHint, plain: plain}, true
	case m.settings != nil && m.settings.saveErr != "":
		return liveDecision{kind: liveKindSettings, plain: m.settings.saveErr}, true
	}
	if left, ok := m.retryRemaining(); ok {
		return liveDecision{kind: liveKindRetry, plain: m.iconSet().hint(retryLine(left))}, true
	}
	return liveDecision{}, false
}

func (m *model) shortHint(text string, width int) string {
	for _, pair := range [][2]string{
		{"Ctrl+C again to exit", "Ctrl+C exits"},
		{"Esc again to interrupt", "Esc stops"},
		{"Esc again to rewind", "Esc rewinds"},
		{"Click again to confirm", "Click confirms"},
	} {
		if strings.HasSuffix(text, pair[0]) {
			short := strings.TrimSuffix(text, pair[0]) + pair[1]
			if m.screen.cells(short) <= width {
				return short
			}
			return pair[1]
		}
	}
	return text
}

func (m *model) tailDecision() liveDecision {
	if m.thread.steerAccepted {
		return liveDecision{kind: liveKindSteer, plain: steerAcceptedText}
	}
	if held := m.heldText(); held != "" {
		return liveDecision{kind: liveKindHeld, plain: held}
	}
	if activity := m.activityText(); activity != "" {
		return liveDecision{kind: liveKindActivity, plain: activity}
	}
	return liveDecision{kind: liveKindNone}
}

func (m *model) decisionPending() bool {
	return len(m.approvals) > 0 || m.thread.state == stateAwaitingApproval || m.thread.state == stateAwaitingInput
}

func (m *model) liveNeedFor(width int, decision liveDecision) int {
	if decision.kind == liveKindNone || decision.kind == liveKindActivity && width > 60 {
		return 3
	}
	return m.screen.cells(decision.plain)
}

type liveSlotKind int

const (
	slotTag liveSlotKind = iota
	slotElapsed
	slotCalls
	slotPlan
	slotQueue
	slotDiag
)

type liveSlots struct {
	tag         bool
	diag        bool
	compactDiag bool
	elapsed     bool
	calls       bool
	plan        bool
	queue       bool
}

func (s *liveSlots) clear(slot liveSlotKind) bool {
	on := false
	switch slot {
	case slotTag:
		on, s.tag = s.tag, false
	case slotDiag:
		on, s.diag = s.diag, false
	case slotElapsed:
		on, s.elapsed = s.elapsed, false
	case slotCalls:
		on, s.calls = s.calls, false
	case slotPlan:
		on, s.plan = s.plan, false
	case slotQueue:
		on, s.queue = s.queue, false
	}
	return on
}

func (s *liveSlots) shedAfter(fields []liveField, kind liveKind, width, reserve int) bool {
	for i := len(fields) - 1; i >= 0; i-- {
		if !fields[i].blank {
			break
		}
		if s.clear(fields[i].slot) {
			return true
		}
	}
	for _, slot := range [...]liveSlotKind{slotQueue, slotPlan, slotCalls} {
		if s.clear(slot) {
			return true
		}
	}
	return s.shedHead(kind, width, reserve)
}

func (s *liveSlots) shedHead(kind liveKind, width, reserve int) bool {
	if kind == liveKindHint {
		return s.shedHintHead()
	}
	if width >= 60 && s.diag {
		return s.shedAroundDiagnostic()
	}
	if s.clear(slotDiag) || s.clear(slotElapsed) {
		return true
	}
	return reserve > 0 && width-reserve < liveTagCells && s.clear(slotTag)
}

func (s *liveSlots) shedHintHead() bool {
	return s.clear(slotElapsed) || s.clear(slotDiag) || s.clear(slotTag)
}

func (s *liveSlots) shedAroundDiagnostic() bool {
	if s.clear(slotElapsed) {
		return true
	}
	if s.compactDiag {
		return false
	}
	s.compactDiag = true
	return true
}

func liveSlotField(slot liveSlotKind, text string, cells int, tight bool) liveField {
	return liveField{text: text, cells: cells, tight: tight, slot: slot, blank: strings.TrimSpace(ansi.Strip(text)) == ""}
}

func (m *model) buildLiveFields(width int, slots liveSlots) []liveField {
	if !slots.tag {
		return nil
	}
	tag := liveField{text: m.liveTag(), cells: liveTagCells, slot: slotTag}
	if slots.diag {
		if word, tone := m.liveDiagnostic(); word != "" {
			tag = m.diagnosticTag(tag, m.screen.dockTheme().paint(tone, word), width, slots.compactDiag)
			tag.slot = slotTag
		}
	}
	tag.blank = strings.TrimSpace(ansi.Strip(tag.text)) == ""
	fields := []liveField{tag}
	if slots.elapsed {
		fields = append(fields, liveSlotField(slotElapsed, m.liveElapsed(), elapsedCells, true))
	}
	if slots.calls {
		fields = append(fields, liveSlotField(slotCalls, m.liveCalls(), liveCallsCells, false))
	}
	if slots.plan {
		fields = append(fields, liveSlotField(slotPlan, m.livePlan(), livePlanCells, false))
	}
	if slots.queue {
		fields = append(fields, liveSlotField(slotQueue, m.liveQueued(), liveQueueCells, false))
	}
	return fields
}

type liveLayout struct {
	fields   []liveField
	gap      int
	reserve  int
	free     int
	suffix   string
	decision liveDecision
}

func (s *screenState) suffixReserve(suffix string) int {
	if suffix == "" {
		return 0
	}
	return s.cells(suffix) + 1
}

func (m *model) layoutLive(width int) liveLayout {
	decision := m.decideLive(width)
	suffix := m.stopSuffix(width, decision.kind)
	slots := liveSlots{
		tag:     true,
		diag:    m.hasDiagnostic(),
		elapsed: true,
		calls:   decision.kind != liveKindHint,
		plan:    decision.kind != liveKindHint,
		queue:   decision.kind != liveKindHint && decision.kind != liveKindHeld,
	}
	layout := liveLayout{suffix: suffix, reserve: m.screen.suffixReserve(suffix), decision: decision}
	need := m.liveNeedFor(width, decision)
	for {
		fields := m.buildLiveFields(width, slots)
		avail := width - layout.reserve - fieldsWidth(fields)
		layout.fields = fields
		layout.gap = m.liveGapFor(fields, avail, decision)
		layout.free = max(0, avail-layout.gap)
		if layout.free >= need && slots.fitsMessage(layout) {
			break
		}
		if !slots.shedAfter(fields, decision.kind, width, layout.reserve) {
			break
		}
	}
	return layout
}

func (s liveSlots) fitsMessage(layout liveLayout) bool {
	if layout.free >= liveTextCells {
		return true
	}
	if trailingBlank(layout.fields) {
		return false
	}
	kind := layout.decision.kind
	return !kind.message() || !s.queue && !s.plan && !s.calls && kind != liveKindHint
}

func trailingBlank(fields []liveField) bool {
	return len(fields) > 1 && fields[len(fields)-1].blank
}

func (m *model) liveGapFor(fields []liveField, avail int, decision liveDecision) int {
	if len(fields) == 0 || strings.HasSuffix(ansi.Strip(fields[len(fields)-1].text), " ") {
		return 0
	}
	if decision.kind == liveKindHint {
		if avail-1 >= m.screen.cells(decision.plain) {
			return 1
		}
		return 0
	}
	if avail-1 >= 3 {
		return 1
	}
	return 0
}

func (m *model) stopSuffix(width int, kind liveKind) string {
	if kind == liveKindHint || kind == liveKindSettings || kind == liveKindRetry || kind == liveKindDecision {
		return ""
	}
	if !m.canStop() {
		return ""
	}
	if width < m.screen.cells(stopHintText)+1 {
		return ""
	}
	return stopHintText
}

func (m *model) styledLive(layout liveLayout) string {
	decision := layout.decision
	if decision.kind == liveKindHint || decision.kind == liveKindCompose {
		return m.screen.dockTheme().paint(roleDim, decision.plain)
	}
	if decision.kind == liveKindSettings {
		return m.screen.dockTheme().paintBold(roleFailedText, decision.plain)
	}
	if decision.kind == liveKindNotice {
		text := m.visibleNoticeAt(layout.free)
		if m.noticeError {
			return m.screen.dockTheme().paintBold(roleFailedText, text)
		}
		return text
	}
	return decision.plain
}

func (m *model) panelOwnsEsc() bool {
	return len(m.approvals) > 0 || m.panelOpen() || m.popupShown() || m.review != nil || m.confirm != nil
}

func (m *model) canStop() bool {
	if m.leaving || m.thread.interruptPending || !m.turnLive() {
		return false
	}
	if _, waiting := m.retryRemaining(); waiting {
		return false
	}
	if m.panelOwnsEsc() {
		return false
	}
	return m.textMode() == inputPrompt
}

func (m *model) composeHint() (string, bool) {
	if m.input.composer.empty() || !m.turnLive() {
		return "", false
	}
	if m.panelOwnsEsc() {
		return "", false
	}
	if m.textMode() != inputPrompt {
		return "", false
	}
	return m.iconSet().hint("Enter steer · " + m.screen.keys.label(keyQueueFollowup) + " queue"), true
}

func (m *model) composeMoved(width int, phrase string) bool {
	if width > 60 {
		return false
	}
	avail := width - liveTagCells - 1
	if m.canStop() {
		avail -= m.screen.cells(stopHintText) + 1
	}
	if m.screen.cells(phrase) <= avail {
		return false
	}
	if !m.composeHairlineShown() {
		return false
	}
	lead := m.screen.cells(strings.Repeat(m.iconSet().rule, 2) + " ")
	return lead+m.screen.cells(phrase) <= width
}

func (m *model) composeHairlineShown() bool {
	limit := min(composerMaxRows, max(1, m.screen.height-3))
	return planDockBands(m.composerRowCount(limit), 0, m.screen.height-1).hairline
}

func (m *model) composerRowCount(limit int) int {
	lines, row, _ := m.input.composer.layout(&m.screen, m.screen.width, m.draftSpans(), m.screen.dockTheme())
	start := max(0, row-limit+1)
	return min(len(lines), start+limit) - start
}

func (m *model) hairlineHintRow(width int) string {
	phrase, ok := m.composeHint()
	if !ok || !m.composeMoved(width, phrase) {
		return ""
	}
	s := &m.screen
	icons := s.iconSet()
	lead := strings.Repeat(icons.rule, 2) + " "
	leadCells := s.cells(lead)
	if width <= leadCells+2 {
		return ""
	}
	return m.paintHairlineRow(width, s.fit(phrase, width-leadCells))
}

func (m *model) paintHairlineRow(width int, shown string) string {
	s := &m.screen
	th := s.dockTheme()
	icons := s.iconSet()
	lead := strings.Repeat(icons.rule, 2) + " "
	leadCells := s.cells(lead)
	if leadCells+s.cells(shown) > width {
		return ""
	}
	tail := ""
	if rem := width - leadCells - s.cells(shown); rem >= 2 {
		unit := max(1, s.cells(icons.rule))
		tail = " " + th.paintHairline(strings.Repeat(icons.rule, (rem-1)/unit))
	}
	return s.fit(th.paintHairline(lead)+th.paint(roleDim, shown)+tail, width)
}

func (m *model) keysHintRow(width int, panelShown bool) string {
	if panelShown {
		width = panelRowWidth(&m.screen)
	}
	if phrase, ok := m.composeHint(); ok && m.composeMoved(width, phrase) {
		return ""
	}
	text, ok := m.keysHintPhrase(width)
	if !ok {
		return ""
	}
	return m.paintHairlineRow(width, text)
}

func (m *model) keysHintPhrase(width int) (string, bool) {
	if width <= 0 || m.keysHintUnavailable() {
		return "", false
	}
	keys := m.draftOrFieldHasText() || m.editingAsk()
	details := m.toolReviewEvidence()
	candidates := m.keysHintCandidates(keys, details)
	lead := m.screen.cells(strings.Repeat(m.iconSet().rule, 2) + " ")
	for _, candidate := range candidates {
		text := m.iconSet().hint(candidate)
		if lead+m.screen.cells(text) <= width {
			return text, true
		}
	}
	return "", false
}

func (m *model) keysHintCandidates(keys, details bool) []string {
	candidates := []string{}
	if keys && details {
		candidates = append(candidates, keysHintText+" · "+m.screen.keys.label(keyReview)+" details")
	}
	if keys {
		candidates = append(candidates, keysHintText)
	}
	if details {
		candidates = append(candidates, m.screen.keys.label(keyReview)+" details")
	}
	return candidates
}

func (m *model) childHintSuffix(room int, sep string) string {
	if room <= 0 || m.keysHintUnavailable() {
		return ""
	}
	keys := m.draftOrFieldHasText() || m.editingAsk()
	details := m.toolReviewEvidence()
	for _, candidate := range m.keysHintCandidates(keys, details) {
		text := m.iconSet().hint(candidate)
		if m.screen.cells(sep+text) <= room {
			return sep + text
		}
	}
	return ""
}

func (m *model) keysHintUnavailable() bool {
	return m.help != nil || m.review != nil || m.leaving
}

func (m *model) toolReviewEvidence() bool {
	if m.review != nil || m.confirm != nil || m.machines != nil {
		return false
	}
	for i := len(m.live.items) - 1; i >= 0; i-- {
		if isAdvisorItem(m.live.items[i].Item) {
			continue
		}
		return isToolItem(m.live.items[i].Item)
	}
	entries := m.out.entries
	return len(entries) > 0 && entries[len(entries)-1].toolCall
}

func (m *model) heldText() string {
	if len(m.queue) == 0 || !m.input.composer.empty() {
		return ""
	}
	if m.thread.state != stateInterrupted && m.thread.state != stateFailed {
		return ""
	}
	return m.iconSet().hint(fmt.Sprintf("Enter sends next · %d held", len(m.queue)))
}

func (m *model) hasDiagnostic() bool {
	word, _ := m.liveDiagnostic()
	return word != ""
}

func (m *model) liveDiagnostic() (string, role) {
	if m.candyState() != candyHairlineCrack {
		return "", roleDim
	}
	if m.highContext() {
		return "High context" + m.iconSet().separator + "85%+", roleWarningText
	}
	if m.thread.candyFails >= candyFailLimit {
		return fmt.Sprintf("Stuck%s%d fails", m.iconSet().separator, m.thread.candyFails), roleWarningText
	}
	return "", roleDim
}

func (m *model) diagnosticTag(tag liveField, word string, width int, compact bool) liveField {
	prefix := "  "
	start := 2
	cells := m.screen.cells(word)
	if !compact && m.thread.state != stateIdle && width >= liveTagCells+1+cells {
		prefix = tag.text + " "
		start = liveTagCells + 1
	} else if width < start+cells {
		prefix = ""
		start = 0
	}
	field := max(20, cells+1)
	text := m.screen.pad(word, field)
	return liveField{text: prefix + text, cells: start + field}
}

func fieldsWidth(fields []liveField) int {
	total := 0
	for index, field := range fields {
		if index > 0 && !field.tight {
			total++
		}
		total += field.cells
	}
	return total
}

func (m *model) liveFreeWidth() int {
	return m.layoutLive(terminalWidth(m.screen.width)).free
}

func (s *screenState) cutText(text string, n int, required bool) string {
	if n <= 0 {
		return ""
	}
	if s.cells(text) <= n {
		return s.fit(text, n)
	}
	if n < 3 {
		if required {
			return strings.Repeat(".", n)
		}
		return ""
	}
	fitted := s.fitText(text, n)
	if !required && fitted.omitted != "" && s.cells(ansi.Strip(fitted.text[:fitted.kept])) == 0 {
		return ""
	}
	return fitted.text
}

func (s *screenState) pad(text string, n int) string {
	return text + strings.Repeat(" ", max(0, n-s.cells(text)))
}

func (s *screenState) padLeft(text string, n int) string {
	return strings.Repeat(" ", max(0, n-s.cells(text))) + text
}

func (m *model) displayStateWord() string {
	if m.turnLive() && m.thread.interruptPending {
		return uilanguage.Stopping.Label().Word
	}
	if m.thread.state == stateIdle && m.thread.id == "" {
		if word := m.startupWord(); word != "" {
			return word
		}
	}
	return stateWord(m.thread.state, m.thread.lastTurnStatus)
}

func (m *model) liveTag() string {
	word := m.displayStateWord()
	if word == "" {
		return strings.Repeat(" ", liveTagCells)
	}
	th := m.screen.dockTheme()
	padded := m.screen.pad(m.screen.fit(word, liveStateCells), liveStateCells)
	if word == uilanguage.Stopping.Label().Word {
		prefix := m.screen.pad(m.iconSet().statusMark(word), 2)
		if !m.decisionPending() {
			return th.liveTag(threadHue(m.thread.id), prefix+padded)
		}
		return prefix + th.paint(roleDim, padded)
	}
	if m.thread.state == stateRunning && len(m.approvals) == 0 {
		return th.liveTag(threadHue(m.thread.id), m.screen.spin.View()+" "+padded)
	}
	prefix := m.screen.pad(m.iconSet().statusMark(word), 2)
	switch m.thread.state {
	case stateFailed:
		return prefix + th.paintBold(roleFailedText, padded)
	case stateDisconnected:
		return prefix + th.paint(roleWarningText, padded)
	default:
		return prefix + th.paint(roleDim, padded)
	}
}

func (m *model) liveElapsed() string {
	if !m.turnLive() || m.thread.turnStartedAt.IsZero() {
		return strings.Repeat(" ", elapsedCells)
	}
	text := formatElapsed(m.now().Sub(m.thread.turnStartedAt))
	return m.screen.padLeft(m.screen.dockTheme().paint(roleDim, text), elapsedCells)
}

func (m *model) liveCalls() string {
	count := 0
	for _, item := range m.live.items {
		if isToolItem(item.Item) {
			count++
		}
	}
	if count == 0 {
		return strings.Repeat(" ", liveCallsCells)
	}
	return m.screen.pad(m.screen.dockTheme().paint(roleDim, countText(count, "run")), liveCallsCells)
}

func (m *model) livePlan() string {
	if len(m.live.plan) == 0 {
		return strings.Repeat(" ", livePlanCells)
	}
	done := 0
	for _, step := range m.live.plan {
		if step.Status == "completed" {
			done++
		}
	}
	text := numberText(done) + "/" + numberText(len(m.live.plan)) + " plan"
	return m.screen.pad(m.screen.dockTheme().paint(roleDim, text), livePlanCells)
}

func (m *model) liveQueued() string {
	if len(m.queue) == 0 {
		return strings.Repeat(" ", liveQueueCells)
	}
	text := fmt.Sprintf("%s queued", numberText(len(m.queue)))
	return m.screen.pad(m.screen.dockTheme().paint(roleDim, text), liveQueueCells)
}

func countText(n int, word string) string {
	return numberText(n) + " " + word
}

func numberText(n int) string {
	if n > 99 {
		return "99+"
	}
	return strconv.Itoa(n)
}

func isToolItem(item rpc.Item) bool {
	switch item.Type {
	case "commandExecution", "fileChange", "mcpToolCall", "dynamicToolCall":
		return !isAdvisorItem(item)
	}
	return false
}

func (m *model) noticeShown() bool {
	return m.decideLive(terminalWidth(m.screen.width)).kind == liveKindNotice
}

func (m *model) liveText() string {
	return m.styledLive(m.layoutLive(terminalWidth(m.screen.width)))
}

func (m *model) visibleNoticeAt(free int) string {
	notice := m.noticeLine()
	if m.noticeAction != "" && m.noticePrinted && m.screen.cells(notice) > free {
		return m.noticeAction
	}
	return notice
}

func (m *model) noticeLine() string {
	return strings.ReplaceAll(m.notice, "\n", m.iconSet().separator)
}

func (m *model) decisionText() string {
	if queued := m.queuedAsks(); queued != "" {
		return queued
	}
	if len(m.approvals) > 0 {
		return m.decisionActivity()
	}
	switch m.thread.state {
	case stateAwaitingApproval:
		return "Needs approval"
	case stateAwaitingInput:
		return "Needs an answer"
	}
	return ""
}

func (m *model) decisionActivity() string {
	card := m.approvals[0].card
	switch {
	case card == nil:
		return "Needs approval"
	case card.askWaiting(m.now()):
		return "for the host"
	case card.sent:
		return "for the server"
	default:
		return "Needs an answer"
	}
}

func (m *model) activityText() string {
	return cmp.Or(m.toolActivity(), m.currentPlanStepText(), m.streamActivity())
}

func (m *model) toolActivity() string {
	for i := len(m.live.items) - 1; i >= 0; i-- {
		if !isToolItem(m.live.items[i].Item) {
			continue
		}
		if text := m.live.items[i].activity(m.iconSet().separator); text != "" {
			return text
		}
	}
	return ""
}

func (m *model) currentPlanStepText() string {
	for _, status := range [...]string{"inProgress", "pending"} {
		for _, step := range m.live.plan {
			if step.Status == status {
				return firstLine(sanitizeText(step.Step))
			}
		}
	}
	return ""
}

func (m *model) streamActivity() string {
	for i := len(m.live.items) - 1; i >= 0; i-- {
		if !isAdvisorItem(m.live.items[i].Item) {
			return m.live.items[i].activity(m.iconSet().separator)
		}
	}
	return ""
}

func activityLabel(item rpc.Item) string {
	switch item.Type {
	case "reasoning":
		return "Thinking"
	case "agentMessage":
		return "Writing"
	case "commandExecution":
		return "Running " + firstLine(sanitizeText(item.Command))
	case "fileChange":
		if len(item.Changes) == 0 {
			return "Editing files"
		}
		return "Editing " + item.Changes[0].Path
	case "mcpToolCall":
		return "Calling " + item.Server + "/" + item.Tool
	case "dynamicToolCall":
		if item.Tool == "task" {
			return "Subagent"
		}
		return item.Tool
	}
	return ""
}
