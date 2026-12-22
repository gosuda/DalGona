//go:build gui && linux

package platform_test

import (
	"image"
	"strconv"
	"strings"
	"testing"

	"gioui.org/io/input"
	"gioui.org/io/semantic"

	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases/decisions"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases/preferences"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

var renderSize = image.Pt(1280, 900)

func findCase(t *testing.T, all []cases.Case, route, st, step string) cases.Case {
	t.Helper()
	for _, c := range all {
		if c.Route == route && c.State == st && c.Step == step {
			return c
		}
	}
	t.Fatalf("no guitest case %s/%s/%s", route, st, step)
	return cases.Case{}
}

func runCase(t *testing.T, assets guitest.Assets, c cases.Case, check func(*testing.T, *guitest.Rig)) {
	t.Helper()
	scene := c.Scene
	scene.Size, scene.Density, scene.TextScale, scene.Theme = renderSize, 1, 1, theme.Night
	rig, err := guitest.New(t, assets, scene)
	if err != nil {
		t.Fatal(err)
	}
	if c.Exercise != nil {
		c.Exercise(t, rig)
	}
	check(t, rig)
}

func snapshot(t *testing.T, r *guitest.Rig) *platform.SemanticSnapshot {
	t.Helper()
	s := r.Access.Tree.Snapshot()
	if s == nil {
		t.Fatal("rendered scene published no semantic snapshot")
	}
	return s
}

func descendant(s *platform.SemanticSnapshot, n platform.SemanticNode, ancestor platform.NodeID) bool {
	for p := n.Parent; p != ""; {
		if p == ancestor {
			return true
		}
		parent, ok := s.Node(p)
		if !ok {
			return false
		}
		p = parent.Parent
	}
	return false
}

func requireDescendant(t *testing.T, r *guitest.Rig, n platform.SemanticNode, ancestor platform.NodeID) {
	t.Helper()
	if !descendant(snapshot(t, r), n, ancestor) {
		t.Fatalf("%q (%d) is not a descendant of %q", n.Name, n.Role, ancestor)
	}
}

func requireIn(t *testing.T, n platform.SemanticNode, box image.Rectangle) {
	t.Helper()
	if n.Bounds.Empty() || !n.Bounds.In(box) {
		t.Fatalf("%q bounds %v outside %v", n.Name, n.Bounds, box)
	}
}

func checkNative(t *testing.T, r *guitest.Rig, nodes []platform.SemanticNode) {
	t.Helper()
	s := snapshot(t, r)
	for _, n := range nodes {
		platform.CheckATSPINode(t, s, n)
		platform.CheckUIANode(t, s, n)
		platform.CheckAppKitNode(t, s, n)
	}
}

func checkGio(t *testing.T, r *guitest.Rig, nodes []platform.SemanticNode) {
	t.Helper()
	for _, n := range nodes {
		switch n.Role {
		case platform.RoleButton, platform.RoleRadioButton, platform.RoleCheckBox:
			gioControl(t, r, n)
		case platform.RoleDocument, platform.RoleCode, platform.RoleSeparator:
			gioSource(t, r, n)
		case platform.RoleHeading, platform.RoleDialog:
			gioRendered(t, r, n)
		case platform.RoleSwitch, platform.RoleTextField, platform.RoleSecureField, platform.RoleLink, platform.RoleMenuItem,
			platform.RoleList, platform.RoleListItem, platform.RoleTable, platform.RoleRow, platform.RoleColumnHeader,
			platform.RoleRowHeader, platform.RoleCell, platform.RoleMath, platform.RoleFigure, platform.RoleImage,
			platform.RoleTerminal, platform.RoleMenu, platform.RoleStatus, platform.RoleAlert, platform.RoleError:
			t.Fatalf("no Gio association rule for %q role %d bounds %v", n.Name, n.Role, n.Bounds)
		default:
			t.Fatalf("no Gio association rule for %q role %d bounds %v", n.Name, n.Role, n.Bounds)
		}
	}
}

func gioControl(t *testing.T, r *guitest.Rig, n platform.SemanticNode) {
	t.Helper()
	classes := map[platform.Role]semantic.ClassOp{
		platform.RoleButton:      semantic.Button,
		platform.RoleRadioButton: semantic.RadioButton,
		platform.RoleCheckBox:    semantic.CheckBox,
	}
	best := gioBest(t, r, n, classes[n.Role])
	if best.Disabled != n.Disabled {
		t.Fatalf("Gio disabled for %q is %t, platform is %t (bounds %v vs %v)", n.Name, best.Disabled, n.Disabled, best.Bounds, n.Bounds)
	}
	if n.Role != platform.RoleButton && best.Selected != n.Checked {
		t.Fatalf("Gio selected for %q is %t, platform checked is %t", n.Name, best.Selected, n.Checked)
	}
	if best.Gestures&input.ClickGesture == 0 {
		t.Fatalf("Gio node for %q bounds %v has no click gesture", n.Name, best.Bounds)
	}
}

func gioBest(t *testing.T, r *guitest.Rig, n platform.SemanticNode, want semantic.ClassOp) input.SemanticDesc {
	t.Helper()
	var best input.SemanticDesc
	area := 0
	found := false
	for i := range r.Nodes {
		d := r.Nodes[i].Desc
		if d.Label != n.Name || d.Class != want {
			continue
		}
		b := d.Bounds.Intersect(n.Bounds)
		if overlap := b.Dx() * b.Dy(); overlap > area {
			area, best, found = overlap, d, true
		}
	}
	if !found {
		t.Fatalf("no Gio node associated with %q (%d) bounds %v", n.Name, n.Role, n.Bounds)
	}
	return best
}

func gioSource(t *testing.T, r *guitest.Rig, n platform.SemanticNode) {
	t.Helper()
	source := gioSourceText(t, n)
	d, found := gioSourceNode(r, n, source)
	if !found {
		t.Fatalf("no Gio source node with value %q at bounds %v for %q (%d)", source, n.Bounds, n.Name, n.Role)
	}
	if d.Class != semantic.Unknown {
		t.Fatalf("Gio source node for %q is %v, want Unknown", n.Name, d.Class)
	}
	if d.Disabled != n.Disabled {
		t.Fatalf("Gio disabled for %q is %t, platform is %t", n.Name, d.Disabled, n.Disabled)
	}
	if n.Role == platform.RoleSeparator {
		if d.Description != n.Description {
			t.Fatalf("Gio separator %q description %q, platform %q", n.Name, d.Description, n.Description)
		}
		if d.Gestures&input.ClickGesture == 0 {
			t.Fatalf("Gio separator %q bounds %v has no click gesture", n.Name, d.Bounds)
		}
	}
}

func gioSourceText(t *testing.T, n platform.SemanticNode) string {
	t.Helper()
	source := n.Value
	if n.Role == platform.RoleSeparator {
		source = n.Name
	}
	if source == "" {
		t.Fatalf("%q (%d) has no rendered source value", n.Name, n.Role)
	}
	return source
}

func gioSourceNode(r *guitest.Rig, n platform.SemanticNode, source string) (input.SemanticDesc, bool) {
	for i := range r.Nodes {
		d := r.Nodes[i].Desc
		if d.Label == source && d.Bounds == n.Bounds {
			return d, true
		}
	}
	return input.SemanticDesc{}, false
}

func gioRendered(t *testing.T, r *guitest.Rig, n platform.SemanticNode) {
	t.Helper()
	found := false
	for i := range r.Nodes {
		d := r.Nodes[i].Desc
		if !gioRenderedCandidate(d, n) {
			continue
		}
		if n.Role == platform.RoleHeading && d.Label != n.Name && !strings.Contains(n.Description, d.Label) {
			continue
		}
		found = true
		break
	}
	if !found {
		t.Fatalf("no Gio rendered source inside %q (%d) bounds %v", n.Name, n.Role, n.Bounds)
	}
}

func gioRenderedCandidate(d input.SemanticDesc, n platform.SemanticNode) bool {
	return d.Label != "" && d.Class == semantic.Unknown && d.Disabled == n.Disabled && !d.Bounds.Empty() && d.Bounds.In(n.Bounds)
}

func requireUnanswered(t *testing.T, r *guitest.Rig) {
	t.Helper()
	v, ok := r.View.Thread(state.ThreadKey{Endpoint: guitest.EndpointID, Thread: guitest.ThreadID})
	if !ok || len(v.Requests) != 1 || v.Requests[0].Answered || len(v.Resolved) != 0 {
		t.Fatalf("expected one unanswered request, got ok=%t requests=%d resolved=%d", ok, len(v.Requests), len(v.Resolved))
	}
}

func radioWant(t *testing.T, r *guitest.Rig, name string, description string, wantChecked bool) platform.SemanticNode {
	t.Helper()
	n := r.Access.Find(t, name, platform.RoleRadioButton)
	if n.Checked != wantChecked || n.Disabled || n.Bounds.Empty() {
		t.Fatalf("radio %q checked=%t disabled=%t bounds=%v, want checked=%t enabled with bounds", name, n.Checked, n.Disabled, n.Bounds, wantChecked)
	}
	if description != "" && n.Description != description {
		t.Fatalf("radio %q description %q, want %q", name, n.Description, description)
	}
	return n
}

func approvalButton(t *testing.T, r *guitest.Rig, dialog platform.SemanticNode, name string) platform.SemanticNode {
	t.Helper()
	b := r.Access.Find(t, name, platform.RoleButton)
	if b.Parent != dialog.ID || b.Disabled || b.Bounds.Dy() < 24 || !b.Bounds.In(dialog.Bounds) {
		t.Fatalf("approval action %+v, want enabled child of dialog with 24dp height", b)
	}
	return b
}

func approvalCheck(t *testing.T, r *guitest.Rig) {
	t.Helper()
	window := image.Rectangle{Max: r.Size}
	dialog := r.Access.Find(t, "Run this command?", platform.RoleDialog)
	requireIn(t, dialog, window)
	heading := r.Access.Find(t, "Run this command?", platform.RoleHeading)
	if heading.Level != 2 || heading.Parent != dialog.ID || !heading.Bounds.In(dialog.Bounds) {
		t.Fatalf("approval heading %+v is not level 2 inside dialog %+v", heading, dialog)
	}
	if !strings.HasSuffix(heading.Description, " · on Local") {
		t.Fatalf("approval heading lost endpoint: %q", heading.Description)
	}
	command := r.Access.Find(t, "Command", platform.RoleCode)
	if command.Value != "just  desktop-check-static && just desktop-build" {
		t.Fatalf("approval command %q", command.Value)
	}
	requireDescendant(t, r, command, dialog.ID)
	sample := []platform.SemanticNode{dialog, heading, command}
	for _, name := range []string{"Accept", "Accept for thread", "Decline", "Cancel and interrupt"} {
		sample = append(sample, approvalButton(t, r, dialog, name))
	}
	checkNative(t, r, sample)
	checkGio(t, r, sample)
	requireUnanswered(t, r)
}

func questionButton(t *testing.T, r *guitest.Rig, dialog platform.SemanticNode, name string) platform.SemanticNode {
	t.Helper()
	b := r.Access.Find(t, name, platform.RoleButton)
	if b.Disabled || b.Bounds.Empty() || !b.Bounds.In(dialog.Bounds) {
		t.Fatalf("question action %+v, want enabled inside dialog", b)
	}
	requireDescendant(t, r, b, dialog.ID)
	return b
}

func questionCheck(t *testing.T, r *guitest.Rig) {
	t.Helper()
	window := image.Rectangle{Max: r.Size}
	dialog := r.Access.Find(t, "Answer this question", platform.RoleDialog)
	requireIn(t, dialog, window)
	heading := r.Access.Find(t, "Target", platform.RoleHeading)
	want := "Question required · on Local. 1 of 1 · 5:00 left. Recommendations apply at timeout."
	if heading.Level != 2 || heading.Parent != dialog.ID || heading.Description != want {
		t.Fatalf("question heading %+v, want description %q", heading, want)
	}
	prompt := r.Access.Find(t, "Prompt", platform.RoleDocument)
	question := r.Access.Find(t, "Question", platform.RoleDocument)
	if prompt.Value != "Which platform should we build?" || question.Value != "Target" {
		t.Fatalf("question documents prompt=%q question=%q", prompt.Value, question.Value)
	}
	linux := radioWant(t, r, "Linux", "Build the desktop package.", false)
	windows := radioWant(t, r, "Windows", "Build the installer.", false)
	requireDescendant(t, r, linux, dialog.ID)
	requireDescendant(t, r, windows, dialog.ID)
	sample := []platform.SemanticNode{dialog, heading, prompt, question, linux, windows}
	for _, name := range []string{"Review", "Skip", "Dismiss"} {
		sample = append(sample, questionButton(t, r, dialog, name))
	}
	checkNative(t, r, sample)
	checkGio(t, r, sample)
	r.Access.Request(t, linux, platform.ActionActivate)
	if err := r.Advance(0); err != nil {
		t.Fatal(err)
	}
	linux = radioWant(t, r, "Linux", "Build the desktop package.", true)
	windows = radioWant(t, r, "Windows", "Build the installer.", false)
	checkNative(t, r, []platform.SemanticNode{linux, windows})
	checkGio(t, r, []platform.SemanticNode{linux, windows})
	requireUnanswered(t, r)
}

func modelCheck(t *testing.T, r *guitest.Rig) {
	t.Helper()
	window := image.Rectangle{Max: r.Size}
	dialog := r.Access.Find(t, "Choose a model", platform.RoleDialog)
	if dialog.Bounds != window {
		t.Fatalf("model dialog bounds %v, want full window %v", dialog.Bounds, window)
	}
	for _, n := range r.Access.Nodes {
		if n.Role == platform.RoleRadioButton && n.Name == "Archived model" {
			t.Fatalf("hidden archived model exported: %+v", n)
		}
	}
	current := radioWant(t, r, "Claude Sonnet 4", "Balanced coding", true)
	reviewer := radioWant(t, r, "Reviewer", "Code review", false)
	requireDescendant(t, r, current, dialog.ID)
	requireDescendant(t, r, reviewer, dialog.ID)
	sample := []platform.SemanticNode{dialog, current, reviewer}
	for _, name := range []string{"Use model", "Close"} {
		b := r.Access.Find(t, name, platform.RoleButton)
		if b.Disabled || b.Bounds.Empty() || !b.Bounds.In(dialog.Bounds) {
			t.Fatalf("model action %+v, want enabled inside dialog", b)
		}
		requireDescendant(t, r, b, dialog.ID)
		sample = append(sample, b)
	}
	checkNative(t, r, sample)
	checkGio(t, r, sample)
}

func settingsCheck(t *testing.T, r *guitest.Rig) {
	t.Helper()
	window := image.Rectangle{Max: r.Size}
	dialog := r.Access.Find(t, "Settings", platform.RoleDialog)
	if dialog.Bounds != window {
		t.Fatalf("settings dialog bounds %v, want full window %v", dialog.Bounds, window)
	}
	closeButton := r.Access.Find(t, "Close", platform.RoleButton)
	if closeButton.Parent != dialog.ID || closeButton.Disabled || closeButton.Bounds.Empty() {
		t.Fatalf("settings close %+v, want enabled child of dialog", closeButton)
	}
	save := r.Access.Find(t, "Save", platform.RoleButton)
	requireDescendant(t, r, save, dialog.ID)
	requireIn(t, save, window)
	ask := radioWant(t, r, "Ask", "", true)
	auto := radioWant(t, r, "Auto", "", false)
	yolo := radioWant(t, r, "No prompts", "", false)
	if auto.Bounds.Max.Y > save.Bounds.Min.Y {
		t.Fatalf("Auto %v is not above Save %v", auto.Bounds, save.Bounds)
	}
	sample := []platform.SemanticNode{dialog, closeButton, save, ask, auto, yolo}
	medium := radioWant(t, r, "Medium", "", true)
	low := radioWant(t, r, "Low", "", false)
	high := radioWant(t, r, "High", "", false)
	requireDescendant(t, r, medium, dialog.ID)
	requireDescendant(t, r, low, dialog.ID)
	requireDescendant(t, r, high, dialog.ID)
	sample = append(sample, medium, low, high)
	requireDescendant(t, r, ask, dialog.ID)
	requireDescendant(t, r, auto, dialog.ID)
	requireDescendant(t, r, yolo, dialog.ID)
	checkNative(t, r, sample)
	checkGio(t, r, sample)
}

func rangeValue(t *testing.T, n platform.SemanticNode) int {
	t.Helper()
	v, ok := n.RangeValue()
	if !ok || strconv.Itoa(v) != n.Value {
		t.Fatalf("separator %q value %q range value %d ok=%t range=%+v", n.Name, n.Value, v, ok, n.Range)
	}
	if n.Range.Step <= 0 || v < n.Range.Minimum || v > n.Range.Maximum {
		t.Fatalf("separator %q value %d outside range %+v", n.Name, v, n.Range)
	}
	return v
}

func dividerCheck(t *testing.T, r *guitest.Rig, name string, minimum, maximum int) platform.SemanticNode {
	t.Helper()
	n := r.Access.Find(t, name, platform.RoleSeparator)
	v := rangeValue(t, n)
	if n.Range.Minimum != minimum || n.Range.Maximum != maximum || n.Range.Step != int(theme.Space2) {
		t.Fatalf("separator %q range %+v, want min %d max %d step %d", name, n.Range, minimum, maximum, int(theme.Space2))
	}
	if !n.Focusable || !strings.HasPrefix(n.Description, strconv.Itoa(v)+" dp.") {
		t.Fatalf("separator %q focusable=%t description=%q", name, n.Focusable, n.Description)
	}
	if n.Bounds.Empty() || !n.Bounds.In(image.Rectangle{Max: r.Size}) || n.Bounds.Dy() != r.Size.Y {
		t.Fatalf("separator %q bounds %v in %v", name, n.Bounds, r.Size)
	}
	return n
}

func moveDivider(t *testing.T, r *guitest.Rig, name string, action platform.AccessibilityAction, delta int) {
	t.Helper()
	before := rangeValue(t, r.Access.Find(t, name, platform.RoleSeparator))
	r.Access.Request(t, r.Access.Find(t, name, platform.RoleSeparator), action)
	if err := r.Advance(0); err != nil {
		t.Fatal(err)
	}
	after := rangeValue(t, r.Access.Find(t, name, platform.RoleSeparator))
	if after != before+delta {
		t.Fatalf("separator %q after action is %d dp, want %d", name, after, before+delta)
	}
}

func requireDividerCentre(t *testing.T, name string, bounds image.Rectangle, want int) {
	t.Helper()
	centre := (bounds.Min.X + bounds.Max.X) / 2
	if centre < want-2 || centre > want+2 {
		t.Fatalf("%s divider centre %d, want %d dp", name, centre, want)
	}
}

func dividerRoles(t *testing.T, assets guitest.Assets) {
	r, err := guitest.New(t, assets, guitest.Scene{
		SidebarWidth: int(theme.RailDefault),
		Size:         renderSize, Density: 1, TextScale: 1, Theme: theme.Night,
	})
	if err != nil {
		t.Fatal(err)
	}
	sidebar := dividerCheck(t, r, "Sidebar width", int(theme.RailMin), 384)
	sidebarValue := rangeValue(t, sidebar)
	requireDividerCentre(t, "sidebar", sidebar.Bounds, sidebarValue)
	checkNative(t, r, []platform.SemanticNode{sidebar})
	checkGio(t, r, []platform.SemanticNode{sidebar})
	moveDivider(t, r, "Sidebar width", platform.ActionIncrement, int(theme.Space2))
	moveDivider(t, r, "Sidebar width", platform.ActionDecrement, -int(theme.Space2))
	r.Shell.OpenDrawer("changes")
	err = r.Until("inspection drawer divider", func() bool {
		for _, n := range r.Access.Nodes {
			if n.Role == platform.RoleSeparator && n.Name == "Inspection drawer width" {
				return true
			}
		}
		return false
	})
	if err != nil {
		t.Fatal(err)
	}
	sidebar = dividerCheck(t, r, "Sidebar width", int(theme.RailMin), 360)
	requireDividerCentre(t, "sidebar", sidebar.Bounds, sidebarValue)
	drawerMax := 680
	drawer := dividerCheck(t, r, "Inspection drawer width", int(theme.DrawerMinWidth), drawerMax)
	drawerValue := rangeValue(t, drawer)
	edge := r.Size.X - drawerValue
	requireDividerCentre(t, "drawer", drawer.Bounds, edge)
	checkNative(t, r, []platform.SemanticNode{sidebar, drawer})
	checkGio(t, r, []platform.SemanticNode{sidebar, drawer})
	moveDivider(t, r, "Inspection drawer width", platform.ActionIncrement, int(theme.Space2))
	moveDivider(t, r, "Inspection drawer width", platform.ActionDecrement, -int(theme.Space2))
}

func TestRenderedNativeRoles(t *testing.T) {
	assets, err := guitest.LoadAssets()
	if err != nil {
		t.Fatal(err)
	}
	t.Run("approval", func(t *testing.T) {
		c := findCase(t, decisions.Cases(), "approval", "command", "arrival")
		runCase(t, assets, c, approvalCheck)
	})
	t.Run("question", func(t *testing.T) {
		c := findCase(t, decisions.Cases(), "question", "choice", "arrival")
		runCase(t, assets, c, questionCheck)
	})
	t.Run("model", func(t *testing.T) {
		c := findCase(t, preferences.Cases(), "model", "ready", "hide-archived")
		runCase(t, assets, c, modelCheck)
	})
	t.Run("settings", func(t *testing.T) {
		c := findCase(t, preferences.Cases(), "settings", "ready", "shortcut")
		runCase(t, assets, c, settingsCheck)
	})
	t.Run("dividers", func(t *testing.T) {
		dividerRoles(t, assets)
	})
}
