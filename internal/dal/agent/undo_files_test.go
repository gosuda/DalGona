package agent

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/journal"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool/snapshot"
)

func TestUndoFilesRestoresPurePatchTurnAndSupportsDryRun(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	origA := "alpha one\n"
	origB := "beta one\n"
	h.write("a.txt", origA)
	h.write("b.txt", origB)
	h.model.push(
		calls(call{id: "p1", name: "patch", args: patchArgs("a.txt", [2]string{"alpha one", "alpha two"})}),
		calls(call{id: "p2", name: "patch", args: patchArgs("b.txt", [2]string{"beta one", "beta two"})}),
		text("patched both"),
	)
	thread := h.start()
	h.submit(thread, "update a and b")
	h.waitIdle(thread)

	dry, err := thread.PreviewUndoFiles(t.Context())
	if err != nil {
		t.Fatalf("dry-run UndoFiles: %v", err)
	}
	if len(dry.Files) != 2 || dry.TurnID == "" {
		t.Fatalf("dry-run result = %+v", dry)
	}
	assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), "alpha two\n")

	res, err := thread.UndoFiles(t.Context(), dry.TurnID)
	if err != nil {
		t.Fatalf("UndoFiles: %v", err)
	}
	if len(res.Files) != 2 || res.Files[0].RestoredSHA != snapshot.Digest([]byte(origA)) {
		t.Fatalf("UndoFiles result = %+v", res)
	}
	assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), origA)
	assertDiskContent(t, filepath.Join(h.cwd, "b.txt"), origB)
}

func assertDiskContent(t *testing.T, path, want string) {
	t.Helper()
	if got := mustReadDisk(t, path); got != want {
		t.Fatalf("%s = %q, want %q", path, got, want)
	}
}

func TestUndoFilesNegativeControl4RefusesDriftedFileAtomically(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	h.write("a.txt", "before-a\n")
	h.write("b.txt", "before-b\n")
	h.model.push(
		calls(call{id: "p1", name: "patch", args: patchArgs("a.txt", [2]string{"before-a", "after-a"})}),
		calls(call{id: "p2", name: "patch", args: patchArgs("b.txt", [2]string{"before-b", "after-b"})}),
		text("edited both"),
	)
	thread := h.start()
	h.submit(thread, "edit a and b")
	h.waitIdle(thread)

	h.write("b.txt", "externally drifted\n")

	_, err := thread.UndoFiles(t.Context(), latestUndoTurn(t, thread))
	if !errors.Is(err, ErrUndoFileDrift) {
		t.Fatalf("UndoFiles err = %v, want ErrUndoFileDrift", err)
	}
	if got := mustReadDisk(t, filepath.Join(h.cwd, "a.txt")); got != "after-a\n" {
		t.Fatalf("a.txt was partially written on drift refusal: %q", got)
	}
	if got := mustReadDisk(t, filepath.Join(h.cwd, "b.txt")); got != "externally drifted\n" {
		t.Fatalf("b.txt changed on drift refusal: %q", got)
	}
}

func TestUndoFilesNegativeControl4RefusesWhenExecRan(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	h.write("a.txt", "before-a\n")
	h.model.push(
		calls(call{id: "p1", name: "patch", args: patchArgs("a.txt", [2]string{"before-a", "after-a"})}),
		calls(call{id: "e1", name: "exec", args: `{"command":"echo side-effect > side.txt"}`}),
		text("done"),
	)
	thread := h.start()
	h.submit(thread, "patch and run exec")
	h.waitIdle(thread)

	_, err := thread.UndoFiles(t.Context(), latestUndoTurn(t, thread))
	if !errors.Is(err, ErrUndoExecRan) {
		t.Fatalf("UndoFiles err = %v, want ErrUndoExecRan", err)
	}
	if got := mustReadDisk(t, filepath.Join(h.cwd, "a.txt")); got != "after-a\n" {
		t.Fatalf("a.txt was restored despite exec: %q", got)
	}
}

