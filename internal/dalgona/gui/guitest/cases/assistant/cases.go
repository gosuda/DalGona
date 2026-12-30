//go:build gui

package assistant

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"image"
	"strings"
	"sync/atomic"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

type panel struct {
	component    int
	route, title string
}

var (
	advisor = panel{33, "advisor", "Advisor"}
	review  = panel{34, "review", "Review changes"}
	mail    = panel{52, "mail", "Mail"}
	agents  = panel{43, "agents", "Agents"}
	flow    = panel{10, "flow", "Callers"}
	blame   = panel{10, "blame", "Agent blame"}
	btw     = panel{10, "btw", "Side question"}
	undo    = panel{21, "undo-files", "Undo files"}
	handoff = panel{21, "handoff", "Handoff"}
	copyOut = panel{10, "copy", "Copy output"}
)

func Cases() []cases.Case {
	var out []cases.Case
	for _, p := range []panel{advisor, review, mail, agents, flow, blame, btw, undo, handoff, copyOut} {
		out = append(out, cases.Case{
			Component: p.component, Route: p.route, State: "no-thread", Step: "open",
			Scene: guitest.Scene{Empty: true, Panel: p.route, Label: "No open thread"},
			Exercise: func(t *testing.T, r *guitest.Rig) {
				dialog := r.Access.Find(t, p.title, platform.RoleDialog)
				for _, n := range r.Access.Nodes {
					if n.Parent == dialog.ID && n.Role == platform.RoleButton && n.Name != "Close" {
						t.Fatalf("thread action without a thread: %+v", n)
					}
				}
				button(t, r, "Close", enabled)
			},
		})
	}
	for _, p := range []panel{undo, handoff} {
		out = append(out, cases.Case{
			Component: p.component, Route: p.route, State: "running-turn", Step: "refused",
			Exercise: func(t *testing.T, r *guitest.Rig) {
				thread := r.Shell.Open()
				must(t, r.Fixture.Notify("turn/started", rpc.TurnStartedNotification{
					ThreadID: guitest.ThreadID, Turn: rpc.Turn{ID: "turn-2", Status: rpc.StatusInProgress, StartedAt: guitest.BaseUnix},
				}))
				must(t, r.Until("active turn before opening "+p.route, func() bool {
					tv, ok := r.View.Thread(thread)
					return ok && tv.ActiveTurn == "turn-2"
				}))
				r.Shell.OpenPanel(shell.Route{Panel: p.route, Thread: thread})
				must(t, r.Wait("Interrupt", "/"+p.route+" is unavailable"))
				r.Access.Find(t, p.title, platform.RoleDialog)
				button(t, r, "Interrupt", enabled)
				button(t, r, "Close", enabled)
			},
		})
	}
	out = append(out, statusCases()...)
	out = append(out, reviewCases()...)
	out = append(out, inspectionCases()...)
	out = append(out, blameCases()...)
	out = append(out, sideQuestionCases()...)
	out = append(out, undoCases()...)
	out = append(out, handoffCases()...)
	out = append(out, copyCases()...)
	return out
}

type (
	setup    func(*guitest.Fixture) error
	exercise func(*testing.T, *guitest.Rig)
)

func (p panel) screen(condition, step, detail string, prepare setup, act exercise) cases.Case {
	return cases.Case{
		Component: p.component, Route: p.route, State: condition, Step: step,
		Scene: guitest.Scene{Panel: p.route, Label: "Close", Setup: prepare},
		Exercise: func(t *testing.T, r *guitest.Rig) {
			viewport := r.Size
			r.Access.Find(t, p.title, platform.RoleDialog)
			if act != nil {
				act(t, r)
			}
			readPanel(t, r, detail)
			p.checkViewport(t, r, viewport, detail)
		},
	}
}

