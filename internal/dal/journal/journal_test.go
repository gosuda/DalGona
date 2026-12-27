package journal

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cockroachdb/pebble/v2"
)

func event(n int) []byte {
	return []byte(`{"type":"test","n":` + strconv.Itoa(n) + `}`)
}

func mustOpen(t *testing.T, dir string) *Store {
	t.Helper()
	store, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		_ = store.Close()
	})
	return store
}

func closeStore(t *testing.T, store *Store) {
	t.Helper()
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func appendEvents(t *testing.T, store *Store, id string, count int) [][]byte {
	t.Helper()
	events := make([][]byte, count)
	for i := range events {
		events[i] = event(i)
	}
	if _, err := store.Append(context.Background(), id, events...); err != nil {
		t.Fatalf("Append: %v", err)
	}
	return events
}

func replayEvents(t *testing.T, store *Store, id string) [][]byte {
	t.Helper()
	var out [][]byte
	err := store.Replay(id, func(_ uint64, ev []byte) error {
		out = append(out, bytes.Clone(ev))
		return nil
	})
	if err != nil {
		t.Fatalf("Replay: %v", err)
	}
	return out
}

func requireEvents(t *testing.T, got, want [][]byte) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("event count = %d, want %d", len(got), len(want))
	}
	for i := range want {
		if !bytes.Equal(got[i], want[i]) {
			t.Fatalf("event %d = %s, want %s", i, got[i], want[i])
		}
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	return data
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
}

func journalFile(dir string) string {
	return filepath.Join(dir, "sessions", "s", "journal.jsonl")
}

func TestJournalTruncatedTail(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(42, 42))
	fixtures := make(map[int]string, 12)
	for count := 1; count <= 12; count++ {
		fixtures[count] = buildTruncFixture(t, count)
	}
	specs := make([]truncSpec, 500)
	for i := range specs {
		specs[i] = planTruncCase(t, rng, fixtures)
	}
	sem := make(chan struct{}, 8)
	for caseID, spec := range specs {
		t.Run(fmt.Sprintf("case-%d", caseID), func(t *testing.T) {
			t.Parallel()
			sem <- struct{}{}
			defer func() { <-sem }()
			runTruncCase(t, fixtures[spec.count], spec)
		})
	}
	t.Run("committed-suffix", testCommittedSuffix)
}

type truncSpec struct {
	count  int
	line   int
	offset int
}

func buildTruncFixture(t *testing.T, count int) string {
	t.Helper()
	dir := t.TempDir()
	store := mustOpen(t, dir)
	appendEvents(t, store, "s", count)
	closeStore(t, store)
	return dir
}

func planTruncCase(t *testing.T, rng *rand.Rand, fixtures map[int]string) truncSpec {
	t.Helper()
	count := 1 + rng.IntN(12)
	original := readFile(t, journalFile(fixtures[count]))
	starts := lineStarts(original)
	line := rng.IntN(count)
	start := starts[line]
	end := start + bytes.IndexByte(original[start:], '\n')
	offset := start + 1 + rng.IntN(end-start-1)
	return truncSpec{count: count, line: line, offset: offset}
}

func runTruncCase(t *testing.T, fixture string, spec truncSpec) {
	t.Helper()
	dir := t.TempDir()
	copyDir(t, fixture, dir)
	path := journalFile(dir)
	original := readFile(t, path)
	start := lineStarts(original)[spec.line]
	t.Logf("count=%d line=%d offset=%d start=%d", spec.count, spec.line, spec.offset, start)
	writeFile(t, path, original[:spec.offset])
	deleteMirrorFrom(t, dir, spec.line+1)
	store := mustOpen(t, dir)
	events := make([][]byte, spec.count)
	for i := range events {
		events[i] = event(i)
	}
	got := replayEvents(t, store, "s")
	requireEvents(t, got, events[:spec.line])
	seq, err := store.Append(context.Background(), "s", event(99))
	if err != nil {
		t.Fatalf("Append after repair: %v", err)
	}
	if got, want := strconv.FormatUint(seq, 10), strconv.Itoa(spec.line+1); got != want {
		t.Fatalf("next seq = %s, want %s", got, want)
	}
	quarantine := filepath.Join(dir, "quarantine", fmt.Sprintf("s-%d.bin", start))
	if !bytes.Equal(readFile(t, quarantine), original[start:spec.offset]) {
		t.Fatal("quarantined tail differs from removed bytes")
	}
	closeStore(t, store)
}

func copyDir(t *testing.T, src, dst string) {
	t.Helper()
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, entry := range entries {
		s := filepath.Join(src, entry.Name())
		d := filepath.Join(dst, entry.Name())
		if entry.IsDir() {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatalf("MkdirAll: %v", err)
			}
			copyDir(t, s, d)
			continue
		}
		if !entry.Type().IsRegular() {
			t.Fatalf("copy %s: not a regular file", s)
		}
		data, err := os.ReadFile(s)
		if err != nil {
			t.Fatalf("ReadFile: %v", err)
		}
		if err := os.WriteFile(d, data, 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
	}
}

func testCommittedSuffix(t *testing.T) {
	dir := t.TempDir()
	store := mustOpen(t, dir)
	events := appendEvents(t, store, "s", 5)
	closeStore(t, store)
	path := journalFile(dir)
	original := readFile(t, path)
	start := lineStarts(original)[1]
	writeFile(t, path, original[:start+3])

	store = mustOpen(t, dir)
	requireEvents(t, replayEvents(t, store, "s"), events)
	if restored := readFile(t, path); !bytes.Equal(restored, original) {
		t.Fatal("restored torn journal differs from the original")
	}
	seq, err := store.Append(context.Background(), "s", event(99))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strconv.FormatUint(seq, 10), strconv.Itoa(len(events)+1); got != want {
		t.Fatalf("next seq = %s, want %s", got, want)
	}
	closeStore(t, store)
}

func lineStarts(data []byte) []int {
	starts := []int{0}
	for i, value := range data {
		if value == '\n' && i+1 < len(data) {
			starts = append(starts, i+1)
		}
	}
	return starts
}

func corruptSecondLine(t *testing.T, path string) int {
	t.Helper()
	data := readFile(t, path)
	firstEnd := bytes.IndexByte(data, '\n')
	start := firstEnd + 1
	end := start + bytes.IndexByte(data[start:], '\n')
	rel := bytes.IndexByte(data[start:end], 't')
	if rel < 0 {
		t.Fatal("second record has no byte to corrupt")
	}
	data[start+rel] = 'x'
	writeFile(t, path, data)
	return start
}

func TestJournalMidlineRepair(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store := mustOpen(t, dir)
	events := appendEvents(t, store, "s", 5)
	closeStore(t, store)
	path := journalFile(dir)
	original := readFile(t, path)
	corruptSecondLine(t, path)

	store = mustOpen(t, dir)
	requireEvents(t, replayEvents(t, store, "s"), events)
	if repaired := readFile(t, path); !bytes.Equal(repaired, original) {
		t.Fatal("rebuilt journal is not byte-identical to the original")
	}
	closeStore(t, store)
}

