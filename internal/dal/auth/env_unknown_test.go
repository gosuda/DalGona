package auth_test

import (
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/auth"
)

func TestStoreMasksTrimmedEnvCredentials(t *testing.T) {
	t.Setenv("ZAI_API_KEY", "abcd1234.efgh5678\r")
	t.Setenv("XAI_OAUTH_TOKEN", "\taccess-value-123 ")
	store, err := auth.Load(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	requireMask(t, store, "abcd1234.efgh5678|abcd1234.efgh5678\r", "{{secret:trim:ZAI_API_KEY}}|{{secret:ZAI_API_KEY}}")
	requireMask(t, store, "access-value-123|\taccess-value-123 ", "{{secret:trim:XAI_OAUTH_TOKEN}}|{{secret:XAI_OAUTH_TOKEN}}")
	for _, value := range []string{"abcd1234.efgh5678", "abcd1234.efgh5678\r", "access-value-123", "\taccess-value-123 "} {
		restored, restoreErr := store.UnmaskStrict(store.Mask(value))
		if restoreErr != nil {
			t.Fatalf("UnmaskStrict(Mask(%q)) error: %v", value, restoreErr)
		}
		if restored != value {
			t.Fatalf("UnmaskStrict(Mask(%q)) = %q, want %q", value, restored, value)
		}
	}
}

func TestStorePreservesOpaqueProviderEntries(t *testing.T) {
	home := t.TempDir()
	const future = `"future":{"expires":1767225600000}`
	const scalar = `"other":42`
	writeAuthFile(t, home, "auth.json", `{`+future+`,`+scalar+`}`, 0o600)
	store, err := auth.Load(t.Context(), home)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetAPIKey("openai", "openai-secret"); err != nil {
		t.Fatal(err)
	}
	raw := readAuthJSON(t, home)
	if !strings.Contains(raw, future) || !strings.Contains(raw, scalar) {
		t.Fatal("write changed an opaque provider entry")
	}
}

func TestStoreSkipsUnknownProviderSlots(t *testing.T) {
	home := t.TempDir()
	const raw = `{"future":[{"type":"oauth","access":"future-secret"},{"expires":1767225600000,"refresh":"opaque-refresh"},{"key":"opaque-key"}]}`
	writeAuthFile(t, home, "auth.json", raw, 0o600)
	store, err := auth.Load(t.Context(), home)
	if err != nil {
		t.Fatal(err)
	}
	slots, err := store.StoredSlots(t.Context(), "future")
	if err != nil || len(slots) != 0 {
		t.Fatalf("unknown provider returned %d slots, error %v", len(slots), err)
	}
	for _, secret := range []string{"future-secret", "opaque-refresh", "opaque-key"} {
		masked := store.Mask(secret)
		if strings.Contains(masked, secret) || !auth.ContainsSecretPlaceholder(masked) {
			t.Errorf("unmasked secret from opaque provider: %q", masked)
		}
	}
	if readAuthJSON(t, home) != raw {
		t.Error("masking changed opaque credentials")
	}
}

func TestStoreRejectsMalformedManagedProvider(t *testing.T) {
	home := t.TempDir()
	writeAuthFile(t, home, "auth.json", `{"openai":{"expires":1767225600000}}`, 0o600)
	if _, err := auth.Load(t.Context(), home); err == nil || !strings.Contains(err.Error(), "openai") {
		t.Fatalf("expected provider error, got %v", err)
	}
}
