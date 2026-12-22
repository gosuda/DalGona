//go:build gui

package shell

import (
	"fmt"
	"image"
	"strings"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"

	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestTallHeaderPreservesReaderAndReachableStatus(t *testing.T) {
	h := newHarness(t)
	h.size = image.Pt(320, 320)
	h.metric.PxPerSp = 2
	key := state.ThreadKey{Endpoint: local, Thread: "t1"}
	thread := openThread(key, "Review the workspace")
	thread.Model, thread.Approval, thread.EffectiveSandbox = "a long model name", "ask", "read-only"
	snap := connectedView(summary(key.Thread, thread.Thread.Name, ""))
	snap.Threads = []*state.ThreadView{thread}
	v := snap.View()
	h.shell.Adopt(key)
	h.settle(v)
	reader := h.region(transcriptLabel)
	if reader.Dy() < 96 || reader.Overlaps(h.region(dockLabel)) {
		t.Fatalf("the reader needs 96 dp clear of the dock, got %v", reader)
	}
	header := image.Rect(0, 0, h.size.X, reader.Min.Y)
	scroll := func(dy int) {
		h.router.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: f32.Pt(float32(header.Dx())/2, float32(header.Dy())/2), Scroll: f32.Pt(0, float32(dy))})
		h.settle(v)
		if got := h.region(transcriptLabel); got != reader {
			t.Fatalf("scrolling the header moved the reader: %v to %v", reader, got)
		}
	}
	scroll(h.size.Y)
	if status := headerStatusBounds(t, h); status.Empty() || !status.In(header) {
		t.Fatalf("status %v remains unreachable in %v", status, header)
	}
	scroll(-h.size.Y)
	if title := h.region(thread.Thread.Name); title.Empty() || !title.In(header) {
		t.Fatalf("thread title %v remains unreachable in %v", title, header)
	}
}

func TestOfflineHeaderSelectsFullTitleWithoutRename(t *testing.T) {
	h := newHarness(t)
	h.size = image.Pt(320, 320)
	h.metric.PxPerSp = 2
	thread := state.ThreadKey{Endpoint: local, Thread: "t1"}
	const title = "Review the workspace before publishing"
	snap := connectedView(summary(thread.Thread, title, ""))
	snap.Endpoints[0].Phase = client.PhaseOffline
	snap.Threads = []*state.ThreadView{openThread(thread, title)}
	h.shell.Adopt(thread)
	v := snap.View()
	h.settle(v)
	h.clickAt(h.region(title))
	h.settle(v)
	h.press(v, key.Name("A"), key.ModShortcut)
	h.settle(v)
	if got := h.shell.menu.title.SelectedText(); got != title || h.shell.renaming {
		t.Fatalf("selection %q, renaming %v", got, h.shell.renaming)
	}
}

func TestCompactHeaderKeepsControlsInFirstFrame(t *testing.T) {
	for _, tc := range []struct{ width, height, scale, limit int }{{320, 320, 1, 96}, {320, 320, 2, 80}, {900, 600, 1, 80}, {1280, 800, 1, 64}} {
		snap, thread := bandSnapshot(nil, []string{"low", "medium", "high"}, nil)
		h := newHarness(t)
		h.size = image.Pt(tc.width, tc.height)
		h.metric.PxPerSp = float32(tc.scale)
		h.shell.Adopt(thread)
		v := snap.View()
		h.settle(v)
		header := image.Rect(0, 0, tc.width, tc.limit)
		if y := h.region(transcriptLabel).Min.Y; y > tc.limit {
			t.Errorf("%+v: reader starts at %d", tc, y)
		}
		for _, label := range []string{menuLabel, drawerToggleLabel, "gpt-test", "Status Ready"} {
			n, ok := h.button(label)
			if !ok || n.Desc.Bounds.Empty() || !n.Desc.Bounds.In(header) {
				t.Errorf("%+v: %q outside header: %v among %v", tc, label, n.Desc.Bounds, h.labels())
			}
		}
		if tc.width == 320 {
			checkCompactRenameMenu(t, h, v)
		}
	}
}

func checkCompactRenameMenu(t *testing.T, h *harness, v *state.View) {
	t.Helper()
	h.click(v, menuLabel)
	h.settle(v)
	if !h.region("Rename").In(image.Rectangle{Max: h.size}) {
		t.Errorf("%v at %gx: rename offscreen", h.size, h.metric.PxPerSp)
	}
	h.press(v, key.NameEscape, 0)
	h.settle(v)
	if h.shell.menu.open {
		t.Fatal("Escape left thread menu open")
	}
}

