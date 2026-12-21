//go:build gui

package transcript_test

import (
	"encoding/json/jsontext"
	"image"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/decision"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
	"github.com/gosuda/dalgona/internal/dalgona/gui/transcript"
)

const (
	f2Endpoint       = client.EndpointID("/home/u/.dalgona")
	firstFrameBudget = 120
	f2CommandMethod  = "item/commandExecution/requestApproval"
	f2QuestionMethod = "item/tool/requestUserInput"
	f2CommandParams  = `{"threadId":"t1","turnId":"u1","itemId":"c1","startedAtMs":1,"command":"echo ok","cwd":"/work/repo","reason":"check"}`
	f2QuestionParams = `{"threadId":"t1","turnId":"u1","itemId":"q1","isBlocking":true,"questions":[{"id":"q1","header":"Note","question":"Enter note","isOther":true,"isSecret":false,"multiSelect":false,"options":[]}]}`
)

type spyPanel struct {
	opens []shell.Route
}

func (p *spyPanel) Opened(r shell.Route) {
	p.opens = append(p.opens, r)
}

func (p *spyPanel) Layout(layout.Context, shell.Env) layout.Dimensions {
	return layout.Dimensions{Size: image.Pt(200, 120)}
}

type shellFocusRig struct {
	t          *testing.T
	shell      *shell.Shell
	transcript *transcript.Transcript
	dock       *decision.Dock
	help       *spyPanel
	changes    *spyPanel
	router     *input.Router
	ax         *accesstest.Frame
	now        time.Time
	size       image.Point
	intents    []state.Intent
	nodes      []input.SemanticNode
}

func newShellFocusRig(t *testing.T) *shellFocusRig { return newShellFocusRigWithSidebar(t, 0) }

func newShellFocusRigWithSidebar(t *testing.T, sidebarWidth int) *shellFocusRig {
	t.Helper()
	shaper, err := platform.NewShaper()
	if err != nil {
		t.Fatal(err)
	}
	tr := transcript.New(transcript.Deps{})
	t.Cleanup(tr.Close)
	dk := decision.NewDock()
	help := &spyPanel{}
	changes := &spyPanel{}
	rig := &shellFocusRig{
		t:          t,
		transcript: tr,
		dock:       dk,
		help:       help,
		changes:    changes,
		router:     new(input.Router),
		now:        time.Unix(1_800_000_000, 0),
		size:       image.Pt(1280, 900),
	}
	rig.shell = shell.New(shell.Config{
		Shaper:       shaper,
		Window:       "window-1",
		SidebarWidth: sidebarWidth,
		Submit:       func(i state.Intent) { rig.intents = append(rig.intents, i) },
		Parts: shell.Parts{
			Transcript: tr,
			Request:    dk,
			Panels: map[string]shell.Panel{
				"help":    help,
				"changes": changes,
			},
		},
	})
	return rig
}

func (r *shellFocusRig) frame(v *state.View) {
	r.t.Helper()
	r.now = r.now.Add(16 * time.Millisecond)
	ops := new(op.Ops)
	gtx := layout.Context{
		Ops:         ops,
		Now:         r.now,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(r.size),
		Source:      r.router.Source(),
	}
	gtx = r.ax.Begin(gtx)
	r.shell.Layout(gtx, shell.Frame{Theme: theme.Night, View: v, Still: true})
	r.router.Frame(ops)
	r.ax.End(r.t, gtx)
	r.nodes = r.router.AppendSemantics(r.nodes[:0])
}

func (r *shellFocusRig) settle(v *state.View) {
	r.frame(v)
	r.frame(v)
	r.frame(v)
}

func (r *shellFocusRig) frameUntil(v *state.View, ready func() bool) bool {
	for range firstFrameBudget {
		if ready() {
			return true
		}
		r.frame(v)
	}
	return ready()
}

func (r *shellFocusRig) press(v *state.View, name key.Name, mods key.Modifiers) {
	r.router.Queue(
		key.Event{Name: name, Modifiers: mods, State: key.Press},
		key.Event{Name: name, Modifiers: mods, State: key.Release},
	)
	r.frame(v)
}

func (r *shellFocusRig) click(v *state.View, label string, class semantic.ClassOp) {
	r.t.Helper()
	for _, n := range r.nodes {
		if n.Desc.Label == label && (class == semantic.Unknown || n.Desc.Class == class) {
			b := n.Desc.Bounds
			at := f32.Pt(float32(b.Min.X+b.Max.X)/2, float32(b.Min.Y+b.Max.Y)/2)
			r.router.Queue(
				pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at},
				pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at},
			)
			r.frame(v)
			return
		}
	}
	r.t.Fatalf("no semantic node %q (%v) among %v", label, class, r.labels())
}

func (r *shellFocusRig) labels() []string {
	out := make([]string, 0, len(r.nodes))
	for _, n := range r.nodes {
		if n.Desc.Label != "" {
			out = append(out, n.Desc.Label)
		}
	}
	return out
}

func (r *shellFocusRig) has(fragment string) bool {
	return slices.ContainsFunc(r.labels(), func(l string) bool { return strings.Contains(l, fragment) })
}

func (r *shellFocusRig) answers() []state.Answer {
	var out []state.Answer
	for _, i := range r.intents {
		if a, ok := i.(state.Answer); ok {
			out = append(out, a)
		}
	}
	return out
}

