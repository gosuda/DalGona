//go:build gui

package manage

import (
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"gioui.org/io/clipboard"
	"gioui.org/layout"
	"gioui.org/op"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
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
	listLimit      = 100
	pathLimitBytes = 4096
	heldRetry      = 5 * time.Second
)

var (
	filesRights = []string{"read", "write"}
	pathPolicy  = textinput.Policy{Lines: textinput.SingleLine, Limit: textinput.Limit{Unit: textinput.Bytes, Max: pathLimitBytes}}
)

type grantPhase uint8

const (
	grantClosed grantPhase = iota
	grantOpening
	grantOpen
	grantFailed
)

type pendingMove uint8

const (
	moveNone pendingMove = iota
	moveClose
	moveTarget
	moveRoute
)

type Files struct {
	base
	target        state.ThreadKey
	view          *state.View
	phase         grantPhase
	lease         lease
	openErr       error
	routePath     string
	routeErr      error
	openBtn       form.Control
	dir           string
	entries       []rpc.WorkspaceFileMetadata
	cursor        string
	revision      string
	listing       bool
	listErr       error
	epoch         uint64
	watch         string
	unlisten      func()
	stale         bool
	rows          []form.Control
	up            form.Control
	refresh       form.Control
	more          form.Control
	goTo          form.Control
	pathEntry     form.Field
	filter        form.Field
	newName       form.Field
	mkfile        form.Control
	mkdir         form.Control
	copyPath      form.Control
	op            mutation
	doc           document
	removing      *entryRef
	renaming      *entryRef
	renameTo      form.Field
	confirm       form.Control
	keep          form.Control
	renameBtn     form.Control
	removeBtn     form.Control
	renameDir     form.Control
	removeDir     form.Control
	dirMeta       *rpc.WorkspaceFileMetadata
	moving        pendingMove
	nextDir       string
	nextFile      *rpc.WorkspaceFileMetadata
	nextRoute     shell.Route
	saveFirst     form.Control
	discard       form.Control
	cancelMv      form.Control
	copied        string
	pendingFinish bool
	held          []*heldOperation
}

type heldOperation struct {
	lease    lease
	id       string
	checking bool
	retryAt  time.Time
}

func (f *Files) settleOwned(l lease, id string, err error) {
	if uncertain(err) {
		f.held = append(f.held, &heldOperation{lease: l, id: id})
		return
	}
	f.hub.workspaces.disown(l)
}

func (f *Files) releaseSettled(v *state.View) {
	for _, h := range f.held {
		f.reconcileHeld(v, h)
	}
	f.held = slices.DeleteFunc(f.held, func(h *heldOperation) bool { return h.id == "" })
}

func (f *Files) reconcileHeld(v *state.View, h *heldOperation) {
	if h.id == "" {
		return
	}
	if resolvedID(&f.op, h.id) || resolvedID(&f.doc.op, h.id) {
		f.hub.workspaces.disown(h.lease)
		h.id = ""
		return
	}
	if h.checking || f.hub.deps.Now().Before(h.retryAt) {
		return
	}
	b := bind(v, h.lease.key.endpoint)
	if !b.live {
		return
	}
	h.checking = true
	id := h.id
	f.work.spawn(func() func() {
		r, err := f.hub.readReceipt(b, id)
		return func() {
			h.checking = false
			if h.id != id {
				return
			}
			if receiptTerminal(r, err) {
				f.hub.workspaces.disown(h.lease)
				h.id = ""
				return
			}
			h.retryAt = f.hub.deps.Now().Add(heldRetry)
		}
	})
}

func resolvedID(m *mutation, id string) bool {
	return m.id == id && (m.state == outcomeDone || m.state == outcomeFailed)
}

func receiptTerminal(r rpc.OperationRecord, err error) bool {
	if err != nil {
		return false
	}
	switch r.State {
	case "succeeded", "failed", "absent":
		return true
	}
	return false
}

func newFiles(h *Hub) *Files {
	f := &Files{pathEntry: form.Field{Policy: pathPolicy}, filter: form.Field{Policy: pathPolicy}, newName: form.Field{Policy: pathPolicy}, renameTo: form.Field{Policy: pathPolicy}}
	f.doc = newDocument()
	f.init(h)
	return f
}

