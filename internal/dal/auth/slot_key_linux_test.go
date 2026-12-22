package auth_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"golang.org/x/sys/unix"
)

func TestOversizedSlotKeyRejectedBeforeRead(t *testing.T) {
	home := t.TempDir()
	writeAuthFile(t, home, "auth.json", unknownSlot, 0o600)
	store := loadStore(t, home)
	path := filepath.Join(home, "auth-slots.key")
	if err := os.Truncate(path, 1<<20); err != nil {
		t.Fatal(err)
	}
	fd, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Close(fd) })
	if _, err = unix.InotifyAddWatch(fd, path, unix.IN_ACCESS); err != nil {
		t.Fatal(err)
	}
	requireMaskReloadFailure(t, store, "legacy-key")
	if _, err = auth.Load(t.Context(), home); err == nil {
		t.Fatal("loaded an oversized key")
	}
	var event [unix.SizeofInotifyEvent]byte
	if _, err = unix.Read(fd, event[:]); !errors.Is(err, unix.EAGAIN) {
		t.Fatal("read an oversized key despite its known size", err)
	}
}

func TestSlotKeyPublication(t *testing.T) {
	const child = "DAL_SLOT_KEY_TEST_CHILD"
	if mode := os.Getenv(child); mode != "" {
		checkSlotKeyPublication(t, mode)
		return
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"umask", "short-write"} {
		t.Run(mode, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), executable, "-test.run=^TestSlotKeyPublication$", "-test.timeout=10s")
			cmd.Env = append(os.Environ(), child+"="+mode)
			if out, runErr := cmd.CombinedOutput(); runErr != nil {
				t.Fatalf("key creation: %v: %s", runErr, out)
			}
		})
	}
}

func checkSlotKeyPublication(t *testing.T, mode string) {
	t.Helper()
	home := t.TempDir()
	writeAuthFile(t, home, "auth.json", unknownSlot, 0o600)
	if mode == "umask" {
		unix.Umask(0o277)
		loadStore(t, home)
		checkSlotKey(t, home)
		return
	}
	if err := unix.Setrlimit(unix.RLIMIT_FSIZE, &unix.Rlimit{Cur: 16, Max: 16}); err != nil {
		t.Fatal(err)
	}
	if _, err := auth.Load(t.Context(), home); err == nil {
		t.Fatal("accepted a short key write")
	}
	if _, err := os.Stat(filepath.Join(home, "auth-slots.key")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("published an incomplete key", err)
	}
	entries, err := os.ReadDir(home)
	if err != nil || len(entries) != 1 || entries[0].Name() != "auth.json" {
		t.Fatal("left temporary key material after a failed write", err)
	}
}
