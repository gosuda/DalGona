package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/scripthost"
)

func withDalRunWorker(t *testing.T, fn scripthost.WorkerFunc) {
	t.Helper()
	prev := dalRunWorker
	dalRunWorker = fn
	t.Cleanup(func() { dalRunWorker = prev })
}

func initDalTestGitRepo(t *testing.T, dir string) {
	t.Helper()
	for _, args := range [][]string{
		{"init"},
		{"config", "user.name", "Test"},
		{"config", "user.email", "test@example.invalid"},
		{"commit", "--allow-empty", "-m", "init"},
	} {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

func setupRecipeRunWorkspace(t *testing.T) string {
	t.Helper()
	home, work := t.TempDir(), t.TempDir()
	userHome := t.TempDir()
	t.Setenv("DAL_HOME", home)
	t.Setenv("HOME", userHome)
	t.Setenv("USERPROFILE", userHome)
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte("model = \"openai/gpt-test\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(work)
	return work
}

type recipeFileCase struct {
	name, entry, diagnostic string
	source                  []byte
}

type recipeBuiltinCase struct {
	name, first string
}

type recipeFileRun struct {
	builtin      recipeBuiltinCase
	tc           recipeFileCase
	path, custom string
	recorder     *recipeNodeRecorder
}

type recipeFileOutcome struct {
	code           int
	got            []string
	stdout, stderr string
}

type recipeNodeRecorder struct {
	mu    sync.Mutex
	nodes []string
}

func (r *recipeNodeRecorder) worker(_ context.Context, in scripthost.WorkerInput) (scripthost.WorkerOutput, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nodes = append(r.nodes, in.Node.ID)
	return scripthost.WorkerOutput{Text: "done"}, nil
}

func (r *recipeNodeRecorder) drain() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	got := r.nodes
	r.nodes = nil
	return got
}

func recipeFileCases(path, builtinName string, source []byte) []recipeFileCase {
	return []recipeFileCase{
		{name: "missing", entry: path, diagnostic: "cannot read"},
		{name: "empty", entry: path, source: []byte{}, diagnostic: "empty"},
		{name: "custom", entry: path, source: source},
		{name: "builtin", entry: builtinName, source: source},
	}
}

func writeRecipeFileCaseSource(t *testing.T, path string, source []byte) {
	t.Helper()
	if source == nil {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		return
	}
	if err := os.WriteFile(path, source, 0o600); err != nil {
		t.Fatal(err)
	}
}

func executeRecipeFileCase(t *testing.T, entry string) (code int, stdout, stderr string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var out, errOut bytes.Buffer
	code = run(ctx, []string{"run", entry, "audit cache"}, strings.NewReader(""), &out, &errOut)
	return code, out.String(), errOut.String()
}

func assertRecipeFileRejected(t *testing.T, runCase recipeFileRun, outcome recipeFileOutcome) {
	t.Helper()
	shown := strings.ReplaceAll(outcome.stderr, "\\\\", "\\")
	if outcome.code == 0 || len(outcome.got) != 0 || !strings.Contains(shown, runCase.path) || !strings.Contains(outcome.stderr, runCase.tc.diagnostic) {
		t.Errorf("want %q error for %s before dispatch; exit = %d, nodes = %q, stdout = %q, stderr = %q", runCase.tc.diagnostic, runCase.path, outcome.code, outcome.got, outcome.stdout, outcome.stderr)
	}
}

func assertRecipeCustomNodes(t *testing.T, got []string, custom string) {
	t.Helper()
	if !slices.Equal(got, []string{custom}) {
		t.Errorf("nodes = %q, want only %q", got, custom)
	}
}

func assertRecipeBuiltinNodes(t *testing.T, builtin recipeBuiltinCase, got []string, custom string) {
	t.Helper()
	if len(got) == 0 || got[0] != builtin.first || slices.Contains(got, custom) {
		t.Errorf("nodes = %q, want %q first and no %q", got, builtin.first, custom)
	}
}

func assertRecipeFileAccepted(t *testing.T, runCase recipeFileRun, outcome recipeFileOutcome) {
	t.Helper()
	if outcome.code != 0 {
		t.Fatalf("exit = %d, stdout = %q, stderr = %q", outcome.code, outcome.stdout, outcome.stderr)
	}
	if runCase.tc.entry == runCase.path {
		assertRecipeCustomNodes(t, outcome.got, runCase.custom)
		return
	}
	assertRecipeBuiltinNodes(t, runCase.builtin, outcome.got, runCase.custom)
}

func assertRecipeFileResult(t *testing.T, runCase recipeFileRun, outcome recipeFileOutcome) {
	t.Helper()
	if runCase.tc.diagnostic != "" {
		assertRecipeFileRejected(t, runCase, outcome)
		return
	}
	assertRecipeFileAccepted(t, runCase, outcome)
}

func runRecipeFileCase(t *testing.T, runCase recipeFileRun) {
	t.Helper()
	writeRecipeFileCaseSource(t, runCase.path, runCase.tc.source)
	code, stdout, stderr := executeRecipeFileCase(t, runCase.tc.entry)
	outcome := recipeFileOutcome{code: code, got: runCase.recorder.drain(), stdout: stdout, stderr: stderr}
	assertRecipeFileResult(t, runCase, outcome)
}

func TestRecipeFileNeverFallsBackToBuiltin(t *testing.T) {
	work := setupRecipeRunWorkspace(t)
	initDalTestGitRepo(t, work)
	recorder := &recipeNodeRecorder{}
	withDalRunWorker(t, recorder.worker)

	for _, builtin := range []recipeBuiltinCase{
		{name: "boost", first: "plan"},
		{name: "teamwork", first: "lead"},
		{name: "swarm", first: "board"},
	} {
		path := filepath.Join(work, builtin.name+".star")
		custom := "file_" + builtin.name
		source := []byte(`plan = {"nodes": [{"id": "` + custom + `", "role": "explorer", "prompt": "inspect files"}]}`)
		for _, tc := range recipeFileCases(path, builtin.name, source) {
			t.Run(builtin.name+"/"+tc.name, func(t *testing.T) {
				runRecipeFileCase(t, recipeFileRun{builtin: builtin, tc: tc, path: path, custom: custom, recorder: recorder})
			})
		}
	}
}

type recipeDeliveryWriter struct {
	accepted bytes.Buffer
	limit    int
	err      error
	writes   int
	failed   bool
	retried  bool
}

func (w *recipeDeliveryWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.failed {
		w.retried = true
		return w.accepted.Write(p)
	}
	remaining := w.limit - w.accepted.Len()
	if len(p) <= remaining {
		return w.accepted.Write(p)
	}
	w.failed = true
	w.accepted.Write(p[:remaining])
	return remaining, w.err
}

func runRecipeDelivery(t *testing.T, text string, stdout io.Writer) (int, string) {
	t.Helper()
	work := setupRecipeRunWorkspace(t)
	source := []byte(`plan = {"nodes": [{"id": "report", "role": "explorer", "prompt": "report findings"}]}`)
	writeRecipeFileCaseSource(t, filepath.Join(work, "delivery.star"), source)
	var executions atomic.Int32
	withDalRunWorker(t, func(context.Context, scripthost.WorkerInput) (scripthost.WorkerOutput, error) {
		executions.Add(1)
		return scripthost.WorkerOutput{Text: text}, nil
	})

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var stderr bytes.Buffer
	code := run(ctx, []string{"run", "delivery.star", "inspect"}, strings.NewReader(""), stdout, &stderr)
	if got := executions.Load(); got != 1 {
		t.Errorf("worker executions = %d, want 1 (exit = %d, stderr = %q)", got, code, stderr.String())
	}
	return code, stderr.String()
}

func assertRecipeDeliveryError(t *testing.T, code int, stderr string, cause error) {
	t.Helper()
	if code == 0 {
		t.Errorf("exit = 0 after failed delivery, stderr = %q", stderr)
	}
	message := strings.ToLower(stderr)
	for _, detail := range []string{"completed", "deliver", "fail", cause.Error()} {
		if !strings.Contains(message, detail) {
			t.Errorf("stderr = %q, missing %q", stderr, detail)
		}
	}
}

func TestDalRunOutputDeliveryFailsWithoutReplay(t *testing.T) {
	writeErr := errors.New("report sink unavailable")
	for _, tc := range []struct {
		name, text, prefix string
		err, cause         error
	}{
		{"error", "findings", "", writeErr, writeErr},
		{"error_with_newline", "findings\n", "", writeErr, writeErr},
		{"short", "findings", "fin", nil, io.ErrShortWrite},
		{"short_with_newline", "findings\n", "fin", nil, io.ErrShortWrite},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := &recipeDeliveryWriter{limit: len(tc.prefix), err: tc.err}
			code, stderr := runRecipeDelivery(t, tc.text, out)
			if !out.failed || out.retried || out.accepted.String() != tc.prefix {
				t.Errorf("failed = %t, retried = %t, accepted = %q; want failure without replay, accepted = %q", out.failed, out.retried, out.accepted.String(), tc.prefix)
			}
			assertRecipeDeliveryError(t, code, stderr, tc.cause)
		})
	}
}

