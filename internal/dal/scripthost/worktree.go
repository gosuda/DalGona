package scripthost

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var (
	ErrMergeConflict = errors.New("scripthost: merge conflict")
	ErrNotGitRepo    = errors.New("scripthost: workspace is not a git repository")
)

const (
	worktreeCleanupTimeout = 10 * time.Second
	worktreeLockName       = "dalgona-worktree.lock"
)

func HardenedGitEnv(base, extraEnv []string, extraConfig ...[2]string) []string {
	if base == nil {
		base = os.Environ()
	}
	settings := make([][2]string, 0, 3+len(extraConfig))
	settings = append(settings,
		[2]string{"credential.helper", ""},
		[2]string{"core.hooksPath", os.DevNull},
		[2]string{"commit.gpgSign", "false"},
	)
	settings = append(settings, extraConfig...)

	env := make([]string, 0, len(base)+len(extraEnv)+4+2*len(settings))
	for _, entry := range base {
		if !strings.HasPrefix(entry, "GIT_") {
			env = append(env, entry)
		}
	}
	env = append(env,
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_COUNT="+strconv.Itoa(len(settings)),
	)
	for i, setting := range settings {
		index := strconv.Itoa(i)
		env = append(env,
			"GIT_CONFIG_KEY_"+index+"="+setting[0],
			"GIT_CONFIG_VALUE_"+index+"="+setting[1],
		)
	}
	return append(env, extraEnv...)
}

func gitRun(ctx context.Context, dir string, extraEnv []string, args ...string) ([]byte, error) {
	return gitRunInput(ctx, dir, extraEnv, nil, args...)
}

func gitRunInput(ctx context.Context, dir string, extraEnv []string, input []byte, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = HardenedGitEnv(os.Environ(), extraEnv)
	if input != nil {
		cmd.Stdin = bytes.NewReader(input)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return stdout.Bytes(), nil
}

func snapshotEnv(indexPath string) []string {
	return []string{
		"GIT_INDEX_FILE=" + indexPath,
		"GIT_AUTHOR_NAME=dalgona",
		"GIT_AUTHOR_EMAIL=dalgona@local",
		"GIT_COMMITTER_NAME=dalgona",
		"GIT_COMMITTER_EMAIL=dalgona@local",
	}
}

func SnapshotTreeCommit(ctx context.Context, repoDir, tmpDir string) (string, error) {
	headRaw, err := gitRun(ctx, repoDir, nil, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrNotGitRepo, err)
	}
	headSHA := strings.TrimSpace(string(headRaw))
	snapshotIndex := filepath.Join(tmpDir, "snapshot.index")
	env := snapshotEnv(snapshotIndex)
	if err = seedSnapshotIndex(ctx, repoDir, snapshotIndex, env); err != nil {
		return "", err
	}
	if _, err = gitRun(ctx, repoDir, env, "add", "-A"); err != nil {
		return "", err
	}
	treeRaw, err := gitRun(ctx, repoDir, env, "write-tree")
	if err != nil {
		return "", err
	}
	commitRaw, err := gitRun(ctx, repoDir, env, "commit-tree", strings.TrimSpace(string(treeRaw)), "-p", headSHA, "-m", "scripthost snapshot")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(commitRaw)), nil
}

func seedSnapshotIndex(ctx context.Context, repoDir, snapshotIndex string, env []string) error {
	indexRaw, err := gitRun(ctx, repoDir, nil, "rev-parse", "--git-path", "index")
	if err != nil {
		return err
	}
	realIndex := strings.TrimSpace(string(indexRaw))
	if !filepath.IsAbs(realIndex) {
		realIndex = filepath.Join(repoDir, realIndex)
	}
	data, err := os.ReadFile(realIndex)
	if errors.Is(err, fs.ErrNotExist) {
		_, err = gitRun(ctx, repoDir, env, "read-tree", "HEAD")
		return err
	}
	if err != nil {
		return fmt.Errorf("scripthost: read git index: %w", err)
	}
	if writeErr := os.WriteFile(snapshotIndex, data, 0o600); writeErr != nil {
		return fmt.Errorf("scripthost: write snapshot index: %w", writeErr)
	}
	if err = makeSnapshotIndexEntriesStatless(ctx, repoDir, env); err != nil {
		return err
	}
	return prepareSnapshotIndexEntries(ctx, repoDir, env)
}

