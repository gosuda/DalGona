package auth

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

func TestSlotKeyStampDetectsIdenticalReplacement(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "auth-slots.key")
	writeTestKey(t, path, 1)
	_, stamp, err := loadSlotKey(home)
	if err != nil || !stamp.current(home) {
		t.Fatal("initial key stamp not current", err)
	}
	if err = os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	writeTestKey(t, path, 1)
	modified := stamp.file.ModTime()
	if err = os.Chtimes(path, modified, modified); err != nil {
		t.Fatal(err)
	}
	if stamp.current(home) {
		t.Fatal("identical replacement retained the original file identity")
	}
}

func TestSlotKeyRejectsInvalidReplacements(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix permissions and unprivileged symlinks")
	}
	home := t.TempDir()
	path := filepath.Join(home, "auth-slots.key")
	writeTestKey(t, path, 1)
	_, stamp, err := loadSlotKey(home)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(path, 0o400); err != nil {
		t.Fatal(err)
	}
	if stamp.current(home) {
		t.Fatal("accepted changed key permissions")
	}
	if err = os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(path+".old", path); err != nil {
		t.Fatal(err)
	}
	if stamp.current(home) {
		t.Fatal("followed a symlink to the original key")
	}
}

func writeTestKey(t *testing.T, path string, value byte) []byte {
	t.Helper()
	key := bytes.Repeat([]byte{value}, sha256.Size)
	if err := os.WriteFile(path, key, 0o600); err != nil {
		t.Fatal(err)
	}
	return key
}

func TestSlotKeyPublicationKeepsExistingWinner(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "auth-slots.key")
	temporary := filepath.Join(home, ".credentials-loser.tmp")
	winner := writeTestKey(t, path, 1)
	writeTestKey(t, temporary, 2)
	if err := publishSlotKey(temporary, path); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, winner) {
		t.Fatal("losing publisher replaced the existing key", err)
	}
	if _, err = os.Stat(temporary); !os.IsNotExist(err) {
		t.Fatal("losing publisher did not remove its staged key", err)
	}
}

func TestConcurrentUnknownSlotKeyCreation(t *testing.T) {
	home := t.TempDir()
	const raw = `{"mcp-web":{"type":"api_key","key":"legacy-key"}}`
	var creators [16]authEntries
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range creators {
		wg.Go(func() {
			entries := &creators[i]
			entries.dir = home
			entries.slots = make(map[string][]Credential)
			entries.raw = make(map[string]jsontext.Value)
			<-start
			if err := readObject([]byte(raw), entries.add); err != nil {
				t.Error(err)
			}
		})
	}
	close(start)
	wg.Wait()
	checkInitialSlotIDs(t, home, creators[:])
	entries, err := os.ReadDir(home)
	if err != nil || len(entries) != 1 || entries[0].Name() != "auth-slots.key" {
		t.Fatal("unexpected files after concurrent key creation", err)
	}
}

func checkInitialSlotIDs(t *testing.T, home string, creators []authEntries) {
	t.Helper()
	path := filepath.Join(home, "auth-slots.key")
	winner, err := os.ReadFile(path)
	if err != nil || len(winner) != sha256.Size {
		t.Fatal("missing winner", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha256.New, winner)
	_, _ = mac.Write([]byte(`mcp-web{"key":"legacy-key","type":"api_key"}`))
	id := hex.EncodeToString(mac.Sum(nil))[:16]
	hash := sha256.Sum256(winner)
	for i := range creators {
		creator := &creators[i]
		if !bytes.Equal(creator.key, winner) || creator.keyStamp.hash != hash || !os.SameFile(info, creator.keyStamp.file) {
			t.Fatalf("creator %d did not initially adopt and stamp the winning key", i)
		}
		checkInitialSlotID(t, creator.slots["mcp-web"], id)
	}
}

func checkInitialSlotID(t *testing.T, slots []Credential, want string) {
	t.Helper()
	if len(slots) != 1 || slots[0].ID != want {
		t.Fatal("creator did not initially derive the winning ID")
	}
}
