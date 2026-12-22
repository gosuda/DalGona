package auth_test

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/auth"
)

var slotIDFormat = regexp.MustCompile(`^[0-9a-f]{16}$`)

func TestStoreMigratesOnlyMissingSlotIDs(t *testing.T) {
	home := t.TempDir()
	const legacy = `{"type":"api_key","key":"first-secret","accountId":"alpha","extra":{"nested":[true,null]}}`
	const identified = `{"type":"api_key","key":"second-secret","id":"0123456789abcdef","custom":42}`
	writeAuthFile(t, home, "auth.json", `{"openai":[`+legacy+`,`+identified+`]}`, 0o600)
	store := loadStore(t, home)
	id := storedSlotID(t, store, "openai", 0)
	got := jsontext.Value(readAuthJSON(t, home))
	want := jsontext.Value(`{"openai":[{"id":"` + id + `",` + legacy[1:] + `,` + identified + `]}`)
	if err := got.Canonicalize(); err != nil {
		t.Fatal(err)
	}
	if err := want.Canonicalize(); err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Errorf("migration changed credential fields: %s", got)
	}
}

func TestOpaqueProviderPlaceholderSurvivesRestartButNotRemoval(t *testing.T) {
	home := t.TempDir()
	const value = "opaque-token-123456"
	const raw = `{"future:west":{"expires":123,"access":"opaque-token-123456"}}`
	writeAuthFile(t, home, "auth.json", raw, 0o600)
	masked, err := loadStore(t, home).MaskWithError(value)
	if err != nil || masked == value {
		t.Fatal("failed to mask opaque provider", err)
	}
	store := loadStore(t, home)
	if got, restoreErr := store.UnmaskStrict(masked); restoreErr != nil || got != value {
		t.Fatal("opaque provider did not survive restart", restoreErr)
	}
	writeAuthFile(t, home, "auth.json", `{}`, 0o600)
	if got, restoreErr := store.UnmaskStrict(masked); restoreErr == nil || got != "" {
		t.Fatal("accepted a removed opaque provider placeholder")
	}
}

func TestStoreRejectsOpaqueSlotIDErrors(t *testing.T) {
	for _, value := range []string{
		`{"expires":1767225600000,"id":"invalid"}`,
		`{"id":"invalid","expires":1767225600000}`,
		`[{"expires":123},{"id":null}]`,
		`[{"expires":123,"id":"0123456789abcdef"},{"id":"0123456789abcdef"}]`,
		`[false,{"id":"0123456789abcdef"},{"id":"0123456789abcdef"}]`,
		`{"expires":123,"id":"0123456789abcde"}`,
		`{"expires":123,"id":"0123456789abcdef0"}`,
		`{"expires":123,"id":"0123456789ABCDEF"}`,
		`{"expires":123,"id":"0123456789abcdeg"}`,
	} {
		home := t.TempDir()
		writeAuthFile(t, home, "auth.json", `{"mcp-github":`+value+`}`, 0o600)
		if _, err := auth.Load(t.Context(), home); err == nil || !strings.Contains(err.Error(), "mcp-github") {
			t.Errorf("load %s: want provider error, got %v", value, err)
		}
	}
}

func TestStoreRejectsEmptySlotID(t *testing.T) {
	home := t.TempDir()
	const raw = `{"openai":{"type":"api_key","key":"first-secret","id":""}}`
	writeAuthFile(t, home, "auth.json", raw, 0o600)
	if _, err := auth.Load(t.Context(), home); err == nil {
		t.Error("accepted explicitly empty slot id")
	}
	if readAuthJSON(t, home) != raw {
		t.Error("rewrote malformed slot")
	}
}

func TestStoreRejectsMalformedUnmanagedSlotID(t *testing.T) {
	for _, id := range []string{`"invalid"`, `null`, `42`, `"0123456789abcde"`, `"0123456789abcdef0"`, `"0123456789ABCDEF"`, `"0123456789abcdeg"`} {
		home := t.TempDir()
		raw := `{"mcp-github":[{"id":` + id + `,"type":"api_key","key":"first-secret"}]}`
		writeAuthFile(t, home, "auth.json", raw, 0o600)
		if _, err := auth.Load(t.Context(), home); err == nil || !strings.Contains(err.Error(), "mcp-github") {
			t.Errorf("load with id %s: want provider error, got %v", id, err)
		}
	}
}

