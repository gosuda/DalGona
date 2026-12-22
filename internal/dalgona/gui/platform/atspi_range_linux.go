//go:build linux

package platform

import (
	"math"
	"strconv"

	"github.com/godbus/dbus/v5"

	"github.com/gosuda/dalgona/internal/dal/textinput"
)

const atspiValue = "org.a11y.atspi.Value"

func (o *atspiObject) adjustable() bool {
	_, ok := o.node.RangeValue()
	return ok
}

func (o *atspiObject) currentValue() float64 {
	value, _ := o.node.RangeValue()
	return float64(value)
}

func atspiRangeTarget(n SemanticNode, value float64) (int, bool) {
	if _, ok := n.RangeValue(); !ok {
		return 0, false
	}
	if math.IsNaN(value) || math.IsInf(value, 0) || value != math.Trunc(value) {
		return 0, false
	}
	if value < float64(n.Range.Minimum) || value > float64(n.Range.Maximum) {
		return 0, false
	}
	return int(value), true
}

func (o *atspiObject) setRangeValue(value float64) ([]any, error) {
	target, ok := atspiRangeTarget(o.node, value)
	if !ok {
		return []any{false}, nil
	}
	return o.request(ActionSetValue, strconv.Itoa(target), textinput.Range{})
}

func (o *atspiObject) setCurrentValueProperty(value dbus.Variant) error {
	number, ok := value.Value().(float64)
	if !ok {
		return atspiInvalid("CurrentValue must be a double but the call carries %s; send the value with signature d", value.Signature().String())
	}
	result, err := o.setRangeValue(number)
	if err != nil {
		return err
	}
	if accepted, _ := result[0].(bool); accepted {
		return nil
	}
	return atspiInvalid("value %v is outside the range %d to %d or is not a whole number of dp; send a whole value inside the published bounds", number, o.node.Range.Minimum, o.node.Range.Maximum)
}

func (o *atspiObject) requestRelative(action AccessibilityAction) ([]any, error) {
	current, ok := o.node.RangeValue()
	if !ok {
		return []any{false}, nil
	}
	if action == ActionIncrement && current >= o.node.Range.Maximum {
		return []any{false}, nil
	}
	if action == ActionDecrement && current <= o.node.Range.Minimum {
		return []any{false}, nil
	}
	return o.request(action, "", textinput.Range{})
}

var atspiValueProperties = map[string]atspiProperty{
	"version":          atspiConstant(uint32(1)),
	"MinimumValue":     atspiRead(func(o *atspiObject) any { return float64(o.node.Range.Minimum) }),
	"MaximumValue":     atspiRead(func(o *atspiObject) any { return float64(o.node.Range.Maximum) }),
	"MinimumIncrement": atspiRead(func(o *atspiObject) any { return float64(o.node.Range.Step) }),
	"CurrentValue":     atspiRead(func(o *atspiObject) any { return o.currentValue() }),
	"Text":             atspiRead(func(o *atspiObject) any { return strconv.Itoa(int(o.currentValue())) }),
}

var atspiValueMembers = map[string]atspiMember{
	"GetCurrentValue":     {out: []any{float64(0)}, call: atspiAnswer(func(o *atspiObject) any { return o.currentValue() })},
	"GetMinimumValue":     {out: []any{float64(0)}, call: atspiAnswer(func(o *atspiObject) any { return float64(o.node.Range.Minimum) })},
	"GetMaximumValue":     {out: []any{float64(0)}, call: atspiAnswer(func(o *atspiObject) any { return float64(o.node.Range.Maximum) })},
	"GetMinimumIncrement": {out: []any{float64(0)}, call: atspiAnswer(func(o *atspiObject) any { return float64(o.node.Range.Step) })},
	"GetText":             {out: []any{""}, call: atspiAnswer(func(o *atspiObject) any { return strconv.Itoa(int(o.currentValue())) })},
	"SetCurrentValue": {in: []any{float64(0)}, out: []any{false}, call: func(o *atspiObject, args []any) ([]any, error) {
		return o.setRangeValue(args[0].(float64))
	}},
}
