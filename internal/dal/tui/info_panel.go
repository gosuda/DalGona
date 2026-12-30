package tui

import (
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type infoKind int

const (
	infoUsage infoKind = iota + 1
	infoFlow
	infoAgents
	infoBtw
	infoBug
	infoHandoff
	infoMCP
	infoKeywords
	infoBlame
)

type infoPanel struct {
	kind         infoKind
	title        string
	body         []string
	actions      []string
	cursor       int
	scroll       int
	loading      bool
	inputActive  bool
	inputLabel   string
	err          string
	status       string
	armedAt      time.Time
	seq          int
	btwQuestion  string
	btwAnswer    string
	bugNote      string
	bugResult    rpc.BugBundleResult
	bugSubmitted bool
	flowArg      string
	topology     *rpc.TopologyReadResult
	mcpItems     []mcpHealthRow
	blame        *blamePanelState
}

func (m *model) infoTyping() bool {
	return m.info != nil && m.info.inputActive && !m.info.loading
}

func (m *model) openInfo(panel *infoPanel) {
	m.closeList()
	m.confirm = nil
	m.help = nil
	m.settings = nil
	m.login = nil
	m.input.popup = nil
	m.info = panel
	if panel.inputActive {
		m.input.field = textField{}
	}
}

func (m *model) closeInfo() {
	m.info = nil
	m.input.field = textField{}
}

func (m *model) infoView() panelView {
	p := m.info
	icons := m.iconSet()
	body := p.body
	if p.kind == infoBug {
		body = m.wrapBugBody(body)
	}
	if p.loading && len(body) == 0 {
		body = []string{m.screen.dockTheme().paint(roleDim, "Loading"+icons.ellipsis)}
	}
	actions := make([]string, 0, len(p.actions)+1)
	if p.err != "" {
		actions = append(actions, m.screen.dockTheme().paintBold(roleFailedText, p.err))
	} else if p.status != "" {
		actions = append(actions, m.screen.dockTheme().paint(roleDim, p.status))
	}
	for _, action := range p.actions {
		actions = append(actions, icons.hint(action))
	}
	return panelView{
		kind:    infoPanelName(p.kind),
		layout:  panelHelp,
		title:   p.title,
		body:    body,
		actions: actions,
		cursor:  p.cursor,
		scroll:  p.scroll,
	}
}

func (m *model) wrapBugBody(lines []string) []string {
	width := panelBodyWidth(&m.screen)
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if m.screen.cells(line) <= width {
			out = append(out, line)
			continue
		}
		out = append(out, m.screen.wrap(line, width)...)
	}
	return out
}

var infoKindNames = map[infoKind]string{
	infoUsage:    "usage",
	infoFlow:     "flow",
	infoAgents:   "agents",
	infoBtw:      "btw",
	infoBug:      "bug",
	infoHandoff:  "handoff",
	infoMCP:      "mcp",
	infoKeywords: "keywords",
	infoBlame:    "blame",
}

func infoPanelName(kind infoKind) string {
	if name, ok := infoKindNames[kind]; ok {
		return name
	}
	return "info"
}

func (m *model) infoKey(msg tea.KeyPressMsg) tea.Cmd {
	p := m.info
	if p == nil {
		return nil
	}
	if m.infoTyping() {
		return m.infoInputKey(msg)
	}
	key := msg.String()
	if key == "esc" {
		m.closeInfo()
		return nil
	}
	if p.kind == infoAgents && key == "g" {
		return m.infoActionKey(key)
	}
	if m.infoScrollKey(key) {
		return nil
	}
	return m.infoActionKey(key)
}

func (m *model) infoInputKey(msg tea.KeyPressMsg) tea.Cmd {
	key := msg.String()
	switch key {
	case "esc":
		m.closeInfo()
		return nil
	case "enter":
		return m.submitInfoInput()
	}
	if !m.input.field.edit(key) && msg.Text != "" {
		m.typeIntoField(msg.Text)
	}
	return nil
}

