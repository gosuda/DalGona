//go:build gui

package transcript

import (
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

func TestDetachedCodeSaveIsSeparateFromJumpToLatest(t *testing.T) {
	const code = "var result = compute()\n"
	padding := strings.Repeat("More text.\n\n", 36)
	source := padding + "```go\n" + code + "```\n\n" + padding
	dest := filepath.Join(t.TempDir(), "source.go")
	withTranscriptDeps(t, "", savingDeps(Deps{}, dest), assistantTurn(source), func(t *testing.T, h *harness) {
		h.ax = accesstest.New()
		h.frame()
		scrollFenceToJump(t, h)
		jump := h.ax.Find(t, "Jump to latest", platform.RoleButton).Bounds
		save := h.ax.Find(t, "Save", platform.RoleButton).Bounds
		if jump.Empty() || save.Overlaps(jump) {
			t.Fatalf("Save %v overlaps Jump to latest %v", save, jump)
		}
		view := h.ax.Find(t, "Transcript", platform.RoleDocument).Bounds
		button, ok := h.button("Save")
		if !ok {
			t.Fatal("missing code toolbar")
		}
		h.scroll(float32(button.Desc.Bounds.Max.Y - view.Max.Y + button.Desc.Bounds.Dy()))
		save = h.ax.Find(t, "Save", platform.RoleButton).Bounds
		if !save.In(view) || save.Size() != button.Desc.Bounds.Size() || save.Overlaps(jump) {
			t.Fatalf("cannot reveal the complete Save button: %v in %v with Jump at %v", save, view, jump)
		}
		h.click("Save")
		h.settleUntil("Saved the code source to " + dest)
		h.expect("Jump to latest")
	})
	if got, err := os.ReadFile(dest); err != nil || string(got) != code {
		t.Fatalf("saved %q, %v, want the original code %q", got, err, code)
	}
}

func scrollFenceToJump(t *testing.T, h *harness) {
	t.Helper()
	for range 24 {
		h.scroll(-float32(h.size.Y) / 4)
		button, ok := h.button("Save")
		if !ok || !button.Desc.Bounds.In(image.Rectangle{Max: h.size}) {
			continue
		}
		jump := h.ax.Find(t, "Jump to latest", platform.RoleButton).Bounds
		h.scroll(float32(button.Desc.Bounds.Max.Y - jump.Max.Y))
		return
	}
	t.Fatal("scrolling from the end did not reach the fence")
}
