//go:build gui

package manage

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const cloudflareRefusal = "cloudflare boxes lose their files when the container stops; use sandbox0, modal, sprites, or docker for fully cloud mode"

var remoteFieldPolicy = textinput.Policy{Lines: textinput.SingleLine, Limit: textinput.Limit{Unit: textinput.Bytes, Max: 4096}}

type cloudKind uint8

const (
	cloudUp cloudKind = iota + 1
	cloudPull
	cloudDown
)

func (k cloudKind) verb() string {
	switch k {
	case cloudUp:
		return "Cloud up"
	case cloudPull:
		return "Cloud pull"
	case cloudDown:
		return "Box removal"
	}
	return "Cloud operation"
}

type cloudRun struct {
	kind     cloudKind
	id       string
	running  bool
	progress *client.Progress
	err      error
	box      client.CloudBox
	changed  bool
	copied   bool
	folder   string
	stop     context.CancelFunc
}

type endpointRow struct {
	connect    form.Control
	disconnect form.Control
	edit       form.Control
	up         form.Control
	pull       form.Control
	down       form.Control
	confirm    form.Control
	keep       form.Control
	folder     form.Control
	cancel     form.Control
	login      form.Control
	restart    form.Control
	retire     form.Control
	spare      form.Control
	again      restartRun
	copyAuth   form.Control
	copyAuthOn bool
	asking     cloudKind
	chosen     string
	spec       client.RemoteSpec
	specErr    error
	cloud      cloudRun
	leaving    bool
	leaveErr   error
}

type restartRun struct {
	probing   bool
	asking    bool
	running   bool
	done      bool
	reconnect bool
	daemon    client.Info
	err       error
}

type remoteForm struct {
	open      bool
	editing   string
	name      form.Field
	daemon    form.Control
	daemonOn  bool
	url       form.Field
	tokenFile form.Field
	service   form.Field
	image     form.Field
	template  form.Field
	save      form.Control
	discard   form.Control
	saving    bool
	err       error
}

func newRemoteForm() remoteForm {
	return remoteForm{
		name: form.Field{Policy: remoteFieldPolicy}, url: form.Field{Policy: remoteFieldPolicy}, tokenFile: form.Field{Policy: remoteFieldPolicy},
		service: form.Field{Policy: remoteFieldPolicy}, image: form.Field{Policy: remoteFieldPolicy}, template: form.Field{Policy: remoteFieldPolicy},
	}
}

func (f *remoteForm) fill(name string, spec client.RemoteSpec) {
	f.open, f.editing, f.err = true, name, nil
	f.name.Set(name)
	f.daemonOn = spec.Kind == client.RemoteDaemon
	f.url.Set(spec.URL)
	f.tokenFile.Set(spec.TokenFile)
	f.service.Set(spec.Service)
	f.image.Set(spec.Image)
	f.template.Set(spec.Template)
}

func (f *remoteForm) spec(previous client.RemoteSpec) client.RemoteSpec {
	if f.daemonOn {
		return client.RemoteSpec{Kind: client.RemoteDaemon, URL: f.url.Text(), TokenFile: f.tokenFile.Text()}
	}
	return client.RemoteSpec{Kind: client.RemoteBox, Service: f.service.Text(), Image: f.image.Text(), Template: f.template.Text(), BoxID: previous.BoxID}
}

type Endpoints struct {
	base
	rows    map[client.EndpointID]*endpointRow
	form    remoteForm
	add     form.Control
	saved   string
	listing []client.EndpointStatus
}

func newEndpoints(h *Hub) *Endpoints {
	e := &Endpoints{rows: map[client.EndpointID]*endpointRow{}, form: newRemoteForm()}
	e.init(h)
	return e
}

func (e *Endpoints) Opened(shell.Route) {
	e.reopen()
	e.saved = ""
}

func (e *Endpoints) row(id client.EndpointID) *endpointRow {
	r := e.rows[id]
	if r == nil {
		r = &endpointRow{}
		e.rows[id] = r
	}
	return r
}

