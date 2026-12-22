//go:build gui

package panel

import (
	"image"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func openHostileChanges(t *testing.T, path string) *harness {
	t.Helper()
	h := newHarness(t)
	h.docked = true
	h.size = image.Pt(480, 820)
	h.thread = threadA
	tv := idleThread(threadA, "Parser work")
	tv.Turns = []state.TurnView{
		{
			ID: "t",
			Items: []state.ItemView{
				{
					Key:    state.ItemKey{Turn: "t", Item: "i"},
					Header: rpc.ItemHeader{ID: "i", Type: rpc.KindFileChange},
					Changes: []rpc.FileChange{
						{Path: "a.go", Kind: rpc.KindUpdate, Diff: samplePatchA},
						{Path: path, Kind: rpc.KindUpdate, Diff: samplePatchB},
					},
				},
			},
		},
	}
	h.snap.Threads = []*state.ThreadView{tv}
	h.open(shell.Route{Panel: "changes", Thread: threadA})
	return h
}

func TestChangesQuoteKeepsSelectedHostilePath(t *testing.T) {
	for _, path := range []string{"../a\u202e.go", "a\u200b.go", strings.Repeat("x", 16384) + ".go", "a" + strings.Repeat("\u0301", 2048) + ".go", "a\xff\xe2\x82.go"} {
		h := openHostileChanges(t, path)
		h.click("Next")
		h.click("Quote")
		if len(h.quotes) != 1 || !strings.Contains(h.quotes[0], path) || !strings.Contains(h.quotes[0], "package main") {
			t.Fatalf("selected path of %d bytes did not quote its own diff", len(path))
		}
	}
}

func TestChangesExposesHiddenPathDifference(t *testing.T) {
	h := openHostileChanges(t, "a\u200b.go")
	h.want("a.go", "a<U+200B>.go")
}

const (
	singlePreviewPath            = "hidden\u200b-preview.go"
	singlePreviewSafePath        = "hidden<U+200B>-preview.go"
	singlePreviewHiddenPayload   = "hidden-omitted-payload-7f3a"
	singlePreviewUnknownKind     = "custom\u200bkind"
	singlePreviewUnknownKindSafe = "custom<U+200B>kind"
)

func openSinglePreviewChange(t *testing.T, change rpc.FileChange, route shell.Route) *harness {
	t.Helper()
	h := newHarness(t)
	h.docked = true
	h.size = image.Pt(480, 820)
	h.thread = threadA
	tv := idleThread(threadA, "Parser work")
	tv.Turns = []state.TurnView{{ID: "t", Items: []state.ItemView{{Key: state.ItemKey{Turn: "t", Item: "i"}, Header: rpc.ItemHeader{ID: "i", Type: rpc.KindFileChange}, Changes: []rpc.FileChange{change}}}}}
	h.snap.Threads = []*state.ThreadView{tv}
	h.open(route)
	h.ax = accesstest.New()
	h.frame()
	return h
}

func assertSinglePreviewNodes(t *testing.T, h *harness) int {
	t.Helper()
	codes := 0
	for _, n := range h.ax.Nodes {
		if n.Role == platform.RoleCode {
			codes++
		}
		if n.Role == platform.RoleButton && n.Name == singlePreviewSafePath {
			t.Fatalf("single preview published a file button %q", n.Name)
		}
		published := n.Name + n.Value + n.Description + n.Placeholder + n.Reason
		if strings.Contains(published, singlePreviewHiddenPayload) || strings.ContainsAny(published, "\u200b\x07") {
			t.Fatalf("node %q leaked hidden or raw content", n.ID)
		}
	}
	return codes
}

func assertSinglePreviewCode(t *testing.T, h *harness, want, wantDescription string) {
	t.Helper()
	node := h.ax.Find(t, singlePreviewSafePath, platform.RoleCode)
	if node.Value != want || node.Description != wantDescription || node.Bounds.Empty() || node.Action != "" {
		t.Fatalf("single preview code node %+v, want value %q and description %q at its bounds, read-only", node, want, wantDescription)
	}
	if codes := assertSinglePreviewNodes(t, h); codes != 1 {
		t.Fatalf("published %d code nodes, want one", codes)
	}
}

func TestChangesSinglePreviewPublishesOnlyVisibleCode(t *testing.T) {
	listRoute := shell.Route{Panel: "changes", Thread: threadA}
	detailRoute := shell.Route{Panel: "changes", Thread: threadA, Turn: "t", Context: singlePreviewPath}
	cases := []struct {
		name            string
		change          rpc.FileChange
		want            string
		wantDescription string
	}{
		{"omitted", rpc.FileChange{Path: singlePreviewPath, Kind: rpc.KindUpdate, Diff: "@@ -1 +1 @@\n+" + singlePreviewHiddenPayload + "\n", DiffOmitted: true}, "Diff not shown.", "Changed"},
		{"empty", rpc.FileChange{Path: singlePreviewPath, Kind: rpc.KindUpdate}, "No line changes reported.", "Changed +0 \u22120"},
		{"whitespace", rpc.FileChange{Path: singlePreviewPath, Kind: rpc.KindUpdate, Diff: " \n\t\n"}, "No line changes reported.", "Changed +0 \u22120"},
		{"absent kind", rpc.FileChange{Path: singlePreviewPath, Diff: "@@ -1 +1 @@\n+line\n"}, "@@ -1 +1 @@\n+line\n", "Changed +1 \u22120"},
		{"visible hostile", rpc.FileChange{Path: singlePreviewPath, Kind: singlePreviewUnknownKind, Diff: "@@ -1,2 +1,2 @@\n context\u200bline\n+\tadded\x07line\n"}, "@@ -1,2 +1,2 @@\n context<U+200B>line\n+\tadded<U+0007>line\n", singlePreviewUnknownKindSafe + " +1 \u22120"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertSinglePreviewCode(t, openSinglePreviewChange(t, tc.change, listRoute), tc.want, tc.wantDescription)
			h := openSinglePreviewChange(t, tc.change, detailRoute)
			assertSinglePreviewCode(t, h, tc.want, tc.wantDescription)
			h.ax.Find(t, "Back", platform.RoleButton)
		})
	}
}
