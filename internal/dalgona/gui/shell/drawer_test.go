//go:build gui

package shell

import (
	"image"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type richDrawerPanel struct {
	panelPart
	activeSession bool
	inputFocused  bool
	blockLeave    bool
	leaveRoutes   []Route
}

func (p *richDrawerPanel) ActiveSession() bool { return p.activeSession }

func (p *richDrawerPanel) TextInputFocused(layout.Context) bool { return p.inputFocused }

func (p *richDrawerPanel) RequestLeave(next Route) bool {
	p.leaveRoutes = append(p.leaveRoutes, next)
	return p.blockLeave
}

type quotingComposer struct {
	focusPart
	quotes []string
}

func (q *quotingComposer) InsertQuote(snippet string) {
	q.quotes = append(q.quotes, snippet)
}

func openDrawerHarness(t *testing.T) (*harness, *state.View) {
	t.Helper()
	h := newHarness(t)
	key0 := state.ThreadKey{Endpoint: local, Thread: "thread-0"}
	v := menuView(key0, "")
	h.settle(v)
	h.click(v, "Thread 0")
	h.settle(v)
	return h, v
}

func assertDockedDrawerGeometry(t *testing.T, h *harness) {
	t.Helper()
	drawerRect := h.region(drawerLabel)
	transcriptRect := h.region(transcriptLabel)
	if drawerRect.Dx() != int(theme.DrawerDefaultWidth) {
		t.Fatalf("docked drawer width = %d, want %d", drawerRect.Dx(), int(theme.DrawerDefaultWidth))
	}
	if transcriptRect.Dx() < int(theme.WorkspaceMinWidth) {
		t.Fatalf("workspace width = %d, want >= %d", transcriptRect.Dx(), int(theme.WorkspaceMinWidth))
	}
	if transcriptRect.Max.X > drawerRect.Min.X {
		t.Fatalf("workspace %v overlaps right drawer %v", transcriptRect, drawerRect)
	}
}

func TestInspectionDrawerStartsClosedAndDocksNonModallyOnWideWindow(t *testing.T) {
	h, v := openDrawerHarness(t)
	if h.shell.DrawerOpen() || h.shell.DrawerWidth() != int(theme.DrawerDefaultWidth) {
		t.Fatalf("startup drawer = (open=%v, w=%d), want (false, %d)", h.shell.DrawerOpen(), h.shell.DrawerWidth(), int(theme.DrawerDefaultWidth))
	}
	h.press(v, "D", key.ModShortcut|key.ModShift)
	h.settle(v)
	if !h.shell.DrawerOpen() || h.shell.DrawerTab() != changesRoute {
		t.Fatalf("after Cmd/Ctrl+Shift+D: open=%v tab=%q, want true and %q", h.shell.DrawerOpen(), h.shell.DrawerTab(), changesRoute)
	}
	if h.shell.modal() || !h.panels[changesRoute].env.Docked {
		t.Fatalf("docked state = (modal=%v, docked=%v), want (false, true)", h.shell.modal(), h.panels[changesRoute].env.Docked)
	}
	assertDockedDrawerGeometry(t, h)
	h.focus(v, h.composer.FocusTag())
	if !h.focused(h.composer.FocusTag()) {
		t.Fatal("composer could not take focus while right drawer is docked")
	}
	h.press(v, key.NameEscape, 0)
	h.settle(v)
	if h.shell.DrawerOpen() {
		t.Fatal("Escape did not collapse docked right drawer")
	}
}

func TestInspectionDrawerSlideAnimatesThenSettlesToZeroIdleFrames(t *testing.T) {
	h, v := openDrawerHarness(t)
	h.moving = true
	h.settle(v)
	h.press(v, "D", key.ModShortcut|key.ModShift)
	if !h.woke {
		t.Fatal("opening docked drawer with motion enabled did not schedule slide frames")
	}
	h.now = h.now.Add(theme.MotionEnter + time.Millisecond)
	h.frame(v)
	assertQuiescentFrames(t, h, v, "settled open right drawer")

	h.press(v, "D", key.ModShortcut|key.ModShift)
	if !h.woke {
		t.Fatal("closing docked drawer with motion enabled did not schedule slide frames")
	}
	h.now = h.now.Add(theme.MotionEnter + time.Millisecond)
	h.frame(v)
	assertQuiescentFrames(t, h, v, "settled closed right drawer")

	h.click(v, drawerToggleLabel)
	h.router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(10, 10)})
	h.now = h.now.Add(theme.MotionEnter + time.Millisecond)
	h.frame(v)
	if !h.shell.DrawerOpen() {
		t.Fatal("header Inspect toggle button did not open drawer")
	}
	assertQuiescentFrames(t, h, v, "clicked open right drawer")

	h.click(v, drawerHideLabel)
	h.router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(10, 10)})
	h.now = h.now.Add(theme.MotionEnter + time.Millisecond)
	h.frame(v)
	if h.shell.DrawerOpen() {
		t.Fatal("drawer Hide button did not close drawer")
	}
	assertQuiescentFrames(t, h, v, "clicked closed right drawer")
}

func TestInspectionDrawerResizeClampsAndPreservesWorkspaceMinWidth(t *testing.T) {
	h, v := openDrawerHarness(t)
	var persisted int
	h.shell.drawer.onChange = func(w int) { persisted = w }
	h.shell.OpenDrawer(changesRoute)
	h.settle(v)

	leftX := float32(h.size.X - int(theme.DrawerDefaultWidth))
	h.router.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(leftX, 200)})
	h.frame(v)
	h.router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(leftX-400, 200)})
	h.frame(v)
	h.router.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(leftX-400, 200)})
	h.frame(v)

	maxRoom := int(theme.DrawerMaxWidth)
	if h.shell.DrawerWidth() != maxRoom || persisted != maxRoom {
		t.Fatalf("left drag clamped width = (%d, persisted %d), want %d", h.shell.DrawerWidth(), persisted, maxRoom)
	}
	if ws := h.region(transcriptLabel).Dx(); ws < int(theme.WorkspaceMinWidth) {
		t.Fatalf("workspace shrank to %d, want >= %d", ws, int(theme.WorkspaceMinWidth))
	}

	leftX = float32(h.size.X - maxRoom)
	h.router.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(leftX, 200)})
	h.frame(v)
	h.router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(leftX+500, 200)})
	h.frame(v)
	h.router.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(leftX+500, 200)})
	h.frame(v)
	if h.shell.DrawerWidth() != int(theme.DrawerMinWidth) || persisted != int(theme.DrawerMinWidth) {
		t.Fatalf("right drag clamped width = (%d, persisted %d), want %d", h.shell.DrawerWidth(), persisted, int(theme.DrawerMinWidth))
	}
}

