//go:build gui

package decision

import (
	"slices"

	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const (
	commandGrantNote     = "Accept for thread also accepts later commands in this thread that start with the same first two words and match this command's sandbox escalation. The grant stays in the thread journal across restarts. A compound command creates no grant."
	fileGrantNote        = "Accept for thread also accepts later edits in this thread made with the same tool. The grant stays in the thread journal across restarts."
	trustNote            = "Trust workspace starts these servers and saves the workspace as trusted. Decline keeps them stopped until the dalgona host restarts. Not now keeps them stopped and asks again on the next turn."
	handleNote           = "Access applies only to this workspace handle, until it expires or is revoked."
	sandboxHoldNote      = "The choice holds for this thread. Cancel declines this command, and the next command asks again."
	sandboxAcceptNote    = "Every command in this thread then asks for your approval first, and thread grants do not apply."
	sandboxDangerousNote = "Commands in this thread then run without confinement under the thread's approval mode."
	escalationNote       = "Escalated: this command runs outside the harness sandbox."
)

var rightNotes = map[string]string{
	"read":     "Read: raw file contents under the root become readable from this window.",
	"write":    "Write: files under the root can be created, changed, renamed and removed from this window.",
	"terminal": "Terminal: commands can run in an interactive terminal on the runner.",
}

func rightsNotes(rights []string) []string {
	notes := make([]string, 0, len(rights))
	for _, r := range rights {
		if note, ok := rightNotes[r]; ok && !slices.Contains(notes, note) {
			notes = append(notes, note)
		}
	}
	return notes
}

func resolutionText(r state.ResolvedRequest, endpoint string) string {
	result := messages.DecisionResolution{Resolution: r.Resolution, Endpoint: endpoint, AnsweredHere: r.AnsweredHere}
	if r.Method == methodQuestion {
		return result.Question()
	}
	return result.Approval()
}

func kickerLine(kicker string, total int, endpoint string) string {
	return messages.DecisionKicker(kicker, total, endpoint)
}
