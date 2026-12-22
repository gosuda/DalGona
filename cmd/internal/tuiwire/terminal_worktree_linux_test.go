//go:build linux

package tuiwire

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/app"
)

func seedGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("seed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "user.name", "test"},
		{"config", "user.email", "test@example.com"},
		{"add", "README.md"},
		{"commit", "-qm", "seed"},
	} {
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}
	return dir
}

func TestRunCLIRefusesInvalidKeysBeforeWorktree(t *testing.T) {
	home := writeTerminalKeysHome(t, "[keys]\nreview = \"Ctrl+C\"\n", "")
	repo := seedGitRepo(t)
	t.Chdir(repo)
	conn := &touchedConn{}
	var stderr bytes.Buffer
	env := terminalKeysEnv(t, home, conn, &stderr)
	ctx, cancel := context.WithTimeout(t.Context(), guard)
	defer cancel()
	if code := app.RunCLI(ctx, env, []string{"--worktree"}); code == 0 {
		t.Fatalf("RunCLI started --worktree with a reserved chord, want nonzero refusal; stderr %q", stderr.String())
	}
	requireKeysDiagnostic(t, stderr.String(), "review")
	if n := conn.dialed.Load(); n != 0 {
		t.Fatalf("RunCLI dialed the connection %d times, want 0", n)
	}
	if _, err := os.Stat(filepath.Join(repo, ".outline", "worktree")); !os.IsNotExist(err) {
		t.Fatalf("RunCLI created the worktree directory before refusing invalid keys: stat err %v", err)
	}
	out, err := exec.CommandContext(t.Context(), "git", "-C", repo, "worktree", "list", "--porcelain").Output()
	if err != nil {
		t.Fatal(err)
	}
	if n := bytes.Count(out, []byte("worktree ")); n != 1 {
		t.Fatalf("git lists %d worktrees after refusal, want only the main one:\n%s", n, out)
	}
}