func TestCompactHeaderStatusRecoversOnlyEligibleValues(t *testing.T) {
	snap, _ := bandSnapshot([]string{"approval"}, []string{"low", "medium", "high"}, nil)
	h, v := openBand(t, snap, image.Pt(400, 900))
	if _, ok := h.button("dalgona"); ok {
		t.Fatal("folder band item shown at compact width")
	}
	h.click(v, "Status Ready")
	h.settle(v)
	for _, detail := range []string{"model gpt-test", "effort medium", "sandbox Off", "folder /home/u/work/dalgona", "2 follow-ups queued"} {
		if !h.has(detail) {
			t.Errorf("Status missing %q among %v", detail, h.labels())
		}
	}
	if h.has("approval Ask") {
		t.Fatal("Status revealed hidden approval")
	}
	if !h.has("Working directory /home/u/work/dalgona") {
		t.Fatalf("Status missing working directory among %v", h.labels())
	}
	h.clickAt(h.region("Working directory /home/u/work/dalgona"))
	h.settle(v)
	h.press(v, key.Name("A"), key.ModShortcut)
	h.settle(v)
	if got := h.shell.panel.folder.SelectedText(); got != "/home/u/work/dalgona" {
		t.Fatalf("folder selection %q", got)
	}
	h.press(v, key.Name("C"), key.ModShortcut)
	h.settle(v)
	if _, got, ok := h.router.WriteClipboard(); !ok || string(got) != "/home/u/work/dalgona" {
		t.Fatalf("clipboard %q ok=%v", string(got), ok)
	}
	checkCompactStatusHidesFolder(t)
}

func checkCompactStatusHidesFolder(t *testing.T) {
	t.Helper()
	snap, _ := bandSnapshot([]string{"approval", "folder"}, []string{"low", "medium", "high"}, nil)
	h, v := openBand(t, snap, image.Pt(400, 900))
	h.click(v, "Status Ready")
	h.settle(v)
	for _, detail := range []string{"model gpt-test", "effort medium", "sandbox Off", "2 follow-ups queued"} {
		if !h.has(detail) {
			t.Errorf("Status missing %q among %v", detail, h.labels())
		}
	}
	if h.has("/home/u/work/dalgona") {
		t.Fatal("Status revealed hidden folder")
	}
	if h.has("approval Ask") {
		t.Fatal("Status revealed hidden approval")
	}
}

func TestCompactHeaderRetainsAccessibleActionsAcrossResize(t *testing.T) {
	snap, thread := bandSnapshot(nil, []string{"low", "high"}, nil)
	h := newHarness(t)
	h.ax = accesstest.New()
	h.shell.Adopt(thread)
	v := snap.View()
	h.settle(v)
	model := h.ax.Find(t, "gpt-test", platform.RoleButton)
	status := h.ax.Find(t, "Status Ready", platform.RoleButton)
	h.size = image.Pt(320, 320)
	h.metric.PxPerSp = 2
	h.settle(v)
	for _, prior := range []platform.SemanticNode{model, status} {
		next := h.ax.Find(t, prior.Name, platform.RoleButton)
		if next.ID != prior.ID {
			t.Errorf("%q changed ID on resize: %v -> %v", prior.Name, prior.ID, next.ID)
		}
	}
	h.ax.Request(t, h.ax.Find(t, "gpt-test", platform.RoleButton), platform.ActionActivate)
	h.settle(v)
	if got := h.panels["model"].opened; len(got) != 1 || got[0].Thread != thread {
		t.Fatalf("compact model opened %v", got)
	}
}

func TestCompactHeaderReservesRequestToolbar(t *testing.T) {
	snap, thread := bandSnapshot(nil, []string{"low", "medium", "high"}, nil)
	h := newHarness(t)
	h.shell.Adopt(thread)
	h.metric.PxPerSp = 2
	h.shell.apps.window = image.Pt(320, 320)
	f := h.shell.prepare(Frame{Theme: h.theme, View: snap.View(), Still: true})
	f.env.Deciding = true
	gtx := layout.Context{Ops: new(op.Ops), Metric: h.metric, Now: h.now, Source: h.router.Source(), Constraints: layout.Constraints{Max: image.Pt(320, 56)}}
	dims := h.shell.header(gtx, f)
	h.router.Frame(gtx.Ops)
	h.nodes = h.router.AppendSemantics(nil)
	if dims.Size.Y > 56 {
		t.Errorf("request toolbar grew to %v", dims.Size)
	}
	for _, label := range []string{menuLabel, "Status Ready", "Thread 0"} {
		if box := h.region(label); box.Empty() || !box.In(image.Rect(0, 0, 320, 56)) {
			t.Errorf("%s outside request toolbar: %v", label, box)
		}
	}
}