func makeSnapshotIndexEntriesStatless(ctx context.Context, repoDir string, env []string) error {
	entries, err := gitRun(ctx, repoDir, env, "ls-files", "--stage", "-z")
	if err != nil {
		return err
	}
	if _, err = gitRun(ctx, repoDir, env, "read-tree", "--empty"); err != nil {
		return err
	}
	if len(entries) == 0 {
		return nil
	}
	_, err = gitRunInput(ctx, repoDir, env, entries, "update-index", "-z", "--index-info")
	return err
}

func prepareSnapshotIndexEntries(ctx context.Context, repoDir string, env []string) error {
	entries, err := gitRun(ctx, repoDir, env, "ls-files", "--stage", "-z")
	if err != nil {
		return err
	}
	stageZero, unmerged := splitSnapshotIndexEntries(entries)
	if len(unmerged) > 0 {
		if _, removeErr := gitRunInput(ctx, repoDir, env, joinGitZ(unmerged), "update-index", "--force-remove", "-z", "--stdin"); removeErr != nil {
			return removeErr
		}
		if readdErr := readdPresentUnmergedPaths(ctx, repoDir, env, unmerged); readdErr != nil {
			return readdErr
		}
	}
	if len(stageZero) == 0 {
		return nil
	}
	paths := joinGitZ(stageZero)
	if _, err = gitRunInput(ctx, repoDir, env, paths, "update-index", "--no-assume-unchanged", "-z", "--stdin"); err != nil {
		return err
	}
	_, err = gitRunInput(ctx, repoDir, env, paths, "update-index", "--no-skip-worktree", "-z", "--stdin")
	return err
}

func readdPresentUnmergedPaths(ctx context.Context, repoDir string, env []string, unmerged [][]byte) error {
	var present [][]byte
	for _, path := range unmerged {
		if _, err := os.Lstat(filepath.Join(repoDir, string(path))); err == nil {
			present = append(present, path)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("scripthost: stat unmerged path: %w", err)
		}
	}
	if len(present) == 0 {
		return nil
	}
	_, err := gitRunInput(ctx, repoDir, env, joinGitZ(present), "update-index", "--add", "-z", "--stdin")
	return err
}

func splitSnapshotIndexEntries(entries []byte) (stageZero, unmerged [][]byte) {
	seenUnmerged := make(map[string]bool)
	for _, entry := range bytes.Split(entries, []byte{0}) {
		if len(entry) == 0 {
			continue
		}
		tab := bytes.IndexByte(entry, '\t')
		if tab < 0 {
			continue
		}
		fields := strings.Fields(string(entry[:tab]))
		if len(fields) < 3 {
			continue
		}
		path := bytes.Clone(entry[tab+1:])
		switch fields[2] {
		case "0":
			stageZero = append(stageZero, path)
		default:
			key := string(path)
			if !seenUnmerged[key] {
				seenUnmerged[key] = true
				unmerged = append(unmerged, path)
			}
		}
	}
	return stageZero, unmerged
}

func joinGitZ(paths [][]byte) []byte {
	var out []byte
	for _, path := range paths {
		out = append(out, path...)
		out = append(out, 0)
	}
	return out
}

func CreateWorktree(ctx context.Context, repoDir, wtDir, commitSHA string) error {
	return withWorktreeAdminLock(ctx, repoDir, func() error {
		_, err := gitRun(ctx, repoDir, nil, "worktree", "add", "--detach", wtDir, commitSHA)
		return err
	})
}

