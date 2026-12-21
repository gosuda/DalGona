package platform

import (
	"bytes"
	"errors"
	"slices"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/gosuda/dalgona/internal/dal/textinput"
)

func axRangeSnapshot(t *testing.T, revision uint64, nodes []SemanticNode) (*AccessibilityTree, *SemanticSnapshot) {
	t.Helper()
	snap, err := NewSemanticSnapshot(revision, "", nodes)
	if err != nil {
		t.Fatal(err)
	}
	tree := NewAccessibilityTree(4, nil)
	tree.Publish(snap)
	return tree, snap
}

func axAdjustableNodes() []SemanticNode {
	return []SemanticNode{
		{ID: "root", Role: RoleDocument, Name: "Settings"},
		{ID: "divider", Parent: "root", Role: RoleSeparator, Name: "Sidebar width", Value: "240", Range: ValueRange{Minimum: 120, Maximum: 480, Step: 8}},
		{ID: "passive", Parent: "root", Role: RoleSeparator, Name: "Rule"},
		{ID: "off", Parent: "root", Role: RoleSeparator, Name: "Collapsed width", Value: "240", Disabled: true, Range: ValueRange{Minimum: 120, Maximum: 480, Step: 8}},
		{ID: "composer", Parent: "root", Role: RoleTextField, Name: "Message", Action: "Edit", Value: "draft"},
	}
}

func checkAdjustableDivider(t *testing.T, w wireNode) {
	t.Helper()
	if w.role != 17 || w.minimum != 120 || w.maximum != 480 || w.step != 8 || w.value != "240" {
		t.Fatalf("adjustable divider %+v, want splitter role 17 with range 120/480/8 at 240", w)
	}
	if w.states&512 == 0 || w.abilities&4 != 0 {
		t.Fatalf("adjustable divider states %d abilities %b, want adjustable set and pressable clear", w.states, w.abilities)
	}
}

func checkPassiveSeparator(t *testing.T, w wireNode) {
	t.Helper()
	if w.role != 17 || w.minimum != 0 || w.maximum != 0 || w.step != 0 || w.states&512 != 0 {
		t.Fatalf("passive separator %+v, want splitter role 17 with zero range and adjustable clear", w)
	}
}

func checkSnapshotNodes(t *testing.T, snap *SemanticSnapshot, ids []NodeID) {
	t.Helper()
	for _, id := range ids {
		node, ok := snap.Node(id)
		if !ok {
			t.Fatalf("node %s missing from the snapshot", id)
		}
		CheckAppKitNode(t, snap, node)
	}
}

func TestAppKitAdjustableSeparatorEncodesRange(t *testing.T) {
	_, snap := axRangeSnapshot(t, 4, axAdjustableNodes())
	var encoder appKitSnapshotEncoder
	wire, err := encoder.encode(snap)
	if err != nil {
		t.Fatal(err)
	}
	_, _, got := decodeWireSnapshot(t, wire)
	divider := appKitWireNode(t, got, "divider")
	checkAdjustableDivider(t, divider)
	passive := appKitWireNode(t, got, "passive")
	checkPassiveSeparator(t, passive)
	checkSnapshotNodes(t, snap, []NodeID{"divider", "passive", "off", "composer"})
}

type adjustableIntentCase struct {
	name     string
	record   appKitIntent
	want     AccessibilityIntent
	sentinel error
	refused  bool
}

func checkAdjustableIntent(t *testing.T, snap *SemanticSnapshot, tc adjustableIntentCase) {
	t.Helper()
	got, err := resolveWire(t, snap, wireIntent(tc.record))
	if tc.refused {
		if err == nil {
			t.Fatalf("intent %+v was accepted, want refusal", got)
		}
		return
	}
	if tc.sentinel != nil {
		if !errors.Is(err, tc.sentinel) {
			t.Fatalf("intent %+v error %v, want %v", got, err, tc.sentinel)
		}
		return
	}
	if err != nil || got != tc.want {
		t.Fatalf("intent %+v, %v; want %+v", got, err, tc.want)
	}
}

