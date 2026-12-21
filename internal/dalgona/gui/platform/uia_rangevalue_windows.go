//go:build windows && (amd64 || arm64)

package platform

import "math"

func uiaRangeProviderEnter(this *uiaInterface) (uiaQuery, uintptr) {
	q, hr := uiaEnter(this)
	if hr != uiaOK {
		return q, hr
	}
	if _, _, ok := uiaRangeOf(q.node); !ok {
		return q, uiaInvalidOperation
	}
	return q, uiaOK
}

func uiaRangeSetValue(this *uiaInterface, bits uintptr) uintptr {
	q, hr := uiaRangeProviderEnter(this)
	if hr != uiaOK {
		return hr
	}
	text, ok := uiaRangeIntentText(q.node, math.Float64frombits(uint64(bits)))
	if !ok {
		return uiaInvalidArg
	}
	return q.request(AccessibilityIntent{Action: ActionSetValue, Value: text})
}

func uiaDoubleAnswer(this *uiaInterface, out *float64, answer func(q uiaQuery) (float64, uintptr)) uintptr {
	if out == nil {
		return uiaInvalidArg
	}
	*out = 0
	q, hr := uiaRangeProviderEnter(this)
	if hr != uiaOK {
		return hr
	}
	value, hr := answer(q)
	*out = value
	return hr
}

func uiaRangeGetValue(this *uiaInterface, out *float64) uintptr {
	return uiaDoubleAnswer(this, out, func(q uiaQuery) (float64, uintptr) {
		value, _ := q.node.RangeValue()
		return float64(value), uiaOK
	})
}

func uiaRangeMaximum(this *uiaInterface, out *float64) uintptr {
	return uiaDoubleAnswer(this, out, func(q uiaQuery) (float64, uintptr) {
		return float64(q.node.Range.Maximum), uiaOK
	})
}

func uiaRangeMinimum(this *uiaInterface, out *float64) uintptr {
	return uiaDoubleAnswer(this, out, func(q uiaQuery) (float64, uintptr) {
		return float64(q.node.Range.Minimum), uiaOK
	})
}

func uiaRangeLargeChange(this *uiaInterface, out *float64) uintptr {
	return uiaDoubleAnswer(this, out, func(q uiaQuery) (float64, uintptr) {
		return float64(q.node.Range.Step), uiaOK
	})
}

func uiaRangeSmallChange(this *uiaInterface, out *float64) uintptr {
	return uiaDoubleAnswer(this, out, func(q uiaQuery) (float64, uintptr) {
		return float64(q.node.Range.Step), uiaOK
	})
}

func uiaRangeIsReadOnly(this *uiaInterface, out *int32) uintptr {
	if out == nil {
		return uiaInvalidArg
	}
	q, hr := uiaRangeProviderEnter(this)
	*out = uiaWinBool(q.node.Disabled)
	return hr
}
