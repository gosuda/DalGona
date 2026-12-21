//go:build gui

package manage

import (
	"cmp"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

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
	statusPageLimit  = 100
	mcpEditLimit     = 32
	mcpFieldBytes    = 16384
	sourceUser       = "user"
	authNotLoggedIn  = "notLoggedIn"
	runtimeStarting  = "starting"
	runtimeConnected = "connected"
	runtimeFailed    = "failed"
)

var (
	mcpLinePolicy  = textinput.Policy{Lines: textinput.SingleLine, Limit: textinput.Limit{Unit: textinput.Bytes, Max: mcpFieldBytes}}
	mcpLinesPolicy = textinput.Policy{Lines: textinput.MultiLine, Limit: textinput.Limit{Unit: textinput.Bytes, Max: mcpFieldBytes}}
	errNoSource    = errors.New("the daemon returned MCP runtime status without its configuration source; upgrade the daemon (mcpConfig:1 requires provenance)")
	errOtherConfig = errors.New("the runtime status answers another configuration version")
)

type envEntry struct {
	key       string
	redacted  bool
	plain     string
	replace   form.Control
	replaceOn bool
	drop      form.Control
	dropOn    bool
	value     form.Field
}

type serverEditor struct {
	version  string
	open     bool
	existing string
	name     form.Field
	http     form.Control
	httpOn   bool
	command  form.Field
	args     form.Field
	env      []*envEntry
	newKey   form.Field
	newValue form.Field
	addEnv   form.Control
	url      form.Field
	bearer   form.Field
	oauth    form.Control
	oauthOn  bool
	scopes   form.Field
	clientID form.Field
	port     form.Field
	save     form.Control
	discard  form.Control
	problems []string
}

func newServerEditor() serverEditor {
	return serverEditor{
		name: form.Field{Policy: mcpLinePolicy}, command: form.Field{Policy: mcpLinePolicy}, args: form.Field{Policy: mcpLinesPolicy},
		newKey: form.Field{Policy: mcpLinePolicy}, newValue: form.Field{Policy: mcpLinePolicy, Secret: true}, url: form.Field{Policy: mcpLinePolicy},
		bearer: form.Field{Policy: mcpLinePolicy}, scopes: form.Field{Policy: mcpLinePolicy}, clientID: form.Field{Policy: mcpLinePolicy},
		port: form.Field{Policy: mcpLinePolicy},
	}
}

func (e *serverEditor) fill(s rpc.MCPServer) {
	e.open, e.existing, e.problems = true, s.Name, nil
	e.name.Set(s.Name)
	c := s.Config
	e.httpOn, e.oauthOn = c.Kind == rpc.MCPKindHTTP, c.OAuth
	e.command.Set(c.Command)
	e.args.Set(strings.Join(c.Args, "\n"))
	e.url.Set(c.URL)
	e.bearer.Set(c.BearerTokenEnv)
	e.scopes.Set(strings.Join(c.OAuthScopes, " "))
	e.clientID.Set(c.OAuthClientID)
	e.port.Set("")
	if c.OAuthCallbackPort > 0 {
		e.port.Set(strconv.Itoa(c.OAuthCallbackPort))
	}
	e.env = nil
	keys := make([]string, 0, len(c.Env))
	for k := range c.Env {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		v := c.Env[k]
		entry := &envEntry{key: k, redacted: v.Redacted, value: form.Field{Policy: mcpLinePolicy, Secret: true}}
		if v.Value != nil {
			entry.plain = *v.Value
			entry.value.Set(*v.Value)
		}
		e.env = append(e.env, entry)
	}
	e.newKey.Set("")
	e.newValue.Set("")
}

func (e *serverEditor) fields() []*form.Field {
	out := []*form.Field{&e.name, &e.command, &e.args, &e.newKey, &e.newValue, &e.url, &e.bearer, &e.scopes, &e.clientID, &e.port}
	for _, entry := range e.env {
		out = append(out, &entry.value)
	}
	return out
}

func (e *serverEditor) update(gtx layout.Context, frame *panel.Frame, off bool) {
	for _, f := range e.fields() {
		f.Update(gtx, frame.RequestDismiss)
	}
	if clicked(gtx, &e.http, off) {
		e.httpOn = !e.httpOn
	}
	if clicked(gtx, &e.oauth, off) {
		e.oauthOn = !e.oauthOn
	}
	for _, entry := range e.env {
		if clicked(gtx, &entry.replace, off || entry.dropOn) {
			entry.replaceOn = !entry.replaceOn
		}
		if clicked(gtx, &entry.drop, off) {
			entry.dropOn = !entry.dropOn
		}
	}
	if clicked(gtx, &e.addEnv, off) {
		e.addVariable()
	}
}

