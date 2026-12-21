//go:build gui

package shell

import (
	"errors"
	"image"
	"strconv"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestDividerInputPreservesOrderAndRejectsStaleBounds(t *testing.T) {
	h, v := openDrawerHarness(t)
	h.ax = accesstest.New()
	var saved []int
	h.shell.sidebar.onChange = func(width int, _ bool) { saved = append(saved, width) }
	h.settle(v)
	divider := func() platform.SemanticNode {
		return h.ax.Find(t, "Sidebar width", platform.RoleSeparator)
	}
	tree := h.ax.Tree
	base := divider()
	revision := tree.Snapshot().Revision()
	request := platform.AccessibilityIntent{Node: base.ID, Revision: revision, Action: platform.ActionSetValue, Value: "201"}
	checkInvalidWidths(t, tree, request)
	if err := tree.Request(request); err != nil {
		t.Fatal(err)
	}
	h.ax.Request(t, base, platform.ActionIncrement)
	h.ax.Request(t, base, platform.ActionIncrement)
	if len(saved) != 0 {
		t.Fatal("a native callback changed a preference outside the window frame")
	}
	h.frame(v)
	if divider().Value != "217" || h.region(navigationLabel).Dx() != 217 || len(saved) == 0 || saved[len(saved)-1] != 217 {
		t.Fatalf("queued absolute width and two increments gave %q, persisted %v", divider().Value, saved)
	}
	if err := tree.Request(request); !errors.Is(err, platform.ErrElementUnavailable) {
		t.Fatalf("reused a stale divider revision: %v", err)
	}
	h.ax.Request(t, divider(), platform.ActionDecrement)
	h.size.X = 320
	h.settle(v)
	if width, _ := h.shell.SidebarState(); width != 217 {
		t.Fatalf("a hidden divider wrote %d, expected 217", width)
	}
}

func checkInvalidWidths(t *testing.T, tree *platform.AccessibilityTree, request platform.AccessibilityIntent) {
	t.Helper()
	for _, raw := range []string{"", "199", "421", "223.5", "64000000000000000000000"} {
		request.Value = raw
		err := tree.Request(request)
		if !errors.Is(err, platform.ErrElementUnavailable) {
			t.Fatalf("invalid width %q entered the queue: %v", raw, err)
		}
	}
}

func TestDrawerAdjustmentReportsWidthNotPhysicalDirection(t *testing.T) {
	h, v := openDrawerHarness(t)
	h.ax = accesstest.New()
	h.shell.OpenDrawer(changesRoute)
	var saved int
	h.shell.drawer.onChange = func(width int) { saved = width }
	h.settle(v)
	divider := func() platform.SemanticNode {
		return h.ax.Find(t, "Inspection drawer width", platform.RoleSeparator)
	}
	before := divider()
	width, err := strconv.Atoi(before.Value)
	if err != nil {
		t.Fatal(err)
	}
	h.ax.Request(t, before, platform.ActionDecrement)
	h.frame(v)
	after := divider()
	if after.Bounds.Min.X != before.Bounds.Min.X+8 || after.Value != strconv.Itoa(width-8) || saved != width-8 {
		t.Fatalf("decreasing a right-hand pane must move its left edge right: %v to %v, saved %d", before, after, saved)
	}
}

func queueDividerValue(t *testing.T, h *harness, name, value string) {
	t.Helper()
	n := h.ax.Find(t, name, platform.RoleSeparator)
	intent := platform.AccessibilityIntent{Node: n.ID, Revision: h.ax.Tree.Snapshot().Revision(), Action: platform.ActionSetValue, Value: value}
	if err := h.ax.Tree.Request(intent); err != nil {
		t.Fatal(err)
	}
}

func TestDividerDrawerAdjustAfterResizeUsesLiveMaximum(t *testing.T) {
	h, v := openDrawerHarness(t)
	h.ax = accesstest.New()
	h.metric = unit.Metric{PxPerDp: 1.5, PxPerSp: 1.5}
	h.size = image.Pt(int(theme.WindowDefaultWidth)*3/2, int(theme.WindowDefaultHeight)*3/2)
	h.shell.OpenDrawer(changesRoute)
	var saved []int
	h.shell.drawer.onChange = func(width int) { saved = append(saved, width) }
	h.settle(v)
	before := h.shell.DrawerWidth()
	queueDividerValue(t, h, "Inspection drawer width", "660")
	h.size = image.Pt(int(theme.DrawerDockWidth)*3/2, int(theme.WindowDefaultHeight)*3/2)
	h.frame(v)
	if got := h.shell.DrawerWidth(); got != before {
		t.Fatalf("queued 660 persisted after resize to dock minimum: width %d, want unchanged %d, saved %v", got, before, saved)
	}
	if len(saved) != 0 {
		t.Fatalf("queued 660 persisted after resize to dock minimum: saved %v", saved)
	}
	h.settle(v)
	node := h.ax.Find(t, "Inspection drawer width", platform.RoleSeparator)
	if node.Value != "440" {
		t.Fatalf("drawer at dock minimum reported %q, want 440", node.Value)
	}
	if node.Range.Maximum != 640 {
		t.Fatalf("drawer at dock minimum range maximum %d, want 640", node.Range.Maximum)
	}
}

func TestDividerSidebarAdjustAfterDockToModalIsRejected(t *testing.T) {
	h, v := openDrawerHarness(t)
	h.ax = accesstest.New()
	h.shell.OpenDrawer(changesRoute)
	var saved []int
	h.shell.sidebar.onChange = func(width int, _ bool) { saved = append(saved, width) }
	h.settle(v)
	before, beforeCollapsed := h.shell.SidebarState()
	queueDividerValue(t, h, "Sidebar width", "250")
	h.size = image.Pt(int(theme.DrawerDockWidth)-1, int(theme.WindowDefaultHeight))
	h.frame(v)
	width, collapsed := h.shell.SidebarState()
	if width != before || collapsed != beforeCollapsed {
		t.Fatalf("queued sidebar 250 persisted after dock to modal resize: width %d collapsed %v, want unchanged %d %v, saved %v", width, collapsed, before, beforeCollapsed, saved)
	}
	if len(saved) != 0 {
		t.Fatalf("queued sidebar 250 persisted after dock to modal resize: saved %v", saved)
	}
	if !h.shell.drawerModal() {
		t.Fatal("drawer did not become modal after resize below dock width")
	}
}

func TestDividerAdjustAtUnchangedGeometryPersists(t *testing.T) {
	h, v := openDrawerHarness(t)
	h.ax = accesstest.New()
	var savedSidebar []int
	h.shell.sidebar.onChange = func(width int, _ bool) { savedSidebar = append(savedSidebar, width) }
	h.settle(v)
	queueDividerValue(t, h, "Sidebar width", "300")
	h.frame(v)
	if width, _ := h.shell.SidebarState(); width != 300 {
		t.Fatalf("valid sidebar width at unchanged geometry gave %d, want 300, saved %v", width, savedSidebar)
	}
	if len(savedSidebar) == 0 {
		t.Fatal("valid sidebar width at unchanged geometry was not saved")
	}
	if savedSidebar[len(savedSidebar)-1] != 300 {
		t.Fatalf("valid sidebar width at unchanged geometry saved %v, want last 300", savedSidebar)
	}
	h.shell.OpenDrawer(changesRoute)
	var savedDrawer []int
	h.shell.drawer.onChange = func(width int) { savedDrawer = append(savedDrawer, width) }
	h.settle(v)
	queueDividerValue(t, h, "Inspection drawer width", "500")
	h.frame(v)
	if got := h.shell.DrawerWidth(); got != 500 {
		t.Fatalf("valid drawer width at unchanged geometry gave %d, want 500, saved %v", got, savedDrawer)
	}
	if len(savedDrawer) == 0 {
		t.Fatal("valid drawer width at unchanged geometry was not saved")
	}
	if savedDrawer[len(savedDrawer)-1] != 500 {
		t.Fatalf("valid drawer width at unchanged geometry saved %v, want last 500", savedDrawer)
	}
}

func settleDividerSlide(t *testing.T, h *harness, v *state.View) {
	t.Helper()
	for range 40 {
		h.frame(v)
		if !h.shell.sidebar.wideSlide.Active() && !h.shell.drawer.slide.Active() {
			return
		}
	}
	t.Fatal("sidebar or drawer slide did not settle")
}

func assertDrawerDivider(t *testing.T, h *harness, wantMaximum, wantValue int) platform.SemanticNode {
	t.Helper()
	node := h.ax.Find(t, "Inspection drawer width", platform.RoleSeparator)
	if node.Range.Maximum != wantMaximum || node.Value != strconv.Itoa(wantValue) {
		t.Fatalf("drawer divider = %+v, want maximum %d value %d", node, wantMaximum, wantValue)
	}
	return node
}

func assertMidSlideDrawerLimit(t *testing.T, h *harness) {
	t.Helper()
	shown := h.region(transcriptLabel).Min.X
	node := h.ax.Find(t, "Inspection drawer width", platform.RoleSeparator)
	if shown <= 0 || shown >= 200 || node.Range.Maximum != 640 || node.Value != "440" {
		t.Fatalf("mid-slide rail %d, drawer %+v, want partial rail with 440 of 640", shown, node)
	}
}

func assertDrawerWrites(t *testing.T, h *harness, saved []int, wantWidth, wantWrites int) {
	t.Helper()
	if h.shell.DrawerWidth() != wantWidth || len(saved) != wantWrites {
		t.Fatalf("drawer width %d writes %v, want width %d with %d writes", h.shell.DrawerWidth(), saved, wantWidth, wantWrites)
	}
}

func assertDividerEndSaved(t *testing.T, h *harness, saved []int) int {
	t.Helper()
	node := h.ax.Find(t, "Inspection drawer width", platform.RoleSeparator)
	value, err := strconv.Atoi(node.Value)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved) != 1 || saved[0] != value || value != node.Range.Maximum || h.shell.DrawerWidth() != value {
		t.Fatalf("End saved %v width %d node %+v", saved, h.shell.DrawerWidth(), node)
	}
	return value
}

