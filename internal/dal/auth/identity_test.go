package auth_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/auth"
)

func rotate(t *testing.T, store *auth.Store, id string, apply func(*auth.Credential)) auth.Credential {
	t.Helper()
	got, err := store.RefreshSlotUnderLock(t.Context(), "xai", id, func(_ context.Context, current auth.Credential) (auth.Credential, bool, error) {
		apply(&current)
		return current, true, nil
	})
	if err != nil {
		t.Fatalf("rotate %q: %v", id, err)
	}
	return got
}

func xaiSlots(t *testing.T, home string) []auth.Credential {
	t.Helper()
	slots, err := loadStore(t, home).StoredSlots(t.Context(), "xai")
	if err != nil {
		t.Fatal(err)
	}
	return slots
}

func requireAccess(t *testing.T, slots []auth.Credential, want ...string) {
	t.Helper()
	got := make(map[string]string, len(slots))
	for _, slot := range slots {
		got[slot.IdentityKey()] = slot.Access
	}
	if len(slots) != len(want) || len(got) != len(want) {
		t.Fatalf("slots = %d with %d identities, want %d of each", len(slots), len(got), len(want))
	}
	for index, access := range want {
		if slots[index].Access != access {
			t.Fatalf("slot %d access = %q, want %q", index, slots[index].Access, access)
		}
	}
}

func TestStore_IdentitySurvivesRotationAndLateDetail(t *testing.T) {
	cases := map[string]struct {
		stored  string
		relogin auth.Credential
	}{
		"token only": {
			stored:  `{"xai":{"type":"oauth","access":"access-1","refresh":"grant-1"}}`,
			relogin: auth.Credential{Type: "oauth", Access: "access-3", Refresh: "grant-3", Email: "a@example.com"},
		},
		"email arrives after account": {
			stored: `{"xai":{"type":"oauth","access":"access-1","refresh":"grant-1","account_id":"acct-1"}}`,
			relogin: auth.Credential{
				Type: "oauth", Access: "access-3", Refresh: "grant-3", Account: "acct-1", Email: "a@example.com",
			},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			writeAuthFile(t, home, "auth.json", tc.stored, 0o600)
			store := loadStore(t, home)
			id := storedSlotID(t, store, "xai", 0)
			got := rotate(t, store, id, func(c *auth.Credential) {
				c.Access, c.Refresh, c.Email = "access-2", "grant-2", "a@example.com"
			})
			if reloaded := xaiSlots(t, home)[0].ID; got.ID != id || reloaded != id {
				t.Fatalf("slot id %q became %q, reloaded %q", id, got.ID, reloaded)
			}
			if err := store.AddSlot("xai", tc.relogin); err != nil {
				t.Fatal(err)
			}
			slots := xaiSlots(t, home)
			requireAccess(t, slots, "access-3")
			if slots[0].ID != id {
				t.Fatalf("login changed slot id %q to %q", id, slots[0].ID)
			}
		})
	}
}

func TestStore_LoginNeverMergesAccountsSharingAnEarlierIdentity(t *testing.T) {
	cases := map[string]auth.Credential{
		"shared account":      {Type: "oauth", AccountID: "team-1"},
		"shared organization": {Type: "oauth", OrgID: "org-1"},
	}
	for name, shared := range cases {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			store := loadStore(t, home)
			login := func(access, refresh string) {
				next := shared
				next.Access, next.Refresh = access, refresh
				if err := store.AddSlot("xai", next); err != nil {
					t.Fatal(err)
				}
			}
			login("first-1", "grant-a")
			rotate(t, store, storedSlotID(t, store, "xai", 0), func(c *auth.Credential) {
				c.Access, c.Refresh, c.Email = "first-2", "grant-b", "first@example.com"
			})

			login("second-1", "grant-c")
			slots := xaiSlots(t, home)
			requireAccess(t, slots, "first-2", "second-1")
			rotate(t, store, slots[1].ID, func(c *auth.Credential) { c.Access = "second-2" })
			requireAccess(t, xaiSlots(t, home), "first-2", "second-2")
		})
	}
}

func collidingLogin(t *testing.T) string {
	t.Helper()
	store := loadStore(t, t.TempDir())
	login := auth.Credential{Type: "oauth", AccountID: "team-1", Access: "first", Refresh: "grant-a"}
	if err := store.AddSlot("xai", login); err != nil {
		t.Fatal(err)
	}
	rotate(t, store, storedSlotID(t, store, "xai", 0), func(c *auth.Credential) { c.Email = "first@example.com" })
	login.Access, login.Refresh = "second", "grant-c"
	if err := store.AddSlot("xai", login); err != nil {
		t.Fatal(err)
	}
	slots, err := store.StoredSlots(t.Context(), "xai")
	if err != nil || len(slots) != 2 {
		t.Fatalf("slots = %d, err = %v", len(slots), err)
	}
	return slots[1].ID
}

func TestStore_CollidingLoginIDsDoNotDeriveFromTheToken(t *testing.T) {
	first, second := collidingLogin(t), collidingLogin(t)
	digest := sha256.Sum256([]byte("grant-c"))
	if first == second || strings.Contains(first, hex.EncodeToString(digest[:8])) {
		t.Fatalf("slot ids are not random: %q, %q", first, second)
	}
}

func TestStore_IgnoresAMalformedRotation(t *testing.T) {
	home := t.TempDir()
	writeAuthFile(t, home, "auth.json", `{"xai":{"type":"oauth","access":"a","refresh":"r","account_id":"acct-1","rotation":"x"}}`, 0o600)
	slots := xaiSlots(t, home)
	if len(slots) != 1 || slots[0].Rotation != 0 {
		t.Fatalf("slots = %+v", slots)
	}
}

func TestStore_RejectsAnIDThatIsNotAString(t *testing.T) {
	home := t.TempDir()
	writeAuthFile(t, home, "auth.json", `{"xai":{"type":"oauth","access":"a","refresh":"r","account_id":"acct-1","id":7}}`, 0o600)
	if _, err := auth.Load(t.Context(), home); err == nil || !strings.Contains(err.Error(), "xai") {
		t.Fatalf("load = %v, want an error naming the provider", err)
	}
}

func TestStore_RotationMarkOrdersByCounterOnly(t *testing.T) {
	home := t.TempDir()
	store := loadStore(t, home)
	if err := store.AddSlot("xai", auth.Credential{Type: "oauth", AccountID: "acct-1", Refresh: "r"}); err != nil {
		t.Fatal(err)
	}
	id := storedSlotID(t, store, "xai", 0)
	asked := store.Mark()
	rotated := rotate(t, loadStore(t, home), id, func(c *auth.Credential) { c.Access = "next" })
	if !asked.Precedes("xai", rotated) || store.Mark().Precedes("xai", rotated) || xaiSlots(t, home)[0].Rotation != 1 {
		t.Fatalf("rotation %d is not ordered against its marks", rotated.Rotation)
	}
	writeAuthFile(t, home, "auth.json", "{", 0o600)
	if store.Mark().Precedes("xai", rotated) {
		t.Fatal("an unreadable store must not mark any token as newer")
	}
}
