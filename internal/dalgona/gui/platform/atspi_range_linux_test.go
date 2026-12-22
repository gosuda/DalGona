//go:build linux

package platform

import (
	"image"
	"math"
	"slices"
	"strconv"
	"testing"

	"github.com/godbus/dbus/v5"
)

type atspiContractRole struct {
	value uint32
	name  string
	attrs map[string]string
}

type atspiContractWantState struct {
	state atspiState
	on    bool
}

var atspiContractRoles = map[Role]atspiContractRole{
	RoleDialog:      {16, "dialog", nil},
	RoleHeading:     {83, "heading", nil},
	RoleButton:      {43, "button", nil},
	RoleRadioButton: {44, "radio button", nil},
	RoleCheckBox:    {7, "check box", nil},
	RoleTextField:   {79, "entry", nil},
	RoleSecureField: {40, "password text", nil},
	RoleStatus:      {54, "status bar", map[string]string{"live": "polite", "container-live": "polite", "container-live-role": "status"}},
	RoleAlert:       {2, "alert", map[string]string{"live": "assertive", "container-live": "assertive", "container-live-role": "alert"}},
	RoleError:       {2, "alert", nil},
	RoleDocument:    {82, "document frame", nil},
	RoleCode:        {116, "static", map[string]string{"xml-roles": "code"}},
	RoleSeparator:   {50, "separator", nil},
}

func atspiContractErrors(s *SemanticSnapshot, id NodeID) []NodeID {
	var matched []NodeID
	pending := []NodeID{s.Root()}
	for len(pending) > 0 {
		current := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		node, _ := s.Node(current)
		if node.Role == RoleError && node.Target == id {
			matched = append(matched, node.ID)
		}
		children := s.Children(current)
		for _, child := range slices.Backward(children) {
			pending = append(pending, child)
		}
	}
	return matched
}

func atspiContractSelectable(s *SemanticSnapshot, n SemanticNode) bool {
	if n.Selectable || n.Role == RoleRadioButton {
		return true
	}
	parent, ok := s.Node(n.Parent)
	return ok && (parent.Role == RoleList && n.Role == RoleListItem || parent.Role == RoleMenu && n.Role == RoleMenuItem)
}

func atspiContractHasText(n SemanticNode) bool {
	if _, ok := n.RangeValue(); ok {
		return false
	}
	return n.TextContainer || n.Role == RoleTextField || n.Role == RoleSecureField || n.Value != "" || n.TextState != TextReady
}

func atspiContractDescription(n SemanticNode) string {
	if !n.Disabled || n.Reason == "" {
		return n.Description
	}
	if n.Description == "" {
		return n.Reason
	}
	return n.Description + "; " + n.Reason
}

func atspiContractCheckable(n SemanticNode) bool {
	return n.Role == RoleCheckBox || n.Role == RoleRadioButton || n.Role == RoleSwitch
}

func atspiContractFocusable(n SemanticNode) bool {
	return n.Role >= RoleButton && n.Role <= RoleMenuItem || n.Focusable
}

func atspiContractSelected(n SemanticNode, selectable bool) bool {
	return selectable && (n.Selected || n.Role == RoleRadioButton && n.Checked)
}

func atspiContractInt64(t *testing.T, v any) int64 {
	t.Helper()
	var n int64
	switch v := v.(type) {
	case int32:
		n = int64(v)
	case int64:
		n = v
	case int:
		n = int64(v)
	default:
		t.Fatalf("probe returned %T, want an integer", v)
	}
	return n
}

func atspiContractCall(t *testing.T, o *atspiObject, iface, method string, args ...any) []any {
	t.Helper()
	bound, ok := o.LookupInterface(iface)
	if !ok {
		t.Fatalf("node %q has no %s interface", o.node.ID, iface)
	}
	m, ok := bound.LookupMethod(method)
	if !ok {
		t.Fatalf("node %q %s has no %s method", o.node.ID, iface, method)
	}
	out, err := m.Call(args...)
	if err != nil {
		t.Fatalf("node %q %s.%s: %v", o.node.ID, iface, method, err)
	}
	return out
}

func atspiContractProperty(t *testing.T, o *atspiObject, iface, name string) any {
	t.Helper()
	out := atspiContractCall(t, o, "org.freedesktop.DBus.Properties", "Get", iface, name)
	variant, ok := out[0].(dbus.Variant)
	if !ok {
		t.Fatalf("node %q property %s.%s returned %T, want dbus.Variant", o.node.ID, iface, name, out[0])
	}
	return variant.Value()
}

