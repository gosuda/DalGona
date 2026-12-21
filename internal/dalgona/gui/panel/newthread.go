//go:build gui

package panel

import (
	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"

	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const folderTitle = "Choose a working directory"

type newThreadPanel struct {
	dialogs   Dialogs
	endpoint  client.EndpointID
	picker    endpointPicker
	path      form.Field
	folder    string
	chooseErr string
	choose    form.Control
	op        operation
}

func (n *newThreadPanel) open(r shell.Route) {
	*n = newThreadPanel{dialogs: n.dialogs, picker: n.picker, endpoint: r.Thread.Endpoint}
	n.path = form.Field{Label: "Working directory path", Policy: linePolicy}
}

func (n *newThreadPanel) release(*[]state.Intent) { n.op.call = pending{} }

func (n *newThreadPanel) chosen(result platform.DialogResult, err error) {
	switch {
	case err != nil:
		n.chooseErr = messages.PanelFolderChoiceFailed(err.Error())
	case !result.Cancelled && len(result.Files) > 0:
		n.folder, n.chooseErr = result.Files[0], ""
	}
}

func (n *newThreadPanel) local(v *state.View) bool {
	ep, _ := endpointView(v, n.endpoint)
	return ep.Kind == client.EndpointLocal
}

func (n *newThreadPanel) directory(v *state.View) string {
	if n.local(v) {
		return n.folder
	}
	return n.path.Text()
}

func (n *newThreadPanel) update(gtx layout.Context, s *scene) {
	n.endpoint = defaultEndpoint(s.env, n.endpoint)
	if id, changed := n.picker.update(gtx, s.env.View.Endpoints(), n.endpoint); changed && !n.op.call.running() {
		n.endpoint, n.op.err = id, ""
	}
	ev := n.path.Update(gtx, s.frame.RequestDismiss)
	if n.choose.Clicked(gtx) {
		n.chooseFolder()
	}
	if (n.op.run.Clicked(gtx) || ev.Submit) && !n.op.call.running() {
		n.start(s)
	}
	if v, ok := n.op.settle(s); ok {
		n.started(s, v)
	}
}

func (n *newThreadPanel) chooseFolder() {
	if n.dialogs == nil {
		return
	}
	n.chooseErr = ""
	if err := n.dialogs.ShowDialog(platform.DialogRequest{Kind: platform.DialogChooseFolder, Title: folderTitle}); err != nil {
		n.chooseErr = messages.PanelFolderChooserFailed(err.Error())
	}
}

func (n *newThreadPanel) start(s *scene) {
	dir := n.directory(s.env.View)
	if err := linePolicy.Check(dir); err != nil {
		n.op.err = form.FaultNotice(err, linePolicy)
		return
	}
	ep, _ := endpointView(s.env.View, n.endpoint)
	params := rpc.ThreadStartParams{Model: ep.Config.Model, Cwd: dir}
	if ep.Config.ModelReasoningEffort != "" {
		params.Config = &rpc.ThreadStartConfig{ModelReasoningEffort: ep.Config.ModelReasoningEffort}
	}
	n.op.failed = messages.PanelThreadStartFailurePrefix(endpointName(s.env.View, n.endpoint))
	n.op.start(s, request{endpoint: n.endpoint, method: "thread/start", params: params})
}

func (n *newThreadPanel) started(s *scene, v state.CallView) {
	started, err := decode[rpc.ThreadStartResponse](v)
	if err != nil || started.Thread.ID == "" {
		n.op.err = messages.PanelUnnamedThread(endpointName(s.env.View, n.endpoint))
		return
	}
	s.announce(platform.AnnounceCompletion, messages.PanelThreadStarted(started.Cwd))
	s.close()
	if s.env.Navigate != nil {
		s.env.Navigate(state.ThreadKey{Endpoint: v.Endpoint, Thread: started.Thread.ID})
	}
}

func (n *newThreadPanel) layout(gtx layout.Context, s *scene) layout.Dimensions {
	n.update(gtx, s)
	content := n.picker.choices(s, "Run on", n.endpoint)
	content = append(content, n.facts(s)...)
	content = append(content, n.directoryRows(s)...)
	content = append(content, n.op.status(s, "Starting the thread")...)
	label := "New thread"
	if n.op.err != "" {
		label = "Try again"
	}
	rowsN, row := rows(content)
	return s.show(gtx, Content{
		Title: titles["new"], Context: EndpointContext(s.env.View, n.endpoint), Rows: rowsN, Row: row, Dismiss: "Close",
		Actions: []layout.Widget{n.op.button(s, label, "Starting", chrome.ButtonPoint)},
	})
}

func (n *newThreadPanel) facts(s *scene) []layout.Widget {
	ep, _ := endpointView(s.env.View, n.endpoint)
	model := messages.PanelThreadModel(ep.Config.Model, ep.Config.ModelReasoningEffort)
	out := []layout.Widget{s.para(model)}
	if ep.Config.ApprovalPolicy != "" {
		out = append(out, s.note(messages.PanelApproval(ep.Config.ApprovalPolicy)))
	}
	if ep.Config.SandboxMode != "" {
		out = append(out, s.note(messages.PanelSandbox(ep.Config.SandboxMode)))
	}
	return append(out, s.note(messages.PanelRunner(endpointName(s.env.View, n.endpoint))))
}

func (n *newThreadPanel) directoryRows(s *scene) []layout.Widget {
	if !n.local(s.env.View) {
		return []layout.Widget{
			func(gtx layout.Context) layout.Dimensions { return n.path.Layout(gtx, s.frame.Focusable, s.env) },
			s.note(messages.PanelRemoteDirectory(endpointName(s.env.View, n.endpoint))),
		}
	}
	shown := "Working directory: the daemon's default"
	if n.folder != "" {
		shown = messages.PanelWorkingDirectory(n.folder)
	}
	out := []layout.Widget{s.para(shown)}
	if n.dialogs == nil {
		return append(out, s.note("This window has no folder chooser; the daemon's default directory is used."))
	}
	out = append(out, func(gtx layout.Context) layout.Dimensions {
		return n.choose.Button(gtx, s.frame.Focusable, s.env, "Choose folder", chrome.ButtonSecondary)
	})
	if n.chooseErr != "" {
		out = append(out, s.alert(n.chooseErr))
	}
	return out
}
