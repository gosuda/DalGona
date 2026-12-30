package agent

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dal/tool/snapshot"
)

type loggedRunner struct {
	runner.Runner
	mu      sync.Mutex
	ops     []string
	onStat  func(path string) error
	onWrite func(ctx context.Context, base runner.Runner, path string, data []byte, perm fs.FileMode) (bool, error)
	onRem   func(ctx context.Context, base runner.Runner, path string) (bool, error)
}

func (r *loggedRunner) record(op string) {
	r.mu.Lock()
	r.ops = append(r.ops, op)
	r.mu.Unlock()
}

func (r *loggedRunner) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.ops)
}

func (r *loggedRunner) reset() {
	r.mu.Lock()
	r.ops = nil
	r.mu.Unlock()
}

func (r *loggedRunner) Stat(ctx context.Context, path string) (runner.FileInfo, error) {
	if r.onStat != nil {
		if err := r.onStat(path); err != nil {
			return runner.FileInfo{}, err
		}
	}
	return r.Runner.Stat(ctx, path)
}

func (r *loggedRunner) WriteFile(ctx context.Context, path string, data []byte, perm fs.FileMode) error {
	r.record("write:" + filepath.Base(path))
	if r.onWrite != nil {
		handled, err := r.onWrite(ctx, r.Runner, path, data, perm)
		if handled || err != nil {
			return err
		}
	}
	return r.Runner.WriteFile(ctx, path, data, perm)
}

func (r *loggedRunner) Remove(ctx context.Context, path string) error {
	r.record("remove:" + filepath.Base(path))
	if r.onRem != nil {
		handled, err := r.onRem(ctx, r.Runner, path)
		if handled || err != nil {
			return err
		}
	}
	return r.Runner.Remove(ctx, path)
}

func (r *loggedRunner) LinkFile(_ context.Context, oldpath, newpath string) error {
	return os.Link(oldpath, newpath)
}

func newLoggedUndoHarness(t *testing.T, configure func(*loggedRunner)) (*harness, *loggedRunner) {
	t.Helper()
	lr := &loggedRunner{}
	if configure != nil {
		configure(lr)
	}
	h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.cfg.Runner = func(ctx context.Context, id, name string) (runner.Runner, error) {
			base, err := h.runner(ctx, id, name)
			if err != nil {
				return nil, err
			}
			lr.Runner = base
			return lr, nil
		}
	})
	return h, lr
}

func TestUndoReservationOwnershipAndCancellation(t *testing.T) {
	t.Parallel()
	t.Run("canceled-caller-releases-own-reservation-with-zero-writes", func(t *testing.T) {
		t.Parallel()
		testUndoCanceledCallerReleasesReservation(t)
	})
	t.Run("second-canceled-requester-never-releases-first-reservation", func(t *testing.T) {
		t.Parallel()
		testUndoSecondCanceledRequesterKeepsOwner(t)
	})
	t.Run("thread-shutdown-during-admission-does-not-leak", func(t *testing.T) {
		t.Parallel()
		testUndoShutdownDuringAdmission(t)
	})
}

func testUndoCanceledCallerReleasesReservation(t *testing.T) {
	t.Helper()
	h, lr := newLoggedUndoHarness(t, nil)
	h.write("a.txt", "before\n")
	h.model.push(
		calls(call{id: "p1", name: "patch", args: patchArgs("a.txt", [2]string{"before", "after"})}),
		text("patched"),
		text("follow-up ok"),
	)
	thread := h.start()
	h.submit(thread, "edit a")
	h.waitIdle(thread)
	turnID := lastTurnID(t, thread)
	lr.reset()

	entered := make(chan struct{})
	release := make(chan struct{})
	thread.onUndoAdmit = func() {
		close(entered)
		<-release
	}
	ctx, cancel := context.WithCancel(t.Context())
	errCh := make(chan error, 1)
	go func() {
		_, err := thread.UndoFiles(ctx, turnID, false)
		errCh <- err
	}()
	<-entered
	cancel()
	close(release)
	if err := <-errCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled UndoFiles err = %v, want context.Canceled", err)
	}
	thread.onUndoAdmit = nil
	if lr.count() != 0 {
		t.Fatalf("mutations after canceled admission = %d, want 0", lr.count())
	}
	assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), "after\n")

	if _, err := thread.UndoFiles(t.Context(), "", true); err != nil {
		t.Fatalf("dry-run after canceled admission: %v", err)
	}
	res, err := thread.UndoFiles(t.Context(), turnID, false)
	if err != nil || len(res.Files) != 1 {
		t.Fatalf("UndoFiles after release = %+v, %v", res, err)
	}
	assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), "before\n")
	h.submit(thread, "follow up")
	h.waitIdle(thread)
}

func testUndoSecondCanceledRequesterKeepsOwner(t *testing.T) {
	t.Helper()
	applying := make(chan struct{})
	releaseWrite := make(chan struct{})
	var blockWrite atomic.Bool
	h, _ := newLoggedUndoHarness(t, func(lr *loggedRunner) {
		lr.onWrite = func(_ context.Context, _ runner.Runner, _ string, _ []byte, _ fs.FileMode) (bool, error) {
			if !blockWrite.Load() {
				return false, nil
			}
			close(applying)
			<-releaseWrite
			return false, nil
		}
	})
	h.write("a.txt", "before\n")
	h.model.push(
		calls(call{id: "p1", name: "patch", args: patchArgs("a.txt", [2]string{"before", "after"})}),
		text("patched"),
	)
	thread := h.start()
	h.submit(thread, "edit a")
	h.waitIdle(thread)
	turnID := lastTurnID(t, thread)

	blockWrite.Store(true)
	firstErr := make(chan error, 1)
	go func() {
		_, err := thread.UndoFiles(t.Context(), turnID, false)
		firstErr <- err
	}()
	<-applying

	secondEntered := make(chan struct{})
	releaseSecond := make(chan struct{})
	thread.onUndoAdmit = func() {
		close(secondEntered)
		<-releaseSecond
	}
	ctx2, cancel2 := context.WithCancel(t.Context())
	secondErr := make(chan error, 1)
	go func() {
		_, err := thread.UndoFiles(ctx2, turnID, false)
		secondErr <- err
	}()
	<-secondEntered
	cancel2()
	close(releaseSecond)
	if err := <-secondErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("second UndoFiles err = %v, want context.Canceled", err)
	}
	thread.onUndoAdmit = nil

	submitErr := thread.Submit(t.Context(), Input{Kind: InputPrompt, Text: "must fail while first owns"})
	if submitErr == nil || !strings.Contains(submitErr.Error(), "running") {
		t.Fatalf("Submit while first undo active = %v, want running error", submitErr)
	}
	close(releaseWrite)
	if err := <-firstErr; err != nil {
		t.Fatalf("first UndoFiles err = %v", err)
	}
	assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), "before\n")
}

