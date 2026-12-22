//go:build gui

package preferences

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"image"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"gioui.org/io/key"
	"gioui.org/io/semantic"
	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func settingsCases() []cases.Case {
	return []cases.Case{
		{Component: 25, Route: "settings", State: "ready", Step: "shortcut", Exercise: openSettings},
		{Component: 25, Route: "settings", State: "focused", Step: "tab", Exercise: focusApproval},
		{Component: 25, Route: "settings", State: "dirty", Step: "enter", Exercise: func(t *testing.T, r *guitest.Rig) { changeApproval(t, r, readySettings) }},
		{Component: 25, Route: "settings", State: "saving", Step: "save", Scene: guitest.Scene{Setup: func(f *guitest.Fixture) error {
			f.Handlers["config/batchWrite"] = pending
			return nil
		}}, Exercise: func(t *testing.T, r *guitest.Rig) {
			changeApproval(t, r, readySettings)
			require(t, r.Click("Save"))
			require(t, r.WaitBusy("Save", "Saving"))
			dialog(t, r, "Settings")
			save := r.Access.Find(t, "Save", platform.RoleButton)
			if !save.Disabled || save.Bounds.Empty() {
				t.Fatal("in-flight Save did not expose disabled progress")
			}
			if has(r, "Saving", platform.RoleButton) {
				t.Fatal("in-flight Save exposed a separate Saving button")
			}
			if save.Description != "Saving" {
				t.Fatalf("Save has no accessible progress: %+v", save)
			}
		}},
		{Component: 25, Route: "settings", State: "conflict", Step: "reload", Scene: guitest.Scene{Setup: settingsWrite(&rpc.RPCError{Code: rpc.CodeInvalidRequest, Message: "stale version"})}, Exercise: conflict},
		{Component: 25, Route: "settings", State: "saved", Step: "refresh", Scene: guitest.Scene{Setup: settingsWrite(nil)}, Exercise: saved},
		{Component: 25, Route: "settings", State: "save-failed", Step: "retain-edit", Scene: guitest.Scene{Setup: reply("config/batchWrite", nil, &rpc.RPCError{Code: rpc.CodeInternal, Message: "configuration is read-only"})}, Exercise: failedSave},
		{Component: 25, Route: "settings", State: "read-failed", Step: "retry-offered", Scene: guitest.Scene{Panel: "settings", Label: "Unable to read the settings", Setup: reply("dalgona/settings/read", nil, errors.New("settings file unavailable"))}, Exercise: func(t *testing.T, r *guitest.Rig) {
			dialog(t, r, "Settings")
			retry := button(t, r, "Try again")
			assertFocusedSettingInView(t, r, retry)
			if r.Access.Tree.Snapshot().Focus() != retry.ID {
				t.Fatalf("read failure left focus away from the retry action at %v", r.Size)
			}
			if !r.Access.Find(t, "Save", platform.RoleButton).Disabled {
				t.Fatal("Save enabled without a settings version")
			}
		}},
	}
}

type settingsChoice struct {
	value   string
	label   string
	checked bool
}

type settingsGroup struct {
	key     string
	choices []settingsChoice
}

var readySettings = []settingsGroup{
	{key: "approval", choices: []settingsChoice{
		{value: "auto", label: "Auto"},
		{value: "yolo", label: "No prompts"},
		{value: "ask", label: "Ask", checked: true},
	}},
	{key: "verbosity", choices: []settingsChoice{
		{value: "low", label: "Low"},
		{value: "medium", label: "Medium", checked: true},
		{value: "high", label: "High"},
	}},
	{key: "icons", choices: []settingsChoice{
		{value: "auto", label: "Auto", checked: true},
		{value: "unicode", label: "Unicode"},
		{value: "nerd", label: "Nerd"},
	}},
}

