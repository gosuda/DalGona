//go:build gui

package assistant

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
)

func blameCases() []cases.Case {
	statusCall := func(result any) exchange {
		return call(rpc.MethodBlameStatus, rpc.BlameStatusParams{ThreadID: guitest.ThreadID}, result)
	}
	fault := statusCall(&rpc.RPCError{Code: rpc.CodeInternal, Message: "Provenance index unavailable"})
	emptyStatus := rpc.BlameStatusResult{ThreadCount: 0}
	out := []cases.Case{
		blame.screen("loading", "status", "Reading workspace provenance status", script(statusCall(pending{})), func(t *testing.T, r *guitest.Rig) {
			must(t, r.WaitBusy("Refresh", "Checking"))
		}),
		blame.screen("failed", "refresh-offered", "Could not load agent blame", script(fault), func(t *testing.T, r *guitest.Rig) {
			panelError(t, r, "Could not load agent blame: Provenance index unavailable")
			button(t, r, "Refresh", enabled)
		}),
		blame.screen("empty", "refresh", "No verified thread journals recorded in this workspace yet", script(fault, statusCall(emptyStatus)), func(t *testing.T, r *guitest.Rig) {
			awaitInspection(t, r, "Could not load agent blame", "Reading workspace provenance status")
			readPanel(t, r, "Could not load agent blame")
			click(t, r, "Refresh")
			awaitInspection(t, r, "No verified thread journals recorded in this workspace yet", "Could not load agent blame", "Reading workspace provenance status")
			readPanel(t, r, "No verified thread journals recorded in this workspace yet")
			button(t, r, "Refresh", enabled)
		}),
		blame.screen("status", "ready", "Provenance index", nil, func(t *testing.T, r *guitest.Rig) {
			readPanel(t, r, "Edits 3 · Installed 3/4 · Files 2", "thread-gui-polish · verified · verified 14/14")
			button(t, r, "Refresh", enabled)
		}),
	}
	out = append(out, blameQueryAndDetailCases()...)
	return out
}

func blameQueryAndDetailCases() []cases.Case {
	const targetPath = "internal/dalgona/gui/chrome/surface.go"
	statusReady := call(rpc.MethodBlameStatus, rpc.BlameStatusParams{ThreadID: guitest.ThreadID}, fixtureBlameStatus())
	queryReady := blameQueryExchange(targetPath, 10, 20, fixtureBlameQuery(targetPath))
	changeReady := call(rpc.MethodChangeRead, rpc.ChangeReadParams{ApplicationID: "app-chrome-1"}, fixtureChangeRead(targetPath))
	promptReady := call(rpc.MethodBlameContextRead, rpc.BlameContextReadParams{
		ApplicationID: "app-chrome-1", IncludePrompt: true, IncludePlan: true, MaxBytes: 65536,
	}, rpc.BlameContextReadResult{
		ApplicationID: "app-chrome-1", EditID: "edit-chrome-1",
		PromptRef: rpc.BlamePromptRef{Available: true, Text: "Refine FrostedBar sheen"},
		PlanRef:   rpc.BlamePlanRef{Available: true, ItemCount: 1, Items: []rpc.BlameTodoItem{{Status: "completed", Text: "Verify contrast"}}},
	})
	diffReady := call(rpc.MethodBlameContextRead, rpc.BlameContextReadParams{
		ApplicationID: "app-chrome-1", IncludeDiff: true, MaxBytes: 65536,
	}, rpc.BlameContextReadResult{
		ApplicationID: "app-chrome-1", EditID: "edit-chrome-1",
		Diffs: []rpc.BlameDiffEntry{{Path: targetPath, Op: "modify", CapturePolicy: "full", Diff: "@@ -10 +10 @@\n+sheen"}},
	})
	return []cases.Case{
		blame.screen("spans", "query", "Attribution spans (2)", script(statusReady, queryReady), func(t *testing.T, r *guitest.Rig) {
			readPanel(t, r, "Provenance index")
			edit(t, r, "File or path:L1-L2", targetPath+":L10-L20")
			must(t, r.Key(key.NameReturn, 0))
			readPanel(t, r, "Attribution spans (2)", "L10–L20 · exact (installed) · apply_patch · app-chrome-1")
			button(t, r, "Inspect", enabled)
		}),
		blame.screen("detail", "lazy-context", "Receipt candidate 1/1", script(statusReady, queryReady, changeReady, promptReady, diffReady), exerciseBlameDetail),
	}
}

