package journal

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestRepairMissingLineKeepsCommittedContinuation(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store := mustOpen(t, dir)
	want := [][]byte{event(0), event(1), event(2)}
	for i, ev := range want {
		requireAppend(t, store, uint64(i+1), ev)
	}
	if err := store.mirror.Close(); err != nil {
		t.Fatalf("close mirror: %v", err)
	}
	ev4 := event(3)
	requireAppendFails(t, store, 4, errMirrorClosed, ev4)
	want = append(want, ev4)
	_ = store.Close()

	lines := splitPhysicalLines(readFile(t, journalFile(dir)))
	if len(lines) != 4 {
		t.Fatalf("lines = %d, want 4", len(lines))
	}
	origLine4 := slices.Clone(lines[3])
	withoutSecond := slices.Concat(lines[0], lines[2], lines[3])
	writeFile(t, journalFile(dir), withoutSecond)

	firstOpen := mustOpen(t, dir)
	requireEvents(t, replayEvents(t, firstOpen, "s"), want)
	requireHead(t, firstOpen, 4)
	repairedLines := splitPhysicalLines(readFile(t, journalFile(dir)))
	if len(repairedLines) != 4 || !bytes.Equal(repairedLines[3], origLine4) {
		t.Fatalf("repaired line 4 changed")
	}
	closeStore(t, firstOpen)

	secondOpen := mustOpen(t, dir)
	requireEvents(t, replayEvents(t, secondOpen, "s"), want)
	requireHead(t, secondOpen, 4)
	ev5 := event(4)
	requireAppend(t, secondOpen, 5, ev5)
	want = append(want, ev5)
	requireEvents(t, replayEvents(t, secondOpen, "s"), want)
	closeStore(t, secondOpen)
}

func TestRepairDuplicatedLineAndAmbiguousContinuation(t *testing.T) {
	t.Parallel()
	t.Run("duplicate-with-valid-continuation", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		store := mustOpen(t, dir)
		want := [][]byte{event(0), event(1), event(2)}
		for i, ev := range want {
			requireAppend(t, store, uint64(i+1), ev)
		}
		if err := store.mirror.Close(); err != nil {
			t.Fatalf("close mirror: %v", err)
		}
		ev4 := event(3)
		requireAppendFails(t, store, 4, errMirrorClosed, ev4)
		want = append(want, ev4)
		_ = store.Close()

		lines := splitPhysicalLines(readFile(t, journalFile(dir)))
		duplicated := slices.Concat(lines[0], lines[1], lines[1], lines[2], lines[3])
		writeFile(t, journalFile(dir), duplicated)

		reopened := mustOpen(t, dir)
		requireEvents(t, replayEvents(t, reopened, "s"), want)
		requireHead(t, reopened, 4)
		closeStore(t, reopened)
	})

	t.Run("ambiguous-unmirrored-continuation-stays-damaged", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		store := mustOpen(t, dir)
		wantPrefix := [][]byte{event(0), event(1)}
		requireAppend(t, store, 1, wantPrefix[0])
		requireAppend(t, store, 2, wantPrefix[1])
		closeStore(t, store)

		lines := splitPhysicalLines(readFile(t, journalFile(dir)))
		env2, ok := parseEnvelope(bytes.TrimSuffix(lines[1], []byte{'\n'}))
		if !ok {
			t.Fatal("parse line 2 failed")
		}
		forkA, _ := specLine(3, env2.hash, []byte(`{"type":"test","branch":"a"}`))
		forkB, _ := specLine(3, env2.hash, []byte(`{"type":"test","branch":"b"}`))
		writeFile(t, journalFile(dir), slices.Concat(lines[0], lines[1], lines[1], forkA, forkB))

		for range 2 {
			reopened := mustOpen(t, dir)
			assertDamagedPrefix(t, reopened, "s", wantPrefix, 3)
			closeStore(t, reopened)
		}
	})
}

func TestRepairCorruptDuplicateKeepsVerifiedContinuation(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store := mustOpen(t, dir)
	want := [][]byte{event(0), event(1)}
	for i, ev := range want {
		requireAppend(t, store, uint64(i+1), ev)
	}
	if err := store.mirror.Close(); err != nil {
		t.Fatalf("close mirror: %v", err)
	}
	requireAppendFails(t, store, 3, errMirrorClosed, event(2))
	want = append(want, event(2))
	_ = store.Close()

	lines := splitPhysicalLines(readFile(t, journalFile(dir)))
	if len(lines) != 3 {
		t.Fatalf("lines = %d, want 3", len(lines))
	}
	corrupt := slices.Clone(lines[2])
	marker := []byte(`,"crc":"`)
	at := bytes.Index(corrupt, marker)
	if at < 0 {
		t.Fatal("record has no crc field")
	}
	at += len(marker)
	if corrupt[at] == '0' {
		corrupt[at] = '1'
	} else {
		corrupt[at] = '0'
	}
	writeFile(t, journalFile(dir), slices.Concat(lines[0], lines[2], corrupt))

	reopened := mustOpen(t, dir)
	assertDamagedPrefix(t, reopened, "s", want, 4)
	closeStore(t, reopened)
}

