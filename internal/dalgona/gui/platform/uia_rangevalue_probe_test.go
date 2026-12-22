package platform

import (
	"strconv"
	"testing"
)

type uiaProbe struct {
	t        *testing.T
	snap     *SemanticSnapshot
	node     SemanticNode
	patterns map[int32]bool
}

type uiaProbeScene struct {
	control  int32
	patterns []int32
}

var uiaProbeScenes = map[Role]uiaProbeScene{
	RoleButton:      {control: 50000, patterns: []int32{10000}},
	RoleCheckBox:    {control: 50002, patterns: []int32{10015}},
	RoleRadioButton: {control: 50013, patterns: []int32{10010}},
	RoleSwitch:      {control: 50000, patterns: []int32{10015}},
	RoleTextField:   {control: 50004, patterns: []int32{10002, 10014}},
	RoleSecureField: {control: 50004, patterns: []int32{10002}},
	RoleDocument:    {control: 50030, patterns: []int32{10014}},
	RoleTerminal:    {control: 50030, patterns: []int32{10014}},
	RoleCode:        {control: 50020, patterns: []int32{10014}},
	RoleHeading:     {control: 50020},
	RoleAlert:       {control: 50020, patterns: []int32{10014}},
	RoleError:       {control: 50020},
	RoleDialog:      {control: 50033},
	RoleStatus:      {control: 50017, patterns: []int32{10014}},
	RoleSeparator:   {control: 50038},
}

var uiaProbeFocusableRoles = map[Role]bool{
	RoleButton:      true,
	RoleCheckBox:    true,
	RoleRadioButton: true,
	RoleSwitch:      true,
	RoleTextField:   true,
	RoleSecureField: true,
	RoleTerminal:    true,
}

var uiaProbeLiveSettings = map[Role]int32{
	RoleStatus: 1,
	RoleAlert:  2,
	RoleError:  2,
}

var uiaProbePatternIDs = []int32{
	10000, 10002, 10003, 10005,
	10010, 10014, 10015, 10017,
}

func CheckUIANode(t *testing.T, s *SemanticSnapshot, n SemanticNode) {
	t.Helper()
	if s == nil || n.ID == "" {
		t.Fatal("CheckUIANode requires a snapshot and a node identity")
	}
	node, ok := s.Node(n.ID)
	if !ok {
		t.Fatalf("CheckUIANode node %q is not in the snapshot", n.ID)
	}
	p := uiaProbe{t: t, snap: s, node: node}
	p.patterns = p.expectedPatterns()
	p.checkBasics()
	p.checkPatterns()
	p.checkRoleProperties()
	p.checkState()
	p.checkErrors()
	p.checkRange()
}

func (p uiaProbe) wantProperty(id int32, want uiaValue) {
	p.t.Helper()
	if got := uiaProperty(p.snap, p.node, id); !got.same(want) {
		p.t.Errorf("node %s property %d = %+v, want %+v", p.node.ID, id, got, want)
	}
}

func (p uiaProbe) expectedPatterns() map[int32]bool {
	want := map[int32]bool{}
	scene, known := uiaProbeScenes[p.node.Role]
	for _, id := range scene.patterns {
		want[id] = true
	}
	if p.node.Role == RoleDocument && p.node.Value == "" && p.node.TextState == TextReady {
		delete(want, 10014)
	}
	if known {
		want[10017] = true
	}
	_, rangeOK := p.node.RangeValue()
	for _, mod := range []struct {
		pattern int32
		on      bool
	}{
		{10014, p.node.TextContainer},
		{10010, p.node.Selectable},
		{10005, p.node.Expandable},
		{10003, rangeOK},
	} {
		if mod.on {
			want[mod.pattern] = true
		}
	}
	return want
}

func (p uiaProbe) checkBasics() {
	p.t.Helper()
	scene, ok := uiaProbeScenes[p.node.Role]
	if !ok {
		p.t.Fatalf("node %s role %d is outside the UIA rendered-role scenes", p.node.ID, p.node.Role)
	}
	if got := uiaControlType(p.node.Role); got != scene.control {
		p.t.Errorf("node %s control type = %d, want %d", p.node.ID, got, scene.control)
	}
	p.wantProperty(30003, uiaNumber(scene.control))
	p.wantProperty(30005, uiaText(p.node.Name))
	p.wantProperty(30011, uiaText(string(p.node.ID)))
	p.wantProperty(30010, uiaFlag(!p.node.Disabled))
	p.wantProperty(30019, uiaFlag(p.node.Role == RoleSecureField))
	p.wantProperty(30022, uiaFlag(p.node.Bounds.Empty()))
	p.wantProperty(30008, uiaFlag(p.snap.Focus() == p.node.ID))
	p.wantProperty(30009, uiaFlag(p.focusable()))
	if help := uiaProbeHelp(p.node); help == "" {
		p.wantProperty(30013, uiaValue{})
	} else {
		p.wantProperty(30013, uiaText(help))
	}
}

func (p uiaProbe) focusable() bool {
	if p.snap.Focus() == p.node.ID {
		return true
	}
	if p.node.Disabled {
		return false
	}
	return uiaProbeFocusableRoles[p.node.Role] || p.node.Focusable
}

