//go:build gui

package panel

import (
	"fmt"
	"image"
	"strings"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"

	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type panelRig struct {
	frame    *Frame
	env      shell.Env
	content  Content
	controls []form.Control
	clicks   int
}

func (r *panelRig) render(h *harness) {
	ops := new(op.Ops)
	gtx := h.gtx(ops)
	for i := range r.controls {
		if r.controls[i].Clicked(gtx) {
			r.clicks++
		}
	}
	r.frame.Layout(gtx, r.env, r.content)
	h.router.Frame(ops)
	h.nodes = h.router.AppendSemantics(nil)
}

func (r *panelRig) press(h *harness, name key.Name, mods key.Modifiers) {
	h.router.Queue(key.Event{Name: name, Modifiers: mods, State: key.Press}, key.Event{Name: name, Modifiers: mods, State: key.Release})
	r.render(h)
	r.render(h)
}

func (r *panelRig) tabUntilFocused(t *testing.T, h *harness, target event.Tag, mods key.Modifiers, want wholeBounds) bool {
	t.Helper()
	for step := 0; step < 80 && !h.focused(target); step++ {
		r.press(h, key.NameTab, mods)
		checkFocusedRowWhole(t, h, r.controls, want)
	}
	return h.focused(target)
}

func rowContent(frame *Frame, controls []form.Control, env shell.Env) Content {
	return Content{
		Title: "Rows",
		Rows:  len(controls) / 2,
		Row: func(gtx layout.Context, i int) layout.Dimensions {
			return layout.Flex{Axis: layout.Horizontal}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return controls[2*i].Button(gtx, frame.Focusable, env, fmt.Sprintf("Row %02d A", i), chrome.ButtonSecondary)
				}),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return layout.Inset{Left: dpUnit(theme.Space2)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						return controls[2*i+1].Button(gtx, frame.Focusable, env, fmt.Sprintf("Row %02d B", i), chrome.ButtonSecondary)
					})
				}),
			)
		},
	}
}

func focusedRow(h *harness, controls []form.Control) int {
	for i := range controls {
		if h.focused(controls[i].Tag()) {
			return i
		}
	}
	return -1
}

type wholeBounds struct{ height, minY, maxY int }

func checkFocusedRowWhole(t *testing.T, h *harness, controls []form.Control, want wholeBounds) {
	t.Helper()
	at := focusedRow(h, controls)
	if at < 0 {
		t.Fatalf("focus left the rows: labels %q", h.labels())
	}
	suffix := "A"
	if at%2 == 1 {
		suffix = "B"
	}
	node, ok := h.button(fmt.Sprintf("Row %02d %s", at/2, suffix))
	if !ok || !node.Desc.Bounds.In(image.Rectangle{Max: h.size}) || node.Desc.Bounds.Dy() != want.height ||
		node.Desc.Bounds.Min.Y < want.minY || node.Desc.Bounds.Max.Y > want.maxY {
		t.Fatalf("focused row %d is clipped: present=%v bounds=%v want height %d within y %d..%d",
			at, ok, node.Desc.Bounds, want.height, want.minY, want.maxY)
	}
}

func viewportWholeBounds(t *testing.T, h *harness) wholeBounds {
	t.Helper()
	first, ok := h.button("Row 00 A")
	if !ok {
		t.Fatalf("first row missing: %q", h.labels())
	}
	title, ok := h.nodeLabel("Rows")
	if !ok {
		t.Fatalf("title missing: %q", h.labels())
	}
	closeNode, ok := h.button("Close")
	if !ok {
		t.Fatal("Close missing")
	}
	return wholeBounds{height: first.Desc.Bounds.Dy(), minY: title.Desc.Bounds.Max.Y, maxY: closeNode.Desc.Bounds.Min.Y}
}