func CheckATSPINode(t *testing.T, s *SemanticSnapshot, n SemanticNode) {
	t.Helper()
	if s == nil || n.ID == "" {
		t.Fatal("CheckATSPINode requires a snapshot and a node identity")
	}
	node, ok := s.Node(n.ID)
	if !ok {
		t.Fatalf("CheckATSPINode node %q is not in the snapshot", n.ID)
	}
	bridge := &atspiBridge{}
	bus := &atspiBus{name: "org.example.probe"}
	base := &atspiObject{bridge: bridge, bus: bus, snap: s}
	o := base.object(atspiNodeKind, node)
	current, adjustable := node.RangeValue()
	errorsFor := atspiContractErrors(s, node.ID)
	atspiContractCheckRole(t, o, node)
	atspiContractCheckProperties(t, o, node)
	atspiContractCheckStates(t, o, s, node, errorsFor)
	atspiContractCheckInterfaces(t, o, node, adjustable, atspiContractHasText(node))
	atspiContractCheckActions(t, o, node, adjustable)
	atspiContractCheckBounds(t, o, node)
	atspiContractCheckRelations(t, o, node, errorsFor)
	atspiContractCheckRange(t, o, node, current, adjustable)
}

func atspiContractCheckRole(t *testing.T, o *atspiObject, node SemanticNode) {
	t.Helper()
	wantRole, known := atspiContractRoles[node.Role]
	if !known {
		t.Fatalf("node %q role %d has no independent AT-SPI expectation", node.ID, node.Role)
	}
	if got := atspiContractCall(t, o, "org.a11y.atspi.Accessible", "GetRole")[0]; got != wantRole.value {
		t.Errorf("node %q role %v, want %d", node.ID, got, wantRole.value)
	}
	if got := atspiContractCall(t, o, "org.a11y.atspi.Accessible", "GetRoleName")[0]; got != wantRole.name {
		t.Errorf("node %q role name %v, want %q", node.ID, got, wantRole.name)
	}
	attrs, _ := atspiContractCall(t, o, "org.a11y.atspi.Accessible", "GetAttributes")[0].(map[string]string)
	atspiContractCheckRoleAttrs(t, node, attrs, wantRole.attrs)
}

func atspiContractCheckRoleAttrs(t *testing.T, node SemanticNode, attrs, wantAttrs map[string]string) {
	t.Helper()
	for key, want := range wantAttrs {
		if attrs[key] != want {
			t.Errorf("node %q attribute %s=%q, want %q", node.ID, key, attrs[key], want)
		}
	}
	if node.Role == RoleHeading && attrs["level"] != strconv.Itoa(node.Level) {
		t.Errorf("node %q heading level attribute %q, want %d", node.ID, attrs["level"], node.Level)
	}
	if node.Placeholder != "" && attrs["placeholder-text"] != node.Placeholder {
		t.Errorf("node %q placeholder attribute %q, want %q", node.ID, attrs["placeholder-text"], node.Placeholder)
	}
}

func atspiContractCheckProperties(t *testing.T, o *atspiObject, node SemanticNode) {
	t.Helper()
	if got := atspiContractProperty(t, o, "org.a11y.atspi.Accessible", "Name"); got != node.Name {
		t.Errorf("node %q name %v, want %q", node.ID, got, node.Name)
	}
	wantDescription := atspiContractDescription(node)
	if got := atspiContractProperty(t, o, "org.a11y.atspi.Accessible", "Description"); got != wantDescription {
		t.Errorf("node %q description %v, want %q", node.ID, got, wantDescription)
	}
	if got := atspiContractProperty(t, o, "org.a11y.atspi.Accessible", "AccessibleId"); got != string(node.ID) {
		t.Errorf("node %q AccessibleId %v, want %q", node.ID, got, node.ID)
	}
	wantParent := atspiFramePath
	if node.Parent != "" {
		wantParent = atspiNodePath(node.Parent)
	}
	if got, _ := atspiContractProperty(t, o, "org.a11y.atspi.Accessible", "Parent").(atspiRef); got.Path != wantParent {
		t.Errorf("node %q parent path %q, want %q", node.ID, got.Path, wantParent)
	}
}

