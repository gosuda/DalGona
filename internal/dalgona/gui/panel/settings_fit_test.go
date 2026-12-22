//go:build gui

package panel

import (
	"image"
	"slices"
	"strings"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/op"

	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func reviewedSettingsPayload() map[string]any {
	return map[string]any{"version": originalRevision, "settings": []settingRow{
		{Key: "approval", Value: "ask", Options: []any{"auto", "yolo", "ask"}},
		{Key: "verbosity", Value: "medium", Options: []any{"low", "medium", "high"}},
		{Key: "icons", Value: "auto", Options: []any{"auto", "unicode", "nerd"}},
	}}
}

func reorderedSettingsPayload() map[string]any {
	return map[string]any{"version": originalRevision, "settings": []settingRow{
		{Key: keyIcons, Value: "auto", Options: []any{"nerd", "auto", "unicode"}},
		{Key: keyStatusHide, Value: []string{"cost", "sandbox"}, Options: []any{"queue", "model", "mark", "effort", "context", "cost", "folder", "approval", "sandbox"}},
		{Key: keyVerbosity, Value: "low", Options: []any{"high", "low", "medium"}},
		{Key: keyApproval, Value: "ask", Options: []any{"yolo", "ask", "auto"}},
	}}
}

type settingsRadio struct {
	bounds  image.Rectangle
	checked bool
}

func radioNodes(h *harness, label string) []settingsRadio {
	var out []settingsRadio
	for _, n := range h.nodes {
		if n.Desc.Class == semantic.RadioButton && n.Desc.Label == label {
			out = append(out, settingsRadio{bounds: n.Desc.Bounds, checked: n.Desc.Selected})
		}
	}
	return out
}

func assertRadioInViewport(t *testing.T, label string, n settingsRadio, viewport image.Rectangle) {
	t.Helper()
	if n.bounds.Empty() || !n.bounds.In(viewport) {
		t.Errorf("%q bounds %v are not wholly within the measured Settings viewport %v at 900x600 before any input", label, n.bounds, viewport)
	}
}

func verifyReviewedRadios(t *testing.T, h *harness, viewport image.Rectangle) {
	t.Helper()
	want := []struct {
		label   string
		checked bool
	}{
		{"No prompts", false},
		{"Ask", true},
		{"Low", false},
		{"Medium", true},
		{"High", false},
		{"Unicode", false},
		{"Nerd", false},
	}
	for _, w := range want {
		nodes := radioNodes(h, w.label)
		if len(nodes) != 1 {
			t.Fatalf("%q radio choices = %d, want 1", w.label, len(nodes))
		}
		n := nodes[0]
		if n.checked != w.checked {
			t.Errorf("%q checked = %t, want %t", w.label, n.checked, w.checked)
		}
		assertRadioInViewport(t, w.label, n, viewport)
	}
	autos := radioNodes(h, "Auto")
	if len(autos) != 2 {
		t.Fatalf("Auto radio choices = %d, want approval and icons", len(autos))
	}
	if autos[0].checked || !autos[1].checked {
		t.Fatalf("Auto checked = [%t %t], want approval unchecked and icons checked", autos[0].checked, autos[1].checked)
	}
	for _, n := range autos {
		assertRadioInViewport(t, "Auto", n, viewport)
	}
}

func requireSettingsGroupsOrdered(t *testing.T, h *harness) {
	t.Helper()
	autos := radioNodes(h, "Auto")
	if len(autos) != 2 {
		t.Fatalf("Auto radio choices = %d, want approval and icons", len(autos))
	}
	ask := radioNodes(h, "Ask")[0].bounds
	low := radioNodes(h, "Low")[0].bounds
	high := radioNodes(h, "High")[0].bounds
	if ask.Min.Y >= low.Min.Y || high.Max.Y > autos[1].bounds.Min.Y {
		t.Fatal("Approval, Verbosity and Icons groups are not ordered without overlap at 900x600")
	}
}

func requireSettingsOffersOrdered(t *testing.T, h *harness) {
	t.Helper()
	var got []string
	for _, n := range h.nodes {
		if n.Desc.Class == semantic.RadioButton {
			got = append(got, n.Desc.Label)
		}
	}
	want := []string{"Auto", "No prompts", "Ask", "Low", "Medium", "High", "Auto", "Unicode", "Nerd"}
	if !slices.Equal(got, want) {
		t.Fatalf("Settings radio order = %v, want %v", got, want)
	}
}

func TestSettingsReviewedFixtureFitsAt900x600(t *testing.T) {
	h := settingsPanelWithPayload(t, reviewedSettingsPayload())
	h.size, h.textScale = image.Pt(900, 600), 1
	h.settle()
	verifyReviewedRadios(t, h, settingsScrollViewport(t, h))
	requireSettingsOffersOrdered(t, h)
	requireSettingsGroupsOrdered(t, h)
}

func scrollSettingsTo(t *testing.T, h *harness, label string) {
	t.Helper()
	save, ok := h.button("Save")
	if !ok {
		t.Fatal("no Save action to bound the Settings body")
	}
	body := image.Rectangle{Max: image.Pt(h.size.X, save.Desc.Bounds.Min.Y)}
	for range 48 {
		if nodes := radioNodes(h, label); len(nodes) != 0 && nodes[0].bounds.Overlaps(body) && !nodes[0].bounds.Empty() {
			return
		}
		h.router.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: f32.Pt(float32(h.size.X)/2, float32(body.Dy())/2), Scroll: f32.Pt(0, 32)})
		h.frame()
	}
	t.Fatalf("cannot scroll %q into the Settings body at %v among %q", label, h.size, h.labels())
}