func TestDalRunOutputDeliveryPreservesNewline(t *testing.T) {
	for _, tc := range []struct{ name, text, want string }{
		{"append", "findings", "findings\n"},
		{"preserve", "findings\n", "findings\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			code, stderr := runRecipeDelivery(t, tc.text, &out)
			if code != 0 || out.String() != tc.want {
				t.Errorf("exit = %d, stdout = %q, stderr = %q; want success and %q", code, out.String(), stderr, tc.want)
			}
		})
	}
}

func TestDalRunOutputDeliverySkipsEmptyResult(t *testing.T) {
	out := &recipeDeliveryWriter{err: errors.New("unexpected output")}
	code, stderr := runRecipeDelivery(t, "", out)
	if code != 0 || out.writes != 0 {
		t.Errorf("exit = %d, writes = %d, stderr = %q; want success without any write", code, out.writes, stderr)
	}
}

func TestDalRunBuiltinAndStarlarkRecipes(t *testing.T) {
	work := setupRecipeRunWorkspace(t)

	recipeSrc := `
def build(spec):
    return {
        "recipe": "solo",
        "nodes": [
            {"id": "step1", "role": "explorer", "prompt": "goal=" + spec.get("goal", "") + " n=" + str(spec.get("n", 0))},
            {"id": "step2", "role": "reviewer", "prompt": "tag=" + spec.get("tag", ""), "needs": ["step1"]},
        ],
    }
`
	if err := os.WriteFile(filepath.Join(work, "solo.star"), []byte(recipeSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	withDalRunWorker(t, func(_ context.Context, in scripthost.WorkerInput) (scripthost.WorkerOutput, error) {
		return scripthost.WorkerOutput{Text: in.Node.ID + ":" + in.Prompt}, nil
	})

	var out, errOut bytes.Buffer
	code := run(t.Context(), []string{"run", "solo.star", "ship", "it", "--arg", "n=3", "--arg", "tag=alpha"}, strings.NewReader(""), &out, &errOut)
	if code != 0 {
		t.Fatalf("solo.star exit = %d, stdout = %q, stderr = %q", code, out.String(), errOut.String())
	}
	if !strings.Contains(out.String(), "step2:") || !strings.Contains(out.String(), "tag=alpha") || !strings.Contains(out.String(), "goal=ship it n=3") {
		t.Fatalf("solo.star stdout = %q", out.String())
	}

	initDalTestGitRepo(t, work)
	out.Reset()
	errOut.Reset()
	code = run(t.Context(), []string{"run", "boost", "audit", "cache"}, strings.NewReader(""), &out, &errOut)
	if code != 0 {
		t.Fatalf("boost exit = %d, stdout = %q, stderr = %q", code, out.String(), errOut.String())
	}
	if !strings.Contains(out.String(), "audit cache") {
		t.Fatalf("boost stdout = %q", out.String())
	}
}

func TestDalRunRejectsMalformedArgsAndFailures(t *testing.T) {
	home, work := t.TempDir(), t.TempDir()
	userHome := t.TempDir()
	t.Setenv("DAL_HOME", home)
	t.Setenv("HOME", userHome)
	t.Setenv("USERPROFILE", userHome)
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte("model = \"openai/gpt-test\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(work)

	for _, args := range [][]string{{}, {"--arg", "a=1"}, {"boost", "--arg"}, {"boost", "--arg", "bad"}, {"boost", "--unknown"}} {
		var out, errOut bytes.Buffer
		if code := runRecipe(t.Context(), home, args, &out, &errOut); code != 2 {
			t.Fatalf("args %q: exit = %d, want 2 (stderr=%q)", args, code, errOut.String())
		}
	}

	for _, args := range [][]string{{"nonexistent"}, {"missing.star"}} {
		var out, errOut bytes.Buffer
		if code := runRecipe(t.Context(), home, args, &out, &errOut); code != 1 {
			t.Fatalf("args %q: exit = %d, want 1 (stderr=%q)", args, code, errOut.String())
		}
	}

	initDalTestGitRepo(t, work)
	withDalRunWorker(t, func(context.Context, scripthost.WorkerInput) (scripthost.WorkerOutput, error) {
		return scripthost.WorkerOutput{}, errors.New("worker boom")
	})
	var out, errOut bytes.Buffer
	if code := run(t.Context(), []string{"run", "boost", "fail"}, strings.NewReader(""), &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "worker boom") {
		t.Fatalf("worker failure exit = %d, stderr = %q", code, errOut.String())
	}
}

func TestDalRunEnforcesWriteClaimsAndGitRequirement(t *testing.T) {
	work := setupScopedDalRunWorkspace(t)
	assertScopedDalRunRejectsNonGit(t)

	initDalTestGitRepo(t, work)
	assertScopedDalRunRejectsOutsideWrite(t, work)
	assertScopedDalRunAppliesClaimedWrite(t, work)
}

func setupScopedDalRunWorkspace(t *testing.T) string {
	t.Helper()
	home, work := t.TempDir(), t.TempDir()
	userHome := t.TempDir()
	t.Setenv("DAL_HOME", home)
	t.Setenv("HOME", userHome)
	t.Setenv("USERPROFILE", userHome)
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte("model = \"openai/gpt-test\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(work)
	recipeSrc := `
def build(spec):
    return {
        "recipe": "scoped",
        "nodes": [
            {"id": "edit", "role": "builder", "prompt": "edit allowed", "writes": ["allowed/**"]},
        ],
    }
`
	if err := os.WriteFile(filepath.Join(work, "scoped.star"), []byte(recipeSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	return work
}

func assertScopedDalRunRejectsNonGit(t *testing.T) {
	t.Helper()
	var out, errOut bytes.Buffer
	withDalRunWorker(t, func(_ context.Context, _ scripthost.WorkerInput) (scripthost.WorkerOutput, error) {
		return scripthost.WorkerOutput{Text: "ok"}, nil
	})
	if code := run(t.Context(), []string{"run", "scoped.star"}, strings.NewReader(""), &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "not a git repository") {
		t.Fatalf("non-git writing recipe exit = %d, stderr = %q", code, errOut.String())
	}
}

func assertScopedDalRunRejectsOutsideWrite(t *testing.T, work string) {
	t.Helper()
	var out, errOut bytes.Buffer
	withDalRunWorker(t, func(_ context.Context, in scripthost.WorkerInput) (scripthost.WorkerOutput, error) {
		if in.Workspace == "" || in.Workspace == work {
			t.Errorf("writing node workspace = %q, want isolated worktree", in.Workspace)
		}
		if err := os.WriteFile(filepath.Join(in.Workspace, "escape.txt"), []byte("bad\n"), 0o600); err != nil {
			return scripthost.WorkerOutput{}, err
		}
		return scripthost.WorkerOutput{Text: "escaped"}, nil
	})
	if code := run(t.Context(), []string{"run", "scoped.star"}, strings.NewReader(""), &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "wrote outside its claims") {
		t.Fatalf("out-of-claim write exit = %d, stderr = %q", code, errOut.String())
	}
	if _, err := os.Stat(filepath.Join(work, "escape.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("out-of-claim file leaked to live checkout: %v", err)
	}
}

func assertScopedDalRunAppliesClaimedWrite(t *testing.T, work string) {
	t.Helper()
	var out, errOut bytes.Buffer
	withDalRunWorker(t, func(_ context.Context, in scripthost.WorkerInput) (scripthost.WorkerOutput, error) {
		target := filepath.Join(in.Workspace, "allowed", "ok.txt")
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return scripthost.WorkerOutput{}, err
		}
		if err := os.WriteFile(target, []byte("good\n"), 0o600); err != nil {
			return scripthost.WorkerOutput{}, err
		}
		return scripthost.WorkerOutput{Text: "applied"}, nil
	})
	if code := run(t.Context(), []string{"run", "scoped.star"}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("in-claim write exit = %d, stderr = %q", code, errOut.String())
	}
	data, err := os.ReadFile(filepath.Join(work, "allowed", "ok.txt"))
	if err != nil || string(data) != "good\n" {
		t.Fatalf("allowed/ok.txt = %q, %v; want good", string(data), err)
	}
}
