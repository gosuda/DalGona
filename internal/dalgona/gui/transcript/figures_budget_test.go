//go:build gui

package transcript

import (
	"image"
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
)

func tiledState(pixels int, seen uint64) *figureState {
	return &figureState{seen: seen, png: image.NewRGBA(image.Rect(0, 0, pixels, 1))}
}

func TestWindowTextureBudgetDropsTheLeastRecentlySeenTiledCanvases(t *testing.T) {
	oldest, older, newest, plain := tiledState(10, 1), tiledState(10, 2), tiledState(10, 3), tiledState(0, 0)
	tr := &Transcript{figures: map[document.Key]*figureState{{Hash: 1}: oldest, {Hash: 2}: newest, {Hash: 3}: older, {Hash: 4}: plain}}
	tr.trimTextures(100)
	if oldest.png != nil {
		t.Fatal("120 texture bytes in a 100-byte window kept the least recently seen image")
	}
	if older.png == nil || newest.png == nil || plain.png == nil {
		t.Fatalf("the budget dropped more than it needed: older=%v newest=%v plain=%v", older.png != nil, newest.png != nil, plain.png != nil)
	}
}
