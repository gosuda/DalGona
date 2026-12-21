package agent

import (
	"fmt"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestLoopGuardFailedExecAcrossLongReadGaps(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	for i := range 4 {
		h.model.push(calls(call{id: fmt.Sprintf("e%d", i+1), name: "exec", args: `{"command":"exit 1"}`}))
		h.model.push(calls(writeReadGap(h, i)...))
	}
	h.model.push(calls(call{id: "e5", name: "exec", args: `{"command":"exit 1"}`}))
	h.model.push(text("done"))
	thread := h.start()
	h.submit(thread, "retest")
	h.waitIdle(thread)
	events := h.events(thread.ID())
	outputs := completedOutputs(events)
	for i := range 4 {
		for j := range 21 {
			if read := outputs[fmt.Sprintf("file-%d-%d", i, j)]; !read.OK {
				t.Fatalf("intervening read failed: %+v", read)
			}
		}
	}
	if fifth := outputs["e5"]; fifth.OK || fifth.Output != loopGuardMessage {
		t.Fatalf("fifth exec was not declined: %+v", fifth)
	}
	if !hasLoopGuardDecline(events) {
		t.Fatal("missing loop guard decline")
	}
}

func writeReadGap(h *harness, i int) []call {
	reads := make([]call, 21)
	for j := range reads {
		path := fmt.Sprintf("file-%d-%d", i, j)
		h.write(path, "data\n")
		reads[j] = call{id: path, name: "read", args: fmt.Sprintf(`{"path":%q}`, path)}
	}
	return reads
}

func hasLoopGuardDecline(events []event.Seqd) bool {
	for _, item := range events {
		if resolved, ok := item.Event.(event.ApprovalResolved); ok && resolved.By == "rule:loop-guard" && resolved.Decision == "decline" {
			return true
		}
	}
	return false
}
