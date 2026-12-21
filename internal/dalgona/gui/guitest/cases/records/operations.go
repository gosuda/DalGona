//go:build gui

package records

import (
	"context"
	"encoding/json/jsontext"
	"image"
	"slices"
	"strings"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/pointer"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const (
	commandLabel  = "$ check-index catalog.txt"
	commandCall   = "Shell · " + commandLabel + " · "
	readCall      = "read_file · Done"
	commandResult = "24 records verified"
	readResult    = "Catalog revision 5"
)

func operations() []cases.Case {
	execution, tool := route{38, "command"}, route{39, "tool"}
	command := guitest.Field{Name: "command", Data: "check-index catalog.txt"}
	success := item{rpc.KindCommand, map[string]any{"status": rpc.StatusCompleted, "durationMs": 0, "exitCode": 0}, []guitest.Field{
		command, {Name: "aggregatedOutput", Data: commandResult},
	}}
	lookup := item{rpc.KindMCP, map[string]any{"tool": "read_file", "status": rpc.StatusCompleted, "durationMs": 75}, []guitest.Field{
		{Name: "result", JSON: true, Data: `{"content":[{"type":"text","text":"Catalog revision 5"}]}`},
	}}
	adjacent := []item{lookup, success}
	const reason = "Only the sample catalog is in scope."
	const failure = "Catalog revision expired."
	return []cases.Case{
		execution.scene("running", "output", screen{
			active: true, items: []item{{rpc.KindCommand, map[string]any{"status": rpc.StatusInProgress}, []guitest.Field{command}}},
			drive: runningCommand, absent: []string{"exit ", "0 ms"},
		}, "Read 12 records", "Shell", commandLabel, "Working", "1 line", "Open full text"),
		execution.scene("blocked", "awaiting-approval", screen{
			active: true, items: []item{{rpc.KindCommand, map[string]any{"status": "awaitingApproval"}, []guitest.Field{command}}},
			drive: func(t *testing.T, r *guitest.Rig) {
				expect(t, r, "Shell", commandLabel, "Waiting")
				checkFolded(t, r)
				foldedDetails(t, r, commandCall+"Waiting")
			}, absent: []string{"exit ", "0 ms", "Open full text"},
		}, "Details", "Shell", commandLabel, "Waiting"),
		execution.scene("completed", "zero-elapsed", screen{
			items: []item{success},
			drive: disclose(commandCall+"Done", []string{commandResult}, "Shell", commandLabel, "Done", "exit 0", "0 ms", "1 line"),
		}, commandResult, "Shell", commandLabel, "Done", "exit 0", "0 ms", "1 line", "Open full text"),
		execution.scene("failed", "tail", screen{
			items: []item{{rpc.KindCommand, map[string]any{"status": rpc.StatusFailed, "durationMs": 2200, "exitCode": 2}, []guitest.Field{
				command, {Name: "aggregatedOutput", Data: "Index validation failed.\nLoading index\nScanning titles\nA: ok\nB: ok\nC: ok\nD: ok\nE: ok\nF: ok\nG: ok\nH: duplicate\nDuplicate title at row 19"},
			}}}, absent: []string{"Loading index"},
			drive: disclose(commandCall+"Failed", []string{"Loading index", "Scanning titles", "Duplicate title at row 19", "Showing the last"},
				"Shell", commandLabel, "Failed", "exit 2", "2200 ms", "12 lines", "Index validation failed."),
		}, "Duplicate title at row 19", commandLabel, "Failed", "exit 2", "2200 ms", "12 lines", "Index validation failed.", "Scanning titles", "Showing the last 10 of 12 lines.", "Open full text"),
		execution.scene("declined", "reason", screen{
			items: []item{{rpc.KindCommand, map[string]any{"status": rpc.StatusDeclined}, []guitest.Field{
				command, {Name: "aggregatedOutput", Data: reason},
			}}}, absent: []string{"exit ", "0 ms"},
			drive: disclose(commandCall+"Declined", []string{"exit ", "0 ms"}, "Shell", commandLabel, "Declined", "1 line", reason),
		}, reason, "Declined", commandLabel, "1 line", "Open full text"),
		tool.scene("running", "arguments", screen{
			active: true, items: []item{{rpc.KindMCP, map[string]any{"tool": "read_file", "status": rpc.StatusInProgress}, []guitest.Field{
				{Name: "arguments", JSON: true, Data: `{"path":"catalog.txt"}`},
			}}}, drive: disclose("read_file · Working", []string{"catalog.txt", "0 ms"}, "read_file", "Working"),
		}, `  "path": "catalog.txt"`, "Working", "read_file", "Open full text"),
		tool.scene("completed", "preview", screen{
			items: []item{{rpc.KindDynamic, map[string]any{"tool": "lookup", "status": rpc.StatusCompleted, "durationMs": 120}, []guitest.Field{
				{Name: "contentItems", JSON: true, Data: `[{"type":"inputText","text":"Atlas\n[index#BEEF]\nBloom"},{"type":"inputText","text":"Cedar\n[index@r0123456789abcdef0123456789abcdef.1]\nDelta\nEmber"}]`},
			}}}, absent: []string{"[index#BEEF]", "[index@r"},
			drive: disclose("lookup · Done", []string{"Atlas", "[index", "Bloom", "Cedar", "Delta", "Ember"}, "lookup", "120 ms", "Done", "7 lines"),
		}, "Cedar", "lookup", "120 ms", "Done", "7 lines", "Atlas", "Bloom", "Delta", "Ember", "Open full text"),
		tool.scene("failed", "error", screen{
			items: []item{{kind: rpc.KindMCP, meta: map[string]any{"tool": "read_file", "status": rpc.StatusFailed, "error": map[string]string{"message": failure}}}},
			drive: disclose("read_file · Failed", nil, "read_file", "Failed", "1 line", failure),
		}, failure, "read_file", "Failed", "1 line", "Open full text"),
		tool.scene("unavailable", "retry", screen{
			items: []item{lookup}, setup: func(f *guitest.Fixture) {
				f.Handlers["dalgona/history/content/read"] = func(context.Context, jsontext.Value) (any, error) {
					return nil, rpc.NativeKind(rpc.ErrorUnavailable)
				}
			}, absent: []string{readResult},
			drive: disclose(readCall, []string{readResult}, "Retry", "read_file", "Done", "75 ms"),
		}, "Retry", "read_file", "Done", "75 ms", "Open full text"),
		timeoutScene(tool, screen{
			active: true, items: []item{{kind: rpc.KindDynamic, meta: map[string]any{"tool": "ask", "status": rpc.StatusInProgress}}},
			drive: timeoutQuestion, absent: []string{"Failed", "Details", "Open full text", "Index source", "Which catalog should I compare?", "Sample", "Draft"},
		}),
		tool.scene("grouped", "folded", screen{items: adjacent, drive: foldedCalls, absent: []string{commandResult, readResult, "Open full text"}},
			"Details", "read_file", "75 ms", "Shell", commandLabel, "Done", "exit 0", "0 ms", "1 line"),
		tool.scene("grouped", "expanded", screen{items: adjacent, drive: expandedCalls},
			commandResult, readResult, "read_file", "75 ms", "Shell", commandLabel, "Done", "exit 0", "0 ms", "1 line", "Open full text"),
	}
}