func f2View(reqMethod, reqParams string) (*state.View, state.ThreadKey) {
	tk := state.ThreadKey{Endpoint: f2Endpoint, Thread: "t1"}
	link := client.Link{Endpoint: f2Endpoint, Generation: 1}
	cmdHeader := rpc.ItemHeader{
		ID:           "cmd1",
		ItemRevision: "rev1",
		Type:         rpc.KindCommand,
		Metadata: map[string]jsontext.Value{
			"command": jsontext.Value(`"echo needle"`),
			"status":  jsontext.Value(`"completed"`),
		},
	}
	tv := &state.ThreadView{
		Key:             tk,
		Phase:           client.PhaseConnected,
		Live:            true,
		Link:            link,
		HistoryID:       "h1",
		HistoryComplete: true,
		Thread:          state.ThreadSummary{ID: "t1", Name: "Work"},
		Turns: []state.TurnView{{
			ID:            "u1",
			Status:        rpc.StatusCompleted,
			ItemsComplete: true,
			Items: []state.ItemView{{
				Key:    state.ItemKey{Turn: "u1", Item: "cmd1"},
				Header: cmdHeader,
				Field:  "output",
				Tail:   []byte("needle line\n"),
			}},
		}},
		Requests: []state.RequestView{{
			Key:        state.RequestKey{Thread: tk, Request: "req-1"},
			Method:     reqMethod,
			Params:     jsontext.Value(reqParams),
			Actionable: true,
			Arrival:    1,
		}},
	}
	snap := state.Snapshot{
		Endpoints: []state.EndpointView{{
			ID: f2Endpoint, Label: "local", Kind: client.EndpointLocal, Phase: client.PhaseConnected, Live: true, Link: link,
		}},
		Lanes: map[client.EndpointID]state.LaneView{
			f2Endpoint: {Loaded: true, Rows: []state.ThreadSummary{tv.Thread}},
		},
		Threads: []*state.ThreadView{tv},
	}
	return snap.View(), tk
}

func TestTranscriptFindSuppressesApprovalAndHelp(t *testing.T) {
	rig := newShellFocusRig(t)
	v, tk := f2View(f2CommandMethod, f2CommandParams)
	rig.shell.Adopt(tk)
	rig.settle(v)

	rig.press(v, "F", key.ModShortcut)
	rig.settle(v)
	if !rig.has("Find in transcript") {
		t.Fatalf("Transcript Find did not open; labels=%v", rig.labels())
	}

	rig.intents = nil
	rig.press(v, key.NameReturn, key.ModShortcut)
	rig.settle(v)
	if ans := rig.answers(); len(ans) != 0 {
		t.Fatalf("Cmd/Ctrl+Enter inside Transcript Find approved pending request: %+v", ans)
	}

	rig.press(v, "?", key.ModShift)
	rig.settle(v)
	if len(rig.help.opens) != 0 {
		t.Fatalf("typing ? inside Transcript Find opened Help: %+v", rig.help.opens)
	}
}

func TestTranscriptFullTextOverlaySuppressesApprovalAndHelp(t *testing.T) {
	rig := newShellFocusRig(t)
	v, tk := f2View(f2CommandMethod, f2CommandParams)
	rig.shell.Adopt(tk)
	rig.settle(v)

	rig.click(v, "Details", semantic.Button)
	rig.settle(v)
	rig.click(v, "Open full text", semantic.Button)
	rig.settle(v)
	if !rig.has("Full text") {
		t.Fatalf("Full text overlay did not mount; labels=%v", rig.labels())
	}

	rig.intents = nil
	rig.press(v, key.NameReturn, key.ModShortcut)
	rig.settle(v)
	if ans := rig.answers(); len(ans) != 0 {
		t.Fatalf("Cmd/Ctrl+Enter inside Full text overlay approved pending request: %+v", ans)
	}

	rig.press(v, "?", key.ModShift)
	rig.settle(v)
	if len(rig.help.opens) != 0 {
		t.Fatalf("typing ? while Full text overlay is open opened Help: %+v", rig.help.opens)
	}

	rig.press(v, "D", key.ModShortcut|key.ModShift)
	rig.settle(v)
	if rig.shell.DrawerOpen() {
		t.Fatal("Cmd/Ctrl+Shift+D opened inspection drawer while Full text overlay is open")
	}

	rig.press(v, "F", key.ModShortcut)
	rig.settle(v)
	rig.press(v, "?", key.ModShift)
	rig.settle(v)
	if len(rig.help.opens) != 0 {
		t.Fatalf("typing ? inside Full text Find opened Help: %+v", rig.help.opens)
	}

	rig.press(v, key.NameEscape, 0)
	rig.settle(v)
	if rig.has("Full text") {
		t.Fatal("Escape did not dismiss Full text overlay")
	}
}

