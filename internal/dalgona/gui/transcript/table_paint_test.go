//go:build gui

package transcript

import (
	"image"
	"image/color"
	"slices"
	"strconv"
	"strings"
	"testing"

	"gioui.org/gpu/headless"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/record"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestWideTableFramePaintsOnlyVisibleCells(t *testing.T) {
	for _, columns := range []int{2, 12, 60, 200} {
		t.Run(strconv.Itoa(columns), func(t *testing.T) {
			withTranscript(t, assistantTurn(wideTable(columns)), func(t *testing.T, h *harness) {
				walkTableFrames(t, h, func(p *pane, view tableView) {
					for _, pl := range tableRows(p) {
						checkPaintedCells(t, h, pl, view)
					}
				})
			})
		})
	}
}

func checkPaintedCells(t *testing.T, h *harness, pl placed, view tableView) {
	t.Helper()
	cols := pl.layout.TableColumns()
	shown := 0
	for column := range cols[1:] {
		if pl.meets(column) {
			shown++
		}
	}
	most := min(len(cols)-1, (pl.tableView()-4)/h.metric.Dp(unit.Dp(theme.TableMinColWidth))+2)
	if shown > most || pl.layout.PaintedCells() != shown {
		t.Errorf("row %d at %v and scroll %d paints %d cells for %d shown, want exactly the shown cells and at most %d", pl.ref.Row, viewName(view), pl.scrollX, pl.layout.PaintedCells(), shown, most)
	}
}

type frameShots struct {
	window *headless.Window
	size   image.Point
}

func newFrameShots(t *testing.T, width int) *frameShots {
	t.Helper()
	record.ConfigureHeadlessEnv()
	w, err := headless.NewWindow(width, 400)
	if err != nil {
		t.Fatalf("headless window: %v", err)
	}
	return &frameShots{window: w, size: image.Pt(width, 400)}
}

func (s *frameShots) release() { s.window.Release() }

func (s *frameShots) draw(t *testing.T, ops *op.Ops, img *image.RGBA) {
	t.Helper()
	if err := s.window.Frame(ops); err != nil {
		t.Fatalf("headless frame: %v", err)
	}
	if err := s.window.Screenshot(img); err != nil {
		t.Fatalf("headless screenshot: %v", err)
	}
}

type tableReference struct {
	rows   []*document.RowLayout
	tops   []int
	chunks []*image.RGBA
	step   int
}

func (s *frameShots) reference(t *testing.T, h *harness, b document.Block, width int) *tableReference {
	t.Helper()
	typo := typography()
	gtx := layout.Context{Ops: new(op.Ops), Now: h.now, Metric: h.metric, Source: h.router.Source()}
	gtx.Constraints = layout.Constraints{Max: image.Pt(width, infinite)}
	typo.TableColumns = document.MeasureTableColumns(gtx, h.shaper, b, typo)
	ref := &tableReference{}
	for range b.Rows {
		ref.rows = append(ref.rows, document.ShapeRow(gtx, h.shaper, b, len(ref.rows), typo))
	}
	cols := ref.rows[0].TableColumns()
	widest, total := float32(0), 0
	for column := range cols[1:] {
		widest = max(widest, cols[column+1]-cols[column])
	}
	for _, rl := range ref.rows {
		ref.tops = append(ref.tops, total)
		total += rl.Size().Y
	}
	ref.step = max(s.size.X-int(widest)-1, 1)
	ref.chunks = s.paintChunks(t, h, ref, total)
	return ref
}

func (s *frameShots) paintChunks(t *testing.T, h *harness, ref *tableReference, height int) []*image.RGBA {
	t.Helper()
	pal := documentPalette(h.theme.Palette(), h.theme.Palette().Text)
	gtx := layout.Context{Ops: new(op.Ops), Now: h.now, Metric: h.metric, Source: h.router.Source()}
	cols := ref.rows[0].TableColumns()
	var chunks []*image.RGBA
	for left := 0; left < int(cols[len(cols)-1]); left += ref.step {
		gtx.Ops = new(op.Ops)
		chrome.FillRect(gtx, h.theme.Palette().Canvas, image.Rect(0, 0, s.size.X, height))
		chunk := op.Offset(image.Pt(-left, 0)).Push(gtx.Ops)
		for i, rl := range ref.rows {
			row := op.Offset(image.Pt(0, ref.tops[i])).Push(gtx.Ops)
			rl.Paint(gtx, h.shaper, pal, document.Span{})
			row.Pop()
		}
		chunk.Pop()
		shot := image.NewRGBA(image.Rectangle{Max: s.size})
		s.draw(t, gtx.Ops, shot)
		chunks = append(chunks, shot.SubImage(image.Rect(0, 0, s.size.X, height)).(*image.RGBA))
	}
	return chunks
}

type cellRegion struct {
	frame, ref *image.RGBA
	at, refAt  image.Point
	size       image.Point
}

func luma(c color.RGBA) int {
	return (int(c.R)*299 + int(c.G)*587 + int(c.B)*114) / 1000
}

func (r cellRegion) difference(shift int) int {
	diff := 0
	for y := range r.size.Y {
		for x := range r.size.X {
			if x+shift < 0 || x+shift >= r.size.X {
				continue
			}
			a := luma(r.frame.RGBAAt(r.at.X+x, r.at.Y+y))
			b := luma(r.ref.RGBAAt(r.refAt.X+x+shift, r.refAt.Y+y))
			diff += max(a-b, b-a)
		}
	}
	return diff
}