func (e *Endpoints) Layout(gtx layout.Context, host shell.Env) layout.Dimensions {
	env := e.scene(host)
	e.work.settle()
	e.listing = e.hub.deps.Lifecycle.Endpoints()
	for _, s := range e.listing {
		e.updateRow(gtx, env, s)
	}
	e.updateForm(gtx)
	if clicked(gtx, &e.add, e.form.open || len(e.listing) >= client.MaxEndpoints) {
		e.form.fill("", client.RemoteSpec{Kind: client.RemoteBox})
		e.form.editing = ""
	}
	e.flush(env)
	return e.show(gtx, env, page{
		title:   "Endpoints",
		context: messages.ManageEndpointCount(len(e.listing), client.MaxEndpoints),
		body:    e.body(env),
		footer:  e.footer(),
	})
}

func (e *Endpoints) footer() []action {
	full := len(e.listing) >= client.MaxEndpoints
	return []action{{ctl: &e.add, label: "Add remote", kind: chrome.ButtonSecondary, off: e.form.open || full}}
}

func (e *Endpoints) body(env scene) []layout.Widget {
	body := []layout.Widget{
		sayer(env, toneDim, messages.ManageEndpointLimits(len(e.listing), client.MaxEndpoints, client.MaxLiveEndpoints)),
		sayer(env, toneDim, "A remote daemon or daemon in a box keeps its own thread history. A remote execution runner only runs a local thread's tools; manage runners from a thread's Runner panel."),
	}
	if len(e.listing) >= client.MaxEndpoints {
		body = append(body, sayer(env, toneWarning, messages.ManageEndpointLimit(client.MaxEndpoints)))
	}
	if e.saved != "" {
		body = append(body, sayer(env, toneAdded, e.saved))
	}
	if e.form.open {
		body = append(body, e.formWidgets(env)...)
	}
	for _, s := range e.listing {
		body = append(body, e.rowWidget(env, s))
	}
	return body
}

func endpointPhase(env scene, s client.EndpointStatus) (client.Phase, error) {
	if v, ok := endpointView(env.View, s.ID); ok {
		return v.Phase, v.Err
	}
	return s.Phase, nil
}

func liveish(p client.Phase) bool {
	return p == client.PhaseConnected || p == client.PhaseConnecting || p == client.PhaseReconnecting
}

func remoteKindWord(k client.EndpointKind) string {
	switch k {
	case client.EndpointLocal:
		return "Local daemon"
	case client.EndpointBox:
		return "Daemon in a box"
	case client.EndpointDaemon:
		return "Remote daemon"
	case client.EndpointSSH:
		return "SSH daemon"
	case client.EndpointDevice:
		return "Paired device"
	}
	return "Unknown endpoint"
}

func (e *Endpoints) updateRow(gtx layout.Context, env scene, s client.EndpointStatus) {
	r := e.row(s.ID)
	phase, _ := endpointPhase(env, s)
	if clicked(gtx, &r.connect, liveish(phase)) {
		env.Submit(state.Connect{Endpoint: s.ID})
	}
	if clicked(gtx, &r.disconnect, !liveish(phase) || r.leaving) {
		e.disconnect(s.ID, r)
	}
	if clicked(gtx, &r.edit, s.Kind == client.EndpointLocal || e.form.open) {
		e.loadSpec(s.ID, r, true)
	}
	e.updateRestart(gtx, env, s, r)
	e.updateCloud(gtx, env, s, r)
}

func (e *Endpoints) updateRestart(gtx layout.Context, env scene, s client.EndpointStatus, r *endpointRow) {
	if s.Kind != client.EndpointLocal {
		return
	}
	run := &r.again
	if run.reconnect {
		run.reconnect = false
		env.Submit(state.Connect{Endpoint: s.ID})
	}
	if clicked(gtx, &r.restart, run.probing || run.asking || run.running) {
		e.identify(s.ID, run)
	}
	if clicked(gtx, &r.spare, !run.asking) {
		run.asking = false
	}
	if clicked(gtx, &r.retire, !run.asking) {
		e.restart(s, run)
	}
}

