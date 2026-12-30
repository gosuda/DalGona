package tui

import (
	"context"
	json "encoding/json/v2"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/gosuda/marksani"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func marshalWire(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal wire value: %v", err)
	}
	return raw
}

func docParagraph(id string, start int, text string) rpc.DocumentBlock {
	return rpc.DocumentBlock{
		ID:   id,
		Kind: "paragraph",
		Span: rpc.DocumentSpan{Start: start, End: start + len(text)},
		Runs: []rpc.DocumentRun{{Kind: "text", Span: rpc.DocumentSpan{Start: start, End: start + len(text)}, Text: text}},
	}
}

func docSnapshotWire(revision uint64, through int, sealed, tail []rpc.DocumentBlock) rpc.DocumentSnapshot {
	return rpc.DocumentSnapshot{
		SchemaVersion:   rpc.DocumentSchemaVersion,
		ThreadID:        "t1",
		ItemID:          "a1",
		Generation:      "a1",
		DialectRevision: marksani.DialectRevision,
		Revision:        revision,
		Through:         through,
		Sealed:          sealed,
		Tail:            tail,
	}
}

func TestDocumentSealedOnceOrderAndTailReplacement(t *testing.T) {
	t.Parallel()
	m := holdPrints(rowModel(t, 80))
	snapshot := docSnapshotWire(1, 11,
		[]rpc.DocumentBlock{docParagraph("a1#0", 0, "hello")},
		[]rpc.DocumentBlock{docParagraph("a1#6", 6, "world")})
	m = rawUpdate(t, m, newNotification(rpc.MethodDocumentSnapshot, marshalWire(t, snapshot)))
	patch := rpc.DocumentPatch{
		SchemaVersion:   rpc.DocumentSchemaVersion,
		ThreadID:        "t1",
		ItemID:          "a1",
		Generation:      "a1",
		DialectRevision: marksani.DialectRevision,
		Base:            1,
		Revision:        2,
		Through:         23,
		Sealed:          []rpc.DocumentBlock{docParagraph("a1#12", 12, "again")},
		Tail:            []rpc.DocumentBlock{docParagraph("a1#18", 18, "tail!")},
	}
	m = rawUpdate(t, m, newNotification(rpc.MethodDocumentPatch, marshalWire(t, patch)))
	m = rawUpdate(t, m, newNotification(rpc.MethodDocumentPatch, marshalWire(t, patch)))
	rows := pendingRows(m)
	joined := strings.Join(rows, "\n")
	if strings.Count(joined, "hello") != 1 || strings.Count(joined, "again") != 1 {
		t.Fatalf("sealed rows printed other than once:\n%s", joined)
	}
	if strings.Index(joined, "hello") > strings.Index(joined, "again") {
		t.Fatalf("sealed rows out of order:\n%s", joined)
	}
	if strings.Contains(joined, "world") || strings.Contains(joined, "tail!") {
		t.Fatalf("tail rows reached scrollback:\n%s", joined)
	}
	doc := m.docByItem("a1")
	if doc == nil || blocksPlainText(doc.tail) != "tail!" {
		t.Fatalf("tail not replaced atomically: %+v", doc)
	}
	if doc.revision != 2 {
		t.Fatalf("revision = %d, want 2", doc.revision)
	}
}

func TestDocumentPatchGapRequestsSnapshot(t *testing.T) {
	t.Parallel()
	m := rowModel(t, 80)
	patch := rpc.DocumentPatch{
		SchemaVersion:   rpc.DocumentSchemaVersion,
		ThreadID:        "t1",
		ItemID:          "a1",
		Generation:      "a1",
		DialectRevision: marksani.DialectRevision,
		Base:            7,
		Revision:        8,
		Through:         5,
		Sealed:          []rpc.DocumentBlock{docParagraph("a1#0", 0, "hello")},
	}
	m = rawUpdate(t, m, newNotification(rpc.MethodDocumentPatch, marshalWire(t, patch)))
	doc := m.docByItem("a1")
	if doc == nil || !doc.fetching {
		t.Fatalf("gap patch did not start a snapshot resync: %+v", doc)
	}
	if rows := pendingRows(m); len(rows) != 0 {
		t.Fatalf("gap patch printed rows: %q", rows)
	}
}

