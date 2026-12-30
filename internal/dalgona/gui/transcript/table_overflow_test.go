//go:build gui

package transcript

import (
	"image"
	"image/color"
	"math"
	"reflect"
	"strings"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

func columns(count int, cell func(column int) string) string {
	var b strings.Builder
	for column := range count {
		b.WriteString("| " + cell(column) + " ")
	}
	return b.String() + "|\n"
}

func table(count int, head, body func(column int) string) string {
	return columns(count, head) + columns(count, func(int) string { return "---" }) + columns(count, body)
}

func quoted(source string) string {
	return "> " + strings.ReplaceAll(strings.TrimRight(source, "\n"), "\n", "\n> ") + "\n"
}

func named(label string) func(int) string {
	return func(column int) string { return cellValues(label, column+1)[column] }
}

func (h *harness) paintedCaret() {
	h.t.Helper()
	p := h.tr.panes[h.key]
	s, ok := p.resolve(p.sel.Selection.Focus)
	if !ok {
		h.t.Fatalf("the selection focus %+v does not resolve", p.sel.Selection.Focus)
	}
	rows := tableRows(p)
	var caretRow *placed
	for i := range rows {
		if s.text >= rows[i].layout.Row.Start && s.text <= rows[i].layout.Row.End {
			caretRow = &rows[i]
		}
	}
	if caretRow != nil {
		h.checkPaintedCaret(*caretRow, s.text, p.sel.Selection.Focus.Affinity)
		return
	}
	h.t.Fatalf("no painted row holds the caret at byte %d", s.text)
}

func (h *harness) checkPaintedCaret(pl placed, text int, affinity document.Affinity) {
	h.t.Helper()
	at, _ := pl.layout.Caret(text, affinity)
	if x := at.X - float32(pl.scrollX); x < pl.layout.Inset || x >= float32(pl.tableView()) {
		h.t.Fatalf("the caret at byte %d is painted at %v px, outside the %d px view (scroll %d)", text, x, pl.tableView(), pl.scrollX)
	}
	if pl.scroll != nil && pl.scrollX != int(math.Round(float64(pl.scroll.scrollX))) {
		h.t.Fatalf("the row is painted at scroll %d and stores %v", pl.scrollX, pl.scroll.scrollX)
	}
}

func (h *harness) tapCell(row placed, column int) {
	bounds := row.layout.TableCellBounds(column)
	at := f32.Pt(float32(row.text.X+bounds.Min.X-row.scrollX+2), float32(row.y+row.text.Y)+row.layout.Height/2)
	h.tap(at)
	h.tap(at)
}

func TestWideCellKeepsTheCaretInViewWhileExtendingTheSelection(t *testing.T) {
	long := strings.Repeat("alpha beta ", 10)
	source := table(8, func(column int) string {
		if column == 0 {
			return long
		}
		return named("H")(column)
	}, named("r"))
	withTranscript(t, assistantTurn(source), func(t *testing.T, h *harness) {
		h.size = image.Pt(320, 400)
		h.settle()
		header := tableRows(h.tr.panes[h.key])[0]
		if bounds := header.layout.TableCellBounds(0); bounds.Dx() <= header.tableView() {
			t.Fatalf("the first cell is %d px wide in a %d px view, want a cell wider than the view", bounds.Dx(), header.tableView())
		}
		h.tapCell(header, 0)
		for range len(long) - 2 {
			h.keyPress(key.NameRightArrow, key.ModShift)
			h.paintedCaret()
		}
		for range len(long) - 2 {
			h.keyPress(key.NameLeftArrow, key.ModShift)
			h.paintedCaret()
		}
	})
}

func focusInPlacedRow(p *pane, header placed) bool {
	s, ok := p.resolve(p.sel.Selection.Focus)
	return ok && s.text >= header.layout.Row.Start && s.text < header.layout.Row.End
}

func (h *harness) stepCaretAcrossRow(p *pane, header placed) int {
	maxScroll := 0
	for range 100 {
		if !focusInPlacedRow(p, header) {
			break
		}
		h.keyPress(key.NameRightArrow, 0)
		h.paintedCaret()
		maxScroll = max(maxScroll, tableRows(p)[0].scrollX)
	}
	return maxScroll
}

func (h *harness) stepCaretBackAcrossRow(p *pane, header placed) {
	for range 100 {
		if !focusInPlacedRow(p, header) {
			break
		}
		h.keyPress(key.NameLeftArrow, 0)
		h.paintedCaret()
		if tableRows(p)[0].scrollX == 0 {
			break
		}
	}
}

func TestQuotedWideTableKeepsTheKeyboardCaretInView(t *testing.T) {
	withTranscript(t, assistantTurn(quoted(table(12, named("H"), named("r")))), func(t *testing.T, h *harness) {
		h.size = image.Pt(320, 400)
		h.settle()
		p := h.tr.panes[h.key]
		h.tapCell(tableRows(p)[0], 0)
		header := tableRows(p)[0]
		maxScroll := h.stepCaretAcrossRow(p, header)
		if maxScroll <= 0 {
			t.Fatalf("stepping across the header row never scrolled the quoted table")
		}
		h.stepCaretBackAcrossRow(p, header)
		if at := tableRows(p)[0].scroll.scrollX; at != 0 {
			t.Fatalf("stepping back to the first column leaves the table at %v px, want 0", at)
		}
	})
}

func (h *harness) shot(shots *frameShots) *image.RGBA {
	h.t.Helper()
	var ops *op.Ops
	after := h.after
	h.after = func(gtx layout.Context) { ops = gtx.Ops }
	h.frame()
	h.after = after
	img := image.NewRGBA(image.Rectangle{Max: shots.size})
	shots.draw(h.t, ops, img)
	return img
}

func strip(img *image.RGBA, area image.Rectangle) []color.RGBA {
	var out []color.RGBA
	for y := area.Min.Y; y < area.Max.Y; y++ {
		for x := area.Min.X; x < area.Max.X; x++ {
			out = append(out, img.RGBAAt(x, y))
		}
	}
	return out
}

func (h *harness) scrolledTableAreas(p *pane) ([]image.Rectangle, int) {
	h.wheelTable(p, 1, 0)
	h.wheelTable(p, -(1 << 20), 0)
	rows := tableRows(p)
	indent := int(rows[0].layout.Inset)
	if indent <= 0 || rows[0].scroll == nil {
		h.t.Fatalf("want an indented wide table, got indent %d and scroll %v", indent, rows[0].scroll)
	}
	var areas []image.Rectangle
	for _, pl := range rows {
		origin := pl.text.Add(image.Pt(0, pl.y))
		areas = append(areas, image.Rectangle{Min: origin, Max: origin.Add(image.Pt(indent, pl.layout.Size().Y))})
	}
	return areas, indent
}

func (h *harness) checkScrolledRowsStayTogether(p *pane) {
	h.wheelTable(p, 1<<20, 0)
	for _, pl := range tableRows(p) {
		if head := tableRows(p)[0]; pl.scrollX != head.scrollX || pl.clipWidth != head.clipWidth {
			h.t.Errorf("row %d shows %d px at %d, the header row shows %d px at %d", pl.ref.Row, pl.clipWidth, pl.scrollX, head.clipWidth, head.scrollX)
		}
	}
}

func (h *harness) checkIndentStripStable(p *pane, shots *frameShots, areas []image.Rectangle) {
	h.wheelTable(p, -(1 << 20), 0)
	still := h.shot(shots)
	h.wheelTable(p, 40, 0)
	moved := h.shot(shots)
	for row, area := range areas {
		if !reflect.DeepEqual(strip(still, area), strip(moved, area)) {
			h.t.Errorf("row %d changes inside its indent %v when the table scrolls", row, area)
		}
	}
}

func (h *harness) tapScrolledTableIndent(name string, p *pane, indent int, opened *[]string) {
	if name != "quotation" {
		return
	}
	body := tableRows(p)[1]
	h.tap(f32.Pt(float32(body.text.X+indent-4), float32(body.y+body.text.Y)+body.layout.Height/2))
	h.frame()
	h.wait()
	if len(*opened) != 0 {
		h.t.Errorf("a click in the indent opened %q from text scrolled out of view", *opened)
	}
}

func (h *harness) checkScrolledTableHomeEnd(p *pane) {
	h.wheelTable(p, -(1 << 20), 0)
	h.tapCell(tableRows(p)[0], 0)
	h.keyPress(key.NameEnd, key.ModShift)
	if at := tableRows(p)[0].scrollX; at <= 0 {
		h.t.Fatalf("End leaves the table at %d px", at)
	}
	h.keyPress(key.NameHome, key.ModShift)
	if at := tableRows(p)[0].scroll.scrollX; at != 0 {
		h.t.Errorf("Home leaves the table at %v px, want 0", at)
	}
}

func (h *harness) exerciseScrolledTable(name string, opened *[]string) {
	h.size = image.Pt(320, 400)
	h.settle()
	p := h.tr.panes[h.key]
	shots := newFrameShots(h.t, 320)
	defer shots.release()
	areas, indent := h.scrolledTableAreas(p)
	h.checkScrolledRowsStayTogether(p)
	h.checkIndentStripStable(p, shots, areas)
	h.tapScrolledTableIndent(name, p, indent, opened)
	h.checkScrolledTableHomeEnd(p)
}

func TestScrolledTableKeepsItsQuoteBarAndListMarker(t *testing.T) {
	const address = "https://example.org/edge"
	linked := func(column int) string {
		if column == 0 {
			return "[hidden link text](" + address + ")"
		}
		return named("r")(column)
	}
	item := "- " + strings.ReplaceAll(strings.TrimRight(table(12, named("H"), named("r")), "\n"), "\n", "\n  ") + "\n"
	for _, tc := range []struct{ name, source string }{
		{"quotation", quoted(table(12, named("H"), linked))},
		{"list item", item},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var opened []string
			deps := Deps{OpenLink: func(target string) error { opened = append(opened, target); return nil }}
			withTranscriptDeps(t, "", deps, assistantTurn(tc.source), func(t *testing.T, h *harness) {
				h.exerciseScrolledTable(tc.name, &opened)
			})
		})
	}
}

