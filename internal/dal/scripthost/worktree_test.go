package scripthost

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func runTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func writeWorktreeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func gitHeadSHA(t *testing.T, dir string) string {
	t.Helper()
	return strings.TrimSpace(runTestGit(t, dir, "rev-parse", "HEAD"))
}

func gitIndexState(t *testing.T, dir string) string {
	t.Helper()
	return runTestGit(t, dir, "ls-files", "-s")
}

func snapshotTreeNames(t *testing.T, dir, commitSHA string) []string {
	t.Helper()
	return strings.Fields(runTestGit(t, dir, "ls-tree", "-r", "--name-only", commitSHA))
}

func requireSnapshotFile(t *testing.T, dir, commitSHA, path, want string) {
	t.Helper()
	if got := runTestGit(t, dir, "show", commitSHA+":"+path); got != want {
		t.Fatalf("snapshot %s = %q, want %q", path, got, want)
	}
}

type parentState struct {
	head   string
	index  string
	staged map[string]string
}

func captureParentState(t *testing.T, dir string, staged map[string]string) parentState {
	t.Helper()
	return parentState{
		head:   gitHeadSHA(t, dir),
		index:  gitIndexState(t, dir),
		staged: staged,
	}
}

func (p parentState) requirePreserved(t *testing.T, dir, operation string) {
	t.Helper()
	if got := gitIndexState(t, dir); got != p.index {
		t.Fatalf("real index changed across %s:\nbefore:\n%s\nafter:\n%s", operation, p.index, got)
	}
	if got := gitHeadSHA(t, dir); got != p.head {
		t.Fatalf("HEAD changed across %s: before %s, after %s", operation, p.head, got)
	}
	for path, want := range p.staged {
		if got := runTestGit(t, dir, "show", ":"+path); got != want {
			t.Fatalf("real index %s across %s = %q, want earlier staged bytes %q", path, operation, got, want)
		}
	}
}

func initIgnoredTrackedRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runTestGit(t, dir, "init")
	runTestGit(t, dir, "config", "user.name", "Test")
	runTestGit(t, dir, "config", "user.email", "test@example.invalid")
	writeWorktreeFile(t, dir, ".gitignore", "*.secret\n")
	writeWorktreeFile(t, dir, "README.md", "hello\n")
	writeWorktreeFile(t, dir, "tracked.secret", "initial-secret\n")
	runTestGit(t, dir, "add", ".gitignore", "README.md")
	runTestGit(t, dir, "add", "-f", "tracked.secret")
	runTestGit(t, dir, "commit", "-m", "initial")
	return dir
}

func TestSnapshotTreeCommitPreservesForceAddedIgnoredFiles(t *testing.T) {
	t.Parallel()
	dir := initIgnoredTrackedRepo(t)
	writeWorktreeFile(t, dir, "tracked.secret", "updated-secret\n")
	writeWorktreeFile(t, dir, "untracked.secret", "ignored-only\n")
	writeWorktreeFile(t, dir, "staged.secret", "staged-secret\n")
	runTestGit(t, dir, "add", "-f", "staged.secret")
	writeWorktreeFile(t, dir, "staged.secret", "latest-secret\n")
	writeWorktreeFile(t, dir, "notes.txt", "untracked-notes\n")
	writeWorktreeFile(t, dir, "README.md", "hello-updated\n")
	parent := captureParentState(t, dir, map[string]string{"staged.secret": "staged-secret\n"})

	commitSHA, err := SnapshotTreeCommit(t.Context(), dir, t.TempDir())
	if err != nil {
		t.Fatalf("SnapshotTreeCommit: %v", err)
	}
	treeEntries := snapshotTreeNames(t, dir, commitSHA)
	if !slices.Contains(treeEntries, "tracked.secret") {
		t.Fatalf("snapshot tree %v dropped force-added ignored file tracked.secret", treeEntries)
	}
	if slices.Contains(treeEntries, "untracked.secret") {
		t.Fatalf("snapshot tree %v unexpectedly included untracked ignored file", treeEntries)
	}
	if !slices.Contains(treeEntries, "staged.secret") {
		t.Fatalf("snapshot tree %v dropped newly staged ignored file staged.secret", treeEntries)
	}
	if !slices.Contains(treeEntries, "notes.txt") {
		t.Fatalf("snapshot tree %v dropped untracked nonignored file notes.txt", treeEntries)
	}
	requireSnapshotFile(t, dir, commitSHA, "tracked.secret", "updated-secret\n")
	requireSnapshotFile(t, dir, commitSHA, "staged.secret", "latest-secret\n")
	requireSnapshotFile(t, dir, commitSHA, "README.md", "hello-updated\n")
	requireSnapshotFile(t, dir, commitSHA, "notes.txt", "untracked-notes\n")
	parent.requirePreserved(t, dir, "SnapshotTreeCommit")
	headEntries := strings.Fields(runTestGit(t, dir, "ls-tree", "-r", "--name-only", "HEAD"))
	if slices.Contains(headEntries, "staged.secret") {
		t.Fatalf("HEAD tree %v unexpectedly contains uncommitted staged.secret", headEntries)
	}
}

