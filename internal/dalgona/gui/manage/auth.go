//go:build gui

package manage

import (
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"slices"
	"time"

	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/panel"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	authPollInterval   = 2 * time.Second
	apiKeyLimitBytes   = 4096
	authCodeLimitBytes = 16384
)

var (
	apiKeyPolicy   = textinput.Policy{Lines: textinput.SingleLine, Limit: textinput.Limit{Unit: textinput.Bytes, Max: apiKeyLimitBytes}}
	authCodePolicy = textinput.Policy{Lines: textinput.SingleLine, Limit: textinput.Limit{Unit: textinput.Bytes, Max: authCodeLimitBytes}}
)

func callbackMode(flow string) string {
	switch flow {
	case rpc.AuthFlowBrowserCallback:
		return rpc.AuthCallbackLoopback
	case rpc.AuthFlowManualCode:
		return rpc.AuthCallbackManual
	case rpc.AuthFlowDeviceCode:
		return rpc.AuthCallbackDevice
	}
	return ""
}

func flowLabel(flow string) string {
	switch flow {
	case rpc.AuthFlowAPIKey:
		return "an API key"
	case rpc.AuthFlowBrowserCallback:
		return "the browser"
	case rpc.AuthFlowManualCode:
		return "a redirect URL or code"
	case rpc.AuthFlowDeviceCode:
		return "a device code"
	case rpc.AuthFlowCursorDeepLink:
		return "the Cursor app"
	}
	return flow
}

func terminalAuthState(s string) bool {
	return s == rpc.AuthStateSucceeded || s == rpc.AuthStateFailed || s == rpc.AuthStateCancelled || s == rpc.AuthStateExpired
}

type authFlow struct {
	target     rpc.AuthTarget
	name       string
	desc       *rpc.AuthDescriptor
	loading    bool
	loaded     bool
	loadErr    error
	epoch      uint64
	status     *rpc.AuthStatus
	flow       string
	start      mutation
	submitOp   mutation
	logoutOp   mutation
	cancelErr  error
	pick       []form.Control
	input      form.Field
	keyInput   form.Field
	submit     form.Control
	cancel     form.Control
	retry      form.Control
	logout     form.Control
	browse     form.Control
	reload     form.Control
	polling    bool
	browseErr  error
	browsedTx  string
	browsedURL string
}

func newAuthFlow() *authFlow {
	return &authFlow{input: form.Field{Policy: authCodePolicy}, keyInput: form.Field{Policy: apiKeyPolicy, Secret: true}}
}

func (a *authFlow) bind(target rpc.AuthTarget, name string) {
	a.target, a.name = target, name
	a.epoch++
	a.desc, a.loading, a.loaded, a.loadErr, a.status, a.flow, a.polling = nil, false, false, nil, nil, "", false
	a.browsedTx, a.browsedURL = "", ""
	a.start.state, a.submitOp.state, a.logoutOp.state = outcomeIdle, outcomeIdle, outcomeIdle
	a.input.Set("")
	a.keyInput.Set("")
}

func (a *authFlow) load(h *Hub, work *tasks, b binding, thread string) {
	a.loading, a.loadErr = true, nil
	epoch := a.epoch
	work.spawn(func() func() {
		var res rpc.AuthProvidersResponse
		err := h.call(b, metadataDeadline, rpc.MethodAuthProviders, rpc.AuthProvidersParams{ThreadID: thread}, &res)
		return func() {
			if a.epoch != epoch {
				return
			}
			a.loading, a.loaded, a.loadErr, a.desc = false, err == nil, err, nil
			for i := range res.Targets {
				if sameTarget(res.Targets[i].Target, a.target) {
					a.desc = &res.Targets[i]
				}
			}
		}
	})
}

func sameTarget(x, y rpc.AuthTarget) bool {
	return x.Kind == y.Kind && x.ID == y.ID && x.Name == y.Name
}

func (a *authFlow) offered(kind client.EndpointKind) []string {
	if a.desc == nil {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(a.desc.Flows), func(f string) bool { return f == rpc.AuthFlowBrowserCallback && kind != client.EndpointLocal })
}