func (e *Endpoints) identify(id client.EndpointID, run *restartRun) {
	*run = restartRun{probing: true}
	e.work.spawn(func() func() {
		ctx, cancel := context.WithTimeout(e.hub.ctx, metadataDeadline)
		defer cancel()
		daemon, err := e.hub.deps.Lifecycle.Daemon(ctx, id)
		return func() { *run = restartRun{asking: err == nil, daemon: daemon, err: err} }
	})
}

func (e *Endpoints) restart(s client.EndpointStatus, run *restartRun) {
	daemon := run.daemon
	*run = restartRun{running: true}
	e.work.spawn(func() func() {
		ctx, cancel := context.WithTimeout(e.hub.ctx, pageDeadline)
		defer cancel()
		err := e.hub.deps.Lifecycle.Restart(ctx, s.ID, daemon)
		return func() {
			*run = restartRun{done: err == nil, reconnect: err == nil, err: err}
			if err != nil {
				e.announce(platform.AnnounceFailure, messages.ManageRestartFailed(string(s.ID)))
				return
			}
			e.announce(platform.AnnounceCompletion, messages.ManageRestarted(string(s.ID)))
		}
	})
}

func (e *Endpoints) restartWidgets(env scene, s client.EndpointStatus, r *endpointRow) []layout.Widget {
	run := r.again
	switch {
	case run.probing:
		return []layout.Widget{sayer(env, toneDim, messages.ManageReadingIdentity(string(s.ID)))}
	case run.asking:
		return []layout.Widget{
			sayer(env, toneWarning, restartConsequences(s, run.daemon)),
			buttons(env, action{ctl: &r.retire, label: messages.ManageInterruptRestart(s.Label), kind: chrome.ButtonDestructive}, action{ctl: &r.spare, label: "Keep the daemon running", kind: chrome.ButtonQuiet}),
		}
	case run.running:
		return []layout.Widget{sayer(env, toneDim, messages.ManageRestarting(string(s.ID)))}
	case run.err != nil:
		return []layout.Widget{sayer(env, toneFailed, messages.ManageRestartError(run.err.Error()))}
	case run.done:
		return []layout.Widget{sayer(env, toneAdded, messages.ManageReconnecting(string(s.ID), s.Label))}
	}
	return nil
}

func restartConsequences(s client.EndpointStatus, daemon client.Info) string {
	if daemon.PID == 0 {
		return messages.ManageStartBackend(string(s.ID))
	}
	return messages.ManageRestartConsequences(string(s.ID), cmp.Or(daemon.Build, "unknown"), daemon.PID, s.Label)
}

func (e *Endpoints) disconnect(id client.EndpointID, r *endpointRow) {
	r.leaving, r.leaveErr = true, nil
	e.work.spawn(func() func() {
		err := e.hub.deps.Lifecycle.Disconnect(id)
		return func() { r.leaving, r.leaveErr = false, err }
	})
}

func (e *Endpoints) loadSpec(id client.EndpointID, r *endpointRow, edit bool) {
	spec, err := e.hub.deps.Lifecycle.Remote(string(id))
	r.spec, r.specErr = spec, err
	if edit && err == nil {
		e.form.fill(string(id), spec)
	}
}

func (e *Endpoints) updateForm(gtx layout.Context) {
	if !e.form.open {
		return
	}
	for _, f := range []*form.Field{&e.form.name, &e.form.url, &e.form.tokenFile, &e.form.service, &e.form.image, &e.form.template} {
		f.Update(gtx, e.frame.RequestDismiss)
	}
	if clicked(gtx, &e.form.daemon, e.form.saving || e.form.editing != "") {
		e.form.daemonOn = !e.form.daemonOn
	}
	if clicked(gtx, &e.form.discard, e.form.saving) {
		e.form.open = false
	}
	if clicked(gtx, &e.form.save, e.form.saving) {
		e.save()
	}
}

