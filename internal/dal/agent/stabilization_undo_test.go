package agent

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestUndoReservationReleasedWhenCallerCancelsDuringAdmission(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var counter undoCounter
		h := newCountingUndoHarness(t, &counter)
		h.write("a.txt", "before\n")
		h.model.push(
			calls(call{id: "p1", name: "patch", args: patchArgs("a.txt", [2]string{"before", "after"})}),
			text("patched"),
			text("follow-up ok"),
		)
		thread := h.start()
		h.submit(thread, "edit a")
		h.waitIdle(thread)

		turnID := previewUndoTurn(t, thread)
		counter.active = true
		done := cancelDuringUndoAdmission(t, thread, turnID)
		if err := awaitUndoResult(t, done); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled UndoFiles err = %v, want context.Canceled", err)
		}
		counter.active = false
		if len(counter.mutations) != 0 {
			t.Fatalf("cancelled UndoFiles mutated %v", counter.mutations)
		}
		assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), "after\n")

		if err := awaitUndoResult(t, undoInBackground(t.Context(), thread, turnID)); err != nil {
			t.Fatalf("subsequent UndoFiles after cancelled admission failed: %v", err)
		}
		assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), "before\n")
		h.submit(thread, "next turn")
		h.waitIdle(thread)
	})
}

func cancelDuringUndoAdmission(t *testing.T, thread *Thread, turnID string) <-chan error {
	t.Helper()
	entered := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	thread.undoAdmitHook = func() {
		close(entered)
		<-release
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := undoInBackground(ctx, thread, turnID)
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("UndoFiles returned before admission: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("actor did not enter undoAdmitHook")
	}
	thread.undoAdmitHook = nil
	cancel()
	synctest.Wait()
	select {
	case err := <-done:
		t.Fatalf("UndoFiles returned before admission settled: %v", err)
	default:
	}
	return done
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
	first := previewUndoTurn(t, thread)

	h.submit(thread, "turn 2")
	h.waitIdle(thread)

	if _, err := thread.UndoFiles(t.Context(), ""); !errors.Is(err, ErrUndoTurnRequired) {
		t.Fatalf("blank turnId err = %v, want ErrUndoTurnRequired", err)
	}
	if _, err := thread.UndoFiles(t.Context(), first); !errors.Is(err, ErrUndoStalePreview) {
		t.Fatalf("stale turnId err = %v, want ErrUndoStalePreview", err)
	}
	assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), "v1\n")
	assertDiskContent(t, filepath.Join(h.cwd, "b.txt"), "b1\n")

	second := previewUndoTurn(t, thread)
	if _, err := thread.UndoFiles(t.Context(), second); err != nil {
		t.Fatalf("confirm T2: %v", err)
	}
	assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), "v1\n")
	assertDiskContent(t, filepath.Join(h.cwd, "b.txt"), "b0\n")
}

func TestUndoFilesRefusesExternalMidTurnHistoryGap(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	h.write("a.txt", "step-a\n")
	h.write("clean.txt", "clean-0\n")
	writeErr := make(chan error, 1)
	requests := 0
	h.model.route = func([]byte) (response, bool) {
		requests++
		if requests != 2 {
			return response{}, false
		}
		writeErr <- os.WriteFile(filepath.Join(h.cwd, "a.txt"), []byte("external\n"), 0o644)
		return response{}, false
	}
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
	select {
	case err := <-writeErr:
		if err != nil {
			t.Fatalf("external write: %v", err)
		}
	default:
		t.Fatal("second model request did not inject the external edit")
	}
	turn := editedTurn{h: h, thread: thread}
	turn.requireRefused(t, ErrUndoFileDrift, map[string]string{"a.txt": "step-c\n", "clean.txt": "clean-1\n"})
}

func previewTwoFileUndo(t *testing.T, h *harness) (*Thread, string) {
	t.Helper()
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
	return thread, previewUndoTurn(t, thread)
}

func TestUndoFilesCompensatesLateWriteFailureAfterInstallation(t *testing.T) {
	t.Parallel()
	faults := faultPoints{}
	h := newFaultyUndoHarness(t, faults)
	thread, turnID := previewTwoFileUndo(t, h)
	late := errors.New("late sync error after write")
	faults["wrote b.txt"] = func() error { return late }

	_, err := thread.UndoFiles(t.Context(), turnID)
	if !errors.Is(err, late) {
		t.Fatalf("UndoFiles err = %v, want late sync error", err)
	}
	if _, incomplete := errors.AsType[*UndoIncompleteError](err); incomplete {
		t.Fatalf("UndoFiles reported incomplete rollback: %v", err)
	}
	assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), "after-a\n")
	assertDiskContent(t, filepath.Join(h.cwd, "b.txt"), "after-b\n")
}

func TestUndoFilesContinuesAfterRollbackTimeout(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		faults := faultPoints{}
		h := newFaultyUndoHarness(t, faults)
		thread, turnID := previewTwoFileUndo(t, h)
		late := errors.New("failed to sync second file")
		faults["wrote b.txt"] = func() error {
			faults["stat b.txt"] = func() error {
				<-time.After(undoCleanupTimeout + time.Second)
				return nil
			}
			return late
		}
		_, err := thread.UndoFiles(t.Context(), turnID)
		if !errors.Is(err, late) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("UndoFiles err = %v, want sync failure and timeout", err)
		}
		if _, incomplete := errors.AsType[*UndoIncompleteError](err); !incomplete {
			t.Fatalf("UndoFiles did not report incomplete rollback: %v", err)
		}
		assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), "after-a\n")
		assertDiskContent(t, filepath.Join(h.cwd, "b.txt"), "before-b\n")
	})
}

func TestUndoFilesDoesNotResurrectExternallyDeletedFileOnWriteFailure(t *testing.T) {
	t.Parallel()
	faults := faultPoints{}
	h := newFaultyUndoHarness(t, faults)
	thread, turnID := previewTwoFileUndo(t, h)
	path := filepath.Join(h.cwd, "b.txt")
	refused := errors.New("write refused after external delete")
	faults["write b.txt"] = func() error {
		if err := os.Remove(path); err != nil {
			return err
		}
		return refused
	}

	_, err := thread.UndoFiles(t.Context(), turnID)
	if !errors.Is(err, refused) || !errors.Is(err, ErrUndoRollbackSkipped) {
		t.Fatalf("UndoFiles err = %v, want write refusal and skipped rollback", err)
	}
	if _, incomplete := errors.AsType[*UndoIncompleteError](err); !incomplete {
		t.Fatalf("UndoFiles did not report incomplete rollback: %v", err)
	}
	assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), "after-a\n")
	if _, statErr := os.Stat(path); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("externally deleted b.txt was resurrected: stat err = %v", statErr)
	}
}
