//go:build gui

package preferences

import (
	"context"
	"encoding/json/jsontext"
	"image"
	"slices"
	"strings"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"

	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const (
	longTitle = "Review the desktop keyboard and accessibility changes for the next release across all supported operating systems"
	helpDraft = "Review this change"
)

func Cases() []cases.Case {
	out := []cases.Case{
		{Component: 20, Route: "panel", State: "long-context", Step: "open", Scene: guitest.Scene{Panel: "usage", Label: "Spend summary", Setup: func(f *guitest.Fixture) error { f.Threads[0].Name = longTitle; return nil }}, Exercise: longContext},
		{Component: 20, Route: "panel", State: "overflow", Step: "scroll-body", Scene: guitest.Scene{Panel: "help", Label: "All shortcuts"}, Exercise: scrollHelp},
		{Component: 20, Route: "panel", State: "dismissed", Step: "escape", Scene: guitest.Scene{Panel: "help", Label: "All shortcuts", Draft: helpDraft}, Exercise: dismissHelp},
		{Component: 23, Route: "help", State: "all", Step: "open", Scene: guitest.Scene{Panel: "help", Label: "All shortcuts"}, Exercise: func(t *testing.T, r *guitest.Rig) {
			dialog(t, r, "Keys")
			require(t, r.Wait("Composer", "Send, or steer while a turn runs", "Enter"))
		}},
		{Component: 23, Route: "help", State: "composer", Step: "open", Exercise: helpContext("composer", "Context: Composer", "Send, or steer while a turn runs")},
		{Component: 23, Route: "help", State: "transcript", Step: "open", Exercise: helpContext("transcript", "Context: Transcript", "Open the latest finished row")},
		{Component: 23, Route: "help", State: "terminal", Step: "open", Exercise: helpContext("terminal", "Context: Terminal", "keys go to the terminal program")},
	}
	out = append(out, modelCases()...)
	out = append(out, settingsCases()...)
	out = append(out, loginCases()...)
	return append(out, presetUsageCases()...)
}

func require(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func reply(method string, result any, err error) func(*guitest.Fixture) error {
	return func(f *guitest.Fixture) error {
		f.Handlers[method] = func(context.Context, jsontext.Value) (any, error) { return result, err }
		return nil
	}
}

func pending(ctx context.Context, _ jsontext.Value) (any, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func has(r *guitest.Rig, label string, role platform.Role) bool {
	return slices.ContainsFunc(r.Access.Nodes, func(n platform.SemanticNode) bool {
		return n.Role == role && n.Name == label
	})
}

func button(t *testing.T, r *guitest.Rig, name string) platform.SemanticNode {
	t.Helper()
	n := r.Access.Find(t, name, platform.RoleButton)
	if n.Disabled || n.Bounds.Empty() || !n.Bounds.In(image.Rectangle{Max: r.Size}) {
		t.Fatalf("expected enabled %q in %v, got disabled=%t, bounds %v", name, r.Size, n.Disabled, n.Bounds)
	}
	return n
}

func dialog(t *testing.T, r *guitest.Rig, title string) {
	t.Helper()
	d := r.Access.Find(t, title, platform.RoleDialog)
	if d.Bounds != (image.Rectangle{Max: r.Size}) || button(t, r, "Close").Parent != d.ID {
		t.Fatalf("%q is not the active full-window modal with its own Close button", title)
	}
}

func body(t *testing.T, r *guitest.Rig) image.Rectangle {
	t.Helper()
	bottom := button(t, r, "Close").Bounds.Min.Y
	for _, n := range r.Access.Nodes {
		switch n.Name {
		case "Apply preset", "Refresh", "Save", "Use model":
			bottom = min(bottom, n.Bounds.Min.Y)
		}
	}
	var viewport image.Rectangle
	for _, n := range r.Nodes {
		b := n.Desc.Bounds
		if n.Desc.Gestures&input.ScrollGesture == 0 || b.Min.Y <= 0 || b.Max.Y > bottom {
			continue
		}
		if b.Dx()*b.Dy() > viewport.Dx()*viewport.Dy() {
			viewport = b
		}
	}
	if viewport.Empty() {
		t.Fatalf("no scrollable panel body above the footer at y=%d", bottom)
	}
	return viewport
}

func wheel(t *testing.T, r *guitest.Rig, delta float32) {
	t.Helper()
	area := body(t, r)
	require(t, r.Input(pointer.Event{
		Kind: pointer.Scroll, Source: pointer.Mouse,
		Position: f32.Pt(float32(area.Min.X+area.Max.X)/2, float32(area.Min.Y+area.Max.Y)/2), Scroll: f32.Pt(0, delta),
	}))
	require(t, r.Advance(0))
}

func scrollToText(t *testing.T, r *guitest.Rig, text string) {
	t.Helper()
	for range 32 {
		area := body(t, r)
		for _, n := range r.Nodes {
			if strings.HasPrefix(n.Desc.Label, text) && n.Desc.Bounds.Overlaps(area) {
				return
			}
		}
		wheel(t, r, 72)
	}
	t.Fatalf("could not scroll to %q", text)
}

func reveal(t *testing.T, r *guitest.Rig, label string, role platform.Role) platform.SemanticNode {
	t.Helper()
	for range 16 {
		if has(r, label, role) {
			break
		}
		wheel(t, r, float32(min(90, max(1, body(t, r).Dy()/2))))
	}
	n := r.Access.Find(t, label, role)
	area := body(t, r)
	if !n.Bounds.In(area) || n.Bounds.Empty() {
		r.Access.Request(t, n, platform.ActionScrollIntoView)
		require(t, r.Advance(0))
		area = body(t, r)
		n = r.Access.Find(t, label, role)
	}
	if n.Bounds.Min.Y >= area.Max.Y {
		wheel(t, r, float32(n.Bounds.Min.Y-area.Min.Y))
		n = r.Access.Find(t, label, role)
	}
	if n.Disabled || !n.Bounds.Overlaps(area) {
		t.Fatalf("cannot reach %q in the panel body: %+v", label, n)
	}
	return n
}

func choose(t *testing.T, r *guitest.Rig, label string) {
	t.Helper()
	n := reveal(t, r, label, platform.RoleRadioButton)
	if n.Checked {
		t.Fatalf("%q was selected before activation", label)
	}
	r.Access.Request(t, n, platform.ActionActivate)
	require(t, r.Advance(0))
	if !r.Access.Find(t, label, platform.RoleRadioButton).Checked {
		t.Fatalf("%q was not selected after activation", label)
	}
}

func helpContext(context, heading, action string) func(*testing.T, *guitest.Rig) {
	return func(t *testing.T, r *guitest.Rig) {
		r.Shell.OpenPanel(shell.Route{Panel: "help", Context: context, Thread: state.ThreadKey{Endpoint: guitest.EndpointID, Thread: guitest.ThreadID}})
		require(t, r.Wait(heading, action))
		dialog(t, r, "Keys")
		if context != "composer" && r.HasLabel("Send, or steer while a turn runs") {
			t.Fatalf("composer bindings in %s help", context)
		}
	}
}

func longContext(t *testing.T, r *guitest.Rig) {
	dialog(t, r, "Usage")
	require(t, r.Wait("Thread: "+longTitle+" on Local", "Esc"))
	refresh := button(t, r, "Refresh")
	if refresh.Bounds.Overlaps(button(t, r, "Close").Bounds) {
		t.Fatal("long context caused footer actions to overlap")
	}
}

func scrollHelp(t *testing.T, r *guitest.Rig) {
	dialog(t, r, "Keys")
	before := button(t, r, "Close").Bounds
	require(t, r.Wait("Send, or steer while a turn runs"))
	wheel(t, r, 420)
	if r.HasLabel("Send, or steer while a turn runs") || !r.HasLabel("All shortcuts") || button(t, r, "Close").Bounds != before {
		t.Fatal("scrolling did not move just the key list under the pinned header and footer")
	}
}

func dismissHelp(t *testing.T, r *guitest.Rig) {
	dialog(t, r, "Keys")
	closeButton := button(t, r, "Close")
	require(t, r.Key(key.NameTab, key.ModShift))
	if r.Access.Tree.Snapshot().Focus() != closeButton.ID {
		t.Fatal("Shift+Tab left the single-control modal")
	}
	require(t, r.Key(key.NameEscape, 0))
	require(t, r.Until("thread restored after Escape", func() bool {
		return !has(r, "Keys", platform.RoleDialog) && r.HasLabel("Transcript")
	}))
	activeMessage(t, r, helpDraft)
}

func activeMessage(t *testing.T, r *guitest.Rig, want string) {
	t.Helper()
	k := state.DraftKey{Endpoint: guitest.EndpointID, Window: guitest.WindowID, Thread: guitest.ThreadID}
	field := r.Access.Find(t, "Message", platform.RoleTextField)
	if field.Disabled || field.Bounds.Empty() || !field.Bounds.In(image.Rectangle{Max: r.Size}) {
		t.Fatalf("Message unavailable in %v: %+v", r.Size, field)
	}
	if saved := r.View.Draft(k).Text; saved != want || field.Value != want {
		t.Fatalf("saved draft %q and Message %q must both equal %q", saved, field.Value, want)
	}
	focus := r.Access.Tree.Snapshot().Focus()
	focused := r.Router.Source().Focused(r.Composer.FocusTag())
	if focus != field.ID || !focused {
		t.Fatalf("Message %q at %v: semantic focus %q, composer focused=%t", field.ID, field.Bounds, focus, focused)
	}
}