func TestDecisionEditorsSuppressHelpShortcut(t *testing.T) {
	t.Run("declineNote", func(t *testing.T) {
		rig := newShellFocusRig(t)
		v, tk := f2View(f2CommandMethod, f2CommandParams)
		rig.shell.Adopt(tk)
		rig.settle(v)

		rig.click(v, "Decline with note…", semantic.Button)
		rig.settle(v)
		rig.press(v, "?", key.ModShift)
		rig.settle(v)
		if len(rig.help.opens) != 0 {
			t.Fatalf("typing ? inside Decline note opened Help: %+v", rig.help.opens)
		}
	})

	t.Run("questionAnswer", func(t *testing.T) {
		rig := newShellFocusRig(t)
		v, tk := f2View(f2QuestionMethod, f2QuestionParams)
		rig.shell.Adopt(tk)
		rig.settle(v)

		rig.click(v, "Answer for Note", semantic.Unknown)
		rig.settle(v)
		rig.press(v, "?", key.ModShift)
		rig.settle(v)
		if len(rig.help.opens) != 0 {
			t.Fatalf("typing ? inside Question answer opened Help: %+v", rig.help.opens)
		}
	})
}

func (r *shellFocusRig) node(label string) (input.SemanticNode, bool) {
	for _, n := range r.nodes {
		if n.Desc.Label == label && !n.Desc.Bounds.Empty() {
			return n, true
		}
	}
	return input.SemanticNode{}, false
}

func (r *shellFocusRig) bounds(label string) image.Rectangle {
	r.t.Helper()
	n, ok := r.node(label)
	if !ok {
		r.t.Fatalf("no visible semantic node %q among %v", label, r.labels())
	}
	return n.Desc.Bounds
}

func (r *shellFocusRig) sidebarEdge() int {
	if n, ok := r.node("Thread navigation"); ok {
		return n.Desc.Bounds.Max.X
	}
	return 0
}

func (r *shellFocusRig) countLabel(label string) int {
	n := 0
	for _, node := range r.nodes {
		if node.Desc.Label == label {
			n++
		}
	}
	return n
}

func (r *shellFocusRig) typeText(v *state.View, text string) {
	r.t.Helper()
	editor := r.axEditor()
	if r.ax.Tree.Snapshot().Focus() != editor.ID {
		r.t.Fatalf("Find editor %v is not AX-focused (focus=%v)", editor.ID, r.ax.Tree.Snapshot().Focus())
	}
	lo, hi := editor.Selection.Start, editor.Selection.End
	if lo > hi {
		lo, hi = hi, lo
	}
	if lo < 0 || hi > len(editor.Value) {
		r.t.Fatalf("Find editor selection [%d:%d] is outside value %q", lo, hi, editor.Value)
	}
	caret := utf8.RuneCountInString(editor.Value[:lo])
	span := utf8.RuneCountInString(editor.Value[lo:hi])
	want := editor.Value[:lo] + text + editor.Value[hi:]
	r.router.Queue(
		key.EditEvent{Range: key.Range{Start: caret, End: caret + span}, Text: text},
		key.SelectionEvent{Start: caret + utf8.RuneCountInString(text), End: caret + utf8.RuneCountInString(text)},
	)
	for range 12 {
		r.frame(v)
		editor = r.axEditor()
		if editor.Value == want {
			return
		}
		if r.ax.Tree.Snapshot().Focus() != editor.ID {
			r.t.Fatalf("Find editor lost AX focus while typing %q: focus=%v editor=%v value=%q", text, r.ax.Tree.Snapshot().Focus(), editor.ID, editor.Value)
		}
	}
	r.t.Fatalf("typed text %q: Find editor value = %q, want %q", text, editor.Value, want)
}

func waitReviewStatus(t *testing.T, rig *shellFocusRig, v *state.View, fragments ...string) {
	t.Helper()
	for range firstFrameBudget {
		for _, fragment := range fragments {
			if rig.has(fragment) {
				return
			}
		}
		rig.frame(v)
	}
	t.Fatalf("review find status %v never appeared; labels=%v", fragments, rig.labels())
}

func requireReviewQueryAndFocus(t *testing.T, rig *shellFocusRig, v *state.View) {
	t.Helper()
	rig.typeText(v, "!")
	rig.click(v, "Find", semantic.Button)
	waitReviewStatus(t, rig, v, "0 matches in")
	requireAXEditorQuery(t, rig, "needle!")
	rig.press(v, "F", key.ModShortcut)
	rig.settle(v)
	rig.press(v, key.NameDeleteBackward, 0)
	rig.settle(v)
	rig.click(v, "Find", semantic.Button)
	waitReviewStatus(t, rig, v, "matches in", "match in")
	requireAXEditorQuery(t, rig, "needle")
	if rig.has("Type text to find.") {
		t.Fatalf("review query was lost; labels=%v", rig.labels())
	}
}

func (r *shellFocusRig) axEditor() platform.SemanticNode {
	r.t.Helper()
	if r.ax == nil {
		r.t.Fatal("review geometry assertions require the access frame")
	}
	var found []platform.SemanticNode
	for _, n := range r.ax.Nodes {
		if n.Role == platform.RoleTextField && n.Name == "Find in full text" {
			found = append(found, n)
		}
	}
	if len(found) != 1 {
		r.t.Fatalf("review mounted %d Find editors, want exactly one", len(found))
	}
	if found[0].Bounds.Empty() {
		r.t.Fatal("review Find editor has no visible bounds")
	}
	return found[0]
}

func requireAXEditorQuery(t *testing.T, rig *shellFocusRig, want string) {
	t.Helper()
	editor := rig.axEditor()
	if editor.Value != want {
		t.Fatalf("visible Find editor query = %q, want %q", editor.Value, want)
	}
}

