//go:build gui

package composer

import (
	"slices"
	"testing"
	"time"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestComposerBindsSteerAndInterruptToDisplayedTurn(t *testing.T) {
	h := newHarness(t, Host{})
	tv := h.view.openThread("turn-a")
	h.focus()
	h.typeText("steer for turn a")
	h.press(key.NameReturn, 0)
	steers := intentsOf[state.Steer](h)
	if len(steers) != 1 || steers[0].Turn != "turn-a" || steers[0].Draft.Text != "steer for turn a" {
		t.Fatalf("turn-a steer = %+v, want turn-a", steers)
	}
	h.click("Interrupt")
	interrupts := intentsOf[state.Interrupt](h)
	if len(interrupts) != 1 || interrupts[0].Turn != "turn-a" {
		t.Fatalf("turn-a interrupt = %+v, want turn-a", interrupts)
	}
	tv.ActiveTurn = "turn-b"
	h.frame()
	h.typeText("steer for turn b")
	h.press(key.NameReturn, 0)
	steers = intentsOf[state.Steer](h)
	if len(steers) != 2 || steers[1].Turn != "turn-b" {
		t.Fatalf("turn-b steers = %+v, want second steer targeting turn-b", steers)
	}
}

func TestEscapeGuardResetsWhenTurnChangesAndPreservesRateLimitException(t *testing.T) {
	h := newHarness(t, Host{})
	tv := h.view.openThread("turn-a")
	h.focus()
	h.press(key.NameEscape, 0)
	if len(intentsOf[state.Interrupt](h)) != 0 || !h.showsPrefix(helpArmed) {
		t.Fatal("first Escape on turn-a must arm the guard")
	}
	h.wait(300 * time.Millisecond)
	tv.ActiveTurn = "turn-b"
	h.press(key.NameEscape, 0)
	if got := intentsOf[state.Interrupt](h); len(got) != 0 {
		t.Fatalf("single Escape on replacement turn-b interrupted it: %+v", got)
	}
	if !h.showsPrefix(helpArmed) {
		t.Fatal("Escape on turn-b must arm turn-b")
	}
	h.press(key.NameEscape, 0)
	got := intentsOf[state.Interrupt](h)
	if len(got) != 1 || got[0].Turn != "turn-b" {
		t.Fatalf("second Escape on turn-b = %+v, want one interrupt on turn-b", got)
	}
	tv.ActiveTurn = "turn-c"
	tv.Turns = []state.TurnView{{ID: "turn-c", RetryWait: 15 * time.Second, RetryWaitAt: h.now, RetryError: &rpc.TurnError{Message: "429"}}}
	h.frame()
	h.press(key.NameEscape, 0)
	got = intentsOf[state.Interrupt](h)
	if len(got) != 2 || got[1].Turn != "turn-c" {
		t.Fatalf("rate-limited turn-c Escape = %+v, want immediate interrupt on turn-c", got)
	}
}

func TestComposerHeldQueueShowsReleaseGuidanceAndSubmitsRelease(t *testing.T) {
	h := newHarness(t, Host{})
	h.view.openThread("")
	h.view.followUps[testKey] = []state.FollowUp{
		{ID: 1, Text: "step one"},
		{ID: 2, Text: "step two"},
	}
	h.view.held[testKey] = true
	h.frame()
	if !h.shows(messages.ComposerQueueHeldLabel(2)) || !h.shows("Send next") {
		t.Fatal("held follow-up queue did not explain how to release the hold")
	}
	h.click("Send next")
	releases := intentsOf[state.ReleaseFollowUps](h)
	if !slices.Equal(releases, []state.ReleaseFollowUps{{Key: testKey}}) {
		t.Fatalf("Send next intents = %+v, want ReleaseFollowUps for %v", releases, testKey)
	}
}

func TestComposerDisplaysVisibleUnsavedIndicator(t *testing.T) {
	h := idleHarness(t, Host{})
	if h.shows(labelUnsaved) {
		t.Fatal("clean idle composer unexpectedly showed Unsaved")
	}
	h.view.unsaved[testKey] = true
	h.frame()
	if !h.shows(labelUnsaved) {
		t.Fatal("unsaved draft did not show visible Unsaved indicator")
	}
}
