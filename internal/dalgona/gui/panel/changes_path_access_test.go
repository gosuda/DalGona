//go:build gui

package panel

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

func TestChangesEscapedButtonSelectsMatchingAccessibleFile(t *testing.T) {
	const label = "a<U+200B>.go"
	h := openHostileChanges(t, "a\u200b.go")
	h.ax = accesstest.New()
	h.frame()
	escaped := h.ax.Find(t, label, platform.RoleButton)
	h.click(label)
	h.reject("a\u200b.go")
	h.want(label, "package main")
	h.reject("if ready")
	h.ax.Find(t, "Back", platform.RoleButton)
	assertVisibleNonActionableCode(t, h, label, "detail")
	assertNoStaleFileActions(t, h, label)
	h.click("Back")
	assertVisibleNonActionableCode(t, h, label, "returned preview")
	assertEscapedButtonSelection(t, h, label, escaped)
}

func assertVisibleNonActionableCode(t *testing.T, h *harness, label, stage string) {
	t.Helper()
	code := h.ax.Find(t, label, platform.RoleCode)
	if code.Value != samplePatchB || code.Bounds.Empty() || code.Action != "" {
		t.Fatalf("%s: RoleCode node = %+v, want Value %q, non-empty Bounds and no Action", stage, code, samplePatchB)
	}
}

func assertNoStaleFileActions(t *testing.T, h *harness, label string) {
	t.Helper()
	for _, name := range []string{label, "a.go"} {
		if _, found := h.button(name); found {
			t.Fatalf("detail view still has button %q", name)
		}
	}
	for _, node := range h.ax.Nodes {
		if node.Role == platform.RoleButton && (node.Name == label || node.Name == "a.go") {
			t.Fatalf("file button %q still present in detail view", node.Name)
		}
	}
}

func assertEscapedButtonSelection(t *testing.T, h *harness, label string, escaped platform.SemanticNode) {
	t.Helper()
	if !h.ax.Find(t, label, platform.RoleButton).Selected || h.ax.Find(t, "a.go", platform.RoleButton).Selected || escaped.ID != h.ax.Tree.Snapshot().Focus() {
		t.Fatal("escaped button did not select the matching accessible file")
	}
}