func (e *serverEditor) addVariable() {
	key := e.newKey.Text()
	if key == "" || strings.ContainsAny(key, "= ") || slices.ContainsFunc(e.env, func(x *envEntry) bool { return x.key == key }) {
		e.problems = []string{"Enter a new variable name without spaces or '='."}
		return
	}
	entry := &envEntry{key: key, value: form.Field{Policy: mcpLinePolicy, Secret: true}}
	entry.value.Set(e.newValue.Text())
	entry.replaceOn = true
	e.env = append(e.env, entry)
	e.newKey.Set("")
	e.newValue.Set("")
	e.problems = nil
}

func (e *serverEditor) config() (rpc.MCPConfig, []string) {
	if e.httpOn {
		return e.httpConfig()
	}
	var problems []string
	if textinput.VisuallyBlank(e.command.Text()) {
		problems = append(problems, "A stdio server needs a command.")
	}
	env := map[string]rpc.MCPEnvValue{}
	for _, entry := range e.env {
		if entry.dropOn {
			continue
		}
		env[entry.key] = entry.wire()
	}
	args := []string{}
	for line := range strings.Lines(e.args.Text()) {
		if arg := strings.TrimRight(line, "\r\n"); arg != "" {
			args = append(args, arg)
		}
	}
	return rpc.MCPConfig{Kind: rpc.MCPKindStdio, Command: e.command.Text(), Args: args, Env: env}, problems
}

func (entry *envEntry) wire() rpc.MCPEnvValue {
	if entry.redacted && !entry.replaceOn {
		return rpc.MCPEnvValue{Preserve: true}
	}
	v := entry.value.Text()
	return rpc.MCPEnvValue{Value: &v}
}

func (e *serverEditor) httpConfig() (rpc.MCPConfig, []string) {
	var problems []string
	u, err := url.Parse(e.url.Text())
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		problems = append(problems, "An HTTP server needs an http or https URL with a host.")
	}
	c := rpc.MCPConfig{Kind: rpc.MCPKindHTTP, URL: e.url.Text(), BearerTokenEnv: e.bearer.Text(), OAuth: e.oauthOn, OAuthScopes: strings.Fields(e.scopes.Text()), OAuthClientID: e.clientID.Text()}
	c.OAuthCallbackPort, problems = e.httpPort(c.OAuthCallbackPort, problems)
	problems = e.httpAuth(problems)
	return c, problems
}

func (e *serverEditor) httpPort(current int, problems []string) (int, []string) {
	if p := e.port.Text(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return current, append(problems, "The OAuth callback port must be a number from 1 to 65535.")
		}
		return n, problems
	}
	return current, problems
}

func (e *serverEditor) httpAuth(problems []string) []string {
	if e.bearer.Text() != "" && e.oauthOn {
		return append(problems, "Choose either a bearer token variable or OAuth, not both.")
	}
	return problems
}

type serverWrite struct {
	id           string
	thread       string
	running      bool
	disconnected bool
	abandoned    bool
	checkable    bool
}

func (w *serverWrite) recoverableBy(thread string) bool {
	return w.abandoned && !w.running && w.thread == thread
}

type serverEdits struct {
	thread   string
	editor   serverEditor
	write    mutation
	pending  []string
	conflict bool
}

type Servers struct {
	base
	*serverEdits
	target        state.ThreadKey
	inv           *rpc.MCPConfigInventory
	statuses      []rpc.MCPServerRuntime
	loading       bool
	statusLoading bool
	invErr        error
	statusErr     error
	staleReloads  int
	epoch         uint64
	held          map[state.ThreadKey]*serverEdits
	blockedBy     *serverWrite
	releaseOnRead *serverWrite
	reloadEpoch   uint64
	link          client.Link
	reload        form.Control
	add           form.Control
	edits         []form.Control
	removes       []form.Control
	signIns       []form.Control
	restart       []string
	saved         []string
	auth          *authFlow
	authFor       string
}

func newServers(h *Hub) *Servers {
	s := &Servers{held: make(map[state.ThreadKey]*serverEdits), auth: newAuthFlow(), serverEdits: &serverEdits{editor: newServerEditor()}}
	s.init(h)
	return s
}

func (s *Servers) Opened(route shell.Route) {
	checking := s.write.checking != nil
	if !checking {
		s.settleWrites(binding{endpoint: s.target.Endpoint})
	}
	s.reopen()
	s.reset()
	s.staleReloads = 0
	s.authFor = ""
	s.restart, s.saved = nil, nil
	s.openDraft(route)
	if checking {
		s.settleWrites(binding{endpoint: s.target.Endpoint})
	}
}

func (s *Servers) openDraft(route shell.Route) {
	if s.write.unresolved() {
		if route.Thread == s.target {
			return
		}
		if s.write.state == outcomeRunning {
			s.write.orphan()
		}
		s.held[s.target] = s.serverEdits
	}
	s.target = route.Thread
	if draft := s.held[s.target]; draft != nil {
		s.serverEdits = draft
		delete(s.held, s.target)
		return
	}
	s.serverEdits = &serverEdits{thread: s.target.Thread, editor: newServerEditor()}
}

