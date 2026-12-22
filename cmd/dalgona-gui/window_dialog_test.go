//go:build gui && linux

package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gioui.org/app"

	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform/desktop"
)

type chosen struct {
	result platform.DialogResult
	err    error
}

func dialogWindow(t *testing.T) *window {
	t.Helper()
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv("AT_SPI_BUS_ADDRESS", "unix:path=/nonexistent/dalgona-test/accessibility")
	native := desktop.New(new(app.Window), platform.NewAccessibilityTree(4, nil))
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	return &window{id: "window-1", ctx: ctx, cancel: cancel, native: native, dialogs: &dialogRouter{native: native, done: ctx.Done()}}
}

func (win *window) chooseInBackground(ctx context.Context) <-chan chosen {
	done := make(chan chosen, 1)
	go func() {
		result, err := win.dialogs.choose(ctx, platform.DialogRequest{Kind: platform.DialogOpenFiles, Title: "Attach files"})
		done <- chosen{result, err}
	}()
	return done
}

func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (win *window) dialogOwner() dialogOwner {
	win.dialogs.mu.Lock()
	defer win.dialogs.mu.Unlock()
	return win.dialogs.owner
}

func changeView(t *testing.T, win *window, view app.ViewEvent) {
	t.Helper()
	if done, err := win.handle(view); done || err != nil {
		t.Fatalf("a view event ended the window loop: %v", err)
	}
}

func TestNewViewEndsTheChooserAndDropsItsLateOutcome(t *testing.T) {
	win := dialogWindow(t)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/nonexistent/dalgona-test/stale")
	changeView(t, win, app.X11ViewEvent{Window: 0x4a00007})
	first := win.chooseInBackground(t.Context())
	waitUntil(t, "the outcome of the first dialog is queued", func() bool { return len(win.native.DialogOutcomes()) == 1 })
	select {
	case got := <-first:
		t.Fatalf("the chooser returned %+v before a frame or a view event delivered an outcome", got)
	default:
	}

	changeView(t, win, app.X11ViewEvent{Window: 0x4a00008})
	select {
	case got := <-first:
		if !errors.Is(got.err, desktop.ErrNoView) || len(got.result.Files) != 0 {
			t.Fatalf("the chooser of the earlier view got %+v, want ErrNoView and no files", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a new view did not end the chooser of the earlier view")
	}
	if owner := win.dialogOwner(); owner != noDialog {
		t.Fatalf("dialog owner %d after the view changed, want none", owner)
	}

	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/nonexistent/dalgona-test/current")
	second := win.chooseInBackground(t.Context())
	waitUntil(t, "the second chooser owns the dialog", func() bool { return win.dialogOwner() == chooserDialog })
	awaitOwnOutcome(t, win, second)
}

func awaitOwnOutcome(t *testing.T, win *window, second <-chan chosen) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	poll := time.NewTimer(5 * time.Millisecond)
	defer poll.Stop()
	for {
		win.dialogs.drain(nil)
		poll.Reset(5 * time.Millisecond)
		select {
		case got := <-second:
			if got.err == nil || strings.Contains(got.err.Error(), "stale") || !strings.Contains(got.err.Error(), "current") {
				t.Fatalf("the chooser of the current view got %v, want only the outcome of its own dialog", got.err)
			}
			return
		case <-deadline:
			t.Fatal("the chooser of the current view never got its outcome")
		case <-poll.C:
		}
	}
}

func TestInvalidViewEndsTheChooser(t *testing.T) {
	win := dialogWindow(t)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/nonexistent/dalgona-test/stale")
	changeView(t, win, app.X11ViewEvent{Window: 0x4a00007})
	first := win.chooseInBackground(t.Context())
	waitUntil(t, "the chooser owns the dialog", func() bool { return win.dialogOwner() == chooserDialog })
	changeView(t, win, app.X11ViewEvent{})
	select {
	case got := <-first:
		if !errors.Is(got.err, desktop.ErrNoView) {
			t.Fatalf("the chooser got %v, want ErrNoView", got.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("an invalid view did not end the chooser")
	}
	if _, err := win.dialogs.choose(t.Context(), platform.DialogRequest{Kind: platform.DialogOpenFiles, Title: "Attach files"}); !errors.Is(err, desktop.ErrNoView) {
		t.Fatalf("a dialog without a view: %v, want ErrNoView", err)
	}
	if owner := win.dialogOwner(); owner != noDialog {
		t.Fatalf("a refused dialog left owner %d, want none", owner)
	}
}

func TestClosedWindowReleasesTheChooser(t *testing.T) {
	win := dialogWindow(t)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/nonexistent/dalgona-test/stale")
	changeView(t, win, app.X11ViewEvent{Window: 0x4a00007})
	first := win.chooseInBackground(t.Context())
	waitUntil(t, "the chooser owns the dialog", func() bool { return win.dialogOwner() == chooserDialog })
	win.cancel()
	select {
	case got := <-first:
		if !errors.Is(got.err, errWindowClosed) {
			t.Fatalf("the chooser got %v, want errWindowClosed", got.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("closing the window did not release the chooser")
	}
}

func holdViewAttachment(t *testing.T, win *window) func() {
	t.Helper()
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	port := listener.Addr().(*net.TCPAddr).Port
	t.Setenv("DISPLAY", fmt.Sprintf("127.0.0.1:%d", port-6000))
	t.Setenv("XAUTHORITY", filepath.Join(t.TempDir(), "absent"))
	if err = listener.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = win.handle(app.X11ViewEvent{Window: 0x4a00009})
	}()
	conn, err := listener.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	_ = listener.Close()
	t.Cleanup(func() { _ = conn.Close() })
	return func() {
		_ = conn.Close()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("the view did not finish attaching after the display closed")
		}
	}
}

func TestViewHandoffBackgroundChooserUsesReplacementView(t *testing.T) {
	win := dialogWindow(t)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/nonexistent/dalgona-test/current")
	changeView(t, win, app.X11ViewEvent{Window: 0x4a00007})
	changeView(t, win, app.X11ViewEvent{})
	finish := holdViewAttachment(t, win)
	admissionOpen := win.dialogs.mu.TryLock()
	if admissionOpen {
		win.dialogs.mu.Unlock()
	}
	result := win.chooseInBackground(t.Context())
	if admissionOpen {
		waitUntil(t, "the request enters the open router", func() bool {
			return len(result) != 0 || win.dialogOwner() == chooserDialog
		})
	}
	finish()
	awaitOwnOutcome(t, win, result)
	if owner := win.dialogOwner(); owner != noDialog {
		t.Fatalf("the replacement chooser left a stale owner: %d", owner)
	}
}