func assertShellReviewGeometry(t *testing.T, rig *shellFocusRig) {
	t.Helper()
	editor := rig.axEditor()
	closeButton := rig.bounds("Close")
	if rig.size.X >= int(theme.DrawerDockWidth) {
		assertDockedReviewGeometry(t, rig, editor, closeButton)
		return
	}
	assertModalReviewGeometry(t, rig, editor, closeButton)
}

func assertDockedReviewGeometry(t *testing.T, rig *shellFocusRig, editor platform.SemanticNode, closeButton image.Rectangle) {
	t.Helper()
	sheetMin := editor.Bounds.Min.X - int(theme.Space3)
	dockWidth := closeButton.Max.X + int(theme.Space3) - sheetMin
	maxDock := min(int(theme.DrawerMaxWidth), rig.size.X-int(theme.WorkspaceMinWidth))
	if workspace := sheetMin - rig.sidebarEdge(); workspace < int(theme.WorkspaceMinWidth) {
		t.Fatalf("docked review sheet starts at %d with sidebar edge %d, leaving %d dp of true workspace, want at least %d dp at %d", sheetMin, rig.sidebarEdge(), workspace, int(theme.WorkspaceMinWidth), rig.size.X)
	}
	if dockWidth < int(theme.DrawerMinWidth) || dockWidth > maxDock {
		t.Fatalf("docked review width %d from editor %v and Close %v is outside %d..%d dp at %d", dockWidth, editor.Bounds, closeButton, int(theme.DrawerMinWidth), maxDock, rig.size.X)
	}
	if closeButton.Max.X <= rig.size.X-int(theme.Space8) {
		t.Fatalf("docked review Close %v does not reach the right edge at %d", closeButton, rig.size.X)
	}
	if details := rig.bounds("Details"); details.Max.X > editor.Bounds.Min.X {
		t.Fatalf("transcript opener %v overlaps docked review editor %v", details, editor.Bounds)
	}
	if next := rig.bounds("Next request"); next.Min.X < rig.sidebarEdge() || next.Max.X > sheetMin {
		t.Fatalf("Next request %v is not in the workspace beside the docked review %v", next, editor.Bounds)
	}
}

func assertModalReviewGeometry(t *testing.T, rig *shellFocusRig, editor platform.SemanticNode, closeButton image.Rectangle) {
	t.Helper()
	sheetMin := editor.Bounds.Min.X - int(theme.Space4)
	sheetMax := closeButton.Max.X + int(theme.Space4)
	if sheetMin != int(theme.Space8) {
		t.Fatalf("modal review editor %v leaves %d dp left clearance, want %d", editor.Bounds, sheetMin, int(theme.Space8))
	}
	if rig.size.X-sheetMax != int(theme.Space8) {
		t.Fatalf("modal review Close %v leaves %d dp right clearance, want %d at %d", closeButton, rig.size.X-sheetMax, int(theme.Space8), rig.size.X)
	}
	if next := rig.bounds("Next request"); next.Min.X < sheetMin || next.Max.X > sheetMax {
		t.Fatalf("Next request %v is outside the modal review %d..%d", next, sheetMin, sheetMax)
	}
}

func openShellReviewWithQuery(t *testing.T, rig *shellFocusRig, v *state.View) {
	t.Helper()
	rig.click(v, "Details", semantic.Button)
	rig.settle(v)
	rig.click(v, "Open full text", semantic.Button)
	rig.settle(v)
	if !rig.has("Full text") {
		t.Fatalf("full text review did not open; labels=%v", rig.labels())
	}
	rig.press(v, "F", key.ModShortcut)
	rig.settle(v)
	rig.typeText(v, "needle")
	requireAXEditorQuery(t, rig, "needle")
}

func assertReviewSuspendedOnChild(t *testing.T, rig *shellFocusRig, childKey state.ThreadKey) {
	t.Helper()
	if rig.shell.Open() != childKey || rig.has("Full text") || !rig.has("Accept") {
		t.Fatalf("Next request did not suspend the review onto the waiting request: open=%v labels=%v", rig.shell.Open(), rig.labels())
	}
	if len(rig.answers()) != 0 || countExactIntent(rig, state.OpenView{Window: "window-1", Thread: childKey}) != 1 {
		t.Fatalf("detour granted or misidentified the waiting request: intents=%v", rig.intents)
	}
}

func assertReviewResumedOnBack(t *testing.T, rig *shellFocusRig, v *state.View, originKey, childKey state.ThreadKey) {
	t.Helper()
	rig.click(v, "Back to Work", semantic.Button)
	rig.settle(v)
	if rig.shell.Open() != originKey || !rig.has("Full text") || len(rig.answers()) != 0 {
		t.Fatalf("Back did not resume the suspended review without granting: open=%v labels=%v intents=%v", rig.shell.Open(), rig.labels(), rig.intents)
	}
	if countExactIntent(rig, state.OpenView{Window: "window-1", Thread: originKey}) != 1 || countExactIntent(rig, state.CloseView{Window: "window-1", Thread: childKey}) != 1 {
		t.Fatalf("Back misidentified the return views: intents=%v", rig.intents)
	}
}

func countExactIntent(rig *shellFocusRig, want state.Intent) int {
	n := 0
	for _, i := range rig.intents {
		if i == want {
			n++
		}
	}
	return n
}