func (s *Servers) writeBlocked() bool {
	return s.write.unresolved() || s.blockedBy != nil
}

func (s *Servers) reserveWrite(b binding) *serverWrite {
	h := s.hub
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.serverWrites[b.endpoint] != nil {
		return nil
	}
	id := s.write.begin(rpc.MethodMCPConfigWrite, b, true)
	write := &serverWrite{id: id, thread: s.target.Thread, running: true, checkable: s.write.checkable}
	h.serverWrites[b.endpoint] = write
	return write
}

func (s *Servers) canRecoverWrite(b binding, write *serverWrite) bool {
	return b.live && write.checkable && b.capabilities.Offers(rpc.FeatureMutationReceipts) && write.recoverableBy(s.target.Thread)
}

func (s *Servers) settleWrites(b binding) {
	s.work.settle()
	s.syncWrite(b)
}

func (s *Servers) syncWrite(b binding) {
	h := s.hub
	h.mu.Lock()
	write := h.serverWrites[b.endpoint]
	s.blockedBy = nil
	released := false
	switch {
	case write == nil:
	case write == s.releaseOnRead && s.inv != nil:
		delete(h.serverWrites, b.endpoint)
		s.releaseOnRead = nil
		released = true
	case write.id == s.write.id:
		if !s.write.unresolved() {
			delete(h.serverWrites, b.endpoint)
			released = true
		}
	case s.canRecoverWrite(b, write):
		write.abandoned = false
		s.pending = nil
		s.write = mutation{
			id: write.id, endpoint: b.endpoint, method: rpc.MethodMCPConfigWrite,
			state: outcomeUnknown, checkable: true,
			err: errors.New("the original window closed before confirming the MCP change"),
		}
	default:
		s.blockedBy = write
	}
	h.mu.Unlock()
	if released {
		s.wakeWindows()
	}
}

func (s *Servers) Close() {
	h := s.hub
	h.mu.Lock()
	for endpoint, write := range h.serverWrites {
		draft := s.held[state.ThreadKey{Endpoint: endpoint, Thread: write.thread}]
		if write.id == s.write.id || draft != nil && write.id == draft.write.id {
			write.abandoned = true
		}
	}
	h.mu.Unlock()
	s.wakeWindows()
}

func (s *Servers) wakeWindows() {
	if s.work.wake != nil {
		s.work.wake()
	}
}

func (s *Servers) reset() {
	s.epoch++
	s.releaseOnRead = nil
	s.inv, s.statuses, s.loading, s.statusLoading, s.invErr, s.statusErr = nil, nil, false, false, nil, nil
}

func (s *Servers) disconnectWrite() {
	s.hub.mu.Lock()
	if write := s.hub.serverWrites[s.target.Endpoint]; write != nil && write.id == s.write.id && write.running && s.write.state == outcomeRunning {
		write.disconnected = true
	}
	s.hub.mu.Unlock()
	s.write.orphan()
}

func (s *Servers) Layout(gtx layout.Context, host shell.Env) layout.Dimensions {
	env := s.scene(host)
	b := bind(env.View, s.target.Endpoint)
	if !b.live {
		b.link = client.Link{}
	}
	if b.link != s.link {
		s.link = b.link
		s.disconnectWrite()
		s.staleReloads = 0
		s.reset()
	}
	s.settleWrites(b)
	s.reconcileConflict()
	gate := b.gate(rpc.FeatureMCPConfig, "MCP configuration")
	s.updateInventory(gtx, b, gate)
	s.updateRows(gtx, b)
	s.updateEditor(gtx, b)
	s.settleOutcome(gtx, b)
	s.updateAuth(gtx, env, b)
	s.flush(env)
	return s.show(gtx, env, page{
		title:   "MCP servers",
		context: panel.ThreadContext(env.View, s.target),
		body:    s.body(env, gate),
		footer:  s.footer(gate),
	})
}

func (s *Servers) updateInventory(gtx layout.Context, b binding, gate string) {
	if clicked(gtx, &s.reload, s.loading || gate != "") {
		s.reloadInventory(b)
	}
	if gate == "" && s.inv == nil && !s.loading && s.invErr == nil {
		s.load(b)
	}
}

func (s *Servers) reloadInventory(b binding) {
	s.staleReloads = 0
	s.reset()
	s.hub.mu.Lock()
	write := s.hub.serverWrites[b.endpoint]
	if write != nil && !write.checkable && (write.id == s.write.id && s.write.reloadable() || write.recoverableBy(s.target.Thread)) {
		s.releaseOnRead = write
	}
	s.hub.mu.Unlock()
	if s.editor.open && !s.write.unresolved() {
		s.reloadEpoch = s.epoch
	}
}

func (s *Servers) reconcileConflict() {
	if s.write.state != outcomeFailed || !s.editor.open {
		return
	}
	if kindOf(s.write.err) == rpc.ErrorStaleRevision {
		s.conflict = true
		s.write.state, s.write.err = outcomeIdle, nil
	}
	if s.inv != nil && s.editor.version != s.inv.Version {
		s.conflict = true
	}
}