func TestDividerLimitsFollowRailSlideAtDockMinimum(t *testing.T) {
	h, v := openDrawerHarness(t)
	h.ax = accesstest.New()
	h.moving = true
	h.size = image.Pt(int(theme.DrawerDockWidth), int(theme.WindowMinHeight))
	h.shell.OpenDrawer(changesRoute)
	var saved []int
	h.shell.drawer.onChange = func(width int) { saved = append(saved, width) }
	settleDividerSlide(t, h, v)
	assertDrawerDivider(t, h, 640, 440)
	if got := h.region(navigationLabel).Dx(); got != 200 {
		t.Fatalf("initial rail = %d, want 200", got)
	}
	h.click(v, sidebarCollapseLabel)
	node := assertDrawerDivider(t, h, 640, 440)
	if got := h.region(navigationLabel).Dx(); got != 200 {
		t.Fatalf("first collapse rail = %d, want 200", got)
	}
	intent := platform.AccessibilityIntent{Node: node.ID, Revision: h.ax.Tree.Snapshot().Revision(), Action: platform.ActionSetValue, Value: "641"}
	if err := h.ax.Tree.Request(intent); !errors.Is(err, platform.ErrElementUnavailable) {
		t.Fatalf("width 641 entered queue: %v", err)
	}
	h.frame(v)
	assertMidSlideDrawerLimit(t, h)
	settleDividerSlide(t, h, v)
	assertDrawerDivider(t, h, 640, 440)
	h.click(v, sidebarToggleLabel)
	h.frame(v)
	assertMidSlideDrawerLimit(t, h)
	assertDrawerWrites(t, h, saved, 440, 0)
	h.ax.Request(t, h.ax.Find(t, "Inspection drawer width", platform.RoleSeparator), platform.ActionFocus)
	h.frame(v)
	h.press(v, key.NameEnd, 0)
	assertDividerEndSaved(t, h, saved)
	settleDividerSlide(t, h, v)
	assertDrawerDivider(t, h, 640, 640)
	if got := h.region(transcriptLabel); got.Min.X != 0 || got.Dx() != 480 {
		t.Fatalf("workspace with maximized drawer = %v", got)
	}
	h.size.X = 1400
	h.settle(v)
	if got := h.region(navigationLabel).Dx(); got != 272 {
		t.Fatalf("restored rail = %d, want 272", got)
	}
	assertDrawerWrites(t, h, saved, 640, 1)
}