func showSettingsError(t *testing.T, h *harness, text string) {
	t.Helper()
	view := settingsScrollViewport(t, h)
	for range 48 {
		delta := float32(24)
		if n, ok := h.nodeLabel(text); ok && !n.Desc.Bounds.Empty() {
			if n.Desc.Bounds.In(view) {
				return
			}
			delta = float32(n.Desc.Bounds.Max.Y - view.Max.Y)
			if n.Desc.Bounds.Min.Y < view.Min.Y {
				delta = float32(n.Desc.Bounds.Min.Y - view.Min.Y)
			}
		}
		h.router.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: f32.Pt(float32(view.Min.X+view.Max.X)/2, float32(view.Min.Y+view.Max.Y)/2), Scroll: f32.Pt(0, delta)})
		h.frame()
	}
	t.Fatalf("could not reveal complete %q within %v among %q", text, view, h.labels())
}

func isPanelScrollViewport(n input.SemanticNode, bottom int) bool {
	return n.Desc.Class != semantic.Editor && n.Desc.Gestures&input.ScrollGesture != 0 && n.Desc.Bounds.Min.Y > 0 && n.Desc.Bounds.Max.Y <= bottom
}

func settingsScrollViewport(t *testing.T, h *harness) image.Rectangle {
	t.Helper()
	save, ok := h.button("Save")
	if !ok {
		t.Fatalf("no Save action to bound the Settings scroll viewport among %q", h.labels())
	}
	bottom := save.Desc.Bounds.Min.Y
	if closeButton, ok := h.button("Close"); ok {
		bottom = min(bottom, closeButton.Desc.Bounds.Min.Y)
	}
	return panelScrollViewport(t, h, bottom)
}

func panelScrollViewport(t *testing.T, h *harness, bottom int) image.Rectangle {
	t.Helper()
	var viewport image.Rectangle
	for _, n := range h.nodes {
		if !isPanelScrollViewport(n, bottom) {
			continue
		}
		b := n.Desc.Bounds
		if viewport.Empty() {
			viewport = b
			continue
		}
		if b != viewport {
			t.Fatalf("multiple measured panel scroll viewports %v and %v above footer y=%d at %v", viewport, b, bottom, h.size)
		}
	}
	if viewport.Empty() {
		t.Fatalf("no measured panel scroll viewport above footer y=%d at %v", bottom, h.size)
	}
	return viewport
}

func rawSettingsBound(h *harness, node platform.SemanticNode) image.Rectangle {
	class := semantic.Button
	if node.Role == platform.RoleRadioButton {
		class = semantic.RadioButton
	}
	if node.Role == platform.RoleCheckBox {
		class = semantic.CheckBox
	}
	if node.Role == platform.RoleTextField || node.Role == platform.RoleSecureField {
		class = semantic.Editor
	}
	for _, n := range h.nodes {
		if n.Desc.Class == class && n.Desc.Label == node.Name && n.Desc.Bounds.Overlaps(node.Bounds) {
			return n.Desc.Bounds
		}
	}
	return image.Rectangle{}
}

