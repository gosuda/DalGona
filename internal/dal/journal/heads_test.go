package journal

import (
	"bytes"
	"os"
	"runtime"
	"testing"

	"github.com/cockroachdb/pebble/v2"
)

type openPeers struct {
	dir     string
	writer  *Store
	reader  *Store
	release func() error
}

func openBeforeTheOutage(t *testing.T) openPeers {
	t.Helper()
	dir := t.TempDir()
	writer := mustOpenShared(t, dir)
	release := mustLockOwnedSession(t, writer, "s")
	t.Cleanup(func() { mustRelease(t, release) })
	requireAppend(t, writer, 1, event(0))
	return openPeers{dir: dir, writer: writer, reader: mustOpenShared(t, dir), release: release}
}

func requireBoth(t *testing.T, peers openPeers, want SessionHead) {
	t.Helper()
	for _, store := range []*Store{peers.reader, peers.writer} {
		requireStatus(t, store, want)
		requireListed(t, store, want)
	}
}

func TestSharedReaderOpenedBeforeAnOutageFollowsTheJournal(t *testing.T) {
	t.Parallel()
	peers := openBeforeTheOutage(t)
	restore := rejectMirrorWrites(t, peers.dir)
	requireAppendFails(t, peers.writer, 2, pebble.ErrReadOnly, event(1))

	requireBoth(t, peers, okHead(2))
	requireEvents(t, replayEvents(t, peers.reader, "s"), [][]byte{event(0), event(1)})
	requireAppendFails(t, peers.writer, 3, pebble.ErrReadOnly, event(2))
	requireBoth(t, peers, okHead(3))
	restore()
	requireAppend(t, peers.writer, 4, event(3))
	requireBoth(t, peers, okHead(4))
}

func TestSharedReaderListsAThreadWhoseFirstPublicationFailed(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	reader := mustOpenShared(t, dir)
	writer := mustOpenShared(t, dir)
	release := mustLockOwnedSession(t, writer, "s")
	rejectMirrorWrites(t, dir)
	requireAppendFails(t, writer, 1, pebble.ErrReadOnly, event(0))

	requireStatus(t, reader, okHead(1))
	requireListed(t, reader, okHead(1))
	mustRelease(t, release)
}

func TestSharedReaderReportsOnlyDamageThatIsNotATornTail(t *testing.T) {
	t.Parallel()
	peers := openBeforeTheOutage(t)
	rejectMirrorWrites(t, peers.dir)
	requireAppendFails(t, peers.writer, 2, pebble.ErrReadOnly, event(1))
	path := journalFile(peers.dir)
	writeFile(t, path, append(readFile(t, path), "torn\n"...))
	requireStatus(t, peers.reader, okHead(2))

	writeFile(t, path, append(readFile(t, path), "torn\n"...))
	want := SessionHead{ID: "s", HeadSeq: 2, Status: SessionDamaged, DamagedSeq: 3}
	requireStatus(t, peers.reader, want)
	requireListed(t, peers.reader, want)
	requireShiftDamage(t, peers.reader, [][]byte{event(0), event(1)})
}

func TestSharedReaderDoesNotReadAnUnchangedJournalAgain(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs an unreadable file")
	}
	peers := openBeforeTheOutage(t)
	rejectMirrorWrites(t, peers.dir)
	requireAppendFails(t, peers.writer, 2, pebble.ErrReadOnly, event(1))
	requireStatus(t, peers.reader, okHead(2))
	path := journalFile(peers.dir)
	if err := os.Chmod(path, 0); err != nil {
		t.Fatalf("Chmod: %v", err)
	}

	requireStatus(t, peers.reader, okHead(2))
	requireListed(t, peers.reader, okHead(2))
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
}

func TestSharedReaderTreatsAnOversizedFinalLineAsATornTail(t *testing.T) {
	t.Parallel()
	peers := openBeforeTheOutage(t)
	rejectMirrorWrites(t, peers.dir)
	requireAppendFails(t, peers.writer, 2, pebble.ErrReadOnly, event(1))
	path := journalFile(peers.dir)
	oversized := append(bytes.Repeat([]byte("x"), maxLine+1), '\n')
	writeFile(t, path, append(readFile(t, path), oversized...))
	requireStatus(t, peers.reader, okHead(2))
	requireListed(t, peers.reader, okHead(2))

	writeFile(t, path, append(readFile(t, path), oversized...))
	want := SessionHead{ID: "s", HeadSeq: 2, Status: SessionDamaged, DamagedSeq: 3}
	requireStatus(t, peers.reader, want)
}