func TestTabReachesRowsBeyondTheViewportAndBack(t *testing.T) {
	h := newHarness(t)
	h.size = image.Pt(320, 320)
	var frame Frame
	controls := make([]form.Control, 60)
	rig := panelRig{frame: &frame, env: h.env(), controls: controls}
	rig.content = rowContent(&frame, controls, rig.env)
	frame.Reset()
	rig.render(h)
	rig.render(h)
	if !h.focused(controls[0].Tag()) {
		t.Fatal("opening did not focus the first row")
	}
	want := viewportWholeBounds(t, h)
	checkFocusedRowWhole(t, h, controls, want)
	last := controls[len(controls)-1].Tag()
	if !rig.tabUntilFocused(t, h, last, 0, want) {
		t.Fatalf("Tab never reached the last row, focused row %d", focusedRow(h, controls))
	}
	if !rig.tabUntilFocused(t, h, controls[0].Tag(), key.ModShift, want) {
		t.Fatalf("Shift+Tab never returned to the first row, focused row %d", focusedRow(h, controls))
	}
	if rig.clicks != 0 {
		t.Fatalf("traversal activated rows %d times", rig.clicks)
	}
}

func TestModalRestoreDoesNotStealFocusFromAnotherControl(t *testing.T) {
	h := newHarness(t)
	h.size = image.Pt(320, 320)
	var frame Frame
	var outside form.Control
	env := h.env()
	controls := make([]form.Control, 10)
	content := rowContent(&frame, controls, env)
	render := func() {
		ops := new(op.Ops)
		gtx := h.gtx(ops)
		outside.Button(gtx, func(event.Tag) {}, env, "Outside", chrome.ButtonSecondary)
		for i := range controls {
			if controls[i].Clicked(gtx) {
				t.Fatalf("row %d activated without a press", i)
			}
		}
		frame.Layout(gtx, env, content)
		h.router.Frame(ops)
		h.nodes = h.router.AppendSemantics(nil)
	}
	frame.Reset()
	render()
	render()
	if !h.focused(controls[0].Tag()) {
		t.Fatal("opening did not focus the first row")
	}
	h.router.Source().Execute(key.FocusCmd{Tag: outside.Tag()})
	render()
	if !h.focused(outside.Tag()) {
		t.Fatal("outside control did not take focus")
	}
	h.router.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: f32.Pt(160, 160), Scroll: f32.Pt(0, 400)})
	render()
	render()
	if !h.focused(outside.Tag()) || focusedRow(h, controls) >= 0 {
		t.Fatalf("restore stole focus from the outside control: outside=%t row=%d",
			h.focused(outside.Tag()), focusedRow(h, controls))
	}
}

func tallSettingsHeights(t *testing.T, h *harness) (titleHeight, rowHeight int) {
	t.Helper()
	title, ok := h.nodeLabel("Settings")
	if !ok {
		t.Fatalf("tall title missing: %q", h.labels())
	}
	row, ok := h.button("Choice 0")
	if !ok {
		t.Fatalf("tall first row missing: %q", h.labels())
	}
	return title.Desc.Bounds.Dy(), row.Desc.Bounds.Dy()
}

func checkTitleFooterAtMinimumSize(t *testing.T, h *harness, titleHeight int) image.Rectangle {
	t.Helper()
	bounds := image.Rectangle{Max: h.size}
	title, ok := h.nodeLabel("Settings")
	if !ok || title.Desc.Bounds.Dy() != titleHeight || !title.Desc.Bounds.In(bounds) {
		t.Fatalf("title split or clipped at minimum size: present=%v bounds=%v want height %d",
			ok, title.Desc.Bounds, titleHeight)
	}
	footer, ok := h.button("Save")
	if !ok || !footer.Desc.Bounds.In(bounds) {
		t.Fatalf("Save missing or clipped at minimum size: present=%v bounds=%v", ok, footer.Desc.Bounds)
	}
	if _, present := h.button("Close"); !present {
		t.Fatal("Close missing at minimum size")
	}
	return footer.Desc.Bounds
}

func checkFirstSettingsRowAtMinimumSize(t *testing.T, h *harness, rowHeight int, footer image.Rectangle) {
	t.Helper()
	row, ok := h.button("Choice 0")
	if !ok || row.Desc.Bounds.Dy() != rowHeight || !row.Desc.Bounds.In(image.Rectangle{Max: h.size}) ||
		row.Desc.Bounds.Max.Y > footer.Min.Y {
		t.Fatalf("first row not whole at minimum size: present=%v bounds=%v want height %d above footer %v",
			ok, row.Desc.Bounds, rowHeight, footer)
	}
}

