//go:build windows && (amd64 || arm64)

package platform

import (
	"image"
	"math"
	"reflect"
	"runtime"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/gosuda/dalgona/internal/dal/textinput"
)

var (
	uiaTestIIDRangeValue   = windows.GUID{Data1: 0x36dc7aef, Data2: 0x33e6, Data3: 0x4691, Data4: [8]byte{0xaf, 0xe1, 0x2b, 0xe7, 0x27, 0x4b, 0x3d, 0x33}}
	uiaTestIIDRangePattern = windows.GUID{Data1: 0x59213f4f, Data2: 0x7346, Data3: 0x49e5, Data4: [8]byte{0xb1, 0x20, 0x80, 0x55, 0x59, 0x87, 0xa1, 0x48}}
)

func uiaRangeElement(t *testing.T, split SemanticNode) (*AccessibilityTree, *uiaElement) {
	t.Helper()
	if err := uiaReady(); err != nil {
		t.Fatal(err)
	}
	split.Parent = "doc"
	tree := NewAccessibilityTree(4, nil)
	tree.Publish(uiaTestSnapshot(t, 1, "",
		SemanticNode{ID: "doc", Role: RoleDocument, Bounds: image.Rect(0, 0, 400, 300)},
		split,
	))
	b := &uiaBridge{elements: map[NodeID]*uiaElement{}}
	b.tree.Store(tree)
	b.window = newUIAElement(b, "", 0)
	return tree, b.element("split", RoleSeparator)
}

func uiaNoIntent(t *testing.T, tree *AccessibilityTree) {
	t.Helper()
	select {
	case intent := <-tree.Intents():
		t.Fatalf("published unexpected intent %+v", intent)
	default:
	}
}

func uiaTestAddress[T any](t *testing.T, p *T) uintptr {
	t.Helper()
	var pins runtime.Pinner
	t.Cleanup(pins.Unpin)
	pins.Pin(p)
	return reflect.ValueOf(p).Pointer()
}

func uiaRangeDouble(t *testing.T, slot uintptr, el *uiaElement) float64 {
	t.Helper()
	var out float64
	if hr, _, _ := syscall.SyscallN(slot, uiaPointer(&el.rangeValue), uiaTestAddress(t, &out)); hr != 0 {
		t.Fatalf("RangeValue getter slot failed with %#x", hr)
	}
	return out
}

func TestUIARangeValueVtableAnswersGettersAndQueuesSetValue(t *testing.T) {
	tree, el := uiaRangeElement(t, uiaRangeNode())
	checkUIARangeIdentity(t, el)
	checkUIARangeGetters(t, el)
	checkUIARangeInvalidSetValue(t, tree, el)
	checkUIARangeSetValue(t, tree, el)
}

func checkUIARangeIdentity(t *testing.T, el *uiaElement) {
	t.Helper()
	var out uintptr
	if hr, _, _ := syscall.SyscallN(uiaCallbacks.simple[0], uiaPointer(&el.simple), uiaTestAddress(t, &uiaTestIIDRangeValue), uiaTestAddress(t, &out)); hr != 0 || out != uiaPointer(&el.rangeValue) {
		t.Fatalf("QueryInterface(IRangeValueProvider) = %#x, %#x", hr, out)
	}
	if hr, _, _ := syscall.SyscallN(uiaCallbacks.rangeValue[2], uiaPointer(&el.rangeValue)); hr != 0 {
		t.Fatalf("Release after QueryInterface left %d references, want 0", hr)
	}
	if hr, _, _ := syscall.SyscallN(uiaCallbacks.simple[4], uiaPointer(&el.simple), 10003, uiaTestAddress(t, &out)); hr != 0 || out != uiaPointer(&el.rangeValue) {
		t.Fatalf("GetPatternProvider(RangeValue) = %#x, %#x", hr, out)
	}
	if hr, _, _ := syscall.SyscallN(uiaCallbacks.rangeValue[2], uiaPointer(&el.rangeValue)); hr != 0 {
		t.Fatalf("Release after GetPatternProvider left %d references, want 0", hr)
	}
}