func TestDocumentGenerationMismatchRejected(t *testing.T) {
	t.Parallel()
	m := rowModel(t, 80)
	patch := rpc.DocumentPatch{
		SchemaVersion:   rpc.DocumentSchemaVersion,
		ThreadID:        "t1",
		ItemID:          "a1",
		Generation:      "other",
		DialectRevision: marksani.DialectRevision,
		Base:            0,
		Revision:        1,
		Through:         5,
		Sealed:          []rpc.DocumentBlock{docParagraph("a1#0", 0, "hello")},
	}
	m = rawUpdate(t, m, newNotification(rpc.MethodDocumentPatch, marshalWire(t, patch)))
	if rows := pendingRows(m); len(rows) != 0 {
		t.Fatalf("mismatched generation printed rows: %q", rows)
	}
	if doc := m.docByItem("a1"); doc != nil && doc.started {
		t.Fatalf("mismatched generation started a replica")
	}
}

func TestDocumentSnapshotFragmentPaging(t *testing.T) {
	t.Parallel()
	m := holdPrints(rowModel(t, 80))
	snapshot := docSnapshotWire(1, 5,
		[]rpc.DocumentBlock{docParagraph("a1#0", 0, "hello")}, nil)
	snapshot.Final = true
	payload := marshalWire(t, snapshot)
	half := len(payload) / 2
	fragment := func(index int, part []byte) rpc.DocumentFragment {
		return rpc.DocumentFragment{
			SchemaVersion:   rpc.DocumentSchemaVersion,
			ThreadID:        "t1",
			ItemID:          "a1",
			Generation:      "a1",
			DialectRevision: marksani.DialectRevision,
			Transaction:     "a1:1",
			Method:          rpc.MethodDocumentSnapshot,
			Index:           index,
			Count:           2,
			Total:           len(payload),
			Payload:         part,
		}
	}
	first := &docSnapshotReply{threadID: "t1", itemID: "a1", fragment: new(fragment(0, payload[:half]))}
	m = rawUpdate(t, m, resultMsg{op: "docSnapshot", value: first})
	second := &docSnapshotReply{threadID: "t1", itemID: "a1", fragment: new(fragment(1, payload[half:]))}
	m = rawUpdate(t, m, resultMsg{op: "docSnapshot", value: second})
	if rows := pendingRows(m); !slices.ContainsFunc(rows, func(row string) bool { return strings.Contains(row, "hello") }) {
		t.Fatalf("fragmented snapshot did not print sealed rows: %q", rows)
	}
}

func TestDocumentSealedRowsSurviveResize(t *testing.T) {
	t.Parallel()
	m := rowModel(t, 40)
	text := strings.Repeat("word ", 30)
	snapshot := docSnapshotWire(1, len(text),
		[]rpc.DocumentBlock{docParagraph("a1#0", 0, text)}, nil)
	snapshot.Final = true
	m = rawUpdate(t, m, newNotification(rpc.MethodDocumentSnapshot, marshalWire(t, snapshot)))
	before := entryText(t, m, "block:t1:a1:a1#0")
	m = rawUpdate(t, m, tea.WindowSizeMsg{Width: 120, Height: 24})
	if after := entryText(t, m, "block:t1:a1:a1#0"); after != before {
		t.Fatalf("sealed entry reflowed on resize:\nbefore %q\nafter %q", before, after)
	}
	tailRows := m.documentTailRows(docBlocksForText(t, "a1", strings.TrimSpace(text)))
	widest := 0
	for _, row := range tailRows {
		widest = max(widest, len(stripANSI(row)))
	}
	if widest <= 40 {
		t.Fatalf("tail rows did not use the new width, widest %d", widest)
	}
}

