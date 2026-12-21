//go:build gui

package composer

import (
	"errors"
	"fmt"
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestW11SentHistoryStaysInItsWindow(t *testing.T) {
	h := idleHarness(t, Host{})
	h.typeText("w1 secret")
	h.press(key.NameReturn, 0)
	if len(intentsOf[state.Send](h)) != 1 {
		t.Fatalf("sends = %d", len(intentsOf[state.Send](h)))
	}
	h.env.Window = "w2"
	h.frame()
	h.press(key.NameUpArrow, 0)
	if h.text() != "" {
		t.Fatalf("window w2 recalled window w1 text %q", h.text())
	}
	h.env.Window = testWindow
	h.frame()
	h.press(key.NameUpArrow, 0)
	if h.text() != "w1 secret" {
		t.Fatalf("window w1 lost its own history, field = %q", h.text())
	}
}

func TestW11StaleSelectorFailureCannotReplaceCurrentChoice(t *testing.T) {
	h := quickSelectorHarness(t)
	h.click("Effort: medium")
	h.click("high")
	if calls := intentsOf[state.Call](h); len(calls) != 1 {
		t.Fatalf("calls = %d", len(calls))
	}
	h.click("Effort: medium")
	h.click("low")
	calls := intentsOf[state.Call](h)
	if len(calls) != 2 {
		t.Fatalf("calls = %+v", calls)
	}
	calls[0].Selector.Done <- errors.New("stale effort refused")
	h.frame()
	if h.dock.notice.text != "" {
		t.Fatalf("stale failure replaced the current choice: %q", h.dock.notice.text)
	}
	calls[1].Selector.Done <- errors.New("current effort refused")
	h.frame()
	if h.dock.notice.text != "current effort refused" {
		t.Fatalf("current failure notice = %q", h.dock.notice.text)
	}
}

func TestW11SelectorFailureSurvivesWindowSwitch(t *testing.T) {
	h := quickSelectorHarness(t)
	h.click("Effort: medium")
	h.click("high")
	first := intentsOf[state.Call](h)
	if len(first) != 1 {
		t.Fatalf("calls = %d", len(first))
	}
	h.env.Window = "w2"
	h.frame()
	h.click("Effort: medium")
	h.click("low")
	h.env.Window = testWindow
	h.frame()
	first[0].Selector.Done <- errors.New("w1 effort refused")
	h.frame()
	if h.dock.notice.text != "w1 effort refused" {
		t.Fatalf("w1 failure lost after w2 wrote the same target: %q", h.dock.notice.text)
	}
}

func TestW11FileCompletionAt320(t *testing.T) {
	h := newHarness(t, Host{})
	h.minimumWindow()
	h.view.openThread("")
	h.focus()
	h.typeText("see @ma")
	searchReady(h, "src/main.go")
	requireCompletionAboveDock(t, h, "main.go")
}

func TestW11EffortSupportLossEnterSends(t *testing.T) {
	h := openEffortSupportLoss(t, "")
	h.press(key.NameReturn, 0)
	if h.dock.selectors.isOpen() {
		t.Fatal("invalid effort popup still owns input after Enter")
	}
	sends := intentsOf[state.Send](h)
	enqueues := intentsOf[state.Enqueue](h)
	if len(sends) != 1 || len(enqueues) != 0 {
		t.Fatalf("idle Enter: sends=%d enqueues=%d, want 1/0", len(sends), len(enqueues))
	}
	if sends[0].Draft.Text != "effort support lost" {
		t.Fatalf("sent text = %q, want %q", sends[0].Draft.Text, "effort support lost")
	}
	if calls := intentsOf[state.Call](h); len(calls) != 0 {
		t.Fatalf("stale selector produced calls = %+v", calls)
	}
	h.frame()
	if h.shows("high") {
		t.Fatal("effort selector still open after submit")
	}
}

func TestW11EffortSupportLossAltEnterEnqueues(t *testing.T) {
	h := openEffortSupportLoss(t, "turn-1")
	h.press(key.NameReturn, key.ModAlt)
	if h.dock.selectors.isOpen() {
		t.Fatal("invalid effort popup still owns input after Enter")
	}
	sends := intentsOf[state.Send](h)
	enqueues := intentsOf[state.Enqueue](h)
	if len(enqueues) != 1 || len(sends) != 0 {
		t.Fatalf("running Alt+Enter: sends=%d enqueues=%d, want 0/1", len(sends), len(enqueues))
	}
	if enqueues[0].Draft.Text != "effort support lost" {
		t.Fatalf("enqueued text = %q, want %q", enqueues[0].Draft.Text, "effort support lost")
	}
	if calls := intentsOf[state.Call](h); len(calls) != 0 {
		t.Fatalf("stale selector produced calls = %+v", calls)
	}
	h.frame()
	if h.shows("high") {
		t.Fatal("effort selector still open after submit")
	}
}

func openEffortSupportLoss(t *testing.T, turn string) *harness {
	t.Helper()
	h := quickSelectorHarness(t)
	h.view.threads[testThreadKey].ActiveTurn = turn
	h.frame()
	h.typeText("effort support lost")
	h.click("Effort: medium")
	if !h.shows("high") {
		t.Fatal("effort popup did not open")
	}
	h.view.endpoints[0].Models[0].SupportedReasoningEfforts = nil
	return h
}

func TestW11EffortSupportLossReturnsFocusFromPill(t *testing.T) {
	h := openEffortAX(t, "")
	removeEfforts(t, h)
	requireMessageFocus(t, h)
	h.press(key.NameReturn, 0)
	sends := intentsOf[state.Send](h)
	if len(sends) != 1 || sends[0].Draft.Text != "effort support lost" {
		t.Fatalf("Return after pill focus loss: %+v", h.intents)
	}
}

func TestW11EffortSupportLossReturnsFocusFromOption(t *testing.T) {
	h := openEffortAX(t, "turn-1")
	focusSelector(t, h, h.ax.Find(t, "high", platform.RoleMenuItem))
	removeEfforts(t, h)
	requireMessageFocus(t, h)
	h.press(key.NameReturn, key.ModAlt)
	enqueues := intentsOf[state.Enqueue](h)
	if len(enqueues) != 1 || enqueues[0].Draft.Text != "effort support lost" {
		t.Fatalf("Alt+Enter after option focus loss: %+v", h.intents)
	}
}

func TestW11FocusedEffortOptionDisappearsReturnsFocus(t *testing.T) {
	h := openEffortAX(t, "")
	focusSelector(t, h, h.ax.Find(t, "high", platform.RoleMenuItem))
	h.view.endpoints[0].Models[0].SupportedReasoningEfforts = h.view.endpoints[0].Models[0].SupportedReasoningEfforts[:2]
	h.frame()
	h.frame()
	if h.dock.selectors.isOpen() || h.shows("high") {
		t.Fatal("effort selector still open after focused high disappeared")
	}
	requireMessageFocus(t, h)
	h.press(key.NameReturn, 0)
	sends := intentsOf[state.Send](h)
	if len(sends) != 1 || sends[0].Draft.Text != "effort support lost" {
		t.Fatalf("Return after focused high disappeared: %+v", h.intents)
	}
	if calls := intentsOf[state.Call](h); len(calls) != 0 {
		t.Fatalf("disappeared high produced calls = %+v", calls)
	}
}

func TestW11FocusedEffortOptionMoveKeepsFocus(t *testing.T) {
	h := openEffortAX(t, "")
	focusSelector(t, h, h.ax.Find(t, "high", platform.RoleMenuItem))
	supported := h.view.endpoints[0].Models[0].SupportedReasoningEfforts
	supported[0], supported[2] = supported[2], supported[0]
	supported[0].Description = "Very deep"
	h.press(key.NameReturn, 0)
	h.frame()
	if calls := intentsOf[state.Call](h); len(calls) != 0 {
		t.Fatalf("moved high produced calls = %+v", calls)
	}
	if sends := intentsOf[state.Send](h); len(sends) != 0 {
		t.Fatalf("moved high produced sends = %+v", sends)
	}
	if !h.dock.selectors.isOpen() || !h.shows("high") {
		t.Fatal("effort selector closed after high moved")
	}
	high := h.ax.Find(t, "high", platform.RoleMenuItem)
	if h.ax.Tree.Snapshot().Focus() != high.ID {
		t.Fatalf("focus = %q, want moved high %q", h.ax.Tree.Snapshot().Focus(), high.ID)
	}
}

func TestW11FocusedModelOptionMoveRevealsAndSelects(t *testing.T) {
	h := quickSelectorHarness(t)
	h.ax = accesstest.New()
	models := make([]rpc.Model, 30)
	models[0] = rpc.Model{ID: "kept-model", DisplayName: "Kept model", Provider: "test"}
	for i := 1; i < len(models); i++ {
		models[i] = rpc.Model{ID: fmt.Sprintf("model-%02d", i), DisplayName: fmt.Sprintf("Model %02d", i), Provider: "test"}
	}
	h.view.endpoints[0].Models = models
	h.view.threads[testThreadKey].Model = "kept-model"
	const draft = "Keep this draft while choosing a model"
	h.typeText(draft)
	if h.text() != draft {
		t.Fatal("the composer did not accept a sendable draft")
	}
	pill := h.ax.Find(t, "Model: kept-model", platform.RoleButton)
	focusSelector(t, h, pill)
	h.ax.Request(t, pill, platform.ActionActivate)
	h.frame()
	h.frame()
	if !h.dock.selectors.isOpen() || !h.shows("Kept model") {
		t.Fatal("model selector did not open on Kept model")
	}
	original := h.ax.Find(t, "Kept model", platform.RoleMenuItem)
	focusSelector(t, h, original)
	kept := models[0]
	copy(models[:24], models[1:25])
	models[24] = kept
	h.frame()
	h.frame()
	if !h.shows("Kept model") {
		t.Fatal("focused Kept model is not visible after moving past the viewport")
	}
	node := h.ax.Find(t, "Kept model", platform.RoleMenuItem)
	h.requireInWindow(node.Name, node.Bounds)
	if node.ID != original.ID || h.ax.Tree.Snapshot().Focus() != original.ID {
		t.Fatalf("moved option %q, focus %q, want original %q", node.ID, h.ax.Tree.Snapshot().Focus(), original.ID)
	}
	h.router.Queue(key.Event{Name: key.NameReturn, State: key.Press})
	h.frame()
	h.router.Queue(key.Event{Name: key.NameReturn, State: key.Release})
	h.frame()
	h.frame()
	requireFocusedModelWrite(t, h)
	if got := h.text(); got != draft {
		t.Fatalf("choosing a model changed the draft: got %q, want %q", got, draft)
	}
}

func requireFocusedModelWrite(t *testing.T, h *harness) {
	t.Helper()
	calls := intentsOf[state.Call](h)
	if len(calls) != 1 || calls[0].Method != "config/batchWrite" || calls[0].Endpoint != testEndpoint {
		t.Fatalf("Return press+release produced calls = %+v, want one model write", calls)
	}
	batch, ok := calls[0].Params.(settingBatch)
	want := settingEdit{KeyPath: "model", Value: "kept-model", MergeStrategy: "replace"}
	if !ok || len(batch.Edits) != 1 || batch.Edits[0] != want {
		t.Fatalf("Return press+release selected %+v, want only model=kept-model", calls[0].Params)
	}
	if sends := intentsOf[state.Send](h); len(sends) != 0 {
		t.Fatalf("moved Kept model produced sends = %+v", sends)
	}
	if enqueues := intentsOf[state.Enqueue](h); len(enqueues) != 0 {
		t.Fatalf("moved Kept model produced enqueues = %+v", enqueues)
	}
}

func TestW11EffortOptionLossKeepsExternalFocus(t *testing.T) {
	h := openEffortAX(t, "")
	model := h.ax.Find(t, "Model: claude-sonnet-4", platform.RoleButton)
	focusSelector(t, h, model)
	h.view.endpoints[0].Models[0].SupportedReasoningEfforts = h.view.endpoints[0].Models[0].SupportedReasoningEfforts[:2]
	h.frame()
	h.frame()
	if h.ax.Tree.Snapshot().Focus() != model.ID {
		t.Fatalf("external Model focus moved to %q", h.ax.Tree.Snapshot().Focus())
	}
	if !h.dock.selectors.isOpen() || !h.shows("low") || h.shows("high") {
		t.Fatal("effort selector did not stay open without high after external focus loss")
	}
	if calls := intentsOf[state.Call](h); len(calls) != 0 {
		t.Fatalf("high loss with external focus produced calls = %+v", calls)
	}
}

func TestW11EffortSupportLossKeepsUnrelatedFocus(t *testing.T) {
	h := openEffortAX(t, "")
	model := h.ax.Find(t, "Model: claude-sonnet-4", platform.RoleButton)
	focusSelector(t, h, model)
	removeEfforts(t, h)
	if h.ax.Tree.Snapshot().Focus() != model.ID {
		t.Fatalf("unrelated Model focus moved to %q", h.ax.Tree.Snapshot().Focus())
	}
}

func TestW11NoEndpointReturnsFocusFromPill(t *testing.T) {
	h := openEffortAX(t, "")
	h.view.endpoints = nil
	h.frame()
	h.frame()
	requireMessageFocus(t, h)
}

func focusSelector(t *testing.T, h *harness, node platform.SemanticNode) {
	t.Helper()
	h.ax.Request(t, node, platform.ActionFocus)
	h.frame()
	h.frame()
	if h.ax.Tree.Snapshot().Focus() != node.ID {
		t.Fatalf("%s did not receive focus", node.Name)
	}
}

func openEffortAX(t *testing.T, turn string) *harness {
	t.Helper()
	h := quickSelectorHarness(t)
	h.ax = accesstest.New()
	h.view.threads[testThreadKey].ActiveTurn = turn
	h.frame()
	h.typeText("effort support lost")
	pill := h.ax.Find(t, "Effort: medium", platform.RoleButton)
	focusSelector(t, h, pill)
	h.ax.Request(t, pill, platform.ActionActivate)
	h.frame()
	h.frame()
	if !h.shows("high") {
		t.Fatal("effort popup did not open")
	}
	return h
}

func removeEfforts(t *testing.T, h *harness) {
	t.Helper()
	h.view.endpoints[0].Models[0].SupportedReasoningEfforts = nil
	h.frame()
	h.frame()
	if h.dock.selectors.isOpen() || h.shows("high") {
		t.Fatal("effort selector still open after support loss")
	}
}

func requireMessageFocus(t *testing.T, h *harness) {
	t.Helper()
	field := h.ax.Find(t, "Message", platform.RoleTextField)
	if h.ax.Tree.Snapshot().Focus() != field.ID {
		t.Fatalf("focus = %q, want Message %q", h.ax.Tree.Snapshot().Focus(), field.ID)
	}
	if !h.router.Source().Focused(h.dock.FocusTag()) {
		t.Fatal("Message editor does not hold keyboard focus")
	}
}