func settingsBoundDump(h *harness) string {
	var dump strings.Builder
	for _, n := range h.nodes {
		if n.Desc.Class != semantic.RadioButton && n.Desc.Class != semantic.Button && n.Desc.Class != semantic.CheckBox && n.Desc.Class != semantic.Editor {
			continue
		}
		dump.WriteString(n.Desc.Label)
		dump.WriteString(" ")
		dump.WriteString(n.Desc.Bounds.String())
		dump.WriteString("\n")
	}
	if dump.Len() == 0 {
		return "(no control bounds)"
	}
	return dump.String()
}

func focusedSettingsRing(h *harness, node platform.SemanticNode, bounds image.Rectangle) image.Rectangle {
	gtx := h.gtx(new(op.Ops))
	if node.Role == platform.RoleCheckBox {
		offset := chrome.Dp(gtx, theme.FocusOffset)
		track := chrome.Dp(gtx, theme.ScrollTrackWidth)
		return image.Rect(bounds.Min.X+offset, bounds.Min.Y+offset, bounds.Max.X-track-offset, bounds.Max.Y-offset)
	}
	return bounds.Inset(-chrome.FocusOutset(gtx))
}

func assertFocusedSettingsInView(t *testing.T, h *harness) platform.SemanticNode {
	t.Helper()
	snapshot := h.ax.Tree.Snapshot()
	node, ok := snapshot.Node(snapshot.Focus())
	if !ok || node.Bounds.Empty() {
		t.Fatalf("focused Settings control %v has no visible bounds at %v\n%s", snapshot.Focus(), h.size, settingsBoundDump(h))
	}
	view := settingsScrollViewport(t, h)
	if node.Name == "Save" || node.Name == "Close" {
		view = image.Rectangle{Max: h.size}
	}
	bounds := rawSettingsBound(h, node)
	ring := focusedSettingsRing(h, node, bounds)
	view = view.Intersect(image.Rectangle{Max: h.size})
	if bounds.Empty() || ring.Empty() || !bounds.In(view) || !ring.In(view) {
		t.Fatalf("focused Settings %q bounds %v focus ring %v not within %v\n%s", node.Name, bounds, ring, view, settingsBoundDump(h))
	}
	return node
}

func TestSettingsCompactRetainsEveryChoiceAt320x320(t *testing.T) {
	h := settingsPanelWithPayload(t, reviewedSettingsPayload())
	h.size, h.textScale = image.Pt(320, 320), 2
	h.settle()
	if nodes := radioNodes(h, "Auto"); len(nodes) == 0 || nodes[0].bounds.Empty() {
		t.Fatalf("first Approval choice missing at 320x320 before scrolling: %q", h.labels())
	}
	for _, label := range []string{"No prompts", "Ask", "Low", "Medium", "High", "Unicode", "Nerd"} {
		scrollSettingsTo(t, h, label)
	}
	nerd := radioNodes(h, "Nerd")
	if len(nerd) != 1 || nerd[0].checked {
		t.Fatalf("last Icons choice after scrolling = %+v, want one unchecked Nerd", nerd)
	}
}

type settingsFocus struct {
	name    string
	checked bool
}

func recordSettingsTabSequence(t *testing.T, h *harness, want []settingsFocus) []settingsFocus {
	t.Helper()
	var sequence []settingsFocus
	for range 2 * (len(want) + 2) {
		h.press(key.NameTab, 0)
		if h.focused(&h.outside) {
			t.Fatalf("Tab escaped the Settings panel after %v", sequence)
		}
		node := assertFocusedSettingsInView(t, h)
		sequence = append(sequence, settingsFocus{name: node.Name, checked: node.Checked})
	}
	return sequence
}

func containsTabCycle(sequence, want []settingsFocus) bool {
	for start := range sequence {
		if start+len(want) <= len(sequence) && slices.Equal(sequence[start:start+len(want)], want) {
			return true
		}
	}
	return false
}

