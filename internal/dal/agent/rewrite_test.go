package agent

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dal/tool/rewrite"
)

func TestRewriteStartedHoldsPreImage(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalAuto), func(h *harness) { h.extraTools = []tool.Tool{rewrite.New()} })
	const source = "package a\n\nfunc Old() {}\n"
	h.write("a.go", source)
	events := runCalls(t, h, call{
		id:   "r",
		name: "rewrite",
		args: `{"lang":"go","pattern":"((identifier) @name (#eq? @name \"Old\"))","target":"name","replace":"New"}`,
	})
	var started *event.ToolStarted
	for _, item := range events {
		if value, ok := item.Event.(event.ToolStarted); ok && value.CallID == "r" {
			started = &value
		}
	}
	if started == nil || len(started.Files) != 1 || started.Files[0].PreBlob == nil {
		t.Fatalf("tool.started for rewrite has no pre-image: %+v", started)
	}
	pre, err := h.journal.Blob(started.Files[0].PreBlob.Blob)
	if err != nil {
		t.Fatal(err)
	}
	if string(pre) != source {
		t.Fatalf("pre-image = %q, want %q", pre, source)
	}
}

func TestRewriteAdmissionRejectsAmbiguousReplacementAndPreservesExplicitEmpty(t *testing.T) {
	t.Parallel()
	const source = "package a\n\n// remove only on explicit empty\nfunc Keep() {}\n"
	rejected := []string{
		`{"lang":"go","pattern":"(comment) @c","target":"c"}`,
		`{"lang":"go","pattern":"(comment) @c","target":"c","replace":null}`,
		`{"lang":"go","pattern":"(comment) @c","target":"c","replacement":"// typo"}`,
		`{"lang":"go","pattern":"(comment) @c","target":"c","replace":"// ok","unexpected":"field"}`,
	}
	for i, raw := range rejected {
		h := newHarness(t, withApproval(config.ApprovalAuto), func(h *harness) { h.extraTools = []tool.Tool{rewrite.New()} })
		h.write("a.go", source)
		events := runCalls(t, h, call{id: "bad", name: "rewrite", args: raw})
		assertRewriteDeclinedWithoutWrite(t, h, events, source, i)
	}

	hEmpty := newHarness(t, withApproval(config.ApprovalAuto), func(h *harness) { h.extraTools = []tool.Tool{rewrite.New()} })
	hEmpty.write("a.go", source)
	runCalls(t, hEmpty, call{
		id:   "del",
		name: "rewrite",
		args: `{"lang":"go","pattern":"(comment) @c","target":"c","replace":""}`,
	})
	if got, want := hEmpty.read("a.go"), "package a\n\n\nfunc Keep() {}\n"; got != want {
		t.Fatalf("after explicit empty replace = %q, want %q", got, want)
	}

	hUpdate := newHarness(t, withApproval(config.ApprovalAuto), func(h *harness) { h.extraTools = []tool.Tool{rewrite.New()} })
	hUpdate.write("a.go", source)
	runCalls(t, hUpdate, call{
		id:   "upd",
		name: "rewrite",
		args: `{"lang":"go","pattern":"(comment) @c","target":"c","replace":"// updated"}`,
	})
	if got, want := hUpdate.read("a.go"), "package a\n\n// updated\nfunc Keep() {}\n"; got != want {
		t.Fatalf("after nonempty replace = %q, want %q", got, want)
	}
}

func findCallEvents(events []event.Seqd, callID string) (bool, *event.ToolCompleted) {
	var sawStarted bool
	var completed *event.ToolCompleted
	for _, item := range events {
		if v, ok := item.Event.(event.ToolStarted); ok && v.CallID == callID {
			sawStarted = true
		}
		if v, ok := item.Event.(event.ToolCompleted); ok && v.CallID == callID {
			completed = &v
		}
	}
	return sawStarted, completed
}

func assertRewriteDeclinedWithoutWrite(t *testing.T, h *harness, events []event.Seqd, wantSource string, idx int) {
	t.Helper()
	sawStarted, completed := findCallEvents(events, "bad")
	if sawStarted || completed == nil || completed.OK {
		t.Fatalf("case %d: started=%v completed=%+v, want declined without start", idx, sawStarted, completed)
	}
	if got := h.read("a.go"); got != wantSource {
		t.Fatalf("case %d: file mutated to %q", idx, got)
	}
}
