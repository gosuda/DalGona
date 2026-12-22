//go:build gui

package documents

import (
	"fmt"
	"image"
	"strings"
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func Cases() []cases.Case {
	var gallery []cases.Case
	for _, group := range [][]cases.Case{transcripts(), documents(), changes(), reviews()} {
		gallery = append(gallery, group...)
	}
	return gallery
}

func require(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func turn(id string, items ...rpc.ItemHeader) rpc.HistoryTurn {
	return rpc.HistoryTurn{
		TurnID: id, TurnRevision: "revision-" + id, Status: rpc.StatusCompleted,
		StartedAt: guitest.BaseUnix - 45, CompletedAt: guitest.BaseUnix - 12, DurationMs: 33_000,
		NextItemIndex: len(items), ItemsComplete: true, Items: items,
	}
}

func message(text string) guitest.Scene {
	return guitest.Scene{Setup: func(f *guitest.Fixture) error {
		item, err := f.Item("reply", rpc.KindAgent, nil, guitest.Field{Name: "text", Data: text})
		if err != nil {
			return err
		}
		f.Turns = []rpc.HistoryTurn{turn("turn-1", item)}
		return nil
	}}
}

func thread(t *testing.T, r *guitest.Rig) *state.ThreadView {
	t.Helper()
	v, ok := r.View.Thread(state.ThreadKey{Endpoint: guitest.EndpointID, Thread: guitest.ThreadID})
	if !ok || !v.Live || v.Err != nil {
		t.Fatal("expected an open live document thread")
	}
	return v
}

func focusTranscript(t *testing.T, r *guitest.Rig) {
	t.Helper()
	tag := r.Transcript.FocusTag()
	r.Access.Request(t, r.Access.Find(t, "Transcript", platform.RoleDocument), platform.ActionFocus)
	require(t, r.Until("transcript keyboard focus", func() bool { return r.Router.Source().Focused(tag) }))
}

func visibleInTranscript(t *testing.T, r *guitest.Rig, node platform.SemanticNode) platform.SemanticNode {
	t.Helper()
	viewport := r.Access.Find(t, "Transcript", platform.RoleDocument).Bounds
	if node.Bounds.Empty() || !node.Bounds.In(viewport) {
		t.Fatalf("%q %q bounds %v not visible in Transcript %v at %v", node.Name, node.Description, node.Bounds, viewport, r.Size)
	}
	return node
}

func transcripts() []cases.Case {
	empty := guitest.Scene{Setup: func(f *guitest.Fixture) error {
		f.Turns = []rpc.HistoryTurn{}
		return nil
	}}
	history := guitest.Scene{Setup: longHistory}
	tools := guitest.Scene{Setup: adjacentTools}
	return []cases.Case{
		{Component: 3, Route: "transcript", State: "empty", Step: "open", Scene: empty, Exercise: func(t *testing.T, r *guitest.Rig) {
			if v := thread(t, r); !v.HistoryComplete || len(v.Turns) != 0 || v.ActiveTurn != "" {
				t.Fatal("expected an idle thread without history")
			}
			r.Access.Find(t, "Transcript", platform.RoleDocument)
		}},
		{Component: 3, Route: "transcript", State: "streaming", Step: "second-delta", Scene: empty, Exercise: stream},
		{Component: 3, Route: "transcript", State: "settled", Step: "complete-turn", Scene: empty, Exercise: settle},
		{Component: 3, Route: "transcript", State: "long-history", Step: "detached", Scene: history, Exercise: detached},
		{Component: 3, Route: "transcript", State: "long-history", Step: "jump-to-latest", Scene: history, Exercise: jump},
		{Component: 3, Route: "transcript", State: "find", Step: "wrap-backward", Scene: message("First needle\n\nSecond needle"), Exercise: find},
		{Component: 3, Route: "transcript", State: "selection", Step: "copy-range", Scene: message("## 시작\n\nA **small** change\n\n## 끝"), Exercise: selectRange},
		{Component: 3, Route: "transcript", State: "tool-output", Step: "folded", Scene: tools, Exercise: folded},
		{Component: 3, Route: "transcript", State: "tool-output", Step: "expanded", Scene: tools, Exercise: expanded},
		{Component: 3, Route: "transcript", State: "spilled-output", Step: "read-source-bytes", Scene: guitest.Scene{Setup: spill}, Exercise: sourceBytes},
	}
}

const liveText = "Checking the layout · 검토 중"

func stream(t *testing.T, r *guitest.Rig) {
	t.Helper()
	beginTurn(t, r)
	appendReply(t, r)
}

func beginTurn(t *testing.T, r *guitest.Rig) {
	t.Helper()
	require(t, r.Fixture.Notify("turn/started", map[string]any{"turn": map[string]any{"id": "live", "status": rpc.StatusInProgress, "startedAt": guitest.BaseUnix}}))
	require(t, r.Until("active turn", func() bool {
		return thread(t, r).ActiveTurn == "live"
	}))
}

func appendReply(t *testing.T, r *guitest.Rig) {
	t.Helper()
	require(t, r.Fixture.Notify("item/started", map[string]any{"turnId": "live", "item": rpc.ItemHeader{ID: "answer", Type: rpc.KindAgent, ItemRevision: "draft"}}))
	for _, delta := range []string{"Checking the layout", " · 검토 중"} {
		require(t, r.Fixture.Notify("item/agentMessage/delta", map[string]string{"turnId": "live", "itemId": "answer", "delta": delta}))
	}
	require(t, r.Until("streamed message", func() bool {
		for _, n := range r.Access.Nodes {
			if n.Role == platform.RoleDocument && n.Value == liveText {
				return true
			}
		}
		return false
	}))
	v := thread(t, r)
	last := v.Turns[len(v.Turns)-1]
	if !singleProvisionalReply(last) {
		t.Fatalf("deltas did not produce a single provisional reply: %+v", last)
	}
	r.Access.Find(t, "Transcript", platform.RoleDocument)
}

func singleProvisionalReply(last state.TurnView) bool {
	return last.ID == "live" && last.Status == rpc.StatusInProgress &&
		len(last.Items) == 1 && last.Items[0].Provisional &&
		last.Items[0].Key.Item == "answer" && string(last.Items[0].Tail) == liveText
}

func settle(t *testing.T, r *guitest.Rig) {
	const final = "Layout checked · 검토 완료"
	item, err := r.Fixture.Item("answer", rpc.KindAgent, nil, guitest.Field{Name: "text", Data: final})
	require(t, err)
	stream(t, r)
	require(t, r.Fixture.Notify("item/completed", map[string]any{"turnId": "live", "item": item}))
	require(t, r.Fixture.Notify("turn/completed", map[string]any{"turn": map[string]any{"id": "live", "status": rpc.StatusCompleted, "completedAt": guitest.BaseUnix}}))
	require(t, r.Until("settled replacement", func() bool {
		return thread(t, r).ActiveTurn == "" && r.HasLabel(final)
	}))
	v := thread(t, r)
	if len(v.Turns) != 1 || v.Turns[0].Status != rpc.StatusCompleted || len(v.Turns[0].Items) != 1 || v.Turns[0].Items[0].Provisional || r.HasLabel(liveText) {
		t.Fatal("completed reply did not replace the provisional row")
	}
}

func longHistory(f *guitest.Fixture) error {
	f.Turns = make([]rpc.HistoryTurn, 18)
	for i := range f.Turns {
		id := fmt.Sprintf("section-%02d", len(f.Turns)-i)
		item, err := f.Item(id, rpc.KindAgent, nil, guitest.Field{Name: "text", Data: "## " + id + "\n\n" + strings.Repeat("Compare the sidebar and the editor. ", 5)})
		if err != nil {
			return err
		}
		f.Turns[i] = turn(id, item)
	}
	return nil
}

const jumpLabel = "Jump to latest · 1 new"

func detached(t *testing.T, r *guitest.Rig) {
	t.Helper()
	require(t, r.Wait("section-18"))
	beginTurn(t, r)
	focusTranscript(t, r)
	require(t, r.Key(key.NameHome, 0))
	require(t, r.Wait("Jump to latest", "section-01"))
	first := r.Access.Find(t, "section-01", platform.RoleHeading)
	if r.Size.X >= 900 && first.Bounds.Empty() {
		t.Fatal("Home did not reveal the initial history heading")
	}
	appendReply(t, r)
	require(t, r.Wait(jumpLabel))
	after := r.Access.Find(t, "section-01", platform.RoleHeading)
	if after.ID != first.ID || after.Bounds != first.Bounds || !r.Router.Source().Focused(r.Transcript.FocusTag()) {
		t.Fatalf("new output displaced the detached reader: %v -> %v", first.Bounds, after.Bounds)
	}
}

func jump(t *testing.T, r *guitest.Rig) {
	detached(t, r)
	require(t, r.Click(jumpLabel))
	require(t, r.Until("last row revealed", func() bool { return visibleDocument(r, "Working · new output appears here") }))
	if r.HasLabel("Jump to latest") || r.Router.Source().Focused(r.Transcript.FocusTag()) {
		t.Fatal("jump left unread output or kept focus on the transcript container")
	}
	if visibleDocument(r, liveText) {
		return
	}
	focusTranscript(t, r)
	for range 16 {
		require(t, r.Key(key.NameUpArrow, 0))
		if visibleDocument(r, liveText) {
			require(t, r.Key(key.NameEnd, 0))
			return
		}
	}
	t.Fatal("latest message unreachable above the active turn status")
}

func visibleDocument(r *guitest.Rig, value string) bool {
	for _, n := range r.Access.Nodes {
		if n.Role == platform.RoleDocument && n.Value == value && !n.Bounds.Empty() {
			return true
		}
	}
	return false
}

func find(t *testing.T, r *guitest.Rig) {
	require(t, r.Wait("First needle", "Second needle"))
	focusTranscript(t, r)
	require(t, r.Key("F", key.ModShortcut))
	require(t, r.Wait("Find in transcript"))
	require(t, r.Input(key.EditEvent{Text: "needle"}))
	require(t, r.Wait("1/2"))
	require(t, r.Key(key.NameReturn, key.ModShift))
	require(t, r.Wait("2/2"))
	checkFindField(t, r)
	for _, n := range r.Access.Nodes {
		if n.Value == "Second needle" && n.Selection.Start == 7 && n.Selection.End == 13 {
			return
		}
	}
	t.Fatal("Shift+Enter did not select the second match")
}

func checkFindField(t *testing.T, r *guitest.Rig) {
	t.Helper()
	field := r.Access.Find(t, "Find in transcript", platform.RoleTextField)
	if field.Value != "needle" || r.Access.Tree.Snapshot().Focus() != field.ID {
		t.Fatalf("Find lost query or focus: %+v", field)
	}
	reader := r.Access.Find(t, "Transcript", platform.RoleDocument).Bounds
	if field.Bounds.Empty() || !field.Bounds.In(image.Rectangle{Max: r.Size}) || reader.Empty() || field.Bounds.Overlaps(reader) {
		t.Fatalf("Find editor %v must leave the reader %v visible at %v", field.Bounds, reader, r.Size)
	}
}

func selectRange(t *testing.T, r *guitest.Rig) {
	require(t, r.Wait("시작", "끝"))
	focusTranscript(t, r)
	first := r.Access.Find(t, "시작", platform.RoleHeading)
	last := r.Access.Find(t, "끝", platform.RoleHeading)
	span := platform.TextRange{Start: platform.TextPoint{Node: first.ID}, End: platform.TextPoint{Node: last.ID, Byte: len("끝")}}
	tree := r.Access.Tree
	require(t, tree.SelectTextRange(tree.Snapshot(), span))
	require(t, r.Advance(0))
	require(t, r.Key("C", key.ModShortcut))
	mime, content, ok := r.Router.WriteClipboard()
	if !ok || mime != "application/text" || string(content) != "시작\n\nA small change\n\n끝" {
		t.Fatalf("native selection produced %q %q", mime, content)
	}
}

func adjacentTools(f *guitest.Fixture) error {
	read, err := f.Item("read", rpc.KindMCP, map[string]any{"tool": "read_file", "status": rpc.StatusCompleted, "durationMs": 120},
		guitest.Field{Name: "result", Data: `{"content":[{"type":"text","text":"package layout"}]}`, JSON: true})
	if err != nil {
		return err
	}
	cmd, err := f.Item("run", rpc.KindCommand, map[string]any{"status": rpc.StatusCompleted, "exitCode": 0, "durationMs": 300},
		guitest.Field{Name: "command", Data: "go test ./layout"}, guitest.Field{Name: "aggregatedOutput", Data: "ok layout"})
	if err != nil {
		return err
	}
	f.Turns = []rpc.HistoryTurn{turn("turn-1", read, cmd)}
	return nil
}

const (
	layoutCommand = "$ go test ./layout"
	readOutput    = "package layout"
	testOutput    = "ok layout"
)

type toolPair struct {
	read, command         *platform.SemanticNode
	readCode, commandCode *platform.SemanticNode
}

func (p *toolPair) addDetails(t *testing.T, n *platform.SemanticNode, readOpen, commandOpen bool) {
	t.Helper()
	var open bool
	switch {
	case strings.Contains(n.Description, "read_file"):
		p.read, open = n, readOpen
	case strings.Contains(n.Description, layoutCommand):
		p.command, open = n, commandOpen
	default:
		t.Fatalf("unidentified Details control: %+v", n)
	}
	if n.Role != platform.RoleButton || n.Disabled || !n.Expandable || n.Expanded != open || n.Selected != open {
		t.Fatalf("want usable Details with expanded=%t for %q, got %+v", open, n.Description, n)
	}
}

func toolNodes(t *testing.T, r *guitest.Rig, readOpen, commandOpen bool) toolPair {
	t.Helper()
	var pair toolPair
	for i := range r.Access.Nodes {
		n := &r.Access.Nodes[i]
		switch {
		case n.Name == "Details":
			pair.addDetails(t, n, readOpen, commandOpen)
		case n.Role == platform.RoleCode:
			switch strings.TrimSpace(n.Value) {
			case readOutput:
				pair.readCode = n
			case testOutput:
				pair.commandCode = n
			}
		}
	}
	if (pair.readCode != nil) != readOpen || (pair.commandCode != nil) != commandOpen {
		t.Fatalf("want read_file output=%t and command output=%t, got %t and %t", readOpen, commandOpen, pair.readCode != nil, pair.commandCode != nil)
	}
	return pair
}

func (p toolPair) checkOrder(t *testing.T, viewport image.Rectangle) {
	t.Helper()
	bottom := viewport.Min.Y
	for _, n := range [...]*platform.SemanticNode{p.read, p.readCode, p.command, p.commandCode} {
		if n == nil || n.Bounds.Empty() {
			continue
		}
		if !n.Bounds.In(viewport) || n.Bounds.Min.Y < bottom {
			t.Fatalf("expected %q %q below y=%d inside Transcript %v, got %v", n.Description, n.Value, bottom, viewport, n.Bounds)
		}
		bottom = n.Bounds.Max.Y
	}
}

func toolLinesContained(n *platform.SemanticNode) bool {
	for _, line := range n.Lines {
		if !line.Bounds.In(n.Bounds) {
			return false
		}
	}
	return len(n.Lines) > 0
}

func completeTool(r *guitest.Rig, n *platform.SemanticNode) bool {
	if n == nil || n.Bounds.Empty() {
		return false
	}
	if n.Role == platform.RoleCode {
		return toolLinesContained(n)
	}
	for _, raw := range r.Nodes {
		if raw.Desc.Label == n.Name && raw.Desc.Bounds == n.Bounds && !raw.Desc.Disabled {
			return true
		}
	}
	return false
}

func checkJumpClearOfFullText(t *testing.T, r *guitest.Rig, viewport image.Rectangle) bool {
	t.Helper()
	jump, ok := r.Button("Jump to latest")
	if !ok {
		return false
	}
	if jump.Desc.Disabled || jump.Desc.Bounds.Empty() || !jump.Desc.Bounds.In(image.Rectangle{Max: r.Size}) || jump.Desc.Bounds.Min.Y < viewport.Max.Y {
		t.Fatalf("Jump to latest %v is not below Transcript %v inside %v", jump.Desc.Bounds, viewport, r.Size)
	}
	return checkFullTextButtons(t, r, jump.Desc.Bounds)
}

func checkFullTextButtons(t *testing.T, r *guitest.Rig, jumpBounds image.Rectangle) bool {
	t.Helper()
	var full bool
	for _, n := range r.Access.Nodes {
		if n.Role != platform.RoleButton || n.Name != "Open full text" {
			continue
		}
		if jumpBounds.Overlaps(n.Bounds) {
			t.Fatalf("Jump to latest %v overlaps Open full text %v", jumpBounds, n.Bounds)
		}
		full = full || completeTool(r, &n)
	}
	return full
}

func closedTools(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	t.Helper()
	focusTranscript(t, r)
	require(t, r.Key(key.NameEnd, 0))
	require(t, r.Wait("300 ms", "exit 0", layoutCommand, "1 line"))
	end := toolNodes(t, r, false, false)
	end.checkOrder(t, transcriptViewport(t, r))
	command := end.command
	if !completeTool(r, command) {
		t.Fatal("End did not reveal the folded command")
	}
	commandID := command.ID
	require(t, r.Key(key.NameHome, 0))
	require(t, r.Wait("read_file", "120 ms"))
	for range 48 {
		pair := toolNodes(t, r, false, false)
		pair.checkOrder(t, transcriptViewport(t, r))
		if r.HasLabel(readOutput) || r.HasLabel(testOutput) {
			t.Fatal("a closed call exposed its output")
		}
		if completeTool(r, pair.read) && pair.read.ID != commandID {
			return *pair.read
		}
		require(t, r.Key(key.NameDownArrow, 0))
	}
	t.Fatal("could not reveal a distinct folded read_file control")
	return platform.SemanticNode{}
}

func folded(t *testing.T, r *guitest.Rig) { closedTools(t, r) }

func openTool(t *testing.T, r *guitest.Rig, n platform.SemanticNode, output string) {
	t.Helper()
	r.Access.Request(t, visibleInTranscript(t, r, n), platform.ActionActivate)
	if err := r.Until("expanded tool output", func() bool {
		for _, row := range r.Access.Nodes {
			if row.Role == platform.RoleCode && strings.TrimSpace(row.Value) == output {
				return true
			}
		}
		return false
	}); err != nil {
		t.Fatalf("opening %q: %v", n.Description, err)
	}
}

func expanded(t *testing.T, r *guitest.Rig) {
	read := closedTools(t, r)
	openTool(t, r, read, readOutput)
	focusTranscript(t, r)
	require(t, r.Key(key.NameEnd, 0))
	pair := toolNodes(t, r, true, false)
	pair.checkOrder(t, transcriptViewport(t, r))
	if r.HasLabel(testOutput) || !completeTool(r, pair.command) || pair.command.ID == read.ID {
		t.Fatal("opening read_file did not leave a distinct folded command")
	}
	openTool(t, r, *pair.command, testOutput)
	checkExpandedTools(t, r)
}

func transcriptViewport(t *testing.T, r *guitest.Rig) image.Rectangle {
	t.Helper()
	viewport := r.Access.Find(t, "Transcript", platform.RoleDocument).Bounds
	if viewport.Empty() || !viewport.In(image.Rectangle{Max: r.Size}) {
		t.Fatalf("Transcript %v is not visible at %v", viewport, r.Size)
	}
	return viewport
}

func checkExpandedTools(t *testing.T, r *guitest.Rig) {
	t.Helper()
	focusTranscript(t, r)
	require(t, r.Key(key.NameEnd, 0))
	var readSeen, commandSeen, fullSeen bool
	for range 80 {
		viewport := transcriptViewport(t, r)
		current := toolNodes(t, r, true, true)
		current.checkOrder(t, viewport)
		readSeen = readSeen || completeTool(r, current.readCode)
		commandSeen = commandSeen || completeTool(r, current.commandCode)
		fullSeen = checkJumpClearOfFullText(t, r, viewport) || fullSeen
		if readSeen && commandSeen && (fullSeen || !r.HasLabel("Jump to latest")) {
			return
		}
		require(t, r.Key(key.NameUpArrow, 0))
	}
	t.Fatalf("incomplete expanded tools: read=%t command=%t full text=%t", readSeen, commandSeen, fullSeen)
}