func f2DetourSnapshot() (*state.Snapshot, state.ThreadKey, state.ThreadKey) {
	originKey := state.ThreadKey{Endpoint: f2Endpoint, Thread: "t1"}
	childKey := state.ThreadKey{Endpoint: f2Endpoint, Thread: "child"}
	link := client.Link{Endpoint: f2Endpoint, Generation: 1}
	cmdHeader := rpc.ItemHeader{
		ID:           "cmd1",
		ItemRevision: "rev1",
		Type:         rpc.KindCommand,
		Metadata: map[string]jsontext.Value{
			"command": jsontext.Value(`"echo needle"`),
			"status":  jsontext.Value(`"completed"`),
		},
	}
	origin := &state.ThreadView{
		Key:             originKey,
		Phase:           client.PhaseConnected,
		Live:            true,
		Link:            link,
		HistoryID:       "h1",
		HistoryComplete: true,
		Thread:          state.ThreadSummary{ID: "t1", Name: "Work"},
		Turns: []state.TurnView{{
			ID:            "u1",
			Status:        rpc.StatusCompleted,
			ItemsComplete: true,
			Items: []state.ItemView{{
				Key:    state.ItemKey{Turn: "u1", Item: "cmd1"},
				Header: cmdHeader,
				Field:  "output",
				Tail:   []byte("needle line\n"),
			}},
		}},
	}
	child := &state.ThreadView{
		Key:             childKey,
		Phase:           client.PhaseConnected,
		Live:            true,
		Link:            link,
		HistoryID:       "h2",
		HistoryComplete: true,
		Thread:          state.ThreadSummary{ID: "child", Name: "Deploy"},
		Requests: []state.RequestView{{
			Key:        state.RequestKey{Thread: childKey, Request: "req-2"},
			Method:     f2CommandMethod,
			Params:     jsontext.Value(`{"threadId":"child","turnId":"u2","itemId":"c2","startedAtMs":2,"command":"echo deploy","cwd":"/work/repo","reason":"ship"}`),
			Actionable: true,
			Arrival:    2,
		}},
	}
	snap := &state.Snapshot{
		Endpoints: []state.EndpointView{{
			ID: f2Endpoint, Label: "local", Kind: client.EndpointLocal, Phase: client.PhaseConnected, Live: true, Link: link,
		}},
		Lanes: map[client.EndpointID]state.LaneView{
			f2Endpoint: {Loaded: true, Rows: []state.ThreadSummary{origin.Thread, child.Thread}},
		},
		Threads: []*state.ThreadView{origin, child},
		Windows: []state.WindowView{{ID: "window-1", Threads: []state.ThreadKey{originKey}}},
	}
	return snap, originKey, childKey
}

func TestShellReviewResizeAcrossDockWidthKeepsGeometryQueryAndFocus(t *testing.T) {
	rig := newShellFocusRig(t)
	rig.ax = accesstest.New()
	rig.size = image.Pt(int(theme.DrawerDockWidth)-1, 900)
	snap, originKey, _ := f2DetourSnapshot()
	v := snap.View()
	rig.shell.Adopt(originKey)
	rig.settle(v)
	openShellReviewWithQuery(t, rig, v)
	assertShellReviewGeometry(t, rig)
	for _, width := range []int{int(theme.DrawerDockWidth), int(theme.DrawerDockWidth) - 1} {
		rig.size = image.Pt(width, 900)
		rig.settle(v)
		if !rig.has("Full text") {
			t.Fatalf("full text review vanished at width %d; labels=%v", width, rig.labels())
		}
		assertShellReviewGeometry(t, rig)
	}
	requireReviewQueryAndFocus(t, rig, v)

	rig.press(v, "F", key.ModShortcut)
	rig.settle(v)
	rig.press(v, "?", key.ModShift)
	rig.settle(v)
	if len(rig.help.opens) != 0 {
		t.Fatalf("typing ? inside the narrow review opened Help: %+v", rig.help.opens)
	}
	rig.press(v, "D", key.ModShortcut|key.ModShift)
	rig.settle(v)
	if rig.shell.DrawerOpen() {
		t.Fatal("Cmd/Ctrl+Shift+D opened inspection while the narrow review owns the window")
	}
	rig.press(v, key.NameEscape, 0)
	rig.settle(v)
	if rig.has("Full text") {
		t.Fatal("Escape did not dismiss the review after resizing across the dock width")
	}
}

func TestShellNextRequestDetourSuspendsReviewAndBackResumesReaderQuery(t *testing.T) {
	rig := newShellFocusRig(t)
	rig.ax = accesstest.New()
	rig.size = image.Pt(int(theme.DrawerDockWidth), 900)
	snap, originKey, childKey := f2DetourSnapshot()
	v := snap.View()
	rig.shell.Adopt(originKey)
	rig.settle(v)
	openShellReviewWithQuery(t, rig, v)
	assertShellReviewGeometry(t, rig)

	rig.intents = nil
	rig.click(v, "Next request", semantic.Button)
	rig.settle(v)
	assertReviewSuspendedOnChild(t, rig, childKey)

	snap.Windows = []state.WindowView{{ID: "window-1", Threads: []state.ThreadKey{originKey, childKey}}}
	v = snap.View()
	rig.settle(v)
	if countExactIntent(rig, state.CloseView{Window: "window-1", Thread: originKey}) != 1 {
		t.Fatalf("admitted detour did not release only the origin view: intents=%v", rig.intents)
	}
	assertReviewResumedOnBack(t, rig, v, originKey, childKey)
	requireReviewQueryAndFocus(t, rig, v)
}

