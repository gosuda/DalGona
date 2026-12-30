package app

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/auth/oauth"
	"github.com/gosuda/dalgona/internal/dal/config"
	model "github.com/gosuda/dalgona/llm"
)

const expiredAt = "2020-01-01T00:00:00Z"

func TestDeclarativeProviderWithoutItsVariableRefreshesTheStoredToken(t *testing.T) {
	grants := &grantServer{}
	creds, cfg := newGrantHost(t, grants, expiredAt)
	t.Setenv("DECLARED_XAI_KEY", "")
	cfg.Providers = map[string]config.ProviderSpec{
		"xai": {Wire: config.WireOpenAIResponses, BaseURL: creds.baseURLs["xai"], APIKeyEnv: "DECLARED_XAI_KEY"},
	}
	grants.rejected.Store("Bearer seeded")
	registry, err := liveRoute(creds, cfg)
	if err != nil {
		t.Fatal(err)
	}

	requireExchange(t, registry, grants, exchange{text: "ok", refreshes: 1, requests: 1})
}

func TestPlainRouteCallersShareTheRefreshTheyWaitedFor(t *testing.T) {
	const followers = 5
	entered, release := make(chan struct{}), make(chan struct{})
	enter, open := sync.OnceFunc(func() { close(entered) }), sync.OnceFunc(func() { close(release) })
	var arrived atomic.Int32
	grants := &grantServer{lifetime: `,"expires_in":30`, onRefresh: func() { enter(); <-release }}
	creds, cfg := newGrantHost(t, grants, expiredAt)
	registry, err := plainRoute(creds, cfg)
	if err != nil {
		t.Fatal(err)
	}

	var callers sync.WaitGroup
	defer callers.Wait()
	defer open()
	callers.Go(func() {
		defer enter()
		if got := askXAI(t, t.Context(), registry); got != "ok" {
			t.Errorf("leader = %q", got)
		}
	})
	<-entered
	for range followers {
		arrive := sync.OnceFunc(func() {
			if arrived.Add(1) == followers {
				open()
			}
		})
		callers.Go(func() {
			defer arrive()
			if got := askXAI(t, arrivalContext{Context: t.Context(), arrive: arrive}, registry); got != "ok" {
				t.Errorf("follower = %q", got)
			}
		})
	}
	callers.Wait()
	if got := grants.refreshes.Load(); got != 1 {
		t.Fatalf("refreshes = %d, want 1", got)
	}
}

func failureText(t *testing.T, registry *model.Registry) string {
	t.Helper()
	stream, err := registry.Stream(t.Context(), "xai", model.Request{Model: "grok-4", Messages: []model.Message{{Role: "user", Text: "hi"}}})
	if err != nil {
		return err.Error()
	}
	var failure string
	for event := range stream.Events() {
		if got, ok := event.(model.Error); ok {
			failure = got.Err.Error()
		}
	}
	return failure
}

func checkRevokedGrant(t *testing.T, expires string, rejectedRequests int32) {
	t.Helper()
	grants := &grantServer{refusal: `{"error":"invalid_grant"}`}
	creds, cfg := newGrantHost(t, grants, expires)
	grants.rejected.Store("Bearer seeded")
	registry, err := liveRoute(creds, cfg)
	if err != nil {
		t.Fatal(err)
	}

	for attempt := range 2 {
		got := failureText(t, registry)
		if !strings.Contains(got, "log in again") || !strings.Contains(got, "login xai") {
			t.Fatalf("attempt %d = %q, want the login instruction", attempt, got)
		}
	}
	if refreshes, requests := grants.refreshes.Load(), grants.requests.Load(); refreshes != 1 || requests != rejectedRequests {
		t.Fatalf("refreshes = %d, requests = %d, want 1 and %d", refreshes, requests, rejectedRequests)
	}
	relogin := auth.Credential{Type: "oauth", Access: "relogin", Refresh: "grant-2", AccountID: "acct"}
	if err := creds.store.SetCredential("xai", relogin); err != nil {
		t.Fatal(err)
	}
	if got := askXAI(t, t.Context(), registry); got != "ok" {
		t.Fatalf("after login = %q", got)
	}
}