func TestDocumentFormulaFallback(t *testing.T) {
	t.Parallel()
	m := rowModel(t, 80)
	closed := m.documentBlockRows(marksani.Block{
		Kind:  marksani.Formula,
		Fence: marksani.ClosedFence,
		Runs:  []marksani.Run{{Kind: marksani.Text, Text: `\frac{1}{2}`}},
	})
	if joined := strings.Join(closed, "\n"); strings.Contains(joined, `\frac`) {
		t.Fatalf("closed formula kept TeX source: %q", joined)
	}
	open := m.documentBlockRows(marksani.Block{
		Kind:  marksani.Formula,
		Fence: marksani.OpenFence,
		Runs:  []marksani.Run{{Kind: marksani.Text, Text: `x+\frac{1}{2}`}},
	})
	if joined := stripANSI(strings.Join(open, "\n")); !strings.Contains(joined, `x+\frac{1}{2}`) {
		t.Fatalf("unclosed formula did not show source: %q", joined)
	}
}

func TestDocumentNoColourRows(t *testing.T) {
	t.Parallel()
	m := rowModel(t, 80)
	m.screen.theme = newTheme(themeNight, false)
	rows := m.documentTailRows(docBlocksForText(t, "a1", "# Title\n\n**bold** [link](https://example.test)\n"))
	joined := strings.Join(rows, "\n")
	if colourSGR(t, joined) {
		t.Fatalf("no-colour document rows hold a colour sequence: %q", joined)
	}
	if strings.Contains(joined, "\x1b[3m") || strings.Contains(joined, "\x1b[4m") {
		t.Fatalf("no-colour document rows hold italic or underline: %q", joined)
	}
	assertContains(t, stripANSI(joined), "Title", "bold", "link")
}

func TestDocumentFigureOrdering(t *testing.T) {
	t.Parallel()
	m := holdPrints(rowModel(t, 80))
	blocks := []rpc.DocumentBlock{
		docParagraph("a1#0", 0, "before"),
		{
			ID: "a1#7", Kind: "diagram", Language: "mermaid", Fence: "closed",
			Span: rpc.DocumentSpan{Start: 7, End: 27},
			Runs: []rpc.DocumentRun{{Kind: "text", Span: rpc.DocumentSpan{Start: 7, End: 27}, Text: "graph TD; A-->B"}},
		},
		docParagraph("a1#28", 28, "after"),
	}
	snapshot := docSnapshotWire(1, 33, blocks, nil)
	snapshot.Final = true
	updated, snapshotCommand := m.Update(newNotification(rpc.MethodDocumentSnapshot, marshalWire(t, snapshot)))
	next, ok := updated.(model)
	if !ok {
		t.Fatalf("unexpected model type %T", updated)
	}
	m = next
	if rows := pendingRows(m); !slices.ContainsFunc(rows, func(row string) bool { return strings.Contains(row, "before") }) {
		t.Fatalf("rows before the figure did not print first: %q", rows)
	}
	if slices.ContainsFunc(pendingRows(m), func(row string) bool { return strings.Contains(row, "after") }) {
		t.Fatalf("rows after a pending figure printed early: %q", pendingRows(m))
	}
	if snapshotCommand != nil {
		for _, msg := range batchMessages(t, snapshotCommand) {
			m = rawUpdate(t, m, msg)
		}
	}
	assertOrderedFigureRows(t, strings.Join(pendingRows(m), "\n"))
}

type figureCaptureCaller struct {
	params []figureReadParams
}

func (c *figureCaptureCaller) Call(_ context.Context, method string, params, result any) error {
	if method != rpc.MethodFigureRead {
		return nil
	}
	p, ok := params.(figureReadParams)
	if !ok {
		return nil
	}
	c.params = append(c.params, p)
	if out, ok := result.(*rpc.FigureReadResult); ok {
		*out = rpc.FigureReadResult{}
	}
	return nil
}