func (r cellRegion) ink() int {
	base := 255
	for y := range r.size.Y {
		for x := range r.size.X {
			base = min(base, luma(r.ref.RGBAAt(r.refAt.X+x, r.refAt.Y+y)))
		}
	}
	ink := 0
	for y := range r.size.Y {
		for x := range r.size.X {
			ink += luma(r.ref.RGBAAt(r.refAt.X+x, r.refAt.Y+y)) - base
		}
	}
	return ink
}

func (r cellRegion) text() (ink, diff int) {
	return r.ink(), min(r.difference(-1), r.difference(0), r.difference(1))
}

type tablePaintCheck struct {
	t          *testing.T
	h          *harness
	shots      *frameShots
	pixels     *image.RGBA
	references map[tableView]*tableReference
	seen       map[tableCell]bool
	ops        *op.Ops
	columns    int
}

type paintSite struct {
	row    placed
	column int
	view   tableView
}

func TestWideTableCellsPaintWhenScrolledIntoView(t *testing.T) {
	for _, columns := range []int{2, 12, 60, 200} {
		t.Run(strconv.Itoa(columns), func(t *testing.T) {
			withTranscript(t, assistantTurn(wideTable(columns)), func(t *testing.T, h *harness) {
				check := newTablePaintCheck(t, h, columns)
				defer check.shots.release()
				walkTableFrames(t, h, check.frame)
				if missing := check.missing(); len(missing) != 0 {
					t.Fatalf("%d of %d cells never came fully into view, for example %+v", len(missing), len(tableLabels)*columns, missing[:min(4, len(missing))])
				}
			})
		})
	}
}

func TestNestedWideTableCellsPaintWhenScrolledIntoView(t *testing.T) {
	source := "Kinds:\n\n- Fruit\n  " + strings.ReplaceAll(strings.TrimSpace(wideTable(60)), "\n", "\n  ") + "\n\nOutro.\n"
	withTranscript(t, assistantTurn(source), func(t *testing.T, h *harness) {
		check := newTablePaintCheck(t, h, 60)
		defer check.shots.release()
		walkTableViews(t, h, []tableView{{320, 1}, {1280, 2}}, func(p *pane, view tableView) {
			for _, pl := range tableRows(p) {
				if pl.layout.Inset <= 0 {
					t.Fatalf("the fixture table is not inside a list item: inset %v", pl.layout.Inset)
				}
				checkPaintedCells(t, h, pl, view)
			}
			check.frame(p, view)
		})
		if missing := check.missing(); len(missing) != 0 {
			t.Fatalf("%d of %d cells never came fully into view, for example %+v", len(missing), len(tableLabels)*60, missing[:min(4, len(missing))])
		}
	})
}

func newTablePaintCheck(t *testing.T, h *harness, columns int) *tablePaintCheck {
	check := &tablePaintCheck{t: t, h: h, shots: newFrameShots(t, 1280), references: map[tableView]*tableReference{}, seen: map[tableCell]bool{}, columns: columns}
	check.pixels = image.NewRGBA(image.Rectangle{Max: check.shots.size})
	h.after = func(gtx layout.Context) { check.ops = gtx.Ops }
	return check
}

func (c *tablePaintCheck) frame(p *pane, view tableView) {
	rows := tableRows(p)
	ref := c.references[view]
	if ref == nil {
		ref = c.shots.reference(c.t, c.h, rows[0].row.doc.Block(rows[0].block), rows[0].tableView())
		c.references[view] = ref
	}
	c.shots.draw(c.t, c.ops, c.pixels)
	for _, pl := range rows {
		if !slices.Equal(pl.layout.TableColumns(), ref.rows[pl.ref.Row].TableColumns()) {
			c.t.Fatalf("the columns at %v differ from the same table without a scroll", viewName(view))
		}
		for column := range c.columns {
			if pl.shows(column) {
				c.checkCell(paintSite{row: pl, column: column, view: view}, ref)
				c.seen[tableCell{row: pl.ref.Row, column: column}] = true
			}
		}
	}
}

func (c *tablePaintCheck) checkCell(site paintSite, ref *tableReference) {
	bounds := site.row.layout.TableCellBounds(site.column)
	region := cellRegion{
		frame: c.pixels, ref: ref.chunks[bounds.Min.X/ref.step],
		at:    image.Pt(site.row.text.X+bounds.Min.X-site.row.scrollX, site.row.y+site.row.text.Y+bounds.Min.Y),
		refAt: image.Pt(bounds.Min.X%ref.step, ref.tops[site.row.ref.Row]+bounds.Min.Y),
		size:  bounds.Size(),
	}
	ink, diff := region.text()
	if ink <= 0 || 20*diff > ink+255 {
		c.t.Errorf("row %d column %d at %v and scroll %d does not paint its text: %d ink against a %d pixel difference", site.row.ref.Row, site.column, viewName(site.view), site.row.scrollX, ink, diff)
	}
}

func (c *tablePaintCheck) missing() []tableCell {
	var missing []tableCell
	for row := range len(tableLabels) {
		for column := range c.columns {
			if !c.seen[tableCell{row: row, column: column}] {
				missing = append(missing, tableCell{row: row, column: column})
			}
		}
	}
	return missing
}
