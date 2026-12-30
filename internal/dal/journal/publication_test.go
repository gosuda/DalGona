package journal

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cockroachdb/pebble/v2"
)

type testClock struct{ offset atomic.Int64 }

func controlClock(store *Store) *testClock {
	clock := &testClock{}
	start := time.Now()
	store.now = func() time.Time { return start.Add(time.Duration(clock.offset.Load())) }
	return clock
}

func (c *testClock) advance(d time.Duration) {
	c.offset.Add(int64(d))
}

func largeEvent(n int) []byte {
	return fmt.Appendf(nil, `{"type":"user","text":"%06d %s"}`, n, strings.Repeat("a", 16<<10))
}

func largeEvents(count int) [][]byte {
	events := make([][]byte, count)
	for i := range events {
		events[i] = largeEvent(i)
	}
	return events
}

func smallEvents(count int) [][]byte {
	events := make([][]byte, count)
	for i := range events {
		events[i] = event(i)
	}
	return events
}

type publicationMode struct {
	name   string
	open   func(string) (*Store, error)
	lock   func(*testing.T, *Store) func() error
	reject func(*testing.T, *Store) func()
}

func sharedPublication() publicationMode {
	return publicationMode{
		name:   "shared",
		open:   OpenShared,
		lock:   func(t *testing.T, store *Store) func() error { return mustLockOwnedSession(t, store, "s") },
		reject: func(t *testing.T, store *Store) func() { return rejectMirrorWrites(t, store.dir) },
	}
}

func exclusivePublication() publicationMode {
	return publicationMode{
		name:   "exclusive",
		open:   Open,
		lock:   func(*testing.T, *Store) func() error { return func() error { return nil } },
		reject: rejectExclusiveWrites,
	}
}

func publicationModes() []publicationMode {
	return []publicationMode{sharedPublication(), exclusivePublication()}
}

func rejectExclusiveWrites(t *testing.T, store *Store) func() {
	t.Helper()
	if err := store.mirror.detach(); err != nil {
		t.Fatalf("detach mirror: %v", err)
	}
	return rejectMirrorWrites(t, store.dir)
}

type outage struct {
	dir     string
	store   *Store
	clock   *testClock
	release func() error
	restore func()
}

func beginOutage(t *testing.T, mode publicationMode) outage {
	t.Helper()
	dir := t.TempDir()
	store, err := mode.open(dir)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	release := mode.lock(t, store)
	t.Cleanup(func() { mustRelease(t, release) })
	requireAppend(t, store, 1, event(0))
	clock := controlClock(store)
	return outage{dir: dir, store: store, clock: clock, release: release, restore: mode.reject(t, store)}
}

func (o outage) appendPending(t *testing.T, want uint64, events ...[]byte) {
	t.Helper()
	requireAppendFails(t, o.store, want, pebble.ErrReadOnly, events...)
}

func (o outage) recoverMirror() {
	o.restore()
	o.clock.advance(publishRetryMax)
}

func mirroredEvent(t *testing.T, store *Store, seq uint64) ([]byte, bool) {
	t.Helper()
	row, err := fetchRow(store.mirror, "s", seq)
	if err != nil {
		t.Fatalf("fetch row %d: %v", seq, err)
	}
	return row.ev, row.ok
}

func requireUnmirrored(t *testing.T, store *Store, seq uint64) {
	t.Helper()
	if _, ok := mirroredEvent(t, store, seq); ok {
		t.Fatalf("mirror row %d was published", seq)
	}
}

func requirePublishedThrough(t *testing.T, store *Store, last uint64) {
	t.Helper()
	requireMirrored(t, store, last)
	requireUnmirrored(t, store, last+1)
}