type requestToolbarRoute struct {
	name       string
	back, next bool
}

func TestRequestToolbarThreads(t *testing.T) {
	for _, scale := range []float32{1, 2} {
		for _, tc := range []requestToolbarRoute{{"single", false, false}, {"detour", true, false}, {"family", false, true}, {"detourFamily", true, true}} {
			t.Run(fmt.Sprintf("%s/%gx", tc.name, scale), func(t *testing.T) {
				tc.exercise(t, scale)
			})
		}
	}
}

func (tc requestToolbarRoute) exercise(t *testing.T, scale float32) {
	t.Helper()
	snap, thread := waitingRouteSnapshot(0, "original")
	thread.Requests = thread.Requests[:1]
	labels := []string{sidebarToggleLabel, menuLabel, "Deploy"}
	start := thread.Key
	if tc.back {
		start = addRequestThread(&snap, thread.Link, "origin", "Build").Key
		labels = append(labels, "Back to Build")
	}
	if tc.next {
		other := addRequestThread(&snap, snap.Endpoints[1].Link, "publish", "Publish")
		other.Requests = []state.RequestView{{Key: state.RequestKey{Thread: other.Key, Request: "other"}, Method: "item/tool/requestUserInput", Arrival: 3, Actionable: true}}
		labels = append(labels, nextRequestLabel)
	}
	h := newHarness(t)
	h.ax = accesstest.New()
	h.size = image.Pt(320, 320)
	h.metric.PxPerSp = scale
	h.shell.Adopt(start)
	v := snap.View()
	h.settle(v)
	if tc.back {
		h.click(v, nextRequestLabel)
		h.settle(v)
	}
	tc.checkRequestToolbarBounds(t, h, labels)
	focusRequestSidebarToggle(t, h, v)
	checkRequestSidebarActivation(t, h, v, thread.Key)
}

func (tc requestToolbarRoute) checkRequestToolbarBounds(t *testing.T, h *harness, labels []string) {
	t.Helper()
	for _, label := range labels {
		if box := h.region(label); box.Empty() || !box.In(image.Rect(0, 0, 320, 56)) {
			t.Fatalf("%q outside toolbar: %v among %v", label, box, h.labels())
		}
	}
	if !tc.next {
		if box := headerStatusBounds(t, h); box.Empty() || !box.In(image.Rect(0, 0, 320, 56)) {
			t.Fatalf("Status outside toolbar: %v", box)
		}
	}
	if box := h.region("Deploy"); box.Dx() <= 8 {
		t.Fatalf("title has no room beyond padding: %v", box)
	}
}

func focusRequestSidebarToggle(t *testing.T, h *harness, v *state.View) {
	t.Helper()
	for range len(h.nodes) {
		if h.focused(&h.shell.sidebar.toggle) {
			break
		}
		h.tab(v, 0)
	}
	if !h.focused(&h.shell.sidebar.toggle) {
		t.Fatal("Tab cannot reach sidebar toggle")
	}
}

func checkRequestSidebarActivation(t *testing.T, h *harness, v *state.View, thread state.ThreadKey) {
	t.Helper()
	for _, native := range []bool{false, true} {
		if native {
			h.ax.Request(t, h.ax.Find(t, sidebarToggleLabel, platform.RoleButton), platform.ActionActivate)
		} else {
			h.click(v, sidebarToggleLabel)
		}
		h.settle(v)
		if !h.shell.sidebar.drawerOpen {
			t.Fatalf("native=%t: sidebar did not open", native)
		}
		h.press(v, key.NameEscape, 0)
		h.settle(v)
		if h.shell.sidebar.drawerOpen || h.shell.Open() != thread || !h.focused(&h.shell.sidebar.toggle) {
			t.Fatalf("native=%t: Escape left drawer=%t thread=%v toggle focus=%t", native, h.shell.sidebar.drawerOpen, h.shell.Open(), h.focused(&h.shell.sidebar.toggle))
		}
	}
}

func headerStatusBounds(t *testing.T, h *harness) image.Rectangle {
	t.Helper()
	for _, node := range h.nodes {
		if node.Desc.Class == semantic.Button && strings.HasPrefix(node.Desc.Label, "Status ") {
			return node.Desc.Bounds
		}
	}
	t.Fatalf("no status control among %q", h.labels())
	return image.Rectangle{}
}