func TestAppKitAdjustableIntentBoundaries(t *testing.T) {
	_, snap := axRangeSnapshot(t, 4, axAdjustableNodes())
	cases := []adjustableIntentCase{
		{
			"increment",
			appKitIntent{revision: 4, action: ActionIncrement, node: "divider"},
			AccessibilityIntent{Node: "divider", Revision: 4, Action: ActionIncrement},
			nil, false,
		},
		{
			"decrement",
			appKitIntent{revision: 4, action: ActionDecrement, node: "divider"},
			AccessibilityIntent{Node: "divider", Revision: 4, Action: ActionDecrement},
			nil, false,
		},
		{
			"increment passive",
			appKitIntent{revision: 4, action: ActionIncrement, node: "passive"},
			AccessibilityIntent{},
			ErrElementUnavailable, false,
		},
		{
			"increment text field",
			appKitIntent{revision: 4, action: ActionIncrement, node: "composer"},
			AccessibilityIntent{},
			ErrElementUnavailable, false,
		},
		{
			"increment disabled",
			appKitIntent{revision: 4, action: ActionIncrement, node: "off"},
			AccessibilityIntent{},
			ErrElementUnavailable, false,
		},
		{
			"increment with value",
			appKitIntent{revision: 4, action: ActionIncrement, node: "divider", value: utf16.Encode([]rune("240"))},
			AccessibilityIntent{},
			errAppKitIntent, false,
		},
		{
			"set at minimum",
			appKitIntent{revision: 4, action: ActionSetValue, node: "divider", value: utf16.Encode([]rune("120"))},
			AccessibilityIntent{Node: "divider", Revision: 4, Action: ActionSetValue, Value: "120", Selection: textinput.Range{Start: 3, End: 3}},
			nil, false,
		},
		{
			"set at maximum",
			appKitIntent{revision: 4, action: ActionSetValue, node: "divider", value: utf16.Encode([]rune("480"))},
			AccessibilityIntent{Node: "divider", Revision: 4, Action: ActionSetValue, Value: "480", Selection: textinput.Range{Start: 3, End: 3}},
			nil, false,
		},
		{
			"set below minimum",
			appKitIntent{revision: 4, action: ActionSetValue, node: "divider", value: utf16.Encode([]rune("119"))},
			AccessibilityIntent{},
			ErrElementUnavailable, false,
		},
		{
			"set above maximum",
			appKitIntent{revision: 4, action: ActionSetValue, node: "divider", value: utf16.Encode([]rune("481"))},
			AccessibilityIntent{},
			ErrElementUnavailable, false,
		},
		{
			"set fractional",
			appKitIntent{revision: 4, action: ActionSetValue, node: "divider", value: utf16.Encode([]rune("12.5"))},
			AccessibilityIntent{},
			nil, true,
		},
		{
			"set empty",
			appKitIntent{revision: 4, action: ActionSetValue, node: "divider"},
			AccessibilityIntent{},
			nil, true,
		},
		{
			"set overflow",
			appKitIntent{revision: 4, action: ActionSetValue, node: "divider", value: utf16.Encode([]rune("9999999999999999999"))},
			AccessibilityIntent{},
			nil, true,
		},
		{
			"set disabled",
			appKitIntent{revision: 4, action: ActionSetValue, node: "off", value: utf16.Encode([]rune("240"))},
			AccessibilityIntent{},
			ErrElementUnavailable, false,
		},
		{
			"set passive",
			appKitIntent{revision: 4, action: ActionSetValue, node: "passive", value: utf16.Encode([]rune("240"))},
			AccessibilityIntent{},
			ErrElementUnavailable, false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			checkAdjustableIntent(t, snap, tc)
		})
	}
}

func nextQueuedIntent(t *testing.T, tree *AccessibilityTree) AccessibilityIntent {
	t.Helper()
	select {
	case got := <-tree.Intents():
		return got
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for a queued intent")
	}
	return AccessibilityIntent{}
}

