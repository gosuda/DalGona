//go:build gui

package chrome

import (
	"image"
	"strings"
	"testing"

	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/editor"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestFieldPreservesDraftAndTargetsTheRealEditor(t *testing.T) {
	r := newRig(t)
	r.size = image.Pt(184, 620)
	ax := accesstest.New()
	draft := textinput.Draft{Text: "alpha beta gamma delta", Selection: textinput.Range{Start: 6, End: 10}}
	policy := textinput.Policy{Lines: textinput.MultiLine, Limit: textinput.Limit{Unit: textinput.Scalars, Max: 24}}
	ed, err := editor.New(policy, draft, platform.NewEditorInput())
	if err != nil {
		t.Fatal(err)
	}
	f := Field{Palette: theme.Night.Palette(), Label: "Name", Hint: "Use plain words.", Error: "Choose a shorter name."}
	frame := func(scale float32) image.Point {
		dims, _ := r.frame(func(gtx layout.Context) layout.Dimensions {
			gtx.Metric.PxPerSp = scale
			gtx = ax.Begin(gtx)
			dims := f.Layout(gtx, r.shaper, ed, nil)
			ax.End(t, gtx)
			return dims
		})
		return dims.Size
	}
	before := frame(1)
	r.router.Source().Execute(key.FocusCmd{Tag: ed.Tag()})
	frame(2)
	after := frame(2)
	if before.X != after.X || after.Y <= before.Y || after.Y > r.size.Y || ed.Draft() != draft {
		t.Fatalf("reflow changed field or draft: %v %v %+v", before, after, ed.Draft())
	}
	checkFieldAssociation(t, ax, f, draft)
	f.Error = ""
	ed.Mask = '•'
	frame(1)
	secret := ax.Find(t, f.Label, platform.RoleSecureField)
	if secret.Value != "" || secret.Description != f.Hint || ed.Draft().Text != draft.Text {
		t.Fatal("switching to masked input exposed its value, lost the draft or repeated a stale error")
	}
}

func checkFieldAssociation(t *testing.T, ax *accesstest.Frame, f Field, draft textinput.Draft) {
	t.Helper()
	n := ax.Find(t, f.Label, platform.RoleTextField)
	if n.ID != ax.Tree.Snapshot().Focus() || n.Value != draft.Text || n.Selection != draft.Selection {
		t.Fatalf("focus or selection detached from editor: %+v", n)
	}
	if !strings.Contains(n.Description, f.Error) || !strings.Contains(n.Description, f.Hint) {
		t.Fatalf("field announcement omitted its error or hint: %q", n.Description)
	}
	checkErrorTarget(t, ax, n, f.Error)
}

func checkErrorTarget(t *testing.T, ax *accesstest.Frame, n platform.SemanticNode, reason string) {
	t.Helper()
	msg := ax.Find(t, reason, platform.RoleError)
	if msg.Target != n.ID || msg.Bounds.Empty() || msg.Bounds.Overlaps(n.Bounds) {
		t.Fatalf("error at %v, target %q, editor %q at %v", msg.Bounds, msg.Target, n.ID, n.Bounds)
	}
}

func TestReadOnlyFieldKeepsSelectionWithoutAnEditPath(t *testing.T) {
	r := newRig(t)
	var label widget.Selectable
	label.SetText("alpha beta gamma")
	f := Field{Palette: theme.Day.Palette(), Label: "Source"}
	frame := func(gtx layout.Context) layout.Dimensions { return f.ReadOnly(gtx, r.shaper, &label) }
	r.frame(frame)
	r.router.Source().Execute(key.FocusCmd{Tag: &label})
	r.frame(frame)
	label.SetCaret(6, 10)
	r.router.Queue(key.Event{Name: key.NameDeleteBackward, State: key.Press})
	r.frame(frame)
	if !label.Focused() || label.SelectedText() != "beta" || label.Text() != "alpha beta gamma" {
		t.Fatalf("read-only selection lost: focus=%t selection=%q text=%q", label.Focused(), label.SelectedText(), label.Text())
	}
}