func (f *Files) Composing() bool {
	return f.pathEntry.Composing() || f.filter.Composing() || f.newName.Composing() || f.renameTo.Composing() ||
		f.doc.text.Composing() || f.doc.search.Composing() || f.doc.saveAsPath.Composing()
}

func (f *Files) TextInputFocused(gtx layout.Context) bool {
	return fieldFocused(gtx, &f.pathEntry, &f.filter, &f.newName, &f.renameTo, &f.doc.text, &f.doc.search, &f.doc.saveAsPath)
}

func (f *Files) GuardThreadChange() bool {
	if !f.doc.dirty() {
		return false
	}
	if f.moving == moveNone {
		f.routePath = ""
		f.moving = moveClose
	}
	return true
}

func (f *Files) RequestLeave(next shell.Route) bool {
	f.cancelMove()
	f.routePath = ""
	if !f.doc.dirty() {
		f.doc.reset()
		f.release()
		return false
	}
	if next.Panel != "" && next.Panel != "files" {
		f.moving, f.nextRoute = moveRoute, next
		return true
	}
	f.moving = moveClose
	return true
}

func (f *Files) Opened(route shell.Route) {
	f.reopen()
	f.cancelMove()
	f.routePath, f.routeErr = "", nil
	if route.Thread != f.target && f.doc.dirty() {
		f.moving, f.nextRoute = moveRoute, route
		return
	}
	f.openRoute(route)
}

func (f *Files) openRoute(route shell.Route) {
	f.routePath = route.Context
	if route.Thread == f.target && (f.phase == grantOpen || f.phase == grantOpening || f.doc.dirty()) {
		return
	}
	f.release()
	f.target, f.phase, f.openErr = route.Thread, grantClosed, nil
	f.dir, f.entries, f.cursor, f.listErr = "", nil, "", nil
	f.listing, f.dirMeta = false, nil
	f.removing, f.renaming = nil, nil
	f.doc.reset()
}

func (f *Files) Close() {
	f.cancelMove()
	f.routePath = ""
	f.doc.reset()
	f.release()
}

func (f *Files) release() {
	f.epoch++
	f.op = mutation{}
	f.stopWatch()
	if f.phase == grantOpen {
		f.hub.workspaces.release(f.lease)
	}
	f.phase = grantClosed
}

func (f *Files) Settle(host shell.Env) {
	f.view = host.View
	f.work.settle()
	f.releaseSettled(host.View)
}

func (f *Files) Layout(gtx layout.Context, host shell.Env) layout.Dimensions {
	env := f.scene(host)
	f.Settle(host)
	b := bind(env.View, f.target.Endpoint)
	gate := b.gate(rpc.FeatureWorkspace, "workspace files")
	f.updateOpen(gtx, b, gate)
	f.updateOpenRoute(gtx, b, env, gate)
	routePath := f.routePath
	f.updateMove(gtx, b, env)
	f.settlePendingFinish(env, b)
	f.invalidateStaleRoute(gtx, routePath)
	if b.endpoint != f.target.Endpoint {
		b = bind(env.View, f.target.Endpoint)
		gate = b.gate(rpc.FeatureWorkspace, "workspace files")
	}
	f.emitCopiedNotice(gtx)
	f.flush(env)
	return f.show(gtx, env, page{
		title:   "Files",
		context: panel.ThreadContext(env.View, f.target),
		body:    f.body(env, b, gate),
		footer:  f.footer(gate),
		dismiss: func() {
			f.dismissToClose(env, b)
		},
	})
}

func (f *Files) updateOpenRoute(gtx layout.Context, b binding, env scene, gate string) {
	if f.phase != grantOpen || gate != "" {
		return
	}
	f.openRouteFile(b)
	if f.moving != moveRoute {
		f.updateBrowser(gtx, b)
	}
	f.doc.update(gtx, f, b)
	f.hub.checkOutcome(gtx, &f.work, env.View, &f.op, func(jsontext.Value) { f.list(b, f.dir, "") })
	f.hub.checkOutcome(gtx, &f.work, env.View, &f.doc.op, func(jsontext.Value) { f.reloadDocument(b) })
}

func (f *Files) settlePendingFinish(env scene, b binding) {
	if !f.pendingFinish {
		return
	}
	f.pendingFinish = false
	if !f.doc.dirty() {
		f.finishMove(f.moving, env, b)
	}
}

