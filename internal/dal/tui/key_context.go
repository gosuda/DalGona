package tui

import tea "charm.land/bubbletea/v2"

func (m *model) keysGroup() string {
	group := "Compose"
	if m.turnEmptyPrompt() {
		group = "Turn"
	}
	if m.ordinaryPanelOpen() {
		group = "Panels"
	}
	if m.settings != nil {
		group = "Settings"
	}
	if len(m.approvals) > 0 {
		group = "Approval"
	}
	if m.questionCardOpen() {
		group = "Questions"
	}
	if m.commandEditorFocused() {
		group = "Compose"
	}
	if m.review != nil {
		group = "Review"
	}
	if m.machines != nil {
		group = "Machines"
	}
	return group
}

func (m *model) turnEmptyPrompt() bool {
	return m.turnLive() && m.input.mode == inputPrompt && m.input.composer.empty()
}

func (m *model) ordinaryPanelOpen() bool {
	return m.confirm != nil || m.list != nil || m.login != nil || m.info != nil
}

func (m *model) questionCardOpen() bool {
	return len(m.approvals) > 0 && m.approvals[0].card != nil
}

func (m *model) commandEditorFocused() bool {
	return m.panelCommandFocused() || m.basicSteerFocused()
}

func (m *model) basicSteerFocused() bool {
	return m.steeringDraft() && m.approvals[0].card == nil
}

func (m *model) steeringDraft() bool {
	return len(m.approvals) > 0 && m.approvals[0].steer
}

func (m *model) handleKeysShortcut(msg tea.KeyPressMsg) bool {
	if m.help != nil && m.keysTextContent(msg) {
		return true
	}
	handled := false
	switch key := msg.String(); {
	case msg.Code == tea.KeyF1:
		if m.help != nil {
			m.closeHelp()
		} else {
			m.openHelp()
		}
		handled = true
	case m.help != nil:
		handled = m.helpOwnedKey(key)
	case key == "?" && m.typedQuestionOpens(msg):
		m.openHelp()
		handled = true
	}
	return handled
}

func (m *model) keysTextContent(msg tea.KeyPressMsg) bool {
	return msg.Code == tea.KeyExtended || m.input.pasting
}

func (m *model) typedQuestionOpens(msg tea.KeyPressMsg) bool {
	if msg.Code != '?' || m.keysTextContent(msg) {
		return false
	}
	return m.machines != nil || (!m.questionTextActive(msg) && m.questionOpensKeys())
}

func (m *model) helpOwnedKey(key string) bool {
	handled := true
	switch key {
	case "ctrl+c", "ctrl+z", "f6", "/":
		handled = false
	case "enter":
		if m.exitArmed() {
			handled = false
		}
	case "esc", "?":
		m.closeHelp()
	case "up", "down", "pgup", "pgdown":
		m.helpKey(key)
	}
	return handled
}

func (m *model) questionTextActive(msg tea.KeyPressMsg) bool {
	return msg.Code == tea.KeyExtended ||
		m.input.pasting ||
		m.machines != nil ||
		m.panelCommandFocused() ||
		m.popupShown() ||
		m.textMode() != inputPrompt ||
		m.editingAsk() ||
		m.steeringDraft()
}

func (m *model) questionOpensKeys() bool {
	return m.emptyPromptQuestion() || m.hasDecision()
}

func (m *model) emptyPromptQuestion() bool {
	return m.input.mode == inputPrompt &&
		m.input.composer.empty() &&
		m.input.panelDraft == nil &&
		m.review == nil &&
		!m.panelOpen()
}

func (m *model) closeHelpForSlash(key string) {
	if key == "/" && m.help != nil {
		m.closeHelp()
	}
}

func (m *model) exitArmed() bool {
	armed := m.panelFieldExit() || m.input.exitPrefix == "/exit"
	if m.panelCommandFocused() && len(m.input.composer.chips) == 0 && m.input.composer.Value() == "/exit" {
		armed = true
	}
	if len(m.approvals) > 0 {
		quit, handled := m.fieldExit("enter")
		armed = armed || (handled && quit)
	}
	return armed
}
