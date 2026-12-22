//go:build gui

package panel

import (
	"image"
	"image/color"
	"strings"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/record"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestDockWithoutVisibleTargetReleasesFocus(t *testing.T) {
	h := newHarness(t)
	h.docked = true
	h.size = image.Pt(480, 400)
	env := h.env()
	env.Still = true
	var frame Frame
	var action form.Control
	content := Content{Rows: 1, Row: func(gtx layout.Context, _ int) layout.Dimensions {
		return layout.Inset{Top: 40, Bottom: 600}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return action.Button(gtx, frame.Focusable, env, "Apply", chrome.ButtonSecondary)
		})
	}}
	calls := 0
	render := func() {
		ops := new(op.Ops)
		gtx := h.gtx(ops)
		if action.Clicked(gtx) {
			calls++
		}
		frame.Layout(gtx, env, content)
		h.router.Frame(ops)
		h.nodes = h.router.AppendSemantics(nil)
	}
	press := func() {
		h.router.Queue(key.Event{Name: key.NameSpace, State: key.Press}, key.Event{Name: key.NameSpace, State: key.Release})
		render()
	}
	frame.Reset()
	render()
	h.router.Source().Execute(key.FocusCmd{Tag: action.Tag()})
	render()
	press()
	visible := visibleDockAction(h, &action, calls)
	top := int(theme.Space3)
	h.router.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: f32.Pt(160, 180), Scroll: f32.Pt(0, float32(visible.Max.Y-top))})
	render()
	render()
	hidden, ok := h.button("Apply")
	if !ok || hidden.Desc.Bounds.Max.Y != top {
		t.Fatalf("expected Apply to end at the viewport edge y=%d, got %v", top, hidden.Desc.Bounds)
	}
	press()
	if calls != 1 || h.focused(action.Tag()) {
		t.Fatalf("hidden Apply received %d calls, focused=%t", calls, h.focused(action.Tag()))
	}
}

func visibleDockAction(h *harness, action *form.Control, calls int) image.Rectangle {
	h.t.Helper()
	visible, ok := h.button("Apply")
	if !ok || visible.Desc.Bounds.Empty() || !visible.Desc.Bounds.In(image.Rectangle{Max: h.size}) || calls != 1 || !h.focused(action.Tag()) {
		h.t.Fatalf("visible Apply at %v received %d calls, focused=%t", visible.Desc.Bounds, calls, h.focused(action.Tag()))
	}
	return visible.Desc.Bounds
}

const (
	paintedFieldLabel    = "Address"
	paintedRecoveryLabel = "Try again"
)

type paintedRig struct {
	rec      *record.Recorder
	frame    Frame
	field    form.Field
	recovery form.Control
	env      shell.Env
	context  string
	clicks   int
}

func newPaintedRig(t *testing.T, h *harness, context string) *paintedRig {
	t.Helper()
	rec := record.New(t, image.Pt(320, 320), 1, 2)
	rec.Now = h.now
	env := h.env()
	env.Still = true
	rig := &paintedRig{
		rec: rec, env: env, context: context,
		field: form.Field{
			Label:  paintedFieldLabel,
			Policy: textinput.Policy{Lines: textinput.SingleLine, Limit: textinput.Limit{Unit: textinput.Bytes, Max: 64}},
		},
	}
	rig.frame.Reset()
	return rig
}

func (r *paintedRig) content() Content {
	return Content{
		Title:   "Recovery",
		Context: r.context,
		Rows:    2,
		Row: func(gtx layout.Context, i int) layout.Dimensions {
			if i == 0 {
				r.field.Update(gtx, func() {})
				return r.field.Layout(gtx, r.frame.Focusable, r.env)
			}
			return r.recovery.Button(gtx, r.frame.Focusable, r.env, paintedRecoveryLabel, chrome.ButtonSecondary)
		},
	}
}

func (r *paintedRig) render() {
	gtx := r.rec.Begin()
	if r.recovery.Clicked(gtx) {
		r.clicks++
	}
	r.frame.Layout(gtx, r.env, r.content())
	r.rec.End()
}

func (r *paintedRig) settle() {
	for range 4 {
		r.render()
	}
}

