//go:build gui

package management

import (
	"context"
	"encoding/json/jsontext"
	"image"
	"strings"
	"testing"
	"unicode/utf8"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

func Cases() []cases.Case {
	all := renameCases()
	all = append(all, archiveCases()...)
	all = append(all, archivedCases()...)
	all = append(all, endpointCases()...)
	all = append(all, runnerCases()...)
	return append(all, serverCases()...)
}

type panel struct {
	component int
	route     string
	title     string
}

func (p panel) at(state, step, marker string, setup func(*guitest.Fixture) error, drive func(*testing.T, *guitest.Rig)) cases.Case {
	return cases.Case{
		Component: p.component, Route: p.route, State: state, Step: step,
		Scene: guitest.Scene{Panel: p.route, Label: p.title, Setup: setup},
		Exercise: func(t *testing.T, r *guitest.Rig) {
			size := r.Size
			must(t, r.Wait(p.title))
			if drive != nil {
				drive(t, r)
			}
			must(t, r.Wait(p.title))
			bounds := show(t, r, marker)
			dialog := r.Access.Find(t, p.title, platform.RoleDialog)
			if dialog.Bounds != (image.Rectangle{Max: size}) {
				t.Fatalf("%s dialog bounds %v in %v", p.route, dialog.Bounds, size)
			}
			t.Attr("management-marker-bounds", bounds.String())
		},
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func body(t *testing.T, r *guitest.Rig) input.SemanticNode {
	t.Helper()
	bottom := r.Access.Find(t, "Close", platform.RoleButton).Bounds.Min.Y
	for _, n := range r.Nodes {
		b := n.Desc.Bounds
		if n.ParentID == r.Nodes[0].ID && n.Desc.Gestures&input.ScrollGesture != 0 && b.Min.Y > 0 && b.Max.Y <= bottom && !b.Empty() && b.In(image.Rectangle{Max: r.Size}) {
			return n
		}
	}
	t.Fatalf("missing panel scroll area at %v", r.Size)
	return input.SemanticNode{}
}

func wheel(t *testing.T, r *guitest.Rig, area image.Rectangle, delta int) {
	t.Helper()
	at := area.Min.Add(image.Pt(area.Dx()/4, area.Dy()/2))
	must(t, r.Input(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: f32.Pt(float32(at.X), float32(at.Y)), Scroll: f32.Pt(0, float32(delta))}))
	must(t, r.Advance(0))
}

func scan(t *testing.T, r *guitest.Rig, visit func(input.SemanticNode) bool) bool {
	t.Helper()
	must(t, r.Advance(0))
	area := body(t, r).Desc.Bounds
	wheel(t, r, area, -160*area.Dy())
	var previous input.SemanticDesc
	step := 0
	for range 160 {
		panel := body(t, r)
		if visit(panel) {
			return true
		}
		if len(panel.Children) == 0 {
			return false
		}
		first := panel.Children[0].Desc
		if first == previous && step == 1 {
			return false
		}
		step = max(1, panel.Desc.Bounds.Dy()*3/4)
		if first == previous {
			step = 1
		}
		previous = first
		wheel(t, r, panel.Desc.Bounds, step)
	}
	t.Fatal("panel did not reach the end")
	return false
}

func has(t *testing.T, r *guitest.Rig, label string) bool {
	t.Helper()
	return r.HasLabel(label) || scan(t, r, func(input.SemanticNode) bool { return r.HasLabel(label) })
}

func match(nodes []input.SemanticNode, label string, area image.Rectangle) image.Rectangle {
	for _, n := range nodes {
		if strings.Contains(n.Desc.Label, label) && n.Desc.Bounds.Overlaps(area) {
			return n.Desc.Bounds
		}
		if b := match(n.Children, label, area); !b.Empty() {
			return b
		}
	}
	return image.Rectangle{}
}

func reachManagementLabel(t *testing.T, r *guitest.Rig, label string, find func(input.SemanticNode) bool) {
	t.Helper()
	if find(body(t, r)) || scan(t, r, find) {
		return
	}
	settleSearch(t, r, label)
	if !find(body(t, r)) && !scan(t, r, find) {
		t.Fatalf("cannot reach %q in %v", label, body(t, r).Desc.Bounds)
	}
}

func settleSearch(t *testing.T, r *guitest.Rig, label string) {
	t.Helper()
	area := body(t, r).Desc.Bounds
	wheel(t, r, area, -160*area.Dy())
	must(t, r.Until("management response or requested control", func() bool {
		return r.HasLabel(label) || !loadingVisible(t, r)
	}))
}

func loadingVisible(t *testing.T, r *guitest.Rig) bool {
	t.Helper()
	var walk func(nodes []input.SemanticNode) bool
	walk = func(nodes []input.SemanticNode) bool {
		for _, n := range nodes {
			if strings.HasPrefix(n.Desc.Label, "Loading ") && !n.Desc.Bounds.Empty() {
				return true
			}
			if walk(n.Children) {
				return true
			}
		}
		return false
	}
	return walk(body(t, r).Children)
}

func managementFooterButton(r *guitest.Rig, label string, panel image.Rectangle) image.Rectangle {
	for _, n := range r.Access.Nodes {
		if n.Role == platform.RoleButton && n.Name == label && n.Bounds.Min.Y >= panel.Max.Y && !n.Bounds.Empty() && n.Bounds.In(image.Rectangle{Max: r.Size}) {
			return n.Bounds
		}
	}
	return image.Rectangle{}
}

func show(t *testing.T, r *guitest.Rig, labels ...string) image.Rectangle {
	t.Helper()
	var bounds image.Rectangle
	for _, label := range labels {
		reachManagementLabel(t, r, label, func(panel input.SemanticNode) bool {
			return !landedBounds(r, label, panel).Empty()
		})
		must(t, r.Wait(label))
		bounds = settleLanding(t, r, label)
	}
	return bounds
}

func landedBounds(r *guitest.Rig, label string, panel input.SemanticNode) image.Rectangle {
	area := panel.Desc.Bounds
	if b := managementFooterButton(r, label, area); !b.Empty() {
		return b
	}
	return match(panel.Children, label, area)
}

func settleLanding(t *testing.T, r *guitest.Rig, label string) image.Rectangle {
	t.Helper()
	for range 6 {
		panel := body(t, r)
		area := panel.Desc.Bounds
		if b := managementFooterButton(r, label, area); !b.Empty() {
			return b
		}
		b := match(panel.Children, label, area)
		if b.Empty() {
			reachManagementLabel(t, r, label, func(panel input.SemanticNode) bool {
				return !landedBounds(r, label, panel).Empty()
			})
			must(t, r.Wait(label))
			continue
		}
		if b.Min.Y != area.Min.Y {
			wheel(t, r, area, b.Min.Y-area.Min.Y)
		}
		must(t, r.Wait(label))
		panel = body(t, r)
		area = panel.Desc.Bounds
		if nb := landedBounds(r, label, panel); nb == b && (b.In(area) || b.Min.Y == area.Min.Y) {
			return b
		}
	}
	t.Fatalf("%q never settled in the viewport", label)
	return image.Rectangle{}
}

func control(t *testing.T, r *guitest.Rig, label string, role platform.Role) platform.SemanticNode {
	t.Helper()
	visible := func(panel input.SemanticNode) bool {
		for _, n := range r.Access.Nodes {
			if n.Name == label && n.Role == role && !n.Bounds.Empty() && n.Bounds.In(image.Rectangle{Max: r.Size}) && (n.Bounds.In(panel.Desc.Bounds) || n.Bounds.Min.Y >= panel.Desc.Bounds.Max.Y) {
				return true
			}
		}
		return false
	}
	reachManagementLabel(t, r, label, visible)
	return r.Access.Find(t, label, role)
}

func click(t *testing.T, r *guitest.Rig, label string) {
	t.Helper()
	press(t, r, button(t, r, label))
}

func press(t *testing.T, r *guitest.Rig, n platform.SemanticNode) {
	t.Helper()
	if n.Disabled {
		t.Fatalf("disabled %q", n.Name)
	}
	b := n.Bounds
	at := f32.Pt(float32(b.Min.X+b.Max.X)/2, float32(b.Min.Y+b.Max.Y)/2)
	must(t, r.Input(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at}, pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: at}))
}