func checkUIARangeGetters(t *testing.T, el *uiaElement) {
	t.Helper()
	if uiaCallbacks.rangeValue[3] != uiaRangeValueThunk() || uiaCallbacks.rangeValue[3] == uiaRangeValueCallback {
		t.Fatal("SetValue vtable slot is not the native double thunk")
	}
	getters := []struct {
		slot int
		want float64
	}{
		{4, 180},
		{6, 480},
		{7, 120},
		{8, 8},
		{9, 8},
	}
	for _, g := range getters {
		if got := uiaRangeDouble(t, uiaCallbacks.rangeValue[g.slot], el); got != g.want {
			t.Errorf("RangeValue getter slot %d = %v, want %v", g.slot, got, g.want)
		}
	}
	var readOnly int32
	if hr, _, _ := syscall.SyscallN(uiaCallbacks.rangeValue[5], uiaPointer(&el.rangeValue), uiaTestAddress(t, &readOnly)); hr != 0 || readOnly != 0 {
		t.Fatalf("get_IsReadOnly = %#x, %d", hr, readOnly)
	}
}

func checkUIARangeInvalidSetValue(t *testing.T, tree *AccessibilityTree, el *uiaElement) {
	t.Helper()
	for _, val := range []float64{481, math.NaN(), math.Inf(1), 180.5} {
		if hr := uiaRangeSetValue(&el.rangeValue, uintptr(math.Float64bits(val))); hr != 0x80070057 {
			t.Fatalf("SetValue(%v) = %#x, want E_INVALIDARG", val, hr)
		}
	}
	uiaNoIntent(t, tree)
}

func checkUIARangeSetValue(t *testing.T, tree *AccessibilityTree, el *uiaElement) {
	t.Helper()
	if hr := uiaRangeSetValue(&el.rangeValue, uintptr(math.Float64bits(188))); hr != 0 {
		t.Fatalf("SetValue(188) = %#x", hr)
	}
	select {
	case intent := <-tree.Intents():
		if intent.Node != "split" || intent.Action != ActionSetValue || intent.Value != "188" || intent.Revision != 1 {
			t.Fatalf("SetValue published %+v", intent)
		}
	default:
		t.Fatal("SetValue published no intent")
	}
}

func TestUIARangeValuePassiveSeparatorOffersNoPattern(t *testing.T) {
	passive := uiaRangeNode()
	passive.Range = ValueRange{}
	tree, el := uiaRangeElement(t, passive)
	var out uintptr
	if hr, _, _ := syscall.SyscallN(uiaCallbacks.simple[0], uiaPointer(&el.simple), uiaTestAddress(t, &uiaTestIIDRangeValue), uiaTestAddress(t, &out)); hr != 0x80004002 || out != 0 {
		t.Fatalf("passive QueryInterface(IRangeValueProvider) = %#x, %#x, want E_NOINTERFACE", hr, out)
	}
	if hr, _, _ := syscall.SyscallN(uiaCallbacks.simple[4], uiaPointer(&el.simple), 10003, uiaTestAddress(t, &out)); hr != 0 || out != 0 {
		t.Fatalf("passive GetPatternProvider(RangeValue) = %#x, %#x", hr, out)
	}
	var amount float64
	if hr := uiaRangeGetValue(&el.rangeValue, &amount); hr != 0x80131509 {
		t.Fatalf("passive get_Value = %#x, want the unsupported-operation result", hr)
	}
	if hr := uiaRangeSetValue(&el.rangeValue, uintptr(math.Float64bits(188))); hr != 0x80131509 {
		t.Fatalf("passive SetValue = %#x, want the unsupported-operation result", hr)
	}
	uiaNoIntent(t, tree)
}

func TestUIARangeValueReadOnlyQueuesNothing(t *testing.T) {
	locked := uiaRangeNode()
	locked.Disabled = true
	tree, el := uiaRangeElement(t, locked)
	var readOnly int32
	if hr, _, _ := syscall.SyscallN(uiaCallbacks.rangeValue[5], uiaPointer(&el.rangeValue), uiaTestAddress(t, &readOnly)); hr != 0 || readOnly != 1 {
		t.Fatalf("disabled get_IsReadOnly = %#x, %d, want true", hr, readOnly)
	}
	if hr := uiaRangeSetValue(&el.rangeValue, uintptr(math.Float64bits(200))); hr != 0x80040200 {
		t.Fatalf("read-only SetValue = %#x, want the not-enabled result", hr)
	}
	if hr := uiaRangeSetValue(&el.rangeValue, uintptr(math.Float64bits(9999))); hr != 0x80070057 {
		t.Fatalf("read-only out-of-range SetValue = %#x, want E_INVALIDARG", hr)
	}
	uiaNoIntent(t, tree)
}

