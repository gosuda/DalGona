package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
)

const (
	askWaitStatus   = "Waiting for the host"
	askReviewIndent = 2
)

type askView struct {
	card                     *questionCard
	s                        *screenState
	rail, marker, panel      string
	width, height, hue       int
	armed, steering, waiting bool
	body, footer             []string
	focus, end, top, limit   int
	options                  map[int]int
}

func (c *questionCard) countdown(now time.Time) string {
	left := max(c.deadline.Sub(now), 0)
	seconds := (left + time.Second - 1) / time.Second
	return fmt.Sprintf("%d:%02d", seconds/60, seconds%60)
}

func (m *model) askLiveStatus() string {
	card := m.activeAsk()
	if card == nil {
		return ""
	}
	rows := panelRows(panelAsk, m.screen.height)
	if card.askWaiting(m.now()) {
		if rows == 0 || m.hint.pending == "mouse" {
			return "0:00 · " + askWaitStatus
		}
		return ""
	}
	if !card.sent && rows < 4 && m.notice == "" && m.hint.text == "" {
		return questionTimeout(card.params.Questions)
	}
	return ""
}

func (m *model) queuedAsks() string {
	if len(m.approvals) < 2 {
		return ""
	}
	var clocks []string
	for _, open := range m.approvals[1:] {
		if open.card != nil && open.card.ask != nil {
			clocks = append(clocks, open.card.countdown(m.now()))
		}
	}
	if len(clocks) == 0 {
		if m.activeAsk() != nil {
			return countText(len(m.approvals)-1, "queued")
		}
		return ""
	}
	return countText(len(m.approvals)-1, "queued") + " · " + strings.Join(clocks, " ")
}

func (m *model) scrollAsk(card *questionCard, key string) bool {
	var delta int
	switch {
	case key == "pgup":
		delta = -1
	case key == "pgdown":
		delta = 1
	case card.ask.panel == "preview":
		delta = panelScrollStep(key)
	}
	if delta == 0 {
		return false
	}
	v := m.askLayout(panelRowWidth(&m.screen), panelRows(panelAsk, m.screen.height), m.now())
	if key == "pgup" || key == "pgdown" {
		delta *= max(v.height-len(v.footer)-2, 1)
	}
	if top := min(max(v.top+delta, 0), v.limit); top != v.top {
		card.ask.scroll = top
		card.ask.inputSeq++
	}
	return true
}

func (m *model) askLayout(width, rows int, now time.Time) askView {
	open := &m.approvals[0]
	v := askView{card: open.card, s: &m.screen, width: min(width, panelRowCells), height: rows, hue: threadHue(m.thread.id), armed: m.decisionArmed(open.armedAt), steering: open.steer}
	v.waiting = v.card.askWaiting(now)
	if !v.waiting || v.card.ask.panel == "preview" {
		v.panel = v.card.ask.panel
	}
	v.marker = cursorRail(v.s)
	v.rail = v.s.pad(cardRail(v.s), v.s.cells(v.marker))
	v.askBody()
	v.askFooter()
	avail := max(rows-1-len(v.footer), 0)
	v.limit = max(len(v.body)-avail, 0)
	v.top = v.card.ask.scroll
	if v.top < 0 {
		v.top = max(0, min(v.focus, v.end-avail))
	}
	v.top = min(v.top, v.limit)
	return v
}

func (v *askView) lines(now time.Time) []string {
	if v.height <= 0 {
		return nil
	}
	head := v.header(now)
	if v.height == 1 {
		return []string{head}
	}
	end := min(len(v.body), v.top+v.height-1-len(v.footer))
	for row, index := range v.options {
		if row >= v.top && row < end {
			v.s.hits.item(row-v.top+1, index)
		}
	}
	return v.s.padCard(append([]string{head}, v.body[v.top:end]...), v.footer, v.height, v.width)
}

func (v *askView) header(now time.Time) string {
	c := v.card
	clock := c.countdown(now)
	if v.waiting && v.width < v.s.cells(panelTopRail)+len("0:00")+6 {
		return panelHeader(v.s, clock, "", v.width)
	}
	if v.width >= 25 {
		clock += " left"
		if !c.sent && !c.isReview() && v.panel == "" {
			clock = fmt.Sprintf("%d/%d · %s", c.index+1, len(c.text), clock)
		}
	}
	return panelHeader(v.s, v.title(), clock, v.width)
}

