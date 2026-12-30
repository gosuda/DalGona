package tui

import (
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/gosuda/marksani"
	marksanimath "github.com/gosuda/marksani/math"
	"github.com/gosuda/marksani/termmath"
)

func (m *model) contentWidth() int {
	return max(1, terminalWidth(m.screen.width)-len(rowGutter))
}

func (m *model) documentBlockRows(block marksani.Block) []string {
	return m.documentBlockRowsSource(block, "")
}

func (m *model) documentBlockRowsSource(block marksani.Block, source string) []string {
	rows := m.blockContentRows(block, m.contentWidth())
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		if row == "" {
			out = append(out, "")
			continue
		}
		out = append(out, rowGutter+row)
	}
	return out
}

func (m *model) documentTailRows(blocks []marksani.Block) []string {
	return m.documentTailRowsSource(blocks, "")
}

func (m *model) documentTailRowsSource(blocks []marksani.Block, source string) []string {
	width := m.contentWidth()
	var rows []string
	for _, block := range blocks {
		content := m.blockContentRows(block, width)
		if len(content) == 0 {
			continue
		}
		if len(rows) > 0 {
			rows = append(rows, "")
		}
		rows = append(rows, content...)
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		if row == "" {
			out = append(out, "")
			continue
		}
		out = append(out, rowGutter+row)
	}
	return out
}

func (m *model) blockContentRows(block marksani.Block, width int) []string {
	width = max(1, width)
	if rows, handled := m.leafBlockRows(block, width); handled {
		return rows
	}
	return m.compositeBlockRows(block, width)
}

func (m *model) leafBlockRows(block marksani.Block, width int) ([]string, bool) {
	switch block.Kind {
	case marksani.Paragraph, marksani.Literal:
		return m.inlineLines(block.Runs, width), true
	case marksani.Heading:
		return m.headingLines(block.Runs, width), true
	case marksani.Rule:
		return []string{m.ruleRow(width)}, true
	case marksani.CodeBlock:
		return m.codeBlockRows(block, width), true
	case marksani.Formula:
		return m.formulaBlockRows(block, width), true
	case marksani.Diagram:
		return m.diagramBlockRows(block, width), true
	case marksani.Trivia:
		return nil, true
	case marksani.Quote, marksani.UnorderedList, marksani.OrderedList, marksani.ListItem, marksani.Table, marksani.TableHeader, marksani.TableRow, marksani.TableCell:
		return nil, false
	}
	return nil, false
}

func (m *model) compositeBlockRows(block marksani.Block, width int) []string {
	switch block.Kind {
	case marksani.Quote:
		return m.quoteRows(block, width)
	case marksani.UnorderedList, marksani.OrderedList:
		return m.listRowsMode(block, width, block.Kind == marksani.OrderedList)
	case marksani.ListItem:
		return m.tightListItemRows(block, "", width)
	case marksani.Table:
		return m.tableRows(block, width)
	case marksani.TableHeader, marksani.TableRow, marksani.TableCell:
		return m.unknownBlockRows(block, width)
	case marksani.Paragraph, marksani.Heading, marksani.Rule, marksani.CodeBlock, marksani.Formula, marksani.Diagram, marksani.Literal, marksani.Trivia:
		return m.unknownBlockRows(block, width)
	}
	return m.unknownBlockRows(block, width)
}

func (m *model) ruleRow(width int) string {
	ch := "─"
	if m.iconSet().ascii {
		ch = "-"
	}
	return m.subtleText(strings.Repeat(ch, min(width, 48)))
}

func (m *model) quoteRows(block marksani.Block, width int) []string {
	bar := "│ "
	if m.iconSet().ascii {
		bar = "| "
	}
	inner := max(1, width-m.screen.cells(bar))
	var out []string
	for _, child := range block.Children {
		rows := m.blockContentRows(child, inner)
		if len(rows) == 0 {
			continue
		}
		if len(out) > 0 {
			out = append(out, m.subtleText(strings.TrimRight(bar, " ")))
		}
		for _, row := range rows {
			if row == "" {
				out = append(out, m.subtleText(strings.TrimRight(bar, " ")))
				continue
			}
			out = append(out, m.subtleText(bar)+row)
		}
	}
	if len(out) == 0 {
		return m.inlineLines(block.Runs, width)
	}
	return out
}

