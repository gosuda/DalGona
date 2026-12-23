//go:build gui

package document

import (
	"image"
	"image/color"
	"strconv"
	"strings"
	"testing"

	"gioui.org/gpu/headless"
	"gioui.org/io/system"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/text"

	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/record"
)

var (
	chalk = color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
	soot  = color.NRGBA{A: 0xff}
)

func tableSource(columns int, cell func(row, column int) string) string {
	var b strings.Builder
	for row := range 3 {
		for column := range columns {
			b.WriteString("| " + cell(row, column) + " ")
		}
		b.WriteString("|\n")
		if row == 0 {
			for range columns {
				b.WriteString("| --- ")
			}
			b.WriteString("|\n")
		}
	}
	return b.String()
}

func shortCell(row, column int) string {
	at := row % 26
	return "abcdefghijklmnopqrstuvwxyz"[at:at+1] + strconv.Itoa(column%10)
}

func TestTableKeepsMinimumColumnsWhenTheyDoNotFit(t *testing.T) {
	shaper := testShaper()
	for _, columns := range []int{12, 60, 200} {
		t.Run(strconv.Itoa(columns), func(t *testing.T) { checkMinimumColumns(t, shaper, columns) })
	}
}

func checkMinimumColumns(t *testing.T, shaper *text.Shaper, columns int) {
	t.Helper()
	gtx := testContext(320, system.LTR)
	b := markdown(t, "wide", tableSource(columns, shortCell)).Block(0)
	minCol := float32(gtx.Dp(tableMinColWidth))
	cols := MeasureTableColumns(gtx, shaper, b, testTypography())
	if len(cols) != columns+1 {
		t.Fatalf("got %d column edges, want %d", len(cols), columns+1)
	}
	assertMinimumColumnEdges(t, cols, columns, minCol)
	r := ShapeRow(gtx, shaper, b, 1, testTypography())
	assertVisibleTableColumns(t, r, columns)
	if got := r.Size().X; got <= 320 {
		t.Errorf("a %d column table is %d px wide in a 320 px block, want a table wider than the block", columns, got)
	}
}

func assertMinimumColumnEdges(t *testing.T, cols []float32, columns int, minCol float32) {
	t.Helper()
	for column := range columns {
		if edge := float32(column) * minCol; cols[column] != edge {
			t.Errorf("column %d starts at %v px in a 320 px block, want %v px so that every column keeps its %v px minimum", column, cols[column], edge, minCol)
			break
		}
	}
}

func assertVisibleTableColumns(t *testing.T, r *RowLayout, columns int) {
	t.Helper()
	for column := range columns {
		if bounds := r.TableCellBounds(column); bounds.Empty() {
			t.Errorf("column %d clips to %v and paints nothing", column, bounds)
			break
		}
	}
}

func TestTableKeepsMeasuredColumnsWhenTheyDoNotFit(t *testing.T) {
	shaper := testShaper()
	gtx := testContext(160, system.LTR)
	cells := [...]string{"Raspberry", "2", "Fig", "Elm"}
	b := markdown(t, "wide", "| "+strings.Join(cells[:], " | ")+" |\n| --- | --- | --- | --- |\n| a1 | b1 | c1 | d1 |\n").Block(0)
	minCol := float32(gtx.Dp(tableMinColWidth))
	padX := float32(gtx.Dp(tableCellPadX))
	cols := MeasureTableColumns(gtx, shaper, b, testTypography())
	for column, cell := range cells {
		want := max(shapedWidth(shaper, cell)+2*padX, minCol)
		if got := cols[column+1] - cols[column]; got-want > 0.01 || want-got > 0.01 {
			t.Errorf("column %d holding %q is %v px wide in a 160 px block, want its measured %v px", column, cell, got, want)
		}
	}
}

