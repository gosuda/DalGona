package tui

import (
	"cmp"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/textinput"
)

const composerMaxRows = 6

type dockPlan struct {
	hairline bool
	live     bool
	band     bool
}

func (p dockPlan) total(rowCount, panelCount int) int {
	n := rowCount + panelCount
	for _, shown := range [...]bool{p.hairline, p.live, p.band} {
		if shown {
			n++
		}
	}
	return n
}

func (m *model) dock() ([]string, int, int) {
	if m.screen.height < 2 {
		return nil, 0, 0
	}
	panel := m.panelLines()
	budget := m.screen.height - 1
	editorLimit := min(composerMaxRows, max(1, m.screen.height-3))
	popupLimit := min(editorLimit, max(1, budget-len(panel)))
	rows, row, col := m.inputRows(m.screen.width, editorLimit, popupLimit)
	plan := planDockBands(len(rows), len(panel), budget)
	if !plan.live {
		rows, row, col = m.shortDockInput(rows, row, col)
	}
	lines := make([]string, 0, plan.total(len(rows), len(panel)))
	if plan.hairline {
		lines = append(lines, m.dockHeaderRow(terminalWidth(m.screen.width), len(panel) > 0))
		row++
	}
	if h := m.screen.hits; h != nil {
		h.editorY = len(lines)
		h.panelY = len(lines) + len(rows)
		h.panelRows = len(panel)
	}
	lines = append(lines, rows...)
	lines = append(lines, panel...)
	if plan.live {
		lines = append(lines, m.liveRow())
	}
	if plan.band {
		lines = append(lines, m.screen.fit(m.bandRow(), terminalWidth(m.screen.width)))
	}
	return guardCommitLines(lines), row, col
}

func (m *model) shortDockInput(rows []string, row, col int) ([]string, int, int) {
	word, tone := m.liveDiagnostic()
	if word == "" {
		return rows, row, col
	}
	room := terminalWidth(m.screen.width) - promptCells - 2
	if room < 1 {
		return rows, row, col
	}
	prefix := m.screen.truncate(word, room, "") + " "
	cells := m.screen.cells(prefix)
	rows, row, col = m.inputRows(m.screen.width-cells, len(rows), len(rows))
	rows[row] = m.screen.dockTheme().paint(tone, prefix) + rows[row]
	return rows, row, col + cells
}

func planDockBands(rowCount, panelCount, budget int) dockPlan {
	p := dockPlan{hairline: true, live: true, band: true}
	if p.total(rowCount, panelCount) > budget {
		p.hairline = false
	}
	if p.total(rowCount, panelCount) > budget {
		p.band = false
	}
	if p.total(rowCount, panelCount) > budget {
		p.live = false
	}
	return p
}

func (m *model) dockLines() []string {
	lines, _, _ := m.dock()
	return lines
}

func (m *model) dockHeaderRow(width int, panelShown bool) string {
	if m.thread.parentID != "" {
		w := width
		if panelShown {
			w = panelRowWidth(&m.screen)
		}
		return m.childBackHeaderRow(w)
	}
	if !panelShown {
		if line := m.hairlineHintRow(width); line != "" {
			return line
		}
		if line := m.keysHintRow(width, panelShown); line != "" {
			return line
		}
		return dockHairline(&m.screen, width)
	}
	if line := m.keysHintRow(panelRowWidth(&m.screen), panelShown); line != "" {
		return line
	}
	return dockHairline(&m.screen, panelRowWidth(&m.screen))
}

func (m *model) childBackHeaderRow(width int) string {
	if width <= 0 {
		return ""
	}
	s := &m.screen
	th := s.dockTheme()
	icons := s.iconSet()
	leadCells := s.cells(strings.Repeat(icons.rule, 2) + " ")
	if width <= leadCells+2 {
		label := "Back to " + sanitizeText(cmp.Or(m.thread.parentTitle, m.thread.parentID)) + icons.separator + "Alt+B"
		return s.fit(th.paint(roleDim, s.fit(label, width)), width)
	}
	return m.paintHairlineRow(width, m.childBackLabel(width-leadCells, icons.separator))
}

