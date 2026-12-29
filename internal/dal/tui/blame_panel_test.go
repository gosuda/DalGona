package tui

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type blameTestCaller struct {
	humaneCaller
	fileHits     []fileHit
	blameStatus  rpc.BlameStatusResult
	blameQuery   rpc.BlameQueryResult
	changesByApp map[string]rpc.ChangeReadResult
	contextByApp map[string]rpc.BlameContextReadResult
}

func (c *blameTestCaller) Call(ctx context.Context, method string, params, result any) error {
	c.calls = append(c.calls, callRecord{method: method, params: params})
	switch method {
	case "fuzzyFileSearch":
		c.calls = c.calls[:len(c.calls)-1]
		result.(*fileSearchReply).Files = c.fileHits
		return nil
	case rpc.MethodSymbolSearch:
		c.calls = c.calls[:len(c.calls)-1]
		return nil
	case rpc.MethodBlameStatus:
		*result.(*rpc.BlameStatusResult) = c.blameStatus
		return nil
	case rpc.MethodBlameQuery:
		*result.(*rpc.BlameQueryResult) = c.blameQuery
		return nil
	case rpc.MethodChangeRead:
		p := params.(rpc.ChangeReadParams)
		*result.(*rpc.ChangeReadResult) = c.changesByApp[p.ApplicationID]
		return nil
	case rpc.MethodBlameContextRead:
		p := params.(rpc.BlameContextReadParams)
		*result.(*rpc.BlameContextReadResult) = filterBlameContextReply(c.contextByApp[p.ApplicationID], p)
		return nil
	default:
		c.calls = c.calls[:len(c.calls)-1]
		return c.humaneCaller.Call(ctx, method, params, result)
	}
}

func filterBlameContextReply(src rpc.BlameContextReadResult, p rpc.BlameContextReadParams) rpc.BlameContextReadResult {
	out := rpc.BlameContextReadResult{
		SchemaVersion: src.SchemaVersion,
		EditID:        src.EditID,
		ApplicationID: src.ApplicationID,
		WorkspaceID:   src.WorkspaceID,
		ToolCallRef:   src.ToolCallRef,
	}
	if p.IncludePrompt {
		out.PromptRef = src.PromptRef
	}
	if p.IncludePlan {
		out.PlanRef = src.PlanRef
	}
	if p.IncludeDiff && !p.IncludePrompt {
		out.Diffs = src.Diffs
	}
	return out
}

func (c *blameTestCaller) calledMethods() []string {
	out := make([]string, len(c.calls))
	for i, rec := range c.calls {
		out[i] = rec.method
	}
	return out
}

