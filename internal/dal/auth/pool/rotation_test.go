package pool_test

import (
	"bufio"
	"context"
	"io"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/auth/oauth"
	"github.com/gosuda/dalgona/internal/dal/auth/pool"
)

const rotationChildHome = "DAL_ROTATION_CHILD_HOME"

func expiredGrant(account string) auth.Credential {
	return auth.Credential{
		Type: "oauth", Access: "stale-access", Refresh: "grant-1", Expires: "2020-01-01T00:00:00Z", AccountID: account,
	}
}

func rotatedReply(email string, lifetime time.Duration) oauth.Token {
	return oauth.Token{Access: "fresh-access", Refresh: "grant-2", Email: email, Expires: time.Now().Add(lifetime)}
}

func signal() (<-chan struct{}, func()) {
	raised := make(chan struct{})
	return raised, sync.OnceFunc(func() { close(raised) })
}

func announcingLookup(announce func()) func(string) (oauth.Provider, bool) {
	return func(id string) (oauth.Provider, bool) {
		announce()
		return oauth.ProviderByID(id)
	}
}

func onlySlot(t *testing.T, home string) auth.Credential {
	t.Helper()
	slots, err := loadPoolStore(t, home).StoredSlots(t.Context(), "xai")
	if err != nil || len(slots) != 1 {
		t.Fatalf("slots = %d, err = %v", len(slots), err)
	}
	return slots[0]
}

func leadRefresh(t *testing.T, leader *pool.Pool, wg *sync.WaitGroup, finished func()) {
	wg.Go(func() {
		defer finished()
		if _, err := leader.EnsureFresh(t.Context(), "xai", 0); err != nil {
			t.Errorf("leader: %v", err)
		}
	})
}

func TestPoolWaiterFindsSlotRotatedByAnotherStore(t *testing.T) {
	cases := map[string]struct {
		account string
		email   string
	}{
		"credential without account detail": {},
		"reply adds an email":               {account: "acct-1", email: "a@example.com"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			first, second := loadPoolStore(t, home), loadPoolStore(t, home)
			mustAddSlot(t, first, "xai", expiredGrant(tc.account))
			id := onlySlot(t, home).ID

			entered, enter := signal()
			reached, reach := signal()
			var calls atomic.Int32
			refresh := func(context.Context, oauth.Provider, string) (oauth.Token, error) {
				if calls.Add(1) == 1 {
					enter()
					<-reached
				}
				return rotatedReply(tc.email, time.Hour), nil
			}
			leader := pool.New(pool.Options{Store: first, Refresh: refresh})
			waiter := pool.New(pool.Options{Store: second, Refresh: refresh, Lookup: announcingLookup(reach)})

			var wg sync.WaitGroup
			leadRefresh(t, leader, &wg, enter)
			<-entered
			got, err := waiter.EnsureFresh(t.Context(), "xai", 0)
			reach()
			wg.Wait()

			if err != nil || got.Access != "fresh-access" || calls.Load() != 1 {
				t.Fatalf("waiter = %q, err = %v, refreshes = %d", got.Access, err, calls.Load())
			}
			if stored := onlySlot(t, home).ID; stored != id || got.ID != id {
				t.Fatalf("slot id %q became stored %q, waiter %q", id, stored, got.ID)
			}
		})
	}
}

type arrivalContext struct {
	context.Context
	arrive func()
}

func (c arrivalContext) Err() error {
	c.arrive()
	return c.Context.Err()
}

func TestPoolWaitersAcceptShortLivedGrant(t *testing.T) {
	t.Setenv("XAI_OAUTH_TOKEN", "")
	t.Setenv("XAI_API_KEY", "")
	home := t.TempDir()
	shared, other := loadPoolStore(t, home), loadPoolStore(t, home)
	mustAddSlot(t, shared, "xai", expiredGrant("acct-1"))

	entered, enter := signal()
	sameStore, arriveSame := signal()
	otherStore, arriveOther := signal()
	var calls atomic.Int32
	refresh := func(context.Context, oauth.Provider, string) (oauth.Token, error) {
		if calls.Add(1) == 1 {
			enter()
			<-sameStore
			<-otherStore
		}
		return rotatedReply("", 30*time.Second), nil
	}
	leader := pool.New(pool.Options{Store: shared, Refresh: refresh})
	remote := pool.New(pool.Options{Store: other, Refresh: refresh, Lookup: announcingLookup(arriveOther)})

	var wg sync.WaitGroup
	leadRefresh(t, leader, &wg, enter)
	<-entered
	wg.Go(func() {
		defer arriveSame()
		ctx := arrivalContext{Context: t.Context(), arrive: arriveSame}
		lease, err := leader.Resolve(ctx, pool.ResolveRequest{Provider: "xai"})
		if err != nil || lease.Bearer != "fresh-access" {
			t.Errorf("same store waiter = %q, err = %v", lease.Bearer, err)
		}
	})
	got, err := remote.EnsureFresh(t.Context(), "xai", 0)
	arriveOther()
	wg.Wait()

	if err != nil || got.Access != "fresh-access" || calls.Load() != 1 {
		t.Fatalf("other store waiter = %q, err = %v, refreshes = %d", got.Access, err, calls.Load())
	}
	if _, err := leader.EnsureFresh(t.Context(), "xai", 0); err != nil || calls.Load() != 2 {
		t.Fatalf("later caller: err = %v, refreshes = %d, want 2", err, calls.Load())
	}
}