func TestTableStaysInsideItsBlockWhenItsColumnsFit(t *testing.T) {
	shaper := testShaper()
	for _, tc := range []struct {
		width, columns int
		cell           func(row, column int) string
	}{
		{320, 2, shortCell},
		{320, 5, shortCell},
		{320, 2, func(row, column int) string { return strings.Repeat("word", 8) }},
		{900, 12, shortCell},
		{1280, 12, shortCell},
	} {
		t.Run(strconv.Itoa(tc.width)+"x"+strconv.Itoa(tc.columns), func(t *testing.T) {
			gtx := testContext(tc.width, system.LTR)
			b := markdown(t, "fits", tableSource(tc.columns, tc.cell)).Block(0)
			minCol := float32(gtx.Dp(tableMinColWidth))
			cols := MeasureTableColumns(gtx, shaper, b, testTypography())
			for column := range tc.columns {
				if width := cols[column+1] - cols[column]; width < minCol {
					t.Errorf("column %d is %v px wide, want at least the %v px minimum", column, width, minCol)
				}
			}
			if r := ShapeRow(gtx, shaper, b, 1, testTypography()); cols[len(cols)-1] > float32(tc.width) || r.Size().X > tc.width {
				t.Errorf("a fitting table makes its row %v px wide with its last edge at %v in a %d px block", r.Size(), cols[len(cols)-1], tc.width)
			}
		})
	}
}

func TestTablePaintsOnlyTheCellsInsideItsWindow(t *testing.T) {
	shaper := testShaper()
	gtx := testContext(320, system.LTR)
	b := markdown(t, "wide", tableSource(200, shortCell)).Block(0)
	r := ShapeRow(gtx, shaper, b, 1, testTypography())
	cols := r.TableColumns()
	const window = 272
	most := (window-1)/int(gtx.Dp(tableMinColWidth)) + 1
	for _, x := range []float32{0, 96.5, cols[100] - 1, cols[len(cols)-1] - window, cols[len(cols)-1]} {
		r.SetVisible(x, window)
		r.Paint(gtx, shaper, Palette{}, Span{})
		want := 0
		for column := range cols[1:] {
			if bounds := r.TableCellBounds(column); float32(bounds.Max.X) > x && float32(bounds.Min.X) < x+window {
				want++
			}
		}
		if want > most {
			t.Fatalf("window [%v, %v) shows %d cells, want at most %d", x, x+window, want, most)
		}
		if got := r.PaintedCells(); got != want {
			t.Errorf("window [%v, %v) paints %d cells, want the %d cells it shows", x, x+window, got, want)
		}
	}
}

func TestTableWindowPaintsWhatTheWholeTablePaints(t *testing.T) {
	record.ConfigureHeadlessEnv()
	shaper := testShaper()
	gtx := testContext(320, system.LTR)
	b := markdown(t, "wide", tableSource(12, shortCell)).Block(0)
	typo := testTypography()
	typo.TableColumns = MeasureTableColumns(gtx, shaper, b, typo)
	r := ShapeRow(gtx, shaper, b, 1, typo)
	pal := Palette{Text: chalk, Rule: chalk, TableHeader: soot, TableSurface: soot}
	size := r.Size()
	paint := tablePaint{gtx: gtx, shaper: shaper, row: r, pal: pal}
	whole := paint.image(t, image.Rect(0, 0, size.X, size.Y), 0)
	for _, at := range []int{0, 48, 121, 300, size.X - 200} {
		window := image.Rect(at, 0, at+200, size.Y)
		r.SetVisible(float32(at), window.Dx())
		part := paint.image(t, image.Rect(0, 0, window.Dx(), size.Y), at)
		if diff := differingPixels(part, whole, window); diff != 0 {
			t.Errorf("the window at %d px differs from the whole table in %d pixels", at, diff)
		}
	}
}

type tablePaint struct {
	gtx    layout.Context
	shaper *text.Shaper
	row    *RowLayout
	pal    Palette
}

func (p tablePaint) image(t *testing.T, bounds image.Rectangle, shift int) *image.RGBA {
	t.Helper()
	gtx := p.gtx
	gtx.Ops = new(op.Ops)
	area := clip.Rect(bounds).Push(gtx.Ops)
	offset := op.Offset(image.Pt(-shift, 0)).Push(gtx.Ops)
	p.row.Paint(gtx, p.shaper, p.pal, Span{})
	offset.Pop()
	area.Pop()
	w, err := headless.NewWindow(bounds.Dx(), bounds.Dy())
	if err != nil {
		t.Fatalf("headless window: %v", err)
	}
	defer w.Release()
	if err := w.Frame(gtx.Ops); err != nil {
		t.Fatalf("headless frame: %v", err)
	}
	img := image.NewRGBA(image.Rectangle{Max: bounds.Size()})
	if err := w.Screenshot(img); err != nil {
		t.Fatalf("headless screenshot: %v", err)
	}
	return img
}

