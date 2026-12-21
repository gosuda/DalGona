//go:build gui

package chrome

import (
	"testing"

	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func queueKeyClick(r *testRig, name key.Name) {
	r.router.Queue(key.Event{Name: name, State: key.Press})
	r.router.Queue(key.Event{Name: name, State: key.Release})
}

func TestBusyButtonKeepsFocusWithoutReplayingInput(t *testing.T) {
	r := newRig(t)
	button := TextButton{Click: new(widget.Clickable), Label: "Save changes", Kind: ButtonSecondary, Palette: theme.Day.Palette()}
	hits := 0
	draw := func(gtx layout.Context) layout.Dimensions {
		if button.Clicked(gtx) {
			hits++
		}
		return button.Layout(gtx, r.shaper)
	}
	check := func(stage string, want int) {
		t.Helper()
		r.frame(draw)
		if hits != want || !r.router.Source().Focused(button.Click) {
			t.Fatalf("%s: %d activations, focused=%t, want %d with focus", stage, hits, r.router.Source().Focused(button.Click), want)
		}
	}
	r.frame(draw)
	r.router.Source().Execute(key.FocusCmd{Tag: button.Click})
	check("ready", 0)
	queueKeyClick(r, key.NameSpace)
	check("start", 1)
	button.Busy = "Saving…"
	check("busy", 1)
	queueKeyClick(r, key.NameReturn)
	check("during save", 1)
	r.router.Queue(key.Event{Name: key.NameSpace, State: key.Press})
	check("held", 1)
	button.Busy = ""
	check("complete", 1)
	r.router.Queue(key.Event{Name: key.NameSpace, State: key.Release})
	check("late release", 1)
	queueKeyClick(r, key.NameReturn)
	check("new save", 2)
	r.router.Queue(key.Event{Name: key.NameSpace, State: key.Press})
	check("Space held before invoke", 2)
	button.Click.Click()
	check("invoked while held", 3)
	button.Busy = "Saving…"
	check("external save", 3)
	button.Busy = ""
	check("external save finished", 3)
	r.router.Queue(key.Event{Name: key.NameSpace, State: key.Release})
	check("release from previous operation", 3)
	queueKeyClick(r, key.NameSpace)
	check("new keyboard operation", 4)
}
