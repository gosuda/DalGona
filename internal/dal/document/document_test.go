package document

import (
	"bytes"
	"errors"
	"io"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/gosuda/marksani"
)

func TestLiveDocumentMatchesReplayAndFinishes(t *testing.T) {
	service := New(ServerOptions)
	key := MessageKey{Thread: "thread-live", Item: "item-live"}
	chunks := [][]byte{
		[]byte("# Title\n\nA paragraph with **bold** text and `code`.\n\nAn open tail with *emphasis"),
		[]byte(" continuing\n\n"),
		[]byte("```go\nfmt.Println(1)\n```\n\nlast"),
	}
	first := chunks[0]
	mustFeed(t, service, key, first)
	mustPreview(t, service, key)
	live := mustSnapshot(t, service, key)
	compareModel(t, replayLiveView(t, key, first), live)
	if live.Final || len(live.Tail) == 0 {
		t.Fatalf("live snapshot final=%v tail=%d", live.Final, len(live.Tail))
	}

	patches := make(chan marksani.Patch, 128)
	attached, stop := mustAttach(t, service, key, channelSubscriber(patches))
	defer stop()
	if !reflect.DeepEqual(live, attached) {
		t.Fatalf("attach snapshot mismatch live=%+v attached=%+v", live, attached)
	}

	source := slices.Clone(first)
	for _, chunk := range chunks[1:] {
		mustFeed(t, service, key, chunk)
		mustPreview(t, service, key)
		source = append(source, chunk...)
	}
	mustFinish(t, service, key, source)
	final := appliedView(t, attached, drain(patches))
	if !final.Final || len(final.Tail) != 0 {
		t.Fatalf("final view final=%v tail=%d", final.Final, len(final.Tail))
	}
	compareModel(t, replayFinalView(t, key, source), final)
	assertNoSession(t, service, key)
}

func TestFailingSubscriberDoesNotStopOthers(t *testing.T) {
	service := New(ServerOptions)
	key := MessageKey{Thread: "thread-subs", Item: "item-subs"}
	mustFeed(t, service, key, []byte("first"))
	good := make(chan marksani.Patch, 32)
	_, stopGood := mustAttach(t, service, key, channelSubscriber(good))
	defer stopGood()
	var badCalls atomic.Int32
	_, stopBad := mustAttach(t, service, key, func(marksani.Patch) error {
		badCalls.Add(1)
		return errors.New("subscriber queue full")
	})
	defer stopBad()
	mustPreview(t, service, key)
	if len(drain(good)) == 0 || badCalls.Load() != 1 {
		t.Fatalf("bad subscriber calls = %d after first preview", badCalls.Load())
	}
	mustFeed(t, service, key, []byte(" second"))
	mustPreview(t, service, key)
	if len(drain(good)) == 0 {
		t.Fatal("good subscriber stopped receiving patches")
	}
	if badCalls.Load() != 1 {
		t.Fatalf("bad subscriber called %d times", badCalls.Load())
	}
	if _, err := service.Snapshot(key); err != nil {
		t.Fatalf("snapshot after failed subscriber: %v", err)
	}
}

func TestSourceRetentionAndRanges(t *testing.T) {
	service := New(ServerOptions)
	key := MessageKey{Thread: "thread-source", Item: "item-source"}
	first := []byte("a\xff\r\n")
	second := []byte("b")
	mustFeed(t, service, key, first)
	mustFeed(t, service, key, second)
	original := append(slices.Clone(first), second...)
	assertSourceSize(t, service, key, len(original))
	assertCopy(t, service, key, marksani.Span{Start: 0, End: len(original)}, original)
	assertCopy(t, service, key, marksani.Span{Start: 1, End: 4}, original[1:4])
	for _, span := range []marksani.Span{{Start: -1, End: 1}, {Start: 2, End: 1}, {Start: 0, End: len(original) + 1}} {
		assertCopyError(t, service, key, span)
	}
	buf := make([]byte, len(original)+2)
	n, err := service.ReadSource(key, buf, 2)
	if !errors.Is(err, io.EOF) || n != len(original)-2 || !bytes.Equal(buf[:n], original[2:]) {
		t.Fatalf("read at 2: n=%d err=%v bytes=%q", n, err, buf[:n])
	}
}