func assertTerminalTransferState(t *testing.T, h *harness, phase string, wantModal, wantDocked bool) {
	t.Helper()
	gotOpen := h.shell.DrawerOpen()
	gotModal := h.shell.modal()
	gotDocked := h.panels[terminalRoute].env.Docked
	if !gotOpen || gotModal != wantModal || gotDocked != wantDocked {
		t.Fatalf("%s: open=%v modal=%v docked=%v, want true, %v, %v", phase, gotOpen, gotModal, gotDocked, wantModal, wantDocked)
	}
	if opens := len(h.panels[terminalRoute].opened); opens != 1 {
		t.Fatalf("%s: terminal Opened called %d times, want 1", phase, opens)
	}
}

func TestInspectionDrawerTransfersSeamlesslyAcrossDockThreshold(t *testing.T) {
	h, v := openDrawerHarness(t)
	h.shell.OpenDrawer(terminalRoute)
	h.settle(v)
	assertTerminalTransferState(t, h, "wide open", false, true)

	h.size = image.Pt(int(theme.DrawerDockWidth)-20, 820)
	h.settle(v)
	assertTerminalTransferState(t, h, "narrow transfer", true, false)

	h.size = image.Pt(1280, 820)
	h.settle(v)
	assertTerminalTransferState(t, h, "wide transfer", false, true)
}

func TestInspectionDrawerPaletteAcrossDockThreshold(t *testing.T) {
	h, v := openDrawerHarness(t)
	h.ax = accesstest.New()
	terminal := &richDrawerPanel{name: terminalRoute, activeSession: true}
	h.shell.parts.Panels[terminalRoute] = terminal
	h.take()
	h.press(v, "D", key.ModShortcut|key.ModShift)
	h.settle(v)
	assertButtonDescription(t, h, "Terminal", "Terminal session active")
	h.click(v, "Terminal")
	h.settle(v)
	h.press(v, "K", key.ModShortcut)
	for _, width := range []int{1121, 1120, 1119, 1120, 1121, 1119} {
		h.size.X = width
		h.settle(v)
		h.press(v, "D", key.ModShortcut|key.ModShift)
		if !h.shell.DrawerOpen() || h.shell.drawer.panel != terminal || len(terminal.opened) != 1 || len(h.intents) != 0 {
			t.Fatalf("%d: covered terminal changed: open=%v routes=%v intents=%v", width, h.shell.DrawerOpen(), terminal.opened, h.intents)
		}
		assertDrawerPaletteIsolation(t, h, width)
	}
	h.press(v, key.NameEscape, 0)
	h.settle(v)
	assertUncoveredModalTerminal(t, h, terminal)
	h.press(v, "N", key.ModShortcut)
	if h.windows.opened != 0 || !h.shell.drawerModal() || h.shell.panel.active() {
		t.Fatal("workspace shortcut escaped the modal terminal")
	}
	assertQuiescentFrames(t, h, v, "uncovered modal terminal")
	h.size.X = 1120
	h.settle(v)
	assertRedockedTerminal(t, h, terminal)
	assertQuiescentFrames(t, h, v, "redocked terminal")
	runWidePaletteDetour(t, h, v, terminal)
	assertQuiescentFrames(t, h, v, "wide uncovered terminal")
}

func assertDrawerPaletteIsolation(t *testing.T, h *harness, width int) {
	t.Helper()
	dialogs := 0
	for _, n := range h.ax.Nodes {
		if n.Role == platform.RoleDialog {
			dialogs++
		}
		if n.Name == drawerHideLabel || n.Name == "Inspection drawer width" {
			t.Fatalf("%d: background control exposed: %v", width, n)
		}
	}
	query := h.ax.Find(t, paletteTitleLabel, platform.RoleTextField)
	if dialogs != 1 || query.Bounds.Empty() || !query.Bounds.In(image.Rectangle{Max: h.size}) || !h.focused(h.shell.palette.editor.Tag()) {
		t.Fatalf("%d: dialogs=%d query=%v, want one focused palette", width, dialogs, query.Bounds)
	}
}

func assertUncoveredModalTerminal(t *testing.T, h *harness, terminal *richDrawerPanel) {
	t.Helper()
	if h.shell.palette.open || !h.shell.drawerModal() || terminal.env.Docked || h.focused(h.composer.FocusTag()) {
		t.Fatal("Escape did not uncover only the modal terminal")
	}
	closeButton, ok := h.button("Close terminal")
	if !ok || closeButton.Desc.Bounds.Empty() || !closeButton.Desc.Bounds.In(image.Rectangle{Max: h.size}) {
		t.Fatalf("uncovered terminal close target = %v", closeButton.Desc.Bounds)
	}
}

func assertRedockedTerminal(t *testing.T, h *harness, terminal *richDrawerPanel) {
	t.Helper()
	tab := h.ax.Find(t, "Terminal", platform.RoleButton)
	if !tab.Selected || tab.Bounds.Empty() || !tab.Bounds.In(h.region(drawerLabel)) || !strings.Contains(tab.Description, "Terminal session active") {
		t.Fatalf("restored terminal tab = %+v", tab)
	}
	if !h.focused(h.composer.FocusTag()) || !terminal.env.Docked || len(terminal.opened) != 1 || len(h.intents) != 0 {
		t.Fatalf("redock lost workspace focus or repeated work: routes=%v intents=%v", terminal.opened, h.intents)
	}
}

func runWidePaletteDetour(t *testing.T, h *harness, v *state.View, terminal *richDrawerPanel) {
	t.Helper()
	h.press(v, "K", key.ModShortcut)
	h.settle(v)
	for _, width := range []int{1119, 1121} {
		h.size.X = width
		h.settle(v)
		h.press(v, "D", key.ModShortcut|key.ModShift)
		assertCoveredTerminalOnDetour(t, h, width, terminal)
		assertDrawerPaletteIsolation(t, h, width)
	}
	h.press(v, key.NameEscape, 0)
	h.settle(v)
	assertWideUncoveredDrawer(t, h, terminal)
	assertRedockedTerminal(t, h, terminal)
}

func assertCoveredTerminalOnDetour(t *testing.T, h *harness, width int, terminal *richDrawerPanel) {
	t.Helper()
	if !h.shell.DrawerOpen() || h.shell.drawer.panel != terminal || len(terminal.opened) != 1 || len(h.intents) != 0 || h.windows.opened != 0 {
		t.Fatalf("%d: covered terminal changed on detour: open=%v routes=%v intents=%v windows=%d", width, h.shell.DrawerOpen(), terminal.opened, h.intents, h.windows.opened)
	}
}

