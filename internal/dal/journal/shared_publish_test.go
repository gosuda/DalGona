package journal

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cockroachdb/pebble/v2"
)

type homeMirror struct {
	rejecting atomic.Bool
	opens     atomic.Int64
}

var homeMirrors = installHomeMirrors()

func installHomeMirrors() *sync.Map {
	homes := &sync.Map{}
	open := openMirrorHook
	openMirrorHook = func(path string, lock *pebble.Lock) (*pebble.DB, error) {
		value, _ := homes.Load(filepath.Dir(path))
		if home, watched := value.(*homeMirror); watched {
			home.opens.Add(1)
			if home.rejecting.Load() {
				return pebble.Open(path, &pebble.Options{Lock: lock, Logger: mirrorLogger{}, ReadOnly: true})
			}
		}
		return open(path, lock)
	}
	return homes
}

func watchedMirror(dir string) *homeMirror {
	value, _ := homeMirrors.LoadOrStore(dir, &homeMirror{})
	home, _ := value.(*homeMirror)
	return home
}

func rejectMirrorWrites(t *testing.T, dir string) (restore func()) {
	t.Helper()
	home := watchedMirror(dir)
	home.rejecting.Store(true)
	restore = func() { home.rejecting.Store(false) }
	t.Cleanup(restore)
	return restore
}

func requireStatus(t *testing.T, store *Store, want SessionHead) {
	t.Helper()
	head, err := store.Status("s")
	if err != nil || head != want {
		t.Fatalf("Status = %+v, %v; want %+v", head, err, want)
	}
}

func requireListed(t *testing.T, store *Store, want SessionHead) {
	t.Helper()
	heads, err := store.Sessions()
	if err != nil || !slices.Equal(heads, []SessionHead{want}) {
		t.Fatalf("Sessions = %+v, %v; want %+v", heads, err, want)
	}
}

func okHead(seq uint64) SessionHead {
	return SessionHead{ID: "s", HeadSeq: seq, Status: SessionOK}
}

type unpublishedWriter struct {
	dir     string
	store   *Store
	release func() error
	clock   *testClock
}

func newUnpublishedWriter(t *testing.T) unpublishedWriter {
	t.Helper()
	dir := t.TempDir()
	store := mustOpenShared(t, dir)
	release := mustLockOwnedSession(t, store, "s")
	requireAppend(t, store, 1, event(0))
	clock := controlClock(store)
	restore := rejectMirrorWrites(t, dir)
	requireAppendFails(t, store, 2, pebble.ErrReadOnly, event(1))
	restore()
	clock.advance(publishRetryMax)
	return unpublishedWriter{dir: dir, store: store, release: release, clock: clock}
}

func TestSharedReadsPublishTheRecordTheMirrorMissed(t *testing.T) {
	t.Parallel()
	for name, first := range map[string]func(*testing.T, *Store, SessionHead){
		"status-first":   requireStatus,
		"sessions-first": requireListed,
	} {
		t.Run(name, func(t *testing.T) {
			writer := newUnpublishedWriter(t)
			first(t, writer.store, okHead(2))
			independent := mustOpenShared(t, writer.dir)
			for _, store := range []*Store{independent, writer.store} {
				requireStatus(t, store, okHead(2))
				requireListed(t, store, okHead(2))
				requireEvents(t, replayEvents(t, store, "s"), [][]byte{event(0), event(1)})
			}
			requireAppend(t, writer.store, 3, event(2))
			second := mustOpenShared(t, writer.dir)
			requireStatus(t, second, okHead(3))
			requireListed(t, second, okHead(3))
			requireEvents(t, replayEvents(t, second, "s"), [][]byte{event(0), event(1), event(2)})
			mustRelease(t, writer.release)
		})
	}
}

func TestSharedReadsReportTheJournalHeadWhileTheMirrorRejectsWrites(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writer := mustOpenShared(t, dir)
	release := mustLockOwnedSession(t, writer, "s")
	requireAppend(t, writer, 1, event(0))
	restore := rejectMirrorWrites(t, dir)
	requireAppendFails(t, writer, 2, pebble.ErrReadOnly, event(1))
	requireStatus(t, writer, okHead(2))
	requireListed(t, writer, okHead(2))
	requireEvents(t, replayEvents(t, writer, "s"), [][]byte{event(0), event(1)})
	restore()
	mustRelease(t, release)

	peer := mustOpenShared(t, dir)
	release = mustLockOwnedSession(t, peer, "s")
	requireAppend(t, peer, 3, event(2))
	requireStatus(t, writer, okHead(3))
	requireListed(t, writer, okHead(3))
	mustRelease(t, release)
}

