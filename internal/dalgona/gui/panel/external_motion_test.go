//go:build gui

package panel

import (
	"image"
	"image/color"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/record"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

var extScrimRect = image.Rect(0, 0, 280, 72)

const extDrawerWidth = 900

type extFocusPart struct {
	label  string
	height int
	tag    widget.Clickable
}

func (p *extFocusPart) Layout(gtx layout.Context, _ shell.Env) layout.Dimensions {
	return p.tag.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		semantic.LabelOp(p.label).Add(gtx.Ops)
		return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, p.height)}
	})
}

func (p *extFocusPart) FocusTag() event.Tag { return &p.tag }

type extRequestPart struct{}

func (extRequestPart) Layout(layout.Context, shell.Env) layout.Dimensions {
	return layout.Dimensions{}
}

func (extRequestPart) Showing() bool { return false }

func (extRequestPart) FocusReleased() bool { return false }

type extRig struct {
	t     *testing.T
	rec   *record.Recorder
	ax    *accesstest.Frame
	sh    *shell.Shell
	view  *state.View
	still bool
	woke  bool
	wake  time.Time
}

func buildExtRig(t *testing.T, still bool) *extRig {
	t.Helper()
	return buildExtRigAt(t, still, image.Pt(1280, 1600))
}

func buildExtRigAt(t *testing.T, still bool, size image.Point) *extRig {
	t.Helper()
	r := &extRig{
		t: t, rec: record.New(t, size, 1, 1),
		ax: accesstest.New(), still: still,
	}
	r.rec.Now = time.Unix(1_800_000_000, 0)
	ep := endpointOf(local, "local", client.PhaseConnected)
	snap := state.Snapshot{
		Endpoints: []state.EndpointView{ep},
		Lanes:     map[client.EndpointID]state.LaneView{local: {Loaded: true}},
	}
	tv := idleThread(threadA, "Ext thread")
	tv.Turns = []state.TurnView{
		{ID: "turn-1", Items: []state.ItemView{{
			Key:     state.ItemKey{Turn: "turn-1", Item: "item-1"},
			Header:  rpc.ItemHeader{ID: "item-1", Type: rpc.KindFileChange},
			Changes: []rpc.FileChange{{Path: "drawer.go", Kind: rpc.KindUpdate, Diff: samplePatchA, Additions: 2, Deletions: 1}},
		}}},
	}
	snap.Threads = []*state.ThreadView{tv}
	snap.Lanes[local] = state.LaneView{Loaded: true, Rows: []state.ThreadSummary{tv.Thread}}
	r.view = snap.View()
	panels := New(nil, &fakeDialogs{})
	parts := shell.Parts{
		Transcript: &extFocusPart{label: "ext transcript", height: 200},
		Composer:   &extFocusPart{label: "ext composer", height: 80},
		Request:    extRequestPart{},
		Panels: map[string]shell.Panel{
			"preset":   panels,
			"settings": panels,
			"changes":  NewChanges(),
		},
	}
	r.sh = shell.New(shell.Config{
		Shaper: shaper(t), Window: window, SidebarWidth: int(theme.RailDefault), Parts: parts,
		Submit:   func(state.Intent) {},
		Announce: func(platform.Announcement) {},
	})
	return r
}

func newMovingExtRig(t *testing.T) *extRig {
	t.Helper()
	return buildExtRig(t, false)
}

func newStillExtRig(t *testing.T) *extRig {
	t.Helper()
	return buildExtRig(t, true)
}

func newDrawerExtRig(t *testing.T) *extRig {
	t.Helper()
	r := buildExtRigAt(t, false, image.Pt(extDrawerWidth, 1600))
	r.settle()
	r.clickLabel("Ext thread", platform.RoleButton)
	r.settle()
	return r
}

func (r *extRig) frame() {
	r.t.Helper()
	gtx := r.rec.Begin()
	gtx = r.ax.Begin(gtx)
	r.sh.Layout(gtx, shell.Frame{Theme: theme.Day, View: r.view, Still: r.still})
	r.rec.End()
	r.ax.End(r.t, gtx)
	r.wake, r.woke = r.rec.Router.WakeupTime()
}

func (r *extRig) settle() {
	r.t.Helper()
	r.frame()
	r.frame()
}

