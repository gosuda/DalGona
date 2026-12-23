//go:build gui

package transcript

import (
	"cmp"
	"fmt"
	"image"
	"slices"
	"strconv"
	"strings"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

type tableView struct {
	width int
	scale float32
}

var tableViews = []tableView{{320, 1}, {320, 2}, {900, 1}, {900, 2}, {1280, 1}, {1280, 2}}

var tableLabels = []string{"H", "r", "s"}

type tableCell struct {
	row    int
	column int
}

func cellValues(label string, columns int) []string {
	cells := make([]string, columns)
	for column := range cells {
		cells[column] = label + strconv.Itoa(column)
	}
	return cells
}

func wideTable(columns int) string {
	var b strings.Builder
	for _, label := range tableLabels {
		for column := range columns {
			b.WriteString("| " + label + strconv.Itoa(column) + " ")
		}
		b.WriteString("|\n")
		if label == "H" {
			for range columns {
				b.WriteString("| --- ")
			}
			b.WriteString("|\n")
		}
	}
	return b.String()
}

func scrollableTable(table string) string {
	return strings.Repeat("An introduction paragraph.\n\n", 3) + table + "\n" + strings.Repeat("Later paragraph keeps the transcript scrollable.\n\n", 40)
}

func tableRows(p *pane) []placed {
	var rows []placed
	for _, pl := range p.placed {
		if pl.layout != nil && pl.layout.TableColumns() != nil {
			rows = append(rows, pl)
		}
	}
	return rows
}

func (pl placed) tableView() int {
	return cmp.Or(pl.clipWidth, pl.layout.Size().X)
}

func (pl placed) meets(column int) bool {
	bounds := pl.layout.TableCellBounds(column)
	return float32(bounds.Max.X-pl.scrollX) > pl.layout.Inset && float32(bounds.Min.X-pl.scrollX) < float32(pl.tableView())
}

func (pl placed) shows(column int) bool {
	bounds := pl.layout.TableCellBounds(column)
	return float32(bounds.Min.X-pl.scrollX) >= pl.layout.Inset && bounds.Max.X-pl.scrollX <= pl.tableView()
}

func (h *harness) wheelTranscript(p *pane, dy float32) {
	h.router.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: f32.Pt(160, 300), Scroll: f32.Pt(0, dy)})
	h.frame()
}

func (h *harness) wheelTable(p *pane, dx float32, mods key.Modifiers) bool {
	h.t.Helper()
	rows := tableRows(p)
	if len(rows) == 0 {
		h.t.Fatal("no table row is on screen")
	}
	last := rows[len(rows)-1]
	at := f32.Pt(float32(last.text.X+8), float32(last.y+last.text.Y)+last.layout.Height/2)
	before := last.scrollX
	h.router.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: at, Scroll: f32.Pt(dx, 0), Modifiers: mods})
	h.frame()
	return tableRows(p)[len(rows)-1].scrollX != before
}

func tableStep(p *pane) float32 {
	cols := tableRows(p)[0].layout.TableColumns()
	widest := float32(0)
	for column := range cols[1:] {
		widest = max(widest, cols[column+1]-cols[column])
	}
	return float32(tableRows(p)[0].clipWidth) - tableRows(p)[0].layout.Inset - widest - 1
}

func viewName(view tableView) string {
	return fmt.Sprintf("%d px at text scale %g", view.width, view.scale)
}

func walkTableFrames(t *testing.T, h *harness, visit func(p *pane, view tableView)) {
	t.Helper()
	walkTableViews(t, h, tableViews, visit)
}

func walkTableViews(t *testing.T, h *harness, views []tableView, visit func(p *pane, view tableView)) {
	t.Helper()
	for _, view := range views {
		h.size, h.metric = image.Pt(view.width, 400), unit.Metric{PxPerDp: 1, PxPerSp: view.scale}
		h.settle()
		p := h.tr.panes[h.key]
		h.wheelTable(p, -(1 << 20), 0)
		for {
			visit(p, view)
			if !h.wheelTable(p, tableStep(p), 0) {
				break
			}
		}
	}
}

func showTableTop(h *harness) (*pane, []placed) {
	h.t.Helper()
	h.settle()
	p := h.tr.panes[h.key]
	h.wheelTranscript(p, -(1 << 20))
	h.wheelTranscript(p, 40)
	return p, tableRows(p)
}