func TestOversizedRecordIsolatedToOwnThread(t *testing.T) { //nolint:cyclop,gocognit // serialized corruption scenarios share one journal fixture narrative
	t.Parallel()
	t.Run("full-mirror-recovers-and-sibling-stays-writable", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		store := mustOpen(t, dir)
		wantS := [][]byte{event(0), event(1), event(2)}
		for i, ev := range wantS {
			requireAppend(t, store, uint64(i+1), ev)
		}
		if _, err := store.Append(context.Background(), "other", event(10)); err != nil {
			t.Fatalf("append other: %v", err)
		}
		closeStore(t, store)

		lines := splitPhysicalLines(readFile(t, journalFile(dir)))
		overlong := append(bytes.Repeat([]byte{'x'}, maxLine+1), '\n')
		writeFile(t, journalFile(dir), slices.Concat(lines[0], overlong, lines[2]))

		reopened := mustOpen(t, dir)
		requireEvents(t, replayEvents(t, reopened, "s"), wantS)
		requireHead(t, reopened, 3)
		if seq, err := reopened.Append(context.Background(), "other", event(11)); err != nil || seq != 2 {
			t.Fatalf("append other = %d, %v; want 2, nil", seq, err)
		}
		closeStore(t, reopened)
	})

	t.Run("missing-mirror-isolates-damage-to-affected-thread", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		store := mustOpen(t, dir)
		requireAppend(t, store, 1, event(0))
		if _, err := store.Append(context.Background(), "other", event(10)); err != nil {
			t.Fatalf("append other: %v", err)
		}
		if err := store.mirror.Close(); err != nil {
			t.Fatalf("close mirror: %v", err)
		}
		requireAppendFails(t, store, 2, errMirrorClosed, event(1))
		requireAppendFails(t, store, 3, errMirrorClosed, event(2))
		_ = store.Close()

		lines := splitPhysicalLines(readFile(t, journalFile(dir)))
		overlong := append(bytes.Repeat([]byte{'x'}, maxLine+1), '\n')
		writeFile(t, journalFile(dir), slices.Concat(lines[0], overlong, lines[2]))

		for i := range 2 {
			reopened := mustOpen(t, dir)
			assertDamagedPrefix(t, reopened, "s", [][]byte{event(0)}, 2)
			if seq, err := reopened.Append(context.Background(), "other", event(20+i)); err != nil || seq != uint64(i+2) {
				t.Fatalf("append other on open %d = %d, %v", i, seq, err)
			}
			closeStore(t, reopened)
		}
	})
}

func TestRepairRefusesUnlinkedGapBeyondMirrorHead(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store := mustOpen(t, dir)
	want := [][]byte{event(0), event(1), event(2)}
	for i, ev := range want {
		requireAppend(t, store, uint64(i+1), ev)
	}
	closeStore(t, store)

	lines := splitPhysicalLines(readFile(t, journalFile(dir)))
	env3, ok := parseEnvelope(bytes.TrimSuffix(lines[2], []byte{'\n'}))
	if !ok {
		t.Fatal("parse line 3 failed")
	}
	_, hash4 := specLine(4, env3.hash, event(3))
	line5, _ := specLine(5, hash4, event(4))
	writeFile(t, journalFile(dir), slices.Concat(lines[0], lines[2], line5))

	reopened := mustOpen(t, dir)
	assertDamagedPrefix(t, reopened, "s", want, 4)
	closeStore(t, reopened)
}

func TestRepairIgnoresWrongLinkDuplicateAfterVerifiedContinuation(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store := mustOpen(t, dir)
	mirrored := [][]byte{event(0), event(1), event(2)}
	for i, ev := range mirrored {
		requireAppend(t, store, uint64(i+1), ev)
	}
	if err := store.mirror.Close(); err != nil {
		t.Fatalf("close mirror: %v", err)
	}
	continuationEvent := event(3)
	requireAppendFails(t, store, 4, errMirrorClosed, continuationEvent)
	_ = store.Close()

	lines := splitPhysicalLines(readFile(t, journalFile(dir)))
	wrongLink, _ := specLine(4, genesisPrev, []byte(`{"type":"test","branch":"wrong-link"}`))
	writeFile(t, journalFile(dir), slices.Concat(lines[0], lines[1], lines[1], lines[2], lines[3], wrongLink))

	reopened := mustOpen(t, dir)
	requireEvents(t, replayEvents(t, reopened, "s"), append(mirrored, continuationEvent))
	requireHead(t, reopened, 4)
	closeStore(t, reopened)
}