func assertWideUncoveredDrawer(t *testing.T, h *harness, terminal *richDrawerPanel) {
	t.Helper()
	if h.shell.palette.open || h.shell.modal() || h.shell.drawerModal() || !h.shell.DrawerOpen() {
		t.Fatalf("Escape did not uncover only the wide drawer: palette=%v modal=%v drawerModal=%v open=%v", h.shell.palette.open, h.shell.modal(), h.shell.drawerModal(), h.shell.DrawerOpen())
	}
	if h.shell.drawer.panel != terminal || h.shell.DrawerTab() != terminalRoute || h.windows.opened != 0 {
		t.Fatalf("wide uncovered drawer tab=%q windows=%d, want %q and no windows", h.shell.DrawerTab(), h.windows.opened, terminalRoute)
	}
}

func assertButtonDescription(t *testing.T, h *harness, label, substr string) {
	t.Helper()
	btn, ok := h.button(label)
	if !ok || !strings.Contains(btn.Desc.Description, substr) {
		t.Fatalf("%s button missing %q: found=%v desc=%q", label, substr, ok, btn.Desc.Description)
	}
}

func assertDrawerLeaveGuardOnTabAndHide(t *testing.T, h *harness, v *state.View, filesPanel *richDrawerPanel) {
	t.Helper()
	h.click(v, "Changes")
	if h.shell.DrawerTab() != filesRoute || len(filesPanel.leaveRoutes) != 1 || filesPanel.leaveRoutes[0].Panel != changesRoute {
		t.Fatalf("dirty LeaveGuard did not intercept tab switch: tab=%q routes=%+v", h.shell.DrawerTab(), filesPanel.leaveRoutes)
	}
	h.click(v, drawerHideLabel)
	if !h.shell.DrawerOpen() || len(filesPanel.leaveRoutes) != 2 || filesPanel.leaveRoutes[1].Panel != "" {
		t.Fatalf("dirty LeaveGuard did not intercept drawer hide: open=%v routes=%+v", h.shell.DrawerOpen(), filesPanel.leaveRoutes)
	}
	filesPanel.blockLeave = false
	h.click(v, "Changes")
	h.settle(v)
	if h.shell.DrawerTab() != changesRoute {
		t.Fatalf("clean tab switch landed on %q, want %q", h.shell.DrawerTab(), changesRoute)
	}
}

func assertQuoteIntoComposer(t *testing.T, h *harness, v *state.View, composer *quotingComposer) {
	t.Helper()
	h.panels[changesRoute].env.Quote("```diff\n+ok\n```")
	h.settle(v)
	if len(composer.quotes) != 1 || composer.quotes[0] != "```diff\n+ok\n```" {
		t.Fatalf("composer quotes = %+v", composer.quotes)
	}
	if !h.focused(composer.FocusTag()) {
		t.Fatal("Env.Quote did not focus composer")
	}
	if !h.has("Quoted diff in composer.") {
		t.Fatalf("Env.Quote did not show transient notice: %v", h.labels())
	}
}

func TestInspectionDrawerSessionIndicatorLeaveGuardTextInputAndQuote(t *testing.T) {
	h, v := openDrawerHarness(t)
	termPanel := &richDrawerPanel{name: terminalRoute, activeSession: true}
	filesPanel := &richDrawerPanel{name: filesRoute, inputFocused: true, blockLeave: true}
	composer := &quotingComposer{label: "fake composer", height: 80}
	h.shell.parts.Panels[terminalRoute] = termPanel
	h.shell.parts.Panels[filesRoute] = filesPanel
	h.shell.parts.Composer = composer
	h.settle(v)

	assertButtonDescription(t, h, drawerToggleLabel, "Terminal session active")
	h.shell.OpenDrawer(filesRoute)
	h.settle(v)
	assertButtonDescription(t, h, "Terminal", "Terminal session active")

	h.press(v, "?", key.ModShift)
	if len(h.panels[helpRoute].opened) != 0 {
		t.Fatal("typing ? while active drawer reports TextInputFocused opened Help")
	}
	assertDrawerLeaveGuardOnTabAndHide(t, h, v, filesPanel)
	assertQuoteIntoComposer(t, h, v, composer)
}

func TestInspectionDrawerClampsSidebarWidthWithoutClippingLeftEdge(t *testing.T) {
	h, v := openDrawerHarness(t)
	h.size = image.Pt(int(theme.DrawerDockWidth), 820)
	h.shell.sidebar.width = 320
	h.shell.OpenDrawer(changesRoute)
	h.settle(v)

	nav := h.region(navigationLabel)
	if nav.Dx() != 200 || nav.Min.X < 0 {
		t.Fatalf("clamped sidebar rect = %v, want Min.X >= 0 and width == 200", nav)
	}
	for _, label := range []string{startLabel, "Thread 0"} {
		btn, ok := h.button(label)
		if !ok {
			t.Fatalf("sidebar control %q missing at 1120dp", label)
		}
		if btn.Desc.Bounds.Min.X <= 0 {
			t.Fatalf("sidebar control %q clipped past left inset: bounds=%v", label, btn.Desc.Bounds)
		}
	}
	if ws := h.region(transcriptLabel).Dx(); ws < int(theme.WorkspaceMinWidth) {
		t.Fatalf("workspace width = %d, want >= %d", ws, int(theme.WorkspaceMinWidth))
	}
}

func TestInspectionDrawerSyncsThreadOnSwitch(t *testing.T) {
	h := newHarness(t)
	key0 := state.ThreadKey{Endpoint: local, Thread: "thread-0"}
	key1 := state.ThreadKey{Endpoint: local, Thread: "thread-1"}
	filesPanel := &richDrawerPanel{name: filesRoute}
	h.shell.parts.Panels[filesRoute] = filesPanel

	snap := connectedView(manyRows(2)...)
	snap.Threads = []*state.ThreadView{openThread(key0, "Thread 0"), openThread(key1, "Thread 1")}
	v := snap.View()
	h.settle(v)
	h.click(v, "Thread 0")
	h.settle(v)

	h.shell.OpenDrawer(filesRoute)
	h.settle(v)
	if len(filesPanel.opened) != 1 || filesPanel.opened[0].Thread != key0 {
		t.Fatalf("initial Files opens = %+v, want thread %v", filesPanel.opened, key0)
	}

	h.click(v, "Thread 1")
	h.settle(v)
	if h.shell.drawer.route.Thread != key1 {
		t.Fatalf("drawer route thread after switch = %v, want %v", h.shell.drawer.route.Thread, key1)
	}
	if len(filesPanel.opened) != 2 || filesPanel.opened[1] != (Route{Panel: filesRoute, Thread: key1}) {
		t.Fatalf("Files opens after switch = %+v, want second open on %v", filesPanel.opened, key1)
	}
}