func (e *Endpoints) save() {
	name := e.form.name.Text()
	var previous client.RemoteSpec
	if r := e.rows[client.EndpointID(name)]; r != nil {
		previous = r.spec
	}
	spec := e.form.spec(previous)
	e.form.saving, e.form.err = true, nil
	e.work.spawn(func() func() {
		err := e.hub.deps.Lifecycle.SaveRemote(name, spec)
		return func() {
			e.form.saving, e.form.err = false, err
			if err != nil {
				return
			}
			e.form.open = false
			e.saved = messages.ManageRemoteSaved(name)
			e.announce(platform.AnnounceCompletion, e.saved)
		}
	})
}

func (e *Endpoints) formWidgets(env scene) []layout.Widget {
	f := &e.form
	off := f.saving
	title := "Add remote"
	if f.editing != "" {
		title = messages.ManageEditRemote(f.editing)
	}
	out := []layout.Widget{
		sayer(env, toneHeading, title),
		func(gtx layout.Context) layout.Dimensions {
			return layoutField(gtx, env, &f.name, "Remote name", off || f.editing != "")
		},
		func(gtx layout.Context) layout.Dimensions {
			return f.daemon.Check(gtx, env.owner.frame.Focusable, env.Env, form.Option{Label: "Remote daemon (url and token file) instead of a daemon in a box", Selected: f.daemonOn, Disabled: off || f.editing != ""})
		},
	}
	if f.daemonOn {
		out = append(out,
			func(gtx layout.Context) layout.Dimensions {
				return layoutField(gtx, env, &f.url, "Daemon URL (https or wss)", off)
			},
			func(gtx layout.Context) layout.Dimensions {
				return layoutField(gtx, env, &f.tokenFile, "Token file path", off)
			},
			sayer(env, toneDim, "The token stays in that file; dalgona never shows or copies its contents."))
	} else {
		out = append(out,
			func(gtx layout.Context) layout.Dimensions {
				return layoutField(gtx, env, &f.service, "Box service", off)
			},
			func(gtx layout.Context) layout.Dimensions {
				return layoutField(gtx, env, &f.image, "Box image (optional)", off)
			},
			func(gtx layout.Context) layout.Dimensions {
				return layoutField(gtx, env, &f.template, "Box template (optional)", off)
			})
	}
	out = append(out, sayer(env, toneDim, messages.RemoteSaveHint(cmp.Or(f.name.Text(), "<name>"))))
	if f.err != nil {
		out = append(out, sayer(env, toneFailed, messages.ManageNotSaved(f.err.Error())))
	}
	return append(out, buttons(env,
		action{ctl: &f.save, label: "Save remote", kind: chrome.ButtonPoint, off: off},
		action{ctl: &f.discard, label: "Discard changes", kind: chrome.ButtonQuiet, off: off}))
}

func (e *Endpoints) rowWidget(env scene, s client.EndpointStatus) layout.Widget {
	r := e.row(s.ID)
	phase, cause := endpointPhase(env, s)
	return func(gtx layout.Context) layout.Dimensions {
		items := []layout.Widget{
			sayer(env, toneHeading, s.Label),
			sayer(env, phaseTone(phase), fmt.Sprintf("%s · %s · %s", state.PhaseName(phase), remoteKindWord(s.Kind), s.ID)),
		}
		if cause != nil && phase != client.PhaseConnected {
			items = append(items, sayer(env, toneFailed, cause.Error()))
		}
		if r.leaveErr != nil {
			items = append(items, sayer(env, toneFailed, messages.ManageDisconnectFailed(r.leaveErr.Error())))
		}
		items = append(items, buttons(env, e.rowActions(s, r, phase)...))
		items = append(items, e.restartWidgets(env, s, r)...)
		if s.Kind == client.EndpointBox {
			items = append(items, e.cloudWidgets(env, s, r)...)
		}
		return stack(gtx, theme.Space1, items...)
	}
}

