//go:build gui

package guitest

import (
	"encoding/json/jsontext"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func catalog(method string) (any, bool) {
	switch method {
	case "model/list":
		return rpc.ModelListResponse{Data: fixtureModels()}, true
	case "config/read":
		return rpc.ConfigReadResponse{Config: fixtureConfig()}, true
	case "dalgona/settings/read":
		return jsontext.Value(`{"version":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","settings":[{"key":"approval","value":"ask","options":["auto","yolo","ask"]},{"key":"verbosity","value":"medium","options":["low","medium","high"]},{"key":"icons","value":"auto","options":["auto","unicode","nerd"]}]}`), true
	case rpc.MethodDeciderList:
		return rpc.DeciderListResponse{Resolved: "local/smol", Candidates: []rpc.DeciderCandidate{{Spec: "local/smol", Label: "Smol", Provider: "local", Authenticated: true}}}, true
	case "dalgona/thread/tree":
		return rpc.ThreadTreeResponse{Turns: []rpc.TreeTurn{
			{TurnID: "turn-0", Preview: "Audit chrome surface tokens"},
			{TurnID: "turn-1", ParentTurnID: "turn-0", Preview: "Verify translucent chrome", Active: true},
		}}, true
	case "dalgona/advisor/status":
		return []rpc.AdvisorState{{Name: "Reviewer", Model: "claude-opus-4", Status: "idle"}}, true
	case "dalgona/mail/status":
		return rpc.MailStatus{RunOnMail: true, Pending: 1}, true
	case "dalgona/keywords/match":
		return jsontext.Value(`{"matches":[]}`), true
	}
	return nil, false
}

func panelReply(method string) (any, bool) {
	switch method {
	case rpc.MethodAuthProviders:
		return fixtureAuthProvidersResponse(), true
	case rpc.MethodPresetList:
		return fixturePresetListResult(), true
	case rpc.MethodPresetSet:
		return fixturePresetListResult(), true
	case rpc.MethodRoleSet:
		return rpc.RoleSetResult{
			Scope: rpc.PresetScopeThread, ThreadID: ThreadID, Role: rpc.PresetRoleAdvisor,
			Model: "claude-opus-4", Effort: "high", Inherited: false, Active: "deep",
		}, true
	case rpc.MethodUsageRead:
		return fixtureUsageResult(), true
	case rpc.MethodFlowQuery:
		return rpc.FlowQueryResult{
			Symbols:   []string{"barSheenY"},
			Updated:   []rpc.FlowCaller{{Path: "internal/dalgona/gui/chrome/surface.go", Line: 92, Symbol: "barSheenY", Updated: true, Snippet: "y := barSheenY(style.Edge, border)"}},
			Untouched: []rpc.FlowCaller{{Path: "internal/dalgona/gui/shell/shell.go", Line: 451, Symbol: "FrostedBar", Updated: false, Snippet: "chrome.FrostedBar(gtx, style, fn)"}},
		}, true
	}
	return blameReply(method)
}

func blameReply(method string) (any, bool) {
	switch method {
	case rpc.MethodBlameStatus:
		return rpc.BlameStatusResult{
			EditCount: 3, InstalledApplicationCount: 3, ApplicationCount: 4, FileCount: 2, ThreadCount: 1,
			Threads: []rpc.BlameThreadWatermark{{ThreadID: ThreadID, Status: "verified", VerifiedSeq: 14, HeadSeq: 14}},
		}, true
	case rpc.MethodBlameQuery:
		return rpc.BlameQueryResult{
			Path: "internal/dalgona/gui/chrome/surface.go", TotalLines: 120, TotalBytes: 3400, CapturePolicy: "full",
			Spans: []rpc.BlameSpan{{StartLine: 10, EndLine: 20, State: "exact", Evidence: "installed", Attributions: []rpc.BlameAttribution{{ApplicationID: "app-chrome-1", EditID: "edit-chrome-1", Tool: "apply_patch", Outcome: "applied", Origin: rpc.BlameOriginRef{ThreadID: ThreadID, TurnID: "turn-1", CallID: "call-1"}}}}},
		}, true
	case rpc.MethodChangeRead:
		return rpc.ChangeReadResult{
			ApplicationID: "app-chrome-1", EditID: "edit-chrome-1", Tool: "apply_patch", Outcome: "applied", CommitState: "committed", Installed: true,
			Origin: rpc.BlameOriginRef{ThreadID: ThreadID, TurnID: "turn-1", CallID: "call-1"},
			Paths:  []rpc.ChangePathDetail{{Path: "internal/dalgona/gui/chrome/surface.go", Op: "modify", PathState: "installed"}},
		}, true
	case rpc.MethodBlameContextRead:
		return rpc.BlameContextReadResult{
			ApplicationID: "app-chrome-1", EditID: "edit-chrome-1",
			PromptRef: rpc.BlamePromptRef{Available: true, Text: "Verify translucent chrome"},
		}, true
	}
	return nil, false
}

func toolReply(method string) (any, bool) {
	switch method {
	case rpc.MethodTopologyRead:
		return fixtureTopologyResult(), true
	case rpc.MethodRecipeRun:
		return rpc.RecipeRunResult{
			RunID: "run-render-1", ThreadID: ThreadID, Target: "boost", Status: rpc.RecipeRunStatusStarted,
		}, true
	case rpc.MethodBtwAsk:
		return rpc.BtwAskResult{Answer: "FrostedBar blends Surface at 95% opacity over the canvas.", Model: "claude-sonnet-4"}, true
	case rpc.MethodUndoFiles:
		return rpc.UndoFilesResult{TurnID: "turn-1", Files: []rpc.UndoFileEntry{{Path: "internal/dalgona/gui/chrome/surface.go", RestoredSHA: "b0c531dc68da"}}}, true
	case rpc.MethodBugBundle:
		return rpc.BugBundleResult{BundlePath: "/tmp/dalgona-bug-bundle.json", IssueURL: "https://github.com/gosuda/dalgona/issues/new", RedactedCount: 2, Digest: strings.Repeat("a", 64), Title: "[dalgona] masked diagnostic report", Body: "## Summary\n- Synthetic gallery report."}, true
	case rpc.MethodThreadExport:
		return rpc.ThreadExportResult{Content: "# Thread export\n", Filename: "thread-gui-polish.md"}, true
	case "dalgona/keywords/list":
		return []rpc.Keyword{{Word: "verify", Hue: [2]int{30, 50}}}, true
	}
	return nil, false
}
