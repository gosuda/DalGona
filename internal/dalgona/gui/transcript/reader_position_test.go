//go:build gui

package transcript

import (
	"fmt"
	"image"
	"strings"
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
)

const readerMarker = "zzanchorzz"

type readerWitness struct {
	anchor   document.Position
	selected string
	y        int
}

func readerPositionTurns(d *daemon) []rpc.HistoryTurn {
	var pred, tail strings.Builder
	for i := range 160 {
		fmt.Fprintf(&pred, "predecessor paragraph %03d with enough words to wrap onto a second visual line at narrow width\n\n", i)
		fmt.Fprintf(&tail, "successor paragraph %03d with enough words to wrap onto a second visual line at narrow width\n\n", i)
	}
	phrase := "alpha bravo charlie delta echo foxtrot golf hotel india juliet kilo lima mike november oscar papa quebec romeo sierra tango "
	var long strings.Builder
	for range 33 {
		long.WriteString(phrase)
	}
	long.WriteString("before " + readerMarker + " after ")
	for range 22 {
		long.WriteString(phrase)
	}
	return []rpc.HistoryTurn{
		frozenTurn("u0", rpc.StatusCompleted, d.header("pred", rpc.KindAgent, nil, fieldData{name: "text", data: pred.String()})),
		frozenTurn("u1", rpc.StatusCompleted, d.header("long", rpc.KindAgent, nil, fieldData{name: "text", data: long.String()})),
		frozenTurn("u2", rpc.StatusCompleted, d.header("tail", rpc.KindAgent, nil, fieldData{name: "text", data: tail.String()})),
	}
}

func readerMarkerY(h *harness) (int, bool) {
	for _, pl := range h.tr.panes[h.key].placed {
		if pl.layout == nil {
			continue
		}
		text := pl.layout.Text[pl.layout.Row.Start:pl.layout.Row.End]
		at := strings.Index(text, readerMarker)
		if at < 0 {
			continue
		}
		caret, _ := pl.layout.Caret(pl.layout.Row.Start+at+1, document.After)
		return pl.y + pl.text.Y + int(caret.Y), true
	}
	return 0, false
}

func markerNearTop(y int, ok bool) bool {
	return ok && y >= 0 && y <= 160
}

func longParagraphRow(t *testing.T, h *harness) int {
	t.Helper()
	p := h.tr.panes[h.key]
	entry, ok := p.scope.Index(identity(h.key, "u1", "long"))
	if !ok {
		t.Fatal("setup: long paragraph is not in the reader scope")
	}
	for i := range p.vp.Rows() {
		if p.vp.Row(i).Entry == entry {
			return i
		}
	}
	t.Fatal("setup: long paragraph has no reader row")
	return -1
}

func readerRowPlaced(h *harness, row int) bool {
	for _, pl := range h.tr.panes[h.key].placed {
		if pl.index == row {
			return true
		}
	}
	return false
}

func scrollNearLongParagraph(t *testing.T, h *harness) {
	t.Helper()
	p := h.tr.panes[h.key]
	row := longParagraphRow(t, h)
	for range 64 {
		if readerRowPlaced(h, row) {
			return
		}
		h.scroll(float32(p.vp.RowTop(row) - p.vp.Offset()))
	}
	if !readerRowPlaced(h, row) {
		t.Fatalf("setup: long paragraph row %d never placed, offset %v rowTop %v", row, p.vp.Offset(), p.vp.RowTop(row))
	}
}

func scrollMarkerNearTop(t *testing.T, h *harness) int {
	t.Helper()
	for range 48 {
		y, ok := readerMarkerY(h)
		if markerNearTop(y, ok) {
			return y
		}
		if ok {
			h.scroll(float32(y - 80))
			continue
		}
		h.scroll(float32(h.size.Y) / 2)
	}
	y, ok := readerMarkerY(h)
	if !markerNearTop(y, ok) {
		t.Fatalf("setup: marker at y=%d visible=%v, want near the top of the reader", y, ok)
	}
	return y
}

func captureReaderAnchor(t *testing.T, h *harness) document.Position {
	t.Helper()
	h.frame()
	p := h.tr.panes[h.key]
	anchor := p.sel.Anchor.Position
	if p.vp.Following() || !p.sel.Anchored {
		t.Fatalf("setup: following %v, anchored %v, want a detached reader", p.vp.Following(), p.sel.Anchored)
	}
	if anchor.Offset < 600 {
		t.Fatalf("setup: anchor offset %d is shallow in its block, want deep inside the long paragraph", anchor.Offset)
	}
	if s, resolved := p.resolve(anchor); !resolved || s.text <= 0 {
		t.Fatalf("setup: anchor %+v resolves to %+v (%v), want text inside the paragraph", anchor, s, resolved)
	}
	return anchor
}

func selectReaderMarker(t *testing.T, h *harness) string {
	t.Helper()
	h.tap(h.textPoint(readerMarker))
	h.tap(h.textPoint(readerMarker))
	h.frame()
	selected := h.selectedText()
	if !strings.Contains(selected, readerMarker) {
		t.Fatalf("setup: double tap selected %q, want the marker word", selected)
	}
	return selected
}

