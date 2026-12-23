package app

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/auth/oauth"
	"github.com/gosuda/dalgona/internal/dal/config"
)

type arrivalContext struct {
	context.Context
	arrive func()
}

func (c arrivalContext) Err() error {
	c.arrive()
	return c.Context.Err()
}

type heldRefresh struct {
	creds     *credentials
	entered   chan struct{}
	enter     func()
	open      func()
	refreshes atomic.Int32
}

func newHeldRefresh(t *testing.T, reply string) *heldRefresh {
	t.Helper()
	clearProviderKeys(t)
	entered, release := make(chan struct{}), make(chan struct{})
	held := &heldRefresh{
		entered: entered,
		enter:   sync.OnceFunc(func() { close(entered) }),
		open:    sync.OnceFunc(func() { close(release) }),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, _ *http.Request) {
		held.refreshes.Add(1)
		held.enter()
		<-release
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, reply)
	})
	mux.HandleFunc("GET /usage", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{}`) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	store := loadStore(t, t.TempDir())
	expired := auth.Credential{Type: "oauth", Access: "stale", Refresh: "grant", Expires: "2020-01-01T00:00:00Z", Account: "acct"}
	if err := store.SetCredential("chatgpt", expired); err != nil {
		t.Fatal(err)
	}
	held.creds = newCredentials(store, config.ProductDalgona, nil, func(id string) (oauth.Provider, bool) {
		p, ok := oauth.ProviderByID(id)
		p.TokenURL = srv.URL + "/token"
		return p, ok
	})
	t.Cleanup(held.creds.close)
	held.creds.quotas = auth.NewQuotaFetcher(auth.QuotaOptions{
		Store:     store,
		Refresh:   held.creds.refreshQuotaCredential,
		Endpoints: map[string]string{"chatgpt": srv.URL + "/usage"},
	})
	return held
}

func (h *heldRefresh) fetchQuotaDuringRefresh(t *testing.T) {
	var callers sync.WaitGroup
	defer callers.Wait()
	defer h.open()
	callers.Go(func() {
		defer h.enter()
		if _, err := h.creds.ensureFreshPrimary(t.Context(), "chatgpt"); err != nil {
			t.Error(err)
		}
	})
	<-h.entered
	waiting := make(chan struct{})
	arrive := sync.OnceFunc(func() { close(waiting) })
	callers.Go(func() {
		defer arrive()
		h.creds.quotas.FetchAll(arrivalContext{Context: t.Context(), arrive: arrive}, []string{"chatgpt"}, true)
	})
	<-waiting
}

func TestQuotaFetchAskedDuringARefreshUsesItsIssuedToken(t *testing.T) {
	expired := "e30." + base64.RawURLEncoding.EncodeToString([]byte(`{"exp":946684800}`)) + ".sig"
	cases := map[string]struct {
		reply     string
		refreshes int32
	}{
		"which lives 30 seconds": {reply: `{"access_token":"fresh","refresh_token":"next","expires_in":30}`, refreshes: 1},
		"which has expired":      {reply: `{"access_token":"` + expired + `","refresh_token":"next"}`, refreshes: 2},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			held := newHeldRefresh(t, tc.reply)
			held.fetchQuotaDuringRefresh(t)
			if got := held.refreshes.Load(); got != tc.refreshes {
				t.Fatalf("refreshes = %d, want %d", got, tc.refreshes)
			}
		})
	}
}
