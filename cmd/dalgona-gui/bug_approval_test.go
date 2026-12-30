//go:build gui

package main

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"image"
	"io"
	"log/slog"
	"net"
	"os"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/app"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/rpcserver"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
)

const (
	bugConsentLabel = "I consent to sending the masked diagnostic bundle"
	bugPreviewLabel = "Create masked bundle"
	bugSubmitLabel  = "Submit with consent"
	bugRefusal      = "rpc error -32602: preview bundle changed, nothing sent: build a new preview"
)

type silentClient struct{}

func (silentClient) Notification(string, jsontext.Value) {}

func (silentClient) Request(context.Context, string, jsontext.Value) (any, error) {
	return nil, io.ErrUnexpectedEOF
}

type bugWindow struct {
	rig     *guitest.Rig
	preview rpc.BugBundleResult
	sent    []string
	replies atomic.Int32
}

func serveBugDaemon(t *testing.T, submit func(context.Context, rpcserver.BugSubmitRequest) (string, error)) *rpc.Conn {
	t.Helper()
	t.Setenv("DALGONA_HOME", t.TempDir())
	host, closeHost, err := app.NewHost(t.Context(), app.Options{Product: config.ProductDalgona})
	if err != nil {
		t.Fatal(err)
	}
	serverEnd, clientEnd := net.Pipe()
	served := make(chan error, 1)
	options := rpcserver.ServeOptions{BugSubmit: submit, Logger: slog.New(slog.DiscardHandler)}
	go func() { served <- rpcserver.ServeWith(t.Context(), serverEnd, host, options) }()
	conn := rpc.Dial(t.Context(), clientEnd, silentClient{})
	t.Cleanup(func() {
		if err := conn.Close(); err != nil {
			t.Errorf("close bug client: %v", err)
		}
		if err := <-served; err != nil {
			t.Errorf("serve bug daemon: %v", err)
		}
		if err := closeHost(); err != nil {
			t.Errorf("close bug daemon host: %v", err)
		}
	})
	return conn
}

func openBugWindow(t *testing.T) *bugWindow {
	t.Helper()
	w := &bugWindow{}
	daemon := serveBugDaemon(t, func(_ context.Context, req rpcserver.BugSubmitRequest) (string, error) {
		w.sent = append(w.sent, req.Body)
		return "https://github.com/gosuda/dalgona/issues/1", nil
	})
	assets, err := guitest.LoadAssets()
	if err != nil {
		t.Fatal(err)
	}
	w.rig = galleryWindow(t, assets, guitest.Scene{Size: image.Pt(900, 1600), Setup: func(f *guitest.Fixture) error {
		f.Handlers[rpc.MethodBugBundle] = func(ctx context.Context, raw jsontext.Value) (any, error) {
			var reply jsontext.Value
			if err := daemon.Call(ctx, rpc.MethodBugBundle, raw, &reply); err != nil {
				return nil, err
			}
			err := json.Unmarshal(reply, &w.preview)
			w.replies.Add(1)
			return reply, err
		}
		return nil
	}})
	w.rig.Shell.OpenPanel(shell.Route{Panel: "bug"})
	w.must(t, w.rig.Wait(bugPreviewLabel))
	w.createPreview(t)
	w.consent(t)
	return w
}

func (w *bugWindow) must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (w *bugWindow) createPreview(t *testing.T) {
	t.Helper()
	seen := w.replies.Load()
	w.must(t, w.rig.Click(bugPreviewLabel))
	w.must(t, w.rig.Until("a new masked bundle", func() bool {
		return w.replies.Load() > seen && w.rig.HasLabel("Masked diagnostic bundle created locally.")
	}))
}

func (w *bugWindow) consent(t *testing.T) {
	t.Helper()
	box := w.rig.Access.Find(t, bugConsentLabel, platform.RoleCheckBox)
	w.rig.Access.Request(t, box, platform.ActionActivate)
	w.must(t, w.rig.Until("enabled submit", func() bool {
		button, ok := w.rig.Button(bugSubmitLabel)
		return ok && !button.Desc.Disabled
	}))
}

func TestBugSubmitSendsThePreviewedBytes(t *testing.T) {
	w := openBugWindow(t)
	previewed, err := os.ReadFile(w.preview.BundlePath)
	w.must(t, err)
	w.must(t, w.rig.Click(bugSubmitLabel))
	w.must(t, w.rig.Wait("Diagnostic bundle submitted with consent."))
	if !slices.Equal(w.sent, []string{string(previewed)}) {
		t.Fatalf("sent = %q, want exactly the previewed bytes %q", w.sent, previewed)
	}
}

func TestBugSubmitRefusesAChangedPreviewAndOffersANewOne(t *testing.T) {
	w := openBugWindow(t)
	changed, changedDigest := w.preview.BundlePath, w.preview.Digest
	w.must(t, os.WriteFile(changed, []byte("unreviewed bytes"), 0o600))
	w.must(t, w.rig.Click(bugSubmitLabel))
	w.must(t, w.rig.Wait(bugRefusal))
	if len(w.sent) != 0 {
		t.Fatalf("a changed preview was sent: %q", w.sent)
	}
	w.createPreview(t)
	if w.preview.BundlePath == changed {
		t.Fatalf("new preview reused %q", changed)
	}
	rebuiltPath, rebuiltDigest := w.preview.BundlePath, w.preview.Digest
	rebuilt, err := os.ReadFile(rebuiltPath)
	w.must(t, err)
	w.consent(t)
	w.must(t, w.rig.Click(bugSubmitLabel))
	w.must(t, w.rig.Wait("Diagnostic bundle submitted with consent."))
	if !slices.Equal(w.sent, []string{string(rebuilt)}) {
		t.Fatalf("sent = %q, want exactly the rebuilt bytes %q", w.sent, rebuilt)
	}
	if rebuiltPath == changed || rebuiltDigest == changedDigest {
		t.Fatalf("resent bundle still names the refused preview: path %q digest %q, changed path %q digest %q", rebuiltPath, rebuiltDigest, changed, changedDigest)
	}
}
