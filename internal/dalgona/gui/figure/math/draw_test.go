//go:build gui

package math

import (
	"image/color"
	"os"
	"path/filepath"
	"testing"

	"gioui.org/op"

	"github.com/gosuda/dalgona/internal/figuremath"
)

func bundledFace(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "platform", "fontfaces", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestDrawPaintsAMeasuredLayout(t *testing.T) {
	font, err := figuremath.ParseFont(bundledFace(t, "STIXTwoMath-Regular.otf"))
	if err != nil {
		t.Fatal(err)
	}
	text, err := figuremath.NewTextFont(bundledFace(t, "HankenGrotesk-400.ttf"), bundledFace(t, "Pretendard-400.otf"))
	if err != nil {
		t.Fatal(err)
	}
	formula, err := figuremath.Parse(`\text{ab}+\frac{a}{b}\tag{1}`)
	if err != nil {
		t.Fatal(err)
	}
	out, err := font.Layout(formula, figuremath.Options{Size: 20, Text: text})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Glyphs) == 0 || len(out.Rules) == 0 || len(out.Texts) != 2 {
		t.Fatalf("layout items %+v", out)
	}
	ops := new(op.Ops)
	Draw(ops, out, color.NRGBA{A: 0xff})
}