func TestInspectionDrawerSameThreadTurnAndContextRetargetKeepsIdenticalRouteStable(t *testing.T) {
	h, v := openDrawerHarness(t)
	panel := &countingDrawerPanel{panelPart: panelPart{name: changesRoute}}
	h.shell.parts.Panels[changesRoute] = panel
	h.settle(v)
	thread := state.ThreadKey{Endpoint: local, Thread: "thread-0"}
	first := Route{Panel: changesRoute, Thread: thread, Turn: "turn-1", Context: "src/a.go"}
	second := Route{Panel: changesRoute, Thread: thread, Turn: "turn-2", Context: "src/a.go"}
	third := Route{Panel: changesRoute, Thread: thread, Turn: "turn-2", Context: "src/b.go"}

	h.shell.OpenPanel(first)
	h.settle(v)
	assertDrawerOpenedRoutes(t, panel, first)
	assertDockedDrawerRoute(t, h, panel, first)

	h.shell.OpenPanel(first)
	h.settle(v)
	assertDrawerOpenedRoutes(t, panel, first)
	assertDockedDrawerRoute(t, h, panel, first)

	layouts := panel.layouts
	h.size.X = int(theme.DrawerDockWidth) - 1
	h.settle(v)
	if !h.shell.drawerModal() || panel.env.Docked {
		t.Fatalf("narrow resize: modal=%v docked=%v, want modal and not docked", h.shell.drawerModal(), panel.env.Docked)
	}
	assertDrawerOpenedRoutes(t, panel, first)

	h.size.X = int(theme.DrawerDockWidth) + 1
	h.settle(v)
	if panel.layouts <= layouts {
		t.Fatalf("wide resize: layouts=%d, want > %d", panel.layouts, layouts)
	}
	assertDrawerOpenedRoutes(t, panel, first)
	assertDockedDrawerRoute(t, h, panel, first)

	layouts = panel.layouts
	h.shell.OpenPanel(second)
	h.settle(v)
	if panel.layouts <= layouts {
		t.Fatalf("second turn OpenPanel: layouts=%d, want > %d", panel.layouts, layouts)
	}
	assertDrawerOpenedRoutes(t, panel, first, second)
	assertDockedDrawerRoute(t, h, panel, second)

	h.shell.OpenPanel(third)
	h.settle(v)
	assertDrawerOpenedRoutes(t, panel, first, second, third)
	assertDockedDrawerRoute(t, h, panel, third)

	h.shell.OpenPanel(third)
	h.settle(v)
	assertDrawerOpenedRoutes(t, panel, first, second, third)
	assertDockedDrawerRoute(t, h, panel, third)

	h.shell.OpenDrawer(changesRoute)
	h.settle(v)
	assertDrawerOpenedRoutes(t, panel, first, second, third)
	assertDockedDrawerRoute(t, h, panel, third)

	panel.blockLeave = true
	h.click(v, "Files")
	if h.shell.DrawerTab() != changesRoute || len(panel.leaveRoutes) != 1 || panel.leaveRoutes[0].Panel != filesRoute {
		t.Fatalf("Files tab leave guard: tab=%q leaves=%+v, want %q after one guard to %q", h.shell.DrawerTab(), panel.leaveRoutes, changesRoute, filesRoute)
	}
	panel.blockLeave = false
	h.shell.OpenPanel(third)
	h.settle(v)
	assertDrawerOpenedRoutes(t, panel, first, second, third)
	assertDockedDrawerRoute(t, h, panel, third)
}

func TestInspectionDrawerProgrammaticRetargetDismissalRestoresOriginalTriggerFocus(t *testing.T) {
	h, v := openDrawerHarness(t)
	panel := &countingDrawerPanel{panelPart: panelPart{name: changesRoute}}
	h.shell.parts.Panels[changesRoute] = panel
	h.settle(v)
	thread := state.ThreadKey{Endpoint: local, Thread: "thread-0"}
	triggerRoute := Route{Panel: changesRoute, Thread: thread}
	detail := Route{Panel: changesRoute, Thread: thread, Turn: "turn-2", Context: "src/b.go"}

	h.click(v, drawerToggleLabel)
	h.settle(v)
	assertDrawerOpenedRoutes(t, panel, triggerRoute)
	assertDockedDrawerRoute(t, h, panel, triggerRoute)

	h.shell.OpenPanel(detail)
	h.settle(v)
	assertDrawerOpenedRoutes(t, panel, triggerRoute, detail)
	assertDockedDrawerRoute(t, h, panel, detail)

	h.click(v, drawerHideLabel)
	h.settle(v)
	if h.shell.DrawerOpen() {
		t.Fatal("Hide did not close drawer after programmatic retarget")
	}
	if !h.focused(&h.shell.drawer.toggle) {
		t.Fatal("dismissing a programmatically retargeted drawer did not restore focus to the original Inspect trigger")
	}
}

func assertDrawerOpenedRoutes(t *testing.T, panel *countingDrawerPanel, want ...Route) {
	t.Helper()
	if len(panel.opened) != len(want) {
		t.Fatalf("opened routes = %+v, want %+v", panel.opened, want)
	}
	for i, route := range want {
		if panel.opened[i] != route {
			t.Fatalf("opened routes = %+v, want %+v", panel.opened, want)
		}
	}
}

func assertDockedDrawerRoute(t *testing.T, h *harness, panel *countingDrawerPanel, route Route) {
	t.Helper()
	if !h.shell.DrawerOpen() || h.shell.DrawerTab() != changesRoute || h.shell.drawer.route != route || !panel.env.Docked || panel.layouts == 0 {
		t.Fatalf("docked drawer route = %+v open=%v tab=%q docked=%v layouts=%d, want open docked %q on %+v with layouts > 0", h.shell.drawer.route, h.shell.DrawerOpen(), h.shell.DrawerTab(), panel.env.Docked, panel.layouts, changesRoute, route)
	}
}