func atspiContractExpectedStates(s *SemanticSnapshot, node SemanticNode, errorsFor []NodeID) []atspiContractWantState {
	checkable := atspiContractCheckable(node)
	selectable := atspiContractSelectable(s, node)
	return []atspiContractWantState{
		{atspiStateVisible, true},
		{atspiStateShowing, !node.Bounds.Empty()},
		{atspiStateEnabled, !node.Disabled},
		{atspiStateSensitive, !node.Disabled},
		{atspiStateFocusable, atspiContractFocusable(node)},
		{atspiStateFocused, s.Focus() == node.ID},
		{atspiStateCheckable, checkable},
		{atspiStateChecked, checkable && node.Checked},
		{atspiStateSelectable, selectable},
		{atspiStateSelected, atspiContractSelected(node, selectable)},
		{atspiStateExpandable, node.Expandable},
		{atspiStateExpanded, node.Expandable && node.Expanded},
		{atspiStateCollapsed, node.Expandable && !node.Expanded},
		{atspiStateBusy, node.TextState == TextLoading},
		{atspiStateEditable, node.Role == RoleTextField || node.Role == RoleSecureField},
		{atspiStateSelectableText, atspiContractHasText(node)},
		{atspiStateInvalidEntry, len(errorsFor) > 0},
	}
}

func atspiContractCountBits(words []uint32) int {
	total := 0
	for _, word := range words {
		for word != 0 {
			total++
			word &= word - 1
		}
	}
	return total
}

func atspiContractCheckStates(t *testing.T, o *atspiObject, s *SemanticSnapshot, node SemanticNode, errorsFor []NodeID) {
	t.Helper()
	words, _ := atspiContractCall(t, o, "org.a11y.atspi.Accessible", "GetState")[0].([]uint32)
	states := atspiStates(words)
	set := 0
	for _, want := range atspiContractExpectedStates(s, node, errorsFor) {
		if want.on {
			set++
		}
		if got := states.has(want.state); got != want.on {
			t.Errorf("node %q state %d = %t, want %t (words %v)", node.ID, want.state, got, want.on, words)
		}
	}
	if total := atspiContractCountBits(words); total != set {
		t.Errorf("node %q states %v set %d bits, want %d", node.ID, words, total, set)
	}
}

func atspiContractCheckInterfaces(t *testing.T, o *atspiObject, node SemanticNode, adjustable, hasText bool) {
	t.Helper()
	interfaces, _ := atspiContractCall(t, o, "org.a11y.atspi.Accessible", "GetInterfaces")[0].([]string)
	for name, want := range map[string]bool{
		"org.a11y.atspi.Accessible":   true,
		"org.a11y.atspi.Component":    true,
		"org.a11y.atspi.Action":       node.Action != "" || adjustable,
		"org.a11y.atspi.Value":        adjustable,
		"org.a11y.atspi.Text":         hasText,
		"org.a11y.atspi.EditableText": node.Role == RoleTextField,
	} {
		if got := slices.Contains(interfaces, name); got != want {
			t.Errorf("node %q interface %s present %t, want %t (interfaces %v)", node.ID, name, got, want, interfaces)
		}
	}
}

func atspiContractWantActions(node SemanticNode, adjustable bool) []string {
	wantActions := []string{}
	if node.Action != "" {
		wantActions = append(wantActions, "activate")
	}
	if adjustable {
		wantActions = append(wantActions, "increment", "decrement")
	}
	return wantActions
}

func atspiContractCheckActions(t *testing.T, o *atspiObject, node SemanticNode, adjustable bool) {
	t.Helper()
	wantActions := atspiContractWantActions(node, adjustable)
	if len(wantActions) == 0 {
		return
	}
	atspiContractCheckActionNames(t, o, node, wantActions)
	atspiContractCheckActionInfos(t, o, node, wantActions)
}

func atspiContractCheckActionNames(t *testing.T, o *atspiObject, node SemanticNode, wantActions []string) {
	t.Helper()
	if got := atspiContractInt64(t, atspiContractProperty(t, o, "org.a11y.atspi.Action", "NActions")); got != int64(len(wantActions)) {
		t.Errorf("node %q NActions %v, want %d", node.ID, got, len(wantActions))
	}
	for i, want := range wantActions {
		if got := atspiContractCall(t, o, "org.a11y.atspi.Action", "GetName", clampInt32(i))[0]; got != want {
			t.Errorf("node %q action %d name %v, want %q", node.ID, i, got, want)
		}
	}
}

