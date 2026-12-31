//go:build gui

package panel

import (
	"slices"
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestBlamePanelTwoTierLazyLoadingAndIndependentContextBudgets(t *testing.T) {
	h := newHarness(t)
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Main")}
	h.thread = threadA
	h.open(shell.Route{Panel: "blame", Thread: threadA, Context: "internal/a.go:L10-L20"})
	queryCall := h.call(rpc.MethodBlameQuery)
	gotQuery := params[rpc.BlameQueryParams](t, queryCall)
	if gotQuery.Path != "internal/a.go" || gotQuery.StartLine == nil || *gotQuery.StartLine != 10 || gotQuery.EndLine == nil || *gotQuery.EndLine != 20 {
		t.Fatalf("BlameQueryParams = %+v", gotQuery)
	}
	if !slices.Equal(h.methods(), []string{rpc.MethodBlameQuery}) {
		t.Fatalf("initial methods = %v, want only %s", h.methods(), rpc.MethodBlameQuery)
	}
	h.answer(queryCall, sampleBlameQueryResult())
	h.want("internal/a.go · 40 lines · 960 bytes · full", "Attribution spans (2)", "L10–L20 · exact (installed) · apply_patch · app-1 +1 more", "Inspect")
	h.take()

	h.click("Inspect")
	if !slices.Equal(h.methods(), []string{rpc.MethodChangeRead}) {
		t.Fatalf("Inspect methods = %v, want only %s without eager context read", h.methods(), rpc.MethodChangeRead)
	}
	changeCall := h.call(rpc.MethodChangeRead)
	if got := params[rpc.ChangeReadParams](t, changeCall); got.ApplicationID != "app-1" {
		t.Fatalf("ChangeReadParams = %+v", got)
	}
	h.answer(changeCall, sampleChangeReadResult("app-1", "edit-1"))
	h.want("Receipt candidate 1/2", "Application app-1 · Edit edit-1", "Load prompt and plan", "Load diff", "Next candidate")
	h.take()

	verifyIndependentContextReads(t, h)
}

func verifyIndependentContextReads(t *testing.T, h *harness) {
	t.Helper()
	h.click("Load prompt and plan")
	promptCall := h.call(rpc.MethodBlameContextRead)
	gotPrompt := params[rpc.BlameContextReadParams](t, promptCall)
	if !gotPrompt.IncludePrompt || !gotPrompt.IncludePlan || gotPrompt.IncludeDiff || gotPrompt.MaxBytes != blameContextMaxBytes {
		t.Fatalf("prompt BlameContextReadParams = %+v", gotPrompt)
	}
	h.answer(promptCall, rpc.BlameContextReadResult{
		ApplicationID: "app-1",
		EditID:        "edit-1",
		PromptRef:     rpc.BlamePromptRef{Available: true, Text: "Wire Gio blame modal"},
		PlanRef:       rpc.BlamePlanRef{Available: true, ItemCount: 1, Items: []rpc.BlameTodoItem{{Status: "completed", Text: "Add blame.go"}}},
	})
	h.want("Prompt snapshot", "Wire Gio blame modal", "[completed] Add blame.go")
	h.take()

	h.click("Load diff")
	diffCall := h.call(rpc.MethodBlameContextRead)
	gotDiff := params[rpc.BlameContextReadParams](t, diffCall)
	if gotDiff.IncludePrompt || gotDiff.IncludePlan || !gotDiff.IncludeDiff || gotDiff.MaxBytes != blameContextMaxBytes {
		t.Fatalf("diff BlameContextReadParams = %+v", gotDiff)
	}
	h.answer(diffCall, rpc.BlameContextReadResult{
		ApplicationID: "app-1",
		EditID:        "edit-1",
		Diffs:         []rpc.BlameDiffEntry{{Path: "internal/a.go", Op: "modify", CapturePolicy: "full", Diff: "@@ -10 +10 @@\n+added"}},
	})
	h.want("Wire Gio blame modal", "Diff context (1)", "+added")
}

func TestBlamePanelCandidateSwitchAndBackCancelPendingReadsAndSanitizeHostileText(t *testing.T) {
	h := newHarness(t)
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Main")}
	h.thread = threadA
	h.open(shell.Route{Panel: "blame", Thread: threadA})
	statusCall := h.call(rpc.MethodBlameStatus)
	h.answer(statusCall, rpc.BlameStatusResult{
		EditCount: 2, InstalledApplicationCount: 2, ApplicationCount: 2, FileCount: 1, ThreadCount: 1,
		Threads: []rpc.BlameThreadWatermark{{ThreadID: "thread-a\x1b[31m", Status: "verified", VerifiedSeq: 9, HeadSeq: 9}},
	})
	h.want("Provenance index", "Edits 2 · Installed 2/2 · Files 1", "thread-a · verified · verified 9/9")
	h.reject("\x1b")

	h.typeInto(&h.panels.blame.target, "C:\\repo\\main.go:L10-L20")
	h.press(key.NameReturn, 0)
	qCall := h.call(rpc.MethodBlameQuery)
	if got := params[rpc.BlameQueryParams](t, qCall); got.Path != "C:\\repo\\main.go" || *got.StartLine != 10 || *got.EndLine != 20 {
		t.Fatalf("Windows BlameQueryParams = %+v", got)
	}
	h.answer(qCall, sampleBlameQueryResult())
	h.click("Inspect")
	c1 := h.call(rpc.MethodChangeRead)
	h.answer(c1, sampleChangeReadResult("app-1", "edit-1"))
	h.take()

	h.click("Load prompt and plan")
	pendingPrompt := h.call(rpc.MethodBlameContextRead)
	h.running(pendingPrompt)
	h.take()

	h.click("Next candidate")
	cancels := submitted[state.CancelCall](h.intents)
	if !slices.Contains(cancels, state.CancelCall{ID: pendingPrompt.ID}) {
		t.Fatalf("Next candidate did not cancel pending prompt read %q: %v", pendingPrompt.ID, cancels)
	}
	c2 := h.call(rpc.MethodChangeRead)
	if got := params[rpc.ChangeReadParams](t, c2); got.ApplicationID != "app-2" {
		t.Fatalf("candidate 2 ChangeReadParams = %+v", got)
	}
	h.running(c2)
	h.take()

	h.click("Back to spans")
	backCancels := submitted[state.CancelCall](h.intents)
	if !slices.Contains(backCancels, state.CancelCall{ID: c2.ID}) {
		t.Fatalf("Back to spans did not cancel pending change read %q: %v", c2.ID, backCancels)
	}
	h.want("Attribution spans (2)")
}

func TestBlamePanelQuoteUsesMentionCompatibleLineSelectors(t *testing.T) {
	for _, tc := range []struct {
		name string
		span rpc.BlameSpan
		want string
	}{
		{
			name: "multiline",
			span: blamedSpan(10, 20, 0, 40),
			want: "@internal/a.go:L10-L20 inspect edit receipt app-1 (apply_patch)",
		},
		{
			name: "singleline",
			span: blamedSpan(15, 15, 0, 20),
			want: "@internal/a.go:L15 inspect edit receipt app-1 (apply_patch)",
		},
		{
			name: "bytespan",
			span: blamedSpan(0, 0, 4, 18),
			want: "@internal/a.go inspect edit receipt app-1 (apply_patch)",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertBlameQuoteForSpan(t, tc.span, tc.want)
		})
	}
}