func TestAddSlotPrefersExplicitIDOverSharedIdentity(t *testing.T) {
	home := t.TempDir()
	const slot = `{"type":"oauth","email":"same@example.org","access":"shared-access"}`
	writeAuthFile(t, home, "auth.json", `{"chatgpt":[`+slot+`,`+slot+`]}`, 0o600)
	store := loadStore(t, home)
	slots, err := store.StoredSlots(t.Context(), "chatgpt")
	if err != nil || len(slots) != 2 {
		t.Fatal("missing shared-identity slots", err)
	}
	slots[1].Access = "rotated-access"
	if err = store.AddSlot("chatgpt", slots[1]); err != nil {
		t.Fatal(err)
	}
	got, err := loadStore(t, home).StoredSlots(t.Context(), "chatgpt")
	if err != nil || len(got) != 2 || got[0] != slots[0] || got[1] != slots[1] {
		t.Fatal("explicit slot update targeted the wrong identity", err)
	}
}

func TestSingletonReplacementKeepsSlotID(t *testing.T) {
	home := t.TempDir()
	writeAuthFile(t, home, "auth.json", `{"openai":{"type":"api_key","key":"old-key"},"chatgpt":{"type":"oauth","access":"old-token"}}`, 0o600)
	store := loadStore(t, home)
	keyID := storedSlotID(t, store, "openai", 0)
	tokenID := storedSlotID(t, store, "chatgpt", 0)
	if err := store.SetAPIKey("openai", "new-key"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetCredential("chatgpt", auth.Credential{Type: "oauth", Access: "new-token"}); err != nil {
		t.Fatal(err)
	}
	reopened := loadStore(t, home)
	if storedSlotID(t, reopened, "openai", 0) != keyID {
		t.Error("key replacement changed slot ID")
	}
	if storedSlotID(t, reopened, "chatgpt", 0) != tokenID {
		t.Error("token rotation changed slot ID")
	}
}

func TestConditionalWriteRejectsRemovedIdenticalSlot(t *testing.T) {
	home := t.TempDir()
	const slot = `{"type":"oauth","access":"shared-token"}`
	writeAuthFile(t, home, "auth.json", `{"chatgpt":[`+slot+`,`+slot+`]}`, 0o600)
	store := loadStore(t, home)
	slots, err := store.StoredSlots(t.Context(), "chatgpt")
	if err != nil || len(slots) != 2 {
		t.Fatal("missing identical slots", err)
	}
	if err = loadStore(t, home).RemoveSlot("chatgpt", 0); err != nil {
		t.Fatal(err)
	}
	next := auth.Credential{Type: "oauth", Access: "rotated-token"}
	written, err := store.SetCredentialIfUnchanged("chatgpt", slots[0], next)
	if err != nil || written {
		t.Fatal("accepted refresh for removed slot", err)
	}
	current, err := loadStore(t, home).StoredSlots(t.Context(), "chatgpt")
	if err != nil || len(current) != 1 || current[0] != slots[1] {
		t.Fatal("refresh changed surviving slot", err)
	}
}

func TestStore_UnmanagedSlotSurvivesReformat(t *testing.T) {
	home := t.TempDir()
	writeAuthFile(t, home, "auth.json", `{"mcp-github":{"type":"api_key","key":"github-slot-bravo-123456"}}`, 0o600)
	store := loadStore(t, home)
	id := storedSlotID(t, store, "mcp-github", 0)
	writeAuthFile(t, home, "auth.json", `{"mcp-github": { "key": "\u0067ithub-slot-bravo-123456", "type": "api_key" }}`, 0o600)
	if restored, err := store.UnmaskStrict("{{secret:auth:mcp-github:" + id + "}}"); err != nil || restored != "github-slot-bravo-123456" {
		t.Fatalf("restore after reformat = %q, %v", restored, err)
	}
}

func TestStore_UnmanagedSlotSurvivesSiblingRemoval(t *testing.T) {
	home := t.TempDir()
	const slot = `{"type":"api_key","key":"github-slot-bravo-123456"}`
	writeAuthFile(t, home, "auth.json", `{"mcp-github":[{"type":"api_key","key":"github-slot-alpha-123456"},`+slot+`]}`, 0o600)
	store := loadStore(t, home)
	id := storedSlotID(t, store, "mcp-github", 1)
	writeAuthFile(t, home, "auth.json", `{"mcp-github":[`+slot+`]}`, 0o600)
	if restored, err := store.UnmaskStrict("{{secret:auth:mcp-github:" + id + "}}"); err != nil || restored != "github-slot-bravo-123456" {
		t.Fatalf("restore after sibling removal = %q, %v", restored, err)
	}
}

func TestStoreRejectsDuplicateSlotIDs(t *testing.T) {
	home := t.TempDir()
	store := loadStore(t, home)
	writeAuthFile(t, home, "auth.json", `{"openai":[{"type":"api_key","key":"first-secret","id":"0123456789abcdef"},{"type":"api_key","key":"second-secret","id":"0123456789abcdef"}]}`, 0o600)
	if _, err := auth.Load(t.Context(), home); err == nil {
		t.Error("loaded duplicate ids")
	}
	if err := store.AdoptExternalChanges(t.Context()); err == nil {
		t.Error("published duplicate slot ids")
	}
	requireMaskReloadFailure(t, store, "second-secret")
	if _, err := store.RefreshSlotUnderLock(t.Context(), "openai", "0123456789abcdef", func(_ context.Context, current auth.Credential) (auth.Credential, bool, error) {
		t.Error("selected ambiguous slot for refresh")
		return current, false, nil
	}); err == nil {
		t.Error("accepted ambiguous refresh")
	}
}

func TestEntriesRejectsStaleSlotsAfterReloadFailure(t *testing.T) {
	home := t.TempDir()
	writeAuthFile(t, home, "auth.json", `{"mcp-web":{"key":"legacy-key"}}`, 0o600)
	store := loadStore(t, home)
	writeAuthFile(t, home, "auth.json", `{`, 0o600)
	if entries, err := store.Entries(t.Context()); err == nil || len(entries) != 0 {
		t.Fatal("returned cached slots after auth.json damage")
	}
}

func TestStoredSlotsWithContendedLock(t *testing.T) {
	for _, change := range []string{"unchanged", "reformatted", "migration"} {
		t.Run(change, func(t *testing.T) {
			checkContendedSlotRead(t, change)
		})
	}
}

func checkContendedSlotRead(t *testing.T, change string) {
	t.Helper()
	home := t.TempDir()
	writeAuthFile(t, home, "auth.json", `{"mcp-web":{"key":"legacy-key","type":"api_key"}}`, 0o600)
	store := loadStore(t, home)
	id := storedSlotID(t, store, "mcp-web", 0)
	unlock, err := auth.LockHome(home)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if unlockErr := unlock(); unlockErr != nil {
			t.Error(unlockErr)
		}
	}()
	var wantErr error
	switch change {
	case "reformatted":
		writeAuthFile(t, home, "auth.json", `{"mcp-web":{"type":"api_key","key":"legacy-key"}} `, 0o600)
	case "migration":
		writeAuthFile(t, home, "auth.json", `{"openai":{"type":"api_key","key":"different-key"}}`, 0o600)
		wantErr = context.DeadlineExceeded
	}
	checkSlotReadDeadline(t, store, id, wantErr)
}

