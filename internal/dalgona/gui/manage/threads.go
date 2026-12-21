//go:build gui

package manage

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"
	"time"

	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/panel"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	titleLimitBytes = 1024
	archivedPage    = 50
)

var titlePolicy = textinput.Policy{Lines: textinput.SingleLine, Limit: textinput.Limit{Unit: textinput.Bytes, Max: titleLimitBytes}}

func threadTitle(v *state.View, key state.ThreadKey) string {
	if v == nil {
		return key.Thread
	}
	if tv, ok := v.Thread(key); ok {
		return displayTitle(tv.Thread)
	}
	if t, ok := v.Summary(key); ok {
		return displayTitle(t)
	}
	return key.Thread
}

func displayTitle(t state.ThreadSummary) string { return cmp.Or(t.Name, t.Preview, t.ID) }

type Rename struct {
	base
	target state.ThreadKey
	name   form.Field
	save   form.Control
	op     mutation
	seeded bool
}

func newRename(h *Hub) *Rename {
	r := &Rename{name: form.Field{Policy: titlePolicy}}
	r.init(h)
	return r
}

func (r *Rename) Opened(route shell.Route) {
	r.reopen()
	r.target, r.seeded = route.Thread, false
	r.op.state, r.op.err = outcomeIdle, nil
}

func (r *Rename) Layout(gtx layout.Context, host shell.Env) layout.Dimensions {
	env := r.scene(host)
	r.work.settle()
	b := bind(env.View, r.target.Endpoint)
	current := threadTitle(env.View, r.target)
	if !r.seeded {
		r.name.Set(current)
		r.seeded = true
	}
	submitted := r.name.Update(gtx, r.frame.RequestDismiss).Submit
	hint := r.blocked(b, current)
	if (clicked(gtx, &r.save, hint != "") || submitted && hint == "") && !r.op.running() {
		r.submit(b)
	}
	r.hub.checkOutcome(gtx, &r.work, env.View, &r.op, func(jsontext.Value) { r.done() })
	r.save.Busy = ""
	if r.op.running() {
		r.save.Busy = "Renaming"
	}
	r.flush(env)
	return r.show(gtx, env, page{
		title:        "Rename thread",
		context:      panel.ThreadContext(env.View, r.target),
		dismissLabel: "Close",
		body: []layout.Widget{
			sayer(env, toneBody, messages.ManageCurrentTitle(current)),
			func(gtx layout.Context) layout.Dimensions {
				return layoutField(gtx, env, &r.name, "New title", r.op.running())
			},
			sayer(env, toneDim, hint),
			r.op.line(env),
		},
		footer: []action{{ctl: &r.save, label: "Rename", kind: chrome.ButtonPoint, off: hint != ""}},
	})
}

func (r *Rename) blocked(b binding, current string) string {
	proposed := r.name.Text()
	switch {
	case !b.live:
		return messages.ManageRenameBlocked(string(b.endpoint), state.PhaseName(b.phase))
	case textinput.VisuallyBlank(proposed):
		return "Enter a title."
	case proposed == current:
		return "The title is unchanged."
	}
	return ""
}

func (r *Rename) submit(b binding) {
	id := r.op.begin(rpc.MethodThreadNameSet, b, false)
	params := rpc.ThreadNameSetParams{ThreadID: r.target.Thread, Name: r.name.Text()}
	r.work.spawn(func() func() {
		err := r.hub.mutate(operationRequest{binding: b, deadline: metadataDeadline, method: rpc.MethodThreadNameSet, operationID: id, params: params, result: nil})
		return func() {
			if r.op.id != id {
				return
			}
			r.op.settle(err)
			if err == nil {
				r.done()
			}
		}
	})
}

func (r *Rename) done() {
	r.announce(platform.AnnounceCompletion, messages.ThreadRenamed(r.name.Text()))
	r.finish = true
}

type boxRisk struct {
	loading bool
	loaded  bool
	err     error
	bound   *rpc.RemoteBinding
	retry   form.Control
	gen     uint64
	thread  string
}

