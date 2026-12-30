//go:build gui

package transcript

import (
	"crypto/sha256"
	"encoding/hex"
	"image"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"gioui.org/io/input"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
)

func TestGeometryKeyCarriesTheDigestOfTheBundledFaces(t *testing.T) {
	sums, err := os.ReadFile(filepath.Join("..", "..", "..", "fontfaces", "fontfaces", "SHA256SUMS"))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(sums)
	d, err := document.New(document.Header{Identity: document.Identity{Endpoint: "local", Thread: "t1", Turn: "u1", Item: "a1"}, Format: document.FormatReplica}, "plain text\n")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := geometryKey(d, 0, 0).Fonts, hex.EncodeToString(sum[:]); got != want {
		t.Fatalf("geometry key font digest = %q, want the SHA-256 of internal/fontfaces/fontfaces/SHA256SUMS %q", got, want)
	}
}

func isEntryHeaderRow(pl placed, turn, item string) bool {
	return pl.row.id.Turn == turn && pl.row.id.Item == item && pl.ref.Block <= 0 && pl.ref.Row == 0
}

func headerInsetInRow(nodes []input.SemanticNode, pl placed, label string) int {
	for _, n := range nodes {
		if n.Desc.Label == label && n.Desc.Bounds.Min.Y >= pl.y && n.Desc.Bounds.Max.Y <= pl.y+pl.height {
			return n.Desc.Bounds.Min.Y - pl.y
		}
	}
	return -1
}

func headerOffsetAt(t *testing.T, h *harness, turn, item, label string) int {
	t.Helper()
	p := h.tr.panes[h.key]
	for _, pl := range p.placed {
		if !isEntryHeaderRow(pl, turn, item) {
			continue
		}
		if inset := headerInsetInRow(h.nodes, pl, label); inset >= 0 {
			return inset
		}
	}
	t.Fatalf("no %q header for turn %s item %s among %d placed rows", label, turn, item, len(p.placed))
	return 0
}

func sameLogicalRow(a, b document.RowRef) bool {
	return a.Block == b.Block && a.Row == b.Row && a.Hidden == b.Hidden
}

func logicalTailRow(doc *document.Document) document.RowRef {
	for block := doc.Len() - 1; block >= 0; block-- {
		if rows := doc.Block(block).Rows; len(rows) > 0 {
			return document.RowRef{Block: block, Row: len(rows) - 1}
		}
	}
	return document.RowRef{Block: -1, Row: -1}
}

func entryPlaced(t *testing.T, h *harness, turn, item string) []placed {
	t.Helper()
	p := h.tr.panes[h.key]
	var out []placed
	for _, pl := range p.placed {
		if pl.row.id.Turn == turn && pl.row.id.Item == item {
			out = append(out, pl)
		}
	}
	if len(out) == 0 {
		t.Fatalf("no laid rows for turn %s item %s", turn, item)
	}
	return out
}

func requirePlacedRow(t *testing.T, rows []placed, ref document.RowRef) {
	t.Helper()
	for _, pl := range rows {
		if sameLogicalRow(pl.ref, ref) {
			return
		}
	}
	t.Fatalf("logical row block %d row %d hidden %d is not placed", ref.Block, ref.Row, ref.Hidden)
}

func requireBlockNotPlaced(t *testing.T, rows []placed, block int) {
	t.Helper()
	for _, pl := range rows {
		if pl.ref.Block == block {
			t.Fatalf("last entry block %d is placed on a frame clipped before the entry tail", block)
		}
	}
}

func checkPlacedSegmentEnds(t *testing.T, rows []placed, tail document.RowRef, want int) {
	t.Helper()
	ends := 0
	for _, pl := range rows {
		if !pl.last {
			continue
		}
		if !sameLogicalRow(pl.ref, tail) {
			t.Fatalf("row block %d row %d hidden %d claims segment end, want tail block %d row %d hidden %d", pl.ref.Block, pl.ref.Row, pl.ref.Hidden, tail.Block, tail.Row, tail.Hidden)
		}
		ends++
	}
	if ends != want {
		t.Fatalf("placed segment ends for the entry: got %d, want %d", ends, want)
	}
}