func TestDividerVerticalDragWhileClampedPreservesSavedWidth(t *testing.T) {
	h, v := openDrawerHarness(t)
	h.ax = accesstest.New()
	h.moving = true
	h.size = image.Pt(int(theme.DrawerDockWidth), int(theme.WindowMinHeight))
	h.shell.drawer.width = 680
	var saved []int
	h.shell.drawer.onChange = func(width int) { saved = append(saved, width) }
	h.shell.OpenDrawer(changesRoute)
	settleDividerSlide(t, h, v)
	assertDrawerDivider(t, h, 640, 640)
	assertDrawerWrites(t, h, saved, 680, 0)
	node := assertDrawerDivider(t, h, 640, 640)
	edgeX := float32(node.Bounds.Min.X+node.Bounds.Max.X) / 2
	h.router.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(edgeX, 120)})
	h.frame(v)
	h.router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(edgeX, 240)})
	h.frame(v)
	assertDrawerWrites(t, h, saved, 680, 0)
	h.router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(edgeX+40, 240)})
	h.frame(v)
	assertDrawerWrites(t, h, saved, 600, 1)
	after := h.ax.Find(t, "Inspection drawer width", platform.RoleSeparator)
	if center := float32(after.Bounds.Min.X+after.Bounds.Max.X) / 2; center != edgeX+40 {
		t.Fatalf("horizontal drag painted edge center %v, want %v", center, edgeX+40)
	}
	h.router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(edgeX, 240)})
	h.frame(v)
	assertDrawerWrites(t, h, saved, 640, 2)
	after = h.ax.Find(t, "Inspection drawer width", platform.RoleSeparator)
	if center := float32(after.Bounds.Min.X+after.Bounds.Max.X) / 2; center != edgeX {
		t.Fatalf("returned horizontal drag painted edge center %v, want %v", center, edgeX)
	}
	h.router.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(edgeX, 240)})
	h.frame(v)
	assertDrawerWrites(t, h, saved, 640, 2)
}