func TestInspectionDrawerClearMissingRespectsLeaveGuard(t *testing.T) {
	h := newHarness(t)
	key0 := state.ThreadKey{Endpoint: local, Thread: "thread-0"}
	key1 := state.ThreadKey{Endpoint: local, Thread: "thread-1"}
	filesPanel := &richDrawerPanel{name: filesRoute}
	h.shell.parts.Panels[filesRoute] = filesPanel

	snap := connectedView(manyRows(2)...)
	snap.Threads = []*state.ThreadView{openThread(key0, "Thread 0"), openThread(key1, "Thread 1")}
	v := snap.View()
	h.settle(v)
	h.click(v, "Thread 1")
	h.settle(v)
	h.shell.OpenDrawer(filesRoute)
	h.settle(v)

	gone1 := openThread(key1, "Thread 1")
	gone1.Missing = true
	cleanMissing := connectedView(manyRows(1)...)
	cleanMissing.Threads = []*state.ThreadView{openThread(key0, "Thread 0"), gone1}
	h.settle(cleanMissing.View())
	if h.shell.DrawerOpen() || len(filesPanel.leaveRoutes) != 1 || filesPanel.leaveRoutes[0] != (Route{}) {
		t.Fatalf("clean clearMissing = (open=%v, leaves=%+v), want closed after one guard", h.shell.DrawerOpen(), filesPanel.leaveRoutes)
	}

	h.settle(v)
	h.click(v, "Thread 0")
	h.settle(v)
	h.shell.OpenDrawer(filesRoute)
	h.settle(v)
	filesPanel.blockLeave = true
	gone0 := openThread(key0, "Thread 0")
	gone0.Missing = true
	dirtyMissing := connectedView(manyRows(2)...)
	dirtyMissing.Threads = []*state.ThreadView{gone0, openThread(key1, "Thread 1")}
	h.settle(dirtyMissing.View())
	if !h.shell.DrawerOpen() || len(filesPanel.leaveRoutes) != 2 || filesPanel.leaveRoutes[1] != (Route{}) {
		t.Fatalf("dirty clearMissing = (open=%v, leaves=%+v), want open after guard", h.shell.DrawerOpen(), filesPanel.leaveRoutes)
	}
}

type countingDrawerPanel struct {
	panelPart
	layouts     int
	blockLeave  bool
	leaveRoutes []Route
}

func (p *countingDrawerPanel) Layout(gtx layout.Context, env Env) layout.Dimensions {
	p.layouts++
	return p.panelPart.Layout(gtx, env)
}

func (p *countingDrawerPanel) RequestLeave(next Route) bool {
	p.leaveRoutes = append(p.leaveRoutes, next)
	return p.blockLeave
}

func assertDockedDrawerPanel(t *testing.T, h *harness, panel *countingDrawerPanel, phase string) {
	t.Helper()
	if !h.shell.DrawerOpen() || h.shell.DrawerTab() != changesRoute || h.shell.drawer.panel != panel || h.shell.drawerModal() || !panel.env.Docked {
		t.Fatalf("%s: open=%v tab=%q drawerModal=%v docked=%v, want docked %q", phase, h.shell.DrawerOpen(), h.shell.DrawerTab(), h.shell.drawerModal(), panel.env.Docked, changesRoute)
	}
}

func assertSingleTranscriptTrap(t *testing.T, h *harness) {
	t.Helper()
	traps := 0
	if h.shell.modal() {
		traps++
	}
	if h.shell.transcriptModal() {
		traps++
	}
	if !h.shell.transcriptModal() || h.shell.drawerModal() || traps != 1 {
		t.Fatalf("traps=%d transcriptModal=%v drawerModal=%v modal=%v, want one transcript trap", traps, h.shell.transcriptModal(), h.shell.drawerModal(), h.shell.modal())
	}
}

func TestInspectionDrawerDoesNotStackOverTranscriptReviewOnResize(t *testing.T) {
	h, v := openDrawerHarness(t)
	wide := int(theme.DrawerDockWidth) + 1
	narrow := int(theme.DrawerDockWidth) - 1
	h.size = image.Pt(wide, 800)
	tr := &modalTranscriptPart{focusPart: focusPart{label: "modal transcript", height: 200}, modal: false}
	h.shell.parts.Transcript = tr
	panel := &countingDrawerPanel{panelPart: panelPart{name: changesRoute}}
	h.shell.parts.Panels[changesRoute] = panel
	h.settle(v)
	h.shell.OpenDrawer(changesRoute)
	h.settle(v)
	assertDockedDrawerPanel(t, h, panel, "wide docked before review")
	s := reviewResizeState{
		h:             h,
		v:             v,
		tr:            tr,
		panel:         panel,
		thread:        h.shell.drawer.route.Thread,
		drawerLayouts: panel.layouts,
	}
	assertReviewResizeKeepsDrawerClosed(t, s, wide, narrow)
	assertReviewCloseRestoresDrawer(t, s, wide)
}

type reviewResizeState struct {
	h             *harness
	v             *state.View
	tr            *modalTranscriptPart
	panel         *countingDrawerPanel
	thread        state.ThreadKey
	drawerLayouts int
}

func assertReviewResizeKeepsDrawerClosed(t *testing.T, s reviewResizeState, wide, narrow int) {
	t.Helper()
	s.tr.modal = true
	s.tr.inputFocused = true
	s.h.size.X = narrow
	s.h.frame(s.v)
	assertReviewFrame(t, s, "narrow review first frame")
	assertReviewInputEnabled(t, s)
	s.h.size.X = wide
	s.h.frame(s.v)
	assertReviewFrame(t, s, "wide review frame")
	s.h.size.X = narrow
	s.h.settle(s.v)
	assertReviewFrame(t, s, "narrow review settled frame")
}

func assertReviewFrame(t *testing.T, s reviewResizeState, phase string) {
	t.Helper()
	assertSingleTranscriptTrap(t, s.h)
	if s.panel.layouts != s.drawerLayouts {
		t.Fatalf("%s: drawer panel laid out %d times under review, want 0", phase, s.panel.layouts-s.drawerLayouts)
	}
	if s.h.shell.drawerModal() {
		t.Fatalf("%s: drawerModal = true under review, want false", phase)
	}
	for _, n := range s.h.nodes {
		if n.Desc.Label == drawerLabel || n.Desc.Label == drawerHideLabel || n.Desc.Label == "Close "+changesRoute {
			t.Fatalf("%s: drawer semantic node exposed under review: %v", phase, n)
		}
	}
	assertReviewDrawerState(t, s, phase)
	assertReviewTranscriptEnv(t, s, phase)
	if s.h.region("modal transcript").Empty() {
		t.Fatalf("%s: modal transcript region empty", phase)
	}
}

func assertReviewDrawerState(t *testing.T, s reviewResizeState, phase string) {
	t.Helper()
	if !s.h.shell.DrawerOpen() || s.h.shell.DrawerTab() != changesRoute || s.h.shell.drawer.panel != s.panel || s.h.shell.drawer.route.Thread != s.thread {
		t.Fatalf("%s: drawer state lost under review: open=%v tab=%q thread=%v, want open %q on %v", phase, s.h.shell.DrawerOpen(), s.h.shell.DrawerTab(), s.h.shell.drawer.route.Thread, changesRoute, s.thread)
	}
}

