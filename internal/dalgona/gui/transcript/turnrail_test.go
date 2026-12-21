//go:build gui

package transcript

import (
	"image"
	"strconv"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
)

func TestTurnRailHiddenForSingleTurnAndNavigatesMultipleTurns(t *testing.T) {
	withTranscript(t, assistantTurn("only one turn"), func(t *testing.T, h *harness) {
		assertNoTurnRailMarkers(t, h)
	})
	withTranscript(t, manyTurns, func(t *testing.T, h *harness) {
		h.size = image.Pt(900, 320)
		h.frame()
		p := h.tr.panes[h.key]
		if !p.vp.Following() || p.vp.Offset() <= 0 {
			t.Fatalf("multi-turn transcript expected scrolled following state, got following=%v offset=%v", p.vp.Following(), p.vp.Offset())
		}
		checkTurnRailHoverAndJump(t, h, p)
	})
}

func assertNoTurnRailMarkers(t *testing.T, h *harness) {
	t.Helper()
	for _, label := range h.labels() {
		if len(label) >= 12 && label[:12] == "Jump to turn" {
			t.Fatalf("single-turn transcript rendered turn rail marker %q", label)
		}
	}
}

func checkTurnRailHoverAndJump(t *testing.T, h *harness, p *pane) {
	t.Helper()
	firstMarker := "Jump to turn 1: 1 · reply 0 second paragraph"
	btn, ok := h.button(firstMarker)
	if !ok {
		t.Fatalf("missing turn rail marker %q among %q", firstMarker, h.labels())
	}
	mid := f32.Pt(float32(btn.Desc.Bounds.Min.X+btn.Desc.Bounds.Max.X)/2, float32(btn.Desc.Bounds.Min.Y+btn.Desc.Bounds.Max.Y)/2)
	h.router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: mid})
	h.frame()
	h.now = h.now.Add(chrome.TooltipDelay + time.Millisecond)
	h.frame()
	if !p.rail.markers["u0"].tip.Visible() {
		t.Fatal("hovering a turn rail marker did not display its preview tooltip after delay")
	}
	h.click(firstMarker)
	h.settle()
	if p.vp.Offset() > 1 {
		t.Fatalf("clicking turn 1 rail marker left viewport at offset %v, want top", p.vp.Offset())
	}
	if got := activeRailTurnID(p); got != "u0" {
		t.Fatalf("active rail turn = %q, want u0", got)
	}
}

func railMarkerLabel(t *testing.T, h *harness, prefix string) string {
	t.Helper()
	for _, label := range h.labels() {
		if strings.HasPrefix(label, prefix) {
			return label
		}
	}
	t.Fatalf("missing turn rail marker with prefix %q among %q", prefix, h.labels())
	return ""
}

func requireRailMarker(t *testing.T, m *railMarker) *railMarker {
	t.Helper()
	if m == nil {
		t.Fatalf("missing turn rail marker")
	}
	return m
}

func railMarkerCenter(t *testing.T, h *harness, label string) f32.Point {
	t.Helper()
	btn, ok := h.button(label)
	if !ok {
		t.Fatalf("missing turn rail marker %q among %q", label, h.labels())
	}
	return f32.Pt(float32(btn.Desc.Bounds.Min.X+btn.Desc.Bounds.Max.X)/2, float32(btn.Desc.Bounds.Min.Y+btn.Desc.Bounds.Max.Y)/2)
}

func requireRailMarkerFocused(t *testing.T, h *harness, m *railMarker) {
	t.Helper()
	m = requireRailMarker(t, m)
	if !h.router.Source().Focused(m.control.Tag()) {
		t.Fatalf("turn rail marker %q is not focused", m.id)
	}
}

func assertRailMarkerRetained(t *testing.T, p *pane, pressed *railMarker) {
	t.Helper()
	pressed = requireRailMarker(t, pressed)
	retained := requireRailMarker(t, p.rail.markers[pressed.id])
	if retained != pressed {
		t.Fatalf("retained turn rail marker %q = %p, want pressed marker %p", pressed.id, retained, pressed)
	}
	if len(p.rail.markers) > turnRailMaxMarkers {
		t.Fatalf("retained %d controls beyond the visible marker limit", len(p.rail.markers))
	}
}