func (k *boxRisk) load(h *Hub, work *tasks, b binding, thread string, gen uint64) {
	k.loading, k.err = true, nil
	k.gen, k.thread = gen, thread
	work.spawn(func() func() {
		var st rpc.RemoteStatusResult
		err := h.call(b, metadataDeadline, rpc.MethodRemoteStatus, rpc.RemoteStatusParams{ThreadID: thread}, &st)
		return func() {
			if k.gen != gen {
				return
			}
			k.loading, k.loaded, k.err, k.bound = false, err == nil, err, nil
			for i := range st.Bindings {
				if st.Bindings[i].ThreadID == thread {
					k.bound = &st.Bindings[i]
				}
			}
		}
	})
}

func (k *boxRisk) lastBox() bool {
	return k.bound != nil && k.bound.State == "bound" && k.bound.BoxID != "" && len(k.bound.SharedThreadIDs) == 0
}

func (k *boxRisk) text(b binding) (tone, string) {
	switch {
	case b.live && !b.capabilities.Offers(rpc.FeatureRunnerManagement):
		return toneWarning, "This daemon cannot report remote runner bindings (runnerManagement:1). If this thread runs on a remote box, archiving its last thread destroys that box and any files not pulled. Upgrade the daemon to see the exact risk."
	case k.loading:
		return toneDim, "Checking the thread's runner binding…"
	case k.err != nil:
		return toneWarning, messages.ManageBoxCheckFailed(explain(k.err))
	case k.lastBox():
		return toneWarning, messages.ManageLastThread(k.bound.BoxID, k.bound.RunnerID)
	case k.bound != nil && k.bound.BoxID != "":
		return toneBody, messages.ManageSharedBox(k.bound.BoxID, len(k.bound.SharedThreadIDs))
	case k.loaded:
		return toneBody, "This thread runs without a remote box; archiving destroys no workspace."
	}
	return toneBody, ""
}

type Archive struct {
	base
	target  state.ThreadKey
	stop    form.Control
	stopFor state.Interrupt
	archive form.Control
	risk    boxRisk
	riskGen uint64
	pull    pullRun
	op      mutation
}

func newArchive(h *Hub) *Archive {
	a := &Archive{}
	a.init(h)
	return a
}

func (a *Archive) Opened(route shell.Route) {
	a.reopen()
	a.target = route.Thread
	a.stopFor = state.Interrupt{}
	a.riskGen++
	a.risk = boxRisk{}
	a.pull.reset()
	a.op.state, a.op.err = outcomeIdle, nil
}

func (a *Archive) Layout(gtx layout.Context, host shell.Env) layout.Dimensions {
	env := a.scene(host)
	a.work.settle()
	b := bind(env.View, a.target.Endpoint)
	if b.live && b.capabilities.Offers(rpc.FeatureRunnerManagement) && !a.risk.loading && !a.risk.loaded && a.risk.err == nil {
		a.risk.load(a.hub, &a.work, b, a.target.Thread, a.riskGen)
	}
	if clicked(gtx, &a.risk.retry, a.risk.loading) {
		a.risk.load(a.hub, &a.work, b, a.target.Thread, a.riskGen)
	}
	running := a.updateStop(gtx, env)
	a.pull.update(gtx, pullWork{hub: a.hub, work: &a.work, view: env.View}, b, a.target.Thread)
	off := a.blocked(b, running) != ""
	if clicked(gtx, &a.archive, off) {
		a.submit(b)
	}
	a.hub.checkOutcome(gtx, &a.work, env.View, &a.op, func(jsontext.Value) { a.done() })
	a.flush(env)
	return a.show(gtx, env, page{
		title:        "Archive thread",
		context:      panel.ThreadContext(env.View, a.target),
		dismissLabel: "Close",
		body:         a.body(env, b, running),
		footer:       a.footer(b, running),
	})
}

func (a *Archive) updateStop(gtx layout.Context, env scene) bool {
	next := state.Interrupt{Window: env.Window, Thread: a.target, Turn: activeTurn(env.View, a.target)}
	running := next.Turn != ""
	activated := a.stop.Clicked(gtx)
	if a.stopFor != next {
		a.stop = form.Control{}
		a.stopFor = next
	} else if running && activated {
		env.Submit(a.stopFor)
	}
	return running
}