func TestJournalKeepsValidTailPastMirrorHead(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store := mustOpen(t, dir)
	events := appendEvents(t, store, "s", 5)
	closeStore(t, store)
	path := journalFile(dir)
	original := readFile(t, path)
	corruptSecondLine(t, path)
	deleteMirrorFrom(t, dir, 4)

	store = mustOpen(t, dir)
	requireEvents(t, replayEvents(t, store, "s"), events)
	if repaired := readFile(t, path); !bytes.Equal(repaired, original) {
		t.Fatal("rebuilt journal is not byte-identical to the original")
	}
	seq, err := store.Append(context.Background(), "s", event(99))
	if err != nil {
		t.Fatal(err)
	}
	if seq != 6 {
		t.Fatalf("next seq = %d, want 6", seq)
	}
	closeStore(t, store)
}

func writeShiftHistory(t *testing.T, dir string, events [][]byte) []byte {
	t.Helper()
	store := mustOpen(t, dir)
	for _, ev := range events {
		if _, err := store.Append(t.Context(), "s", ev); err != nil {
			t.Fatal(err)
		}
	}
	closeStore(t, store)
	return readFile(t, journalFile(dir))
}

func shiftFixture(t *testing.T) (string, [][]byte, []byte) {
	t.Helper()
	dir := t.TempDir()
	events := [][]byte{event(1), event(2), event(3), []byte(`{"type":"test", "n": 4}`)}
	prefix := writeShiftHistory(t, dir, events[:3])
	original := writeShiftHistory(t, t.TempDir(), events)
	if !bytes.HasPrefix(original, prefix) {
		t.Fatal("fourth record does not extend the mirrored history")
	}
	return dir, events, original
}

func replayShiftHistory(t *testing.T, store *Store, want [][]byte) error {
	t.Helper()
	var seen uint64
	err := store.Replay("s", func(seq uint64, ev []byte) error {
		seen++
		if seq != seen || seen > uint64(len(want)) || !bytes.Equal(ev, want[seen-1]) {
			return fmt.Errorf("unexpected record %d: seq %d, event %s", seen, seq, ev)
		}
		return nil
	})
	if seen != uint64(len(want)) {
		t.Fatalf("replayed %d records, want %d: %v", seen, len(want), err)
	}
	return err
}

func writeShiftCase(t *testing.T, fixture string, data []byte) string {
	t.Helper()
	dir := t.TempDir()
	copyDir(t, fixture, dir)
	writeFile(t, journalFile(dir), data)
	return dir
}

func reopenShiftHistory(t *testing.T, dir string, events [][]byte, original []byte, pass int) *Store {
	t.Helper()
	store := mustOpen(t, dir)
	if err := replayShiftHistory(t, store, events); err != nil {
		t.Fatalf("reopen %d: %v", pass, err)
	}
	if !bytes.Equal(readFile(t, journalFile(dir)), original) {
		t.Fatalf("reopen %d changed the committed journal bytes", pass)
	}
	return store
}

func requireShiftRecovery(t *testing.T, dir string, events [][]byte, original []byte) {
	t.Helper()
	closeStore(t, reopenShiftHistory(t, dir, events, original, 1))
	store := reopenShiftHistory(t, dir, events, original, 2)
	if seq, err := store.Append(t.Context(), "s", event(5)); err != nil || seq != 5 {
		t.Fatalf("append after repair = %d, %v; want sequence 5", seq, err)
	}
	closeStore(t, store)
}

func TestRepairShiftKeepsUniqueContinuation(t *testing.T) {
	t.Parallel()
	fixture, events, original := shiftFixture(t)
	rows := bytes.SplitAfterN(original, []byte{'\n'}, 4)
	for _, tc := range []struct {
		name         string
		data         []byte
		unterminated bool
	}{
		{"missing", slices.Concat(rows[0], rows[2], rows[3]), false},
		{"duplicate", slices.Concat(rows[0], rows[1], rows[1], rows[2], rows[3]), true},
		{"in-place", bytes.Replace(original, event(2), event(9), 1), false},
		{"torn-tail", slices.Concat(original, []byte(`{"seq":5`)), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := tc.data
			if tc.unterminated {
				data = data[:len(data)-1]
			}
			dir := writeShiftCase(t, fixture, data)
			requireShiftRecovery(t, dir, events, original)
		})
	}
}

func TestRepairShiftRecoversPastCorruptSequence(t *testing.T) {
	t.Parallel()
	dir, events, original := shiftFixture(t)
	rows := bytes.SplitAfterN(original, []byte{'\n'}, 4)
	corrupt := bytes.Replace(rows[1], []byte(`"seq":2`), []byte(`"seq":9`), 1)
	if bytes.Equal(corrupt, rows[1]) {
		t.Fatal("second record has no sequence 2 to corrupt")
	}
	writeFile(t, journalFile(dir), slices.Concat(rows[0], corrupt, rows[2], rows[3]))
	requireShiftRecovery(t, dir, events, original)
}

func TestRepairShiftEarlierCompetingSequence(t *testing.T) {
	t.Parallel()
	events := [][]byte{event(1), event(2), event(3), event(4)}
	original := writeShiftHistory(t, t.TempDir(), events)
	a := bytes.SplitAfterN(original, []byte{'\n'}, 4)
	fork := writeShiftHistory(t, t.TempDir(), [][]byte{event(1), event(22), event(33)})
	b := bytes.SplitAfterN(fork, []byte{'\n'}, 3)
	for _, tc := range []struct {
		name string
		tail []byte
	}{
		{"without-mirror", slices.Concat(a[1], a[2], b[1])},
		{"later-fork-first", slices.Concat(a[1], a[2], b[2], b[1])},
		{"earlier-fork-first", slices.Concat(b[1], b[2], a[1], a[2])},
		{"gap-before-fork", slices.Concat(a[1], a[3], b[1])},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeUnmirroredJournal(t, slices.Concat(a[0], tc.tail))
			for range 2 {
				store := mustOpen(t, dir)
				requireShiftDamage(t, store, events[:1])
				closeStore(t, store)
				requireShiftEvidence(t, dir, tc.tail)
			}
		})
	}
	t.Run("identical-without-mirror", func(t *testing.T) {
		tail := slices.Concat(a[1], a[3])
		dir := writeUnmirroredJournal(t, slices.Concat(a[0], a[1], a[2], tail))
		requireShiftDamageTwice(t, mustOpen, dir, events[:3], tail)
	})
}

func writeUnmirroredJournal(t *testing.T, data []byte) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Dir(journalFile(dir)), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, journalFile(dir), data)
	return dir
}

