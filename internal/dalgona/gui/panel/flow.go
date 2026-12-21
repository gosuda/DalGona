//go:build gui

package panel

import (
	"strings"

	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"

	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"

	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

type flowPanel struct {
	thread      state.ThreadKey
	filter      form.Field
	pathFilter  string
	call        pending
	loaded      bool
	data        rpc.FlowQueryResult
	readErr     string
	refreshBtn  form.Control
	quoteClicks []form.Control
}

func (f *flowPanel) open(r shell.Route) {
	*f = flowPanel{
		thread:     r.Thread,
		pathFilter: r.Context,
		filter:     form.Field{Label: "Symbol filter", Policy: linePolicy},
	}
}

func (f *flowPanel) release(out *[]state.Intent) {
	f.call.release(out)
}

func (f *flowPanel) textInputFocused(gtx layout.Context) bool {
	return f.filter.Focused(gtx)
}

func (f *flowPanel) load(s *scene) {
	f.readErr = ""
	params := rpc.FlowQueryParams{
		ThreadID: f.thread.Thread,
		Symbol:   strings.TrimSpace(f.filter.Text()),
		Path:     f.pathFilter,
	}
	f.call.startCall(s, func(id state.CallID) state.Call {
		return state.FlowQueryCall(id, f.thread.Endpoint, params)
	})
}

func (f *flowPanel) settle(s *scene) {
	v, done := f.call.settle(s)
	if !done {
		return
	}
	res, err := decodeCall[rpc.FlowQueryResult](v)
	if err != nil {
		f.readErr = err.Error()
		return
	}
	f.loaded = true
	f.data = res
	f.quoteClicks = make([]form.Control, len(res.Untouched))
}

func (f *flowPanel) layout(gtx layout.Context, s *scene) layout.Dimensions {
	if f.thread.Thread == "" {
		return noThread(gtx, s, "flow")
	}
	if !f.loaded && f.readErr == "" && !f.call.running() {
		f.load(s)
	}
	f.settle(s)
	ev := f.filter.Update(gtx, s.frame.RequestDismiss)
	if (ev.Submit || f.refreshBtn.Clicked(gtx)) && !f.call.running() {
		f.load(s)
	}
	f.handleQuotes(gtx, s)
	f.refreshBtn.Busy = ""
	if f.call.running() {
		f.refreshBtn.Busy = "Checking"
	}
	content := f.body(s)
	n, row := rows(content)
	actions := []layout.Widget{func(gtx layout.Context) layout.Dimensions {
		return f.refreshBtn.Button(gtx, s.frame.Focusable, s.env, "Refresh", chrome.ButtonSecondary)
	}}
	return s.show(gtx, Content{
		Title:   titles["flow"],
		Context: ThreadContext(s.env.View, f.thread),
		Rows:    n,
		Row:     row,
		Actions: actions,
		Wide:    true,
		Reserve: fieldReserve(gtx),
	})
}

func (f *flowPanel) handleQuotes(gtx layout.Context, s *scene) {
	if s.env.Quote == nil {
		return
	}
	for i := range min(len(f.quoteClicks), len(f.data.Untouched)) {
		if f.quoteClicks[i].Clicked(gtx) {
			c := f.data.Untouched[i]
			s.env.Quote(messages.PanelInspectCaller(c.Path, c.Line, c.Symbol))
			s.close()
			return
		}
	}
}

func (f *flowPanel) body(s *scene) []layout.Widget {
	out := []layout.Widget{func(gtx layout.Context) layout.Dimensions { return f.filter.Layout(gtx, s.frame.Focusable, s.env) }}
	if f.pathFilter != "" {
		out = append(out, s.note(messages.PanelCallerScope(f.pathFilter)))
	}
	if f.readErr != "" {
		return append(out, s.alert(messages.PanelInspectCallersFailed(f.readErr)))
	}
	if !f.loaded {
		return append(out, s.note("Inspecting callers across the workspace…"))
	}
	if len(f.data.Symbols) > 0 {
		out = append(out, s.note(messages.PanelChangedSymbols(strings.Join(f.data.Symbols, ", "))))
	}
	out = append(out, f.untouchedWidgets(s)...)
	out = append(out, f.updatedWidgets(s)...)
	return out
}

func (f *flowPanel) untouchedWidgets(s *scene) []layout.Widget {
	out := []layout.Widget{s.legend(messages.PanelUntouchedCallers(len(f.data.Untouched)))}
	if len(f.data.Untouched) == 0 {
		return append(out, s.note("No untouched callers found."))
	}
	for i := range f.data.Untouched {
		idx := i
		c := f.data.Untouched[idx]
		out = append(out, f.callerRow(s, c, &f.quoteClicks[idx]))
	}
	return out
}

func (f *flowPanel) updatedWidgets(s *scene) []layout.Widget {
	out := []layout.Widget{s.legend(messages.PanelUpdatedCallers(len(f.data.Updated)))}
	if len(f.data.Updated) == 0 {
		return append(out, s.note("No updated callers found."))
	}
	for _, c := range f.data.Updated {
		out = append(out, f.callerRow(s, c, nil))
	}
	return out
}

func (f *flowPanel) callerRow(s *scene, c rpc.FlowCaller, quoteBtn *form.Control) layout.Widget {
	status := "Untouched"
	if c.Updated {
		status = "Updated"
	}
	head := messages.PanelCaller(c.Path, c.Line, c.Symbol, status)
	return func(gtx layout.Context) layout.Dimensions {
		children := []layout.FlexChild{
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				if c.Snippet == "" {
					return s.code(head)(gtx)
				}
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(s.code(head)),
					layout.Rigid(s.note(strings.TrimSpace(c.Snippet))),
				)
			}),
		}
		if quoteBtn != nil && s.env.Quote != nil {
			children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return quoteBtn.Button(gtx, s.frame.Focusable, s.env, "Quote", chrome.ButtonQuiet)
			}))
		}
		return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx, children...)
	}
}