func (r *extRig) render() *image.RGBA {
	r.t.Helper()
	r.frame()
	img, err := r.rec.Capture()
	if err != nil {
		r.t.Fatal(err)
	}
	return img
}

func (r *extRig) node(name string, role platform.Role) (platform.SemanticNode, bool) {
	for _, n := range r.ax.Nodes {
		if n.Name == name && n.Role == role && !n.Bounds.Empty() {
			return n, true
		}
	}
	return platform.SemanticNode{}, false
}

func (r *extRig) clickBounds(b image.Rectangle) {
	r.t.Helper()
	at := f32.Pt(float32(b.Min.X+b.Max.X)/2, float32(b.Min.Y+b.Max.Y)/2)
	r.rec.Router.Queue(
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at},
	)
	r.frame()
}

func (r *extRig) clickLabel(name string, role platform.Role) {
	r.t.Helper()
	n, ok := r.node(name, role)
	if !ok {
		r.t.Fatalf("no node %q role %d among %d nodes", name, role, len(r.ax.Nodes))
	}
	r.clickBounds(n.Bounds)
}

func (r *extRig) pressKey(name key.Name, mods key.Modifiers) {
	r.t.Helper()
	r.rec.Router.Queue(
		key.Event{Name: name, Modifiers: mods, State: key.Press},
		key.Event{Name: name, Modifiers: mods, State: key.Release},
	)
	r.frame()
}

func (r *extRig) pressAt(x, y int) {
	r.t.Helper()
	r.rec.Router.Queue(pointer.Event{
		Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary,
		Position: f32.Pt(float32(x), float32(y)),
	})
}

func (r *extRig) releaseAt(x, y int) {
	r.t.Helper()
	r.rec.Router.Queue(pointer.Event{
		Kind: pointer.Release, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary,
		Position: f32.Pt(float32(x), float32(y)),
	})
}

func (r *extRig) openPresetByPointer() {
	r.t.Helper()
	r.clickLabel("Menu", platform.RoleButton)
	r.clickLabel("Preset", platform.RoleMenuItem)
}

func (r *extRig) requireQuiescent(label string) {
	r.t.Helper()
	for i := range 4 {
		r.frame()
		if r.woke {
			r.t.Fatalf("%s frame %d requested a wakeup at %v, want quiet idle", label, i, r.wake)
		}
	}
}

func extCardPixel(c color.RGBA, canvas, surface color.NRGBA) bool {
	if c.A != 255 {
		return false
	}
	if int(c.R) > int(canvas.R)+1 || int(c.G) > int(canvas.G)+1 || int(c.B) > int(canvas.B)+1 {
		return false
	}
	if int(c.R) < int(surface.R)-3 || int(c.G) < int(surface.G)-3 || int(c.B) < int(surface.B)-3 {
		return false
	}
	diff := int(canvas.R) - int(c.R) + int(canvas.G) - int(c.G) + int(canvas.B) - int(c.B)
	return diff >= 8
}

func extCardSpan(img *image.RGBA) (int, int, bool) {
	bounds := img.Bounds()
	canvas := theme.Day.Palette().Canvas
	surface := theme.Day.Palette().Surface
	y := bounds.Min.Y + bounds.Dy()/2
	centre := (bounds.Min.X + bounds.Max.X) / 2
	left, right, run := -1, -1, -1
	found := false
	flush := func(end int) {
		if run < 0 || end-run < 6 {
			return
		}
		left = centre - end
		right = centre + end - 1
		found = true
	}
	for d := 0; ; d++ {
		lx := centre - 1 - d
		rx := centre + d
		if lx < bounds.Min.X || rx >= bounds.Max.X {
			flush(d)
			break
		}
		if extCardPixel(img.RGBAAt(lx, y), canvas, surface) && extCardPixel(img.RGBAAt(rx, y), canvas, surface) {
			if run < 0 {
				run = d
			}
			continue
		}
		flush(d)
		run = -1
	}
	return left, right, found
}

func requireExtSpan(t *testing.T, img *image.RGBA, label string) (int, int) {
	t.Helper()
	left, right, ok := extCardSpan(img)
	if !ok {
		t.Fatalf("%s painted no card edge on the centre row", label)
	}
	return left, right
}

func requireExtWidth(t *testing.T, img *image.RGBA, lo int, hi int, label string) (int, int) {
	t.Helper()
	left, right := requireExtSpan(t, img, label)
	if width := right - left + 1; width < lo || width > hi {
		t.Fatalf("%s card width = %d, want width in [%d..%d]", label, width, lo, hi)
	}
	return left, right
}