func TestSharedStatusReloadsALaterHeadThePeerCouldNotPublish(t *testing.T) {
	t.Parallel()
	writer := newUnpublishedWriter(t)
	mustRelease(t, writer.release)
	peer := mustOpenShared(t, writer.dir)
	release := mustLockOwnedSession(t, peer, "s")
	restore := rejectMirrorWrites(t, writer.dir)
	requireAppendFails(t, peer, 3, pebble.ErrReadOnly, event(2))
	restore()
	mustRelease(t, release)

	requireStatus(t, writer.store, okHead(3))
	requireListed(t, writer.store, okHead(3))
	requireEvents(t, replayEvents(t, writer.store, "s"), [][]byte{event(0), event(1), event(2)})
	requireStatus(t, mustOpenShared(t, writer.dir), okHead(3))
}

func TestSharedReadsReportDamageWrittenAfterAFailedPublication(t *testing.T) {
	t.Parallel()
	writer := newUnpublishedWriter(t)
	path := journalFile(writer.dir)
	writeFile(t, path, append(readFile(t, path), "garbage\ngarbage\n"...))
	want := SessionHead{ID: "s", HeadSeq: 2, Status: SessionDamaged, DamagedSeq: 3}

	requireShiftDamage(t, writer.store, [][]byte{event(0), event(1)})
	requireListed(t, writer.store, want)
	mustRelease(t, writer.release)
	independent := mustOpenShared(t, writer.dir)
	requireStatus(t, independent, want)
	requireListed(t, independent, want)
}

func TestSharedReadsPublishTheIntactRecordsOfALocallyDamagedThread(t *testing.T) {
	t.Parallel()
	writer := newUnpublishedWriter(t)
	if err := writer.store.sessions["s"].file.Close(); err != nil {
		t.Fatalf("sever handle: %v", err)
	}
	if _, err := writer.store.Append(t.Context(), "s", event(2)); err == nil {
		t.Fatal("append on a severed handle succeeded")
	}
	writer.store.sessions["s"].file = nil

	requireShiftDamage(t, writer.store, [][]byte{event(0), event(1)})
	requireListed(t, writer.store, SessionHead{ID: "s", HeadSeq: 2, Status: SessionDamaged, DamagedSeq: 3})
	independent := mustOpenShared(t, writer.dir)
	requireStatus(t, independent, okHead(2))
	requireListed(t, independent, okHead(2))
	mustRelease(t, writer.release)
}

func TestMirrorRetryKeepsALaterPublishedHead(t *testing.T) {
	t.Parallel()
	writer := newUnpublishedWriter(t)
	if err := upsertSession(writer.store.mirror, "s", string(SessionOK), 5); err != nil {
		t.Fatalf("publish a later head: %v", err)
	}
	st := writer.store.sessions["s"]
	if err := writer.store.publishPending("s", st); err != nil {
		t.Fatalf("retry publication: %v", err)
	}
	requireStatus(t, writer.store, okHead(5))
	mustRelease(t, writer.release)
}

func alterRecordInPlace(t *testing.T, path string, ev []byte) []byte {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	altered := bytes.Replace(readFile(t, path), ev, bytes.Repeat([]byte("x"), len(ev)), 1)
	writeFile(t, path, altered)
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
	return altered
}

func TestSharedReadKeepsDamageFoundByAPublicationRetry(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name  string
		index int
		seq   uint64
	}{
		{"first-record", 0, 1},
		{"pending-record", 1, 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			writer := newUnpublishedWriter(t)
			path := journalFile(writer.dir)
			altered := alterRecordInPlace(t, path, event(test.index))
			want := SessionHead{ID: "s", HeadSeq: test.seq - 1, Status: SessionDamaged, DamagedSeq: test.seq}

			requireStatus(t, writer.store, want)
			requireListed(t, writer.store, want)
			if _, err := writer.store.Append(t.Context(), "s", event(2)); err == nil {
				t.Fatal("append on a damaged journal succeeded")
			}
			if !bytes.Equal(readFile(t, path), altered) {
				t.Fatal("refused append changed the journal")
			}
			mustRelease(t, writer.release)
		})
	}
}

