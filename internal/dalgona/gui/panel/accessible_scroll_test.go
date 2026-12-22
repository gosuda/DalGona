//go:build gui

package panel

import (
	"image"
	"testing"

	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
)

type oversizedPanel struct {
	host    Frame
	first   form.Control
	last    form.Control
	checks  int
	content Content
	env     shell.Env
	before  platform.SemanticNode
	visible platform.SemanticNode
	footer  platform.SemanticNode
	after   platform.SemanticNode
}

func newOversizedPanel(h *harness) *oversizedPanel {
	rig := &oversizedPanel{env: h.env()}
	rig.host.Reset()
	rig.content = Content{Title: "Review", Rows: 1, Row: func(gtx layout.Context, _ int) layout.Dimensions {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return rig.first.Button(gtx, rig.host.Focusable, rig.env, "Details", chrome.ButtonSecondary)
			}),
			layout.Rigid(layout.Spacer{Height: 480}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return rig.last.Button(gtx, rig.host.Focusable, rig.env, "Check", chrome.ButtonSecondary)
			}),
		)
	}}
	return rig
}

func (rig *oversizedPanel) draw(t *testing.T, h *harness) {
	t.Helper()
	ops := new(op.Ops)
	gtx := h.ax.Begin(h.gtx(ops))
	if rig.last.Clicked(gtx) {
		rig.checks++
	}
	rig.host.Layout(gtx, rig.env, rig.content)
	h.router.Frame(ops)
	h.ax.End(t, gtx)
}

func (rig *oversizedPanel) captureBefore(t *testing.T, h *harness) {
	t.Helper()
	rig.before = h.ax.Find(t, "Check", platform.RoleButton)
	rig.visible = h.ax.Find(t, "Details", platform.RoleButton)
	rig.footer = h.ax.Find(t, "Close", platform.RoleButton)
	if !rig.before.Bounds.Empty() || rig.visible.Bounds.Empty() || !h.focused(rig.first.Tag()) {
		t.Fatalf("a control behind the footer was reachable, or the first control was lost: %v, %v", rig.before.Bounds, rig.visible.Bounds)
	}
}

func (rig *oversizedPanel) reveal(t *testing.T, h *harness, source string) {
	t.Helper()
	switch source {
	case "scroll":
		h.ax.Request(t, rig.before, platform.ActionScrollIntoView)
	case "focus":
		h.ax.Request(t, rig.before, platform.ActionFocus)
	case "scroll-then-focus":
		h.ax.Request(t, rig.visible, platform.ActionScrollIntoView)
		h.ax.Request(t, rig.before, platform.ActionFocus)
	case "keyboard":
		h.router.Queue(key.Event{Name: key.NameTab, State: key.Press}, key.Event{Name: key.NameTab, State: key.Release})
	}
	for range 3 {
		rig.draw(t, h)
	}
}

func (rig *oversizedPanel) checkRevealed(t *testing.T, h *harness, source string) {
	t.Helper()
	rig.after = h.ax.Find(t, "Check", platform.RoleButton)
	if rig.after.Bounds.Dy() != rig.visible.Bounds.Dy() || rig.after.Bounds.Max.Y > rig.footer.Bounds.Min.Y || rig.after.ID != rig.before.ID || rig.checks != 0 {
		t.Fatalf("reveal changed identity, clipped the target, or activated it: %v -> %v, checks %d", rig.before, rig.after, rig.checks)
	}
	if source != "scroll" && !h.focused(rig.last.Tag()) {
		t.Fatal("the newly visible control did not receive focus")
	}
}

func (rig *oversizedPanel) activate(t *testing.T, h *harness) {
	t.Helper()
	h.ax.Request(t, rig.after, platform.ActionActivate)
	rig.draw(t, h)
	if rig.checks != 1 || rig.footer.Bounds != h.ax.Find(t, "Close", platform.RoleButton).Bounds {
		t.Fatalf("target activated %d times or the footer moved", rig.checks)
	}
}

func checkOversizedReveal(t *testing.T, source string) {
	t.Helper()
	h := newHarness(t)
	h.size = image.Pt(320, 320)
	h.ax = accesstest.New()
	rig := newOversizedPanel(h)
	rig.draw(t, h)
	rig.draw(t, h)
	rig.captureBefore(t, h)
	rig.reveal(t, h, source)
	rig.checkRevealed(t, h, source)
	rig.activate(t, h)
}

func TestPanelRevealsTheControlInsideAnOversizedRow(t *testing.T) {
	for _, source := range []string{"scroll", "focus", "scroll-then-focus", "keyboard"} {
		t.Run(source, func(t *testing.T) {
			checkOversizedReveal(t, source)
		})
	}
}