func newBlameFixtureCaller() *blameTestCaller {
	return &blameTestCaller{
		blameStatus: rpc.BlameStatusResult{
			SchemaVersion:             1,
			ThreadCount:               3,
			DamagedThreadCount:        1,
			EditCount:                 5,
			ApplicationCount:          4,
			InstalledApplicationCount: 3,
			VersionCount:              4,
			FileCount:                 2,
			AliasCount:                1,
			Threads: []rpc.BlameThreadWatermark{
				{ThreadID: "th-damaged", Status: "damaged", HeadSeq: 9, VerifiedSeq: 8, DamagedSeq: 9},
			},
			AliasWatermark: rpc.BlameAliasWatermark{Status: "ok", VerifiedSeq: 2, AliasCount: 1},
		},
		blameQuery: rpc.BlameQueryResult{
			SchemaVersion: 1,
			WorkspaceID:   "ws-1",
			TargetKind:    "worktree",
			Path:          "src/main.go",
			TotalLines:    20,
			TotalBytes:    410,
			CapturePolicy: "full",
			Spans: []rpc.BlameSpan{
				{
					StartByte: 0, EndByte: 200, StartLine: 1, EndLine: 10,
					State: "ambiguous", Evidence: "correspondence",
					Attributions: []rpc.BlameAttribution{
						{EditID: "ed-1", ApplicationID: "app-1", Tool: "patch\x1b[31m", Outcome: "complete", Origin: rpc.BlameOriginRef{ThreadID: "th-alpha123456789", StartSeq: 4}},
						{EditID: "ed-2", ApplicationID: "app-2", Tool: "rewrite", Outcome: "complete", Origin: rpc.BlameOriginRef{ThreadID: "th-beta", StartSeq: 8}},
					},
				},
				{
					StartByte: 200, EndByte: 410, StartLine: 11, EndLine: 20,
					State: "withheld", Evidence: "excluded_path", Reason: "matched provenance-ignore",
				},
			},
		},
		changesByApp: map[string]rpc.ChangeReadResult{
			"app-1": {
				SchemaVersion: 1, EditID: "ed-1", ApplicationID: "app-1", WorkspaceID: "ws-1",
				Origin: rpc.BlameOriginRef{ThreadID: "th-alpha", TurnID: "tu-1", CallID: "call-1", StartSeq: 4},
				Tool:   "patch", Style: "replace", Outcome: "complete", CommitState: "complete", Installed: true,
				Paths: []rpc.ChangePathDetail{{Path: "src/main.go", Op: "update", PathState: "after", Installed: true, TotalBytes: 200, CapturePolicy: "full"}},
			},
			"app-2": {
				SchemaVersion: 1, EditID: "ed-2", ApplicationID: "app-2", WorkspaceID: "ws-1",
				Origin: rpc.BlameOriginRef{ThreadID: "th-beta", TurnID: "tu-2", CallID: "call-2", StartSeq: 8},
				Tool:   "rewrite", Outcome: "complete", CommitState: "complete", Installed: true,
				Paths: []rpc.ChangePathDetail{{Path: "src/main.go", Op: "update", PathState: "after", Installed: true, TotalBytes: 200, CapturePolicy: "full"}},
			},
		},
		contextByApp: map[string]rpc.BlameContextReadResult{
			"app-1": {
				SchemaVersion: 1, EditID: "ed-1", ApplicationID: "app-1", WorkspaceID: "ws-1",
				PromptRef:   rpc.BlamePromptRef{Available: true, Bytes: 19, Text: "harden parser spans"},
				PlanRef:     rpc.BlamePlanRef{Available: true, ItemCount: 1, Items: []rpc.BlameTodoItem{{Status: "completed", Text: "update main.go"}}},
				ToolCallRef: rpc.BlameToolCallRef{ThreadID: "th-alpha", Tool: "patch", Outcome: "complete"},
				Diffs:       []rpc.BlameDiffEntry{{Path: "src/main.go", Op: "update", CapturePolicy: "full", Diff: "@@ -1 +1 @@\n-old\n+new"}},
			},
		},
	}
}

func TestBlamePanelStatusAndInlinePathPrompt(t *testing.T) {
	t.Parallel()
	caller := newBlameFixtureCaller()
	m := humaneModel(t, caller, "/work")

	m, cmd := submitSlash(t, m, "/blame")
	m = runCommand(t, m, cmd, "/blame produced no command")
	if !slices.Equal(caller.calledMethods(), []string{rpc.MethodBlameStatus}) {
		t.Fatalf("initial /blame calls = %v, want only blame/status", caller.calledMethods())
	}
	assertContains(t, dockText(m), "Agent blame · status", "1 damaged", "th-damaged")

	m, _ = drive(t, m, press('o', 0, "o"))
	if !m.infoTyping() {
		t.Fatal("pressing o in blame status did not enter path input mode")
	}
	for _, r := range "src/main.go:L1-10" {
		m, _ = drive(t, m, press(r, 0, string(r)))
	}
	m, cmd = drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runCommand(t, m, cmd, "submitting path produced no query command")

	last := caller.calls[len(caller.calls)-1]
	qp, ok := last.params.(rpc.BlameQueryParams)
	if last.method != rpc.MethodBlameQuery || !ok || qp.Path != "src/main.go" || *qp.StartLine != 1 || *qp.EndLine != 10 {
		t.Fatalf("blame query call = %#v", last)
	}
}