func requireExtScrimProgress(t *testing.T, closed, onset, mid, settled *image.RGBA) {
	t.Helper()
	onsetDiff := extMeanDiff(closed, onset, extScrimRect)
	if onsetDiff > 2 {
		t.Fatalf("onset scrim diff over header = %f, want <= 2", onsetDiff)
	}
	midDiff := extMeanDiff(closed, mid, extScrimRect)
	if midDiff <= 0.75 {
		t.Fatalf("mid scrim diff over header = %f, want progress over the header", midDiff)
	}
	settledDiff := extMeanDiff(closed, settled, extScrimRect)
	if settledDiff <= midDiff {
		t.Fatalf("settled scrim diff = %f, want above mid scrim diff %f", settledDiff, midDiff)
	}
}

func requirePresetReleased(t *testing.T, nodes []platform.SemanticNode) {
	t.Helper()
	for _, n := range nodes {
		if n.Name == "Preset" && n.Role == platform.RoleDialog {
			t.Fatal("dismissed preset retained dialog semantics during exit paint")
		}
		if n.Name == "Close" && n.Role == platform.RoleButton {
			t.Fatal("dismissed preset retained Close semantics during exit paint")
		}
	}
}

func requireDrawerReleased(t *testing.T, nodes []platform.SemanticNode) {
	t.Helper()
	for _, n := range nodes {
		if n.Name == "Changes" && n.Role == platform.RoleDialog {
			t.Fatal("dismissed drawer retained dialog semantics during exit paint")
		}
		if n.Name == "Close" && n.Role == platform.RoleButton {
			t.Fatal("dismissed drawer retained Close semantics during exit paint")
		}
	}
}

func requirePaletteGone(t *testing.T, nodes []platform.SemanticNode) {
	t.Helper()
	for _, n := range nodes {
		if n.Name == "Command palette" && n.Role == platform.RoleDialog {
			t.Fatal("command palette retained dialog semantics after activation")
		}
	}
}

func requireUniqueSettingsDialog(t *testing.T, nodes []platform.SemanticNode) {
	t.Helper()
	dialogs := 0
	for _, n := range nodes {
		if n.Name == "Settings" && n.Role == platform.RoleDialog {
			dialogs++
		}
	}
	if dialogs != 1 {
		t.Fatalf("settings dialog count = %d, want one external owner", dialogs)
	}
}

func extMeanDiff(a, b *image.RGBA, rect image.Rectangle) float64 {
	rect = rect.Intersect(a.Bounds()).Intersect(b.Bounds())
	if rect.Empty() {
		return 0
	}
	total := 0
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		for x := rect.Min.X; x < rect.Max.X; x++ {
			pa, pb := a.RGBAAt(x, y), b.RGBAAt(x, y)
			total += absDiff(int(pa.R), int(pb.R)) + absDiff(int(pa.G), int(pb.G)) + absDiff(int(pa.B), int(pb.B))
		}
	}
	return float64(total) / float64(3*rect.Dx()*rect.Dy())
}

func absDiff(a, b int) int {
	if a < b {
		return b - a
	}
	return a - b
}

func TestShellPointerOpenedPresetPanelEntersThroughShellFrame(t *testing.T) {
	r := newMovingExtRig(t)
	r.settle()
	closed := r.render()
	r.openPresetByPointer()
	onset := r.render()
	if _, _, ok := extCardSpan(onset); ok {
		t.Fatal("pointer entry painted the shell card on the onset frame, want progress zero")
	}
	if !r.woke {
		t.Fatal("pointer entry onset requested no next animation frame")
	}
	r.rec.Now = r.rec.Now.Add(30 * time.Millisecond)
	mid := r.render()
	midLeft, midRight := requireExtSpan(t, mid, "mid entry")
	r.rec.Now = r.rec.Now.Add(theme.MotionEnter)
	settled := r.render()
	setLeft, setRight := requireExtWidth(
		t,
		settled,
		int(theme.ModalMaxWidth)-2,
		int(theme.ModalMaxWidth),
		"settled entry",
	)
	setWidth, midWidth := setRight-setLeft+1, midRight-midLeft+1
	if midWidth > setWidth-6 {
		t.Fatalf("mid entry card width = %d, want scale inset from settled %d", midWidth, setWidth)
	}
	if midLeft <= setLeft || midRight >= setRight {
		t.Fatalf("mid entry edges %d..%d did not move inward from settled %d..%d", midLeft, midRight, setLeft, setRight)
	}
	requireExtScrimProgress(t, closed, onset, mid, settled)
	r.settle()
	r.requireQuiescent("settled pointer opened preset")
}