func (a *Archive) body(env scene, b binding, running bool) []layout.Widget {
	riskTone, riskText := a.risk.text(b)
	body := []layout.Widget{
		sayer(env, toneHeading, threadTitle(env.View, a.target)),
		sayer(env, toneBody, "Archiving hides this thread from the active list. The daemon keeps its thread history, and you can restore it from Archived threads."),
		sayer(env, riskTone, riskText),
	}
	if a.risk.err != nil {
		body = append(body, buttons(env, action{ctl: &a.risk.retry, label: "Check again", kind: chrome.ButtonSecondary}))
	}
	if a.risk.lastBox() {
		body = append(body, a.pull.widgets(env, b, threadCwd(env.View, a.target))...)
	}
	if running {
		body = append(body, sayer(env, toneWarning, "Archive is unavailable while a turn is working; wait for it to finish or interrupt it first."))
	}
	return append(body, sayer(env, toneDim, a.blocked(b, running)), a.op.line(env))
}

func (a *Archive) footer(b binding, running bool) []action {
	actions := []action{}
	if running {
		actions = append(actions, action{ctl: &a.stop, label: "Interrupt turn", kind: chrome.ButtonSecondary})
	}
	return append(actions, action{ctl: &a.archive, label: "Archive", kind: chrome.ButtonPoint, off: a.blocked(b, running) != ""})
}

func (a *Archive) blocked(b binding, running bool) string {
	switch {
	case !b.live:
		return messages.ManageArchiveBlocked(string(b.endpoint), state.PhaseName(b.phase))
	case running:
		return "Archive waits until the running turn finishes."
	case a.op.running() || a.pull.op.running():
		return "Wait for the current operation to finish."
	case a.risk.loading:
		return "Wait for the runner check to finish."
	case a.risk.err != nil && b.capabilities.Offers(rpc.FeatureRunnerManagement):
		return "Check the runner binding again before archiving."
	}
	return ""
}

func (a *Archive) submit(b binding) {
	id := a.op.begin(rpc.MethodThreadArchive, b, false)
	params := rpc.ThreadArchiveParams{ThreadID: a.target.Thread}
	a.work.spawn(func() func() {
		err := a.hub.mutate(operationRequest{binding: b, deadline: pageDeadline, method: rpc.MethodThreadArchive, operationID: id, params: params, result: nil})
		return func() {
			if a.op.id != id {
				return
			}
			a.op.settle(err)
			if err == nil {
				a.done()
			}
		}
	})
}

func (a *Archive) done() {
	a.announce(platform.AnnounceCompletion, "Thread archived")
	a.finish = true
}

func activeTurn(v *state.View, key state.ThreadKey) string {
	if v == nil {
		return ""
	}
	if tv, ok := v.Thread(key); ok {
		return tv.ActiveTurn
	}
	return ""
}

func threadCwd(v *state.View, key state.ThreadKey) string {
	if v == nil {
		return ""
	}
	if tv, ok := v.Thread(key); ok {
		return tv.Thread.Cwd
	}
	return ""
}

type pullRun struct {
	op       mutation
	start    form.Control
	cancel   form.Control
	stop     context.CancelFunc
	unlisten func()
	progress *rpc.RemoteProgressNotification
	result   *rpc.RemotePullResult
}

type pullWork struct {
	hub  *Hub
	work *tasks
	view *state.View
}

func (p *pullRun) update(gtx layout.Context, w pullWork, b binding, thread string) {
	if clicked(gtx, &p.start, p.op.running() || !b.live) {
		p.run(w.hub, w.work, b, thread)
	}
	if clicked(gtx, &p.cancel, !p.op.running() || p.stop == nil) {
		p.stop()
	}
	w.hub.checkOutcome(gtx, w.work, w.view, &p.op, func(raw jsontext.Value) {
		var res rpc.RemotePullResult
		if json.Unmarshal(raw, &res) == nil {
			p.result = &res
		}
	})
}

func (p *pullRun) reset() {
	if p.stop != nil {
		p.stop()
	}
	if p.unlisten != nil {
		p.unlisten()
	}
	p.stop, p.unlisten, p.progress, p.result = nil, nil, nil, nil
	p.op.state, p.op.err = outcomeIdle, nil
}