var writeSettings = []settingsGroup{
	{key: "approval", choices: []settingsChoice{
		{value: "auto", label: "Auto"},
		{value: "ask", label: "Ask", checked: true},
	}},
	{key: "verbosity", choices: []settingsChoice{
		{value: "low", label: "Low"},
		{value: "medium", label: "Medium", checked: true},
		{value: "high", label: "High"},
	}},
}

func openSettings(t *testing.T, r *guitest.Rig) {
	t.Helper()
	openSettingsWith(t, r, readySettings)
}

func openSettingsWith(t *testing.T, r *guitest.Rig, groups []settingsGroup) platform.NodeID {
	t.Helper()
	require(t, r.Key(",", key.ModShortcut))
	require(t, r.Wait("Endpoint: Local", "Approval", "Auto"))
	dialog(t, r, "Settings")
	save := button(t, r, "Save")
	first := settingRadio(t, r, groups[0], groups[0].choices[0])
	assertFirstChoiceAboveSave(t, r, groups, first, save)
	if r.Size == image.Pt(900, 600) && r.Metric.PxPerSp == 1 {
		assertChoicesAboveSave(t, r, groups)
		assertExactSettingOffers(t, r, groups)
	}
	if r.Size == image.Pt(320, 320) && r.Metric.PxPerSp == 2 {
		assertCompactSettings(t, r, groups, first)
	}
	return first.ID
}

func assertFirstChoiceAboveSave(t *testing.T, r *guitest.Rig, groups []settingsGroup, first platform.SemanticNode, save platform.SemanticNode) {
	t.Helper()
	view := body(t, r)
	raw := rawFocusedSettingBounds(r, first)
	if first.Checked || first.Bounds.Empty() || raw.Empty() || !raw.In(view) || raw.Max.Y > save.Bounds.Min.Y {
		t.Fatalf("expected unselected first %s choice %q wholly in body viewport %v above Save, got access %+v raw %v", groups[0].key, groups[0].choices[0].label, view, first, raw)
	}
}

func assertCompactSettings(t *testing.T, r *guitest.Rig, groups []settingsGroup, first platform.SemanticNode) {
	t.Helper()
	finalGroup := groups[len(groups)-1]
	final := finalGroup.choices[len(finalGroup.choices)-1]
	revealed := reveal(t, r, final.label, platform.RoleRadioButton)
	if !isSettingRadio(revealed, finalGroup.key, final) || revealed.Checked != final.checked || !revealed.Bounds.In(body(t, r)) {
		t.Fatalf("expected revealed final %s choice %q in compact Settings, got %+v", finalGroup.key, final.label, revealed)
	}
	tabWrapFromClose(t, r, first.ID)
}

func assertChoicesAboveSave(t *testing.T, r *guitest.Rig, groups []settingsGroup) {
	t.Helper()
	view := body(t, r)
	for _, group := range groups {
		for _, choice := range group.choices {
			n := settingRadio(t, r, group, choice)
			raw := rawFocusedSettingBounds(r, n)
			if n.Disabled || n.Bounds.Empty() || raw.Empty() || !raw.In(view) {
				t.Fatalf("expected %s choice %q wholly within measured body viewport %v at %v before any input, got access %+v raw %v", group.key, choice.label, view, r.Size, n, raw)
			}
			if n.Checked != choice.checked {
				t.Fatalf("%s choice %q checked=%t, want %t", group.key, choice.label, n.Checked, choice.checked)
			}
		}
	}
}

func assertExactSettingOffers(t *testing.T, r *guitest.Rig, groups []settingsGroup) {
	t.Helper()
	var want []string
	for _, group := range groups {
		for _, choice := range group.choices {
			want = append(want, group.key+"/"+choice.value)
		}
	}
	var got []string
	for i := range r.Access.Nodes {
		n := r.Access.Nodes[i]
		if n.Role != platform.RoleRadioButton {
			continue
		}
		idx := strings.Index(string(n.ID), "/setting/")
		if idx < 0 {
			continue
		}
		got = append(got, string(n.ID)[idx+len("/setting/"):])
	}
	if !slices.Equal(got, want) {
		t.Fatalf("Settings offers = %v, want %v", got, want)
	}
}

