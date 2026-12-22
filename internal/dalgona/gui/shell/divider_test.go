//go:build gui

package shell

import (
	"image"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestDividerKeyboard(t *testing.T) {
	for _, drawer := range []bool{false, true} {
		h, v := openDrawerHarness(t)
		h.ax = accesstest.New()
		name, minW, maxW, direction := "Sidebar width", 200, 384, 1
		startW := int(theme.RailDefault)
		stored := &h.shell.sidebar.width
		saved := 0
		h.shell.sidebar.onChange = func(w int, _ bool) { saved = w }
		if drawer {
			h.shell.OpenDrawer(changesRoute)
			h.shell.drawer.onChange = func(w int) { saved = w }
			name, minW, maxW, direction = "Inspection drawer width", int(theme.DrawerMinWidth), int(theme.DrawerMaxWidth), -1
			startW = int(theme.DrawerDefaultWidth)
			stored = &h.shell.drawer.width
		}
		h.settle(v)
		n := h.ax.Find(t, name, platform.RoleSeparator)
		h.ax.Request(t, n, platform.ActionFocus)
		h.frame(v)
		checkDividerRing(t, h, drawer)
		h.tab(v, 0)
		h.frame(v)
		h.tab(v, key.ModShift)
		h.frame(v)
		if h.ax.Tree.Snapshot().Focus() != n.ID {
			t.Fatalf("Tab traversal skipped %s", name)
		}
		check := func(k key.Name, mods key.Modifiers, want int) {
			t.Helper()
			h.press(v, k, mods)
			x := want
			if drawer {
				x = h.size.X - want
			}
			h.checkDividerAt(t, n, saved, want, x)
		}
		check(key.NameHome, 0, minW)
		check(key.NameRightArrow, key.ModShift, minW+max(0, direction*32))
		check(key.NameLeftArrow, 0, minW+max(0, direction*32)-direction*8)
		check(key.NameEnd, 0, maxW)
		check(key.NameEscape, 0, startW)
		if *stored != startW {
			t.Fatalf("%s Escape stored %d, want starting preference %d", name, *stored, startW)
		}
		if drawer {
			checkDividerSecondEscape(t, h, v)
		}
	}
}

func (h *harness) checkDividerAt(t *testing.T, initial platform.SemanticNode, saved, want, x int) {
	t.Helper()
	got := h.ax.Find(t, initial.Name, platform.RoleSeparator)
	if saved != want || got.Value != strconv.Itoa(want) || !got.Bounds.Overlaps(image.Rect(x, 0, x+1, h.size.Y)) || h.ax.Tree.Snapshot().Focus() != initial.ID {
		t.Fatalf("%s: saved %d, node %+v, want width %d at %d with focus retained", initial.Name, saved, got, want, x)
	}
}

func checkDividerSecondEscape(t *testing.T, h *harness, v *state.View) {
	t.Helper()
	if !h.shell.DrawerOpen() {
		t.Fatal("Escape restored drawer width but closed drawer")
	}
	h.press(v, key.NameEscape, 0)
	h.settle(v)
	if h.shell.DrawerOpen() {
		t.Fatal("second Escape did not close drawer")
	}
}

func checkDividerRing(t *testing.T, h *harness, drawer bool) {
	t.Helper()
	img := sidebarPixels(t, h, func(gtx layout.Context) layout.Dimensions {
		if drawer {
			h.shell.paintDrawerResizeEdge(gtx, theme.Night.Palette(), 450, 200)
		} else {
			h.shell.paintResizeEdge(gtx, theme.Night.Palette(), 450, 200)
		}
		return layout.Dimensions{Size: gtx.Constraints.Max}
	})
	for _, side := range []int{-1, 1} {
		var alpha uint8
		for dx := 5; dx < 20; dx++ {
			alpha = max(alpha, img.RGBAAt(450+side*dx, 100).A)
		}
		if alpha == 0 {
			t.Fatalf("no focus ring on side %d of divider", side)
		}
	}
}

func TestDividerEscapeCancelsPointerDrag(t *testing.T) {
	h := newHarness(t)
	h.ax = accesstest.New()
	v := connectedView(manyRows(2)...).View()
	saved := int(theme.RailDefault)
	h.shell.sidebar.onChange = func(w int, _ bool) { saved = w }
	h.settle(v)
	for _, owner := range []string{"composer", "separator"} {
		n := h.ax.Find(t, "Sidebar width", platform.RoleSeparator)
		if owner == "composer" {
			h.focus(v, h.composer.FocusTag())
		} else {
			h.ax.Request(t, n, platform.ActionFocus)
			h.frame(v)
		}
		initial := h.ax.Tree.Snapshot().Focus()
		if (initial == n.ID) != (owner == "separator") {
			t.Fatalf("wrong keyboard owner before %s drag: %s", owner, initial)
		}
		checkCancelledDrag(t, h, v, &saved, initial)
	}
}

func checkCancelledDrag(t *testing.T, h *harness, v *state.View, saved *int, initial platform.NodeID) {
	t.Helper()
	h.router.Queue(pointer.Event{Kind: pointer.Press, Position: f32.Pt(float32(theme.RailDefault), 200), Buttons: pointer.ButtonPrimary})
	h.frame(v)
	h.router.Queue(pointer.Event{Kind: pointer.Move, Position: f32.Pt(float32(theme.RailDefault)+40, 200), Buttons: pointer.ButtonPrimary})
	h.frame(v)
	if got := h.shell.sidebar.width; got != int(theme.RailDefault)+40 {
		t.Fatalf("pointer drag width %d, want %d", got, int(theme.RailDefault)+40)
	}
	h.press(v, key.NameEscape, 0)
	if h.shell.sidebar.width != int(theme.RailDefault) || *saved != int(theme.RailDefault) {
		t.Fatalf("Escape restored width %d, persisted %d, want %d", h.shell.sidebar.width, *saved, int(theme.RailDefault))
	}
	h.router.Queue(pointer.Event{Kind: pointer.Move, Position: f32.Pt(float32(theme.RailDefault)+80, 200), Buttons: pointer.ButtonPrimary})
	h.frame(v)
	h.router.Queue(pointer.Event{Kind: pointer.Release, Position: f32.Pt(float32(theme.RailDefault)+80, 200)})
	h.frame(v)
	if h.shell.sidebar.width != int(theme.RailDefault) || *saved != int(theme.RailDefault) || h.ax.Tree.Snapshot().Focus() != initial {
		t.Fatalf("cancelled drag width %d, persisted %d, focus %v, want width %d with focus retained", h.shell.sidebar.width, *saved, h.ax.Tree.Snapshot().Focus(), int(theme.RailDefault))
	}
}

func TestDividerEscapeRestoresAcrossLiveClamp(t *testing.T) {
	h, v := openDrawerHarness(t)
	h.ax = accesstest.New()
	h.size = image.Pt(int(theme.DrawerDockWidth), int(theme.WindowMinHeight))
	h.shell.sidebar.width = 420
	h.shell.drawer.width = int(theme.DrawerMinWidth)
	saved := 0
	h.shell.sidebar.onChange = func(w int, _ bool) { saved = w }
	h.shell.OpenDrawer(changesRoute)
	h.settle(v)
	n := h.ax.Find(t, "Sidebar width", platform.RoleSeparator)
	h.ax.Request(t, n, platform.ActionFocus)
	h.frame(v)
	h.press(v, key.NameLeftArrow, 0)
	if h.shell.sidebar.width != 272 {
		t.Fatalf("LeftArrow stored width %d, want 272", h.shell.sidebar.width)
	}
	h.press(v, key.NameEscape, 0)
	node := h.ax.Find(t, "Sidebar width", platform.RoleSeparator)
	if h.shell.sidebar.width != 420 || saved != 420 || node.Value != strconv.Itoa(280) || !h.shell.DrawerOpen() {
		t.Fatalf("Escape restored stored %d, saved %d, node %+v, drawer open %v, want stored/saved 420, node value 280, drawer open", h.shell.sidebar.width, saved, node, h.shell.DrawerOpen())
	}
	h.press(v, key.NameLeftArrow, 0)
	if h.shell.sidebar.width != 272 {
		t.Fatalf("second LeftArrow stored width %d, want 272", h.shell.sidebar.width)
	}
	drawerNode := h.ax.Find(t, "Inspection drawer width", platform.RoleSeparator)
	h.ax.Request(t, drawerNode, platform.ActionFocus)
	h.frame(v)
	h.frame(v)
	h.press(v, key.NameEscape, 0)
	h.settle(v)
	if h.shell.sidebar.width != 272 || h.shell.DrawerOpen() {
		t.Fatalf("drawer Escape: sidebar width %d, drawer open %v, want width 272 and drawer closed", h.shell.sidebar.width, h.shell.DrawerOpen())
	}
}

func TestFocusedCollapseTooltip(t *testing.T) {
	h := newHarness(t)
	v := state.Snapshot{}.View()
	h.settle(v)
	h.router.Source().Execute(key.FocusCmd{Tag: &h.shell.sidebar.collapse})
	h.frame(v)
	if !h.shell.sidebar.collapseTip.Visible() {
		t.Fatal("focus did not show shortcut immediately")
	}
	h.press(v, key.NameEscape, 0)
	h.settle(v)
	if h.shell.sidebar.collapseTip.Visible() {
		t.Fatal("Escape did not keep tooltip dismissed")
	}
}

func TestOpaqueDrawerScrim(t *testing.T) {
	h := newHarness(t)
	h.shell.sidebar.drawerOpen = true
	f := h.shell.prepare(Frame{Theme: theme.Night, View: state.Snapshot{}.View(), Still: true, Opaque: true})
	img := sidebarPixels(t, h, func(gtx layout.Context) layout.Dimensions {
		h.shell.layoutNarrowDrawer(gtx, f)
		return layout.Dimensions{Size: gtx.Constraints.Max}
	})
	if a := img.RGBAAt(img.Bounds().Max.X-1, 10).A; a != 255 {
		t.Fatalf("reduced transparency scrim alpha %d", a)
	}
}

func TestMinimumDividerKeys(t *testing.T) {
	h, v := openDrawerHarness(t)
	h.ax = accesstest.New()
	h.size = image.Pt(int(theme.DrawerDockWidth), int(theme.WindowMinHeight))
	h.shell.drawer.width = int(theme.DrawerMinWidth)
	h.shell.OpenDrawer(changesRoute)
	h.settle(v)
	n := h.ax.Find(t, "Sidebar width", platform.RoleSeparator)
	h.ax.Request(t, n, platform.ActionFocus)
	h.frame(v)
	h.press(v, key.NameHome, 0)
	check := func(name key.Name, mods key.Modifiers, want int) {
		t.Helper()
		h.press(v, name, mods)
		node := h.ax.Find(t, "Sidebar width", platform.RoleSeparator)
		if h.region(navigationLabel).Dx() != want || node.Value != strconv.Itoa(want) || h.shell.sidebar.width != want {
			t.Fatalf("%s: visible %d, reported %s, saved %d, want %d", name, h.region(navigationLabel).Dx(), node.Value, h.shell.sidebar.width, want)
		}
		if want == 280 && !strings.Contains(node.Description, "maximum") {
			t.Fatalf("missing maximum at dock limit: %s", node.Description)
		}
	}
	check(key.NameRightArrow, key.ModShift, 232)
	check(key.NameEnd, 0, 280)
	check(key.NameRightArrow, key.ModShift, 280)
	check(key.NameLeftArrow, 0, 272)
	h.size.X = int(theme.WindowMinWidth)
	h.settle(v)
	h.press(v, key.NameEnd, 0)
	h.press(v, key.NameRightArrow, key.ModShift)
	for _, node := range h.ax.Nodes {
		if node.Role == platform.RoleSeparator {
			t.Fatalf("overlay exposed a resizable pane: %+v", node)
		}
	}
	if h.shell.sidebar.width != 272 {
		t.Fatal("hidden divider changed the saved width")
	}
}

func TestHoverTooltipLeavesEscapeForDialog(t *testing.T) {
	h := newHarness(t)
	v := pendingView()
	h.settle(v)
	h.shell.Closing(v, CloseScope{})
	h.settle(v)
	var tip chrome.Tooltip
	draw := func() {
		gtx := h.shell.withWindowCommands(layout.Context{Ops: new(op.Ops), Now: h.now, Metric: h.metric, Constraints: layout.Exact(h.size), Source: h.router.Source()})
		tip.Layout(gtx, chrome.TooltipSpec{Text: "Shortcut", Hovered: true, Shaper: h.shell.shaper, Palette: h.theme.Palette()}, layout.Spacer{}.Layout)
		h.shell.updateModals(gtx)
		h.router.Frame(gtx.Ops)
	}
	draw()
	h.now = h.now.Add(chrome.TooltipDelay)
	draw()
	if !tip.Visible() || !h.shell.close.asking() {
		t.Fatal("expected a visible hint over an open dialog")
	}
	h.router.Queue(key.Event{Name: key.NameEscape, State: key.Press})
	draw()
	if h.shell.close.asking() {
		t.Fatal("hover tooltip took Escape from the close dialog")
	}
}

func TestLinuxDefaultTransparency(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux appearance")
	}
	opaque, err := platform.ReducedTransparency(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t)
	h.shell.sidebar.drawerOpen = true
	f := h.shell.prepare(Frame{Theme: theme.Night, View: state.Snapshot{}.View(), Still: true, Opaque: opaque})
	img := sidebarPixels(t, h, func(gtx layout.Context) layout.Dimensions {
		h.shell.layoutNarrowDrawer(gtx, f)
		return layout.Dimensions{Size: gtx.Constraints.Max}
	})
	if a := img.RGBAAt(img.Bounds().Max.X-1, 10).A; a != 204 {
		t.Fatalf("default Linux scrim alpha %d, want 204", a)
	}
}