func (s *Servers) settleOutcome(gtx layout.Context, b binding) {
	m := &s.write
	if !clicked(gtx, &m.check, m.checking != nil || m.state != outcomeUnknown || !m.checkable || !b.live) {
		return
	}
	draft := s.serverEdits
	check := &rpc.OperationParams{OperationID: m.id}
	m.checking = check
	s.work.spawn(func() func() {
		result, state, err := s.readWriteOutcome(b, check.OperationID)
		return func() {
			if !draft.acceptsReceipt(check, state) {
				return
			}
			draft.write.checking, draft.write.state, draft.write.err = nil, state, err
			if state == outcomeDone {
				s.applyCheckedWrite(draft, result)
			}
		}
	})
}

func (d *serverEdits) acceptsReceipt(check *rpc.OperationParams, state outcome) bool {
	if d.write.checking == check {
		return true
	}
	return state != outcomeUnknown && d.write.state == outcomeUnknown && d.write.id == check.OperationID
}

func (s *Servers) readWriteOutcome(b binding, id string) (rpc.MCPConfigWriteResult, outcome, error) {
	record, err := s.hub.readReceipt(b, id)
	m := mutation{id: id, endpoint: b.endpoint, method: rpc.MethodMCPConfigWrite, state: outcomeUnknown}
	raw := m.reconcile(record, err)
	var result rpc.MCPConfigWriteResult
	if m.state == outcomeDone {
		if err := json.Unmarshal(raw, &result); err != nil {
			return result, outcomeUnknown, err
		}
	}
	if !m.unresolved() {
		h := s.hub
		h.mu.Lock()
		if write := h.serverWrites[b.endpoint]; write != nil && write.id == id {
			delete(h.serverWrites, b.endpoint)
		}
		h.mu.Unlock()
	}
	return result, m.state, m.err
}

func (s *Servers) applyCheckedWrite(draft *serverEdits, result rpc.MCPConfigWriteResult) {
	key := state.ThreadKey{Endpoint: draft.write.endpoint, Thread: draft.thread}
	if draft == s.serverEdits {
		s.written(result)
	} else if s.held[key] == draft {
		delete(s.held, key)
	}
}

func (s *Servers) updateAuth(gtx layout.Context, env scene, b binding) {
	if s.authFor == "" {
		return
	}
	ep, _ := endpointView(env.View, s.target.Endpoint)
	s.auth.update(gtx, authWork{hub: s.hub, work: &s.work, view: env.View, bind: b, frame: &s.frame}, ep.Kind)
	if s.auth.reloadClicked(gtx) {
		s.auth.load(s.hub, &s.work, b, s.target.Thread)
	}
}

func (s *Servers) footer(gate string) []action {
	return []action{
		{ctl: &s.add, label: "Add user server", kind: chrome.ButtonSecondary, off: gate != "" || s.inv == nil || s.editor.open || s.writeBlocked()},
		{ctl: &s.reload, label: "Reload", kind: chrome.ButtonQuiet, off: s.loading || gate != ""},
	}
}

func (s *Servers) load(b binding) {
	s.loading, s.invErr, s.statusErr = true, nil, nil
	epoch, thread := s.epoch, s.target.Thread
	s.work.spawn(func() func() {
		var inv rpc.MCPConfigInventory
		err := s.hub.call(b, pageDeadline, rpc.MethodMCPConfigRead, rpc.MCPConfigReadParams{ThreadID: thread}, &inv)
		return func() {
			if s.epoch != epoch {
				return
			}
			s.loading, s.invErr = false, err
			if err == nil {
				s.acceptInventory(&inv)
				s.loadStatus(b, thread, inv.Version)
			}
		}
	})
}

func (s *Servers) acceptInventory(inv *rpc.MCPConfigInventory) {
	s.inv = inv
	if write := s.releaseOnRead; write != nil && write.id == s.write.id {
		s.write.state, s.write.err, s.pending = outcomeIdle, nil, nil
	}
	if !s.editor.open || s.write.unresolved() {
		return
	}
	if s.epoch == s.reloadEpoch {
		s.editor.version = inv.Version
	}
	s.conflict = s.editor.version != inv.Version
}

func (s *Servers) loadStatus(b binding, thread, version string) {
	s.statusLoading, s.statusErr, s.statuses = true, nil, nil
	epoch := s.epoch
	s.work.spawn(func() func() {
		rows, err := s.statusPages(b, thread, version)
		return func() {
			if s.epoch != epoch {
				return
			}
			s.statusLoading = false
			if kindOf(err) == rpc.ErrorStaleRevision || errors.Is(err, errOtherConfig) {
				s.restale(b)
				return
			}
			s.statusErr, s.statuses = err, rows
		}
	})
}