func TestRepairAcceptsCRCOnlyDamageCoveredByMirror(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store := mustOpen(t, dir)
	mirrored := [][]byte{event(0), event(1), event(2)}
	for i, ev := range mirrored {
		requireAppend(t, store, uint64(i+1), ev)
	}
	if err := store.mirror.Close(); err != nil {
		t.Fatalf("close mirror: %v", err)
	}
	tailEvent := event(3)
	requireAppendFails(t, store, 4, errMirrorClosed, tailEvent)
	_ = store.Close()

	lines := splitPhysicalLines(readFile(t, journalFile(dir)))
	lines[1] = corruptCRCField(t, lines[1])
	lines[2] = corruptCRCField(t, lines[2])
	writeFile(t, journalFile(dir), slices.Concat(lines[0], lines[1], lines[2], lines[3]))

	reopened := mustOpen(t, dir)
	requireEvents(t, replayEvents(t, reopened, "s"), append(mirrored, tailEvent))
	requireHead(t, reopened, 4)
	closeStore(t, reopened)
}

func corruptCRCField(t *testing.T, line []byte) []byte {
	t.Helper()
	out := slices.Clone(line)
	marker := []byte(`,"crc":"`)
	at := bytes.Index(out, marker)
	if at < 0 {
		t.Fatal("record has no crc field")
	}
	at += len(marker)
	if out[at] == '0' {
		out[at] = '1'
	} else {
		out[at] = '0'
	}
	return out
}

func TestSharedReplayTypesCompleteOversizedRecordAsDamage(t *testing.T) {
	t.Parallel()
	line1, hash1 := specLine(1, genesisPrev, event(0))
	line2, _ := specLine(2, hash1, event(1))
	overlong := append(bytes.Repeat([]byte{'x'}, maxLine+1), '\n')
	data := slices.Concat(line1, overlong, line2)
	var replayed int
	cursor := replayCursor{
		session:  "s",
		seq:      1,
		prevHash: genesisPrev,
		openTail: true,
		fn: func(uint64, []byte) error {
			replayed++
			return nil
		},
	}
	err := replayStream(bytes.NewReader(data), nil, int64(len(data)), &cursor)
	if replayed != 1 {
		t.Fatalf("replayed = %d, want valid prefix length 1", replayed)
	}
	damage, ok := errors.AsType[*DamageError](err)
	if !ok || damage.Seq != 2 {
		t.Fatalf("Replay err = %v, want DamageError at seq 2", err)
	}
}

func TestJournalReadErrorRemainsVisibleWithoutRewrite(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store := mustOpen(t, dir)
	requireAppend(t, store, 1, event(0))
	requireAppend(t, store, 2, event(1))
	closeStore(t, store)

	path := journalFile(dir)
	before := readFile(t, path)
	injected := errors.New("injected journal read failure")
	_, err := openWithHook(dir, false, func(target string) (io.ReadCloser, int64, error) {
		if target == path {
			return io.NopCloser(&failingReader{err: injected}), int64(len(before)), nil
		}
		file, openErr := os.Open(target)
		if openErr != nil {
			return nil, 0, openErr
		}
		info, statErr := file.Stat()
		if statErr != nil {
			_ = file.Close()
			return nil, 0, statErr
		}
		return file, info.Size(), nil
	})
	if !errors.Is(err, injected) {
		t.Fatalf("openWithHook err = %v, want %v", err, injected)
	}
	if !bytes.Equal(readFile(t, path), before) {
		t.Fatal("journal was rewritten on read error")
	}
	if _, statErr := os.Stat(filepath.Join(dir, "sessions", "s", "damaged")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("damaged marker created on read error: %v", statErr)
	}
}