func TestShellKeyboardOpenedSettingsPanelPaintsAtFullSizeImmediately(t *testing.T) {
	r := newMovingExtRig(t)
	r.settle()
	r.pressKey(",", key.ModShortcut)
	first := r.render()
	left, right := requireExtWidth(
		t,
		first,
		int(theme.StatusCompactWidth)-2,
		int(theme.StatusCompactWidth),
		"keyboard entry first frame",
	)
	r.rec.Now = r.rec.Now.Add(30 * time.Millisecond)
	later := r.render()
	laterLeft, laterRight := requireExtSpan(t, later, "keyboard entry later frame")
	if laterLeft != left || laterRight != right {
		t.Fatalf("keyboard entry edges moved from %d..%d to %d..%d, want immediate settle", left, right, laterLeft, laterRight)
	}
	r.settle()
	r.requireQuiescent("keyboard opened settings")
}

func TestShellPointerScrimDismissalReleasesSemanticsBeforeExitPaintEnds(t *testing.T) {
	r := newMovingExtRig(t)
	r.settle()
	closed := r.render()
	r.openPresetByPointer()
	r.rec.Now = r.rec.Now.Add(theme.MotionEnter)
	r.settle()
	setLeft, setRight := requireExtSpan(t, r.render(), "settled preset before dismissal")
	setWidth := setRight - setLeft + 1
	r.pressAt(12, 12)
	r.frame()
	r.releaseAt(12, 12)
	r.frame()
	exitFirst := r.render()
	requirePresetReleased(t, r.ax.Nodes)
	exitLeft, exitRight := requireExtSpan(t, exitFirst, "first exit frame")
	if width := exitRight - exitLeft + 1; width < setWidth-40 {
		t.Fatalf("first exit frame card width = %d, want inert paint near settled %d", width, setWidth)
	}
	r.rec.Now = r.rec.Now.Add(30 * time.Millisecond)
	exitMid := r.render()
	midLeft, midRight := requireExtSpan(t, exitMid, "mid exit frame")
	if width := midRight - midLeft + 1; width > setWidth-6 {
		t.Fatalf("mid exit card width = %d, want scaled down from settled %d", width, setWidth)
	}
	if diff := extMeanDiff(closed, exitMid, extScrimRect); diff <= 0.5 {
		t.Fatalf("mid exit scrim diff = %f, want inert scrim paint still present", diff)
	}
	r.rec.Now = r.rec.Now.Add(theme.MotionQuick)
	gone := r.render()
	if _, _, ok := extCardSpan(gone); ok {
		t.Fatal("exit paint retained a card edge after MotionQuick from the displayed value")
	}
	r.settle()
	r.requireQuiescent("settled pointer scrim dismissal")
	r.clickLabel("Menu", platform.RoleButton)
	if _, ok := r.node("Model", platform.RoleMenuItem); !ok {
		t.Fatal("Menu did not open after scrim dismissal released the modal")
	}
}

func TestShellReducedMotionPointerOpenedPresetPanelPaintsAtFullSize(t *testing.T) {
	r := newStillExtRig(t)
	r.settle()
	r.openPresetByPointer()
	first := r.render()
	left, right := requireExtWidth(
		t,
		first,
		int(theme.ModalMaxWidth)-2,
		int(theme.ModalMaxWidth),
		"reduced motion first frame",
	)
	r.rec.Now = r.rec.Now.Add(30 * time.Millisecond)
	later := r.render()
	laterLeft, laterRight := requireExtSpan(t, later, "reduced motion later frame")
	if laterLeft != left || laterRight != right {
		t.Fatalf("reduced motion edges moved from %d..%d to %d..%d, want no entry animation", left, right, laterLeft, laterRight)
	}
	r.settle()
	r.requireQuiescent("reduced motion preset")
}

