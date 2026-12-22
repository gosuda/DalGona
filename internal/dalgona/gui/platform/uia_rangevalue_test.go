package platform

import (
	"math"
	"slices"
	"strconv"
	"testing"
)

func uiaRangeNode() SemanticNode {
	return SemanticNode{
		ID: "split", Role: RoleSeparator, Name: "Divider", Value: "180",
		Range: ValueRange{Minimum: 120, Maximum: 480, Step: 8},
	}
}

func TestUIARangeValuePatternOnlyForAdjustableSeparator(t *testing.T) {
	adjustable := uiaRangeNode()
	passive := adjustable
	passive.Range.Step = 0
	unparsable := adjustable
	unparsable.Value = "wide"
	button := adjustable
	button.Role = RoleButton
	button.Action = "Send"
	cases := []struct {
		name string
		node SemanticNode
		want bool
	}{
		{"adjustable", adjustable, true},
		{"passive", passive, false},
		{"unparsable", unparsable, false},
		{"button with a range", button, false},
		{"separator with no range", SemanticNode{Role: RoleSeparator}, false},
	}
	for _, c := range cases {
		if got := uiaSupportsPattern(c.node, 10003); got != c.want {
			t.Errorf("%s: RangeValuePattern supported %t, want %t", c.name, got, c.want)
		}
	}
	if !uiaSupportsPattern(adjustable, 10017) {
		t.Error("an adjustable separator cannot be scrolled into view through ScrollItem")
	}
}

func TestUIARangeValuePropertiesReportDp(t *testing.T) {
	split := uiaRangeNode()
	disabled := uiaRangeNode()
	disabled.ID, disabled.Disabled = "locked", true
	passive := uiaRangeNode()
	passive.ID, passive.Range = "rule", ValueRange{}
	split.Parent, disabled.Parent, passive.Parent = "doc", "doc", "doc"
	s := uiaTestSnapshot(t, 1, "",
		SemanticNode{ID: "doc", Role: RoleDocument},
		split,
		disabled,
		passive,
		SemanticNode{ID: "note", Parent: "doc", Role: RoleStatus, Name: "Ready"},
		SemanticNode{ID: "alert", Parent: "doc", Role: RoleAlert, Name: "Disconnected"},
		SemanticNode{ID: "fault", Parent: "doc", Role: RoleError, Name: "Save failed", Target: "split"},
	)
	cases := []struct {
		node     NodeID
		property int32
		want     uiaValue
	}{
		{"split", 30047, uiaAmount(180)},
		{"split", 30048, uiaFlag(false)},
		{"split", 30049, uiaAmount(120)},
		{"split", 30050, uiaAmount(480)},
		{"split", 30051, uiaAmount(8)},
		{"split", 30052, uiaAmount(8)},
		{"locked", 30048, uiaFlag(true)},
		{"locked", 30047, uiaAmount(180)},
	}
	for _, c := range cases {
		n, _ := s.Node(c.node)
		if got := uiaProperty(s, n, c.property); !got.same(c.want) {
			t.Errorf("%s property %d = %+v, want %+v", c.node, c.property, got, c.want)
		}
	}
	rule, _ := s.Node("rule")
	for _, property := range []int32{30047, 30048, 30049, 30050, 30051, 30052} {
		if got := uiaProperty(s, rule, property); got.kind != uiaEmpty {
			t.Errorf("passive separator property %d = %+v, want empty", property, got)
		}
	}
	live := []struct {
		node NodeID
		want uiaValue
	}{
		{"note", uiaNumber(1)},
		{"alert", uiaNumber(2)},
		{"fault", uiaNumber(2)},
		{"split", uiaValue{}},
	}
	for _, c := range live {
		n, _ := s.Node(c.node)
		if got := uiaProperty(s, n, 30135); !got.same(c.want) {
			t.Errorf("%s LiveSetting property = %+v, want %+v", c.node, got, c.want)
		}
	}
}

