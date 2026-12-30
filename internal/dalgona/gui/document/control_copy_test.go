package document

import (
	"context"
	"strings"
	"testing"
)

func TestSelectionShapesCopyStoredControlBytes(t *testing.T) {
	const controls = "bell\a back\b vt\v ff\f esc\x1b[31mred\x1b[0m del\x7f csi\u009b2J nul\x00 end"
	const marks = "\u202eright\u202c \u200f\u200e \u2066isolated\u2069 egg"
	const source = "Intro.\n\n" + controls + "\n\n" + marks + "\n\nClosing."
	d := markdown(t, "controls", source)
	const standIns = "<U+202E>right<U+202C> <U+200F><U+200E> <U+2066>isolated<U+2069> egg"
	if got := d.Block(2).Projection.Text; got != standIns {
		t.Fatalf("shown text %q, want %q", got, standIns)
	}
	scope := NewScope("local", "thread-1")
	if _, err := scope.Put(d); err != nil {
		t.Fatal(err)
	}
	for _, shape := range []struct{ name, from, to string }{
		{"inside the control block", "back", "nul\x00"},
		{"into the control block", "Intro", "ff\f"},
		{"out of the control block", "nul", "right"},
		{"one mark to the next", "\u202e", "\u202c"},
		{"across adjacent marks", "\u200f", "\u2069"},
		{"whole message", "Intro", "Closing."},
	} {
		start, end := strings.Index(source, shape.from), strings.Index(source, shape.to)+len(shape.to)
		forward := Selection{Anchor: positionAt(t, d, shape.from, 0, After), Focus: positionAt(t, d, shape.to, len(shape.to), Before)}
		for _, sel := range []Selection{forward, {Anchor: forward.Focus, Focus: forward.Anchor}} {
			got, err := scope.Copy(context.Background(), sel, &pages{})
			if err != nil || got != source[start:end] {
				t.Errorf("%s: copied %q, %v; want %q", shape.name, got, err, source[start:end])
			}
		}
	}
}
