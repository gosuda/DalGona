package state

import (
	"testing"

	"github.com/gosuda/marksani"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func fragment(idx, count, total int, payload string) rpc.DocumentFragment {
	return rpc.DocumentFragment{
		SchemaVersion: rpc.DocumentSchemaVersion, ThreadID: "th", ItemID: "it1", Generation: "it1",
		DialectRevision: marksani.DialectRevision, Transaction: "it1:1", Method: rpc.MethodDocumentPatch,
		Index: idx, Count: count, Total: total, Payload: []byte(payload),
	}
}

func TestFragmentsAssembleInOrder(t *testing.T) {
	var f fragments
	body := `{"hello":"world"}`
	parts := []string{body[:5], body[5:11], body[11:]}
	for i, part := range parts {
		result, err := f.Add(fragment(i, len(parts), len(body), part))
		if err != nil {
			t.Fatal(err)
		}
		if result.Done != (i == len(parts)-1) {
			t.Fatalf("fragment %d done=%v", i, result.Done)
		}
		if result.Done && (string(result.Payload) != body || result.Method != rpc.MethodDocumentPatch) {
			t.Fatalf("payload = %q method %q", result.Payload, result.Method)
		}
	}
}

func TestFragmentsRejectOutOfOrderDuplicateAndSwap(t *testing.T) {
	var f fragments
	if _, err := f.Add(fragment(1, 3, 10, "ab")); err == nil {
		t.Fatal("out-of-order first fragment accepted")
	}
	if _, err := f.Add(fragment(0, 3, 10, "ab")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Add(fragment(0, 3, 10, "ab")); err == nil {
		t.Fatal("duplicate fragment accepted")
	}
	if f.Pending() {
		t.Fatal("transaction still pending after duplicate")
	}
	if _, err := f.Add(fragment(0, 3, 10, "ab")); err != nil {
		t.Fatal(err)
	}
	other := fragment(1, 3, 10, "cd")
	other.Transaction = "it1:2"
	if _, err := f.Add(other); err == nil {
		t.Fatal("transaction swap accepted")
	}
	if f.Pending() {
		t.Fatal("transaction still pending after swap")
	}
}