func (p panel) checkViewport(t *testing.T, r *guitest.Rig, viewport image.Point, detail string) {
	t.Helper()
	dialog := r.Access.Find(t, p.title, platform.RoleDialog)
	closeButton := r.Access.Find(t, "Close", platform.RoleButton)
	if closeButton.Parent != dialog.ID || closeButton.Disabled {
		t.Fatalf("missing dismiss action on %s: %+v", p.title, closeButton)
	}
	if dialog.Bounds != (image.Rectangle{Max: viewport}) || r.Shell.Open() != (state.ThreadKey{Endpoint: guitest.EndpointID, Thread: guitest.ThreadID}) {
		t.Fatalf("wrong panel bounds or thread: %v on %v", dialog.Bounds, r.Shell.Open())
	}
	bounds := panelBounds(r, detail)
	if bounds.Empty() {
		t.Fatalf("%q is not visible in %v", detail, viewport)
	}
	t.Logf("%s: %q bounds %v, Close %v in %v", p.title, detail, bounds, closeButton.Bounds, viewport)
}

type exchange struct {
	method string
	answer func(context.Context, jsontext.Value) (any, error)
}

type pending struct{}

func call[P comparable](method string, want P, result any) exchange {
	return exchange{method, func(ctx context.Context, raw jsontext.Value) (any, error) {
		var got P
		if err := json.Unmarshal(raw, &got); err != nil {
			return nil, err
		}
		if got != want {
			return nil, fmt.Errorf("%s received %+v, want %+v", method, got, want)
		}
		switch x := result.(type) {
		case pending:
			<-ctx.Done()
			return nil, ctx.Err()
		case error:
			return nil, x
		}
		return result, nil
	}}
}

