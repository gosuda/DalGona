//go:build gui

package manage

import (
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"slices"
	"strings"

	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/panel"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const boxWorkspace = "/workspace"

type Runner struct {
	base
	target   state.ThreadKey
	status   rpc.RemoteStatusResult
	loading  bool
	loaded   bool
	err      error
	epoch    uint64
	more     form.Control
	reload   form.Control
	files    form.Control
	terminal form.Control
	pull     pullRun
	gc       gcRun
}

type gcRun struct {
	preview     mutation
	destroy     mutation
	candidates  *rpc.RemoteGCResult
	result      *rpc.RemoteGCResult
	previewBtn  form.Control
	confirmBtn  form.Control
	staleLedger bool
}

func newRunner(h *Hub) *Runner {
	r := &Runner{}
	r.init(h)
	return r
}

func (r *Runner) Opened(route shell.Route) {
	r.reopen()
	r.target = route.Thread
	r.epoch++
	r.status, r.loading, r.loaded, r.err = rpc.RemoteStatusResult{}, false, false, nil
	r.pull.reset()
	r.gc = gcRun{}
}

func (r *Runner) Layout(gtx layout.Context, host shell.Env) layout.Dimensions {
	env := r.scene(host)
	r.work.settle()
	b := bind(env.View, r.target.Endpoint)
	gate := b.gate(rpc.FeatureRunnerManagement, "runner management")
	r.updateLoad(gtx, b, gate)
	r.updateNav(gtx, env)
	r.pull.update(gtx, pullWork{hub: r.hub, work: &r.work, view: env.View}, b, r.target.Thread)
	r.updateGC(gtx, env, b)
	r.flush(env)
	return r.show(gtx, env, page{
		title:   "Runner",
		context: panel.ThreadContext(env.View, r.target),
		body:    r.body(env, b, gate),
		footer:  r.footer(gate),
	})
}

func (r *Runner) updateLoad(gtx layout.Context, b binding, gate string) {
	if gate == "" && !r.loaded && !r.loading && r.err == nil {
		r.load(b, "")
	}
	if clicked(gtx, &r.more, r.loading || r.status.NextCursor == "") {
		r.load(b, r.status.NextCursor)
	}
	if clicked(gtx, &r.reload, r.loading || gate != "") {
		r.epoch++
		r.status, r.loaded, r.err = rpc.RemoteStatusResult{}, false, nil
		r.load(b, "")
	}
}

func (r *Runner) updateNav(gtx layout.Context, env scene) {
	if clicked(gtx, &r.files, false) {
		env.Open(shell.Route{Panel: "files", Thread: r.target})
	}
	if clicked(gtx, &r.terminal, false) {
		env.Open(shell.Route{Panel: "terminal", Thread: r.target})
	}
}

func (r *Runner) footer(gate string) []action {
	return []action{
		{ctl: &r.files, label: "Browse files", kind: chrome.ButtonSecondary},
		{ctl: &r.terminal, label: "Open terminal", kind: chrome.ButtonSecondary},
		{ctl: &r.reload, label: "Reload", kind: chrome.ButtonQuiet, off: r.loading || gate != ""},
	}
}

func (r *Runner) load(b binding, cursor string) {
	r.loading, r.err = true, nil
	epoch, thread := r.epoch, r.target.Thread
	r.work.spawn(func() func() {
		var page rpc.RemoteStatusResult
		err := r.hub.call(b, metadataDeadline, rpc.MethodRemoteStatus, rpc.RemoteStatusParams{ThreadID: thread, Cursor: cursor}, &page)
		return func() {
			if r.epoch != epoch {
				return
			}
			r.loading, r.err = false, err
			if err != nil {
				return
			}
			r.loaded = true
			r.status.Runners = append(r.status.Runners, page.Runners...)
			r.status.Bindings = append(r.status.Bindings, page.Bindings...)
			r.status.LedgerRevision, r.status.NextCursor = page.LedgerRevision, page.NextCursor
		}
	})
}

func (r *Runner) binding() *rpc.RemoteBinding {
	at := slices.IndexFunc(r.status.Bindings, func(b rpc.RemoteBinding) bool { return b.ThreadID == r.target.Thread })
	if at < 0 {
		return nil
	}
	return &r.status.Bindings[at]
}

func (r *Runner) body(env scene, b binding, gate string) []layout.Widget {
	body := []layout.Widget{
		sayer(env, toneHeading, threadTitle(env.View, r.target)),
	}
	if gate != "" {
		return append(body, sayer(env, toneWarning, gate))
	}
	switch {
	case r.err != nil:
		return append(body, sayer(env, toneFailed, messages.ManageRunnerFailed(explain(r.err))))
	case !r.loaded:
		return append(body, sayer(env, toneDim, messages.ManageLoadingRunner(string(r.target.Endpoint))))
	}
	body = append(body, r.modeWidgets(env)...)
	body = append(body, r.inventory(env)...)
	if bound := r.binding(); bound != nil && bound.State == "bound" && bound.BoxID != "" {
		body = append(body, sayer(env, toneHeading, "Pull"))
		body = append(body, r.pull.widgets(env, b, threadCwd(env.View, r.target))...)
	}
	return append(body, r.gcWidgets(env)...)
}

func (r *Runner) modeWidgets(env scene) []layout.Widget {
	bound := r.binding()
	cwd := cmp.Or(threadCwd(env.View, r.target), "unknown")
	ep, _ := endpointView(env.View, r.target.Endpoint)
	out := []layout.Widget{sayer(env, toneBody, modeText(ep.Kind, bound, r.target.Endpoint))}
	root := messages.ManageWorkspaceRoot(cwd)
	if bound != nil && bound.BoxID != "" {
		root = messages.ManageMappedRoot(cwd, boxWorkspace, bound.BoxID)
	}
	out = append(out, sayer(env, toneCode, root))
	if bound != nil {
		out = append(out, sayer(env, toneDim, archiveText(*bound)))
	}
	return append(out, sayer(env, toneDim, messages.ManageRunnerChanges(string(r.target.Endpoint))))
}

func modeText(kind client.EndpointKind, bound *rpc.RemoteBinding, endpoint client.EndpointID) string {
	prefix := ""
	if kind != client.EndpointLocal {
		prefix = messages.ManageRemoteDaemon(string(endpoint))
	}
	switch {
	case bound != nil && bound.BoxID != "" && bound.State == "bound":
		return messages.ManageArchiveExecution(prefix, bound.BoxID, bound.RunnerID)
	case bound != nil && bound.State == "destroyed":
		return messages.ManageDestroyedExecution(prefix, bound.RunnerID)
	}
	return messages.ManageLocalExecution(prefix, string(endpoint))
}

func archiveText(b rpc.RemoteBinding) string {
	shared := "no other thread shares it"
	if len(b.SharedThreadIDs) > 0 {
		shared = messages.ManageSharedThreads(strings.Join(b.SharedThreadIDs, ", "))
	}
	return messages.ManageBinding(b.State, cmp.Or(b.RunnerID, "local"), shared, cmp.Or(b.BindingRevision, "none"))
}

func (r *Runner) inventory(env scene) []layout.Widget {
	out := []layout.Widget{sayer(env, toneHeading, messages.ManageRunners(string(r.target.Endpoint)))}
	for _, rn := range r.status.Runners {
		availability := "available"
		if !rn.Available {
			availability = "unavailable: its service cannot be built"
		}
		out = append(out, sayer(env, toneBody, messages.ManageRunner(rn.Name, cmp.Or(rn.Service, "local"), availability, cmp.Or(strings.Join(rn.Capabilities, ", "), "no extra capabilities"))))
	}
	if r.status.NextCursor != "" {
		out = append(out, buttons(env, action{ctl: &r.more, label: "Load more runners", kind: chrome.ButtonQuiet, off: r.loading}))
	}
	return out
}

func (r *Runner) updateGC(gtx layout.Context, env scene, b binding) {
	g := &r.gc
	busy := g.preview.running() || g.destroy.running()
	if clicked(gtx, &g.previewBtn, busy || !b.live) {
		r.runGC(b, &g.preview, rpc.RemoteGCParams{Yes: false})
	}
	if clicked(gtx, &g.confirmBtn, busy || g.candidates == nil || len(g.candidates.Candidates) == 0 || g.candidates.Truncated) {
		r.runGC(b, &g.destroy, rpc.RemoteGCParams{Yes: true, PreviewRevision: g.candidates.PreviewRevision})
	}
	r.hub.checkOutcome(gtx, &r.work, env.View, &g.destroy, func(raw jsontext.Value) { r.gcDone(&g.destroy, raw, nil) })
}

func (r *Runner) runGC(b binding, m *mutation, p rpc.RemoteGCParams) {
	id := m.begin(rpc.MethodRemoteGC, b, false)
	r.gc.staleLedger = false
	r.work.spawn(func() func() {
		var raw jsontext.Value
		err := r.hub.mutate(operationRequest{binding: b, deadline: longDeadline, method: rpc.MethodRemoteGC, operationID: id, params: p, result: &raw})
		return func() {
			if m.id != id {
				return
			}
			m.settle(err)
			r.gcDone(m, raw, err)
		}
	})
}

func (r *Runner) gcDone(m *mutation, raw jsontext.Value, err error) {
	g := &r.gc
	if kindOf(err) == rpc.ErrorStaleRevision {
		g.staleLedger, g.candidates = true, nil
		return
	}
	var res rpc.RemoteGCResult
	if err != nil || json.Unmarshal(raw, &res) != nil {
		return
	}
	if m == &g.preview {
		g.candidates, g.result = &res, nil
		return
	}
	g.result, g.candidates = &res, nil
	r.announce(platform.AnnounceCompletion, messages.ManageGarbageCollected(string(r.target.Endpoint), len(res.Destroyed)))
}

func (r *Runner) gcWidgets(env scene) []layout.Widget {
	g := &r.gc
	out := []layout.Widget{
		sayer(env, toneHeading, "Garbage collection"),
		sayer(env, toneDim, messages.ManagePreviewCollection(string(r.target.Endpoint))),
		buttons(env, action{ctl: &g.previewBtn, label: "Preview removable boxes", kind: chrome.ButtonSecondary, off: g.preview.running() || g.destroy.running()}),
		g.preview.line(env),
	}
	if g.staleLedger {
		out = append(out, sayer(env, toneWarning, "The box ledger changed since the preview; nothing was removed. Preview again."))
	}
	if g.candidates != nil {
		out = append(out, candidateWidgets(env, r.target.Endpoint, g)...)
	}
	out = append(out, g.destroy.line(env))
	if g.result != nil {
		out = append(out, gcResultWidgets(env, *g.result)...)
	}
	return out
}

func candidateWidgets(env scene, endpoint client.EndpointID, g *gcRun) []layout.Widget {
	c := g.candidates
	if len(c.Candidates) == 0 {
		return []layout.Widget{sayer(env, toneBody, messages.ManageNoCandidates(string(endpoint)))}
	}
	out := []layout.Widget{sayer(env, toneWarning, messages.ManageConfirmCollection(len(c.Candidates), string(endpoint)))}
	for _, cand := range c.Candidates {
		out = append(out, sayer(env, toneCode, messages.ManageCandidate(cand.BoxID, cand.Service, cmp.Or(strings.Join(cand.ThreadIDs, ", "), "none"), cand.Reason)))
	}
	if c.Truncated {
		out = append(out, sayer(env, toneFailed, "This preview is truncated: the daemon did not disclose every removable box, so confirmation stays disabled rather than removing an unknown scope."))
		return out
	}
	label := messages.ManageRemoveBoxes(len(c.Candidates), string(endpoint))
	return append(out, buttons(env, action{ctl: &g.confirmBtn, label: label, kind: chrome.ButtonDestructive, off: g.destroy.running()}))
}

func gcResultWidgets(env scene, res rpc.RemoteGCResult) []layout.Widget {
	out := []layout.Widget{sayer(env, toneBody, messages.ManageBoxesRemoved(len(res.Destroyed), cmp.Or(strings.Join(res.Destroyed, ", "), "none")))}
	for _, f := range res.Failures {
		out = append(out, sayer(env, toneFailed, messages.ManageRemovalFailed(f.BoxID, f.Kind)))
	}
	if res.Truncated {
		out = append(out, sayer(env, toneWarning, "The lists above are truncated at 1000 entries."))
	}
	return out
}
