package advisor_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/advisor"
)

func writeWatchdogFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func block(path, body string) string {
	return `<watchdog path="` + path + `">` + body + `</watchdog>`
}

func TestWatchdog_relativeRootsAreNotPrefixedTwice(t *testing.T) {
	t.Chdir(t.TempDir())
	writeWatchdogFile(t, filepath.Join("repo", ".git", "HEAD"), "ref: refs/heads/main\n")
	var want []string
	for _, dir := range []string{"home", "repo"} {
		path := filepath.Join(dir, "WATCHDOG.md")
		writeWatchdogFile(t, path, dir)
		writeWatchdogFile(t, filepath.Join(dir, path), "unrelated nested guidance")
		want = append(want, block(path, dir))
	}
	if got := advisor.Watchdog("home", "repo"); got != strings.Join(want, "\n\n") {
		t.Fatalf("Watchdog = %q, want relative home and repository blocks %q", got, want)
	}
}

func TestWatchdog_orderFromHomeThroughRepositoryToCwd(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	home := filepath.Join(base, "home")
	root := filepath.Join(base, "outer", "repo")
	cwd := filepath.Join(root, "a", "b")
	files := map[string]string{
		filepath.Join(home, "WATCHDOG.md"):                 "home",
		filepath.Join(base, "outer", "WATCHDOG.md"):        "outside repo",
		filepath.Join(root, "WATCHDOG.md"):                 "root",
		filepath.Join(root, ".dalgona", "WATCHDOG.md"):     "root dalgona",
		filepath.Join(root, "a", "WATCHDOG.md"):            "a",
		filepath.Join(cwd, ".dalgona", "WATCHDOG.md"):      "b dalgona",
		filepath.Join(root, "a", "sibling", "WATCHDOG.md"): "sibling",
	}
	for path, body := range files {
		writeWatchdogFile(t, path, body)
	}
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeWatchdogFile(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/main\n")
	want := strings.Join([]string{
		block(filepath.Join(home, "WATCHDOG.md"), "home"),
		block(filepath.Join(root, "WATCHDOG.md"), "root"),
		block(filepath.Join(root, ".dalgona", "WATCHDOG.md"), "root dalgona"),
		block(filepath.Join(root, "a", "WATCHDOG.md"), "a"),
		block(filepath.Join(cwd, ".dalgona", "WATCHDOG.md"), "b dalgona"),
	}, "\n\n")
	if got := advisor.Watchdog(home, cwd); got != want {
		t.Fatalf("Watchdog =\n%s\nwant\n%s", got, want)
	}
}

func TestWatchdog_gitFileMarksWorktreeRoot(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	root := filepath.Join(base, "worktree")
	cwd := filepath.Join(root, "pkg")
	writeWatchdogFile(t, filepath.Join(root, ".git"), "gitdir: /elsewhere\n")
	writeWatchdogFile(t, filepath.Join(root, "WATCHDOG.md"), "root")
	writeWatchdogFile(t, filepath.Join(cwd, "WATCHDOG.md"), "pkg")
	want := block(filepath.Join(root, "WATCHDOG.md"), "root") + "\n\n" + block(filepath.Join(cwd, "WATCHDOG.md"), "pkg")
	if got := advisor.Watchdog(filepath.Join(base, "no-home"), cwd); got != want {
		t.Fatalf("Watchdog = %q, want %q", got, want)
	}
}

func TestWatchdog_invalidGitFileIsNoRepositoryRoot(t *testing.T) {
	t.Parallel()
	for name, marker := range map[string]string{
		"no gitdir prefix":       "/elsewhere\n",
		"gitdir without a path":  "gitdir:  \n",
		"indented gitdir prefix": "  gitdir: /elsewhere\n",
		"empty file":             "",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := filepath.Join(t.TempDir(), "worktree")
			cwd := filepath.Join(root, "pkg")
			writeWatchdogFile(t, filepath.Join(root, ".git"), marker)
			writeWatchdogFile(t, filepath.Join(root, "WATCHDOG.md"), "root")
			writeWatchdogFile(t, filepath.Join(cwd, "WATCHDOG.md"), "pkg")
			want := block(filepath.Join(cwd, "WATCHDOG.md"), "pkg")
			if got := advisor.Watchdog(filepath.Join(root, "no-home"), cwd); got != want {
				t.Fatalf("Watchdog = %q, want %q", got, want)
			}
		})
	}
}

func TestWatchdog_withoutRepositoryReadsOnlyCwd(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	if err := os.Mkdir(filepath.Join(base, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	cwd := filepath.Join(base, "project", "sub")
	writeWatchdogFile(t, filepath.Join(base, "project", "WATCHDOG.md"), "parent")
	writeWatchdogFile(t, filepath.Join(cwd, "WATCHDOG.md"), "cwd")
	want := block(filepath.Join(cwd, "WATCHDOG.md"), "cwd")
	if got := advisor.Watchdog(filepath.Join(base, "no-home"), cwd); got != want {
		t.Fatalf("Watchdog = %q, want %q", got, want)
	}
}

func TestWatchdog_homeInsideProjectAppearsOnceAndPathIsEscaped(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	cwd := filepath.Join(base, "a&'b")
	home := filepath.Join(cwd, ".dalgona")
	writeWatchdogFile(t, filepath.Join(home, "WATCHDOG.md"), "<raw & kept>")
	escaped := filepath.Join(base, "a&amp;&#39;b", ".dalgona", "WATCHDOG.md")
	want := `<watchdog path="` + escaped + `"><raw & kept></watchdog>`
	if got := advisor.Watchdog(home, cwd); got != want {
		t.Fatalf("Watchdog = %q, want %q", got, want)
	}
}

func TestWatchdog_noFiles(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	if got := advisor.Watchdog(filepath.Join(base, "home"), base); got != "" {
		t.Fatalf("Watchdog = %q, want empty", got)
	}
}

func TestWatchdog_capsOversizedFile(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	body := strings.Repeat("watchdog rule\n", 1<<16)
	writeWatchdogFile(t, filepath.Join(base, "WATCHDOG.md"), body)
	got := advisor.Watchdog(filepath.Join(base, "no-home"), base)
	content, ok := strings.CutPrefix(got, `<watchdog path="`+filepath.Join(base, "WATCHDOG.md")+`">`)
	if !ok {
		t.Fatalf("Watchdog = %.200q, want a block for the cwd file", got)
	}
	content, ok = strings.CutSuffix(content, "</watchdog>")
	if !ok || content == "" || len(content) >= len(body) || !strings.HasPrefix(body, content) {
		t.Fatalf("Watchdog content has %d bytes, want a non-empty strict prefix of the %d-byte file", len(content), len(body))
	}
}

func TestWatchdog_emptyCwdReadsOnlyHome(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	writeWatchdogFile(t, filepath.Join(home, "WATCHDOG.md"), "home")
	writeWatchdogFile(t, filepath.Join(base, "WATCHDOG.md"), "process cwd")
	writeWatchdogFile(t, filepath.Join(base, ".dalgona", "WATCHDOG.md"), "process cwd dalgona")
	t.Chdir(base)
	want := block(filepath.Join(home, "WATCHDOG.md"), "home")
	if got := advisor.Watchdog(home, ""); got != want {
		t.Fatalf("Watchdog = %q, want %q", got, want)
	}
}
