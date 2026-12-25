//go:build gui

package shell

import (
	"fmt"
	"image"
	"slices"
	"testing"

	"gioui.org/io/key"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const drawerRail = 0

type sidebarControl struct {
	name, label string
	role        platform.Role
}

var (
	sidebarStart    = sidebarControl{"new thread button", startLabel, platform.RoleButton}
	sidebarPalette  = sidebarControl{"palette trigger", paletteButtonLabel, platform.RoleButton}
	sidebarMenu     = sidebarControl{"menu", appMenuLabel, platform.RoleButton}
	sidebarCollapse = sidebarControl{"collapse button", sidebarCollapseLabel, platform.RoleButton}
	sidebarFilter   = sidebarControl{"filter", filterFieldLabel, platform.RoleTextField}
	sidebarWaiting  = sidebarControl{"waiting filter", waitingFilterLabel, platform.RoleButton}
)

type sidebarWidths struct {
	wordmark, palette, menu, collapse, filter, start int
	pill, caption                                    [2]int
}

var sidebarLabels = map[float32]sidebarWidths{
	1:   {wordmark: 83, start: 130, palette: 66, menu: 63, collapse: 31, filter: 39, pill: [2]int{76, 83}, caption: [2]int{52, 59}},
	1.5: {wordmark: 125, start: 174, palette: 86, menu: 82, collapse: 34, filter: 51, pill: [2]int{101, 113}, caption: [2]int{74, 85}},
	2:   {wordmark: 166, start: 219, palette: 107, menu: 101, collapse: 37, filter: 61, pill: [2]int{127, 143}, caption: [2]int{96, 110}},
}

type sidebarRegion struct {
	name string
	box  image.Rectangle
}

type sidebarSize struct {
	rail, height int
	scale        float32
}

type sidebarView struct {
	h    *harness
	v    *state.View
	nav  image.Rectangle
	rows []sidebarRegion
}

func TestSidebarHeaderFitsEveryRailScaleAndHeight(t *testing.T) {
	eachSidebarSize(t, func(t *testing.T, size sidebarSize) {
		s := sidebarAt(t, size, connectedView(manyRows(3)...))
		header := s.header(t)
		all := slices.Concat(header, s.rows)
		assertTargets(t, all)
		assertLabelsFit(t, s, header, 0)
		assertInsideAndDisjoint(t, all, s.nav)
	})
}

func TestSidebarHeaderMakesRoomForARequestCount(t *testing.T) {
	eachSidebarSize(t, func(t *testing.T, size sidebarSize) {
		s := sidebarAt(t, size, viewWithRequest())
		header := s.header(t)
		assertTargets(t, header)
		assertLabelsFit(t, s, header, 1)
	})
}

func TestFoldedPaletteOpensFromTheSidebarMenu(t *testing.T) {
	s := sidebarAt(t, sidebarSize{rail: 200, height: 320, scale: 2}, connectedView(manyRows(3)...))
	h := s.h
	if _, shown := h.button(paletteButtonLabel); shown {
		t.Fatal("the palette trigger still takes a header row")
	}
	h.click(s.v, appMenuLabel)
	h.settle(s.v)
	h.ax.Request(t, menuItem(h, paletteButtonLabel), platform.ActionActivate)
	h.settle(s.v)
	if !h.shell.palette.open || h.shell.apps.open {
		t.Fatalf("palette open %v and menu open %v after choosing %q", h.shell.palette.open, h.shell.apps.open, paletteButtonLabel)
	}
	h.press(s.v, key.NameEscape, 0)
	h.settle(s.v)
	if h.shell.palette.open || !h.focused(&h.shell.apps.toggle) {
		t.Fatalf("palette open %v and menu button focused %v after Escape", h.shell.palette.open, h.focused(&h.shell.apps.toggle))
	}
}

func TestPaletteStaysInTheHeaderWhenTwoRowsLeaveRoomForThreads(t *testing.T) {
	s := sidebarAt(t, sidebarSize{rail: 200, height: 384, scale: 2}, connectedView(manyRows(3)...))
	if s.pinned(sidebarPalette).Empty() {
		t.Fatal("the palette trigger left the header although two thread rows remain visible")
	}
}

func TestSecondThreadRowShowsForTheMeasuredFirstRow(t *testing.T) {
	previews := manyRows(3)
	for i := range previews {
		previews[i].Preview, previews[i].Cwd = "Check the retry delay", "/work/dalgona"
	}
	for _, c := range []struct {
		name string
		size sidebarSize
		view state.Snapshot
	}{
		{"request count", sidebarSize{rail: 200, height: 340, scale: 1.5}, viewWithRequest()},
		{"preview under a workspace heading", sidebarSize{rail: 200, height: 360, scale: 1.5}, connectedView(previews...)},
		{"wrapped meta under a workspace heading", sidebarSize{rail: 240, height: 390, scale: 2}, connectedView(previews...)},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := sidebarAt(t, c.size, c.view)
			assertTargets(t, s.rows)
			assertInsideAndDisjoint(t, s.rows, s.nav)
		})
	}
}

