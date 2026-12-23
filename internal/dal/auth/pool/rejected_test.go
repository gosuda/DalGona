package pool_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/auth/oauth"
	"github.com/gosuda/dalgona/internal/dal/auth/pool"
)

func liveGrant(access, expires string) auth.Credential {
	return auth.Credential{Type: "oauth", Access: access, Refresh: "grant-1", Expires: expires, AccountID: "acct-1"}
}

type rejection struct {
	pool  *pool.Pool
	store *auth.Store
	calls *atomic.Int32
	seen  auth.Credential
}

func rejectingPool(t *testing.T, reply string) rejection {
	t.Helper()
	home := t.TempDir()
	store := loadPoolStore(t, home)
	mustAddSlot(t, store, "xai", liveGrant("rejected", time.Now().Add(time.Hour).UTC().Format(time.RFC3339)))
	calls := &atomic.Int32{}
	p := pool.New(pool.Options{Store: store, Refresh: func(context.Context, oauth.Provider, string) (oauth.Token, error) {
		calls.Add(1)
		return oauth.Token{Access: reply, Refresh: "grant-2", Expires: time.Now().Add(time.Hour)}, nil
	}})
	return rejection{pool: p, store: store, calls: calls, seen: onlySlot(t, home)}
}

func TestPoolConcurrentRejectionsRefreshOnceWhenTheAccessRepeats(t *testing.T) {
	fixture := rejectingPool(t, "rejected")

	var callers sync.WaitGroup
	for range 4 {
		callers.Go(func() {
			if got, err := fixture.pool.RefreshRejected(t.Context(), "xai", fixture.seen); err != nil || got.Access != "rejected" {
				t.Errorf("caller = %q, err = %v", got.Access, err)
			}
		})
	}
	callers.Wait()

	if fixture.calls.Load() != 1 {
		t.Fatalf("refreshes = %d, want 1", fixture.calls.Load())
	}
}

func TestPoolRejectionRefreshesAnExpiredReplacement(t *testing.T) {
	fixture := rejectingPool(t, "fresh-access")
	mustAddSlot(t, fixture.store, "xai", liveGrant("replaced", "2020-01-01T00:00:00Z"))

	got, err := fixture.pool.RefreshRejected(t.Context(), "xai", fixture.seen)

	if err != nil || got.Access != "fresh-access" || fixture.calls.Load() != 1 {
		t.Fatalf("got = %q, err = %v, refreshes = %d", got.Access, err, fixture.calls.Load())
	}
}
