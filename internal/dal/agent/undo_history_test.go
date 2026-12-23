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

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dal/tool/patch"
	"github.com/gosuda/dalgona/internal/dal/tool/read"
	"github.com/gosuda/dalgona/internal/dal/tool/snapshot"
)

type afterApply func(callID string, result tool.Result, err error) (tool.Result, error)

type hookedEditor struct {
	tool.Editor
	after afterApply
}

func (e hookedEditor) Plan(ctx context.Context, request tool.Call, env tool.Env) (tool.Plan, error) {
	plan, err := e.Editor.Plan(ctx, request, env)
	if err != nil {
		return plan, err
	}
	apply := plan.Apply
	plan.Apply = func(ctx context.Context) (tool.Result, error) {
		result, err := apply(ctx)
		return e.after(request.ID, result, err)
	}
	return plan, nil
}

func newHookedUndoHarness(t *testing.T, after afterApply) *harness {
	t.Helper()
	return newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.cfg.Tools = func(context.Context, string, string) ([]tool.Tool, error) {
			return []tool.Tool{hookedEditor{Editor: patch.New("replace"), after: after}}, nil
		}
	})
}

type editedTurn struct {
	h      *harness
	thread *Thread
}

func runEditTurn(t *testing.T, h *harness, edits ...call) editedTurn {
	t.Helper()
	for _, edit := range edits {
		h.model.push(calls(edit))
	}
	h.model.push(text("done"))
	thread := h.start()
	h.submit(thread, "edit the files")
	h.waitIdle(thread)
	return editedTurn{h: h, thread: thread}
}

func (e editedTurn) requireDisk(t *testing.T, disk map[string]string) {
	t.Helper()
	for path, content := range disk {
		assertDiskContent(t, filepath.Join(e.h.cwd, path), content)
	}
}

func (e editedTurn) requireRefused(t *testing.T, want error, disk map[string]string) {
	t.Helper()
	if _, err := e.thread.PreviewUndoFiles(t.Context()); !errors.Is(err, want) {
		t.Fatalf("preview err = %v, want %v", err, want)
	}
	if _, err := e.thread.UndoFiles(t.Context(), latestUndoTurn(t, e.thread)); !errors.Is(err, want) {
		t.Fatalf("apply err = %v, want %v", err, want)
	}
	e.requireDisk(t, disk)
}

func undoPaths(result UndoFilesResult) []string {
	paths := make([]string, len(result.Files))
	for i, file := range result.Files {
		paths[i] = file.Path
	}
	return paths
}

func (e editedTurn) requireRestored(t *testing.T, disk map[string]string, paths ...string) {
	t.Helper()
	preview, err := e.thread.PreviewUndoFiles(t.Context())
	if err != nil || !slices.Equal(undoPaths(preview), paths) {
		t.Fatalf("preview = %+v, err = %v, want %v", preview, err, paths)
	}
	applied, err := e.thread.UndoFiles(t.Context(), preview.TurnID)
	if err != nil || !slices.Equal(undoPaths(applied), paths) {
		t.Fatalf("apply = %+v, err = %v, want %v", applied, err, paths)
	}
	e.requireDisk(t, disk)
}

type editChain struct {
	name        string
	seed        string
	first, last string
	between     func(path string) error
	require     func(t *testing.T, turn editedTurn)
}

func requireGapRefused(t *testing.T, turn editedTurn) {
	t.Helper()
	turn.requireRefused(t, ErrUndoFileDrift, map[string]string{"chain.txt": "delta\n", "clean.txt": "after\n"})
}

func requireChainRestored(t *testing.T, turn editedTurn) {
	t.Helper()
	turn.requireRestored(t, map[string]string{"chain.txt": "alpha\n", "clean.txt": "before\n"}, "chain.txt", "clean.txt")
}

func untouched(string) error { return nil }

