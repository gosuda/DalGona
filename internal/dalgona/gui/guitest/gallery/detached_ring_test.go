//go:build gui

package gallery

import (
	"image"
	"testing"

	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases/documents"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/record"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestDetachedFocusRingFollowsDocumentBounds(t *testing.T) {
	assets, err := guitest.LoadAssets()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range documents.Cases() {
		if c.Name() != "transcript/long-history/detached" {
			continue
		}
		c.Scene.Size, c.Scene.TextScale, c.Scene.Theme = image.Pt(1280, 800), 1, theme.Day
		r, err := guitest.New(t, assets, c.Scene)
		if err != nil {
			t.Fatal(err)
		}
		c.Exercise(t, r)
		checkReaderOutline(t, r)
		return
	}
	t.Fatal("missing detached reader exercise")
}

func checkReaderOutline(t *testing.T, r *guitest.Rig) {
	t.Helper()
	bounds := r.Access.Find(t, "Transcript", platform.RoleDocument).Bounds
	if bounds.Empty() || !r.Router.Source().Focused(r.Transcript.FocusTag()) {
		t.Fatal("the detached document must be visible and focused")
	}
	img, err := r.Capture()
	if err != nil {
		t.Fatal(err)
	}
	end := bounds.Max.Y - r.Metric.Dp(unit.Dp(theme.FocusOffset))
	width := r.Metric.Dp(unit.Dp(theme.FocusWidth))
	ink := theme.Day.Palette().Text
	for y := end - width; y < end; y++ {
		for x := bounds.Min.X + bounds.Dx()/4; x < bounds.Max.X-bounds.Dx()/4; x++ {
			if got := img.RGBAAt(x, y); !record.BorderColorMatches(got, ink) {
				t.Fatalf("document %v has no bottom stroke at (%d,%d): got %v, want %v", bounds, x, y, got, ink)
			}
		}
	}
}