func TestUIARangeIntentTextAcceptsOnlyFiniteIntegralInBounds(t *testing.T) {
	node := uiaRangeNode()
	passive := node
	passive.Range.Step = 0
	inverted := node
	inverted.Range.Minimum, inverted.Range.Maximum = 480, 120
	cases := []struct {
		name string
		node SemanticNode
		val  float64
		want string
		ok   bool
	}{
		{"inside", node, 180, "180", true},
		{"minimum", node, 120, "120", true},
		{"maximum", node, 480, "480", true},
		{"below", node, 119, "", false},
		{"above", node, 481, "", false},
		{"fractional", node, 180.5, "", false},
		{"nan", node, math.NaN(), "", false},
		{"positive infinity", node, math.Inf(1), "", false},
		{"negative infinity", node, math.Inf(-1), "", false},
		{"passive", passive, 180, "", false},
		{"inverted bounds", inverted, 300, "", false},
	}
	for _, c := range cases {
		text, ok := uiaRangeIntentText(c.node, c.val)
		if text != c.want || ok != c.ok {
			t.Errorf("%s: intent text = (%q, %t), want (%q, %t)", c.name, text, ok, c.want, c.ok)
		}
	}
}

func uiaRangeSnapshot(t *testing.T, revision uint64, split SemanticNode) *SemanticSnapshot {
	t.Helper()
	split.Parent = "doc"
	return uiaTestSnapshot(t, revision, "", SemanticNode{ID: "doc", Role: RoleDocument}, split)
}

func TestUIARangeChangesRaisePropertyEvents(t *testing.T) {
	before := uiaRangeSnapshot(t, 1, uiaRangeNode())
	cases := []struct {
		name   string
		change func(n *SemanticNode)
		want   []uiaEvent
	}{
		{"value", func(n *SemanticNode) { n.Value = "188" }, []uiaEvent{
			{kind: uiaPropertyChange, node: "split", id: 30047, previous: uiaAmount(180), next: uiaAmount(188)},
		}},
		{"minimum", func(n *SemanticNode) { n.Range.Minimum = 100 }, []uiaEvent{
			{kind: uiaPropertyChange, node: "split", id: 30049, previous: uiaAmount(120), next: uiaAmount(100)},
		}},
		{"disabled", func(n *SemanticNode) { n.Disabled = true }, []uiaEvent{
			{kind: uiaPropertyChange, node: "split", id: 30010, previous: uiaFlag(true), next: uiaFlag(false)},
			{kind: uiaPropertyChange, node: "split", id: 30048, previous: uiaFlag(false), next: uiaFlag(true)},
		}},
	}
	for _, c := range cases {
		next := uiaRangeNode()
		c.change(&next)
		got := uiaChanges(before, uiaRangeSnapshot(t, 2, next))
		if texts := uiaEventTexts(got); !slices.Equal(texts, uiaEventTexts(c.want)) {
			t.Errorf("%s: events %q, want %q", c.name, texts, uiaEventTexts(c.want))
		}
	}
}

func uiaCheckRetainedChannel(t *testing.T, s *SemanticSnapshot, id NodeID, name string, live uiaValue) {
	t.Helper()
	n, _ := s.Node(id)
	if !uiaSupportsPattern(n, 10014) {
		t.Errorf("%s: TextPattern supported = false, want true", id)
	}
	if uiaSupportsTextSelection(s, n) {
		t.Errorf("%s: TextSelection supported = true, want false", id)
	}
	if uiaSupportsPattern(n, 10002) {
		t.Errorf("%s: ValuePattern supported = true, want false", id)
	}
	if got := uiaProperty(s, n, 30005); !got.same(uiaText(name)) {
		t.Errorf("%s Name property = %+v, want %q", id, got, name)
	}
	if got := uiaProperty(s, n, 30009); !got.same(uiaFlag(false)) {
		t.Errorf("%s IsKeyboardFocusable property = %+v, want false", id, got)
	}
	if got := uiaProperty(s, n, 30135); !got.same(live) {
		t.Errorf("%s LiveSetting property = %+v, want %+v", id, got, live)
	}
}