func TestRepairShiftEarlierClaimWithCompleteMirror(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	events := [][]byte{event(1), event(2), event(3), event(4), event(5)}
	a := bytes.SplitAfterN(writeShiftHistory(t, dir, events), []byte{'\n'}, 5)
	fork := writeShiftHistory(t, t.TempDir(), [][]byte{event(11), event(22)})
	b := bytes.SplitAfterN(fork, []byte{'\n'}, 2)
	mirrored := make([][]byte, 4)
	for i := range mirrored {
		mirrored[i] = readShiftMirrorRow(t, dir, uint64(i+2))
		if len(mirrored[i]) == 0 {
			t.Fatalf("missing original mirror record %d", i+2)
		}
	}
	damaged := bytes.Clone(a[3])
	corruptShiftCRC(t, damaged)
	tail := slices.Concat(a[1], a[2], damaged, a[4], b[1])
	writeFile(t, journalFile(dir), slices.Concat(a[0], tail))
	for range 2 {
		store := mustOpen(t, dir)
		requireShiftDamage(t, store, events[:1])
		closeStore(t, store)
		requireShiftEvidence(t, dir, tail)
		requireShiftBranchEvidence(t, dir, mirrored, a[1:])
		bodies := quarantineBinBodies(t, filepath.Join(dir, "quarantine"), "s-*.bin")
		if !bodies[string(tail)] || !bodies[string(bytes.Join(a[1:], nil))] {
			t.Fatal("late fork did not preserve separate journal and mirror suffixes")
		}
	}
}

func TestRepairShiftPreservesMirrorOnlyRecordOnLateFork(t *testing.T) {
	t.Parallel()
	dir, events, original := shiftFixture(t)
	rows := bytes.SplitAfterN(original, []byte{'\n'}, 4)
	fork := writeShiftHistory(t, t.TempDir(), [][]byte{events[0], event(22)})
	other, ok := bytes.CutPrefix(fork, rows[0])
	if !ok || len(other) == 0 || bytes.Equal(other, rows[1]) {
		t.Fatal("expected a distinct successor of record 1")
	}
	mirrored := readShiftMirrorRow(t, dir, 2)
	if len(mirrored) == 0 {
		t.Fatal("missing original mirror record 2")
	}
	tail := slices.Concat(rows[2], rows[3], other)
	writeFile(t, journalFile(dir), slices.Concat(rows[0], tail))
	for range 2 {
		store := mustOpen(t, dir)
		requireShiftDamage(t, store, events[:1])
		closeStore(t, store)
		requireShiftEvidence(t, dir, tail)
		if !bytes.Equal(readShiftMirrorRow(t, dir, 2), mirrored) {
			requireShiftEvidence(t, dir, rows[1])
		}
	}
}

func readShiftMirrorRow(t *testing.T, dir string, seq uint64) []byte {
	t.Helper()
	raw := openRawMirror(t, dir)
	defer func() {
		if err := raw.Close(); err != nil {
			t.Fatal(err)
		}
	}()
	value, closer, err := raw.Get(append(sessionPrefix('e', "s"), seqBytes(seq)...))
	if errors.Is(err, pebble.ErrNotFound) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	row := bytes.Clone(value)
	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
	return row
}

func TestRepairShiftProtectsUnverifiedContinuation(t *testing.T) {
	t.Parallel()
	fixture, events, original := shiftFixture(t)
	rows := bytes.SplitAfterN(original, []byte{'\n'}, 4)
	fork := writeShiftHistory(t, t.TempDir(), [][]byte{event(1), event(2), event(3), event(44)})
	other := fork[lineStarts(fork)[3]:]
	for _, tc := range []struct {
		name string
		tail []byte
	}{
		{"invalid", bytes.Replace(rows[3], events[3], event(9), 1)},
		{"ambiguous", slices.Concat(rows[3], other)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeShiftCase(t, fixture, slices.Concat(rows[0], rows[2], tc.tail))
			for range 2 {
				store := mustOpen(t, dir)
				requireShiftDamage(t, store, events[:3])
				closeStore(t, store)
				requireShiftEvidence(t, dir, tc.tail)
			}
		})
	}
}

func corruptShiftCRC(t *testing.T, row []byte) {
	t.Helper()
	_, crc, ok := bytes.Cut(row, []byte(`"crc":"`))
	if !ok || len(crc) < 8 {
		t.Fatal("record has no CRC to corrupt")
	}
	if crc[0] == '0' {
		crc[0] = '1'
	} else {
		crc[0] = '0'
	}
}

func TestRepairShiftRejectsBadCRCBeyondMirrorHead(t *testing.T) {
	t.Parallel()
	dir, events, original := shiftFixture(t)
	rows := bytes.SplitAfterN(original, []byte{'\n'}, 4)
	corruptShiftCRC(t, rows[3])
	writeFile(t, journalFile(dir), slices.Concat(rows[0], rows[1], rows[3]))
	for range 2 {
		store := mustOpen(t, dir)
		requireShiftDamage(t, store, events[:3])
		closeStore(t, store)
		requireShiftEvidence(t, dir, rows[3])
	}
}

func TestRepairShiftPreservesForkInValidPrefix(t *testing.T) {
	t.Parallel()
	fixture, events, original := shiftFixture(t)
	a := bytes.SplitAfterN(original, []byte{'\n'}, 4)
	fork := writeShiftHistory(t, t.TempDir(), [][]byte{events[0], event(22), event(33), event(44)})
	b := bytes.SplitAfterN(fork, []byte{'\n'}, 4)
	if !bytes.Equal(a[0], b[0]) || bytes.Equal(a[1], b[1]) {
		t.Fatal("expected histories to diverge at record 2")
	}
	mirrored := [][]byte{readShiftMirrorRow(t, fixture, 2), readShiftMirrorRow(t, fixture, 3)}
	if len(mirrored[0]) == 0 || len(mirrored[1]) == 0 {
		t.Fatal("missing original mirror records 2 or 3")
	}
	for _, tc := range []struct {
		name string
		tail []byte
	}{
		{"returns-to-mirror", slices.Concat(b[1], a[1], a[3])},
		{"continues-fork", slices.Concat(b[1], b[1], b[2], b[3])},
		{"valid-file", slices.Concat(b[1], b[2], b[3])},
		{"valid-file-at-mirror-head", slices.Concat(b[1], b[2])},
		{"valid-file-torn-tail", slices.Concat(b[1], []byte(`{"seq":3`))},
	} {
		for mode, open := range map[string]shiftOpener{"exclusive": mustOpen, "shared": mustOpenShared} {
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				dir := writeShiftCase(t, fixture, slices.Concat(a[0], tc.tail))
				requireShiftDamageTwice(t, open, dir, events[:1], tc.tail)
				requireShiftBranchEvidence(t, dir, mirrored, a[1:3])
			})
		}
	}
}

func TestRepairShiftReportsGarbledFinalLineDespiteMirror(t *testing.T) {
	t.Parallel()
	fixture := t.TempDir()
	events := numberedEvents(4)
	rows := bytes.SplitAfterN(writeShiftHistory(t, fixture, events), []byte{'\n'}, 4)
	garbled := []byte("garbled\n")
	for _, tc := range []struct {
		name string
		kept []byte
		tail []byte
	}{
		{"separate", rows[0], slices.Concat(garbled, rows[2], garbled)},
		{"adjacent", slices.Concat(rows[0], rows[1]), slices.Concat(garbled, garbled)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeShiftCase(t, fixture, slices.Concat(tc.kept, tc.tail))
			requireShiftDamageTwice(t, mustOpen, dir, events, tc.tail)
		})
	}
}