func assertReviewTranscriptEnv(t *testing.T, s reviewResizeState, phase string) {
	t.Helper()
	if len(s.tr.envs) == 0 {
		t.Fatalf("%s: review transcript never laid out", phase)
	}
	env := s.tr.envs[len(s.tr.envs)-1]
	if env.View != s.v || env.Thread != s.thread || env.Modal || !env.TextInputFocused {
		t.Fatalf("%s: review transcript env view=%p thread=%v modal=%v textInputFocused=%v, want view=%p thread=%v modal=false textInputFocused=true", phase, env.View, env.Thread, env.Modal, env.TextInputFocused, s.v, s.thread)
	}
}

func assertReviewInputEnabled(t *testing.T, s reviewResizeState) {
	t.Helper()
	s.h.focus(s.v, s.tr.FocusTag())
	s.h.intents = nil
	helpOpened := len(s.h.panels[helpRoute].opened)
	s.h.press(s.v, "x", 0)
	s.h.press(s.v, "?", key.ModShift)
	s.h.press(s.v, "D", key.ModShortcut|key.ModShift)
	if !s.h.focused(s.tr.FocusTag()) || len(s.h.panels[helpRoute].opened) != helpOpened || len(s.h.intents) != 0 || s.panel.layouts != s.drawerLayouts || s.h.shell.drawerModal() {
		t.Fatalf("review input lost focus or leaked shortcuts: focused=%v helpOpened=%d intents=%v drawerLayoutsDelta=%d drawerModal=%v", s.h.focused(s.tr.FocusTag()), len(s.h.panels[helpRoute].opened), s.h.intents, s.panel.layouts-s.drawerLayouts, s.h.shell.drawerModal())
	}
}

func assertReviewCloseRestoresDrawer(t *testing.T, s reviewResizeState, wide int) {
	t.Helper()
	s.tr.modal = false
	s.tr.inputFocused = false
	s.h.settle(s.v)
	if !s.h.shell.drawerModal() || !s.h.shell.DrawerOpen() || s.h.shell.DrawerTab() != changesRoute || s.h.shell.drawer.panel != s.panel || s.panel.env.Docked || s.panel.layouts <= s.drawerLayouts {
		t.Fatalf("closing review did not restore modal drawer: drawerModal=%v open=%v tab=%q docked=%v layoutsDelta=%d", s.h.shell.drawerModal(), s.h.shell.DrawerOpen(), s.h.shell.DrawerTab(), s.panel.env.Docked, s.panel.layouts-s.drawerLayouts)
	}
	assertReviewCloseGuard(t, s)
	assertReviewRedockGuard(t, s, wide)
}

func assertReviewCloseGuard(t *testing.T, s reviewResizeState) {
	t.Helper()
	s.panel.blockLeave = true
	s.panel.env.Close()
	if !s.h.shell.DrawerOpen() || len(s.panel.leaveRoutes) != 1 || s.panel.leaveRoutes[0] != (Route{}) {
		t.Fatalf("modal drawer Env.Close bypassed leave guard: open=%v leaves=%+v, want open after one guard", s.h.shell.DrawerOpen(), s.panel.leaveRoutes)
	}
}

func assertReviewRedockGuard(t *testing.T, s reviewResizeState, wide int) {
	t.Helper()
	s.h.size.X = wide
	s.h.settle(s.v)
	assertDockedDrawerPanel(t, s.h, s.panel, "redocked after review")
	assertQuiescentFrames(t, s.h, s.v, "drawer preserved across review resize")
	s.panel.blockLeave = false
	s.panel.env.Close()
	s.h.settle(s.v)
	if s.h.shell.DrawerOpen() || len(s.panel.leaveRoutes) != 2 || s.panel.leaveRoutes[1] != (Route{}) {
		t.Fatalf("clean Env.Close did not close redocked drawer: open=%v leaves=%+v, want closed after two guards", s.h.shell.DrawerOpen(), s.panel.leaveRoutes)
	}
}

func TestInspectionDrawerEnvCloseRespectsLeaveGuard(t *testing.T) {
	h, v := openDrawerHarness(t)
	filesPanel := &richDrawerPanel{name: filesRoute, blockLeave: true}
	h.shell.parts.Panels[filesRoute] = filesPanel
	h.settle(v)
	h.shell.OpenDrawer(filesRoute)
	h.settle(v)
	if !h.shell.DrawerOpen() {
		t.Fatal("guarded drawer did not open")
	}
	filesPanel.env.Close()
	assertDrawerLeaveGuard(t, h, filesPanel, 1, true)
	h.shell.closePanel()
	assertDrawerLeaveGuard(t, h, filesPanel, 2, true)
	filesPanel.blockLeave = false
	filesPanel.env.Close()
	h.settle(v)
	assertDrawerLeaveGuard(t, h, filesPanel, 3, false)
}

func assertDrawerLeaveGuard(t *testing.T, h *harness, filesPanel *richDrawerPanel, wantLeaves int, wantOpen bool) {
	t.Helper()
	ok := h.shell.DrawerOpen() == wantOpen && len(filesPanel.leaveRoutes) == wantLeaves
	if ok && wantLeaves > 0 {
		ok = filesPanel.leaveRoutes[wantLeaves-1] == (Route{})
	}
	if ok {
		return
	}
	switch wantLeaves {
	case 1:
		t.Fatalf("Env.Close bypassed leave guard: open=%v leaves=%+v, want open after one guard", h.shell.DrawerOpen(), filesPanel.leaveRoutes)
	case 2:
		t.Fatalf("closePanel bypassed leave guard: open=%v leaves=%+v, want open after two guards", h.shell.DrawerOpen(), filesPanel.leaveRoutes)
	case 3:
		t.Fatalf("clean Env.Close did not close: open=%v leaves=%+v, want closed after three guards", h.shell.DrawerOpen(), filesPanel.leaveRoutes)
	default:
		t.Fatalf("leave guard: open=%v leaves=%+v, want open=%v after %d guards", h.shell.DrawerOpen(), filesPanel.leaveRoutes, wantOpen, wantLeaves)
	}
}

type coveredDrawerState struct {
	h                 *harness
	v                 *state.View
	panel             *countingDrawerPanel
	wantWidth         int
	persisted         *int
	hideBounds        image.Rectangle
	layoutsBefore     int
	layoutsAfterCover int
}

