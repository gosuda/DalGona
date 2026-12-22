package config_test

import (
	"slices"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestConcurrentTrustWorkspacePreservesBoth(t *testing.T) {
	home := t.TempDir()
	paths := []string{t.TempDir(), t.TempDir()}
	unlock, err := auth.LockHome(home)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	results := make(chan error, len(paths))
	for _, path := range paths {
		go func() {
			started <- struct{}{}
			results <- config.TrustWorkspace(home, path)
		}()
	}
	for range paths {
		<-started
	}
	if err = unlock(); err != nil {
		t.Error(err)
	}
	for range paths {
		if resultErr := <-results; resultErr != nil {
			t.Error(resultErr)
		}
	}
	requireTrusted(t, home, paths)
}

func requireTrusted(t *testing.T, home string, paths []string) {
	t.Helper()
	trusted, err := config.TrustedWorkspaces(home)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		if !slices.Contains(trusted, config.CanonicalWorkspace(path)) {
			t.Fatalf("trusted workspaces %v omit %q", trusted, path)
		}
	}
}