func TestDocumentNestedListDiagramUsesFigurePipeline(t *testing.T) {
	t.Parallel()
	m := holdPrints(rowModel(t, 80))
	caller := &figureCaptureCaller{}
	m.conn.client = caller
	text := "- before\n  ```mermaid\n  graph TD; A-->B\n  ```\n  after\n"
	parent, diagram := nestedDiagramFixture(t, text)
	m = applyNestedDiagramSnapshot(t, m, text)
	if len(caller.params) != 1 {
		t.Fatalf("nested diagram figure calls = %d, want 1", len(caller.params))
	}
	params := caller.params[0]
	if params.Block != parent.ID || params.RunStart == nil || *params.RunStart != diagram.Span.Start || params.Kind != "mermaid" {
		t.Fatalf("nested diagram params = %+v, want enclosing block %q and runStart %d", params, parent.ID, diagram.Span.Start)
	}
	joined := strings.Join(pendingRows(m), "\n")
	assertOrderedFigureRows(t, joined)
}

func nestedDiagramFixture(t *testing.T, text string) (marksani.Block, marksani.Block) {
	t.Helper()
	blocks := docBlocksForText(t, "a1", text)
	if len(blocks) != 1 {
		t.Fatalf("nested diagram document has %d top-level blocks, want 1", len(blocks))
	}
	parent := blocks[0]
	diagram, ok := findNestedDiagram(parent)
	if !ok {
		t.Fatalf("nested diagram fixture has no descendant diagram: %+v", parent)
	}
	return parent, diagram
}

func findNestedDiagram(block marksani.Block) (marksani.Block, bool) {
	for _, child := range block.Children {
		if child.Kind == marksani.Diagram {
			return child, true
		}
		if diagram, ok := findNestedDiagram(child); ok {
			return diagram, true
		}
	}
	return marksani.Block{}, false
}

func applyNestedDiagramSnapshot(t *testing.T, m model, text string) model {
	t.Helper()
	notice := docSnapshotNotification(t, "t1", "a1", text)
	if _, err := rpc.DecodeDocumentSnapshot(notice.params); err != nil {
		t.Fatalf("fixture snapshot does not decode: %v", err)
	}
	updated, snapshotCommand := m.Update(notice)
	next, ok := updated.(model)
	if !ok {
		t.Fatalf("unexpected model type %T", updated)
	}
	if snapshotCommand == nil {
		t.Fatal("nested diagram did not request its figure")
	}
	for _, msg := range batchMessages(t, snapshotCommand) {
		if _, ok := msg.(renderedMsg); ok {
			next = rawUpdate(t, next, msg)
		}
	}
	return next
}

func assertOrderedFigureRows(t *testing.T, joined string) {
	t.Helper()
	before := strings.Index(joined, "before")
	diagram := strings.Index(joined, "diagram mermaid")
	after := strings.Index(joined, "after")
	if before < 0 || diagram < 0 || after < 0 || before >= diagram || diagram >= after {
		t.Fatalf("figure rows out of order:\n%s", joined)
	}
	assertContains(t, joined, "graph TD; A-->B")
}

func TestDocumentRetryBoundaryResyncsWithoutDuplicatingSealed(t *testing.T) {
	t.Parallel()
	m := holdPrints(rowModel(t, 80))
	snapshot := docSnapshotWire(2, 11,
		[]rpc.DocumentBlock{docParagraph("a1#0", 0, "hello")},
		[]rpc.DocumentBlock{docParagraph("a1#6", 6, "world")})
	m = rawUpdate(t, m, newNotification(rpc.MethodDocumentSnapshot, marshalWire(t, snapshot)))
	item := m.liveItem("t1", "turn-1", "a1")
	item.Type = "agentMessage"
	m.separateRetryAttempt("t1", "turn-1", "boom")
	doc := m.docByItem("a1")
	if doc == nil || !doc.retryReset {
		t.Fatalf("retry attempt did not mark doc for resync: %+v", doc)
	}
	snapshot = docSnapshotWire(1, 11,
		[]rpc.DocumentBlock{docParagraph("a1#0", 0, "hello")},
		[]rpc.DocumentBlock{docParagraph("a1#6", 6, "fresh")})
	m = rawUpdate(t, m, newNotification(rpc.MethodDocumentSnapshot, marshalWire(t, snapshot)))
	doc = m.docByItem("a1")
	joined := strings.Join(pendingRows(m), "\n")
	if strings.Count(joined, "hello") != 1 {
		t.Fatalf("sealed rows printed other than once after retry resync:\n%s", joined)
	}
	if doc == nil || blocksPlainText(doc.tail) != "fresh" {
		t.Fatalf("tail after retry resync = %+v, want fresh", doc)
	}
	if doc.retryReset {
		t.Fatalf("retryReset still set after retry resync: %+v", doc)
	}
}