func TestPaletteAndMenuShareARowWhenTheyFitExactly(t *testing.T) {
	s := sidebarAt(t, sidebarSize{rail: 200, height: 600, scale: 1.5}, connectedView(manyRows(3)...))
	palette, menu := s.pinned(sidebarPalette), s.pinned(sidebarMenu)
	if palette.Empty() || palette.Min.Y != menu.Min.Y {
		t.Fatalf("palette %v and menu %v are on two rows of a %v rail", palette, menu, s.nav)
	}
}

func TestPaletteFocusFollowsTheTriggerIntoTheMenu(t *testing.T) {
	s := sidebarWithOpenThread(t)
	h := s.h
	trigger, menu := &h.shell.palette.trigger, &h.shell.apps.toggle
	h.focus(s.v, trigger)
	h.settle(s.v)
	for _, step := range []struct {
		height int
		want   *widget.Clickable
	}{{420, trigger}, {320, menu}, {600, trigger}, {320, menu}} {
		h.size.Y = step.height
		h.settle(s.v)
		h.settle(s.v)
		assertFocusOn(t, h, step.want, step.height)
	}
}

func TestClosingThePaletteAfterTheTriggerFoldsFocusesTheMenu(t *testing.T) {
	s := sidebarWithOpenThread(t)
	h := s.h
	trigger, menu := &h.shell.palette.trigger, &h.shell.apps.toggle
	h.focus(s.v, trigger)
	h.settle(s.v)
	h.press(s.v, key.NameReturn, 0)
	h.settle(s.v)
	if !h.shell.palette.open {
		t.Fatal("Return on the palette trigger did not open the palette")
	}
	h.size.Y = 320
	h.settle(s.v)
	h.press(s.v, key.NameEscape, 0)
	h.settle(s.v)
	h.settle(s.v)
	assertFocusOn(t, h, menu, 320)
	h.size.Y = 600
	h.settle(s.v)
	h.settle(s.v)
	assertFocusOn(t, h, trigger, 600)
}

func TestMenuKeepsFocusThatWasNotBorrowedFromThePalette(t *testing.T) {
	s := sidebarWithOpenThread(t)
	h := s.h
	trigger, menu := &h.shell.palette.trigger, &h.shell.apps.toggle
	h.focus(s.v, trigger)
	h.settle(s.v)
	h.size.Y = 320
	h.settle(s.v)
	h.focus(s.v, h.shell.nav.row(state.ThreadKey{Endpoint: local, Thread: "thread-0"}))
	h.focus(s.v, menu)
	h.settle(s.v)
	h.size.Y = 600
	h.settle(s.v)
	h.settle(s.v)
	assertFocusOn(t, h, menu, 600)
}

func sidebarWithOpenThread(t *testing.T) sidebarView {
	t.Helper()
	snap := connectedView(manyRows(3)...)
	snap.Threads = []*state.ThreadView{openThread(state.ThreadKey{Endpoint: local, Thread: "thread-0"}, "Thread 0")}
	s := sidebarAt(t, sidebarSize{rail: 200, height: 600, scale: 2}, snap)
	s.h.click(s.v, "Thread 0")
	s.h.settle(s.v)
	return s
}

func assertFocusOn(t *testing.T, h *harness, want *widget.Clickable, height int) {
	t.Helper()
	if !h.focused(want) {
		t.Errorf("height %d: trigger focused %v, menu focused %v, composer focused %v", height,
			h.focused(&h.shell.palette.trigger), h.focused(&h.shell.apps.toggle), h.focused(h.composer))
	}
}

func eachSidebarSize(t *testing.T, check func(*testing.T, sidebarSize)) {
	for _, scale := range []float32{1, 1.5, 2} {
		for _, rail := range []int{200, 240, 272, drawerRail} {
			for _, height := range []int{320, 384, 420, 512, 600} {
				t.Run(fmt.Sprintf("rail %d height %d text %gx", rail, height, scale), func(t *testing.T) {
					check(t, sidebarSize{rail: rail, height: height, scale: scale})
				})
			}
		}
	}
}

func viewWithRequest() state.Snapshot {
	snap := connectedView(manyRows(3)...)
	key := state.ThreadKey{Endpoint: local, Thread: "thread-2"}
	tv := openThread(key, "Thread 2")
	tv.Requests = []state.RequestView{{Key: state.RequestKey{Thread: key, Request: "r1"}, Method: "item/commandExecution/requestApproval", Actionable: true}}
	snap.Threads = []*state.ThreadView{tv}
	return snap
}