func (f *Files) invalidateStaleRoute(gtx layout.Context, routePath string) {
	if routePath != "" || f.routePath == "" {
		return
	}
	gtx.Execute(op.InvalidateCmd{})
}

func (f *Files) emitCopiedNotice(gtx layout.Context) {
	if f.copied == "" {
		return
	}
	gtx.Execute(clipboard.WriteCmd{Type: "application/text", Data: io.NopCloser(strings.NewReader(f.copied))})
	f.announce(platform.AnnounceCompletion, messages.ManageCopied(f.copied))
	f.copied = ""
}

func (f *Files) dismissToClose(env scene, b binding) {
	f.cancelMove()
	f.routePath = ""
	if f.doc.dirty() {
		f.moving = moveClose
		return
	}
	f.finishMove(moveClose, env, b)
}

func (f *Files) updateOpen(gtx layout.Context, b binding, gate string) {
	if f.phase == grantOpen && b.link != f.lease.link {
		f.lost()
	}
	if gate == "" && f.phase == grantClosed && f.routePath != "" {
		f.acquire(b)
		return
	}
	if clicked(gtx, &f.openBtn, gate != "" || f.phase == grantOpening || f.phase == grantOpen) {
		f.acquire(b)
	}
}

func (f *Files) lost() {
	f.stopWatch()
	f.hub.workspaces.release(f.lease)
	f.phase, f.openErr = grantFailed, fmt.Errorf("the connection to %s was replaced, so the workspace handle expired; open the workspace again", f.target.Endpoint)
}

func (f *Files) footer(gate string) []action {
	if f.phase == grantOpen {
		return []action{{ctl: &f.refresh, label: "Refresh", kind: chrome.ButtonQuiet, off: f.listing || gate != ""}}
	}
	return []action{{ctl: &f.openBtn, label: "Open workspace", kind: chrome.ButtonPoint, off: gate != "" || f.phase == grantOpening}}
}

func (f *Files) acquire(b binding) {
	f.phase, f.openErr = grantOpening, nil
	epoch := f.epoch
	f.hub.workspaces.acquire(b, f.target.Thread, filesRights, func(l lease, err error) {
		f.work.post(func() {
			if f.epoch != epoch || f.phase != grantOpening {
				if err == nil {
					f.hub.workspaces.release(l)
				}
				return
			}
			if err != nil {
				f.phase, f.openErr = grantFailed, err
				return
			}
			f.phase, f.lease = grantOpen, l
			f.list(b, f.dir, "")
		})
	})
}

func (f *Files) list(b binding, dir, cursor string) {
	f.listing, f.listErr = true, nil
	if cursor == "" {
		f.epoch++
	}
	epoch, workspace := f.epoch, f.lease.grant.WorkspaceID
	f.work.spawn(func() func() {
		var page rpc.WorkspaceListResult
		err := f.hub.call(b, pageDeadline, rpc.MethodWorkspaceList, rpc.WorkspaceListParams{WorkspaceID: workspace, Path: dir, Cursor: cursor, Limit: listLimit}, &page)
		return func() {
			if f.epoch != epoch {
				return
			}
			f.listed(b, dir, cursor, page, err)
		}
	})
}

func (f *Files) listed(b binding, dir, cursor string, page rpc.WorkspaceListResult, err error) {
	f.listing, f.listErr = false, err
	if err != nil {
		f.handleExpiry(err)
		return
	}
	if cursor == "" {
		f.entries = nil
		if dir != f.dir || f.watch == "" {
			f.dir = dir
			f.startWatch(b)
		}
	}
	f.dir, f.cursor, f.revision, f.stale = dir, page.NextCursor, page.DirectoryRevision, false
	f.entries = append(f.entries, page.Entries...)
	f.pathEntry.Set(dir)
	if cursor == "" {
		f.statDir(b)
	}
}

func (f *Files) statDir(b binding) {
	f.dirMeta = nil
	if f.dir == "" {
		return
	}
	dir, epoch, ws := f.dir, f.epoch, f.lease.grant.WorkspaceID
	f.work.spawn(func() func() {
		var meta rpc.WorkspaceFileMetadata
		err := f.hub.call(b, metadataDeadline, rpc.MethodWorkspaceStat, rpc.WorkspacePathParams{WorkspaceID: ws, Path: dir}, &meta)
		return func() {
			if err == nil && f.epoch == epoch && f.dir == dir {
				f.dirMeta = &meta
			}
		}
	})
}