func testUndoShutdownDuringAdmission(t *testing.T) {
	t.Helper()
	h, _ := newLoggedUndoHarness(t, nil)
	h.write("a.txt", "before\n")
	h.model.push(
		calls(call{id: "p1", name: "patch", args: patchArgs("a.txt", [2]string{"before", "after"})}),
		text("patched"),
	)
	thread := h.start()
	h.submit(thread, "edit a")
	h.waitIdle(thread)
	turnID := lastTurnID(t, thread)

	entered := make(chan struct{})
	release := make(chan struct{})
	thread.onUndoAdmit = func() {
		close(entered)
		<-release
	}
	ctx, cancel := context.WithCancel(t.Context())
	undoDone := make(chan error, 1)
	go func() {
		_, err := thread.UndoFiles(ctx, turnID, false)
		undoDone <- err
	}()
	<-entered
	closeDone := make(chan error, 1)
	go func() {
		closeDone <- thread.Close()
	}()
	cancel()
	close(release)

	select {
	case undoErr := <-undoDone:
		_ = undoErr
	case <-time.After(3 * time.Second):
		t.Fatal("UndoFiles hung during thread shutdown")
	}
	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("thread.Close: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("thread.Close hung during undo admission")
	}
}

func TestUndoFilesHistoryChainAndOutcomes(t *testing.T) {
	t.Parallel()
	t.Run("external-gap-between-edits-refused-atomically", func(t *testing.T) {
		t.Parallel()
		testUndoRefusesHistoryGap(t)
	})
	t.Run("complete-install-with-sync-failure-included-all-or-nothing", func(t *testing.T) {
		t.Parallel()
		testUndoHandlesRecordedCommitOutcomes(t)
	})
	t.Run("partial-unknown-and-untagged-failures-refused", func(t *testing.T) {
		t.Parallel()
		testUndoRefusesUncertainOutcomes(t)
	})
	t.Run("continuous-multi-edit-and-explicit-absence-after-create-delete", func(t *testing.T) {
		t.Parallel()
		testUndoContinuousChainAndExplicitAbsence(t)
	})
}

func putPreBlob(t *testing.T, h *harness, content string) (string, *event.BlobRef) {
	t.Helper()
	sha, err := h.journal.PutBlob([]byte(content))
	if err != nil {
		t.Fatalf("PutBlob: %v", err)
	}
	return sha, &event.BlobRef{Blob: sha, Bytes: int64(len(content))}
}

func testUndoRefusesHistoryGap(t *testing.T) {
	t.Helper()
	h, lr := newLoggedUndoHarness(t, nil)
	shaA, blobA := putPreBlob(t, h, "A\n")
	shaB := snapshot.Digest([]byte("B\n"))
	shaC, blobC := putPreBlob(t, h, "C\n")
	shaD := snapshot.Digest([]byte("D\n"))
	shaX, blobX := putPreBlob(t, h, "X\n")
	shaY := snapshot.Digest([]byte("Y\n"))
	h.write("a.txt", "D\n")
	h.write("b.txt", "Y\n")
	lr.reset()

	thread := h.start()
	err := thread.Append(t.Context(),
		event.TurnStarted{TurnID: "t1"},
		event.ToolStarted{
			TurnID: "t1", CallID: "c1", Tool: "patch", Class: "edit", Args: jsontext.Value(`{}`),
			Files: []event.FileChange{
				{Path: "a.txt", PreSHA: shaA, PreBlob: blobA, PostSHA: shaB},
				{Path: "b.txt", PreSHA: shaX, PreBlob: blobX, PostSHA: shaY},
			},
		},
		event.ToolCompleted{CallID: "c1", OK: true, Output: "ok", Recovered: "none"},
		event.ToolStarted{
			TurnID: "t1", CallID: "c2", Tool: "patch", Class: "edit", Args: jsontext.Value(`{}`),
			Files: []event.FileChange{{Path: "a.txt", PreSHA: shaC, PreBlob: blobC, PostSHA: shaD}},
		},
		event.ToolCompleted{CallID: "c2", OK: true, Output: "ok", Recovered: "none"},
		event.TurnCompleted{TurnID: "t1", Status: "completed"},
	)
	if err != nil {
		t.Fatal(err)
	}
	for _, dry := range []bool{true, false} {
		if _, uerr := thread.UndoFiles(t.Context(), "t1", dry); !errors.Is(uerr, ErrUndoHistoryGap) {
			t.Fatalf("dry=%v err = %v, want ErrUndoHistoryGap", dry, uerr)
		}
	}
	if lr.count() != 0 {
		t.Fatalf("runner mutations = %d, want 0", lr.count())
	}
	assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), "D\n")
	assertDiskContent(t, filepath.Join(h.cwd, "b.txt"), "Y\n")
}

