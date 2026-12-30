package document

import (
	"context"
	"strings"
	"testing"

	"github.com/gosuda/marksani"
)

func textRun(start, end int, text string) marksani.Run {
	return marksani.Run{Kind: marksani.Text, Span: marksani.Span{Start: start, End: end}, Text: text}
}

func paraBlock(id string, span marksani.Span, run marksani.Run) marksani.Block {
	return marksani.Block{ID: id, Kind: marksani.Paragraph, Span: span, Runs: []marksani.Run{run}}
}

func openReplicaHeader(t *testing.T, item string) Header {
	t.Helper()
	return Header{Identity: committed(t, item), Format: FormatReplica, Open: true}
}

func closedReplicaHeader(t *testing.T, item string) Header {
	t.Helper()
	return Header{Identity: committed(t, item), Format: FormatReplica, Open: false}
}

func TestReplicaSnapshotPatchReplayEquality(t *testing.T) {
	p1 := paraBlock("it1#0", marksani.Span{Start: 0, End: 6}, textRun(0, 5, "hello"))
	p2 := paraBlock("it1#7", marksani.Span{Start: 7, End: 12}, textRun(7, 12, "world"))
	snap := Replica{Generation: "it1", DialectRevision: marksani.DialectRevision, Revision: 1, Through: 12, Sealed: []marksani.Block{p1}, Tail: []marksani.Block{p2}}
	doc1, _, err := NewReplica(openReplicaHeader(t, "it1"), nil, snap)
	if err != nil {
		t.Fatal(err)
	}
	checkSnapshotBlocks(t, doc1)
	next := Replica{Generation: "it1", DialectRevision: marksani.DialectRevision, Revision: 2, Through: 12, Final: true, Sealed: []marksani.Block{p1, p2}}
	doc2, change, err := NewReplica(closedReplicaHeader(t, "it1"), doc1, next)
	if err != nil {
		t.Fatal(err)
	}
	checkSealedReplay(t, doc1, doc2)
	_ = change
}

func checkSnapshotBlocks(t *testing.T, doc *Document) {
	t.Helper()
	if doc.Len() != 2 {
		t.Fatalf("snapshot blocks = %d, want 2", doc.Len())
	}
	if !doc.Block(1).Key.Provisional {
		t.Fatal("tail block is not provisional")
	}
	if doc.Block(0).Key.BlockID != "it1#0" || doc.Block(1).Key.BlockID != "it1#7" {
		t.Fatalf("block IDs = %q, %q", doc.Block(0).Key.BlockID, doc.Block(1).Key.BlockID)
	}
}

func checkSealedReplay(t *testing.T, doc1 *Document, doc2 *Document) {
	t.Helper()
	if doc2.Block(1).Key.Provisional || doc2.Block(1).Key.BlockID != "it1#7" {
		t.Fatalf("sealed tail key = %+v", doc2.Block(1).Key)
	}
	for i := range doc2.Len() {
		a, b := doc1.Block(i), doc2.Block(i)
		if a.Projection.Text != b.Projection.Text || a.Kind != b.Kind {
			t.Fatalf("block %d replay mismatch: %q vs %q", i, a.Projection.Text, b.Projection.Text)
		}
	}
}

func TestReplicaRejectsStaleGenerationAndDialect(t *testing.T) {
	p1 := paraBlock("it1#0", marksani.Span{Start: 0, End: 5}, textRun(0, 5, "hello"))
	bad := Replica{Generation: "other", DialectRevision: marksani.DialectRevision, Revision: 1, Through: 5, Sealed: []marksani.Block{p1}}
	if _, _, err := NewReplica(closedReplicaHeader(t, "it1"), nil, bad); err == nil {
		t.Fatal("stale generation accepted")
	}
	bad.Generation = "it1"
	bad.DialectRevision = marksani.DialectRevision + 1
	if _, _, err := NewReplica(closedReplicaHeader(t, "it1"), nil, bad); err == nil {
		t.Fatal("stale dialect accepted")
	}
}