func findTargetBlock(doc *document.Document, needle string) (int, int) {
	block, offset := -1, -1
	for i := range doc.Len() {
		if at := strings.Index(doc.Block(i).Projection.Text, needle); at >= 0 {
			block, offset = i, at
		}
	}
	return block, offset
}

func checkTargetNotPainted(t *testing.T, p *pane, block int) {
	t.Helper()
	for _, pl := range p.placed {
		if pl.ref.Block == block {
			t.Fatal("the target block is already painted")
		}
	}
}

func findRevealSelection(t *testing.T, doc *document.Document, block, offset int) document.Selection {
	t.Helper()
	from, err := doc.At(block, offset, document.After)
	if err != nil {
		t.Fatal(err)
	}
	to, err := doc.At(block, offset+3, document.Before)
	if err != nil {
		t.Fatal(err)
	}
	return document.Selection{Anchor: from, Focus: to}
}

func placedHoldsByte(pl placed, block, offset int) bool {
	return pl.ref.Block == block && pl.layout != nil && offset >= pl.layout.Row.Start && offset < pl.layout.Row.End
}

func checkRevealCaret(t *testing.T, pl placed, offset int) {
	t.Helper()
	at, _ := pl.layout.Caret(offset, document.After)
	if x := at.X - float32(pl.scrollX); x < 0 || x >= float32(pl.clipWidth) {
		t.Fatalf("the first frame paints the match at %v px of a %d px view (painted scroll %d, stored %v)", x, pl.clipWidth, pl.scrollX, pl.scroll.scrollX)
	}
}