func requireUniqueDrawerDialog(t *testing.T, nodes []platform.SemanticNode) {
	t.Helper()
	dialogs := 0
	for _, n := range nodes {
		if n.Name == "Changes" && n.Role == platform.RoleDialog {
			dialogs++
		}
	}
	if dialogs != 1 {
		t.Fatalf("drawer modal dialog count = %d, want one external owner", dialogs)
	}
}

func openSettledDrawerModal(t *testing.T) (*extRig, *image.RGBA, int) {
	t.Helper()
	r := newDrawerExtRig(t)
	r.settle()
	closed := r.render()
	r.clickLabel("Inspect", platform.RoleButton)
	r.rec.Now = r.rec.Now.Add(30 * time.Millisecond)
	r.render()
	r.rec.Now = r.rec.Now.Add(theme.MotionEnter)
	want := extDrawerWidth - 2*int(theme.Space8)
	setLeft, setRight := requireExtWidth(t, r.render(), want-48, want, "settled drawer modal")
	requireUniqueDrawerDialog(t, r.ax.Nodes)
	r.settle()
	r.requireQuiescent("settled pointer opened drawer")
	return r, closed, setRight - setLeft + 1
}

func TestShellPointerOpenedDrawerChangesModalEntersThroughShellFrame(t *testing.T) {
	r := newDrawerExtRig(t)
	r.settle()
	closed := r.render()
	r.clickLabel("Inspect", platform.RoleButton)
	onset := r.render()
	if _, _, ok := extCardSpan(onset); ok {
		t.Fatal("pointer entry painted the drawer card on the onset frame, want progress zero")
	}
	if !r.woke {
		t.Fatal("pointer entry onset requested no next animation frame")
	}
	requireUniqueDrawerDialog(t, r.ax.Nodes)
	r.rec.Now = r.rec.Now.Add(30 * time.Millisecond)
	mid := r.render()
	midLeft, midRight := requireExtSpan(t, mid, "mid drawer entry")
	r.rec.Now = r.rec.Now.Add(theme.MotionEnter)
	want := extDrawerWidth - 2*int(theme.Space8)
	settled := r.render()
	setLeft, setRight := requireExtWidth(t, settled, want-48, want, "settled drawer modal")
	setWidth, midWidth := setRight-setLeft+1, midRight-midLeft+1
	if midWidth > setWidth-6 {
		t.Fatalf("mid entry card width = %d, want scale inset from settled %d", midWidth, setWidth)
	}
	if midLeft <= setLeft || midRight >= setRight {
		t.Fatalf("mid entry edges %d..%d did not move inward from settled %d..%d", midLeft, midRight, setLeft, setRight)
	}
	requireExtScrimProgress(t, closed, onset, mid, settled)
	r.settle()
	r.requireQuiescent("settled pointer opened drawer")
}

func TestShellPointerOpenedDrawerChangesModalExitsInertlyThroughShellFrame(t *testing.T) {
	r, closed, setWidth := openSettledDrawerModal(t)
	r.pressAt(12, 12)
	r.frame()
	r.releaseAt(12, 12)
	r.frame()
	exitFirst := r.render()
	requireDrawerReleased(t, r.ax.Nodes)
	exitLeft, exitRight := requireExtSpan(t, exitFirst, "first drawer exit frame")
	if width := exitRight - exitLeft + 1; width < setWidth-40 {
		t.Fatalf("first exit frame card width = %d, want inert paint near settled %d", width, setWidth)
	}
	r.rec.Now = r.rec.Now.Add(30 * time.Millisecond)
	exitMid := r.render()
	midExitLeft, midExitRight := requireExtSpan(t, exitMid, "mid drawer exit frame")
	if width := midExitRight - midExitLeft + 1; width > setWidth-6 {
		t.Fatalf("mid exit card width = %d, want scaled down from settled %d", width, setWidth)
	}
	if diff := extMeanDiff(closed, exitMid, extScrimRect); diff <= 0.5 {
		t.Fatalf("mid exit scrim diff = %f, want inert scrim paint still present", diff)
	}
	r.rec.Now = r.rec.Now.Add(theme.MotionQuick)
	gone := r.render()
	if _, _, ok := extCardSpan(gone); ok {
		t.Fatal("exit paint retained a card edge after MotionQuick from the displayed value")
	}
	r.settle()
	r.requireQuiescent("settled pointer dismissed drawer")
	r.clickLabel("Inspect", platform.RoleButton)
	r.rec.Now = r.rec.Now.Add(theme.MotionEnter)
	r.settle()
	if _, ok := r.node("Changes", platform.RoleDialog); !ok {
		t.Fatal("Inspect did not reopen the drawer modal after exit paint released the scrim owner")
	}
}