func details(t *testing.T, r *guitest.Rig, call string) platform.SemanticNode {
	t.Helper()
	viewport := r.Access.Find(t, "Transcript", platform.RoleDocument).Bounds
	for _, n := range r.Access.Nodes {
		if n.Role != platform.RoleButton || n.Name != "Details" || n.Description != call {
			continue
		}
		if n.Disabled || n.Bounds.Empty() || !n.Bounds.In(viewport) {
			t.Fatalf("unusable disclosure for %q: %+v", call, n)
		}
		return n
	}
	t.Fatalf("missing Details for %q", call)
	return platform.SemanticNode{}
}

func foldedDetails(t *testing.T, r *guitest.Rig, call string) platform.SemanticNode {
	t.Helper()
	n := details(t, r, call)
	if !n.Expandable || n.Expanded || n.Selected {
		t.Fatalf("expected folded %q, got %+v", call, n)
	}
	return n
}

func expandedDetails(t *testing.T, r *guitest.Rig, call string) platform.SemanticNode {
	t.Helper()
	n := details(t, r, call)
	checkExpanded(t, n, call)
	return n
}

func checkExpanded(t *testing.T, n platform.SemanticNode, call string) {
	t.Helper()
	if n.Description != call || !n.Expandable || !n.Expanded || !n.Selected {
		t.Fatalf("expected expanded %q, got %+v", call, n)
	}
}