func findRevealPainted(t *testing.T, p *pane, block, offset int) bool {
	t.Helper()
	for _, pl := range p.placed {
		if !placedHoldsByte(pl, block, offset) {
			continue
		}
		checkRevealCaret(t, pl, offset)
		return true
	}
	return false
}

func TestFindRevealPaintsTheMatchOnTheFirstFrame(t *testing.T) {
	filler := strings.Repeat("A paragraph before the target.\n\n", 60)
	tail := "\n" + strings.Repeat("A paragraph after the target.\n\n", 60)
	for _, tc := range []struct{ name, source string }{
		{"table", filler + table(24, named("H"), named("r")) + tail},
		{"code", filler + "```text\nshort\n" + strings.Repeat("wide ", 60) + "r20\n```\n" + tail},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withTranscript(t, assistantTurn(tc.source), func(t *testing.T, h *harness) {
				h.size = image.Pt(320, 400)
				h.settle()
				p := h.tr.panes[h.key]
				h.wheelTranscript(p, -(1 << 20))
				doc := p.order[0].doc
				block, offset := findTargetBlock(doc, "r20")
				checkTargetNotPainted(t, p, block)
				p.reveal(findRevealSelection(t, doc, block, offset))
				h.frame()
				if !findRevealPainted(t, p, block, offset) {
					t.Fatal("the first frame does not paint the matched row")
				}
			})
		})
	}
}