func uiaClientDouble(t *testing.T, element *uiaTestCOM, property uintptr) float64 {
	t.Helper()
	var v uiaVariant
	hr, _, _ := syscall.SyscallN(element.vtbl[10], uiaTestAddress(t, element), property, uiaTestAddress(t, &v))
	if uiaFailed(hr) {
		t.Fatalf("GetCurrentPropertyValue(%d) failed with HRESULT %#x", property, hr)
	}
	defer v.clear()
	if v.kind != 5 {
		t.Fatalf("property %d has VARTYPE %d, want VT_R8", property, v.kind)
	}
	return math.Float64frombits(uint64(v.value))
}

func TestUIARangeValueThroughAutomationClient(t *testing.T) {
	w := uiaOpenTestWindow(t)
	split := uiaRangeNode()
	split.Bounds = image.Rect(20, 20, 36, 300)
	split.Parent = "doc"
	tree := NewAccessibilityTree(4, nil)
	tree.Publish(uiaTestSnapshot(t, 1, "",
		SemanticNode{ID: "doc", Role: RoleDocument, Bounds: image.Rect(0, 0, 400, 300)},
		split,
	))
	var detach func()
	var attachErr error
	w.run(func() { detach, attachErr = AttachUIA(w.hwnd, tree) })
	if attachErr != nil {
		t.Fatal(attachErr)
	}
	t.Cleanup(detach)
	automation := uiaClientAutomation(t)
	element := uiaClientElementAt(t, automation, w.hwnd, image.Pt(28, 100))
	if got := uiaClientString(t, element, 30011); got != "split" {
		t.Fatalf("ElementFromPoint over the divider found %q", got)
	}
	if got := uiaClientDouble(t, element, 30047); got != 180 {
		t.Fatalf("RangeValue property = %v, want 180", got)
	}
	if got := uiaClientDouble(t, element, 30049); got != 120 {
		t.Fatalf("RangeValue minimum property = %v, want 120", got)
	}
	if got := uiaClientDouble(t, element, 30050); got != 480 {
		t.Fatalf("RangeValue maximum property = %v, want 480", got)
	}
	checkUIARangePattern(t, element)
}

func checkUIARangePattern(t *testing.T, element *uiaTestCOM) {
	t.Helper()
	var pattern *uiaTestCOM
	hr, _, _ := syscall.SyscallN(element.vtbl[14], uiaTestAddress(t, element), 10003, uiaTestAddress(t, &uiaTestIIDRangePattern), uiaTestAddress(t, &pattern))
	if uiaFailed(hr) || pattern == nil {
		t.Fatalf("GetCurrentPatternAs(RangeValue) failed with HRESULT %#x", hr)
	}
	defer uiaComRelease(pattern)
	getters := []struct {
		slot int
		want float64
	}{
		{4, 180},
		{6, 480},
		{7, 120},
		{8, 8},
		{9, 8},
	}
	for _, g := range getters {
		var amount float64
		if hr, _, _ := syscall.SyscallN(pattern.vtbl[g.slot], uiaTestAddress(t, pattern), uiaTestAddress(t, &amount)); hr != 0 || amount != g.want {
			t.Fatalf("pattern getter slot %d = %#x, %v, want %v", g.slot, hr, amount, g.want)
		}
	}
}

func uiaTextProviderOf(t *testing.T, el *uiaElement) uintptr {
	t.Helper()
	var provider uintptr
	if hr, _, _ := syscall.SyscallN(uiaCallbacks.simple[4], uiaPointer(&el.simple), uintptr(uiaTextPattern), uiaTestAddress(t, &provider)); hr != 0 || provider == 0 {
		t.Fatalf("%s GetPatternProvider(TextPattern) = %#x, %#x", el.id, hr, provider)
	}
	if provider != uiaPointer(&el.text) {
		_, _, _ = syscall.SyscallN(uiaCallbacks.text[2], provider)
		t.Fatalf("%s GetPatternProvider(TextPattern) = %#x, want %#x", el.id, provider, uiaPointer(&el.text))
	}
	return provider
}

