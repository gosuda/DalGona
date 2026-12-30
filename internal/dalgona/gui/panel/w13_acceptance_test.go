//go:build gui

package panel

import (
	"image"
	"slices"
	"strings"
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func changesTwoFiles(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	h.docked = true
	h.size = image.Pt(480, 820)
	h.thread = threadA
	tv := idleThread(threadA, "Parser work")
	tv.Turns = []state.TurnView{
		{ID: "turn-1", Items: []state.ItemView{{
			Key:     state.ItemKey{Turn: "turn-1", Item: "item-1"},
			Header:  rpc.ItemHeader{ID: "item-1", Type: rpc.KindFileChange},
			Changes: []rpc.FileChange{{Path: "internal/gui/surface.go", Kind: rpc.KindUpdate, Diff: samplePatchA, Additions: 2, Deletions: 1}},
		}}},
		{ID: "turn-2", Items: []state.ItemView{{
			Key:     state.ItemKey{Turn: "turn-2", Item: "item-2"},
			Header:  rpc.ItemHeader{ID: "item-2", Type: rpc.KindFileChange},
			Changes: []rpc.FileChange{{Path: "cmd/dalgona/main.go", Kind: rpc.KindAdd, Diff: samplePatchB, Additions: 1, Deletions: 0}},
		}}},
	}
	h.snap.Threads = []*state.ThreadView{tv}
	h.open(shell.Route{Panel: "changes", Thread: threadA})
	h.want("1/2", "internal/gui/surface.go", "cmd/dalgona/main.go")
	if got := h.take(); len(got) != 0 {
		t.Fatalf("opening a local diff dispatched %v", got)
	}
	return h
}

func requireNoReviewStart(t *testing.T, h *harness, step string) {
	t.Helper()
	for _, c := range submitted[state.Call](h.take()) {
		if c.Method == "review/start" {
			t.Fatalf("%s dispatched a review/start call", step)
		}
	}
}

func TestInspectingDiffNeverStartsReview(t *testing.T) {
	h := changesTwoFiles(t)
	h.click("Next")
	h.want("2/2", "package main")
	requireNoReviewStart(t, h, "Next")
	h.click("Split")
	if !h.changes.panel.split {
		t.Fatal("clicking Split did not enable split diff mode")
	}
	requireNoReviewStart(t, h, "Split")
	h.click("Unified")
	h.press(key.NameLeftArrow, 0)
	h.want("1/2")
	requireNoReviewStart(t, h, "Unified and arrows")
	h.click("Quote")
	if len(h.quotes) != 1 || !strings.Contains(h.quotes[0], "internal/gui/surface.go") {
		t.Fatalf("Quote emitted %+v, want the inspected diff for surface.go", h.quotes)
	}
	requireNoReviewStart(t, h, "Quote")
}

func TestReviewTargetSelectionNeverStartsReview(t *testing.T) {
	h := threadPanel(t, "review", "")
	h.take()
	h.choose("Commit")
	h.typeInto(&h.panels.review.commit, "abc1234")
	requireNoReviewStart(t, h, "choosing and filling a target")
	h.click("Start review")
	call := h.call("review/start")
	if p := params[rpc.ReviewStartParams](t, call); p.Target.Type != reviewCommit || p.Target.SHA != "abc1234" {
		t.Fatalf("Start review sent %+v, want the chosen commit target", p.Target)
	}
}

func clearEmptyChangesFilter(t *testing.T, h *harness) {
	t.Helper()
	ed := h.changes.panel.filter.Ensure()
	h.focus(ed.Tag())
	h.router.Queue(key.EditEvent{Text: "m"}, key.SelectionEvent{Start: 1, End: 1})
	h.settle()
	h.want("1/1", "package main")
	h.reject("if ready")
	h.router.Queue(key.EditEvent{Range: key.Range{Start: 1, End: 1}, Text: "x"}, key.SelectionEvent{Start: 2, End: 2})
	h.settle()
	h.want("Clear the filter", "0/0")
	h.reject("internal/gui/surface.go", "cmd/dalgona/main.go", "if ready", "package main")
	for _, action := range []string{"Quote", "Callers", "Blame"} {
		if _, ok := h.button(action); ok {
			t.Fatalf("%s stayed available without a selected diff", action)
		}
	}
	h.focus(ed.Tag())
	h.router.Queue(key.EditEvent{Range: key.Range{Start: 0, End: 2}, Text: ""}, key.SelectionEvent{Start: 0, End: 0})
	h.settle()
	h.want("internal/gui/surface.go", "cmd/dalgona/main.go")
	h.reject("Clear the filter")
	for _, action := range []string{"Quote", "Callers", "Blame"} {
		if _, ok := h.button(action); !ok {
			t.Fatalf("%s did not return after clearing the filter", action)
		}
	}
	if got := h.take(); len(got) != 0 {
		t.Fatalf("filtering a local diff dispatched %v", got)
	}
}

func TestChangesFilterRecoveryRestoresFilesAndActions(t *testing.T) {
	h := changesTwoFiles(t)
	clearEmptyChangesFilter(t, h)
	h.want("1/2", "if ready")
	h.reject("package main")
}

func TestChangesFilterRecoveryRestoresSecondFile(t *testing.T) {
	h := changesTwoFiles(t)
	h.click("Next")
	h.want("2/2", "package main")
	clearEmptyChangesFilter(t, h)
	h.want("2/2", "package main")
	h.reject("if ready")
	h.click("Quote")
	if len(h.quotes) != 1 || !strings.Contains(h.quotes[0], "`cmd/dalgona/main.go`\n```diff\n"+samplePatchB+"```") {
		t.Fatalf("Quote emitted %+v, want the inspected diff for main.go", h.quotes)
	}
	if got := h.take(); len(got) != 0 {
		t.Fatalf("quoting a local diff dispatched %v", got)
	}
}

func TestBugPanelCopiesMaskedBundlePath(t *testing.T) {
	h := newHarness(t)
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Main")}
	h.thread = threadA
	h.open(shell.Route{Panel: "bug", Thread: threadA})
	h.typeInto(&h.panels.bug.note, "Layout clipped on narrow screen")
	h.take()
	h.click("Create masked bundle")
	localCall := h.call(rpc.MethodBugBundle)
	if got := params[rpc.BugBundleParams](t, localCall); got.Submit {
		t.Fatalf("local bundle params = %+v, want submit=false", got)
	}
	h.answer(localCall, rpc.BugBundleResult{
		BundlePath:    "/tmp/dalgona-bug.json",
		IssueURL:      "https://github.com/gosuda/dalgona/issues/new?title=bug",
		RedactedCount: 4,
	})
	h.want("Bundle ready · 4 secrets masked", "/tmp/dalgona-bug.json")
	h.click("Copy bundle path")
	h.want("Copied bundle path to clipboard.")
	mime, content, ok := h.router.WriteClipboard()
	if !ok || mime != "application/text" || string(content) != "/tmp/dalgona-bug.json" {
		t.Fatalf("Copy bundle path wrote clipboard mime=%q content=%q ok=%v, want application/text with the bundle path", mime, content, ok)
	}
	h.reject("secrets masked · /tmp")
}

func TestLoginStopLoginCancelsFlowWithoutClosingPanel(t *testing.T) {
	h := loginOn(t, endpointOf(box, "box", client.PhaseConnected))
	h.choose("ChatGPT Logged in")
	h.choose(flowLabels[rpc.AuthFlowManualCode])
	h.click("Continue")
	h.answer(h.call("dalgona/auth/start"), rpc.AuthStatus{TransactionID: "tx-stop", State: "waiting", Challenge: &rpc.AuthChallenge{Kind: rpc.AuthFlowManualCode, AuthorizationURL: "https://auth.example.com/a", Prompt: "Paste the redirect URL or the authorization code"}})
	h.typeInto(&h.panels.login.paste, "https://auth.example.com/done?code=secret")
	h.take()
	h.click("Stop login")
	cancel := h.call("dalgona/auth/cancel")
	if p := params[rpc.AuthTransactionParams](t, cancel); p.TransactionID != "tx-stop" || cancel.Endpoint != box {
		t.Fatalf("Stop login cancelled %v on %s, want tx-stop on box", p, cancel.Endpoint)
	}
	h.want("Login stopped.")
	if h.closed != 0 {
		t.Fatalf("Stop login closed the panel %d times, want the flow stopped in place", h.closed)
	}
	if got := h.panels.login.paste.Text(); got != "" {
		t.Fatalf("Stop login kept the pasted text %q in the field", got)
	}
	if h.panels.login.flow.live() {
		t.Fatal("flow still live after Stop login")
	}
}

func TestLoginDeviceCopyCodeWritesExactCode(t *testing.T) {
	cases := []struct {
		name      string
		challenge rpc.AuthChallenge
	}{
		{
			name:      "authorization url",
			challenge: rpc.AuthChallenge{Kind: rpc.AuthFlowDeviceCode, AuthorizationURL: "https://auth.example.com/device", UserCode: "WXYZ-1234", Prompt: "Enter the code to continue"},
		},
		{
			name:      "verification url only",
			challenge: rpc.AuthChallenge{Kind: rpc.AuthFlowDeviceCode, VerificationURL: "https://auth.example.com/device", UserCode: "WXYZ-1234"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			challenge := tc.challenge
			h := loginOn(t, endpointOf(box, "box", client.PhaseConnected))
			h.choose("ChatGPT Logged in")
			h.choose(flowLabels[rpc.AuthFlowDeviceCode])
			h.click("Continue")
			h.answer(h.call("dalgona/auth/start"), rpc.AuthStatus{TransactionID: "tx-device-copy", State: "waiting", Challenge: &challenge})
			h.want("WXYZ-1234")
			h.click("Copy code")
			if h.panels.login.openErr != "" {
				t.Fatalf("Copy code set openErr=%v, want no open error", h.panels.login.openErr)
			}
			mime, content, ok := h.router.WriteClipboard()
			if !ok || mime != "application/text" || string(content) != "WXYZ-1234" {
				t.Fatalf("Copy code wrote clipboard mime=%q content=%q ok=%v, want application/text with exactly WXYZ-1234", mime, content, ok)
			}
		})
	}
}

func settingsTabName(t *testing.T, h *harness, seen []string, i int) string {
	t.Helper()
	h.press(key.NameTab, 0)
	name := assertFocusedSettingsInView(t, h).Name
	if h.focused(&h.outside) {
		t.Fatalf("Tab escaped the settings panel after %d tabs (seen %q)", i+1, seen)
	}
	return name
}

func TestFullSettingsTabReachesLastControlsAt320x320(t *testing.T) {
	h := settingsPanelWithPayload(t, fullSettings(true))
	h.size = image.Pt(320, 320)
	h.textScale = 2
	h.ax = accesstest.New()
	h.settle()
	var seen []string
	for i := 0; i < 90; i++ {
		name := settingsTabName(t, h, seen, i)
		if len(seen) == 0 || seen[len(seen)-1] != name {
			seen = append(seen, name)
		}
		if name == "Close" {
			break
		}
	}
	want := []string{"Additional writable roots", "Review edits", "Memory", "LSP diagnostics", "Notifications", "Endpoints", "MCP servers", "Failure reporting", "Save", "Close"}
	remaining := seen
	for _, w := range want {
		at := slices.Index(remaining, w)
		if at < 0 {
			t.Fatalf("focused sequence %q does not reach %q in order (want %q)", seen, w, want)
		}
		remaining = remaining[at+1:]
	}
}

func TestFullSettingsReachableAt900x600(t *testing.T) {
	h := settingsPanelWithPayload(t, fullSettings(true))
	h.size = image.Pt(900, 600)
	h.textScale = 1
	h.ax = accesstest.New()
	h.settle()
	for _, want := range []string{"Auto", "Off", "Allow", "Fail", "Eval only", "Hashline", "Inherit", "50", "High", "Soft day", "Nerd"} {
		scrollSettingsTo(t, h, want)
	}
	for _, want := range []string{"Review edits", "Notifications", "Failure reporting"} {
		showSettingsError(t, h, want)
	}
}