func TestUndoFilesRestoresDeletedExecutableMode(t *testing.T) {
	skipWithoutUnixModes(t)
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	const script = "#!/bin/sh\nexit 0\n"
	path := h.writeMode("script.sh", script, 0o755)
	h.model.push(
		calls(call{id: "p1", name: "patch", args: `{"changes":[{"path":"script.sh","delete":true}]}`}),
		text("deleted"),
	)
	thread := h.start()
	h.submit(thread, "delete script")
	h.waitIdle(thread)

	preview, err := thread.PreviewUndoFiles(t.Context())
	if err != nil {
		t.Fatalf("UndoFiles preview: %v", err)
	}
	if len(preview.Files) != 1 || preview.Files[0].Mode != "0755" || preview.Files[0].RestoredMode != "0755" || preview.Files[0].ModeFallback {
		t.Fatalf("preview mode = %+v, want 0755 without fallback", preview.Files)
	}
	if _, applyErr := thread.UndoFiles(t.Context(), preview.TurnID); applyErr != nil {
		t.Fatalf("UndoFiles: %v", applyErr)
	}
	requireDiskFile(t, path, script, 0o755)
}

func previewUndoTurn(t *testing.T, thread *Thread) string {
	t.Helper()
	preview, err := thread.PreviewUndoFiles(t.Context())
	if err != nil || preview.TurnID == "" {
		t.Fatalf("preview = %+v, err = %v, want a turn ID", preview, err)
	}
	return preview.TurnID
}

const (
	undoMaskPattern  = `secret-[a-z0-9]{8}`
	undoConfigBefore = "token=secret-abcd1234\nline=old\n"
	undoConfigAfter  = "token=secret-abcd1234\nline=new\n"
)

func maskedUndoEdit(t *testing.T, home string) (*harness, *Thread) {
	t.Helper()
	store, err := auth.NewWithPatterns(t.Context(), home, []string{undoMaskPattern})
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) { h.cfg.Auth = store })
	h.write("cfg.txt", undoConfigBefore)
	h.model.push(
		calls(call{id: "p1", name: "patch", args: patchArgs("cfg.txt", [2]string{"line=old", "line=new"})}),
		text("updated"),
	)
	thread := h.start()
	h.submit(thread, "edit secret file")
	h.waitIdle(thread)
	assertDiskContent(t, filepath.Join(h.cwd, "cfg.txt"), undoConfigAfter)
	return h, thread
}

func TestUndoFilesRestoresAvailableMaskedPreBlob(t *testing.T) {
	t.Parallel()
	h, thread := maskedUndoEdit(t, t.TempDir())
	turnID := previewUndoTurn(t, thread)
	if _, err := thread.UndoFiles(t.Context(), turnID); err != nil {
		t.Fatalf("UndoFiles: %v", err)
	}
	assertDiskContent(t, filepath.Join(h.cwd, "cfg.txt"), undoConfigBefore)
}

func TestUndoFilesFailsClosedWhenMaskedPreBlobMappingIsMissing(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	h, thread := maskedUndoEdit(t, home)
	turnID := previewUndoTurn(t, thread)
	if err := os.Remove(filepath.Join(home, "secrets.json")); err != nil {
		t.Fatalf("remove secrets.json: %v", err)
	}
	reloaded, err := auth.NewWithPatterns(t.Context(), home, []string{undoMaskPattern})
	if err != nil {
		t.Fatal(err)
	}
	h.host.cfg.Auth = reloaded

	if _, err = thread.UndoFiles(t.Context(), turnID); !errors.Is(err, ErrUndoMissingPreImage) {
		t.Fatalf("UndoFiles err = %v, want ErrUndoMissingPreImage", err)
	}
	assertDiskContent(t, filepath.Join(h.cwd, "cfg.txt"), undoConfigAfter)
}

func maskedUndoChange(t *testing.T, thread *Thread) event.FileChange {
	t.Helper()
	records, _, err := thread.Records()
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range event.ActivePath(records) {
		start, ok := item.Event.(event.ToolStarted)
		if !ok || start.CallID != "p1" || len(start.Files) != 1 {
			continue
		}
		change := start.Files[0]
		if change.PreBlob == nil || change.PreBlob.Blob == change.PreSHA {
			t.Fatal("expected a masked pre-image")
		}
		return change
	}
	t.Fatal("missing config edit")
	return event.FileChange{}
}

