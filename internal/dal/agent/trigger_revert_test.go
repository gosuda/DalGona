package agent

import (
	"path/filepath"
	"testing"
)

func TestTriggerStaysFiredAfterRevertBeforeFiringTurn(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	installTrigger(t, filepath.Join(h.cwd, ".dalgona"), "no-println", "println")
	h.model.push(text("println"), text("clean"), text("println again"))
	thread := h.start()
	h.submit(thread, "first")
	h.waitIdle(thread)
	events := h.events(thread.ID())
	requireTriggerAnswer(t, events, "clean", 1)
	if err := thread.Revert(t.Context(), lastTurn(events).TurnID); err != nil {
		t.Fatal(err)
	}
	h.submit(thread, "second")
	h.waitIdle(thread)
	requireTriggerAnswer(t, h.events(thread.ID()), "println again", 1)
	if h.model.count() != 3 {
		t.Fatalf("model calls = %d, want 3", h.model.count())
	}
}
