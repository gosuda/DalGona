package remote

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dalgona/sandboxsvc"
)

type interruptedReplacement struct {
	*replacingService
	interrupted bool
}

func (s *interruptedReplacement) Attach(ctx context.Context, id string) (string, error) {
	if s.replacements != 0 && id == s.from {
		return "", errors.New("cannot attach finished box")
	}
	return s.replacingService.Attach(ctx, id)
}

func (s *interruptedReplacement) Connect(ctx context.Context, id string, endpoint sandboxsvc.Endpoint) (io.ReadWriteCloser, error) {
	if !s.interrupted && id == s.to {
		s.interrupted = true
		return nil, io.ErrClosedPipe
	}
	return s.FakeService.Connect(ctx, id, endpoint)
}

func TestPullRecordsReplacedBoxAndReusesIt(t *testing.T) {
	ctx := t.Context()
	store := openJournal(t)
	b, box := newFakeBinder(t, store)
	_, err := box.svc.Create(ctx, sandboxsvc.Spec{Name: "box-x"})
	must(t, err)
	replacing := &replacingService{FakeService: box.svc, from: "box-x", to: "box-x-2"}
	svc := &interruptedReplacement{replacingService: replacing}
	b.services = registryOf(func(context.Context, config.RunnerSpec) (sandboxsvc.Service, error) { return svc, nil })
	startThread(t, store, "thread-a", t.TempDir())
	must(t, appendEvents(ctx, store, "thread-a", event.RunnerBound{Runner: "box", Service: "fake", BoxID: "box-x", Baseline: "base"}))

	_, err = b.PullReport(ctx, "thread-a", nil)
	if !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("pull error = %v, want io.ErrClosedPipe", err)
	}
	requireResolved(t, b, "box-x", "box-x-2")
	for range 2 {
		requirePullAttached(t, b)
	}

	requireResolved(t, b, "box-x", "box-x-2")
	if replacing.replacements != 1 || box.svc.CreateCount() != 2 {
		t.Fatalf("replacements %d creates %d, want 1 and 2", replacing.replacements, box.svc.CreateCount())
	}
}

func TestRedialRecordsReplacedBoxAndReusesIt(t *testing.T) {
	ctx := t.Context()
	store := openJournal(t)
	b, box := newFakeBinder(t, store)
	_, err := box.svc.Create(ctx, sandboxsvc.Spec{Name: "box-x"})
	must(t, err)
	replacing := &replacingService{FakeService: box.svc, to: "box-x-2"}
	_, l, err := connect(ctx, replacing, "box-x")
	must(t, err)
	defer l.close()
	replacing.from = "box-x"
	r := newRedialRunner(b, l, &interruptedReplacement{replacingService: replacing}, "fake", "box-x")

	_, err = r.Redial(ctx)
	if !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("redial error = %v, want io.ErrClosedPipe", err)
	}
	requireResolved(t, b, "box-x", "box-x-2")
	for range 2 {
		fresh, err := r.Redial(ctx)
		must(t, err)
		must(t, fresh.Close())
	}

	requireResolved(t, b, "box-x", "box-x-2")
	if replacing.replacements != 1 || box.svc.CreateCount() != 2 {
		t.Fatalf("replacements %d creates %d, want 1 and 2", replacing.replacements, box.svc.CreateCount())
	}
}

func TestRedialAttachesTheLedgerReplacement(t *testing.T) {
	ctx := t.Context()
	store := openJournal(t)
	b, box := newFakeBinder(t, store)
	for _, name := range []string{"box-x", "box-x-2"} {
		_, err := box.svc.Create(ctx, sandboxsvc.Spec{Name: name})
		must(t, err)
	}
	replacing := &replacingService{FakeService: box.svc, from: "box-x", to: "box-x-3"}
	_, l, err := connect(ctx, replacing, "box-x-2")
	must(t, err)
	defer l.close()
	must(t, b.appendLedger("replaced", "fake", "box-x", "box-x-2"))
	r := newRedialRunner(b, l, replacing, "fake", "box-x")

	fresh, err := r.Redial(ctx)
	must(t, err)
	must(t, fresh.Close())

	requireResolved(t, b, "box-x", "box-x-2")
	if replacing.replacements != 0 || box.svc.CreateCount() != 2 {
		t.Fatalf("replacements %d creates %d, want 0 and 2", replacing.replacements, box.svc.CreateCount())
	}
}

func requirePullAttached(t *testing.T, b *Binder) {
	t.Helper()
	_, err := b.PullReport(t.Context(), "thread-a", nil)
	if err != nil && (strings.Contains(err.Error(), "attach box") || strings.Contains(err.Error(), "connect box")) {
		t.Fatalf("pull did not reach the box: %v", err)
	}
	if err != nil {
		t.Logf("pull past attach ended with %v", err)
	}
}

func requireResolved(t *testing.T, b *Binder, from, want string) {
	t.Helper()
	books, err := b.readLedger()
	must(t, err)
	if got := books.resolve(boxKey{"fake", from}).id; got != want {
		t.Fatalf("ledger resolves %s to %s, want %s", from, got, want)
	}
}