func (h *harness) tapTableBar(pl placed) {
	track := h.metric.Dp(unit.Dp(hBarTrackHeight))
	at := f32.Pt(float32(pl.text.X+pl.tableView()-20), float32(pl.y+pl.text.Y+pl.layout.Size().Y+track/2))
	h.router.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Touch, PointerID: 7, Position: at})
	h.frame()
	h.router.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Touch, PointerID: 7, Position: at})
	h.frame()
	h.frame()
}

func TestWideTableScrollsFromItsScrollbar(t *testing.T) {
	withTranscript(t, assistantTurn(table(12, named("H"), named("r"))), func(t *testing.T, h *harness) {
		h.size = image.Pt(320, 400)
		h.settle()
		p := h.tr.panes[h.key]
		rows := tableRows(p)
		h.tapTableBar(rows[len(rows)-1])
		if at := tableRows(p)[0].scrollX; at <= 0 {
			t.Fatalf("a touch on the scrollbar track left the table at %d px", at)
		}
	})
}

func TestFoldedQuotedTableKeepsItsScrollbar(t *testing.T) {
	withTranscript(t, assistantTurn(quoted(table(12, named("H"), named("r")))), func(t *testing.T, h *harness) {
		h.size = image.Pt(320, 400)
		h.settle()
		h.click("Collapse quotation")
		h.settle()
		p := h.tr.panes[h.key]
		rows := tableRows(p)
		if len(rows) != 1 || rows[0].ref.Hidden == 0 {
			t.Fatalf("folding the quotation shows %d table rows", len(rows))
		}
		h.tapTableBar(rows[0])
		if at := tableRows(p)[0].scrollX; at <= 0 {
			t.Fatalf("the folded table has no scrollbar to move it from %d px", at)
		}
	})
}

func TestScrolledTableOpensTheLinkUnderThePointer(t *testing.T) {
	const address = "https://example.org/far"
	var opened []string
	deps := Deps{OpenLink: func(target string) error { opened = append(opened, target); return nil }}
	source := table(12, named("H"), func(column int) string {
		if column == 9 {
			return "[go](" + address + ")"
		}
		return named("r")(column)
	})
	withTranscriptDeps(t, "", deps, assistantTurn(source), func(t *testing.T, h *harness) {
		h.size = image.Pt(320, 400)
		h.ax = accesstest.New()
		h.settle()
		p := h.tr.panes[h.key]
		rows := tableRows(p)
		h.wheelTable(p, float32(rows[0].layout.TableCellBounds(9).Min.X-40), 0)
		body := tableRows(p)[1]
		cell := body.layout.TableCellBounds(9).Sub(image.Pt(body.scrollX, 0)).Add(body.text).Add(image.Pt(0, body.y))
		if body.scrollX <= 0 {
			t.Fatal("the table did not scroll")
		}
		link := h.ax.Find(t, "go", platform.RoleLink).Bounds
		if link.Empty() || !link.In(cell) {
			t.Fatalf("the accessible link %v is not inside its painted cell %v", link, cell)
		}
		start := strings.Index(body.layout.Text, "go")
		var want image.Rectangle
		for _, r := range body.layout.Highlight(document.Span{Start: start, End: start + 2}) {
			want = want.Union(image.Rect(int(r.X0+body.layout.Inset), int(r.Y0), int(r.X1+body.layout.Inset+0.999), int(r.Y1+0.999)))
		}
		want = want.Sub(image.Pt(body.scrollX, 0)).Add(body.text).Add(image.Pt(0, body.y))
		if link != want {
			t.Fatalf("the accessible link is %v, want its painted bounds %v inside cell %v", link, want, cell)
		}
		at, _ := body.layout.Caret(strings.Index(body.layout.Text, "go")+1, document.After)
		h.tap(f32.Pt(float32(body.text.X-body.scrollX)+at.X, float32(body.y+body.text.Y)+body.layout.Height/2))
		h.frame()
		h.wait()
		if len(opened) != 1 || opened[0] != address {
			t.Fatalf("a click on the visible link opened %q, want %q", opened, address)
		}
	})
}

