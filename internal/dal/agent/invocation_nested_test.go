package agent

import (
	"context"
	"encoding/json/jsontext"
	"fmt"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
)

type nestedPatchHook struct {
	baseExtension
	thread    *Thread
	modelRead bool
	result    chan error
}

func (e nestedPatchHook) TurnEnd(ctx context.Context, _, _ string) error {
	err := e.patch(ctx)
	e.result <- err
	return err
}

func (e nestedPatchHook) patch(ctx context.Context) error {
	source, err := e.thread.PutBlob([]byte("patch the second line"))
	if err != nil {
		return err
	}
	started := event.ScriptStarted{RunID: "run-1", SourceBlob: source, Entry: "main", Args: jsontext.Value("{}")}
	if err = e.thread.Append(ctx, started); err != nil {
		return err
	}
	readID := "r1"
	if !e.modelRead {
		readID = "run-1/1"
		read := event.ToolCall{ID: readID, Name: "read", Args: jsontext.Value(`{"path":"a.txt"}`)}
		if err = e.thread.RunNestedCall(ctx, read); err != nil {
			return err
		}
	}
	records, _, err := e.thread.Records()
	if err != nil {
		return err
	}
	refs := deliveredRefs(completedOutputs(records)[readID].Output)
	if len(refs) != 1 {
		return fmt.Errorf("read %s delivered %d references, want one", readID, len(refs))
	}
	patch := patchCall("run-1/2", strings.Replace(editTwo, "{ref:a.txt}", refs[0], 1))
	if err := e.thread.RunNestedCall(ctx, event.ToolCall{ID: patch.id, Name: patch.name, Args: jsontext.Value(patch.args)}); err != nil {
		return err
	}
	return e.thread.Append(ctx, event.ScriptCompleted{RunID: "run-1", OK: true, Value: jsontext.Value("null")})
}

func TestNestedEnhancedPatchEvidence(t *testing.T) {
	for _, consumer := range []string{"model", "evaluator"} {
		t.Run(consumer, func(t *testing.T) {
			t.Parallel()
			result := make(chan error, 1)
			h := newProfileHarness(t, "hashline-enhanced", withApproval(config.ApprovalYolo), func(h *harness) {
				h.cfg.Extension = func(th *Thread) Extension {
					return nestedPatchHook{thread: th, modelRead: consumer == "model", result: result}
				}
			})
			h.write("a.txt", threeLines)
			if consumer == "model" {
				h.model.push(calls(readCall(`{"path":"a.txt"}`)))
			}
			h.model.push(text("done"))
			thread := h.start()
			h.submit(thread, "edit the file")
			awaitHook(t, result)
			h.waitIdle(thread)
			events := h.events(thread.ID())
			if consumer == "model" {
				assertModelPatchRefused(t, h, events)
				return
			}
			assertEvaluatorPatchApplied(t, h, events)
		})
	}
}

func assertModelPatchRefused(t *testing.T, h *harness, events []event.Seqd) {
	t.Helper()
	completed := completedOutputs(events)["run-1/2"]
	log := invocationLogOf(events)
	meta := decodeHashline(t, completed.Meta)
	if completed.OK || meta.Reason == nil || *meta.Reason != "binding_mismatch" || h.read("a.txt") != threeLines {
		t.Fatalf("model reference: completion %+v, file %q", completed, h.read("a.txt"))
	}
	if len(log.started) != 0 || len(log.settled) != 0 {
		t.Fatalf("a patch that preparation refuses journaled invocation records %+v %+v", log.started, log.settled)
	}
}

func assertEvaluatorPatchApplied(t *testing.T, h *harness, events []event.Seqd) {
	t.Helper()
	completed := completedOutputs(events)["run-1/2"]
	log := invocationLogOf(events)
	if !completed.OK || h.read("a.txt") != "one\nTWO\nthree\n" {
		t.Fatalf("evaluator reference: completion %+v, file %q", completed, h.read("a.txt"))
	}
	if len(log.started) != 1 || !strings.HasSuffix(log.started[0].Identity, "/evaluator/run-1/2") {
		t.Fatalf("want one evaluator invocation, got %+v", log.started)
	}
	started := events[log.toolStart["run-1/2"]].Event.(event.ToolStarted)
	want := specFingerprint("hashline-enhanced", h.cwd, "evaluator", string(started.Args))
	if log.started[0].Fingerprint != want {
		t.Fatalf("fingerprint = %s, want %s", log.started[0].Fingerprint, want)
	}
}
