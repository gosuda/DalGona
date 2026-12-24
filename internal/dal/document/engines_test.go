package document

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/gosuda/marksani/diagram/d2"
	"github.com/gosuda/marksani/diagram/mermaid"
)

func TestPinnedDiagramAdaptersRender(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	d2SVG, err := (d2.Engine{}).SVG(ctx, []byte("a -> b"))
	if err != nil || !bytes.HasPrefix(d2SVG, []byte("<svg ")) {
		t.Fatalf("d2 SVG prefix = %.20q, err = %v", d2SVG, err)
	}
	mermaidSVG, err := (mermaid.Engine{}).SVG(ctx, []byte("flowchart LR\n a --> b"))
	if err != nil || !bytes.HasPrefix(mermaidSVG, []byte("<svg ")) {
		t.Fatalf("mermaid SVG prefix = %.20q, err = %v", mermaidSVG, err)
	}
}