func TestShellPointerPaletteSettingsPanelEntersThroughShellFrame(t *testing.T) {
	r := newMovingExtRig(t)
	r.settle()
	closed := r.render()
	r.sh.OpenPalette("Settings")
	r.settle()
	if _, ok := r.node("Command palette", platform.RoleDialog); !ok {
		t.Fatal("command palette dialog not present before activation")
	}
	r.clickLabel("Settings", platform.RoleMenuItem)
	onset := r.render()
	if _, _, ok := extCardSpan(onset); ok {
		t.Fatal("palette entry painted the shell card on the onset frame, want progress zero")
	}
	if !r.woke {
		t.Fatal("palette entry onset requested no next animation frame")
	}
	requirePaletteGone(t, r.ax.Nodes)
	requireUniqueSettingsDialog(t, r.ax.Nodes)
	r.rec.Now = r.rec.Now.Add(30 * time.Millisecond)
	mid := r.render()
	midLeft, midRight := requireExtSpan(t, mid, "mid palette entry")
	r.rec.Now = r.rec.Now.Add(theme.MotionEnter)
	settled := r.render()
	setLeft, setRight := requireExtWidth(
		t,
		settled,
		int(theme.StatusCompactWidth)-2,
		int(theme.StatusCompactWidth),
		"settled palette entry",
	)
	setWidth, midWidth := setRight-setLeft+1, midRight-midLeft+1
	if midWidth > setWidth-6 {
		t.Fatalf("mid entry card width = %d, want scale inset from settled %d", midWidth, setWidth)
	}
	if midLeft <= setLeft || midRight >= setRight {
		t.Fatalf("mid entry edges %d..%d did not move inward from settled %d..%d", midLeft, midRight, setLeft, setRight)
	}
	requireExtScrimProgress(t, closed, onset, mid, settled)
	if _, ok := r.node("Settings", platform.RoleDialog); !ok {
		t.Fatal("settled Settings dialog not present")
	}
	requirePaletteGone(t, r.ax.Nodes)
	r.settle()
	r.requireQuiescent("settled palette opened settings")
}

func TestShellPointerPaletteDrawerChangesModalEntersThroughShellFrame(t *testing.T) {
	r := newDrawerExtRig(t)
	r.settle()
	closed := r.render()
	r.sh.OpenPalette("Toggle inspection drawer")
	r.settle()
	if _, ok := r.node("Command palette", platform.RoleDialog); !ok {
		t.Fatal("command palette dialog not present before activation")
	}
	r.clickLabel("Toggle inspection drawer", platform.RoleMenuItem)
	onset := r.render()
	if _, _, ok := extCardSpan(onset); ok {
		t.Fatal("pointer entry painted the drawer card on the onset frame, want progress zero")
	}
	if !r.woke {
		t.Fatal("pointer entry onset requested no next animation frame")
	}
	requireUniqueDrawerDialog(t, r.ax.Nodes)
	requirePaletteGone(t, r.ax.Nodes)
	r.rec.Now = r.rec.Now.Add(30 * time.Millisecond)
	mid := r.render()
	midLeft, midRight := requireExtSpan(t, mid, "mid drawer entry")
	r.rec.Now = r.rec.Now.Add(theme.MotionEnter)
	want := extDrawerWidth - 2*int(theme.Space8)
	settled := r.render()
	setLeft, setRight := requireExtWidth(t, settled, want-48, want, "settled drawer modal")
	setWidth, midWidth := setRight-setLeft+1, midRight-midLeft+1
	if midWidth > setWidth-6 {
		t.Fatalf("mid entry card width = %d, want scale inset from settled %d", midWidth, setWidth)
	}
	if midLeft <= setLeft || midRight >= setRight {
		t.Fatalf("mid entry edges %d..%d did not move inward from settled %d..%d", midLeft, midRight, setLeft, setRight)
	}
	requireExtScrimProgress(t, closed, onset, mid, settled)
	requireUniqueDrawerDialog(t, r.ax.Nodes)
	requirePaletteGone(t, r.ax.Nodes)
	r.settle()
	r.requireQuiescent("settled palette opened drawer")
}