func (m *model) listRowsMode(block marksani.Block, width int, ordered bool) []string {
	var out []string
	for i, item := range block.Children {
		marker := m.listMarker(block, item, i, ordered)
		var rows []string
		if block.Tight {
			rows = m.tightListItemRows(item, marker, width)
		} else {
			rows = m.looseListItemRows(item, marker, width)
		}
		if len(rows) == 0 {
			continue
		}
		if len(out) > 0 && !block.Tight {
			out = append(out, "")
		}
		out = append(out, rows...)
	}
	if len(out) == 0 {
		return m.inlineLines(block.Runs, width)
	}
	return out
}

func (m *model) listMarker(block marksani.Block, item marksani.Block, index int, ordered bool) string {
	if item.Task != "" {
		if m.iconSet().ascii {
			if item.Task == marksani.TaskDone {
				return "[x] "
			}
			return "[ ] "
		}
		if item.Task == marksani.TaskDone {
			return "☑ "
		}
		return "☐ "
	}
	if !ordered {
		if m.iconSet().ascii {
			return "- "
		}
		return "• "
	}
	start := block.StartNumber
	if start < 1 {
		start = 1
	}
	return strconv.Itoa(start+index) + ". "
}

func (m *model) tightListItemRows(item marksani.Block, marker string, width int) []string {
	return m.listItemRowsMode(item, marker, width, true)
}

func (m *model) looseListItemRows(item marksani.Block, marker string, width int) []string {
	return m.listItemRowsMode(item, marker, width, false)
}

func (m *model) listItemRowsMode(item marksani.Block, marker string, width int, tight bool) []string {
	markerCells := m.screen.cells(marker)
	inner := max(1, width-markerCells)
	padding := strings.Repeat(" ", markerCells)
	var out []string
	if len(item.Children) == 0 {
		out = appendListItemRows(out, m.inlineLines(item.Runs, inner), marker, padding)
		return out
	}
	for _, child := range item.Children {
		rows := m.blockContentRows(child, inner)
		if len(out) > 0 && !tight && len(rows) > 0 {
			out = append(out, "")
		}
		out = appendListItemRows(out, rows, marker, padding)
	}
	return out
}

func appendListItemRows(out []string, rows []string, marker, padding string) []string {
	for i, row := range rows {
		prefix := padding
		if i == 0 && len(out) == 0 {
			prefix = marker
		}
		if row == "" {
			out = append(out, "")
			continue
		}
		out = append(out, prefix+row)
	}
	return out
}

func runsPlainText(runs []marksani.Run) string {
	var out strings.Builder
	for _, run := range runs {
		switch run.Kind {
		case marksani.SoftBreak:
			out.WriteString(" ")
		case marksani.HardBreak:
			out.WriteString("\n")
		case marksani.Text, marksani.InlineCode, marksani.Image, marksani.InlineFormula:
			out.WriteString(run.Text)
		default:
			out.WriteString(run.Text)
		}
	}
	return out.String()
}

func (m *model) codeBlockRows(block marksani.Block, width int) []string {
	var out []string
	fenced := block.Fence != ""
	if fenced {
		for _, row := range m.screen.wrap(m.subtleText("```"+sanitizeText(block.Language)), width) {
			out = append(out, trimRowEnd(row))
		}
	}
	if text := runsPlainText(block.Runs); text != "" {
		for line := range strings.SplitSeq(text, "\n") {
			styled := m.highlightCodeLine(sanitizeText(line))
			out = append(out, m.screen.wrap(styled, width)...)
		}
	}
	if block.Fence == marksani.ClosedFence {
		out = append(out, m.subtleText("```"))
	}
	return out
}

var codeKeywords = map[string]bool{
	"as": true, "async": true, "await": true, "break": true, "case": true,
	"chan": true, "class": true, "const": true, "continue": true, "defer": true,
	"def": true, "default": true, "delete": true, "do": true, "else": true,
	"end": true, "except": true, "false": true, "fallthrough": true, "fn": true,
	"for": true, "from": true, "func": true, "go": true, "goto": true, "if": true,
	"import": true, "in": true, "instanceof": true, "interface": true, "let": true,
	"map": true, "mut": true, "new": true, "nil": true, "None": true, "null": true,
	"of": true, "package": true, "pub": true, "range": true, "return": true,
	"select": true, "self": true, "struct": true, "switch": true, "then": true,
	"this": true, "true": true, "type": true, "typeof": true, "var": true,
	"while": true, "with": true, "yield": true, "False": true, "True": true,
}