func testUndoHandlesRecordedCommitOutcomes(t *testing.T) { //nolint:cyclop // recorded commit outcomes form one ordered regression matrix
	t.Helper()
	h, _ := newLoggedUndoHarness(t, nil)
	shaA, blobA := putPreBlob(t, h, "A\n")
	shaB := snapshot.Digest([]byte("B\n"))
	shaX, blobX := putPreBlob(t, h, "X\n")
	shaY := snapshot.Digest([]byte("Y\n"))
	shaM, blobM := putPreBlob(t, h, "M\n")
	shaN := snapshot.Digest([]byte("N\n"))
	h.write("a.txt", "B\n")
	h.write("b.txt", "Y\n")
	h.write("m.txt", "M\n")

	completeMeta, err := (tool.Outcome{
		Style: "hashline-light", Version: 1, Status: tool.StatusWriteError,
		Commit: tool.CommitComplete, Reason: tool.ReasonSyncFailed, Class: tool.ErrClassIO,
		Paths: []tool.PathState{{Path: "b.txt", State: tool.PathAfter}},
	}).Meta(false)
	if err != nil {
		t.Fatal(err)
	}
	restoredMeta, err := (tool.Outcome{
		Style: "hashline-light", Version: 1, Status: tool.StatusWriteError,
		Commit: tool.CommitRestored, Reason: tool.ReasonWriteFailed, Class: tool.ErrClassIO,
		Paths: []tool.PathState{{Path: "m.txt", State: tool.PathBefore}},
	}).Meta(false)
	if err != nil {
		t.Fatal(err)
	}

	thread := h.start()
	err = thread.Append(t.Context(),
		event.TurnStarted{TurnID: "t1"},
		event.ToolStarted{
			TurnID: "t1", CallID: "c1", Tool: "patch", Class: "edit", Args: jsontext.Value(`{}`),
			Files: []event.FileChange{{Path: "a.txt", PreSHA: shaA, PreBlob: blobA, PostSHA: shaB}},
		},
		event.ToolCompleted{CallID: "c1", OK: true, Output: "ok", Recovered: "none"},
		event.ToolStarted{
			TurnID: "t1", CallID: "c2", Tool: "patch", Class: "edit", Args: jsontext.Value(`{}`),
			Files: []event.FileChange{{Path: "b.txt", PreSHA: shaX, PreBlob: blobX, PostSHA: shaY}},
		},
		event.ToolCompleted{CallID: "c2", OK: false, Output: "sync failed", Recovered: "none", Meta: completeMeta},
		event.ToolStarted{
			TurnID: "t1", CallID: "c3", Tool: "patch", Class: "edit", Args: jsontext.Value(`{}`),
			Files: []event.FileChange{{Path: "m.txt", PreSHA: shaM, PreBlob: blobM, PostSHA: shaN}},
		},
		event.ToolCompleted{CallID: "c3", OK: false, Output: "rolled back", Recovered: "none", Meta: restoredMeta},
		event.TurnCompleted{TurnID: "t1", Status: "completed"},
	)
	if err != nil {
		t.Fatal(err)
	}
	dry, err := thread.UndoFiles(t.Context(), "", true)
	if err != nil || len(dry.Files) != 2 || dry.Files[0].Path != "a.txt" || dry.Files[1].Path != "b.txt" {
		t.Fatalf("dry-run = %+v, %v", dry, err)
	}
	applied, err := thread.UndoFiles(t.Context(), dry.TurnID, false)
	if err != nil || len(applied.Files) != 2 {
		t.Fatalf("apply = %+v, %v", applied, err)
	}
	assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), "A\n")
	assertDiskContent(t, filepath.Join(h.cwd, "b.txt"), "X\n")
	assertDiskContent(t, filepath.Join(h.cwd, "m.txt"), "M\n")
}

func testUndoRefusesUncertainOutcomes(t *testing.T) {
	t.Helper()
	partialMeta, err := (tool.Outcome{
		Style: "hashline-light", Version: 1, Status: tool.StatusWriteError,
		Commit: tool.CommitPartial, Reason: tool.ReasonRollbackFailed, Class: tool.ErrClassIO,
		Paths: []tool.PathState{{Path: "b.txt", State: tool.PathUnknown}},
	}).Meta(false)
	if err != nil {
		t.Fatal(err)
	}
	unknownMeta, err := (tool.Outcome{
		Style: "hashline-light", Version: 1, Status: tool.StatusIndeterminate,
		Commit: tool.CommitUnknown, Reason: tool.ReasonCommitUnknown, Class: tool.ErrClassIO,
		Paths: []tool.PathState{{Path: "b.txt", State: tool.PathUnknown}},
	}).Meta(false)
	if err != nil {
		t.Fatal(err)
	}
	for name, meta := range map[string]jsontext.Value{
		"partial":  partialMeta,
		"unknown":  unknownMeta,
		"untagged": nil,
	} {
		h, lr := newLoggedUndoHarness(t, nil)
		shaA, blobA := putPreBlob(t, h, "A\n")
		shaB := snapshot.Digest([]byte("B\n"))
		shaX, blobX := putPreBlob(t, h, "X\n")
		shaY := snapshot.Digest([]byte("Y\n"))
		h.write("a.txt", "B\n")
		h.write("b.txt", "Y\n")
		lr.reset()
		thread := h.start()
		appendErr := thread.Append(t.Context(),
			event.TurnStarted{TurnID: "t1"},
			event.ToolStarted{
				TurnID: "t1", CallID: "c1", Tool: "patch", Class: "edit", Args: jsontext.Value(`{}`),
				Files: []event.FileChange{{Path: "a.txt", PreSHA: shaA, PreBlob: blobA, PostSHA: shaB}},
			},
			event.ToolCompleted{CallID: "c1", OK: true, Output: "ok", Recovered: "none"},
			event.ToolStarted{
				TurnID: "t1", CallID: "c2", Tool: "patch", Class: "edit", Args: jsontext.Value(`{}`),
				Files: []event.FileChange{{Path: "b.txt", PreSHA: shaX, PreBlob: blobX, PostSHA: shaY}},
			},
			event.ToolCompleted{CallID: "c2", OK: false, Output: "failed", Recovered: "none", Meta: meta},
			event.TurnCompleted{TurnID: "t1", Status: "completed"},
		)
		if appendErr != nil {
			t.Fatalf("%s append: %v", name, appendErr)
		}
		for _, dry := range []bool{true, false} {
			if _, uerr := thread.UndoFiles(t.Context(), "t1", dry); !errors.Is(uerr, ErrUndoUncertainOutcome) {
				t.Fatalf("%s dry=%v err = %v, want ErrUndoUncertainOutcome", name, dry, uerr)
			}
		}
		if lr.count() != 0 {
			t.Fatalf("%s mutations = %d, want 0", name, lr.count())
		}
	}
}

