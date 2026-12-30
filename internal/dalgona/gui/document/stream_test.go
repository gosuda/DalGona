package document

import (
	"math/rand/v2"
	"strings"
	"testing"
)

func openMarkdown(t *testing.T, item, source string) *Document {
	t.Helper()
	d, err := New(Header{Identity: committed(t, item), Format: FormatNotice, Open: true}, source)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func appendAll(t *testing.T, d *Document, chunks ...string) *Document {
	t.Helper()
	for _, chunk := range chunks {
		next, _, err := d.Append(chunk)
		if err != nil {
			t.Fatal(err)
		}
		d = next
	}
	return d
}

func blockShape(d *Document) []Block {
	out := make([]Block, d.Len())
	for i := range out {
		out[i] = d.Block(i)
	}
	return out
}

func splitRandomly(r *rand.Rand, source string) []string {
	var out []string
	for len(source) > 0 {
		n := r.IntN(len(source)) + 1
		for n < len(source) && !utf8Start(source[n]) {
			n++
		}
		out = append(out, source[:n])
		source = source[n:]
	}
	return out
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

func TestPublishRejectsAnotherThread(t *testing.T) {
	state := NewState(NewScope("local", "thread-1"))
	d := openMarkdown(t, "x", "text")
	if _, err := state.Scope.Put(d); err != nil {
		t.Fatal(err)
	}
	other, _ := Committed("local", "thread-2", "turn-1", "x")
	foreign, _ := New(Header{Identity: other, Format: FormatReplica}, "other")
	if _, err := state.Scope.Put(foreign); err == nil {
		t.Fatal("scope accepted a document from another thread")
	}
	next, change, _ := d.Append(" more")
	change.To = other
	if err := state.Publish(change, next); err == nil {
		t.Fatal("publish accepted a change for another identity")
	}
	if doc, _ := state.Scope.Loaded(0); doc.Source() != "text" {
		t.Fatalf("rejected change altered the document: %q", doc.Source())
	}
}

func TestReplaceMapsSurvivingAndRemovedPositions(t *testing.T) {
	d, err := New(Header{Identity: committed(t, "replace"), Format: FormatNotice}, "keep one\n\ndrop this\n\nkeep two")
	if err != nil {
		t.Fatal(err)
	}
	one, _ := d.Position(strings.Index(d.Source(), "one"), After)
	two, _ := d.Position(strings.Index(d.Source(), "two"), After)
	removedStart, _ := d.Position(strings.Index(d.Source(), "this"), After)
	removedEnd, _ := d.Position(strings.Index(d.Source(), "this")+3, Before)
	state := NewState(NewScope("local", "thread-1"))
	if _, err := state.Scope.Put(d); err != nil {
		t.Fatal(err)
	}
	state.Selection, state.Selected = Selection{Anchor: removedStart, Focus: removedEnd}, true
	state.Anchor, state.Anchored = Anchor{Position: one, Displacement: -4}, true

	next, change, replaceErr := d.Replace("intro\n\nkeep one\n\nkeep two")
	if replaceErr != nil {
		t.Fatal(replaceErr)
	}
	if publishErr := state.Publish(change, next); publishErr != nil {
		t.Fatal(publishErr)
	}
	checkSurvivingPositions(t, state, next, change, two)
	checkRemovedPositions(t, next, change, removedStart, removedEnd)
	checkMovedBlockRemapped(t, d, next, change)
}

func checkSurvivingPositions(t *testing.T, state *State, next *Document, change Change, two Position) {
	t.Helper()
	if got := state.Anchor.Position.Offset; got != strings.Index(next.Source(), "one") {
		t.Fatalf("scroll anchor inside surviving text moved to %d", got)
	}
	if mapped, _ := next.Remap(change, two); mapped.Offset != strings.Index(next.Source(), "two") {
		t.Fatalf("surviving position moved to %d", mapped.Offset)
	}
	if text, _ := next.Text(state.Selection.Anchor, state.Selection.Focus); text != "" {
		t.Fatalf("selection inside removed text now selects %q", text)
	}
}

func checkRemovedPositions(t *testing.T, next *Document, change Change, removedStart, removedEnd Position) {
	t.Helper()
	before, _ := next.Remap(change, removedEnd)
	after, _ := next.Remap(change, removedStart)
	if before.Offset != 16 || after.Offset != 16 {
		t.Fatalf("removed positions moved to %d and %d", before.Offset, after.Offset)
	}
}

func checkMovedBlockRemapped(t *testing.T, d, next *Document, change Change) {
	t.Helper()
	found := false
	for _, k := range change.Keys {
		if k.From.Span.Start == 0 && k.To.Span.Start == 0 {
			found = true
		}
	}
	if !found {
		t.Fatalf("moved block key was not remapped: %+v", change.Keys)
	}
}
