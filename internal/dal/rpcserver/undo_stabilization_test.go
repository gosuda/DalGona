package rpcserver

import (
	"context"
	"io/fs"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dal/tool/patch"
)

type countingUndoRunner struct {
	runner.Runner
	writes  *atomic.Int32
	removes *atomic.Int32
}

func (r countingUndoRunner) WriteFile(ctx context.Context, path string, data []byte, perm fs.FileMode) error {
	r.writes.Add(1)
	return r.Runner.WriteFile(ctx, path, data, perm)
}

func (r countingUndoRunner) Remove(ctx context.Context, path string) error {
	r.removes.Add(1)
	return r.Runner.Remove(ctx, path)
}

func (countingUndoRunner) LinkFile(_ context.Context, oldpath, newpath string) error {
	return os.Link(oldpath, newpath)
}

func assertUndoRPCFail(t *testing.T, c *wireClient, params map[string]any, wantSubstr string) {
	t.Helper()
	m := c.call(rpc.MethodUndoFiles, params)
	if m.Error == nil || m.Error.Code != rpc.CodeInvalidRequest || !strings.Contains(m.Error.Message, wantSubstr) {
		t.Fatalf("undoFiles(%v): got error %+v result %s, want -32600 containing %q", params, m.Error, m.Result, wantSubstr)
	}
}

func TestUndoFilesBindsExpectedTurnAcrossConcurrentClients(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	var writes, removes atomic.Int32
	baseRunner := r.cfg.Runner
	r.cfg.Runner = func(ctx context.Context, id, name string) (runner.Runner, error) {
		inner, err := baseRunner(ctx, id, name)
		return countingUndoRunner{Runner: inner, writes: &writes, removes: &removes}, err
	}
	r.cfg.Tools = func(context.Context, string, string) ([]tool.Tool, error) {
		return []tool.Tool{patch.New("replace")}, nil
	}
	reopen(t, r)

	aFile := writeTestFile(t, r.cwd, "a.txt", "a-v0\n")
	bFile := writeTestFile(t, r.cwd, "b.txt", "b-v0\n")
	r.llm.push(
		llmReply{body: sseCall("call-t1", "patch", `{"changes":[{"path":"a.txt","old":"a-v0","new":"a-v1"}]}`)},
		llmReply{body: sseText("turn 1 done")},
		llmReply{body: sseCall("call-t2", "patch", `{"changes":[{"path":"b.txt","old":"b-v0","new":"b-v1"}]}`)},
		llmReply{body: sseText("turn 2 done")},
	)

	clientA := r.connect()
	clientB := r.connect()
	threadID := startThread(t, r, clientA, nil)
	var resumed rpc.ThreadResumeResponse
	clientB.ok("thread/resume", map[string]any{"threadId": threadID}, &resumed)

	startTurn(t, clientA, threadID, "edit a.txt")
	clientA.await("turn/completed", nil)
	clientB.await("turn/completed", nil)

	var previewT1 rpc.UndoFilesResult
	clientA.ok(rpc.MethodUndoFiles, map[string]any{"threadId": threadID, "dryRun": true}, &previewT1)
	if previewT1.TurnID == "" || len(previewT1.Files) != 1 || previewT1.Files[0].Path != "a.txt" {
		t.Fatalf("previewT1 = %+v", previewT1)
	}

	startTurn(t, clientB, threadID, "edit b.txt")
	clientB.await("turn/completed", nil)
	clientA.await("turn/completed", nil)

	writes.Store(0)
	removes.Store(0)
	assertUndoRPCFail(t, clientA, map[string]any{"threadId": threadID, "expectedTurnId": previewT1.TurnID, "dryRun": false}, "preview turn no longer matches")
	assertUndoRPCFail(t, clientA, map[string]any{"threadId": threadID, "dryRun": false}, "expectedTurnId is required")
	if writes.Load() != 0 || removes.Load() != 0 {
		t.Fatalf("stale or missing expectedTurnId mutated disk: writes=%d removes=%d", writes.Load(), removes.Load())
	}
	if readFileText(t, aFile) != "a-v1\n" || readFileText(t, bFile) != "b-v1\n" {
		t.Fatalf("files changed after stale refusal: a=%q b=%q", readFileText(t, aFile), readFileText(t, bFile))
	}

	assertUndoDriftAndApply(t, clientA, threadID, previewT1.TurnID, [2]string{aFile, bFile}, &writes)
}

func assertUndoDriftAndApply(t *testing.T, clientA *wireClient, threadID, turn1ID string, files [2]string, writes *atomic.Int32) { //nolint:revive // the helper wires one RPC regression fixture together
	t.Helper()
	var previewT2 rpc.UndoFilesResult
	clientA.ok(rpc.MethodUndoFiles, map[string]any{"threadId": threadID, "dryRun": true}, &previewT2)
	if previewT2.TurnID == turn1ID || len(previewT2.Files) != 1 || previewT2.Files[0].Path != "b.txt" {
		t.Fatalf("previewT2 = %+v", previewT2)
	}
	if err := os.WriteFile(files[1], []byte("b-external\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writes.Store(0)
	assertUndoRPCFail(t, clientA, map[string]any{"threadId": threadID, "expectedTurnId": previewT2.TurnID, "dryRun": false}, "drifted externally")
	if writes.Load() != 0 {
		t.Fatalf("drift refusal wrote %d times", writes.Load())
	}
	if err := os.WriteFile(files[1], []byte("b-v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var appliedT2 rpc.UndoFilesResult
	clientA.ok(rpc.MethodUndoFiles, map[string]any{"threadId": threadID, "expectedTurnId": previewT2.TurnID, "dryRun": false}, &appliedT2)
	if readFileText(t, files[0]) != "a-v1\n" || readFileText(t, files[1]) != "b-v0\n" {
		t.Fatalf("after T2 undo: a=%q (want a-v1) b=%q (want b-v0)", readFileText(t, files[0]), readFileText(t, files[1]))
	}
}