func (a *authFlow) active() bool {
	return a.start.running() || a.status != nil && !terminalAuthState(a.status.State)
}

type authWork struct {
	hub   *Hub
	work  *tasks
	view  *state.View
	bind  binding
	frame *panel.Frame
}

func (a *authFlow) update(gtx layout.Context, w authWork, kind client.EndpointKind) {
	a.input.Update(gtx, w.frame.RequestDismiss)
	a.keyInput.Update(gtx, w.frame.RequestDismiss)
	a.updateChoice(gtx, w, kind)
	a.updateRetry(gtx, w)
	a.updateSubmit(gtx, w)
	a.updateCancel(gtx, w)
	a.updateLogout(gtx, w)
	a.updateBrowse(gtx, w)
	w.hub.checkOutcome(gtx, w.work, w.view, &a.start, a.acceptReceipt(w.hub, w.work, w.bind))
	w.hub.checkOutcome(gtx, w.work, w.view, &a.submitOp, a.acceptReceipt(w.hub, w.work, w.bind))
	w.hub.checkOutcome(gtx, w.work, w.view, &a.logoutOp, func(jsontext.Value) {
		a.load(w.hub, w.work, w.bind, a.target.ThreadID)
	})
}

func (a *authFlow) acceptReceipt(h *Hub, work *tasks, b binding) func(jsontext.Value) {
	return func(raw jsontext.Value) {
		var st rpc.AuthStatus
		if json.Unmarshal(raw, &st) == nil {
			a.accept(h, work, b, st)
		}
	}
}

func (a *authFlow) updateChoice(gtx layout.Context, w authWork, kind client.EndpointKind) {
	flows := a.offered(kind)
	at := pickedControl(gtx, a.pick, len(flows))
	if at >= 0 && !a.active() {
		a.begin(w.hub, w.work, w.bind, flows[at])
	}
}

func (a *authFlow) updateRetry(gtx layout.Context, w authWork) {
	if clicked(gtx, &a.retry, a.active() || a.flow == "") {
		a.begin(w.hub, w.work, w.bind, a.flow)
	}
}

func (a *authFlow) updateSubmit(gtx layout.Context, w authWork) {
	if clicked(gtx, &a.submit, !a.submittable() || a.submitOp.running()) {
		a.send(w.hub, w.work, w.bind)
	}
}

func (a *authFlow) submittable() bool {
	if a.status == nil {
		return false
	}
	switch a.flow {
	case rpc.AuthFlowAPIKey:
		return a.status.State == rpc.AuthStateAwaitingInput
	case rpc.AuthFlowManualCode:
		return a.status.State == rpc.AuthStateAwaitingInput || a.status.State == rpc.AuthStateWaiting
	}
	return false
}

func (a *authFlow) updateCancel(gtx layout.Context, w authWork) {
	if clicked(gtx, &a.cancel, a.status == nil || terminalAuthState(a.status.State)) {
		a.abort(w.hub, w.work, w.bind)
	}
}

func (a *authFlow) updateLogout(gtx layout.Context, w authWork) {
	if clicked(gtx, &a.logout, a.desc == nil || !a.desc.SignedIn || a.logoutOp.running() || a.active()) {
		a.signOut(w.hub, w.work, w.bind)
	}
}

func (a *authFlow) updateBrowse(gtx layout.Context, w authWork) {
	if clicked(gtx, &a.browse, a.challengeURL() == "") {
		a.browseErr = w.hub.browse(a.challengeURL())
	}
}

func (h *Hub) browse(url string) error {
	if h.deps.Browse == nil {
		return fmt.Errorf("this build cannot open a browser; open %s yourself", url)
	}
	return h.deps.Browse(url)
}

func (a *authFlow) awaitingInput() bool {
	return a.status != nil && a.status.State == rpc.AuthStateAwaitingInput
}

func (a *authFlow) challengeURL() string {
	if a.status == nil || a.status.Challenge == nil || terminalAuthState(a.status.State) {
		return ""
	}
	return cmp.Or(a.status.Challenge.AuthorizationURL, a.status.Challenge.VerificationURL)
}

