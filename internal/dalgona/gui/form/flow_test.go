//go:build gui

package form_test

import (
	"image"
	"slices"
	"testing"

	"gioui.org/io/event"
	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func radioNodes(r *rig) []platform.SemanticNode {
	nodes := make([]platform.SemanticNode, 0, 4)
	for _, n := range r.ax.Nodes {
		if n.Role == platform.RoleRadioButton {
			nodes = append(nodes, n)
		}
	}
	return nodes
}

func requireSegmentsInOrder(t *testing.T, stage string, nodes []platform.SemanticNode, labels []string) {
	t.Helper()
	for i, n := range nodes {
		if n.Name != labels[i] {
			t.Fatalf("%s node %d is %q, want %q in order", stage, i, n.Name, labels[i])
		}
	}
}

func requireWideSegments(t *testing.T, nodes []platform.SemanticNode, labels []string) {
	t.Helper()
	requireSegmentsInOrder(t, "wide", nodes, labels)
	for i, n := range nodes {
		if n.Bounds.Min.Y != nodes[0].Bounds.Min.Y {
			t.Fatalf("wide segments split across rows at node %d: %+v", i, n.Bounds)
		}
	}
	if !nodes[1].Checked {
		t.Fatalf("selected segment lost its checked state: %+v", nodes[1])
	}
}

func requireNarrowSegments(t *testing.T, nodes []platform.SemanticNode, labels []string) {
	t.Helper()
	requireSegmentsInOrder(t, "narrow", nodes, labels)
	rows := map[int]bool{}
	outset := int(theme.FocusOffset+theme.FocusWidth) * 2
	for i, n := range nodes {
		rows[n.Bounds.Min.Y] = true
		if n.Bounds.Min.X < outset || n.Bounds.Min.Y < outset || n.Bounds.Max.X > 640-outset || n.Bounds.Max.Y > 640 {
			t.Fatalf("narrow node %d bounds %+v escape the 640px allocation or the focus-ring clearance", i, n.Bounds)
		}
	}
	if len(rows) < 2 {
		t.Fatalf("segments at 320dp wide stayed on one row: rows %v", rows)
	}
}

func requireSegmentsFit(t *testing.T, wide, narrow layout.Dimensions) {
	t.Helper()
	if narrow.Size.X > 640 || narrow.Size.Y > 640 || wide.Size.X > 1600 {
		t.Fatalf("segments dims wide=%v narrow=%v exceed their allocations", wide.Size, narrow.Size)
	}
}

func TestSegmentsWrapAt320KeepsOrderAndFocusRingClearance(t *testing.T) {
	r := newRig(t, image.Pt(1600, 640), 2)
	labels := []string{"Low", "Medium", "High", "Maximum quality"}
	controls := make([]form.Control, len(labels))
	options := make([]form.Option, len(labels))
	for i, label := range labels {
		options[i] = form.Option{Label: label, Selected: i == 1}
	}
	register := func(event.Tag) {}
	draw := func(gtx layout.Context) layout.Dimensions {
		return form.Segments(gtx, register, r.env(), controls, options)
	}
	wide := r.frame(draw)
	wideNodes := radioNodes(r)
	if len(wideNodes) != len(labels) {
		t.Fatalf("wide segments produced %d radio nodes, want %d", len(wideNodes), len(labels))
	}
	requireWideSegments(t, wideNodes, labels)
	r.size = image.Pt(640, 640)
	_ = r.frame(draw)
	narrow := r.frame(draw)
	nodes := radioNodes(r)
	if len(nodes) != len(labels) {
		t.Fatalf("narrow segments produced %d radio nodes, want %d", len(nodes), len(labels))
	}
	requireNarrowSegments(t, nodes, labels)
	requireSegmentsFit(t, wide, narrow)
}

func TestFlowWrapsButtonsPreservingOrder(t *testing.T) {
	r := newRig(t, image.Pt(800, 200), 1)
	first, second := &form.Control{}, &form.Control{}
	register := func(event.Tag) {}
	draw := func(gtx layout.Context) layout.Dimensions {
		return form.Flow(gtx, theme.Space3,
			func(gtx layout.Context) layout.Dimensions {
				return first.Button(gtx, register, r.env(), "Apply", chrome.ButtonSecondary)
			},
			func(gtx layout.Context) layout.Dimensions {
				return second.Button(gtx, register, r.env(), "Retry", chrome.ButtonSecondary)
			},
		)
	}
	wide := r.frame(draw)
	r.size = image.Pt(140, 200)
	_ = r.frame(draw)
	narrow := r.frame(draw)
	if narrow.Size.Y <= wide.Size.Y {
		t.Fatalf("flow at 140px did not wrap: wide %v narrow %v", wide.Size, narrow.Size)
	}
	if narrow.Size.X > 140 || wide.Size.X > 800 {
		t.Fatalf("flow dims wide=%v narrow=%v exceed their allocations", wide.Size, narrow.Size)
	}
	names := make([]string, 0, 2)
	for _, n := range r.ax.Nodes {
		if n.Role == platform.RoleButton {
			names = append(names, n.Name)
		}
	}
	want := []string{"Apply", "Retry"}
	if !slices.Equal(names, want) {
		t.Fatalf("flow button order %v, want %v", names, want)
	}
}