func setupCoveredDrawer(t *testing.T) *coveredDrawerState {
	t.Helper()
	h, v := openDrawerHarness(t)
	panel := &countingDrawerPanel{panelPart: panelPart{name: changesRoute}}
	h.shell.parts.Panels[changesRoute] = panel
	h.settle(v)
	h.shell.OpenDrawer(changesRoute)
	h.settle(v)
	if len(panel.opened) != 1 {
		t.Fatalf("initial opens = %d, want 1", len(panel.opened))
	}
	persisted := 0
	h.shell.drawer.onChange = func(w int) { persisted = w }
	s := &coveredDrawerState{h: h, v: v, panel: panel, wantWidth: int(theme.DrawerDefaultWidth) + 60, persisted: &persisted}
	s.dragDivider(float32(h.size.X-int(theme.DrawerDefaultWidth)), float32(h.size.X-int(theme.DrawerDefaultWidth)-60))
	if h.shell.DrawerWidth() != s.wantWidth || persisted != s.wantWidth {
		t.Fatalf("resized width = (%d, persisted %d), want %d", h.shell.DrawerWidth(), persisted, s.wantWidth)
	}
	hideBtn, ok := h.button(drawerHideLabel)
	if !ok {
		t.Fatal("docked Hide button missing before cover")
	}
	s.hideBounds = hideBtn.Desc.Bounds
	h.shell.OpenDrawer(changesRoute)
	h.settle(v)
	if len(panel.opened) != 1 {
		t.Fatalf("identical route selection reinitialized operation: opens = %d, want 1", len(panel.opened))
	}
	s.layoutsBefore = panel.layouts
	return s
}

func (s *coveredDrawerState) dragDivider(from, to float32) {
	h := s.h
	h.router.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(from, 200)})
	h.frame(s.v)
	h.router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(to, 200)})
	h.frame(s.v)
	h.router.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(to, 200)})
	h.frame(s.v)
}

func rectCenter(r image.Rectangle) f32.Point {
	return f32.Pt(float32(r.Min.X+r.Max.X)/2, float32(r.Min.Y+r.Max.Y)/2)
}

func (s *coveredDrawerState) pressPoint(p f32.Point) {
	s.h.router.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: p})
	s.h.frame(s.v)
}

func (s *coveredDrawerState) releasePoint(p f32.Point) {
	s.h.router.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: p})
	s.h.frame(s.v)
}

func (s *coveredDrawerState) requirePalette(t *testing.T, phase string, wantOpen bool) {
	t.Helper()
	if s.h.shell.palette.open != wantOpen {
		t.Fatalf("%s: palette open=%v, want %v", phase, s.h.shell.palette.open, wantOpen)
	}
}

func (s *coveredDrawerState) assertCovered(t *testing.T, phase string) {
	t.Helper()
	s.assertCoveredRetained(t, phase)
	s.assertCoveredHidden(t, phase)
}

func (s *coveredDrawerState) assertCoveredRetained(t *testing.T, phase string) {
	t.Helper()
	if !s.h.shell.DrawerOpen() || s.h.shell.DrawerWidth() != s.wantWidth || *s.persisted != s.wantWidth ||
		s.h.shell.drawer.panel != s.panel || s.panel.layouts != s.layoutsBefore || len(s.panel.opened) != 1 {
		t.Fatalf("%s: covered drawer changed: open=%v width=%d persisted=%d layouts=%d opens=%d, want retained at %d width with no layouts or re-opens",
			phase, s.h.shell.DrawerOpen(), s.h.shell.DrawerWidth(), *s.persisted, s.panel.layouts, len(s.panel.opened), s.wantWidth)
	}
}

func (s *coveredDrawerState) assertCoveredHidden(t *testing.T, phase string) {
	t.Helper()
	if _, exposed := s.h.button(drawerHideLabel); exposed {
		t.Fatalf("%s: covered Hide button still exposed", phase)
	}
	for _, n := range s.h.nodes {
		if n.Desc.Label == drawerLabel {
			t.Fatalf("%s: covered drawer still reserves/painted region %v", phase, n.Desc.Bounds)
		}
	}
}

func (s *coveredDrawerState) assertDockedWidth(t *testing.T, phase string) {
	t.Helper()
	if got := s.h.region(drawerLabel).Dx(); got != s.wantWidth {
		t.Fatalf("%s: docked drawer width = %d, want stored %d", phase, got, s.wantWidth)
	}
}

func (s *coveredDrawerState) coverWithPalette(t *testing.T) {
	t.Helper()
	s.coverWithStaleHidePress(t)
	s.dismissPaletteByFreshClick(t)
	s.coverWithStaleDividerDrag(t)
}

func (s *coveredDrawerState) coverWithStaleHidePress(t *testing.T) {
	t.Helper()
	center := rectCenter(s.hideBounds)
	s.pressPoint(center)
	s.layoutsBefore = s.panel.layouts
	s.h.press(s.v, "K", key.ModShortcut)
	s.h.settle(s.v)
	s.requirePalette(t, "palette cover", true)
	s.assertCovered(t, "stale Hide press under palette")
	s.releasePoint(center)
	s.requirePalette(t, "stale Hide release under palette", true)
	if !s.h.focused(s.h.shell.palette.editor.Tag()) {
		t.Fatal("stale Hide release under palette: palette editor lost focus")
	}
	s.assertCovered(t, "stale Hide release under palette")
	s.h.press(s.v, "D", key.ModShortcut|key.ModShift)
	s.h.settle(s.v)
	s.requirePalette(t, "drawer shortcut under palette", true)
	s.assertCovered(t, "drawer shortcut under palette")
}

func (s *coveredDrawerState) dismissPaletteByFreshClick(t *testing.T) {
	t.Helper()
	s.h.clickAt(image.Rect(10, 10, 20, 20))
	s.h.frame(s.v)
	s.requirePalette(t, "fresh outside click", false)
	if !s.h.shell.DrawerOpen() || s.h.shell.DrawerWidth() != s.wantWidth || *s.persisted != s.wantWidth ||
		s.h.shell.drawer.panel != s.panel || len(s.panel.opened) != 1 {
		t.Fatalf("fresh outside click changed drawer: open=%v width=%d persisted=%d opens=%d, want retained at %d",
			s.h.shell.DrawerOpen(), s.h.shell.DrawerWidth(), *s.persisted, len(s.panel.opened), s.wantWidth)
	}
	s.h.settle(s.v)
}

func (s *coveredDrawerState) coverWithStaleDividerDrag(t *testing.T) {
	t.Helper()
	edgeX := float32(s.h.size.X - s.wantWidth)
	s.pressPoint(f32.Pt(edgeX, 200))
	s.layoutsBefore = s.panel.layouts
	s.h.press(s.v, "K", key.ModShortcut)
	s.h.settle(s.v)
	s.requirePalette(t, "divider cover", true)
	s.h.router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(edgeX-400, 200)})
	s.h.frame(s.v)
	s.releasePoint(f32.Pt(edgeX-400, 200))
	s.requirePalette(t, "stale divider drag under palette", true)
	s.assertCovered(t, "stale divider drag under palette")
}