func requireAXFocus(t *testing.T, rig *shellFocusRig, name string, role platform.Role) {
	t.Helper()
	node := rig.ax.Find(t, name, role)
	if node.Disabled {
		t.Fatalf("AX node %q (%v) is disabled: %+v", name, role, node)
	}
	if node.Bounds.Empty() || !node.Bounds.In(image.Rectangle{Max: rig.size}) {
		t.Fatalf("AX node %q (%v) bounds %v are empty or outside %v", name, role, node.Bounds, rig.size)
	}
	if focus := rig.ax.Tree.Snapshot().Focus(); focus != node.ID {
		t.Fatalf("AX focus = %v, want %q (%v) node %v; labels=%v", focus, name, role, node.ID, rig.labels())
	}
}

func requireReviewTraversalKeptState(t *testing.T, rig *shellFocusRig, originKey state.ThreadKey) {
	t.Helper()
	if rig.shell.Open() != originKey {
		t.Fatalf("review traversal changed the active thread: open=%v want %v; labels=%v", rig.shell.Open(), originKey, rig.labels())
	}
	if len(rig.intents) != 0 || len(rig.answers()) != 0 {
		t.Fatalf("review traversal sent intents=%v answers=%+v", rig.intents, rig.answers())
	}
	if !rig.has("Full text") {
		t.Fatalf("review traversal dismissed the review; labels=%v", rig.labels())
	}
	requireAXEditorQuery(t, rig, "needle")
}

func exerciseModalNextRequestTabCycle(t *testing.T, rig *shellFocusRig, v *state.View, originKey state.ThreadKey) {
	t.Helper()
	rig.size = image.Pt(900, 900)
	openShellReviewWithQuery(t, rig, v)
	assertShellReviewGeometry(t, rig)
	requireAXFocus(t, rig, "Find in full text", platform.RoleTextField)

	rig.intents = nil

	rig.press(v, key.NameTab, key.ModShift)
	rig.settle(v)
	requireAXFocus(t, rig, "Next request", platform.RoleButton)
	requireReviewTraversalKeptState(t, rig, originKey)

	rig.press(v, key.NameTab, key.ModShift)
	rig.settle(v)
	requireAXFocus(t, rig, "Close", platform.RoleButton)
	requireReviewTraversalKeptState(t, rig, originKey)

	rig.press(v, key.NameTab, 0)
	rig.settle(v)
	requireAXFocus(t, rig, "Next request", platform.RoleButton)
	requireReviewTraversalKeptState(t, rig, originKey)

	rig.press(v, key.NameTab, 0)
	rig.settle(v)
	requireAXFocus(t, rig, "Find in full text", platform.RoleTextField)
	requireReviewTraversalKeptState(t, rig, originKey)

	rig.press(v, key.NameTab, key.ModShift)
	rig.settle(v)
	requireAXFocus(t, rig, "Next request", platform.RoleButton)
	requireReviewTraversalKeptState(t, rig, originKey)
}

func TestShellModalReviewNextRequestKeyboardCycle(t *testing.T) {
	activations := []struct {
		name  string
		press key.Name
	}{
		{name: "return", press: key.NameReturn},
		{name: "space", press: key.NameSpace},
	}
	for _, activation := range activations {
		t.Run(activation.name, func(t *testing.T) {
			rig := newShellFocusRig(t)
			rig.ax = accesstest.New()
			rig.size = image.Pt(900, 900)
			snap, originKey, childKey := f2DetourSnapshot()
			v := snap.View()
			rig.shell.Adopt(originKey)
			rig.settle(v)
			exerciseModalNextRequestTabCycle(t, rig, v, originKey)
			rig.press(v, activation.press, 0)
			rig.settle(v)
			assertReviewSuspendedOnChild(t, rig, childKey)
		})
	}
}

func TestShellModalReviewWithoutWaitingRequestSkipsNextRequest(t *testing.T) {
	rig := newShellFocusRig(t)
	rig.ax = accesstest.New()
	rig.size = image.Pt(900, 900)
	snap, originKey, childKey := f2DetourSnapshot()
	for _, thread := range snap.Threads {
		if thread.Key == childKey {
			thread.Requests = nil
		}
	}
	v := snap.View()
	rig.shell.Adopt(originKey)
	rig.settle(v)
	openShellReviewWithQuery(t, rig, v)
	requireAXFocus(t, rig, "Find in full text", platform.RoleTextField)
	if n := rig.countLabel("Next request"); n != 0 {
		t.Fatalf("review without a waiting request mounted %d Next request gio nodes; labels=%v", n, rig.labels())
	}
	for _, node := range rig.ax.Nodes {
		if node.Name == "Next request" {
			t.Fatalf("review without a waiting request mounted AX Next request node %+v; labels=%v", node, rig.labels())
		}
	}

	rig.intents = nil

	rig.press(v, key.NameTab, key.ModShift)
	rig.settle(v)
	requireAXFocus(t, rig, "Close", platform.RoleButton)
	requireReviewTraversalKeptState(t, rig, originKey)

	rig.press(v, key.NameTab, 0)
	rig.settle(v)
	requireAXFocus(t, rig, "Find in full text", platform.RoleTextField)
	requireReviewTraversalKeptState(t, rig, originKey)
}

