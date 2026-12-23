package pool_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/auth/oauth"
	"github.com/gosuda/dalgona/internal/dal/auth/pool"
)

var errTokenEndpoint = errors.New("token endpoint returned HTTP 503")

func ensureSlot(ctx context.Context, p *pool.Pool) error {
	_, err := p.EnsureFresh(ctx, "xai", 0)
	return err
}

func refreshRefused(ctx context.Context, p *pool.Pool, seen auth.Credential) error {
	_, err := p.RefreshRejected(ctx, "xai", seen)
	return err
}

func failedLookups(t *testing.T, ask func(context.Context) error, entered <-chan struct{}, arrived *sync.WaitGroup, waiters int) []error {
	t.Helper()
	errs := make([]error, waiters+1)
	var callers sync.WaitGroup
	callers.Go(func() { errs[0] = ask(t.Context()) })
	<-entered
	for index := range waiters {
		arrive := sync.OnceFunc(arrived.Done)
		callers.Go(func() {
			defer arrive()
			errs[index+1] = ask(arrivalContext{Context: t.Context(), arrive: arrive})
		})
	}
	callers.Wait()
	return errs
}

type failedRefresh struct {
	rejected bool
	reply    func() (oauth.Token, error)
	grant    string
}

func requireOldTokenWith(t *testing.T, home, grant string) {
	t.Helper()
	slot := onlySlot(t, home)
	if slot.Access != "stale-access" || slot.Refresh != grant || slot.Rotation != 0 {
		t.Fatalf("slot = %q %q rotation %d, want the old token with %q", slot.Access, slot.Refresh, slot.Rotation, grant)
	}
}

func checkSharedFailure(t *testing.T, tc failedRefresh) {
	t.Helper()
	const waiters = 4
	home := t.TempDir()
	store := loadPoolStore(t, home)
	mustAddSlot(t, store, "xai", expiredGrant("acct-1"))
	entered, enter := signal()
	var arrived sync.WaitGroup
	arrived.Add(waiters)
	var calls atomic.Int32
	var presented atomic.Value
	p := pool.New(pool.Options{Store: store, Refresh: func(_ context.Context, _ oauth.Provider, grant string) (oauth.Token, error) {
		presented.Store(grant)
		if calls.Add(1) == 1 {
			enter()
			arrived.Wait()
		}
		return tc.reply()
	}})
	seen := onlySlot(t, home)
	ask := func(ctx context.Context) error {
		if tc.rejected {
			return refreshRefused(ctx, p, seen)
		}
		return ensureSlot(ctx, p)
	}

	for index, err := range failedLookups(t, ask, entered, &arrived, waiters) {
		if err == nil {
			t.Errorf("caller %d got no error", index)
		}
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("refreshes = %d, want 1", got)
	}
	requireOldTokenWith(t, home, tc.grant)
	if err := ask(t.Context()); err == nil || calls.Load() != 2 || presented.Load() != tc.grant {
		t.Fatalf("later caller: err = %v, refreshes = %d, grant = %v", err, calls.Load(), presented.Load())
	}
}

func TestPoolWaitersShareOneFailedRefresh(t *testing.T) {
	refused := func() (oauth.Token, error) { return oauth.Token{}, errTokenEndpoint }
	expired := func() (oauth.Token, error) { return rotatedReply("", -time.Second), nil }
	cases := map[string]failedRefresh{
		"proactive refresh that fails":    {reply: refused, grant: "grant-1"},
		"rejected token refresh fails":    {rejected: true, reply: refused, grant: "grant-1"},
		"proactive reply already expired": {reply: expired, grant: "grant-2"},
		"rejected reply already expired":  {rejected: true, reply: expired, grant: "grant-2"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) { checkSharedFailure(t, tc) })
	}
}