func TestBlamePanelLazyDrillDownAndCandidateStepping(t *testing.T) {
	t.Parallel()
	caller := newBlameFixtureCaller()
	m := humaneModel(t, caller, "/work")

	m, cmd := submitSlash(t, m, "/blame src/main.go")
	m = runCommand(t, m, cmd, "/blame src/main.go produced no command")
	rendered := dockText(m)
	if strings.Contains(rendered, "\x1b[31m") {
		t.Fatalf("unsanitized escape sequence leaked into dock: %q", rendered)
	}
	assertContains(t, rendered, "[ambiguous]", "+1 more", "[withheld]")
	if slices.Contains(caller.calledMethods(), rpc.MethodChangeRead) || slices.Contains(caller.calledMethods(), rpc.MethodBlameContextRead) {
		t.Fatalf("span list leaked eager calls: %v", caller.calledMethods())
	}

	m = verifyLazyDetailAndContextKeys(t, m, caller)
	verifyCandidateSwitchAndBackToSpans(t, m, caller)
}

func assertContextCallFlags(t *testing.T, p rpc.BlameContextReadParams, wantPrompt, wantDiff bool) {
	t.Helper()
	if p.IncludePrompt != wantPrompt || p.IncludePlan != wantPrompt || p.IncludeDiff != wantDiff || p.MaxBytes != blameDefaultMaxBytes {
		t.Fatalf("context params = %+v, want prompt=%t diff=%t", p, wantPrompt, wantDiff)
	}
}

func verifyLazyDetailAndContextKeys(t *testing.T, m model, caller *blameTestCaller) model {
	t.Helper()
	caller.calls = nil
	m, cmd := drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runCommand(t, m, cmd, "Enter on attributed span produced no change/read")
	if !slices.Equal(caller.calledMethods(), []string{rpc.MethodChangeRead}) {
		t.Fatalf("Enter on span called %v, want only dalgona/change/read", caller.calledMethods())
	}
	assertContains(t, dockText(m), "Edit receipt · app-1", "Candidate 1 of 2", "press p to load", "press d to load")

	m, cmd = drive(t, m, press('p', 0, "p"))
	m = runCommand(t, m, cmd, "pressing p produced no context/read")
	cp := caller.calls[len(caller.calls)-1].params.(rpc.BlameContextReadParams)
	assertContextCallFlags(t, cp, true, false)
	assertContains(t, dockText(m), "harden parser spans", "[completed] update main.go")

	m, cmd = drive(t, m, press('d', 0, "d"))
	m = runCommand(t, m, cmd, "pressing d produced no context/read")
	dp := caller.calls[len(caller.calls)-1].params.(rpc.BlameContextReadParams)
	assertContextCallFlags(t, dp, false, true)
	assertContains(t, dockText(m), "harden parser spans", "[completed] update main.go", "@@ -1 +1 @@")
	return m
}

func TestBlamePanelDiffThenPromptPreservesBothSections(t *testing.T) {
	t.Parallel()
	caller := newBlameFixtureCaller()
	m := humaneModel(t, caller, "/work")

	m, cmd := submitSlash(t, m, "/blame src/main.go")
	m = runCommand(t, m, cmd, "/blame src/main.go produced no command")
	m, cmd = drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runCommand(t, m, cmd, "Enter on span produced no change/read")

	m, cmd = drive(t, m, press('d', 0, "d"))
	m = runCommand(t, m, cmd, "pressing d produced no context/read")
	dp := caller.calls[len(caller.calls)-1].params.(rpc.BlameContextReadParams)
	assertContextCallFlags(t, dp, false, true)
	assertContains(t, dockText(m), "@@ -1 +1 @@", "press p to load")

	m, cmd = drive(t, m, press('p', 0, "p"))
	m = runCommand(t, m, cmd, "pressing p produced no context/read")
	cp := caller.calls[len(caller.calls)-1].params.(rpc.BlameContextReadParams)
	assertContextCallFlags(t, cp, true, false)
	assertContains(t, dockText(m), "harden parser spans", "[completed] update main.go", "@@ -1 +1 @@")
}