func (a *authFlow) begin(h *Hub, work *tasks, b binding, flow string) {
	a.flow, a.status, a.browseErr, a.cancelErr = flow, nil, nil, nil
	id := a.start.begin(rpc.MethodAuthStart, b, true)
	params := rpc.AuthStartParams{Target: a.target, Flow: flow, CallbackMode: callbackMode(flow), OperationID: id}
	work.spawn(func() func() {
		var st rpc.AuthStatus
		err := h.call(b, metadataDeadline, rpc.MethodAuthStart, params, &st)
		return func() {
			if a.start.id != id {
				return
			}
			a.start.settle(err)
			if err == nil {
				a.accept(h, work, b, st)
			}
		}
	})
}

func (a *authFlow) accept(h *Hub, work *tasks, b binding, st rpc.AuthStatus) {
	a.status = &st
	if a.flow == rpc.AuthFlowBrowserCallback && st.Challenge != nil && st.Challenge.AuthorizationURL != "" {
		if a.browsedTx != st.TransactionID || a.browsedURL != st.Challenge.AuthorizationURL {
			a.browsedTx, a.browsedURL = st.TransactionID, st.Challenge.AuthorizationURL
			a.browseErr = h.browse(st.Challenge.AuthorizationURL)
		}
	}
	if terminalAuthState(st.State) {
		a.finished(h, work, b)
		return
	}
	if st.State != rpc.AuthStateAwaitingInput && !a.polling {
		a.poll(h, work, b, st.TransactionID)
	}
}

func (a *authFlow) poll(h *Hub, work *tasks, b binding, transaction string) {
	a.polling = true
	epoch := a.epoch
	work.spawn(func() func() {
		timer := time.NewTimer(authPollInterval)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-h.ctx.Done():
			return nil
		}
		var st rpc.AuthStatus
		err := h.call(b, metadataDeadline, rpc.MethodAuthStatus, rpc.AuthTransactionParams{TransactionID: transaction}, &st)
		return func() {
			if a.epoch != epoch || a.status == nil || a.status.TransactionID != transaction {
				return
			}
			a.polling = false
			if err != nil {
				a.start.state, a.start.err = outcomeFailed, err
				return
			}
			a.accept(h, work, b, st)
		}
	})
}

func (a *authFlow) finished(h *Hub, work *tasks, b binding) {
	a.input.Set("")
	a.keyInput.Set("")
	if a.status.State == rpc.AuthStateSucceeded {
		a.load(h, work, b, a.target.ThreadID)
	}
}

func (a *authFlow) send(h *Hub, work *tasks, b binding) {
	response := rpc.AuthResponse{Kind: rpc.AuthResponseAuthorizationCode, Value: a.input.Text()}
	switch {
	case a.flow == rpc.AuthFlowAPIKey:
		response = rpc.AuthResponse{Kind: rpc.AuthResponseAPIKey, Value: a.keyInput.Text()}
	case looksLikeURL(a.input.Text()):
		response.Kind = rpc.AuthResponseRedirectURL
	}
	if textinput.VisuallyBlank(response.Value) {
		a.submitOp.state, a.submitOp.err = outcomeFailed, fmt.Errorf("enter %s first", flowLabel(a.flow))
		return
	}
	id := a.submitOp.begin(rpc.MethodAuthSubmit, b, true)
	transaction := a.status.TransactionID
	params := rpc.AuthSubmitParams{TransactionID: transaction, Response: response, OperationID: id}
	work.spawn(func() func() {
		var st rpc.AuthStatus
		err := h.call(b, metadataDeadline, rpc.MethodAuthSubmit, params, &st)
		return func() {
			if a.submitOp.id != id {
				return
			}
			a.submitOp.settle(err)
			if err == nil {
				a.accept(h, work, b, st)
			}
		}
	})
}

func looksLikeURL(s string) bool {
	return len(s) > 8 && (s[:7] == "http://" || s[:8] == "https://")
}

