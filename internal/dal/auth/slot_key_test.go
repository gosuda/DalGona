package auth_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/internal/dal/auth"
)

const unknownSlot = `{"mcp-web":{"type":"api_key","key":"legacy-key"}}`

func TestUnknownIDUsesCanonicalSlotHMAC(t *testing.T) {
	home := t.TempDir()
	writeAuthFile(t, home, "auth-slots.key", "0123456789abcdef0123456789abcdef", 0o600)
	writeAuthFile(t, home, "auth.json", unknownSlot, 0o600)
	const want = "{{secret:auth:mcp-web:3e07fde29e7e0e2f}}"
	if got := loadStore(t, home).Mask("legacy-key"); got != want {
		t.Fatal("slot ID is not the canonical provider and slot HMAC prefix")
	}
	checkSlotKey(t, home)
	writeAuthFile(t, home, "auth.json", `{"mcp-web": {"key":"legacy-key", "type":"api_key"}}`, 0o600)
	if restored, err := loadStore(t, home).UnmaskStrict(want); err != nil || restored != "legacy-key" {
		t.Fatal("canonical slot ID did not survive restart and reformat", err)
	}
}

func checkSlotKey(t *testing.T, home string) {
	t.Helper()
	info, err := os.Stat(filepath.Join(home, "auth-slots.key"))
	if err != nil || info.Size() != 32 || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatal("expected one 32-byte private slot key", err)
	}
	if readAuthJSON(t, home) != unknownSlot {
		t.Fatal("rewrote unmanaged provider")
	}
}

func TestSlotKeyChangeInvalidatesDerivedIDs(t *testing.T) {
	for _, change := range []string{"replace", "overwrite", "truncate", "remove"} {
		t.Run(change, func(t *testing.T) {
			checkSlotKeyChange(t, change)
		})
	}
}

func checkSlotKeyChange(t *testing.T, change string) {
	t.Helper()
	home := t.TempDir()
	writeAuthFile(t, home, "auth.json", unknownSlot, 0o600)
	store := loadStore(t, home)
	before := store.Mask("legacy-key")
	changeSlotKey(t, home, change)
	if change == "truncate" {
		requireMaskReloadFailure(t, store, "legacy-key")
		return
	}
	after, err := store.MaskWithError("legacy-key")
	if err != nil || before == after || after == "legacy-key" {
		t.Fatal("used an obsolete derived ID", err)
	}
	if _, err = store.UnmaskStrict(before); err == nil {
		t.Fatal("restored a placeholder derived from the obsolete key")
	}
	if restored, restoreErr := loadStore(t, home).UnmaskStrict(after); restoreErr != nil || restored != "legacy-key" {
		t.Fatal("new placeholder did not survive restart", restoreErr)
	}
}

func changeSlotKey(t *testing.T, home, change string) {
	t.Helper()
	path := filepath.Join(home, "auth-slots.key")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if change == "remove" || change == "replace" {
		if err = os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if change == "remove" {
		return
	}
	key := "0123456789abcdef0123456789abcdef"
	if change == "truncate" {
		key = key[:16]
	}
	writeAuthFile(t, home, "auth-slots.key", key, 0o600)
	if err = os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
}

func TestEmptySlotKeyIsRejectedWithoutWaiting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		home := t.TempDir()
		writeAuthFile(t, home, "auth.json", unknownSlot, 0o600)
		writeAuthFile(t, home, "auth-slots.key", "", 0o600)
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		if _, err := auth.Load(ctx, home); err == nil || ctx.Err() != nil {
			t.Fatal("empty published key was not rejected immediately", err)
		}
	})
}

func TestInvalidUnknownSlotKeyFailsClosed(t *testing.T) {
	home := t.TempDir()
	store := loadStore(t, home)
	writeAuthFile(t, home, "auth-slots.key", "truncated", 0o600)
	writeAuthFile(t, home, "auth.json", unknownSlot, 0o600)
	if _, err := auth.Load(t.Context(), home); err == nil {
		t.Error("loaded slots using an invalid key")
	}
	requireMaskReloadFailure(t, store, "legacy-key")
}