func TestPoolExchangeOutlivesTheCallerThatStartedIt(t *testing.T) {
	store := loadPoolStore(t, t.TempDir())
	mustAddSlot(t, store, "xai", expiredGrant("acct-1"))
	leading, cancel := context.WithCancel(t.Context())
	defer cancel()
	entered, enter := signal()
	reached, reach := signal()
	returned, giveUp := signal()
	var calls atomic.Int32
	p := pool.New(pool.Options{Store: store, Refresh: func(ctx context.Context, _ oauth.Provider, _ string) (oauth.Token, error) {
		if _, bounded := ctx.Deadline(); !bounded {
			t.Error("the exchange has no time limit")
		}
		if calls.Add(1) == 1 {
			enter()
			<-reached
			cancel()
			select {
			case <-returned:
			case <-ctx.Done():
				return oauth.Token{}, ctx.Err()
			}
		}
		return rotatedReply("", time.Hour), nil
	}})

	var leader sync.WaitGroup
	leader.Go(func() {
		defer giveUp()
		if _, err := p.EnsureFresh(leading, "xai", 0); !errors.Is(err, context.Canceled) {
			t.Errorf("leader: %v", err)
		}
	})
	<-entered
	got, err := p.EnsureFresh(arrivalContext{Context: t.Context(), arrive: reach}, "xai", 0)
	leader.Wait()

	if err != nil || got.Access != "fresh-access" || calls.Load() != 1 {
		t.Fatalf("waiter = %q, err = %v, refreshes = %d", got.Access, err, calls.Load())
	}
}