func checkSlotReadDeadline(t *testing.T, store *auth.Store, id string, wantErr error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		slots, err := store.StoredSlots(ctx, "mcp-web")
		if err == nil && (len(slots) != 1 || slots[0].ID != id) {
			err = errors.New("unexpected private slot")
		}
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, wantErr) {
			t.Fatalf("slot lookup under contention: %v", err)
		}
	case <-time.After(time.Second):
		t.Cleanup(func() { t.Logf("slot lookup after lock release: %v", <-done) })
		t.Fatal("slot lookup blocked past its deadline")
	}
}

func TestStoredSlotsAdoptsLastPrivateLogoutWithoutWriteLock(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires enforced owner write permissions")
	}
	home := t.TempDir()
	writeAuthFile(t, home, "auth.json", `{"mcp-web":{"type":"oauth","access":"stored-access"}}`, 0o600)
	store := loadStore(t, home)
	if err := loadStore(t, home).Logout("mcp-web"); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(home, "auth.lock"), 0o400); err != nil {
		t.Fatal(err)
	}
	if slots, err := store.StoredSlots(t.Context(), "mcp-web"); err != nil || len(slots) != 0 {
		t.Fatal("failed to adopt logout without a write lock", err)
	}
}

func TestStoreRejectsUnsavedSlotIDs(t *testing.T) {
	home := t.TempDir()
	store := loadStore(t, home)
	writeAuthFile(t, home, "auth.json", `{"openai":{"type":"api_key","key":"legacy-secret"}}`, 0o600)
	lock := filepath.Join(home, "auth.lock")
	if err := os.Mkdir(lock, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := auth.Load(t.Context(), home); err == nil {
		t.Error("loaded without persisting slot id")
	}
	if err := store.AdoptExternalChanges(t.Context()); err == nil {
		t.Error("published an unpersisted slot id")
	}
	requireMaskReloadFailure(t, store, "legacy-secret")
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if err := store.AdoptExternalChanges(t.Context()); err != nil {
		t.Fatal(err)
	}
	masked := store.Mask("legacy-secret")
	if !auth.ContainsSecretPlaceholder(masked) || masked != loadStore(t, home).Mask("legacy-secret") {
		t.Error("retry did not persist a stable slot id")
	}
}

func TestStore_RefreshInAnotherStoreKeepsTokenOnlySlotFound(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CHATGPT_API_KEY", "")
	storeA := loadStore(t, home)
	storeB := loadStore(t, home)
	mustAddStoreSlot(t, storeA, "chatgpt", auth.Credential{Type: "oauth", Access: "token-only-access-1", Refresh: "token-only-refresh-1"})
	slots, err := storeB.StoredSlots(t.Context(), "chatgpt")
	if err != nil || len(slots) != 1 {
		t.Fatalf("StoredSlots = %+v, %v", slots, err)
	}
	held := slots[0]
	if _, err = storeA.RefreshSlotUnderLock(t.Context(), "chatgpt", held.ID, func(context.Context, auth.Credential) (auth.Credential, bool, error) {
		return auth.Credential{Type: "oauth", Access: "token-only-access-2", Refresh: "token-only-refresh-2"}, true, nil
	}); err != nil {
		t.Fatalf("refresh in store A: %v", err)
	}
	reused, err := storeB.RefreshSlotUnderLock(t.Context(), "chatgpt", held.ID, func(_ context.Context, current auth.Credential) (auth.Credential, bool, error) {
		return current, false, nil
	})
	if err != nil || reused.Access != "token-only-access-2" || reused.Refresh != "token-only-refresh-2" || reused.ID != held.ID {
		t.Fatalf("store B lost the rotated slot: %+v, %v", reused, err)
	}
}

func TestStore_PlaceholderSurvivesRemovalOfEarlierSlot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("OPENAI_API_KEY", "")
	store := loadStore(t, home)
	mustAddStoreSlot(t, store, "openai", auth.Credential{Type: "api_key", Key: "sk-slot-alpha-123456"})
	mustAddStoreSlot(t, store, "openai", auth.Credential{Type: "api_key", Key: "sk-slot-bravo-123456"})
	placeholderB := store.Mask("sk-slot-bravo-123456")
	if !auth.ContainsSecretPlaceholder(placeholderB) {
		t.Fatalf("slot B was not masked: %q", placeholderB)
	}
	if _, err := store.RemoveSlotAt("openai", 0); err != nil {
		t.Fatalf("RemoveSlotAt(0): %v", err)
	}
	restored, err := loadStore(t, home).UnmaskStrict("key=" + placeholderB)
	if err != nil || restored != "key=sk-slot-bravo-123456" {
		t.Fatalf("restore after removing slot 0 = %q, %v", restored, err)
	}
	if again := store.Mask("sk-slot-bravo-123456"); again != placeholderB {
		t.Fatalf("slot B placeholder moved from %q to %q", placeholderB, again)
	}
}

