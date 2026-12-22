//go:build gui

package form_test

import (
	"image"
	"slices"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/text"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type rig struct {
	t      *testing.T
	router *input.Router
	shaper *text.Shaper
	ax     *accesstest.Frame
	nodes  []input.SemanticNode
	now    time.Time
	size   image.Point
	scale  float32
}

func newRig(t *testing.T, size image.Point, scale float32) *rig {
	t.Helper()
	shaper, err := platform.NewShaper()
	if err != nil {
		t.Fatal(err)
	}
	return &rig{
		t: t, router: new(input.Router), shaper: shaper, ax: accesstest.New(),
		now: time.Unix(1_800_000_000, 0), size: size, scale: scale,
	}
}

func (r *rig) env() shell.Env {
	return shell.Env{Theme: theme.Day, Shaper: r.shaper, Still: true}
}

func (r *rig) frame(w layout.Widget) layout.Dimensions {
	r.t.Helper()
	r.now = r.now.Add(16 * time.Millisecond)
	ops := new(op.Ops)
	gtx := layout.Context{
		Ops: ops, Now: r.now, Metric: unit.Metric{PxPerDp: r.scale, PxPerSp: r.scale},
		Constraints: layout.Constraints{Max: r.size}, Source: r.router.Source(),
	}
	gtx = r.ax.Begin(gtx)
	dims := w(gtx)
	r.router.Frame(ops)
	r.ax.End(r.t, gtx)
	r.nodes = r.router.AppendSemantics(nil)
	return dims
}

func (r *rig) semantic(class semantic.ClassOp, label string) (input.SemanticNode, bool) {
	at := slices.IndexFunc(r.nodes, func(n input.SemanticNode) bool {
		return n.Desc.Class == class && n.Desc.Label == label
	})
	if at < 0 {
		return input.SemanticNode{}, false
	}
	return r.nodes[at], true
}

func (r *rig) platformNode(role platform.Role, name string) (platform.SemanticNode, bool) {
	at := slices.IndexFunc(r.ax.Nodes, func(n platform.SemanticNode) bool {
		return n.Role == role && n.Name == name
	})
	if at < 0 {
		return platform.SemanticNode{}, false
	}
	return r.ax.Nodes[at], true
}

func (r *rig) clickAt(at f32.Point, w layout.Widget) {
	r.t.Helper()
	r.router.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at})
	r.frame(w)
	r.router.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: at})
	r.frame(w)
}

func centerPoint(size image.Point) f32.Point {
	return f32.Pt(float32(size.X)/2, float32(size.Y)/2)
}

func centerRect(bounds image.Rectangle) f32.Point {
	return f32.Pt(float32(bounds.Min.X+bounds.Max.X)/2, float32(bounds.Min.Y+bounds.Max.Y)/2)
}

func requireIdleButton(t *testing.T, r *rig, tags []event.Tag, ctl *form.Control) {
	t.Helper()
	if len(tags) != 1 || tags[0] != ctl.Tag() {
		t.Fatalf("idle button registered %v, want its own tag", tags)
	}
	node, ok := r.semantic(semantic.Button, "Save changes")
	if !ok || node.Desc.Disabled {
		t.Fatalf("idle button node = %+v, %t", node.Desc, ok)
	}
}

func requireBusyButtonNode(t *testing.T, r *rig) {
	t.Helper()
	node, ok := r.semantic(semantic.Button, "Save changes")
	if !ok || node.Desc.Label != "Save changes" || node.Desc.Description != "Saving…" || !node.Desc.Disabled {
		t.Fatalf("busy button lost operation name or status: %+v, %t", node.Desc, ok)
	}
	platformNode, found := r.platformNode(platform.RoleButton, "Save changes")
	if !found || platformNode.Description != "Saving…" || !platformNode.Disabled {
		t.Fatalf("busy platform node = %+v, %t", platformNode, found)
	}
}

func TestButtonBusyKeepsOperationNameAndDiscardsPress(t *testing.T) {
	r := newRig(t, image.Pt(600, 400), 1)
	ctl := &form.Control{}
	var tags []event.Tag
	register := func(tag event.Tag) { tags = append(tags, tag) }
	calls := 0
	draw := func(gtx layout.Context) layout.Dimensions {
		tags = tags[:0]
		if ctl.Clicked(gtx) {
			calls++
		}
		return ctl.Button(gtx, register, r.env(), "Save changes", chrome.ButtonSecondary)
	}
	idle := r.frame(draw)
	requireIdleButton(t, r, tags, ctl)
	ctl.Busy = "Saving…"
	r.router.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: centerPoint(idle.Size)})
	busy := r.frame(draw)
	r.router.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: centerPoint(idle.Size)})
	r.frame(draw)
	if calls != 0 {
		t.Fatalf("busy button dispatched %d operations, want 0", calls)
	}
	if busy.Size != idle.Size {
		t.Fatalf("busy button size %v, want idle size %v", busy.Size, idle.Size)
	}
	if len(tags) != 0 {
		t.Fatalf("busy button registered %v for focus, want none", tags)
	}
	requireBusyButtonNode(t, r)
	ctl.Busy = ""
	r.frame(draw)
	r.frame(draw)
	if calls != 0 {
		t.Fatalf("press queued during busy replayed %d operations after re-enable, want 0", calls)
	}
	r.clickAt(centerPoint(idle.Size), draw)
	if calls != 1 {
		t.Fatalf("enabled button dispatched %d operations, want 1", calls)
	}
}