func (p *pullRun) run(h *Hub, work *tasks, b binding, thread string) {
	id := p.op.begin(rpc.MethodRemotePull, b, false)
	p.progress, p.result = nil, nil
	ctx, stop := context.WithTimeout(h.ctx, longDeadline)
	p.stop = stop
	p.unlisten = h.listen(listenKey{endpoint: b.endpoint, method: rpc.MethodRemoteProgress, id: id}, func(raw jsontext.Value) {
		var ev rpc.RemoteProgressNotification
		if json.Unmarshal(raw, &ev) == nil {
			work.post(func() {
				if p.op.id == id {
					p.progress = &ev
				}
			})
		}
	})
	work.spawn(func() func() {
		var res rpc.RemotePullResult
		err := h.deps.Session.CallOperation(ctx, b.link, rpc.Operation{Method: rpc.MethodRemotePull, OperationID: id}, rpc.RemotePullParams{ThreadID: thread}, &res)
		return func() {
			stop()
			if p.op.id != id {
				return
			}
			p.unlisten()
			p.stop, p.unlisten = nil, nil
			p.op.settle(err)
			if err == nil {
				p.result = &res
			}
		}
	})
}

func (p *pullRun) widgets(env scene, b binding, cwd string) []layout.Widget {
	dest := cmp.Or(cwd, "the thread's working directory")
	out := []layout.Widget{
		sayer(env, toneBody, messages.ManagePullConfirmation(dest, string(b.endpoint))),
		buttons(env,
			action{ctl: &p.start, label: "Pull files", kind: chrome.ButtonSecondary, off: p.op.running() || !b.live},
			action{ctl: p.cancelClick(), label: "Stop pull", kind: chrome.ButtonQuiet}),
	}
	if p.progress != nil && p.op.running() {
		out = append(out, sayer(env, toneDim, progressText(p.progress.Phase, p.progress.Completed, p.progress.Total)))
	}
	out = append(out, p.op.line(env))
	if p.result != nil {
		out = append(out, pullResult(env, *p.result)...)
	}
	return out
}

func (p *pullRun) cancelClick() *form.Control {
	if !p.op.running() || p.stop == nil {
		return nil
	}
	return &p.cancel
}

func progressText(phase, completed, total string) string {
	if total == "" {
		return messages.ManagePullDone(phase, completed)
	}
	return messages.ManagePullProgress(phase, completed, total)
}

func pullResult(env scene, r rpc.RemotePullResult) []layout.Widget {
	out := []layout.Widget{sayer(env, toneBody, messages.ManagePullResult(r.ExitCode, len(r.ChangedPaths), len(r.ConflictPaths)))}
	if len(r.ChangedPaths) > 0 {
		out = append(out, sayer(env, toneCode, messages.ManageChangedPaths(strings.Join(r.ChangedPaths, "\n"))))
	}
	if len(r.ConflictPaths) > 0 {
		out = append(out, sayer(env, toneFailed, messages.ManageConflicts(strings.Join(r.ConflictPaths, "\n"))))
	}
	if r.Truncated {
		out = append(out, sayer(env, toneWarning, "The path lists are truncated at 1000 entries; the outcome above covers every path."))
	}
	if r.Output != "" {
		out = append(out, sayer(env, toneCode, r.Output))
	}
	return out
}

type Archived struct {
	base
	endpoint  client.EndpointID
	pick      []form.Control
	filter    form.Field
	rows      []state.ThreadSummary
	cursor    string
	loading   bool
	loaded    bool
	err       error
	epoch     uint64
	more      form.Control
	reload    form.Control
	restore   []form.Control
	ops       map[string]*mutation
	restored  []string
	connectTo form.Control
}

func newArchived(h *Hub) *Archived {
	a := &Archived{filter: form.Field{Policy: textinput.Policy{Lines: textinput.SingleLine, Limit: textinput.Limit{Unit: textinput.Bytes, Max: 1024}}}}
	a.init(h)
	return a
}

func (a *Archived) Opened(route shell.Route) {
	a.reopen()
	a.endpoint = route.Thread.Endpoint
	a.restart()
	a.restored = nil
}

func (a *Archived) restart() {
	a.epoch++
	a.rows, a.cursor, a.loading, a.loaded, a.err = nil, "", false, false, nil
	a.ops = map[string]*mutation{}
}