func checkReaderPositionHeld(t *testing.T, h *harness, p *pane, w readerWitness) {
	t.Helper()
	if p.vp.Following() || !p.sel.Anchored {
		t.Fatalf("reader left detached state: following %v, anchored %v", p.vp.Following(), p.sel.Anchored)
	}
	if p.sel.Anchor.Position != w.anchor {
		t.Fatalf("anchor moved from %+v to %+v", w.anchor, p.sel.Anchor.Position)
	}
	if got := h.selectedText(); got != w.selected {
		t.Fatalf("selection bytes changed from %q to %q", w.selected, got)
	}
	y, ok := readerMarkerY(h)
	if !ok {
		t.Fatalf("anchored text %q is no longer visible", readerMarker)
	}
	if delta := y - w.y; delta < -32 || delta > 32 {
		t.Fatalf("anchored text moved on screen from y=%d to y=%d", w.y, y)
	}
}

func evictPredecessorRow(t *testing.T, h *harness, p *pane) {
	t.Helper()
	pred := p.rows[identity(h.key, "u0", "pred")]
	if pred == nil || pred.doc == nil {
		t.Fatal("setup: predecessor row is missing or already cold")
	}
	p.discardSource(pred, h.tr.loader)
	if pred.doc != nil {
		t.Fatal("predecessor source was not evicted by discardSource")
	}
	h.settle()
}

func copyReaderSelection(t *testing.T, h *harness, selected string) {
	t.Helper()
	h.router.Source().Execute(key.FocusCmd{Tag: h.tr.FocusTag()})
	h.frame()
	h.keyPress("C", key.ModShortcut)
	h.frame()
	var mime string
	var data []byte
	var ok bool
	for range 8 {
		mime, data, ok = h.router.WriteClipboard()
		if ok {
			break
		}
		h.frame()
	}
	if !ok || mime != "application/text" || string(data) != selected {
		t.Fatalf("clipboard wrote (%q, %q, %v), want the preserved selection %q; notice %q", mime, data, ok, selected, h.tr.notice)
	}
	if h.tr.notice != "Copied the selection." {
		t.Fatalf("copying the preserved selection left notice %q", h.tr.notice)
	}
}

func jumpToLatestLabel(t *testing.T, h *harness) string {
	t.Helper()
	label := ""
	for _, l := range h.labels() {
		if strings.HasPrefix(l, "Jump to latest · ") {
			label = l
		}
	}
	if !strings.HasSuffix(label, " new") || label == "Jump to latest · 0 new" {
		t.Fatalf("jump action reads %q, want an appended-item count", label)
	}
	return label
}

func lastRowPlaced(p *pane) bool {
	for _, pl := range p.placed {
		if pl.index == p.vp.Rows()-1 {
			return true
		}
	}
	return false
}

func assertJumpedToLatest(t *testing.T, h *harness, p *pane) {
	t.Helper()
	for range 12 {
		if h.router.Source().Focused(&p.lastTag) {
			break
		}
		h.frame()
	}
	if !p.vp.Following() || p.vp.Unseen() != 0 {
		t.Fatalf("jump left following %v unseen %d", p.vp.Following(), p.vp.Unseen())
	}
	if !h.router.Source().Focused(&p.lastTag) {
		t.Fatal("jump to latest did not focus the last row after measuring it")
	}
	if !lastRowPlaced(p) {
		t.Fatal("the focused last row was not among the measured placed rows")
	}
}

func TestDetachedReaderKeepsTextPositionThroughEvictionResizeAppendAndJump(t *testing.T) {
	withTranscript(t, readerPositionTurns, func(t *testing.T, h *harness) {
		h.settle()
		p := h.tr.panes[h.key]
		if p.vp.Rows() < 300 {
			t.Fatalf("reader history has %d rows, want at least 300", p.vp.Rows())
		}
		h.router.Source().Execute(key.FocusCmd{Tag: h.tr.FocusTag()})
		h.keyPress(key.NameHome, 0)
		h.frame()
		scrollNearLongParagraph(t, h)
		wantY := scrollMarkerNearTop(t, h)
		anchor := captureReaderAnchor(t, h)
		selected := selectReaderMarker(t, h)
		w := readerWitness{anchor: anchor, selected: selected, y: wantY}

		evictPredecessorRow(t, h, p)
		checkReaderPositionHeld(t, h, p, w)

		h.size = image.Pt(480, 600)
		h.settle()
		checkReaderPositionHeld(t, h, p, w)

		h.appendFreshOutput("t1")
		h.settle()
		if p.vp.Following() {
			t.Fatal("appending while detached restored following")
		}
		checkReaderPositionHeld(t, h, p, w)
		if len(p.placed) > stressPlaced {
			t.Fatalf("a detached frame placed %d rows, want at most %d", len(p.placed), stressPlaced)
		}

		copyReaderSelection(t, h, w.selected)
		h.click(jumpToLatestLabel(t, h))
		assertJumpedToLatest(t, h, p)
		h.expect("fresh output")
	})
}