func TestSnapshotTreeCommitExcludesStagedDeletions(t *testing.T) {
	t.Parallel()
	dir := initIgnoredTrackedRepo(t)
	runTestGit(t, dir, "rm", "-q", "-f", "--", "tracked.secret")
	runTestGit(t, dir, "rm", "-q", "-f", "--", "README.md")
	writeWorktreeFile(t, dir, "tracked.secret", "recreated-ignored\n")
	parent := captureParentState(t, dir, nil)
	if strings.Contains(parent.index, "tracked.secret") {
		t.Fatalf("setup: real index %q still contains staged-deleted tracked.secret", parent.index)
	}
	commitSHA, err := SnapshotTreeCommit(t.Context(), dir, t.TempDir())
	if err != nil {
		t.Fatalf("SnapshotTreeCommit: %v", err)
	}
	treeEntries := snapshotTreeNames(t, dir, commitSHA)
	if slices.Contains(treeEntries, "tracked.secret") {
		t.Fatalf("snapshot tree %v included staged-deleted ignored file recreated as untracked", treeEntries)
	}
	if slices.Contains(treeEntries, "README.md") {
		t.Fatalf("snapshot tree %v included staged-deleted README.md", treeEntries)
	}
	if !slices.Contains(treeEntries, ".gitignore") {
		t.Fatalf("snapshot tree %v dropped surviving tracked .gitignore", treeEntries)
	}
	parent.requirePreserved(t, dir, "SnapshotTreeCommit")
}

func TestSnapshotTreeCommitFailedSnapshotLeavesIndexAndHeadUnchanged(t *testing.T) {
	t.Parallel()
	dir := initIgnoredTrackedRepo(t)
	writeWorktreeFile(t, dir, "staged.secret", "staged-secret\n")
	runTestGit(t, dir, "add", "-f", "staged.secret")
	writeWorktreeFile(t, dir, "staged.secret", "latest-secret\n")
	writeWorktreeFile(t, dir, "README.md", "hello-updated\n")
	parent := captureParentState(t, dir, map[string]string{"staged.secret": "staged-secret\n"})
	blocker := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blocker, []byte("not a directory\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := SnapshotTreeCommit(t.Context(), dir, blocker); err == nil {
		t.Fatal("SnapshotTreeCommit with blocker file as temp directory = nil error, want error")
	}
	parent.requirePreserved(t, dir, "failed SnapshotTreeCommit")
}

