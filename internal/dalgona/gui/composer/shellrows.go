//go:build gui

package composer

import (
	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const shellRowsLabel = "Shell commands"

type shellRows struct {
	toggle map[uint64]*form.Control
	stop   map[uint64]*form.Control
	check  map[uint64]*form.Control
}

func shellClick(m *map[uint64]*form.Control, ticket uint64) *form.Control {
	if *m == nil {
		*m = map[uint64]*form.Control{}
	}
	c := (*m)[ticket]
	if c == nil {
		c = new(form.Control)
		(*m)[ticket] = c
	}
	return c
}

func shellStatus(r state.ShellRun) string {
	switch r.Phase {
	case state.ShellAuthorizing:
		return "Waiting for terminal permission"
	case state.ShellDeclined:
		return "Terminal permission declined; the command did not run"
	case state.ShellRunning:
		return messages.ComposerShellRunning(r.Root)
	case state.ShellExited:
		return exitStatus(r)
	case state.ShellTimedOut:
		return messages.ComposerShellTimeout(r.Truncated)
	case state.ShellCancelled:
		return messages.ComposerShellStopped(r.Truncated)
	case state.ShellFailed:
		return messages.ComposerShellFailure(r.Err)
	case state.ShellUnknown:
		return "Outcome unknown; check it before running the command again"
	}
	return ""
}

func exitStatus(r state.ShellRun) string {
	if r.ExitCode == nil {
		return messages.ComposerShellNoExitCode(r.Truncated)
	}
	_, lines := shellOutput(r.Output)
	return messages.ComposerShellExit(*r.ExitCode, lines, r.Truncated)
}

func hasOutput(r state.ShellRun) bool {
	switch r.Phase {
	case state.ShellExited, state.ShellTimedOut, state.ShellCancelled:
		return r.Output != ""
	case state.ShellAuthorizing, state.ShellDeclined, state.ShellRunning, state.ShellFailed, state.ShellUnknown:
	}
	return false
}

func (s *shellState) update(gtx layout.Context, d *Dock, env frame) {
	for _, r := range env.view.ShellRuns(d.key) {
		toggle := shellClick(&s.rows.toggle, r.Ticket)
		toggle.Disabled = !hasOutput(r)
		if toggle.Clicked(gtx) {
			s.shown[r.Ticket] = !s.shown[r.Ticket]
		}
		stop := shellClick(&s.rows.stop, r.Ticket)
		stop.Disabled = r.Phase != state.ShellRunning
		if stop.Clicked(gtx) {
			env.Submit(state.StopShell{Key: d.key, Ticket: r.Ticket})
		}
		check := shellClick(&s.rows.check, r.Ticket)
		check.Disabled = r.Phase != state.ShellUnknown
		if check.Clicked(gtx) {
			env.Submit(state.Check{OperationID: r.OperationID})
		}
	}
}

func (s *shellState) layout(gtx layout.Context, d *Dock, env frame, look dockLook) layout.Dimensions {
	runs := env.view.ShellRuns(d.key)
	if len(runs) == 0 {
		return layout.Dimensions{}
	}
	items := make([]layout.Widget, 0, len(runs))
	for _, r := range runs {
		items = append(items, func(gtx layout.Context) layout.Dimensions { return s.row(gtx, env, look, r) })
	}
	call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions { return column(gtx, theme.Space2, items...) })
	region(gtx, shellRowsLabel, call, dims)
	return dims
}

func (s *shellState) row(gtx layout.Context, env frame, look dockLook, r state.ShellRun) layout.Dimensions {
	title := messages.ComposerShellTitle(r.N, firstLine(r.Command))
	status := messages.ComposerShellTransient(shellStatus(r))
	head := func(gtx layout.Context) layout.Dimensions {
		return flow(gtx, theme.Space2, s.rowParts(env, look, r, title, status)...)
	}
	if !s.shown[r.Ticket] || !hasOutput(r) {
		return head(gtx)
	}
	output, _ := shellOutput(r.Output)
	body := func(gtx layout.Context) layout.Dimensions {
		st := small(look.palette.Text)
		st.Face, st.Tracking = platform.CodeFace, 0
		return chrome.PaintText(gtx, env.Shaper, st, previewLines(output, previewLineLimit))
	}
	return column(gtx, theme.Space1, head, body)
}

func (s *shellState) rowParts(env frame, look dockLook, r state.ShellRun, title, status string) []layout.Widget {
	ink := look.palette.Dim
	if r.Phase == state.ShellFailed || r.Phase == state.ShellDeclined {
		ink = look.palette.FailedText
	}
	parts := []layout.Widget{
		func(gtx layout.Context) layout.Dimensions {
			st := small(look.palette.Text)
			st.Face, st.Tracking = platform.CodeFace, 0
			return chrome.PaintText(gtx, env.Shaper, st, title)
		},
		func(gtx layout.Context) layout.Dimensions {
			return chrome.PaintText(gtx, env.Shaper, small(ink), status)
		},
	}
	if action, ok := s.action(r, title); ok {
		parts = append(parts, func(gtx layout.Context) layout.Dimensions {
			return action.layout(gtx, look)
		})
	}
	return parts
}

func (s *shellState) action(r state.ShellRun, title string) (control, bool) {
	switch {
	case r.Phase == state.ShellRunning:
		return control{ctl: shellClick(&s.rows.stop, r.Ticket), label: "Stop", describe: title, variant: variantDestructive}, true
	case r.Phase == state.ShellUnknown:
		return control{ctl: shellClick(&s.rows.check, r.Ticket), label: "Check outcome", describe: title, variant: variantSecondary}, true
	case hasOutput(r) && s.shown[r.Ticket]:
		return control{ctl: shellClick(&s.rows.toggle, r.Ticket), label: "Hide output", describe: title, variant: variantQuiet}, true
	case hasOutput(r):
		return control{ctl: shellClick(&s.rows.toggle, r.Ticket), label: "Show output", describe: title, variant: variantQuiet}, true
	}
	return control{}, false
}