func checkSettingsContextAtMinimumSize(t *testing.T, h *harness, longContext string) {
	t.Helper()
	if _, present := h.nodeLabel(longContext); !present {
		t.Fatalf("context association lost at minimum size: %q", h.labels())
	}
}

func TestSettingsTitleAndFirstRowStayWholeAtMinimumSize(t *testing.T) {
	h := newHarness(t)
	h.textScale = 2
	h.size = image.Pt(1280, 800)
	env := h.env()
	var frame Frame
	var save form.Control
	rows := make([]form.Control, 8)
	longContext := strings.Repeat("Endpoint: local connected. ", 10)
	rig := panelRig{frame: &frame, env: env, controls: rows}
	rig.content = Content{
		Title:   "Settings",
		Context: longContext,
		Rows:    len(rows),
		Row: func(gtx layout.Context, i int) layout.Dimensions {
			return rows[i].Button(gtx, frame.Focusable, env, fmt.Sprintf("Choice %d", i), chrome.ButtonSecondary)
		},
		Actions: []layout.Widget{func(gtx layout.Context) layout.Dimensions {
			return save.Button(gtx, frame.Focusable, env, "Save", chrome.ButtonPoint)
		}},
		Dismiss: "Close",
	}
	frame.Reset()
	rig.render(h)
	rig.render(h)
	titleHeight, rowHeight := tallSettingsHeights(t, h)
	h.size = image.Pt(320, 280)
	frame.Reset()
	rig.render(h)
	rig.render(h)
	rig.render(h)
	footer := checkTitleFooterAtMinimumSize(t, h, titleHeight)
	checkFirstSettingsRowAtMinimumSize(t, h, rowHeight, footer)
	checkSettingsContextAtMinimumSize(t, h, longContext)
}

func rowsViewport(t *testing.T, h *harness) image.Rectangle {
	t.Helper()
	closeNode, ok := h.button("Close")
	if !ok {
		t.Fatalf("Close missing: %q", h.labels())
	}
	return panelScrollViewport(t, h, closeNode.Desc.Bounds.Min.Y)
}

func wheelBody(t *testing.T, h *harness, rig *panelRig, delta float32) {
	t.Helper()
	body := rowsViewport(t, h)
	position := body.Min.Add(body.Size().Div(2))
	h.router.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: f32.Pt(float32(position.X), float32(position.Y)), Scroll: f32.Pt(0, delta)})
	rig.render(h)
	rig.render(h)
}

func (r *panelRig) resizeRows(h *harness, height int) {
	h.size.Y = height
	for range 3 {
		r.render(h)
	}
}

func rowOffset(t *testing.T, h *harness, anchor string) int {
	t.Helper()
	row, ok := h.button(anchor)
	view := rowsViewport(t, h)
	if !ok || row.Desc.Bounds.Empty() || !row.Desc.Bounds.In(view) {
		t.Fatalf("anchor %q at %v not in body %v: %q", anchor, row.Desc.Bounds, view, h.labels())
	}
	return row.Desc.Bounds.Min.Y - view.Min.Y
}

func pinnedContext(t *testing.T, h *harness, label string) image.Rectangle {
	t.Helper()
	title, named := h.nodeLabel("Rows")
	context, shown := h.nodeLabel(label)
	view := rowsViewport(t, h)
	b := context.Desc.Bounds
	if !named || !shown || b.Empty() || b.Min.Y < title.Desc.Bounds.Max.Y || b.Max.Y > view.Min.Y {
		t.Fatalf("context %v not pinned between title %v and body %v", b, title.Desc.Bounds, view)
	}
	return b
}

func checkTitleEscAndClose(t *testing.T, h *harness) {
	t.Helper()
	if _, ok := h.nodeLabel("Esc"); !ok {
		t.Fatalf("Esc missing from title bar: %q", h.labels())
	}
	if _, ok := h.button("Close"); !ok {
		t.Fatalf("Close missing from title bar: %q", h.labels())
	}
}