func uiaTextSelectionMode(t *testing.T, provider uintptr) int32 {
	t.Helper()
	var out int32
	if hr, _, _ := syscall.SyscallN(uiaCallbacks.text[8], provider, uiaTestAddress(t, &out)); hr != 0 {
		t.Fatalf("SupportedTextSelection = %#x", hr)
	}
	return out
}

func uiaTextSelectionCount(t *testing.T, provider uintptr) int {
	t.Helper()
	var array uintptr
	if hr, _, _ := syscall.SyscallN(uiaCallbacks.text[3], provider, uiaTestAddress(t, &array)); hr != 0 || array == 0 {
		t.Fatalf("GetSelection = %#x, %#x", hr, array)
	}
	defer func() {
		_, _, _ = uiaProcSafeArrayDestroy.Call(array)
	}()
	var upper int32
	if hr, _, _ := uiaTestSafeArrayUBound.Call(array, 1, uiaTestAddress(t, &upper)); hr != 0 {
		t.Fatalf("GetSelection upper bound = %#x", hr)
	}
	return int(upper) + 1
}

func uiaDocumentRangeOf(t *testing.T, provider uintptr) uintptr {
	t.Helper()
	var out uintptr
	if hr, _, _ := syscall.SyscallN(uiaCallbacks.text[7], provider, uiaTestAddress(t, &out)); hr != 0 || out == 0 {
		t.Fatalf("DocumentRange = %#x, %#x", hr, out)
	}
	t.Cleanup(func() { _, _, _ = syscall.SyscallN(uiaCallbacks.textRange[2], out) })
	return out
}

func uiaRangeTextOf(t *testing.T, rng uintptr) string {
	t.Helper()
	var out *uint16
	if hr, _, _ := syscall.SyscallN(uiaCallbacks.textRange[12], rng, ^uintptr(0), uiaTestAddress(t, &out)); hr != 0 {
		t.Fatalf("range GetText = %#x", hr)
	}
	defer func() {
		_, _, _ = uiaProcSysFreeString.Call(uiaTestAddress(t, out))
	}()
	text, ok := uiaFromBSTR(out)
	if !ok {
		t.Fatal("range GetText returned an undecodable BSTR")
	}
	return text
}

func uiaCheckChannelNotSelectable(t *testing.T, tree *AccessibilityTree, el *uiaElement, want string) {
	t.Helper()
	provider := uiaTextProviderOf(t, el)
	defer func() {
		_, _, _ = syscall.SyscallN(uiaCallbacks.text[2], provider)
	}()
	if got := uiaTextSelectionMode(t, provider); got != 0 {
		t.Errorf("channel %s SupportedTextSelection = %d, want 0", el.id, got)
	}
	if got := uiaTextSelectionCount(t, provider); got != 0 {
		t.Errorf("channel %s GetSelection count = %d, want 0", el.id, got)
	}
	rng := uiaDocumentRangeOf(t, provider)
	if got := uiaRangeTextOf(t, rng); got != want {
		t.Errorf("channel %s document range text = %q, want %q", el.id, got, want)
	}
	for _, slot := range []int{16, 17} {
		if hr, _, _ := syscall.SyscallN(uiaCallbacks.textRange[slot], rng); hr != uiaInvalidOperation {
			t.Errorf("channel %s range selection slot %d = %#x, want %#x", el.id, slot, hr, uiaInvalidOperation)
		}
	}
	uiaCheckCollapsedChannelAddToSelection(t, tree, el, rng)
}

