//go:build gui

package panel

import (
	"fmt"
	"image"
	"strings"
	"testing"
	"time"

	"gioui.org/io/key"
	"gioui.org/io/semantic"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestPresetPanelListsAndSwitchesPreset(t *testing.T) {
	h := newHarness(t)
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Main")}
	h.thread = threadA
	h.open(shell.Route{Panel: "preset", Thread: threadA})
	listCall := h.call(rpc.MethodPresetList)
	h.answer(listCall, rpc.PresetListResult{
		Active: "balanced",
		Presets: []rpc.PresetItem{
			{Name: "balanced", Default: "claude-sonnet-4", Active: true, Builtin: true},
			{Name: "deep", Default: "claude-opus-4", Slow: "o3", Smol: "haiku"},
		},
	})
	h.want("balanced", "deep", "Active preset: balanced")
	h.choose("deep")
	h.take()
	h.click("Apply preset")
	setCall := h.call(rpc.MethodPresetSet)
	got := params[rpc.PresetSetParams](t, setCall)
	if got.Name != "deep" || got.ThreadID != threadA.Thread {
		t.Fatalf("PresetSetParams = %+v", got)
	}
	h.answer(setCall, struct{}{})
	if h.closed != 1 {
		t.Fatalf("closed = %d, want 1", h.closed)
	}
}

func TestUsagePanelDisplaysSpendAndTwentyFourProviderQuotas(t *testing.T) {
	h := newHarness(t)
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Main")}
	h.thread = threadA
	h.open(shell.Route{Panel: "usage", Thread: threadA})
	quotas := make([]rpc.ProviderQuotaSnapshot, 24)
	for i := range quotas {
		quotas[i] = rpc.ProviderQuotaSnapshot{
			Provider:  fmt.Sprintf("provider-%02d", i+1),
			Status:    "ok",
			UsedPct:   float64(i * 4),
			Remaining: "120 req",
		}
	}
	call := h.call(rpc.MethodUsageRead)
	h.answer(call, rpc.UsageReadResult{
		ReservePct:    22,
		TotalCostUSD:  "4.50",
		ThreadCostUSD: "0.75",
		Models:        []rpc.ModelSpendRow{{Provider: "anthropic", Model: "claude-sonnet-4", InputTokens: 1000, OutputTokens: 500, CostUSD: "0.75"}},
		Quotas:        quotas,
	})
	h.want("Thread $0.75", "Total $4.50", "Context reserve 22%", "Provider quotas (24)", "provider-01", "provider-24")
	h.take()
	h.click("Refresh")
	ref := params[rpc.UsageReadParams](t, h.call(rpc.MethodUsageRead))
	if !ref.Refresh {
		t.Fatal("Refresh did not set refresh=true")
	}
}

func TestFlowPanelSplitsUpdatedAndUntouchedCallersAndQuotes(t *testing.T) {
	h := newHarness(t)
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Main")}
	h.thread = threadA
	h.open(shell.Route{Panel: "flow", Thread: threadA, Context: "internal/a.go"})
	call := h.call(rpc.MethodFlowQuery)
	if got := params[rpc.FlowQueryParams](t, call); got.Path != "internal/a.go" {
		t.Fatalf("FlowQueryParams = %+v", got)
	}
	h.answer(call, rpc.FlowQueryResult{
		Symbols:   []string{"Parse"},
		Updated:   []rpc.FlowCaller{{Path: "internal/b.go", Line: 20, Symbol: "Parse", Updated: true, Snippet: "Parse(ctx, s)"}},
		Untouched: []rpc.FlowCaller{{Path: "internal/c.go", Line: 42, Symbol: "Parse", Updated: false, Snippet: "Parse(s)"}},
	})
	h.want("Untouched callers (1)", "Updated callers (1)", "internal/c.go:42", "internal/b.go:20")
	h.click("Quote")
	if len(h.quotes) != 1 || h.quotes[0] != "@internal/c.go:42 inspect untouched caller of Parse" {
		t.Fatalf("quotes = %v", h.quotes)
	}
}

func TestAgentsPanelCompilesTopologyD2WithZeroIdleFrames(t *testing.T) {
	h := newHarness(t)
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Main")}
	h.thread = threadA
	h.open(shell.Route{Panel: "agents", Thread: threadA})
	call := h.call(rpc.MethodTopologyRead)
	h.answer(call, rpc.TopologyReadResult{
		Recipe:      "diamond",
		ActiveCount: 1,
		DoneCount:   1,
		D2Source:    "direction: right\nplan -> build: needs\n",
		Nodes: []rpc.TopologyNode{
			{ID: "plan", Label: "Planner", State: "done", Model: "claude-sonnet-4"},
			{ID: "build", Label: "Builder", State: "working", Model: "gpt-5.4"},
		},
		Edges: []rpc.TopologyEdge{{From: "plan", To: "build", Kind: "needs"}},
	})
	h.want("Recipe: diamond", "Working 1 · Done 1 · Failed 0", "Wave 1 (1)", "Wave 2 (1)", "Planner", "Builder")
	if h.panels.agents.viewer.Ready() {
		t.Fatal("default Cards tab started D2 Graph compilation without opt-in")
	}
	h.wait(theme.MotionEnter)
	_, _ = h.router.WakeupTime()
	for i := range 3 {
		h.frame()
		if wake, woke := h.router.WakeupTime(); woke {
			t.Fatalf("settled Agents Cards frame %d requested an idle wakeup at %v (now=%v)", i, wake, h.now)
		}
	}
	h.click("Graph")
	if !h.waitFrame(5*time.Second, h.panels.agents.viewer.Ready) {
		t.Fatal("TopologyViewer did not compile D2 via svgrender")
	}
	h.want("Zoom out", "Zoom in", "Fit", "Drag to pan")
	h.reject(topologyRenderingMsg)
	h.wait(theme.MotionEnter)
	_, _ = h.router.WakeupTime()
	for i := range 3 {
		h.frame()
		if wake, woke := h.router.WakeupTime(); woke {
			t.Fatalf("settled Agents topology panel frame %d requested an idle wakeup at %v (now=%v)", i, wake, h.now)
		}
	}
}

func TestInspectionRefreshFailureRetainsErrorAndRecovers(t *testing.T) {
	for _, tc := range []struct {
		route                      shell.Route
		method, busy, failure      string
		target, initial, recovered any
		oldLabel, newLabel         string
	}{
		{
			shell.Route{Panel: "flow", Thread: threadA, Context: "internal/a.go"},
			rpc.MethodFlowQuery, "Checking", "Could not inspect callers: index unavailable",
			rpc.FlowQueryParams{ThreadID: threadA.Thread, Path: "internal/a.go"},
			rpc.FlowQueryResult{Untouched: []rpc.FlowCaller{{Path: "internal/c.go", Line: 42, Symbol: "Parse"}}},
			rpc.FlowQueryResult{Untouched: []rpc.FlowCaller{{Path: "internal/d.go", Line: 7, Symbol: "Parse"}}},
			"internal/c.go:42", "internal/d.go:7",
		},
		{
			shell.Route{Panel: "agents", Thread: threadA},
			rpc.MethodTopologyRead, "Refreshing", "Could not load agent topology: index unavailable",
			rpc.TopologyReadParams{ThreadID: threadA.Thread},
			rpc.TopologyReadResult{Nodes: []rpc.TopologyNode{{ID: "plan", Label: "Planner", State: "done"}}},
			rpc.TopologyReadResult{Nodes: []rpc.TopologyNode{{ID: "check", Label: "Checker", State: "done"}}},
			"Planner", "Checker",
		},
	} {
		for _, delay := range []string{"immediate", "held"} {
			t.Run(tc.route.Panel+"/"+delay, func(t *testing.T) {
				h := newHarness(t)
				h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Main")}
				h.thread = threadA
				h.open(tc.route)
				first := inspectionRead(t, h, tc.method, tc.target)
				h.answer(first, tc.initial)
				h.want(tc.oldLabel)
				h.click("Refresh")
				refresh := inspectionRead(t, h, tc.method, tc.target)
				if delay == "held" {
					h.running(refresh)
					h.settle()
					wantRefresh(t, h, tc.busy)
					h.click("Refresh")
				}
				h.fail(refresh, "index unavailable")
				wantRefresh(t, h, "")
				wantSingleLabel(t, h, tc.failure)
				h.reject(tc.oldLabel, tc.newLabel)
				h.click("Refresh")
				retry := inspectionRead(t, h, tc.method, tc.target)
				if retry.ID == refresh.ID || refresh.ID == first.ID {
					t.Fatal("a new request reused the previous read identity")
				}
				h.answer(retry, tc.recovered)
				wantRefresh(t, h, "")
				wantSingleLabel(t, h, tc.newLabel)
				h.reject(tc.failure, tc.oldLabel)
			})
		}
	}
}

func TestBtwPanelKeepsAnswersOutOfThreadHistoryAndQuotesAnswer(t *testing.T) {
	h := newHarness(t)
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Main")}
	h.thread = threadA
	h.open(shell.Route{Panel: "btw", Thread: threadA})
	h.want("Answers stay out of the thread history.")
	h.typeInto(&h.panels.btw.question, "What does this flag do?")
	h.take()
	h.click("Ask")
	call := h.call(rpc.MethodBtwAsk)
	if got := params[rpc.BtwAskParams](t, call); got.Question != "What does this flag do?" {
		t.Fatalf("BtwAskParams = %+v", got)
	}
	h.answer(call, rpc.BtwAskResult{Answer: "It enables dry-run mode.", Model: "claude-sonnet-4"})
	h.want("It enables dry-run mode.", "Answered by claude-sonnet-4")
	h.click("Quote")
	if len(h.quotes) != 1 || h.quotes[0] != "It enables dry-run mode." {
		t.Fatalf("quotes = %v", h.quotes)
	}
}

func TestUndoFilesPreviewShowsTheModeUndoSets(t *testing.T) {
	h := newHarness(t)
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Main")}
	h.thread = threadA
	h.open(shell.Route{Panel: "undo-files", Thread: threadA})
	h.answer(h.call(rpc.MethodUndoFiles), rpc.UndoFilesResult{
		TurnID: "turn-9",
		Files: []rpc.UndoFileEntry{
			{Path: "run.sh", RestoredSHA: "abcdef1234567890", Mode: "0600 -> 0755"},
			{Path: "old.sh", RestoredSHA: "1234567890abcdef", Mode: "unknown"},
		},
	})
	h.want("run.sh · abcdef123456 · mode 0600 -> 0755", "old.sh · 1234567890ab · mode unknown")
}

func TestUndoFilesPanelPreviewsDryRunThenRestoresExplicitly(t *testing.T) {
	h := newHarness(t)
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Main")}
	h.thread = threadA
	h.open(shell.Route{Panel: "undo-files", Thread: threadA})
	dryCall := h.call(rpc.MethodUndoFiles)
	if got := params[rpc.UndoFilesParams](t, dryCall); !got.DryRun {
		t.Fatalf("initial preview must pass dryRun=true: %+v", got)
	}
	h.answer(dryCall, rpc.UndoFilesResult{
		TurnID: "turn-9",
		Files:  []rpc.UndoFileEntry{{Path: "main.go", RestoredSHA: "abcdef1234567890"}},
	})
	h.want("Turn turn-9 · 1 file ready to restore", "main.go · abcdef123456")
	h.take()
	h.click("Restore files")
	applyCall := h.call(rpc.MethodUndoFiles)
	if got := params[rpc.UndoFilesParams](t, applyCall); got.DryRun || got.TurnID != "turn-9" {
		t.Fatalf("explicit restore must pass dryRun=false: %+v", got)
	}
	h.answer(applyCall, rpc.UndoFilesResult{
		TurnID: "turn-9",
		Files:  []rpc.UndoFileEntry{{Path: "main.go", RestoredSHA: "abcdef1234567890"}},
	})
	h.want("Turn turn-9 · Restored 1 file")
}

func wantRestoreDisabled(t *testing.T, h *harness, disabled bool) {
	t.Helper()
	n, ok := h.button("Restore files")
	if !ok || n.Desc.Disabled != disabled {
		t.Fatalf("Restore files present=%v disabled=%v, want disabled=%v", ok, n.Desc.Disabled, disabled)
	}
}

func staleUndoPanel(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Main")}
	h.thread = threadA
	h.open(shell.Route{Panel: "undo-files", Thread: threadA})
	h.answer(h.call(rpc.MethodUndoFiles), rpc.UndoFilesResult{
		TurnID: "turn-9",
		Files:  []rpc.UndoFileEntry{{Path: "main.go", RestoredSHA: "abcdef1234567890"}},
	})
	h.take()
	h.focus(h.panels.undoFiles.restoreBtn.Tag())
	h.press(key.NameReturn, 0)
	apply := h.call(rpc.MethodUndoFiles)
	h.calls[apply.ID] = state.CallView{ID: apply.ID, Endpoint: apply.Endpoint, Generation: 1, State: state.CallFailed, Err: rpc.NativeKind(rpc.ErrorStaleRevision)}
	h.settle()
	h.want(messages.PanelUndoPreviewStale, messages.PanelRefreshPreview)
	h.reject("stale_revision")
	wantRestoreDisabled(t, h, true)
	if !h.focused(h.panels.undoFiles.refreshBtn.Tag()) {
		t.Fatal("keyboard focus did not move to Refresh preview")
	}
	h.take()
	return h
}

func TestUndoFilesPanelStalePreviewRefreshesFromTheKeyboard(t *testing.T) {
	h := staleUndoPanel(t)
	h.press(key.NameReturn, 0)
	refresh := h.call(rpc.MethodUndoFiles)
	if got := params[rpc.UndoFilesParams](t, refresh); !got.DryRun || got.TurnID != "" || h.closed != 0 {
		t.Fatalf("refresh sent %+v and closed the panel %d times, want one dry run in place", got, h.closed)
	}
	wantRestoreDisabled(t, h, true)
	h.answer(refresh, rpc.UndoFilesResult{
		TurnID: "turn-10",
		Files:  []rpc.UndoFileEntry{{Path: "other.go", RestoredSHA: "1234567890abcdef"}},
	})
	h.want("Turn turn-10 · 1 file ready to restore", "other.go · 1234567890ab")
	h.reject(messages.PanelUndoPreviewStale, messages.PanelRefreshPreview, "main.go")
	wantRestoreDisabled(t, h, false)
	if !h.focused(h.panels.frame.dismiss.Tag()) {
		t.Fatal("keyboard focus did not move to Close after the refresh")
	}

	h.take()
	h.click("Restore files")
	if got := params[rpc.UndoFilesParams](t, h.call(rpc.MethodUndoFiles)); got.DryRun || got.TurnID != "turn-10" {
		t.Fatalf("restore after refresh sent %+v, want turn-10", got)
	}
}

func TestUndoFilesPanelRepeatedEnterAfterRefreshSendsNoRestore(t *testing.T) {
	h := staleUndoPanel(t)
	h.press(key.NameReturn, 0)
	h.answer(h.call(rpc.MethodUndoFiles), rpc.UndoFilesResult{
		TurnID: "turn-10",
		Files:  []rpc.UndoFileEntry{{Path: "other.go", RestoredSHA: "1234567890abcdef"}},
	})
	wantRestoreDisabled(t, h, false)
	h.take()
	h.press(key.NameReturn, 0)
	if got := h.methods(); len(got) != 0 || h.closed != 1 {
		t.Fatalf("repeated Enter sent %q and closed the panel %d times, want no request and one close", got, h.closed)
	}
}

func TestUndoFilesPanelEmptyRefreshFocusesClose(t *testing.T) {
	h := staleUndoPanel(t)
	h.press(key.NameReturn, 0)
	h.answer(h.call(rpc.MethodUndoFiles), rpc.UndoFilesResult{TurnID: "turn-10"})
	h.want("No restorable file snapshots are available for the latest turn.")
	wantRestoreDisabled(t, h, true)
	if !h.focused(h.panels.frame.dismiss.Tag()) {
		t.Fatal("keyboard focus did not move to Close after an empty refresh")
	}
}

func TestUndoFilesPanelFailedRefreshOffersRefreshAgain(t *testing.T) {
	h := staleUndoPanel(t)
	h.press(key.NameReturn, 0)
	failed := h.call(rpc.MethodUndoFiles)
	h.take()
	h.fail(failed, "connection lost")
	h.want("Undo preview failed: connection lost")
	h.reject("Turn turn-9", "main.go", "Try again")
	wantRestoreDisabled(t, h, true)
	n, ok := h.button(messages.PanelRefreshPreview)
	if !ok || n.Desc.Disabled || !h.focused(h.panels.undoFiles.refreshBtn.Tag()) {
		t.Fatalf("Refresh preview present=%v disabled=%v after a failed refresh, want it enabled and focused", ok, n.Desc.Disabled)
	}

	h.press(key.NameReturn, 0)
	again := h.call(rpc.MethodUndoFiles)
	if got := params[rpc.UndoFilesParams](t, again); !got.DryRun || got.TurnID != "" {
		t.Fatalf("second refresh sent %+v, want a dry run", got)
	}
	h.answer(again, rpc.UndoFilesResult{
		TurnID: "turn-10",
		Files:  []rpc.UndoFileEntry{{Path: "other.go", RestoredSHA: "1234567890abcdef"}},
	})
	h.want("Turn turn-10 · 1 file ready to restore")
	h.reject("connection lost", messages.PanelRefreshPreview)
	wantRestoreDisabled(t, h, false)
}

func TestBugPanelTwoTierLocalBundleAndConsentedSubmit(t *testing.T) {
	h := newHarness(t)
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Main")}
	h.thread = threadA
	var openedURL string
	h.panels.SetOpenLink(func(u string) error { openedURL = u; return nil })
	h.open(shell.Route{Panel: "bug", Thread: threadA})
	h.typeInto(&h.panels.bug.note, "Layout clipped on narrow screen")
	h.take()
	h.click("Create masked bundle")
	localCall := h.call(rpc.MethodBugBundle)
	if got := params[rpc.BugBundleParams](t, localCall); got.Submit || got.Note != "Layout clipped on narrow screen" {
		t.Fatalf("Tier 1 BugBundleParams = %+v", got)
	}
	h.answer(localCall, rpc.BugBundleResult{
		BundlePath:    "/tmp/dalgona-bug.json",
		IssueURL:      "https://github.com/gosuda/dalgona/issues/new?title=bug",
		RedactedCount: 4,
	})
	h.want("Bundle ready · 4 secrets masked", "/tmp/dalgona-bug.json")
	h.click("Open issue draft")
	if openedURL != "https://github.com/gosuda/dalgona/issues/new?title=bug" {
		t.Fatalf("openedURL = %q", openedURL)
	}
	h.clickNode(semantic.CheckBox, "I consent to sending the masked diagnostic bundle")
	h.take()
	h.click("Submit with consent")
	subCall := h.call(rpc.MethodBugBundle)
	if got := params[rpc.BugBundleParams](t, subCall); !got.Submit {
		t.Fatalf("Tier 2 BugBundleParams = %+v, want submit=true", got)
	}
}

func TestHandoffAndCopyPanels(t *testing.T) {
	h := newHarness(t)
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Main")}
	h.thread = threadA
	h.open(shell.Route{Panel: "handoff", Thread: threadA})
	h.typeInto(&h.panels.handoff.goal, "Finish verification")
	h.take()
	h.click("Create handoff thread")
	hoCall := h.call(rpc.MethodHandoff)
	h.answer(hoCall, rpc.HandoffResult{NewThreadID: "thread-next", Brief: "Summary brief"})
	h.want("New thread: thread-next", "Summary brief")
	h.click("Open new thread")
	if len(h.navigated) != 1 || h.navigated[0].Thread != "thread-next" {
		t.Fatalf("navigated = %+v", h.navigated)
	}

	h.open(shell.Route{Panel: "copy", Thread: threadA})
	h.take()
	h.click("Copy Markdown")
	expCall := h.call(rpc.MethodThreadExport)
	if got := params[rpc.ThreadExportParams](t, expCall); got.Format != "markdown" {
		t.Fatalf("ThreadExportParams = %+v", got)
	}
	h.answer(expCall, rpc.ThreadExportResult{Content: "# Export", Filename: "thread-a.md"})
	h.want("Copied thread-a.md")
}

func TestKeywordsPanelInspectsAndPreviewsMatches(t *testing.T) {
	h := newHarness(t)
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Main")}
	h.thread = threadA
	h.open(shell.Route{Panel: "keywords", Thread: threadA})
	kwCall := h.call("dalgona/keywords/list")
	h.answer(kwCall, []rpc.Keyword{{Word: "ultrathink", Hue: [2]int{30, 60}}})
	h.want("Active keywords (1)", "ultrathink")
	h.typeInto(&h.panels.keywords.sampleField, "please ultrathink this")
	h.take()
	h.click("Preview match")
	matchCall := h.call("dalgona/keywords/match")
	gotMatch := params[keywordMatchParams](t, matchCall)
	if gotMatch.Text != "please ultrathink this" || gotMatch.Kind != "prompt" {
		t.Fatalf("dalgona/keywords/match params = %+v", gotMatch)
	}
	h.answer(matchCall, keywordMatchResult{Matches: []keywordMatchEntry{{
		Word:    "ultrathink",
		Effort:  "max",
		Summary: "Deep reasoning mode",
	}}})
	h.want("Matched keywords (1)", "ultrathink · effort max · Deep reasoning mode")
	h.click("Insert")
	if len(h.quotes) != 1 || h.quotes[0] != "ultrathink" {
		t.Fatalf("quotes = %v, want [ultrathink]", h.quotes)
	}
}

func TestChangesPanelForwardsLiveASTSummaryAndSignatureLabel(t *testing.T) {
	h := newHarness(t)
	tv := idleThread(threadA, "Main")
	tv.Turns = []state.TurnView{{
		ID:     "turn-1",
		Status: "completed",
		Items: []state.ItemView{{
			Key:    state.ItemKey{Turn: "turn-1", Item: "fc-1"},
			Header: rpc.ItemHeader{ID: "fc-1", Type: rpc.KindFileChange},
			Changes: []rpc.FileChange{{
				Path:      "internal/a.go",
				Kind:      rpc.KindUpdate,
				Diff:      "@@ -1,2 +1,2 @@\n-func Parse(s string)\n+func Parse(ctx context.Context, s string)\n",
				Additions: 1,
				Deletions: 1,
				ASTSummary: &rpc.ASTDiffSummary{
					Path:         "internal/a.go",
					Language:     "go",
					ChangedLines: 2,
					Symbols:      []rpc.ASTSymbolDelta{{Kind: "func", Name: "Parse", Change: "signature", Line: 1}},
					CallsChanged: []string{"Parse"},
				},
			}},
		}},
	}}
	h.snap.Threads = []*state.ThreadView{tv}
	h.thread = threadA
	h.open(shell.Route{Panel: "changes", Thread: threadA})
	h.want("internal/a.go", "AST · go · signature changed Parse · 1 call")
}

func inspectionRead(t *testing.T, h *harness, method string, target any) state.Call {
	t.Helper()
	c := h.call(method)
	if c.Endpoint != threadA.Endpoint || c.Params != target || len(h.methods()) != 1 {
		t.Fatalf("expected one read of %+v on %s, got %v", target, threadA.Endpoint, h.intents)
	}
	h.take()
	return c
}

func wantRefresh(t *testing.T, h *harness, busy string) {
	t.Helper()
	n, ok := h.button("Refresh")
	if !ok || n.Desc.Disabled != (busy != "") || n.Desc.Description != busy {
		t.Fatalf("Refresh disabled=%v progress=%q, want progress %q and no other activation while busy", n.Desc.Disabled, n.Desc.Description, busy)
	}
}

func wantSingleLabel(t *testing.T, h *harness, text string) {
	t.Helper()
	matches := 0
	for _, label := range h.labels() {
		if strings.Contains(label, text) {
			matches++
		}
	}
	if matches != 1 {
		t.Fatalf("expected %q once, got %q", text, h.labels())
	}
}

func focusedFlowBounds(t *testing.T, h *harness, id platform.NodeID) image.Rectangle {
	t.Helper()
	field := h.ax.Find(t, "Symbol filter", platform.RoleTextField)
	if focus := h.ax.Tree.Snapshot().Focus(); focus != id || field.ID != id {
		t.Fatalf("focus %q and filter %q, want %q", focus, field.ID, id)
	}
	editor, found := h.node(semantic.Editor, "Symbol filter")
	title, named := h.nodeLabel("Callers")
	if !found || !named {
		t.Fatalf("incomplete Callers panel: %q", h.labels())
	}
	view := rowsViewport(t, h)
	box := editor.Desc.Bounds
	gtx := h.gtx(new(op.Ops))
	ring := box.Inset(-chrome.FocusOutset(gtx))
	if box.Empty() || !ring.In(view) || ring.Overlaps(title.Desc.Bounds) {
		t.Errorf("Symbol filter %v with ring %v not fully within %v below title %v", box, ring, view, title.Desc.Bounds)
	}
	if gap := ring.Min.Y - view.Min.Y; gap < gtx.Sp(unit.Sp(theme.SizeLabel)) {
		t.Errorf("only %d pixels above the field for its label at %v", gap, h.size)
	}
	return box
}

func TestFlowFilterResizeKeepsFocusedFieldInViewport(t *testing.T) {
	payload := rpc.FlowQueryResult{
		Symbols:   []string{"barSheenY"},
		Updated:   []rpc.FlowCaller{{Path: "internal/dalgona/gui/chrome/surface.go", Line: 92, Symbol: "barSheenY", Updated: true, Snippet: "y := barSheenY(style.Edge, border)"}},
		Untouched: []rpc.FlowCaller{{Path: "internal/dalgona/gui/shell/shell.go", Line: 451, Symbol: "FrostedBar", Snippet: "chrome.FrostedBar(gtx, style, fn)"}},
	}
	var bounds [2]image.Rectangle
	for i, delivery := range []string{"before expansion", "after expansion"} {
		t.Run(delivery, func(t *testing.T) {
			h := newHarness(t)
			h.size, h.textScale = image.Pt(320, 320), 2
			h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Polish desktop chrome surfaces")}
			h.ax = accesstest.New()
			h.thread = threadA
			h.open(shell.Route{Panel: "flow", Thread: threadA})
			h.wait(theme.MotionEnter)
			field := h.ax.Find(t, "Symbol filter", platform.RoleTextField)
			call := h.call(rpc.MethodFlowQuery)
			if i == 0 {
				h.answer(call, payload)
			}
			h.size.Y = 1600
			h.settle()
			if i == 1 {
				h.answer(call, payload)
			}
			focusedFlowBounds(t, h, field.ID)
			h.size.Y = 320
			h.settle()
			bounds[i] = focusedFlowBounds(t, h, field.ID)
		})
	}
	if bounds[0] != bounds[1] {
		t.Errorf("reply order changed filter bounds: %v versus %v", bounds[0], bounds[1])
	}
}