func TestUndoFilesRefusesMaskedPreBlobWithWrongOriginalDigest(t *testing.T) {
	t.Parallel()
	h, thread := maskedUndoEdit(t, t.TempDir())
	previewUndoTurn(t, thread)
	change := maskedUndoChange(t, thread)
	closeThread(t, thread)
	change.PreSHA = snapshot.Digest([]byte("token=secret-dcba4321\nline=old\n"))
	h.write("a.txt", "after\n")
	resumed := h.seedCompletedEdit(h.fileChange("a.txt", "before\n", "after\n"), change)
	turn := editedTurn{h: h, thread: resumed}
	turn.requireRefused(t, ErrUndoMissingPreImage, map[string]string{"a.txt": "after\n", "cfg.txt": undoConfigAfter})
}

func TestUndoFilesSkipsCreateThenDeleteNoopInSameTurn(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	origA := "alpha one\n"
	h.write("a.txt", origA)
	h.model.push(
		calls(call{id: "p1", name: "patch", args: patchArgs("a.txt", [2]string{"alpha one", "alpha two"})}),
		calls(call{id: "p2", name: "patch", args: `{"changes":[{"path":"scratch.txt","create":"temp\n"}]}`}),
		calls(call{id: "p3", name: "patch", args: `{"changes":[{"path":"scratch.txt","delete":true}]}`}),
		text("done"),
	)
	thread := h.start()
	h.submit(thread, "edit a and create then delete scratch")
	h.waitIdle(thread)

	res, err := thread.UndoFiles(t.Context(), previewUndoTurn(t, thread))
	if err != nil {
		t.Fatalf("UndoFiles: %v", err)
	}
	if len(res.Files) != 1 || res.Files[0].Path != "a.txt" {
		t.Fatalf("UndoFiles result = %+v, want only a.txt", res)
	}
	assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), origA)
	if _, statErr := os.Stat(filepath.Join(h.cwd, "scratch.txt")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("scratch.txt stat = %v, want ErrNotExist", statErr)
	}
}

func TestUndoFilesReturnsNothingWhenOnlyCreateThenDelete(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	h.model.push(
		calls(call{id: "p1", name: "patch", args: `{"changes":[{"path":"scratch.txt","create":"temp\n"}]}`}),
		calls(call{id: "p2", name: "patch", args: `{"changes":[{"path":"scratch.txt","delete":true}]}`}),
		text("done"),
	)
	thread := h.start()
	h.submit(thread, "create then delete scratch")
	h.waitIdle(thread)

	if _, err := thread.UndoFiles(t.Context(), latestUndoTurn(t, thread)); !errors.Is(err, ErrUndoNothing) {
		t.Fatalf("UndoFiles err = %v, want ErrUndoNothing", err)
	}
}

func mustReadDisk(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

func latestUndoTurn(t *testing.T, thread *Thread) string {
	t.Helper()
	records, _, err := thread.Records()
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range slices.Backward(event.ActivePath(records)) {
		if done, ok := item.Event.(event.TurnCompleted); ok {
			return done.TurnID
		}
	}
	t.Fatal("no completed turn on the active path")
	return ""
}

type interceptUndoRunner struct {
	runner.Runner
	onWrite     func(path string, data []byte, perm fs.FileMode) error
	onRemove    func(path string) error
	onStat      func(path string) error
	afterWrite  func(path string) error
	afterRemove func(path string) error
}

func (r interceptUndoRunner) WriteFile(ctx context.Context, path string, data []byte, perm fs.FileMode) error {
	if r.onWrite != nil {
		if err := r.onWrite(path, data, perm); err != nil {
			return err
		}
	}
	if err := r.Runner.WriteFile(ctx, path, data, perm); err != nil {
		return err
	}
	if r.afterWrite != nil {
		return r.afterWrite(path)
	}
	return nil
}

func (r interceptUndoRunner) Remove(ctx context.Context, path string) error {
	if r.onRemove != nil {
		if err := r.onRemove(path); err != nil {
			return err
		}
	}
	if err := r.Runner.Remove(ctx, path); err != nil {
		return err
	}
	if r.afterRemove != nil {
		return r.afterRemove(path)
	}
	return nil
}

func (r interceptUndoRunner) Stat(ctx context.Context, path string) (runner.FileInfo, error) {
	if r.onStat != nil {
		if err := r.onStat(path); err != nil {
			return runner.FileInfo{}, err
		}
	}
	return r.Runner.Stat(ctx, path)
}

func (interceptUndoRunner) LinkFile(_ context.Context, oldpath, newpath string) error {
	return os.Link(oldpath, newpath)
}

func newBlockingUndoHarness(t *testing.T, hookActive *bool, applying, release chan struct{}) *harness {
	t.Helper()
	return newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.cfg.Runner = func(ctx context.Context, id, name string) (runner.Runner, error) {
			base, err := h.runner(ctx, id, name)
			if err != nil {
				return nil, err
			}
			return interceptUndoRunner{
				Runner: base,
				onWrite: func(string, []byte, fs.FileMode) error {
					return waitBlockingUndoWrite(*hookActive, applying, release)
				},
			}, nil
		}
	})
}