func (s *coveredDrawerState) crossWhileCovered(t *testing.T) {
	t.Helper()
	s.h.size.X = int(theme.DrawerDockWidth) - 1
	s.h.settle(s.v)
	s.requirePalette(t, "covered crossing below dock width", true)
	s.assertCovered(t, "covered crossing below dock width")
	s.h.press(s.v, "D", key.ModShortcut|key.ModShift)
	s.h.settle(s.v)
	s.requirePalette(t, "drawer shortcut at narrow covered crossing", true)
	s.assertCovered(t, "drawer shortcut at narrow covered crossing")
	s.h.size.X = int(theme.DrawerDockWidth) + 160
	s.h.settle(s.v)
	s.requirePalette(t, "covered crossing back above dock width", true)
	s.assertCovered(t, "covered crossing back above dock width")
}

func (s *coveredDrawerState) uncover(t *testing.T) {
	t.Helper()
	s.h.press(s.v, key.NameEscape, 0)
	s.h.settle(s.v)
	if s.h.shell.palette.open || !s.h.shell.DrawerOpen() || s.h.shell.DrawerWidth() != s.wantWidth ||
		s.h.shell.drawer.panel != s.panel ||
		len(s.panel.opened) != 1 || !s.panel.env.Docked || s.panel.layouts <= s.layoutsBefore {
		t.Fatalf("uncover did not restore docked operation: palette=%v open=%v width=%d tab=%q docked=%v layouts=%d opens=%d",
			s.h.shell.palette.open, s.h.shell.DrawerOpen(), s.h.shell.DrawerWidth(), s.h.shell.DrawerTab(), s.panel.env.Docked, s.panel.layouts, len(s.panel.opened))
	}
	s.assertDockedWidth(t, "uncover")
	s.layoutsAfterCover = s.panel.layouts
}

func (s *coveredDrawerState) assertDividerKeysAfterCover(t *testing.T) {
	t.Helper()
	s.h.focus(s.v, &s.h.shell.drawer.resize)
	if !s.h.focused(&s.h.shell.drawer.resize) {
		t.Fatal("drawer divider lost focus after cover")
	}
	step := int(theme.Space2)
	shift := int(theme.Space8)
	s.h.press(s.v, key.NameLeftArrow, 0)
	s.assertDividerWidth(t, "plain LeftArrow", s.wantWidth+step)
	s.h.press(s.v, key.NameRightArrow, key.ModShift)
	s.assertDividerWidth(t, "shifted RightArrow", s.wantWidth+step-shift)
	s.h.press(s.v, key.NameLeftArrow, key.ModShift)
	s.assertDividerWidth(t, "shifted LeftArrow", s.wantWidth+step)
	s.h.press(s.v, key.NameRightArrow, 0)
	s.assertDividerWidth(t, "plain RightArrow", s.wantWidth)
}

func (s *coveredDrawerState) assertDividerWidth(t *testing.T, phase string, want int) {
	t.Helper()
	if s.h.shell.DrawerWidth() != want || *s.persisted != want {
		t.Fatalf("%s: width=%d persisted=%d, want %d", phase, s.h.shell.DrawerWidth(), *s.persisted, want)
	}
}

func (s *coveredDrawerState) assertLeaveGuardRetained(t *testing.T) {
	t.Helper()
	s.panel.blockLeave = true
	s.panel.env.Close()
	if !s.h.shell.DrawerOpen() || len(s.panel.leaveRoutes) != 1 || s.panel.leaveRoutes[0] != (Route{}) {
		t.Fatalf("leave guard lost across cover: open=%v leaves=%+v, want open after one guard", s.h.shell.DrawerOpen(), s.panel.leaveRoutes)
	}
	s.panel.blockLeave = false
}

func (s *coveredDrawerState) crossUncoveredNarrow(t *testing.T) {
	t.Helper()
	s.h.size.X = int(theme.DrawerDockWidth) - 1
	s.h.settle(s.v)
	if !s.h.shell.drawerModal() || s.panel.env.Docked || s.panel.layouts <= s.layoutsAfterCover || len(s.panel.opened) != 1 || s.h.shell.DrawerWidth() != s.wantWidth {
		t.Fatalf("uncovered narrow crossing: drawerModal=%v docked=%v layouts=%d opens=%d width=%d, want modal panel at stored width",
			s.h.shell.drawerModal(), s.panel.env.Docked, s.panel.layouts, len(s.panel.opened), s.h.shell.DrawerWidth())
	}
}

func (s *coveredDrawerState) crossUncoveredWide(t *testing.T) {
	t.Helper()
	s.h.size.X = int(theme.DrawerDockWidth) + 160
	s.h.settle(s.v)
	if s.h.shell.drawerModal() || s.h.shell.modal() || !s.panel.env.Docked || len(s.panel.opened) != 1 || s.h.shell.DrawerWidth() != s.wantWidth {
		t.Fatalf("uncovered wide crossing: drawerModal=%v modal=%v docked=%v opens=%d width=%d, want docked panel at stored width",
			s.h.shell.drawerModal(), s.h.shell.modal(), s.panel.env.Docked, len(s.panel.opened), s.h.shell.DrawerWidth())
	}
	s.assertDockedWidth(t, "uncovered wide crossing")
}

func (s *coveredDrawerState) assertIdenticalAndClose(t *testing.T) {
	t.Helper()
	s.h.shell.OpenDrawer(changesRoute)
	s.h.settle(s.v)
	if len(s.panel.opened) != 1 {
		t.Fatalf("identical route after redock reinitialized operation: opens = %d, want 1", len(s.panel.opened))
	}
	s.panel.env.Close()
	s.h.settle(s.v)
	if s.h.shell.DrawerOpen() || len(s.panel.leaveRoutes) != 2 {
		t.Fatalf("clean close after crossings: open=%v leaves=%d, want closed after second guard", s.h.shell.DrawerOpen(), len(s.panel.leaveRoutes))
	}
}

func TestInspectionDrawerCoveredByModalIsHiddenAndRetainedAcrossDockThreshold(t *testing.T) {
	s := setupCoveredDrawer(t)
	s.coverWithPalette(t)
	s.crossWhileCovered(t)
	s.uncover(t)
	s.assertDividerKeysAfterCover(t)
	s.assertLeaveGuardRetained(t)
	s.crossUncoveredNarrow(t)
	s.crossUncoveredWide(t)
	s.assertIdenticalAndClose(t)
}