func TestPaneBudgetAtBreakpoints(t *testing.T) {
	h, v := openDrawerHarness(t)
	h.ax = accesstest.New()
	h.shell.sidebar.width = 420
	h.shell.drawer.width = 680
	writes := 0
	h.shell.sidebar.onChange = func(int, bool) { writes++ }
	h.shell.drawer.onChange = func(int) { writes++ }
	checkPaneBreakpointGeometry(t, h, v)
	h.click(v, sidebarToggleLabel)
	h.settle(v)
	if !h.shell.sidebar.drawerOpen || h.region(navigationLabel).Dx() == 0 {
		t.Fatal("navigation overlay unavailable")
	}
	h.press(v, key.NameEscape, 0)
	h.settle(v)
	if h.shell.sidebar.drawerOpen || !h.shell.DrawerOpen() || writes != 0 || h.shell.sidebar.width != 420 || h.shell.DrawerWidth() != 680 {
		t.Fatalf("escape or layout altered pane preferences: writes %d", writes)
	}
}

func checkPaneBreakpointGeometry(t *testing.T, h *harness, v *state.View) {
	t.Helper()
	for _, tc := range []struct{ width, rail int }{{831, 0}, {832, 0}, {833, 249}, {900, 270}, {1119, 335}, {1120, 336}, {1121, 336}, {1280, 384}} {
		h.size.X = tc.width
		h.settle(v)
		if got := h.region(transcriptLabel).Min.X; got != tc.rail {
			t.Fatalf("width %d: rail %d, want %d", tc.width, got, tc.rail)
		}
	}
	h.shell.OpenDrawer(changesRoute)
	for _, tc := range []struct{ width, drawer int }{{1120, 640}, {1121, 641}, {1280, 680}} {
		h.size.X = tc.width
		h.settle(v)
		assertDrawerDivider(t, h, tc.drawer, tc.drawer)
		if got := h.region(transcriptLabel); got.Min.X != 0 || got.Dx() != tc.width-tc.drawer {
			t.Fatalf("width %d: workspace %v", tc.width, got)
		}
	}
}