func testUndoContinuousChainAndExplicitAbsence(t *testing.T) {
	t.Helper()
	h, lr := newLoggedUndoHarness(t, nil)
	h.write("a.txt", "A\n")
	h.model.push(
		calls(call{id: "p1", name: "patch", args: patchArgs("a.txt", [2]string{"A", "B"})}),
		calls(call{id: "p2", name: "patch", args: patchArgs("a.txt", [2]string{"B", "D"})}),
		calls(call{id: "p3", name: "patch", args: `{"changes":[{"path":"gone.txt","create":"ephemeral\n"}]}`}),
		calls(call{id: "p4", name: "patch", args: `{"changes":[{"path":"gone.txt","delete":true}]}`}),
		text("done"),
	)
	thread := h.start()
	h.submit(thread, "chain edits")
	h.waitIdle(thread)
	turnID := lastTurnID(t, thread)

	h.write("gone.txt", "surprise\n")
	lr.reset()
	for _, dry := range []bool{true, false} {
		if _, err := thread.UndoFiles(t.Context(), turnID, dry); !errors.Is(err, ErrUndoFileDrift) {
			t.Fatalf("recreated gone.txt dry=%v err = %v, want ErrUndoFileDrift", dry, err)
		}
	}
	if lr.count() != 0 {
		t.Fatalf("mutations on explicit-absence drift = %d, want 0", lr.count())
	}
	assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), "D\n")

	if err := os.Remove(filepath.Join(h.cwd, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	res, err := thread.UndoFiles(t.Context(), turnID, false)
	if err != nil || len(res.Files) != 1 || res.Files[0].Path != "a.txt" {
		t.Fatalf("UndoFiles after clearing drift = %+v, %v", res, err)
	}
	assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), "A\n")
}

func recoveryModeDriftHook(bPath string, armed *atomic.Bool) func(context.Context, runner.Runner, string, []byte, fs.FileMode) (bool, error) {
	return func(ctx context.Context, base runner.Runner, path string, data []byte, perm fs.FileMode) (bool, error) {
		if filepath.Base(path) != "a.txt" || !armed.CompareAndSwap(true, false) {
			return false, nil
		}
		if err := base.WriteFile(ctx, path, data, perm); err != nil {
			return true, err
		}
		if err := os.Chmod(bPath, 0o600); err != nil {
			return true, err
		}
		return true, nil
	}
}

func TestRecoverEditKeepsModeChangedBetweenRestores(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits require Unix")
	}
	t.Parallel()
	h, lr := newLoggedUndoHarness(t, nil)
	bPath := filepath.Join(h.cwd, "b.txt")
	var armed atomic.Bool
	lr.onWrite = recoveryModeDriftHook(bPath, &armed)
	h.model.push(text("recovered"))
	shaA, blobA := putPreBlob(t, h, "a-old\n")
	shaB, blobB := putPreBlob(t, h, "b-old\n")
	shaC, blobC := putPreBlob(t, h, "c-old\n")
	h.write("a.txt", "a-new\n")
	h.write("b.txt", "b-new\n")
	h.write("c.txt", "c-foreign\n")
	if err := os.Chmod(bPath, 0o755); err != nil { //nolint:gosec // executable fixture mode is the behavior under test
		t.Fatal(err)
	}
	seeded := append(openTurn("interrupted"),
		assistantCall("e1", "patch", `{}`),
	)
	seeded = append(seeded, approved("e1", "edit")...)
	seeded = append(seeded, event.ToolStarted{
		TurnID: "t", CallID: "e1", Tool: "patch", Class: "edit", Args: jsontext.Value(`{}`),
		Files: []event.FileChange{
			{Path: "a.txt", PreSHA: shaA, PreBlob: blobA, PostSHA: snapshot.Digest([]byte("a-new\n"))},
			{Path: "b.txt", PreSHA: shaB, PreMode: 0o755, PreModeKnown: true, PreBlob: blobB, PostSHA: snapshot.Digest([]byte("b-new\n"))},
			{Path: "c.txt", PreSHA: shaC, PreBlob: blobC, PostSHA: snapshot.Digest([]byte("c-new\n"))},
		},
	})
	h.seed(seeded...)
	armed.Store(true)
	_ = h.recoverSession()
	assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), "a-old\n")
	assertFileBytesAndMode(t, bPath, "b-old\n", 0o600)
	assertDiskContent(t, filepath.Join(h.cwd, "c.txt"), "c-foreign\n")
}

func TestRecoverEditVerifiesAllPreImagesBeforeMutation(t *testing.T) {
	t.Parallel()
	t.Run("corrupted-second-preimage-aborts-before-any-write", func(t *testing.T) {
		t.Parallel()
		testRecoverCorruptedSecondPreImage(t)
	})
	t.Run("valid-placeholder-missing-blob-digest-mismatch-and-genuine-creation", func(t *testing.T) {
		t.Parallel()
		testRecoverPreImageVariants(t)
	})
}