func (r *shellFocusRig) requireRestoredReviewFirstFrame(v *state.View, originKey state.ThreadKey, expandedSidebar bool) {
	r.t.Helper()
	if !r.frameUntil(v, func() bool { return r.has("Full text") }) {
		r.t.Fatalf("restored review is absent on its first frame; labels=%v", r.labels())
	}
	editor := r.axEditor()
	assertDockedReviewGeometry(r.t, r, editor, r.bounds("Close"))
	if expandedSidebar {
		requireDockedReviewTrueBounds(r.t, r, int(theme.RailMin), int(theme.DrawerDefaultWidth))
		requireSidebarDividerGeometry(r.t, r, int(theme.RailMin), int(theme.RailMin))
	}
	if editor.Value != "needle" {
		r.t.Fatalf("restored review query on its first frame = %q, want %q", editor.Value, "needle")
	}
	if r.shell.Open() != originKey || !r.shell.DrawerOpen() {
		r.t.Fatalf("restored review lost the origin or its open drawer: open=%v drawerOpen=%v labels=%v", r.shell.Open(), r.shell.DrawerOpen(), r.labels())
	}
	if _, covered := r.node("Changes"); covered {
		r.t.Fatalf("Changes tab flashed over the restored docked review on its first frame; labels=%v", r.labels())
	}
	if len(r.answers()) != 0 {
		r.t.Fatalf("detour or restore granted an answer: %+v", r.answers())
	}
}

func (r *shellFocusRig) requireUncoveredChangesFirstFrame(v *state.View, originKey state.ThreadKey) {
	r.t.Helper()
	var tab image.Rectangle
	found := r.frameUntil(v, func() bool {
		if node, ok := r.node("Changes"); ok {
			tab = node.Desc.Bounds
			return true
		}
		return false
	})
	if !found {
		r.t.Fatalf("uncovered Changes tab never appeared after dismissing the restored review; labels=%v", r.labels())
	}
	if r.has("Full text") {
		r.t.Fatalf("Escape did not dismiss the restored review; labels=%v", r.labels())
	}
	if r.shell.Open() != originKey || !r.shell.DrawerOpen() {
		r.t.Fatalf("dismissing the restored review changed the origin or drawer: open=%v drawerOpen=%v labels=%v", r.shell.Open(), r.shell.DrawerOpen(), r.labels())
	}
	inspectionMin := r.size.X - int(theme.DrawerDefaultWidth)
	if tab.Min.X < r.size.X-int(theme.DrawerDefaultWidth) || tab.Max.X > r.size.X {
		r.t.Fatalf("uncovered Changes tab %v is outside the right %d dp inspection %d..%d at %d", tab, int(theme.DrawerDefaultWidth), inspectionMin, r.size.X, r.size.X)
	}
}

func TestShellRestoredReviewFirstFrameReservesDockedWidthOverChanges(t *testing.T) {
	t.Run("zeroSidebar", func(t *testing.T) { exerciseRestoredReviewFirstFrame(t, newShellFocusRig(t), false) })
	t.Run("expandedSidebar336", func(t *testing.T) { exerciseRestoredReviewFirstFrame(t, newShellFocusRigWithSidebar(t, 336), true) })
}

func exerciseRestoredReviewFirstFrame(t *testing.T, rig *shellFocusRig, expandedSidebar bool) {
	rig.ax = accesstest.New()
	rig.size = image.Pt(int(theme.DrawerDockWidth), 900)
	snap, originKey, childKey := f2DetourSnapshot()
	v := snap.View()
	rig.shell.Adopt(originKey)
	rig.shell.OpenDrawer("changes")
	rig.settle(v)
	openShellReviewWithQuery(t, rig, v)
	if _, covered := rig.node("Changes"); covered {
		t.Fatalf("Changes tab is visible under the docked review; labels=%v", rig.labels())
	}

	rig.intents = nil
	rig.click(v, "Next request", semantic.Button)
	rig.settle(v)
	assertReviewSuspendedOnChild(t, rig, childKey)

	snap.Windows = []state.WindowView{{ID: "window-1", Threads: []state.ThreadKey{originKey, childKey}}}
	v = snap.View()
	rig.settle(v)
	if countExactIntent(rig, state.CloseView{Window: "window-1", Thread: originKey}) != 1 {
		t.Fatalf("admitted detour did not release only the origin view: intents=%v", rig.intents)
	}

	rig.click(v, "Back to Work", semantic.Button)
	rig.requireRestoredReviewFirstFrame(v, originKey, expandedSidebar)

	rig.settle(v)
	rig.press(v, key.NameEscape, 0)
	rig.requireUncoveredChangesFirstFrame(v, originKey)
}

func requireReviewQueryAndCursor(t *testing.T, rig *shellFocusRig) {
	t.Helper()
	editor := rig.axEditor()
	if editor.Value != "needle" || editor.Selection.Start != 6 || editor.Selection.End != 6 {
		t.Fatalf("review draft/cursor changed on resize: value=%q selection=%d..%d, want needle at 6..6", editor.Value, editor.Selection.Start, editor.Selection.End)
	}
}

