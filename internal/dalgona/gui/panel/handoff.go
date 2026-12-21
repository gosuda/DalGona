//go:build gui

package panel

import (
	"strings"

	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"

	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"

	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

type handoffPanel struct {
	thread    state.ThreadKey
	goal      form.Field
	call      pending
	done      bool
	result    rpc.HandoffResult
	errText   string
	copied    bool
	createBtn form.Control
	openBtn   form.Control
	copyBtn   form.Control
}

func (h *handoffPanel) open(r shell.Route) {
	*h = handoffPanel{
		thread: r.Thread,
		goal:   form.Field{Label: "Next thread goal (optional)", Policy: linePolicy},
	}
}

func (h *handoffPanel) release(out *[]state.Intent) {
	h.call.release(out)
}

func (h *handoffPanel) textInputFocused(gtx layout.Context) bool {
	return h.goal.Focused(gtx)
}

func (h *handoffPanel) create(s *scene) {
	h.errText, h.copied = "", false
	h.call.startCall(s, func(id state.CallID) state.Call {
		return state.HandoffCall(id, h.thread.Endpoint, rpc.HandoffParams{
			ThreadID: h.thread.Thread,
			Goal:     strings.TrimSpace(h.goal.Text()),
		})
	})
}

func (h *handoffPanel) settle(s *scene) {
	v, done := h.call.settle(s)
	if !done {
		return
	}
	res, err := decodeCall[rpc.HandoffResult](v)
	if err != nil {
		h.errText = err.Error()
		s.announce(platform.AnnounceFailure, h.errText)
		return
	}
	h.done, h.result = true, res
	s.env.Submit(state.LoadThreads{Endpoint: h.thread.Endpoint})
	s.announce(platform.AnnounceCompletion, messages.PanelHandoffCreated(res.NewThreadID))
}

func (h *handoffPanel) handleClicks(gtx layout.Context, s *scene) {
	ev := h.goal.Update(gtx, s.frame.RequestDismiss)
	if (ev.Submit || h.createBtn.Clicked(gtx)) && !h.call.running() {
		h.create(s)
	}
	h.handleResultClicks(gtx, s)
}

func (h *handoffPanel) handleResultClicks(gtx layout.Context, s *scene) {
	if h.openBtn.Clicked(gtx) && h.done && h.result.NewThreadID != "" && s.env.Navigate != nil {
		s.env.Navigate(state.ThreadKey{Endpoint: h.thread.Endpoint, Thread: h.result.NewThreadID})
		s.close()
	}
	if h.copyBtn.Clicked(gtx) && h.result.Brief != "" {
		if err := platform.WriteText(gtx.Source, h.result.Brief); err != nil {
			h.errText = err.Error()
		} else {
			h.copied = true
		}
	}
}

func (h *handoffPanel) layout(gtx layout.Context, s *scene) layout.Dimensions {
	if h.thread.Thread == "" {
		return noThread(gtx, s, "handoff")
	}
	h.settle(s)
	h.handleClicks(gtx, s)
	content := h.body(s)
	n, row := rows(content)
	h.createBtn.Busy = ""
	if h.call.running() {
		h.createBtn.Busy = "Creating"
	}
	actions := []layout.Widget{
		func(gtx layout.Context) layout.Dimensions {
			return h.createBtn.Button(gtx, s.frame.Focusable, s.env, "Create handoff thread", chrome.ButtonPoint)
		},
	}
	if h.done {
		actions = append(actions,
			func(gtx layout.Context) layout.Dimensions {
				return h.openBtn.Button(gtx, s.frame.Focusable, s.env, "Open new thread", chrome.ButtonSecondary)
			},
			func(gtx layout.Context) layout.Dimensions {
				return h.copyBtn.Button(gtx, s.frame.Focusable, s.env, "Copy brief", chrome.ButtonQuiet)
			},
		)
	}
	return s.show(gtx, Content{
		Title:   titles["handoff"],
		Context: ThreadContext(s.env.View, h.thread),
		Rows:    n,
		Row:     row,
		Actions: actions,
		Wide:    true,
	})
}

func (h *handoffPanel) body(s *scene) []layout.Widget {
	out := []layout.Widget{
		s.note("Creates a fresh thread seeded with a compact brief from the current thread."),
		func(gtx layout.Context) layout.Dimensions { return h.goal.Layout(gtx, s.frame.Focusable, s.env) },
	}
	if h.errText != "" {
		out = append(out, s.alert(h.errText))
	}
	if h.done {
		out = append(out,
			s.legend(messages.PanelHandoffThread(h.result.NewThreadID)),
			s.para(h.result.Brief),
		)
		if h.copied {
			out = append(out, s.note("Copied brief to clipboard."))
		}
	}
	return out
}