func TestReplicaSelectionByteAnchorAcrossSealAndAppend(t *testing.T) {
	p1 := paraBlock("it1#0", marksani.Span{Start: 0, End: 6}, textRun(0, 5, "hello"))
	p2 := paraBlock("it1#7", marksani.Span{Start: 7, End: 12}, textRun(7, 12, "world"))
	p3 := paraBlock("it1#13", marksani.Span{Start: 13, End: 18}, textRun(13, 18, "again"))
	snap := Replica{Generation: "it1", DialectRevision: marksani.DialectRevision, Revision: 1, Through: 12, Sealed: []marksani.Block{p1}, Tail: []marksani.Block{p2}}
	doc1, _, err := NewReplica(openReplicaHeader(t, "it1"), nil, snap)
	if err != nil {
		t.Fatal(err)
	}
	pos, err := doc1.Position(9, After)
	if err != nil {
		t.Fatal(err)
	}
	next := Replica{Generation: "it1", DialectRevision: marksani.DialectRevision, Revision: 2, Through: 18, Sealed: []marksani.Block{p1, p2, p3}}
	doc2, change, err := NewReplica(openReplicaHeader(t, "it1"), doc1, next)
	if err != nil {
		t.Fatal(err)
	}
	mapped, err := doc2.Remap(change, pos)
	if err != nil {
		t.Fatal(err)
	}
	if mapped.Offset != 9 {
		t.Fatalf("remapped offset = %d, want 9", mapped.Offset)
	}
	if mapped.Block.BlockID != "it1#7" {
		t.Fatalf("remapped block ID = %q, want it1#7", mapped.Block.BlockID)
	}
}

type slicePager struct {
	src []byte
}

func (p slicePager) Page(_ context.Context, _ Ref, offset, limit int) (string, error) {
	end := min(offset+limit, len(p.src))
	if offset > len(p.src) {
		return "", nil
	}
	return string(p.src[offset:end]), nil
}