func nodesOfRole(ax *accesstest.Frame, role platform.Role) []platform.SemanticNode {
	var nodes []platform.SemanticNode
	for _, n := range ax.Nodes {
		if n.Role == role {
			nodes = append(nodes, n)
		}
	}
	return nodes
}

func focusedFieldPair(t *testing.T, ax *accesstest.Frame, firstField, secondField Field) platform.SemanticNode {
	t.Helper()
	nodes := nodesOfRole(ax, platform.RoleTextField)
	if len(nodes) != 2 {
		t.Fatalf("want 2 text fields for equal labels, got %+v", nodes)
	}
	firstNode, secondNode := nodes[0], nodes[1]
	for _, n := range nodes {
		if n.ID == "" || !strings.HasPrefix(string(n.ID), "window/form/field/") {
			t.Fatalf("field identity is not scoped: %+v", n)
		}
	}
	if firstNode.ID == secondNode.ID {
		t.Fatalf("equal labels shared an identity: %q", firstNode.ID)
	}
	if got := ax.Tree.Snapshot().Focus(); got != secondNode.ID {
		t.Fatalf("focus = %q, want second field %q", got, secondNode.ID)
	}
	checkErrorTarget(t, ax, firstNode, firstField.Error)
	checkErrorTarget(t, ax, secondNode, secondField.Error)
	firstError := ax.Find(t, firstField.Error, platform.RoleError)
	secondError := ax.Find(t, secondField.Error, platform.RoleError)
	if firstError.ID == secondError.ID {
		t.Fatalf("equal labels shared an error identity: %q", firstError.ID)
	}
	return secondNode
}

func requestFieldValue(t *testing.T, ax *accesstest.Frame, id platform.NodeID, value string, frame func()) {
	t.Helper()
	if err := ax.Tree.Request(platform.AccessibilityIntent{Node: id, Revision: ax.Tree.Snapshot().Revision(), Action: platform.ActionSetValue, Value: value}); err != nil {
		t.Fatal(err)
	}
	frame()
}

func TestFieldEqualLabelsKeepSeparateIdentitiesFocusAndErrors(t *testing.T) {
	r := newRig(t)
	r.size = image.Pt(184, 620)
	ax := accesstest.New()
	policy := textinput.Policy{Lines: textinput.MultiLine, Limit: textinput.Limit{Unit: textinput.Scalars, Max: 24}}
	firstDraft := textinput.Draft{Text: "alpha one", Selection: textinput.Range{Start: 0, End: 5}}
	secondDraft := textinput.Draft{Text: "beta two", Selection: textinput.Range{Start: 5, End: 8}}
	newEditor := func(draft textinput.Draft) *editor.Editor {
		ed, err := editor.New(policy, draft, platform.NewEditorInput())
		if err != nil {
			t.Fatal(err)
		}
		return ed
	}
	first, second := newEditor(firstDraft), newEditor(secondDraft)
	firstField := Field{Palette: theme.Day.Palette(), Label: "Name", Error: "First problem."}
	secondField := Field{Palette: theme.Day.Palette(), Label: "Name", Error: "Second problem."}
	rejected := false
	frame := func() {
		r.frame(func(gtx layout.Context) layout.Dimensions {
			gtx = ax.Begin(gtx)
			dims := access.Scope(gtx, "form", func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return firstField.Layout(gtx, r.shaper, first, nil)
					}),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return secondField.Layout(gtx, r.shaper, second, func(error) { rejected = true })
					}),
				)
			})
			ax.End(t, gtx)
			return dims
		})
	}
	frame()
	r.router.Source().Execute(key.FocusCmd{Tag: second.Tag()})
	frame()
	secondNode := focusedFieldPair(t, ax, firstField, secondField)
	secondField.Label = "Renamed"
	frame()
	renamed := focusedFieldPair(t, ax, firstField, secondField)
	if renamed.ID != secondNode.ID || ax.Tree.Snapshot().Focus() != secondNode.ID {
		t.Fatalf("rename changed identity or focus: renamed=%+v snapshot=%q want %q", renamed, ax.Tree.Snapshot().Focus(), secondNode.ID)
	}
	checkErrorTarget(t, ax, renamed, secondField.Error)
	if first.Draft() != firstDraft || second.Draft() != secondDraft {
		t.Fatalf("drafts changed: first=%+v second=%+v", first.Draft(), second.Draft())
	}
	requestFieldValue(t, ax, renamed.ID, strings.Repeat("x", 40), frame)
	if !rejected || second.Draft() != secondDraft {
		t.Fatalf("over-limit set-value was not rejected: rejected=%t draft=%+v", rejected, second.Draft())
	}
}