func TestRepairShiftIgnoresInvalidMirrorRow(t *testing.T) {
	t.Parallel()
	fixture := t.TempDir()
	events := numberedEvents(4)
	original := writeShiftHistory(t, fixture, events)
	rows := bytes.SplitAfterN(original, []byte{'\n'}, 4)
	corruptMirrorSessionHash(t, fixture, "s", 2)
	t.Run("without-repeat", func(t *testing.T) {
		dir := writeShiftCase(t, fixture, slices.Concat(rows[0], rows[1], []byte("garbled\n"), rows[2]))
		requireShiftRecovery(t, dir, events, original)
	})
	t.Run("with-repeat", func(t *testing.T) {
		dir := writeShiftCase(t, fixture, slices.Concat(rows[0], rows[1], rows[2], rows[2]))
		requireShiftDamageTwice(t, mustOpen, dir, events[:3], rows[2])
		requireShiftEvidence(t, dir, rows[3])
	})
}

func TestRepairShiftInterruptedRepairKeepsDamage(t *testing.T) {
	t.Parallel()
	fixture, events, original := shiftFixture(t)
	a := bytes.SplitAfterN(original, []byte{'\n'}, 4)
	fork := writeShiftHistory(t, t.TempDir(), [][]byte{events[0], event(22), event(33), event(44)})
	b := bytes.SplitAfterN(fork, []byte{'\n'}, 4)
	c := bytes.SplitAfterN(writeShiftHistory(t, t.TempDir(), [][]byte{events[0], events[1], event(33)}), []byte{'\n'}, 3)
	garbled := []byte("garbled\n")
	for _, tc := range []struct {
		name   string
		tail   []byte
		prefix int
	}{
		{"fork-before-bad-line", slices.Concat(b[1], b[1], b[2], b[3]), 1},
		{"fork-in-valid-file", slices.Concat(b[1], b[2], b[3]), 1},
		{"damage-after-restored-line", slices.Concat(garbled, a[2], bytes.Replace(a[3], events[3], event(9), 1)), 3},
		{"uncovered-repeat", slices.Concat(garbled, a[1], a[2], a[3], a[3]), 4},
		{"fork-after-covered-repeat", slices.Concat(a[0], a[1], c[2], c[2]), 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeShiftCase(t, fixture, slices.Concat(a[0], tc.tail))
			interruptShiftRewrite(t, dir)
			requireShiftDamageTwice(t, mustOpen, dir, events[:tc.prefix], tc.tail)
		})
	}
}

func interruptShiftRewrite(t *testing.T, dir string) {
	t.Helper()
	blocked := journalFile(dir) + ".tmp"
	if err := os.Mkdir(blocked, 0o700); err != nil {
		t.Fatal(err)
	}
	before := readFile(t, journalFile(dir))
	if store, err := Open(dir); err == nil {
		closeStore(t, store)
		t.Fatal("Open succeeded while the journal rewrite was blocked")
	}
	if !bytes.Equal(readFile(t, journalFile(dir)), before) {
		t.Fatal("interrupted repair changed the journal")
	}
	if err := os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
}

func TestRepairShiftRepeatsRepairAfterEmptyMarker(t *testing.T) {
	t.Parallel()
	fixture, events, original := shiftFixture(t)
	a := bytes.SplitAfterN(original, []byte{'\n'}, 4)
	fork := writeShiftHistory(t, t.TempDir(), [][]byte{events[0], event(22)})
	dir := writeShiftCase(t, fixture, fork)
	writeFile(t, filepath.Join(filepath.Dir(journalFile(dir)), "damaged"), nil)
	for range 2 {
		store := mustOpen(t, dir)
		requireShiftDamage(t, store, events[:1])
		closeStore(t, store)
		requireShiftEvidence(t, dir, fork[len(a[0]):])
		requireShiftEvidence(t, dir, slices.Concat(a[1], a[2]))
	}
}

type shiftOpener func(*testing.T, string) *Store

func requireShiftDamageTwice(t *testing.T, open shiftOpener, dir string, prefix [][]byte, tail []byte) {
	t.Helper()
	for range 2 {
		store := open(t, dir)
		requireShiftDamage(t, store, prefix)
		closeStore(t, store)
		requireShiftEvidence(t, dir, tail)
	}
}

func TestRepairShiftRepairsRepeatOnlyWithMirrorCoverage(t *testing.T) {
	t.Parallel()
	events := numberedEvents(4)
	original := writeShiftHistory(t, t.TempDir(), events)
	rows := bytes.SplitAfterN(original, []byte{'\n'}, 4)
	tail := slices.Concat(rows[1], rows[2], rows[3])
	data := slices.Concat(rows[0], rows[1], tail)
	for _, tc := range []struct {
		name     string
		mirrored int
		corrupt  uint64
		damaged  bool
	}{
		{"complete-mirror", 4, 0, false},
		{"mirror-behind", 3, 0, false},
		{"mirror-ends-at-repeat", 2, 0, false},
		{"unverified-row-3", 4, 3, false},
		{"unverified-row-4", 4, 4, false},
		{"mirror-ends-before-repeat", 1, 0, true},
		{"unverified-row-1", 4, 1, true},
		{"unverified-row-2", 4, 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeShiftHistory(t, dir, events[:tc.mirrored])
			if tc.corrupt > 0 {
				corruptMirrorSessionHash(t, dir, "s", tc.corrupt)
			}
			writeFile(t, journalFile(dir), data)
			if tc.damaged {
				requireShiftDamageTwice(t, mustOpen, dir, events[:2], tail)
				return
			}
			requireShiftRecovery(t, dir, events, original)
		})
	}
	t.Run("no-mirror", func(t *testing.T) {
		requireShiftDamageTwice(t, mustOpen, writeUnmirroredJournal(t, data), events[:2], tail)
	})
}

func TestRepairShiftReportsPartialMirrorSuffix(t *testing.T) {
	t.Parallel()
	fixture := t.TempDir()
	events := numberedEvents(5)
	original := writeShiftHistory(t, fixture, events)
	rows := bytes.SplitAfterN(original, []byte{'\n'}, 5)
	corruptMirrorSessionHash(t, fixture, "s", 4)
	for _, tc := range []struct {
		name string
		tail []byte
	}{
		{"missing-tail", nil},
		{"unreadable-tail", []byte("garbled\n")},
	} {
		for mode, open := range map[string]shiftOpener{"exclusive": mustOpen, "shared": mustOpenShared} {
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				dir := writeShiftCase(t, fixture, slices.Concat(rows[0], rows[1], tc.tail))
				requireShiftDamageTwice(t, open, dir, events[:2], tc.tail)
				requireShiftEvidence(t, dir, rows[2])
				requireShiftEvidence(t, dir, rows[4])
			})
		}
	}
}

