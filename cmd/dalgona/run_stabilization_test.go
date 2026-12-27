package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dalgona/orchestrate"
)

type recordedRecipeNodes struct {
	mu  sync.Mutex
	ids []string
}

func (r *recordedRecipeNodes) add(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ids = append(r.ids, id)
}

func (r *recordedRecipeNodes) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ids = nil
}

func (r *recordedRecipeNodes) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.ids)
}

func recipeProbeWorker(record *recordedRecipeNodes) orchestrate.WorkerFunc {
	return func(_ context.Context, in orchestrate.WorkerInput) (orchestrate.WorkerOutput, error) {
		record.add(in.Node.ID)
		if in.Node.ID == "plan" {
			return orchestrate.WorkerOutput{Text: `{"slices":[{"id":"s1","prompt":"do s1"}]}`}, nil
		}
		return orchestrate.WorkerOutput{Text: "ok:" + in.Node.ID}, nil
	}
}

func setupDalgonaRecipeHome(t *testing.T) (string, string) {
	t.Helper()
	home, work := shortDaemonHome(t), t.TempDir()
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)
	t.Setenv("USERPROFILE", userHome)
	t.Setenv("DALGONA_HOME", home)
	cfg := "model = \"openai/gpt-test\"\napproval = \"yolo\"\n\n[sandbox]\nmode = \"off\"\n"
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	initRecipeRepository(t, work)
	t.Chdir(work)
	return home, work
}

func TestDalgonaRunEmptyAndMissingStarParity(t *testing.T) {
	home, work := setupDalgonaRecipeHome(t)
	executed := &recordedRecipeNodes{}
	withTestRecipeWorker(t, func(_ *agent.Thread) orchestrate.WorkerFunc {
		return recipeProbeWorker(executed)
	})
	startDaemon(t, home)

	assertDalgonaRejectsMissingAndEmpty(t, work, executed)
	assertDalgonaRunsBuiltinsAndCustomSameNamed(t, work, executed)
}

func assertDalgonaRejectsMissingAndEmpty(t *testing.T, work string, executed *recordedRecipeNodes) {
	t.Helper()
	var out, errOut bytes.Buffer
	if code := run(t.Context(), []string{"run", "missing.star"}, stdio{in: strings.NewReader(""), out: &out, errOut: &errOut}); code != 1 {
		t.Fatalf("missing.star exit = %d, want 1", code)
	}
	for _, name := range []string{"boost.star", "teamwork.star", "swarm.star"} {
		if err := os.WriteFile(filepath.Join(work, name), []byte(""), 0o600); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		errOut.Reset()
		if code := run(t.Context(), []string{"run", name, "goal"}, stdio{in: strings.NewReader(""), out: &out, errOut: &errOut}); code != 1 {
			t.Fatalf("empty %s exit = %d, want 1", name, code)
		}
		if !strings.Contains(errOut.String(), name) {
			t.Fatalf("empty %s stderr = %q, want file name", name, errOut.String())
		}
		if _, err := compileScriptRun(scriptRun{Entry: name, Source: "   \n"}); err == nil {
			t.Fatalf("compileScriptRun accepted whitespace source for %s", name)
		}
	}
	if len(executed.snapshot()) != 0 {
		t.Fatalf("worker ran %v on missing/empty files, want none", executed.snapshot())
	}
}

func assertDalgonaRunsBuiltinsAndCustomSameNamed(t *testing.T, work string, executed *recordedRecipeNodes) {
	t.Helper()
	for _, builtin := range []string{"boost", "teamwork", "swarm"} {
		executed.reset()
		var out, errOut bytes.Buffer
		if code := run(t.Context(), []string{"run", builtin, "goal"}, stdio{in: strings.NewReader(""), out: &out, errOut: &errOut}); code != 0 {
			t.Fatalf("bare %s exit = %d, stderr = %q", builtin, code, errOut.String())
		}
		if len(executed.snapshot()) == 0 {
			t.Fatalf("bare %s executed no nodes", builtin)
		}
	}
	for _, builtin := range []string{"boost", "teamwork", "swarm"} {
		file := builtin + ".star"
		customID := "custom_" + builtin
		src := "def build(spec):\n    return {\"recipe\": \"" + builtin + "\", \"nodes\": [{\"id\": \"" + customID + "\", \"prompt\": \"hi\"}]}\n"
		if err := os.WriteFile(filepath.Join(work, file), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		executed.reset()
		var out, errOut bytes.Buffer
		if code := run(t.Context(), []string{"run", file, "goal"}, stdio{in: strings.NewReader(""), out: &out, errOut: &errOut}); code != 0 {
			t.Fatalf("custom %s exit = %d, stderr = %q", file, code, errOut.String())
		}
		if !slices.Equal(executed.snapshot(), []string{customID}) {
			t.Fatalf("custom %s executed %v, want [%s]", file, executed.snapshot(), customID)
		}
	}
}
