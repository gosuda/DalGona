//go:build gui

package transcript

import (
	"image"
	"strings"
	"testing"

	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func assertFindEditorFocused(t *testing.T, h *harness, m unit.Metric) platform.SemanticNode {
	t.Helper()
	if !h.tr.find.open || h.tr.find.field == nil {
		t.Fatal("Find is not open at minimum size")
	}
	if !h.router.Source().Focused(h.tr.find.field.Tag()) {
		t.Fatalf("metric %+v: Find editor lost keyboard focus", m)
	}
	field := h.ax.Find(t, "Find in transcript", platform.RoleTextField)
	if got := h.ax.Tree.Snapshot().Focus(); got != field.ID {
		t.Fatalf("metric %+v: accessibility focus %q, want Find editor %q", m, got, field.ID)
	}
	return field
}

func assertFindQueryInEditor(t *testing.T, m unit.Metric, field platform.SemanticNode, query string) {
	t.Helper()
	if field.Value != query || field.Selection.Start != field.Selection.End || field.Selection.End != len(query) {
		t.Fatalf("metric %+v: Find value %q selection %+v, want the full query with its caret at the end", m, field.Value, field.Selection)
	}
}

func assertFindFieldInsideWindow(t *testing.T, h *harness, m unit.Metric, field platform.SemanticNode) {
	t.Helper()
	if field.Bounds.Empty() || field.Bounds.Min.X < 0 || field.Bounds.Min.Y < 0 ||
		field.Bounds.Max.X > h.size.X || field.Bounds.Max.Y >= h.size.Y {
		t.Fatalf("metric %+v: Find editor bounds %v escape the %v window or cover its whole height", m, field.Bounds, h.size)
	}
}

func assertFindEditorFitsEightDigits(t *testing.T, h *harness, m unit.Metric, field platform.SemanticNode) {
	t.Helper()
	gtx := layout.Context{Ops: new(op.Ops), Metric: m, Constraints: layout.Constraints{Max: image.Pt(1<<20, 1<<20)}}
	digits := chrome.DrawText(gtx, h.shaper, chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeSmall, Leading: theme.LeadingCode, Color: h.tr.palette.Text}, "00000000").Size.X
	usable := field.Bounds.Dx() - 2*chrome.Dp(gtx, theme.Space2) - chrome.Dp(gtx, theme.FocusWidth)
	if usable < digits {
		t.Fatalf("metric %+v: Find editor fits %d px of query, want at least eight measured digits (%d px)", m, usable, digits)
	}
}

func assertFindControlsReachable(t *testing.T, h *harness, m unit.Metric) {
	t.Helper()
	for _, label := range []string{"Previous match", "Next match", "Close find"} {
		n, ok := h.button(label)
		if !ok {
			t.Fatalf("metric %+v: no %q control at minimum size", m, label)
		}
		if b := n.Desc.Bounds; b.Max.X > h.size.X || b.Max.Y > h.size.Y {
			t.Fatalf("metric %+v: %q bounds %v escape the %v window", m, label, b, h.size)
		}
	}
}

func assertFindUsableAtMinimum(t *testing.T, h *harness, m unit.Metric, query string) platform.SemanticNode {
	t.Helper()
	field := assertFindEditorFocused(t, h, m)
	assertFindQueryInEditor(t, m, field, query)
	assertFindFieldInsideWindow(t, h, m, field)
	assertFindEditorFitsEightDigits(t, h, m, field)
	assertFindControlsReachable(t, h, m)
	return field
}

func assertFindControlsBelow(t *testing.T, h *harness, m unit.Metric, field platform.SemanticNode) {
	t.Helper()
	for _, label := range []string{"Previous match", "Next match", "Close find"} {
		n, ok := h.button(label)
		if !ok {
			t.Fatalf("metric %+v: no %q control at minimum size", m, label)
		}
		if b := n.Desc.Bounds; b.Min.Y < field.Bounds.Max.Y {
			t.Fatalf("metric %+v: %q bounds %v are not below the Find editor %v", m, label, b, field.Bounds)
		}
	}
}

func assertFindAnnouncedStatus(t *testing.T, h *harness, status string) {
	t.Helper()
	if n := len(h.announced); n == 0 || h.announced[n-1].Text != status {
		t.Fatalf("announcements %+v, want %q last", h.announced, status)
	}
}

