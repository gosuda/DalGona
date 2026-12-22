//go:build gui

package form_test

import (
	"image"
	"strings"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func requireRadioOption(t *testing.T, r *rig) {
	t.Helper()
	radioNode, ok := r.platformNode(platform.RoleRadioButton, "Ask<U+000D>now")
	if !ok || !radioNode.Checked || radioNode.Disabled {
		t.Fatalf("radio node = %+v, %t", radioNode, ok)
	}
}

func requireCheckOption(t *testing.T, r *rig, want form.Option) platform.SemanticNode {
	t.Helper()
	checkNode, ok := r.platformNode(platform.RoleCheckBox, want.Label)
	if !ok || checkNode.Checked != want.Selected || checkNode.Disabled != want.Disabled {
		t.Fatalf("check node = %+v, %t", checkNode, ok)
	}
	return checkNode
}

func requireItemOption(t *testing.T, r *rig, itemDims, contentDims layout.Dimensions) platform.SemanticNode {
	t.Helper()
	itemNode, ok := r.platformNode(platform.RoleButton, "thread/path<U+000A> 3")
	if !ok || !itemNode.Selected || !itemNode.Selectable || itemNode.Description != "2 files changed" {
		t.Fatalf("item node = %+v, %t", itemNode, ok)
	}
	if !strings.Contains(string(itemNode.ID), "changes-file/3") {
		t.Fatalf("item node ID %q does not carry the caller-stable changes-file/3", itemNode.ID)
	}
	if itemDims.Size.Y < contentDims.Size.Y+2*int(theme.Space2) || itemDims.Size.X != 600 {
		t.Fatalf("custom content row dims %v, want at least content %v plus padding at full width", itemDims.Size, contentDims.Size)
	}
	return itemNode
}

func requireDescriptionNotPainted(t *testing.T, r *rig) {
	t.Helper()
	for _, n := range r.nodes {
		if n.Desc.Label == "2 files changed" {
			t.Fatal("custom content description was painted as visible text")
		}
	}
}

func TestOptionSemanticsCustomContentAndDisabledDiscard(t *testing.T) {
	r := newRig(t, image.Pt(600, 400), 1)
	radio, check, item := &form.Control{}, &form.Control{}, &form.Control{}
	radioCalls, checkCalls, itemCalls := 0, 0, 0
	var itemDims, contentDims layout.Dimensions
	content := func(gtx layout.Context) layout.Dimensions {
		st := chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeBody, Leading: theme.LeadingBody, Color: theme.Day.Palette().Text}
		contentDims = layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return chrome.PaintText(gtx, r.shaper, st, "internal/a.go")
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return chrome.PaintText(gtx, r.shaper, st, "+12 -3") }),
		)
		return contentDims
	}
	radioOpt := form.Option{Label: "Ask\rnow", Selected: true}
	checkOpt := form.Option{Label: "Wrap lines", Disabled: true}
	itemOpt := form.Option{
		ID: platform.NodeID(access.Path("changes-file", "3")), Label: "thread/path<U+000A>", Description: "2 files changed",
		Marker: "3", Selected: true, Content: content,
	}
	draw := func(gtx layout.Context) layout.Dimensions {
		if radio.Clicked(gtx) {
			radioCalls++
		}
		if check.Clicked(gtx) {
			checkCalls++
		}
		if item.Clicked(gtx) {
			itemCalls++
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return radio.Radio(gtx, nil, r.env(), radioOpt) }),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return check.Check(gtx, nil, r.env(), checkOpt) }),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				itemDims = item.Item(gtx, nil, r.env(), itemOpt)
				return itemDims
			}),
		)
	}
	r.frame(draw)
	r.frame(draw)
	requireRadioOption(t, r)
	checkNode := requireCheckOption(t, r, checkOpt)
	itemNode := requireItemOption(t, r, itemDims, contentDims)
	requireDescriptionNotPainted(t, r)
	r.clickAt(centerRect(itemNode.Bounds), draw)
	if itemCalls != 1 {
		t.Fatalf("custom item dispatched %d operations, want 1", itemCalls)
	}
	r.clickAt(centerRect(checkNode.Bounds), draw)
	if checkCalls != 0 {
		t.Fatalf("disabled check dispatched %d operations, want 0", checkCalls)
	}
	checkOpt.Disabled = false
	r.frame(draw)
	r.frame(draw)
	if checkCalls != 0 {
		t.Fatalf("press queued while check was disabled replayed %d operations after re-enable, want 0", checkCalls)
	}
	checkNode = requireCheckOption(t, r, checkOpt)
	r.clickAt(centerRect(checkNode.Bounds), draw)
	if checkCalls != 1 {
		t.Fatalf("re-enabled check dispatched %d operations, want 1", checkCalls)
	}
	r.router.Source().Execute(key.FocusCmd{Tag: radio.Tag()})
	r.frame(draw)
	r.frame(draw)
	if radioCalls != 0 {
		t.Fatalf("stable focus selected the radio %d times, want 0", radioCalls)
	}
}

func requireCursorAt(t *testing.T, r *rig, draw layout.Widget, at f32.Point, want pointer.Cursor) {
	t.Helper()
	r.router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: at})
	r.frame(draw)
	if got := r.router.Cursor(); got != want {
		t.Fatalf("cursor at %v = %v, want %v", at, got, want)
	}
}

func TestOptionItemPointerCursor(t *testing.T) {
	r := newRig(t, image.Pt(600, 400), 1)
	plain, custom := &form.Control{}, &form.Control{}
	plainOpt := form.Option{Label: "Plain item"}
	content := func(gtx layout.Context) layout.Dimensions {
		st := chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeBody, Leading: theme.LeadingBody, Color: theme.Day.Palette().Text}
		return chrome.PaintText(gtx, r.shaper, st, "internal/a.go")
	}
	customOpt := form.Option{Label: "Custom item", Content: content}
	draw := func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return plain.Item(gtx, nil, r.env(), plainOpt) }),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return custom.Item(gtx, nil, r.env(), customOpt) }),
		)
	}
	r.frame(draw)
	r.frame(draw)
	plainNode, ok := r.platformNode(platform.RoleButton, "Plain item")
	if !ok {
		t.Fatalf("plain item node not found")
	}
	customNode, ok := r.platformNode(platform.RoleButton, "Custom item")
	if !ok {
		t.Fatalf("custom item node not found")
	}
	plainCentre := centerRect(plainNode.Bounds)
	customCentre := centerRect(customNode.Bounds)
	requireCursorAt(t, r, draw, plainCentre, pointer.CursorPointer)
	requireCursorAt(t, r, draw, customCentre, pointer.CursorPointer)
	requireCursorAt(t, r, draw, f32.Point{X: customCentre.X, Y: float32(customNode.Bounds.Max.Y + 1)}, pointer.CursorDefault)
	customOpt.Disabled = true
	r.frame(draw)
	requireCursorAt(t, r, draw, customCentre, pointer.CursorDefault)
	plain.Busy = "Saving"
	r.frame(draw)
	requireCursorAt(t, r, draw, plainCentre, pointer.CursorDefault)
	plain.Busy = ""
	customOpt.Disabled = false
	r.frame(draw)
	requireCursorAt(t, r, draw, plainCentre, pointer.CursorPointer)
}