func atspiContractCheckActionInfos(t *testing.T, o *atspiObject, node SemanticNode, wantActions []string) {
	t.Helper()
	infos, _ := atspiContractCall(t, o, "org.a11y.atspi.Action", "GetActions")[0].([]atspiActionInfo)
	if len(infos) != len(wantActions) {
		t.Errorf("node %q actions %+v, want %d actions", node.ID, infos, len(wantActions))
		return
	}
	for i, want := range wantActions {
		wantInfo := want
		if want == "activate" {
			wantInfo = node.Action
		}
		if infos[i].Name != wantInfo || infos[i].Description != wantInfo {
			t.Errorf("node %q action %d info %+v, want name/description %q", node.ID, i, infos[i], wantInfo)
		}
	}
}

func atspiContractCheckBounds(t *testing.T, o *atspiObject, node SemanticNode) {
	t.Helper()
	extents, _ := atspiContractCall(t, o, "org.a11y.atspi.Component", "GetExtents", uint32(1))[0].(atspiRect)
	if int64(extents.X) != int64(node.Bounds.Min.X) || int64(extents.Y) != int64(node.Bounds.Min.Y) || int64(extents.Width) != int64(node.Bounds.Dx()) || int64(extents.Height) != int64(node.Bounds.Dy()) {
		t.Errorf("node %q extents %+v, want x=%d y=%d %dx%d", node.ID, extents, node.Bounds.Min.X, node.Bounds.Min.Y, node.Bounds.Dx(), node.Bounds.Dy())
	}
	size := atspiContractCall(t, o, "org.a11y.atspi.Component", "GetSize")
	if len(size) != 2 || atspiContractInt64(t, size[0]) != int64(node.Bounds.Dx()) || atspiContractInt64(t, size[1]) != int64(node.Bounds.Dy()) {
		t.Errorf("node %q size %v, want %dx%d", node.ID, size, node.Bounds.Dx(), node.Bounds.Dy())
	}
}

func atspiContractCheckRelations(t *testing.T, o *atspiObject, node SemanticNode, errorsFor []NodeID) {
	t.Helper()
	relations, _ := atspiContractCall(t, o, "org.a11y.atspi.Accessible", "GetRelationSet")[0].([]atspiRelation)
	wantRelations := map[uint32][]dbus.ObjectPath{}
	if node.Role == RoleError {
		wantRelations[atspiRelationErrorFor] = []dbus.ObjectPath{atspiNodePath(node.Target)}
	}
	if len(errorsFor) > 0 {
		paths := make([]dbus.ObjectPath, 0, len(errorsFor))
		for _, id := range errorsFor {
			paths = append(paths, atspiNodePath(id))
		}
		wantRelations[atspiRelationErrorMsg] = paths
	}
	gotRelations := map[uint32][]dbus.ObjectPath{}
	for _, rel := range relations {
		for _, target := range rel.Targets {
			gotRelations[rel.Type] = append(gotRelations[rel.Type], target.Path)
		}
	}
	if len(gotRelations) != len(wantRelations) {
		t.Errorf("node %q relations %+v, want relation types %v", node.ID, relations, wantRelations)
	}
	for typ, wantPaths := range wantRelations {
		gotPaths := gotRelations[typ]
		slices.Sort(gotPaths)
		slices.Sort(wantPaths)
		if !slices.Equal(gotPaths, wantPaths) {
			t.Errorf("node %q relation %d targets %v, want %v", node.ID, typ, gotPaths, wantPaths)
		}
	}
}

func atspiContractCheckRange(t *testing.T, o *atspiObject, node SemanticNode, current int, adjustable bool) {
	t.Helper()
	if !adjustable {
		atspiContractCheckRangeAbsent(t, o, node)
		return
	}
	atspiContractCheckRangeValues(t, o, node, current)
}

func atspiContractCheckRangeAbsent(t *testing.T, o *atspiObject, node SemanticNode) {
	t.Helper()
	if _, ok := o.LookupInterface("org.a11y.atspi.Value"); ok {
		t.Errorf("node %q exposes Value without an adjustable range", node.ID)
	}
	props, ok := o.LookupInterface("org.freedesktop.DBus.Properties")
	if !ok {
		t.Fatalf("node %q has no Properties interface", node.ID)
	}
	get, ok := props.LookupMethod("Get")
	if !ok {
		t.Fatalf("node %q Properties has no Get method", node.ID)
	}
	if _, err := get.Call("org.a11y.atspi.Value", "CurrentValue"); err == nil {
		t.Errorf("node %q Value.CurrentValue readable without an adjustable range", node.ID)
	}
}