func testRecoverCorruptedSecondPreImage(t *testing.T) { //nolint:cyclop // corrupted preimage recovery requires ordered multi-file assertions
	t.Helper()
	h, lr := newLoggedUndoHarness(t, nil)
	sha1, blob1 := putPreBlob(t, h, "orig-one\n")
	sha2, blob2 := putPreBlob(t, h, "orig-two\n")
	sha3, blob3 := putPreBlob(t, h, "orig-three\n")
	post1 := "post-one\n"
	post2 := "post-two\n"
	post3 := "post-three\n"
	h.write("one.txt", post1)
	h.write("two.txt", post2)
	h.write("three.txt", "divergent-three\n")

	blobPath := filepath.Join(h.home, "blobs", sha2)
	corrupt := []byte("XXXX-two\n")
	if len(corrupt) != int(blob2.Bytes) {
		t.Fatal("corrupt length mismatch")
	}
	if err := os.WriteFile(blobPath, corrupt, 0o600); err != nil {
		t.Fatal(err)
	}
	lr.reset()

	var seeded []event.Event
	seeded = append(seeded, openTurn("interrupted")...)
	seeded = append(seeded, assistantCall("e1", "patch", `{}`))
	seeded = append(seeded, approved("e1", "edit")...)
	seeded = append(seeded, event.ToolStarted{
		TurnID: "t", CallID: "e1", Tool: "patch", Class: "edit", Args: jsontext.Value(`{}`),
		Files: []event.FileChange{
			{Path: "one.txt", PreSHA: sha1, PreBlob: blob1, PostSHA: snapshot.Digest([]byte(post1))},
			{Path: "two.txt", PreSHA: sha2, PreBlob: blob2, PostSHA: snapshot.Digest([]byte(post2))},
			{Path: "three.txt", PreSHA: sha3, PreBlob: blob3, PostSHA: snapshot.Digest([]byte(post3))},
		},
	})
	h.seed(seeded...)
	events := h.recoverSession()

	if lr.count() != 0 {
		t.Fatalf("recovery mutated files despite corrupt second pre-image: %d ops", lr.count())
	}
	assertDiskContent(t, filepath.Join(h.cwd, "one.txt"), post1)
	assertDiskContent(t, filepath.Join(h.cwd, "two.txt"), post2)
	assertDiskContent(t, filepath.Join(h.cwd, "three.txt"), "divergent-three\n")
	for _, rec := range events {
		if done, ok := rec.Event.(event.ToolCompleted); ok && done.CallID == "e1" {
			if done.OK || done.Recovered != recoveredStopped {
				t.Fatalf("unexpected successful settlement for e1: %+v", done)
			}
		}
		if tc, ok := rec.Event.(event.TurnCompleted); ok && tc.Status != "failed" {
			t.Fatalf("TurnCompleted = %+v, want failed", tc)
		}
	}
}

func testRecoverPreImageVariants(t *testing.T) { //nolint:cyclop,gocognit // preimage recovery variants share one corruption matrix
	t.Helper()
	t.Run("placeholder-and-creation-roundtrip", func(t *testing.T) {
		store, err := auth.Load(t.Context(), t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		const secretVal = "sk-live-secret-value-123456" //nolint:gosec // synthetic test-only secret
		if err = store.SetAPIKey("openai", secretVal); err != nil {
			t.Fatal(err)
		}
		h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) { h.cfg.Auth = store })
		h.model.push(text("recovered"))
		origSecret := "key=" + secretVal + "\n"
		preSHA := snapshot.Digest([]byte(origSecret))
		maskedRef, err := h.host.maskedBlob([]byte(origSecret))
		if err != nil {
			t.Fatal(err)
		}
		h.write("secret.env", "key=changed\n")
		h.write("created.txt", "born\n")
		h.write("diverged.txt", "external\n")
		_, divBlob := putPreBlob(t, h, "div-before\n")

		var seeded []event.Event
		seeded = append(seeded, openTurn("interrupted")...)
		seeded = append(seeded, assistantCall("e1", "patch", `{}`))
		seeded = append(seeded, approved("e1", "edit")...)
		seeded = append(seeded, event.ToolStarted{
			TurnID: "t", CallID: "e1", Tool: "patch", Class: "edit", Args: jsontext.Value(`{}`),
			Files: []event.FileChange{
				{Path: "secret.env", PreSHA: preSHA, PreBlob: maskedRef, PostSHA: snapshot.Digest([]byte("key=changed\n"))},
				{Path: "created.txt", PostSHA: snapshot.Digest([]byte("born\n"))},
				{Path: "diverged.txt", PreSHA: snapshot.Digest([]byte("div-before\n")), PreBlob: divBlob, PostSHA: snapshot.Digest([]byte("div-after\n"))},
			},
		})
		h.seed(seeded...)
		_ = h.recoverSession()
		assertDiskContent(t, filepath.Join(h.cwd, "secret.env"), origSecret)
		if _, statErr := os.Stat(filepath.Join(h.cwd, "created.txt")); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatalf("created.txt stat = %v, want ErrNotExist", statErr)
		}
	})

	for _, kind := range []string{"missing-blob-ref", "digest-mismatch"} {
		t.Run(kind, func(t *testing.T) {
			h, lr := newLoggedUndoHarness(t, nil)
			const sensitive = "TOP_SECRET_LINE_CONTENT"
			blobSHA, blobRef := putPreBlob(t, h, sensitive)
			fc := event.FileChange{
				Path:    "target.txt",
				PreSHA:  blobSHA,
				PreBlob: blobRef,
				PostSHA: snapshot.Digest([]byte("after\n")),
			}
			if kind == "missing-blob-ref" {
				fc.PreBlob = nil
			} else {
				fc.PreSHA = snapshot.Digest([]byte("different-expected-preimage"))
			}
			_, divBlob := putPreBlob(t, h, "div-before\n")
			h.write("target.txt", "after\n")
			h.write("div.txt", "external\n")
			lr.reset()

			var seeded []event.Event
			seeded = append(seeded, openTurn("interrupted")...)
			seeded = append(seeded, assistantCall("e1", "patch", `{}`))
			seeded = append(seeded, approved("e1", "edit")...)
			seeded = append(seeded, event.ToolStarted{
				TurnID: "t", CallID: "e1", Tool: "patch", Class: "edit", Args: jsontext.Value(`{}`),
				Files: []event.FileChange{
					fc,
					{Path: "div.txt", PreSHA: snapshot.Digest([]byte("div-before\n")), PreBlob: divBlob, PostSHA: snapshot.Digest([]byte("div-after\n"))},
				},
			})
			h.seed(seeded...)
			events := h.recoverSession()
			if lr.count() != 0 {
				t.Fatalf("%s mutated disk: %d ops", kind, lr.count())
			}
			for _, rec := range events {
				if tc, ok := rec.Event.(event.TurnCompleted); ok {
					if !strings.Contains(tc.Error, "target.txt") || strings.Contains(tc.Error, sensitive) {
						t.Fatalf("%s TurnCompleted error = %q", kind, tc.Error)
					}
				}
			}
		})
	}
}

