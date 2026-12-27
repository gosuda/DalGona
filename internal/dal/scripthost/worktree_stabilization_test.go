package scripthost

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func readGitIndexBytes(t *testing.T, dir string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestSnapshotTreeCommitIncludesNewlyStagedIgnoredWithLiveBytes(t *testing.T) {
	t.Parallel()
	dir := initIgnoredTrackedRepo(t)
	writeWorktreeFile(t, dir, "staged.secret", "staged-v1\n")
	runTestGit(t, dir, "add", "-f", "staged.secret")
	writeWorktreeFile(t, dir, "staged.secret", "live-v2\n")
	writeWorktreeFile(t, dir, "untracked.secret", "never-include\n")

	headBefore := strings.TrimSpace(runTestGit(t, dir, "rev-parse", "HEAD"))
	indexBefore := readGitIndexBytes(t, dir)

	commitSHA, err := SnapshotTreeCommit(t.Context(), dir, t.TempDir())
	if err != nil {
		t.Fatalf("SnapshotTreeCommit: %v", err)
	}
	wtDir := filepath.Join(t.TempDir(), "worker")
	if wtErr := CreateWorktree(t.Context(), dir, wtDir, commitSHA); wtErr != nil {
		t.Fatalf("CreateWorktree: %v", wtErr)
	}
	t.Cleanup(func() { RemoveWorktree(dir, wtDir) })

	gotLive, err := os.ReadFile(filepath.Join(wtDir, "staged.secret"))
	if err != nil || string(gotLive) != "live-v2\n" {
		t.Fatalf("worker staged.secret = %q, %v, want %q", gotLive, err, "live-v2\n")
	}
	if _, err := os.Stat(filepath.Join(wtDir, "untracked.secret")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("untracked.secret leaked into worker snapshot: %v", err)
	}
	if !bytes.Equal(readGitIndexBytes(t, dir), indexBefore) {
		t.Fatal("SnapshotTreeCommit modified parent .git/index bytes")
	}
	if staged := runTestGit(t, dir, "show", ":staged.secret"); staged != "staged-v1\n" {
		t.Fatalf("parent index :staged.secret = %q, want %q", staged, "staged-v1\n")
	}
	if headAfter := strings.TrimSpace(runTestGit(t, dir, "rev-parse", "HEAD")); headAfter != headBefore {
		t.Fatalf("parent HEAD moved from %s to %s", headBefore, headAfter)
	}
}

func TestSnapshotTreeCommitCapturesAssumeUnchangedLiveBytes(t *testing.T) {
	t.Parallel()
	checkSnapshotCapturesFlaggedLiveBytes(t, "--assume-unchanged", "h ", "assume-unchanged")
}

func TestSnapshotTreeCommitCapturesSkipWorktreeLiveBytes(t *testing.T) {
	t.Parallel()
	checkSnapshotCapturesFlaggedLiveBytes(t, "--skip-worktree", "S ", "skip-worktree")
}

func checkSnapshotCapturesFlaggedLiveBytes(t *testing.T, flag, wantPrefix, label string) {
	t.Helper()
	dir := initIgnoredTrackedRepo(t)
	writeWorktreeFile(t, dir, "README.md", "indexed\n")
	runTestGit(t, dir, "add", "README.md")
	runTestGit(t, dir, "update-index", flag, "README.md")
	writeWorktreeFile(t, dir, "README.md", "live-edit\n")
	indexBefore := readGitIndexBytes(t, dir)

	commitSHA, err := SnapshotTreeCommit(t.Context(), dir, t.TempDir())
	if err != nil {
		t.Fatalf("SnapshotTreeCommit: %v", err)
	}
	if got := runTestGit(t, dir, "show", commitSHA+":README.md"); got != "live-edit\n" {
		t.Fatalf("snapshot README.md = %q, want live edit", got)
	}
	if !bytes.Equal(readGitIndexBytes(t, dir), indexBefore) {
		t.Fatal("SnapshotTreeCommit modified parent .git/index bytes")
	}
	if flags := strings.TrimSpace(runTestGit(t, dir, "ls-files", "-v", "README.md")); !strings.HasPrefix(flags, wantPrefix) {
		t.Fatalf("parent index flags = %q, want %s", flags, label)
	}
}

func TestSnapshotTreeCommitCoversStagedDeletionLaterEditAndFailedSnapshot(t *testing.T) {
	t.Parallel()
	dir := initIgnoredTrackedRepo(t)
	writeWorktreeFile(t, dir, "extra.txt", "before\n")
	runTestGit(t, dir, "add", "extra.txt")
	runTestGit(t, dir, "commit", "-m", "add extra")

	runTestGit(t, dir, "rm", "README.md")
	runTestGit(t, dir, "rm", "extra.txt")
	writeWorktreeFile(t, dir, "extra.txt", "recreated\n")
	writeWorktreeFile(t, dir, "ordinary.secret", "still-ignored\n")

	indexBefore := readGitIndexBytes(t, dir)
	headBefore := strings.TrimSpace(runTestGit(t, dir, "rev-parse", "HEAD"))

	commitSHA, err := SnapshotTreeCommit(t.Context(), dir, t.TempDir())
	if err != nil {
		t.Fatalf("SnapshotTreeCommit: %v", err)
	}
	entries := strings.Fields(runTestGit(t, dir, "ls-tree", "-r", "--name-only", commitSHA))
	if slices.Contains(entries, "README.md") {
		t.Fatalf("snapshot retained staged-deleted README.md: %v", entries)
	}
	if slices.Contains(entries, "ordinary.secret") {
		t.Fatalf("snapshot included ordinary ignored file: %v", entries)
	}
	if got := runTestGit(t, dir, "show", commitSHA+":extra.txt"); got != "recreated\n" {
		t.Fatalf("recreated extra.txt = %q, want %q", got, "recreated\n")
	}
	if !bytes.Equal(readGitIndexBytes(t, dir), indexBefore) {
		t.Fatal("SnapshotTreeCommit altered parent index after staged deletion")
	}

	assertFailedSnapshotLeavesParentIndexUntouched(t, dir, indexBefore, headBefore)
}

func assertFailedSnapshotLeavesParentIndexUntouched(t *testing.T, dir string, indexBefore []byte, headBefore string) {
	t.Helper()
	badTmp := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(badTmp, []byte("blocker"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := SnapshotTreeCommit(t.Context(), dir, badTmp); err == nil {
		t.Fatal("SnapshotTreeCommit succeeded with unusable tmpDir")
	}
	if runtime.GOOS != "windows" && os.Getuid() != 0 {
		idxPath := filepath.Join(dir, ".git", "index")
		if err := os.Chmod(idxPath, 0o000); err != nil {
			t.Fatal(err)
		}
		_, err := SnapshotTreeCommit(t.Context(), dir, t.TempDir())
		_ = os.Chmod(idxPath, 0o600)
		if err == nil {
			t.Fatal("SnapshotTreeCommit succeeded with unreadable .git/index")
		}
	}
	if !bytes.Equal(readGitIndexBytes(t, dir), indexBefore) {
		t.Fatal("failed SnapshotTreeCommit altered parent .git/index")
	}
	if headAfter := strings.TrimSpace(runTestGit(t, dir, "rev-parse", "HEAD")); headAfter != headBefore {
		t.Fatalf("failed SnapshotTreeCommit moved HEAD from %s to %s", headBefore, headAfter)
	}
}

func captureWorkerPatch(t *testing.T, repoDir string, node Node, edit func(wtDir string)) []byte {
	t.Helper()
	baseCommit, err := SnapshotTreeCommit(t.Context(), repoDir, t.TempDir())
	if err != nil {
		t.Fatalf("SnapshotTreeCommit: %v", err)
	}
	wtDir := filepath.Join(t.TempDir(), "wt-"+node.ID)
	if wtErr := CreateWorktree(t.Context(), repoDir, wtDir, baseCommit); wtErr != nil {
		t.Fatalf("CreateWorktree: %v", wtErr)
	}
	t.Cleanup(func() { RemoveWorktree(repoDir, wtDir) })
	edit(wtDir)
	nwt := NodeWorktree{Dir: wtDir, Base: baseCommit}
	patch, err := nwt.CapturePatch(t.Context(), RecipeWorkspace{Root: repoDir, Subdir: "."}, node)
	if err != nil {
		t.Fatalf("CapturePatch: %v", err)
	}
	return patch
}

func TestApplyPatchesAtomicPreservesTrailingWhitespaceUnderLocalGitSettings(t *testing.T) {
	t.Parallel()
	for _, policy := range []string{"", "fix", "error"} {
		dir := initIgnoredTrackedRepo(t)
		writeWorktreeFile(t, dir, "a.txt", "base-a\n")
		writeWorktreeFile(t, dir, "b.txt", "base-b\n")
		runTestGit(t, dir, "add", "a.txt", "b.txt")
		runTestGit(t, dir, "commit", "-m", "baseline")
		if policy != "" {
			runTestGit(t, dir, "config", "apply.whitespace", policy)
		}

		indexBefore := readGitIndexBytes(t, dir)
		patchA := captureWorkerPatch(t, dir, Node{ID: "wa", Writes: []string{"a.txt"}}, func(wt string) {
			writeWorktreeFile(t, wt, "a.txt", "base-a\ntrailing-two  \n")
		})
		patchB := captureWorkerPatch(t, dir, Node{ID: "wb", Writes: []string{"b.txt"}}, func(wt string) {
			writeWorktreeFile(t, wt, "b.txt", "base-b\nsecond-trailing  \n")
		})
		if err := ApplyPatchesAtomic(t.Context(), dir, [][]byte{patchA, patchB}); err != nil {
			t.Fatalf("policy %q ApplyPatchesAtomic: %v", policy, err)
		}
		gotA, err := os.ReadFile(filepath.Join(dir, "a.txt"))
		if err != nil || string(gotA) != "base-a\ntrailing-two  \n" {
			t.Fatalf("policy %q a.txt = %q, %v", policy, gotA, err)
		}
		gotB, err := os.ReadFile(filepath.Join(dir, "b.txt"))
		if err != nil || string(gotB) != "base-b\nsecond-trailing  \n" {
			t.Fatalf("policy %q b.txt = %q, %v", policy, gotB, err)
		}
		if !bytes.Equal(readGitIndexBytes(t, dir), indexBefore) {
			t.Fatalf("policy %q ApplyPatchesAtomic mutated real .git/index", policy)
		}
	}
}

func TestApplyPatchesAtomicStillRejectsConflictingPatchesUntouched(t *testing.T) {
	t.Parallel()
	dir := initIgnoredTrackedRepo(t)
	writeWorktreeFile(t, dir, "shared.txt", "line1\n")
	runTestGit(t, dir, "add", "shared.txt")
	runTestGit(t, dir, "commit", "-m", "shared")
	runTestGit(t, dir, "config", "apply.whitespace", "error")

	indexBefore := readGitIndexBytes(t, dir)
	p1 := captureWorkerPatch(t, dir, Node{ID: "w1", Writes: []string{"shared.txt"}}, func(wt string) {
		writeWorktreeFile(t, wt, "shared.txt", "first  \n")
	})
	p2 := captureWorkerPatch(t, dir, Node{ID: "w2", Writes: []string{"shared.txt"}}, func(wt string) {
		writeWorktreeFile(t, wt, "shared.txt", "second  \n")
	})
	err := ApplyPatchesAtomic(t.Context(), dir, [][]byte{p1, p2})
	if !errors.Is(err, ErrMergeConflict) {
		t.Fatalf("conflicting patches err = %v, want ErrMergeConflict", err)
	}
	got, readErr := os.ReadFile(filepath.Join(dir, "shared.txt"))
	if readErr != nil || string(got) != "line1\n" {
		t.Fatalf("shared.txt after conflict = %q, %v, want %q", got, readErr, "line1\n")
	}
	if !bytes.Equal(readGitIndexBytes(t, dir), indexBefore) {
		t.Fatal("failed conflict apply mutated parent .git/index")
	}
}

func requireIndexConflict(t *testing.T, dir, path string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", "-c", "core.attributesFile="+os.DevNull, "-c", "rerere.enabled=false", "merge", "--no-edit", "side")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err == nil || runTestGit(t, dir, "ls-files", "--unmerged", "--", path) == "" {
		t.Fatalf("expected conflicting index entries for %s, got %v: %s", path, err, out)
	}
}

func TestSnapshotTreeCommitCapturesIgnoredTrackedUnmergedPath(t *testing.T) {
	t.Parallel()
	dir := initIgnoredTrackedRepo(t)
	baseBranch := strings.TrimSpace(runTestGit(t, dir, "branch", "--show-current"))
	runTestGit(t, dir, "checkout", "-b", "side")
	writeWorktreeFile(t, dir, "tracked.secret", "side\n")
	runTestGit(t, dir, "add", "tracked.secret")
	runTestGit(t, dir, "commit", "-m", "side")
	runTestGit(t, dir, "checkout", baseBranch)
	writeWorktreeFile(t, dir, "tracked.secret", "base-edit\n")
	runTestGit(t, dir, "add", "tracked.secret")
	runTestGit(t, dir, "commit", "-m", "base edit")
	requireIndexConflict(t, dir, "tracked.secret")
	writeWorktreeFile(t, dir, "tracked.secret", "live-conflict-bytes\n")

	commitSHA, err := SnapshotTreeCommit(t.Context(), dir, t.TempDir())
	if err != nil {
		t.Fatalf("SnapshotTreeCommit: %v", err)
	}
	if got := runTestGit(t, dir, "show", commitSHA+":tracked.secret"); got != "live-conflict-bytes\n" {
		t.Fatalf("snapshot tracked.secret = %q, want live conflict bytes", got)
	}
}

func TestSnapshotTreeCommitCapturesLiveBytesDespiteUnmergedPath(t *testing.T) {
	t.Parallel()
	dir := initIgnoredTrackedRepo(t)
	baseBranch := strings.TrimSpace(runTestGit(t, dir, "branch", "--show-current"))
	runTestGit(t, dir, "checkout", "-b", "side")
	writeWorktreeFile(t, dir, "README.md", "side\n")
	runTestGit(t, dir, "add", "README.md")
	runTestGit(t, dir, "commit", "-m", "side")
	runTestGit(t, dir, "checkout", baseBranch)
	writeWorktreeFile(t, dir, "README.md", "base-edit\n")
	runTestGit(t, dir, "add", "README.md")
	runTestGit(t, dir, "commit", "-m", "base edit")
	requireIndexConflict(t, dir, "README.md")
	writeWorktreeFile(t, dir, "README.md", "live-conflict-bytes\n")
	indexBefore := readGitIndexBytes(t, dir)

	commitSHA, err := SnapshotTreeCommit(t.Context(), dir, t.TempDir())
	if err != nil {
		t.Fatalf("SnapshotTreeCommit: %v", err)
	}
	if got := runTestGit(t, dir, "show", commitSHA+":README.md"); got != "live-conflict-bytes\n" {
		t.Fatalf("snapshot README.md = %q, want live conflict bytes", got)
	}
	if !bytes.Equal(readGitIndexBytes(t, dir), indexBefore) {
		t.Fatal("SnapshotTreeCommit modified parent conflicted index bytes")
	}
}