func (m *model) childBackLabel(avail int, sep string) string {
	s := &m.screen
	prefix := "Back to "
	parent := sanitizeText(cmp.Or(m.thread.parentTitle, m.thread.parentID))
	chord := sep + "Alt+B"
	base := prefix + parent + chord
	if s.cells(base) <= avail {
		return base + m.childHintSuffix(avail-s.cells(base), sep)
	}
	if room := avail - s.cells(prefix) - s.cells(chord); room >= 1 {
		return prefix + s.fit(parent, room) + chord
	}
	return s.fit(base, avail)
}

func (m *model) panelOpen() bool {
	return m.machines != nil || m.hasDecision() || m.list != nil || m.settings != nil || m.login != nil || m.help != nil || m.info != nil
}

func (m *model) inputRows(width, limit, popupLimit int) ([]string, int, int) {
	if m.help != nil {
		line, col := m.draftLine(width)
		return []string{line}, 0, col
	}
	if m.machines != nil {
		text, cursor := m.machineInput(width)
		return []string{text}, 0, cursor
	}
	if m.popupShown() {
		return m.editorRows(width, popupLimit)
	}
	if !m.panelOpen() {
		return m.editorRows(width, limit)
	}
	line, col := m.panelInputLine(width)
	return []string{line}, 0, col
}

func (m *model) pickerOpen() bool {
	return len(m.approvals) == 0 && m.confirm == nil && m.list != nil
}

func (m *model) textMode() inputMode {
	if m.panelCommandFocused() {
		return inputPrompt
	}
	if m.typingAnswer() {
		return inputAnswer
	}
	if m.approvalSteerable() {
		return inputPrompt
	}
	if m.pickerOpen() {
		if m.list.pending != "" {
			return inputTarget
		}
		return inputFilter
	}
	if m.loginTyping() {
		return inputAPIKey
	}
	if m.infoTyping() {
		return inputInfo
	}
	return m.input.mode
}

func (m *model) hasStaticOverlay() bool {
	return m.review != nil || m.confirm != nil || m.help != nil || m.settings != nil
}

func (m *model) composerInputBlocked() bool {
	if m.hasStaticOverlay() || (m.info != nil && !m.infoTyping()) {
		return true
	}
	if len(m.approvals) > 0 && (m.approvals[0].card != nil || !m.canSteerApproval()) {
		return true
	}
	return m.login != nil && !m.loginTyping()
}

func (m *model) promptGlyph() string {
	if m.textMode() == inputShell {
		if m.input.shellExcluded {
			return "!!"
		}
		return m.iconSet().inputLabel(inputShell)
	}
	return m.iconSet().inputLabel(inputPrompt)
}

func (m *model) panelInputLine(width int) (string, int) {
	if card := m.activeAsk(); card != nil && !m.panelCommandFocused() {
		if card.ask.edit != "" && !m.approvals[0].steer {
			return m.askFieldLine(card, width)
		}
		return m.draftLine(width)
	}
	switch mode := m.textMode(); mode {
	case inputPrompt, inputShell:
		return m.draftLine(width)
	case inputFilter, inputTarget, inputAnswer, inputAPIKey, inputInfo:
		return m.fieldLine(mode, width)
	}
	return m.draftLine(width)
}

func (m *model) draftLine(width int) (string, int) {
	first := m.screen.expand(m.input.composer.firstLine())
	prompt := m.screen.dockTheme().hueText(threadHue(m.thread.id), m.promptGlyph())
	line := m.screen.fit(prompt+first, terminalWidth(width))
	return line, min(promptCells+m.screen.cells(first), terminalWidth(width))
}

func (m *model) fieldLine(mode inputMode, width int) (string, int) {
	label := m.fieldLabel(mode)
	text := m.input.field.text
	if mode == inputAPIKey {
		text = []rune(strings.Repeat("*", len(text)))
	}
	room := terminalWidth(width) - m.screen.cells(label)
	window, caret := fieldWindow(&m.screen, text, m.input.field.cursor, room)
	return m.screen.fit(label+window, terminalWidth(width)), m.screen.cells(label) + caret
}

func (m *model) fieldLabel(mode inputMode) string {
	if mode == inputTarget {
		return reviewLabel(m.list.pending) + ": "
	}
	if mode == inputAPIKey && m.login != nil && m.login.phase == loginWaiting {
		return "Code or URL: "
	}
	if mode == inputInfo && m.info != nil && m.info.inputLabel != "" {
		return m.info.inputLabel
	}
	return m.iconSet().inputLabel(mode)
}

