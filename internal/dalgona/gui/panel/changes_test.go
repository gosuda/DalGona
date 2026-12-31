//go:build gui

package panel

import (
	"image"
	"strings"
	"testing"
	"time"

	"gioui.org/io/key"
	"gioui.org/op"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const samplePatchA = "--- a/internal/gui/surface.go\n" +
	"+++ b/internal/gui/surface.go\n" +
	"@@ -10,3 +10,4 @@\n" +
	" func alpha() int {\n" +
	"-\treturn 0\n" +
	"+\tif ready {\n" +
	"+\t\treturn 1\n" +
	" }\n"

const samplePatchB = "--- a/cmd/dalgona/main.go\n" +
	"+++ b/cmd/dalgona/main.go\n" +
	"@@ -1,2 +1,3 @@\n" +
	" package main\n" +
	"+// added\n" +
	" func main() {}\n"

func TestChangesSelectedHunkReadOnly(t *testing.T) {
	for _, size := range []image.Point{image.Pt(320, 820), image.Pt(720, 820)} {
		t.Run(size.String(), func(t *testing.T) {
			const patch = "@@ -8 +8 @@\n-old\n+new\n@@ -42 +42 @@\n-before\n+after  \n"
			h := newHarness(t)
			h.docked, h.size, h.thread = true, size, threadA
			tv := idleThread(threadA, "Parser work")
			tv.Turns = []state.TurnView{{ID: "turn", Items: []state.ItemView{{
				Key:    state.ItemKey{Turn: "turn", Item: "item"},
				Header: rpc.ItemHeader{ID: "item", Type: rpc.KindFileChange},
				Changes: []rpc.FileChange{
					{Path: "a/main.go", Kind: rpc.KindUpdate, Diff: samplePatchB},
					{Path: "b/main.go", Kind: rpc.KindUpdate, Diff: patch},
				},
			}}}}
			h.snap.Threads = []*state.ThreadView{tv}
			h.open(shell.Route{Panel: "changes", Thread: threadA})
			h.want("package main")
			h.click("b/main.go")
			for _, mode := range []string{"Split", "Unified"} {
				h.click(mode)
				h.want("2/2", "@@ -8 +8 @@", "@@ -42 +42 @@", "before", "after")
				h.reject("package main")
			}
			h.click("Quote")
			if len(h.quotes) != 1 || h.quotes[0] != "`b/main.go`\n```diff\n"+patch+"```" {
				t.Errorf("selected patch quoted as %q", h.quotes)
			}
			if len(h.intents) != 0 || len(h.opened) != 0 {
				t.Fatalf("reading changes dispatched %v or opened %v", h.intents, h.opened)
			}
		})
	}
}

func TestReviewStartOnceOnOriginAndIgnoreReplacedResult(t *testing.T) {
	h := newHarness(t, endpointOf(local, "local", client.PhaseConnected), endpointOf(box, "box", client.PhaseConnected))
	h.thread = threadB
	h.size = image.Pt(900, 600)
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Local"), idleThread(threadB, "Remote")}
	h.open(shell.Route{Panel: "review", Thread: threadB})
	h.choose("Commit")
	h.typeInto(&h.panels.review.commit, "aBc123")
	if len(h.intents) != 0 {
		t.Fatalf("choosing a target dispatched %v", h.intents)
	}
	h.click("Start review")
	call := h.call("review/start")
	h.running(call)
	h.click("Start review")
	p := params[rpc.ReviewStartParams](t, call)
	if len(h.methods()) != 1 || !call.Operation || call.Endpoint != box || p.ThreadID != threadB.Thread || p.Target.Type != reviewCommit || p.Target.SHA != "aBc123" {
		t.Fatalf("review calls %v, origin %v, params %+v", h.methods(), call.Endpoint, p)
	}
	requireReplacementReviewSurvives(t, h, call)
}

func requireReplacementReviewSurvives(t *testing.T, h *harness, call state.Call) {
	t.Helper()
	h.open(shell.Route{Panel: "review", Thread: threadA})
	h.choose("Base branch")
	h.typeInto(&h.panels.review.branch, "topic")
	h.answer(call, rpc.ReviewStartResponse{ReviewThreadID: "stale"})
	if h.closed != 0 || len(h.navigated) != 0 || !h.focused(h.panels.review.branch.Ensure().Tag()) || h.panels.review.branch.Text() != "topic" {
		t.Fatal("obsolete review completion disturbed the replacement review")
	}
}

func TestChangesPanelEmptyState(t *testing.T) {
	h := newHarness(t)
	h.docked = true
	h.size = image.Pt(440, 800)
	h.thread = threadA
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Parser work")}
	h.open(shell.Route{Panel: "changes", Thread: threadA})
	h.want(changesEmptyText)
}

func TestChangesPanelAggregatesFiltersCyclesSplitsAndQuotes(t *testing.T) {
	h := newHarness(t)
	h.docked = true
	h.size = image.Pt(480, 820)
	h.thread = threadA
	tv := idleThread(threadA, "Parser work")
	tv.Turns = []state.TurnView{
		{
			ID: "turn-1",
			Items: []state.ItemView{
				{
					Key:    state.ItemKey{Turn: "turn-1", Item: "item-1"},
					Header: rpc.ItemHeader{ID: "item-1", Type: rpc.KindFileChange},
					Changes: []rpc.FileChange{
						{Path: "internal/gui/surface.go", Kind: rpc.KindUpdate, Diff: samplePatchA, Additions: 2, Deletions: 1},
					},
				},
			},
		},
		{
			ID: "turn-2",
			Items: []state.ItemView{
				{
					Key:    state.ItemKey{Turn: "turn-2", Item: "item-2"},
					Header: rpc.ItemHeader{ID: "item-2", Type: rpc.KindFileChange},
					Changes: []rpc.FileChange{
						{Path: "cmd/dalgona/main.go", Kind: rpc.KindAdd, Diff: samplePatchB, Additions: 1, Deletions: 0},
					},
				},
			},
		},
	}
	h.snap.Threads = []*state.ThreadView{tv}
	h.open(shell.Route{Panel: "changes", Thread: threadA})
	h.want("1/2", "internal/gui/surface.go", "cmd/dalgona/main.go", "if ready")

	h.click("Next")
	h.want("2/2", "package main")
	h.press(key.NameLeftArrow, 0)
	h.want("1/2")
	h.press(key.NameRightArrow, 0)
	h.want("2/2")

	h.click("Split")
	if !h.changes.panel.split {
		t.Fatal("clicking Split did not enable split diff mode")
	}
	h.click("Unified")
	if h.changes.panel.split {
		t.Fatal("clicking Unified did not return to unified diff mode")
	}

	h.click("Quote")
	if len(h.quotes) != 1 || !strings.Contains(h.quotes[0], "cmd/dalgona/main.go") || !strings.Contains(h.quotes[0], "```diff") {
		t.Fatalf("Quote emitted %+v, want fenced diff for cmd/dalgona/main.go", h.quotes)
	}

	ed := h.changes.panel.filter.Ensure()
	h.focus(ed.Tag())
	if !h.changes.TextInputFocused(h.gtx(new(op.Ops))) {
		t.Fatal("TextInputFocused returned false while Changes filter editor held focus")
	}
	if err := ed.SetDraft(textinput.Draft{Text: "surface"}); err != nil {
		t.Fatal(err)
	}
	h.settle()
	h.want("1/1", "internal/gui/surface.go")
	h.reject("cmd/dalgona/main.go")
	if err := ed.SetDraft(textinput.Draft{Text: "absent"}); err != nil {
		t.Fatal(err)
	}
	h.settle()
	h.want("Clear the filter")
}

func assertDecodedWireChange(t *testing.T, raw string, wantKind string, wantAdds, wantDels int) {
	t.Helper()
	entries, err := decodeWireChanges([]byte(raw))
	if err != nil {
		t.Fatalf("decodeWireChanges error = %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("decodeWireChanges len = %d, want 1", len(entries))
	}
	got := entries[0]
	if got.kind != wantKind || got.additions != wantAdds || got.deletions != wantDels {
		t.Fatalf("decoded = (%s +%d -%d), want (%s +%d -%d)", got.kind, got.additions, got.deletions, wantKind, wantAdds, wantDels)
	}
}

func TestChangesPanelDecodesPagedWireFormatsAndRequestsMissingPages(t *testing.T) {
	assertDecodedWireChange(t, `[{"path":"a.go","kind":{"type":"update"},"additions":3,"deletions":1,"diff":"@@ -1,1 +1,1 @@\n-old\n+new\n"}]`, rpc.KindUpdate, 3, 1)
	assertDecodedWireChange(t, `[{"path":"b.go","kind":"add","diff":"@@ -0,0 +1,2 @@\n+one\n+two\n"}]`, rpc.KindAdd, 2, 0)

	h := newHarness(t)
	h.docked = true
	h.size = image.Pt(440, 800)
	h.thread = threadA
	tv := idleThread(threadA, "Paged work")
	tv.Turns = []state.TurnView{{
		ID: "turn-1",
		Items: []state.ItemView{{
			Key: state.ItemKey{Turn: "turn-1", Item: "item-f1"},
			Header: rpc.ItemHeader{
				ID:   "item-f1",
				Type: rpc.KindFileChange,
				Contents: []rpc.ContentReference{{
					ContentID: "item-f1.changes.0",
					Field:     "changes",
					Encoding:  "json",
				}},
			},
		}},
	}}
	h.snap.Threads = []*state.ThreadView{tv}
	h.open(shell.Route{Panel: "changes", Thread: threadA})
	reads := submitted[state.ReadContent](h.take())
	if len(reads) != 1 || reads[0].ContentID != "item-f1.changes.0" || reads[0].Offset != 0 {
		t.Fatalf("paged ReadContent intents = %+v, want one read at offset 0", reads)
	}
}

func TestStandaloneChangesSurvivesModalPanelsOpenAndClose(t *testing.T) {
	h := newHarness(t)
	h.docked = true
	h.size = image.Pt(900, 820)
	h.thread = threadA
	tv := idleThread(threadA, "Parser work")
	tv.Turns = []state.TurnView{{
		ID: "turn-1",
		Items: []state.ItemView{{
			Key:     state.ItemKey{Turn: "turn-1", Item: "item-1"},
			Header:  rpc.ItemHeader{ID: "item-1", Type: rpc.KindFileChange},
			Changes: []rpc.FileChange{{Path: "internal/gui/surface.go", Kind: rpc.KindUpdate, Diff: samplePatchA, Additions: 2, Deletions: 1}},
		}},
	}}
	h.snap.Threads = []*state.ThreadView{tv}
	h.open(shell.Route{Panel: "changes", Thread: threadA})
	h.want("internal/gui/surface.go")

	modalClosed := 0
	h.panels.Opened(shell.Route{Panel: "settings", Thread: threadA})
	renderConcurrent := func() {
		h.now = h.now.Add(16 * time.Millisecond)
		ops := new(op.Ops)
		gtx := h.gtx(ops)
		dockEnv := h.env()
		dockEnv.Docked, dockEnv.Modal = true, true
		h.changes.Layout(gtx, dockEnv)
		modalEnv := h.env()
		modalEnv.Docked, modalEnv.Modal = false, true
		modalEnv.Close = func() { modalClosed++ }
		h.panels.Layout(gtx, modalEnv)
		h.router.Frame(ops)
		h.nodes = h.router.AppendSemantics(nil)
	}
	renderConcurrent()
	renderConcurrent()
	h.want("internal/gui/surface.go", "Settings")

	h.router.Queue(key.Event{Name: key.NameEscape, State: key.Press})
	renderConcurrent()
	if modalClosed != 1 {
		t.Fatalf("modal Settings closed %d times, want 1", modalClosed)
	}
	if h.closed != 0 {
		t.Fatalf("docked Changes closed %d times while closing modal Settings, want 0", h.closed)
	}
	h.settle()
	h.want("internal/gui/surface.go", "if ready")
}

func TestDockedChangesArrowsRequireFocusInsideDrawer(t *testing.T) {
	h := newHarness(t)
	h.docked = true
	h.size = image.Pt(480, 820)
	h.thread = threadA
	tv := idleThread(threadA, "Parser work")
	tv.Turns = []state.TurnView{{
		ID: "turn-1",
		Items: []state.ItemView{{
			Key:    state.ItemKey{Turn: "turn-1", Item: "item-1"},
			Header: rpc.ItemHeader{ID: "item-1", Type: rpc.KindFileChange},
			Changes: []rpc.FileChange{
				{Path: "internal/gui/surface.go", Kind: rpc.KindUpdate, Diff: samplePatchA, Additions: 2, Deletions: 1},
				{Path: "cmd/dalgona/main.go", Kind: rpc.KindAdd, Diff: samplePatchB, Additions: 1, Deletions: 0},
			},
		}},
	}}
	h.snap.Threads = []*state.ThreadView{tv}
	h.open(shell.Route{Panel: "changes", Thread: threadA})
	h.want("1/2")

	h.focus(&h.outside)
	h.press(key.NameRightArrow, 0)
	h.want("1/2")
	h.press(key.NameLeftArrow, 0)
	h.want("1/2")

	h.focus(h.changes.panel.nextBtn.Tag())
	h.press(key.NameRightArrow, 0)
	h.want("2/2")
	h.press(key.NameLeftArrow, 0)
	h.want("1/2")

	h.focus(&h.outside)
	h.press(key.NameRightArrow, 0)
	h.want("1/2")
}

func TestFormatChangesASTHeaderPluralization(t *testing.T) {
	tests := []struct {
		name string
		sum  *rpc.ASTDiffSummary
		want string
	}{
		{
			name: "singular import edit and singular call",
			sum: &rpc.ASTDiffSummary{
				Language:     "go",
				Symbols:      []rpc.ASTSymbolDelta{{Name: "Parse", Change: "signature"}},
				ImportsAdded: []string{"context"},
				CallsChanged: []string{"Parse"},
			},
			want: "AST · go · signature changed Parse · 1 import edit · 1 call",
		},
		{
			name: "singular removed import only",
			sum: &rpc.ASTDiffSummary{
				Language:       "go",
				ImportsRemoved: []string{"fmt"},
			},
			want: "AST · go · 1 import edit",
		},
		{
			name: "plural import edits and plural calls with overflow symbols",
			sum: &rpc.ASTDiffSummary{
				Language: "ts",
				Symbols: []rpc.ASTSymbolDelta{
					{Name: "A", Change: "added"},
					{Name: "B", Change: "removed"},
					{Name: "C", Change: "signature"},
					{Name: "D", Change: "body"},
				},
				ImportsAdded:   []string{"a"},
				ImportsRemoved: []string{"b"},
				CallsChanged:   []string{"A", "B", "C"},
			},
			want: "AST · ts · added A, removed B, signature changed C +1 more · 2 import edits · 3 calls",
		},
		{
			name: "zero imports and calls omitted",
			sum:  &rpc.ASTDiffSummary{Language: "go"},
			want: "AST · go",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatChangesASTHeader(tc.sum); got != tc.want {
				t.Fatalf("formatChangesASTHeader() = %q, want %q", got, tc.want)
			}
		})
	}
}

const (
	targetPatchOne   = "@@ -1,2 +1,2 @@\n ctx-one\n-old-one\n+new-one\n"
	targetPatchTwo   = "@@ -1,2 +1,2 @@\n ctx-two\n-old-two\n+new-two\n"
	targetPatchThree = "@@ -1,2 +1,2 @@\n ctx-three\n-old-three\n+new-three\n"
)

func changesRouteFixture() *state.ThreadView {
	tv := idleThread(threadA, "Parser work")
	tv.Turns = []state.TurnView{
		{ID: "turn-1", Items: []state.ItemView{{
			Key:     state.ItemKey{Turn: "turn-1", Item: "item-1"},
			Header:  rpc.ItemHeader{ID: "item-1", Type: rpc.KindFileChange},
			Changes: []rpc.FileChange{{Path: "src/main.go", Kind: rpc.KindUpdate, Diff: targetPatchOne}},
		}}},
		{ID: "turn-2", Items: []state.ItemView{{
			Key:    state.ItemKey{Turn: "turn-2", Item: "item-2"},
			Header: rpc.ItemHeader{ID: "item-2", Type: rpc.KindFileChange},
			Changes: []rpc.FileChange{
				{Path: "src/main.go", Kind: rpc.KindUpdate, Diff: targetPatchTwo},
				{Path: "src//main.go", Kind: rpc.KindUpdate, Diff: targetPatchThree},
			},
		}}},
	}
	return tv
}

func TestChangesRouteTurnAndPathSelectsExactOccurrenceAndBackRestoresList(t *testing.T) {
	h := newHarness(t)
	h.docked = true
	h.size = image.Pt(480, 820)
	h.thread = threadA
	h.snap.Threads = []*state.ThreadView{changesRouteFixture()}
	h.open(shell.Route{Panel: "changes", Thread: threadA, Turn: "turn-2", Context: "src/main.go"})
	h.want("Back", "2/3", "new-two")
	h.reject("new-one", "new-three")

	h.click("Quote")
	if len(h.quotes) != 1 || h.quotes[0] != "`src/main.go`\n```diff\n"+targetPatchTwo+"```" {
		t.Fatalf("quote from exact route detail = %q", h.quotes)
	}
	requireNoReviewStart(t, h, "Quote in route detail")
	if len(h.opened) != 0 {
		t.Fatalf("route detail opened %v, want read-only subview only", h.opened)
	}

	h.click("Split")
	h.docked = false
	h.settle()
	h.want("Back", "2/3", "new-two")
	h.reject("new-one", "new-three")
	h.docked = true
	h.settle()
	h.want("Back", "2/3", "new-two")
	if !h.changes.panel.split {
		t.Fatal("threshold switch lost split side")
	}
	requireNoReviewStart(t, h, "threshold switch in route detail")

	h.click("Back")
	h.want("2/3", "new-two", "src/main.go")
	h.reject("Back", "new-one")
	if !h.focused(h.changes.panel.fileClicks[1].Tag()) {
		t.Fatal("Back did not restore keyboard focus to the selected file row")
	}
	if len(h.opened) != 0 {
		t.Fatalf("Back opened %v", h.opened)
	}
	requireNoReviewStart(t, h, "Back from route detail")
}

func TestChangesRoutePathMatchingDoesNotMergeDistinctPaths(t *testing.T) {
	h := newHarness(t)
	h.docked, h.size, h.thread = true, image.Pt(480, 820), threadA
	h.snap.Threads = []*state.ThreadView{changesRouteFixture()}
	h.open(shell.Route{Panel: "changes", Thread: threadA, Turn: "turn-2", Context: "src//main.go"})
	h.want("3/3", "new-three")
	h.reject("new-one", "new-two")
	requireNoReviewStart(t, h, "distinct raw path route")
}

func TestChangesRoutePagesUntilTarget(t *testing.T) {
	h := newHarness(t)
	tv := changesRouteFixture()
	tv.Turns = tv.Turns[1:]
	h.snap.Threads = []*state.ThreadView{tv}
	h.open(shell.Route{Panel: "changes", Thread: threadA, Turn: "turn-1", Context: "src/main.go"})
	if got := h.take(); len(got) != 1 || got[0] != (state.LoadOlder{Thread: threadA}) {
		t.Fatalf("older history requests = %v, want one", got)
	}
	tv.LoadingOlder = true
	h.settle()
	if got := h.take(); len(got) != 0 {
		t.Fatalf("requests during paging = %v", got)
	}
	h.snap.Threads = []*state.ThreadView{changesRouteFixture()}
	h.settle()
	h.want("Back", "new-one")
	if got := h.take(); len(got) != 0 {
		t.Fatalf("requests after resolution = %v", got)
	}
}

func TestChangesInitialPreviewKeepsIdentity(t *testing.T) {
	h := newHarness(t)
	tv := changesRouteFixture()
	tv.Turns = tv.Turns[1:]
	h.snap.Threads = []*state.ThreadView{tv}
	h.open(shell.Route{Panel: "changes", Thread: threadA})
	h.want("new-two")
	h.snap.Threads = []*state.ThreadView{changesRouteFixture()}
	h.settle()
	h.click("Quote")
	if len(h.quotes) != 1 || !strings.Contains(h.quotes[0], "new-two") {
		t.Fatalf("quote after earlier change arrived = %q", h.quotes)
	}
}

func TestChangesDefaultFileWaitsForLoadingContent(t *testing.T) {
	first := fileDiffEntry{path: "layout.go", key: changeKey{path: "layout.go"}}
	later := fileDiffEntry{path: "tokens.go", key: changeKey{path: "tokens.go"}}
	var c changesPanel
	c.resolveSelection([]fileDiffEntry{later}, true)
	c.resolveSelection([]fileDiffEntry{first, later}, false)
	if c.selected != 0 || c.chosen != first.key {
		t.Fatalf("default file = %d %q, want the first listed file %q", c.selected, c.chosen.path, first.path)
	}
}

func TestChangesRouteDetailWaitsForLateSource(t *testing.T) {
	h := newHarness(t)
	h.docked, h.size, h.thread = true, image.Pt(480, 820), threadA
	partial := changesRouteFixture()
	partial.Turns = partial.Turns[:1]
	h.snap.Threads = []*state.ThreadView{partial}
	h.open(shell.Route{Panel: "changes", Thread: threadA, Turn: "turn-2", Context: "src/main.go"})
	h.want("Back")
	h.reject("new-one", "new-two")
	h.snap.Threads = []*state.ThreadView{changesRouteFixture()}
	h.settle()
	h.want("Back", "2/3", "new-two")
	h.reject("new-one", "new-three")
	requireNoReviewStart(t, h, "late route source")
}

func TestChangesRouteUnavailableTargetFallsBackToList(t *testing.T) {
	h := newHarness(t)
	h.docked, h.size, h.thread = true, image.Pt(480, 820), threadA
	tv := changesRouteFixture()
	tv.Turns = tv.Turns[:1]
	tv.HistoryComplete = true
	h.snap.Threads = []*state.ThreadView{tv}
	h.open(shell.Route{Panel: "changes", Thread: threadA, Turn: "turn-9", Context: "src/main.go"})
	h.want("1/1", "new-one")
	h.reject("Back")
	requireNoReviewStart(t, h, "unavailable route target")
}

func TestChangesFileRowDrillsIntoDetailAndBackKeepsFilterAndSide(t *testing.T) {
	h := newHarness(t)
	h.docked, h.size, h.thread = true, image.Pt(480, 820), threadA
	tv := idleThread(threadA, "Parser work")
	tv.Turns = []state.TurnView{
		{ID: "turn-1", Items: []state.ItemView{{
			Key:     state.ItemKey{Turn: "turn-1", Item: "item-1"},
			Header:  rpc.ItemHeader{ID: "item-1", Type: rpc.KindFileChange},
			Changes: []rpc.FileChange{{Path: "a/main.go", Kind: rpc.KindUpdate, Diff: targetPatchOne}},
		}}},
		{ID: "turn-2", Items: []state.ItemView{{
			Key:     state.ItemKey{Turn: "turn-2", Item: "item-2"},
			Header:  rpc.ItemHeader{ID: "item-2", Type: rpc.KindFileChange},
			Changes: []rpc.FileChange{{Path: "b/main.go", Kind: rpc.KindUpdate, Diff: targetPatchTwo}},
		}}},
	}
	h.snap.Threads = []*state.ThreadView{tv}
	h.open(shell.Route{Panel: "changes", Thread: threadA})
	ed := h.changes.panel.filter.Ensure()
	if err := ed.SetDraft(textinput.Draft{Text: "main"}); err != nil {
		t.Fatal(err)
	}
	h.settle()
	h.want("1/2", "a/main.go", "b/main.go")

	h.click("b/main.go")
	h.want("Back", "2/2", "new-two")
	h.reject("new-one", "a/main.go")
	if len(h.opened) != 0 {
		t.Fatalf("file activation opened %v, want read-only subview", h.opened)
	}
	requireNoReviewStart(t, h, "file row drill-in")

	h.click("Split")
	h.click("Back")
	h.want("2/2", "a/main.go", "b/main.go", "new-two")
	h.reject("Back")
	if got := h.changes.panel.filter.Text(); got != "main" {
		t.Fatalf("Back lost grouped filter %q, want %q", got, "main")
	}
	if !h.changes.panel.split {
		t.Fatal("Back lost split side")
	}
	if !h.focused(h.changes.panel.fileClicks[1].Tag()) {
		t.Fatal("Back did not restore keyboard focus to the drilled file row")
	}
	requireNoReviewStart(t, h, "Back from drilled file")
}

func TestChangesBackRestoresFocusByKeyWhenFilesShiftBeforeDrilledRow(t *testing.T) {
	h := newHarness(t)
	h.docked, h.size, h.thread = true, image.Pt(480, 820), threadA
	tv := idleThread(threadA, "Parser work")
	tv.Turns = []state.TurnView{
		{ID: "turn-1", Items: []state.ItemView{{
			Key:     state.ItemKey{Turn: "turn-1", Item: "item-1"},
			Header:  rpc.ItemHeader{ID: "item-1", Type: rpc.KindFileChange},
			Changes: []rpc.FileChange{{Path: "a/main.go", Kind: rpc.KindUpdate, Diff: targetPatchOne}},
		}}},
		{ID: "turn-2", Items: []state.ItemView{{
			Key:     state.ItemKey{Turn: "turn-2", Item: "item-2"},
			Header:  rpc.ItemHeader{ID: "item-2", Type: rpc.KindFileChange},
			Changes: []rpc.FileChange{{Path: "b/main.go", Kind: rpc.KindUpdate, Diff: targetPatchTwo}},
		}}},
	}
	h.snap.Threads = []*state.ThreadView{tv}
	h.open(shell.Route{Panel: "changes", Thread: threadA})
	if err := h.changes.panel.filter.Ensure().SetDraft(textinput.Draft{Text: "main"}); err != nil {
		t.Fatal(err)
	}
	h.settle()
	h.want("1/2", "a/main.go", "b/main.go")

	h.click("b/main.go")
	h.want("Back", "2/2", "new-two")

	h.click("Split")
	shifted := idleThread(threadA, "Parser work")
	shifted.Turns = []state.TurnView{
		{ID: "turn-0", Items: []state.ItemView{{
			Key:     state.ItemKey{Turn: "turn-0", Item: "item-0"},
			Header:  rpc.ItemHeader{ID: "item-0", Type: rpc.KindFileChange},
			Changes: []rpc.FileChange{{Path: "0/main.go", Kind: rpc.KindUpdate, Diff: "@@ -1,2 +1,2 @@\n ctx-zero\n-old-zero\n+new-zero\n"}},
		}}},
		{ID: "turn-1", Items: []state.ItemView{{
			Key:     state.ItemKey{Turn: "turn-1", Item: "item-1"},
			Header:  rpc.ItemHeader{ID: "item-1", Type: rpc.KindFileChange},
			Changes: []rpc.FileChange{{Path: "a/main.go", Kind: rpc.KindUpdate, Diff: targetPatchOne}},
		}}},
		{ID: "turn-2", Items: []state.ItemView{{
			Key:     state.ItemKey{Turn: "turn-2", Item: "item-2"},
			Header:  rpc.ItemHeader{ID: "item-2", Type: rpc.KindFileChange},
			Changes: []rpc.FileChange{{Path: "b/main.go", Kind: rpc.KindUpdate, Diff: targetPatchTwo}},
		}}},
	}
	h.snap.Threads = []*state.ThreadView{shifted}
	h.settle()
	h.want("3/3", "new-two")
	h.reject("new-zero", "new-one")

	h.click("Back")
	h.want("3/3", "0/main.go", "a/main.go", "b/main.go", "new-two")
	h.reject("Back", "new-zero")
	if got := h.changes.panel.filter.Text(); got != "main" {
		t.Fatalf("Back lost grouped filter %q, want %q", got, "main")
	}
	if !h.changes.panel.split {
		t.Fatal("Back lost split side")
	}
	if !h.focused(h.changes.panel.fileClicks[2].Tag()) {
		t.Fatal("Back did not restore keyboard focus to the drilled row after files shifted before it")
	}
	requireNoReviewStart(t, h, "Back after files shifted")
}

func TestChangesDetailSiblingInsertAndRemovalKeepsOrRetiresDrilledFile(t *testing.T) {
	const (
		diffFirst    = "@@ -1,2 +1,2 @@\n ctx-first\n-old-first\n+new-first\n"
		diffMiddle   = "@@ -1,2 +1,2 @@\n ctx-middle\n-old-middle\n+new-middle\n"
		diffLast     = "@@ -1,2 +1,2 @@\n ctx-last\n-old-last\n+new-last\n"
		diffInserted = "@@ -1,2 +1,2 @@\n ctx-inserted\n-old-inserted\n+new-inserted\n"
	)
	first := rpc.FileChange{Path: "a/first.go", Kind: rpc.KindUpdate, Diff: diffFirst}
	middle := rpc.FileChange{Path: "b/middle.go", Kind: rpc.KindUpdate, Diff: diffMiddle}
	last := rpc.FileChange{Path: "c/last.go", Kind: rpc.KindUpdate, Diff: diffLast}
	inserted := rpc.FileChange{Path: "x/inserted.go", Kind: rpc.KindUpdate, Diff: diffInserted}
	withFiles := func(files ...rpc.FileChange) *state.ThreadView {
		tv := idleThread(threadA, "Parser work")
		tv.Turns = []state.TurnView{{
			ID: "turn-1",
			Items: []state.ItemView{{
				Key:     state.ItemKey{Turn: "turn-1", Item: "item-1"},
				Header:  rpc.ItemHeader{ID: "item-1", Type: rpc.KindFileChange},
				Changes: files,
			}},
		}}
		return tv
	}

	h := newHarness(t)
	h.docked, h.size, h.thread = true, image.Pt(480, 820), threadA
	h.snap.Threads = []*state.ThreadView{withFiles(first, middle, last)}
	h.open(shell.Route{Panel: "changes", Thread: threadA})
	h.click("b/middle.go")
	h.want("Back", "2/3", "b/middle.go", "new-middle")
	h.reject("a/first.go", "c/last.go", "new-first", "new-last")

	h.snap.Threads = []*state.ThreadView{withFiles(first, inserted, middle, last)}
	h.settle()
	h.want("Back", "3/4", "b/middle.go", "new-middle")
	h.reject("x/inserted.go", "a/first.go", "c/last.go", "new-inserted", "new-first", "new-last")

	h.click("Quote")
	if len(h.quotes) != 1 || h.quotes[0] != "`b/middle.go`\n```diff\n"+diffMiddle+"```" {
		t.Fatalf("quote after sibling insertion = %q, want drilled middle diff", h.quotes)
	}

	h.snap.Threads = []*state.ThreadView{withFiles(first, last)}
	h.settle()
	requireRetiredChangesDetail(t, h)

	h.click("Back")
	h.want("1/2", "a/first.go", "c/last.go", "new-first")
	h.reject("Back", "b/middle.go", "new-last", "This change is no longer available.")
	if len(h.quotes) != 1 {
		t.Fatalf("Back from retired detail emitted quotes %q", h.quotes)
	}
	if len(h.opened) != 0 {
		t.Fatalf("Back from retired detail opened %v", h.opened)
	}
	requireNoReviewStart(t, h, "Back from retired detail")
}

func requireRetiredChangesDetail(t *testing.T, h *harness) {
	t.Helper()
	h.ax = accesstest.New()
	h.frame()
	status := h.ax.Find(t, "This change is no longer available.", platform.RoleStatus)
	if status.Bounds.Empty() || status.Action != "" {
		t.Fatalf("retired detail status %+v, want visible published status without action", status)
	}
	h.want("Back", "This change is no longer available.")
	h.reject("a/first.go", "b/middle.go", "c/last.go", "x/inserted.go", "new-first", "new-middle", "new-last", "new-inserted", "Quote", "Callers", "Blame")
	for _, action := range []string{"Quote", "Callers", "Blame"} {
		if _, ok := h.button(action); ok {
			t.Fatalf("retired detail still exposes a native %s button", action)
		}
	}
	if len(h.quotes) != 1 {
		t.Fatalf("retired detail emitted quotes %q, want only the earlier drilled quote", h.quotes)
	}
	if len(h.opened) != 0 {
		t.Fatalf("retired detail opened %v", h.opened)
	}
	if got := h.take(); len(got) != 0 {
		t.Fatalf("retired detail dispatched intents %v", got)
	}
}

func TestChangesBlameActionOpensBlameRouteForSelectedFile(t *testing.T) {
	h := changesTwoFiles(t)
	h.click("Blame")
	want := shell.Route{Panel: "blame", Thread: threadA, Context: "internal/gui/surface.go"}
	if len(h.opened) != 1 || h.opened[0] != want {
		t.Fatalf("Changes Blame opened %+v, want %+v", h.opened, want)
	}
	requireNoReviewStart(t, h, "Blame")
}