func TestScrolledTableKeepsAccessibleTextLinesInPlace(t *testing.T) {
	withTranscript(t, assistantTurn(wideTable(12)), func(t *testing.T, h *harness) {
		h.size = image.Pt(320, 400)
		h.ax = accesstest.New()
		h.settle()
		p := h.tr.panes[h.key]
		h.wheelTable(p, 1, 0)
		h.wheelTable(p, -(1 << 20), 0)
		before := h.ax.Find(t, "H3", platform.RoleColumnHeader)
		if before.Bounds.Empty() || len(before.Lines) == 0 {
			t.Fatalf("the cell %v exposes %d lines", before.Bounds, len(before.Lines))
		}
		h.wheelTable(p, 30, 0)
		after := h.ax.Find(t, "H3", platform.RoleColumnHeader)
		if got, want := after.Bounds, before.Bounds.Sub(image.Pt(30, 0)); got != want {
			t.Fatalf("after a 30 px scroll the cell is at %v, want %v", got, want)
		}
		for i := range before.Lines {
			line := &before.Lines[i]
			line.Bounds = line.Bounds.Sub(image.Pt(30, 0))
			for j := range line.Clusters {
				line.Clusters[j].Left -= 30
				line.Clusters[j].Right -= 30
			}
		}
		if !reflect.DeepEqual(after.Lines, before.Lines) {
			t.Fatalf("after a 30 px scroll the cell lines are %+v, want %+v", after.Lines, before.Lines)
		}
	})
}

func TestScreenReaderScrollReachesAnOffScreenCellAndLink(t *testing.T) {
	const address = "https://example.org/first"
	var opened []string
	deps := Deps{OpenLink: func(target string) error { opened = append(opened, target); return nil }}
	source := table(12, func(column int) string {
		if column == 0 {
			return "[go](" + address + ")"
		}
		return named("H")(column)
	}, named("r"))
	withTranscriptDeps(t, "", deps, assistantTurn(source), func(t *testing.T, h *harness) {
		h.size = image.Pt(320, 400)
		h.ax = accesstest.New()
		h.settle()
		p := h.tr.panes[h.key]
		reach := func(name string, role platform.Role) image.Rectangle {
			t.Helper()
			n := h.ax.Find(t, name, role)
			if !n.Bounds.Empty() {
				t.Fatalf("%q starts on screen at %v", name, n.Bounds)
			}
			h.ax.Request(t, n, platform.ActionScrollIntoView)
			h.frame()
			h.frame()
			got := h.ax.Find(t, name, role).Bounds
			if got.Empty() {
				t.Fatalf("scrolling to %q left it off screen at table scroll %d", name, tableRows(p)[0].scrollX)
			}
			return got
		}
		cell := reach("H11", platform.RoleColumnHeader)
		if bounds := tableRows(p)[0].layout.TableCellBounds(11); cell.Dx() != bounds.Dx() {
			t.Fatalf("scrolling to H11 shows %d px of its %d px cell", cell.Dx(), bounds.Dx())
		}
		link := reach("go", platform.RoleLink)
		h.tap(f32.Pt(float32(link.Min.X+link.Max.X)/2, float32(link.Min.Y+link.Max.Y)/2))
		h.frame()
		h.wait()
		if len(opened) != 1 || opened[0] != address {
			t.Fatalf("a click on the reached link opened %q, want %q", opened, address)
		}
	})
}