func TestSharedAppendThatFindsDamageIsRefused(t *testing.T) {
	t.Parallel()
	writer := newUnpublishedWriter(t)
	alterRecordInPlace(t, journalFile(writer.dir), event(1))

	seq, err := writer.store.Append(t.Context(), "s", event(2))
	if _, refused := errors.AsType[*AppendError](err); !refused || seq != 1 {
		t.Fatalf("Append = %d, %v; want 1 and an AppendError", seq, err)
	}
	requireStatus(t, writer.store, SessionHead{ID: "s", HeadSeq: 1, Status: SessionDamaged, DamagedSeq: 2})
	mustRelease(t, writer.release)
}

func TestSharedReadPublishesPendingRecordsBeforeAPartialRecord(t *testing.T) {
	t.Parallel()
	writer := newUnpublishedWriter(t)
	st := writer.store.sessions["s"]
	batch, err := buildBatch(st, [][]byte{event(2), event(3)})
	if err != nil {
		t.Fatal(err)
	}
	restore := rejectMirrorWrites(t, writer.dir)
	if _, err := writer.store.persistBatch("s", st, batch, failedWriter{st.file, "partial"}); err == nil {
		t.Fatal("partial write succeeded")
	}
	restore()
	writer.clock.advance(publishRetryMax)

	requireStatus(t, writer.store, SessionHead{ID: "s", HeadSeq: 3, Status: SessionDamaged, DamagedSeq: 4})
	requireMirrored(t, writer.store, 2, 3)
	mustRelease(t, writer.release)
}

func requireMirrored(t *testing.T, store *Store, seqs ...uint64) {
	t.Helper()
	for _, seq := range seqs {
		var row fetchResult
		err := store.mirror.withDB(func(db *pebble.DB) (err error) {
			row, err = fetchRowDB(db, "s", seq)
			return err
		})
		if err != nil || !row.ok {
			t.Fatalf("mirror row %d = %+v, %v; want it published", seq, row, err)
		}
	}
}

type indexLoadGate struct {
	held      *sync.Mutex
	loading   chan struct{}
	armed     atomic.Bool
	recovered atomic.Bool
}

func gateIndexLoad(t *testing.T, store *Store) *indexLoadGate {
	t.Helper()
	gate := &indexLoadGate{held: store.lockFor("a"), loading: make(chan struct{})}
	appended := store.lockFor("s")
	var once sync.Once
	intercept := func() {
		if !gate.armed.Load() || !appended.TryLock() {
			return
		}
		appended.Unlock()
		if gate.held.TryLock() {
			once.Do(func() { close(gate.loading) })
		}
	}
	open := openMirrorHook
	openMirrorHook = func(path string, lock *pebble.Lock) (*pebble.DB, error) {
		if gate.recovered.Load() {
			return open(path, lock)
		}
		intercept()
		return pebble.Open(path, &pebble.Options{Lock: lock, Logger: mirrorLogger{}, ReadOnly: true})
	}
	t.Cleanup(func() { openMirrorHook = open })
	return gate
}

func (g *indexLoadGate) listWhileAppending(t *testing.T, store *Store) []SessionHead {
	t.Helper()
	g.armed.Store(true)
	listed := make(chan []SessionHead, 1)
	go func() {
		heads, err := store.Sessions()
		if err != nil {
			t.Error(err)
		}
		listed <- heads
	}()
	select {
	case <-g.loading:
		g.recovered.Store(true)
		requireAppend(t, store, 3, event(2))
		g.held.Unlock()
		return <-listed
	case heads := <-listed:
		g.recovered.Store(true)
		return heads
	case <-time.After(30 * time.Second):
		t.Fatal("Sessions did not return")
		return nil
	}
}

func requireHeadAtLeast(t *testing.T, heads []SessionHead, want uint64) {
	t.Helper()
	at := slices.IndexFunc(heads, func(h SessionHead) bool { return h.ID == "s" })
	if at < 0 || heads[at].HeadSeq < want {
		t.Fatalf("Sessions = %+v, want s at head %d or later", heads, want)
	}
}

func TestSessionsNeverReportsAnOlderHead(t *testing.T) {
	dir := t.TempDir()
	store := mustOpenShared(t, dir)
	appendEvents(t, store, "a", 1)
	release := mustLockOwnedSession(t, store, "s")
	requireAppend(t, store, 1, event(0))
	gate := gateIndexLoad(t, store)
	requireAppendFails(t, store, 2, pebble.ErrReadOnly, event(1))
	before, err := store.Sessions()
	if err != nil {
		t.Fatalf("Sessions: %v", err)
	}
	requireHeadAtLeast(t, before, 2)

	requireHeadAtLeast(t, gate.listWhileAppending(t, store), 2)
	mustRelease(t, release)
}