type fieldClusters struct {
	source string
	stops  []int
}

func fieldWindow(s *screenState, text []rune, cursor, room int) (string, int) {
	field := fieldClusters{source: string(text)}
	at := len(string(text[:cursor]))
	if s.cells(displayText(field.source)) <= room {
		return s.expandDisplay(field.source), s.cells(displayText(field.source[:at]))
	}
	field.stops = textinput.Boundaries(field.source)
	caret, _ := slices.BinarySearch(field.stops, at)
	left, right := field.grow(s, caret, room)
	prefix := ""
	if left > 0 {
		prefix = "..."
	}
	return s.expand(field.window(left, right)), s.cells(prefix + displayText(field.source[field.stops[left]:field.stops[caret]]))
}

func (f fieldClusters) grow(s *screenState, caret, room int) (int, int) {
	left, right := caret, caret
	for grown := true; grown; {
		grown = false
		if right < len(f.stops)-1 && s.cells(f.window(left, right+1)) <= room {
			right++
			grown = true
		}
		if left > 0 && s.cells(f.window(left-1, right)) <= room {
			left--
			grown = true
		}
	}
	return left, right
}

func (f fieldClusters) window(left, right int) string {
	var window strings.Builder
	if left > 0 {
		window.WriteString("...")
	}
	window.WriteString(displayText(f.source[f.stops[left]:f.stops[right]]))
	if right < len(f.stops)-1 {
		window.WriteString("...")
	}
	return window.String()
}

func (m *model) editorRows(width, limit int) ([]string, int, int) {
	lines, row, col := m.input.composer.layout(&m.screen, width, m.draftSpans(), m.screen.dockTheme())
	start := max(0, row-limit+1)
	end := min(len(lines), start+limit)
	if h := m.screen.hits; h != nil {
		h.editorStart = start
		h.editorRows = end - start
		h.editorWidth = width
		h.editorCaret = row
	}
	prompt := m.screen.dockTheme().hueText(threadHue(m.thread.id), m.promptGlyph())
	rows := make([]string, 0, end-start)
	for i := start; i < end; i++ {
		lead := strings.Repeat(" ", promptCells)
		if i == 0 {
			lead = prompt
		}
		rows = append(rows, m.screen.fit(lead+lines[i], terminalWidth(width)))
	}
	return rows, row - start, col + promptCells
}

func (m *model) decisionLines() []string {
	if m.approvals[0].card != nil {
		return m.questionLines(panelRowWidth(&m.screen), panelRows(panelAsk, m.screen.height))
	}
	return framePanel(&m.screen, m.approvalPanel(), panelRows(panelApproval, m.screen.height))
}

func (m *model) panelLines() []string {
	switch {
	case m.help != nil:
		return framePanel(&m.screen, m.helpView(), panelRows(panelHelp, m.screen.height))
	case m.machines != nil:
		panel := m.machines.view(&m.screen)
		return framePanel(&m.screen, panel, panelRows(panel.layout, m.screen.height))
	case len(m.approvals) > 0:
		return m.decisionLines()
	case m.confirm != nil:
		return framePanel(&m.screen, m.confirmPanel(), panelRows(panelConfirm, m.screen.height))
	case m.list != nil:
		return framePanel(&m.screen, m.listPanelView(), panelRows(panelList, m.screen.height))
	default:
		return m.panelOverlayLines()
	}
}

func (m *model) panelOverlayLines() []string {
	switch {
	case m.popupShown():
		return m.popupLines()
	case m.settings != nil:
		return framePanel(&m.screen, m.settingsView(), panelRows(panelSettings, m.screen.height))
	case m.login != nil:
		return framePanel(&m.screen, m.loginPanelView(), panelRows(panelLogin, m.screen.height))
	case m.info != nil:
		return framePanel(&m.screen, m.infoView(), panelRows(panelHelp, m.screen.height))
	default:
		return nil
	}
}

func (m model) dockView() tea.View {
	lines, row, col := m.dock()
	view := tea.NewView(strings.Join(lines, "\n"))
	view.ReportFocus = true
	view.Cursor = tea.NewCursor(min(col, max(0, m.screen.width-1)), row)
	view.Cursor.Blink = m.screen.motion
	return view
}