func phaseTone(p client.Phase) tone {
	switch p {
	case client.PhaseOffline:
		return toneWarning
	case client.PhaseFailed, client.PhaseIncompatible:
		return toneFailed
	case client.PhaseIdle, client.PhaseConnecting, client.PhaseConnected, client.PhaseReconnecting:
	}
	return toneDim
}

func (e *Endpoints) rowActions(s client.EndpointStatus, r *endpointRow, phase client.Phase) []action {
	actions := []action{
		{ctl: &r.connect, label: messages.ManageConnect(s.Label), kind: chrome.ButtonSecondary, off: liveish(phase)},
		{ctl: &r.disconnect, label: messages.ManageDisconnect(s.Label), kind: chrome.ButtonQuiet, off: !liveish(phase) || r.leaving},
	}
	if s.Kind != client.EndpointLocal {
		return append(actions, action{ctl: &r.edit, label: messages.ManageEdit(s.Label), kind: chrome.ButtonQuiet, off: e.form.open})
	}
	busy := r.again.probing || r.again.asking || r.again.running
	return append(actions, action{ctl: &r.restart, label: messages.ManageRestart(s.Label), kind: chrome.ButtonQuiet, off: busy})
}

func (e *Endpoints) updateCloud(gtx layout.Context, env scene, s client.EndpointStatus, r *endpointRow) {
	if s.Kind != client.EndpointBox {
		return
	}
	busy := r.cloud.running
	e.updateCloudKind(gtx, s, r, busy)
	if clicked(gtx, &r.copyAuth, busy) {
		r.copyAuthOn = !r.copyAuthOn
	}
	e.updateCloudOps(gtx, env, s, r, busy)
}

func (e *Endpoints) updateCloudKind(gtx layout.Context, s client.EndpointStatus, r *endpointRow, busy bool) {
	for kind, c := range map[cloudKind]*form.Control{cloudUp: &r.up, cloudPull: &r.pull, cloudDown: &r.down} {
		if clicked(gtx, c, busy) {
			r.asking, r.chosen, r.copyAuthOn = kind, "", false
			e.loadSpec(s.ID, r, false)
		}
	}
}

func (e *Endpoints) updateCloudOps(gtx layout.Context, env scene, s client.EndpointStatus, r *endpointRow, busy bool) {
	e.updateCloudPick(gtx, r, busy)
	if clicked(gtx, &r.confirm, busy || !e.confirmable(r)) {
		e.runCloud(s.ID, r)
	}
	if clicked(gtx, &r.cancel, !busy || r.cloud.stop == nil) {
		r.cloud.stop()
	}
	if clicked(gtx, &r.login, busy) {
		env.Open(shell.Route{Panel: "login", Thread: state.ThreadKey{Endpoint: s.ID}})
	}
}

func (e *Endpoints) updateCloudPick(gtx layout.Context, r *endpointRow, busy bool) {
	if clicked(gtx, &r.folder, busy) {
		e.chooseFolder(r)
	}
	if clicked(gtx, &r.keep, busy) {
		r.asking = 0
	}
}

func (e *Endpoints) chooseFolder(r *endpointRow) {
	title := "Choose the workspace to seed the box"
	if r.asking == cloudPull {
		title = "Choose the folder that receives the box's changes"
	}
	e.work.spawn(func() func() {
		path, err := e.hub.chooseFolder(title)
		return func() {
			if err != nil {
				r.cloud.err = err
				return
			}
			if path != "" {
				r.chosen = path
			}
		}
	})
}

func (e *Endpoints) confirmable(r *endpointRow) bool {
	switch {
	case r.specErr != nil || r.spec.Service == "cloudflare":
		return false
	case r.asking == cloudDown:
		return r.spec.BoxID != ""
	}
	return r.chosen != ""
}

