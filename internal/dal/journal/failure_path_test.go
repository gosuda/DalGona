package journal

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

const (
	specLineLimit     = 16777216
	specEnvelopeBytes = 181
	specEventFrame    = 24
	specMirrorWait    = 5000 * time.Millisecond
)

func paddedEvent(size int) []byte {
	return []byte(`{"type":"test","pad":"` + strings.Repeat("a", size-specEventFrame) + `"}`)
}

func specLine(seq uint64, prev string, ev []byte) (line []byte, hash string) {
	var seqBE [8]byte
	binary.BigEndian.PutUint64(seqBE[:], seq)
	h := sha256.New()
	_, _ = h.Write([]byte(prev))
	_, _ = h.Write(seqBE[:])
	_, _ = h.Write(ev)
	hash = hex.EncodeToString(h.Sum(nil))
	crc := crc32.Checksum(ev, crc32.MakeTable(crc32.Castagnoli))
	line = fmt.Appendf(nil, `{"seq":%d,"prev":"%s","hash":"%s","crc":"%08x","ev":`, seq, prev, hash, crc)
	line = append(line, ev...)
	return append(line, '}', '\n'), hash
}

func requireHead(t *testing.T, store *Store, want uint64) {
	t.Helper()
	head, err := store.Status("s")
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if head.HeadSeq != want || head.Status != SessionOK {
		t.Fatalf("head = %d %s, want %d ok", head.HeadSeq, head.Status, want)
	}
}

func requireFileSize(t *testing.T, path string, want int64) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if info.Size() != want {
		t.Fatalf("%s holds %d bytes, want %d", filepath.Base(path), info.Size(), want)
	}
}

func requireAppend(t *testing.T, store *Store, want uint64, events ...[]byte) {
	t.Helper()
	seq, err := store.Append(context.Background(), "s", events...)
	if err != nil || seq != want {
		t.Fatalf("Append = %d, %v; want %d, nil", seq, err, want)
	}
}

func requireAppendFails(t *testing.T, store *Store, want uint64, target error, events ...[]byte) {
	t.Helper()
	seq, err := store.Append(context.Background(), "s", events...)
	if err == nil || (target != nil && !errors.Is(err, target)) {
		t.Fatalf("Append error = %v, want a failure that matches %v", err, target)
	}
	if seq != want {
		t.Fatalf("failed Append returned seq %d, want %d", seq, want)
	}
}

func TestAppendKeepsHeadWhenMirrorWriteFails(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store := mustOpen(t, dir)
	requireAppend(t, store, 1, event(0))
	if err := store.mirror.Close(); err != nil {
		t.Fatalf("close mirror: %v", err)
	}
	requireAppendFails(t, store, 3, errMirrorClosed, event(1), event(2))
	requireHead(t, store, 3)
	requireAppendFails(t, store, 4, errMirrorClosed, event(3))
	want := [][]byte{event(0), event(1), event(2), event(3)}
	requireEvents(t, replayEvents(t, store, "s"), want)
	_ = store.Close()

	reopened := mustOpen(t, dir)
	requireEvents(t, replayEvents(t, reopened, "s"), want)
	requireHead(t, reopened, 4)
	requireAppend(t, reopened, 5, event(4))
}

func TestReplayReportsMissingJournal(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store := mustOpen(t, dir)
	appendEvents(t, store, "s", 3)
	closeStore(t, store)

	reopened := mustOpen(t, dir)
	if err := os.Remove(journalFile(dir)); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	calls := 0
	err := reopened.Replay("s", func(uint64, []byte) error {
		calls++
		return nil
	})
	if err == nil || err.Error() != "journal: thread s journal missing" {
		t.Fatalf("Replay = %v, want journal: thread s journal missing", err)
	}
	if calls != 0 {
		t.Fatalf("Replay delivered %d events from a missing journal", calls)
	}
	if err := reopened.Replay("never-written", func(uint64, []byte) error { return nil }); err != nil {
		t.Fatalf("Replay of a thread with no committed event = %v, want nil", err)
	}
}

func TestAppendRefusesLineOverLimit(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store := mustOpen(t, dir)
	over := paddedEvent(specLineLimit - specEnvelopeBytes + 1)
	exact := paddedEvent(specLineLimit - specEnvelopeBytes)

	requireAppendFails(t, store, 0, nil, over)
	if _, statErr := os.Stat(journalFile(dir)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("refused Append left a journal file: %v", statErr)
	}

	requireAppend(t, store, 1, exact)
	requireFileSize(t, journalFile(dir), specLineLimit)

	requireAppendFails(t, store, 1, nil, event(0), over)
	requireFileSize(t, journalFile(dir), specLineLimit)
	requireHead(t, store, 1)
	requireEvents(t, replayEvents(t, store, "s"), [][]byte{exact})

	requireAppend(t, store, 2, event(0))
	closeStore(t, store)
	reopened := mustOpen(t, dir)
	requireEvents(t, replayEvents(t, reopened, "s"), [][]byte{exact, event(0)})
}