func (c editChain) run(t *testing.T) {
	var h *harness
	h = newHookedUndoHarness(t, func(callID string, result tool.Result, err error) (tool.Result, error) {
		if callID != "p2" {
			return result, err
		}
		return result, errors.Join(err, c.between(filepath.Join(h.cwd, "chain.txt")))
	})
	h.write("clean.txt", "before\n")
	if c.seed != "" {
		h.write("chain.txt", c.seed)
	}
	c.require(t, runEditTurn(t, h,
		call{id: "p1", name: "patch", args: c.first},
		call{id: "p2", name: "patch", args: patchArgs("clean.txt", [2]string{"before", "after"})},
		call{id: "p3", name: "patch", args: c.last}))
}

func TestUndoFilesRestoresOnlyAnUnbrokenChainOfEdits(t *testing.T) {
	t.Parallel()
	for _, test := range []editChain{
		{
			name: "content rewritten between edits", seed: "alpha\n", require: requireGapRefused,
			first:   patchArgs("chain.txt", [2]string{"alpha", "bravo"}),
			between: func(path string) error { return os.WriteFile(path, []byte("charlie\n"), 0o644) },
			last:    patchArgs("chain.txt", [2]string{"charlie", "delta"}),
		},
		{
			name: "created file removed between edits", require: requireGapRefused,
			first:   `{"changes":[{"path":"chain.txt","create":"bravo\n"}]}`,
			between: os.Remove,
			last:    `{"changes":[{"path":"chain.txt","create":"delta\n"}]}`,
		},
		{
			name: "rewritten twice", seed: "alpha\n", require: requireChainRestored,
			first:   patchArgs("chain.txt", [2]string{"alpha", "bravo"}),
			between: untouched,
			last:    patchArgs("chain.txt", [2]string{"bravo", "delta"}),
		},
		{
			name: "deleted then created", seed: "alpha\n", require: requireChainRestored,
			first:   `{"changes":[{"path":"chain.txt","delete":true}]}`,
			between: untouched,
			last:    `{"changes":[{"path":"chain.txt","create":"delta\n"}]}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			test.run(t)
		})
	}
}

type failedEdit struct {
	name         string
	leftB, leftC string
	outcome      tool.Outcome
	require      func(t *testing.T, turn editedTurn, failed failedEdit)
}

func editOutcome(status tool.Status, commit tool.CommitState, reason tool.Reason) tool.Outcome {
	return tool.Outcome{Style: "hashline-light", Version: 1, Status: status, Commit: commit, Reason: reason, Class: tool.ErrClassIO}
}

func requireWholeTurnRefused(t *testing.T, turn editedTurn, failed failedEdit) {
	t.Helper()
	turn.requireRefused(t, ErrUndoUncertainEdit,
		map[string]string{"normal.txt": "normal-after\n", "b.txt": failed.leftB, "c.txt": failed.leftC})
}

func requireOnlyNormalRestored(t *testing.T, turn editedTurn, failed failedEdit) {
	t.Helper()
	turn.requireRestored(t,
		map[string]string{"normal.txt": "normal-before\n", "b.txt": failed.leftB, "c.txt": failed.leftC}, "normal.txt")
}

func (f failedEdit) result(t *testing.T) tool.Result {
	if f.outcome.Status == "" {
		return tool.Result{}
	}
	meta, err := f.outcome.Meta(false)
	if err != nil {
		t.Error(err)
	}
	return tool.Result{Meta: meta}
}

func (f failedEdit) leave(cwd string) error {
	return errors.Join(
		os.WriteFile(filepath.Join(cwd, "b.txt"), []byte(f.leftB), 0o644),
		os.WriteFile(filepath.Join(cwd, "c.txt"), []byte(f.leftC), 0o644),
	)
}

func (f failedEdit) run(t *testing.T) {
	var h *harness
	h = newHookedUndoHarness(t, func(callID string, result tool.Result, err error) (tool.Result, error) {
		if callID != "p2" {
			return result, err
		}
		return f.result(t), errors.Join(errors.New("patch: the write failed"), f.leave(h.cwd))
	})
	h.write("normal.txt", "normal-before\n")
	h.write("b.txt", "b-before\n")
	h.write("c.txt", "c-before\n")
	f.require(t, runEditTurn(t, h,
		call{id: "p1", name: "patch", args: patchArgs("normal.txt", [2]string{"normal-before", "normal-after"})},
		call{id: "p2", name: "patch", args: `{"changes":[{"path":"b.txt","old":"b-before","new":"b-after"},{"path":"c.txt","old":"c-before","new":"c-after"}]}`}),
		f)
}

func TestUndoFilesSettlesAFailedEditByItsRecordedOutcome(t *testing.T) {
	t.Parallel()
	for _, test := range []failedEdit{
		{
			name: "complete installation then sync failure", leftB: "b-after\n", leftC: "c-after\n",
			outcome: editOutcome(tool.StatusWriteError, tool.CommitComplete, tool.ReasonSyncFailed),
			require: requireWholeTurnRefused,
		},
		{
			name: "partial installation", leftB: "b-after\n", leftC: "c-before\n",
			outcome: editOutcome(tool.StatusWriteError, tool.CommitPartial, tool.ReasonRollbackFailed),
			require: requireWholeTurnRefused,
		},
		{
			name: "unknown installation", leftB: "torn", leftC: "c-before\n",
			outcome: editOutcome(tool.StatusIndeterminate, tool.CommitUnknown, tool.ReasonCommitUnknown),
			require: requireWholeTurnRefused,
		},
		{name: "no recorded outcome", leftB: "b-after\n", leftC: "c-after\n", require: requireWholeTurnRefused},
		{
			name: "nothing installed", leftB: "b-before\n", leftC: "c-before\n",
			outcome: editOutcome(tool.StatusWriteError, tool.CommitNone, tool.ReasonWriteFailed),
			require: requireOnlyNormalRestored,
		},
		{
			name: "installation restored", leftB: "b-before\n", leftC: "c-before\n",
			outcome: editOutcome(tool.StatusWriteError, tool.CommitRestored, tool.ReasonWriteFailed),
			require: requireOnlyNormalRestored,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			test.run(t)
		})
	}
}

func TestUndoFilesRequiresACreatedThenDeletedFileToStayAbsent(t *testing.T) {
	t.Parallel()
	h := newHookedUndoHarness(t, func(_ string, result tool.Result, err error) (tool.Result, error) { return result, err })
	h.write("a.txt", "alpha\n")
	turn := runEditTurn(t, h,
		call{id: "p1", name: "patch", args: patchArgs("a.txt", [2]string{"alpha", "bravo"})},
		call{id: "p2", name: "patch", args: `{"changes":[{"path":"scratch.txt","create":"temp\n"}]}`},
		call{id: "p3", name: "patch", args: `{"changes":[{"path":"scratch.txt","delete":true}]}`})
	if _, err := os.Stat(filepath.Join(h.cwd, "scratch.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("scratch.txt stat = %v, want ErrNotExist", err)
	}
	h.write("scratch.txt", "written outside the thread\n")

	turn.requireRefused(t, ErrUndoFileDrift,
		map[string]string{"a.txt": "bravo\n", "scratch.txt": "written outside the thread\n"})
}

func anchorInput(path, before, after string) string {
	return "*** File: " + path + " #" + snapshot.Tag("whole", []byte(before)) + "\n*** Find 1-1\n" + before + "*** Replace\n" + after
}

func TestUndoFilesIgnoresAnchorCallsRefusedBeforeTheyStarted(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalAsk), func(h *harness) {
		h.cfg.Tools = func(context.Context, string, string) ([]tool.Tool, error) {
			return []tool.Tool{read.New(), patch.New("anchor")}, nil
		}
	})
	h.write("a.txt", "alpha\n")
	h.write("b.txt", "b-live\n")
	h.write("c.txt", "charlie\n")
	h.model.push(calls(
		call{id: "r1", name: "read", args: `{"path":"a.txt"}`},
		call{id: "r2", name: "read", args: `{"path":"b.txt"}`},
		call{id: "r3", name: "read", args: `{"path":"c.txt"}`},
	))
	h.model.push(
		calls(
			patchCall("p1", anchorInput("a.txt", "alpha\n", "bravo\n")),
			patchCall("p2", anchorInput("b.txt", "b-stale\n", "tango\n")),
			patchCall("p3", anchorInput("c.txt", "charlie\n", "delta\n")),
		),
		text("done"),
	)
	thread := h.start()
	client := answerApprovals(t, thread, func(prompt ApprovalPrompt) Reply {
		if prompt.CallID == "p3" {
			return ReplyDecline
		}
		return ReplyAccept
	})
	h.submit(thread, "edit the files")
	h.waitIdle(thread)
	client.stop()

	records := h.events(thread.ID())
	done := completedOutputs(records)
	if started(records, "p2") || started(records, "p3") || !strings.Contains(done["p2"].Output, "does not match") {
		t.Fatalf("refused calls: p2 = %+v, p3 = %+v", done["p2"], done["p3"])
	}
	if resolved := resolutions(records); resolved["p3"].Decision != "decline" || !done["p1"].OK {
		t.Fatalf("p1 = %+v, p3 resolution = %+v", done["p1"], resolved["p3"])
	}
	editedTurn{h: h, thread: thread}.requireRestored(t,
		map[string]string{"a.txt": "alpha\n", "b.txt": "b-live\n", "c.txt": "charlie\n"}, "a.txt")
}

func TestUndoFilesGappedChainRefusesWithoutMutations(t *testing.T) {
	t.Parallel()
	var counter undoCounter
	h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.cfg.Tools = func(context.Context, string, string) ([]tool.Tool, error) {
			return []tool.Tool{hookedEditor{Editor: patch.New("replace"), after: func(callID string, result tool.Result, err error) (tool.Result, error) {
				if callID != "p2" {
					return result, err
				}
				return result, errors.Join(err, os.WriteFile(filepath.Join(h.cwd, "chain.txt"), []byte("charlie\n"), 0o644))
			}}}, nil
		}
		h.cfg.Runner = func(ctx context.Context, id, name string) (runner.Runner, error) {
			base, err := h.runner(ctx, id, name)
			if err != nil {
				return nil, err
			}
			return interceptUndoRunner{Runner: base, onWrite: func(path string, _ []byte, _ fs.FileMode) error { return counter.note(path) }, onRemove: counter.note}, nil
		}
	})
	h.write("chain.txt", "alpha\n")
	h.write("clean.txt", "before\n")
	turn := runEditTurn(t, h,
		call{id: "p1", name: "patch", args: patchArgs("chain.txt", [2]string{"alpha", "bravo"})},
		call{id: "p2", name: "patch", args: patchArgs("clean.txt", [2]string{"before", "after"})},
		call{id: "p3", name: "patch", args: patchArgs("chain.txt", [2]string{"charlie", "delta"})})

	counter.active = true
	if _, err := turn.thread.PreviewUndoFiles(t.Context()); !errors.Is(err, ErrUndoFileDrift) {
		t.Fatalf("preview err = %v, want %v", err, ErrUndoFileDrift)
	}
	if len(counter.mutations) != 0 {
		t.Fatalf("preview mutations = %d, want 0", len(counter.mutations))
	}
	if _, err := turn.thread.UndoFiles(t.Context(), latestUndoTurn(t, turn.thread)); !errors.Is(err, ErrUndoFileDrift) {
		t.Fatalf("apply err = %v, want %v", err, ErrUndoFileDrift)
	}
	if len(counter.mutations) != 0 {
		t.Fatalf("apply mutations = %d, want 0", len(counter.mutations))
	}
	counter.active = false
	turn.requireDisk(t, map[string]string{"chain.txt": "delta\n", "clean.txt": "after\n"})
}
