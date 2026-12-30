package agent

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/runner"
)

type lateFailWriteRunner struct {
	runner.Runner
	failTarget string
	before     func(path string) error
	onAfter    func(path string) error
}

func (r lateFailWriteRunner) WriteFile(ctx context.Context, path string, data []byte, perm fs.FileMode) error {
	if r.before != nil && filepath.Base(path) == r.failTarget {
		if err := r.before(path); err != nil {
			return err
		}
	}
	if err := r.Runner.WriteFile(ctx, path, data, perm); err != nil {
		return err
	}
	if r.onAfter != nil && filepath.Base(path) == r.failTarget {
		return r.onAfter(path)
	}
	return nil
}

func TestUndoFilesDoesNotResurrectExternallyDeletedFileOnWriteFailure(t *testing.T) {
	t.Parallel()
	failBeforeWrite := false
	h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.cfg.Runner = func(ctx context.Context, id, name string) (runner.Runner, error) {
			base, err := h.runner(ctx, id, name)
			if err != nil {
				return nil, err
			}
			return lateFailWriteRunner{
				Runner:     base,
				failTarget: "b.txt",
				before: func(path string) error {
					if !failBeforeWrite {
						return nil
					}
					failBeforeWrite = false
					_ = os.Remove(path)
					return errors.New("write refused after external delete")
				},
			}, nil
		}
	})
	h.write("a.txt", "before-a\n")
	h.write("b.txt", "before-b\n")
	h.model.push(
		calls(call{id: "p1", name: "patch", args: patchArgs("a.txt", [2]string{"before-a", "after-a"})}),
		calls(call{id: "p2", name: "patch", args: patchArgs("b.txt", [2]string{"before-b", "after-b"})}),
		text("done"),
	)
	thread := h.start()
	h.submit(thread, "edit both")
	h.waitIdle(thread)

	preview, err := thread.UndoFiles(t.Context(), "", true)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	failBeforeWrite = true
	if _, err := thread.UndoFiles(t.Context(), preview.TurnID, false); err == nil || !strings.Contains(err.Error(), "write refused") {
		t.Fatalf("UndoFiles err = %v, want write refused", err)
	}
	assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), "after-a\n")
	if _, err := os.Stat(filepath.Join(h.cwd, "b.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("externally deleted b.txt was resurrected: stat err = %v", err)
	}
}