func turnGapFixture(d *daemon) []rpc.HistoryTurn {
	return []rpc.HistoryTurn{
		frozenTurn("u1", rpc.StatusCompleted,
			d.header("i1", rpc.KindUser, nil, fieldData{name: "text", data: "first ask"}),
			d.header("i2", rpc.KindAgent, nil, fieldData{name: "text", data: "first reply"}),
		),
		frozenTurn("u2", rpc.StatusCompleted,
			d.header("i1", rpc.KindUser, nil, fieldData{name: "text", data: "second ask"}),
			d.header("i2", rpc.KindAgent, nil, fieldData{name: "text", data: "second reply"}),
		),
	}
}

func sameRoleTurnGapFixture(d *daemon) []rpc.HistoryTurn {
	reply := "same reply"
	return []rpc.HistoryTurn{
		frozenTurn("u1", rpc.StatusCompleted,
			d.header("a1", rpc.KindAgent, nil, fieldData{name: "text", data: reply}),
			d.header("a2", rpc.KindAgent, nil, fieldData{name: "text", data: reply}),
		),
		frozenTurn("u2", rpc.StatusCompleted,
			d.header("a1", rpc.KindAgent, nil, fieldData{name: "text", data: reply}),
		),
	}
}

func TestTurnGapIs16dpOncePerTurnNotPerEntry(t *testing.T) {
	withTranscript(t, turnGapFixture, func(t *testing.T, h *harness) {
		h.size = image.Pt(1280, 900)
		h.settle()
		for _, tc := range []struct {
			item, label string
			want        int
		}{
			{"i1", "You", 16},
			{"i2", "dalgona", 0},
		} {
			first := headerOffsetAt(t, h, "u1", tc.item, tc.label)
			second := headerOffsetAt(t, h, "u2", tc.item, tc.label)
			if second-first != tc.want {
				t.Fatalf("turn-head gap before %s item %s moved its header by %dpx between turns, want exactly %d", tc.label, tc.item, second-first, tc.want)
			}
		}
	})
	withTranscript(t, sameRoleTurnGapFixture, func(t *testing.T, h *harness) {
		h.size = image.Pt(1280, 900)
		h.settle()
		first := headerOffsetAt(t, h, "u1", "a1", "dalgona")
		second := headerOffsetAt(t, h, "u1", "a2", "dalgona")
		if second-first != 0 {
			t.Fatalf("same-role entries within a turn moved the dalgona header by %dpx from the first agent entry within the same turn, want exactly 0", second-first)
		}
		nextTurn := headerOffsetAt(t, h, "u2", "a1", "dalgona")
		if nextTurn-first != 16 {
			t.Fatalf("first agent entry at the next turn moved the dalgona header by %dpx from the first agent entry, want exactly 16", nextTurn-first)
		}
	})
}

func segmentedAssistantFixture(d *daemon) []rpc.HistoryTurn {
	paras := make([]string, 40)
	for i := range paras {
		paras[i] = "assistant paragraph " + strconv.Itoa(i) + " with enough plain words to occupy one measured line"
	}
	return []rpc.HistoryTurn{
		frozenTurn("u1", rpc.StatusCompleted,
			d.header("i1", rpc.KindUser, nil, fieldData{name: "text", data: "first ask"}),
			d.header("i2", rpc.KindAgent, nil, fieldData{name: "text", data: strings.Join(paras, "\n\n")}),
		),
		frozenTurn("u2", rpc.StatusCompleted,
			d.header("i3", rpc.KindUser, nil, fieldData{name: "text", data: "next ask"}),
			d.header("i4", rpc.KindAgent, nil, fieldData{name: "text", data: "next reply"}),
		),
	}
}

func TestSegmentEndsStayLogicalThroughPartialLayout(t *testing.T) {
	withTranscript(t, segmentedAssistantFixture, func(t *testing.T, h *harness) {
		h.size = image.Pt(1280, 900)
		h.settle()
		tall := headerOffsetAt(t, h, "u2", "i4", "dalgona")
		rows := entryPlaced(t, h, "u1", "i2")
		tail := logicalTailRow(rows[0].row.doc)
		checkPlacedSegmentEnds(t, rows, tail, 1)

		h.scroll(-1e6)
		h.settle()
		h.size = image.Pt(1280, 240)
		h.settle()
		rows = entryPlaced(t, h, "u1", "i2")
		requireBlockNotPlaced(t, rows, tail.Block)
		checkPlacedSegmentEnds(t, rows, tail, 0)

		h.size = image.Pt(1280, 900)
		h.settle()
		h.scroll(1e6)
		h.settle()
		rows = entryPlaced(t, h, "u1", "i2")
		requirePlacedRow(t, rows, tail)
		checkPlacedSegmentEnds(t, rows, tail, 1)
		if got := headerOffsetAt(t, h, "u2", "i4", "dalgona"); got != tall {
			t.Fatalf("turn-head header offset changed through partial layout: tall %dpx, partial %dpx", tall, got)
		}
	})
}