func TestDirectRouteAsksForALoginAfterARevokedGrant(t *testing.T) {
	future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	t.Run("the model endpoint rejects the token", func(t *testing.T) { checkRevokedGrant(t, future, 1) })
	t.Run("the stored token has expired", func(t *testing.T) { checkRevokedGrant(t, expiredAt, 0) })
}

type rerouted struct {
	t        *testing.T
	from, to string
	next     http.RoundTripper
}

func (r rerouted) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host == r.from {
		req = req.Clone(req.Context())
		req.URL.Scheme, req.URL.Host, req.Host = "http", r.to, ""
	}
	return onlyHost{t: r.t, host: r.to, next: r.next}.RoundTrip(req)
}

func serveOnly(t *testing.T, from string, handler http.Handler) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	restoreDefaultTransport(t)
	http.DefaultTransport = rerouted{t: t, from: from, to: server.Listener.Addr().String(), next: http.DefaultTransport}
	return server
}

type copilotHost struct {
	exchanges atomic.Int32
	rejected  atomic.Value
}

func (h *copilotHost) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/copilot_internal/v2/token":
		_, _ = fmt.Fprintf(w, `{"token":"cop-%d","expires_at":%d}`, h.exchanges.Add(1), time.Now().Add(time.Hour).Unix())
	case "/chat/completions":
		if r.Header.Get("Authorization") == h.rejected.Load().(string) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func copilotRoute(t *testing.T, host *copilotHost) *model.Registry {
	t.Helper()
	clearProviderKeys(t)
	host.rejected.Store("none")
	server := serveOnly(t, "api.github.com", host)
	store := loadStore(t, t.TempDir())
	if err := store.SetCredential("copilot", auth.Credential{Type: "oauth", Access: "fake-github-login"}); err != nil {
		t.Fatal(err)
	}
	creds := newCredentials(store, config.ProductDal, nil)
	t.Cleanup(creds.close)
	creds.baseURLs = map[string]string{"copilot": server.URL}
	cfg := config.Config{Home: storeHome(store), UsageReservePct: 10, StreamStartTimeout: time.Minute, StreamIdleTimeout: time.Minute}
	registry, err := liveRoute(creds, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return registry
}

func askCopilotAsSubagent(t *testing.T, registry *model.Registry) {
	ctx := WithFallbackContext(t.Context(), "session", "smol")
	stream, err := registry.Stream(ctx, "copilot", model.Request{Model: "gpt-4.1", Messages: []model.Message{{Role: "user", Text: "hi"}}})
	if err != nil {
		t.Error(err)
		return
	}
	for event := range stream.Events() {
		if got, ok := event.(model.Error); ok {
			t.Error(got.Err)
		}
	}
}

func TestRouterRouteSharesOneCopilotSession(t *testing.T) {
	host := &copilotHost{}
	registry := copilotRoute(t, host)
	askTogether := func() {
		var callers sync.WaitGroup
		for range 5 {
			callers.Go(func() { askCopilotAsSubagent(t, registry) })
		}
		callers.Wait()
	}

	askTogether()
	if got := host.exchanges.Load(); got != 1 {
		t.Fatalf("exchanges = %d, want 1", got)
	}
	host.rejected.Store("Bearer cop-1")
	askTogether()
	if got := host.exchanges.Load(); got != 2 {
		t.Fatalf("exchanges after one refusal = %d, want 2", got)
	}
}

func TestApprovalDeciderRefreshesOnceAfterUnauthorized(t *testing.T) {
	grants := &grantServer{}
	creds, cfg := newGrantHost(t, grants, "")
	grants.rejected.Store("Bearer seeded")
	provider, err := (&judges{creds: creds}).judgeProvider(cfg, "xai")
	if err != nil {
		t.Fatal(err)
	}
	stream, err := provider.Stream(t.Context(), model.Request{Model: "grok-4", Messages: []model.Message{{Role: "user", Text: "hi"}}})
	if err != nil {
		t.Fatal(err)
	}

	var text strings.Builder
	for event := range stream.Events() {
		if got, ok := event.(model.TextDelta); ok {
			text.WriteString(got.Text)
		}
	}

	if text.String() != "ok" || grants.refreshes.Load() != 1 || grants.requests.Load() != 2 {
		t.Fatalf("answer = %q, refreshes = %d, requests = %d, want ok, 1 and 2", text.String(), grants.refreshes.Load(), grants.requests.Load())
	}
}

func searchOnce(t *testing.T, creds *credentials, cfg config.Config) {
	registry, err := liveRoute(creds, cfg)
	if err != nil {
		t.Fatal(err)
	}
	provider, _ := registry.Provider("chatgpt")
	search, ok := provider.(model.WebSearcher)
	if !ok {
		t.Fatalf("provider %T does not search", provider)
	}
	_, _ = search.WebSearch(t.Context(), "gpt-5", "query")
}

func judgeOnce(t *testing.T, creds *credentials, cfg config.Config) {
	provider, err := (&judges{creds: creds}).judgeProvider(cfg, "chatgpt")
	if err != nil {
		t.Fatal(err)
	}
	stream, err := provider.Stream(t.Context(), model.Request{Model: "gpt-5", Messages: []model.Message{{Role: "user", Text: "hi"}}})
	if err != nil {
		t.Fatal(err)
	}
	for event := range stream.Events() {
		if got, ok := event.(model.Error); ok {
			t.Error(got.Err)
		}
	}
}

func checkOneTokenRequest(t *testing.T, use func(*testing.T, *credentials, config.Config)) {
	t.Helper()
	clearProviderKeys(t)
	var refreshes, requests atomic.Int32
	server := serveOnly(t, "", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/token") {
			refreshes.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"access_token":"fresh","refresh_token":"next","expires_in":30}`)
			return
		}
		requests.Add(1)
		writeOverflowTextSSE(w, "ok")
	}))
	store := loadStore(t, t.TempDir())
	expired := auth.Credential{Type: "oauth", Access: "stale", Refresh: "grant", Expires: expiredAt, AccountID: "acct"}
	if err := store.SetCredential("chatgpt", expired); err != nil {
		t.Fatal(err)
	}
	creds := newCredentials(store, config.ProductDal, nil, func(id string) (oauth.Provider, bool) {
		p, ok := oauth.ProviderByID(id)
		p.TokenURL = server.URL + "/token"
		return p, ok
	})
	t.Cleanup(creds.close)
	creds.baseURLs = map[string]string{"chatgpt": server.URL}

	use(t, creds, config.Config{Home: storeHome(store), StreamStartTimeout: time.Minute, StreamIdleTimeout: time.Minute})

	if refreshes.Load() != 1 || requests.Load() != 1 {
		t.Fatalf("token requests = %d, model requests = %d, want 1 and 1", refreshes.Load(), requests.Load())
	}
}

func TestChatGPTRoutesMakeOneTokenRequest(t *testing.T) {
	t.Run("web search", func(t *testing.T) { checkOneTokenRequest(t, searchOnce) })
	t.Run("approval decider", func(t *testing.T) { checkOneTokenRequest(t, judgeOnce) })
}

func TestARejectedAPIKeyIsNotRepeated(t *testing.T) {
	grants := &grantServer{}
	creds, cfg := newGrantHost(t, grants, "")
	if err := creds.store.SetCredential("xai", auth.Credential{Type: "api_key", Key: "test-key"}); err != nil {
		t.Fatal(err)
	}
	grants.rejected.Store("Bearer ")
	registry, err := liveRoute(creds, cfg)
	if err != nil {
		t.Fatal(err)
	}

	got := failureText(t, registry)

	if !strings.Contains(got, "token rejected") {
		t.Fatalf("failure = %q, want the answer of the model endpoint", got)
	}
	if refreshes, requests := grants.refreshes.Load(), grants.requests.Load(); refreshes != 0 || requests != 1 {
		t.Fatalf("refreshes = %d, requests = %d, want 0 and 1", refreshes, requests)
	}
}