func checkFolded(t *testing.T, r *guitest.Rig, hidden ...string) {
	t.Helper()
	rejectLabels(t, r, "Open full text")
	rejectLabels(t, r, hidden...)
	for _, n := range r.Access.Nodes {
		if n.Role == platform.RoleCode && n.Value != "" {
			t.Fatalf("folded record exposed %q", n.Value)
		}
	}
}

func disclose(call string, hidden []string, facts ...string) func(*testing.T, *guitest.Rig) {
	return func(t *testing.T, r *guitest.Rig) {
		expect(t, r, facts...)
		checkFolded(t, r, hidden...)
		foldedDetails(t, r, call)
		click(t, r, "Details")
		expect(t, r, "Open full text")
		expandedDetails(t, r, call)
	}
}

func runningCommand(t *testing.T, r *guitest.Rig) {
	expect(t, r, "Shell", commandLabel, "Working")
	checkFolded(t, r, "exit ", "0 ms")
	foldedDetails(t, r, commandCall+"Working")
	stream("item/commandExecution/outputDelta", "aggregatedOutput", "Read ", "12 records")(t, r)
	disclose(commandCall+"Working", []string{"Read 12 records", "exit ", "0 ms"}, "Working", "15 bytes")(t, r)
}

func foldedCalls(t *testing.T, r *guitest.Rig) {
	expect(t, r, "read_file", "75 ms", "Shell", commandLabel, "Done", "exit 0", "0 ms", "1 line")
	checkFolded(t, r, commandResult, readResult)
	foldedDetails(t, r, readCall)
	foldedDetails(t, r, commandCall+"Done")
}

func expandedCalls(t *testing.T, r *guitest.Rig) {
	foldedCalls(t, r)
	r.Access.Request(t, foldedDetails(t, r, readCall), platform.ActionActivate)
	expect(t, r, readResult, "Open full text")
	rejectLabels(t, r, commandResult)
	expandedDetails(t, r, readCall)
	r.Access.Request(t, foldedDetails(t, r, commandCall+"Done"), platform.ActionActivate)
	expect(t, r, readResult, commandResult)
	r.Access.Request(t, expandedDetails(t, r, readCall), platform.ActionActivate)
	expect(t, r, commandResult)
	rejectLabels(t, r, readResult)
	expandedDetails(t, r, commandCall+"Done")
	r.Access.Request(t, foldedDetails(t, r, readCall), platform.ActionActivate)
	expect(t, r, readResult, commandResult)
	expandedDetails(t, r, readCall)
	expandedDetails(t, r, commandCall+"Done")
}

func timeoutScene(u route, s screen) cases.Case {
	return cases.Case{Component: u.component, Route: u.name, State: "timed-out", Step: "resolved", Scene: guitest.Scene{Setup: s.history}, Exercise: func(t *testing.T, r *guitest.Rig) {
		s.checkRecords(t, r)
		require(t, r.Fixture.Notify("turn/started", rpc.TurnStartedNotification{ThreadID: guitest.ThreadID, Turn: rpc.Turn{ID: turnID, Status: rpc.StatusInProgress, StartedAt: guitest.BaseUnix - 8}}))
		require(t, r.Until("active catalog turn", func() bool { return thread(t, r).ActiveTurn == turnID }))
		s.drive(t, r)
		s.checkRecords(t, r)
		rejectOperationText(t, r, s.absent)
	}}
}

func questionBounds(r *guitest.Rig, label string) image.Rectangle {
	for _, n := range slices.Backward(r.Nodes) {
		if n.Desc.Label == label {
			return n.Desc.Bounds
		}
	}
	return image.Rectangle{}
}

func revealQuestionText(t *testing.T, r *guitest.Rig, area image.Rectangle, label string) {
	t.Helper()
	at := f32.Pt(float32(area.Min.X+area.Max.X)/2, float32(area.Min.Y+area.Max.Y)/2)
	seen := 0
	for range 16 {
		b := questionBounds(r, label)
		if b.Empty() || area.Empty() {
			break
		}
		part := b.Intersect(area).Sub(b.Min)
		if part.Min.Y <= seen && part.Dx() == b.Dx() {
			seen = max(seen, part.Max.Y)
		}
		if seen == b.Dy() {
			return
		}
		step := max(1, area.Dy()/2)
		if b.Min.Y+seen < area.Min.Y {
			step = -step
		}
		require(t, r.Input(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: at, Scroll: f32.Pt(0, float32(step))}))
		require(t, r.Advance(0))
	}
	t.Fatalf("%q at %v in %v: only %d pixels revealed", label, questionBounds(r, label), area, seen)
}