func assertFindMatchSelected(t *testing.T, h *harness, status, selected string, block int) {
	t.Helper()
	assertFindAnnouncedStatus(t, h, status)
	if got := h.selectedText(); got != selected {
		t.Fatalf("%s selected %q, want the match bytes %q", status, got, selected)
	}
	if got := h.focusBlock(); got != block {
		t.Fatalf("%s put the match in block %d, want %d", status, got, block)
	}
}

func assertFindClosedFocusReturnedToTranscript(t *testing.T, h *harness) {
	t.Helper()
	if h.tr.find.open || h.tr.FocusTag() != &h.tr.focus || !h.router.Source().Focused(&h.tr.focus) {
		t.Fatal("closing Find did not return focus to the transcript")
	}
}

func assertFindCountPillBelowEditor(t *testing.T, h *harness, field platform.SemanticNode, pill string) {
	t.Helper()
	for _, n := range h.nodes {
		if n.Desc.Label != pill {
			continue
		}
		if b := n.Desc.Bounds; b.Min.Y < field.Bounds.Max.Y {
			t.Fatalf("count pill bounds %v are beside the Find editor %v, want it below the editor at minimum size", b, field.Bounds)
		}
		return
	}
	t.Fatalf("no %q count pill at minimum size", pill)
}

func resizeTranscript(t *testing.T, h *harness, m unit.Metric, size image.Point) {
	t.Helper()
	h.metric, h.size = m, size
	h.settle()
}

type findKeyStep struct {
	name     key.Name
	mods     key.Modifiers
	pill     string
	status   string
	selected string
	block    int
}

func runFindKeySteps(t *testing.T, h *harness, steps []findKeyStep) {
	t.Helper()
	for _, step := range steps {
		h.keyPress(step.name, step.mods)
		h.frame()
		h.expect(step.pill)
		assertFindMatchSelected(t, h, step.status, step.selected, step.block)
	}
}

func driveFindAcrossMinimumMetrics(t *testing.T, h *harness, token string) {
	t.Helper()
	for _, m := range []unit.Metric{{PxPerDp: 1, PxPerSp: 2}, {PxPerDp: 2, PxPerSp: 4}, {PxPerDp: 2, PxPerSp: 2}} {
		resizeTranscript(t, h, m, image.Pt(int(320*m.PxPerDp), int(320*m.PxPerDp)))
		field := assertFindUsableAtMinimum(t, h, m, token)
		if m.PxPerSp > m.PxPerDp {
			assertFindControlsBelow(t, h, m, field)
		}
		runFindKeySteps(t, h, []findKeyStep{
			{name: key.NameReturn, pill: "2/3", status: "Match 2 of 3 in 1 transcript item.", selected: token, block: 1},
			{name: key.NameReturn, mods: key.ModShift, pill: "1/3", status: "Match 1 of 3 in 1 transcript item.", selected: token, block: 0},
			{name: "G", mods: key.ModShortcut, pill: "2/3", status: "Match 2 of 3 in 1 transcript item.", selected: token, block: 1},
			{name: "G", mods: key.ModShortcut | key.ModShift, pill: "1/3", status: "Match 1 of 3 in 1 transcript item.", selected: token, block: 0},
		})
	}
}

func assertFindZeroResultQueriesStayUsable(t *testing.T, h *harness, token string) {
	t.Helper()
	h.findQuery(token + "!")
	h.expect("No matches in 1 transcript item.", "0/0")
	assertFindAnnouncedStatus(t, h, "No matches in 1 transcript item.")
	if field := h.ax.Find(t, "Find in transcript", platform.RoleTextField); field.Value != token+"!" {
		t.Fatalf("zero-result query became %q", field.Value)
	}
	long := strings.Repeat("0123456789", 6)
	h.findQuery(long)
	h.expect("0/0")
	assertFindAnnouncedStatus(t, h, "No matches in 1 transcript item.")
	assertFindUsableAtMinimum(t, h, h.metric, long)
	h.findQuery(token)
	h.expect("1/3")
	assertFindMatchSelected(t, h, "Match 1 of 3 in 1 transcript item.", token, 0)
}