func waitBlockingUndoWrite(active bool, applying, release chan struct{}) error {
	if !active {
		return nil
	}
	close(applying)
	select {
	case <-release:
		return nil
	case <-time.After(5 * time.Second):
		return errors.New("timed out waiting for release")
	}
}

func TestUndoFilesBlocksConcurrentSubmitDuringApply(t *testing.T) {
	t.Parallel()
	applying := make(chan struct{})
	release := make(chan struct{})
	hookActive := false
	h := newBlockingUndoHarness(t, &hookActive, applying, release)
	h.write("a.txt", "before\n")
	h.model.push(
		calls(call{id: "p1", name: "patch", args: patchArgs("a.txt", [2]string{"before", "after"})}),
		text("patched"),
		text("after undo"),
	)
	thread := h.start()
	h.submit(thread, "update a")
	h.waitIdle(thread)

	turnID := previewUndoTurn(t, thread)
	hookActive = true
	undoErr := undoInBackground(t.Context(), thread, turnID)
	select {
	case <-applying:
	case <-time.After(5 * time.Second):
		t.Fatal("UndoFiles did not enter apply phase")
	}
	err := thread.Submit(t.Context(), Input{Kind: InputPrompt, Text: "concurrent"})
	close(release)
	if err == nil || !strings.Contains(err.Error(), "running") {
		t.Fatalf("concurrent Submit during UndoFiles err = %v, want running refusal", err)
	}
	if uerr := awaitUndoResult(t, undoErr); uerr != nil {
		t.Fatalf("UndoFiles: %v", uerr)
	}
	hookActive = false
	assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), "before\n")
	h.submit(thread, "follow up")
	h.waitIdle(thread)
}

func TestUndoFilesPartialFailureRollsBackModifiedAndRemovedFiles(t *testing.T) {
	t.Parallel()
	failWrite := false
	h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.cfg.Runner = func(ctx context.Context, id, name string) (runner.Runner, error) {
			base, err := h.runner(ctx, id, name)
			if err != nil {
				return nil, err
			}
			return interceptUndoRunner{
				Runner: base,
				onWrite: func(path string, _ []byte, _ fs.FileMode) error {
					if failWrite && filepath.Base(path) == "c.txt" {
						return errors.New("injected write error")
					}
					return nil
				},
			}, nil
		}
	})
	h.write("a.txt", "before-a\n")
	h.write("c.txt", "before-c\n")
	h.model.push(
		calls(call{id: "p1", name: "patch", args: patchArgs("a.txt", [2]string{"before-a", "after-a"})}),
		calls(call{id: "p2", name: "patch", args: `{"changes":[{"path":"b.txt","create":"created-b\n"}]}`}),
		calls(call{id: "p3", name: "patch", args: patchArgs("c.txt", [2]string{"before-c", "after-c"})}),
		text("done"),
	)
	thread := h.start()
	h.submit(thread, "edit a create b edit c")
	h.waitIdle(thread)

	turnID := previewUndoTurn(t, thread)
	failWrite = true
	_, err := thread.UndoFiles(t.Context(), turnID)
	if err == nil {
		t.Fatal("UndoFiles succeeded despite injected write failure")
	}
	assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), "after-a\n")
	assertDiskContent(t, filepath.Join(h.cwd, "b.txt"), "created-b\n")
	assertDiskContent(t, filepath.Join(h.cwd, "c.txt"), "after-c\n")
}