func (f *Files) reloadDocument(b binding) {
	if m := f.doc.meta; m != nil {
		f.releaseSettled(f.view)
		f.doc.load(f, b, f.doc.path, *m)
	}
}

func (f *Files) folderAction(c *form.Control) *form.Control {
	if f.dir == "" || f.dirMeta == nil {
		return nil
	}
	return c
}

func (f *Files) handleExpiry(err error) {
	if kindOf(err) == rpc.ErrorExpired {
		f.stopWatch()
		f.hub.workspaces.invalidate(f.lease)
		f.phase, f.openErr = grantFailed, err
	}
}

func (f *Files) startWatch(b binding) {
	f.stopWatch()
	workspace, dir, epoch := f.lease.grant.WorkspaceID, f.dir, f.epoch
	f.work.spawn(func() func() {
		var w rpc.WorkspaceWatchResult
		err := f.hub.call(b, pageDeadline, rpc.MethodWorkspaceWatch, rpc.WorkspaceWatchParams{WorkspaceID: workspace, Path: dir}, &w)
		return func() {
			if err != nil {
				return
			}
			if f.epoch != epoch || f.phase != grantOpen {
				f.unwatch(b, w.WatchID)
				return
			}
			f.watch = w.WatchID
			f.unlisten = f.hub.listen(listenKey{endpoint: b.endpoint, method: rpc.MethodWorkspaceChanged, id: w.WatchID}, func(raw jsontext.Value) {
				var change rpc.WorkspaceChangedNotification
				if json.Unmarshal(raw, &change) == nil {
					f.work.post(func() { f.changed(b, change) })
				}
			})
		}
	})
}

func (f *Files) changed(b binding, change rpc.WorkspaceChangedNotification) {
	if change.WatchID != f.watch || f.phase != grantOpen {
		return
	}
	if change.RescanRequired || change.DirectoryRevision != f.revision {
		f.stale = true
		f.list(b, f.dir, "")
	}
	f.doc.watched(f, b, change)
}

func (f *Files) stopWatch() {
	if f.unlisten != nil {
		f.unlisten()
		f.unlisten = nil
	}
	if f.watch != "" {
		if e, ok := endpointLink(f); ok {
			f.unwatch(e, f.watch)
		}
		f.watch = ""
	}
}

func endpointLink(f *Files) (binding, bool) {
	if f.lease.link.Endpoint == "" {
		return binding{}, false
	}
	return binding{endpoint: f.lease.link.Endpoint, link: f.lease.link, live: true}, true
}

func (f *Files) unwatch(b binding, id string) {
	f.work.spawn(func() func() {
		_ = f.hub.call(b, metadataDeadline, rpc.MethodWorkspaceUnwatch, rpc.WorkspaceUnwatchParams{WatchID: id}, nil)
		return nil
	})
}

func (f *Files) updateBrowser(gtx layout.Context, b binding) {
	f.pathEntry.Update(gtx, f.frame.RequestDismiss)
	f.filter.Update(gtx, f.frame.RequestDismiss)
	f.newName.Update(gtx, f.frame.RequestDismiss)
	f.renameTo.Update(gtx, f.frame.RequestDismiss)
	visible := f.visible()
	at := pickedControl(gtx, f.rows, len(visible))
	if at >= 0 {
		f.pick(b, visible[at])
	}
	if clicked(gtx, &f.up, f.dir == "" || f.listing) {
		f.navigate(b, path.Dir(f.dir))
	}
	if clicked(gtx, &f.goTo, f.listing) {
		f.navigate(b, strings.Trim(f.pathEntry.Text(), "/"))
	}
	if clicked(gtx, &f.refresh, f.listing) {
		f.list(b, f.dir, "")
	}
	if clicked(gtx, &f.more, f.listing || f.cursor == "") {
		f.list(b, f.dir, f.cursor)
	}
	f.updateMutations(gtx, b)
	if clicked(gtx, &f.copyPath, false) {
		f.copied = f.displayPath(f.dir)
	}
}