func exerciseBlameDetail(t *testing.T, r *guitest.Rig) {
	t.Helper()
	const targetPath = "internal/dalgona/gui/chrome/surface.go"
	readPanel(t, r, "Provenance index")
	edit(t, r, "File or path:L1-L2", targetPath+":L10-L20")
	must(t, r.Key(key.NameReturn, 0))
	readPanel(t, r, "Attribution spans (2)")
	click(t, r, "Inspect")
	readPanel(t, r, "Receipt candidate 1/1", "Application app-chrome-1 · Edit edit-chrome-1")
	if r.HasLabel("Prompt snapshot") || r.HasLabel("Diff context") {
		t.Fatal("receipt inspection loaded context before opt-in")
	}
	click(t, r, "Load prompt and plan")
	readPanel(t, r, "Prompt snapshot", "Refine FrostedBar sheen", "[completed] Verify contrast")
	click(t, r, "Load diff")
	readPanel(t, r, "Diff context (1)", "+sheen")
}

func blameQueryExchange(path string, startLine, endLine int, result any) exchange {
	return exchange{rpc.MethodBlameQuery, func(_ context.Context, raw jsontext.Value) (any, error) {
		var got rpc.BlameQueryParams
		if err := json.Unmarshal(raw, &got); err != nil {
			return nil, err
		}
		if got.ThreadID != guitest.ThreadID || got.Path != path || got.StartLine == nil || *got.StartLine != startLine || got.EndLine == nil || *got.EndLine != endLine {
			return nil, fmt.Errorf("BlameQueryParams = %+v", got)
		}
		return result, nil
	}}
}

func fixtureBlameStatus() rpc.BlameStatusResult {
	return rpc.BlameStatusResult{
		EditCount:                 3,
		InstalledApplicationCount: 3,
		ApplicationCount:          4,
		FileCount:                 2,
		ThreadCount:               1,
		Threads: []rpc.BlameThreadWatermark{
			{ThreadID: guitest.ThreadID, Status: "verified", VerifiedSeq: 14, HeadSeq: 14},
		},
	}
}

func fixtureBlameQuery(path string) rpc.BlameQueryResult {
	return rpc.BlameQueryResult{
		Path:          path,
		TotalLines:    120,
		TotalBytes:    3400,
		CapturePolicy: "full",
		Spans: []rpc.BlameSpan{
			{StartLine: 1, EndLine: 9, State: "unattributed", Evidence: "none"},
			{
				StartLine: 10, EndLine: 20, State: "exact", Evidence: "installed",
				Attributions: []rpc.BlameAttribution{{
					ApplicationID: "app-chrome-1", EditID: "edit-chrome-1", Tool: "apply_patch", Outcome: "applied",
					Origin: rpc.BlameOriginRef{ThreadID: guitest.ThreadID, TurnID: "turn-1", CallID: "call-1"},
				}},
			},
		},
	}
}

func fixtureChangeRead(path string) rpc.ChangeReadResult {
	return rpc.ChangeReadResult{
		ApplicationID: "app-chrome-1",
		EditID:        "edit-chrome-1",
		Origin:        rpc.BlameOriginRef{ThreadID: guitest.ThreadID, TurnID: "turn-1", CallID: "call-1"},
		Tool:          "apply_patch",
		Outcome:       "applied",
		CommitState:   "committed",
		Installed:     true,
		Paths: []rpc.ChangePathDetail{
			{Path: path, Op: "modify", PathState: "installed", Splices: []rpc.BlameByteSplice{{AfterOffset: 80, AfterLen: 42}}},
		},
	}
}