func TestUndoFilesRefusesDamagedThreadWithValidEditPrefix(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	h.write("a.txt", "before-a\n")
	h.model.push(
		calls(call{id: "p1", name: "patch", args: patchArgs("a.txt", [2]string{"before-a", "after-a"})}),
		text("patched"),
	)
	thread := h.start()
	h.submit(thread, "edit a")
	h.waitIdle(thread)
	id := thread.ID()
	closeThread(t, thread)

	if _, err := h.journal.Append(t.Context(), id, []byte(`{"type":"user.message"}`)); err != nil {
		t.Fatalf("append undecodable event: %v", err)
	}
	resumed := resumeOrFail(t, h.host, id)
	defer closeThread(t, resumed)

	requireDamaged := func(step string, err error) {
		t.Helper()
		if !errors.Is(err, ErrDamaged) {
			t.Fatalf("%s UndoFiles err = %v, want ErrDamaged", step, err)
		}
		if _, damaged := errors.AsType[*journal.DamageError](err); !damaged {
			t.Fatalf("%s UndoFiles err = %v, want wrapped *journal.DamageError", step, err)
		}
	}
	_, err := resumed.PreviewUndoFiles(t.Context())
	requireDamaged("preview", err)
	_, err = resumed.UndoFiles(t.Context(), "turn")
	requireDamaged("apply", err)
	assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), "after-a\n")
}

type undoDisk struct {
	a       string
	b       string
	c       string
	created string
}

type undoCounter struct {
	active    bool
	mutations []string
}

type stagedUndo struct {
	h       *harness
	thread  *Thread
	counter undoCounter
	first   string
	second  string
	files   undoDisk
}

func (u *undoCounter) note(path string) error {
	if u.active {
		u.mutations = append(u.mutations, path)
	}
	return nil
}

func newCountingUndoHarness(t *testing.T, counter *undoCounter) *harness {
	t.Helper()
	return newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.cfg.Runner = func(ctx context.Context, id, name string) (runner.Runner, error) {
			base, err := h.runner(ctx, id, name)
			if err != nil {
				return nil, err
			}
			return interceptUndoRunner{
				Runner: base,
				onWrite: func(path string, _ []byte, _ fs.FileMode) error {
					return counter.note(path)
				},
				onRemove: counter.note,
			}, nil
		}
	})
}

func completeUndoTurn(t *testing.T, h *harness, thread *Thread, prompt string, replies ...response) string {
	t.Helper()
	h.model.push(replies...)
	h.submit(thread, prompt)
	h.waitIdle(thread)
	return latestUndoTurn(t, thread)
}

func undoInBackground(ctx context.Context, thread *Thread, turnID string) <-chan error {
	result := make(chan error, 1)
	go func() {
		_, err := thread.UndoFiles(ctx, turnID)
		result <- err
	}()
	return result
}

func awaitUndoResult(t *testing.T, result <-chan error) error {
	t.Helper()
	select {
	case err := <-result:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("UndoFiles did not return")
		return nil
	}
}

func abandonHeldUndo(t *testing.T, thread *Thread) {
	t.Helper()
	thread.workers.Wait()
	turnID := latestUndoTurn(t, thread)
	admitted := make(chan struct{})
	resume := make(chan struct{})
	if err := thread.do(func(a *actor) {
		admission := <-thread.inbox
		close(admitted)
		select {
		case <-resume:
		case <-t.Context().Done():
		}
		admission(a)
	}); err != nil {
		t.Fatalf("hold the actor: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := undoInBackground(ctx, thread, turnID)
	<-admitted
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("abandoned UndoFiles err = %v, want context.Canceled", err)
	}
	synctest.Wait()
	close(resume)
	synctest.Wait()
}

func TestUndoFilesReleasesReservationWhenCallerLeavesBeforeReply(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var counter undoCounter
		h := newCountingUndoHarness(t, &counter)
		h.write("a.txt", "before-a\n")
		h.write("b.txt", "before-b\n")
		h.model.push(
			calls(call{id: "p1", name: "patch", args: patchArgs("a.txt", [2]string{"before-a", "after-a"})}),
			text("edited a"),
			calls(call{id: "p2", name: "patch", args: patchArgs("b.txt", [2]string{"before-b", "after-b"})}),
			text("edited b"),
		)
		thread := h.start()
		h.submit(thread, "edit a")
		h.waitIdle(thread)

		counter.active = true
		abandonHeldUndo(t, thread)
		counter.active = false
		if len(counter.mutations) != 0 {
			t.Fatalf("abandoned UndoFiles mutated %v", counter.mutations)
		}
		assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), "after-a\n")

		h.submit(thread, "edit b")
		h.waitIdle(thread)
		assertDiskContent(t, filepath.Join(h.cwd, "b.txt"), "after-b\n")
		if _, err := thread.UndoFiles(t.Context(), previewUndoTurn(t, thread)); err != nil {
			t.Fatalf("UndoFiles after an abandoned admission: %v", err)
		}
		assertDiskContent(t, filepath.Join(h.cwd, "b.txt"), "before-b\n")
	})
}

