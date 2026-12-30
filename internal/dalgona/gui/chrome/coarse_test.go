//go:build gui

package chrome

import (
	"image"
	"testing"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestCoarseTextButtonExpandsTo44DpSquareTarget(t *testing.T) {
	shaper, err := platform.NewShaper()
	if err != nil {
		t.Fatal(err)
	}
	gtx := layout.Context{
		Ops:         new(op.Ops),
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Constraints{Max: image.Pt(400, 200)},
	}
	var fineClick, coarseClick widget.Clickable
	fine := TextButton{
		Click:   &fineClick,
		Label:   "Go",
		Kind:    ButtonSecondary,
		Palette: theme.Night.Palette(),
		Inline:  theme.Space1,
	}.Layout(gtx, shaper)
	coarse := TextButton{
		Click:   &coarseClick,
		Label:   "Go",
		Kind:    ButtonSecondary,
		Coarse:  true,
		Palette: theme.Night.Palette(),
		Inline:  theme.Space1,
	}.Layout(gtx, shaper)
	if fine.Size.Y != int(theme.ControlHeight) {
		t.Fatalf("fine button height = %d, want %d", fine.Size.Y, int(theme.ControlHeight))
	}
	if coarse.Size.Y < int(theme.ControlHeightCoarse) || coarse.Size.X < int(theme.ControlHeightCoarse) {
		t.Fatalf("coarse button size = %v, want at least %dx%d", coarse.Size, int(theme.ControlHeightCoarse), int(theme.ControlHeightCoarse))
	}
}