func TestRepairShiftKeepsFileContinuationPastInvalidMirrorRow(t *testing.T) {
	t.Parallel()
	events := numberedEvents(4)
	for _, seq := range []uint64{3, 4} {
		t.Run(strconv.FormatUint(seq, 10), func(t *testing.T) {
			dir := t.TempDir()
			original := writeShiftHistory(t, dir, events)
			rows := bytes.SplitAfterN(original, []byte{'\n'}, 4)
			corruptMirrorSessionHash(t, dir, "s", seq)
			tail := slices.Concat([]byte("garbled\n"), rows[1], rows[2], rows[3])
			writeFile(t, journalFile(dir), slices.Concat(rows[0], tail))
			requireShiftDamageTwice(t, mustOpen, dir, events, tail)
		})
	}
}

func TestRepairShiftReportsUnaccountedUnreadableLine(t *testing.T) {
	t.Parallel()
	events := numberedEvents(4)
	original := writeShiftHistory(t, t.TempDir(), events)
	rows := bytes.SplitAfterN(original, []byte{'\n'}, 4)
	garbled := []byte("garbled\n")
	contiguous := slices.Concat(garbled, rows[1], []byte{'\n'}, rows[2], rows[3])
	twoGarbled := slices.Concat(garbled, garbled)
	for _, tc := range []struct {
		name     string
		mirrored int
		kept     []byte
		tail     []byte
		prefix   int
	}{
		{"contiguous", 4, rows[0], contiguous, 4},
		{"contiguous-without-mirror", 0, rows[0], contiguous, 4},
		{"final-after-duplicate", 4, original, slices.Concat(rows[3], garbled), 4},
		{"two-final-lines", 2, slices.Concat(rows[0], rows[1]), twoGarbled, 2},
		{"two-final-lines-without-mirror", 0, slices.Concat(rows[0], rows[1]), twoGarbled, 2},
		{"before-repeat", 3, rows[0], slices.Concat(rows[2], garbled, rows[2]), 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := slices.Concat(tc.kept, tc.tail)
			dir := writeUnmirroredJournal(t, data)
			if tc.mirrored > 0 {
				dir = t.TempDir()
				writeShiftHistory(t, dir, events[:tc.mirrored])
				writeFile(t, journalFile(dir), data)
			}
			requireShiftDamageTwice(t, mustOpen, dir, events[:tc.prefix], tc.tail)
		})
	}
}

func TestRepairShiftTreatsCorruptFinalSequenceAsTornTail(t *testing.T) {
	t.Parallel()
	fixture := t.TempDir()
	events := numberedEvents(5)
	kept := writeShiftHistory(t, fixture, events[:4])
	last, ok := bytes.CutPrefix(writeShiftHistory(t, t.TempDir(), events), kept)
	corrupt := bytes.Replace(last, []byte(`"seq":5`), []byte(`"seq":7`), 1)
	if !ok || bytes.Equal(corrupt, last) {
		t.Fatal("fifth record has no sequence 5 to corrupt")
	}
	data := slices.Concat(kept, corrupt)
	for name, dir := range map[string]string{
		"mirror-behind": writeShiftCase(t, fixture, data),
		"no-mirror":     writeUnmirroredJournal(t, data),
	} {
		t.Run(name, func(t *testing.T) {
			requireShiftRecovery(t, dir, events[:4], kept)
			requireShiftEvidence(t, dir, corrupt)
		})
	}
}

func TestRepairShiftReportsUnreadableLineBeforeEarlierRecord(t *testing.T) {
	t.Parallel()
	fixture := t.TempDir()
	events := numberedEvents(3)
	rows := bytes.SplitAfterN(writeShiftHistory(t, t.TempDir(), events), []byte{'\n'}, 3)
	writeShiftHistory(t, fixture, events[:2])
	corrupt := bytes.Replace(rows[2], events[2], event(9), 1)
	if bytes.Equal(corrupt, rows[2]) {
		t.Fatal("third record has no event to corrupt")
	}
	tail := slices.Concat(corrupt, rows[1])
	data := slices.Concat(rows[0], tail)
	for name, dir := range map[string]string{
		"mirror-behind": writeShiftCase(t, fixture, data),
		"no-mirror":     writeUnmirroredJournal(t, data),
	} {
		t.Run(name, func(t *testing.T) {
			requireShiftDamageTwice(t, mustOpen, dir, events[:2], tail)
		})
	}
}

func TestRepairShiftReportsUnreadableFinalLineAfterRepair(t *testing.T) {
	t.Parallel()
	fixture := t.TempDir()
	events := numberedEvents(4)
	rows := bytes.SplitAfterN(writeShiftHistory(t, t.TempDir(), events), []byte{'\n'}, 4)
	writeShiftHistory(t, fixture, events[:3])
	garbled := bytes.Replace(rows[1], events[1], event(9), 1)
	if bytes.Equal(garbled, rows[1]) {
		t.Fatal("second record has no event to corrupt")
	}
	for _, tc := range []struct{ name, before, after string }{
		{"head", `{"seq":`, `x"seq":`},
		{"sequence", `"seq":4`, `"seq":t`},
		{"prev", `"prev":"`, `"prev":"x`},
		{"crc-field", `"crc":"`, `"crc":"x`},
		{"event", string(events[3]), string(event(9))},
	} {
		corrupt := bytes.Replace(rows[3], []byte(tc.before), []byte(tc.after), 1)
		if bytes.Equal(corrupt, rows[3]) {
			t.Fatalf("fourth record has no %s to corrupt", tc.name)
		}
		for ending, final := range map[string][]byte{
			"terminated":   corrupt,
			"unterminated": bytes.TrimSuffix(corrupt, []byte{'\n'}),
		} {
			t.Run(tc.name+"/"+ending, func(t *testing.T) {
				tail := slices.Concat(garbled, rows[2], final)
				dir := writeShiftCase(t, fixture, slices.Concat(rows[0], tail))
				requireShiftDamageTwice(t, mustOpen, dir, events[:3], tail)
			})
		}
	}
}

func TestDamageMarkerSyncsSessionDirectory(t *testing.T) {
	t.Parallel()
	events := numberedEvents(3)
	fork := writeShiftHistory(t, t.TempDir(), [][]byte{events[0], events[1], event(33)})
	kept := writeShiftHistory(t, t.TempDir(), events[:2])
	for _, tc := range []struct {
		name   string
		data   []byte
		marked bool
	}{
		{"new-marker", fork, false},
		{"existing-marker", kept, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			sessionDir := filepath.Dir(journalFile(dir))
			store := mustOpen(t, dir)
			appendEvents(t, store, "s", len(events))
			writeFile(t, journalFile(dir), tc.data)
			if tc.marked {
				writeFile(t, filepath.Join(sessionDir, "damaged"), []byte("3\n"))
			}
			requireMarkerSyncBeforeReplace(t, store, sessionDir)
			requireShiftDamage(t, store, events[:2])
			closeStore(t, store)
		})
	}
}

