package journal

import (
	"bufio"
	"bytes"
	"errors"
	"slices"
	"testing"
)

func TestRepairMissingLinePreservesUnmirroredContinuation(t *testing.T) {
	t.Parallel()
	dir, events, original := shiftFixture(t)
	rows := bytes.SplitAfterN(original, []byte{'\n'}, 4)
	writeFile(t, journalFile(dir), slices.Concat(rows[0], rows[2], rows[3]))
	requireShiftRecovery(t, dir, events, original)
	if !bytes.HasPrefix(readFile(t, journalFile(dir)), original) {
		t.Fatal("append after repair changed the committed journal bytes")
	}
}

func TestRepairConsecutiveMirrorCoveredCorruptionsPreservesContinuation(t *testing.T) {
	t.Parallel()
	dir, events, original := shiftFixture(t)
	rows := bytes.SplitAfterN(original, []byte{'\n'}, 4)
	for _, i := range []int{1, 2} {
		corrupt := bytes.Replace(rows[i], []byte(`"type"`), []byte(`"xype"`), 1)
		if bytes.Equal(corrupt, rows[i]) {
			t.Fatalf("record %d has no event type to corrupt", i+1)
		}
		rows[i] = corrupt
	}
	writeFile(t, journalFile(dir), bytes.Join(rows, nil))
	requireShiftRecovery(t, dir, events, original)
	requireShiftEvidence(t, dir, slices.Concat(rows[1], rows[2], rows[3]))
}

func TestRepairDuplicateLineMarksAmbiguousContinuationDamaged(t *testing.T) {
	t.Parallel()
	fixture, events, original := shiftFixture(t)
	rows := bytes.SplitAfterN(original, []byte{'\n'}, 4)
	tail := slices.Concat(rows[2], rows[2], rows[3])
	data := slices.Concat(rows[0], tail)
	t.Run("verified-repeat", func(t *testing.T) {
		dir := writeShiftCase(t, fixture, data)
		requireShiftRecovery(t, dir, events, original)
	})
	t.Run("uncovered-repeat", func(t *testing.T) {
		dir := t.TempDir()
		writeShiftHistory(t, dir, events[:2])
		writeFile(t, journalFile(dir), data)
		requireShiftDamageTwice(t, mustOpen, dir, events[:3], tail)
	})
	t.Run("competing-continuations", func(t *testing.T) {
		fork := writeShiftHistory(t, t.TempDir(), [][]byte{events[0], events[1], events[2], event(44)})
		other := fork[lineStarts(fork)[3]:]
		dir := writeShiftCase(t, fixture, slices.Concat(data, other))
		requireShiftDamageTwice(t, mustOpen, dir, events[:3], slices.Concat(tail, other))
	})
}

func overlongFragment(prefix, suffix []byte) []byte {
	data := bytes.Repeat([]byte{'x'}, len(prefix)+maxLine+64+len(suffix))
	copy(data, prefix)
	copy(data[len(data)-len(suffix):], suffix)
	return data
}

func requireOverlongRecovery(t *testing.T, fixture oversizedFixture) {
	t.Helper()
	closeStore(t, reopenShiftHistory(t, fixture.dir, fixture.events, fixture.original, 1))
	fixture.requireQuarantined(t)
	store := reopenShiftHistory(t, fixture.dir, fixture.events, fixture.original, 2)
	head := uint64(len(fixture.events))
	requireHead(t, store, head)
	if seq, err := store.Append(t.Context(), "s", event(9)); err != nil || seq != head+1 {
		t.Fatalf("append after repair = %d, %v; want sequence %d", seq, err, head+1)
	}
	closeStore(t, store)
}

func TestRepairFinalOverlongFragmentAsTornTail(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	events := [][]byte{event(1)}
	original := writeShiftHistory(t, dir, events)
	data := overlongFragment(original, nil)
	writeFile(t, journalFile(dir), data)
	requireOverlongRecovery(t, oversizedFixture{
		dir: dir, events: events, original: original, start: len(original), quarantine: data[len(original):],
	})
}

func TestOverlongLineRecoversFromMirrorOrMarksDamagedWithoutUnboundedBuffer(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	events := numberedEvents(3)
	original := writeShiftHistory(t, dir, events)
	starts := lineStarts(original)
	data := overlongFragment(original[:starts[1]], original[starts[2]-1:])
	fixture := oversizedFixture{
		dir: dir, events: events, original: original, start: starts[1], quarantine: data[starts[1]:],
	}
	store := mustOpen(t, dir)
	writeFile(t, journalFile(dir), data)
	replayErr := replayShiftHistory(t, store, events[:1])
	if damage, ok := errors.AsType[*DamageError](replayErr); !ok || damage.Seq != 2 || !damage.LineTooLong {
		t.Fatalf("Replay = %v, want oversized record at sequence 2", replayErr)
	}
	closeStore(t, store)
	requireOverlongRecovery(t, fixture)

	fixture.dir = t.TempDir()
	writeShiftHistory(t, fixture.dir, events[:1])
	writeFile(t, journalFile(fixture.dir), data)
	requireShiftDamageTwice(t, mustOpen, fixture.dir, events[:1], original[starts[2]:])
	fixture.requireQuarantined(t)
}

type failingTailReader struct {
	prefix []byte
	pos    int
	err    error
}

func (r *failingTailReader) Read(p []byte) (int, error) {
	if r.pos < len(r.prefix) {
		n := copy(p, r.prefix[r.pos:])
		r.pos += n
		return n, nil
	}
	return 0, r.err
}

func requireOverlongRead(t *testing.T, reader *bufio.Reader, scratch *[]byte, size int) {
	t.Helper()
	line, err := readJournalLine(reader, scratch)
	if !errors.Is(err, errLineTooLong) || !line.ended {
		t.Fatalf("overlong readJournalLine err=%v ended=%v, want errLineTooLong and true", err, line.ended)
	}
	if len(*scratch) > maxLine+reader.Size() || len(line.data) > maxLine || int64(len(line.data))+line.omitted != int64(size) {
		t.Fatalf("oversized read retained %d bytes, returned %d and omitted %d of %d", len(*scratch), len(line.data), line.omitted, size)
	}
}

func TestReadJournalLineDistinguishesOverlongFromFilesystemError(t *testing.T) {
	t.Parallel()
	const chunk = 4096
	const size = maxLine + 4*chunk + 16
	data := bytes.Repeat([]byte{'a'}, size+len("\nnext\n"))
	copy(data[size:], "\nnext\n")
	reader := bufio.NewReaderSize(bytes.NewReader(data), chunk)
	scratch := make([]byte, 0, maxLine+chunk)
	requireOverlongRead(t, reader, &scratch, size)
	next, nextErr := readJournalLine(reader, &scratch)
	if nextErr != nil || !next.ended || !bytes.Equal(next.data, []byte("next")) {
		t.Fatalf("read after oversized record = %q, ended=%v, err=%v", next.data, next.ended, nextErr)
	}

	boom := errors.New("disk I/O failure")
	ioReader := bufio.NewReaderSize(&failingTailReader{prefix: data[:size], err: boom}, chunk)
	_, ioErr := readJournalLine(ioReader, &scratch)
	if !errors.Is(ioErr, boom) || errors.Is(ioErr, errLineTooLong) {
		t.Fatalf("filesystem error readJournalLine err=%v, want %v", ioErr, boom)
	}
}