func TestPoolWaiterInAnotherProcessUsesRotatedGrant(t *testing.T) {
	if home := os.Getenv(rotationChildHome); home != "" {
		waitAsChild(t, home)
		return
	}
	home := t.TempDir()
	store := loadPoolStore(t, home)
	mustAddSlot(t, store, "xai", expiredGrant(""))

	entered, enter := signal()
	reached, reach := signal()
	leader := pool.New(pool.Options{Store: store, Refresh: func(context.Context, oauth.Provider, string) (oauth.Token, error) {
		enter()
		<-reached
		return rotatedReply("", 30*time.Second), nil
	}})
	var wg sync.WaitGroup
	leadRefresh(t, leader, &wg, enter)
	defer wg.Wait()
	defer reach()
	<-entered

	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := exec.CommandContext(t.Context(), executable, "-test.run=^"+t.Name()+"$")
	child.Env = append(os.Environ(), rotationChildHome+"="+home)
	stdout, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(stdout)
	line, readErr := reader.ReadString('\n')
	reach()
	rest, drainErr := io.ReadAll(reader)
	if err := child.Wait(); err != nil || readErr != nil || drainErr != nil {
		t.Fatalf("child: %v, %v, %v\n%s%s", err, readErr, drainErr, line, rest)
	}
	if got := onlySlot(t, home).Rotation; got != 2 {
		t.Fatalf("rotation counter = %d, want 2", got)
	}
}

func waitAsChild(t *testing.T, home string) {
	reached, reach := signal()
	arrived, arrive := signal()
	firstDone, finishFirst := signal()
	var calls atomic.Int32
	child := pool.New(pool.Options{
		Store:  loadPoolStore(t, home),
		Lookup: announcingLookup(reach),
		Now:    func() time.Time { return time.Now().Add(-20 * time.Second) },
		Refresh: func(context.Context, oauth.Provider, string) (oauth.Token, error) {
			calls.Add(1)
			return rotatedReply("", 30*time.Second), nil
		},
	})
	var wg sync.WaitGroup
	wg.Go(func() {
		defer finishFirst()
		defer reach()
		requireFresh(t.Context(), t, child)
	})
	<-reached
	queued := arrivalContext{Context: t.Context(), arrive: sync.OnceFunc(func() {
		arrive()
		<-firstDone
	})}
	wg.Go(func() {
		defer arrive()
		requireFresh(queued, t, child)
	})
	<-arrived
	_, _ = os.Stdout.WriteString("waiting\n")
	wg.Wait()

	if calls.Load() != 0 {
		t.Errorf("waiting callers refreshed %d times", calls.Load())
	}
	requireFresh(t.Context(), t, child)
	if calls.Load() != 1 {
		t.Errorf("later caller refreshes = %d, want 1", calls.Load())
	}
}

func requireFresh(ctx context.Context, t *testing.T, waiter *pool.Pool) {
	t.Helper()
	got, err := waiter.EnsureFresh(ctx, "xai", 0)
	if err != nil || got.Access != "fresh-access" {
		t.Errorf("caller = %q, err = %v", got.Access, err)
	}
}

func TestPoolAskedCallerRefreshesAnUnusableRotation(t *testing.T) {
	cases := map[string]struct {
		lifetime time.Duration
		spoil    func(*testing.T, *auth.Store, auth.Credential)
	}{
		"the issued token has expired": {
			lifetime: 30 * time.Second,
			spoil: func(t *testing.T, store *auth.Store, slot auth.Credential) {
				slot.Expires = "2020-01-01T00:00:00Z"
				mustAddSlot(t, store, "xai", slot)
			},
		},
		"an older binary dropped the counter": {
			lifetime: 30 * time.Second,
			spoil: func(t *testing.T, store *auth.Store, slot auth.Credential) {
				slot.Rotation = 0
				mustAddSlot(t, store, "xai", slot)
			},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			store := loadPoolStore(t, home)
			mustAddSlot(t, store, "xai", expiredGrant("acct-1"))
			var calls atomic.Int32
			p := pool.New(pool.Options{Store: store, Refresh: func(context.Context, oauth.Provider, string) (oauth.Token, error) {
				calls.Add(1)
				return rotatedReply("", tc.lifetime), nil
			}})
			requireFresh(t.Context(), t, p)
			asked := p.Asked(t.Context())
			requireFresh(t.Context(), t, p)
			tc.spoil(t, store, onlySlot(t, home))

			requireFresh(asked, t, p)
			if calls.Load() != 3 || onlySlot(t, home).AccountID != "acct-1" {
				t.Fatalf("refreshes = %d, want 3 with the slot kept", calls.Load())
			}
		})
	}
}