func assertRailResampled(t *testing.T, h *harness, pressedLabel string, held f32.Point, successorPrefix string) {
	t.Helper()
	successorLabel := railMarkerLabel(t, h, successorPrefix)
	if centre := railMarkerCenter(t, h, successorLabel); centre != held {
		t.Fatalf("successor turn rail marker %q centre = %v, want held point %v", successorLabel, centre, held)
	}
	if centre := railMarkerCenter(t, h, pressedLabel); centre == held {
		t.Fatalf("pressed turn rail marker %q centre = %v, want not held point %v", pressedLabel, centre, held)
	}
}

func assertRailFocusRetainedAfterGrowth(t *testing.T, h *harness, p *pane, pressed *railMarker) {
	t.Helper()
	requireRailMarkerFocused(t, h, pressed)
	successor := requireRailMarker(t, p.rail.markers["u16"])
	if successor == pressed {
		t.Fatalf("successor turn rail marker u16 is the pressed marker %q", pressed.id)
	}
	if h.router.Source().Focused(successor.control.Tag()) {
		t.Fatalf("successor turn rail marker u16 unexpectedly focused after growth")
	}
}

func TestOverlayScrollbarDragsTranscriptViewport(t *testing.T) {
	withTranscript(t, manyTurns, func(t *testing.T, h *harness) {
		h.size = image.Pt(800, 260)
		h.frame()
		p := h.tr.panes[h.key]
		before := p.vp.Offset()
		if before <= 0 {
			t.Fatalf("expected scrollable transcript offset > 0, got %v", before)
		}
		trackX := float32(h.size.X - 4)
		h.router.Queue(
			pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(trackX, float32(h.size.Y-20))},
			pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(trackX, 40)},
			pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: f32.Pt(trackX, 40)},
		)
		h.settle()
		if p.vp.Offset() >= before {
			t.Fatalf("dragging overlay scrollbar upward left offset %v >= %v", p.vp.Offset(), before)
		}
	})
}

func TestTurnRailHidesOnCompressedViewportAndCapsSampleLimit(t *testing.T) {
	turns := []railTurn{{id: "u0"}, {id: "u1"}, {id: "u2"}, {id: "u3"}}
	if got := sampleRailTurns(turns, 0); got != nil {
		t.Fatalf("sampleRailTurns(limit=0) = %v, want nil", got)
	}
	if got := sampleRailTurns(turns, 1); len(got) != 1 || got[0].id != "u0" {
		t.Fatalf("sampleRailTurns(limit=1) = %v, want 1 item", got)
	}
	withTranscript(t, manyTurns, func(t *testing.T, h *harness) {
		h.size = image.Pt(900, 56)
		h.frame()
		assertNoTurnRailMarkers(t, h)
	})
}

func TestTurnRailSampleTracksUpdatedUserPreview(t *testing.T) {
	first, middle, last, user := new(row), new(row), new(row), new(row)
	first.entry.Kind, middle.entry.Kind, last.entry.Kind = KindAssistant, KindAssistant, KindAssistant
	first.entry.Turn, first.sheet.source = "first", "earlier body"
	middle.entry.Turn, last.entry.Turn = "middle", "last"
	user.entry.Turn, user.entry.Kind = "first", KindUser
	order := []*row{first, middle, last, user}
	for _, text := range []string{"original prompt", "revised café"} {
		user.sheet.source = text
		shown := collectRailTurns(order, 2)
		if got := shown[0]; got.id != "first" || got.firstEntry != 0 || got.preview != "1 · "+text {
			t.Fatalf("first marker after user update %q = %+v", text, got)
		}
	}
}

func multiTurnWithCode(d *daemon) []rpc.HistoryTurn {
	return []rpc.HistoryTurn{
		frozenTurn("u1", rpc.StatusCompleted,
			d.header("u1", rpc.KindUser, nil, fieldData{name: "text", data: "first prompt"}),
			d.header("a1", rpc.KindAgent, nil, fieldData{name: "text", data: "```go\nfmt.Println(\"ok\")\n```\n\n" + longFillerParagraphs(14)}),
		),
		frozenTurn("u2", rpc.StatusCompleted,
			d.header("u2", rpc.KindUser, nil, fieldData{name: "text", data: "second prompt"}),
			d.header("a2", rpc.KindAgent, nil, fieldData{name: "text", data: "final reply"}),
		),
	}
}