func (m *model) highlightCodeLine(line string) string {
	if line == "" {
		return ""
	}
	th := m.screen.theme
	var out strings.Builder
	for i := 0; i < len(line); {
		if codeCommentStart(line, i) {
			end, terminal := codeCommentEnd(line, i)
			out.WriteString(th.paintSubtle(line[i:end]))
			if terminal {
				break
			}
			i = end
			continue
		}
		rendered, next := m.highlightCodeToken(line, i)
		out.WriteString(rendered)
		i = next
	}
	return out.String()
}

func codeCommentStart(line string, i int) bool {
	rest := line[i:]
	return strings.HasPrefix(rest, "//") || strings.HasPrefix(rest, "/*") || line[i] == '#' && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t')
}

func (m *model) highlightCodeToken(line string, i int) (string, int) {
	th := m.screen.theme
	switch c := line[i]; {
	case codeQuoteByte(c):
		end := codeStringEnd(line, i)
		return th.paint(roleText, line[i:end]), end
	case codeDigitByte(c):
		end := codeNumberEnd(line, i)
		return th.paint(roleDim, line[i:end]), end
	case codeIdentStartByte(c):
		return m.highlightIdentToken(line, i)
	default:
		return string([]byte{c}), i + 1
	}
}

func codeNumberEnd(line string, start int) int {
	end := start + 1
	for end < len(line) && codeNumberByte(line[end]) {
		end++
	}
	return end
}

func (m *model) highlightIdentToken(line string, i int) (string, int) {
	th := m.screen.theme
	end := i + 1
	for end < len(line) && codeIdentByte(line[end]) {
		end++
	}
	word := line[i:end]
	if codeKeywords[word] {
		return th.paintBold(roleAccentText, word), end
	}
	return m.screen.theme.paint(roleText, word), end
}

func codeCommentEnd(line string, start int) (int, bool) {
	rest := line[start:]
	if strings.HasPrefix(rest, "/*") {
		if end := strings.Index(rest[2:], "*/"); end >= 0 {
			return start + end + 4, false
		}
		return len(line), true
	}
	return len(line), true
}

func codeStringEnd(line string, start int) int {
	quote := line[start]
	for j := start + 1; j < len(line); j++ {
		if line[j] == '\\' && quote != '`' {
			j++
			continue
		}
		if line[j] == quote {
			return j + 1
		}
	}
	return len(line)
}

func codeQuoteByte(c byte) bool {
	return c == '"' || c == '\'' || c == '`'
}

func codeDigitByte(c byte) bool {
	return c >= '0' && c <= '9'
}