func atspiContractCheckRangeValues(t *testing.T, o *atspiObject, node SemanticNode, current int) {
	t.Helper()
	if _, ok := o.LookupInterface("org.a11y.atspi.Value"); !ok {
		t.Errorf("node %q adjustable separator has no Value interface", node.ID)
	}
	for method, want := range map[string]any{
		"GetMinimumValue":     float64(node.Range.Minimum),
		"GetMaximumValue":     float64(node.Range.Maximum),
		"GetMinimumIncrement": float64(node.Range.Step),
		"GetCurrentValue":     float64(current),
	} {
		if got := atspiContractCall(t, o, "org.a11y.atspi.Value", method)[0]; got != want {
			t.Errorf("node %q %s=%v, want %v", node.ID, method, got, want)
		}
	}
	if got := atspiContractCall(t, o, "org.a11y.atspi.Value", "GetText")[0]; got != strconv.Itoa(current) {
		t.Errorf("node %q Value.GetText=%v, want %q", node.ID, got, strconv.Itoa(current))
	}
	for name, want := range map[string]any{
		"MinimumValue":     float64(node.Range.Minimum),
		"MaximumValue":     float64(node.Range.Maximum),
		"MinimumIncrement": float64(node.Range.Step),
		"CurrentValue":     float64(current),
		"Text":             strconv.Itoa(current),
	} {
		if got := atspiContractProperty(t, o, "org.a11y.atspi.Value", name); got != want {
			t.Errorf("node %q Value.%s=%v, want %v", node.ID, name, got, want)
		}
	}
}

func atspiRangeTree() []SemanticNode {
	return []SemanticNode{
		{ID: "root", Role: RoleDocument, Name: "Root", Bounds: image.Rect(0, 0, 800, 600)},
		{ID: "width", Parent: "root", Role: RoleSeparator, Name: "Sidebar width", Value: "272", Focusable: true, Description: "Sidebar width in dp", Range: ValueRange{Minimum: 200, Maximum: 400, Step: 8}, Bounds: image.Rect(272, 0, 280, 600)},
		{ID: "locked", Parent: "root", Role: RoleSeparator, Name: "Locked width", Value: "280", Focusable: true, Disabled: true, Reason: "The drawer is locked", Description: "Locked width in dp", Range: ValueRange{Minimum: 200, Maximum: 400, Step: 8}, Bounds: image.Rect(280, 0, 288, 600)},
		{ID: "edge-max", Parent: "root", Role: RoleSeparator, Name: "Maximum width", Value: "400", Focusable: true, Range: ValueRange{Minimum: 200, Maximum: 400, Step: 8}, Bounds: image.Rect(400, 0, 408, 600)},
		{ID: "edge-min", Parent: "root", Role: RoleSeparator, Name: "Minimum width", Value: "200", Focusable: true, Range: ValueRange{Minimum: 200, Maximum: 400, Step: 8}, Bounds: image.Rect(200, 0, 208, 600)},
		{ID: "rule", Parent: "root", Role: RoleSeparator, Name: "Rule", Bounds: image.Rect(0, 300, 800, 302)},
	}
}

func TestATSPIValueGettersAndInterfaces(t *testing.T) {
	f := newATSPIFixture(t, 8, atspiSnapshot(t, 1, "width", atspiRangeTree()))
	width := atspiNodePath("width")
	f.want(width, "org.a11y.atspi.Accessible.GetRole", nil, uint32(50))
	f.want(width, "org.a11y.atspi.Accessible.GetRoleName", nil, "separator")
	f.want(width, "org.a11y.atspi.Accessible.GetInterfaces", nil, []string{"org.a11y.atspi.Accessible", "org.a11y.atspi.Component", "org.a11y.atspi.Action", "org.a11y.atspi.Value"})
	f.wantProperty(width, "org.a11y.atspi.Value", "CurrentValue", float64(272))
	f.wantProperty(width, "org.a11y.atspi.Value", "MinimumValue", float64(200))
	f.wantProperty(width, "org.a11y.atspi.Value", "MaximumValue", float64(400))
	f.wantProperty(width, "org.a11y.atspi.Value", "MinimumIncrement", float64(8))
	f.wantProperty(width, "org.a11y.atspi.Value", "Text", "272")
	f.want(width, "org.freedesktop.DBus.Properties.GetAll", []any{"org.a11y.atspi.Value"}, map[string]dbus.Variant{
		"version": dbus.MakeVariant(uint32(1)), "MinimumValue": dbus.MakeVariant(float64(200)), "MaximumValue": dbus.MakeVariant(float64(400)),
		"MinimumIncrement": dbus.MakeVariant(float64(8)), "CurrentValue": dbus.MakeVariant(float64(272)), "Text": dbus.MakeVariant("272"),
	})
	f.want(width, "org.a11y.atspi.Value.GetCurrentValue", nil, float64(272))
	f.want(width, "org.a11y.atspi.Value.GetMinimumValue", nil, float64(200))
	f.want(width, "org.a11y.atspi.Value.GetMaximumValue", nil, float64(400))
	f.want(width, "org.a11y.atspi.Value.GetMinimumIncrement", nil, float64(8))
	f.want(width, "org.a11y.atspi.Value.GetText", nil, "272")
	var items []atspiCacheItem
	if err := f.call(atspiTestCache, "org.a11y.atspi.Cache.GetItems").Store(&items); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range items {
		if item.Object == f.ref("width") {
			found = true
			if item.Role != 50 || !slices.Contains(item.Interfaces, "org.a11y.atspi.Value") || slices.Contains(item.Interfaces, "org.a11y.atspi.Text") {
				t.Errorf("cache item for width is %+v, want role 50 with Value and without Text", item)
			}
		}
	}
	if !found {
		t.Error("cache items omit the adjustable separator")
	}
}