func TestApplyPatchAtomicModifiesForceAddedIgnoredFile(t *testing.T) {
	t.Parallel()
	dir := initIgnoredTrackedRepo(t)
	patch := []byte("diff --git a/tracked.secret b/tracked.secret\n--- a/tracked.secret\n+++ b/tracked.secret\n@@ -1 +1 @@\n-initial-secret\n+patched-secret\n")
	if err := ApplyPatchAtomic(t.Context(), dir, patch); err != nil {
		t.Fatalf("ApplyPatchAtomic: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "tracked.secret"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "patched-secret\n" {
		t.Fatalf("tracked.secret = %q, want %q", string(data), "patched-secret\n")
	}
}

func initWhitespaceRepo(t *testing.T, policy string) (string, parentState) {
	t.Helper()
	dir := initIgnoredTrackedRepo(t)
	if policy != "unset" {
		runTestGit(t, dir, "config", "--local", "apply.whitespace", policy)
	}
	writeWorktreeFile(t, dir, "local.txt", "staged\n")
	runTestGit(t, dir, "add", "local.txt")
	writeWorktreeFile(t, dir, "local.txt", "unstaged\n")
	requireWorktreeBytes(t, dir, "README.md", "hello\n")
	requireWorktreeBytes(t, dir, "tracked.secret", "initial-secret\n")
	requireWorktreeBytes(t, dir, "local.txt", "unstaged\n")
	return dir, captureParentState(t, dir, map[string]string{"local.txt": runTestGit(t, dir, "show", ":local.txt")})
}

func captureWorkerEdit(t *testing.T, dir, base, path, content string) []byte {
	t.Helper()
	wt := NodeWorktree{Dir: filepath.Join(t.TempDir(), "worker"), Base: base}
	if err := CreateWorktree(t.Context(), dir, wt.Dir, base); err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	t.Cleanup(func() { RemoveWorktree(dir, wt.Dir) })
	writeWorktreeFile(t, wt.Dir, path, content)
	node := Node{ID: "worker", Writes: []string{path}}
	patch, err := wt.CapturePatch(t.Context(), RecipeWorkspace{Subdir: "."}, node)
	if err != nil {
		t.Fatalf("CapturePatch for %s: %v", path, err)
	}
	if !bytes.Contains(patch, []byte(content)) {
		t.Fatalf("captured patch for %s lacks worker bytes %q: %q", path, content, patch)
	}
	return patch
}

func requireWorktreeBytes(t *testing.T, dir, path, want string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(dir, path))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Errorf("%s = %q, want %q", path, got, want)
	}
}

func requireWhitespaceInstall(t *testing.T, dir string, parent parentState, patches ...[]byte) {
	t.Helper()
	if err := ApplyPatchesAtomic(t.Context(), dir, patches); err != nil {
		t.Errorf("ApplyPatchesAtomic: %v", err)
	}
	parent.requirePreserved(t, dir, "ApplyPatchesAtomic")
	requireWorktreeBytes(t, dir, "local.txt", "unstaged\n")
	requireWorktreeBytes(t, dir, "README.md", "worker  \n")
}

func TestApplyPatchesAtomicPreservesWorkerWhitespace(t *testing.T) {
	t.Parallel()
	for _, policy := range []string{"unset", "fix", "error"} {
		t.Run(policy+"/single", func(t *testing.T) {
			t.Parallel()
			dir, parent := initWhitespaceRepo(t, policy)
			patch := captureWorkerEdit(t, dir, parent.head, "README.md", "worker  \n")
			requireWhitespaceInstall(t, dir, parent, patch)
		})
		t.Run(policy+"/disjoint", func(t *testing.T) {
			t.Parallel()
			dir, parent := initWhitespaceRepo(t, policy)
			first := captureWorkerEdit(t, dir, parent.head, "README.md", "worker  \n")
			second := captureWorkerEdit(t, dir, parent.head, "tracked.secret", "other  \n")
			requireWhitespaceInstall(t, dir, parent, first, second)
			requireWorktreeBytes(t, dir, "tracked.secret", "other  \n")
		})
		t.Run(policy+"/conflict", func(t *testing.T) {
			t.Parallel()
			dir, parent := initWhitespaceRepo(t, policy)
			first := captureWorkerEdit(t, dir, parent.head, "README.md", "incompatible\n")
			second := captureWorkerEdit(t, dir, parent.head, "README.md", "worker  \n")

			err := ApplyPatchesAtomic(t.Context(), dir, [][]byte{first, second})
			if !errors.Is(err, ErrMergeConflict) {
				t.Fatalf("ApplyPatchesAtomic = %v, want ErrMergeConflict", err)
			}
			parent.requirePreserved(t, dir, "conflicting patches")
			requireWorktreeBytes(t, dir, "README.md", "hello\n")
			requireWorktreeBytes(t, dir, "local.txt", "unstaged\n")
			requireWhitespaceInstall(t, dir, parent, second)
		})
	}
}