func TestSettingsKeyboardReachesLastChoiceCloseAndWrapsAt320x320(t *testing.T) {
	h := settingsPanelWithPayload(t, reorderedSettingsPayload())
	h.size, h.textScale = image.Pt(320, 320), 2
	h.ax = accesstest.New()
	h.settle()
	want := []settingsFocus{
		{"Nerd", false},
		{"Auto", true},
		{"Unicode", false},
		{"Queue", false},
		{"Product mark", false},
		{"Effort", false},
		{"Context", false},
		{"Cost", true},
		{"Folder", false},
		{"Approval", false},
		{"Sandbox", true},
		{"High", false},
		{"Low", true},
		{"Medium", false},
		{"No prompts", false},
		{"Ask", true},
		{"Auto", false},
		{"Endpoints", false},
		{"MCP servers", false},
		{"Failure reporting", false},
		{"Save", false},
		{"Close", false},
	}
	sequence := recordSettingsTabSequence(t, h, want)
	cycle := append(slices.Clone(want), want[0])
	if !containsTabCycle(sequence, cycle) {
		t.Fatalf("Tab sequence %v never followed the reordered payload through Close and back to %q, want cycle %v", sequence, want[0].name, cycle)
	}
}

func attemptBusySettingsEdits(t *testing.T, h *harness) {
	t.Helper()
	h.choose("Day")
	h.clickNode(semantic.CheckBox, "Review edits")
	day := h.ax.Find(t, "Day", platform.RoleRadioButton)
	review := h.ax.Find(t, "Review edits", platform.RoleCheckBox)
	if day.Checked || !day.Disabled || review.Checked || !review.Disabled {
		t.Fatalf("busy edits changed selection: Day checked=%t disabled=%t, Review edits checked=%t disabled=%t", day.Checked, day.Disabled, review.Checked, review.Disabled)
	}
	h.typeInto(&h.panels.settings.roots, "/tmp/busy")
	if got := h.panels.settings.roots.Text(); got != "" {
		t.Fatalf("busy roots edit changed field to %q", got)
	}
	h.choose("box Connected")
	if got := h.panels.settings.endpoint; got != local {
		t.Fatalf("busy picker changed endpoint to %q", got)
	}
}

func requireSettingsRetryAfterBusyFailure(t *testing.T, h *harness) {
	t.Helper()
	if h.closed != 0 {
		t.Fatalf("failed Settings save closed %d times, want 0", h.closed)
	}
	night := h.ax.Find(t, "Night", platform.RoleRadioButton)
	if !night.Checked || night.Disabled {
		t.Fatalf("failed save lost the submitted choice or stayed disabled: %+v", night)
	}
	h.choose("Day")
	h.click("Save")
	retry := h.call("config/batchWrite")
	got := params[batchWrite](t, retry)
	want := []settingEdit{replaceEdit("theme", "day")}
	if got.ExpectedVersion != originalRevision || !slices.Equal(got.Edits, want) {
		t.Fatalf("retry = %#v, want original version and %#v", got, want)
	}
	h.answer(retry, map[string]any{"status": "ok"})
	if h.closed != 1 {
		t.Fatalf("saved Settings closed %d times, want 1", h.closed)
	}
}

func TestSettingsFailedSaveKeepsKeyboardRetry(t *testing.T) {
	h := settingsPanelWithPayload(t, reviewedSettingsPayload())
	h.ax = accesstest.New()
	h.settle()
	h.choose("Nerd")
	h.focus(h.panels.settings.op.run.Tag())
	if got := assertFocusedSettingsInView(t, h); got.Name != "Save" {
		t.Fatalf("focus before submit = %q", got.Name)
	}
	h.press(key.NameReturn, 0)
	call := h.call("config/batchWrite")
	h.take()
	h.running(call)
	h.settle()
	h.fail(call, "disk full")
	if got := assertFocusedSettingsInView(t, h); got.Name != "Save" || got.Disabled {
		t.Fatalf("retry focus after failure = %q disabled=%v, want enabled Save", got.Name, got.Disabled)
	}
	h.press(key.NameSpace, 0)
	retry := params[batchWrite](t, h.call("config/batchWrite"))
	if h.closed != 0 || retry.ExpectedVersion != originalRevision || !slices.Equal(retry.Edits, []settingEdit{replaceEdit("icons", "nerd")}) {
		t.Fatalf("retry closed %d times and sent %+v, want the retained Icons edit", h.closed, retry)
	}
}