func verifyCandidateSwitchAndBackToSpans(t *testing.T, m model, caller *blameTestCaller) {
	t.Helper()
	caller.calls = nil
	m, cmd := drive(t, m, press(']', 0, "]"))
	m = runCommand(t, m, cmd, "pressing ] produced no candidate change/read")
	if !slices.Equal(caller.calledMethods(), []string{rpc.MethodChangeRead}) {
		t.Fatalf("candidate step calls = %v, want only change/read", caller.calledMethods())
	}
	assertContains(t, dockText(m), "Edit receipt · app-2", "Candidate 2 of 2")

	caller.calls = nil
	m, _ = drive(t, m, press('b', 0, "b"))
	if len(caller.calls) != 0 {
		t.Fatalf("returning to cached span list made unexpected RPC calls: %v", caller.calledMethods())
	}
	assertContains(t, dockText(m), "Agent blame · src/main.go", "[ambiguous]")
}

func TestBlameSlashPathCompletionInsertsBarePath(t *testing.T) {
	t.Parallel()
	caller := &fileSearchCaller{hits: []fileHit{{Path: "src/blame_target.go"}}}
	m := newTestModel(caller, Options{Cwd: "/work"})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})

	m, command := typeCommand(t, m, "/blame sr")
	m = runFileSearch(t, m, command)
	if popup := m.input.popup; popup == nil || popup.kind != popupFile || !popup.barePath || len(popup.items) != 1 {
		t.Fatalf("popup for /blame sr = %+v, want barePath popupFile with 1 item", popup)
	}
	m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyTab})
	if got := m.input.composer.Expanded(); got != "/blame src/blame_target.go " {
		t.Fatalf("completed /blame draft = %q, want %q", got, "/blame src/blame_target.go ")
	}
}

func TestBlamePanelIgnoresStaleRepliesAfterClose(t *testing.T) {
	t.Parallel()
	caller := newBlameFixtureCaller()
	m := humaneModel(t, caller, "/work")

	m, _ = submitSlash(t, m, "/blame src/main.go")
	seq := m.info.seq
	m, _ = drive(t, m, press(tea.KeyEsc, 0, ""))
	if m.info != nil {
		t.Fatalf("Esc did not close blame panel: %+v", m.info)
	}
	for _, op := range []string{"blameQuery", "blameChange", "blameContext"} {
		m, _ = drive(t, m, resultMsg{op: op, seq: seq, err: errors.New("stale failure")})
		if m.info != nil {
			t.Fatalf("stale failed %s reopened info panel: %+v", op, m.info)
		}
	}
}

func TestBlamePanelIgnoresStaleRepliesAfterPanelSwitch(t *testing.T) {
	t.Parallel()
	caller := newBlameFixtureCaller()
	m := humaneModel(t, caller, "/work")

	m, _ = submitSlash(t, m, "/blame src/main.go")
	staleSeq := m.info.seq
	m, _ = drive(t, m, press(tea.KeyEsc, 0, ""))
	m, _ = submitSlash(t, m, "/bug")
	if m.info == nil || m.info.kind != infoBug {
		t.Fatalf("expected /bug info panel, got %+v", m.info)
	}
	wantActions := slices.Clone(m.info.actions)
	for _, op := range []string{"blameQuery", "blameChange", "blameContext"} {
		m, _ = drive(t, m, resultMsg{op: op, seq: staleSeq, err: errors.New("stale failure")})
		if !slices.Equal(m.info.actions, wantActions) {
			t.Fatalf("stale %s mutated active panel actions: %v", op, m.info.actions)
		}
	}
}

