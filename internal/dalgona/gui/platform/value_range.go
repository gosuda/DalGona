package platform

import "strconv"

type ValueRange struct {
	Minimum, Maximum, Step int
}

func (r ValueRange) contains(value int) bool {
	return r.Step > 0 && r.Minimum >= 0 && r.Minimum <= value && value <= r.Maximum
}

func (n SemanticNode) RangeValue() (int, bool) {
	if n.Role != RoleSeparator || n.Range.Step == 0 {
		return 0, false
	}
	value, err := strconv.Atoi(n.Value)
	return value, err == nil && n.Range.contains(value)
}

func (n SemanticNode) acceptsAdjustment(i AccessibilityIntent) bool {
	if i.Action != ActionIncrement && i.Action != ActionDecrement && (i.Action != ActionSetValue || n.Role != RoleSeparator) {
		return true
	}
	value, ok := n.RangeValue()
	if !ok || n.Disabled {
		return false
	}
	_, ok = n.Range.Adjust(value, i)
	return ok
}

func (r ValueRange) Adjust(current int, i AccessibilityIntent) (int, bool) {
	if !r.contains(current) {
		return 0, false
	}
	if i.Action == ActionIncrement {
		return current + min(r.Maximum-current, r.Step), current < r.Maximum
	}
	if i.Action == ActionDecrement {
		return current - min(current-r.Minimum, r.Step), current > r.Minimum
	}
	value, err := strconv.Atoi(i.Value)
	return value, i.Action == ActionSetValue && err == nil && r.contains(value)
}
