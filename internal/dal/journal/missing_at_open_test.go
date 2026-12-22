package journal

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMissingJournalAtOpen(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		open      func(*testing.T, string) *Store
		directory bool
	}{
		{"file", mustOpen, false},
		{"directory", mustOpen, true},
		{"shared-file", mustOpenShared, false},
		{"shared-directory", mustOpenShared, true},
	} {
		t.Run(tc.name, func(t *testing.T) { checkMissingJournalAtOpen(t, tc.open, tc.directory) })
	}
}

func checkMissingJournalAtOpen(t *testing.T, open func(*testing.T, string) *Store, directory bool) {
	t.Helper()
	dir := t.TempDir()
	store := mustOpen(t, dir)
	appendEvents(t, store, "s", 3)
	closeStore(t, store)
	removeJournal(t, dir, directory)

	reopened := open(t, dir)
	assertMissingJournalRefused(t, reopened)
}

func removeJournal(t *testing.T, dir string, directory bool) {
	t.Helper()
	path := journalFile(dir)
	if directory {
		path = filepath.Dir(path)
	}
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
}

func assertMissingJournalRefused(t *testing.T, reopened *Store) {
	t.Helper()
	if err := reopened.Replay("s", nil); err == nil || err.Error() != "journal: thread s journal missing" {
		t.Errorf("Replay = %v, want missing journal error", err)
	}
	seq, err := reopened.Append(t.Context(), "s", event(3))
	if err == nil || err.Error() != "journal: thread s is damaged at seq 1" || seq != 3 {
		t.Errorf("Append = %d, %v, want head 3 and damage at seq 1", seq, err)
	}
	assertDamagedHead(t, reopened)
}

func assertDamagedHead(t *testing.T, reopened *Store) {
	t.Helper()
	head, err := reopened.Status("s")
	if err != nil || head.Status != SessionDamaged || head.HeadSeq != 3 || head.DamagedSeq != 1 {
		t.Errorf("Status = %+v, %v, want damaged head 3 at seq 1", head, err)
	}
}

func TestMissingJournalSurvivesMirrorRebuild(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store := mustOpen(t, dir)
	appendEvents(t, store, "s", 3)
	appendEvents(t, store, "other", 2)
	closeStore(t, store)
	if err := os.Remove(journalFile(dir)); err != nil {
		t.Fatal(err)
	}
	corruptMirrorSessionHash(t, dir, "other", 1)

	for range 2 {
		reopened := mustOpen(t, dir)
		if err := reopened.Replay("s", nil); err == nil || err.Error() != "journal: thread s journal missing" {
			t.Fatalf("Replay = %v, want missing journal error", err)
		}
		if seq, err := reopened.Append(t.Context(), "s", event(3)); err == nil || seq != 3 {
			t.Fatalf("Append = %d, %v, want refusal at head 3", seq, err)
		}
		closeStore(t, reopened)
	}
}