func insideFirstRow(pos layout.Position) bool {
	return pos.First == 0 && pos.Offset > 0
}

func atFirstRowTop(pos layout.Position) bool {
	return pos.First == 0 && pos.Offset == 0
}

func checkContextAtBodyTop(t *testing.T, h *harness, rig *panelRig) {
	t.Helper()
	wheelBody(t, h, rig, -4096)
	context, ok := h.nodeLabel(rig.content.Context)
	body := rowsViewport(t, h)
	if !ok || !context.Desc.Bounds.Overlaps(body) || context.Desc.Bounds.Min.Y < body.Min.Y {
		t.Fatalf("context %v missing from body top %v", context.Desc.Bounds, body)
	}
	wheelBody(t, h, rig, float32(context.Desc.Bounds.Dy())/2)
	if !insideFirstRow(rig.frame.body.Position) {
		t.Fatalf("wheel did not scroll into the context: %+v", rig.frame.body.Position)
	}
	if moved, ok := h.nodeLabel(rig.content.Context); ok && moved.Desc.Bounds.Min.Y >= context.Desc.Bounds.Min.Y {
		t.Fatalf("context remained fixed at %v after scrolling", moved.Desc.Bounds)
	}
	rig.resizeRows(h, 640)
	if !atFirstRowTop(rig.frame.body.Position) {
		t.Fatalf("resize did not return to the first row: %+v", rig.frame.body.Position)
	}
	pinnedContext(t, h, rig.content.Context)
}

func checkRowMovesWithBody(t *testing.T, h *harness, rig *panelRig, height int) {
	t.Helper()
	first, ok := h.button("Row 00 A")
	second, next := h.button("Row 01 A")
	if !ok || !next {
		t.Fatalf("first two rows missing: %q", h.labels())
	}
	pitch := second.Desc.Bounds.Min.Y - first.Desc.Bounds.Min.Y
	wheelBody(t, h, rig, float32(pitch)+float32(first.Desc.Bounds.Dy())/2)
	if rig.frame.body.Position.Offset <= 10 {
		t.Fatalf("wheel did not scroll into the rows: %+v", rig.frame.body.Position)
	}
	anchor := fmt.Sprintf("Row %02d A", rig.frame.body.Position.First+1)
	want := rowOffset(t, h, anchor)
	pinnedContext(t, h, rig.content.Context)
	rig.resizeRows(h, height)
	checkTitleEscAndClose(t, h)
	if _, ok := h.nodeLabel(rig.content.Context); ok {
		t.Fatalf("context still pinned after shrinking to %v", h.size)
	}
	if got := rowOffset(t, h, anchor); got != want {
		t.Fatalf("%q moved after shrinking: body offset %d, want %d", anchor, got, want)
	}
	rig.resizeRows(h, 640)
	checkTitleEscAndClose(t, h)
	if got := rowOffset(t, h, anchor); got != want {
		t.Fatalf("%q moved after expanding: body offset %d, want %d", anchor, got, want)
	}
}

func TestContextResizeKeepsScrolledRowInPlace(t *testing.T) {
	for _, height := range []int{320, 280} {
		t.Run(fmt.Sprintf("320x%d", height), func(t *testing.T) {
			h := newHarness(t)
			h.size = image.Pt(320, 640)
			rig := panelRig{frame: new(Frame), env: h.env(), controls: make([]form.Control, 60)}
			rig.env.Still = true
			rig.content = rowContent(rig.frame, rig.controls, rig.env)
			rig.content.Context = strings.Repeat("Endpoint: local connected. ", 12)
			rig.frame.Reset()
			rig.resizeRows(h, 640)
			before := pinnedContext(t, h, rig.content.Context)
			checkRowMovesWithBody(t, h, &rig, height)
			if after := pinnedContext(t, h, rig.content.Context); after != before {
				t.Fatalf("the pinned context moved from %v to %v", before, after)
			}
			rig.resizeRows(h, height)
			checkContextAtBodyTop(t, h, &rig)
		})
	}
}