func requireMarkerSyncBeforeReplace(t *testing.T, store *Store, sessionDir string) {
	t.Helper()
	synced := false
	store.dirSync = func(name string) error {
		seq, _, markerErr := readMarker(sessionDir)
		row, rowErr := fetchRowDB(store.mirror.db, "s", 3)
		synced = synced || name == sessionDir && seq == 3 && row.ok
		return errors.Join(markerErr, rowErr)
	}
	err := store.refreshOwned("s")
	store.dirSync = syncDir
	if err != nil {
		t.Fatalf("refreshOwned: %v", err)
	}
	if !synced {
		t.Fatal("session directory was not synced between the damage marker and the mirror replacement")
	}
	row, err := fetchRowDB(store.mirror.db, "s", 3)
	if err != nil || row.ok {
		t.Fatalf("mirror row 3 = %+v, %v; want it removed", row, err)
	}
}

func requireShiftBranchEvidence(t *testing.T, dir string, mirrored, rows [][]byte) {
	t.Helper()
	for i, before := range mirrored {
		if !bytes.Equal(readShiftMirrorRow(t, dir, uint64(i+2)), before) {
			requireShiftEvidence(t, dir, rows[i])
		}
	}
}

func requireShiftDamage(t *testing.T, store *Store, prefix [][]byte) {
	t.Helper()
	last := uint64(len(prefix))
	head, err := store.Status("s")
	if err != nil || head.Status != SessionDamaged || head.HeadSeq != last || head.DamagedSeq != last+1 {
		t.Fatalf("status = %+v, %v; want damage at %d after verified sequence %d", head, err, last+1, last)
	}
	err = replayShiftHistory(t, store, prefix)
	if damage, ok := errors.AsType[*DamageError](err); !ok || damage.Seq != last+1 {
		t.Fatalf("Replay = %v, want damage at %d", err, last+1)
	}
	if _, err := store.Append(t.Context(), "s", event(5)); err == nil {
		t.Fatal("damaged journal accepted an append")
	}
}

func requireShiftEvidence(t *testing.T, dir string, tail []byte) {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "quarantine", "s-*.bin"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range append(paths, journalFile(dir)) {
		if bytes.Contains(readFile(t, path), tail) {
			return
		}
	}
	t.Fatalf("record bytes missing from journal and quarantine: %s", tail)
}

func deleteMirrorFrom(t *testing.T, dir string, firstMissing int) {
	t.Helper()
	raw := openRawMirror(t, dir)
	batch := raw.NewBatch()
	if err := deleteMirrorRowsFrom(raw, batch, "s", firstMissing); err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	if err := batch.Commit(pebble.Sync); err != nil {
		_ = raw.Close()
		t.Fatalf("delete mirror rows: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
}

func deleteMirrorRowsFrom(raw *pebble.DB, batch *pebble.Batch, sid string, firstMissing int) error {
	for _, kind := range []byte{'e', 'i'} {
		prefix := sessionPrefix(kind, sid)
		lo := append(bytes.Clone(prefix), seqBytes(uint64(firstMissing))...) //nolint:gosec // test input is positive
		if err := batch.DeleteRange(lo, upperBound(prefix), nil); err != nil {
			return err
		}
	}
	prefix := sessionPrefix('i', sid)
	it, err := raw.NewIter(&pebble.IterOptions{LowerBound: prefix, UpperBound: upperBound(prefix)})
	if err != nil {
		return err
	}
	defer func() { _ = it.Close() }()
	for valid := it.First(); valid; valid = it.Next() {
		key := it.Key()
		seq := binary.BigEndian.Uint64(key[len(key)-8:])
		if seq < uint64(firstMissing) { //nolint:gosec // test input is positive
			continue
		}
		_, body, _ := bytes.Cut(it.Value(), []byte{0})
		for trigram := range trigrams(string(body)) {
			if err := batch.Delete(keyPosting(trigram, sid, seq), nil); err != nil {
				return err
			}
		}
	}
	return it.Error()
}

func requireDamageHead(t *testing.T, store *Store, headSeq uint64) {
	t.Helper()
	head, err := store.Status("s")
	if err != nil {
		t.Fatal(err)
	}
	if head.Status != SessionDamaged || head.DamagedSeq != 2 || head.HeadSeq != headSeq {
		t.Fatalf("head = %+v, want damage at seq 2 after %d", head, headSeq)
	}
}

func requireDamageReplay(t *testing.T, store *Store) {
	t.Helper()
	var prefix [][]byte
	replayErr := store.Replay("s", func(_ uint64, ev []byte) error {
		prefix = append(prefix, bytes.Clone(ev))
		return nil
	})
	damage, ok := errors.AsType[*DamageError](replayErr)
	if !ok || damage.Seq != 2 {
		t.Fatalf("Replay error = %v, want damage at seq 2", replayErr)
	}
	requireEvents(t, prefix, [][]byte{event(0)})
}

func TestJournalDamageWithoutMirror(t *testing.T) {
	dir := t.TempDir()
	store := mustOpen(t, dir)
	appendEvents(t, store, "s", 5)
	closeStore(t, store)
	offset := corruptSecondLine(t, journalFile(dir))
	deleteMirrorFrom(t, dir, 2)
	var logs bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previousLogger) })

	store = mustOpen(t, dir)
	requireDamageHead(t, store, 1)
	requireDamageReplay(t, store)
	if _, err := store.Append(context.Background(), "s", event(9)); err == nil {
		t.Fatal("damaged session accepted an append")
	}
	quarantineName := fmt.Sprintf("s-%d.bin", offset)
	wantLog := "journal: s: damaged at seq 2; quarantined at quarantine/" + quarantineName
	if !strings.Contains(logs.String(), wantLog) {
		t.Fatalf("log %q does not contain %q", logs.String(), wantLog)
	}
	if _, err := os.Stat(filepath.Join(dir, "quarantine", quarantineName)); err != nil {
		t.Fatal(err)
	}
	closeStore(t, store)
	store = mustOpen(t, dir)
	requireDamageHead(t, store, 1)
	closeStore(t, store)
}

type oversizedFixture struct {
	dir        string
	events     [][]byte
	original   []byte
	start      int
	quarantine []byte
}

func writeOversizedMiddle(t *testing.T) oversizedFixture {
	t.Helper()
	dir := t.TempDir()
	store := mustOpen(t, dir)
	events := appendEvents(t, store, "s", 3)
	appendEvents(t, store, "other", 2)
	closeStore(t, store)
	original := readFile(t, journalFile(dir))
	starts := lineStarts(original)
	_, firstHash := specLine(1, strings.Repeat("0", 64), event(0))
	oversized, _ := specLine(2, firstHash, paddedEvent(specLineLimit+1-specEnvelopeBytes))
	if len(oversized) != specLineLimit+1 {
		t.Fatalf("fixture line holds %d bytes, want %d", len(oversized), specLineLimit+1)
	}
	suffix := slices.Concat(oversized, original[starts[2]:])
	writeFile(t, journalFile(dir), slices.Concat(original[:starts[1]], suffix))
	return oversizedFixture{dir: dir, events: events, original: original, start: starts[1], quarantine: suffix}
}

