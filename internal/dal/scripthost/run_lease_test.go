package scripthost_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/scripthost"
)

func TestThreadRunsPlanWithLeaseDurations(t *testing.T) {
	h := newHarness(t)
	thread, err := h.host.Start(t.Context(), agent.ThreadSpec{Cwd: h.cwd})
	if err != nil {
		t.Fatal(err)
	}
	plan := scripthost.CompiledPlan{
		Graph: scripthost.Graph{Nodes: []scripthost.Node{{ID: "inspect", Prompt: "inspect"}}},
		Lease: scripthost.LeasePolicy{MaxLeaseIdle: time.Minute, HeartbeatInterval: time.Second},
	}
	res, err := scripthost.Run(t.Context(), thread, h.scripts, plan, scripthost.RunSpec{
		Worker: func(context.Context, scripthost.WorkerInput) (scripthost.WorkerOutput, error) {
			return scripthost.WorkerOutput{Text: "inspected"}, nil
		},
	})
	if err != nil || res.Snapshot.DoneCount != 1 {
		t.Fatalf("leased run: snapshot=%+v err=%v", res.Snapshot, err)
	}
}

func TestRunningNodeCancellationStopsWithoutFailure(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	cause := errors.New("interrupted during inspection")
	plan := scripthost.CompiledPlan{Graph: scripthost.Graph{Nodes: []scripthost.Node{{ID: "inspect", Prompt: "inspect"}}}}
	res, err := scripthost.Run(ctx, nil, scripthost.Config{}, plan, scripthost.RunSpec{
		Worker: func(context.Context, scripthost.WorkerInput) (scripthost.WorkerOutput, error) {
			cancel(cause)
			return scripthost.WorkerOutput{}, nil
		},
	})
	if !errors.Is(err, cause) || res.Snapshot.FailedCount != 0 || len(res.Snapshot.Nodes) != 1 || res.Snapshot.Nodes[0].State != "stopped" {
		t.Fatalf("interrupted run: snapshot=%+v err=%v", res.Snapshot, err)
	}
}
