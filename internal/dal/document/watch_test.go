package document

import (
	"bytes"
	"errors"
	"testing"

	"github.com/gosuda/marksani"
)

func TestWatchDeliversSnapshotBeforePatches(t *testing.T) {
	service := New(ServerOptions)
	key := MessageKey{Thread: "thread-watch", Item: "item-watch"}
	first := []byte("# Title\n\npartial *open")
	mustFeed(t, service, key, first)
	mustPreview(t, service, key)
	var order []string
	var attached Snapshot
	patches := make(chan marksani.Patch, 32)
	stop, err := service.Watch(key, func(snap Snapshot) error {
		order = append(order, "snapshot")
		attached = snap
		return nil
	}, func(patch marksani.Patch) error {
		order = append(order, "patch")
		patches <- patch
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	live := mustSnapshot(t, service, key)
	if attached.Revision != live.Revision || attached.Through != live.Through {
		t.Fatalf("watch snapshot revision=%d through=%d, live revision=%d through=%d", attached.Revision, attached.Through, live.Revision, live.Through)
	}
	compareModel(t, replayLiveView(t, key, first), attached)
	rest := []byte(" tail*\n\nfinal")
	mustFeed(t, service, key, rest)
	mustPreview(t, service, key)
	source := append(bytes.Clone(first), rest...)
	mustFinish(t, service, key, source)
	if len(order) == 0 || order[0] != "snapshot" {
		t.Fatalf("watch delivery order = %v, want snapshot first", order)
	}
	for _, kind := range order[1:] {
		if kind != "patch" {
			t.Fatalf("watch delivery order = %v, want patches after snapshot", order)
		}
	}
	final := appliedView(t, attached, drain(patches))
	compareModel(t, replayFinalView(t, key, source), final)
}

func TestWatchSnapshotErrorRegistersNoSubscriber(t *testing.T) {
	service := New(ServerOptions)
	key := MessageKey{Thread: "thread-watch-error", Item: "item-watch-error"}
	mustFeed(t, service, key, []byte("first"))
	wantErr := errors.New("enqueue failed")
	calls := 0
	_, err := service.Watch(key, func(Snapshot) error { return wantErr }, func(marksani.Patch) error {
		calls++
		return nil
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("watch snapshot error = %v, want %v", err, wantErr)
	}
	mustFeed(t, service, key, []byte(" second"))
	mustPreview(t, service, key)
	if calls != 0 {
		t.Fatalf("patch calls after failed snapshot = %d, want 0", calls)
	}
}

func TestWatchInvalidSinksAndMissingSession(t *testing.T) {
	service := New(ServerOptions)
	key := MessageKey{Thread: "thread-watch-invalid", Item: "item-watch-invalid"}
	patch := func(marksani.Patch) error { return nil }
	snapshot := func(Snapshot) error { return nil }
	if _, err := service.Watch(key, nil, patch); !errors.Is(err, ErrInvalidSink) {
		t.Fatalf("watch nil snapshot sink error = %v, want %v", err, ErrInvalidSink)
	}
	if _, err := service.Watch(key, snapshot, nil); !errors.Is(err, ErrInvalidSink) {
		t.Fatalf("watch nil patch sink error = %v, want %v", err, ErrInvalidSink)
	}
	if _, err := service.Watch(key, snapshot, patch); !errors.Is(err, ErrNoSession) {
		t.Fatalf("watch without session error = %v, want %v", err, ErrNoSession)
	}
}

func TestWatchStopEndsDelivery(t *testing.T) {
	service := New(ServerOptions)
	key := MessageKey{Thread: "thread-watch-stop", Item: "item-watch-stop"}
	mustFeed(t, service, key, []byte("first"))
	patches := make(chan marksani.Patch, 32)
	stop, err := service.Watch(key, func(Snapshot) error { return nil }, func(patch marksani.Patch) error {
		patches <- patch
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	stop()
	mustFeed(t, service, key, []byte(" second"))
	mustPreview(t, service, key)
	if len(patches) != 0 {
		t.Fatalf("patches after watch stop = %d, want 0", len(patches))
	}
}

func TestFeedPreviewSnapshotIncludesFedTail(t *testing.T) {
	service := New(ServerOptions)
	key := MessageKey{Thread: "thread-feed-preview-snapshot", Item: "item-feed-preview-snapshot"}
	first := []byte("# Title\n\npartial *open")
	if err := service.FeedPreview(key, first); err != nil {
		t.Fatal(err)
	}
	var attached Snapshot
	patches := make(chan marksani.Patch, 32)
	stop, err := service.Watch(key, func(snap Snapshot) error {
		attached = snap
		return nil
	}, func(patch marksani.Patch) error {
		patches <- patch
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if int(attached.Through) != len(first) {
		t.Fatalf("feed-preview watch snapshot through = %d, want %d", attached.Through, len(first))
	}
	compareModel(t, replayLiveView(t, key, first), attached)
	rest := []byte(" tail*")
	if err := service.FeedPreview(key, rest); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, patch := range drain(patches) {
		if int(patch.Through) == len(first)+len(rest) {
			found = true
		}
	}
	if !found {
		t.Fatalf("no patch with through %d after feed-preview tail", len(first)+len(rest))
	}
}
