package auth

import (
	"errors"
	"os"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func lockedMigrationStore(t *testing.T) *Store {
	t.Helper()
	home := t.TempDir()
	store, err := Load(t.Context(), home)
	if err != nil {
		t.Fatal(err)
	}
	if setErr := store.SetAPIKey("openai", "published-secret"); setErr != nil {
		t.Fatal(setErr)
	}
	unlock, lockErr := LockHome(home)
	if lockErr != nil {
		t.Fatal(lockErr)
	}
	t.Cleanup(func() {
		if unlockErr := unlock(); unlockErr != nil {
			t.Error(unlockErr)
		}
	})
	const raw = `{"openai":{"type":"api_key","key":"legacy-secret"}}`
	if writeFileErr := os.WriteFile(store.authPath(), []byte(raw), 0o600); writeFileErr != nil {
		t.Fatal(writeFileErr)
	}
	return store
}

func TestStoreRejectsFailedStagedMigration(t *testing.T) {
	store := lockedMigrationStore(t)
	published := store.slots["openai"][0]
	info := store.authInfo
	writeErr := errors.New("migration write failed")
	err := store.readAuth(t.Context(), func(staged *Store) error {
		slot := staged.slots["openai"][0]
		if slot.Key != "legacy-secret" || !regexp.MustCompile(`^[0-9a-f]{16}$`).MatchString(slot.ID) {
			t.Fatal("migration did not stage a new slot id")
		}
		return writeErr
	})
	if !errors.Is(err, writeErr) {
		t.Errorf("readAuth error = %v, want migration write failure", err)
	}
	if slots := store.slots["openai"]; len(slots) != 1 || slots[0] != published {
		t.Error("failed migration published new slots")
	}
	if store.authInfo != info || store.raw["openai"] != nil {
		t.Error("failed migration published new file state")
	}
}

func unwritableMigrationStore(t *testing.T) (*Store, string) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires Unix directory permissions")
	}
	home := t.TempDir()
	store, err := Load(t.Context(), home)
	if err != nil {
		t.Fatal(err)
	}
	if setErr := store.SetAPIKey("openai", "published-secret"); setErr != nil {
		t.Fatal(setErr)
	}
	placeholder := store.Mask("published-secret")
	if !ContainsSecretPlaceholder(placeholder) {
		t.Fatalf("Mask(published-secret) = %q, want secret placeholder", placeholder)
	}
	if writeErr := os.WriteFile(store.authPath(), []byte(`{"openai":{"type":"api_key","key":"legacy-secret"}}`), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	makeMigrationHomeReadOnly(t, home)
	return store, placeholder
}

func makeMigrationHomeReadOnly(t *testing.T, home string) {
	t.Helper()
	info, err := os.Stat(home)
	if err != nil {
		t.Fatal(err)
	}
	mode := info.Mode().Perm()
	if chmodErr := os.Chmod(home, mode&^0o200); chmodErr != nil {
		t.Fatal(chmodErr)
	}
	t.Cleanup(func() {
		if chmodErr := os.Chmod(home, mode); chmodErr != nil {
			t.Error(chmodErr)
		}
	})
}

func TestStoreRejectsFailedMigrationWrite(t *testing.T) {
	store, placeholder := unwritableMigrationStore(t)
	published := store.slots["openai"][0]
	info := store.authInfo
	if got, err := store.UnmaskStrict(placeholder); got != "" || !errors.Is(err, os.ErrPermission) {
		t.Errorf("UnmaskStrict(placeholder) = %q, %v; want empty output and permission error", got, err)
	}
	if err := store.AdoptExternalChanges(t.Context()); !errors.Is(err, os.ErrPermission) || !strings.Contains(err.Error(), "create temporary credential file") {
		t.Errorf("AdoptExternalChanges() error = %v, want permission error creating temporary credential file", err)
	}
	if slots := store.slots["openai"]; len(slots) != 1 || slots[0] != published {
		t.Error("failed migration published new slots")
	}
	if store.authInfo != info {
		t.Error("failed migration published new file state")
	}
}