func requireDockedReviewExactGeometry(t *testing.T, rig *shellFocusRig, wantSidebarEdge, wantInspection, wantSidebarMaximum int) {
	t.Helper()
	requireDockedReviewTrueBounds(t, rig, wantSidebarEdge, wantInspection)
	requireSidebarDividerAndPreference(t, rig, wantSidebarEdge, wantSidebarMaximum)
}

func requireDockedReviewTrueBounds(t *testing.T, rig *shellFocusRig, wantSidebarEdge, wantInspection int) {
	t.Helper()
	editor := rig.axEditor()
	closeButton := rig.bounds("Close")
	nav := rig.bounds("Thread navigation")
	sheetMin := editor.Bounds.Min.X - int(theme.Space3)
	dockWidth := closeButton.Max.X + int(theme.Space3) - sheetMin
	workspace := sheetMin - nav.Max.X
	wantWorkspace := rig.size.X - wantSidebarEdge - wantInspection
	if nav.Max.X != wantSidebarEdge || dockWidth != wantInspection || workspace != wantWorkspace || workspace < int(theme.WorkspaceMinWidth) {
		t.Fatalf("docked review at %d: sidebar edge %d (nav %v), inspection %d (editor %v close %v), true workspace %d, want edge %d inspection %d workspace %d", rig.size.X, nav.Max.X, nav, dockWidth, editor.Bounds, closeButton, workspace, wantSidebarEdge, wantInspection, wantWorkspace)
	}
}

func requireSidebarDividerGeometry(t *testing.T, rig *shellFocusRig, wantSidebarEdge, wantSidebarMaximum int) {
	t.Helper()
	sep := rig.ax.Find(t, "Sidebar width", platform.RoleSeparator)
	if mid := (sep.Bounds.Min.X + sep.Bounds.Max.X) / 2; sep.Value != strconv.Itoa(wantSidebarEdge) || sep.Range.Maximum != wantSidebarMaximum || mid != wantSidebarEdge {
		t.Fatalf("sidebar divider at %d: value=%q maximum=%d bounds=%v want value %d maximum %d midpoint %d", rig.size.X, sep.Value, sep.Range.Maximum, sep.Bounds, wantSidebarEdge, wantSidebarMaximum, wantSidebarEdge)
	}
}

func requireSidebarDividerAndPreference(t *testing.T, rig *shellFocusRig, wantSidebarEdge, wantSidebarMaximum int) {
	t.Helper()
	requireSidebarDividerGeometry(t, rig, wantSidebarEdge, wantSidebarMaximum)
	if width, collapsed := rig.shell.SidebarState(); width != 336 || collapsed {
		t.Fatalf("saved sidebar preference = (%d, %v), want (336, false)", width, collapsed)
	}
}

func TestShellExpandedSidebarAtDockMinimumReservesReviewBeforeSidebar(t *testing.T) {
	rig := newShellFocusRigWithSidebar(t, 336)
	rig.ax = accesstest.New()
	rig.size = image.Pt(int(theme.DrawerDockWidth), 900)
	snap, originKey, _ := f2DetourSnapshot()
	v := snap.View()
	rig.shell.Adopt(originKey)
	rig.settle(v)
	if width, collapsed := rig.shell.SidebarState(); width != 336 || collapsed {
		t.Fatalf("setup sidebar = (%d, %v), want expanded 336", width, collapsed)
	}
	openShellReviewWithQuery(t, rig, v)
	requireDockedReviewExactGeometry(t, rig, int(theme.RailMin), int(theme.DrawerDefaultWidth), int(theme.RailMin))
	requireReviewQueryAndCursor(t, rig)

	rig.size = image.Pt(int(theme.DrawerDockWidth)+160, 900)
	rig.settle(v)
	if !rig.has("Full text") {
		t.Fatalf("review vanished at widened width; labels=%v", rig.labels())
	}
	requireDockedReviewExactGeometry(t, rig, 336, int(theme.DrawerDefaultWidth), 360)
	requireReviewQueryAndCursor(t, rig)

	rig.size = image.Pt(int(theme.DrawerDockWidth), 900)
	rig.settle(v)
	if !rig.has("Full text") {
		t.Fatalf("review vanished back at dock minimum; labels=%v", rig.labels())
	}
	requireDockedReviewExactGeometry(t, rig, int(theme.RailMin), int(theme.DrawerDefaultWidth), int(theme.RailMin))
	requireReviewQueryAndCursor(t, rig)

	rig.size = image.Pt(int(theme.DrawerDockWidth)-1, 900)
	rig.settle(v)
	if !rig.has("Full text") {
		t.Fatalf("review vanished below dock width; labels=%v", rig.labels())
	}
	assertShellReviewGeometry(t, rig)
	requireReviewQueryAndCursor(t, rig)

	rig.size = image.Pt(int(theme.DrawerDockWidth), 900)
	rig.settle(v)
	if !rig.has("Full text") {
		t.Fatalf("review vanished returning to dock minimum; labels=%v", rig.labels())
	}
	requireDockedReviewExactGeometry(t, rig, int(theme.RailMin), int(theme.DrawerDefaultWidth), int(theme.RailMin))
	requireReviewQueryAndCursor(t, rig)
	requireReviewQueryAndFocus(t, rig, v)
}