func TestATSPIValueSetDispatchesAndRejectsBounds(t *testing.T) {
	f := newATSPIFixture(t, 8, atspiSnapshot(t, 1, "", atspiRangeTree()))
	width := atspiNodePath("width")
	f.want(width, "org.a11y.atspi.Value.SetCurrentValue", []any{float64(280)}, true)
	f.wantIntent(AccessibilityIntent{Node: "width", Revision: 1, Action: ActionSetValue, Value: "280"})
	if err := f.call(width, "org.freedesktop.DBus.Properties.Set", "org.a11y.atspi.Value", "CurrentValue", dbus.MakeVariant(float64(288))).Err; err != nil {
		t.Fatalf("Properties.Set CurrentValue 288: %v", err)
	}
	f.wantIntent(AccessibilityIntent{Node: "width", Revision: 1, Action: ActionSetValue, Value: "288"})
	for _, bad := range []float64{199, 401, 272.5, -1} {
		f.want(width, "org.a11y.atspi.Value.SetCurrentValue", []any{bad}, false)
	}
	f.wantError(width, "org.freedesktop.DBus.Properties.Set", atspiTestInvalid, "org.a11y.atspi.Value", "CurrentValue", dbus.MakeVariant(float64(999)))
	f.wantError(width, "org.freedesktop.DBus.Properties.Set", atspiTestInvalid, "org.a11y.atspi.Value", "CurrentValue", dbus.MakeVariant("288"))
	f.wantError(width, "org.freedesktop.DBus.Properties.Set", "org.freedesktop.DBus.Error.PropertyReadOnly", "org.a11y.atspi.Value", "MinimumValue", dbus.MakeVariant(float64(1)))
	f.wantNoIntent()
	f.want(width, "org.a11y.atspi.Value.SetCurrentValue", []any{float64(200)}, true)
	f.wantIntent(AccessibilityIntent{Node: "width", Revision: 1, Action: ActionSetValue, Value: "200"})
	f.want(width, "org.a11y.atspi.Value.SetCurrentValue", []any{float64(400)}, true)
	f.wantIntent(AccessibilityIntent{Node: "width", Revision: 1, Action: ActionSetValue, Value: "400"})
}

func TestATSPIValueRelativeActionsDispatchAndBounds(t *testing.T) {
	f := newATSPIFixture(t, 8, atspiSnapshot(t, 1, "", atspiRangeTree()))
	width := atspiNodePath("width")
	f.wantProperty(width, "org.a11y.atspi.Action", "NActions", int32(2))
	f.want(width, "org.a11y.atspi.Action.GetActions", nil, []atspiActionInfo{{Name: "increment", Description: "increment"}, {Name: "decrement", Description: "decrement"}})
	f.want(width, "org.a11y.atspi.Action.GetName", []any{int32(0)}, "increment")
	f.want(width, "org.a11y.atspi.Action.GetName", []any{int32(1)}, "decrement")
	f.want(width, "org.a11y.atspi.Action.GetDescription", []any{int32(0)}, "increment")
	f.wantError(width, "org.a11y.atspi.Action.GetName", atspiTestInvalid, int32(2))
	f.wantError(width, "org.a11y.atspi.Action.DoAction", atspiTestInvalid, int32(2))
	f.want(width, "org.a11y.atspi.Action.DoAction", []any{int32(0)}, true)
	f.wantIntent(AccessibilityIntent{Node: "width", Revision: 1, Action: ActionIncrement})
	f.want(width, "org.a11y.atspi.Action.DoAction", []any{int32(1)}, true)
	f.wantIntent(AccessibilityIntent{Node: "width", Revision: 1, Action: ActionDecrement})
	f.want(atspiNodePath("edge-max"), "org.a11y.atspi.Action.DoAction", []any{int32(0)}, false)
	f.want(atspiNodePath("edge-min"), "org.a11y.atspi.Action.DoAction", []any{int32(1)}, false)
	f.wantNoIntent()
	f.want(atspiNodePath("edge-max"), "org.a11y.atspi.Action.DoAction", []any{int32(1)}, true)
	f.wantIntent(AccessibilityIntent{Node: "edge-max", Revision: 1, Action: ActionDecrement})
}

