//go:build gui

package transcript

import (
	"image"
	"testing"

	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

func TestForwardTabReachesJumpBeforeLeavingReader(t *testing.T) {
	withTranscript(t, manyTurns, func(t *testing.T, h *harness) {
		var next widget.Clickable
		h.ax = accesstest.New()
		h.after = func(gtx layout.Context) {
			next.Layout(gtx, func(layout.Context) layout.Dimensions {
				return layout.Dimensions{Size: image.Pt(100, 32)}
			})
		}
		h.frame()
		h.router.Source().Execute(key.FocusCmd{Tag: h.tr.FocusTag()})
		h.frame()
		h.keyPress(key.NameHome, 0)
		h.frame()
		jump := h.ax.Find(t, "Jump to latest", platform.RoleButton)
		for range len(h.nodes) + 1 {
			h.router.MoveFocus(key.FocusForward)
			h.frame()
			if h.router.Source().Focused(&next) || h.router.Source().Focused(h.tr.FocusTag()) {
				t.Fatal("Tab left the reader or wrapped before reaching Jump to latest")
			}
			if h.ax.Tree.Snapshot().Focus() == jump.ID {
				activateJump(t, h)
				return
			}
		}
		t.Fatal("Jump to latest was not in the keyboard order")
	})
}

func activateJump(t *testing.T, h *harness) {
	t.Helper()
	h.router.Queue(key.Event{Name: key.NameReturn, State: key.Press}, key.Event{Name: key.NameReturn, State: key.Release})
	h.frame()
	h.frame()
	h.expect("reply 17")
	if h.has("Jump to latest") {
		t.Fatal("keyboard activation left the reader detached")
	}
}
