package document

import (
	"strings"
	"testing"
)

func TestFencedCodeCopiesOriginalBidiControl(t *testing.T) {
	const body = "x := \"a\u202eb\"\n"
	d := markdown(t, "bidi-copy", "```go\n"+body+"```\n")
	if !strings.Contains(d.Block(0).Projection.Text, "<U+202E>") {
		t.Fatal("bidi control is not visible in the projection")
	}
	var out strings.Builder
	if err := d.WriteSource(0, &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != body {
		t.Errorf("source = %q, want %q", out.String(), body)
	}
	start, err := d.Start()
	if err != nil {
		t.Fatal(err)
	}
	end, err := d.End()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := d.Text(start, end); err != nil || got != body {
		t.Errorf("selection = %q, %v, want %q", got, err, body)
	}
}

func TestClosedContainerFigureGetsFinalKey(t *testing.T) {
	for _, source := range []string{
		"- ```mermaid\n  graph LR\n  A-->B\n  ```\n",
		"> ```mermaid\n> graph LR\n> A-->B\n> ```\n",
	} {
		d, err := New(Header{Identity: committed(t, "container-figure"), Format: FormatMarkdown, Open: true}, source)
		if err != nil {
			t.Fatal(err)
		}
		if d.Len() != 1 || d.Block(0).Kind != KindFigure || d.Block(0).Key.Provisional {
			t.Errorf("expected one final figure for %q", source)
		}
	}
}