func longFillerParagraphs(n int) string {
	out := ""
	for range n {
		out += "Transcript filler paragraph for scrolling and scrollbar verification.\n\n"
	}
	return out
}

func appendRailTurns(t *testing.T, h *harness) {
	t.Helper()
	for i := range 18 {
		id := "u" + strconv.Itoa(30+i)
		item := "n" + strconv.Itoa(30+i)
		h.d.event("t1", "turn/started", map[string]any{"turn": map[string]any{"id": id, "status": "inProgress"}})
		h.d.event("t1", "item/started", map[string]any{"turnId": id, "item": h.d.header(item, rpc.KindAgent, nil)})
		h.d.event("t1", "item/agentMessage/delta", map[string]any{"turnId": id, "itemId": item, "delta": "fresh " + id})
	}
}

func TestTurnRailHeldPressDoesNotRetargetAfterGrowth(t *testing.T) {
	withTranscript(t, manyTurns, func(t *testing.T, h *harness) {
		h.size = image.Pt(900, 320)
		h.frame()
		p := h.tr.panes[h.key]
		pressedLabel := railMarkerLabel(t, h, "Jump to turn 9:")
		pressed := requireRailMarker(t, p.rail.markers["u8"])
		held := railMarkerCenter(t, h, pressedLabel)
		h.router.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: held})
		h.frame()
		appendRailTurns(t, h)
		h.settle()
		assertRailResampled(t, h, pressedLabel, held, "Jump to turn 17:")
		h.router.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: held})
		h.frame()
		h.frame()
		if !p.vp.Following() {
			t.Fatalf("releasing held turn rail press after resampling left viewport not following, offset=%v", p.vp.Offset())
		}
		if got := activeRailTurnID(p); got != "u47" {
			t.Fatalf("active rail turn after releasing held press = %q, want u47", got)
		}
		assertRailMarkerRetained(t, p, pressed)
		h.click(pressedLabel)
		h.settle()
		if p.vp.Following() {
			t.Fatalf("clicking retained turn rail marker u8 left viewport following, offset=%v", p.vp.Offset())
		}
		if got := activeRailTurnID(p); got != "u8" {
			t.Fatalf("active rail turn after clicking retained turn rail marker = %q, want u8", got)
		}
	})
}

func TestTurnRailFocusTooltipIsImmediateAndSticksToTurn(t *testing.T) {
	withTranscript(t, manyTurns, func(t *testing.T, h *harness) {
		h.size = image.Pt(900, 320)
		h.frame()
		p := h.tr.panes[h.key]
		label := railMarkerLabel(t, h, "Jump to turn 9:")
		marker := requireRailMarker(t, p.rail.markers["u8"])
		h.router.Source().Execute(key.FocusCmd{Tag: marker.control.Tag()})
		h.frame()
		requireRailMarkerFocused(t, h, marker)
		if !marker.tip.Visible() {
			t.Fatal("focusing a turn rail marker did not immediately display its preview tooltip")
		}
		btn, ok := h.button(label)
		if !ok {
			t.Fatalf("missing focused turn rail marker %q among %q", label, h.labels())
		}
		if btn.Desc.Selected {
			t.Fatalf("focused turn rail marker %q selected", label)
		}
		activeLabel := railMarkerLabel(t, h, "Jump to turn 18:")
		activeBtn, ok := h.button(activeLabel)
		if !ok {
			t.Fatalf("missing active turn rail marker %q among %q", activeLabel, h.labels())
		}
		if !activeBtn.Desc.Selected {
			t.Fatalf("active turn rail marker %q not selected", activeLabel)
		}
		appendRailTurns(t, h)
		h.settle()
		assertRailFocusRetainedAfterGrowth(t, h, p, marker)
		requireRailMarkerFocused(t, h, marker)
		if got := p.rail.markers["u8"]; got != marker {
			t.Fatalf("focused turn rail marker u8 after resize = %p, want marker %p", got, marker)
		}
	})
}
