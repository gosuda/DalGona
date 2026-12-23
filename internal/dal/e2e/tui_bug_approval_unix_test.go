//go:build unix

package e2e

import (
	"context"
	"log/slog"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/app"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpcserver"
	"github.com/gosuda/dalgona/llmstub"
)

type bugTUI struct {
	*ptySession
	home string
	mu   sync.Mutex
	sent []string
}

func (b *bugTUI) submit(_ context.Context, req rpcserver.BugSubmitRequest) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sent = append(b.sent, req.Body)
	return "https://github.com/gosuda/dalgona/issues/1", nil
}

func (b *bugTUI) delivered() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.sent)
}

func (b *bugTUI) bundles(t *testing.T) []string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(b.home, "bug-bundles", "*.md"))
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func (b *bugTUI) shows(t *testing.T, fragments ...string) {
	t.Helper()
	b.waitUntil(t, strings.Join(fragments, " and "), ptyWaitTimeout, func(_, screen, _ string) bool {
		return containsAll(screen, fragments...)
	})
}

func (b *bugTUI) submitArmed(t *testing.T) {
	t.Helper()
	time.Sleep(550 * time.Millisecond)
	b.sendInput(t, "\r")
}

func previewBugInTUI(t *testing.T) *bugTUI {
	t.Helper()
	b := &bugTUI{home: t.TempDir()}
	stub := httptest.NewServer(llmstub.NewHandler(loadFixture(t), llmstub.Options{Key: ptyStubKey}))
	t.Cleanup(stub.Close)
	writePTYConfig(t, b.home, stub.URL+"/v1")
	t.Setenv("DAL_HOME", b.home)
	t.Setenv("LOCAL_LLM_KEY", ptyStubKey)
	ws := newPTYWorkspace(t)
	host, closeHost, err := app.NewHost(t.Context(), app.Options{Product: config.ProductDal, Cwd: ws})
	if err != nil {
		t.Fatal(err)
	}
	clientPipe, serverPipe := net.Pipe()
	served := make(chan error, 1)
	options := rpcserver.ServeOptions{BugSubmit: b.submit, Logger: slog.New(slog.DiscardHandler)}
	go func() { served <- rpcserver.ServeWith(t.Context(), serverPipe, host, options) }()
	t.Cleanup(func() {
		if err := clientPipe.Close(); err != nil {
			t.Errorf("close bug client: %v", err)
		}
		if err := <-served; err != nil {
			t.Errorf("serve bug daemon: %v", err)
		}
		if err := closeHost(); err != nil {
			t.Errorf("close bug daemon host: %v", err)
		}
	})
	b.ptySession = startPipedTUI(t, ws, clientPipe, 160, 40).session
	b.shows(t, "Send a prompt", "local/qwen-test")
	b.waitSettled(t, ptySettleQuiet)
	b.sendInput(t, "/bug dock drift\r")
	b.shows(t, "Redacted local bundle ready", "r new preview")
	return b
}

func TestBugSubmitSendsThePreviewedBytes(t *testing.T) {
	b := previewBugInTUI(t)
	previews := b.bundles(t)
	if len(previews) != 1 {
		t.Fatalf("previews = %v, want one", previews)
	}
	previewed, err := os.ReadFile(previews[0])
	if err != nil {
		t.Fatal(err)
	}
	b.submitArmed(t)
	b.shows(t, "GitHub issue submitted")
	if sent := b.delivered(); !slices.Equal(sent, []string{string(previewed)}) {
		t.Fatalf("sent = %q, want exactly the previewed bytes %q", sent, previewed)
	}
}

func TestBugSubmitRefusesAChangedPreviewAndOffersANewOne(t *testing.T) {
	b := previewBugInTUI(t)
	previews := b.bundles(t)
	if len(previews) != 1 {
		t.Fatalf("previews = %v, want one", previews)
	}
	if err := os.WriteFile(previews[0], []byte("unreviewed bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	b.submitArmed(t)
	b.shows(t, "build a new preview", "r new preview")
	if sent := b.delivered(); len(sent) != 0 {
		t.Fatalf("a changed preview was sent: %q", sent)
	}
	b.sendInput(t, "r")
	b.waitUntil(t, "a second preview", ptyWaitTimeout, func(_, screen, _ string) bool {
		return len(b.bundles(t)) == 2 && !strings.Contains(screen, "build a new preview")
	})
}
