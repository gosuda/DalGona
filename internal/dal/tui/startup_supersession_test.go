package tui

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestDelayedStartupOpenCannotSupersedeExplicitResume(t *testing.T) {
	m, err := newMachineModel(localCatalog{}, Options{ThreadID: "A"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	startup := m.machineConnected(m.active, MachinePhase{Link: localLink(), Phase: "connected"})
	steps := reflect.ValueOf(startup())
	open := steps.Index(steps.Len() - 1).Interface().(tea.Cmd)
	m.active.model.resumeThread("B")
	if _, cmd := m.Update(open()); cmd != nil {
		t.Fatal("delayed startup issued another thread request after explicit resume B")
	}
}

func startWaitingLogin(t *testing.T, m model, txID, url string) (model, resultMsg) {
	t.Helper()
	m = typeText(t, m, "chatgpt")
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	authenticate := m.loginKey(press(tea.KeyEnter, 0, ""))
	if authenticate == nil {
		t.Fatal("provider picker did not offer sign-in")
	}
	started := authenticate().(resultMsg)
	status := started.value.(*rpc.AuthStatus)
	status.TransactionID = txID
	status.Challenge = &rpc.AuthChallenge{Kind: rpc.AuthFlowBrowserCallback, AuthorizationURL: url}
	m, _ = drive(t, m, started)
	if m.login == nil || m.login.txID != txID {
		t.Fatalf("waiting login = %+v, want transaction %s", m.login, txID)
	}
	return m, started
}

func manualLoginRetry(t *testing.T, m model) model {
	t.Helper()
	m.input.composer.SetValue("/login")
	m, command := drive(t, m, press(tea.KeyEnter, 0, ""))
	if m.login == nil {
		t.Fatal("manual /login did not open the provider list")
	}
	for _, msg := range commandMsgs(command) {
		reply, ok := msg.(resultMsg)
		if !ok || reply.op != "providers" {
			continue
		}
		reply.value = providerList()
		m, _ = drive(t, m, reply)
		return m
	}
	t.Fatal("manual /login issued no providers request")
	return m
}

func cancelWaitingLogin(t *testing.T, m model) model {
	t.Helper()
	m, command := drive(t, m, press(tea.KeyEscape, 0, ""))
	m = runPickCommand(t, m, command)
	return m
}

func sendAuthCompleted(t *testing.T, m model, params string) model {
	t.Helper()
	m, _ = drive(t, m, newNotification(rpc.MethodAuthCompleted, []byte(params)))
	return m
}

func requireWaitingLogin(t *testing.T, m model, txID, url, draft string) {
	t.Helper()
	if m.login == nil || m.login.txID != txID || m.login.url != url || m.input.composer.Value() != draft {
		t.Fatalf("waiting login = %+v, draft %q; want transaction %s url %s draft %q", m.login, m.input.composer.Value(), txID, url, draft)
	}
}

func requireClosedLogin(t *testing.T, m model, draft string) {
	t.Helper()
	if m.login != nil || m.input.composer.Value() != draft {
		t.Fatalf("login = %+v, draft %q; want closed login with draft %q: %s", m.login, m.input.composer.Value(), draft, m.View().Content)
	}
}

func requireLiveRowOmits(t *testing.T, m model, phrase string) {
	t.Helper()
	if strings.Contains(liveRowText(m), phrase) {
		t.Fatalf("live row contains %q: %s", phrase, liveRowText(m))
	}
}

func requireStaleCompletionIgnored(t *testing.T, m model) {
	t.Helper()
	if strings.Contains(m.notice, "Login failed") || strings.Contains(m.notice, "stale") || strings.Contains(liveRowText(m), "Ready") {
		t.Fatalf("stale completion was acknowledged: %q", m.notice)
	}
}

func TestStaleLoginStartAfterCancelCannotSupersedeManualRetry(t *testing.T) {
	t.Parallel()
	m, caller, _ := firstRunPicker(t)
	m, started := startWaitingLogin(t, m, "tx-1", "https://auth.example.test/first")
	m = cancelWaitingLogin(t, m)
	requireClosedLogin(t, m, "keep this draft")
	assertContains(t, m.notice, "/login to sign in")
	m, command := drive(t, m, started)
	if m.login != nil || strings.Contains(m.notice, "auth.example.test/first") {
		t.Fatalf("stale start reply reopened sign-in after cancel: %q", m.notice)
	}
	m = runPickCommand(t, m, command)
	m = manualLoginRetry(t, m)
	assertContains(t, stripANSI(m.View().Content), "No model yet")
	requireLiveRowOmits(t, m, "Ready")
	m, _ = startWaitingLogin(t, m, "tx-2", "https://auth.example.test/second")
	m.input.composer.SetValue("next draft")
	m, command = drive(t, m, started)
	requireWaitingLogin(t, m, "tx-2", "https://auth.example.test/second", "next draft")
	m = runPickCommand(t, m, command)
	want := []string{"thread/start", rpc.MethodAuthProviders, rpc.MethodAuthStart, rpc.MethodAuthCancel, rpc.MethodAuthCancel, rpc.MethodAuthProviders, rpc.MethodAuthStart, rpc.MethodAuthCancel}
	if got := callMethods(caller.calls); !slices.Equal(got, want) || m.input.composer.Value() != "next draft" {
		t.Fatalf("calls = %q, want %q; draft = %q", got, want, m.input.composer.Value())
	}
}

func TestStaleAuthCompletedForCancelledTransactionKeepsWaitingRetry(t *testing.T) {
	t.Parallel()
	m, caller, _ := firstRunPicker(t)
	m, _ = startWaitingLogin(t, m, "tx-1", "https://auth.example.test/first")
	m = cancelWaitingLogin(t, m)
	m = manualLoginRetry(t, m)
	m, _ = startWaitingLogin(t, m, "tx-2", "https://auth.example.test/second")
	m.input.composer.SetValue("next draft")
	calls := len(caller.calls)
	for _, params := range []string{
		`{"transactionId":"tx-1","target":{"kind":"provider","id":"chatgpt"},"provider":"chatgpt","state":"cancelled","success":false}`,
		`{"transactionId":"tx-1","target":{"kind":"provider","id":"chatgpt"},"provider":"chatgpt","state":"failed","success":false,"error":"stale sign-in failed"}`,
	} {
		m = sendAuthCompleted(t, m, params)
	}
	requireWaitingLogin(t, m, "tx-2", "https://auth.example.test/second", "next draft")
	requireStaleCompletionIgnored(t, m)
	assertContains(t, m.View().Content, "https://auth.example.test/second")
	if len(caller.calls) != calls {
		t.Fatalf("stale completion issued calls %q", callMethods(caller.calls[calls:]))
	}
}

func TestAuthCompletedWithoutTransactionCannotCloseWaitingLogin(t *testing.T) {
	t.Parallel()
	m, caller, _ := firstRunPicker(t)
	m, _ = startWaitingLogin(t, m, "tx-1", "https://auth.example.test/first")
	m = cancelWaitingLogin(t, m)
	m = manualLoginRetry(t, m)
	m, _ = startWaitingLogin(t, m, "tx-2", "https://auth.example.test/second")
	m.input.composer.SetValue("next draft")
	calls := len(caller.calls)
	m = sendAuthCompleted(t, m, `{"target":{"kind":"provider","id":"chatgpt"},"provider":"chatgpt","state":"succeeded","success":true}`)
	requireWaitingLogin(t, m, "tx-2", "https://auth.example.test/second", "next draft")
	if strings.Contains(m.notice, "Signed in") || len(caller.calls) != calls {
		t.Fatalf("uncorrelated completion was acknowledged: %q, calls %q", m.notice, callMethods(caller.calls[calls:]))
	}
}