func assertFindWideLayoutAndEscapeReturnsFocus(t *testing.T, h *harness) {
	t.Helper()
	resizeTranscript(t, h, unit.Metric{PxPerDp: 1, PxPerSp: 1}, image.Pt(800, 600))
	if !h.tr.find.open || h.tr.find.field == nil || !h.router.Source().Focused(h.tr.find.field.Tag()) {
		t.Fatal("resizing back left Find closed or unfocused")
	}
	field := h.ax.Find(t, "Find in transcript", platform.RoleTextField)
	prev, ok := h.button("Previous match")
	if !ok || prev.Desc.Bounds.Min.Y >= field.Bounds.Max.Y || prev.Desc.Bounds.Max.Y <= field.Bounds.Min.Y {
		t.Fatalf("wide Find keeps controls stacked below the editor: %v vs %v", prev.Desc.Bounds, field.Bounds)
	}
	h.keyPress(key.NameEscape, 0)
	h.frame()
	assertFindClosedFocusReturnedToTranscript(t, h)
}

func TestFindAtMinimumDimensionsKeepsQueryUsableWithLongRepeatedAndZeroResults(t *testing.T) {
	token := strings.Repeat("0123456789abcdef", 3)
	text := "First " + token + " end\n\n" + token + " middle\n\nLast " + token
	withTranscript(t, assistantTurn(text), func(t *testing.T, h *harness) {
		h.ax = accesstest.New()
		h.frame()
		openTranscriptFind(t, h)
		h.findQuery(token)
		h.expect("1/3")
		assertFindMatchSelected(t, h, "Match 1 of 3 in 1 transcript item.", token, 0)
		driveFindAcrossMinimumMetrics(t, h, token)
		assertFindZeroResultQueriesStayUsable(t, h, token)
		assertFindWideLayoutAndEscapeReturnsFocus(t, h)
	})
}

func TestFindLongCountKeepsQueryUsableAtDoubleTextSize(t *testing.T) {
	text := strings.Repeat("a ", 12345) + "First"
	withTranscript(t, assistantTurn(text), func(t *testing.T, h *harness) {
		h.ax = accesstest.New()
		h.frame()
		openTranscriptFind(t, h)
		h.findQuery("a")
		h.expect("1/12345")
		assertFindMatchSelected(t, h, "Match 1 of 12345 in 1 transcript item. Find moves through the first 10000.", "a", 0)
		m := unit.Metric{PxPerDp: 1, PxPerSp: 2}
		resizeTranscript(t, h, m, image.Pt(320, 320))
		field := assertFindUsableAtMinimum(t, h, m, "a")
		assertFindControlsBelow(t, h, m, field)
		h.keyPress(key.NameReturn, key.ModShift)
		h.frame()
		assertFindMatchSelected(t, h, "Match 10000 of 12345 in 1 transcript item. Find moves through the first 10000.", "a", 0)
		field = assertFindUsableAtMinimum(t, h, m, "a")
		assertFindControlsBelow(t, h, m, field)
		assertFindCountPillBelowEditor(t, h, field, "10000/12345")
		h.keyPress(key.NameReturn, 0)
		h.frame()
		h.expect("1/12345")
		assertFindMatchSelected(t, h, "Match 1 of 12345 in 1 transcript item. Find moves through the first 10000.", "a", 0)
		assertFindUsableAtMinimum(t, h, m, "a")
		h.keyPress(key.NameEscape, 0)
		h.frame()
		assertFindClosedFocusReturnedToTranscript(t, h)
	})
}

func TestFindDoesNotStealFocusWhileModalOwnsTheFrame(t *testing.T) {
	withTranscript(t, assistantTurn("First needle here"), func(t *testing.T, h *harness) {
		h.modal = true
		h.findRequested = true
		h.frame()
		if h.tr.find.open {
			t.Fatal("a modal-owned frame opened Find from FindRequested")
		}
		h.tr.OpenFind()
		h.frame()
		if !h.tr.find.open || h.tr.find.field == nil || h.router.Source().Focused(h.tr.find.field.Tag()) {
			t.Fatal("Find claimed editor focus while a modal owned the frame")
		}
		h.modal = false
		h.findRequested = false
		h.frame()
		if !h.router.Source().Focused(h.tr.find.field.Tag()) {
			t.Fatal("Find did not claim editor focus once the modal released the frame")
		}
	})
}
