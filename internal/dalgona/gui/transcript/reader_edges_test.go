//go:build gui

package transcript

import (
	"fmt"
	"image"
	"strings"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

const matchedText = "unique match"

func withPendingFind(t *testing.T, block string, check func(*testing.T, *harness, func())) {
	t.Helper()
	const target = "https://example.org/guide"
	var release chan struct{}
	var opened string
	deps := Deps{OpenLink: func(url string) error {
		opened = url
		<-release
		return nil
	}}
	var padding strings.Builder
	for i := range 50 {
		fmt.Fprintf(&padding, "paragraph %02d\n\n", i)
	}
	source := "Read the [guide](" + target + ").\n\n" + padding.String() + block + "\n\n" + padding.String()
	withTranscriptDeps(t, "", deps, assistantTurn(source), func(t *testing.T, h *harness) {
		release = make(chan struct{})
		defer func() {
			if release != nil {
				close(release)
			}
		}()
		h.ax = accesstest.New()
		h.router.Source().Execute(key.FocusCmd{Tag: h.tr.FocusTag()})
		h.keyPress(key.NameHome, 0)
		h.frame()
		h.tap(h.textPoint("guide"))
		h.wait()
		if opened != target {
			t.Fatalf("link opener received %q", opened)
		}
		h.keyPress("F", key.ModShortcut)
		h.frame()
		h.findQuery(matchedText)
		field := h.ax.Find(t, "Find in transcript", platform.RoleTextField)
		if field.ID != h.ax.Tree.Snapshot().Focus() || h.selectedText() != matchedText {
			t.Fatal("Find did not focus the query and select the result")
		}
		before := visibleMatchLine(t, h)
		check(t, h, func() {
			t.Helper()
			focus := h.ax.Tree.Snapshot().Focus()
			close(release)
			h.wait()
			release = nil
			h.frame()
			h.frame()
			status := h.ax.Find(t, "Opened "+target, platform.RoleStatus)
			if !before.Overlaps(status.Bounds) {
				t.Fatalf("confirmation %v did not take the old match space %v", status.Bounds, before)
			}
			checkActiveQuery(t, h, focus)
		})
	})
}

func checkActiveQuery(t *testing.T, h *harness, focus platform.NodeID) {
	t.Helper()
	field := h.ax.Find(t, "Find in transcript", platform.RoleTextField)
	if field.Value != matchedText || h.ax.Tree.Snapshot().Focus() != focus || h.selectedText() != matchedText {
		t.Fatalf("feedback changed the query, focus or selection: %q, %q, %q", field.Value, h.ax.Tree.Snapshot().Focus(), h.selectedText())
	}
}

func visibleMatchLine(t *testing.T, h *harness) image.Rectangle {
	t.Helper()
	reader := h.ax.Find(t, "Transcript", platform.RoleDocument)
	for _, n := range h.ax.Nodes {
		if n.Role != platform.RoleDocument && n.Role != platform.RoleCode || !strings.Contains(n.Value, matchedText) {
			continue
		}
		for _, line := range n.Lines {
			if !line.Bounds.Empty() && line.Bounds.In(reader.Bounds) {
				return line.Bounds
			}
		}
	}
	t.Fatalf("the selected %q is not visible in %v", matchedText, reader.Bounds)
	return image.Rectangle{}
}

func TestConfirmationKeepsActiveFindMatchVisible(t *testing.T) {
	withPendingFind(t, matchedText, func(t *testing.T, h *harness, complete func()) {
		complete()
		visibleMatchLine(t, h)
	})
}

func TestConfirmationKeepsMatchAfterFocusMoves(t *testing.T) {
	withPendingFind(t, matchedText, func(t *testing.T, h *harness, complete func()) {
		h.router.Source().Execute(key.FocusCmd{Tag: &h.tr.focus})
		h.frame()
		reader := h.ax.Find(t, "Transcript", platform.RoleDocument)
		checkActiveQuery(t, h, reader.ID)
		visibleMatchLine(t, h)
		complete()
		visibleMatchLine(t, h)
	})
}

func TestConfirmationRespectsConcurrentScroll(t *testing.T) {
	withPendingFind(t, matchedText, func(t *testing.T, h *harness, complete func()) {
		const wheel = -160
		initial, start := h.firstVisibleText()
		h.scroll(wheel)
		want, y := h.firstVisibleText()
		h.scroll(-wheel)
		if text, top := h.firstVisibleText(); text != initial || top != start || want == initial {
			t.Fatal("a wheel round trip must leave and return to the original line")
		}
		h.router.Queue(pointer.Event{
			Kind:     pointer.Scroll,
			Source:   pointer.Mouse,
			Position: f32.Pt(400, 300),
			Scroll:   f32.Pt(0, wheel),
		})
		complete()
		if text, top := h.firstVisibleText(); text != want || top != y {
			t.Fatalf("confirmation moved the scrolled line from %q at %d to %q at %d", want, y, text, top)
		}
	})
}

func TestConfirmationPreservesHorizontalCodeScroll(t *testing.T) {
	block := "```text\n" + matchedText + strings.Repeat(" segment", 40) + "\n```"
	withPendingFind(t, block, func(t *testing.T, h *harness, complete func()) {
		line := visibleMatchLine(t, h)
		probe := line.Min.Add(image.Pt(24, line.Dy()/2))
		hit := func() int {
			t.Helper()
			at := h.placedText(matchedText)
			pos, ok := h.tr.panes[h.key].hit(f32.Pt(float32(probe.X), float32(at.y+at.text.Y)+at.layout.Height/2))
			if !ok {
				t.Fatal("no text under the pointer on the code line")
			}
			return pos.Offset
		}
		initial := hit()
		h.router.Queue(pointer.Event{
			Kind:     pointer.Scroll,
			Source:   pointer.Mouse,
			Position: f32.Pt(float32(probe.X), float32(probe.Y)),
			Scroll:   f32.Pt(600, 0),
		})
		h.frame()
		panned := hit()
		if panned <= initial+len(matchedText) {
			t.Fatal("the horizontal wheel did not move past the selection")
		}
		complete()
		visibleMatchLine(t, h)
		if got := hit(); got != panned {
			t.Fatalf("confirmation moved the code at x=%d from byte %d to %d", probe.X, panned, got)
		}
	})
}

func TestDragScrollStartsAtDocumentEdge(t *testing.T) {
	var source strings.Builder
	for i := range 80 {
		fmt.Fprintf(&source, "line %03d\n\n", i)
	}
	withTranscript(t, assistantTurn(source.String()), func(t *testing.T, h *harness) {
		h.ax = accesstest.New()
		h.size = image.Pt(480, 180)
		h.frame()
		h.router.Source().Execute(key.FocusCmd{Tag: h.tr.FocusTag()})
		h.keyPress(key.NameHome, 0)
		h.frame()
		reader := h.ax.Find(t, "Transcript", platform.RoleDocument).Bounds
		jump := h.ax.Find(t, "Jump to latest", platform.RoleButton).Bounds
		at := h.textPoint("line 000")
		edge := f32.Pt(at.X, float32(reader.Max.Y+3))
		if reader.Empty() || edge.Y >= float32(h.size.Y) || edge.Round().In(jump) {
			t.Fatalf("expected a drag just below %v and outside %v, got %v", reader, jump, edge)
		}
		holdDragPastReader(t, h, at, edge)
	})
}

func holdDragPastReader(t *testing.T, h *harness, at, edge f32.Point) {
	t.Helper()
	h.router.Queue(pointer.Event{
		Kind:     pointer.Press,
		Source:   pointer.Mouse,
		Buttons:  pointer.ButtonPrimary,
		Position: at,
	})
	h.frame()
	h.router.Queue(pointer.Event{
		Kind:     pointer.Move,
		Source:   pointer.Mouse,
		Buttons:  pointer.ButtonPrimary,
		Position: h.textPoint("line 001"),
	})
	h.frame()
	if !strings.Contains(h.selectedText(), "000") {
		t.Fatal("the drag did not select the first line before leaving the reader")
	}
	h.router.Queue(pointer.Event{
		Kind:     pointer.Move,
		Source:   pointer.Mouse,
		Buttons:  pointer.ButtonPrimary,
		Position: edge,
	})
	h.frame()
	initial := h.selectedText()
	for range 100 {
		h.frame()
	}
	if extended := h.selectedText(); initial == "" || !strings.HasPrefix(extended, initial) || len(extended) == len(initial) {
		t.Fatalf("stationary drag at %v did not extend the original selection: %q to %q", edge, initial, extended)
	}
	assertDragStopped(t, h, edge)
}