func TestResizeRetainsFocusedRowWhenShrunkOutOfLayout(t *testing.T) {
	h := newHarness(t)
	h.size = image.Pt(320, 1600)
	rig := panelRig{frame: new(Frame), env: h.env(), controls: make([]form.Control, 60)}
	rig.env.Still = true
	rig.content = rowContent(rig.frame, rig.controls, rig.env)
	rig.frame.Reset()
	rig.render(h)
	rig.render(h)
	if !h.focused(rig.controls[0].Tag()) {
		t.Fatal("opening did not focus the first row")
	}
	want := viewportWholeBounds(t, h)
	height := want.height
	if !rig.tabUntilFocused(t, h, rig.controls[40].Tag(), 0, want) {
		t.Fatalf("Tab never reached Row 20 A, focused row %d", focusedRow(h, rig.controls))
	}
	rig.resizeRows(h, 320)
	if got := focusedRow(h, rig.controls); got != 40 {
		t.Fatalf("shrinking lost Row 20 A focus: focused row %d, want 40, labels %q", got, h.labels())
	}
	title, ok := h.nodeLabel("Rows")
	if !ok {
		t.Fatalf("title missing after shrinking: %q", h.labels())
	}
	closeNode, ok := h.button("Close")
	if !ok {
		t.Fatal("Close missing after shrinking")
	}
	checkFocusedRowWhole(t, h, rig.controls, wholeBounds{
		height: height,
		minY:   title.Desc.Bounds.Max.Y,
		maxY:   closeNode.Desc.Bounds.Min.Y,
	})
}

func rowPitch(t *testing.T, h *harness) int {
	t.Helper()
	first, ok := h.button("Row 00 A")
	if !ok {
		t.Fatalf("Row 00 A missing: %q", h.labels())
	}
	second, ok := h.button("Row 01 A")
	if !ok {
		t.Fatalf("Row 01 A missing: %q", h.labels())
	}
	return second.Desc.Bounds.Min.Y - first.Desc.Bounds.Min.Y
}

func TestFocusedWheelScrollSurvivesOnePixelShrink(t *testing.T) {
	h := newHarness(t)
	h.size = image.Pt(320, 640)
	rig := panelRig{frame: new(Frame), env: h.env(), controls: make([]form.Control, 60)}
	rig.env.Still = true
	rig.content = rowContent(rig.frame, rig.controls, rig.env)
	rig.frame.Reset()
	rig.render(h)
	rig.render(h)
	if !h.focused(rig.controls[0].Tag()) {
		t.Fatal("opening did not focus Row 00 A")
	}
	pitch := rowPitch(t, h)
	body := rowsViewport(t, h)
	position := body.Min.Add(body.Size().Div(2))
	h.router.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: f32.Pt(float32(position.X), float32(position.Y)), Scroll: f32.Pt(0, 20)})
	h.size.Y = 639
	rig.render(h)
	rig.render(h)
	if pos := rig.frame.body.Position; pos.First != 0 || pos.Offset != 20 {
		t.Fatalf("wheel offset after one-pixel shrink: body position %+v, want First 0 Offset 20", pos)
	}
	secondAfter, ok := h.button("Row 01 A")
	if !ok {
		t.Fatalf("Row 01 A missing after one-pixel shrink: %q", h.labels())
	}
	if view := rowsViewport(t, h); secondAfter.Desc.Bounds.Min.Y != view.Min.Y+pitch-20 {
		t.Fatalf("Row 01 A at y %d after one-pixel shrink, want %d (pitch %d, body top %d)", secondAfter.Desc.Bounds.Min.Y, view.Min.Y+pitch-20, pitch, view.Min.Y)
	}
	if !h.focused(rig.controls[2].Tag()) || h.focused(rig.controls[0].Tag()) {
		t.Fatalf("focus after wheel shrink: controls[2] focused=%t, controls[0] focused=%t, focused row %d",
			h.focused(rig.controls[2].Tag()), h.focused(rig.controls[0].Tag()), focusedRow(h, rig.controls))
	}
}
