//go:build gui

package assistant

import (
	"slices"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

func statusCases() []cases.Case {
	current := advisorStatus([]rpc.AdvisorState{
		{Name: "Reviewer", Model: "claude-opus-4", Status: "reviewing", Notes: 2},
		{Name: "Planner", Model: "gpt-5.4", Status: "halted", Notes: 1},
	})
	delivered := rpc.MailStatus{RunOnMail: true, Pending: 1, AutoTurns: 4}
	denied := &rpc.RPCError{Code: rpc.CodeInternal, Message: threadReadOnly}
	return slices.Concat(statusReadCases(current, delivered), advisorCases(current, denied), mailCases(delivered, denied))
}

const (
	advisorOn         = "Turn advisor on"
	advisorOff        = "Turn advisor off"
	resetAdvisor      = "Reset advisor"
	mailOn            = "Turn run-on-mail on"
	mailOff           = "Turn run-on-mail off"
	heldMail          = "Mail held: turn interrupted; send a message to continue"
	journalUnreadable = "Journal unreadable"
	threadReadOnly    = "Thread is read-only"
)

func advisorStatus(result any) exchange {
	return call("dalgona/advisor/status", rpc.DalgonaAdvisorStatusParams{ThreadID: guitest.ThreadID}, result)
}

func mailStatus(result any) exchange {
	return call("dalgona/mail/status", rpc.DalgonaMailStatusParams{ThreadID: guitest.ThreadID}, result)
}

func buttonReady(r *guitest.Rig, name string, disabled bool) bool {
	for _, n := range r.Access.Nodes {
		if n.Role == platform.RoleButton && n.Name == name {
			return n.Disabled == disabled && !n.Bounds.Empty()
		}
	}
	return false
}

func awaitAdvisor(t *testing.T, r *guitest.Rig, note, toggle string) {
	t.Helper()
	must(t, r.Until(note, func() bool {
		return r.HasLabel(note) && buttonReady(r, toggle, false) && buttonReady(r, resetAdvisor, false)
	}))
}

func statusReadCases(current exchange, delivered rpc.MailStatus) []cases.Case {
	var out []cases.Case
	for _, tc := range []struct {
		panel
		on, off, loading, unavailable, ready string
		read                                 func(any) exchange
		missing                              error
		loaded                               exchange
	}{
		{advisor, advisorOn, advisorOff, "Reading advisor status", "The advisor is unavailable on Local", "Reviewing · 2 notes", advisorStatus, &rpc.RPCError{Code: rpc.CodeNotAvailable, Message: "Advisor not configured"}, current},
		{mail, mailOn, mailOff, "Reading mail status", "Mail is unavailable on Local", "1 message pending · 4 automatic turns", mailStatus, rpc.NativeKind(rpc.ErrorUnavailable), mailStatus(delivered)},
	} {
		unreadable := tc.read(&rpc.RPCError{Code: rpc.CodeInternal, Message: journalUnreadable})
		out = append(out,
			tc.screen("loading", "read", tc.loading, script(tc.read(pending{})), func(t *testing.T, r *guitest.Rig) {
				button(t, r, tc.on, disabled)
			}),
			tc.screen("unavailable", "disabled", tc.unavailable, script(tc.read(tc.missing)), func(t *testing.T, r *guitest.Rig) {
				readPanel(t, r, tc.unavailable)
				button(t, r, tc.on, disabled)
				if r.HasLabel("Try again") {
					t.Fatal("unavailable feature offered a read retry")
				}
			}),
			tc.screen("unreadable", "retry-offered", "Try again", script(unreadable), func(t *testing.T, r *guitest.Rig) {
				panelError(t, r, journalUnreadable)
				button(t, r, tc.on, disabled)
				button(t, r, "Try again", enabled)
			}),
			tc.screen("recovered", "retry", tc.ready, script(unreadable, tc.loaded), func(t *testing.T, r *guitest.Rig) {
				readPanel(t, r, "Try again")
				click(t, r, "Try again")
				readPanel(t, r, tc.ready)
				button(t, r, tc.off, enabled)
				if r.HasLabel(journalUnreadable) || r.HasLabel("Try again") {
					t.Fatal("retry left the failed read on screen")
				}
			}),
		)
	}
	return out
}

func advisorCases(current exchange, denied *rpc.RPCError) []cases.Case {
	off := advisorStatus([]rpc.AdvisorState{{Name: "Reviewer", Model: "claude-opus-4", Status: "disabled"}})
	idle := advisorStatus([]rpc.AdvisorState{{Name: "Reviewer", Model: "claude-opus-4", Status: "idle"}})
	return []cases.Case{
		advisor.screen("unattached", "open", "No advisor is attached", script(advisorStatus([]rpc.AdvisorState{})), func(t *testing.T, r *guitest.Rig) {
			must(t, r.Until("unattached advisor settled", func() bool {
				return r.HasLabel("No advisor is attached") && buttonReady(r, advisorOn, false) && buttonReady(r, resetAdvisor, true)
			}))
			readPanel(t, r, "No advisor is attached")
			button(t, r, advisorOn, enabled)
			button(t, r, resetAdvisor, disabled)
			alignTop(t, r, "No advisor is attached")
		}),
		advisor.screen("current", "open", "Reviewing · 2 notes", script(current), func(t *testing.T, r *guitest.Rig) {
			awaitAdvisor(t, r, "Reviewer · claude-opus-4", advisorOff)
			readPanel(t, r, "Reviewer · claude-opus-4", "Planner · gpt-5.4", "Halted · 1 note")
			button(t, r, advisorOff, enabled)
			button(t, r, resetAdvisor, enabled)
		}),
		advisor.screen("disabled", "turn-off", "Off · 0 notes", script(current,
			call("dalgona/advisor/set", rpc.DalgonaAdvisorSetParams{ThreadID: guitest.ThreadID}, struct{}{}), off), func(t *testing.T, r *guitest.Rig) {
			awaitAdvisor(t, r, "Reviewer · claude-opus-4", advisorOff)
			readPanel(t, r, advisorOff)
			click(t, r, advisorOff)
			awaitAdvisor(t, r, "Off · 0 notes", advisorOn)
			readPanel(t, r, "Off · 0 notes")
			button(t, r, advisorOn, enabled)
		}),
		advisor.screen("idle", "turn-on", "Idle · 0 notes", script(off,
			call("dalgona/advisor/set", rpc.DalgonaAdvisorSetParams{ThreadID: guitest.ThreadID, Enabled: true}, struct{}{}), idle), func(t *testing.T, r *guitest.Rig) {
			awaitAdvisor(t, r, "Off · 0 notes", advisorOn)
			readPanel(t, r, "Off · 0 notes")
			click(t, r, advisorOn)
			awaitAdvisor(t, r, "Idle · 0 notes", advisorOff)
			readPanel(t, r, advisorOff)
		}),
		advisor.screen("reset", "refreshed", "Idle · 0 notes", script(current,
			call("dalgona/advisor/reset", rpc.DalgonaAdvisorStatusParams{ThreadID: guitest.ThreadID}, struct{}{}), idle), func(t *testing.T, r *guitest.Rig) {
			awaitAdvisor(t, r, "Reviewer · claude-opus-4", advisorOff)
			readPanel(t, r, "Reviewing · 2 notes")
			click(t, r, resetAdvisor)
			awaitAdvisor(t, r, "Idle · 0 notes", advisorOff)
			readPanel(t, r, "Idle · 0 notes")
			button(t, r, resetAdvisor, enabled)
		}),
		advisor.screen("failed", "reset", threadReadOnly, script(current,
			call("dalgona/advisor/reset", rpc.DalgonaAdvisorStatusParams{ThreadID: guitest.ThreadID}, denied)), func(t *testing.T, r *guitest.Rig) {
			awaitAdvisor(t, r, "Reviewer · claude-opus-4", advisorOff)
			readPanel(t, r, advisorOff)
			click(t, r, resetAdvisor)
			awaitAdvisor(t, r, "Reviewer · claude-opus-4", advisorOff)
			panelError(t, r, threadReadOnly)
			readPanel(t, r, "Reviewing · 2 notes")
			button(t, r, resetAdvisor, enabled)
		}),
	}
}

func mailCases(delivered rpc.MailStatus, denied *rpc.RPCError) []cases.Case {
	waiting := mailStatus(rpc.MailStatus{Pending: 2, AutoTurns: 3, HeldReason: heldMail})
	return []cases.Case{
		mail.screen("held", "open", heldMail, script(waiting), func(t *testing.T, r *guitest.Rig) {
			readPanel(t, r, "Run-on-mail is off", "2 messages pending · 3 automatic turns")
			button(t, r, mailOn, enabled)
		}),
		mail.screen("enabled", "turn-on", "Run-on-mail is on", script(waiting,
			call("dalgona/mail/set", rpc.DalgonaMailSetParams{ThreadID: guitest.ThreadID, RunOnMail: true}, delivered)), func(t *testing.T, r *guitest.Rig) {
			readPanel(t, r, heldMail)
			click(t, r, mailOn)
			readPanel(t, r, "1 message pending · 4 automatic turns")
			button(t, r, mailOff, enabled)
			if r.HasLabel(heldMail) {
				t.Fatal("stale held reason after enabling run-on-mail")
			}
		}),
		mail.screen("empty", "turn-off", "0 messages pending · 0 automatic turns", script(mailStatus(delivered),
			call("dalgona/mail/set", rpc.DalgonaMailSetParams{ThreadID: guitest.ThreadID}, rpc.MailStatus{})), func(t *testing.T, r *guitest.Rig) {
			readPanel(t, r, mailOff)
			click(t, r, mailOff)
			readPanel(t, r, "Run-on-mail is off")
			button(t, r, mailOn, enabled)
		}),
		mail.screen("saving", "turn-off", "Changing run-on-mail", script(mailStatus(delivered),
			call("dalgona/mail/set", rpc.DalgonaMailSetParams{ThreadID: guitest.ThreadID}, pending{})), func(t *testing.T, r *guitest.Rig) {
			readPanel(t, r, mailOff)
			click(t, r, mailOff)
			readPanel(t, r, "Changing run-on-mail")
			must(t, r.WaitBusy(mailOff, "Changing"))
		}),
		mail.screen("failed", "turn-off", threadReadOnly, script(mailStatus(delivered),
			call("dalgona/mail/set", rpc.DalgonaMailSetParams{ThreadID: guitest.ThreadID}, denied)), func(t *testing.T, r *guitest.Rig) {
			readPanel(t, r, mailOff)
			click(t, r, mailOff)
			panelError(t, r, threadReadOnly)
			button(t, r, mailOff, enabled)
			readPanel(t, r, "Run-on-mail is on")
		}),
	}
}