func TestSharedStatusConsistentAfterMirrorPublishFailure(t *testing.T) { //nolint:cyclop // shared-status regression requires ordered mirror failure and peer checks
	t.Parallel()
	dir := t.TempDir()
	writer := mustOpenShared(t, dir)
	defer closeStore(t, writer)
	unlock := mustLockOwnedSession(t, writer, "s")
	defer func() {
		if err := unlock(); err != nil {
			t.Fatalf("unlock: %v", err)
		}
	}()

	requireAppend(t, writer, 1, event(0))
	savedMirror := writer.mirror
	closedMirror, err := openUsableDB(filepath.Join(t.TempDir(), "closed.db"))
	if err != nil {
		t.Fatalf("openUsableDB: %v", err)
	}
	_ = closedMirror.Close()
	writer.mirror = closedMirror

	requireAppendFails(t, writer, 2, errMirrorClosed, event(1))
	writer.mirror = savedMirror

	status, err := writer.Status("s")
	if err != nil || status.HeadSeq != 2 || status.Status != SessionOK {
		t.Fatalf("Status = %+v, %v; want HeadSeq=2 ok", status, err)
	}
	heads, err := writer.Sessions()
	if err != nil || len(heads) != 1 || heads[0] != status {
		t.Fatalf("Sessions = %+v, %v; want [%+v]", heads, err, status)
	}
	requireEvents(t, replayEvents(t, writer, "s"), [][]byte{event(0), event(1)})

	requireAppend(t, writer, 3, event(2))

	peer := mustOpenShared(t, dir)
	defer closeStore(t, peer)
	want := [][]byte{event(0), event(1), event(2)}
	requireEvents(t, replayEvents(t, peer, "s"), want)
	peerStatus, err := peer.Status("s")
	if err != nil || peerStatus.HeadSeq != 3 || peerStatus.Status != SessionOK {
		t.Fatalf("peer Status = %+v, %v; want HeadSeq=3 ok", peerStatus, err)
	}
}

func TestSharedStatusPreservesLaterPeerHeadAndDamage(t *testing.T) { //nolint:cyclop // shared-status regression requires ordered peer and damage checks
	t.Parallel()
	dir := t.TempDir()
	storeA := mustOpenShared(t, dir)
	defer closeStore(t, storeA)
	storeB := mustOpenShared(t, dir)
	defer closeStore(t, storeB)

	unlockA := mustLockOwnedSession(t, storeA, "s")
	requireAppend(t, storeA, 1, event(0))
	if err := unlockA(); err != nil {
		t.Fatalf("unlockA: %v", err)
	}

	unlockB := mustLockOwnedSession(t, storeB, "s")
	if _, err := storeB.Append(context.Background(), "s", event(1), event(2)); err != nil {
		t.Fatalf("storeB append: %v", err)
	}
	if err := unlockB(); err != nil {
		t.Fatalf("unlockB: %v", err)
	}

	headA, err := storeA.Status("s")
	if err != nil || headA.HeadSeq != 3 || headA.Status != SessionOK {
		t.Fatalf("storeA Status = %+v, %v; want HeadSeq=3 ok", headA, err)
	}

	if markerErr := writeMarker(storeB.sessionDir("s"), 4); markerErr != nil {
		t.Fatalf("writeMarker: %v", markerErr)
	}
	if upsertErr := upsertSession(storeB.mirror, "s", string(SessionDamaged), 3); upsertErr != nil {
		t.Fatalf("upsertSession: %v", upsertErr)
	}
	damagedHead, err := storeA.Status("s")
	if err != nil || damagedHead.Status != SessionDamaged || damagedHead.HeadSeq != 3 || damagedHead.DamagedSeq != 4 {
		t.Fatalf("storeA damaged Status = %+v, %v; want HeadSeq=3 damaged@4", damagedHead, err)
	}
}

type failingReader struct {
	err error
}

func (r *failingReader) Read([]byte) (int, error) {
	return 0, r.err
}

func splitPhysicalLines(data []byte) [][]byte {
	var out [][]byte
	for len(data) > 0 {
		idx := bytes.IndexByte(data, '\n')
		if idx < 0 {
			out = append(out, slices.Clone(data))
			break
		}
		out = append(out, slices.Clone(data[:idx+1]))
		data = data[idx+1:]
	}
	return out
}

func assertDamagedPrefix(t *testing.T, store *Store, session string, want [][]byte, wantDamagedSeq uint64) {
	t.Helper()
	var got [][]byte
	err := store.Replay(session, func(_ uint64, ev []byte) error {
		got = append(got, slices.Clone(ev))
		return nil
	})
	var dmg *DamageError
	if !errors.As(err, &dmg) || dmg.Seq != wantDamagedSeq {
		t.Fatalf("Replay(%s) err = %v, want DamageError at seq %d", session, err, wantDamagedSeq)
	}
	requireEvents(t, got, want)
	head, statusErr := store.Status(session)
	if statusErr != nil || head.Status != SessionDamaged || head.DamagedSeq != wantDamagedSeq {
		t.Fatalf("Status(%s) = %+v, %v; want damaged@%d", session, head, statusErr, wantDamagedSeq)
	}
	if _, appendErr := store.Append(context.Background(), session, []byte(fmt.Sprintf(`{"type":%q}`, strings.Repeat("z", 4)))); appendErr == nil {
		t.Fatalf("Append(%s) succeeded on damaged session", session)
	}
}
