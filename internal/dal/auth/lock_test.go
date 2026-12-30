package auth_test

import (
	"bufio"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/auth"
)

const (
	lockChild = "DALGONA_TEST_LOCK_CHILD"
	lockWait  = 30 * time.Second
)

func TestTryLockHomePassesToTheNextProcessAfterItsHolderDies(t *testing.T) {
	if os.Getenv(lockChild) != "" {
		holdLockUntilKilled()
		return
	}
	dir := t.TempDir()
	child := startLockHolder(t, dir)
	killLockHolder(t, child)
	release, owned, err := auth.TryLockHome(dir)
	if err != nil || !owned {
		t.Fatalf("after the holder died without cleanup: owned %v, err %v, want the lock", owned, err)
	}
	if err = release(); err != nil {
		t.Fatal(err)
	}
}

func holdLockUntilKilled() {
	if _, owned, err := auth.TryLockHome(os.Getenv(lockChild)); err != nil || !owned {
		os.Exit(3)
	}
	if _, err := os.Stdout.WriteString("locked\n"); err != nil {
		os.Exit(1)
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
	os.Exit(4)
}

func startLockProcess(t *testing.T, dir string) (*exec.Cmd, io.ReadCloser) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := exec.CommandContext(t.Context(), exe, "-test.run=^TestTryLockHomePassesToTheNextProcessAfterItsHolderDies$")
	child.Env = append(os.Environ(), lockChild+"="+dir)
	out, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdin, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stdin.Close() })
	if err = child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() })
	killer := time.AfterFunc(lockWait, func() { _ = child.Process.Kill() })
	t.Cleanup(func() { _ = killer.Stop() })
	return child, out
}

func startLockHolder(t *testing.T, dir string) *exec.Cmd {
	t.Helper()
	child, out := startLockProcess(t, dir)
	if line, err := bufio.NewReader(out).ReadString('\n'); err != nil || strings.TrimSpace(line) != "locked" {
		t.Fatalf("the first process reported %q (%v), want it to hold the lock", line, err)
	}
	if second, owned, err := auth.TryLockHome(dir); err != nil || owned || second != nil {
		t.Fatalf("while the first process lives: owned %v, err %v, release given %v, want none of them", owned, err, second != nil)
	}
	return child
}

func killLockHolder(t *testing.T, child *exec.Cmd) {
	t.Helper()
	if err := child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := child.Wait(); err == nil || child.ProcessState.ExitCode() == 4 {
		t.Fatal("the first process was not killed, so it released the lock itself")
	}
}

func TestTryLockHomeLeavesTheCredentialLockFreeAndReportsAFolderItCannotUse(t *testing.T) {
	dir := t.TempDir()
	release, owned, err := auth.TryLockHome(dir)
	if err != nil || !owned {
		t.Fatalf("the first lock: owned %v, err %v, want the lock", owned, err)
	}
	defer func() { _ = release() }()
	expectCredentialLockFree(t, dir, release)
	if _, err = os.Stat(filepath.Join(dir, "owner.lock")); err != nil {
		t.Fatalf("the owner lock file is missing: %v", err)
	}
	if _, owned, err = auth.TryLockHome(filepath.Join(dir, "auth.lock")); err == nil || owned {
		t.Fatalf("a file in the place of the folder: owned %v, err %v, want an error and no lock", owned, err)
	}
}

func expectCredentialLockFree(t *testing.T, dir string, release func() error) {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		home, err := auth.LockHome(dir)
		if home == nil {
			done <- err
			return
		}
		done <- home()
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("the credential lock waited for the owner lock: %v", err)
		}
	case <-time.After(lockWait):
		_ = release()
		t.Log(<-done)
		t.Fatal("the credential lock waited for the owner lock")
	}
}

func TestTryLockHomeRefusesALinkInPlaceOfItsFile(t *testing.T) {
	dir, target := t.TempDir(), filepath.Join(t.TempDir(), "created")
	if err := os.Symlink(target, filepath.Join(dir, "owner.lock")); err != nil {
		t.Skip(err)
	}
	if _, owned, err := auth.TryLockHome(dir); err == nil || owned {
		t.Fatalf("a link as the lock file gave owned %v, error %v", owned, err)
	}
	if _, err := os.Lstat(target); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the lock created the target of the link: %v", err)
	}
}
