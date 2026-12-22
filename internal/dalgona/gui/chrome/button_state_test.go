//go:build gui

package chrome

import (
	"image"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestButtonKeepsOneOperationWhileBusy(t *testing.T) {
	for _, kind := range []ButtonKind{ButtonPoint, ButtonSecondary, ButtonDestructive, ButtonQuiet, ButtonDecision} {
		checkButtonOperation(t, kind)
	}
}

func checkButtonOperation(t *testing.T, kind ButtonKind) {
	t.Helper()
	r := newRig(t)
	button := TextButton{Click: new(widget.Clickable), Label: "Save changes", Kind: kind, Palette: theme.Day.Palette(), Hue: theme.Day.Point("thread")}
	calls := 0
	draw := func(gtx layout.Context) layout.Dimensions {
		if button.Clicked(gtx) {
			calls++
		}
		return button.Layout(gtx, r.shaper)
	}
	idle, _ := r.frame(draw)
	button.Click.Click()
	r.frame(draw)
	if calls != 1 {
		t.Fatal("the enabled operation did not dispatch")
	}
	for _, busy := range []string{"Saving…", "Saving workspace settings…"} {
		button.Busy = busy
		button.Click.Click()
		dims, woke := r.frame(draw)
		if calls != 1 || dims.Size != idle.Size || woke {
			t.Fatalf("kind %v: busy %q changed calls to %d or size from %v to %v, woke=%t", kind, busy, calls, idle.Size, dims.Size, woke)
		}
		checkButtonNode(t, r, button.Label, busy)
	}
	button.Busy, button.Disabled, button.Reason = "", true, "Read-only workspace"
	r.frame(draw)
	checkButtonNode(t, r, button.Label, button.Reason)
	at := f32.Pt(float32(idle.Size.X)/2, float32(idle.Size.Y)/2)
	r.router.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at})
	r.frame(draw)
	r.router.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: at})
	r.frame(draw)
	button.Disabled, button.Reason = false, ""
	r.frame(draw)
	if calls != 1 {
		t.Fatal("a disabled or busy action survived re-enabling")
	}
}

func checkButtonNode(t *testing.T, r *testRig, name, reason string) {
	t.Helper()
	var count int
	for _, n := range r.router.AppendSemantics(nil) {
		if n.Desc.Label == "" {
			continue
		}
		if n.Desc.Class != semantic.Button || n.Desc.Label != name || n.Desc.Description != reason || !n.Desc.Disabled {
			t.Fatalf("unavailable operation lost its name, reason or state: %+v", n.Desc)
		}
		count++
	}
	if count != 1 {
		t.Fatalf("got %d labelled nodes for one unavailable operation", count)
	}
}

func TestButtonKeyDoesNotStartAPointerPress(t *testing.T) {
	r := newRig(t)
	button := TextButton{Click: new(widget.Clickable), Label: "Retry", Kind: ButtonSecondary, Palette: theme.Night.Palette()}
	hits := 0
	draw := func(gtx layout.Context) layout.Dimensions {
		if button.Clicked(gtx) {
			hits++
		}
		if !gtx.Focused(button.Click) {
			gtx.Execute(key.FocusCmd{Tag: button.Click})
		}
		return button.Layout(gtx, r.shaper)
	}
	r.frame(draw)
	r.frame(draw)
	r.router.Queue(key.Event{Name: key.NameSpace, State: key.Press})
	r.frame(draw)
	r.router.Queue(key.Event{Name: key.NameSpace, State: key.Release})
	r.frame(draw)
	_, woke := r.frame(draw)
	if hits != 1 || woke {
		t.Fatalf("keyboard activation: %d calls, idle wake=%t", hits, woke)
	}
}

func TestPressDuringBusyCannotActivateOnRelease(t *testing.T) {
	r := newRig(t)
	b := TextButton{Click: new(widget.Clickable), Label: "Save", Kind: ButtonSecondary, Palette: theme.Day.Palette(), Busy: "Saving…"}
	hits := 0
	draw := func(gtx layout.Context) layout.Dimensions {
		if b.Clicked(gtx) {
			hits++
		}
		return b.Layout(gtx, r.shaper)
	}
	dims, _ := r.frame(draw)
	center := f32.Pt(float32(dims.Size.X)/2, float32(dims.Size.Y)/2)
	down := pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: center}
	up := pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: center}
	r.router.Queue(down)
	r.frame(draw)
	b.Busy = ""
	r.router.Queue(up)
	r.frame(draw)
	if hits != 0 {
		t.Fatal("a press begun during Save triggered a second operation on release")
	}
	r.router.Queue(down)
	r.frame(draw)
	r.router.Queue(up)
	r.frame(draw)
	if hits != 1 {
		t.Fatalf("a new eligible press produced %d operations", hits)
	}
}

func TestButtonMinimumNeverOverrunsItsParent(t *testing.T) {
	r := newRig(t)
	b := TextButton{Click: new(widget.Clickable), Label: "Reconnect", MinWidth: 420, Kind: ButtonSecondary, Palette: theme.Day.Palette()}
	for _, width := range []int{20, 180, 320} {
		r.size = image.Pt(width, 64)
		dims, _ := r.frame(func(gtx layout.Context) layout.Dimensions { return b.Layout(gtx, r.shaper) })
		if dims.Size.X != width {
			t.Errorf("button needs %dpx in %dpx allocation", dims.Size.X, width)
		}
	}
}