func TestDividerEndAfterReversingCollapseUsesPaintedMaximum(t *testing.T) {
	h, v := openDrawerHarness(t)
	h.ax = accesstest.New()
	h.moving = true
	h.size = image.Pt(int(theme.DrawerDockWidth), int(theme.WindowMinHeight))
	h.shell.OpenDrawer(changesRoute)
	var saved []int
	h.shell.drawer.onChange = func(width int) { saved = append(saved, width) }
	settleDividerSlide(t, h, v)
	assertDrawerDivider(t, h, 640, 440)
	h.click(v, sidebarCollapseLabel)
	assertDrawerDivider(t, h, 640, 440)
	if h.region(navigationLabel).Dx() != 200 {
		t.Fatalf("first collapse paint rail width %d, want %d", h.region(navigationLabel).Dx(), 200)
	}
	toggle, ok := h.button(sidebarToggleLabel)
	if !ok {
		t.Fatalf("no %q button on first collapse paint among %v", sidebarToggleLabel, h.labels())
	}
	ctx := layout.Context{Ops: new(op.Ops), Now: h.now, Metric: h.metric, Constraints: layout.Exact(h.size), Source: h.router.Source()}
	ctx.Execute(key.FocusCmd{Tag: &h.shell.drawer.resize})
	if !h.focused(&h.shell.drawer.resize) {
		t.Fatal("drawer divider did not take focus")
	}
	h.clickAt(toggle.Desc.Bounds)
	h.router.Queue(
		key.Event{Name: key.NameEnd, State: key.Press},
		key.Event{Name: key.NameEnd, State: key.Release},
	)
	h.frame(v)
	assertDrawerDivider(t, h, 640, 640)
	assertDrawerWrites(t, h, saved, 640, 1)
	if got := h.region(transcriptLabel); got.Min.X != 0 || got.Dx() != 480 {
		t.Fatalf("reversed workspace = %v", got)
	}
}