func settingRadio(t *testing.T, r *guitest.Rig, group settingsGroup, choice settingsChoice) platform.SemanticNode {
	t.Helper()
	var found platform.SemanticNode
	count := 0
	for i := range r.Access.Nodes {
		n := r.Access.Nodes[i]
		if isSettingRadio(n, group.key, choice) {
			found = n
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected one %s radio %q in Settings, got %d", group.key, choice.label, count)
	}
	return found
}

func isSettingRadio(n platform.SemanticNode, key string, choice settingsChoice) bool {
	return n.Role == platform.RoleRadioButton && n.Name == choice.label && strings.HasSuffix(string(n.ID), "/setting/"+key+"/"+choice.value)
}

func nodePresent(r *guitest.Rig, id platform.NodeID) bool {
	for i := range r.Access.Nodes {
		n := &r.Access.Nodes[i]
		if n.ID == id && !n.Bounds.Empty() && n.Bounds.In(image.Rectangle{Max: r.Size}) {
			return true
		}
	}
	return false
}

func focusApproval(t *testing.T, r *guitest.Rig) {
	t.Helper()
	focusSettings(t, r, readySettings)
}

func focusedSettingClass(role platform.Role) (semantic.ClassOp, bool) {
	if role == platform.RoleRadioButton {
		return semantic.RadioButton, true
	}
	if role == platform.RoleCheckBox {
		return semantic.CheckBox, true
	}
	return semantic.Button, role == platform.RoleButton
}

func focusedOverlapArea(a, b image.Rectangle) int {
	overlap := a.Intersect(b)
	if overlap.Empty() {
		return 0
	}
	return overlap.Dx() * overlap.Dy()
}

func rawFocusedSettingBounds(r *guitest.Rig, node platform.SemanticNode) image.Rectangle {
	class, ok := focusedSettingClass(node.Role)
	if !ok {
		return image.Rectangle{}
	}
	var bounds image.Rectangle
	bestArea := 0
	for i := range r.Nodes {
		candidate := r.Nodes[i]
		if candidate.Desc.Class != class || candidate.Desc.Label != node.Name {
			continue
		}
		if area := focusedOverlapArea(candidate.Desc.Bounds, node.Bounds); area > bestArea {
			bestArea = area
			bounds = candidate.Desc.Bounds
		}
	}
	return bounds
}

func focusedSettingView(t *testing.T, r *guitest.Rig, node platform.SemanticNode) image.Rectangle {
	t.Helper()
	if node.Name == "Save" || node.Name == "Close" {
		return image.Rectangle{Max: r.Size}
	}
	return body(t, r)
}

func focusedSettingRing(r *guitest.Rig, node platform.SemanticNode, bounds image.Rectangle) image.Rectangle {
	gtx := layout.Context{Metric: r.Metric}
	if node.Role == platform.RoleCheckBox || node.Role == platform.RoleButton && node.Bounds.Min.X > bounds.Min.X {
		offset := chrome.Dp(gtx, theme.FocusOffset)
		track := chrome.Dp(gtx, theme.ScrollTrackWidth)
		return image.Rect(bounds.Min.X+offset, bounds.Min.Y+offset, bounds.Max.X-track-offset, bounds.Max.Y-offset)
	}
	return bounds.Inset(-chrome.FocusOutset(gtx))
}

func assertFocusedSettingInView(t *testing.T, r *guitest.Rig, node platform.SemanticNode) {
	t.Helper()
	if _, ok := focusedSettingClass(node.Role); !ok {
		return
	}
	bounds := rawFocusedSettingBounds(r, node)
	ring := focusedSettingRing(r, node, bounds)
	view := focusedSettingView(t, r, node)
	window := image.Rectangle{Max: r.Size}
	if bounds.Empty() || !bounds.In(view) || ring.Empty() || !ring.In(view) {
		t.Fatalf("focused setting %v %q (%v) access bounds %v window %v raw bounds %v focus ring %v view %v", node.Role, node.Name, node.ID, node.Bounds, window, bounds, ring, view)
	}
}

func tabWrapFromClose(t *testing.T, r *guitest.Rig, firstID platform.NodeID) {
	t.Helper()
	closeButton := button(t, r, "Close")
	r.Access.Request(t, closeButton, platform.ActionFocus)
	require(t, r.Advance(0))
	closeButton = button(t, r, "Close")
	if r.Access.Tree.Snapshot().Focus() != closeButton.ID {
		t.Fatal("Close did not receive focus before Tab")
	}
	assertFocusedSettingInView(t, r, closeButton)
	require(t, r.Key(key.NameTab, 0))
	snap := r.Access.Tree.Snapshot()
	node, ok := snap.Node(firstID)
	if !ok || snap.Focus() != firstID {
		t.Fatal("Tab did not wrap from Close to the first approval choice")
	}
	assertFocusedSettingInView(t, r, node)
}

func focusSettings(t *testing.T, r *guitest.Rig, groups []settingsGroup) {
	t.Helper()
	firstID := openSettingsWith(t, r, groups)
	tabWrapFromClose(t, r, firstID)
	tabCycle(t, r, groups, firstID)
}

func tabCycle(t *testing.T, r *guitest.Rig, groups []settingsGroup, firstID platform.NodeID) {
	t.Helper()
	finalGroup := groups[len(groups)-1]
	final := finalGroup.choices[len(finalGroup.choices)-1]
	closeID := button(t, r, "Close").ID
	seenFinal, seenClose := false, false
	focusID := firstID
	for range 48 {
		var finalNow, closeNow bool
		focusID, finalNow, closeNow = tabStep(t, r, finalGroup, closeID)
		seenFinal = seenFinal || finalNow
		seenClose = seenClose || closeNow
		if focusID == firstID && seenClose {
			break
		}
	}
	if !seenFinal || !seenClose || focusID != firstID {
		t.Fatalf("Tab did not complete a full Settings cycle to final %s choice %q: final=%t close=%t focus=%v", finalGroup.key, final.label, seenFinal, seenClose, focusID)
	}
}

func tabStep(t *testing.T, r *guitest.Rig, finalGroup settingsGroup, closeID platform.NodeID) (platform.NodeID, bool, bool) {
	t.Helper()
	require(t, r.Key(key.NameTab, 0))
	snap := r.Access.Tree.Snapshot()
	focusID := snap.Focus()
	if !nodePresent(r, focusID) {
		t.Fatalf("Tab moved focus to an empty or unknown node (%v)", focusID)
	}
	focusNode, ok := snap.Node(focusID)
	if !ok {
		t.Fatalf("Tab moved focus to a node missing from the snapshot (%v) in %v", focusID, r.Size)
	}
	assertFocusedSettingInView(t, r, focusNode)
	final := finalGroup.choices[len(finalGroup.choices)-1]
	return focusID, isSettingRadio(focusNode, finalGroup.key, final), focusID == closeID
}

func changeApproval(t *testing.T, r *guitest.Rig, groups []settingsGroup) {
	t.Helper()
	focusSettings(t, r, groups)
	require(t, r.Key(key.NameReturn, 0))
	auto := settingRadio(t, r, groups[0], groups[0].choices[0])
	if !auto.Checked || r.View.Endpoints()[0].Approval != "ask" {
		t.Fatal("Enter did not leave an unsaved approval change")
	}
}

const (
	initialVersion = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	revisedVersion = "123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef0"
)

func settingsWrite(conflict error) func(*guitest.Fixture) error {
	return func(f *guitest.Fixture) error {
		var written atomic.Bool
		f.Handlers["dalgona/settings/read"] = func(context.Context, jsontext.Value) (any, error) {
			version, approval, verbosity := initialVersion, "ask", "medium"
			if written.Load() {
				version = revisedVersion
				if conflict != nil {
					verbosity = "high"
				} else {
					approval = "auto"
				}
			}
			return jsontext.Value(`{"version":"` + version + `","settings":[{"key":"approval","value":"` + approval + `","options":["auto","ask"]},{"key":"verbosity","value":"` + verbosity + `","options":["low","medium","high"]}]}`), nil
		}
		f.Handlers["config/batchWrite"] = func(_ context.Context, raw jsontext.Value) (any, error) {
			if err := acceptApprovalBatch(raw, &written); err != nil {
				return nil, err
			}
			return rpc.ConfigWriteResponse{Status: "ok", Version: revisedVersion}, conflict
		}
		return nil
	}
}

func acceptApprovalBatch(raw jsontext.Value, written *atomic.Bool) error {
	var batch struct {
		ExpectedVersion string                       `json:"expectedVersion"`
		Edits           []rpc.ConfigValueWriteParams `json:"edits"`
	}
	if err := json.Unmarshal(raw, &batch); err != nil {
		return err
	}
	if batch.ExpectedVersion != initialVersion || len(batch.Edits) != 1 || batch.Edits[0].KeyPath != "approval" || batch.Edits[0].Value != "auto" || batch.Edits[0].MergeStrategy != "replace" || written.Swap(true) {
		return errors.New("expected a single versioned approval replacement")
	}
	return nil
}

func settingsSaveEnabled(r *guitest.Rig) bool {
	for i := range r.Access.Nodes {
		n := &r.Access.Nodes[i]
		if n.Role != platform.RoleButton || n.Name != "Save" || n.Disabled {
			continue
		}
		parent, ok := r.Access.Tree.Snapshot().Node(n.Parent)
		if ok && parent.Role == platform.RoleDialog && parent.Name == "Settings" {
			return true
		}
	}
	return false
}

func conflict(t *testing.T, r *guitest.Rig) {
	changeApproval(t, r, writeSettings)
	require(t, r.Click("Save"))
	require(t, r.Until("conflicting settings reloaded", func() bool {
		ep := r.View.Endpoints()[0]
		return ep.Approval == "ask" && ep.Verbosity == "high" &&
			r.HasLabel("Settings changed elsewhere") && settingsSaveEnabled(r)
	}))
	dialog(t, r, "Settings")
	button(t, r, "Save")
	revealed := reveal(t, r, "Auto", platform.RoleRadioButton)
	if !isSettingRadio(revealed, "approval", writeSettings[0].choices[0]) || !revealed.Checked {
		t.Fatal("conflict discarded the local approval choice")
	}
	wheel(t, r, -320)
	require(t, r.Wait("Settings changed elsewhere"))
}

func saved(t *testing.T, r *guitest.Rig) {
	changeApproval(t, r, writeSettings)
	require(t, r.Click("Save"))
	require(t, r.Until("saved approval reloaded after closing Settings", func() bool {
		return !has(r, "Settings", platform.RoleDialog) && r.View.Endpoints()[0].Approval == "auto" && r.HasLabel("Transcript")
	}))
}

func failedSave(t *testing.T, r *guitest.Rig) {
	changeApproval(t, r, readySettings)
	require(t, r.Click("Save"))
	require(t, r.Until("failed settings save released the button", func() bool {
		return settingsSaveEnabled(r)
	}))
	dialog(t, r, "Settings")
	button(t, r, "Save")
	auto := settingRadio(t, r, readySettings[0], readySettings[0].choices[0])
	if !auto.Checked || r.View.Endpoints()[0].Approval != "ask" {
		t.Fatal("failed save discarded the edit or changed the endpoint")
	}
	showPanelText(t, r, "Could not save settings: configuration is read-only")
}