func TestServeAppKitIntentsQueuesAdjustments(t *testing.T) {
	tree, _ := axRangeSnapshot(t, 4, axAdjustableNodes())
	stream := slices.Concat(
		wireIntent(appKitIntent{revision: 3, action: ActionIncrement, node: "divider"}),
		wireIntent(appKitIntent{revision: 4, action: ActionIncrement, node: "divider"}),
		wireIntent(appKitIntent{revision: 4, action: ActionDecrement, node: "divider"}),
	)
	var refused []error
	if err := serveAppKitIntents(bytes.NewReader(stream), tree, func(err error) { refused = append(refused, err) }); err != nil {
		t.Fatal(err)
	}
	if len(refused) != 1 || !errors.Is(refused[0], ErrElementUnavailable) {
		t.Fatalf("refusals %v, want one stale adjustment", refused)
	}
	want := []AccessibilityIntent{
		{Node: "divider", Revision: 4, Action: ActionIncrement},
		{Node: "divider", Revision: 4, Action: ActionDecrement},
	}
	for _, w := range want {
		if got := nextQueuedIntent(t, tree); got != w {
			t.Fatalf("queued %+v, want %+v", got, w)
		}
	}
}

func TestAppKitIntentReaderAcceptsOnlyKnownActions(t *testing.T) {
	for _, action := range []AccessibilityAction{ActionIncrement, ActionDecrement} {
		record := appKitIntent{revision: 4, action: action, node: "divider"}
		got, err := readAppKitIntent(bytes.NewReader(wireIntent(record)), new([appKitIntentHeader]byte))
		if err != nil || got.action != action || got.node != "divider" {
			t.Errorf("action %d read %+v, %v", action, got, err)
		}
	}
	for _, action := range []AccessibilityAction{0, ActionDecrement + 1} {
		record := appKitIntent{revision: 4, action: action, node: "divider"}
		if _, err := readAppKitIntent(bytes.NewReader(wireIntent(record)), new([appKitIntentHeader]byte)); !errors.Is(err, errAppKitIntent) {
			t.Errorf("action %d error %v, want errAppKitIntent", action, err)
		}
	}
}

func TestCheckAppKitNodeCoversSceneRoles(t *testing.T) {
	nodes := []SemanticNode{
		{ID: "root", Role: RoleDocument, Name: "Window"},
		{ID: "dialog", Parent: "root", Role: RoleDialog, Name: "Confirm"},
		{ID: "heading", Parent: "root", Role: RoleHeading, Name: "Title", Level: 3},
		{ID: "send", Parent: "root", Role: RoleButton, Name: "Send", Action: "Send", Disabled: true, Reason: "Offline", Selectable: true, Selected: true},
		{ID: "auto", Parent: "root", Role: RoleRadioButton, Name: "Auto", Action: "Select", Checked: true},
		{ID: "icons", Parent: "root", Role: RoleCheckBox, Name: "Icons", Action: "Toggle", Checked: true},
		{ID: "field", Parent: "root", Role: RoleTextField, Name: "Message", Action: "Edit", Value: "draft", Selection: textinput.Range{Start: 1, End: 3}, Placeholder: "Write a message"},
		{ID: "status", Parent: "root", Role: RoleStatus, Name: "Ready", Value: "Ready"},
		{ID: "field-error", Parent: "root", Role: RoleError, Name: "The message is empty", Target: "field"},
		{ID: "divider", Parent: "root", Role: RoleSeparator, Name: "Sidebar width", Value: "320", Range: ValueRange{Minimum: 160, Maximum: 640, Step: 16}},
	}
	_, snap := axRangeSnapshot(t, 7, nodes)
	checkSnapshotNodes(t, snap, []NodeID{"dialog", "heading", "send", "auto", "icons", "field", "status", "field-error", "divider"})
}

func TestAppKitDividerRefusesOnlyTheUnavailableDirection(t *testing.T) {
	for _, edge := range []struct {
		value            string
		blocked, allowed AccessibilityAction
	}{
		{"120", ActionDecrement, ActionIncrement},
		{"480", ActionIncrement, ActionDecrement},
	} {
		nodes := axAdjustableNodes()
		nodes[1].Value = edge.value
		_, snap := axRangeSnapshot(t, 4, nodes)
		record := appKitIntent{revision: 4, action: edge.blocked, node: "divider"}
		if _, err := resolveWire(t, snap, wireIntent(record)); !errors.Is(err, ErrElementUnavailable) {
			t.Errorf("adjusting beyond %s returned %v, want unavailable", edge.value, err)
		}
		record.action = edge.allowed
		if got, err := resolveWire(t, snap, wireIntent(record)); err != nil || got.Action != edge.allowed {
			t.Errorf("adjusting back from %s gave %+v, %v", edge.value, got, err)
		}
	}
}
