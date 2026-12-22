//go:build gui

package manage

import (
	"image"
	"strings"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"

	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestFilesKeepsTypingInFilterWhenLabelScrollsAway(t *testing.T) {
	for _, mode := range []string{"modal", "docked"} {
		t.Run(mode, func(t *testing.T) {
			r, p := scrollableFiles(t)
			render := func() { r.frame(p) }
			if mode == "docked" {
				render = func() { renderDocked(r, p) }
			}
			checkVisibleFilterInput(t, r, p, render)
		})
	}
}

func scrollableFiles(t *testing.T) (*rig, *Files) {
	t.Helper()
	r, p, server := filesRig(t)
	server.replace("a.txt", "r2", strings.Repeat("tall file\n", 200))
	r.click(p, "File a.txt")
	r.settle(p, &p.work)
	r.now = r.now.Add(theme.MotionEnter)
	return r, p
}

func scrollFiles(r *rig, render func(), at image.Point, distance int) {
	r.router.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: f32.Pt(float32(at.X), float32(at.Y)), Scroll: f32.Pt(0, float32(distance))})
	render()
	render()
}

func checkVisibleFilterInput(t *testing.T, r *rig, p *Files, render func()) {
	t.Helper()
	render()
	path, ok := r.find(p.displayPath(""))
	if !ok {
		t.Fatal("missing first row of the file browser")
	}
	const label = "Filter names"
	field, ok := r.find(label)
	if !ok {
		t.Fatal("missing filter label")
	}
	box := r.editor(label).Desc.Bounds
	r.press(box)
	render()
	render()
	top := path.Desc.Bounds.Min.Y
	distance := (field.Desc.Bounds.Min.Y+box.Min.Y)/2 - top
	at := box.Min.Add(box.Size().Div(2))
	scrollFiles(r, render, at, distance)
	moved, ok := r.find(label)
	editor := r.editor(label).Desc.Bounds
	if !ok || moved.Desc.Bounds.Min.Y >= top || editor.Min.Y < top || editor.Size() != box.Size() {
		t.Fatalf("expected partially scrolled label and visible editor at y=%d, got %v and %v", top, moved.Desc.Bounds, editor)
	}
	r.router.Queue(key.EditEvent{Text: "txt"})
	render()
	if p.filter.Text() != "txt" || p.newName.Text() != "" {
		t.Fatalf("typing after scroll: Filter names=%q, New name=%q", p.filter.Text(), p.newName.Text())
	}
	checkHiddenFilter(t, r, p, render, top)
}

func checkHiddenFilter(t *testing.T, r *rig, p *Files, render func(), top int) {
	t.Helper()
	render()
	box := r.editor("Filter names").Desc.Bounds
	at := box.Min.Add(box.Size().Div(2))
	scrollFiles(r, render, at, box.Max.Y-top)
	row, ok := r.find("Filter names")
	hidden := r.editor("Filter names").Desc.Bounds
	if !ok || row.Desc.Bounds.Max.Y <= top || hidden.Max.Y != top {
		t.Fatalf("expected visible padding only at y=%d, got field %v editor %v", top, row.Desc.Bounds, hidden)
	}
	if r.focused(p.filter.Ensure().Tag()) {
		t.Fatalf("expected hidden filter editor to lose focus, but it is still focused")
	}
	r.router.Queue(key.EditEvent{Text: "x"})
	render()
	if p.filter.Text() != "txt" {
		t.Fatalf("expected hidden filter to ignore typing, got Filter names=%q", p.filter.Text())
	}
}

func TestFilesReleasesEditorBelowFooter(t *testing.T) {
	r, p := scrollableFiles(t)
	render := func() { renderDocked(r, p) }
	render()
	first, ok := r.find(p.displayPath(""))
	if !ok {
		t.Fatal("missing first row of the file browser")
	}
	top := first.Desc.Bounds.Min.Y
	bottom := r.button("Refresh").Desc.Bounds.Min.Y - int(theme.BorderWidth+2*theme.Space3)
	const label = "Save as path"
	viewport := image.Rect(first.Desc.Bounds.Min.X, top, first.Desc.Bounds.Max.X, bottom)
	box := revealDockedEditor(r, render, label, viewport)
	r.press(box)
	render()
	render()
	r.router.Queue(key.EditEvent{Text: "keep"})
	render()
	if p.doc.saveAsPath.Text() != "keep" || !r.focused(p.doc.saveAsPath.Ensure().Tag()) {
		t.Fatalf("expected typing to reach visible Save as path editor, got %q focused=%v", p.doc.saveAsPath.Text(), r.focused(p.doc.saveAsPath.Ensure().Tag()))
	}
	box = r.editor(label).Desc.Bounds
	scrollFiles(r, render, viewport.Min.Add(viewport.Size().Div(2)), box.Min.Y-bottom)
	checkEditorBelowFooter(t, r, label, viewport)
	r.router.Queue(key.EditEvent{Text: "x"})
	render()
	if p.doc.saveAsPath.Text() != "keep" || r.focused(p.doc.saveAsPath.Ensure().Tag()) {
		t.Fatalf("expected hidden Save as path editor to ignore typing, got %q focused=%v", p.doc.saveAsPath.Text(), r.focused(p.doc.saveAsPath.Ensure().Tag()))
	}
}

func checkEditorBelowFooter(t *testing.T, r *rig, label string, viewport image.Rectangle) {
	t.Helper()
	top, bottom := viewport.Min.Y, viewport.Max.Y
	field, ok := r.find(label)
	hidden := r.editor(label).Desc.Bounds
	above := r.editor("Find in file").Desc.Bounds
	if !ok || field.Desc.Bounds.Min.Y >= bottom || hidden.Min.Y != bottom || above.Min.Y < top || above.Max.Y > field.Desc.Bounds.Min.Y {
		t.Fatalf("expected Save as path editor below footer at viewport top=%d bottom=%d, got field %v hidden %v above %v", top, bottom, field.Desc.Bounds, hidden, above)
	}
}

func revealDockedEditor(r *rig, render func(), label string, viewport image.Rectangle) image.Rectangle {
	r.t.Helper()
	mid := viewport.Min.Add(viewport.Size().Div(2))
	for range 32 {
		if _, ok := r.find(label); ok {
			box := r.editor(label).Desc.Bounds
			if !box.Empty() && box.Min.Y >= viewport.Min.Y && box.Max.Y <= viewport.Max.Y {
				return box
			}
		}
		scrollFiles(r, render, mid, viewport.Dy()/2)
	}
	r.t.Fatalf("could not scroll %q fully into %v", label, viewport)
	return image.Rectangle{}
}
