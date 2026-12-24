package figureassets

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"strings"
	"testing"
)

func TestVerify(t *testing.T) {
	if err := Verify(); err != nil {
		t.Fatal(err)
	}
	if err := Verify(); err != nil {
		t.Fatal(err)
	}
}

func TestManifestMatchesPins(t *testing.T) {
	manifest := Manifest()
	if len(manifest) == 0 {
		t.Fatal("manifest is empty")
	}
	if got := sha256.Sum256(manifest); got == ([32]byte{}) {
		t.Fatal("manifest digest is zero")
	}
	if err := fs.WalkDir(Files, "js", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		return checkPinned(string(manifest), path)
	}); err != nil {
		t.Fatal(err)
	}
}

func checkPinned(listed, path string) error {
	if path == "js/SHA256SUMS" || path == "js/NOTICE" {
		return nil
	}
	data, err := Files.ReadFile(path)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	pin := hex.EncodeToString(sum[:]) + "  " + strings.TrimPrefix(path, "js/") + "\n"
	if !strings.Contains(listed, pin) {
		return fmt.Errorf("vendored file %s has no pinned digest %s", path, pin)
	}
	return nil
}

func TestRead(t *testing.T) {
	for _, name := range []string{"SHA256SUMS", "NOTICE", "nomnoml/nomnoml.js", "graphre/graphre.js", "beautiful-mermaid/index.js"} {
		data, err := Read(name)
		if err != nil {
			t.Errorf("Read(%q): %v", name, err)
			continue
		}
		if len(data) == 0 {
			t.Errorf("Read(%q) is empty", name)
		}
	}
	if string(mustRead(t, "SHA256SUMS")) != string(Manifest()) {
		t.Fatal("Read(SHA256SUMS) differs from Manifest()")
	}
	if _, err := Read("missing.js"); err == nil {
		t.Fatal("Read(missing.js) succeeded, want an error")
	}
	if _, err := Read("../SHA256SUMS"); err == nil {
		t.Fatal("Read(../SHA256SUMS) succeeded, want an error")
	}
}

func mustRead(t *testing.T, name string) []byte {
	t.Helper()
	data, err := Read(name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