func (f *Files) navigate(b binding, dir string) {
	f.routeErr = nil
	if dir == "." {
		dir = ""
	}
	if f.doc.dirty() {
		f.moving, f.nextDir, f.nextFile = moveTarget, dir, nil
		return
	}
	f.doc.reset()
	f.list(b, dir, "")
}

func (f *Files) pick(b binding, m rpc.WorkspaceFileMetadata) {
	f.routeErr = nil
	full := path.Join(f.dir, m.Name)
	if m.Kind == "directory" {
		f.navigate(b, full)
		return
	}
	if f.doc.path == full && (f.doc.dirty() || f.doc.loading) {
		return
	}
	if f.doc.dirty() {
		f.moving, f.nextFile, f.nextDir = moveTarget, &m, ""
		return
	}
	f.doc.load(f, b, full, m)
}

func (f *Files) cancelMove() {
	f.moving, f.doc.after, f.pendingFinish = moveNone, moveNone, false
	f.nextRoute = shell.Route{}
}

func (f *Files) moveSaveOff(b binding) bool {
	return f.phase != grantOpen || !b.live || !b.capabilities.Offers(rpc.FeatureWorkspace) || f.doc.op.running()
}

func (f *Files) updateMove(gtx layout.Context, b binding, env scene) {
	if f.moving == moveNone {
		return
	}
	if clicked(gtx, &f.cancelMv, false) {
		f.cancelMove()
		f.frame.Focus(gtx, f.doc.text.Ensure().Tag())
		return
	}
	if clicked(gtx, &f.discard, f.doc.op.running()) {
		f.finishMove(f.moving, env, b)
		return
	}
	if clicked(gtx, &f.saveFirst, f.moveSaveOff(b)) {
		f.doc.after = f.moving
		f.doc.save(f, b, f.doc.path, f.doc.loaded.Revision)
	}
}

func (f *Files) finishMove(move pendingMove, env scene, b binding) {
	f.moving = moveNone
	switch move {
	case moveClose:
		f.doc.reset()
		f.release()
		env.Close()
	case moveTarget:
		next := f.nextFile
		f.doc.reset()
		if next != nil {
			f.doc.load(f, b, path.Join(f.dir, next.Name), *next)
			return
		}
		f.list(b, f.nextDir, "")
	case moveRoute:
		f.finishMoveRoute(env)
	case moveNone:
	}
}

func (f *Files) finishMoveRoute(env scene) {
	route := f.nextRoute
	f.nextRoute = shell.Route{}
	if route.Panel != "" && route.Panel != "files" {
		f.routePath = ""
		f.doc.reset()
		f.release()
		if env.Open != nil {
			env.Open(route)
		}
		return
	}
	if route.Thread == f.target {
		f.doc.reset()
		f.routePath = route.Context
		return
	}
	f.openRoute(route)
}

func (f *Files) visible() []rpc.WorkspaceFileMetadata {
	q := strings.ToLower(f.filter.Text())
	if q == "" {
		return f.entries
	}
	return slices.DeleteFunc(slices.Clone(f.entries), func(m rpc.WorkspaceFileMetadata) bool { return !strings.Contains(strings.ToLower(m.Name), q) })
}

