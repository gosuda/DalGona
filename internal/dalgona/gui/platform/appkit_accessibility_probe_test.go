package platform

import (
	"image"
	"slices"
	"testing"
	"unicode/utf16"
)

func appKitWireNode(t *testing.T, nodes []wireNode, id NodeID) wireNode {
	t.Helper()
	i := slices.IndexFunc(nodes, func(n wireNode) bool { return n.id == string(id) })
	if i < 0 {
		t.Fatalf("AppKit omitted %q", id)
	}
	return nodes[i]
}

func wireRelation(t *testing.T, nodes []wireNode, at uint32) NodeID {
	t.Helper()
	if at == appKitNone {
		return ""
	}
	if uint64(at) >= uint64(len(nodes)) {
		t.Fatalf("AppKit references node %d in a snapshot of %d nodes", at, len(nodes))
	}
	return NodeID(nodes[at].id)
}

type expectedAXRole struct {
	role      appKitRole
	subrole   appKitSubrole
	abilities uint8
}

var sceneAXRoles = map[Role]expectedAXRole{
	RoleButton:      {appKitButton, appKitNoSubrole, appKitPressable},
	RoleCheckBox:    {appKitCheckBox, appKitNoSubrole, appKitCheckable | appKitPressable},
	RoleRadioButton: {appKitRadioButton, appKitNoSubrole, appKitCheckable | appKitPressable},
	RoleTextField:   {appKitTextField, appKitNoSubrole, appKitEditable | appKitText},
	RoleDocument:    {appKitStaticText, appKitNoSubrole, appKitText},
	RoleCode:        {appKitStaticText, appKitNoSubrole, appKitText},
	RoleHeading:     {appKitHeading, appKitNoSubrole, 0},
	RoleDialog:      {appKitGroup, appKitDialog, 0},
	RoleStatus:      {appKitStaticText, appKitNoSubrole, appKitText},
	RoleAlert:       {appKitStaticText, appKitNoSubrole, appKitText},
	RoleError:       {appKitStaticText, appKitNoSubrole, appKitText},
	RoleSeparator:   {appKitSplitter, appKitNoSubrole, 0},
}

func checkAXRole(t *testing.T, w wireNode, n SemanticNode) {
	t.Helper()
	want, ok := sceneAXRoles[n.Role]
	if !ok {
		t.Fatalf("no independent AppKit expectation for %q (role %d)", n.ID, n.Role)
	}
	if n.Checked {
		want.abilities |= appKitChecked
	}
	if n.Disabled {
		want.abilities |= appKitDisabled
	}
	if (expectedAXRole{w.role, w.subrole, w.abilities}) != want || int(w.level) != n.Level {
		t.Errorf("AppKit %q role=%d/%d abilities=%b level=%d, want %+v level %d", n.ID, w.role, w.subrole, w.abilities, w.level, want, n.Level)
	}
	checkAXStates(t, w, n)
}

func checkAXStates(t *testing.T, w wireNode, n SemanticNode) {
	t.Helper()
	for flag, enabled := range map[uint32]bool{
		1: n.Selectable || n.Role == RoleRadioButton,
		2: n.Selected || n.Role == RoleRadioButton && n.Checked,
		4: n.Expandable, 8: n.Expanded, 512: n.Range.Step > 0,
	} {
		if (w.states&flag != 0) != enabled {
			t.Errorf("AppKit %q flag %d in %b, want %t", n.ID, flag, w.states, enabled)
		}
	}
}

func expectedAXHelp(n SemanticNode) string {
	help := n.Description
	if n.Disabled && n.Reason != "" {
		if help != "" {
			help += "; "
		}
		help += n.Reason
	}
	return help
}

func checkAXValue(t *testing.T, w wireNode, n SemanticNode) {
	t.Helper()
	if w.name != n.Name || w.value != n.Value || w.placeholder != n.Placeholder {
		t.Errorf("AppKit %q name/value/placeholder: %q/%q/%q", n.ID, w.name, w.value, w.placeholder)
	}
	help := expectedAXHelp(n)
	if w.help != help {
		t.Errorf("AppKit %q help %q, want %q", n.ID, w.help, help)
	}
	loc := len(utf16.Encode([]rune(n.Value[:n.Selection.Start])))
	length := len(utf16.Encode([]rune(n.Value[n.Selection.Start:n.Selection.End])))
	if int(w.location) != loc || int(w.length) != length {
		t.Errorf("AppKit %q selection %d+%d, want %d+%d", n.ID, w.location, w.length, loc, length)
	}
	if (ValueRange{Minimum: int(w.minimum), Maximum: int(w.maximum), Step: int(w.step)}) != n.Range {
		t.Errorf("AppKit %q limits %d..%d by %d, want %+v", n.ID, w.minimum, w.maximum, w.step, n.Range)
	}
}

func CheckAppKitNode(t *testing.T, s *SemanticSnapshot, n SemanticNode) {
	t.Helper()
	var encoder appKitSnapshotEncoder
	wire, err := encoder.encode(s)
	if err != nil {
		t.Fatal(err)
	}
	revision, focus, nodes := decodeWireSnapshot(t, wire)
	w := appKitWireNode(t, nodes, n.ID)
	if revision != s.Revision() || wireRelation(t, nodes, focus) != s.Focus() {
		t.Fatalf("AppKit %q snapshot identity or focus changed", n.ID)
	}
	if wireRelation(t, nodes, w.parent) != n.Parent || wireRelation(t, nodes, w.target) != n.Target {
		t.Errorf("AppKit %q lost its parent or error relationship", n.ID)
	}
	b := w.bounds
	if rect := image.Rect(int(b[0]), int(b[1]), int(b[2]), int(b[3])); rect != n.Bounds {
		t.Errorf("AppKit %q bounds %v, want %v", n.ID, rect, n.Bounds)
	}
	checkAXRole(t, w, n)
	checkAXValue(t, w, n)
}
