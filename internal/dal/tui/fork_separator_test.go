package tui

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestForkPrintsSeparatorForNewThread(t *testing.T) {
	t.Parallel()
	m := forkModel(t, boundaryCaller{})
	m, cmd := drive(t, m, resultMsg{op: "fork", value: &rpc.ThreadForkResponse{Thread: rpc.Thread{ID: "t2", Name: "Branch"}}})
	if cmd == nil {
		t.Fatal("fork sent no follow-up resume")
	}
	m, _ = drive(t, m, cmd())
	requireThreadBoundary(t, m, "t2", "── Forked · Branch ──")
	assertNoEntry(t, m, "Resumed · Branch")
	if m.thread.id != "t2" {
		t.Fatalf("thread id after fork = %q, want t2", m.thread.id)
	}
}