func (e *Endpoints) runCloud(id client.EndpointID, r *endpointRow) {
	ctx, stop := context.WithTimeout(e.hub.ctx, longDeadline)
	op := rpc.NewOperationID()
	r.cloud = cloudRun{kind: r.asking, id: op, running: true, stop: stop, folder: r.chosen, copied: r.asking == cloudUp && r.copyAuthOn}
	life := e.hub.deps.Lifecycle
	progress := func(p client.Progress) {
		e.work.post(func() {
			if r.cloud.id == p.OperationID && p.Endpoint == id {
				r.cloud.progress = &p
			}
		})
	}
	req := client.CloudRequest{Endpoint: id, OperationID: op, Progress: progress}
	kind, folder, copyAuth, box := r.asking, r.chosen, r.copyAuthOn, r.spec.BoxID
	r.asking = 0
	e.work.spawn(func() func() {
		defer stop()
		var res cloudRun
		switch kind {
		case cloudUp:
			res.box, res.err = life.CloudUp(ctx, client.CloudUpRequest{CloudRequest: req, Workspace: folder, CopyAuth: copyAuth})
		case cloudPull:
			res.changed, res.err = life.CloudPull(ctx, client.CloudPullRequest{CloudRequest: req, Workspace: folder})
		case cloudDown:
			res.err = life.CloudDown(ctx, client.CloudDownRequest{CloudRequest: req, Box: box})
		}
		return func() {
			if r.cloud.id != op {
				return
			}
			r.cloud.running, r.cloud.stop, r.cloud.err, r.cloud.box, r.cloud.changed = false, nil, res.err, res.box, res.changed
			e.announceCloud(id, r.cloud)
		}
	})
}

func (e *Endpoints) announceCloud(id client.EndpointID, c cloudRun) {
	if c.err != nil {
		e.announce(platform.AnnounceFailure, messages.ManageCloudFailed(c.kind.verb(), string(id)))
		return
	}
	e.announce(platform.AnnounceCompletion, messages.ManageCloudFinished(c.kind.verb(), string(id)))
}

func (e *Endpoints) cloudWidgets(env scene, s client.EndpointStatus, r *endpointRow) []layout.Widget {
	busy := r.cloud.running
	out := []layout.Widget{buttons(env,
		action{ctl: &r.up, label: messages.ManageCloudUp(s.Label), kind: chrome.ButtonQuiet, off: busy},
		action{ctl: &r.pull, label: messages.ManageCloudPull(s.Label), kind: chrome.ButtonQuiet, off: busy},
		action{ctl: &r.down, label: messages.ManageRemoveRemoteBox(s.Label), kind: chrome.ButtonDestructive, off: busy})}
	if r.asking != 0 {
		out = append(out, e.confirmation(env, s, r)...)
	}
	return append(out, e.cloudStatus(env, s, r)...)
}

func (e *Endpoints) confirmation(env scene, s client.EndpointStatus, r *endpointRow) []layout.Widget {
	if r.specErr != nil {
		return []layout.Widget{sayer(env, toneFailed, messages.ManageRemoteReadFailed(r.specErr.Error()))}
	}
	if r.spec.Service == "cloudflare" {
		return []layout.Widget{sayer(env, toneFailed, cloudflareRefusal), buttons(env, action{ctl: &r.keep, label: "Back", kind: chrome.ButtonQuiet})}
	}
	switch r.asking {
	case cloudUp:
		return e.upConfirmation(env, s, r)
	case cloudPull:
		return []layout.Widget{
			sayer(env, toneBody, messages.ManageCloudPullConfirmation(cmp.Or(r.spec.BoxID, "(none recorded)"), r.spec.Service)),
			e.folderLine(env, r),
			buttons(env, action{ctl: &r.confirm, label: "Pull into folder", kind: chrome.ButtonSecondary, off: !e.confirmable(r)}, action{ctl: &r.keep, label: "Back", kind: chrome.ButtonQuiet}),
		}
	case cloudDown:
		return []layout.Widget{
			sayer(env, toneWarning, messages.ManageRemoveBoxConfirmation(cmp.Or(r.spec.BoxID, "(none recorded)"), r.spec.Service, s.Label)),
			buttons(env, action{ctl: &r.confirm, label: messages.ManageRemoveBox(r.spec.BoxID), kind: chrome.ButtonDestructive, off: !e.confirmable(r)}, action{ctl: &r.keep, label: "Keep box", kind: chrome.ButtonQuiet}),
		}
	}
	return nil
}