func TestFinalSourceMatchingAndStandaloneMessages(t *testing.T) {
	service := New(ServerOptions)
	key := MessageKey{Thread: "thread-final", Item: "item-final"}
	original := []byte("a\xff\r\nb")
	mustFeed(t, service, key, original)
	if err := service.Finish(key, []byte("a\xff\r\nx")); !errors.Is(err, ErrSourceMismatch) {
		t.Fatalf("mismatch finish error = %v", err)
	}
	mustSnapshot(t, service, key)
	final := append(slices.Clone(original), []byte("!")...)
	mustFinish(t, service, key, final)
	other := MessageKey{Thread: "thread-other", Item: "item-other"}
	mustFinish(t, service, other, []byte("standalone"))
	assertNoSession(t, service, other)
	mustFinish(t, service, MessageKey{Thread: "thread-empty", Item: "item-empty"}, nil)
}

func TestDiscardRemovesLiveSession(t *testing.T) {
	service := New(ServerOptions)
	key := MessageKey{Thread: "thread-discard", Item: "item-discard"}
	mustFeed(t, service, key, []byte("discarded"))
	mustSnapshot(t, service, key)
	if err := service.Discard(key); err != nil {
		t.Fatal(err)
	}
	assertNoSession(t, service, key)
	if err := service.Discard(key); err != nil {
		t.Fatalf("second discard: %v", err)
	}
	if _, _, err := service.Attach(key, func(marksani.Patch) error { return nil }); !errors.Is(err, ErrNoSession) {
		t.Fatalf("attach after discard error = %v", err)
	}
}

func TestInvalidKeysSinksAndClosedService(t *testing.T) {
	service := New(ServerOptions)
	key := MessageKey{Thread: "thread-errors", Item: "item-errors"}
	if err := service.Finish(MessageKey{}, nil); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("invalid key finish error = %v", err)
	}
	mustFeed(t, service, key, []byte("body"))
	if _, _, err := service.Attach(key, nil); !errors.Is(err, ErrInvalidSink) {
		t.Fatalf("nil subscriber error = %v", err)
	}
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	if err := service.Feed(MessageKey{Thread: "thread-closed", Item: "item-closed"}, []byte("x")); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed feed error = %v", err)
	}
}

func TestConcurrentReadersAndLivePublication(t *testing.T) {
	service := New(ServerOptions)
	key := MessageKey{Thread: "thread-race", Item: "item-race"}
	mustFeed(t, service, key, []byte("seed\n\n"))
	mustPreview(t, service, key)
	done := make(chan struct{})
	var readers sync.WaitGroup
	for range 4 {
		readers.Go(func() { readLiveDocument(service, key, done) })
	}
	source := []byte("seed\n\n")
	for i := range 20 {
		chunk := []byte("paragraph\n\n")
		if i%3 == 0 {
			chunk = []byte("**bold** tail")
		}
		mustFeed(t, service, key, chunk)
		mustPreview(t, service, key)
		source = append(source, chunk...)
	}
	mustFinish(t, service, key, source)
	close(done)
	readers.Wait()
}

func readLiveDocument(service *Service, key MessageKey, done <-chan struct{}) {
	for {
		select {
		case <-done:
			return
		default:
			snapshot, err := service.Snapshot(key)
			if err != nil || snapshot.Through == 0 {
				continue
			}
			_, _ = service.CopySource(key, marksani.Span{Start: 0, End: 1})
		}
	}
}

func mustFeed(t *testing.T, service *Service, key MessageKey, chunk []byte) {
	t.Helper()
	if err := service.Feed(key, chunk); err != nil {
		t.Fatal(err)
	}
}

func mustPreview(t *testing.T, service *Service, key MessageKey) {
	t.Helper()
	if err := service.Preview(key); err != nil {
		t.Fatal(err)
	}
}

func mustFinish(t *testing.T, service *Service, key MessageKey, source []byte) {
	t.Helper()
	if err := service.Finish(key, source); err != nil {
		t.Fatal(err)
	}
}

