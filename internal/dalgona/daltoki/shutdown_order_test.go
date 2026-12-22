package daltoki

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dalgona/github"
)

type removalOrderWorktrees struct {
	fakeWorktrees
	removed     int
	removedLate int
}

func (r *removalOrderWorktrees) Remove(context.Context, github.Repository, string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.removed++
	if r.closed > 0 {
		r.removedLate++
	}
	return nil
}

func (r *removalOrderWorktrees) removals() (removed, late int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.removed, r.removedLate
}

type finishAfterCancelGraphs struct {
	fakeGraphs
	trees    *removalOrderWorktrees
	entered  chan struct{}
	released chan struct{}
	enter    sync.Once
	release  sync.Once
}

func (g *finishAfterCancelGraphs) CancelAll(ctx context.Context) error {
	g.release.Do(func() { close(g.released) })
	return g.fakeGraphs.CancelAll(ctx)
}

func (g *finishAfterCancelGraphs) Run(_ context.Context, run GraphRun) (GraphResult, error) {
	g.enter.Do(func() { close(g.entered) })
	select {
	case <-g.released:
	case <-time.After(5 * time.Second):
		return GraphResult{}, errors.New("graphs were never cancelled")
	}
	deadline := time.Now().Add(200 * time.Millisecond)
	for g.trees.closedCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	return GraphResult{Final: "The nil map in parse.go causes the crash.", Usage: run.Spent}, nil
}

func TestShutdownRemovesFinishingJobWorktreeBeforeClosingWorktrees(t *testing.T) {
	deps := fakeDeps(t, t.TempDir())
	trees := &removalOrderWorktrees{fakeWorktrees: fakeWorktrees{dir: seedCharterDir(t)}}
	graphs := &finishAfterCancelGraphs{trees: trees, entered: make(chan struct{}), released: make(chan struct{})}
	deps.Graphs, deps.Worktrees = graphs, trees
	svc := newService(t, enabledConfig(), deps)
	stop := startService(t, svc)

	admitIssues(t, svc, 15)
	select {
	case <-graphs.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("triage graph did not start")
	}
	stop()
	removed, late := trees.removals()
	if removed != 1 || late != 0 || trees.closedCount() != 1 {
		t.Fatalf("removed=%d removedAfterClose=%d closes=%d, want 1, 0, 1", removed, late, trees.closedCount())
	}
}