func codeIdentStartByte(c byte) bool {
	return c == '_' || c == '$' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func codeNumberByte(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '.' || c == '_'
}

func codeIdentByte(c byte) bool {
	return c == '_' || c == '$' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

func formulaText(source string) string {
	if source == "" {
		return ""
	}
	parsed, err := marksanimath.Parse(source)
	if err != nil {
		return source
	}
	if text := termmath.Linearize(parsed).Text; text != "" {
		return text
	}
	return source
}

func runFormulaText(run marksani.Run) string {
	if run.Reason == marksani.ReasonUnclosedFormula {
		return run.Text
	}
	return formulaText(run.Text)
}

func (m *model) formulaBlockRows(block marksani.Block, width int) []string {
	source := runsPlainText(block.Runs)
	if block.Fence == marksani.OpenFence {
		return m.wrapPlainLines(source, width)
	}
	return m.wrapPlainLines(formulaText(source), width)
}

func (m *model) diagramBlockRows(block marksani.Block, width int) []string {
	source := runsPlainText(block.Runs)
	head := "diagram " + sanitizeText(block.Language) + m.iconSet().separator + "source"
	rows := []string{m.subtleText(head)}
	return append(rows, m.wrapPlainLines(source, width)...)
}

func (m *model) wrapPlainLines(text string, width int) []string {
	var out []string
	for line := range strings.SplitSeq(sanitizeText(text), "\n") {
		line = strings.TrimRight(line, " \t")
		for _, row := range m.screen.wrap(line, width) {
			out = append(out, trimRowEnd(row))
		}
	}
	return out
}

func (m *model) unknownBlockRows(block marksani.Block, width int) []string {
	text := blockPlainText(block)
	if strings.TrimSpace(text) == "" {
		text = "[" + string(block.Kind) + "]"
	}
	return m.wrapPlainLines(text, width)
}

const tableSeparator = " | "

type tableCell struct {
	text  string
	links []linkSpan
	align marksani.Alignment
}

func tableGrid(block marksani.Block) [][]tableCell {
	var grid [][]tableCell
	for _, rowBlock := range block.Children {
		var row []tableCell
		for _, cell := range rowBlock.Children {
			text, links := cellTableText(cell)
			row = append(row, tableCell{text: text, links: links, align: cell.Align})
		}
		if len(row) == 0 && len(rowBlock.Runs) > 0 {
			text, links := cellTableText(rowBlock)
			row = append(row, tableCell{text: text, links: links})
		}
		if len(row) > 0 {
			grid = append(grid, row)
		}
	}
	return grid
}

func (m *model) tableRows(block marksani.Block, width int) []string {
	grid := tableGrid(block)
	if len(grid) == 0 {
		return m.unknownBlockRows(block, width)
	}
	widths := m.tableWidths(grid, width)
	out := make([]string, 0, len(grid))
	paint := m.screen.theme.paintBold
	for _, row := range grid {
		if widths != nil {
			out = m.appendTableRow(out, row, widths, paint)
		} else {
			out = m.appendStackedCells(out, row, width, paint)
		}
		paint = m.screen.theme.paint
	}
	return out
}

func (m *model) appendStackedCells(out []string, row []tableCell, width int, paint func(role, string) string) []string {
	for i := range row {
		if i > 0 {
			out = append(out, m.subtleText("|"))
		}
		out = m.appendTableRow(out, row[i:i+1], []int{width}, paint)
	}
	return out
}

func cellTableText(block marksani.Block) (string, []linkSpan) {
	text, links := runsTableText(block.Runs)
	if text == "" && len(block.Children) > 0 {
		text = sanitizeText(blocksPlainText(block.Children))
		links = nil
	}
	return collapseTableText(text, links)
}

func runsTableText(runs []marksani.Run) (string, []linkSpan) {
	var out strings.Builder
	var links []linkSpan
	for _, run := range runs {
		start := out.Len()
		switch run.Kind {
		case marksani.SoftBreak:
			out.WriteString(" ")
		case marksani.HardBreak:
			out.WriteString("\n")
		case marksani.Text, marksani.InlineCode, marksani.Image, marksani.InlineFormula:
			out.WriteString(sanitizeText(run.Text))
		default:
			out.WriteString(sanitizeText(run.Text))
		}
		if run.Link != "" && out.Len() > start {
			links = append(links, linkSpan{start: start, end: out.Len(), open: ansi.SetHyperlink(run.Link)})
		}
	}
	return out.String(), links
}

func collapseTableText(text string, links []linkSpan) (string, []linkSpan) {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return "", nil
	}
	positions, collapsed := collapseTableFields(text, fields)
	return collapsed, remapTableLinks(positions, links)
}

func collapseTableFields(text string, fields []string) ([]int, string) {
	positions := make([]int, len(text)+1)
	for i := range positions {
		positions[i] = -1
	}
	var out strings.Builder
	search := 0
	for i, field := range fields {
		at := strings.Index(text[search:], field) + search
		if i > 0 {
			out.WriteByte(' ')
		}
		base := out.Len()
		out.WriteString(field)
		for offset := range len(field) + 1 {
			positions[at+offset] = base + offset
		}
		search = at + len(field)
	}
	return fillTablePositions(positions), out.String()
}

func fillTablePositions(positions []int) []int {
	positions[0] = max(positions[0], 0)
	last := 0
	for i, position := range positions {
		if position >= 0 {
			last = position
		} else {
			positions[i] = last
		}
	}
	return positions
}

func remapTableLinks(positions []int, links []linkSpan) []linkSpan {
	collapsed := make([]linkSpan, 0, len(links))
	for _, span := range links {
		span.start = positions[span.start]
		span.end = positions[span.end]
		if span.end > span.start {
			collapsed = append(collapsed, span)
		}
	}
	return collapsed
}

func (m *model) tableWidths(grid [][]tableCell, width int) []int {
	cols := 0
	for _, row := range grid {
		cols = max(cols, len(row))
	}
	widths := make([]int, cols)
	for _, row := range grid {
		for i, cell := range row {
			widths[i] = max(widths[i], m.screen.cells(cell.text))
		}
	}
	available := width - (cols-1)*len(tableSeparator)
	if total(widths) <= available {
		return widths
	}
	minimum := make([]int, cols)
	for _, row := range grid {
		for i, cell := range row {
			for text := cell.text; text != ""; {
				seq, cells := m.screen.step(text)
				minimum[i] = max(minimum[i], cells)
				text = text[len(seq):]
			}
		}
	}
	return fitTableWidths(widths, minimum, available)
}

func fitTableWidths(widths, minimum []int, available int) []int {
	if total(minimum) > available {
		return nil
	}
	limit := sort.Search(available+1, func(limit int) bool {
		used := 0
		for i, w := range widths {
			used += max(minimum[i], min(w, limit))
		}
		return used >= available
	})
	excess := -available
	for i, w := range widths {
		widths[i] = max(minimum[i], min(w, limit))
		excess += widths[i]
	}
	for i, w := range widths {
		if excess == 0 {
			break
		}
		if w == limit && w > minimum[i] {
			widths[i]--
			excess--
		}
	}
	return widths
}

func total(values []int) int {
	sum := 0
	for _, value := range values {
		sum += value
	}
	return sum
}

func (m *model) tableCellLines(cell tableCell, width int) []string {
	text := cell.text
	width = max(1, width)
	var lines []string
	if width < len("<U+0000>") && strings.Contains(text, "<U+") {
		lines = m.screen.wrapLine(text, width, plainSpace)
	} else {
		lines = m.screen.wrap(text, width)
	}
	if len(cell.links) == 0 {
		return lines
	}
	starts := m.screen.rowStarts(text, lines, 0)
	links := budgetLinks(starts, cell.links, 4096)
	for index, rowText := range lines {
		lines[index], links = annotateRow(rowText, starts[index], links)
	}
	return lines
}

func (m *model) appendTableRow(out []string, row []tableCell, widths []int, paint func(role, string) string) []string {
	lines := make([][]string, len(row))
	height := 0
	for i, w := range widths {
		if i >= len(row) {
			break
		}
		lines[i] = m.tableCellLines(row[i], w)
		height = max(height, len(lines[i]))
	}
	separator := m.subtleText(tableSeparator)
	parts := make([]string, len(widths))
	for line := range height {
		for i, w := range widths {
			text := ""
			var align marksani.Alignment
			if i < len(row) && line < len(lines[i]) {
				text = lines[i][line]
				align = row[i].align
			}
			parts[i] = paint(roleText, m.padTableText(text, w, align))
		}
		out = append(out, trimRowEnd(strings.Join(parts, separator)))
	}
	return out
}

func (m *model) padTableText(text string, width int, align marksani.Alignment) string {
	gap := width - m.screen.cells(text)
	if gap <= 0 {
		return text
	}
	switch align {
	case marksani.AlignRight:
		return strings.Repeat(" ", gap) + text
	case marksani.AlignCenter:
		left := gap / 2
		return strings.Repeat(" ", left) + text + strings.Repeat(" ", gap-left)
	case marksani.AlignLeft:
		return text + strings.Repeat(" ", gap)
	default:
		return text + strings.Repeat(" ", gap)
	}
}

type inlineSegment struct {
	text string
	run  marksani.Run
}

func (m *model) inlineLines(runs []marksani.Run, width int) []string {
	return m.inlineLinesMode(runs, width, false)
}

func (m *model) headingLines(runs []marksani.Run, width int) []string {
	return m.inlineLinesMode(runs, width, true)
}

func (m *model) inlineLinesMode(runs []marksani.Run, width int, forceBold bool) []string {
	var out []string
	for _, line := range inlineLogicalLines(runs) {
		out = append(out, m.renderInlineLineMode(line, width, forceBold)...)
	}
	return out
}

func inlineLogicalLines(runs []marksani.Run) [][]inlineSegment {
	lines := [][]inlineSegment{{}}
	for _, run := range runs {
		switch run.Kind {
		case marksani.SoftBreak:
			lines[len(lines)-1] = append(lines[len(lines)-1], inlineSegment{text: " ", run: run})
		case marksani.HardBreak:
			lines = append(lines, nil)
		case marksani.Text, marksani.InlineCode, marksani.Image, marksani.InlineFormula:
			lines = appendInlineLogicalLines(lines, run)
		default:
			lines = appendInlineLogicalLines(lines, run)
		}
	}
	return lines
}

func appendInlineLogicalLines(lines [][]inlineSegment, run marksani.Run) [][]inlineSegment {
	parts := strings.Split(runDisplayText(run), "\n")
	for i, part := range parts {
		if i > 0 {
			lines = append(lines, nil)
		}
		lines[len(lines)-1] = append(lines[len(lines)-1], inlineSegment{text: part, run: run})
	}
	return lines
}

func runDisplayText(run marksani.Run) string {
	switch run.Kind {
	case marksani.InlineFormula:
		return runFormulaText(run)
	case marksani.Image:
		if label := sanitizeText(run.Text); label != "" {
			return label
		}
		return "image"
	case marksani.Text, marksani.InlineCode, marksani.SoftBreak, marksani.HardBreak:
		return run.Text
	}
	return run.Text
}

func (m *model) renderInlineLineMode(line []inlineSegment, width int, forceBold bool) []string {
	line = trimInlineLineEnd(line)
	if len(line) == 0 {
		return []string{""}
	}
	var styled strings.Builder
	var links []linkSpan
	for _, segment := range line {
		start := styled.Len()
		rendered := m.styledSegmentMode(segment, forceBold)
		styled.WriteString(rendered)
		if rendered != "" && segment.run.Link != "" {
			links = append(links, linkSpan{start: start, end: styled.Len(), open: ansi.SetHyperlink(segment.run.Link)})
		}
	}
	if styled.Len() == 0 {
		return []string{""}
	}
	text := styled.String()
	rows := m.screen.wrap(text, width)
	links = mergeInlineLinks(links)
	if len(links) != 0 {
		starts := m.screen.rowStarts(text, rows, 0)
		links = budgetLinks(starts, links, 4096)
		for i, row := range rows {
			rows[i], links = annotateRow(row, starts[i], links)
		}
	}
	var out []string
	for _, row := range rows {
		out = append(out, trimRowEnd(row))
	}
	return out
}

func mergeInlineLinks(links []linkSpan) []linkSpan {
	out := links[:0]
	for _, span := range links {
		if len(out) != 0 {
			last := &out[len(out)-1]
			if last.end == span.start && last.open == span.open {
				last.end = span.end
				continue
			}
		}
		out = append(out, span)
	}
	return out
}

func trimInlineLineEnd(line []inlineSegment) []inlineSegment {
	for len(line) > 0 {
		last := &line[len(line)-1]
		last.text = strings.TrimRight(last.text, " \t")
		if last.text != "" {
			return line
		}
		line = line[:len(line)-1]
	}
	return line
}

func (m *model) styledSegmentMode(segment inlineSegment, forceBold bool) string {
	text := sanitizeText(segment.text)
	if text == "" {
		return ""
	}
	switch segment.run.Kind {
	case marksani.InlineCode:
		return m.screen.theme.paintBold(roleText, text)
	case marksani.InlineFormula:
		return m.screen.theme.paint(roleText, text)
	case marksani.Image:
		return m.screen.theme.paintSubtle(text)
	case marksani.Text, marksani.SoftBreak, marksani.HardBreak:
		return m.stylePaintMode(text, segment.run, forceBold)
	}
	return m.stylePaintMode(text, segment.run, forceBold)
}

func (m *model) stylePaintMode(text string, run marksani.Run, forceBold bool) string {
	th := m.screen.theme
	paintRole := roleText
	if run.Link != "" {
		paintRole = roleAccentText
	}
	ink := th.codes(paintRole)
	codes := paintStyleCodes(run, forceBold, th, paintRole, ink)
	if len(codes) == 0 {
		return text
	}
	return sgr(codes) + text + reset
}

func paintStyleCodes(run marksani.Run, forceBold bool, th theme, paintRole role, ink []string) []string {
	var codes []string
	if wantsBoldPaint(run, forceBold, th, paintRole, len(ink) == 0) {
		codes = append(codes, "1")
	}
	if run.Style&marksani.Emphasis != 0 && th.hasTextColour() {
		codes = append(codes, "3")
	}
	if run.Style&marksani.Strike != 0 && th.hasTextColour() {
		codes = append(codes, "9")
	}
	if (run.Link != "" || run.Style&marksani.Linked != 0) && th.hasTextColour() {
		codes = append(codes, "4")
	}
	codes = append(codes, ink...)
	return codes
}

func wantsBoldPaint(run marksani.Run, forceBold bool, th theme, paintRole role, noInk bool) bool {
	return run.Style&marksani.Strong != 0 || forceBold || (run.Style&marksani.Emphasis != 0 && !th.hasTextColour()) || noInk && (th.fallback[paintRole] || paintRole == roleAccentText || !th.known && paintRole == roleFailedText)
}

var rowEndPadding = regexp.MustCompile(`(?:[ \t]|\x1b\[[0-9;]*m)+$`)

func trimRowEnd(row string) string {
	pad := rowEndPadding.FindStringIndex(row)
	if pad == nil {
		return row
	}
	kept := row[:pad[0]]
	if strings.Contains(kept, "\x1b") {
		return kept + reset
	}
	return kept
}