func mustSnapshot(t *testing.T, service *Service, key MessageKey) Snapshot {
	t.Helper()
	snapshot, err := service.Snapshot(key)
	if err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func mustAttach(t *testing.T, service *Service, key MessageKey, subscriber Subscriber) (Snapshot, func()) {
	t.Helper()
	snapshot, stop, err := service.Attach(key, subscriber)
	if err != nil {
		t.Fatal(err)
	}
	return snapshot, stop
}

func channelSubscriber(patches chan<- marksani.Patch) Subscriber {
	return func(patch marksani.Patch) error {
		patches <- patch
		return nil
	}
}

func assertNoSession(t *testing.T, service *Service, key MessageKey) {
	t.Helper()
	if _, err := service.Snapshot(key); !errors.Is(err, ErrNoSession) {
		t.Fatalf("snapshot without session error = %v", err)
	}
}

func assertSourceSize(t *testing.T, service *Service, key MessageKey, want int) {
	t.Helper()
	size, err := service.SourceSize(key)
	if err != nil || size != want {
		t.Fatalf("source size = %d, err = %v, want %d", size, err, want)
	}
}

func assertCopy(t *testing.T, service *Service, key MessageKey, span marksani.Span, want []byte) {
	t.Helper()
	copied, err := service.CopySource(key, span)
	if err != nil || !bytes.Equal(copied, want) {
		t.Fatalf("copy %+v = %q, err = %v, want %q", span, copied, err, want)
	}
}

func assertCopyError(t *testing.T, service *Service, key MessageKey, span marksani.Span) {
	t.Helper()
	if _, err := service.CopySource(key, span); !errors.Is(err, ErrSourceRange) {
		t.Fatalf("copy %+v error = %v", span, err)
	}
}

func replayLiveView(t *testing.T, key MessageKey, source []byte) Snapshot {
	t.Helper()
	patches, err := ReplayLive(key.Item, source, ServerOptions)
	if err != nil {
		t.Fatal(err)
	}
	return viewFromPatches(t, key, patches)
}

func replayFinalView(t *testing.T, key MessageKey, source []byte) Snapshot {
	t.Helper()
	patches, err := ReplayFinal(key.Item, source, ServerOptions)
	if err != nil {
		t.Fatal(err)
	}
	return viewFromPatches(t, key, patches)
}

func viewFromPatches(t *testing.T, key MessageKey, patches []marksani.Patch) Snapshot {
	t.Helper()
	view := Snapshot{Key: key, Generation: key.Item, DialectRevision: marksani.DialectRevision}
	for _, patch := range patches {
		applyPatch(t, &view, patch)
	}
	return view
}

func appliedView(t *testing.T, initial Snapshot, patches []marksani.Patch) Snapshot {
	t.Helper()
	for _, patch := range patches {
		applyPatch(t, &initial, patch)
	}
	return initial
}

func applyPatch(t *testing.T, view *Snapshot, patch marksani.Patch) {
	t.Helper()
	if patch.Generation != view.Generation || patch.Base != view.Revision || patch.Revision != patch.Base+1 {
		t.Fatalf("patch chain generation=%q base=%d revision=%d view=%q/%d", patch.Generation, patch.Base, patch.Revision, view.Generation, view.Revision)
	}
	if patch.Through < view.Through || view.Final || patch.Final && len(patch.Tail) != 0 {
		t.Fatalf("patch state through=%d viewThrough=%d viewFinal=%v tail=%d", patch.Through, view.Through, view.Final, len(patch.Tail))
	}
	view.Sealed = append(view.Sealed, patch.Sealed...)
	view.Tail = slices.Clone(patch.Tail)
	view.Revision = patch.Revision
	view.Through = patch.Through
	view.Final = patch.Final
}

func compareModel(t *testing.T, want, got Snapshot) {
	t.Helper()
	want.Revision = 0
	got.Revision = 0
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("document model mismatch want=%+v got=%+v", want, got)
	}
}

func drain(ch <-chan marksani.Patch) []marksani.Patch {
	var out []marksani.Patch
	for {
		select {
		case patch := <-ch:
			out = append(out, patch)
		default:
			return out
		}
	}
}