func TestDividerSidebarEndRestoresRailMaximumAfterDrawerClose(t *testing.T) {
	h, v := openDrawerHarness(t)
	h.ax = accesstest.New()
	h.moving = true
	h.size = image.Pt(int(theme.DrawerDockWidth), int(theme.WindowDefaultHeight))
	h.shell.OpenDrawer(changesRoute)
	var saved []int
	h.shell.sidebar.onChange = func(width int, _ bool) { saved = append(saved, width) }
	settleDividerSlide(t, h, v)
	node := h.ax.Find(t, "Sidebar width", platform.RoleSeparator)
	if node.Range.Maximum != 200 {
		t.Fatalf("docked sidebar maximum %d, want 200", node.Range.Maximum)
	}
	h.click(v, drawerHideLabel)
	if h.shell.DrawerOpen() {
		t.Fatal("drawer still open after Hide")
	}
	node = h.ax.Find(t, "Sidebar width", platform.RoleSeparator)
	h.ax.Request(t, node, platform.ActionFocus)
	h.frame(v)
	h.now = h.now.Add(theme.MotionEnter + time.Millisecond)
	h.router.Queue(
		key.Event{Name: key.NameEnd, State: key.Press},
		key.Event{Name: key.NameEnd, State: key.Release},
	)
	h.frame(v)
	if width, _ := h.shell.SidebarState(); width != 336 {
		t.Fatalf("End at drawer-close completion gave sidebar width %d, want %d, saved %v", width, 336, saved)
	}
	if len(saved) != 1 || saved[0] != 336 {
		t.Fatalf("End at drawer-close completion saved %v, want [%d]", saved, 336)
	}
	node = h.ax.Find(t, "Sidebar width", platform.RoleSeparator)
	if node.Range.Maximum != 336 || node.Value != strconv.Itoa(336) {
		t.Fatalf("sidebar divider after close %+v, want maximum and value %d", node, 336)
	}
}

func TestPaneFractionalDividerLimits(t *testing.T) {
	h, v := openDrawerHarness(t)
	h.ax = accesstest.New()
	h.metric = unit.Metric{PxPerDp: 1.25, PxPerSp: 1.25}
	h.size = image.Pt(1125, 900)
	h.shell.sidebar.width = 420
	h.settle(v)
	node := h.ax.Find(t, "Sidebar width", platform.RoleSeparator)
	if node.Range.Maximum != 270 || node.Value != "270" || h.region(transcriptLabel).Min.X != 338 || !node.Bounds.Overlaps(image.Rect(338, 0, 339, 900)) {
		t.Fatalf("900dp rail at 1.25x: %+v, workspace %v", node, h.region(transcriptLabel))
	}
	h.size.X = 1400
	h.shell.OpenDrawer(changesRoute)
	h.settle(v)
	assertDrawerDivider(t, h, 640, 440)
	if got := h.region(transcriptLabel); got.Min.X != 250 || got.Dx() != 600 {
		t.Fatalf("1120dp workspace at 1.25x: %v", got)
	}
	queueDividerValue(t, h, "Inspection drawer width", "441")
	h.frame(v)
	if got := h.region(transcriptLabel); got.Min.X != 0 || got.Max.X != 849 {
		t.Fatalf("one dp past rail cutoff: workspace %v", got)
	}
}