func TestUndoFilesUsesFirstRemovalModeAcrossRecreation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits require Unix")
	}
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	shaBefore, beforeBlob := putPreBlob(t, h, "before\n")
	shaEdited, editedBlob := putPreBlob(t, h, "edited\n")
	shaRecreated, recreatedBlob := putPreBlob(t, h, "recreated\n")
	thread := h.start()
	err := thread.Append(t.Context(),
		event.TurnStarted{TurnID: "undo-mode"},
		event.ToolStarted{
			TurnID: "undo-mode", CallID: "mode-chain", Tool: "patch", Class: "edit", Args: jsontext.Value(`{}`),
			Files: []event.FileChange{
				{Path: "run.sh", PreSHA: shaBefore, PreMode: 0o755, PreModeKnown: true, PreBlob: beforeBlob, PostSHA: shaEdited},
				{Path: "run.sh", PreSHA: shaEdited, PreMode: 0o400, PreModeKnown: true, PreBlob: editedBlob},
				{Path: "run.sh", PreBlob: recreatedBlob, PostSHA: shaRecreated},
				{Path: "run.sh", PreSHA: shaRecreated, PreMode: 0o644, PreModeKnown: true, PreBlob: recreatedBlob},
			},
		},
		event.ToolCompleted{CallID: "mode-chain", OK: true, Output: "ok", Recovered: "none"},
		event.TurnCompleted{TurnID: "undo-mode", Status: "completed"},
	)
	if err != nil {
		t.Fatal(err)
	}
	dry, err := thread.UndoFiles(t.Context(), "", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := thread.UndoFiles(t.Context(), dry.TurnID, false); err != nil {
		t.Fatal(err)
	}
	assertFileBytesAndMode(t, filepath.Join(h.cwd, "run.sh"), "before\n", 0o400)
}

func permissionDriftWriteHook(armed *atomic.Bool, writeErr error) func(context.Context, runner.Runner, string, []byte, fs.FileMode) (bool, error) {
	return func(ctx context.Context, base runner.Runner, path string, data []byte, perm fs.FileMode) (bool, error) {
		if filepath.Base(path) != "drifted.sh" || !armed.CompareAndSwap(true, false) {
			return false, nil
		}
		if err := base.WriteFile(ctx, path, data, perm); err != nil {
			return true, err
		}
		if err := os.Chmod(path, 0o640); err != nil { //nolint:gosec // the fixture requires permission-only drift outside the owner-private modes
			return true, err
		}
		return true, writeErr
	}
}

func TestUndoCleanupTreatsPermissionOnlyDriftAsUnrelatedEdit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits require Unix")
	}
	t.Parallel()
	writeErr := errors.New("injected undo write failure")
	var armed atomic.Bool
	h, _ := newLoggedUndoHarness(t, func(lr *loggedRunner) {
		lr.onWrite = permissionDriftWriteHook(&armed, writeErr)
	})
	shaBefore, beforeBlob := putPreBlob(t, h, "before\n")
	shaAfter := snapshot.Digest([]byte("after\n"))
	livePath := filepath.Join(h.cwd, "drifted.sh")
	if err := os.WriteFile(livePath, []byte("after\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(livePath, 0o600); err != nil {
		t.Fatal(err)
	}
	thread := h.start()
	err := thread.Append(t.Context(),
		event.TurnStarted{TurnID: "undo-permission-drift"},
		event.ToolStarted{
			TurnID: "undo-permission-drift", CallID: "permission-chain", Tool: "patch", Class: "edit", Args: jsontext.Value(`{}`),
			Files: []event.FileChange{{Path: "drifted.sh", PreSHA: shaBefore, PreMode: 0o600, PreModeKnown: true, PreBlob: beforeBlob, PostSHA: shaAfter}},
		},
		event.ToolCompleted{CallID: "permission-chain", OK: true, Output: "ok", Recovered: "none"},
		event.TurnCompleted{TurnID: "undo-permission-drift", Status: "completed"},
	)
	if err != nil {
		t.Fatal(err)
	}
	armed.Store(true)
	dry, err := thread.UndoFiles(t.Context(), "", true)
	if err != nil {
		t.Fatal(err)
	}
	_, err = thread.UndoFiles(t.Context(), dry.TurnID, false)
	if !errors.Is(err, writeErr) || !strings.Contains(err.Error(), "unresolved path drifted.sh") {
		t.Fatalf("UndoFiles err = %v, want write failure and unresolved permission drift", err)
	}
	assertFileBytesAndMode(t, livePath, "before\n", 0o640)
}

func TestUndoFilesAndRecoveryPreserveFileModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits require Unix")
	}
	t.Parallel()
	t.Run("deleted-0755-0600-and-legacy-default-mode-across-reopen", func(t *testing.T) {
		t.Parallel()
		testUndoDeletedFileModesAndLegacyFallback(t)
	})
	t.Run("stat-error-on-second-file-aborts-preview-and-apply", func(t *testing.T) {
		t.Parallel()
		testUndoStatErrorAbortsBeforeMutation(t)
	})
	t.Run("restart-recovery-restores-missing-executable-mode", func(t *testing.T) {
		t.Parallel()
		testRecoverRestoresMissingExecutableMode(t)
	})
}