func (v *askView) title() string {
	c := v.card
	switch {
	case c.sent:
		return "Answer sent"
	case v.panel == "dismiss":
		return "Dismiss questions?"
	case v.panel == "preview":
		return "Preview · " + c.text[c.index].header
	case c.isReview():
		return c.reviewTitle()
	}
	return c.text[c.index].header
}

func (v *askView) appendText(text string, focus bool) {
	if text == "" {
		return
	}
	prefix := v.rail
	if focus {
		prefix = v.marker
		v.focus = len(v.body)
	}
	room := max(1, v.width-v.s.cells(prefix))
	for _, line := range v.s.wrap(text, room) {
		v.body = append(v.body, v.s.fit(prefix+line, v.width))
		prefix = v.rail
	}
	if focus {
		v.end = len(v.body)
	}
}

func (v *askView) appendIndented(text string, indent int, dim bool) {
	if text == "" {
		return
	}
	prefix := v.rail + strings.Repeat(" ", indent)
	for _, line := range v.s.wrap(text, max(1, v.width-v.s.cells(prefix))) {
		if dim {
			line = v.s.dockTheme().paint(roleDim, line)
		}
		v.body = append(v.body, v.s.fit(prefix+line, v.width))
	}
}

func (v *askView) askBody() {
	c := v.card
	switch {
	case c.sent:
		v.appendText("Waiting for confirmation.", false)
	case v.panel == "dismiss":
		v.appendText("Discard these answers and notes?", false)
	case v.panel == "preview":
		v.preview()
	case c.isReview():
		v.review()
	default:
		v.question()
	}
}

func (v *askView) question() {
	c := v.card
	i := c.index
	q := c.params.Questions[i]
	v.appendText(c.text[i].question, false)
	v.appendText(c.text[i].context, false)
	if c.freeText() {
		v.editor(q)
	} else {
		for j := range c.rows(i) {
			v.option(j)
		}
		v.focusedPreview()
	}
	if note := c.ask.details[i].note; note != "" {
		v.appendText("Note: "+askDisplay(note), false)
	}
	if c.ask.details[i].skipped {
		v.appendText("Skipped", false)
	}
}

func askDisplay(text string) string {
	if textinput.Blank(text) {
		return textinput.Exposed(text)
	}
	return textinput.Escaped(text)
}

func askEditorLabel(q rpc.ToolRequestUserInputQuestion) string {
	switch q.Input {
	case "date":
		return "Date (YYYY-MM-DD)"
	case "textarea":
		return "Multiline text"
	case "email":
		return "Email"
	case "url":
		return "URL"
	case "number":
		return askNumericLabel("Number", q.Min, q.Max)
	case "range":
		return askNumericLabel("Range", q.Min, q.Max)
	default:
		return "Text"
	}
}

func askNumericLabel(name string, lower, upper *float64) string {
	if lower != nil {
		name += fmt.Sprintf(" · min %g", *lower)
	}
	if upper != nil {
		name += fmt.Sprintf(" · max %g", *upper)
	}
	return name
}

func (v *askView) editor(q rpc.ToolRequestUserInputQuestion) {
	c := v.card
	v.appendText(askEditorLabel(q), false)
	if q.Placeholder != "" {
		v.appendText(c.text[c.index].placeholder, false)
	}
	value := c.typed[c.index]
	v.appendText(cmp.Or(askDisplay(value), "Unanswered"), true)
	if q.Default.Text != "" {
		v.appendText(v.s.dockTheme().paintBold(roleAccentText, "Recommended")+": "+askDisplay(q.Default.Text), false)
	}
}

func (v *askView) option(row int) {
	c := v.card
	i := c.index
	q := c.params.Questions[i]
	label, picked := "Other", c.typed[i] != ""
	if row < len(q.Options) {
		label, picked = c.text[i].labels[row], c.picked[i][row]
		if slices.Contains(q.Default.Picks, q.Options[row].ID) {
			label += "  " + v.s.dockTheme().paintBold(roleAccentText, "Recommended")
		}
	} else if picked {
		label += ": " + askDisplay(c.typed[i])
	}
	mark := optionMark(q.MultiSelect, picked && !c.ask.details[i].skipped)
	lead := fmt.Sprintf("%d %s ", row+1, mark)
	start := len(v.body)
	v.appendText(lead+label, c.cursor[i] == row)
	v.claimOptionLines(start, row)
	if c.cursor[i] == row && row < len(q.Options) {
		v.optionDetails(row, v.s.cells(lead))
		v.end = len(v.body)
	}
}