func (s *Servers) restale(b binding) {
	s.staleReloads++
	if s.staleReloads > 2 {
		s.statusErr = errors.New("the MCP configuration keeps changing while its status loads; reload when it settles")
		return
	}
	s.reset()
	s.load(b)
}

func (s *Servers) statusPages(b binding, thread, version string) ([]rpc.MCPServerRuntime, error) {
	var rows []rpc.MCPServerRuntime
	cursor := ""
	for range statusPageLimit {
		var page rpc.MCPStatusListResult
		if err := s.hub.call(b, pageDeadline, rpc.MethodMCPStatusList, rpc.MCPStatusListParams{ThreadID: thread, Cursor: cursor, ConfigVersion: version}, &page); err != nil {
			return nil, err
		}
		if page.ConfigVersion != version {
			return nil, errOtherConfig
		}
		if slices.ContainsFunc(page.Data, func(r rpc.MCPServerRuntime) bool { return r.Source == "" }) {
			return nil, errNoSource
		}
		rows = append(rows, page.Data...)
		if cursor = page.NextCursor; cursor == "" {
			return rows, nil
		}
	}
	return nil, fmt.Errorf("MCP status exceeded %d pages; reload", statusPageLimit)
}

func (s *Servers) runtime(server rpc.MCPServer) *rpc.MCPServerRuntime {
	if !server.Effective {
		return nil
	}
	at := slices.IndexFunc(s.statuses, func(r rpc.MCPServerRuntime) bool { return r.Name == server.Name && r.Source == server.Source })
	if at < 0 {
		return nil
	}
	return &s.statuses[at]
}

func (s *Servers) servers() []rpc.MCPServer {
	if s.inv == nil {
		return nil
	}
	return s.inv.Servers
}

func (s *Servers) updateRows(gtx layout.Context, b binding) {
	servers := s.servers()
	off := s.writeBlocked() || s.editor.open
	s.updateRowEdits(gtx, b, servers, off)
	s.updateRowSignIn(gtx, b, servers)
	if clicked(gtx, &s.add, s.inv == nil || off) {
		s.edit(rpc.MCPServer{Config: rpc.MCPConfig{Kind: rpc.MCPKindStdio}})
	}
}

func (s *Servers) edit(server rpc.MCPServer) {
	s.editor.fill(server)
	s.editor.version = s.inv.Version
	s.conflict = false
}

func (s *Servers) updateRowEdits(gtx layout.Context, b binding, servers []rpc.MCPServer, off bool) {
	at := pickedControl(gtx, s.edits, len(servers))
	if at >= 0 && !off && servers[at].Editable {
		s.edit(servers[at])
	}
	at = pickedControl(gtx, s.removes, len(servers))
	if at >= 0 && !off && servers[at].Editable {
		s.submit(b, []rpc.MCPEdit{{Name: servers[at].Name, Action: "remove"}})
	}
}

func (s *Servers) updateRowSignIn(gtx layout.Context, b binding, servers []rpc.MCPServer) {
	at := pickedControl(gtx, s.signIns, len(servers))
	if at >= 0 {
		s.authFor = servers[at].Name
		s.auth.bind(rpc.AuthTarget{Kind: rpc.AuthKindMCP, Name: servers[at].Name, ThreadID: s.target.Thread}, servers[at].Name)
		s.auth.load(s.hub, &s.work, b, s.target.Thread)
	}
}

func (s *Servers) updateEditor(gtx layout.Context, b binding) {
	if !s.editor.open {
		return
	}
	s.editor.update(gtx, &s.frame, s.writeBlocked())
	if clicked(gtx, &s.editor.discard, s.write.running()) {
		s.editor.open, s.conflict = false, false
	}
	if clicked(gtx, &s.editor.save, s.writeBlocked() || s.conflict || s.inv == nil) {
		s.saveEditor(b)
	}
}

func (s *Servers) saveEditor(b binding) {
	e := &s.editor
	name := e.name.Text()
	c, problems := e.config()
	if textinput.VisuallyBlank(name) || strings.ContainsAny(name, " \t") {
		problems = append(problems, "A server needs a name without spaces.")
	}
	if e.existing == "" && slices.ContainsFunc(s.servers(), func(x rpc.MCPServer) bool { return x.Name == name && x.Source == sourceUser }) {
		problems = append(problems, messages.ManageServerExists(name))
	}
	if e.problems = problems; len(problems) > 0 {
		return
	}
	s.submit(b, []rpc.MCPEdit{{Name: name, Action: "put", Config: &c}})
}

func (s *Servers) markPending(edits []rpc.MCPEdit) {
	s.conflict, s.restart, s.saved = false, nil, nil
	s.pending = make([]string, len(edits))
	for i, edit := range edits {
		s.pending[i] = edit.Name
	}
}