func TestUIAAlertStatusChannelsExposeRetainedValueAsText(t *testing.T) {
	alert := SemanticNode{ID: "alert-channel", Parent: "doc", Role: RoleAlert, Name: "Alert", Value: ""}
	status := SemanticNode{ID: "status-channel", Parent: "doc", Role: RoleStatus, Name: "Status", Value: "queue full"}
	field := SemanticNode{ID: "field", Parent: "doc", Role: RoleTextField, Name: "Field", Action: "Edit", Value: "Ada"}
	fault := SemanticNode{ID: "fault", Parent: "doc", Role: RoleError, Name: "Save failed", Target: "field"}
	doc := SemanticNode{ID: "doc", Role: RoleDocument}
	beforeAlert := alert
	afterAlert := alert
	afterAlert.Value = "queue full"
	before := uiaTestSnapshot(t, 1, "", doc, beforeAlert, status, field, fault)
	after := uiaTestSnapshot(t, 2, "", doc, afterAlert, status, field, fault)
	identical := uiaTestSnapshot(t, 3, "", doc, afterAlert, status, field, fault)
	uiaCheckRetainedChannel(t, after, "alert-channel", "Alert", uiaNumber(2))
	uiaCheckRetainedChannel(t, after, "status-channel", "Status", uiaNumber(1))
	uiaCheckRetainedChannel(t, before, "status-channel", "Status", uiaNumber(1))
	faultNode, _ := after.Node("fault")
	if uiaSupportsPattern(faultNode, 10014) {
		t.Errorf("fault: TextPattern supported = true, want false")
	}
	fieldNode, _ := after.Node("field")
	if !uiaSupportsTextSelection(after, fieldNode) {
		t.Errorf("field TextSelection supported = false, want true")
	}
	selectionCases := []struct {
		name  string
		nodes []SemanticNode
		id    NodeID
		want  bool
	}{
		{"selectable container part", []SemanticNode{{ID: "doc", Role: RoleDocument, TextContainer: true, TextSelectable: true}, {ID: "part", Parent: "doc", Role: RoleDocument, Value: "hello", TextGroup: "doc"}}, "part", true},
		{"nonselectable container part", []SemanticNode{{ID: "doc", Role: RoleDocument, TextContainer: true}, {ID: "part", Parent: "doc", Role: RoleDocument, Value: "hello", TextGroup: "doc"}}, "part", false},
		{"selectable container", []SemanticNode{{ID: "doc", Role: RoleDocument, TextContainer: true, TextSelectable: true}}, "doc", true},
		{"nonselectable container", []SemanticNode{{ID: "doc", Role: RoleDocument, TextContainer: true}}, "doc", false},
		{"leaf document", []SemanticNode{{ID: "doc", Role: RoleDocument, Value: "hello"}}, "doc", true},
	}
	for _, c := range selectionCases {
		snap := uiaTestSnapshot(t, 1, "", c.nodes...)
		node, _ := snap.Node(c.id)
		if got := uiaSupportsTextSelection(snap, node); got != c.want {
			t.Errorf("%s: TextSelection supported %t, want %t", c.name, got, c.want)
		}
	}
	if got := uiaProperty(after, fieldNode, 30105); !got.same(uiaValue{kind: uiaElements, nodes: []NodeID{"fault"}}) {
		t.Errorf("field DescribedBy property = %+v, want [fault]", got)
	}
	if got := uiaProperty(after, fieldNode, 30103); !got.same(uiaFlag(false)) {
		t.Errorf("field IsDataValid property = %+v, want false", got)
	}
	got := uiaChanges(before, after)
	want := []uiaEvent{{kind: uiaRaise, node: "alert-channel", id: 20015}}
	if texts := uiaEventTexts(got); !slices.Equal(texts, uiaEventTexts(want)) {
		t.Errorf("alert value change events %q, want %q", texts, uiaEventTexts(want))
	}
	if got := uiaChanges(after, identical); len(got) != 0 {
		t.Errorf("identical channel snapshots events = %+v, want none", got)
	}
}

func TestUIANoticeQueueKeepsLatestInOrderUnderOverflow(t *testing.T) {
	var q uiaNoticeQueue
	var pushed []Announcement
	for i := range uiaNoticeLimit + 3 {
		n := Announcement{Kind: AnnounceFailure, Text: strconv.Itoa(i)}
		pushed = append(pushed, n)
		q.push(n)
	}
	got := q.drain()
	if !slices.Equal(got, pushed[3:]) {
		t.Errorf("drained %v, want latest in order %v", got, pushed[3:])
	}
	if len(got) != uiaNoticeLimit {
		t.Errorf("drain length = %d, want %d", len(got), uiaNoticeLimit)
	}
}

func TestUIANoticeQueueDrainsInOrderThenRefills(t *testing.T) {
	var q uiaNoticeQueue
	first := []Announcement{{Kind: AnnounceProgress, Text: "saved"}, {Kind: AnnounceFailure, Text: "boom"}}
	for _, n := range first {
		q.push(n)
	}
	if got := q.drain(); !slices.Equal(got, first) {
		t.Errorf("first drain = %v, want %v", got, first)
	}
	if got := q.drain(); len(got) != 0 {
		t.Errorf("second drain = %v, want empty", got)
	}
	second := []Announcement{{Kind: AnnounceCompletion, Text: "done"}}
	q.push(second[0])
	if got := q.drain(); !slices.Equal(got, second) {
		t.Errorf("refilled drain = %v, want %v", got, second)
	}
}
