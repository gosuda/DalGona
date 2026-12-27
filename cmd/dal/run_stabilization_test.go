package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/scripthost"
)

func setupDalRecipeEnv(t *testing.T) (string, string) {
	t.Helper()
	home, work := t.TempDir(), t.TempDir()
	userHome := t.TempDir()
	t.Setenv("DAL_HOME", home)
	t.Setenv("HOME", userHome)
	t.Setenv("USERPROFILE", userHome)
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte("model = \"openai/gpt-test\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	initDalTestGitRepo(t, work)
	t.Chdir(work)
	return home, work
}

func TestDalRunEmptyStarFilesNeverFallbackToBuiltins(t *testing.T) {
	home, work := setupDalRecipeEnv(t)
	var calls int
	withDalRunWorker(t, func(_ context.Context, in scripthost.WorkerInput) (scripthost.WorkerOutput, error) {
		calls++
		return scripthost.WorkerOutput{Text: in.Node.ID}, nil
	})

	for _, name := range []string{"boost.star", "teamwork.star", "swarm.star"} {
		for _, content := range []string{"", "   \n\t  "} {
			assertEmptyStarFileRefused(t, home, work, name, content)
			if calls != 0 {
				t.Fatalf("%s invoked worker %d times, want 0", name, calls)
			}
		}
	}
}

func assertEmptyStarFileRefused(t *testing.T, home, work, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(work, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := runRecipe(t.Context(), home, []string{name, "ship"}, &out, &errOut); code == 0 {
		t.Fatalf("%s (%q) succeeded unexpectedly", name, content)
	}
	if !strings.Contains(errOut.String(), name) {
		t.Fatalf("%s stderr = %q, want path diagnostic", name, errOut.String())
	}
}

func TestDalRunBareBuiltinsVersusSameNamedCustomFiles(t *testing.T) {
	home, work := setupDalRecipeEnv(t)
	var executed []string
	var executedMu sync.Mutex
	withDalRunWorker(t, func(_ context.Context, in scripthost.WorkerInput) (scripthost.WorkerOutput, error) {
		executedMu.Lock()
		executed = append(executed, in.Node.ID)
		executedMu.Unlock()
		if in.Node.ID == "plan" {
			return scripthost.WorkerOutput{Text: `{"slices":[{"id":"s1","prompt":"do s1"}]}`}, nil
		}
		return scripthost.WorkerOutput{Text: "done:" + in.Node.ID}, nil
	})

	for _, builtin := range []string{"boost", "teamwork", "swarm"} {
		executed = nil
		var out, errOut bytes.Buffer
		if code := runRecipe(t.Context(), home, []string{builtin, "audit"}, &out, &errOut); code != 0 {
			t.Fatalf("bare %s exit = %d, stderr = %q", builtin, code, errOut.String())
		}
		if len(executed) == 0 {
			t.Fatalf("bare %s executed zero nodes", builtin)
		}
	}

	for _, builtin := range []string{"boost", "teamwork", "swarm"} {
		executed = nil
		assertCustomNamedStarRuns(t, home, work, builtin, &executed)
	}
}

func assertCustomNamedStarRuns(t *testing.T, home, work, builtin string, executed *[]string) {
	t.Helper()
	file := builtin + ".star"
	customID := "custom_" + builtin
	src := "def build(spec):\n    return {\"recipe\": \"" + builtin + "\", \"nodes\": [{\"id\": \"" + customID + "\", \"prompt\": \"hi\"}]}\n"
	if err := os.WriteFile(filepath.Join(work, file), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := runRecipe(t.Context(), home, []string{file, "audit"}, &out, &errOut); code != 0 {
		t.Fatalf("custom %s exit = %d, stderr = %q", file, code, errOut.String())
	}
	if !slices.Equal(*executed, []string{customID}) {
		t.Fatalf("custom %s executed %v, want [%s]", file, *executed, customID)
	}
}

type errWriter struct{ err error }

func (w errWriter) Write([]byte) (int, error) { return 0, w.err }

type shortWriter struct{ max int }

func (w shortWriter) Write(p []byte) (int, error) {
	if len(p) <= w.max {
		return len(p), nil
	}
	return w.max, nil
}

type countWriter struct {
	calls int
	buf   bytes.Buffer
}

func (w *countWriter) Write(p []byte) (int, error) {
	w.calls++
	return w.buf.Write(p)
}

func TestDalRunReportsOutputDeliveryFailuresWithoutRerunning(t *testing.T) {
	home, work := setupDalRecipeEnv(t)
	src := "def build(spec):\n    return {\"recipe\": \"solo\", \"nodes\": [{\"id\": \"only\", \"prompt\": \"go\"}]}\n"
	if err := os.WriteFile(filepath.Join(work, "solo.star"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, finalText := range []string{"result without newline", "result with newline\n"} {
		assertOutputWriteFailure(t, home, finalText, errWriter{err: errors.New("broken pipe")})
		assertOutputWriteFailure(t, home, finalText, shortWriter{max: 4})
		assertNormalOutputDelivery(t, home, finalText)
	}

	calls := 0
	withDalRunWorker(t, func(_ context.Context, _ scripthost.WorkerInput) (scripthost.WorkerOutput, error) {
		calls++
		return scripthost.WorkerOutput{Text: ""}, nil
	})
	cw := &countWriter{}
	var errOut bytes.Buffer
	if code := runRecipe(t.Context(), home, []string{"solo.star"}, cw, &errOut); code != 0 {
		t.Fatalf("empty final exit = %d, stderr = %q", code, errOut.String())
	}
	if calls != 1 || cw.calls != 0 {
		t.Fatalf("empty final worker calls = %d, write calls = %d, want 1 and 0", calls, cw.calls)
	}
}

func TestDalRunClosedStdoutPipeReportsCompletionDiagnostic(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("SIGPIPE is Unix-specific")
	}
	e := newDalEnv(t, sseText("done"))
	e.writeConfig("model = \"openai/gpt-test\"\napproval = \"yolo\"\n")
	src := "def build(spec):\n    return {\"recipe\": \"solo\", \"nodes\": [{\"id\": \"only\", \"prompt\": \"say done\"}]}\n"
	if err := os.WriteFile(filepath.Join(e.cwd, "solo.star"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd, _, stderr := e.command(ctx, "run", "solo.star")
	cmd.Dir = e.cwd
	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := readEnd.Close(); err != nil {
		t.Fatal(err)
	}
	cmd.Stdout = writeEnd
	runErr := cmd.Run()
	_ = writeEnd.Close()
	if runErr == nil {
		t.Fatalf("dal run succeeded with a closed stdout pipe; stderr=%q", stderr.String())
	}
	var exitErr *exec.ExitError
	if !errors.As(runErr, &exitErr) {
		t.Fatalf("dal run error = %T %v, want process exit", runErr, runErr)
	}
	if exitErr.ExitCode() != 1 {
		t.Fatalf("dal run exit = %d, want 1; stderr=%q", exitErr.ExitCode(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "recipe completed, failed to write output") {
		t.Fatalf("stderr = %q, want output completion diagnostic", stderr.String())
	}
}

func assertOutputWriteFailure(t *testing.T, home, finalText string, w interface{ Write([]byte) (int, error) }) {
	t.Helper()
	calls := 0
	withDalRunWorker(t, func(_ context.Context, _ scripthost.WorkerInput) (scripthost.WorkerOutput, error) {
		calls++
		return scripthost.WorkerOutput{Text: finalText}, nil
	})
	var errOut bytes.Buffer
	code := runRecipe(t.Context(), home, []string{"solo.star"}, w, &errOut)
	if code != 1 {
		t.Fatalf("output write failure exit = %d, want 1 (stderr=%q)", code, errOut.String())
	}
	if calls != 1 {
		t.Fatalf("worker ran %d times on output failure, want 1", calls)
	}
	if !strings.Contains(errOut.String(), "completed") {
		t.Fatalf("stderr = %q, want completion diagnostic", errOut.String())
	}
}

func assertNormalOutputDelivery(t *testing.T, home, finalText string) {
	t.Helper()
	withDalRunWorker(t, func(_ context.Context, _ scripthost.WorkerInput) (scripthost.WorkerOutput, error) {
		return scripthost.WorkerOutput{Text: finalText}, nil
	})
	var out, errOut bytes.Buffer
	if code := runRecipe(t.Context(), home, []string{"solo.star"}, &out, &errOut); code != 0 {
		t.Fatalf("normal writer exit = %d, stderr = %q", code, errOut.String())
	}
	want := strings.TrimSuffix(finalText, "\n") + "\n"
	if out.String() != want {
		t.Fatalf("stdout = %q, want %q", out.String(), want)
	}
}

func TestDalVersionClosedStdoutPipeDoesNotReportSuccess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("SIGPIPE is Unix-specific")
	}
	e := newDalEnv(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd, _, stderr := e.command(ctx, "--version")
	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := readEnd.Close(); err != nil {
		t.Fatal(err)
	}
	cmd.Stdout = writeEnd
	runErr := cmd.Run()
	_ = writeEnd.Close()
	if runErr == nil {
		t.Fatalf("dal --version succeeded with a closed stdout pipe; stderr=%q", stderr.String())
	}
}
