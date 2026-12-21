package tui

import (
	"fmt"
	"strings"
)

const (
	boundaryNew      = "New thread"
	boundaryResumed  = "Resumed"
	boundaryForked   = "Forked"
	boundaryCleared  = "Context cleared"
	clearConsequence = "earlier messages stay visible but leave model context"
)

func threadKey(threadID string, load int) string {
	return fmt.Sprintf("thread:%s:%d", threadID, load)
}

func (m *model) threadBoundary(verb string) string {
	return m.boundaryLine(verb + m.iconSet().separator + m.thread.title)
}

func (m *model) clearBoundary() string {
	return m.boundaryLine(boundaryCleared + m.iconSet().separator + clearConsequence)
}

func (m *model) boundaryLine(label string) string {
	rule := strings.Repeat(m.iconSet().rule, 2)
	fitted := m.screen.fit(rule+" "+label+" "+rule, terminalWidth(m.screen.width))
	return m.screen.theme.paint(roleDim, fitted)
}