func (f *Files) displayPath(rel string) string {
	g := f.lease.grant
	sep := "/"
	root := g.Root
	if g.PathStyle == "windows" {
		sep = `\`
		rel = strings.ReplaceAll(rel, "/", sep)
	}
	full := strings.TrimRight(root, sep)
	if rel != "" {
		full += sep + rel
	}
	place := string(f.target.Endpoint)
	if ep, ok := endpointView(f.view, f.target.Endpoint); ok && ep.Label != "" {
		place = ep.Label
	}
	return fmt.Sprintf("%s: %s", place, full)
}

func (f *Files) updateMutations(gtx layout.Context, b binding) {
	busy := f.op.running()
	f.updateCreate(gtx, b, busy)
	f.updateConfirm(gtx, b, busy)
	f.selectTarget(gtx, targetRef{remove: &f.removeBtn, rename: &f.renameBtn, path: f.doc.path, meta: f.doc.meta, dirty: f.doc.dirty()})
	f.selectTarget(gtx, targetRef{remove: &f.removeDir, rename: &f.renameDir, path: f.dir, meta: f.dirMeta, dirty: f.doc.dirty()})
}

func (f *Files) updateCreate(gtx layout.Context, b binding, busy bool) {
	name := f.newName.Text()
	if clicked(gtx, &f.mkdir, busy || textinput.VisuallyBlank(name)) {
		f.mutate(b, rpc.MethodWorkspaceMkdir, rpc.WorkspaceMkdirParams{WorkspaceID: f.lease.grant.WorkspaceID, Path: path.Join(f.dir, name), Recursive: false})
	}
	if clicked(gtx, &f.mkfile, busy || textinput.VisuallyBlank(name)) {
		f.doc.create(f, b, path.Join(f.dir, name))
	}
}

func (f *Files) updateConfirm(gtx layout.Context, b binding, busy bool) {
	if clicked(gtx, &f.keep, false) {
		f.removing, f.renaming = nil, nil
	}
	if f.removing != nil && clicked(gtx, &f.confirm, busy) {
		e := *f.removing
		f.removing = nil
		f.leaveTarget(e.path)
		f.mutate(b, rpc.MethodWorkspaceRemove, rpc.WorkspaceRemoveParams{WorkspaceID: f.lease.grant.WorkspaceID, Path: e.path, ExpectedRevision: e.meta.Revision, Recursive: e.meta.Kind == "directory"})
	}
	if f.renaming != nil && clicked(gtx, &f.confirm, busy || textinput.VisuallyBlank(f.renameTo.Text())) {
		e := *f.renaming
		f.renaming = nil
		f.leaveTarget(e.path)
		f.mutate(b, rpc.MethodWorkspaceRename, rpc.WorkspaceRenameParams{WorkspaceID: f.lease.grant.WorkspaceID, From: e.path, To: path.Join(path.Dir(e.path), f.renameTo.Text()), ExpectedRevision: e.meta.Revision, Replace: false})
	}
}

func (f *Files) leaveTarget(p string) {
	if p != f.dir {
		return
	}
	f.dir, f.dirMeta = strings.TrimPrefix(path.Dir(p), "."), nil
}

type entryRef struct {
	path string
	meta rpc.WorkspaceFileMetadata
}

type targetRef struct {
	remove *form.Control
	rename *form.Control
	path   string
	meta   *rpc.WorkspaceFileMetadata
	dirty  bool
}

func (f *Files) selectTarget(gtx layout.Context, ref targetRef) {
	off := ref.meta == nil || ref.path == "" || f.op.running() || ref.dirty
	if clicked(gtx, ref.remove, off) {
		f.removing, f.renaming = &entryRef{path: ref.path, meta: *ref.meta}, nil
	}
	if clicked(gtx, ref.rename, off) {
		f.renaming, f.removing = &entryRef{path: ref.path, meta: *ref.meta}, nil
		f.renameTo.Set(path.Base(ref.path))
	}
}

func (f *Files) mutate(b binding, method string, params any) {
	id := f.op.begin(method, b, true)
	params = withOperation(params, id)
	l := f.lease
	if !f.hub.workspaces.own(l) {
		f.op.state, f.op.err = outcomeFailed, fmt.Errorf("the workspace handle on %s is gone; open the workspace again", f.target.Endpoint)
		return
	}
	f.work.spawn(func() func() {
		err := f.hub.call(b, pageDeadline, method, params, nil)
		return func() {
			f.settleOwned(l, id, err)
			if f.op.id != id {
				return
			}
			f.op.settle(err)
			f.mutated(b, method, err)
		}
	})
}

func withOperation(params any, id string) any {
	switch p := params.(type) {
	case rpc.WorkspaceMkdirParams:
		p.OperationID = id
		return p
	case rpc.WorkspaceRenameParams:
		p.OperationID = id
		return p
	case rpc.WorkspaceRemoveParams:
		p.OperationID = id
		return p
	}
	return params
}

func (f *Files) mutated(b binding, method string, err error) {
	if err != nil {
		return
	}
	switch method {
	case rpc.MethodWorkspaceRemove, rpc.MethodWorkspaceRename:
		f.doc.reset()
	case rpc.MethodWorkspaceMkdir:
		f.newName.Set("")
	}
	f.announce(platform.AnnounceCompletion, messages.ManageWorkspaceUpdated(string(f.target.Endpoint)))
	f.list(b, f.dir, "")
}

func (f *Files) body(env scene, b binding, gate string) []layout.Widget {
	body := f.moveWidgets(env, b)
	if gate != "" {
		body = append(body, sayer(env, toneWarning, gate))
		if f.doc.path != "" {
			body = append(body, sayer(env, toneDim, "The open file stays read-only on this endpoint until it reconnects; other endpoints stay live."))
		}
		return append(body, f.doc.widgets(env, f, b)...)
	}
	switch f.phase {
	case grantClosed:
		return append(body, sayer(env, toneBody, messages.ManageOpenWorkspace(string(f.target.Endpoint))))
	case grantOpening:
		return append(body, sayer(env, toneDim, messages.ManageWaitingWorkspace(string(f.target.Endpoint))))
	case grantFailed:
		return append(body, sayer(env, toneFailed, openFailure(f.openErr)))
	case grantOpen:
	}
	if f.routeErr != nil {
		body = append(body, sayer(env, toneFailed, messages.ManageFileLoadFailed(explain(f.routeErr))))
	}
	body = append(body, f.browser(env)...)
	return append(body, f.doc.widgets(env, f, b)...)
}

func openFailure(err error) string {
	switch kindOf(err) {
	case rpc.ErrorPermissionDenied:
		return "Denied: the workspace was not authorized. Open it again to ask once more."
	case rpc.ErrorNotFound:
		return "Missing: the thread no longer exists on this endpoint."
	case rpc.ErrorIncompatible:
		return "This thread's runner cannot serve workspace files."
	case rpc.ErrorExpired:
		return "The workspace handle expired; open the workspace again."
	case rpc.ErrorInvalidParams, rpc.ErrorUnavailable, rpc.ErrorStaleRevision, rpc.ErrorLimitExceeded, rpc.ErrorBusy, rpc.ErrorUnknownOutcome, rpc.ErrorReplayGap, rpc.ErrorCancelled, rpc.ErrorOperationConflict:
		return messages.ManageWorkspaceFailed(explain(err))
	}
	return messages.ManageWorkspaceFailed(explain(err))
}

func (f *Files) moveWidgets(env scene, b binding) []layout.Widget {
	if f.moving == moveNone {
		return nil
	}
	return []layout.Widget{
		sayer(env, toneWarning, messages.ManageUnsaved(f.doc.path)),
		buttons(env,
			action{ctl: &f.saveFirst, label: "Save changes", kind: primaryVariant(env.Docked), off: f.moveSaveOff(b)},
			action{ctl: &f.discard, label: "Discard changes", kind: chrome.ButtonDestructive, off: f.doc.op.running()},
			action{ctl: &f.cancelMv, label: "Keep editing", kind: chrome.ButtonQuiet}),
	}
}

func (f *Files) browser(env scene) []layout.Widget {
	out := []layout.Widget{
		sayer(env, toneCode, f.displayPath(f.dir)),
		buttons(env,
			action{ctl: &f.up, label: "Parent folder", kind: chrome.ButtonQuiet, off: f.dir == ""},
			action{ctl: &f.copyPath, label: "Copy path", kind: chrome.ButtonQuiet},
			action{ctl: f.folderAction(&f.renameDir), label: "Rename this folder", kind: chrome.ButtonQuiet, off: f.op.running()},
			action{ctl: f.folderAction(&f.removeDir), label: "Remove this folder", kind: chrome.ButtonDestructive, off: f.op.running()}),
		func(gtx layout.Context) layout.Dimensions {
			if f.listing {
				return disabledFieldLayout(gtx, env, &f.pathEntry, "Folder path")
			}
			return fieldLayout(gtx, env, &f.pathEntry, "Folder path")
		},
		buttons(env, action{ctl: &f.goTo, label: "Go to folder", kind: chrome.ButtonSecondary, off: f.listing}),
		func(gtx layout.Context) layout.Dimensions { return fieldLayout(gtx, env, &f.filter, "Filter names") },
		func(gtx layout.Context) layout.Dimensions {
			if f.op.running() {
				return disabledFieldLayout(gtx, env, &f.newName, "New name")
			}
			return fieldLayout(gtx, env, &f.newName, "New name")
		},
		buttons(env,
			action{ctl: &f.mkfile, label: "Create file", kind: chrome.ButtonSecondary, off: f.op.running() || textinput.VisuallyBlank(f.newName.Text())},
			action{ctl: &f.mkdir, label: "Create folder", kind: chrome.ButtonSecondary, off: f.op.running() || textinput.VisuallyBlank(f.newName.Text())}),
		f.op.line(env),
	}
	out = append(out, f.confirmWidgets(env)...)
	out = append(out, f.listState(env)...)
	visible := f.visible()
	f.rows = fitControls(f.rows, len(visible))
	for i, m := range visible {
		out = append(out, f.entryRow(env, &f.rows[i], m))
	}
	if f.cursor != "" {
		out = append(out, buttons(env, action{ctl: &f.more, label: "Load more entries", kind: chrome.ButtonQuiet, off: f.listing}))
	}
	return out
}

func (f *Files) listState(env scene) []layout.Widget {
	switch {
	case f.listErr != nil:
		return []layout.Widget{sayer(env, toneFailed, messages.ManageFolderFailed(explain(f.listErr)))}
	case f.listing && len(f.entries) == 0:
		return []layout.Widget{sayer(env, toneDim, "Listing…")}
	case len(f.entries) == 0:
		return []layout.Widget{sayer(env, toneBody, "This folder is empty.")}
	case f.stale:
		return []layout.Widget{sayer(env, toneDim, "The folder changed; refreshing…")}
	}
	return nil
}

func (f *Files) confirmWidgets(env scene) []layout.Widget {
	switch {
	case f.removing != nil:
		e := f.removing
		scope := "this file"
		if e.meta.Kind == "directory" {
			scope = "this folder and everything inside it"
		}
		return []layout.Widget{
			sayer(env, toneWarning, messages.ManageConfirmRemoval(scope, f.displayPath(e.path))),
			buttons(env, action{ctl: &f.confirm, label: messages.ManageRemove(path.Base(e.path)), kind: chrome.ButtonDestructive, off: f.op.running()}, action{ctl: &f.keep, label: "Keep", kind: chrome.ButtonQuiet}),
		}
	case f.renaming != nil:
		name := path.Base(f.renaming.path)
		return []layout.Widget{
			func(gtx layout.Context) layout.Dimensions {
				if f.op.running() {
					return disabledFieldLayout(gtx, env, &f.renameTo, messages.RenameTo(name))
				}
				return fieldLayout(gtx, env, &f.renameTo, messages.RenameTo(name))
			},
			buttons(env, action{ctl: &f.confirm, label: messages.ManageRename(name), kind: primaryVariant(env.Docked), off: f.op.running()}, action{ctl: &f.keep, label: "Keep name", kind: chrome.ButtonQuiet}),
		}
	}
	return nil
}

func (f *Files) entryRow(env scene, click *form.Control, m rpc.WorkspaceFileMetadata) layout.Widget {
	label := fmt.Sprintf("%s %s", kindMark(m.Kind), m.Name)
	detail := fmt.Sprintf("%s · %s", sizeText(m), cmp.Or(m.ModifiedAt, "unknown time"))
	if !m.Writable {
		detail = messages.ManageReadOnly(detail)
	}
	full := path.Join(f.dir, m.Name)
	selected := full == f.doc.path
	id := platform.NodeID(access.Path("workspace-file", f.lease.grant.WorkspaceID, full))
	return func(gtx layout.Context) layout.Dimensions {
		return click.Item(gtx, env.owner.frame.Focusable, env.Env, form.Option{ID: id, Label: label, Selected: selected, Content: func(gtx layout.Context) layout.Dimensions {
			return form.Flow(gtx, theme.Space3, sayer(env, toneBody, label), sayer(env, toneDim, detail))
		}})
	}
}

func kindMark(kind string) string {
	switch kind {
	case "directory":
		return "Folder"
	case "symlink":
		return "Link"
	case "file":
		return "File"
	}
	return "Other"
}

func sizeText(m rpc.WorkspaceFileMetadata) string {
	if m.Kind == "directory" {
		return "folder"
	}
	n, err := strconv.ParseUint(m.Size, 10, 64)
	if err != nil {
		return "unknown size"
	}
	return byteSize(n)
}

func byteSize(n uint64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return messages.ManageBytes(n)
}