func (v *askView) claimOptionLines(start, row int) {
	if v.s.hits == nil {
		return
	}
	if v.options == nil {
		v.options = make(map[int]int)
	}
	for line := start; line < len(v.body); line++ {
		v.options[line] = row
	}
}

func (v *askView) optionDetails(row, indent int) {
	c := v.card
	i := c.index
	shown := c.text[i]
	v.appendIndented(shown.descriptions[row], indent, true)
	if note := c.ask.details[i].optionNotes[row]; note != "" && c.picked[i][row] {
		v.appendIndented("Option note: "+askDisplay(note), indent, false)
	}
	if shown.previews[row] == "" && slices.ContainsFunc(shown.previews, func(p string) bool { return p != "" }) {
		v.appendIndented("No preview", indent, false)
	}
}

func (v *askView) focusedPreview() {
	c := v.card
	shown := c.text[c.index]
	row := c.cursor[c.index]
	if row >= len(shown.previews) || shown.previews[row] == "" {
		return
	}
	v.appendText("Preview · "+shown.labels[row], false)
	v.appendText(shown.previews[row], false)
}

func (v *askView) preview() {
	c := v.card
	i := c.index
	if c.freeText() {
		v.editor(c.params.Questions[i])
		return
	}
	v.option(c.cursor[i])
	v.focusedPreview()
}

func (v *askView) review() {
	c := v.card
	th := v.s.dockTheme()
	for i, shown := range c.text {
		v.appendText(th.paintBold(roleText, shown.header)+" · "+c.askStatus(i), c.ask.review == i)
		if !c.ask.details[i].skipped {
			v.reviewAnswer(i)
		}
		if note := c.ask.details[i].note; note != "" {
			v.appendIndented("Note: "+askDisplay(note), askReviewIndent, false)
		}
		if c.ask.review == i {
			v.end = len(v.body)
		}
	}
	if !v.waiting {
		v.appendText("Submit", c.ask.review == len(c.text))
	}
}

func (c *questionCard) askStatus(i int) string {
	d := c.ask.details[i]
	switch {
	case d.skipped:
		return "Skipped"
	case c.askProblem(i) != "":
		return "Unanswered"
	case d.edited:
		return "Edited"
	default:
		return "Recommended"
	}
}

func (v *askView) reviewAnswer(i int) {
	c := v.card
	for j, picked := range c.picked[i] {
		if !picked {
			continue
		}
		label := c.text[i].labels[j]
		if note := c.ask.details[i].optionNotes[j]; note != "" {
			label += " · Note: " + askDisplay(note)
		}
		v.appendIndented(label, askReviewIndent, false)
	}
	if value := c.typed[i]; value != "" {
		prefix := ""
		if len(c.picked[i]) > 0 {
			prefix = "Other: "
		}
		v.appendIndented(prefix+askDisplay(value), askReviewIndent, false)
	}
}

func (v *askView) askFooter() {
	if v.height < 2 {
		return
	}
	problem := v.card.ask.problem
	if v.panel != "" {
		problem = ""
	}
	if problem != "" && v.height > 2 && (v.waiting || v.height > 4) {
		v.footerProblem(problem)
		problem = ""
	}
	v.footerStatus()
	if !v.waiting && !v.card.sent {
		v.footerAction(problem)
	}
}

func (v *askView) footerAction(problem string) {
	primary, secondary := v.hints()
	th := v.s.dockTheme()
	if v.armed && !v.steering {
		primary = th.liveTag(v.hue, primary)
	} else if !v.steering {
		secondary = []string{"arming…"}
	}
	if problem != "" {
		v.footer = append(v.footer, v.problemHint(primary, problem))
		return
	}
	v.footerKeys(primary, secondary)
}

func (v *askView) footerStatus() {
	if v.waiting {
		status := askWaitStatus
		if v.width < len(status) {
			status = "Wait: host"
		}
		v.footer = append(v.footer, panelFooterLine(v.s, panelBottomRail, status, v.width))
	} else if v.height >= 4 || v.card.sent {
		v.footer = append(v.footer, panelFooterLine(v.s, panelSideRail, questionTimeout(v.card.params.Questions), v.width))
	}
}

func (v *askView) clipProblem(problem string, room int) string {
	c := v.card
	if strings.HasPrefix(problem, "Answer not sent") || c.freeText() && problem == c.askProblem(c.index) {
		return v.s.fitSuffix(problem, room)
	}
	return v.s.fit(problem, room)
}