func (r *paintedRig) capture(t *testing.T) *image.RGBA {
	t.Helper()
	img, err := r.rec.Capture()
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func (r *paintedRig) paintedMetrics() (offset, width int) {
	return r.rec.Metric.Dp(unit.Dp(theme.FocusOffset)), r.rec.Metric.Dp(unit.Dp(theme.FocusWidth))
}

func paintedNode(nodes []input.SemanticNode, class semantic.ClassOp, label string) (input.SemanticNode, bool) {
	for _, n := range nodes {
		if n.Desc.Class == class && n.Desc.Label == label {
			return n, true
		}
	}
	return input.SemanticNode{}, false
}

func paintedViewport(nodes []input.SemanticNode, bottom int) (image.Rectangle, bool) {
	var viewport image.Rectangle
	for _, n := range nodes {
		if n.Desc.Class == semantic.Editor {
			continue
		}
		if n.Desc.Gestures&input.ScrollGesture == 0 {
			continue
		}
		if n.Desc.Bounds.Min.Y <= 0 {
			continue
		}
		if n.Desc.Bounds.Max.Y > bottom {
			continue
		}
		if !viewport.Empty() && n.Desc.Bounds != viewport {
			return image.Rectangle{}, false
		}
		viewport = n.Desc.Bounds
	}
	return viewport, !viewport.Empty()
}

func paintedLabelInk(img *image.RGBA, box, viewport image.Rectangle, outset int, ink color.NRGBA) image.Rectangle {
	region := image.Rect(box.Min.X, viewport.Min.Y, box.Max.X, box.Min.Y-outset).Intersect(img.Bounds())
	var found image.Rectangle
	for y := region.Min.Y; y < region.Max.Y; y++ {
		for x := region.Min.X; x < region.Max.X; x++ {
			if record.BorderColorMatches(img.RGBAAt(x, y), ink) {
				found = found.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	return found
}

func paintedHasInk(img *image.RGBA, bounds image.Rectangle, ink color.NRGBA) bool {
	region := bounds.Intersect(img.Bounds())
	for y := region.Min.Y; y < region.Max.Y; y++ {
		for x := region.Min.X; x < region.Max.X; x++ {
			if record.BorderColorMatches(img.RGBAAt(x, y), ink) {
				return true
			}
		}
	}
	return false
}

func (r *paintedRig) paintedField(t *testing.T, img *image.RGBA) (image.Rectangle, image.Rectangle, image.Rectangle) {
	t.Helper()
	node, ok := paintedNode(r.rec.Nodes, semantic.Editor, paintedFieldLabel)
	if !ok {
		t.Fatalf("painted field node for %q missing before input", paintedFieldLabel)
	}
	if node.Desc.Disabled {
		t.Fatalf("painted field %q is disabled", paintedFieldLabel)
	}
	closeNode, ok := r.rec.Button("Close")
	if !ok {
		t.Fatalf("panel Close missing from painted frame")
	}
	viewport, ok := paintedViewport(r.rec.Nodes, closeNode.Desc.Bounds.Min.Y)
	if !ok {
		t.Fatalf("no unique ScrollGesture body viewport above Close at %v", node.Desc.Bounds)
	}
	offset, width := r.paintedMetrics()
	ink := paintedLabelInk(img, node.Desc.Bounds, viewport, offset+width, r.env.Theme.Palette().Text)
	return node.Desc.Bounds, viewport, ink
}

func (r *paintedRig) requireSettledField(t *testing.T) {
	t.Helper()
	if r.clicks != 0 {
		t.Fatalf("recovery operated %d times before input", r.clicks)
	}
	if r.field.Text() != "" {
		t.Fatalf("field received input %q before the painted checks", r.field.Text())
	}
	if !r.rec.Router.Source().Focused(r.field.Ensure().Tag()) {
		t.Fatalf("field is not focused before input at 320x320")
	}
	if r.frame.body.Position.First == 0 && r.frame.body.Position.Offset == 0 {
		t.Fatalf("long context did not scroll the real panel body")
	}
}

func (r *paintedRig) checkPaintedRing(t *testing.T, img *image.RGBA, box image.Rectangle) {
	t.Helper()
	ink := r.env.Theme.Palette().Text
	offset, width := r.paintedMetrics()
	cx := (box.Min.X + box.Max.X) / 2
	cy := (box.Min.Y + box.Max.Y) / 2
	check := func(x, y int) {
		if got := img.RGBAAt(x, y); !record.BorderColorMatches(got, ink) {
			t.Fatalf("focus ring pixel (%d,%d) for field %v is %v, want %v", x, y, box, got, ink)
		}
	}
	for y := box.Min.Y - offset - width; y < box.Min.Y-offset; y++ {
		check(cx, y)
	}
	for y := box.Max.Y + offset; y < box.Max.Y+offset+width; y++ {
		check(cx, y)
	}
	for x := box.Min.X - offset - width; x < box.Min.X-offset; x++ {
		check(x, cy)
	}
	for x := box.Max.X + offset; x < box.Max.X+offset+width; x++ {
		check(x, cy)
	}
}

func (r *paintedRig) requireRecovery(t *testing.T, img *image.RGBA, viewport image.Rectangle) {
	t.Helper()
	node, ok := r.rec.Button(paintedRecoveryLabel)
	if !ok || node.Desc.Disabled || node.Desc.Bounds.Empty() || !node.Desc.Bounds.In(viewport) {
		t.Fatalf("recovery %q not whole inside painted body %v: present=%t bounds=%v disabled=%t", paintedRecoveryLabel, viewport, ok, node.Desc.Bounds, node.Desc.Disabled)
	}
	if !paintedHasInk(img, node.Desc.Bounds, r.env.Theme.Palette().Text) {
		t.Fatalf("recovery %q at %v has no painted label ink", paintedRecoveryLabel, node.Desc.Bounds)
	}
}

func (r *paintedRig) requireBeforeInput(t *testing.T, img *image.RGBA) image.Rectangle {
	t.Helper()
	r.requireSettledField(t)
	box, viewport, ink := r.paintedField(t, img)
	offset, width := r.paintedMetrics()
	if ring := box.Inset(-(offset + width)); ring.Empty() || !ring.In(viewport) {
		t.Fatalf("whole focus ring %v for field %v is outside ScrollGesture body %v", ring, box, viewport)
	}
	r.checkPaintedRing(t, img, box)
	r.requireRecovery(t, img, viewport)
	if ink.Empty() {
		t.Fatalf("field label %q has no painted ink above %v within body %v", paintedFieldLabel, box, viewport)
	}
	return ink
}

func paintedReferenceInk(t *testing.T, h *harness) image.Rectangle {
	t.Helper()
	ref := newPaintedRig(t, h, "")
	ref.settle()
	_, _, ink := ref.paintedField(t, ref.capture(t))
	if ink.Empty() {
		t.Fatal("reference field label has no painted ink")
	}
	return ink
}

func (r *paintedRig) paintedBodyViewport(t *testing.T) image.Rectangle {
	t.Helper()
	closeNode, ok := r.rec.Button("Close")
	if !ok {
		t.Fatal("panel Close missing after Tab")
	}
	viewport, ok := paintedViewport(r.rec.Nodes, closeNode.Desc.Bounds.Min.Y)
	if !ok {
		t.Fatal("no unique ScrollGesture body viewport after Tab")
	}
	return viewport
}

func TestPanelPaintsLabelRingAndRecoveryAtMinimumSize(t *testing.T) {
	h := newHarness(t)
	rig := newPaintedRig(t, h, strings.Repeat("Endpoint local connected. ", 20))
	rig.settle()
	ink := rig.requireBeforeInput(t, rig.capture(t))
	refInk := paintedReferenceInk(t, h)
	if ink.Size() != refInk.Size() {
		t.Fatalf("painted label ink %v is clipped against reference ink %v at 320x320", ink, refInk)
	}
	rig.rec.Router.Queue(key.Event{Name: key.NameTab, State: key.Press}, key.Event{Name: key.NameTab, State: key.Release})
	rig.settle()
	if !rig.rec.Router.Source().Focused(rig.recovery.Tag()) {
		t.Fatal("Tab from the painted field did not focus recovery before input")
	}
	rig.requireRecovery(t, rig.capture(t), rig.paintedBodyViewport(t))
	rig.rec.Router.Queue(key.Event{Name: key.NameSpace, State: key.Press}, key.Event{Name: key.NameSpace, State: key.Release})
	rig.render()
	rig.render()
	if rig.clicks != 1 {
		t.Fatalf("Space on focused recovery operated %d times, want 1", rig.clicks)
	}
	rig.render()
	if rig.clicks != 1 {
		t.Fatalf("recovery replayed to %d operations, want 1", rig.clicks)
	}
	if rig.field.Text() != "" {
		t.Fatalf("recovery keyboard activation took field input %q", rig.field.Text())
	}
}
