//go:build gui

package terminal

import (
	"image/color"
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/vtstate"
)

func TestReadableKeepsCellBackgroundAndRecolorsInk(t *testing.T) {
	p := testPalette()
	for _, index := range []uint8{30, 243} {
		want := p.indexed(index)
		c := vtstate.Cell{Text: "x", Width: 1, Style: vtstate.Style{Background: vtstate.IndexedColor(index)}}
		row := rowInput{line: Line{Cells: []vtstate.Cell{c}}}
		bg := appendBackgroundRuns(nil, &p, row.line, rowSelection{})
		if len(bg) != 1 || bg[0].color != want || bg[0].start != 0 || bg[0].end != 1 {
			t.Fatalf("index %d background runs %+v, want one run of %v", index, bg, want)
		}
		glyphs := appendGlyphRuns(nil, &p, row)
		if len(glyphs) != 1 {
			t.Fatalf("index %d glyph runs %+v", index, glyphs)
		}
		if ratio := contrastRatio(glyphs[0].style.fg, want); ratio < 4.5 {
			t.Fatalf("index %d ink %v on %v has contrast %.2f", index, glyphs[0].style.fg, want, ratio)
		}
	}
}

func contrastRatio(a, b color.NRGBA) float64 {
	la, lb := luminanceOffset(a), luminanceOffset(b)
	return max(la, lb) / min(la, lb)
}
