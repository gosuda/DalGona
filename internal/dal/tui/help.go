package tui

import (
	"cmp"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

const (
	helpHint           = "↑/↓ scroll · PgUp/PgDn page · Esc close"
	helpPage           = 12
	helpActionMinCells = 20
	helpStackCells     = 4
)

type keyHelp struct {
	group, keys, action string
	id                  keyAction
}

var keyTable = []keyHelp{
	{"Compose", "Enter", "sends the prompt or steers the running turn", ""},
	{"Compose", "Enter", "on an empty prompt, starts the oldest queued follow-up", ""},
	{"Compose", "Enter", "in shell mode, runs the shell line", ""},
	{"Compose", "\\ then Enter", "replaces the backslash with a newline", ""},
	{"Compose", "Shift+Enter", "inserts a newline", ""},
	{"Compose", "Ctrl+J", "inserts a newline", ""},
	{"Compose", "Alt+Enter", "queues a follow-up. /clear and /exit are never queued", keyQueueFollowup},
	{"Compose", "Up", "moves up one wrapped row; on the first line, recalls older history", ""},
	{"Compose", "Down", "moves down one wrapped row; on the last line, recalls newer history", ""},
	{"Compose", "Left", "moves the caret back one cluster", ""},
	{"Compose", "Right", "moves the caret forward one cluster", ""},
	{"Compose", "Home", "moves to the line start", ""},
	{"Compose", "Ctrl+A", "moves to the line start", ""},
	{"Compose", "End", "moves to the line end", ""},
	{"Compose", "Ctrl+E", "moves to the line end", ""},
	{"Compose", "Alt+Left", "moves to the word start", ""},
	{"Compose", "Alt+Right", "moves to the word end", ""},
	{"Compose", "Backspace", "deletes back one cluster or removes a whole paste or shell chip", ""},
	{"Compose", "Delete", "deletes forward one cluster or removes a whole paste or shell chip", ""},
	{"Compose", "Ctrl+W", "delete a word back", ""},
	{"Compose", "Ctrl+K", "kill to line end", ""},
	{"Compose", "Ctrl+U", "kill to line start", ""},
	{"Compose", "Ctrl+-", "undo an edit of the draft", ""},
	{"Compose", "Ctrl+_", "undo an edit of the draft", ""},
	{"Compose", "Ctrl+Shift+-", "undo an edit of the draft", ""},
	{"Compose", "Ctrl+^", "redo an edit of the draft", ""},
	{"Compose", "Ctrl+Shift+6", "redo an edit of the draft", ""},
	{"Compose", "Tab", "accepts the highlighted command or @ mention in the completion popup", ""},
	{"Compose", "Ctrl+V", "pastes an image from the clipboard", ""},
	{"Compose", "Ctrl+R", "opens the prompt history search", keyHistory},
	{"Compose", "Ctrl+G", "opens the draft in $EDITOR", keyEditor},
	{"Compose", "Shift+Tab", "cycles thinking effort or approval mode", keyCycleMode},
	{"Compose", "Alt+B", "returns to the parent thread in a child thread", ""},
	{"Compose", "Alt+Up", "moves the newest queued text back into an empty editor", keyRecallQueued},
	{"Compose", "Esc", "on an empty shell line, leaves shell mode", ""},
	{"Compose", "!", "on an empty prompt, starts shell mode; its output attaches to context", ""},
	{"Compose", "!!", "on an empty shell line, starts shell mode that excludes context", ""},
	{"Compose", "/", "opens the slash palette", ""},
	{"Compose", "//text", "sends text that starts with /", ""},
	{"Compose", "@", "ranks paths, symbols, and models. @m: lists active preset roles first, then models in catalog order", ""},
	{"Compose", "?", "on an empty prompt, opens Keys", ""},
	{"Compose", "F1", "opens Keys at the current group without consuming a draft", ""},
	{"Turn", "Esc", "while working or waiting: the first press shows Esc again to interrupt; the second interrupts", ""},
	{"Turn", "Esc", "one press in a rate-limit wait interrupts", ""},
	{"Turn", "Esc", "on an empty idle prompt: the first press shows Esc again to rewind; the second opens the rewind list", ""},
	{"Turn", "Esc", "idle with a draft keeps the draft and says idle", ""},
	{"Turn", "Esc", "when disconnected, shows how to reconnect", ""},
	{"Turn", "Alt+Esc", "acts as two Esc presses in a row", ""},
	{"Turn", "Ctrl+C", "saves a nonblank draft to history and clears the editor; press again to exit", ""},
	{"Turn", "Ctrl+C", "on an empty prompt: the first press shows Ctrl+C again to exit; the second quits", ""},
	{"Turn", "Ctrl+Z", "suspends the client", ""},
	{"Turn", "Ctrl+O", "opens full output and diffs in review", keyReview},
	{"Turn", "Alt+Q", "opens the queued follow-ups panel", ""},
	{"Turn", "DAL_NO_MOTION=1", "stops the live dot, not the clock. Use Reduce motion or set DAL_NO_MOTION or NO_MOTION to any nonempty value", ""},
	{"Panels", "Up", "moves the list cursor up", ""},
	{"Panels", "Ctrl+P", "moves the list cursor up", ""},
	{"Panels", "Down", "moves the list cursor down", ""},
	{"Panels", "Ctrl+N", "moves the list cursor down", ""},
	{"Panels", "PgUp", "moves the list cursor up a page", ""},
	{"Panels", "PgDn", "moves the list cursor down a page", ""},
	{"Panels", "Enter", "activates the highlighted row or confirms", ""},
	{"Panels", "Esc", "clears the filter, then closes the list", ""},
	{"Panels", "Esc", "on the decider list, returns to the preset list", ""},
	{"Panels", "Esc", "closes the queued follow-ups panel", ""},
	{"Panels", "Esc", "dismisses an armed confirmation", ""},
	{"Panels", "Esc", "closes Keys", ""},
	{"Panels", "F1", "closes Keys and restores what you left", ""},
	{"Panels", "?", "closes Keys", ""},
	{"Panels", "/", "closes a plain panel and starts a command.", ""},
	{"Panels", "/exit", "In a text field, type exactly /exit and press Enter to quit.", ""},
	{"Panels", "Ctrl+C", "At a decision prompt, use Ctrl+C twice", ""},
	{"Panels", "Left", "moves the filter caret back", ""},
	{"Panels", "Right", "moves the filter caret forward", ""},
	{"Panels", "Left", "on the model list, lowers the highlighted model's fixed effort", ""},
	{"Panels", "Right", "on the model list, raises the highlighted model's fixed effort", ""},
	{"Panels", "Ctrl+T", "on the model list, toggles auto and the last fixed effort when available", ""},
	{"Panels", "Backspace", "deletes back in the list filter", ""},
	{"Panels", "Delete", "deletes forward in the list filter", ""},
	{"Panels", "Delete", "on the history list, removes the highlighted history entry", ""},
	{"Panels", "Delete", "on the preset list, resets the highlighted preset choice", ""},
	{"Panels", "Tab", "on the preset list, toggles the preset scope", ""},
	{"Panels", "Tab", "on the resume search, loads more matches", ""},
	{"Panels", "Text", "types into the list filter and moves to the first match", ""},
	{"Panels", "Up", "moves the completion popup highlight up", ""},
	{"Panels", "Down", "moves the completion popup highlight down", ""},
	{"Panels", "Tab", "accepts the highlighted command or @ mention", ""},
	{"Panels", "Enter", "runs the highlighted slash command or inserts the highlighted @ file", ""},
	{"Panels", "Esc", "closes the completion popup", ""},
	{"Panels", "Up", "scrolls Keys up one line", ""},
	{"Panels", "Down", "scrolls Keys down one line", ""},
	{"Panels", "PgUp", "scrolls Keys up a page", ""},
	{"Panels", "PgDn", "scrolls Keys down a page", ""},
	{"Panels", "Esc", "at sign-in, first clears the provider filter, then closes sign-in", ""},
	{"Panels", "Esc", "closes the info panel", ""},
	{"Panels", "j", "moves the info panel cursor down", ""},
	{"Panels", "k", "moves the info panel cursor up", ""},
	{"Panels", "F6", "toggles mouse capture. Turn it off for terminal selection and scrollback", ""},
	{"Approval", "y", "accept", ""},
	{"Approval", "a", "accept for this thread", ""},
	{"Approval", "n", "decline", ""},
	{"Approval", "Esc", "cancels the request and interrupts the turn", ""},
	{"Approval", "Tab", "steers: edits the prompt instead of answering", ""},
	{"Approval", "Tab", "in the steer editor, returns to the approval card", ""},
	{"Approval", "Esc", "in the steer editor, returns to the approval card", ""},
	{"Approval", "Enter", "in the steer editor, sends the steering prompt", ""},
	{"Approval", "", "in the steer editor, queues a follow-up", keyQueueFollowup},
	{"Approval", "Ctrl+V", "in the steer editor, pastes an image from the clipboard", ""},
	{"Approval", "Up", "scrolls the approval card up", ""},
	{"Approval", "Down", "scrolls the approval card down", ""},
	{"Approval", "", "opens the full request in Review", keyReview},
	{"Approval", "?", "at an approval, opens Keys", ""},
	{"Questions", "Up", "moves the basic question cursor up", ""},
	{"Questions", "k", "moves the basic question cursor up", ""},
	{"Questions", "Down", "moves the basic question cursor down", ""},
	{"Questions", "j", "moves the basic question cursor down", ""},
	{"Questions", "Tab", "moves to the next basic question", ""},
	{"Questions", "Right", "moves to the next basic question", ""},
	{"Questions", "l", "moves to the next basic question", ""},
	{"Questions", "Shift+Tab", "moves to the previous basic question", ""},
	{"Questions", "Left", "moves to the previous basic question", ""},
	{"Questions", "h", "moves to the previous basic question", ""},
	{"Questions", "Enter", "chooses the highlighted basic answer and moves on", ""},
	{"Questions", "Space", "chooses or toggles the highlighted basic answer", ""},
	{"Questions", "1-9", "picks the numbered basic answer", ""},
	{"Questions", "s", "submits the basic answers", ""},
	{"Questions", "Esc", "dismisses the basic question", ""},
	{"Questions", "Enter", "on the basic review page, submits the answers", ""},
	{"Questions", "s", "on the basic review page, submits the answers", ""},
	{"Questions", "Esc", "on the basic review page, dismisses the basic question", ""},
	{"Questions", "Up", "on the basic review page, scrolls it up", ""},
	{"Questions", "Down", "on the basic review page, scrolls it down", ""},
	{"Questions", "Enter", "while typing a basic answer, commits the typed answer and moves on", ""},
	{"Questions", "Esc", "while typing a free-text basic answer, dismisses the basic question", ""},
	{"Questions", "Esc", "while typing an other basic answer, returns to the basic options", ""},
	{"Questions", "?", "while typing an answer, types ? as text", ""},
	{"Questions", "Tab", "moves structured focus down", ""},
	{"Questions", "Down", "moves structured focus down", ""},
	{"Questions", "Shift+Tab", "moves structured focus up", ""},
	{"Questions", "Up", "moves structured focus up", ""},
	{"Questions", "Enter", "advances to the next structured question, or the review page on the last one", ""},
	{"Questions", "Right", "advances to the next structured question", ""},
	{"Questions", "Space", "chooses or toggles the focused structured answer", ""},
	{"Questions", "1-9", "picks the numbered structured answer", ""},
	{"Questions", "s", "skips this structured question and advances", ""},
	{"Questions", "y", "answers yes to a boolean structured question and advances", ""},
	{"Questions", "n", "answers no to a boolean structured question and advances", ""},
	{"Questions", "n", "opens the note editor for this structured question", ""},
	{"Questions", "a", "opens the note editor for this structured question", ""},
	{"Questions", "o", "adds a note to the chosen structured option", ""},
	{"Questions", "e", "opens the free-text or other structured answer editor", ""},
	{"Questions", "p", "opens the structured preview panel", ""},
	{"Questions", "d", "opens the dismiss panel for this structured question", ""},
	{"Questions", "?", "on a question choice page, opens Keys", ""},
	{"Questions", "Enter", "on the structured review submit row, submits the structured answers", ""},
	{"Questions", "e", "on the structured review page, revises the focused structured answer", ""},
	{"Questions", "Enter", "on a structured review row, revises the focused structured answer", ""},
	{"Questions", "Tab", "moves structured review focus down", ""},
	{"Questions", "Down", "moves structured review focus down", ""},
	{"Questions", "Shift+Tab", "moves structured review focus up", ""},
	{"Questions", "Up", "moves structured review focus up", ""},
	{"Questions", "Esc", "while revising a structured answer, returns to the structured review page", ""},
	{"Questions", "Esc", "on a later structured question, returns to the previous structured question", ""},
	{"Questions", "Esc", "on the first structured question, dismisses it, or opens the dismiss panel if answers were edited", ""},
	{"Questions", "Left", "on a structured question, goes back to the previous question or the structured review page", ""},
	{"Questions", "Enter", "in the structured dismiss panel, confirms the dismissal", ""},
	{"Questions", "Esc", "in a structured panel, closes the panel", ""},
	{"Questions", "p", "in the structured preview panel, closes the panel", ""},
	{"Questions", "d", "in the structured dismiss panel, closes the panel", ""},
	{"Questions", "Enter", "in the free-text structured editor, advances to the next structured question", ""},
	{"Questions", "Enter", "in a structured note editor, finishes editing and keeps the note", ""},
	{"Questions", "Enter", "in the multiline structured editor, inserts a newline", ""},
	{"Questions", "Esc", "in a structured editor, finishes editing and keeps the text", ""},
	{"Questions", "Tab", "in a structured editor, finishes editing and keeps the text", ""},
	{"Questions", "Shift+Tab", "in a structured editor, finishes editing and keeps the text", ""},
	{"Questions", "Ctrl+Enter", "in a structured editor, finishes editing and keeps the text", ""},
	{"Questions", "Alt+Enter", "in a structured editor, finishes editing and keeps the text", ""},
	{"Questions", "Ctrl+U", "in a structured editor, clears the editor field", ""},
	{"Questions", "Home", "in a structured editor, moves to the editor start", ""},
	{"Questions", "End", "in a structured editor, moves to the editor end", ""},
	{"Questions", "Backspace", "deletes back in the answer field", ""},
	{"Questions", "Delete", "deletes forward in the answer field", ""},
	{"Questions", "Left", "moves the answer caret back", ""},
	{"Questions", "Right", "moves the answer caret forward", ""},
	{"Questions", "PgUp", "scrolls the structured question up a page", ""},
	{"Questions", "PgDn", "scrolls the structured question down a page", ""},
	{"Questions", "Up", "in the structured preview or actions panel, scrolls the panel up", ""},
	{"Questions", "Down", "in the structured preview or actions panel, scrolls the panel down", ""},
	{"Questions", "Tab", "in the structured steer editor, returns to the structured question", ""},
	{"Questions", "Esc", "in the structured steer editor, returns to the structured question", ""},
	{"Questions", "Enter", "in the structured steer editor, sends the steering prompt", ""},
	{"Review", "Up", "scrolls Review up one line", ""},
	{"Review", "k", "scrolls Review up one line", ""},
	{"Review", "Down", "scrolls Review down one line", ""},
	{"Review", "j", "scrolls Review down one line", ""},
	{"Review", "PgUp", "scrolls Review up a page", ""},
	{"Review", "PgDn", "scrolls Review down a page", ""},
	{"Review", "Home", "goes to the top of the Review entry", ""},
	{"Review", "g", "goes to the top of the Review entry", ""},
	{"Review", "End", "goes to the bottom of the Review entry", ""},
	{"Review", "G", "goes to the bottom of the Review entry", ""},
	{"Review", "[", "opens the previous Review entry", ""},
	{"Review", "]", "opens the next Review entry", ""},
	{"Review", "m", "cycles the diagram view mode on a diagram entry", ""},
	{"Review", "Esc", "closes Review without acting", ""},
	{"Review", "q", "closes Review", ""},
	{"Review", "", "closes Review", keyReview},
	{"Review", "/", "closes Review and starts a command", ""},
	{"Machines", "Ctrl+G", "opens Machines, even during a pending decision", keyMachines},
	{"Machines", "", "closes Machines", keyMachines},
	{"Machines", "Up", "moves to the previous machine", ""},
	{"Machines", "Ctrl+P", "moves to the previous machine", ""},
	{"Machines", "Down", "moves to the next machine", ""},
	{"Machines", "Ctrl+N", "moves to the next machine", ""},
	{"Machines", "Enter", "selects the highlighted machine", ""},
	{"Machines", "c", "connects the highlighted machine", ""},
	{"Machines", "d", "disconnects the highlighted machine", ""},
	{"Machines", "a", "opens the add SSH machine form", ""},
	{"Machines", "p", "opens the add pairing machine form", ""},
	{"Machines", "Esc", "in a machine form, returns to the machine list", ""},
	{"Machines", "Esc", "closes Machines", ""},
	{"Machines", "Ctrl+C", "closes Machines", ""},
	{"Machines", "/", "closes Machines and starts a command", ""},
	{"Machines", "Enter", "in a machine form, accepts the field or submits the form", ""},
	{"Machines", "Esc", "while setup runs, cancels setup", ""},
	{"Machines", "Text", "types into the machine form field", ""},
	{"Machines", "Backspace", "deletes back in the machine form field", ""},
	{"Machines", "Delete", "deletes forward in the machine form field", ""},
	{"Machines", "Left", "moves the machine form caret back", ""},
	{"Machines", "Right", "moves the machine form caret forward", ""},
	{"Settings", "Up", "moves to the previous setting row", ""},
	{"Settings", "Down", "moves to the next setting row", ""},
	{"Settings", "Enter", "saves the settings", ""},
	{"Settings", "Esc", "closes Settings and restores the saved values", ""},
	{"Settings", "Left", "cycles a setting back, moves the status item back, lowers the reserve percent, or moves the sandbox roots caret back", ""},
	{"Settings", "Right", "cycles a setting forward, moves the status item forward, raises the reserve percent, or moves the sandbox roots caret forward", ""},
	{"Settings", "Space", "toggles the focused setting, or adds five to the reserve percent", ""},
	{"Settings", "Space", "on the sandbox roots row, inserts a space", ""},
	{"Settings", "0-9", "types the reserve percent on its row", ""},
	{"Settings", "Backspace", "deletes a reserve percent digit, or back in the sandbox roots field", ""},
	{"Settings", "Ctrl+U", "clears the sandbox roots field", ""},
	{"Settings", "Tab", "on the sandbox roots row, inserts a line break in the field", ""},
}

type helpPanel struct {
	scroll int
}

func (m *model) openHelp() {
	group := m.keysGroup()
	m.help = &helpPanel{}
	m.help.scroll = m.helpGroupScroll(group)
}

func (m *model) helpGroupScroll(group string) int {
	for i, line := range m.helpBody() {
		if ansi.Strip(line) == group {
			return i
		}
	}
	return 0
}

func (m *model) closeHelp() {
	if m.help == nil {
		return
	}
	m.help = nil
	m.review.markItermDirty()
	if m.hasDecision() {
		m.rearmOpenDecision()
	}
}

func (m *model) questionKey(msg tea.KeyPressMsg, key string) tea.Cmd {
	if m.input.mode == inputPrompt && m.input.composer.empty() {
		m.openHelp()
		return nil
	}
	return m.composerKey(msg, key)
}

func (m *model) helpKey(key string) {
	if key == "esc" || key == "?" || key == "f1" {
		m.closeHelp()
		return
	}
	if m.help == nil {
		return
	}
	view := m.helpView()
	capacity := m.screen.panelBodyCapacity(&view, panelRows(view.layout, m.screen.height))
	_, shown, _ := m.screen.panelWindow(view, capacity)
	page := max(1, len(shown))
	step := panelScrollStep(key)
	switch key {
	case "pgup":
		step = -page
	case "pgdown":
		step = page
	}
	last := max(0, len(view.body)-max(1, capacity))
	m.help.scroll = min(max(min(view.scroll, last)+step, 0), last)
}

func (m *model) helpView() panelView {
	return panelView{kind: "help", layout: panelHelp, title: "Keys", body: m.helpBody(), actions: []string{m.iconSet().hint(helpHint)}, cursor: -1, scroll: m.help.scroll}
}

func (m *model) helpBody() []string {
	th := m.screen.dockTheme()
	rows := m.visibleKeyRows()
	commandRows := m.helpCommandRows()
	keyCells := m.measuredKeyCells(rows)
	for _, row := range commandRows {
		keyCells = max(keyCells, m.screen.cells(row.keys))
	}
	body := make([]string, 0, len(rows)+len(commandRows)+helpPage)
	group := ""
	for _, row := range rows {
		if row.group != group {
			if group != "" {
				body = append(body, "")
			}
			body = append(body, th.paint(roleDim, row.group))
			group = row.group
		}
		body = append(body, m.helpEntryIn(row, keyCells)...)
	}
	body = append(body, "", th.paint(roleDim, "Commands"))
	for _, row := range commandRows {
		body = append(body, m.helpEntryIn(row, keyCells)...)
	}
	body = append(body, "", th.paint(roleDim, "Status"))
	return append(body, m.statusLegend()...)
}

func (m *model) visibleKeyRows() []keyHelp {
	rows := make([]keyHelp, 0, len(keyTable))
	for _, row := range keyTable {
		if m.helpRowShown(row) {
			if row.id != "" {
				row.keys = m.screen.keys.label(row.id)
			}
			rows = append(rows, row)
		}
	}
	return rows
}

func (m *model) helpRowShown(row keyHelp) bool {
	if row.group == "Machines" {
		return m.machineCapable()
	}
	if row.id == keyEditor {
		return !m.machineCapable()
	}
	return true
}

func (m *model) machineCapable() bool { return m.conn.machine != "" || m.machines != nil }

func (m *model) helpCommandRows() []keyHelp {
	rows := make([]keyHelp, 0, 4)
	for _, cmd := range commands {
		switch cmd.name {
		case confirmClear, "exit":
			rows = append(rows, keyHelp{keys: "/" + cmd.name, action: cmd.summary})
		case "help":
			rows = append(rows, keyHelp{keys: "/" + cmd.name, action: "Show help for the current context"})
		case "preset":
			rows = append(rows, keyHelp{keys: "/" + cmd.name, action: "Choose a preset or open Decider to select a decision model"})
		}
	}
	return rows
}

func (m *model) measuredKeyCells(rows []keyHelp) int {
	widest := 0
	for _, row := range rows {
		widest = max(widest, m.screen.cells(row.keys))
	}
	return widest
}

func (m *model) helpEntryIn(row keyHelp, keyCells int) []string {
	th := m.screen.dockTheme()
	room := panelBodyWidth(&m.screen)
	indent := keyCells + 3
	stack := room-indent < helpActionMinCells || m.screen.cells(row.keys) > keyCells
	if stack {
		indent = helpStackCells
	}
	wrapped := m.screen.wrap(row.action, max(1, room-indent))
	lines := make([]string, 0, len(wrapped)+1)
	if stack {
		for _, keyLine := range m.screen.wrap(row.keys, max(1, room-2)) {
			lines = append(lines, th.paint(roleDim, "  "+keyLine))
		}
	} else {
		lines = append(lines, th.paint(roleDim, "  "+m.screen.pad(row.keys, keyCells)+" ")+th.paint(roleText, wrapped[0]))
		wrapped = wrapped[1:]
	}
	for _, line := range wrapped {
		lines = append(lines, strings.Repeat(" ", indent)+th.paint(roleText, line))
	}
	return lines
}

func (m *model) statusLegend() []string {
	left, right := m.bandSegments()
	lines := make([]string, 0, len(left)+len(right))
	for _, seg := range slices.Concat(left, right) {
		if seg.text == "" {
			continue
		}
		lines = append(lines, m.screen.dockTheme().paint(roleDim, m.legendLine(seg)))
	}
	return lines
}

func (m *model) legendLine(seg segment) string {
	icon, value := m.legendIconValue(seg)
	return strings.Join(nonEmpty(icon, seg.id, value), " ")
}

func (m *model) legendIconValue(seg segment) (string, string) {
	icons := m.iconSet()
	switch seg.id {
	case "machine", "model", "mark", "cost":
		return "", strings.TrimSpace(seg.text)
	case "effort":
		effort, _ := m.effectiveEffort()
		return seg.text, cmp.Or(effort, seg.text)
	case "approval":
		return seg.text, m.thread.approvalMode
	case "sandbox":
		return seg.text, m.legendSandboxValue()
	case "folder":
		return icons.folder, filepath.Base(m.workDir())
	case "queue":
		return icons.queue, strconv.Itoa(len(m.queue))
	case "context":
		return m.legendContextValue(seg)
	case "agents":
		return "", strings.TrimSpace(strings.TrimPrefix(seg.text, "Agents "))
	}
	return "", ""
}

func (m *model) legendContextValue(seg segment) (string, string) {
	if m.iconSet().nerd {
		return legendNerdContext(seg.text)
	}
	return "", legendLastField(seg.text)
}

func (m *model) legendSandboxValue() string {
	mode := m.sandboxStatus()
	if detail := sandboxFallbackDetail(m.thread.sandboxFallback); detail != "" {
		return mode + " (fallback: " + detail + ")"
	}
	return mode
}

func legendNerdContext(text string) (string, string) {
	fields := strings.Fields(text)
	return fields[0], fields[len(fields)-1]
}

func legendLastField(text string) string {
	fields := strings.Fields(text)
	return fields[len(fields)-1]
}

func nonEmpty(parts ...string) []string {
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}