func (s *Servers) submit(b binding, edits []rpc.MCPEdit) {
	if len(edits) > mcpEditLimit || s.inv == nil || s.writeBlocked() {
		return
	}
	write := s.reserveWrite(b)
	if write == nil {
		return
	}
	s.wakeWindows()
	draft, id := s.serverEdits, write.id
	s.markPending(edits)
	params := rpc.MCPConfigWriteParams{ExpectedVersion: s.inv.Version, Edits: edits, OperationID: id}
	s.work.spawn(func() func() {
		var res rpc.MCPConfigWriteResult
		err := s.hub.call(b, pageDeadline, rpc.MethodMCPConfigWrite, params, &res)
		released := s.completeWrite(b.endpoint, write, err)
		return func() {
			if released && draft.write.state == outcomeDetached {
				s.finishHeld(b.endpoint, draft, err)
				return
			}
			if draft.write.finish(id, err) && err == nil {
				s.written(res)
			}
		}
	})
}

func (s *Servers) finishHeld(endpoint client.EndpointID, draft *serverEdits, err error) {
	draft.write.settle(err)
	if err != nil {
		return
	}
	key := state.ThreadKey{Endpoint: endpoint, Thread: draft.thread}
	if s.held[key] == draft {
		delete(s.held, key)
		return
	}
	if draft == s.serverEdits {
		s.editor = newServerEditor()
		s.pending = nil
		s.reset()
	}
}

func (s *Servers) completeWrite(endpoint client.EndpointID, write *serverWrite, err error) bool {
	confirmed := !uncertain(err)
	h := s.hub
	h.mu.Lock()
	defer h.mu.Unlock()
	write.running = false
	if h.serverWrites[endpoint] == write && !write.disconnected && confirmed {
		delete(h.serverWrites, endpoint)
		return true
	}
	return false
}

func (s *Servers) written(res rpc.MCPConfigWriteResult) {
	if len(s.pending) != 0 {
		s.editor = newServerEditor()
		s.conflict = false
	}
	s.restart = res.RestartRequiredServers
	s.saved, s.pending = s.pending, nil
	s.announce(platform.AnnounceCompletion, "MCP configuration saved")
	s.staleReloads = 0
	s.reset()
}

func (s *Servers) body(env scene, gate string) []layout.Widget {
	if gate != "" {
		return []layout.Widget{sayer(env, toneWarning, gate)}
	}
	body := s.configuration(env)
	if s.inv == nil {
		return body
	}
	if s.authFor != "" {
		ep, _ := endpointView(env.View, s.target.Endpoint)
		body = append(body, sayer(env, toneHeading, messages.ManageSignInTo(s.authFor)))
		body = append(body, s.auth.widgets(env, ep.Kind)...)
	}
	body = append(body, s.statusNote(env))
	servers := s.servers()
	if len(servers) == 0 {
		body = append(body, sayer(env, toneBody, "No MCP servers are configured for this thread."))
	}
	s.edits = fitControls(s.edits, len(servers))
	s.removes = fitControls(s.removes, len(servers))
	s.signIns = fitControls(s.signIns, len(servers))
	for i, server := range servers {
		body = append(body, s.serverRow(env, i, server))
	}
	return body
}

func (s *Servers) configuration(env scene) []layout.Widget {
	var body []layout.Widget
	switch {
	case s.invErr != nil:
		body = append(body, sayer(env, toneFailed, messages.ManageServersFailed(explain(s.invErr))))
	case s.inv == nil:
		body = append(body, sayer(env, toneDim, "Loading MCP configuration…"))
	default:
		body = append(body, s.trust(env))
	}
	if held := s.blockedBy; held != nil {
		body = append(body, sayer(env, toneWarning, messages.ManagePendingServerChange(held.thread)))
	}
	body = append(body, s.write.line(env))
	body = append(body, s.saveNotes(env)...)
	if s.editor.open {
		body = append(body, s.editorWidgets(env)...)
	}
	return body
}

func (s *Servers) trust(env scene) layout.Widget {
	if s.inv.TrustedWorkspace {
		return sayer(env, toneDim, "This workspace is trusted; its project servers may start.")
	}
	return sayer(env, toneWarning, "This workspace is not trusted. Its project servers stay stopped until you approve the trust request that the thread's next turn shows with every command, argument, and variable name. Inspecting them here runs nothing.")
}

func (s *Servers) saveNotes(env scene) []layout.Widget {
	var out []layout.Widget
	if s.conflict {
		out = append(out, sayer(env, toneWarning, "The configuration changed on the daemon since it loaded. Your edits are kept below; reload to see the change, then save again."))
	}
	if len(s.saved) > 0 {
		out = append(out, sayer(env, toneAdded, messages.ManageSavedServers(strings.Join(s.saved, ", "))))
	}
	if len(s.restart) > 0 {
		out = append(out, sayer(env, toneWarning, messages.ManageRestartServers(strings.Join(s.restart, ", "))))
	}
	if names := s.needAuth(); len(names) > 0 {
		out = append(out, sayer(env, toneWarning, messages.ManageServersNeedSignIn(strings.Join(names, ", "))))
	}
	return out
}