func differingPixels(part, whole *image.RGBA, region image.Rectangle) int {
	const noise = 8
	diff := 0
	for y := range region.Dy() {
		for x := range region.Dx() {
			a, b := part.RGBAAt(x, y), whole.RGBAAt(region.Min.X+x, region.Min.Y+y)
			if noise < magnitude(int(a.R)-int(b.R)) || noise < magnitude(int(a.G)-int(b.G)) || noise < magnitude(int(a.B)-int(b.B)) {
				diff++
			}
		}
	}
	return diff
}

func magnitude(v int) int {
	return max(v, -v)
}

func TestTableHighlightStaysInsideItsClippedColumn(t *testing.T) {
	gtx := testContext(320, system.LTR)
	long := strings.Repeat("W", 80)
	b := markdown(t, "clip", "| "+long+" | "+long+" |\n| --- | --- |\n").Block(0)
	r := ShapeRow(gtx, testShaper(), b, 0, testTypography())
	for column := range 2 {
		start := column * (len(long) + 1)
		bounds := r.TableCellBounds(column)
		rects := r.Highlight(Span{Start: start, End: start + len(long)})
		if len(rects) == 0 {
			t.Fatalf("column %d has no highlight", column)
		}
		for _, rect := range rects {
			if rect.X0+r.Inset < float32(bounds.Min.X) || rect.X1+r.Inset > float32(bounds.Max.X) {
				t.Errorf("column %d highlights %+v outside its cell %v", column, rect, bounds)
			}
		}
	}
}

func TestTableObjectsCoverOnlyTheShownCells(t *testing.T) {
	gtx := testContext(320, system.LTR)
	typo := testTypography()
	typo.Inline = func(Block, Run) (InlineBox, bool) { return InlineBox{Width: 20, Ascent: 9, Descent: 3}, true }
	b := markdown(t, "math", tableSource(40, func(int, int) string { return "$x$" })).Block(0)
	r := ShapeRow(gtx, testShaper(), b, 1, typo)
	if n := len(r.Objects()); n != 40 {
		t.Fatalf("an unscrolled row places %d formulas, want 40", n)
	}
	last := r.TableCellBounds(39)
	for _, at := range []int{0, last.Max.X - 320} {
		r.SetVisible(float32(at), 320)
		placed := r.Objects()
		if len(placed) == 0 || len(placed) > 10 {
			t.Fatalf("the strip at %d places %d formulas", at, len(placed))
		}
		for _, p := range placed {
			if p.Rect.X1 <= float32(at) || p.Rect.X0 >= float32(at+320) {
				t.Errorf("the strip at %d places a formula at %+v", at, p.Rect)
			}
		}
	}
}

func TestLiteralTabInATableCellHasWidth(t *testing.T) {
	gtx := testContext(320, system.LTR)
	shaper := testShaper()
	word := strings.Repeat("W", 12)
	plain := markdown(t, "plain", "| "+word+"ab |\n| --- |\n").Block(0)
	tabbed := markdown(t, "tab", "| "+word+"&#9;ab |\n| --- |\n").Block(0)
	at := strings.IndexByte(tabbed.Projection.Text, '\t')
	if at != len(word) {
		t.Fatalf("projected cell %q holds no literal tab", tabbed.Projection.Text)
	}
	r := ShapeRow(gtx, shaper, tabbed, 0, testTypography())
	before, _ := r.Caret(at, After)
	after, _ := r.Caret(at+1, After)
	if after.X <= before.X {
		t.Errorf("the tab spans [%v, %v), want a visible gap", before.X, after.X)
	}
	narrow := MeasureTableColumns(gtx, shaper, plain, testTypography())
	wide := MeasureTableColumns(gtx, shaper, tabbed, testTypography())
	if want := narrow[1] + after.X - before.X; wide[1] < want-1 {
		t.Errorf("the tabbed column is %v px, want at least %v px", wide[1], want)
	}
}