func (m *model) submitInfoInput() tea.Cmd {
	p := m.info
	text := m.input.field.value()
	m.input.field = textField{}
	switch p.kind {
	case infoBtw:
		return m.sendBtwQuestion(text)
	case infoHandoff:
		return m.sendHandoff(text)
	case infoBlame:
		return m.submitBlamePath(text)
	case infoUsage, infoFlow, infoAgents, infoBug, infoMCP, infoKeywords:
		return nil
	}
	return nil
}

func (m *model) infoScrollKey(key string) bool {
	p := m.info
	if p.cursor >= 0 {
		return m.moveInfoCursor(key)
	}
	switch key {
	case "home", "g":
		p.scroll = 0
		return true
	case "end", "G":
		p.scroll = m.screen.scrolled(m.infoView(), max(len(p.body), 1))
		return true
	}
	delta := infoScrollDelta(key, helpPage)
	if delta == 0 {
		return false
	}
	p.scroll = m.screen.scrolled(m.infoView(), delta)
	return true
}

func infoScrollDelta(key string, page int) int {
	switch key {
	case "ctrl+p":
		return -1
	case "ctrl+n":
		return 1
	case "ctrl+u":
		return -max(page/2, 1)
	case "ctrl+d":
		return max(page/2, 1)
	default:
		return reviewKeyRows(key, page)
	}
}

func (m *model) moveInfoCursor(key string) bool {
	p := m.info
	count := len(p.body)
	if count == 0 {
		return false
	}
	switch key {
	case "up", "ctrl+p", "k":
		p.cursor = (p.cursor - 1 + count) % count
	case "down", "ctrl+n", "j":
		p.cursor = (p.cursor + 1) % count
	case "home", "g":
		p.cursor = 0
	case "end", "G":
		p.cursor = count - 1
	default:
		return false
	}
	return true
}

func (m *model) wheelInfo(msg tea.MouseWheelMsg) {
	if m.info == nil || (msg.Button != tea.MouseWheelUp && msg.Button != tea.MouseWheelDown) {
		return
	}
	if m.info.cursor >= 0 {
		step := 1
		if msg.Button == tea.MouseWheelUp {
			step = -1
		}
		if count := len(m.info.body); count > 0 {
			m.info.cursor = min(max(m.info.cursor+step, 0), count-1)
		}
		return
	}
	delta := listWheelRows
	if msg.Button == tea.MouseWheelUp {
		delta = -listWheelRows
	}
	m.info.scroll = m.screen.scrolled(m.infoView(), delta)
}

var infoKeyHandlers = map[infoKind]func(*model, string) tea.Cmd{
	infoUsage:    (*model).usageKey,
	infoFlow:     (*model).flowKey,
	infoAgents:   (*model).agentsKey,
	infoBtw:      (*model).btwKey,
	infoBug:      (*model).bugKey,
	infoMCP:      (*model).mcpKey,
	infoKeywords: (*model).keywordsPanelKey,
	infoBlame:    (*model).blameKey,
}

func (m *model) infoActionKey(key string) tea.Cmd {
	if fn, ok := infoKeyHandlers[m.info.kind]; ok {
		return fn(m, key)
	}
	return nil
}

func (m *model) staleInfoReply(kind infoKind, seq int) bool {
	return m.info == nil || m.info.kind != kind || (seq != 0 && seq != m.info.seq)
}

func decodeInfoReply[T any](m *model, kind infoKind, msg resultMsg, errPrefix, shapeLabel string) (*T, bool) {
	if m.staleInfoReply(kind, msg.seq) {
		return nil, false
	}
	m.info.loading = false
	if msg.err != nil {
		m.info.err = sanitizeText(errPrefix + ": " + failureCause(msg.err))
		return nil, false
	}
	result, ok := msg.value.(*T)
	if !ok {
		m.info.err = shapeLabel + " response has an unexpected shape"
		return nil, false
	}
	m.info.err = ""
	return result, true
}

func (m *model) nextInfoSeq() int {
	m.listSeq++
	return m.listSeq
}
