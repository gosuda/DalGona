//go:build linux

package tuiwire

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/gosuda/dalgona/internal/dal/app"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/tui"
)

func openPty(t *testing.T) *os.File {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatalf("open a pseudo-terminal: %v", err)
	}
	t.Cleanup(func() { _ = master.Close() })
	go func() { _, _ = io.Copy(io.Discard, master) }()
	fd := int(master.Fd())
	if err = unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	number, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	slave, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", number), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = slave.Close() })
	if err = unix.IoctlSetWinsize(int(slave.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 30, Col: 100}); err != nil {
		t.Fatal(err)
	}
	return slave
}

func TestRunStartsOnTerminalStdout(t *testing.T) {
	conn := &touchedConn{first: make(chan struct{})}
	stdout := openPty(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- Local(conn.dial)(ctx, app.TUIOptions{Stdin: strings.NewReader(""), Stdout: stdout})
	}()
	select {
	case <-conn.first:
	case err := <-done:
		t.Fatalf("Run returned %v before it used the connection, want the interface started on a terminal stdout", err)
	case <-time.After(guard):
		t.Fatal("Run did not use the connection on a terminal stdout")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned %v after ctx ended, want nil", err)
		}
	case <-time.After(guard):
		t.Fatal("Run did not return after ctx ended")
	}
	if n := conn.closed.Load(); n != 1 {
		t.Fatalf("terminal closed its transport %d times, want 1", n)
	}
}

func writeTerminalKeysHome(t *testing.T, configBody, settingsBody string) string {
	t.Helper()
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(configBody), 0o600); err != nil {
		t.Fatalf("write config.toml: %v", err)
	}
	if err := os.WriteFile(filepath.Join(home, "settings.toml"), []byte(settingsBody), 0o600); err != nil {
		t.Fatalf("write settings.toml: %v", err)
	}
	t.Setenv("DAL_HOME", home)
	return home
}

func terminalKeysEnv(t *testing.T, home string, conn *touchedConn, stderr *bytes.Buffer) app.CLIEnv {
	t.Helper()
	return app.CLIEnv{
		Product:      config.ProductDal,
		Home:         home,
		Stdin:        strings.NewReader(""),
		Stdout:       openPty(t),
		Stderr:       stderr,
		TUI:          Local(conn.dial),
		ValidateKeys: tui.ValidateKeys,
	}
}

func requireKeysDiagnostic(t *testing.T, text string, tokens ...string) {
	t.Helper()
	if strings.Count(text, "\n") != 1 || !strings.HasSuffix(text, "\n") {
		t.Fatalf("stderr = %q, want one diagnostic line", text)
	}
	if !strings.Contains(text, "keys") {
		t.Fatalf("stderr = %q, want a [keys] diagnostic", text)
	}
	for _, token := range tokens {
		if strings.Contains(text, token) {
			return
		}
	}
	t.Fatalf("stderr = %q, want mention of one of %v", text, tokens)
}

func TestRunCLIRefusesInvalidKeysBeforeDial(t *testing.T) {
	tests := []struct {
		name     string
		config   string
		settings string
		tokens   []string
	}{
		{"unknown id", "", "[keys]\nbogus_action = \"Ctrl+X\"\n", []string{"bogus_action"}},
		{"collision with untouched default", "[keys]\nreview = \"Ctrl+R\"\n", "", []string{"review"}},
		{"unsupported chord", "[keys]\nreview = \"Ctrl+Shift+X\"\n", "", []string{"review"}},
		{"reserved chord", "[keys]\nreview = \"Ctrl+C\"\n", "", []string{"review"}},
		{"duplicate effective chord", "[keys]\nreview = \"Ctrl+X\"\nhistory = \"Ctrl+X\"\n", "", []string{"review", "history", "Ctrl+X"}},
		{"empty chord", "[keys]\nreview = \"\"\n", "", []string{"review"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			home := writeTerminalKeysHome(t, tc.config, tc.settings)
			conn := &touchedConn{}
			var stderr bytes.Buffer
			env := terminalKeysEnv(t, home, conn, &stderr)
			ctx, cancel := context.WithTimeout(t.Context(), guard)
			defer cancel()
			if code := app.RunCLI(ctx, env, nil); code == 0 {
				t.Fatalf("RunCLI started with %s, want nonzero refusal; stderr %q", tc.name, stderr.String())
			}
			requireKeysDiagnostic(t, stderr.String(), tc.tokens...)
			if n := conn.dialed.Load(); n != 0 {
				t.Fatalf("RunCLI dialed the connection %d times, want 0", n)
			}
			if n := conn.touched.Load(); n != 0 {
				t.Fatalf("RunCLI touched the connection %d times, want 0", n)
			}
		})
	}
}

func TestRunCLIStartsWhenSettingsOverrideRemovesKeysCollision(t *testing.T) {
	home := writeTerminalKeysHome(t, "[keys]\nreview = \"Ctrl+R\"\n", "[keys]\nhistory = \"Ctrl+X\"\n")
	conn := &touchedConn{first: make(chan struct{})}
	var stderr bytes.Buffer
	env := terminalKeysEnv(t, home, conn, &stderr)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan int, 1)
	go func() {
		done <- app.RunCLI(ctx, env, nil)
	}()
	select {
	case <-conn.first:
	case code := <-done:
		t.Fatalf("RunCLI returned %d before startup; stderr %q, want merged-valid startup", code, stderr.String())
	case <-time.After(guard):
		t.Fatal("RunCLI did not use the connection with merged-valid settings")
	}
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("RunCLI returned %d after ctx ended, want 0; stderr %q", code, stderr.String())
		}
	case <-time.After(guard):
		t.Fatal("RunCLI did not return after ctx ended")
	}
	if n := conn.dialed.Load(); n == 0 {
		t.Fatal("RunCLI did not dial the connection with merged-valid settings")
	}
	if n := conn.closed.Load(); n != 1 {
		t.Fatalf("terminal closed its transport %d times, want 1", n)
	}
}