func TestSegmentLastFollowsFoldedTailAndUnfoldedTail(t *testing.T) {
	text := "intro paragraph with enough words\n\n```\n" + strings.Repeat("x := 1\n", 12) + "```\n\noutro paragraph\n\n```\n" + strings.Repeat("y := 2\n", 12) + "```\n"
	withTranscript(t, assistantTurn(text), func(t *testing.T, h *harness) {
		h.size = image.Pt(1280, 900)
		h.settle()
		rows := entryPlaced(t, h, "u1", "a1")
		doc := rows[0].row.doc
		folds := doc.Folds()
		if len(folds) != 2 {
			t.Fatalf("folds = %d, want 2", len(folds))
		}
		unfoldedTail := document.RowRef{Block: folds[1].Blocks.Start, Row: folds[1].Rows - 1}
		checkPlacedSegmentEnds(t, rows, unfoldedTail, 1)

		h.click("Collapse code")
		h.settle()
		h.click("Collapse code")
		h.settle()
		rows = entryPlaced(t, h, "u1", "a1")
		foldedMid := document.RowRef{Block: folds[0].Blocks.Start, Hidden: folds[0].Rows - 1}
		foldedTail := document.RowRef{Block: folds[1].Blocks.Start, Hidden: folds[1].Rows - 1}
		outroBlock := folds[1].Blocks.Start - 1
		outro := document.RowRef{Block: outroBlock, Row: len(doc.Block(outroBlock).Rows) - 1}
		requirePlacedRow(t, rows, foldedMid)
		requirePlacedRow(t, rows, outro)
		requirePlacedRow(t, rows, foldedTail)
		checkPlacedSegmentEnds(t, rows, foldedTail, 1)

		h.click("Expand code")
		h.settle()
		h.click("Expand code")
		h.settle()
		rows = entryPlaced(t, h, "u1", "a1")
		requirePlacedRow(t, rows, unfoldedTail)
		checkPlacedSegmentEnds(t, rows, unfoldedTail, 1)
	})
}

func TestSegmentLastFollowsFoldedTailBeforeRowlessSourceTail(t *testing.T) {
	text := "intro paragraph with enough words\n\n```\n" + strings.Repeat("x := 1\n", 12) + "```\n\n[tail]: https://example.com\n"
	withTranscript(t, assistantTurn(text), func(t *testing.T, h *harness) {
		h.size = image.Pt(1280, 900)
		h.settle()
		rows := entryPlaced(t, h, "u1", "a1")
		doc := rows[0].row.doc
		folds := doc.Folds()
		if len(folds) != 1 {
			t.Fatalf("folds = %d, want 1", len(folds))
		}
		if folds[0].Blocks.End != doc.Len() {
			t.Fatalf("fold blocks end = %d, want %d (fold is the last block)", folds[0].Blocks.End, doc.Len())
		}
		sourceLen := len(doc.Source())
		if typed, ok := doc.Typed(); ok {
			sourceLen = typed.Through
		}
		if folds[0].Source.End >= sourceLen {
			t.Fatalf("fold source end = %d, want it before the rowless definition source trailing it at source length %d", folds[0].Source.End, sourceLen)
		}
		openTail := document.RowRef{Block: folds[0].Blocks.Start, Row: folds[0].Rows - 1}
		checkPlacedSegmentEnds(t, rows, openTail, 1)

		h.click("Collapse code")
		h.settle()
		rows = entryPlaced(t, h, "u1", "a1")
		foldedTail := document.RowRef{Block: folds[0].Blocks.Start, Hidden: folds[0].Rows - 1}
		requirePlacedRow(t, rows, foldedTail)
		checkPlacedSegmentEnds(t, rows, foldedTail, 1)

		h.click("Expand code")
		h.settle()
		rows = entryPlaced(t, h, "u1", "a1")
		requirePlacedRow(t, rows, openTail)
		checkPlacedSegmentEnds(t, rows, openTail, 1)
	})
}