func (a *authFlow) abort(h *Hub, work *tasks, b binding) {
	transaction := a.status.TransactionID
	work.spawn(func() func() {
		var res rpc.AuthCancelResponse
		err := h.call(b, metadataDeadline, rpc.MethodAuthCancel, rpc.AuthTransactionParams{TransactionID: transaction}, &res)
		return func() {
			if a.status == nil || a.status.TransactionID != transaction {
				return
			}
			a.cancelErr = err
			if err != nil {
				return
			}
			switch res.Status {
			case rpc.AuthCancelCompleted:
				a.resolveCancelled(h, work, b, transaction)
			case rpc.AuthCancelNotFound:
				a.status.State = rpc.AuthStateCancelled
				a.finished(h, work, b)
			default:
				a.status.State = rpc.AuthStateCancelled
				a.finished(h, work, b)
			}
		}
	})
}

func (a *authFlow) resolveCancelled(h *Hub, work *tasks, b binding, transaction string) {
	work.spawn(func() func() {
		var st rpc.AuthStatus
		err := h.call(b, metadataDeadline, rpc.MethodAuthStatus, rpc.AuthTransactionParams{TransactionID: transaction}, &st)
		return func() {
			if a.status == nil || a.status.TransactionID != transaction {
				return
			}
			if err != nil {
				a.cancelErr = err
				return
			}
			a.accept(h, work, b, st)
		}
	})
}

func (a *authFlow) signOut(h *Hub, work *tasks, b binding) {
	id := a.logoutOp.begin(rpc.MethodAuthLogout, b, true)
	params := rpc.AuthTargetParams{Target: a.target, OperationID: id}
	work.spawn(func() func() {
		err := h.call(b, metadataDeadline, rpc.MethodAuthLogout, params, nil)
		return func() {
			if a.logoutOp.id != id {
				return
			}
			a.logoutOp.settle(err)
			if err == nil {
				a.load(h, work, b, a.target.ThreadID)
			}
		}
	})
}

func (a *authFlow) widgets(env scene, kind client.EndpointKind) []layout.Widget {
	switch {
	case a.loadErr != nil:
		return []layout.Widget{sayer(env, toneFailed, messages.ManageSignInMethodsFailed(explain(a.loadErr))), buttons(env, action{ctl: &a.reload, label: "Load login methods", kind: chrome.ButtonSecondary})}
	case a.loading:
		return []layout.Widget{sayer(env, toneDim, "Loading login methods…")}
	case a.desc == nil:
		return []layout.Widget{sayer(env, toneWarning, messages.ManageNoSignInTarget(a.name))}
	case a.desc.UnavailableReason != "":
		return []layout.Widget{sayer(env, toneWarning, messages.ManageSignInUnavailable(a.desc.UnavailableReason))}
	}
	out := []layout.Widget{sayer(env, toneBody, a.account())}
	out = append(out, a.flowChoices(env, kind))
	out = append(out, a.progress(env)...)
	return append(out, a.start.line(env), a.submitOp.line(env), a.logoutOp.line(env), buttons(env, a.actions()...))
}

func (a *authFlow) account() string {
	if !a.desc.SignedIn {
		return messages.ManageSignedOut(a.desc.DisplayName)
	}
	return messages.ManageSignedIn(a.desc.DisplayName, cmp.Or(a.desc.AccountLabel, "an unnamed account"))
}

func (a *authFlow) actions() []action {
	out := []action{}
	if a.status != nil && !terminalAuthState(a.status.State) {
		out = append(out, action{ctl: &a.cancel, label: "Stop login", kind: chrome.ButtonQuiet})
	}
	if a.flow != "" && !a.active() {
		out = append(out, action{ctl: &a.retry, label: messages.ManageRetrySignIn(flowLabel(a.flow)), kind: chrome.ButtonSecondary})
	}
	if a.desc.SignedIn {
		out = append(out, action{ctl: &a.logout, label: messages.ManageSignOut(a.desc.DisplayName), kind: chrome.ButtonDestructive, off: a.logoutOp.running() || a.active()})
	}
	return out
}