func (v *askView) footerProblem(problem string) {
	room := max(v.width-v.s.cells(panelSideRail), 1)
	limit := min(max(v.height-4, 1), 3)
	if limit == 1 {
		problem = v.clipProblem(problem, room)
	}
	for _, part := range v.s.wrap(problem, room) {
		line := v.s.dockTheme().paintBold(roleFailedText, part)
		v.footer = append(v.footer, panelFooterLine(v.s, panelSideRail, line, v.width))
		if len(v.footer) == limit {
			break
		}
	}
}

func (v *askView) problemHint(primary, problem string) string {
	th := v.s.dockTheme()
	if !v.armed && !v.steering {
		primary = th.paint(roleDim, "arming…")
	}
	room := v.width - v.s.cells(panelBottomRail+primary+questionHintJoin)
	if room > 3 {
		problem = v.clipProblem(problem, room)
		primary += th.paint(roleDim, questionHintJoin) + th.paintBold(roleFailedText, problem)
	}
	return panelFooterLine(v.s, panelBottomRail, primary, v.width)
}

func (v *askView) footerKeys(primary string, secondary []string) {
	th := v.s.dockTheme()
	hints := []string{primary}
	for _, hint := range secondary {
		last := len(hints) - 1
		joined := hints[last] + th.paint(roleDim, questionHintJoin+hint)
		if v.s.cells(joined)+v.s.cells(panelBottomRail) <= v.width {
			hints[last] = joined
		} else if len(hints) < min(2, v.height-len(v.footer)-2) {
			hints = append(hints, hint)
		}
	}
	for i, line := range hints {
		v.footer = append(v.footer, panelFooterLine(v.s, panelActionPrefix(v.s, i), line, v.width))
	}
}

func (v *askView) hints() (string, []string) {
	c := v.card
	a := c.ask
	switch {
	case v.steering:
		return "Tab answer", []string{"Editing prompt"}
	case a.panel == "dismiss":
		return "Enter Dismiss", []string{"Esc keep"}
	case a.panel != "":
		return "Esc Back", []string{"↑/↓ scroll", "PgUp/PgDn"}
	case c.isReview():
		primary := "Enter Submit"
		if a.review != len(c.text) {
			primary = "Enter Edit"
		}
		return primary, []string{"↑/↓ focus", "e Edit", "Esc Back", "d Dismiss"}
	case a.edit != "":
		if c.askMultiline() {
			return "Esc Done", []string{"Enter newline", "Ctrl+U clear"}
		}
		if a.edit != "text" {
			return "Enter Done", []string{"Esc keep", "Ctrl+U clear"}
		}
		return c.askAdvanceHint(), []string{"Esc Done", "Ctrl+U clear"}
	}
	return c.askAdvanceHint(), c.askChoiceHints()
}

func (c *questionCard) askAdvanceHint() string {
	if c.ask.revising || c.index == len(c.text)-1 {
		return "Enter Review"
	}
	return "Enter Next"
}

func (c *questionCard) askChoiceHints() []string {
	switch {
	case c.freeText():
		return []string{"e edit", "s Skip", "n note", "d Dismiss"}
	case c.params.Questions[c.index].Input == "boolean":
		return []string{"y yes", "n no", "s Skip", "a note", "o option note", "d Dismiss"}
	default:
		pick := "Space choose"
		if c.multi() {
			pick = "Space toggle"
		}
		return []string{c.digitHint(), pick, "s Skip", "p preview", "↑/↓ focus", "n note", "o option note", "d Dismiss"}
	}
}

func (c *questionCard) digitHint() string {
	n := min(c.rows(c.index), 9)
	if n == 0 {
		return ""
	}
	if n < 2 {
		return "1 pick"
	}
	return "1-" + strconv.Itoa(n) + " pick"
}

func (m *model) askFieldLine(c *questionCard, width int) (string, int) {
	label := "Answer: "
	switch c.ask.edit {
	case "note":
		label = "Note: "
	case "optionNotes":
		label = "Option note: "
	case "other":
		label = "Other: "
	}
	text, caret := *c.askField(), c.ask.caret
	start := strings.LastIndexByte(text[:caret], '\n') + 1
	line, _, _ := strings.Cut(text[start:], "\n")
	room := terminalWidth(width) - m.screen.cells(label)
	window, col := fieldWindow(&m.screen, []rune(line), utf8.RuneCountInString(text[start:caret]), max(1, room))
	return m.screen.fit(label+window, terminalWidth(width)), m.screen.cells(label) + col
}