func checkQuestionRow(t *testing.T, r *guitest.Rig, labels ...string) {
	t.Helper()
	if !visible(r, "Ask") {
		require(t, r.ScrollTranscriptUp())
		require(t, r.Advance(0))
	}
	for _, label := range labels {
		revealQuestionText(t, r, r.Access.Find(t, "Transcript", platform.RoleDocument).Bounds, label)
	}
}

func checkQuestionControls(t *testing.T, dialog platform.SemanticNode, controls ...platform.SemanticNode) {
	t.Helper()
	for _, n := range controls {
		if n.Parent != dialog.ID || n.Bounds.Empty() || !n.Bounds.In(dialog.Bounds) || n.Disabled {
			t.Fatalf("unusable question control: %+v", n)
		}
	}
}

func catalogDialog(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	t.Helper()
	dialog := r.Access.Find(t, "Answer this question", platform.RoleDialog)
	heading := r.Access.Find(t, "Index source", platform.RoleHeading)
	page := r.Access.Find(t, "Index source", platform.RoleDocument)
	review := r.Access.Find(t, "Review", platform.RoleButton)
	if dialog.Bounds.Empty() || !dialog.Bounds.In(image.Rectangle{Max: r.Size}) {
		t.Fatalf("question outside window: %+v", dialog)
	}
	checkQuestionControls(t, dialog, heading, page, review)
	const kicker = "Question required · on Local"
	const status = "1 of 1 · 5:00 left"
	clock := questionBounds(r, status)
	if clock.Empty() || !clock.In(heading.Bounds) || heading.Description != kicker+". "+status+". Recommendations apply at timeout." {
		t.Fatalf("expected %q at receipt, got bounds %v in heading %+v", status, clock, heading)
	}
	if b := questionBounds(r, kicker); b.Empty() || !b.In(heading.Bounds) {
		revealQuestionText(t, r, page.Bounds, kicker)
	}
	revealQuestionText(t, r, page.Bounds, "Index source")
	revealQuestionText(t, r, page.Bounds, "Which catalog should I compare?")
	return dialog
}

func checkReceiptReader(t *testing.T, r *guitest.Rig) {
	t.Helper()
	require(t, r.Until("timeout notice", func() bool {
		return visible(r, "Question timed out") && !r.HasLabel("Loading content") && !r.HasLabel("Formatting…")
	}))
	p := observeTree(r).scoped()
	p.seen = make(map[platform.NodeID]bool)
	before := r.Access.Tree.Snapshot()
	p.checkPage(t, r, before)
	if r.Size.X >= 900 && len(p.rows) > 0 && !p.anyRow() {
		t.Fatal("all receipt rows offscreen")
	}
	p.checkViewport(t, r, before, r.Access.Find(t, "Transcript", platform.RoleDocument))
}

func actionableCatalogQuestion(req state.RequestView, method string) bool {
	return req.Method == method && req.Turn == turnID && req.Item == "row-0" && req.Actionable && len(req.Params) > 0 && req.QuestionCount == 1
}