type blameQuoteRefusalCase struct {
	name        string
	queryPath   string
	span        rpc.BlameSpan
	detailPaths []rpc.ChangePathDetail
	tool        string
	appID       string
}

func TestBlamePanelQuoteRefusesUnrepresentableOrInjectedMentionPaths(t *testing.T) {
	for _, tc := range []blameQuoteRefusalCase{
		{
			name:      "whitespace_injected_mention",
			queryPath: "decoy @.env",
			span:      blamedSpan(10, 20, 0, 40),
			tool:      "apply_patch",
			appID:     "app-1",
		},
		{
			name:      "path_with_spaces",
			queryPath: "dir/my file.go",
			span:      blamedSpan(1, 5, 0, 20),
			tool:      "apply_patch",
			appID:     "app-1",
		},
		{
			name:      "leading_space_untrimmed",
			queryPath: " .env",
			span:      blamedSpan(1, 1, 0, 10),
			tool:      "apply_patch",
			appID:     "app-1",
		},
		{
			name:      "newline_injected_mention",
			queryPath: "internal/a.go\n@.env",
			span:      blamedSpan(1, 1, 0, 10),
			tool:      "apply_patch",
			appID:     "app-1",
		},
		{
			name:      "ansi_control_in_path",
			queryPath: "internal/\x1b[31ma.go",
			span:      blamedSpan(1, 1, 0, 10),
			tool:      "apply_patch",
			appID:     "app-1",
		},
		{
			name:      "byte_span_slice_tail_collision",
			queryPath: ".env:1",
			span:      blamedSpan(0, 0, 0, 12),
			tool:      "apply_patch",
			appID:     "app-1",
		},
		{
			name:  "empty_paths",
			span:  blamedSpan(1, 2, 0, 10),
			tool:  "apply_patch",
			appID: "app-1",
		},
		{
			name:      "metadata_injected_mention",
			queryPath: "internal/a.go",
			span:      blamedSpan(1, 2, 0, 10),
			tool:      "apply_patch",
			appID:     "app-1 @.env",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertBlameQuoteRefused(t, tc)
		})
	}
}