func sidebarAt(t *testing.T, size sidebarSize, snap state.Snapshot) sidebarView {
	t.Helper()
	h := newHarness(t)
	h.ax = accesstest.New()
	h.size, h.metric = image.Pt(1200, size.height), unit.Metric{PxPerDp: 1, PxPerSp: size.scale}
	if size.rail == drawerRail {
		h.size.X = 320
		h.shell.sidebar.drawerOpen = true
	} else {
		h.shell.sidebar.width = size.rail
	}
	v := snap.View()
	h.settle(v)
	row := h.shell.nav.row(state.ThreadKey{Endpoint: local, Thread: "thread-0"})
	h.focus(v, row)
	h.settle(v)
	if !h.focused(row) {
		t.Fatal("the first thread row did not keep focus")
	}
	nav := h.region(navigationLabel)
	if size.rail != drawerRail && nav.Dx() != size.rail {
		t.Fatalf("docked rail is %v, want %d px wide", nav, size.rail)
	}
	rows := []sidebarRegion{
		{name: "focused row", box: h.ax.Find(t, "Thread 0", platform.RoleButton).Bounds},
		{name: "next row", box: h.ax.Find(t, "Thread 1", platform.RoleButton).Bounds},
	}
	return sidebarView{h: h, v: v, nav: nav, rows: rows}
}

func (s sidebarView) pinnedAbove(b image.Rectangle) bool {
	return !b.Empty() && b.In(s.nav) && b.Max.Y <= s.rows[0].box.Min.Y
}

func (s sidebarView) pinned(c sidebarControl) image.Rectangle {
	for _, n := range s.h.ax.Nodes {
		if n.Name == c.label && n.Role == c.role && s.pinnedAbove(n.Bounds) {
			return n.Bounds
		}
	}
	return image.Rectangle{}
}

func (s sidebarView) brand() image.Rectangle {
	for _, n := range s.h.nodes {
		if n.Desc.Label == "dalgona" && s.pinnedAbove(n.Desc.Bounds) {
			return n.Desc.Bounds
		}
	}
	return image.Rectangle{}
}

func (s sidebarView) header(t *testing.T) []sidebarRegion {
	t.Helper()
	out := []sidebarRegion{{name: "brand", box: s.brand()}}
	for _, c := range []sidebarControl{sidebarStart, sidebarMenu, sidebarCollapse, sidebarFilter, sidebarWaiting} {
		out = append(out, sidebarRegion{name: c.name, box: s.pinned(c)})
	}
	if palette := s.pinned(sidebarPalette); !palette.Empty() {
		out = append(out, sidebarRegion{name: sidebarPalette.name, box: palette})
	}
	return out
}

func assertTargets(t *testing.T, regions []sidebarRegion) {
	t.Helper()
	least := int(theme.TargetMin)
	for _, r := range regions {
		if r.box.Dx() < least || r.box.Dy() < least {
			t.Errorf("%s %v is missing or smaller than %d px", r.name, r.box, least)
		}
	}
}

func assertLabelsFit(t *testing.T, s sidebarView, header []sidebarRegion, requests int) {
	t.Helper()
	labels := sidebarLabels[s.h.metric.PxPerSp]
	want := map[string]int{
		sidebarStart.name:    min(labels.start, s.nav.Dx()-2*int(navInline)),
		sidebarPalette.name:  labels.palette,
		sidebarMenu.name:     labels.menu,
		sidebarCollapse.name: labels.collapse,
		sidebarFilter.name:   labels.filter,
	}
	if !s.h.shell.apps.paletteFolded && s.pinned(sidebarPalette).Empty() {
		t.Errorf("palette trigger is missing or lost its accessible name %q", sidebarPalette.label)
	}
	for _, r := range header {
		need := want[r.name]
		if r.name == "brand" && r.box.Dx() != int(markBandSize) {
			need = labels.wordmark
		}
		if r.name == sidebarWaiting.name {
			need = labels.pill[requests]
			if r.box.Dy() < int(theme.ControlHeight) {
				need = labels.caption[requests]
			}
		}
		if r.box.Dx() < need {
			t.Errorf("%s is %d px wide, its label needs %d", r.name, r.box.Dx(), need)
		}
	}
}

func assertInsideAndDisjoint(t *testing.T, regions []sidebarRegion, rail image.Rectangle) {
	t.Helper()
	for i, r := range regions {
		if r.box.Empty() {
			continue
		}
		if !r.box.In(rail) {
			t.Errorf("%s %v does not lie inside the rail %v", r.name, r.box, rail)
		}
		for _, other := range regions[:i] {
			if r.box.Overlaps(other.box) {
				t.Errorf("%s %v overlaps %s %v", r.name, r.box, other.name, other.box)
			}
		}
	}
}