func script(steps ...exchange) setup {
	return func(f *guitest.Fixture) error {
		var next atomic.Uint32
		for _, step := range steps {
			f.Handlers[step.method] = func(ctx context.Context, raw jsontext.Value) (any, error) {
				i := int(next.Add(1)) - 1
				if i >= len(steps) || steps[i].method != step.method {
					return nil, fmt.Errorf("unexpected %s request at step %d", step.method, i)
				}
				return steps[i].answer(ctx, raw)
			}
		}
		return nil
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

type buttonState bool

const (
	enabled  buttonState = false
	disabled buttonState = true
)

func button(t *testing.T, r *guitest.Rig, name string, want buttonState) {
	t.Helper()
	b := control(t, r, name, platform.RoleButton)
	if b.Disabled != bool(want) || b.Bounds.Empty() || !b.Bounds.In(image.Rectangle{Max: r.Size}) {
		t.Fatalf("expected %q disabled=%t in %v, got %+v", name, want, r.Size, b)
	}
}

func edit(t *testing.T, r *guitest.Rig, field, text string) {
	t.Helper()
	n := control(t, r, field, platform.RoleTextField)
	r.Access.Request(t, n, platform.ActionFocus)
	must(t, r.Until("focus "+field, func() bool { return r.Access.Tree.Snapshot().Focus() == n.ID }))
	must(t, r.Input(key.EditEvent{Text: text}))
	if got := r.Access.Find(t, field, platform.RoleTextField).Value; got != text {
		t.Fatalf("%s = %q, want %q", field, got, text)
	}
}

func body(r *guitest.Rig) image.Rectangle {
	var area image.Rectangle
	bottom := r.Size.Y
	for _, n := range r.Access.Nodes {
		if n.Role == platform.RoleButton && n.Name == "Close" {
			bottom = n.Bounds.Min.Y
		}
	}
	for _, n := range r.Nodes {
		b := n.Desc.Bounds
		if n.Desc.Gestures&input.ScrollGesture != 0 && b.Min.Y > 0 && b.Max.Y <= bottom && b.Dx()*b.Dy() > area.Dx()*area.Dy() {
			area = b
		}
	}
	return area
}

func reveal(t *testing.T, r *guitest.Rig, name string, visible func() bool) {
	t.Helper()
	const pages = 24
	for step := range 2 * pages {
		if visible() {
			must(t, r.Advance(0))
			if visible() {
				return
			}
		}
		area := body(r)
		if area.Empty() {
			t.Fatalf("no panel scroll area for %q in %v", name, r.Size)
		}
		delta := max(1, area.Dy()/2)
		if step%pages == 0 {
			delta = -pages * area.Dy()
		}
		at := area.Min.Add(area.Max).Div(2)
		must(t, r.Input(pointer.Event{
			Kind: pointer.Scroll, Source: pointer.Mouse,
			Position: f32.Pt(float32(at.X), float32(at.Y)), Scroll: f32.Pt(0, float32(delta)),
		}))
	}
	t.Fatalf("%q not visible after scrolling %v in %v", name, body(r), r.Size)
}

func control(t *testing.T, r *guitest.Rig, name string, role platform.Role) platform.SemanticNode {
	t.Helper()
	reveal(t, r, name, func() bool {
		for _, n := range r.Access.Nodes {
			if n.Role == role && n.Name == name && !n.Bounds.Empty() && n.Bounds.In(image.Rectangle{Max: r.Size}) {
				if role == platform.RoleButton {
					return !panelBounds(r, name).Empty()
				}
				return true
			}
		}
		return false
	})
	return r.Access.Find(t, name, role)
}

func click(t *testing.T, r *guitest.Rig, name string) {
	t.Helper()
	button(t, r, name, enabled)
	must(t, r.Click(name))
}

func readPanel(t *testing.T, r *guitest.Rig, labels ...string) {
	t.Helper()
	for _, label := range labels {
		reveal(t, r, label, func() bool { return !panelBounds(r, label).Empty() })
	}
}

func textTop(r *guitest.Rig, detail string) (int, bool) {
	for _, n := range r.Nodes {
		if panelLabel(n.Desc.Label, detail) && !n.Desc.Bounds.Empty() {
			return n.Desc.Bounds.Min.Y, true
		}
	}
	return 0, false
}

func alignTop(t *testing.T, r *guitest.Rig, detail string) {
	t.Helper()
	for range 24 {
		area := body(r)
		top, ok := textTop(r, detail)
		if area.Empty() || !ok {
			t.Fatalf("cannot align %q in %v", detail, r.Size)
		}
		if top == area.Min.Y {
			must(t, r.Advance(0))
			if next, visible := textTop(r, detail); visible && next == body(r).Min.Y {
				return
			}
			continue
		}
		at := area.Min.Add(area.Max).Div(2)
		must(t, r.Input(pointer.Event{
			Kind: pointer.Scroll, Source: pointer.Mouse,
			Position: f32.Pt(float32(at.X), float32(at.Y)), Scroll: f32.Pt(0, float32(top-area.Min.Y)),
		}))
	}
	t.Fatalf("%q not aligned in %v", detail, r.Size)
}

func panelLabel(label, fragment string) bool {
	return !strings.HasPrefix(label, "Errors: ") && !strings.HasPrefix(label, "Status: ") && strings.Contains(label, fragment)
}

func checkCleared(t *testing.T, r *guitest.Rig, reason string) {
	t.Helper()
	for _, n := range r.Nodes {
		if panelLabel(n.Desc.Label, reason) {
			t.Fatalf("retry kept panel failure %q at %v", n.Desc.Label, n.Desc.Bounds)
		}
	}
}

func panelButtonBounds(r *guitest.Rig, name string, bounds image.Rectangle) image.Rectangle {
	b := bounds.Intersect(image.Rectangle{Max: r.Size})
	center := b.Min.Add(b.Max).Div(2)
	for _, n := range r.Access.Nodes {
		if n.Role == platform.RoleButton && n.Name == name && center.In(n.Bounds) {
			return b.Intersect(n.Bounds)
		}
	}
	return image.Rectangle{}
}

func panelBounds(r *guitest.Rig, fragment string) image.Rectangle {
	if button, ok := r.Button(fragment); ok {
		return panelButtonBounds(r, fragment, button.Desc.Bounds)
	}
	area := body(r)
	for _, n := range r.Nodes {
		if !panelLabel(n.Desc.Label, fragment) {
			continue
		}
		b := n.Desc.Bounds.Intersect(area)
		if !b.Empty() && b.Dy() >= min(area.Dy()/2, n.Desc.Bounds.Dy()) {
			return b
		}
	}
	return image.Rectangle{}
}

func panelError(t *testing.T, r *guitest.Rig, reason string) {
	t.Helper()
	readPanel(t, r, reason)
	must(t, r.Until("panel error: "+reason, func() bool { return !panelBounds(r, reason).Empty() }))
	for _, n := range r.View.Notices() {
		if strings.Contains(n.Text, reason) {
			t.Fatalf("panel failure duplicated in global notices: %s", n.Text)
		}
	}
}