func TestDocumentFetchExhaustionResolvesReservation(t *testing.T) {
	t.Parallel()
	m := rowModel(t, 80)
	doc := m.docFor("t1", "a1")
	doc.fetchAttempts = 3
	m.reserveDocumentPrint(doc)
	m.docFetchFailed(doc)
	if got := m.reservationIndex(doc); got >= 0 {
		t.Fatalf("reservation still present after fetch exhaustion: index %d", got)
	}
	joined := strings.Join(pendingRows(m), "\n")
	if !strings.Contains(joined, "answer unavailable") {
		t.Fatalf("fetch exhaustion did not resolve reservation with unavailable answer:\n%s", joined)
	}
}

func TestDocumentCopyOnlyFetchExhaustionDoesNotPrint(t *testing.T) {
	t.Parallel()
	m := rowModel(t, 80)
	doc := m.docFor("t1", "a1")
	doc.fetchAttempts = 3
	m.fetchDocumentForCopy(doc)
	m.docFetchFailed(doc)
	if rows := pendingRows(m); len(rows) != 0 {
		t.Fatalf("copy-only fetch exhaustion printed rows: %q", rows)
	}
	if got := entriesHolding(m, "answer unavailable"); got != 0 {
		t.Fatalf("copy-only fetch exhaustion left %d unavailable-answer entries", got)
	}
	if doc.fetching || doc.fetchCopyOnly || doc.fetchFailed {
		t.Fatalf("copy-only fetch exhaustion left fetch state set: fetching=%t fetchCopyOnly=%t fetchFailed=%t", doc.fetching, doc.fetchCopyOnly, doc.fetchFailed)
	}
}

func TestDocumentStaleSnapshotReplyIgnored(t *testing.T) {
	t.Parallel()
	m := holdPrints(rowModel(t, 80))
	snapshot := docSnapshotWire(1, 5,
		[]rpc.DocumentBlock{docParagraph("a1#0", 0, "hello")}, nil)
	reply := &docSnapshotReply{threadID: "t1", itemID: "a1", snapshot: &snapshot}
	m.thread.id = "t2"
	m = rawUpdate(t, m, resultMsg{op: "docSnapshot", value: reply})
	if rows := pendingRows(m); len(rows) != 0 {
		t.Fatalf("stale snapshot reply printed rows: %q", rows)
	}
	if doc := m.docByItem("a1"); doc != nil {
		t.Fatalf("stale snapshot reply created a replica: %+v", doc)
	}
	m.thread.id = "t1"
	doc := m.docFor("t1", "a1")
	if cmd := m.fetchDocumentForCopy(doc); cmd == nil {
		t.Fatalf("copy fetch did not start: %+v", doc)
	}
	m.thread.id = "t2"
	m = rawUpdate(t, m, resultMsg{op: "docSnapshot", value: reply})
	if doc.fetching || doc.fetchCopyOnly || doc.started {
		t.Fatalf("stale snapshot reply left fetch work active: fetching=%t fetchCopyOnly=%t started=%t doc=%+v", doc.fetching, doc.fetchCopyOnly, doc.started, doc)
	}
	if got := entriesHolding(m, "hello"); got != 0 {
		t.Fatalf("stale snapshot reply rendered %d hello entries", got)
	}
	m.thread.id = "t1"
	m = rawUpdate(t, m, resultMsg{op: "docSnapshot", value: reply})
	if got := entriesHolding(m, "hello"); got != 1 {
		t.Fatalf("visible snapshot reply after stale copy fetch rendered %d hello entries, want 1", got)
	}
}

