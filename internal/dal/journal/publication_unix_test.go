//go:build unix

package journal

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func replaceJournalWithPipe(t *testing.T, path string) (restore func()) {
	t.Helper()
	kept := path + ".kept"
	if err := os.Rename(path, kept); err != nil {
		t.Fatalf("keep journal: %v", err)
	}
	if err := unix.Mkfifo(path, 0o600); err != nil {
		t.Fatalf("Mkfifo: %v", err)
	}
	return func() {
		t.Helper()
		if err := os.Rename(kept, path); err != nil {
			t.Fatalf("restore journal: %v", err)
		}
	}
}

func awaitPipeReader(t *testing.T, path string, within time.Duration) *os.File {
	t.Helper()
	deadline := time.After(within)
	for {
		writer, err := os.OpenFile(path, os.O_WRONLY|unix.O_NONBLOCK, 0)
		if err == nil {
			return writer
		}
		if !errors.Is(err, unix.ENXIO) {
			t.Fatalf("open pipe writer: %v", err)
		}
		select {
		case <-deadline:
			return nil
		case <-time.After(time.Millisecond):
		}
	}
}

func TestStatusReadsTheJournalWithoutTheMirrorLock(t *testing.T) {
	t.Parallel()
	writer := newUnpublishedWriter(t)
	gate, err := lockGateBounded(filepath.Join(writer.dir, "state.db.lock"), mirrorOpenWait)
	if err != nil {
		t.Fatalf("take the mirror lock: %v", err)
	}
	path := journalFile(writer.dir)
	restore := replaceJournalWithPipe(t, path)
	answered := make(chan error, 1)
	go func() {
		_, err := writer.store.Status("s")
		answered <- err
	}()

	pipe := awaitPipeReader(t, path, mirrorOpenWait-time.Second)
	restore()
	if pipe != nil {
		if err := pipe.Close(); err != nil {
			t.Errorf("close pipe: %v", err)
		}
	}
	if err := releaseGate(gate); err != nil {
		t.Errorf("release the mirror lock: %v", err)
	}
	if err := <-answered; err != nil {
		t.Errorf("Status: %v", err)
	}
	if pipe == nil {
		t.Fatal("Status did not read the journal while another owner held the mirror lock")
	}
	mustRelease(t, writer.release)
}
