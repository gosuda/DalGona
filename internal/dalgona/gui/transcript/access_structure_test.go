//go:build gui

package transcript

import (
	"image"
	"slices"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/figure"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

func TestAccessibilityTranscriptPublishesRichStructure(t *testing.T) {
	withTranscriptDeps(t, "", mathDeps(t), semanticTurn, func(t *testing.T, h *harness) {
		h.size.Y = 900
		h.ax = accesstest.New()
		installFigureOutcome(t, h)
		checkSemanticLists(t, h.ax)
		checkSemanticTable(t, h.ax)
		checkSemanticFigure(t, h)
		checkSemanticFormula(t, h.ax)
		checkSemanticImage(t, h.ax)
	})
}

func semanticTurn(d *daemon) []rpc.HistoryTurn {
	text := "1. Outer\n   - Inner\n2. Next\n\n| Name | Count |\n| --- | --- |\n| apples | 7 |\n\n" +
		"```d2\nSource -> Result\n```\n\n$$\\frac{x}{2}$$"
	img := map[string]any{"type": "image", "name": "map.png", "altText": "Map of the work area"}
	return []rpc.HistoryTurn{frozenTurn("u1", rpc.StatusCompleted,
		d.header("u", rpc.KindUser, map[string]any{"content": []any{img}}, fieldData{name: "text", data: "Reference image"}),
		d.header("a", rpc.KindAgent, nil, fieldData{name: "text", data: text}),
	)}
}

func installFigureOutcome(t *testing.T, h *harness) {
	t.Helper()
	sup, err := figure.NewSupervisor(figure.SupervisorConfig{Fonts: figureFonts()})
	if err != nil {
		t.Fatal(err)
	}
	sup.Close()
	h.tr.deps.Figures = figure.NewHub(sup, nil)
	h.frame()
	doc := h.tr.panes[h.key].rows[identity(h.key, "u1", "a")].doc
	for i := range doc.Len() {
		b := doc.Block(i)
		if b.Kind == document.KindFigure {
			s := h.tr.figureState(b)
			if s.key == "" {
				t.Fatal("the visible diagram did not establish its render request key")
			}
			s.err = nil
			s.png = image.NewRGBA(image.Rect(0, 0, 120, 90))
			s.accessible = "Work flow\nSource\nResult"
			if h.tr.figureResults == nil {
				h.tr.figureResults = make(map[string]figureReply)
			}
			h.tr.figureResults[s.key] = figureReply{img: s.png, width: 120, height: 90, accessible: s.accessible}
			delete(h.tr.figureFetches, s.key)
			h.frame()
			return
		}
	}
	t.Fatal("fixture did not parse a diagram")
}

func checkSemanticLists(t *testing.T, f *accesstest.Frame) {
	t.Helper()
	s := f.Tree.Snapshot()
	outer := f.Find(t, "Ordered list", platform.RoleList)
	children := s.Children(outer.ID)
	if len(children) != 2 || !listItemContains(s, children[0], "Outer") || !listItemContains(s, children[1], "Next") {
		t.Fatalf("ordered list children did not preserve the two items: %v", children)
	}
	inner := f.Find(t, "List", platform.RoleList)
	items := s.Children(inner.ID)
	if inner.Parent != children[0] || len(items) != 1 || !listItemContains(s, items[0], "Inner") {
		t.Fatalf("nested list parent %q, items %v, expected a list inside the first item's content", inner.Parent, items)
	}
}

func listItemContains(s *platform.SemanticSnapshot, id platform.NodeID, text string) bool {
	item, _ := s.Node(id)
	return item.Role == platform.RoleListItem && slices.ContainsFunc(s.Children(id), func(child platform.NodeID) bool {
		n, _ := s.Node(child)
		return strings.TrimSpace(n.Value) == text
	})
}

func checkSemanticTable(t *testing.T, f *accesstest.Frame) {
	t.Helper()
	s := f.Tree.Snapshot()
	table := f.Find(t, "Table", platform.RoleTable)
	rows := s.Children(table.ID)
	header := f.Find(t, "Count", platform.RoleColumnHeader)
	cell := f.Find(t, "7", platform.RoleCell)
	if len(rows) != 2 || header.Parent != rows[0] || cell.Parent != rows[1] {
		t.Fatalf("header %q and cell %q do not belong to separate table rows %v", header.Parent, cell.Parent, rows)
	}
	col := slices.Index(s.Children(rows[0]), header.ID)
	if col != 1 || col != slices.Index(s.Children(rows[1]), cell.ID) || cell.RowSpan != 1 || cell.ColumnSpan != 1 || cell.Value != "7" {
		t.Fatalf("Count header and cell are not in the same column or cell span/text is wrong: %+v", cell)
	}
}

func TestTableSelectionKeepsCellNewlines(t *testing.T) {
	const source = "| First | Second |\n| --- | --- |\n| Fig | foo&#10; |\n| Pear | foo&#10; |"
	withTranscript(t, assistantTurn(source), func(t *testing.T, h *harness) {
		h.ax = accesstest.New()
		h.settle()
		s := h.ax.Tree.Snapshot()
		rows := s.Children(h.ax.Find(t, "Table", platform.RoleTable).ID)
		if len(rows) != 3 {
			t.Fatalf("expected header and two body rows, got %v", rows)
		}
		const cellText = "foo\n"
		checkSecondTableCell(t, s, rows[1], cellText)
		last := checkSecondTableCell(t, s, rows[2], cellText)
		first := h.ax.Find(t, "Fig", platform.RoleCell)
		got, err := h.ax.Tree.QueryTextRange(s, nativeRange(first, 0, last, len(cellText)))
		const want = "Fig\tfoo\n\nPear\tfoo\n"
		if err != nil || got != want {
			t.Fatalf("table selection = %q, %v; want %q", got, err, want)
		}
	})
}

func checkSecondTableCell(t *testing.T, s *platform.SemanticSnapshot, row platform.NodeID, cellText string) platform.SemanticNode {
	t.Helper()
	cells := s.Children(row)
	if len(cells) != 2 {
		t.Fatalf("expected two cells in row %q, got %v", row, cells)
	}
	cell, ok := s.Node(cells[1])
	if !ok || cell.Role != platform.RoleCell || cell.Parent != row {
		t.Fatalf("second cell %q not admitted under row %q", cells[1], row)
	}
	if cell.Value != cellText {
		t.Errorf("second cell in row %q = %q, want %q", row, cell.Value, cellText)
	}
	return cell
}

func TestAccessibleTableClipsEachColumnWithoutLosingText(t *testing.T) {
	left := strings.Repeat("W", 87)
	right := strings.Repeat("e\u0301", 229)
	source := "| First | Second |\n| :--- | ---: |\n| [" + left + "](https://example.org/guide) | " + right + " |"
	withTranscript(t, assistantTurn(source), func(t *testing.T, h *harness) {
		h.ax = accesstest.New()
		for _, metric := range scaleMatrix {
			h.metric = metric
			h.settle()
			first := h.ax.Find(t, left, platform.RoleCell)
			second := h.ax.Find(t, right, platform.RoleCell)
			link := h.ax.Find(t, left, platform.RoleLink)
			if first.Bounds.Max.X > second.Bounds.Min.X || link.Bounds.Empty() || !link.Bounds.In(first.Bounds) {
				t.Fatalf("overlapping columns or misplaced link at %v: %v, %v, %v", metric, first.Bounds, second.Bounds, link.Bounds)
			}
			checkClippedCell(t, first, 87)
			checkClippedCell(t, second, 229)
			span := nativeRange(first, 0, second, len(second.Value))
			got, err := h.ax.Tree.QueryTextRange(h.ax.Tree.Snapshot(), span)
			if err != nil || got != left+"\t"+right {
				t.Fatalf("clipped table selection at %v: %q, %v", metric, got, err)
			}
		}
	})
}

func checkClippedCell(t *testing.T, cell platform.SemanticNode, graphemes int) {
	t.Helper()
	if cell.Bounds.Empty() || len(cell.Lines) != 1 || len(cell.Lines[0].Clusters) != graphemes {
		t.Fatalf("missing cell or grapheme geometry: bounds %v, lines %d", cell.Bounds, len(cell.Lines))
	}
	line := cell.Lines[0]
	first, last := line.Clusters[0], line.Clusters[graphemes-1]
	if line.Bounds.Min.X < cell.Bounds.Min.X || line.Bounds.Max.X > cell.Bounds.Max.X || first.Left >= first.Right || last.Left != last.Right || last.Right != cell.Bounds.Max.X {
		t.Fatalf("cell %v: line %v, first %v, clipped tail %v", cell.Bounds, line.Bounds, first, last)
	}
}

func checkSemanticFigure(t *testing.T, h *harness) {
	t.Helper()
	f := h.ax
	fig := f.Find(t, "Work flow", platform.RoleFigure)
	s := f.Tree.Snapshot()
	if got := childValues(s, fig.ID); !slices.Equal(got, []string{"d2", "Source", "Result", "Source -> Result\n"}) {
		t.Fatalf("figure children lost caption, labels or source in reading order: %q", got)
	}
	button := f.Find(t, "Show source", platform.RoleButton)
	if button.Parent != fig.ID {
		t.Fatalf("source button belongs to %q instead of figure %q", button.Parent, fig.ID)
	}
	f.Request(t, button, platform.ActionActivate)
	h.frame()
	if toggle := f.Find(t, "Show figure", platform.RoleButton); toggle.ID != button.ID {
		t.Fatalf("the figure source switch changed identity from %q to %q", button.ID, toggle.ID)
	}
}

func childValues(s *platform.SemanticSnapshot, id platform.NodeID) []string {
	var values []string
	for _, child := range s.Children(id) {
		n, _ := s.Node(child)
		if n.Value != "" {
			values = append(values, n.Value)
		}
	}
	return values
}

func checkSemanticFormula(t *testing.T, f *accesstest.Frame) {
	t.Helper()
	formula := f.Find(t, "Formula", platform.RoleMath)
	s := f.Tree.Snapshot()
	if !strings.Contains(formula.Description, "fraction") || !slices.Contains(childValues(s, formula.ID), `\frac{x}{2}`) {
		t.Fatalf("formula lacks source or speech: %+v", formula)
	}
	for _, child := range s.Children(formula.ID) {
		part, _ := s.Node(child)
		if part.Role == platform.RoleMath && part.Description == "fraction" && slices.Equal(childValues(s, child), []string{"x", "2"}) {
			return
		}
	}
	t.Fatal("formula lacks navigable numerator and denominator")
}

func checkSemanticImage(t *testing.T, f *accesstest.Frame) {
	t.Helper()
	img := f.Find(t, "map.png", platform.RoleImage)
	button := f.Find(t, "Hide preview for map.png", platform.RoleButton)
	if img.Description != "Map of the work area" || img.ID != button.Parent || button.Action == "" {
		t.Fatalf("image lacks alternative text or a related preview control: image %+v, control %+v", img, button)
	}
}