func batchMessages(t *testing.T, command tea.Cmd) []tea.Msg {
	t.Helper()
	return flatten(command)
}

func TestDocumentSnapshotPagingSurvivesInterleavedLiveFragments(t *testing.T) {
	t.Parallel()
	m := holdPrints(rowModel(t, 80))
	doc := m.docFor("t1", "a1")
	m.reserveDocumentPrint(doc)
	doc.fetching = true

	snapshot := docSnapshotWire(3, 7,
		[]rpc.DocumentBlock{docParagraph("a1#0", 0, "snapped")}, nil)
	snapPayload := marshalWire(t, snapshot)
	snapMid := len(snapPayload) / 2
	snapFrag := func(index int, part []byte) rpc.DocumentFragment {
		return rpc.DocumentFragment{
			SchemaVersion:   rpc.DocumentSchemaVersion,
			ThreadID:        "t1",
			ItemID:          "a1",
			Generation:      "a1",
			DialectRevision: marksani.DialectRevision,
			Transaction:     "a1:3",
			Method:          rpc.MethodDocumentSnapshot,
			Index:           index,
			Count:           2,
			Total:           len(snapPayload),
			Payload:         part,
		}
	}

	patch := rpc.DocumentPatch{
		SchemaVersion:   rpc.DocumentSchemaVersion,
		ThreadID:        "t1",
		ItemID:          "a1",
		Generation:      "a1",
		DialectRevision: marksani.DialectRevision,
		Base:            3,
		Revision:        4,
		Through:         13,
		Final:           true,
		Sealed:          []rpc.DocumentBlock{docParagraph("a1#8", 8, "after")},
	}
	patchPayload := marshalWire(t, patch)
	patchMid := len(patchPayload) / 2
	patchFrag := func(index int, part []byte) rpc.DocumentFragment {
		return rpc.DocumentFragment{
			SchemaVersion:   rpc.DocumentSchemaVersion,
			ThreadID:        "t1",
			ItemID:          "a1",
			Generation:      "a1",
			DialectRevision: marksani.DialectRevision,
			Transaction:     "a1:4",
			Method:          rpc.MethodDocumentPatch,
			Index:           index,
			Count:           2,
			Total:           len(patchPayload),
			Payload:         part,
		}
	}

	firstSnap := &docSnapshotReply{threadID: "t1", itemID: "a1", fragment: new(snapFrag(0, snapPayload[:snapMid]))}
	m = rawUpdate(t, m, resultMsg{op: "docSnapshot", value: firstSnap})
	m = rawUpdate(t, m, newNotification(rpc.MethodDocumentFragment, marshalWire(t, patchFrag(0, patchPayload[:patchMid]))))
	secondSnap := &docSnapshotReply{threadID: "t1", itemID: "a1", fragment: new(snapFrag(1, snapPayload[snapMid:]))}
	m = rawUpdate(t, m, resultMsg{op: "docSnapshot", value: secondSnap})
	m = rawUpdate(t, m, newNotification(rpc.MethodDocumentFragment, marshalWire(t, patchFrag(1, patchPayload[patchMid:]))))

	doc = m.docByItem("a1")
	if doc == nil || doc.fetchAttempts != 0 || doc.revision != 4 || !doc.final {
		t.Fatalf("interleaved snapshot+patch left doc=%+v, want revision=4 final=true fetchAttempts=0", doc)
	}
	joined := strings.Join(pendingRows(m), "\n")
	if strings.Count(joined, "snapped") != 1 || strings.Count(joined, "after") != 1 {
		t.Fatalf("expected both snapped and after once, got:\n%s", joined)
	}
	if strings.Index(joined, "snapped") > strings.Index(joined, "after") {
		t.Fatalf("rows printed out of order:\n%s", joined)
	}
}