func assertUndoStillOwnsThread(t *testing.T, thread *Thread) {
	t.Helper()
	if err := thread.Submit(t.Context(), Input{Kind: InputPrompt, Text: "too early"}); !errors.Is(err, ErrThreadRunning) {
		t.Fatalf("Submit during the first undo = %v, want ErrThreadRunning", err)
	}
}

func TestUndoFilesSecondCallerNeverReleasesFirstReservation(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		applying := make(chan struct{})
		release := make(chan struct{})
		hookActive := false
		h := newBlockingUndoHarness(t, &hookActive, applying, release)
		h.write("a.txt", "before\n")
		h.model.push(
			calls(call{id: "p1", name: "patch", args: patchArgs("a.txt", [2]string{"before", "after"})}),
			text("patched"),
			text("after undo"),
		)
		thread := h.start()
		h.submit(thread, "update a")
		h.waitIdle(thread)

		turnID := previewUndoTurn(t, thread)
		hookActive = true
		first := undoInBackground(t.Context(), thread, turnID)
		select {
		case <-applying:
		case err := <-first:
			t.Fatalf("first UndoFiles ended before writing: %v", err)
		}
		abandonHeldUndo(t, thread)
		assertUndoStillOwnsThread(t, thread)
		if _, err := thread.UndoFiles(t.Context(), turnID); !errors.Is(err, ErrThreadRunning) {
			t.Fatalf("second UndoFiles = %v, want ErrThreadRunning", err)
		}
		assertUndoStillOwnsThread(t, thread)

		close(release)
		if err := <-first; err != nil {
			t.Fatalf("first UndoFiles: %v", err)
		}
		hookActive = false
		assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), "before\n")
		h.submit(thread, "follow up")
		h.waitIdle(thread)
	})
}

type closeDuringAdmission struct {
	name         string
	callerLeaves bool
	closeFirst   bool
	want         error
}

func (c closeDuringAdmission) run(t *testing.T) {
	h := newHarness(t)
	thread := h.start()
	turnID := completeUndoTurn(t, h, thread, "say hello", text("hello"))
	thread.workers.Wait()
	admitted := make(chan struct{})
	if err := thread.do(func(a *actor) {
		first := <-thread.inbox
		close(admitted)
		second := <-thread.inbox
		if c.closeFirst {
			first, second = second, first
		}
		first(a)
		second(a)
	}); err != nil {
		t.Fatalf("hold the actor: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := undoInBackground(ctx, thread, turnID)
	<-admitted
	if c.callerLeaves {
		cancel()
	}
	synctest.Wait()
	if err := thread.Close(); err != nil {
		t.Fatalf("Close during undo admission: %v", err)
	}
	if err := <-result; !errors.Is(err, c.want) {
		t.Fatalf("UndoFiles during Close = %v, want %v", err, c.want)
	}
}

func TestUndoFilesCloseDuringAdmissionLeavesNoWaiter(t *testing.T) {
	t.Parallel()
	for _, test := range []closeDuringAdmission{
		{name: "caller stays", want: ErrUndoNothing},
		{name: "caller leaves", callerLeaves: true, want: context.Canceled},
		{name: "close runs first", closeFirst: true, want: ErrClosed},
		{name: "caller leaves and close runs first", callerLeaves: true, closeFirst: true, want: context.Canceled},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, test.run)
		})
	}
}

func writeUndoDisk(h *harness) undoDisk {
	h.write("a.txt", "a-before\n")
	h.write("b.txt", "b-before\n")
	h.write("c.txt", "c-before\n")
	return undoDisk{
		a:       filepath.Join(h.cwd, "a.txt"),
		b:       filepath.Join(h.cwd, "b.txt"),
		c:       filepath.Join(h.cwd, "c.txt"),
		created: filepath.Join(h.cwd, "created.txt"),
	}
}

