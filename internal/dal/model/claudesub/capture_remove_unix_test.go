//go:build !windows

package claudesub

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func forceRemovalFailure(t *testing.T, dir, _ string) func() {
	t.Helper()
	parent := filepath.Dir(dir)
	info, err := os.Stat(parent)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(parent, 0o400); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := os.Chmod(parent, info.Mode().Perm()); err != nil {
			t.Errorf("restore temp dir mode: %v", err)
		}
		if err := os.RemoveAll(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Errorf("remove capture dir: %v", err)
		}
	}
}