func (a *authFlow) flowChoices(env scene, kind client.EndpointKind) layout.Widget {
	flows := a.offered(kind)
	a.pick = fitControls(a.pick, len(flows))
	return func(gtx layout.Context) layout.Dimensions {
		items := make([]layout.Widget, len(flows))
		for i, f := range flows {
			items[i] = func(gtx layout.Context) layout.Dimensions {
				return button(gtx, env, action{ctl: &a.pick[i], label: messages.ManageSignInWith(flowLabel(f)), kind: chrome.ButtonSecondary, off: a.active()})
			}
		}
		return form.Flow(gtx, theme.Space3, items...)
	}
}

func (a *authFlow) progress(env scene) []layout.Widget {
	if a.status == nil {
		return nil
	}
	out := []layout.Widget{sayer(env, authTone(a.status.State), authStateText(*a.status))}
	if c := a.status.Challenge; c != nil && !terminalAuthState(a.status.State) {
		out = append(out, challengeWidgets(env, c, &a.browse)...)
	}
	if a.browseErr != nil {
		out = append(out, sayer(env, toneWarning, messages.ManageBrowserFailed(a.browseErr.Error())))
	}
	if a.cancelErr != nil {
		out = append(out, sayer(env, toneFailed, messages.ManageStopSignInFailed(explain(a.cancelErr))))
	}
	if a.awaitingInput() || a.flow == rpc.AuthFlowManualCode && !terminalAuthState(a.status.State) {
		out = append(out, a.inputWidgets(env)...)
	}
	return out
}

func (a *authFlow) inputWidgets(env scene) []layout.Widget {
	f, label := &a.input, "Redirect URL or authorization code"
	if a.flow == rpc.AuthFlowAPIKey {
		f, label = &a.keyInput, "API key"
	}
	return []layout.Widget{
		func(gtx layout.Context) layout.Dimensions {
			if a.submitOp.running() {
				return disabledFieldLayout(gtx, env, f, label)
			}
			return fieldLayout(gtx, env, f, label)
		},
		buttons(env, action{ctl: &a.submit, label: messages.ManageSubmit(label), kind: chrome.ButtonSecondary, off: a.submitOp.running()}),
	}
}

func challengeWidgets(env scene, c *rpc.AuthChallenge, browse *form.Control) []layout.Widget {
	out := []layout.Widget{}
	if c.Prompt != "" {
		out = append(out, sayer(env, toneBody, c.Prompt))
	}
	if c.UserCode != "" {
		out = append(out, sayer(env, toneCode, messages.ManageSignInCode(c.UserCode)))
	}
	if url := cmp.Or(c.AuthorizationURL, c.VerificationURL); url != "" {
		out = append(out, sayer(env, toneCode, url), buttons(env, action{ctl: browse, label: "Open in browser", kind: chrome.ButtonSecondary}))
	}
	if c.ExpiresAt != "" {
		out = append(out, sayer(env, toneDim, messages.ManageSignInExpires(c.ExpiresAt)))
	}
	return out
}

func authTone(state string) tone {
	switch state {
	case rpc.AuthStateFailed, rpc.AuthStateExpired:
		return toneFailed
	case rpc.AuthStateSucceeded:
		return toneAdded
	}
	return toneDim
}

func authStateText(st rpc.AuthStatus) string {
	switch st.State {
	case rpc.AuthStateAwaitingInput:
		return "Waiting for your input."
	case rpc.AuthStateWaiting:
		return "Waiting for the login to complete…"
	case rpc.AuthStateExchanging:
		return "Exchanging the authorization…"
	case rpc.AuthStateSucceeded:
		return "Logged in."
	case rpc.AuthStateCancelled:
		return "Login stopped; no credential changed."
	case rpc.AuthStateExpired:
		return "The login expired; try again to start a fresh one."
	case rpc.AuthStateFailed:
		return messages.ManageSignInFailed(authError(st))
	}
	return st.State
}

func authError(st rpc.AuthStatus) string {
	return cmp.Or(st.Error, "the daemon gave no reason")
}

func (a *authFlow) reloadClicked(gtx layout.Context) bool { return clicked(gtx, &a.reload, a.loading) }