func (a *Archived) Layout(gtx layout.Context, host shell.Env) layout.Dimensions {
	env := a.scene(host)
	a.work.settle()
	a.chooseEndpoint(gtx, env)
	b := bind(env.View, a.endpoint)
	a.filter.Update(gtx, a.frame.RequestDismiss)
	a.updateList(gtx, b)
	if clicked(gtx, &a.connectTo, b.live) {
		env.Submit(state.Connect{Endpoint: a.endpoint})
	}
	visible := a.visible()
	a.updateRestore(gtx, b, visible)
	for _, m := range a.ops {
		a.hub.checkOutcome(gtx, &a.work, env.View, m, nil)
	}
	a.flush(env)
	return a.show(gtx, env, page{
		title:   "Archived threads",
		context: panel.EndpointContext(env.View, a.endpoint),
		body:    a.body(env, b, visible),
		footer:  a.footer(b),
	})
}

func (a *Archived) updateList(gtx layout.Context, b binding) {
	if b.live && !a.loaded && !a.loading && a.err == nil {
		a.load(b)
	}
	if clicked(gtx, &a.more, a.loading || a.cursor == "") {
		a.load(b)
	}
	if clicked(gtx, &a.reload, a.loading || !b.live) {
		a.restart()
		a.load(b)
	}
}

func (a *Archived) updateRestore(gtx layout.Context, b binding, visible []state.ThreadSummary) {
	at := pickedControl(gtx, a.restore, len(visible))
	if at >= 0 {
		a.unarchive(b, visible[at].ID)
	}
}

func (a *Archived) chooseEndpoint(gtx layout.Context, env scene) {
	eps := env.View.Endpoints()
	if a.endpoint == "" && len(eps) > 0 {
		a.endpoint = cmpEndpoint(env.Thread.Endpoint, eps[0].ID)
	}
	at := pickedControl(gtx, a.pick, len(eps))
	if at >= 0 && eps[at].ID != a.endpoint {
		a.endpoint = eps[at].ID
		a.restart()
	}
}