func newStagedUndo(t *testing.T) *stagedUndo {
	t.Helper()
	b := &stagedUndo{}
	b.h = newCountingUndoHarness(t, &b.counter)
	b.files = writeUndoDisk(b.h)
	b.thread = b.h.start()
	b.first = completeUndoTurn(t, b.h, b.thread, "edit a",
		calls(call{id: "p1", name: "patch", args: patchArgs("a.txt", [2]string{"a-before", "a-after"})}),
		calls(call{id: "p2", name: "patch", args: `{"changes":[{"path":"created.txt","create":"created\n"}]}`}),
		text("edited a"))
	b.second = completeUndoTurn(t, b.h, b.thread, "edit b",
		calls(call{id: "p3", name: "patch", args: patchArgs("b.txt", [2]string{"b-before", "b-after"})}),
		text("edited b"))
	return b
}

func (b *stagedUndo) requireRefusal(t *testing.T, step, turnID string, want error) {
	t.Helper()
	b.counter.active = true
	_, err := b.thread.UndoFiles(t.Context(), turnID)
	changes := len(b.counter.mutations)
	b.counter.active = false
	if !errors.Is(err, want) {
		t.Fatalf("%s: UndoFiles err = %v, want %v", step, err, want)
	}
	if changes != 0 {
		t.Fatalf("%s: refused undo mutated %v", step, b.counter.mutations)
	}
	assertDiskContent(t, b.files.a, "a-after\n")
	assertDiskContent(t, b.files.created, "created\n")
	assertDiskContent(t, b.files.b, "b-after\n")
}

func (b *stagedUndo) requirePreview(t *testing.T, turnID, path string) {
	t.Helper()
	preview, err := b.thread.PreviewUndoFiles(t.Context())
	if err != nil || preview.TurnID != turnID || len(preview.Files) != 1 || preview.Files[0].Path != path {
		t.Fatalf("preview = %+v, err = %v, want %s from turn %s", preview, err, path, turnID)
	}
}

func TestUndoFilesApplyRefusesMissingOrStaleTurn(t *testing.T) {
	t.Parallel()
	b := newStagedUndo(t)
	if b.first == b.second {
		t.Fatal("second turn reused the previewed turn id")
	}
	b.requireRefusal(t, "missing identity", "", ErrUndoTurnRequired)
	b.requireRefusal(t, "blank identity", " \t ", ErrUndoTurnRequired)
	b.requireRefusal(t, "stale preview", b.first, ErrUndoStalePreview)
}

func TestUndoFilesApplyIsStaleWhenNoCompletedTurnRemains(t *testing.T) {
	t.Parallel()
	b := newStagedUndo(t)
	b.requirePreview(t, b.second, "b.txt")
	if err := b.thread.Revert(t.Context(), b.first); err != nil {
		t.Fatalf("revert every turn: %v", err)
	}
	b.requireRefusal(t, "previewed turn reverted away", b.second, ErrUndoStalePreview)
	b.requireRefusal(t, "missing identity after revert", "", ErrUndoTurnRequired)
	if _, err := b.thread.PreviewUndoFiles(t.Context()); !errors.Is(err, ErrUndoNothing) {
		t.Fatalf("preview after the stale refusal err = %v, want ErrUndoNothing from an unreserved thread", err)
	}
}

func TestUndoFilesApplyRestoresOnlyThePreviewedLatestTurn(t *testing.T) {
	t.Parallel()
	b := newStagedUndo(t)
	b.requirePreview(t, b.second, "b.txt")
	b.counter.active = true
	_, err := b.thread.UndoFiles(t.Context(), b.second)
	changes := len(b.counter.mutations)
	b.counter.active = false
	if err != nil || changes != 1 {
		t.Fatalf("fresh confirm err = %v, changes = %d", err, changes)
	}
	assertDiskContent(t, b.files.a, "a-after\n")
	assertDiskContent(t, b.files.created, "created\n")
	assertDiskContent(t, b.files.b, "b-before\n")
}

func TestUndoFilesApplyStillRefusesExternalDrift(t *testing.T) {
	t.Parallel()
	b := newStagedUndo(t)
	third := completeUndoTurn(t, b.h, b.thread, "edit c",
		calls(call{id: "p4", name: "patch", args: patchArgs("c.txt", [2]string{"c-before", "c-after"})}),
		text("edited c"))
	b.requirePreview(t, third, "c.txt")
	b.h.write("c.txt", "external edit\n")
	b.requireRefusal(t, "external edit after a fresh preview", third, ErrUndoFileDrift)
	assertDiskContent(t, b.files.c, "external edit\n")
}