func appendOwned(t *testing.T, store *Store, session string, ev []byte) (uint64, error) {
	t.Helper()
	if store.shared {
		defer mustRelease(t, mustLockOwnedSession(t, store, session))
	}
	return store.Append(t.Context(), session, ev)
}

func requireOtherWritable(t *testing.T, store *Store, want uint64) {
	t.Helper()
	seq, err := appendOwned(t, store, "other", event(9))
	if err != nil || seq != want {
		t.Fatalf("Append to the other thread = %d, %v; want %d, nil", seq, err, want)
	}
	if got := replayEvents(t, store, "other"); uint64(len(got)) != want {
		t.Fatalf("other thread replayed %d events, want %d", len(got), want)
	}
}

func (f oversizedFixture) requireQuarantined(t *testing.T) {
	t.Helper()
	path := filepath.Join(f.dir, "quarantine", fmt.Sprintf("s-%d.bin", f.start))
	if !bytes.Equal(readFile(t, path), f.quarantine) {
		t.Fatal("quarantined suffix differs from the original journal bytes")
	}
}

func TestOpenRestoresOversizedLineFromMirror(t *testing.T) {
	t.Parallel()
	for name, open := range map[string]shiftOpener{"exclusive": mustOpen, "shared": mustOpenShared} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fixture := writeOversizedMiddle(t)
			store := open(t, fixture.dir)
			requireOtherWritable(t, store, 3)
			requireHead(t, store, 3)
			requireEvents(t, replayEvents(t, store, "s"), fixture.events)
			if !bytes.Equal(readFile(t, journalFile(fixture.dir)), fixture.original) {
				t.Fatal("restored journal differs from the original")
			}
			fixture.requireQuarantined(t)
			if seq, err := appendOwned(t, store, "s", event(3)); err != nil || seq != 4 {
				t.Fatalf("Append to the restored thread = %d, %v; want 4, nil", seq, err)
			}
			closeStore(t, store)
		})
	}
}

func TestOpenKeepsPrefixBeforeUncoveredOversizedLine(t *testing.T) {
	t.Parallel()
	for name, open := range map[string]shiftOpener{"exclusive": mustOpen, "shared": mustOpenShared} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fixture := writeOversizedMiddle(t)
			deleteMirrorFrom(t, fixture.dir, 2)
			for want := uint64(3); want <= 5; want++ {
				store := open(t, fixture.dir)
				requireOtherWritable(t, store, want)
				requireDamageHead(t, store, 1)
				requireDamageReplay(t, store)
				if _, err := appendOwned(t, store, "s", event(9)); err == nil || err.Error() != "journal: thread s is damaged at seq 2" {
					t.Fatalf("Append to the damaged thread = %v, want damage at seq 2", err)
				}
				if !bytes.Equal(readFile(t, journalFile(fixture.dir)), fixture.original[:fixture.start]) {
					t.Fatal("damaged thread does not hold exactly its verified prefix")
				}
				closeStore(t, store)
			}
			fixture.requireQuarantined(t)
		})
	}
}

func TestOversizedLineBeforeLaterRecordMarksDamage(t *testing.T) {
	t.Parallel()
	first, firstHash := specLine(1, strings.Repeat("0", 64), event(0))
	second, secondHash := specLine(2, firstHash, event(1))
	oversized, _ := specLine(3, secondHash, paddedEvent(specLineLimit+1-specEnvelopeBytes))
	dir := writeUnmirroredJournal(t, slices.Concat(first, oversized, second))
	store := mustOpen(t, dir)
	requireShiftDamage(t, store, [][]byte{event(0), event(1)})
	closeStore(t, store)
}

func TestJournalGarbageDB(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store := mustOpen(t, dir)
	events := appendEvents(t, store, "s", 2)
	closeStore(t, store)
	if err := os.RemoveAll(filepath.Join(dir, "state.db")); err != nil {
		t.Fatalf("remove state.db: %v", err)
	}
	writeFile(t, filepath.Join(dir, "state.db"), []byte("garbage"))

	store = mustOpen(t, dir)
	requireEvents(t, replayEvents(t, store, "s"), events)
	entries, err := os.ReadDir(filepath.Join(dir, "quarantine"))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, entry := range entries {
		found = found || strings.HasPrefix(entry.Name(), "state-") && strings.HasSuffix(entry.Name(), ".db")
	}
	if !found {
		t.Fatal("corrupt database was not quarantined")
	}
	closeStore(t, store)
	t.Run("backup-reconciles-double-failure", testBackupReconciliation)
}

func TestBackupRecoveryTriesOlderCandidates(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store := mustOpen(t, dir)
	events := appendEvents(t, store, "s", 3)
	closeStore(t, store)
	old := time.Now().Add(-time.Hour)
	fresh := time.Now().Add(-time.Minute)
	stale := filepath.Join(dir, "state.db.bak.tmp.staged.0.1")
	if err := os.Rename(filepath.Join(dir, "state.db.bak"), stale); err != nil {
		t.Fatalf("move backup aside: %v", err)
	}
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"state.db.bak.tmp.staged.0.2", "state.db.bak.tmp.trash.0.3"} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(path, "CURRENT"), []byte("garbage"))
		if err := os.Chtimes(path, fresh, fresh); err != nil {
			t.Fatal(err)
		}
	}
	corruptSecondLine(t, journalFile(dir))
	if err := os.RemoveAll(filepath.Join(dir, "state.db")); err != nil {
		t.Fatalf("remove state.db: %v", err)
	}
	writeFile(t, filepath.Join(dir, "state.db"), []byte("garbage"))

	store = mustOpen(t, dir)
	requireEvents(t, replayEvents(t, store, "s"), events)
	closeStore(t, store)
}

func TestBackupRecoveryToleratesFallbackStatError(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store := mustOpen(t, dir)
	events := appendEvents(t, store, "s", 3)
	closeStore(t, store)
	old := filepath.Join(dir, "state.db.bak.old")
	if err := os.Symlink("state.db.bak.old", old); err != nil {
		t.Skipf("symlinks not permitted: %v", err)
	}
	corruptSecondLine(t, journalFile(dir))
	if err := os.RemoveAll(filepath.Join(dir, "state.db")); err != nil {
		t.Fatalf("remove state.db: %v", err)
	}
	writeFile(t, filepath.Join(dir, "state.db"), []byte("garbage"))

	store = mustOpen(t, dir)
	requireEvents(t, replayEvents(t, store, "s"), events)
	if err := os.Remove(old); err != nil {
		t.Fatal(err)
	}
	closeStore(t, store)
}

