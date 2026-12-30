//go:build gui

package transcript

import "testing"

func TestParseSVGDimensionsAndDefaultReserve(t *testing.T) {
	w, h, ok := parseSVGDimensions(`<svg xmlns="http://www.w3.org/2000/svg" width="400" height="120"></svg>`)
	if !ok || w != 400 || h != 120 {
		t.Fatalf("explicit width/height = (%v, %v, %v), want (400, 120, true)", w, h, ok)
	}
	w, h, ok = parseSVGDimensions(`<svg viewBox="0 0 300 150"></svg>`)
	if !ok || w != 300 || h != 150 {
		t.Fatalf("viewBox = (%v, %v, %v), want (300, 150, true)", w, h, ok)
	}
	if _, _, ok := parseSVGDimensions(`graph TD; A-->B`); ok {
		t.Fatal("non-SVG source unexpectedly parsed SVG dimensions")
	}
}