func (s *Servers) needAuth() []string {
	var out []string
	for _, name := range s.saved {
		for _, r := range s.statuses {
			if r.Name == name && r.Source == sourceUser && r.AuthStatus == authNotLoggedIn {
				out = append(out, name)
			}
		}
	}
	return out
}

func (s *Servers) statusNote(env scene) layout.Widget {
	switch {
	case s.statusLoading:
		return sayer(env, toneDim, "Loading runtime status…")
	case s.statusErr != nil:
		return sayer(env, toneFailed, messages.ManageRuntimeFailed(explain(s.statusErr)))
	}
	return nil
}

func sourceText(server rpc.MCPServer) string {
	switch server.Source {
	case sourceUser:
		return "user configuration, editable"
	case "project":
		return "workspace configuration, read-only here"
	case "discovered":
		return "discovered configuration, read-only here"
	}
	return messages.ManageServerSource(server.Source)
}

func (s *Servers) runtimeText(server rpc.MCPServer) (tone, string) {
	if !server.Effective {
		return toneDim, "Shadowed by an earlier entry with the same name; it does not run."
	}
	if s.statusErr != nil || s.statusLoading {
		return toneDim, "Runtime state unknown."
	}
	r := s.runtime(server)
	switch {
	case r == nil:
		return toneDim, "Not started."
	case r.AuthStatus == authNotLoggedIn:
		return toneWarning, "Authentication required."
	case r.RuntimeStatus == runtimeFailed:
		return toneFailed, messages.ManageToolsFailed(cmp.Or(r.ToolsError, "no reason given"))
	case r.RuntimeStatus == runtimeStarting:
		return toneDim, "Starting."
	case r.RuntimeStatus == runtimeConnected:
		return toneAdded, messages.ManageConnectedTools(len(r.Tools))
	}
	return toneDim, r.RuntimeStatus
}

func transportText(c rpc.MCPConfig) string {
	if c.Kind == rpc.MCPKindHTTP {
		auth := "no authentication"
		switch {
		case c.OAuth:
			auth = "OAuth"
		case c.BearerTokenEnv != "":
			auth = messages.ManageBearerToken(c.BearerTokenEnv)
		}
		return messages.ManageHTTP(c.URL, auth)
	}
	return messages.ManageStdio(c.Command, strings.Join(c.Args, " "))
}

func (s *Servers) serverRow(env scene, i int, server rpc.MCPServer) layout.Widget {
	t, text := s.runtimeText(server)
	return func(gtx layout.Context) layout.Dimensions {
		items := []layout.Widget{
			sayer(env, toneHeading, server.Name),
			sayer(env, toneDim, sourceText(server)),
			sayer(env, toneCode, transportText(server.Config)),
			sayer(env, t, text),
		}
		if r := s.runtime(server); r != nil && len(r.Tools) > 0 {
			items = append(items, sayer(env, toneDim, messages.ManageTools(toolNames(r.Tools))))
		}
		items = append(items, buttons(env, s.rowActions(i, server)...))
		return stack(gtx, theme.Space1, items...)
	}
}

func toolNames(tools map[string]rpc.MCPTool) string {
	names := make([]string, 0, len(tools))
	for name := range tools {
		names = append(names, name)
	}
	slices.Sort(names)
	return strings.Join(names, ", ")
}

func (s *Servers) rowActions(i int, server rpc.MCPServer) []action {
	var out []action
	off := s.writeBlocked() || s.editor.open
	if server.Editable {
		out = append(out,
			action{ctl: &s.edits[i], label: messages.ManageEdit(server.Name), kind: chrome.ButtonSecondary, off: off},
			action{ctl: &s.removes[i], label: messages.ManageRemove(server.Name), kind: chrome.ButtonDestructive, off: off})
	}
	if server.Effective && server.Config.Kind == rpc.MCPKindHTTP && server.Config.OAuth {
		out = append(out, action{ctl: &s.signIns[i], label: messages.ManageServerSignIn(server.Name), kind: chrome.ButtonSecondary})
	}
	return out
}

func (s *Servers) editorWidgets(env scene) []layout.Widget {
	e := &s.editor
	off := s.writeBlocked()
	title := "New user server"
	if e.existing != "" {
		title = messages.ManageEditServer(e.existing)
	}
	out := []layout.Widget{
		sayer(env, toneHeading, title),
		func(gtx layout.Context) layout.Dimensions {
			if off || e.existing != "" {
				return disabledFieldLayout(gtx, env, &e.name, "Server name")
			}
			return fieldLayout(gtx, env, &e.name, "Server name")
		},
		func(gtx layout.Context) layout.Dimensions {
			return e.http.Check(gtx, env.owner.frame.Focusable, env.Env, form.Option{Label: "HTTP transport instead of stdio", Selected: e.httpOn, Disabled: off})
		},
	}
	if e.httpOn {
		out = append(out, e.httpWidgets(env, off)...)
	} else {
		out = append(out, e.stdioWidgets(env, off)...)
	}
	for _, p := range e.problems {
		out = append(out, sayer(env, toneFailed, p))
	}
	return append(out, buttons(env,
		action{ctl: &e.save, label: "Save server", kind: chrome.ButtonPoint, off: off || s.conflict || s.inv == nil},
		action{ctl: &e.discard, label: "Discard edits", kind: chrome.ButtonQuiet, off: s.write.running()}))
}

