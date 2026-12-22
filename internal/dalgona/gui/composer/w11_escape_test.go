//go:build gui

package composer

import (
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestW11SelectorEscapeDoesNotArmInterruptGuard(t *testing.T) {
	h := quickSelectorHarness(t)
	h.ax = accesstest.New()
	h.view.threads[testThreadKey].ActiveTurn = "turn-1"
	h.typeText("draft")
	pill := h.ax.Find(t, "Effort: medium", platform.RoleButton)
	h.ax.Request(t, pill, platform.ActionActivate)
	h.frame()
	h.frame()
	if !h.dock.selectors.isOpen() {
		t.Fatal("selector did not open")
	}
	field := h.ax.Find(t, "Message", platform.RoleTextField)
	h.ax.Request(t, field, platform.ActionFocus)
	h.frame()
	h.frame()
	h.press(key.NameEscape, 0)
	if h.dock.selectors.isOpen() {
		t.Fatal("Escape did not close selector")
	}
	if h.dock.guard.armed(h.now) {
		t.Fatal("selector Escape armed the interrupt guard")
	}
	if len(intentsOf[state.Interrupt](h)) != 0 {
		t.Fatalf("selector Escape interrupted: %+v", h.intents)
	}
	h.press(key.NameEscape, 0)
	h.press(key.NameEscape, 0)
	if len(intentsOf[state.Interrupt](h)) != 1 {
		t.Fatalf("two further Escapes should interrupt once: %+v", intentsOf[state.Interrupt](h))
	}
}