func TestATSPIValueDisabledAndPassiveSeparators(t *testing.T) {
	f := newATSPIFixture(t, 8, atspiSnapshot(t, 1, "", atspiRangeTree()))
	locked, rule := atspiNodePath("locked"), atspiNodePath("rule")
	f.wantProperty(locked, "org.a11y.atspi.Value", "CurrentValue", float64(280))
	f.wantError(locked, "org.a11y.atspi.Value.SetCurrentValue", atspiTestDenied, float64(288))
	f.wantError(locked, "org.a11y.atspi.Action.DoAction", atspiTestDenied, int32(0))
	f.wantError(locked, "org.a11y.atspi.Action.DoAction", atspiTestDenied, int32(1))
	f.wantError(locked, "org.freedesktop.DBus.Properties.Set", atspiTestDenied, "org.a11y.atspi.Value", "CurrentValue", dbus.MakeVariant(float64(288)))
	f.want(rule, "org.a11y.atspi.Accessible.GetInterfaces", nil, []string{"org.a11y.atspi.Accessible", "org.a11y.atspi.Component"})
	f.wantError(rule, "org.freedesktop.DBus.Properties.Get", "org.freedesktop.DBus.Error.UnknownInterface", "org.a11y.atspi.Value", "CurrentValue")
	f.wantError(rule, "org.a11y.atspi.Value.GetCurrentValue", "org.freedesktop.DBus.Error.UnknownInterface")
	f.wantNoIntent()
}

func TestATSPIValueBusyQueueIsReported(t *testing.T) {
	f := newATSPIFixture(t, 1, atspiSnapshot(t, 1, "", atspiRangeTree()))
	width := atspiNodePath("width")
	f.want(width, "org.a11y.atspi.Value.SetCurrentValue", []any{float64(280)}, true)
	f.wantIntent(AccessibilityIntent{Node: "width", Revision: 1, Action: ActionSetValue, Value: "280"})
	f.want(width, "org.a11y.atspi.Value.SetCurrentValue", []any{float64(288)}, true)
	f.wantError(width, "org.a11y.atspi.Value.SetCurrentValue", "org.freedesktop.DBus.Error.LimitsExceeded", float64(296))
	f.wantError(width, "org.a11y.atspi.Action.DoAction", "org.freedesktop.DBus.Error.LimitsExceeded", int32(0))
}

func TestATSPIValueStaleSeparatorIsUnknown(t *testing.T) {
	f := newATSPIFixture(t, 4, atspiSnapshot(t, 1, "", atspiRangeTree()))
	width := atspiNodePath("width")
	f.want(width, "org.a11y.atspi.Value.GetCurrentValue", nil, float64(272))
	nodes := slices.DeleteFunc(atspiRangeTree(), func(n SemanticNode) bool { return n.ID == "width" })
	f.tree.Publish(atspiSnapshot(t, 2, "", nodes))
	f.wantError(width, "org.a11y.atspi.Value.GetCurrentValue", atspiTestUnknown)
	f.wantError(width, "org.a11y.atspi.Value.SetCurrentValue", atspiTestUnknown, float64(280))
	f.wantError(width, "org.a11y.atspi.Action.DoAction", atspiTestUnknown, int32(0))
	f.wantError(width, "org.freedesktop.DBus.Properties.Get", atspiTestUnknown, "org.a11y.atspi.Value", "CurrentValue")
	f.wantNoIntent()
}