func (e *serverEditor) httpWidgets(env scene, off bool) []layout.Widget {
	return []layout.Widget{
		func(gtx layout.Context) layout.Dimensions {
			if off {
				return disabledFieldLayout(gtx, env, &e.url, "Server URL")
			}
			return fieldLayout(gtx, env, &e.url, "Server URL")
		},
		func(gtx layout.Context) layout.Dimensions {
			if off {
				return disabledFieldLayout(gtx, env, &e.bearer, "Bearer token environment variable (optional)")
			}
			return fieldLayout(gtx, env, &e.bearer, "Bearer token environment variable (optional)")
		},
		func(gtx layout.Context) layout.Dimensions {
			return e.oauth.Check(gtx, env.owner.frame.Focusable, env.Env, form.Option{Label: "Use OAuth login", Selected: e.oauthOn, Disabled: off})
		},
		func(gtx layout.Context) layout.Dimensions {
			if off {
				return disabledFieldLayout(gtx, env, &e.scopes, "OAuth scopes (space separated)")
			}
			return fieldLayout(gtx, env, &e.scopes, "OAuth scopes (space separated)")
		},
		func(gtx layout.Context) layout.Dimensions {
			if off {
				return disabledFieldLayout(gtx, env, &e.clientID, "OAuth client identifier (optional)")
			}
			return fieldLayout(gtx, env, &e.clientID, "OAuth client identifier (optional)")
		},
		func(gtx layout.Context) layout.Dimensions {
			if off {
				return disabledFieldLayout(gtx, env, &e.port, "OAuth callback port (optional)")
			}
			return fieldLayout(gtx, env, &e.port, "OAuth callback port (optional)")
		},
	}
}

func (e *serverEditor) stdioWidgets(env scene, off bool) []layout.Widget {
	out := []layout.Widget{
		func(gtx layout.Context) layout.Dimensions {
			if off {
				return disabledFieldLayout(gtx, env, &e.command, "Command")
			}
			return fieldLayout(gtx, env, &e.command, "Command")
		},
		func(gtx layout.Context) layout.Dimensions {
			if off {
				return disabledFieldLayout(gtx, env, &e.args, "Arguments, one per line")
			}
			return fieldLayout(gtx, env, &e.args, "Arguments, one per line")
		},
		sayer(env, toneDim, "Environment values stay hidden. A hidden value is kept unless you replace it."),
	}
	for _, entry := range e.env {
		out = append(out, entry.widget(env, off))
	}
	return append(out,
		func(gtx layout.Context) layout.Dimensions {
			if off {
				return disabledFieldLayout(gtx, env, &e.newKey, "New variable name")
			}
			return fieldLayout(gtx, env, &e.newKey, "New variable name")
		},
		func(gtx layout.Context) layout.Dimensions {
			if off {
				return disabledFieldLayout(gtx, env, &e.newValue, "New variable value")
			}
			return fieldLayout(gtx, env, &e.newValue, "New variable value")
		},
		buttons(env, action{ctl: &e.addEnv, label: "Add variable", kind: chrome.ButtonSecondary, off: off}))
}

func (entry *envEntry) widget(env scene, off bool) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		state := "value set"
		if entry.redacted && !entry.replaceOn {
			state = "value hidden and kept"
		}
		items := []layout.Widget{sayer(env, toneCode, messages.ManageEnvironmentState(entry.key, state))}
		if entry.redacted {
			items = append(items, func(gtx layout.Context) layout.Dimensions {
				return entry.replace.Check(gtx, env.owner.frame.Focusable, env.Env, form.Option{Label: messages.ManageReplaceValue(entry.key), Selected: entry.replaceOn, Disabled: off || entry.dropOn})
			})
		}
		if !entry.redacted || entry.replaceOn {
			items = append(items, func(gtx layout.Context) layout.Dimensions {
				if off || entry.dropOn {
					return disabledFieldLayout(gtx, env, &entry.value, messages.EnvironmentValue(entry.key))
				}
				return fieldLayout(gtx, env, &entry.value, messages.EnvironmentValue(entry.key))
			})
		}
		items = append(items, func(gtx layout.Context) layout.Dimensions {
			return entry.drop.Check(gtx, env.owner.frame.Focusable, env.Env, form.Option{Label: messages.ManageRemove(entry.key), Selected: entry.dropOn, Disabled: off})
		})
		return stack(gtx, theme.Space1, items...)
	}
}