func (h *harness) exerciseTableWheels(p *pane, scroll *hscroll, offset float64, limit float32) {
	for _, step := range []struct {
		name string
		dx   float32
		mods key.Modifiers
		want float32
	}{
		{"wheel right", 120, 0, 120},
		{"Shift wheel down", 90, key.ModShift, 210},
		{"Shift wheel up", -40, key.ModShift, 170},
		{"wheel right past the end", 1 << 20, 0, limit},
		{"wheel left past the start", -(1 << 20), 0, 0},
		{"wheel right again", 120, 0, 120},
	} {
		h.wheelTable(p, step.dx, step.mods)
		if p.vp.Offset() != offset {
			h.t.Errorf("%s moved the transcript from offset %v to %v", step.name, offset, p.vp.Offset())
		}
		if scroll.scrollX != step.want {
			h.t.Errorf("%s left the table at %v px, want %v px", step.name, scroll.scrollX, step.want)
		}
	}
}

func TestWideTableScrollsWithoutMovingTheTranscript(t *testing.T) {
	withTranscript(t, assistantTurn(scrollableTable(wideTable(60))), func(t *testing.T, h *harness) {
		h.size = image.Pt(320, 400)
		p, rows := showTableTop(h)
		if len(rows) != 3 || rows[0].scroll == nil {
			t.Fatalf("the wide table shows %d rows with scroll %+v, want 3 rows and a horizontal scroll", len(rows), rows[0].scroll)
		}
		scroll, offset := rows[0].scroll, p.vp.Offset()
		probe := f32.Pt(float32(rows[0].text.X+20), float32(rows[0].y+rows[0].text.Y)+rows[0].layout.Height/2)
		before, ok := p.hit(probe)
		if !ok || offset <= 0 {
			t.Fatalf("hit %v at transcript offset %v, want a hit inside a scrolled transcript", ok, offset)
		}
		h.exerciseTableWheels(p, scroll, offset, scroll.maxWidth-float32(rows[0].clipWidth))
		after, ok := p.hit(probe)
		if !ok || after.Offset <= before.Offset {
			t.Fatalf("the hit at one point moved from %d to %d after 120 px of scroll, want a later cell", before.Offset, after.Offset)
		}
	})
}

func TestWideTableRevealsTheCaretCellWithTheKeyboard(t *testing.T) {
	withTranscript(t, assistantTurn(wideTable(12)), func(t *testing.T, h *harness) {
		h.size = image.Pt(320, 400)
		h.settle()
		header := tableRows(h.tr.panes[h.key])[0]
		first := header.layout.TableCellBounds(0)
		h.tap(f32.Pt(float32(header.text.X+first.Min.X+2), float32(header.y+header.text.Y)+header.layout.Height/2))
		for range 3 * 12 {
			h.keyPress(key.NameRightArrow, 0)
			if _, inside := caretInRow(h, header); !inside {
				break
			}
		}
		h.keyPress(key.NameEnd, key.ModShift)
		if _, inside := caretInRow(h, header); !inside {
			t.Fatalf("Shift+End leaves the header row with the selection %+v", h.tr.panes[h.key].sel.Selection)
		}
		if last := tableRows(h.tr.panes[h.key])[0]; last.scrollX <= 0 || !last.shows(11) {
			t.Fatalf("Shift+End shows the strip [%d, %d), want column 11 on screen", last.scrollX, last.scrollX+last.tableView())
		}
		h.keyPress(key.NameHome, key.ModShift)
		if _, inside := caretInRow(h, header); !inside || tableRows(h.tr.panes[h.key])[0].scrollX != 0 {
			t.Fatalf("Shift+Home leaves the table at %v px, want the first column on screen", tableRows(h.tr.panes[h.key])[0].scrollX)
		}
	})
}

func caretInRow(h *harness, row placed) (float32, bool) {
	p := h.tr.panes[h.key]
	s, ok := p.resolve(p.sel.Selection.Focus)
	if !ok || s.block != row.block || s.text > row.layout.Row.End {
		return 0, false
	}
	for _, pl := range tableRows(p) {
		if pl.block != row.block || pl.ref.Row != row.ref.Row {
			continue
		}
		at, _ := pl.layout.Caret(s.text, p.sel.Selection.Focus.Affinity)
		if at.X < float32(pl.scrollX) || at.X >= float32(pl.scrollX+pl.tableView()) {
			h.t.Fatalf("the caret at %v px is outside the shown strip [%d, %d) of row %d", at.X, pl.scrollX, pl.scrollX+pl.tableView(), row.ref.Row)
		}
		return at.X, true
	}
	return 0, false
}