func RemoveWorktree(repoDir, wtDir string) {
	ctx, cancel := context.WithTimeout(context.Background(), worktreeCleanupTimeout)
	defer cancel()
	_ = withWorktreeAdminLock(ctx, repoDir, func() error {
		_, removeErr := gitRun(ctx, repoDir, nil, "worktree", "remove", "--force", wtDir)
		_ = os.RemoveAll(wtDir)
		if removeErr != nil {
			_, _ = gitRun(ctx, repoDir, nil, "worktree", "prune")
		}
		return nil
	})
}

func withWorktreeAdminLock(ctx context.Context, repoDir string, run func() error) error {
	commonDir, err := gitCommonDir(ctx, repoDir)
	if err != nil {
		return err
	}
	unlock, err := lockWorktreeFile(commonDir)
	if err != nil {
		return err
	}
	return errors.Join(run(), unlock())
}

func gitCommonDir(ctx context.Context, repoDir string) (string, error) {
	out, err := gitRun(ctx, repoDir, nil, "rev-parse", "--git-common-dir")
	if err != nil {
		return "", err
	}
	dir := strings.TrimSpace(string(out))
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(repoDir, dir)
	}
	return filepath.Clean(dir), nil
}

func (wt NodeWorktree) CapturePatch(ctx context.Context, ws RecipeWorkspace, node Node) ([]byte, error) {
	wtDir, baseCommit := wt.Dir, wt.Base
	workspace := wt.Workspace(ws)
	if err := checkNodeClaimSymlinks(workspace, node); err != nil {
		return nil, err
	}
	if _, err := gitRun(ctx, wtDir, nil, "add", "-A"); err != nil {
		return nil, err
	}
	rawStatus, err := gitRun(ctx, wtDir, nil, "diff", "--cached", "--name-status", "-z", baseCommit)
	if err != nil {
		return nil, err
	}
	touched := parseNameStatusZ(rawStatus)
	if len(touched) == 0 {
		return nil, nil
	}
	if err := scopeTouchedPaths(ws.Subdir, node, touched); err != nil {
		return nil, err
	}
	if err := verifyTouchedClaims(workspace, node, touched); err != nil {
		return nil, err
	}
	if node.Scratch {
		return nil, nil
	}
	return gitDiffPatch(ctx, wtDir, baseCommit)
}

func scopeTouchedPaths(subdir string, node Node, touched []string) error {
	if subdir == "." {
		return nil
	}
	prefix := filepath.ToSlash(subdir) + "/"
	for i, path := range touched {
		rel, ok := strings.CutPrefix(path, prefix)
		if !ok {
			return fmt.Errorf("graph: node %q wrote outside its claims at %q", node.ID, path)
		}
		touched[i] = rel
	}
	return nil
}

func gitDiffPatch(ctx context.Context, dir, baseCommit string) ([]byte, error) {
	return gitRun(
		ctx, dir, nil,
		"diff", "--cached", "--binary", "--full-index",
		"--no-ext-diff", "--no-textconv", "--no-color",
		"--src-prefix=a/", "--dst-prefix=b/", "-U3",
		baseCommit,
	)
}

func parseNameStatusZ(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}
	parts := bytes.Split(raw, []byte{0})
	var paths []string
	for i := 0; i < len(parts); {
		status := string(parts[i])
		i++
		if status == "" || i >= len(parts) {
			continue
		}
		paths = append(paths, string(parts[i]))
		i++
		if (status[0] == 'R' || status[0] == 'C') && i < len(parts) {
			paths = append(paths, string(parts[i]))
			i++
		}
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}

func verifyTouchedClaims(wtDir string, node Node, touched []string) error {
	root, err := filepath.EvalSymlinks(wtDir)
	if err != nil {
		return fmt.Errorf("scripthost: resolve worktree: %w", err)
	}
	for _, relPath := range touched {
		if !ClaimedByWrites(node.Writes, relPath) {
			return fmt.Errorf("graph: node %q wrote outside its claims at %q", node.ID, relPath)
		}
		if !staysInsideRoot(root, relPath) {
			return fmt.Errorf("graph: node %q has invalid write path %q", node.ID, relPath)
		}
	}
	return nil
}