func TestOpenRejectsLineOverLimit(t *testing.T) {
	t.Parallel()
	first, firstHash := specLine(1, strings.Repeat("0", 64), event(0))
	cases := []struct {
		name       string
		lineBytes  int
		wantEvents int
		wantHead   uint64
	}{
		{name: "at-limit", lineBytes: specLineLimit, wantEvents: 2, wantHead: 2},
		{name: "one-byte-over", lineBytes: specLineLimit + 1, wantEvents: 1, wantHead: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			second, _ := specLine(2, firstHash, paddedEvent(tc.lineBytes-specEnvelopeBytes))
			if len(second) != tc.lineBytes {
				t.Fatalf("fixture line holds %d bytes, want %d", len(second), tc.lineBytes)
			}
			if err := os.MkdirAll(filepath.Dir(journalFile(dir)), 0o700); err != nil {
				t.Fatalf("MkdirAll: %v", err)
			}
			writeFile(t, journalFile(dir), append(bytes.Clone(first), second...))
			store := mustOpen(t, dir)
			if got := replayEvents(t, store, "s"); len(got) != tc.wantEvents {
				t.Fatalf("Replay returned %d events, want %d", len(got), tc.wantEvents)
			}
			requireHead(t, store, tc.wantHead)
			if tc.wantEvents == 2 {
				return
			}
			requireFileSize(t, journalFile(dir), int64(len(first)))
			quarantined := filepath.Join(dir, "quarantine", fmt.Sprintf("s-%d.bin", len(first)))
			requireFileSize(t, quarantined, int64(tc.lineBytes))
		})
	}
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func TestReadJournalLineSkipsOversizedLineInBoundedMemory(t *testing.T) {
	const lineBytes = 16 * specLineLimit
	after, _ := specLine(1, strings.Repeat("0", 64), event(0))
	source := io.MultiReader(io.LimitReader(zeroReader{}, lineBytes), strings.NewReader("\n"), bytes.NewReader(after))
	reader := bufio.NewReaderSize(source, 64*1024)
	var scratch []byte
	var before, done runtime.MemStats
	runtime.ReadMemStats(&before)
	line, err := readJournalLine(reader, &scratch)
	runtime.ReadMemStats(&done)
	if !errors.Is(err, errLineTooLong) || !line.ended {
		t.Fatalf("oversized line: ended = %v, error = %v", line.ended, err)
	}
	if total := int64(len(line.data)) + line.omitted; total != lineBytes {
		t.Fatalf("oversized line accounts for %d bytes, want %d", total, lineBytes)
	}
	if used := done.TotalAlloc - before.TotalAlloc; used >= lineBytes {
		t.Fatalf("skipping a %d byte line allocated %d bytes", lineBytes, used)
	}
	next, err := readJournalLine(reader, &scratch)
	if err != nil || !next.ended || !bytes.Equal(next.data, after[:len(after)-1]) {
		t.Fatalf("line after the oversized line = %q, %v", next.data, err)
	}
}

func TestQuarantineDoesNotPublishShortCopy(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	const name = "incomplete.bin"
	path := filepath.Join(dir, name)
	suffix := []byte("damaged line\n")
	short := io.NewSectionReader(bytes.NewReader(suffix), 0, int64(len(suffix)+1))
	if err := writeQuarantine(dir, name, short); !errors.Is(err, io.EOF) {
		t.Fatalf("copy beyond EOF: got %v, want EOF", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("incomplete copy still occupies the quarantine name: %v", err)
	}
	if err := writeQuarantine(dir, name, memorySection(suffix)); err != nil {
		t.Fatal(err)
	}
	if err := writeQuarantine(dir, name, memorySection([]byte("other"))); !errors.Is(err, os.ErrExist) {
		t.Fatalf("copy over existing evidence: got %v, want file exists", err)
	}
	if !bytes.Equal(readFile(t, path), suffix) {
		t.Fatal("a later write replaced the original quarantine evidence")
	}
}

func TestOpenQuarantinesUnterminatedOversizedTail(t *testing.T) {
	t.Parallel()
	first, _ := specLine(1, strings.Repeat("0", 64), event(0))
	tail := bytes.Repeat([]byte{'x'}, specLineLimit+1)
	for name, open := range map[string]shiftOpener{"exclusive": mustOpen, "shared": mustOpenShared} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := writeUnmirroredJournal(t, append(bytes.Clone(first), tail...))
			store := open(t, dir)
			requireHead(t, store, 1)
			requireEvents(t, replayEvents(t, store, "s"), [][]byte{event(0)})
			if !bytes.Equal(readFile(t, journalFile(dir)), first) {
				t.Fatal("repair changed the verified prefix")
			}
			quarantined := filepath.Join(dir, "quarantine", fmt.Sprintf("s-%d.bin", len(first)))
			if !bytes.Equal(readFile(t, quarantined), tail) {
				t.Fatal("quarantined tail differs from the removed bytes")
			}
		})
	}
}