func testUndoDeletedFileModesAndLegacyFallback(t *testing.T) { //nolint:cyclop // mode restoration regression requires ordered fixture and legacy assertions
	t.Helper()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	execPath := filepath.Join(h.cwd, "run.sh")
	privPath := filepath.Join(h.cwd, "secret.key")
	keepPath := filepath.Join(h.cwd, "keep.sh")
	if err := os.WriteFile(execPath, []byte("#!/bin/sh\necho hi\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(execPath, 0o755); err != nil { //nolint:gosec // executable fixture mode is the behavior under test
		t.Fatal(err)
	}
	if err := os.WriteFile(privPath, []byte("private\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(privPath, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keepPath, []byte("old\n"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(keepPath, 0o750); err != nil { //nolint:gosec // executable fixture mode is the behavior under test
		t.Fatal(err)
	}
	h.model.push(
		calls(call{id: "p1", name: "patch", args: `{"changes":[{"path":"run.sh","delete":true},{"path":"secret.key","delete":true}]}`}),
		calls(call{id: "p2", name: "patch", args: patchArgs("keep.sh", [2]string{"old", "new"})}),
		text("done"),
	)
	thread := h.start()
	h.submit(thread, "delete scripts and edit keep")
	h.waitIdle(thread)
	if err := os.Chmod(keepPath, 0o700); err != nil { //nolint:gosec // executable fixture mode is the behavior under test
		t.Fatal(err)
	}

	legacySHA, legacyBlob := putPreBlob(t, h, "legacy-body\n")
	err := thread.Append(t.Context(),
		event.TurnStarted{TurnID: "t-legacy"},
		event.ToolStarted{
			TurnID: "t-legacy", CallID: "c-leg", Tool: "patch", Class: "edit", Args: jsontext.Value(`{}`),
			Files: []event.FileChange{
				{Path: "run.sh", PreSHA: snapshot.Digest([]byte("#!/bin/sh\necho hi\n")), PreMode: 0o755, PreModeKnown: true, PreBlob: mustPutBlob(t, h, "#!/bin/sh\necho hi\n")},
				{Path: "secret.key", PreSHA: snapshot.Digest([]byte("private\n")), PreMode: 0o600, PreModeKnown: true, PreBlob: mustPutBlob(t, h, "private\n")},
				{Path: "legacy.txt", PreSHA: legacySHA, PreBlob: legacyBlob},
				{Path: "keep.sh", PreSHA: snapshot.Digest([]byte("old\n")), PreMode: 0o750, PreModeKnown: true, PreBlob: mustPutBlob(t, h, "old\n"), PostSHA: snapshot.Digest([]byte("new\n"))},
			},
		},
		event.ToolCompleted{CallID: "c-leg", OK: true, Output: "ok", Recovered: "none"},
		event.TurnCompleted{TurnID: "t-legacy", Status: "completed"},
	)
	if err != nil {
		t.Fatal(err)
	}
	id := thread.ID()
	closeThread(t, thread)

	reopenedHost := h.newHost()
	defer func() { _ = reopenedHost.Close() }()
	resumed := resumeOrFail(t, reopenedHost, id)
	defer closeThread(t, resumed)

	dry, err := resumed.UndoFiles(t.Context(), "", true)
	if err != nil || len(dry.Files) != 4 {
		t.Fatalf("dry-run = %+v, %v", dry, err)
	}
	defaultByPath := make(map[string]bool, len(dry.Files))
	for _, entry := range dry.Files {
		defaultByPath[entry.Path] = entry.DefaultMode
	}
	if defaultByPath["run.sh"] || defaultByPath["secret.key"] || defaultByPath["keep.sh"] || !defaultByPath["legacy.txt"] {
		t.Fatalf("defaultMode flags = %+v", dry.Files)
	}

	if _, err = resumed.UndoFiles(t.Context(), dry.TurnID, false); err != nil {
		t.Fatalf("apply UndoFiles: %v", err)
	}
	assertFileBytesAndMode(t, execPath, "#!/bin/sh\necho hi\n", 0o755)
	assertFileBytesAndMode(t, privPath, "private\n", 0o600)
	assertFileBytesAndMode(t, filepath.Join(h.cwd, "legacy.txt"), "legacy-body\n", 0o644)
	assertFileBytesAndMode(t, keepPath, "old\n", 0o700)
}

func mustPutBlob(t *testing.T, h *harness, content string) *event.BlobRef {
	t.Helper()
	_, ref := putPreBlob(t, h, content)
	return ref
}

func assertFileBytesAndMode(t *testing.T, path, want string, wantMode fs.FileMode) {
	t.Helper()
	assertDiskContent(t, path, want)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if got := info.Mode().Perm(); got != wantMode {
		t.Fatalf("%s mode = %04o, want %04o", path, got, wantMode)
	}
}

func testUndoStatErrorAbortsBeforeMutation(t *testing.T) {
	t.Helper()
	var failSecondStat atomic.Bool
	injected := errors.New("injected stat failure")
	h, lr := newLoggedUndoHarness(t, func(lr *loggedRunner) {
		lr.onStat = func(path string) error {
			if failSecondStat.Load() && filepath.Base(path) == "b.txt" {
				return injected
			}
			return nil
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
	turnID := lastTurnID(t, thread)

	failSecondStat.Store(true)
	lr.reset()
	for _, dry := range []bool{true, false} {
		_, err := thread.UndoFiles(t.Context(), turnID, dry)
		if !errors.Is(err, injected) {
			t.Fatalf("dry=%v err = %v, want %v", dry, err, injected)
		}
	}
	if lr.count() != 0 {
		t.Fatalf("mutations after Stat error = %d, want 0", lr.count())
	}
	assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), "after-a\n")
	assertDiskContent(t, filepath.Join(h.cwd, "b.txt"), "after-b\n")
}

func testRecoverRestoresMissingExecutableMode(t *testing.T) {
	t.Helper()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	h.model.push(text("recovered"))
	scriptBody := "#!/bin/sh\nexit 0\n"
	scriptSHA, scriptBlob := putPreBlob(t, h, scriptBody)
	otherSHA, otherBlob := putPreBlob(t, h, "keep\n")
	h.write("other.txt", "keep\n")

	var seeded []event.Event
	seeded = append(seeded, openTurn("interrupted")...)
	seeded = append(seeded, assistantCall("e1", "patch", `{}`))
	seeded = append(seeded, approved("e1", "edit")...)
	seeded = append(seeded, event.ToolStarted{
		TurnID: "t", CallID: "e1", Tool: "patch", Class: "edit", Args: jsontext.Value(`{}`),
		Files: []event.FileChange{
			{Path: "tool.sh", PreSHA: scriptSHA, PreMode: 0o755, PreModeKnown: true, PreBlob: scriptBlob},
			{Path: "other.txt", PreSHA: otherSHA, PreMode: 0o644, PreModeKnown: true, PreBlob: otherBlob, PostSHA: snapshot.Digest([]byte("changed\n"))},
		},
	})
	h.seed(seeded...)
	_ = h.recoverSession()
	assertFileBytesAndMode(t, filepath.Join(h.cwd, "tool.sh"), scriptBody, 0o755)
}

func TestUndoFilesReconcilesLateWriteAndRemoveFailures(t *testing.T) {
	t.Parallel()
	t.Run("post-write-sync-error-restores-both-files-and-modes", func(t *testing.T) {
		t.Parallel()
		testUndoLateWriteSyncFailureRollsBackBoth(t)
	})
	t.Run("concurrent-replacement-preserved-and-rollback-error-joined", func(t *testing.T) {
		t.Parallel()
		testUndoConcurrentReplacementPreservedOnLateFailure(t)
	})
	t.Run("post-remove-error-restores-removed-file", func(t *testing.T) {
		t.Parallel()
		testUndoLateRemoveFailureRestoresFile(t)
	})
}

func testUndoLateWriteSyncFailureRollsBackBoth(t *testing.T) {
	t.Helper()
	var armed atomic.Bool
	syncErr := errors.New("injected post-write sync error")
	h, _ := newLoggedUndoHarness(t, func(lr *loggedRunner) {
		lr.onWrite = func(ctx context.Context, base runner.Runner, path string, data []byte, perm fs.FileMode) (bool, error) {
			if armed.Load() && filepath.Base(path) == "b.txt" {
				armed.Store(false)
				if err := base.WriteFile(ctx, path, data, perm); err != nil {
					return true, err
				}
				return true, syncErr
			}
			return false, nil
		}
	})
	aPath := filepath.Join(h.cwd, "a.txt")
	bPath := filepath.Join(h.cwd, "b.txt")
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
	if runtime.GOOS != "windows" {
		_ = os.Chmod(aPath, 0o750) //nolint:gosec // executable fixture mode is the behavior under test
		_ = os.Chmod(bPath, 0o600)
	}
	turnID := lastTurnID(t, thread)

	armed.Store(true)
	_, err := thread.UndoFiles(t.Context(), turnID, false)
	if !errors.Is(err, syncErr) {
		t.Fatalf("UndoFiles err = %v, want %v", err, syncErr)
	}
	if runtime.GOOS != "windows" {
		assertFileBytesAndMode(t, aPath, "after-a\n", 0o750)
		assertFileBytesAndMode(t, bPath, "after-b\n", 0o600)
	} else {
		assertDiskContent(t, aPath, "after-a\n")
		assertDiskContent(t, bPath, "after-b\n")
	}
}

func testUndoConcurrentReplacementPreservedOnLateFailure(t *testing.T) {
	t.Helper()
	var active atomic.Bool
	var aWrites atomic.Int32
	writeErr := errors.New("injected c.txt write failure")
	rbErr := errors.New("injected a.txt rollback failure")
	h, _ := newLoggedUndoHarness(t, func(lr *loggedRunner) {
		lr.onWrite = func(ctx context.Context, base runner.Runner, path string, data []byte, perm fs.FileMode) (bool, error) {
			if !active.Load() {
				return false, nil
			}
			switch filepath.Base(path) {
			case "a.txt":
				if aWrites.Add(1) >= 2 {
					return true, rbErr
				}
			case "c.txt":
				_ = base.WriteFile(ctx, path, []byte("concurrent-replacement\n"), perm)
				return true, writeErr
			}
			return false, nil
		}
	})
	h.write("a.txt", "before-a\n")
	h.write("b.txt", "before-b\n")
	h.write("c.txt", "before-c\n")
	h.model.push(
		calls(call{id: "p1", name: "patch", args: patchArgs("a.txt", [2]string{"before-a", "after-a"})}),
		calls(call{id: "p2", name: "patch", args: patchArgs("b.txt", [2]string{"before-b", "after-b"})}),
		calls(call{id: "p3", name: "patch", args: patchArgs("c.txt", [2]string{"before-c", "after-c"})}),
		text("done"),
	)
	thread := h.start()
	h.submit(thread, "edit three")
	h.waitIdle(thread)
	turnID := lastTurnID(t, thread)

	active.Store(true)
	_, err := thread.UndoFiles(t.Context(), turnID, false)
	if !errors.Is(err, writeErr) || !errors.Is(err, rbErr) {
		t.Fatalf("UndoFiles err = %v, want joined writeErr and rbErr", err)
	}
	if !strings.Contains(err.Error(), "unresolved path c.txt") {
		t.Fatalf("UndoFiles err = %v, want unresolved path c.txt", err)
	}
	assertDiskContent(t, filepath.Join(h.cwd, "c.txt"), "concurrent-replacement\n")
	assertDiskContent(t, filepath.Join(h.cwd, "b.txt"), "after-b\n")
}

func testUndoLateRemoveFailureRestoresFile(t *testing.T) {
	t.Helper()
	var armed atomic.Bool
	remErr := errors.New("injected post-remove sync error")
	h, _ := newLoggedUndoHarness(t, func(lr *loggedRunner) {
		lr.onRem = func(ctx context.Context, base runner.Runner, path string) (bool, error) {
			if armed.Load() && filepath.Base(path) == "created.sh" {
				armed.Store(false)
				if err := base.Remove(ctx, path); err != nil {
					return true, err
				}
				return true, remErr
			}
			return false, nil
		}
	})
	h.model.push(
		calls(call{id: "p1", name: "patch", args: `{"changes":[{"path":"created.sh","create":"#!/bin/sh\necho ok\n"}]}`}),
		text("done"),
	)
	thread := h.start()
	h.submit(thread, "create script")
	h.waitIdle(thread)
	createdPath := filepath.Join(h.cwd, "created.sh")
	if runtime.GOOS != "windows" {
		_ = os.Chmod(createdPath, 0o755) //nolint:gosec // executable fixture mode is the behavior under test
	}
	turnID := lastTurnID(t, thread)

	armed.Store(true)
	_, err := thread.UndoFiles(t.Context(), turnID, false)
	if !errors.Is(err, remErr) {
		t.Fatalf("UndoFiles err = %v, want %v", err, remErr)
	}
	if runtime.GOOS != "windows" {
		assertFileBytesAndMode(t, createdPath, "#!/bin/sh\necho ok\n", 0o755)
	} else {
		assertDiskContent(t, createdPath, "#!/bin/sh\necho ok\n")
	}
}