func envMap(entries []string) map[string]string {
	out := make(map[string]string, len(entries))
	for _, entry := range entries {
		k, v, ok := strings.Cut(entry, "=")
		if ok {
			out[k] = v
		}
	}
	return out
}

func TestHardenedGitEnvSanitizesAndAppendsConfig(t *testing.T) {
	t.Parallel()
	base := []string{
		"PATH=/usr/bin",
		"HOME=/tmp/home",
		"GIT_DIR=/evil/git",
		"GIT_WORK_TREE=/evil/wt",
		"GIT_INDEX_FILE=/evil/idx",
		"GIT_CONFIG_GLOBAL=/evil/cfg",
		"GIT_CONFIG_PARAMETERS='core.hooksPath=/evil'",
		"GIT_SSH_COMMAND=evil-ssh",
	}
	extraEnv := []string{"GIT_INDEX_FILE=/tmp/snap.index", "GIT_AUTHOR_NAME=dalgona"}
	extraCfg := [2]string{"http.https://example.invalid.extraHeader", "Authorization: Basic abc"}
	got := envMap(HardenedGitEnv(base, extraEnv, extraCfg))

	for _, stripped := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_CONFIG_PARAMETERS", "GIT_SSH_COMMAND"} {
		if _, ok := got[stripped]; ok {
			t.Fatalf("HardenedGitEnv leaked %s=%q", stripped, got[stripped])
		}
	}
	want := map[string]string{
		"PATH":                "/usr/bin",
		"HOME":                "/tmp/home",
		"GIT_TERMINAL_PROMPT": "0",
		"GIT_CONFIG_NOSYSTEM": "1",
		"GIT_CONFIG_GLOBAL":   os.DevNull,
		"GIT_CONFIG_COUNT":    "4",
		"GIT_CONFIG_KEY_0":    "credential.helper",
		"GIT_CONFIG_VALUE_0":  "",
		"GIT_CONFIG_KEY_1":    "core.hooksPath",
		"GIT_CONFIG_VALUE_1":  os.DevNull,
		"GIT_CONFIG_KEY_2":    "commit.gpgSign",
		"GIT_CONFIG_VALUE_2":  "false",
		"GIT_CONFIG_KEY_3":    extraCfg[0],
		"GIT_CONFIG_VALUE_3":  extraCfg[1],
		"GIT_INDEX_FILE":      "/tmp/snap.index",
		"GIT_AUTHOR_NAME":     "dalgona",
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("HardenedGitEnv[%s] = %q, want %q", k, got[k], v)
		}
	}
}

func TestWorktreeGitRunDisablesRepoHooks(t *testing.T) {
	t.Parallel()
	dir := initIgnoredTrackedRepo(t)
	marker := filepath.Join(t.TempDir(), "hook-ran")
	hookPath := filepath.Join(dir, ".git", "hooks", "post-checkout")
	script := "#!/bin/sh\necho ran > " + marker + "\n"
	if err := os.WriteFile(hookPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	wtDir := filepath.Join(t.TempDir(), "wt")
	if err := CreateWorktree(t.Context(), dir, wtDir, "HEAD"); err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	t.Cleanup(func() { RemoveWorktree(dir, wtDir) })
	if _, err := os.Stat(marker); err == nil {
		t.Fatalf("post-checkout hook executed despite HardenedGitEnv")
	}
}
