package agent

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/runner"
)

func TestUndoReservationReleasedWhenCallerCancelsDuringAdmission(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	h.write("a.txt", "before\n")
	h.model.push(
		calls(call{id: "p1", name: "patch", args: patchArgs("a.txt", [2]string{"before", "after"})}),
		text("patched"),
		text("follow-up ok"),
	)
	thread := h.start()
	h.submit(thread, "edit a")
	h.waitIdle(thread)

	entered := make(chan struct{})
	release := make(chan struct{})
	thread.undoAdmitHook = func() {
		close(entered)
		<-release
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := thread.UndoFiles(ctx, false)
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("actor did not enter undoAdmitHook")
	}
	cancel()
	thread.undoAdmitHook = nil
	close(release)
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled UndoFiles err = %v, want context.Canceled", err)
	}
	assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), "after\n")

	if _, err := thread.UndoFiles(t.Context(), false); err != nil {
		t.Fatalf("subsequent UndoFiles after cancelled admission failed: %v", err)
	}
	assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), "before\n")
	h.submit(thread, "next turn")
	h.waitIdle(thread)
}

func TestUndoFilesRejectsStaleOrBlankExpectedTurnID(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	h.write("a.txt", "v0\n")
	h.write("b.txt", "b0\n")
	h.model.push(
		calls(call{id: "p1", name: "patch", args: patchArgs("a.txt", [2]string{"v0", "v1"})}),
		text("t1 done"),
		calls(call{id: "p2", name: "patch", args: patchArgs("b.txt", [2]string{"b0", "b1"})}),
		text("t2 done"),
	)
	thread := h.start()
	h.submit(thread, "turn 1")
	h.waitIdle(thread)

	previewT1, err := thread.UndoFiles(t.Context(), true)
	if err != nil {
		t.Fatalf("preview T1: %v", err)
	}

	h.submit(thread, "turn 2")
	h.waitIdle(thread)

	if _, err := thread.UndoFiles(t.Context(), false, ""); !errors.Is(err, ErrUndoStaleTurn) {
		t.Fatalf("blank turnId err = %v, want ErrUndoStaleTurn", err)
	}
	if _, err := thread.UndoFiles(t.Context(), false, previewT1.TurnID); !errors.Is(err, ErrUndoStaleTurn) {
		t.Fatalf("stale turnId err = %v, want ErrUndoStaleTurn", err)
	}
	assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), "v1\n")
	assertDiskContent(t, filepath.Join(h.cwd, "b.txt"), "b1\n")

	previewT2, err := thread.UndoFiles(t.Context(), true)
	if err != nil {
		t.Fatalf("preview T2: %v", err)
	}
	if _, err := thread.UndoFiles(t.Context(), false, previewT2.TurnID); err != nil {
		t.Fatalf("confirm T2: %v", err)
	}
	assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), "v1\n")
	assertDiskContent(t, filepath.Join(h.cwd, "b.txt"), "b0\n")
}

func TestUndoFilesRefusesExternalMidTurnHistoryGap(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.cfg.Runner = func(ctx context.Context, id, name string) (runner.Runner, error) {
			base, err := h.runner(ctx, id, name)
			if err != nil {
				return nil, err
			}
			return lateFailWriteRunner{
				Runner:     base,
				failTarget: "a.txt",
				onAfter: func(path string) error {
					cur, readErr := base.ReadFile(ctx, path)
					if readErr == nil && bytes.Equal(cur, []byte("step-b\n")) {
						return base.WriteFile(ctx, path, []byte("external\n"), 0o644)
					}
					return nil
				},
			}, nil
		}
	})
	h.write("a.txt", "step-a\n")
	h.write("clean.txt", "clean-0\n")
	thread := h.start()
	defer closeThread(t, thread)

	h.model.push(
		calls(
			call{id: "p1", name: "patch", args: patchArgs("a.txt", [2]string{"step-a", "step-b"})},
			call{id: "p-clean", name: "patch", args: patchArgs("clean.txt", [2]string{"clean-0", "clean-1"})},
		),
		calls(call{id: "p2", name: "patch", args: patchArgs("a.txt", [2]string{"external", "step-c"})}),
		text("done"),
	)
	h.submit(thread, "mid-turn external edit")
	h.waitIdle(thread)

	if _, err := thread.UndoFiles(t.Context(), false); !errors.Is(err, ErrUndoHistoryGap) {
		t.Fatalf("UndoFiles err = %v, want ErrUndoHistoryGap", err)
	}
	assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), "step-c\n")
	assertDiskContent(t, filepath.Join(h.cwd, "clean.txt"), "clean-1\n")
}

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

func TestUndoFilesCompensatesLateWriteFailureAfterInstallation(t *testing.T) {
	t.Parallel()
	failOnce := false
	h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.cfg.Runner = func(ctx context.Context, id, name string) (runner.Runner, error) {
			base, err := h.runner(ctx, id, name)
			if err != nil {
				return nil, err
			}
			return lateFailWriteRunner{
				Runner:     base,
				failTarget: "b.txt",
				onAfter: func(string) error {
					if failOnce {
						failOnce = false
						return errors.New("late sync error after write")
					}
					return nil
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

	failOnce = true
	_, err := thread.UndoFiles(t.Context(), false)
	if err == nil || !strings.Contains(err.Error(), "late sync error after write") {
		t.Fatalf("UndoFiles err = %v, want late sync error", err)
	}
	assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), "after-a\n")
	assertDiskContent(t, filepath.Join(h.cwd, "b.txt"), "after-b\n")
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
					if failBeforeWrite {
						failBeforeWrite = false
						_ = os.Remove(path)
						return errors.New("write refused after external delete")
					}
					return nil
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

	failBeforeWrite = true
	if _, err := thread.UndoFiles(t.Context(), false); err == nil {
		t.Fatal("expected UndoFiles write failure on b.txt")
	}
	assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), "after-a\n")
	if _, err := os.Stat(filepath.Join(h.cwd, "b.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("externally deleted b.txt was resurrected: stat err = %v", err)
	}
}