func assertBlameQuoteRefused(t *testing.T, tc blameQuoteRefusalCase) {
	t.Helper()
	h := newHarness(t)
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Main")}
	h.thread = threadA
	h.open(shell.Route{Panel: "blame", Thread: threadA, Context: "internal/a.go"})
	qCall := h.call(rpc.MethodBlameQuery)
	h.answer(qCall, rpc.BlameQueryResult{
		Path:          tc.queryPath,
		TotalLines:    40,
		TotalBytes:    960,
		CapturePolicy: "full",
		Spans:         []rpc.BlameSpan{tc.span},
	})
	h.take()
	h.click("Inspect")
	cCall := h.call(rpc.MethodChangeRead)
	detail := sampleChangeReadResult(tc.appID, "edit-1")
	detail.Tool = tc.tool
	detail.Paths = tc.detailPaths
	h.answer(cCall, detail)
	h.take()
	h.click("Quote")
	if len(h.quotes) != 0 {
		t.Fatalf("quotes = %q, want empty", h.quotes)
	}
	if h.closed != 0 {
		t.Fatalf("closed = %d, want 0", h.closed)
	}
	h.want(messages.PanelBlameQuoteRefused)
}

func assertBlameQuoteForSpan(t *testing.T, span rpc.BlameSpan, want string) {
	t.Helper()
	h := newHarness(t)
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Main")}
	h.thread = threadA
	h.open(shell.Route{Panel: "blame", Thread: threadA, Context: "internal/a.go"})
	qCall := h.call(rpc.MethodBlameQuery)
	h.answer(qCall, rpc.BlameQueryResult{
		Path:          "internal/a.go",
		TotalLines:    40,
		TotalBytes:    960,
		CapturePolicy: "full",
		Spans:         []rpc.BlameSpan{span},
	})
	h.take()
	h.click("Inspect")
	cCall := h.call(rpc.MethodChangeRead)
	h.answer(cCall, sampleChangeReadResult("app-1", "edit-1"))
	h.take()
	h.click("Quote")
	if !slices.Equal(h.quotes, []string{want}) {
		t.Fatalf("quotes = %q, want [%q]", h.quotes, want)
	}
	if h.closed != 1 {
		t.Fatalf("closed = %d, want 1", h.closed)
	}
}

func blamedSpan(startLine, endLine, startByte, endByte int) rpc.BlameSpan {
	return rpc.BlameSpan{
		StartLine: startLine,
		EndLine:   endLine,
		StartByte: startByte,
		EndByte:   endByte,
		State:     "exact",
		Evidence:  "installed",
		Attributions: []rpc.BlameAttribution{
			{
				ApplicationID: "app-1",
				EditID:        "edit-1",
				Tool:          "apply_patch",
				Outcome:       "applied",
				Origin:        rpc.BlameOriginRef{ThreadID: "thread-a", TurnID: "turn-1", CallID: "call-1"},
			},
		},
	}
}

func sampleBlameQueryResult() rpc.BlameQueryResult {
	return rpc.BlameQueryResult{
		Path:          "internal/a.go",
		TotalLines:    40,
		TotalBytes:    960,
		CapturePolicy: "full",
		Spans: []rpc.BlameSpan{
			{
				StartLine: 1, EndLine: 9, State: "unattributed", Evidence: "none",
			},
			{
				StartLine: 10, EndLine: 20, State: "exact", Evidence: "installed",
				Attributions: []rpc.BlameAttribution{
					{ApplicationID: "app-1", EditID: "edit-1", Tool: "apply_patch", Outcome: "applied", Origin: rpc.BlameOriginRef{ThreadID: "thread-a", TurnID: "turn-1", CallID: "call-1"}},
					{ApplicationID: "app-2", EditID: "edit-2", Tool: "write_file", Outcome: "superseded", Origin: rpc.BlameOriginRef{ThreadID: "thread-a", TurnID: "turn-0", CallID: "call-0"}},
				},
			},
		},
	}
}

func sampleChangeReadResult(appID, editID string) rpc.ChangeReadResult {
	return rpc.ChangeReadResult{
		ApplicationID: appID,
		EditID:        editID,
		Origin:        rpc.BlameOriginRef{ThreadID: "thread-a", TurnID: "turn-1", CallID: "call-1"},
		Tool:          "apply_patch",
		Outcome:       "applied",
		CommitState:   "committed",
		Installed:     true,
		Paths: []rpc.ChangePathDetail{
			{Path: "internal/a.go", Op: "modify", PathState: "installed", Splices: []rpc.BlameByteSplice{{AfterOffset: 120, AfterLen: 80}}},
		},
	}
}