func (e *Endpoints) upConfirmation(env scene, s client.EndpointStatus, r *endpointRow) []layout.Widget {
	return []layout.Widget{
		sayer(env, toneBody, messages.ManageCloudUpConfirmation(s.Label, r.spec.Service)),
		e.folderLine(env, r),
		func(gtx layout.Context) layout.Dimensions {
			return r.copyAuth.Check(gtx, env.owner.frame.Focusable, env.Env, form.Option{Label: "Copy this computer's provider credentials into the box", Selected: r.copyAuthOn, Disabled: r.cloud.running})
		},
		buttons(env, action{ctl: &r.confirm, label: "Start box", kind: chrome.ButtonSecondary, off: !e.confirmable(r)}, action{ctl: &r.keep, label: "Back", kind: chrome.ButtonQuiet}),
	}
}

func (e *Endpoints) folderLine(env scene, r *endpointRow) layout.Widget {
	label := "No folder chosen"
	if r.chosen != "" {
		label = messages.ManageFolder(r.chosen)
	}
	return func(gtx layout.Context) layout.Dimensions {
		return form.Flow(gtx, theme.Space3, sayer(env, toneCode, label), buttons(env, action{ctl: &r.folder, label: "Choose folder", kind: chrome.ButtonSecondary}))
	}
}

func (e *Endpoints) cloudStatus(env scene, s client.EndpointStatus, r *endpointRow) []layout.Widget {
	c := r.cloud
	switch {
	case c.running:
		text := messages.ManageCloudStarting(c.kind.verb())
		if c.progress != nil {
			text = messages.ManageCloudProgress(c.kind.verb(), string(c.progress.Phase), c.progress.Done, c.progress.Total)
		}
		return []layout.Widget{sayer(env, toneDim, text), buttons(env, action{ctl: &r.cancel, label: messages.ManageCloudStop(c.kind.verb()), kind: chrome.ButtonQuiet})}
	case c.err != nil:
		return []layout.Widget{sayer(env, toneFailed, cloudFailure(c))}
	case c.kind == cloudUp:
		return e.upResult(env, s, r)
	case c.kind == cloudPull && c.changed:
		return []layout.Widget{sayer(env, toneAdded, messages.ManageCloudApplied(c.folder))}
	case c.kind == cloudPull:
		return []layout.Widget{sayer(env, toneBody, "Cloud pull found no changes in the box.")}
	case c.kind == cloudDown:
		return []layout.Widget{sayer(env, toneBody, "The box was removed and its record cleared.")}
	}
	return nil
}

func cloudFailure(c cloudRun) string {
	switch {
	case errors.Is(c.err, client.ErrBoxChanged):
		return "The box changed after you confirmed; nothing was removed. Review the new box and confirm again."
	case errors.Is(c.err, context.Canceled):
		return messages.ManageCloudStopped(c.kind.verb())
	}
	return messages.ManageCloudError(c.kind.verb(), c.err.Error())
}

func (e *Endpoints) upResult(env scene, s client.EndpointStatus, r *endpointRow) []layout.Widget {
	out := []layout.Widget{sayer(env, toneAdded, messages.ManageBoxReady(r.cloud.box.BoxID, r.cloud.box.Service, s.Label))}
	if !r.cloud.copied {
		out = append(out,
			sayer(env, toneBody, "No credentials were copied. Log in to a provider on that endpoint to start turns there."),
			buttons(env, action{ctl: &r.login, label: messages.ManageSignInOn(s.Label), kind: chrome.ButtonSecondary}))
	}
	return out
}