func checkReadOnlyField(t *testing.T, ax *accesstest.Frame, f Field, label *widget.Selectable) platform.SemanticNode {
	t.Helper()
	n := ax.Find(t, f.Label, platform.RoleTextField)
	wantSelection := textinput.Range{Start: 5, End: 9}
	if n.Disabled || n.Action != "select" || n.Value != label.Text() || n.Selection != wantSelection {
		t.Fatalf("read-only node = %+v, want enabled select action with byte selection %+v", n, wantSelection)
	}
	checkSelectedFieldText(t, label, n)
	if got := ax.Tree.Snapshot().Focus(); got != n.ID {
		t.Fatalf("focus = %q, want read-only field %q", got, n.ID)
	}
	checkErrorTarget(t, ax, n, f.Error)
	return n
}

func checkSelectedFieldText(t *testing.T, label *widget.Selectable, n platform.SemanticNode) {
	t.Helper()
	if got := n.Value[n.Selection.Start:n.Selection.End]; got != "beta" {
		t.Fatalf("byte selection slices %q, want %q", got, "beta")
	}
	if !label.Focused() || label.SelectedText() != "beta" || label.Text() != "éé beta gamma" {
		t.Fatalf("read-only selection lost: focus=%t selection=%q text=%q", label.Focused(), label.SelectedText(), label.Text())
	}
}

func TestReadOnlyFieldSelectionUsesByteOffsetsAndRejectsInsertion(t *testing.T) {
	r := newRig(t)
	ax := accesstest.New()
	var label widget.Selectable
	label.SetText("éé beta gamma")
	f := Field{Palette: theme.Day.Palette(), Label: "Source", Error: "Source problem."}
	frame := func() {
		r.frame(func(gtx layout.Context) layout.Dimensions {
			gtx = ax.Begin(gtx)
			dims := f.ReadOnly(gtx, r.shaper, &label)
			ax.End(t, gtx)
			return dims
		})
	}
	frame()
	r.router.Source().Execute(key.FocusCmd{Tag: &label})
	label.SetCaret(3, 7)
	r.router.Queue(key.Event{Name: key.NameDeleteBackward, State: key.Press})
	frame()
	n := checkReadOnlyField(t, ax, f, &label)
	requestFieldValue(t, ax, n.ID, "changed", frame)
	if label.Text() != "éé beta gamma" || label.SelectedText() != "beta" {
		t.Fatalf("insertion changed read-only field: text=%q selection=%q", label.Text(), label.SelectedText())
	}
	f.Label = "Renamed source"
	frame()
	renamed := checkReadOnlyField(t, ax, f, &label)
	if renamed.ID != n.ID || renamed.Disabled != n.Disabled || renamed.Selection != n.Selection {
		t.Fatalf("rename changed read-only identity, enabled state or selection: before=%+v after=%+v", n, renamed)
	}
	if got := ax.Tree.Snapshot().Focus(); got != n.ID {
		t.Fatalf("rename lost focus: focus=%q want %q", got, n.ID)
	}
}