func TestStore_PositionalAuthPlaceholdersFailClosed(t *testing.T) {
	home := t.TempDir()
	t.Setenv("OPENAI_API_KEY", "")
	store := loadStore(t, home)
	mustAddStoreSlot(t, store, "openai", auth.Credential{Type: "oauth", Access: "positional-access-0", Refresh: "positional-refresh-0"})
	mustAddStoreSlot(t, store, "openai", auth.Credential{Type: "oauth", Access: "positional-access-1", Refresh: "positional-refresh-1"})
	for _, token := range []string{
		"{{secret:auth:openai}}",
		"{{secret:auth:openai:refresh}}",
		"{{secret:auth:openai:0}}",
		"{{secret:auth:openai:1}}",
		"{{secret:auth:openai:1:refresh}}",
	} {
		if got := store.Unmask(token); got != token {
			t.Errorf("Unmask(%s) = %q, want it unchanged", token, got)
		}
		if got, err := store.UnmaskStrict(token); err == nil {
			t.Errorf("UnmaskStrict(%s) = %q, want refusal", token, got)
		}
	}
	masked := store.Mask("positional-access-0 positional-refresh-1")
	if strings.Contains(masked, "positional-") {
		t.Fatalf("slot secrets leaked: %q", masked)
	}
	for _, positional := range []string{"{{secret:auth:openai}}", "{{secret:auth:openai:1:refresh}}"} {
		if strings.Contains(masked, positional) {
			t.Fatalf("masking produced positional placeholder %s in %q", positional, masked)
		}
	}
}