func timeoutQuestion(t *testing.T, r *guitest.Rig) {
	const id, method = "choose-catalog", "item/tool/requestUserInput"
	checkQuestionRow(t, r, "Ask", "Working")
	checkFolded(t, r, "Details", "1 question", "Timed out")
	require(t, r.Fixture.Request(id, method, rpc.ToolRequestUserInputParams{
		ThreadID: guitest.ThreadID, TurnID: turnID, ItemID: "row-0", IsBlocking: true,
		ServerTime: guitest.BaseUnix * 1000, ExpiresAt: (guitest.BaseUnix + 300) * 1000,
		Questions: []rpc.ToolRequestUserInputQuestion{{
			ID: "q1", Header: "Index source", Question: "Which catalog should I compare?", IsOther: true,
			Default: &rpc.QuestionDefault{Picks: []string{"o1"}},
			Options: []rpc.ToolRequestUserInputOption{
				{ID: "o1", Label: "Sample", Description: "Use the published example."},
				{ID: "o2", Label: "Draft", Description: "Use the local revision."},
			},
		}},
	}))
	require(t, r.Until("catalog request details", func() bool {
		q := thread(t, r).Requests
		if len(q) != 1 {
			return false
		}
		req := q[0]
		return req.Key == (state.RequestKey{Thread: thread(t, r).Key, Request: id}) && actionableCatalogQuestion(req, method)
	}))
	if at := thread(t, r).Requests[0].ReceivedAt; !at.Equal(r.Now) {
		t.Fatalf("catalog question received at %v, turn clock %v", at, r.Now)
	}
	dialog := catalogDialog(t, r)
	require(t, r.Fixture.Notify("serverRequest/resolved", rpc.ServerRequestResolvedNotification{
		ThreadID: guitest.ThreadID, RequestID: id, Resolution: "timedOut",
	}))
	want := state.ResolvedRequest{
		Key: state.RequestKey{Thread: thread(t, r).Key, Request: id}, Method: method,
		Turn: turnID, Item: "row-0", QuestionCount: 1, Resolution: "timedOut",
	}
	require(t, r.Until("timeout attached to the question row", func() bool {
		v := thread(t, r)
		_, open := r.Access.Tree.Snapshot().Node(dialog.ID)
		return !open && len(v.Requests) == 0 && len(v.Resolved) == 1 && v.Resolved[0] == want
	}))
	checkReceiptReader(t, r)
	checkQuestionRow(t, r, "Ask", "1 question", "Timed out")
	checkFolded(t, r)
	if _, replied := r.Fixture.Response(id); replied {
		t.Fatal("timeout submitted a local answer")
	}
}

func checkOperationView(t *testing.T, r *guitest.Rig, labels, absent []string) {
	t.Helper()
	switch {
	case slices.Contains(labels, "Details"):
		checkFolded(t, r)
		checkClosedControls(t, r)
	case slices.Contains(labels, "Retry"):
		checkRetryView(t, r)
	default:
		checkOutput(t, r, labels)
	}
	rejectOperationText(t, r, absent)
}

func checkRetryView(t *testing.T, r *guitest.Rig) {
	t.Helper()
	transcript := r.Access.Find(t, "Transcript", platform.RoleDocument)
	for _, name := range [...]string{"Retry", "Open full text", "Details"} {
		n := r.Access.Find(t, name, platform.RoleButton)
		if n.Disabled || n.Parent != transcript.ID || n.Action == "" {
			t.Fatalf("unusable %q for %q at %v: %+v", name, readCall, r.Size, n)
		}
		if name == "Details" {
			checkExpanded(t, n, readCall)
		}
		if n.Bounds.Empty() {
			if b, ok := r.Button(name); ok && b.Desc.Bounds.Overlaps(transcript.Bounds) {
				t.Fatalf("visible %q at %v has no accessible bounds in %v", name, b.Desc.Bounds, transcript.Bounds)
			}
			t.Logf("%q for %q is clipped in transcript %v at %v", name, readCall, transcript.Bounds, r.Size)
		}
	}
}

func rejectOperationText(t *testing.T, r *guitest.Rig, absent []string) {
	t.Helper()
	if len(absent) == 0 {
		return
	}
	rejectLabels(t, r, absent...)
	for _, n := range r.Access.Nodes {
		for _, text := range absent {
			if strings.Contains(n.Name, text) || strings.Contains(n.Description, text) || strings.Contains(n.Value, text) {
				t.Fatalf("unexpected %q in %s at %v", text, n.ID, r.Size)
			}
		}
	}
}

func checkClosedControls(t *testing.T, r *guitest.Rig) {
	t.Helper()
	if _, ok := r.Button("Details"); !ok {
		require(t, r.ScrollTranscriptUp())
		expect(t, r, "Shell", commandLabel)
	}
	r.Access.Find(t, "Details", platform.RoleButton)
	for _, n := range r.Access.Nodes {
		if n.Name == "Details" && (n.Disabled || !n.Expandable || n.Expanded || n.Selected) {
			t.Fatalf("expected folded record at %v, got %+v", r.Size, n)
		}
	}
}

func checkOutput(t *testing.T, r *guitest.Rig, labels []string) {
	t.Helper()
	for _, n := range r.Access.Nodes {
		if n.Role == platform.RoleCode && slices.Contains(labels, strings.TrimSuffix(n.Value, "\n")) {
			return
		}
	}
	t.Fatalf("no disclosed output matching %q at %v", labels, r.Size)
}
