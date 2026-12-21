package battery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dalgona/discovery"
	"github.com/gosuda/dalgona/internal/dalgona/mcp"
)

func TestStatusesReleasesMutexWhileCheckingCredentials(t *testing.T) {
	synctest.Test(t, checkStatusLockWait)
}

func checkStatusLockWait(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	store, err := auth.Load(t.Context(), home)
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := auth.LockHome(home)
	if err != nil {
		t.Fatal(err)
	}
	const raw = `{"openai":{"type":"api_key","key":"legacy-openai"},"mcp-web":{"type":"oauth","access":"pending-access","account":"https://example.org/mcp"}}`
	if err = os.WriteFile(filepath.Join(home, "auth.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	group := &servers{
		creds:  mcpAuth{home: home, store: store},
		source: func(discovery.MCPServer) string { return "config" },
		runs:   map[string]*serverRun{"web": {spec: discovery.MCPServer{Name: "web", URL: "https://example.org/mcp", OAuth: true}}},
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan string, 1)
	go func() { done <- group.statuses(ctx)[0].Error }()
	synctest.Wait()
	if group.mu.TryLock() {
		group.mu.Unlock()
	} else {
		t.Error("credential wait holds the server group mutex")
	}
	select {
	case message := <-done:
		if !strings.Contains(message, context.DeadlineExceeded.Error()) {
			t.Errorf("status error = %q, want deadline", message)
		}
	case <-time.After(mcpStartTimeout + time.Second):
		t.Error("credential wait had no status deadline")
		cancel()
		<-done
	}
	cancel()
	if err = unlock(); err != nil {
		t.Fatal(err)
	}
}

func TestOAuthLookupDeadlineIsNotLoginRequired(t *testing.T) {
	home := t.TempDir()
	store, err := auth.Load(t.Context(), home)
	if err != nil {
		t.Fatal(err)
	}
	const issuer = "https://example.org"
	spec := discovery.MCPServer{Name: "web", URL: issuer + "/mcp", OAuth: true}
	if err = mcp.WriteRegistration(home, spec.Name, mcp.Registration{
		Resource: spec.URL, ClientID: "web", Issuer: issuer,
		AuthorizationEndpoint: issuer + "/login", TokenEndpoint: issuer + "/token",
	}); err != nil {
		t.Fatal(err)
	}
	unlock, err := auth.LockHome(home)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if unlockErr := unlock(); unlockErr != nil {
			t.Error(unlockErr)
		}
	}()
	const raw = `{"openai":{"type":"api_key","key":"legacy-openai"},"mcp-web":{"type":"oauth","access":"pending-access","account":"https://example.org/mcp"}}`
	if err = os.WriteFile(filepath.Join(home, "auth.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	_, _, err = connect(ctx, spec, mcpAuth{home: home, store: store})
	if !errors.Is(err, context.DeadlineExceeded) || failedState(spec.Name, err).Status != "failed" {
		t.Fatal("credential read timeout was treated as missing login", err)
	}
}