func TestStore_LoadPersistsRandomIDForSlotWithoutID(t *testing.T) {
	home := t.TempDir()
	t.Setenv("OPENAI_API_KEY", "")
	const legacy = `{"openai":{"type":"api_key","key":"sk-legacy-slot-123456"}}`
	writeAuthFile(t, home, "auth.json", legacy, 0o600)
	storeA := loadStore(t, home)
	raw := readAuthJSON(t, home)
	id := storedSlotID(t, storeA, "openai", 0)
	if !strings.Contains(raw, `"id":"`+id+`"`) {
		t.Fatalf("assigned slot id %q was not persisted: %s", id, raw)
	}
	storeB := loadStore(t, home)
	if other := storedSlotID(t, storeB, "openai", 0); other != id {
		t.Fatalf("second store saw slot id %q, want %q", other, id)
	}
	secondHome := t.TempDir()
	writeAuthFile(t, secondHome, "auth.json", legacy, 0o600)
	if other := storedSlotID(t, loadStore(t, secondHome), "openai", 0); other == id {
		t.Fatalf("identical legacy slots in separate homes were assigned the same slot id %q", id)
	}
	placeholder := storeA.Mask("sk-legacy-slot-123456")
	if placeholder != "{{secret:auth:openai:"+id+"}}" {
		t.Fatalf("placeholder = %q, want %q", placeholder, "{{secret:auth:openai:"+id+"}}")
	}
	if restored, err := storeB.UnmaskStrict(placeholder); err != nil || restored != "sk-legacy-slot-123456" {
		t.Fatalf("placeholder %q restored as %q, %v", placeholder, restored, err)
	}
}

func TestStore_UnmanagedSlotKeepsPlaceholderAcrossOtherProviderWrite(t *testing.T) {
	home := t.TempDir()
	const provider = "mcp-github"
	const key = "github-slot-bravo-123456"
	writeAuthFile(t, home, "auth.json", `{"mcp-github":[{"type":"api_key","key":"github-slot-alpha-123456"},{"type":"api_key","key":"github-slot-bravo-123456"}]}`, 0o600)
	store := loadStore(t, home)
	id := storedSlotID(t, store, provider, 1)
	placeholder := store.Mask(key)
	if id == "" || placeholder != "{{secret:auth:mcp-github:"+id+"}}" {
		t.Fatalf("expected the second slot's auth placeholder, got %q", placeholder)
	}
	if err := loadStore(t, home).SetAPIKey("openai", "sk-other-provider-123456"); err != nil {
		t.Fatal(err)
	}
	if got := storedSlotID(t, store, provider, 1); got != id {
		t.Errorf("slot id changed from %q to %q", id, got)
	}
	if restored, err := store.UnmaskStrict(placeholder); err != nil || restored != key {
		t.Fatalf("restore after unrelated write = %q, %v", restored, err)
	}
	writeAuthFile(t, home, "auth.json", `{"mcp-github":[{"type":"api_key","key":"github-slot-alpha-123456"},{"type":"api_key","key":"github-replacement-123456"}]}`, 0o600)
	if got := storedSlotID(t, store, provider, 1); got == id {
		t.Fatal("replacement inherited the old slot id")
	}
	if _, err := store.UnmaskStrict(placeholder); err == nil {
		t.Fatal("old placeholder restored a replacement credential")
	}
}

func requireMaskReloadFailure(t *testing.T, store *auth.Store, value string) {
	t.Helper()
	if masked, err := store.MaskWithError(value); err == nil || masked != "" {
		t.Error("mask did not fail closed after rejected reload")
	}
}

func storedSlotID(t *testing.T, store *auth.Store, provider string, index int) string {
	t.Helper()
	slots, err := store.StoredSlots(t.Context(), provider)
	if err != nil || index >= len(slots) {
		t.Fatalf("StoredSlots(%s) = %+v, %v; want slot %d", provider, slots, err, index)
	}
	id := slots[index].ID
	if !slotIDFormat.MatchString(id) {
		t.Fatalf("StoredSlots(%s) slot %d has malformed id %q", provider, index, id)
	}
	return id
}
