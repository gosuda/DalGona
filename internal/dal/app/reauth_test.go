package app

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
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

type grantServer struct {
	refreshes atomic.Int32
	requests  atomic.Int32
	rejected  atomic.Value
	lifetime  string
	refusal   string
	onRefresh func()
}

func (g *grantServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/token") {
		count := g.refreshes.Add(1)
		g.onRefresh()
		w.Header().Set("Content-Type", "application/json")
		if g.refusal != "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, g.refusal)
			return
		}
		_, _ = io.WriteString(w, `{"access_token":"fresh-`+strconv.Itoa(int(count))+`","refresh_token":"grant"`+g.lifetime+`}`)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/userinfo") {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{}`)
		return
	}
	g.requests.Add(1)
	if rejected := g.rejected.Load().(string); strings.HasPrefix(r.Header.Get("Authorization"), rejected) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"message":"token rejected"}}`)
		return
	}
	writeOverflowTextSSE(w, "ok")
}

type onlyHost struct {
	t    *testing.T
	host string
	next http.RoundTripper
}

func (o onlyHost) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host == o.host {
		return o.next.RoundTrip(req)
	}
	o.t.Errorf("the test contacted %s", req.URL.Host)
	if req.Body != nil {
		_ = req.Body.Close()
	}
	return nil, errors.New("host refused by the test")
}

func newGrantHost(t *testing.T, grants *grantServer, expires string) (*credentials, config.Config) {
	t.Helper()
	clearProviderKeys(t)
	t.Setenv("XAI_OAUTH_TOKEN", "")
	grants.rejected.Store("none")
	if grants.onRefresh == nil {
		grants.onRefresh = func() {}
	}
	srv := httptest.NewServer(grants)
	t.Cleanup(srv.Close)
	restoreDefaultTransport(t)
	http.DefaultTransport = onlyHost{t: t, host: srv.Listener.Addr().String(), next: http.DefaultTransport}
	store := loadStore(t, t.TempDir())
	seeded := auth.Credential{Type: "oauth", Access: "seeded", Refresh: "grant", Expires: expires, AccountID: "acct"}
	if err := store.SetCredential("xai", seeded); err != nil {
		t.Fatal(err)
	}
	creds := newCredentials(store, config.ProductDal, nil, func(id string) (oauth.Provider, bool) {
		p, ok := oauth.ProviderByID(id)
		base := srv.URL + "/" + t.Name()
		p.TokenURL, p.UserInfoURL, p.RefreshURL, p.IssuerURL = base+"/token", base+"/userinfo", "", ""
		return p, ok
	})
	t.Cleanup(creds.close)
	creds.baseURLs = map[string]string{"xai": srv.URL + "/v1"}
	return creds, config.Config{Home: storeHome(store), StreamStartTimeout: time.Minute, StreamIdleTimeout: time.Minute}
}

func askXAI(t *testing.T, ctx context.Context, registry *model.Registry) string {
	stream, err := registry.Stream(ctx, "xai", model.Request{Model: "grok-4", Messages: []model.Message{{Role: "user", Text: "hi"}}})
	if err != nil {
		t.Errorf("open stream: %v", err)
		return ""
	}
	var text strings.Builder
	for event := range stream.Events() {
		switch got := event.(type) {
		case model.TextDelta:
			text.WriteString(got.Text)
		case model.Error:
			text.WriteString("status " + strconv.Itoa(got.Status))
		}
	}
	return text.String()
}

type routeBuild func(*credentials, config.Config) (*model.Registry, error)

func liveRoute(creds *credentials, cfg config.Config) (*model.Registry, error) {
	return creds.registryLive(func() config.Config { return cfg }, nil)
}

func plainRoute(creds *credentials, cfg config.Config) (*model.Registry, error) {
	return creds.registry(cfg, nil)
}

type exchange struct {
	text      string
	refreshes int32
	requests  int32
}

func requireExchange(t *testing.T, registry *model.Registry, grants *grantServer, want exchange) {
	t.Helper()
	refreshes, requests := grants.refreshes.Load(), grants.requests.Load()
	got := exchange{text: askXAI(t, t.Context(), registry)}
	got.refreshes, got.requests = grants.refreshes.Load()-refreshes, grants.requests.Load()-requests
	if got != want {
		t.Fatalf("exchange = %+v, want %+v", got, want)
	}
}

func checkRejectedToken(t *testing.T, build routeBuild, expires string) {
	grants := &grantServer{}
	creds, cfg := newGrantHost(t, grants, expires)
	registry, err := build(creds, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := askXAI(t, t.Context(), registry); got != "ok" {
		t.Fatalf("first request = %q", got)
	}
	token, err := creds.ensureFreshPrimary(t.Context(), "xai")
	if err != nil {
		t.Fatal(err)
	}

	grants.rejected.Store("Bearer " + token.Access)
	requireExchange(t, registry, grants, exchange{text: "ok", refreshes: 1, requests: 2})
	grants.rejected.Store("Bearer ")
	requireExchange(t, registry, grants, exchange{text: "status 401", refreshes: 1, requests: 2})
}

func TestDirectRouteRefreshesOnceAfterUnauthorized(t *testing.T) {
	future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	cases := map[string]struct {
		build   routeBuild
		expires string
	}{
		"saved without expiry, live route":  {build: liveRoute},
		"saved without expiry, plain route": {build: plainRoute},
		"reply without expiry, live route":  {build: liveRoute, expires: "2020-01-01T00:00:00Z"},
		"expiry still ahead, live route":    {build: liveRoute, expires: future},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) { checkRejectedToken(t, tc.build, tc.expires) })
	}
}

func TestRequestsAskedDuringARefreshShareItsShortLivedToken(t *testing.T) {
	const followers = 5
	entered, release := make(chan struct{}), make(chan struct{})
	enter, open := sync.OnceFunc(func() { close(entered) }), sync.OnceFunc(func() { close(release) })
	var armed atomic.Bool
	var arrived atomic.Int32
	grants := &grantServer{lifetime: `,"expires_in":30`, onRefresh: func() { enter(); <-release }}
	creds, cfg := newGrantHost(t, grants, "2020-01-01T00:00:00Z")
	registry, err := creds.registryLive(func() config.Config {
		if armed.Load() && arrived.Add(1) == followers {
			open()
		}
		return cfg
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	var callers sync.WaitGroup
	defer callers.Wait()
	defer open()
	ask := func() {
		defer enter()
		if got := askXAI(t, t.Context(), registry); got != "ok" {
			t.Errorf("caller = %q", got)
		}
	}
	callers.Go(ask)
	<-entered
	armed.Store(true)
	for range followers {
		callers.Go(ask)
	}
	callers.Wait()
	if got := grants.refreshes.Load(); got != 1 {
		t.Fatalf("refreshes = %d, want 1", got)
	}
}