func TestRetireStaleStagingKeepsLivePeer(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	fresh := filepath.Join(dir, "state.db.bak.tmp.staged.0.1")
	stale := filepath.Join(dir, "state.db.bak.tmp.staged.0.2")
	for _, path := range []string{fresh, stale} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	aged := time.Now().Add(-time.Hour)
	if err := os.Chtimes(stale, aged, aged); err != nil {
		t.Fatal(err)
	}
	trash, err := retireStaleStaging(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatal("a live peer checkpoint was retired")
	}
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a stale checkpoint was kept")
	}
	if len(trash) != 1 {
		t.Fatalf("retired paths = %v", trash)
	}
}

type backupFixture struct {
	dir    string
	final  string
	staged string
	tmp    string
}

func staleBackupFixture(t *testing.T) backupFixture {
	fixture := backupFixture{dir: t.TempDir()}
	fixture.final = filepath.Join(fixture.dir, "state.db.bak")
	fixture.staged = filepath.Join(fixture.dir, "state.db.bak.tmp.staged.0.1")
	fixture.tmp = filepath.Join(fixture.dir, "state.db.bak.tmp")
	for _, path := range []string{fixture.final, fixture.staged} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	stale := time.Now().Add(-time.Hour)
	if err := os.Chtimes(fixture.staged, stale, stale); err != nil {
		t.Fatal(err)
	}
	return fixture
}

func TestInstallSkipsOutdatedCheckpoint(t *testing.T) {
	t.Parallel()
	fixture := staleBackupFixture(t)
	trash, err := installBackupLocked(fixture.dir, fixture.staged, fixture.tmp, syncDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(trash) != 0 {
		t.Fatalf("outdated install produced trash %v", trash)
	}
	if _, serr := os.Stat(fixture.staged); serr != nil {
		t.Fatal("skipped install consumed the staged checkpoint")
	}
}

func TestInstallProceedsPastFutureBackup(t *testing.T) {
	t.Parallel()
	fixture := staleBackupFixture(t)
	writeFile(t, filepath.Join(fixture.final, "MARKER"), []byte("backup"))
	writeFile(t, filepath.Join(fixture.staged, "STAGED"), []byte("staged"))
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(fixture.final, future, future); err != nil {
		t.Fatal(err)
	}
	if _, err := installBackupLocked(fixture.dir, fixture.staged, fixture.tmp, syncDir); err != nil {
		t.Fatal(err)
	}
	if _, serr := os.Stat(filepath.Join(fixture.final, "MARKER")); serr == nil {
		t.Fatal("future-dated backup blocked a fresh checkpoint")
	}
	if _, serr := os.Stat(filepath.Join(fixture.final, "STAGED")); serr != nil {
		t.Fatalf("fresh checkpoint was not installed: %v", serr)
	}
}

func TestBackupInstallRestoresSuperseded(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	old := filepath.Join(dir, "state.db.bak.old")
	if err := os.MkdirAll(old, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(old, "MARKER"), []byte("backup"))
	if _, err := installBackupLocked(dir,
		filepath.Join(dir, "state.db.bak.tmp.staged.0.9"),
		filepath.Join(dir, "state.db.bak.tmp"), syncDir); err == nil {
		t.Fatal("a missing staged checkpoint installed without error")
	}
	if _, err := os.Stat(filepath.Join(old, "MARKER")); err != nil {
		t.Fatalf("superseded fallback not restored: %v", err)
	}
}

func testBackupReconciliation(t *testing.T) {
	dir := t.TempDir()
	store := mustOpen(t, dir)
	events := appendEvents(t, store, "s", 5)
	closeStore(t, store)
	path := journalFile(dir)
	original := readFile(t, path)
	corruptSecondLine(t, path)
	if err := os.RemoveAll(filepath.Join(dir, "state.db")); err != nil {
		t.Fatalf("remove state.db: %v", err)
	}
	writeFile(t, filepath.Join(dir, "state.db"), []byte("garbage"))

	store = mustOpen(t, dir)
	requireEvents(t, replayEvents(t, store, "s"), events)
	if repaired := readFile(t, path); !bytes.Equal(repaired, original) {
		t.Fatal("backup-reconciled journal differs from the original")
	}
	closeStore(t, store)
}

func TestJournalRestoreTail(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store := mustOpen(t, dir)
	events := appendEvents(t, store, "s", 5)
	closeStore(t, store)
	path := journalFile(dir)
	original := readFile(t, path)
	truncated := bytes.Clone(original)
	for range 3 {
		last := bytes.LastIndexByte(truncated[:len(truncated)-1], '\n')
		truncated = truncated[:last+1]
	}
	writeFile(t, path, truncated)

	store = mustOpen(t, dir)
	requireEvents(t, replayEvents(t, store, "s"), events)
	if restored := readFile(t, path); !bytes.Equal(restored, original) {
		t.Fatal("restored journal differs from the original")
	}
	closeStore(t, store)
}

func TestJournalSecondOpen(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store := mustOpen(t, dir)
	second, err := Open(dir)
	if second != nil {
		closeStore(t, second)
	}
	requireHomeOwned(t, dir, err)
	closeStore(t, store)
	if _, err := os.Stat(filepath.Join(dir, "state.db.bak")); err != nil {
		t.Fatalf("clean close did not create a backup: %v", err)
	}
	store = mustOpen(t, dir)
	closeStore(t, store)
}

func TestJournalSyncfs(t *testing.T) {
	dir := t.TempDir()
	previousHook := syncfsHook
	t.Cleanup(func() { syncfsHook = previousHook })
	var paths []string
	syncfsHook = func(path string) error {
		paths = append(paths, path)
		return nil
	}
	t.Setenv("DALGONA_SYNCFS", dir)
	store := mustOpen(t, dir)
	seq, err := store.Append(context.Background(), "s", event(1))
	if err != nil || seq != 1 {
		t.Fatalf("Append seq = %d, err = %v", seq, err)
	}
	if len(paths) != 1 || paths[0] != dir {
		t.Fatalf("Syncfs paths = %v, want [%s]", paths, dir)
	}
	closeStore(t, store)
}

func TestAppendFileRetriesDirSync(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store := mustOpen(t, dir)
	calls := 0
	store.dirSync = func(string) error {
		calls++
		if calls == 1 {
			return errors.New("injected dir sync failure")
		}
		return nil
	}
	if _, err := store.Append(t.Context(), "s", event(0)); err == nil {
		t.Fatal("Append with failing dir sync succeeded")
	}
	if _, err := store.Append(t.Context(), "s", event(1)); err != nil {
		t.Fatalf("Append after sync recovery: %v", err)
	}
	if calls != 3 {
		t.Fatalf("dir sync calls = %d, want 3 (fail once, retry both dirs)", calls)
	}
	requireEvents(t, replayEvents(t, store, "s"), [][]byte{event(1)})
	closeStore(t, store)
}

func TestMirrorCloseRacesWithCalls(t *testing.T) {
	t.Parallel()
	m, err := openDB(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 50 {
				err := m.withDB(func(*pebble.DB) error { return nil })
				if err != nil && !errors.Is(err, errMirrorClosed) {
					t.Errorf("withDB: %v", err)
					return
				}
			}
		})
	}
	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	wg.Wait()
	if err := m.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}