func cmpEndpoint(values ...client.EndpointID) client.EndpointID {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func (a *Archived) fetchPage(b binding, cursor string) ([]state.ThreadSummary, string, error) {
	var page rpc.ThreadListResponse
	err := a.hub.call(b, pageDeadline, rpc.MethodThreadList, rpc.ThreadListParams{Archived: true, Limit: archivedPage, Cursor: cursor}, &page)
	if err != nil {
		return nil, "", err
	}
	rows := make([]state.ThreadSummary, len(page.Data))
	for i := range page.Data {
		rows[i] = state.Summarize(page.Data[i])
	}
	return rows, page.NextCursor, nil
}

func (a *Archived) load(b binding) {
	a.loading, a.err = true, nil
	epoch, cursor := a.epoch, a.cursor
	a.work.spawn(func() func() {
		rows, next, err := a.fetchPage(b, cursor)
		return func() {
			if a.epoch != epoch {
				return
			}
			a.loading, a.err = false, err
			if err != nil {
				return
			}
			a.loaded, a.cursor = true, next
			a.appendPage(rows)
		}
	})
}

func (a *Archived) appendPage(rows []state.ThreadSummary) {
	known := make(map[string]bool, len(a.rows)+len(rows))
	for i := range a.rows {
		known[a.rows[i].ID] = true
	}
	for _, row := range rows {
		if !known[row.ID] {
			known[row.ID] = true
			a.rows = append(a.rows, row)
		}
	}
}

func (a *Archived) visible() []state.ThreadSummary {
	query := strings.ToLower(a.filter.Text())
	if query == "" {
		return a.rows
	}
	out := make([]state.ThreadSummary, 0, len(a.rows))
	for _, t := range a.rows {
		if strings.Contains(strings.ToLower(displayTitle(t)+" "+t.ID+" "+t.Cwd), query) {
			out = append(out, t)
		}
	}
	return out
}

func (a *Archived) unarchive(b binding, thread string) {
	m := a.ops[thread]
	if m == nil {
		m = &mutation{}
		a.ops[thread] = m
	}
	if m.running() || !b.live {
		return
	}
	id := m.begin(rpc.MethodThreadUnarchive, b, false)
	epoch := a.epoch
	a.work.spawn(func() func() {
		var res jsontext.Value
		err := a.hub.mutate(operationRequest{binding: b, deadline: pageDeadline, method: rpc.MethodThreadUnarchive, operationID: id, params: rpc.ThreadUnarchiveParams{ThreadID: thread}, result: &res})
		return func() {
			if a.epoch != epoch || m.id != id {
				return
			}
			m.settle(err)
			if err == nil {
				a.rows = slices.DeleteFunc(a.rows, func(r state.ThreadSummary) bool { return r.ID == thread })
				a.restored = append(a.restored, thread)
				a.announce(platform.AnnounceCompletion, "Thread restored to navigation")
			}
		}
	})
}

func (a *Archived) body(env scene, b binding, visible []state.ThreadSummary) []layout.Widget {
	body := []layout.Widget{
		a.endpointChoice(env),
		func(gtx layout.Context) layout.Dimensions {
			return layoutField(gtx, env, &a.filter, "Filter archived threads", false)
		},
		sayer(env, toneDim, "Unarchive restores the thread to navigation. A remote box destroyed by archiving, and files that were never pulled from it, are not restored."),
	}
	if len(a.restored) > 0 {
		body = append(body, sayer(env, toneAdded, messages.ManageRestored(len(a.restored), string(a.endpoint))))
	}
	body = append(body, a.status(env, b, len(visible))...)
	a.restore = fitControls(a.restore, len(visible))
	for i, t := range visible {
		body = append(body, a.row(env, t, &a.restore[i]))
	}
	return body
}

func (a *Archived) status(env scene, b binding, shown int) []layout.Widget {
	switch {
	case !b.live:
		return []layout.Widget{
			sayer(env, toneWarning, messages.ManageListArchivedBlocked(string(a.endpoint), state.PhaseName(b.phase))),
			buttons(env, action{ctl: &a.connectTo, label: messages.ManageConnect(string(a.endpoint)), kind: chrome.ButtonSecondary}),
		}
	case a.err != nil:
		return []layout.Widget{sayer(env, toneFailed, messages.ManageArchivedFailed(explain(a.err)))}
	case a.loading && len(a.rows) == 0:
		return []layout.Widget{sayer(env, toneDim, "Loading archived threads…")}
	case a.loaded && len(a.rows) == 0:
		return []layout.Widget{sayer(env, toneBody, messages.ManageNoArchived(string(a.endpoint)))}
	case len(a.rows) > 0 && shown == 0:
		return []layout.Widget{sayer(env, toneBody, "No loaded archived thread matches the filter.")}
	}
	return nil
}

func (a *Archived) row(env scene, t state.ThreadSummary, restore *form.Control) layout.Widget {
	m := a.ops[t.ID]
	running := m != nil && m.running()
	title := displayTitle(t)
	return func(gtx layout.Context) layout.Dimensions {
		items := []layout.Widget{
			sayer(env, toneHeading, title),
			sayer(env, toneDim, messages.ManageArchivedThread(t.ID, cmp.Or(t.Cwd, "no working directory"), unixTime(t.UpdatedAt))),
			buttons(env, action{ctl: restore, label: messages.ManageUnarchive(title), kind: chrome.ButtonSecondary, off: running}),
		}
		if m != nil {
			items = append(items, m.line(env))
		}
		return stack(gtx, theme.Space1, items...)
	}
}

func (a *Archived) endpointChoice(env scene) layout.Widget {
	return endpointChoiceWidget(env, &a.pick, a.endpoint, func(e state.EndpointView) string {
		return fmt.Sprintf("%s · %s", e.ID, state.PhaseName(e.Phase))
	})
}

func (a *Archived) footer(b binding) []action {
	return []action{
		{ctl: &a.more, label: "Load more", kind: chrome.ButtonSecondary, off: a.loading || a.cursor == ""},
		{ctl: &a.reload, label: "Reload", kind: chrome.ButtonQuiet, off: a.loading || !b.live},
	}
}

func unixTime(sec int64) string {
	if sec == 0 {
		return "unknown"
	}
	return time.Unix(sec, 0).Format("2006-01-02 15:04")
}