func TestACancelledCallerStillSavesTheRotatedGrant(t *testing.T) {
	store := loadPoolStore(t, t.TempDir())
	mustAddSlot(t, store, "xai", expiredGrant("acct-1"))
	leading, cancel := context.WithCancel(t.Context())
	defer cancel()
	returned, giveUp := signal()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		cancel()
		<-returned
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"fresh-access","refresh_token":"grant-2","expires_in":3600}`)
	}))
	t.Cleanup(server.Close)
	defer giveUp()
	p := pool.New(pool.Options{Store: store, Lookup: func(string) (oauth.Provider, bool) {
		return oauth.Provider{ID: "test", TokenURL: server.URL}, true
	}})

	_, err := p.EnsureFresh(leading, "xai", 0)
	giveUp()
	slots, readErr := store.StoredSlots(t.Context(), "xai")

	if !errors.Is(err, context.Canceled) || readErr != nil || slots[0].Refresh != "grant-2" {
		t.Fatalf("caller = %v, stored grant = %q, %v", err, slots[0].Refresh, readErr)
	}
}

func TestCloseWaitsForARefreshItsCallerLeft(t *testing.T) {
	home := t.TempDir()
	stale := expiredGrant("acct-1")
	stale.Expires = "1999-01-01T00:00:00Z"
	synctest.Test(t, func(t *testing.T) {
		store := loadPoolStore(t, home)
		mustAddSlot(t, store, "xai", stale)
		leading, cancel := context.WithCancel(t.Context())
		defer cancel()
		release := make(chan struct{})
		p := pool.New(pool.Options{Store: store, Refresh: func(context.Context, oauth.Provider, string) (oauth.Token, error) {
			cancel()
			<-release
			return rotatedReply("", time.Hour), nil
		}})
		if _, err := p.EnsureFresh(leading, "xai", 0); !errors.Is(err, context.Canceled) {
			t.Errorf("caller: %v", err)
		}
		var closed atomic.Bool
		go func() {
			p.Close()
			closed.Store(true)
		}()
		synctest.Wait()
		early := closed.Load()
		close(release)
		synctest.Wait()

		if slot := onlySlot(t, home); early || !closed.Load() || slot.Refresh != "grant-2" {
			t.Fatalf("closed early = %v, closed = %v, saved grant = %q", early, closed.Load(), slot.Refresh)
		}
		if _, err := p.RefreshRejected(t.Context(), "xai", onlySlot(t, home)); err == nil {
			t.Fatal("a closed pool started a refresh")
		}
	})
}

func TestALongAuthLockWaitDoesNotShortenTheTokenRequest(t *testing.T) {
	home := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		store := loadPoolStore(t, home)
		stale := expiredGrant("acct-1")
		stale.Expires = "1999-01-01T00:00:00Z"
		mustAddSlot(t, store, "xai", stale)
		unlock, err := auth.LockHome(home)
		if err != nil {
			t.Fatal(err)
		}
		var left time.Duration
		p := pool.New(pool.Options{Store: store, Refresh: func(ctx context.Context, _ oauth.Provider, _ string) (oauth.Token, error) {
			if deadline, ok := ctx.Deadline(); ok {
				left = time.Until(deadline)
			}
			return rotatedReply("", time.Hour), nil
		}})
		var caller sync.WaitGroup
		caller.Go(func() {
			if _, err := p.EnsureFresh(t.Context(), "xai", 0); err != nil {
				t.Errorf("caller: %v", err)
			}
		})
		time.Sleep(20 * time.Second)
		if err := unlock(); err != nil {
			t.Error(err)
		}
		caller.Wait()
		if left != 30*time.Second {
			t.Fatalf("time left for the token request = %v, want 30s", left)
		}
	})
}

func TestCloseDoesNotWaitForeverForAnAuthLockAnotherProcessHolds(t *testing.T) {
	home := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		store := loadPoolStore(t, home)
		stale := expiredGrant("acct-1")
		stale.Expires = "1999-01-01T00:00:00Z"
		mustAddSlot(t, store, "xai", stale)
		unlock, err := auth.LockHome(home)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if unlockErr := unlock(); unlockErr != nil {
				t.Error(unlockErr)
			}
		}()
		p := pool.New(pool.Options{Store: store, Refresh: func(context.Context, oauth.Provider, string) (oauth.Token, error) {
			return rotatedReply("", time.Hour), nil
		}})
		leading, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if _, err := p.EnsureFresh(leading, "xai", 0); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("caller: %v", err)
		}
		var closed atomic.Bool
		go func() {
			p.Close()
			closed.Store(true)
		}()
		time.Sleep(time.Minute)
		synctest.Wait()
		if !closed.Load() {
			t.Fatal("close is still waiting for the auth lock")
		}
	})
}

func requireLoginAgain(t *testing.T, step string, err error) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "log in again") {
		t.Fatalf("%s = %v, want the login instruction", step, err)
	}
}

func clearXAIKeys(t *testing.T) {
	t.Helper()
	t.Setenv("XAI_OAUTH_TOKEN", "")
	t.Setenv("XAI_API_KEY", "")
}

func TestARefusedGrantStaysRefusedUntilANewLogin(t *testing.T) {
	clearXAIKeys(t)
	store := loadPoolStore(t, t.TempDir())
	seeded := expiredGrant("acct-1")
	seeded.Expires = time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	mustAddSlot(t, store, "xai", seeded)
	var calls atomic.Int32
	var ahead atomic.Int64
	p := pool.New(pool.Options{
		Store: store,
		Now:   func() time.Time { return time.Now().Add(time.Duration(ahead.Load())) },
		Refresh: func(context.Context, oauth.Provider, string) (oauth.Token, error) {
			calls.Add(1)
			return oauth.Token{}, errors.New("oauth endpoint returned HTTP 400: invalid_grant")
		},
	})
	request := pool.ResolveRequest{Provider: "xai", Role: "smol"}
	lease, err := p.Resolve(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}

	_, err = p.Recover(t.Context(), pool.RecoverRequest{ResolveRequest: request, Current: lease, Status: http.StatusUnauthorized})
	requireLoginAgain(t, "recovery", err)
	_, err = p.Resolve(t.Context(), request)
	requireLoginAgain(t, "next route", err)
	ahead.Store(int64(2 * time.Minute))
	_, err = p.Resolve(t.Context(), request)
	requireLoginAgain(t, "route after two minutes", err)
	requireLoginAgain(t, "direct lookup", ensureSlot(t.Context(), p))
	_, err = p.RefreshRejected(t.Context(), "xai", lease.Credential)
	requireLoginAgain(t, "late rejection", err)
	if calls.Load() != 1 {
		t.Fatalf("token requests = %d, want 1", calls.Load())
	}

	login := auth.Credential{Type: "oauth", Access: "login-access", Refresh: "login-grant", AccountID: "acct-1"}
	if saveErr := store.SetCredential("xai", login); saveErr != nil {
		t.Fatal(saveErr)
	}
	lease, err = p.Resolve(t.Context(), request)
	if err != nil || lease.Bearer != "login-access" {
		t.Fatalf("after login = %q, %v", lease.Bearer, err)
	}
}

func TestACancelledRouterCallerDoesNotBlockTheSlot(t *testing.T) {
	clearXAIKeys(t)
	store := loadPoolStore(t, t.TempDir())
	mustAddSlot(t, store, "xai", expiredGrant("acct-1"))
	leading, cancel := context.WithCancel(t.Context())
	defer cancel()
	returned, giveUp := signal()
	var calls atomic.Int32
	p := pool.New(pool.Options{Store: store, Refresh: func(ctx context.Context, _ oauth.Provider, _ string) (oauth.Token, error) {
		if calls.Add(1) == 1 {
			cancel()
			select {
			case <-returned:
			case <-ctx.Done():
			}
			return oauth.Token{}, errTokenEndpoint
		}
		return rotatedReply("", time.Hour), nil
	}})
	request := pool.ResolveRequest{Provider: "xai"}

	if _, err := p.Resolve(leading, request); err == nil {
		t.Fatal("the cancelled caller got a lease")
	}
	giveUp()
	if _, err := p.Summaries(t.Context(), "xai", ""); err != nil {
		t.Fatal(err)
	}
	lease, err := p.Resolve(t.Context(), request)

	if err != nil || lease.Bearer != "fresh-access" || calls.Load() != 2 {
		t.Fatalf("next caller = %q, err = %v, refreshes = %d", lease.Bearer, err, calls.Load())
	}
}

func TestALaterLookupOfARequestTriesAgain(t *testing.T) {
	store := loadPoolStore(t, t.TempDir())
	mustAddSlot(t, store, "xai", expiredGrant("acct-1"))
	var calls atomic.Int32
	p := pool.New(pool.Options{Store: store, Refresh: func(context.Context, oauth.Provider, string) (oauth.Token, error) {
		calls.Add(1)
		return oauth.Token{}, errTokenEndpoint
	}})
	asked := p.Asked(t.Context())

	first, second := ensureSlot(asked, p), ensureSlot(asked, p)

	if first == nil || second == nil || calls.Load() != 2 {
		t.Fatalf("lookups = %v, %v, refreshes = %d, want 2", first, second, calls.Load())
	}
}

func TestAWaiterWithANewLoginDoesNotInheritAFailure(t *testing.T) {
	home, elsewhere := t.TempDir(), t.TempDir()
	store := loadPoolStore(t, home)
	mustAddSlot(t, store, "xai", expiredGrant("acct-1"))
	login := expiredGrant("acct-1")
	login.Refresh = "login-grant"
	mustAddSlot(t, loadPoolStore(t, elsewhere), "xai", login)
	replacement, err := os.ReadFile(filepath.Join(elsewhere, "auth.json"))
	if err != nil {
		t.Fatal(err)
	}
	entered, enter := signal()
	reached, reach := signal()
	var calls atomic.Int32
	var presented atomic.Value
	p := pool.New(pool.Options{Store: store, Refresh: func(_ context.Context, _ oauth.Provider, grant string) (oauth.Token, error) {
		presented.Store(grant)
		if calls.Add(1) == 1 {
			enter()
			<-reached
			if writeErr := os.WriteFile(filepath.Join(home, "auth.json"), replacement, 0o600); writeErr != nil {
				t.Error(writeErr)
			}
			return oauth.Token{}, errTokenEndpoint
		}
		return rotatedReply("", time.Hour), nil
	}})

	var leader sync.WaitGroup
	leader.Go(func() {
		if ensureSlot(t.Context(), p) == nil {
			t.Error("the leader got no error")
		}
	})
	<-entered
	got, err := p.EnsureFresh(arrivalContext{Context: t.Context(), arrive: reach}, "xai", 0)
	leader.Wait()

	if err != nil || got.Access != "fresh-access" || presented.Load() != "login-grant" {
		t.Fatalf("waiter = %q, err = %v, grant = %v", got.Access, err, presented.Load())
	}
}

func TestPoolKeepsTheNewestGrantAfterTwoFailedSaves(t *testing.T) {
	home, writable := readOnlyHome(t)
	store := loadPoolStore(t, home)
	mustAddSlot(t, store, "xai", expiredGrant("acct-1"))
	var calls atomic.Int32
	p := pool.New(pool.Options{Store: store, Refresh: func(context.Context, oauth.Provider, string) (oauth.Token, error) {
		number := calls.Add(1)
		writable(0o500)
		return oauth.Token{Access: fmt.Sprintf("access-%d", number), Refresh: fmt.Sprintf("grant-%d", number+1), Expires: time.Now().Add(30 * time.Second)}, nil
	}})

	first := ensureSlot(t.Context(), p)
	held, err := store.StoredSlots(t.Context(), "xai")
	if err != nil {
		t.Fatal(err)
	}
	_, second := p.RefreshRejected(t.Context(), "xai", held[0])
	writable(0o700)
	if err := store.SetAPIKey("openai", "test-key"); err != nil {
		t.Fatal(err)
	}

	if slot := onlySlot(t, home); first == nil || second == nil || slot.Refresh != "grant-3" {
		t.Fatalf("saves = %v, %v, saved grant = %q, want grant-3", first, second, slot.Refresh)
	}
}

type unsavedCase struct {
	change func(*testing.T, *auth.Store)
	grant  string
	access string
}

func readOnlyHome(t *testing.T) (string, func(os.FileMode)) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("a read-only directory does not stop this user from saving")
	}
	home := t.TempDir()
	writable := func(mode os.FileMode) {
		if err := os.Chmod(home, mode); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { writable(0o700) })
	return home, writable
}

func checkUnsavedGrant(t *testing.T, tc unsavedCase) {
	t.Helper()
	home, writable := readOnlyHome(t)
	store := loadPoolStore(t, home)
	mustAddSlot(t, store, "xai", expiredGrant("acct-1"))
	var calls atomic.Int32
	p := pool.New(pool.Options{Store: store, Refresh: func(context.Context, oauth.Provider, string) (oauth.Token, error) {
		calls.Add(1)
		writable(0o500)
		return rotatedReply("", time.Hour), nil
	}})

	if _, err := p.EnsureFresh(t.Context(), "xai", 0); err == nil {
		t.Fatal("the failed save was not reported")
	}
	requireFresh(t.Context(), t, p)
	if calls.Load() != 1 {
		t.Fatalf("refreshes = %d, want 1", calls.Load())
	}

	writable(0o700)
	tc.change(t, store)
	got, err := p.EnsureFresh(t.Context(), "xai", 0)
	if err != nil || got.Access != tc.access {
		t.Fatalf("after the change = %q, %v", got.Access, err)
	}
	if slot := onlySlot(t, home); slot.Refresh != tc.grant || slot.Access != tc.access {
		t.Fatalf("saved = %q %q, want %q %q", slot.Access, slot.Refresh, tc.access, tc.grant)
	}
}

func TestPoolKeepsAGrantItCouldNotSave(t *testing.T) {
	relogin := auth.Credential{Type: "oauth", Access: "login-access", Refresh: "login-grant", AccountID: "acct-1"}
	cases := map[string]unsavedCase{
		"the next change saves it": {
			change: func(t *testing.T, store *auth.Store) {
				if err := store.SetAPIKey("openai", "test-key"); err != nil {
					t.Fatal(err)
				}
			},
			grant: "grant-2", access: "fresh-access",
		},
		"a login elsewhere replaces it": {
			change: func(t *testing.T, store *auth.Store) {
				if err := loadPoolStore(t, store.Dir()).SetCredential("xai", relogin); err != nil {
					t.Fatal(err)
				}
			},
			grant: "login-grant", access: "login-access",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) { checkUnsavedGrant(t, tc) })
	}
}