func TestATSPIValueChangeEmitsAccessibleValue(t *testing.T) {
	f := newATSPIFixture(t, 4, atspiSnapshot(t, 1, "", atspiRangeTree()))
	signals := f.listen()
	nodes := atspiRangeTree()
	for i := range nodes {
		if nodes[i].ID == "width" {
			nodes[i].Value = "280"
		}
	}
	f.tree.Publish(atspiSnapshot(t, 2, "", nodes))
	f.expectSignals(signals, []atspiTestSignal{
		{path: atspiNodePath("width"), member: "Object.PropertyChange", detail: "accessible-value", value: "280"},
	})
}

func TestATSPIRangeTargetValidation(t *testing.T) {
	adjustable := SemanticNode{ID: "w", Role: RoleSeparator, Value: "272", Range: ValueRange{Minimum: 200, Maximum: 400, Step: 8}}
	cases := []struct {
		node  SemanticNode
		value float64
		want  int
		ok    bool
	}{
		{adjustable, 200, 200, true},
		{adjustable, 272, 272, true},
		{adjustable, 400, 400, true},
		{adjustable, 199, 0, false},
		{adjustable, 401, 0, false},
		{adjustable, 272.5, 0, false},
		{adjustable, math.NaN(), 0, false},
		{adjustable, math.Inf(1), 0, false},
		{adjustable, math.Inf(-1), 0, false},
		{SemanticNode{ID: "p", Role: RoleSeparator, Value: "10", Range: ValueRange{Minimum: 0, Maximum: 100}}, 10, 0, false},
		{SemanticNode{ID: "b", Role: RoleButton, Name: "B", Action: "Go", Value: "10", Range: ValueRange{Minimum: 0, Maximum: 100, Step: 1}}, 10, 0, false},
	}
	for _, c := range cases {
		got, ok := atspiRangeTarget(c.node, c.value)
		if ok != c.ok || ok && got != c.want {
			t.Errorf("target(%q, %v)=%d,%v want %d,%v", c.node.ID, c.value, got, ok, c.want, c.ok)
		}
	}
}

func TestCheckATSPINodeContractRoles(t *testing.T) {
	nodes := []SemanticNode{
		{ID: "root", Role: RoleDocument, Name: "Root", Bounds: image.Rect(0, 0, 800, 600)},
		{ID: "dialog", Parent: "root", Role: RoleDialog, Name: "Settings", Bounds: image.Rect(10, 10, 400, 300)},
		{ID: "heading", Parent: "dialog", Role: RoleHeading, Name: "Approval", Level: 3, Bounds: image.Rect(20, 20, 200, 40)},
		{ID: "save", Parent: "dialog", Role: RoleButton, Name: "Save", Action: "Save", Bounds: image.Rect(20, 250, 120, 290)},
		{ID: "wrap", Parent: "dialog", Role: RoleCheckBox, Name: "Wrap", Action: "Toggle", Checked: true, Bounds: image.Rect(20, 80, 60, 110)},
		{ID: "mode", Parent: "dialog", Role: RoleRadioButton, Name: "Auto", Action: "Choose", Checked: true, Bounds: image.Rect(20, 120, 100, 150)},
		{ID: "field", Parent: "dialog", Role: RoleTextField, Name: "Message", Action: "Edit", Value: "hi", Bounds: image.Rect(20, 160, 300, 200)},
		{ID: "manual", Parent: "dialog", Role: RoleRadioButton, Name: "Manual", Action: "Choose", Bounds: image.Rect(20, 240, 100, 270)},
		{ID: "token", Parent: "dialog", Role: RoleSecureField, Name: "Token", Action: "Edit", Bounds: image.Rect(20, 280, 300, 320)},
		{ID: "code", Parent: "dialog", Role: RoleCode, Name: "Command", Value: "just build", Bounds: image.Rect(20, 330, 300, 360)},
		{ID: "field-error", Parent: "field", Role: RoleError, Name: "Message is empty", Target: "field"},
		{ID: "status", Parent: "dialog", Role: RoleStatus, Name: "Ready", Bounds: image.Rect(20, 210, 200, 240)},
		{ID: "width", Parent: "dialog", Role: RoleSeparator, Name: "Sidebar width", Value: "272", Focusable: true, Range: ValueRange{Minimum: 200, Maximum: 400, Step: 8}, Bounds: image.Rect(272, 10, 280, 310)},
		{ID: "rule", Parent: "dialog", Role: RoleSeparator, Name: "Rule", Bounds: image.Rect(10, 310, 400, 312)},
	}
	snap := atspiSnapshot(t, 7, "save", nodes)
	for _, n := range nodes {
		CheckATSPINode(t, snap, n)
	}
}