func TestJournalLoadReturnsReadError(t *testing.T) {
	t.Parallel()
	first, _ := specLine(1, strings.Repeat("0", 64), event(0))
	errDisk := errors.New("disk read failed")
	for name, prefix := range map[string][]byte{
		"between lines":         first,
		"inside a line":         first[:len(first)/2],
		"inside oversized line": append(bytes.Clone(first), bytes.Repeat([]byte{'x'}, specLineLimit+1)...),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			source := io.MultiReader(bytes.NewReader(prefix), iotest.ErrReader(errDisk))
			kept, omitted, err := readBoundedJournal(source)
			if !errors.Is(err, errDisk) || kept != nil || omitted != 0 {
				t.Fatalf("load = %d bytes, %d omitted, %v; want only the disk error", len(kept), omitted, err)
			}
		})
	}
}

func TestReplayReturnsReadErrorInsteadOfDamage(t *testing.T) {
	t.Parallel()
	path := journalFile(buildTruncFixture(t, 3))
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	t.Cleanup(func() { _ = file.Close() })
	cursor := replayCursor{session: "s", seq: 1, prevHash: genesisPrev}
	replayErr := replayFile(file, specLineLimit, &cursor)
	if _, damaged := errors.AsType[*DamageError](replayErr); replayErr == nil || damaged {
		t.Fatalf("replay of an unreadable file = %v, want its read error", replayErr)
	}
}

func TestOpenReportsReadErrorWithoutRepair(t *testing.T) {
	t.Parallel()
	for name, open := range map[string]func(string) (*Store, error){"exclusive": Open, "shared": OpenShared} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := buildTruncFixture(t, 3)
			path := journalFile(dir)
			original := readFile(t, path)
			restore := makeJournalUnreadable(t, dir)
			requireOpenReadError(t, dir, open)
			restore()
			store, err := open(dir)
			if err != nil {
				t.Fatalf("open after the read error cleared: %v", err)
			}
			t.Cleanup(func() { _ = store.Close() })
			requireHead(t, store, 3)
			requireEvents(t, replayEvents(t, store, "s"), [][]byte{event(0), event(1), event(2)})
			if !bytes.Equal(readFile(t, path), original) {
				t.Fatal("read error changed the journal bytes")
			}
		})
	}
}

func makeJournalUnreadable(t *testing.T, dir string) func() {
	t.Helper()
	path := journalFile(dir)
	moved := filepath.Join(dir, "moved.jsonl")
	if err := errors.Join(os.Rename(path, moved), os.Mkdir(path, 0o700)); err != nil {
		t.Fatalf("replace the journal with a directory: %v", err)
	}
	return func() {
		t.Helper()
		if err := errors.Join(os.Remove(path), os.Rename(moved, path)); err != nil {
			t.Fatalf("restore the journal: %v", err)
		}
	}
}

func requireOpenReadError(t *testing.T, dir string, open func(string) (*Store, error)) {
	t.Helper()
	store, err := open(dir)
	if err == nil {
		_ = store.Close()
		t.Fatal("open hid a journal read error")
	}
	if _, damaged := errors.AsType[*DamageError](err); damaged || !strings.Contains(err.Error(), "journal: read s: ") {
		t.Fatalf("open = %v, want the read error of thread s", err)
	}
	if _, statErr := os.Stat(filepath.Join(filepath.Dir(journalFile(dir)), "damaged")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("read error left a damage marker: %v", statErr)
	}
	entries, err := os.ReadDir(filepath.Join(dir, "quarantine"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("quarantine after a read error = %v, %v; want empty", entries, err)
	}
}

func holdMirrorGate(t *testing.T, dir string) *os.File {
	t.Helper()
	gate, err := openLockFile(filepath.Join(dir, "state.db.lock"))
	if err != nil {
		t.Fatalf("open state.db.lock: %v", err)
	}
	owned, err := tryLock(gate)
	if err != nil || !owned {
		t.Fatalf("lock state.db.lock = %v, %v", owned, err)
	}
	return gate
}

func TestMirrorLockWaitIsBounded(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store := mustOpenShared(t, dir)
	unlock := mustLockOwnedSession(t, store, "s")
	defer func() { _ = unlock() }()

	gate := holdMirrorGate(t, dir)
	start := time.Now()
	requireAppendFails(t, store, 1, errMirrorBusy, event(0))
	waited := time.Since(start)
	if releaseErr := releaseLock(gate); releaseErr != nil {
		t.Fatalf("release state.db.lock: %v", releaseErr)
	}
	if waited < specMirrorWait || waited >= 2*specMirrorWait {
		t.Fatalf("Append waited %v for state.db.lock, want %v", waited, specMirrorWait)
	}

	gate = holdMirrorGate(t, dir)
	released := make(chan error, 1)
	go func() {
		time.Sleep(200 * time.Millisecond)
		released <- releaseLock(gate)
	}()
	requireAppend(t, store, 2, event(1))
	if releaseErr := <-released; releaseErr != nil {
		t.Fatalf("release state.db.lock: %v", releaseErr)
	}
	requireEvents(t, replayEvents(t, store, "s"), [][]byte{event(0), event(1)})
}