func TestSettingsBusySaveKeepsSaveNameAndSendsOnce(t *testing.T) {
	h := newHarness(t, endpointOf(local, "local", client.PhaseConnected), endpointOf(box, "box", client.PhaseConnected))
	h.open(shell.Route{Panel: "settings"})
	h.answer(h.call("dalgona/settings/read"), fullSettings(true))
	h.ax = accesstest.New()
	h.frame()
	h.choose("Night")
	h.click("Save")
	call := h.call("config/batchWrite")
	h.running(call)
	h.settle()
	save := h.ax.Find(t, "Save", platform.RoleButton)
	if !save.Disabled || save.Bounds.Empty() {
		t.Fatalf("busy Save = %+v, want the Save operation disabled in place", save)
	}
	if !strings.Contains(save.Description, "Saving") {
		t.Fatalf("busy Save description = %q, want the Saving progress", save.Description)
	}
	for _, n := range h.ax.Nodes {
		if n.Role == platform.RoleButton && n.Name == "Saving" {
			t.Fatal("busy Save was renamed to its progress text")
		}
	}
	h.want("Saving the settings")
	h.click("Save")
	if n := count(h.methods(), "config/batchWrite"); n != 1 {
		t.Fatalf("busy Save dispatched %d writes, want 1", n)
	}
	attemptBusySettingsEdits(t, h)
	h.fail(call, "disk full")
	requireSettingsRetryAfterBusyFailure(t, h)
}

func tabToSetting(t *testing.T, h *harness, label string) platform.SemanticNode {
	t.Helper()
	var focused platform.SemanticNode
	for range 90 {
		h.press(key.NameTab, 0)
		focused = assertFocusedSettingsInView(t, h)
		if focused.Name == label {
			return focused
		}
	}
	t.Fatalf("tabbing did not reach %q; last focused %q", label, focused.Name)
	return focused
}

func TestSettingsBoolDescriptionStaysWholeAt320x320BothScales(t *testing.T) {
	for _, scale := range []float32{1, 2} {
		h := settingsPanelWithPayload(t, fullSettings(true))
		h.size, h.textScale = image.Pt(320, 320), scale
		h.ax = accesstest.New()
		h.settle()
		for _, tc := range []struct{ label, description string }{
			{"Review edits", "Sends each edit's masked diff to the decider model."},
			{"Notifications", "Controls alerts for this endpoint. Desktop permission is separate."},
		} {
			focused := tabToSetting(t, h, tc.label)
			if focused.Description != tc.description {
				t.Fatalf("scale %v focused %q description %q, want %q with %q", scale, focused.Name, focused.Description, tc.label, tc.description)
			}
			showSettingsError(t, h, tc.description)
		}
	}
}

func requireSettingsDescriptionInView(t *testing.T, h *harness, description string) {
	t.Helper()
	view := settingsScrollViewport(t, h)
	node, ok := h.nodeLabel(description)
	bounds := image.Rectangle{}
	if ok {
		bounds = node.Desc.Bounds
	}
	if !ok || bounds.Empty() || !bounds.In(view) {
		t.Fatalf("Settings description %q bounds %v are not wholly within viewport %v at %v among %q", description, bounds, view, h.size, h.labels())
	}
}

func TestSettingsFocusSurvivesResizeAtDoubleText(t *testing.T) {
	const description = "Controls alerts for this endpoint. Desktop permission is separate."
	small, tall := image.Pt(320, 320), image.Pt(900, 1200)
	for _, tc := range []struct {
		label    string
		from, to image.Point
	}{
		{"Endpoints", tall, small},
		{"Notifications", tall, small},
		{"Memory", tall, small},
		{"Notifications", small, tall},
	} {
		t.Run(tc.label+tc.to.String(), func(t *testing.T) {
			h := settingsPanelWithPayload(t, fullSettings(true))
			h.size, h.textScale, h.ax = tc.from, 2, accesstest.New()
			h.settle()
			before := tabToSetting(t, h, tc.label)
			h.size = tc.to
			h.settle()
			h.settle()
			after := assertFocusedSettingsInView(t, h)
			if after.ID != before.ID || after.Name != tc.label || after.Description != before.Description {
				t.Fatalf("resize from %v to %v changed focus from %+v to %+v", tc.from, tc.to, before, after)
			}
			if tc.to == tall {
				requireSettingsDescriptionInView(t, h, description)
			}
			if tc.label == "Endpoints" {
				h.press(key.NameTab, key.ModShift)
				checkNotificationReturn(t, h, description)
			}
		})
	}
}

func checkNotificationReturn(t *testing.T, h *harness, description string) {
	t.Helper()
	focused := assertFocusedSettingsInView(t, h)
	if focused.Name != "Notifications" || focused.Description != description {
		t.Fatalf("Shift+Tab did not return to Notifications with its description: %+v", focused)
	}
	showSettingsError(t, h, description)
}