func (h *harness) checkAccessibleWideTable(p *pane, want []string, dx float32) {
	h.wheelTable(p, dx, 0)
	s := h.ax.Tree.Snapshot()
	first := h.ax.Find(h.t, "H0", platform.RoleColumnHeader)
	last := h.ax.Find(h.t, "H59", platform.RoleColumnHeader)
	if values := accessibleCells(h.t, p, s, first.Parent); !slices.Equal(values, want) {
		h.t.Fatalf("after a %v px wheel the table holds %d cells starting %q, want %d cells in order", dx, len(values), values[:min(4, len(values))], len(want))
	}
	if first.Bounds.Empty() != (dx != 0) || last.Bounds.Empty() != (dx == 0) {
		h.t.Fatalf("after a %v px wheel the first cell %v and the last cell %v are placed, want exactly one end on screen", dx, first.Bounds, last.Bounds)
	}
	text, err := h.ax.Tree.QueryTextRange(s, nativeRange(first, 0, last, len(last.Value)))
	if err != nil || text != strings.Join(cellValues("H", 60), "\t") {
		h.t.Fatalf("the header range reads %q, %v; want every cell in order", text, err)
	}
}

func TestWideTableKeepsEveryCellAccessibleInOrder(t *testing.T) {
	withTranscript(t, assistantTurn(wideTable(60)), func(t *testing.T, h *harness) {
		h.size = image.Pt(320, 400)
		h.ax = accesstest.New()
		h.settle()
		p := h.tr.panes[h.key]
		var want []string
		for _, label := range tableLabels {
			want = append(want, cellValues(label, 60)...)
		}
		for _, dx := range []float32{0, 1 << 20} {
			h.checkAccessibleWideTable(p, want, dx)
		}
	})
}

func accessibleCells(t *testing.T, p *pane, s *platform.SemanticSnapshot, firstRow platform.NodeID) []string {
	t.Helper()
	row, _ := s.Node(firstRow)
	table, _ := s.Node(row.Parent)
	rows := tableRows(p)
	var values []string
	for i, rowID := range s.Children(table.ID) {
		for _, cellID := range s.Children(rowID) {
			cell, _ := s.Node(cellID)
			values = append(values, cell.Value)
			if bounds := cell.Bounds; !bounds.Empty() && (bounds.Min.X < rows[i].text.X || bounds.Max.X > rows[i].text.X+rows[i].tableView()) {
				t.Errorf("cell %q at %v leaves the shown strip of row %d", cell.Value, bounds, i)
			}
		}
	}
	return values
}

func TestWideTableCopiesEveryCell(t *testing.T) {
	const columns = 200
	withTranscript(t, assistantTurn(wideTable(columns)), func(t *testing.T, h *harness) {
		h.size = image.Pt(320, 400)
		h.settle()
		first := tableRows(h.tr.panes[h.key])[0]
		h.tap(f32.Pt(float32(first.text.X+16), float32(first.y+first.text.Y)+first.layout.Height/2))
		h.keyPress("A", key.ModShortcut)
		var want []string
		for _, label := range tableLabels {
			want = append(want, strings.Join(cellValues(label, columns), "\t"))
		}
		if got := copiedTranscript(t, h); got != strings.Join(want, "\n") {
			t.Fatalf("copying the whole table gives %d bytes starting %q, want all %d cells of %d rows", len(got), got[:min(60, len(got))], columns, len(tableLabels))
		}
	})
}

func TestFittingTableDoesNotScroll(t *testing.T) {
	source := scrollableTable("| Name | Qty |\n| :--- | ---: |\n| Raspberry | 2 |")
	withTranscript(t, assistantTurn(source), func(t *testing.T, h *harness) {
		h.size = image.Pt(320, 400)
		p, rows := showTableTop(h)
		if len(rows) != 3 {
			t.Fatalf("%d table rows are on screen, want 3", len(rows))
		}
		for _, pl := range rows {
			if pl.scroll != nil || pl.clipWidth != 0 {
				t.Fatalf("a table that fits got scroll %+v and a %d px window", pl.scroll, pl.clipWidth)
			}
		}
		offset := p.vp.Offset()
		at := f32.Pt(float32(rows[0].text.X+16), float32(rows[0].y+rows[0].text.Y)+rows[0].layout.Height/2)
		h.router.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: at, Scroll: f32.Pt(0, 60), Modifiers: key.ModShift})
		h.frame()
		if p.vp.Offset() == offset {
			t.Fatalf("Shift wheel over a table that fits no longer scrolls the transcript from offset %v", offset)
		}
	})
}