func button(t *testing.T, r *guitest.Rig, label string) platform.SemanticNode {
	t.Helper()
	return control(t, r, label, platform.RoleButton)
}

func edit(t *testing.T, r *guitest.Rig, label, value string) {
	t.Helper()
	show(t, r, label)
	n := control(t, r, label, platform.RoleTextField)
	press(t, r, n)
	must(t, r.Input(key.EditEvent{Range: key.Range{End: utf8.RuneCountInString(n.Value)}, Text: value}))
	must(t, r.Advance(0))
	if got := control(t, r, label, platform.RoleTextField).Value; got != value {
		t.Fatalf("%s = %q, want %q", label, got, value)
	}
}

func offline(t *testing.T, r *guitest.Rig) {
	must(t, r.Fixture.Disconnect(guitest.EndpointID))
	must(t, r.Until("local endpoint offline", func() bool {
		for _, ep := range r.View.Endpoints() {
			if ep.ID == guitest.EndpointID {
				return ep.Phase == client.PhaseOffline && !ep.Live
			}
		}
		return false
	}))
}

func without(feature string) func(*guitest.Fixture) error {
	return func(f *guitest.Fixture) error {
		delete(f.Capabilities.Features, feature)
		return nil
	}
}

func pending(ctx context.Context, _ jsontext.Value) (any, error) {
	<-ctx.Done()
	return nil, rpc.NativeKind(rpc.ErrorCancelled)
}

func unavailable(context.Context, jsontext.Value) (any, error) {
	return nil, rpc.NativeKind(rpc.ErrorUnavailable)
}