func TestReplicaCopyExactSourceBytesViaPager(t *testing.T) {
	source := []byte("hello\n\nworld")
	p1 := paraBlock("it1#0", marksani.Span{Start: 0, End: 6}, textRun(0, 5, "hello"))
	p2 := paraBlock("it1#7", marksani.Span{Start: 7, End: 12}, textRun(7, 12, "world"))
	snap := Replica{Generation: "it1", DialectRevision: marksani.DialectRevision, Revision: 1, Through: 12, Final: true, Sealed: []marksani.Block{p1, p2}}
	doc, _, err := NewReplica(closedReplicaHeader(t, "it1"), nil, snap)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := doc.WriteSourcePaged(context.Background(), slicePager{src: source}, 1, &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "world" {
		t.Fatalf("copied source = %q, want %q", out.String(), "world")
	}
	var first strings.Builder
	if err := doc.WriteSourcePaged(context.Background(), slicePager{src: source}, 0, &first); err != nil {
		t.Fatal(err)
	}
	if first.String() != "hello\n" {
		t.Fatalf("first block source = %q, want %q", first.String(), "hello\n")
	}
}

func TestReplicaKindMappingAndFallbacks(t *testing.T) {
	doc, _, err := NewReplica(closedReplicaHeader(t, "it1"), nil, kindMappingReplica())
	if err != nil {
		t.Fatal(err)
	}
	if doc.Len() != 6 {
		t.Fatalf("blocks = %d, want 6", doc.Len())
	}
	checkKindMappingHeading(t, doc)
	checkKindMappingFormula(t, doc)
	checkKindMappingDiagram(t, doc)
	checkKindMappingCode(t, doc)
	checkKindMappingFallback(t, doc)
	checkKindMappingTable(t, doc)
}

func kindMappingReplica() Replica {
	head := marksani.Block{ID: "it1#0", Kind: marksani.Heading, Span: marksani.Span{Start: 0, End: 4}, Level: 2, Runs: []marksani.Run{textRun(2, 4, "Hi")}}
	formula := marksani.Block{ID: "it1#4", Kind: marksani.Formula, Span: marksani.Span{Start: 4, End: 11}, Fence: marksani.ClosedFence, Runs: []marksani.Run{textRun(6, 9, "x+1")}}
	diagram := marksani.Block{ID: "it1#11", Kind: marksani.Diagram, Span: marksani.Span{Start: 11, End: 30}, Language: "mermaid", Fence: marksani.ClosedFence, Runs: []marksani.Run{textRun(22, 30, "A-->B\n")}}
	code := marksani.Block{ID: "it1#30", Kind: marksani.CodeBlock, Span: marksani.Span{Start: 30, End: 40}, Language: "go", Runs: []marksani.Run{textRun(35, 40, "x:=1\n")}}
	unknown := marksani.Block{ID: "it1#40", Kind: "chart", Span: marksani.Span{Start: 40, End: 43}, Runs: []marksani.Run{textRun(40, 43, "raw")}}
	cell := func(text string, start, end int, align marksani.Alignment) marksani.Block {
		return marksani.Block{Kind: marksani.TableCell, Span: marksani.Span{Start: start, End: end}, Align: align, Runs: []marksani.Run{textRun(start, end, text)}}
	}
	row := func(kind marksani.BlockKind, start, end int, cells ...marksani.Block) marksani.Block {
		return marksani.Block{Kind: kind, Span: marksani.Span{Start: start, End: end}, Children: cells}
	}
	table := marksani.Block{ID: "it1#43", Kind: marksani.Table, Span: marksani.Span{Start: 43, End: 60}, Children: []marksani.Block{
		row(marksani.TableHeader, 43, 50, cell("a", 44, 45, marksani.AlignCenter), cell("b", 48, 49, "")),
		row(marksani.TableRow, 51, 58, cell("c", 52, 53, ""), cell("d", 56, 57, "")),
	}}
	return Replica{
		Generation:      "it1",
		DialectRevision: marksani.DialectRevision,
		Revision:        1,
		Through:         60,
		Final:           true,
		Sealed:          []marksani.Block{head, formula, diagram, code, unknown, table},
	}
}

func checkKindMappingHeading(t *testing.T, doc *Document) {
	t.Helper()
	if doc.Block(0).Kind != KindHeading || doc.Block(0).Level != 2 {
		t.Fatalf("heading = kind %d level %d", doc.Block(0).Kind, doc.Block(0).Level)
	}
}

func checkKindMappingFormula(t *testing.T, doc *Document) {
	t.Helper()
	if doc.Block(1).Kind != KindMath || doc.Block(1).Math.Start != 6 || doc.Block(1).Math.End != 9 {
		t.Fatalf("formula = kind %d math %+v", doc.Block(1).Kind, doc.Block(1).Math)
	}
}

func checkKindMappingDiagram(t *testing.T, doc *Document) {
	t.Helper()
	if doc.Block(2).Kind != KindFigure || doc.Block(2).Language != "mermaid" {
		t.Fatalf("diagram = kind %d language %q", doc.Block(2).Kind, doc.Block(2).Language)
	}
	if body := doc.Block(2).Projection.Text[doc.Block(2).Body.Start:doc.Block(2).Body.End]; body != "A-->B\n" {
		t.Fatalf("diagram body = %q", body)
	}
}

func checkKindMappingCode(t *testing.T, doc *Document) {
	t.Helper()
	if doc.Block(3).Kind != KindCode || doc.Block(3).Language != "go" {
		t.Fatalf("code = kind %d language %q", doc.Block(3).Kind, doc.Block(3).Language)
	}
}

func checkKindMappingFallback(t *testing.T, doc *Document) {
	t.Helper()
	if doc.Block(4).Kind != KindParagraph || doc.Block(4).Projection.Text != "raw" {
		t.Fatalf("unknown fallback = kind %d text %q", doc.Block(4).Kind, doc.Block(4).Projection.Text)
	}
}

func checkKindMappingTable(t *testing.T, doc *Document) {
	t.Helper()
	tbl := doc.Block(5)
	if tbl.Kind != KindTable || len(tbl.Rows) != 2 || len(tbl.Alignments) != 2 || tbl.Alignments[0] != AlignCenter {
		t.Fatalf("table = kind %d rows %d alignments %v", tbl.Kind, len(tbl.Rows), tbl.Alignments)
	}
}