func checkNodeClaimSymlinks(workspace string, node Node) error {
	root := ""
	for _, claim := range node.Writes {
		if claim == "." || strings.ContainsAny(claim, "*?[") {
			continue
		}
		if root == "" {
			canonical, err := filepath.EvalSymlinks(workspace)
			if err != nil {
				return fmt.Errorf("scripthost: resolve workspace: %w", err)
			}
			root = canonical
		}
		if !staysInsideRoot(root, claim) {
			return fmt.Errorf("graph: node %q has invalid write path %q", node.ID, claim)
		}
	}
	return nil
}

func staysInsideRoot(root, rel string) bool {
	for path := filepath.Join(root, filepath.FromSlash(rel)); path != root; path = filepath.Dir(path) {
		_, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			continue
		}
		if err != nil {
			return false
		}
		resolved, err := filepath.EvalSymlinks(path)
		return err == nil && (resolved == root || strings.HasPrefix(resolved, root+string(filepath.Separator)))
	}
	return true
}

func ApplyPatchAtomic(ctx context.Context, repoDir string, patch []byte) error {
	return ApplyPatchesAtomic(ctx, repoDir, [][]byte{patch})
}

func ApplyPatchesAtomic(ctx context.Context, repoDir string, patches [][]byte) error {
	nonEmpty := filterNonEmptyPatches(patches)
	if len(nonEmpty) == 0 {
		return nil
	}
	tmpDir, err := os.MkdirTemp("", "dalgona-apply-*")
	if err != nil {
		return fmt.Errorf("scripthost: create staging dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	stageCommit, err := SnapshotTreeCommit(ctx, repoDir, tmpDir)
	if err != nil {
		return err
	}
	combined, err := stageApplyPatches(ctx, repoDir, tmpDir, stageCommit, nonEmpty)
	if err != nil || len(bytes.TrimSpace(combined)) == 0 {
		return err
	}
	return applyCombinedPatch(ctx, repoDir, tmpDir, combined)
}

func applyCombinedPatch(ctx context.Context, repoDir, tmpDir string, combined []byte) error {
	finalFile := filepath.Join(tmpDir, "combined.patch")
	if err := os.WriteFile(finalFile, combined, 0o600); err != nil {
		return fmt.Errorf("scripthost: write combined patch: %w", err)
	}
	if _, err := gitRun(ctx, repoDir, nil, "apply", "--check", "--whitespace=nowarn", finalFile); err != nil {
		return fmt.Errorf("%w: %w", ErrMergeConflict, err)
	}
	if _, err := gitRun(ctx, repoDir, nil, "apply", "--whitespace=nowarn", finalFile); err != nil {
		return fmt.Errorf("%w: %w", ErrMergeConflict, err)
	}
	return nil
}

func filterNonEmptyPatches(patches [][]byte) [][]byte {
	var out [][]byte
	for _, p := range patches {
		if len(bytes.TrimSpace(p)) > 0 {
			out = append(out, p)
		}
	}
	return out
}

func stageApplyPatches(ctx context.Context, repoDir, tmpDir, stageCommit string, patches [][]byte) ([]byte, error) {
	stageWT := filepath.Join(tmpDir, "stage")
	if err := CreateWorktree(ctx, repoDir, stageWT, stageCommit); err != nil {
		return nil, err
	}
	defer RemoveWorktree(repoDir, stageWT)
	for i, patch := range patches {
		patchFile := filepath.Join(tmpDir, "p"+strconv.Itoa(i)+".patch")
		if err := os.WriteFile(patchFile, patch, 0o600); err != nil {
			return nil, fmt.Errorf("scripthost: write patch: %w", err)
		}
		if _, err := gitRun(ctx, stageWT, nil, "apply", "--3way", "--whitespace=nowarn", patchFile); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrMergeConflict, err)
		}
	}
	if _, err := gitRun(ctx, stageWT, nil, "add", "-A"); err != nil {
		return nil, err
	}
	return gitDiffPatch(ctx, stageWT, stageCommit)
}