func uiaCheckCollapsedChannelAddToSelection(t *testing.T, tree *AccessibilityTree, el *uiaElement, rng uintptr) {
	t.Helper()
	var collapsed uintptr
	if hr, _, _ := syscall.SyscallN(uiaCallbacks.textRange[3], rng, uiaTestAddress(t, &collapsed)); hr != 0 || collapsed == 0 {
		t.Fatalf("channel %s range Clone = %#x, %#x", el.id, hr, collapsed)
	}
	defer func() {
		_, _, _ = syscall.SyscallN(uiaCallbacks.textRange[2], collapsed)
	}()
	if hr, _, _ := syscall.SyscallN(uiaCallbacks.textRange[15], collapsed, uintptr(uiaEndpointEnd), rng, uintptr(uiaEndpointStart)); hr != 0 {
		t.Fatalf("channel %s range MoveEndpointByRange = %#x", el.id, hr)
	}
	if got := uiaRangeTextOf(t, collapsed); got != "" {
		t.Errorf("channel %s collapsed range text = %q, want %q", el.id, got, "")
	}
	if hr, _, _ := syscall.SyscallN(uiaCallbacks.textRange[17], collapsed); hr != uiaInvalidOperation {
		t.Errorf("channel %s collapsed range AddToSelection = %#x, want %#x", el.id, hr, uiaInvalidOperation)
	}
	uiaNoIntent(t, tree)
}

func uiaCheckFieldSelectable(t *testing.T, tree *AccessibilityTree, field *uiaElement) {
	t.Helper()
	provider := uiaTextProviderOf(t, field)
	defer func() {
		_, _, _ = syscall.SyscallN(uiaCallbacks.text[2], provider)
	}()
	if got := uiaTextSelectionMode(t, provider); got != uiaSingleTextSelection {
		t.Fatalf("field SupportedTextSelection = %d, want %d", got, uiaSingleTextSelection)
	}
	if got := uiaTextSelectionCount(t, provider); got != 1 {
		t.Fatalf("field GetSelection count = %d, want 1", got)
	}
	rng := uiaDocumentRangeOf(t, provider)
	if hr, _, _ := syscall.SyscallN(uiaCallbacks.textRange[16], rng); hr != 0 {
		t.Fatalf("field range Select = %#x", hr)
	}
	select {
	case intent := <-tree.Intents():
		if intent.Node != "field" || intent.Action != ActionSelectText || intent.Revision != 1 {
			t.Fatalf("field Select published %+v", intent)
		}
	default:
		t.Fatal("field Select published no intent")
	}
}

func TestUIATextSelectionChannelsAreReadableButNotSelectable(t *testing.T) {
	if err := uiaReady(); err != nil {
		t.Fatal(err)
	}
	tree := NewAccessibilityTree(4, nil)
	tree.Publish(uiaTestSnapshot(t, 1, "",
		SemanticNode{ID: "doc", Role: RoleDocument, Bounds: image.Rect(0, 0, 400, 300)},
		SemanticNode{ID: "alert-channel", Parent: "doc", Role: RoleAlert, Name: "Alert", Value: "queue full"},
		SemanticNode{ID: "status-channel", Parent: "doc", Role: RoleStatus, Name: "Status", Value: "Ready"},
		SemanticNode{ID: "field", Parent: "doc", Role: RoleTextField, Name: "Field", Action: "Edit", Value: "abcdef", Selection: textinput.Range{Start: 2, End: 4}},
		SemanticNode{ID: "leaf", Parent: "doc", Role: RoleDocument, Value: "hello"},
	))
	b := &uiaBridge{elements: map[NodeID]*uiaElement{}}
	b.tree.Store(tree)
	b.window = newUIAElement(b, "", 0)
	channels := []struct {
		id   NodeID
		role Role
		text string
	}{
		{"alert-channel", RoleAlert, "queue full"},
		{"status-channel", RoleStatus, "Ready"},
	}
	for _, c := range channels {
		uiaCheckChannelNotSelectable(t, tree, b.element(c.id, c.role), c.text)
	}
	leaf := b.element("leaf", RoleDocument)
	if got := uiaTextSelectionMode(t, uiaPointer(&leaf.text)); got != uiaSingleTextSelection {
		t.Errorf("leaf document SupportedTextSelection = %d, want %d", got, uiaSingleTextSelection)
	}
	uiaCheckFieldSelectable(t, tree, b.element("field", RoleTextField))
	uiaNoIntent(t, tree)
}
