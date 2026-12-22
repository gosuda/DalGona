//go:build gui

package transcript

import (
	"fmt"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/figure"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestScrollingPastCodeBlocksCancelsUnseenHighlightsAndAdmitsVisibleCode(t *testing.T) {
	sup, err := figure.NewSupervisor(figure.SupervisorConfig{Fonts: figureFonts()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sup.Close)
	r := testFigureRow(t)
	key := state.ThreadKey{Endpoint: "local", Thread: "thread-1"}
	tr := &Transcript{
		deps:  Deps{Figures: figure.NewHub(sup, nil)},
		bound: key,
		panes: map[state.ThreadKey]*pane{key: {key: key, rows: map[document.Identity]*row{r.id: r}}},
	}
	big := strings.Repeat("value = 1\n", 1<<18)
	blocks := make([]document.Block, figure.PendingJobLimit+4)
	for i := range blocks {
		blocks[i] = document.Block{
			Kind:        document.KindCode,
			Language:    "go",
			Key:         document.Key{Document: r.id, Kind: document.KindCode, Hash: uint64(i + 1)},
			Fingerprint: uint64(i + 1),
			Projection:  document.Projection{Text: fmt.Sprintf("// block %d\n%s", i, big)},
		}
	}
	for _, b := range blocks {
		tr.figureClock++
		tr.codeTokens(&frame{row: r}, b)
		tr.sweepFigures()
	}
	last := blocks[len(blocks)-1]
	assertNoPendingHighlights(t, r, blocks[:len(blocks)-1])
	st := r.highlights[last.Key]
	if st == nil || st.job == 0 || st.failed {
		t.Fatalf("the visible code block after %d scrolled-past blocks was not admitted: %+v", len(blocks)-1, st)
	}
}

func assertNoPendingHighlights(t *testing.T, r *row, blocks []document.Block) {
	t.Helper()
	for _, b := range blocks {
		st := r.highlights[b.Key]
		if st != nil && st.job != 0 && !st.ready && !st.failed {
			t.Fatalf("scrolled-past code block %d still holds highlight job %d", b.Key.Hash, st.job)
		}
	}
}