func requireMirrorEqualsReplay(t *testing.T, store *Store, count int) {
	t.Helper()
	events := replayEvents(t, store, "s")
	if len(events) != count {
		t.Fatalf("replay = %d events, want %d", len(events), count)
	}
	if err := store.mirror.withDB(func(db *pebble.DB) error {
		for i, want := range events {
			row, err := fetchRowDB(db, "s", uint64(i)+1)
			if err != nil {
				return err
			}
			if !row.ok || !bytes.Equal(row.ev, want) {
				t.Errorf("mirror row %d = %d bytes, %v; want the replayed event", i+1, len(row.ev), row.ok)
				return nil
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("read mirror rows: %v", err)
	}
	if t.Failed() {
		t.FailNow()
	}
}

func allocatedPerRead(t *testing.T, mode publicationMode, events [][]byte, head uint64) uint64 {
	t.Helper()
	o := beginOutage(t, mode)
	defer o.restore()
	o.appendPending(t, head, events...)
	want := okHead(head)
	o.clock.advance(publishRetryMax)
	requireStatus(t, o.store, want)
	const reads = 4
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for range reads {
		requireStatus(t, o.store, want)
		requireListed(t, o.store, want)
	}
	runtime.ReadMemStats(&after)
	return (after.TotalAlloc - before.TotalAlloc) / (2 * reads)
}

func TestPublicationReadAllocationsStayFlatAsTheBacklogGrows(t *testing.T) {
	for _, mode := range publicationModes() {
		t.Run(mode.name, func(t *testing.T) {
			small := allocatedPerRead(t, mode, largeEvents(25), 26)
			large := allocatedPerRead(t, mode, largeEvents(200), 201)
			t.Logf("bytes per read: 25 pending %d, 200 pending %d", small, large)
			if large > small+1<<20 {
				t.Fatalf("a read allocates %d bytes with 200 pending records and %d with 25", large, small)
			}
		})
	}
}

func liveHeap() uint64 {
	runtime.GC()
	runtime.GC()
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	return stats.HeapAlloc
}

func TestPublicationRetainsNoRecordBytesDuringAnOutage(t *testing.T) {
	for _, mode := range publicationModes() {
		t.Run(mode.name, func(t *testing.T) {
			o := beginOutage(t, mode)
			before := liveHeap()
			o.appendPending(t, 200, largeEvents(199)...)
			o.appendPending(t, 201, largeEvent(199))
			o.clock.advance(publishRetryMax)
			requireStatus(t, o.store, okHead(201))
			after := liveHeap()
			t.Logf("live heap %d before and %d with 200 unpublished records", before, after)
			if after > before+1<<20 {
				t.Fatalf("live heap grew from %d to %d with 200 unpublished records of 16 KiB", before, after)
			}
		})
	}
}

func readBeforeTheDelayEnds(t *testing.T, o outage) {
	t.Helper()
	requireStatus(t, o.store, okHead(2))
}

func readAfterTheDelayEnds(t *testing.T, o outage) {
	t.Helper()
	o.clock.advance(publishRetryMax)
	requireStatus(t, o.store, SessionHead{ID: "s", Status: SessionDamaged, DamagedSeq: 1})
}

func TestPublicationRefusesAnAlteredJournal(t *testing.T) {
	t.Parallel()
	steps := []struct {
		name string
		read func(*testing.T, outage)
	}{
		{"append-finds-it", readBeforeTheDelayEnds},
		{"status-finds-it", readAfterTheDelayEnds},
	}
	for _, mode := range publicationModes() {
		for _, step := range steps {
			t.Run(mode.name+"/"+step.name, func(t *testing.T) {
				o := beginOutage(t, mode)
				o.appendPending(t, 2, event(1))
				requireStatus(t, o.store, okHead(2))
				alterRecordInPlace(t, journalFile(o.dir), event(0))
				o.restore()
				step.read(t, o)

				seq, err := o.store.Append(t.Context(), "s", event(2))
				if err == nil || !strings.Contains(err.Error(), "damaged at seq 1") {
					t.Fatalf("Append = %d, %v; want the damage at seq 1", seq, err)
				}
				requireUnmirrored(t, o.store, 2)
			})
		}
	}
}

func TestPublicationVerifiesPastTheBatchItWrites(t *testing.T) {
	t.Parallel()
	for _, mode := range publicationModes() {
		t.Run(mode.name, func(t *testing.T) {
			o := beginOutage(t, mode)
			o.appendPending(t, 41, largeEvents(40)...)
			alterRecordInPlace(t, journalFile(o.dir), largeEvent(30))

			_, err := o.store.Append(t.Context(), "s", event(2))
			damage, ok := errors.AsType[*DamageError](err)
			if !ok || damage.Seq != 32 {
				t.Fatalf("Append = %v, want damage at seq 32", err)
			}
		})
	}
}

func TestPublicationBatchEndsAtItsRecordBound(t *testing.T) {
	t.Parallel()
	for _, mode := range publicationModes() {
		t.Run(mode.name, func(t *testing.T) {
			o := beginOutage(t, mode)
			o.appendPending(t, 101, smallEvents(100)...)
			o.recoverMirror()
			requireStatus(t, o.store, okHead(101))
			requirePublishedThrough(t, o.store, 1+publishBatchRecords)
		})
	}
}

func TestPublicationBatchEndsAtItsByteBound(t *testing.T) {
	t.Parallel()
	for _, mode := range publicationModes() {
		t.Run(mode.name, func(t *testing.T) {
			o := beginOutage(t, mode)
			o.appendPending(t, 21, largeEvents(20)...)
			o.recoverMirror()
			requireStatus(t, o.store, okHead(21))
			requirePublishedThrough(t, o.store, 17)
		})
	}
}

func TestPublicationOfABacklogLargerThanOneBatchEqualsReplay(t *testing.T) {
	t.Parallel()
	for _, mode := range publicationModes() {
		t.Run(mode.name, func(t *testing.T) {
			o := beginOutage(t, mode)
			o.appendPending(t, 101, append(smallEvents(80), largeEvents(20)...)...)
			requireUnmirrored(t, o.store, 2)
			o.recoverMirror()
			for _, through := range []uint64{65, 97, 101} {
				requireStatus(t, o.store, okHead(101))
				requireMirrored(t, o.store, through)
				if through < 101 {
					requireUnmirrored(t, o.store, through+1)
				}
			}
			if left := o.store.sessions["s"].unmirrored; left != 0 {
				t.Fatalf("seq %d is still unpublished after three batches", left)
			}
			requireMirrorEqualsReplay(t, o.store, 101)
		})
	}
}

func TestPublicationByOneAppendOpensTheMirrorOnceForOneBatch(t *testing.T) {
	t.Parallel()
	o := beginOutage(t, sharedPublication())
	o.appendPending(t, 101, smallEvents(100)...)
	o.restore()
	opens := &watchedMirror(o.dir).opens
	opens.Store(0)

	requireAppendFails(t, o.store, 102, errMirrorBehind, event(2))
	if got := opens.Load(); got != 1 {
		t.Fatalf("one append opened the mirror %d times, want 1", got)
	}
	requirePublishedThrough(t, o.store, 1+publishBatchRecords)
	requireAppend(t, o.store, 103, event(3))
	requireMirrorEqualsReplay(t, o.store, 103)
}

func TestPublicationCrashBetweenBatchesIsRepairedAtOpen(t *testing.T) {
	t.Parallel()
	o := beginOutage(t, sharedPublication())
	o.appendPending(t, 101, smallEvents(100)...)
	o.recoverMirror()
	requireStatus(t, o.store, okHead(101))
	requirePublishedThrough(t, o.store, 1+publishBatchRecords)
	rows, err := loadSessionRows(o.store.mirror)
	if err != nil || rows.sessions["s"].headSeq != 1+publishBatchRecords {
		t.Fatalf("mirror rows = %+v, %v; want the head of the completed batch", rows, err)
	}

	mustRelease(t, o.release)
	if err := o.store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	reopened := mustOpenShared(t, o.dir)
	requireStatus(t, reopened, okHead(101))
	requireMirrorEqualsReplay(t, reopened, 101)
}

func TestPublicationRetryWaitsForAGrowingDelay(t *testing.T) {
	t.Parallel()
	for _, mode := range publicationModes() {
		t.Run(mode.name, func(t *testing.T) {
			o := beginOutage(t, mode)
			o.appendPending(t, 2, event(1))
			o.clock.advance(publishRetryFirst)
			requireStatus(t, o.store, okHead(2))
			o.restore()
			o.clock.advance(publishRetryFirst)
			requireStatus(t, o.store, okHead(2))
			requireListed(t, o.store, okHead(2))
			requireUnmirrored(t, o.store, 2)

			o.clock.advance(publishRetryFirst)
			requireStatus(t, o.store, okHead(2))
			requireMirrored(t, o.store, 2)
		})
	}
}

func TestPublicationRetryDelayStaysBounded(t *testing.T) {
	t.Parallel()
	o := beginOutage(t, sharedPublication())
	o.appendPending(t, 2, event(1))
	for range 12 {
		o.clock.advance(publishRetryMax)
		requireStatus(t, o.store, okHead(2))
	}
	o.recoverMirror()
	requireStatus(t, o.store, okHead(2))
	requireMirrored(t, o.store, 2)
}

func TestPublicationRunsOnTheNextAppendBeforeTheDelayEnds(t *testing.T) {
	t.Parallel()
	for _, mode := range publicationModes() {
		t.Run(mode.name, func(t *testing.T) {
			o := beginOutage(t, mode)
			o.appendPending(t, 2, event(1))
			o.restore()
			requireAppend(t, o.store, 3, event(2))
			requireMirrored(t, o.store, 2, 3)
		})
	}
}

func TestPublicationStopsAtTheObservedSize(t *testing.T) {
	t.Parallel()
	writer := newUnpublishedWriter(t)
	st := writer.store.sessions["s"]
	observed := st.info
	path := journalFile(writer.dir)
	writeFile(t, path, append(readFile(t, path), "garbage\ngarbage\n"...))

	p, err := writer.store.prepare("s", st, observed)
	if err != nil || st.damaged {
		t.Fatalf("prepare = %v, damaged %v; want only the observed bytes read", err, st.damaged)
	}
	if len(p.recs) != 1 || p.recs[0].seq != 2 {
		t.Fatalf("publication holds %d records, want record 2", len(p.recs))
	}
	mustRelease(t, writer.release)
}

func pendingThreads(t *testing.T, store *Store, count int) []string {
	t.Helper()
	ids := make([]string, count)
	for i := range ids {
		ids[i] = fmt.Sprintf("t%02d", i)
		release := mustLockOwnedSession(t, store, ids[i])
		t.Cleanup(func() { mustRelease(t, release) })
		if _, err := store.Append(t.Context(), ids[i], event(0)); err != nil {
			t.Fatalf("Append: %v", err)
		}
	}
	return ids
}

func rejectPublicationOf(t *testing.T, store *Store, ids []string) func() {
	t.Helper()
	restore := rejectMirrorWrites(t, store.dir)
	for _, id := range ids {
		if _, err := store.Append(t.Context(), id, event(1)); !errors.Is(err, pebble.ErrReadOnly) {
			t.Fatalf("Append %s = %v, want a rejected publication", id, err)
		}
	}
	return restore
}

func requireAllListed(t *testing.T, store *Store, ids []string, head uint64, status SessionStatus) {
	t.Helper()
	heads, err := store.Sessions()
	if err != nil || len(heads) != len(ids) {
		t.Fatalf("Sessions = %d heads, %v; want %d", len(heads), err, len(ids))
	}
	for _, got := range heads {
		if got.HeadSeq != head || got.Status != status {
			t.Fatalf("Sessions reports %+v, want head %d %s", got, head, status)
		}
	}
}

func requireOneOpen(t *testing.T, store *Store, ids []string, status SessionStatus) {
	t.Helper()
	opens := &watchedMirror(store.dir).opens
	opens.Store(0)
	requireAllListed(t, store, ids, 2, status)
	if got := opens.Load(); got != 1 {
		t.Fatalf("Sessions opened the mirror %d times, want 1", got)
	}
}

func publishedThreads(t *testing.T, store *Store, ids []string) int {
	t.Helper()
	published := 0
	if err := store.mirror.withDB(func(db *pebble.DB) error {
		for _, id := range ids {
			row, err := fetchRowDB(db, id, 2)
			if err != nil {
				return err
			}
			if row.ok {
				published++
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("read mirror rows: %v", err)
	}
	return published
}

func TestSessionsPublishesOneThreadAndOpensTheMirrorOnce(t *testing.T) {
	t.Parallel()
	store := mustOpenShared(t, t.TempDir())
	clock := controlClock(store)
	ids := pendingThreads(t, store, 50)
	restore := rejectPublicationOf(t, store, ids)

	requireOneOpen(t, store, ids, SessionOK)
	clock.advance(publishRetryMax)
	requireOneOpen(t, store, ids, SessionOK)
	restore()
	clock.advance(publishRetryMax)
	for call := 1; call <= len(ids); call++ {
		requireOneOpen(t, store, ids, SessionOK)
		if got := publishedThreads(t, store, ids); got != call {
			t.Fatalf("%d Sessions calls published %d threads, want one for each call", call, got)
		}
	}
}

func captureWarnings(t *testing.T) *bytes.Buffer {
	t.Helper()
	var out bytes.Buffer
	logger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(logger) })
	return &out
}

func TestSessionsWritesNothingAfterARejectedPublication(t *testing.T) {
	store := mustOpenShared(t, t.TempDir())
	clock := controlClock(store)
	ids := pendingThreads(t, store, 5)
	rejectPublicationOf(t, store, ids)
	for _, id := range ids {
		path := store.journalPath(id)
		writeFile(t, path, append(readFile(t, path), "garbage\ngarbage\n"...))
	}
	clock.advance(publishRetryMax)
	warnings := captureWarnings(t)

	requireOneOpen(t, store, ids, SessionDamaged)
	if got := strings.Count(warnings.String(), pebble.ErrReadOnly.Error()); got != 1 {
		t.Fatalf("Sessions reports %d mirror writes, want one rejected write:\n%s", got, warnings)
	}
}

func TestStatusDoesNotWaitForTheRepairGate(t *testing.T) {
	t.Parallel()
	writer := newUnpublishedWriter(t)
	path := journalFile(writer.dir)
	writeFile(t, path, append(readFile(t, path), "garbage\ngarbage\n"...))
	sdir, err := sessionDirFor(writer.dir, "s")
	if err != nil {
		t.Fatal(err)
	}
	gate, err := holdRepairGate(sdir)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	requireStatus(t, writer.store, SessionHead{ID: "s", HeadSeq: 2, Status: SessionDamaged, DamagedSeq: 3})
	if waited := time.Since(start); waited >= repairGateWait {
		t.Fatalf("Status waited %v behind the repair gate", waited)
	}
	mustRelease(t, gate)
	mustRelease(t, writer.release)
}

func TestPublicationOutageReportsNewDamage(t *testing.T) {
	t.Parallel()
	writer := newUnpublishedWriter(t)
	rejectMirrorWrites(t, writer.dir)
	path := journalFile(writer.dir)
	writeFile(t, path, append(readFile(t, path), "garbage\ngarbage\n"...))
	want := SessionHead{ID: "s", HeadSeq: 2, Status: SessionDamaged, DamagedSeq: 3}

	requireStatus(t, writer.store, want)
	requireShiftDamage(t, writer.store, [][]byte{event(0), event(1)})
	reloaded := writer.store.sessions["s"]
	requireStatus(t, writer.store, want)
	requireListed(t, writer.store, want)
	requireShiftDamage(t, writer.store, [][]byte{event(0), event(1)})
	if writer.store.sessions["s"] != reloaded {
		t.Fatal("a later read reloaded the unchanged journal again")
	}
	mustRelease(t, writer.release)
}

func TestPublicationAdoptsABacklogThatAPeerCouldNotPublish(t *testing.T) {
	t.Parallel()
	writer := newUnpublishedWriter(t)
	mustRelease(t, writer.release)
	peer := mustOpenShared(t, writer.dir)
	release := mustLockOwnedSession(t, peer, "s")
	restore := rejectMirrorWrites(t, writer.dir)
	requireAppendFails(t, peer, 3, pebble.ErrReadOnly, event(2))
	mustRelease(t, release)

	requireStatus(t, writer.store, okHead(3))
	requireEvents(t, replayEvents(t, writer.store, "s"), [][]byte{event(0), event(1), event(2)})
	restore()
	writer.clock.advance(publishRetryMax)
	requireStatus(t, writer.store, okHead(3))
	requireMirrored(t, writer.store, 2, 3)
}

func TestReplayOfAnUnchangedJournalWritesNothingToTheMirror(t *testing.T) {
	t.Parallel()
	for _, mode := range publicationModes() {
		t.Run(mode.name, func(t *testing.T) {
			o := beginOutage(t, mode)
			o.appendPending(t, 2, event(1))
			o.recoverMirror()

			requireEvents(t, replayEvents(t, o.store, "s"), [][]byte{event(0), event(1)})
			requireUnmirrored(t, o.store, 2)
		})
	}
}

func TestPublicationKeepsALaterMirrorHead(t *testing.T) {
	t.Parallel()
	for _, mode := range publicationModes() {
		t.Run(mode.name, func(t *testing.T) {
			o := beginOutage(t, mode)
			o.appendPending(t, 101, smallEvents(100)...)
			o.recoverMirror()
			if err := upsertSession(o.store.mirror, "s", string(SessionOK), 90); err != nil {
				t.Fatalf("publish a later head: %v", err)
			}

			requireStatus(t, o.store, okHead(101))
			requirePublishedThrough(t, o.store, 1+publishBatchRecords)
			rows, err := loadSessionRows(o.store.mirror)
			if err != nil || rows.sessions["s"].headSeq != 90 {
				t.Fatalf("mirror rows = %+v, %v; want the later head 90", rows, err)
			}
		})
	}
}

func TestPublicationLeavesAlteredRecordsRepairableAtOpen(t *testing.T) {
	t.Parallel()
	for _, mode := range publicationModes() {
		t.Run(mode.name, func(t *testing.T) {
			o := beginOutage(t, mode)
			o.appendPending(t, 2, event(1))
			alterRecordInPlace(t, journalFile(o.dir), event(0))
			o.recoverMirror()
			requireStatus(t, o.store, SessionHead{ID: "s", Status: SessionDamaged, DamagedSeq: 1})
			if _, err := os.Stat(filepath.Join(o.store.sessionDir("s"), "damaged")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("Stat damage marker = %v, want no marker from a publication", err)
			}

			mustRelease(t, o.release)
			if err := o.store.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			reopened, err := mode.open(o.dir)
			if err != nil {
				t.Fatalf("reopen: %v", err)
			}
			defer closeStore(t, reopened)
			requireStatus(t, reopened, okHead(2))
			requireEvents(t, replayEvents(t, reopened, "s"), [][]byte{event(0), event(1)})
		})
	}
}

func TestAppendReadsTheJournalWithoutTheMirrorLock(t *testing.T) {
	t.Parallel()
	o := beginOutage(t, sharedPublication())
	o.appendPending(t, 2, event(1))
	alterRecordInPlace(t, journalFile(o.dir), event(0))
	o.restore()
	gate, err := lockGateBounded(filepath.Join(o.dir, "state.db.lock"), mirrorOpenWait)
	if err != nil {
		t.Fatalf("take the mirror lock: %v", err)
	}
	defer func() {
		if releaseErr := releaseGate(gate); releaseErr != nil {
			t.Errorf("release the mirror lock: %v", releaseErr)
		}
	}()

	_, err = o.store.Append(t.Context(), "s", event(2))
	if damage, ok := errors.AsType[*DamageError](err); !ok || damage.Seq != 1 {
		t.Fatalf("Append = %v, want damage at seq 1 while another owner holds the mirror lock", err)
	}
}

func mustAppendTo(t *testing.T, store *Store, id string, want uint64, ev []byte) {
	t.Helper()
	if seq, err := store.Append(t.Context(), id, ev); seq != want || err != nil {
		t.Fatalf("Append %s = %d, %v; want %d, nil", id, seq, err, want)
	}
}

func requireHeadOf(t *testing.T, store *Store, id string, want SessionHead) {
	t.Helper()
	if head, err := store.Status(id); err != nil || head != want {
		t.Fatalf("Status %s = %+v, %v; want %+v", id, head, err, want)
	}
}

func requireMirroredTo(t *testing.T, store *Store, id string, seq uint64, ev []byte) {
	t.Helper()
	row, err := fetchRow(store.mirror, id, seq)
	if err != nil || !row.ok || !bytes.Equal(row.ev, ev) {
		t.Fatalf("mirror row of %s = %+v, %v; want seq %d published", id, row, err, seq)
	}
}

func TestPublicationSuccessEndsTheRetryDelay(t *testing.T) {
	t.Parallel()
	o := beginOutage(t, sharedPublication())
	releaseT := mustLockOwnedSession(t, o.store, "t")
	t.Cleanup(func() { mustRelease(t, releaseT) })
	o.restore()
	mustAppendTo(t, o.store, "t", 1, event(0))
	rejectAgain := rejectMirrorWrites(t, o.dir)
	o.appendPending(t, 2, event(1))
	o.clock.advance(publishRetryMax)
	rejectAgain()
	requireStatus(t, o.store, okHead(2))

	rejectAgain = rejectMirrorWrites(t, o.dir)
	seq, err := o.store.Append(t.Context(), "t", event(1))
	if seq != 2 || !errors.Is(err, pebble.ErrReadOnly) {
		t.Fatalf("Append t = %d, %v; want 2 and a rejected publication", seq, err)
	}
	o.clock.advance(publishRetryFirst)
	rejectAgain()
	requireHeadOf(t, o.store, "t", SessionHead{ID: "t", HeadSeq: 2, Status: SessionOK})
	requireMirroredTo(t, o.store, "t", 2, event(1))
}

func TestPublicationAdoptsRecordsAnotherOwnerAppended(t *testing.T) {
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
	requireMirrored(t, writer.store, 2, 3)
}

func TestAppendContinuesWithReloadedStateWhenReloadCannotPublish(t *testing.T) {
	t.Parallel()
	peers := openBeforeTheOutage(t)
	mustRelease(t, peers.release)
	peerRelease := mustLockOwnedSession(t, peers.writer, "s")
	restore := rejectMirrorWrites(t, peers.dir)
	requireAppendFails(t, peers.writer, 2, pebble.ErrReadOnly, event(1))
	mustRelease(t, peerRelease)

	seq, err := peers.reader.Append(t.Context(), "s", event(2))
	if seq != 3 || !errors.Is(err, pebble.ErrReadOnly) {
		t.Fatalf("Append = %d, %v; want 3 and a rejected publication after the tolerated reload", seq, err)
	}
	requireEvents(t, replayEvents(t, peers.reader, "s"), [][]byte{event(0), event(1), event(2)})
	restore()
}

func TestReloadPendingUpdateStartsAfterTheLastMirrorRow(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		corrupt   bool
		wantStart uint64
	}{
		{"mirror-only-lags", false, 2},
		{"mirror-diverges", true, 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			peers := openBeforeTheOutage(t)
			clock := controlClock(peers.reader)
			if test.corrupt {
				if err := peers.writer.mirror.withDB(func(db *pebble.DB) error {
					_, err := corruptMirrorHash(db, "s", 1)
					return err
				}); err != nil {
					t.Fatalf("corrupt mirror row: %v", err)
				}
			}
			mustRelease(t, peers.release)
			peerRelease := mustLockOwnedSession(t, peers.writer, "s")
			restore := rejectMirrorWrites(t, peers.dir)
			requireAppendFails(t, peers.writer, 2, pebble.ErrReadOnly, event(1))
			mustRelease(t, peerRelease)

			requireEvents(t, replayEvents(t, peers.reader, "s"), [][]byte{event(0), event(1)})
			if start := peers.reader.sessions["s"].unmirrored; start != test.wantStart {
				t.Fatalf("first unpublished seq = %d, want %d", start, test.wantStart)
			}
			restore()
			clock.advance(publishRetryMax)
			requireStatus(t, peers.reader, okHead(2))
			requireMirrorEqualsReplay(t, peers.reader, 2)
		})
	}
}
