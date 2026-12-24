package figure

import (
	"context"
	"testing"
	"time"

	"github.com/gosuda/marksani"
)

func TestNewDefaultRendersMath(t *testing.T) {
	svc, err := NewDefault()
	if err != nil {
		t.Fatalf("NewDefault: %v", err)
	}
	defer func() {
		if closeErr := svc.Close(); closeErr != nil {
			t.Errorf("Close: %v", closeErr)
		}
	}()
	source := "x+1"
	ref := svc.Seal(SealRequest{
		Generation: "generation-1", DialectRevision: marksani.DialectRevision,
		Item: "item-1", Block: "block-1", Kind: KindMath,
		Inputs: RenderingInputs{}, Source: []byte(source),
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	result, err := svc.Fetch(ctx, ref)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if !result.OK() {
		t.Fatalf("Fetch reason=%q detail=%q, want success", result.Reason, result.Detail)
	}
	if len(result.PNG) == 0 {
		t.Fatal("PNG is empty")
	}
	requirePNG(t, result)
	if string(result.Source) != source {
		t.Fatalf("source = %q, want %q", result.Source, source)
	}
}