func TestParseBlameTargetParamsPreservesWindowsDriveLetters(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		arg       string
		wantPath  string
		wantLines [2]int
	}{
		{arg: `C:\work\main.go`, wantPath: `C:\work\main.go`},
		{arg: `C:/work/main.go`, wantPath: `C:/work/main.go`},
		{arg: `C:\work\main.go:L5-12`, wantPath: `C:\work\main.go`, wantLines: [2]int{5, 12}},
		{arg: `d:/repo/pkg/a.go:8`, wantPath: `d:/repo/pkg/a.go`, wantLines: [2]int{8, 8}},
	} {
		p, err := parseBlameTargetParams(`C:\work`, "th-1", tc.arg)
		if err != nil || p.Path != tc.wantPath {
			t.Fatalf("parseBlameTargetParams(%q) = (%+v, %v), want path %q", tc.arg, p, err, tc.wantPath)
		}
		assertParsedLineBounds(t, tc.arg, p, tc.wantLines)
	}
	if _, err := parseBlameTargetParams(`C:\work`, "th-1", `C:\work\main.go:notarange`); err == nil {
		t.Fatal("expected invalid range suffix after Windows path to fail")
	}
}

func assertParsedLineBounds(t *testing.T, arg string, p rpc.BlameQueryParams, want [2]int) {
	t.Helper()
	if want[0] == 0 {
		if p.StartLine != nil || p.EndLine != nil {
			t.Fatalf("parseBlameTargetParams(%q) unexpected lines: %+v", arg, p)
		}
		return
	}
	if p.StartLine == nil || p.EndLine == nil || *p.StartLine != want[0] || *p.EndLine != want[1] {
		t.Fatalf("parseBlameTargetParams(%q) lines = (%v, %v), want %v", arg, p.StartLine, p.EndLine, want)
	}
}

func TestBlameSlashStatusPassesThroughEnter(t *testing.T) {
	t.Parallel()
	for _, hits := range [][]fileHit{nil, {{Path: "pkg/status.go"}}} {
		caller := newBlameFixtureCaller()
		caller.fileHits = hits
		m := humaneModel(t, caller, "/work")
		m, searchCmd := typeCommand(t, m, "/blame status")
		m = runFileSearch(t, m, searchCmd)
		m, cmd := drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
		if m.input.popup != nil {
			t.Fatalf("Enter on /blame status left popup open: %+v", m.input.popup)
		}
		m = runCommand(t, m, cmd, "Enter on /blame status produced no command")
		assertContains(t, dockText(m), "Agent blame · status")
		if !slices.Equal(caller.calledMethods(), []string{rpc.MethodBlameStatus}) {
			t.Fatalf("/blame status calls = %v, want only blame/status", caller.calledMethods())
		}
	}
}

func TestBlameSlashUnmatchedPathPassesThroughEnter(t *testing.T) {
	t.Parallel()
	caller := newBlameFixtureCaller()
	m := humaneModel(t, caller, "/work")
	m, searchCmd := typeCommand(t, m, "/blame missing/unindexed.go:L4-8")
	m = runFileSearch(t, m, searchCmd)
	if m.input.popup == nil || len(m.input.popup.items) != 0 {
		t.Fatalf("expected empty file popup before Enter, got %+v", m.input.popup)
	}
	m, cmd := drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runCommand(t, m, cmd, "Enter on unmatched /blame path produced no command")
	assertContains(t, dockText(m), "Agent blame · src/main.go")
	last := caller.calls[len(caller.calls)-1]
	qp, ok := last.params.(rpc.BlameQueryParams)
	if last.method != rpc.MethodBlameQuery || !ok || qp.Path != "missing/unindexed.go" {
		t.Fatalf("unmatched /blame Enter call = %#v", last)
	}
	assertParsedLineBounds(t, "/blame missing/unindexed.go:L4-8", qp, [2]int{4, 8})
}
