//go:build gui

package composer

import (
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestAccessibleComposerExposesAndEditsCanonicalText(t *testing.T) {
	h := newHarness(t, Host{})
	h.ax = accesstest.New()
	h.view.openThread("")
	h.view.drafts[testKey] = state.Draft{Text: "a😀b", Revision: 1}
	h.frame()
	n := h.ax.Find(t, "Message", platform.RoleTextField)
	if n.Value != "a😀b" || n.Selection != (textinput.Range{Start: 6, End: 6}) || n.Placeholder == "" || n.Bounds.Empty() {
		t.Fatalf("composer value, caret or placeholder missing: %+v", n)
	}
	selection := textinput.Range{Start: 1, End: 5}
	i := platform.AccessibilityIntent{Node: n.ID, Revision: h.ax.Tree.Snapshot().Revision(), Action: platform.ActionSelectText, Selection: selection}
	if err := h.ax.Tree.Request(i); err != nil {
		t.Fatal(err)
	}
	h.frame()
	if got := h.ax.Find(t, "Message", platform.RoleTextField); got.Selection != selection {
		t.Fatalf("selected bytes %+v, want %+v", got.Selection, selection)
	}
}

func TestNativeCompletionFitsAboveComposer(t *testing.T) {
	h := newHarness(t, Host{})
	h.ax = accesstest.New()
	h.view.openThread("")
	h.env.CompletionHeight = 96
	h.focus()
	h.typeText("/")
	field := h.ax.Find(t, "Message", platform.RoleTextField)
	card := h.ax.Find(t, "Composer", platform.RoleDocument)
	row := h.ax.Find(t, "/model", platform.RoleButton)
	if row.Bounds.Empty() || row.Bounds.Min.Y < card.Bounds.Min.Y-h.env.CompletionHeight || row.Bounds.Max.Y > card.Bounds.Min.Y {
		t.Fatalf("completion %v outside available space above %v", row.Bounds, card.Bounds)
	}
	if !row.Selected || !row.Selectable || row.Disabled || h.ax.Tree.Snapshot().Focus() != field.ID {
		t.Fatalf("selected command or editor focus lost: %+v", row)
	}
	h.ax.Request(t, row, platform.ActionActivate)
	h.frame()
	h.frame()
	assertNativeModelActivation(t, h)
}

func assertNativeModelActivation(t *testing.T, h *harness) {
	t.Helper()
	if len(h.routes) != 1 || h.routes[0].Panel != "model" {
		t.Fatalf("native command opened %+v", h.routes)
	}
	if h.text() != "" || h.shows("Commands") {
		t.Fatalf("native selection left draft %q or suggestions open", h.text())
	}
}

func TestCompactToolsRevealEverySelectorWithoutMovingSend(t *testing.T) {
	h := quickSelectorHarness(t)
	h.ax = accesstest.New()
	h.env.ComposerHeight = 116
	h.typeText("draft")
	send := h.ax.Find(t, "Send", platform.RoleButton)
	for _, name := range []string{"Sandbox: Workspace write", "Approval: Ask", "Effort: medium", "Model: claude-sonnet-4"} {
		pill := h.ax.Find(t, name, platform.RoleButton)
		h.ax.Request(t, pill, platform.ActionFocus)
		h.frame()
		h.frame()
		pill = h.ax.Find(t, name, platform.RoleButton)
		if pill.Bounds.Empty() || pill.Bounds.Overlaps(send.Bounds) || h.ax.Tree.Snapshot().Focus() != pill.ID {
			t.Fatalf("unreachable selector %q at %v beside Send %v, focus %v", name, pill.Bounds, send.Bounds, h.ax.Tree.Snapshot().Focus())
		}
		if next := h.ax.Find(t, "Send", platform.RoleButton); next.ID != send.ID || next.Bounds != send.Bounds {
			t.Fatalf("scrolling to %q moved Send from %v to %v", name, send.Bounds, next.Bounds)
		}
	}
}

func TestNativeSelectorOpensAboveDraftAndAppliesChoice(t *testing.T) {
	h := quickSelectorHarness(t)
	h.ax = accesstest.New()
	h.env.ComposerHeight = 116
	h.env.CompletionHeight = 176
	h.typeText("keep this")
	pill := h.ax.Find(t, "Effort: medium", platform.RoleButton)
	h.ax.Request(t, pill, platform.ActionActivate)
	h.frame()
	h.frame()
	option := h.ax.Find(t, "low", platform.RoleMenuItem)
	card := h.ax.Find(t, "Composer", platform.RoleDocument)
	if option.Bounds.Empty() || option.Bounds.Min.Y < card.Bounds.Min.Y-h.env.CompletionHeight || option.Bounds.Max.Y > card.Bounds.Min.Y {
		t.Fatalf("selector option %v outside available space above %v", option.Bounds, card.Bounds)
	}
	h.ax.Request(t, option, platform.ActionActivate)
	h.frame()
	h.frame()
	assertThreadEffort(t, h, "low")
	if h.text() != "keep this" || h.dock.selectors.isOpen() {
		t.Fatalf("selector changed draft %q or stayed open", h.text())
	}
}

func TestSelectorOwnsHiddenCompletion(t *testing.T) {
	for _, tc := range []completionCase{{"/mo", "/model"}, {"@ma", "main.go"}} {
		for _, name := range []key.Name{key.NameReturn, key.NameTab} {
			t.Run(tc.row+string(name), func(t *testing.T) {
				tc.check(t, name)
			})
		}
	}
}

type completionCase struct{ draft, row string }

func (tc completionCase) check(t *testing.T, name key.Name) {
	h := quickSelectorHarness(t)
	h.ax = accesstest.New()
	h.env.ComposerHeight = 116
	h.env.CompletionHeight = 176
	h.typeText(tc.draft)
	if tc.draft == "@ma" {
		searchReady(h, "src/main.go")
	}
	if !h.shows(tc.row) {
		t.Fatalf("missing initial completion %q", tc.row)
	}
	pill := h.ax.Find(t, "Effort: medium", platform.RoleButton)
	h.ax.Request(t, pill, platform.ActionFocus)
	h.frame()
	h.frame()
	if h.ax.Tree.Snapshot().Focus() != pill.ID {
		t.Fatal("Effort did not receive focus")
	}
	h.ax.Request(t, pill, platform.ActionActivate)
	h.frame()
	h.frame()
	tc.checkHiddenCompletion(t, h, name)
	tc.checkRestoredCompletion(t, h, name)
}

func (tc completionCase) checkHiddenCompletion(t *testing.T, h *harness, name key.Name) {
	t.Helper()
	field := h.ax.Find(t, "Message", platform.RoleTextField)
	h.ax.Request(t, field, platform.ActionFocus)
	h.frame()
	h.frame()
	for _, k := range []key.Name{key.NameDownArrow, name} {
		h.ax.Find(t, "low", platform.RoleMenuItem)
		if h.ax.Tree.Snapshot().Focus() != field.ID || h.shows(tc.row) {
			t.Fatal("expected Message focus with only Effort visible")
		}
		h.press(k, 0)
		if h.text() != tc.draft || len(h.routes) != 0 || len(intentsOf[state.Send](h)) != 0 {
			t.Fatalf("%s acted behind Effort: draft %q, routes %v, intents %v", k, h.text(), h.routes, h.intents)
		}
	}
}

func (tc completionCase) checkRestoredCompletion(t *testing.T, h *harness, name key.Name) {
	t.Helper()
	h.press(key.NameEscape, 0)
	if !h.shows(tc.row) {
		t.Fatalf("Escape did not restore %q", tc.row)
	}
	h.press(name, 0)
	if tc.draft == "/mo" {
		if len(h.routes) != 1 || h.routes[0].Panel != "model" || h.text() != "" {
			t.Fatalf("visible command: routes %v, draft %q", h.routes, h.text())
		}
	} else if h.text() != "@src/main.go " || len(intentsOf[state.Send](h)) != 0 {
		t.Fatalf("visible file: draft %q, intents %v", h.text(), h.intents)
	}
}

func TestAccessibilityEditUsesComposerValidation(t *testing.T) {
	h := newHarness(t, Host{})
	h.ax = accesstest.New()
	h.view.openThread("")
	h.view.drafts[testKey] = state.Draft{Text: "keep", Revision: 1}
	h.frame()
	n := h.ax.Find(t, "Message", platform.RoleTextField)
	i := platform.AccessibilityIntent{Node: n.ID, Revision: h.ax.Tree.Snapshot().Revision(), Action: platform.ActionSetValue, Value: "bad\x00text"}
	if err := h.ax.Tree.Request(i); err != nil {
		t.Fatal(err)
	}
	h.frame()
	if got := h.ax.Find(t, "Message", platform.RoleTextField); got.Value != "keep" {
		t.Fatalf("refused edit changed the composer to %q", got.Value)
	}
	for _, notice := range h.ax.Nodes {
		if notice.Role == platform.RoleError && notice.Target == n.ID && notice.Name != "" {
			return
		}
	}
	t.Fatal("no validation error named the composer field")
}

func TestCompactToolsFirstToolStableAcrossColdArrival(t *testing.T) {
	warm := quickSelectorHarness(t)
	warm.ax = accesstest.New()
	warm.env.ComposerHeight = 116
	warm.typeText("draft")
	warmModel := warm.ax.Find(t, "Model: claude-sonnet-4", platform.RoleButton)
	warmSend := warm.ax.Find(t, "Send", platform.RoleButton)

	h := quickSelectorHarness(t)
	h.ax = accesstest.New()
	h.env.ComposerHeight = 116
	endpoints := h.view.endpoints
	h.view.endpoints = nil
	h.focus()
	h.typeText("draft")
	h.frame()
	h.view.endpoints = endpoints
	h.frame()
	h.frame()
	model := h.ax.Find(t, "Model: claude-sonnet-4", platform.RoleButton)
	send := h.ax.Find(t, "Send", platform.RoleButton)
	sandbox := h.ax.Find(t, "Sandbox: Workspace write", platform.RoleButton)
	if model.Bounds != warmModel.Bounds || send.Bounds != warmSend.Bounds || !sandbox.Bounds.Empty() {
		t.Fatalf("cold arrival moved tools: Model %v, want %v; Send %v, want %v; Sandbox %v, want empty", model.Bounds, warmModel.Bounds, send.Bounds, warmSend.Bounds, sandbox.Bounds)
	}
}