func uiaProbeHelp(n SemanticNode) string {
	help := n.Description
	if n.Disabled && n.Reason != "" {
		if help != "" {
			help += "; "
		}
		help += n.Reason
	}
	if n.Placeholder != "" {
		if help != "" {
			help += "; "
		}
		help += n.Placeholder
	}
	return help
}

func (p uiaProbe) checkPatterns() {
	p.t.Helper()
	for _, pattern := range uiaProbePatternIDs {
		if got := uiaSupportsPattern(p.node, pattern); got != p.patterns[pattern] {
			p.t.Errorf("node %s pattern %d supported %t, want %t", p.node.ID, pattern, got, p.patterns[pattern])
		}
	}
}

func (p uiaProbe) checkRoleProperties() {
	p.t.Helper()
	heading := uiaValue{}
	dialog := uiaValue{}
	live := uiaValue{}
	if p.node.Role == RoleHeading {
		level := int32(80050)
		if p.node.Level >= 1 && p.node.Level <= 9 {
			level += int32(p.node.Level)
		}
		heading = uiaNumber(level)
	}
	if p.node.Role == RoleDialog {
		dialog = uiaFlag(true)
	}
	if setting, ok := uiaProbeLiveSettings[p.node.Role]; ok {
		live = uiaNumber(setting)
	}
	p.wantProperty(30173, heading)
	p.wantProperty(30174, dialog)
	p.wantProperty(30135, live)
	if p.node.Role != RoleRadioButton {
		p.wantProperty(30152, uiaValue{})
		p.wantProperty(30153, uiaValue{})
		return
	}
	place, size := p.setPlace()
	p.wantProperty(30152, uiaNumber(place))
	p.wantProperty(30153, uiaNumber(size))
}

func (p uiaProbe) setPlace() (place, size int32) {
	for _, id := range p.snap.Children(p.node.Parent) {
		sibling, _ := p.snap.Node(id)
		if sibling.Role == p.node.Role {
			size++
		}
		if id == p.node.ID {
			place = size
		}
	}
	return place, size
}

func (p uiaProbe) checkState() {
	p.t.Helper()
	if p.patterns[10015] {
		want := int32(0)
		if p.node.Checked {
			want = int32(1)
		}
		if got := uiaToggleState(p.node); got != want {
			p.t.Errorf("node %s toggle state = %d, want %d", p.node.ID, got, want)
		}
	}
	selected := uiaValue{}
	if p.patterns[10010] {
		selected = uiaFlag(p.node.Selected || p.node.Role == RoleRadioButton && p.node.Checked)
	}
	p.wantProperty(30079, selected)
	expanded := uiaValue{}
	if p.patterns[10005] {
		state := int32(0)
		if p.node.Expanded {
			state = int32(1)
		}
		expanded = uiaNumber(state)
	}
	p.wantProperty(30070, expanded)
}

func (p uiaProbe) checkErrors() {
	p.t.Helper()
	errs := p.errorsFor()
	if len(errs) == 0 {
		p.wantProperty(30105, uiaValue{})
		p.wantProperty(30103, uiaValue{})
		return
	}
	p.wantProperty(30105, uiaValue{kind: uiaElements, nodes: errs})
	p.wantProperty(30103, uiaFlag(false))
}

func (p uiaProbe) errorsFor() []NodeID {
	var errs []NodeID
	var visit func(NodeID)
	visit = func(id NodeID) {
		node, _ := p.snap.Node(id)
		if node.Role == RoleError && node.Target == p.node.ID {
			errs = append(errs, node.ID)
		}
		for _, child := range p.snap.Children(id) {
			visit(child)
		}
	}
	visit(p.snap.Root())
	return errs
}

func (p uiaProbe) checkRange() {
	p.t.Helper()
	value, ok := p.node.RangeValue()
	if !ok {
		for _, property := range []int32{
			30047, 30048, 30049,
			30050, 30051, 30052,
		} {
			p.wantProperty(property, uiaValue{})
		}
		if p.node.Role == RoleSeparator {
			if _, accepted := uiaRangeIntentText(p.node, 0); accepted {
				p.t.Errorf("node %s passive separator accepted range intent 0", p.node.ID)
			}
		}
		return
	}
	p.wantProperty(30047, uiaAmount(float64(value)))
	p.wantProperty(30048, uiaFlag(p.node.Disabled))
	p.wantProperty(30049, uiaAmount(float64(p.node.Range.Minimum)))
	p.wantProperty(30050, uiaAmount(float64(p.node.Range.Maximum)))
	p.wantProperty(30051, uiaAmount(float64(p.node.Range.Step)))
	p.wantProperty(30052, uiaAmount(float64(p.node.Range.Step)))
	if text, accepted := uiaRangeIntentText(p.node, float64(value)); !accepted || text != strconv.Itoa(value) {
		p.t.Errorf("node %s range intent text = (%q, %t), want %q", p.node.ID, text, accepted, strconv.Itoa(value))
	}
	if _, accepted := uiaRangeIntentText(p.node, float64(p.node.Range.Maximum+1)); accepted {
		p.t.Errorf("node %s range intent above maximum accepted", p.node.ID)
	}
}
