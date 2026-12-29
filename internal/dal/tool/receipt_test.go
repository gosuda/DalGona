package tool

import (
	"bytes"
	"testing"
)

func TestDiffByteSplicesPreservesSeparatedInsertionPositions(t *testing.T) {
	before := []byte("A\nB\nC\n")
	after := []byte("X\nA\nB\nY\nC\nZ\n")
	splices := DiffByteSplices(before, after)
	if !VerifyByteSplices(before, after, splices) {
		t.Fatalf("splices do not reconstruct after: %+v", splices)
	}
	for _, sp := range splices {
		if sp.Deleted != 0 {
			t.Fatalf("insert-only edit deleted bytes: %+v", splices)
		}
	}
	var rebuilt bytes.Buffer
	cursor := 0
	for _, sp := range splices {
		rebuilt.Write(before[cursor:sp.Offset])
		afterPos := rebuilt.Len()
		rebuilt.Write(after[afterPos : afterPos+sp.Inserted])
		cursor = sp.Offset
	}
	rebuilt.Write(before[cursor:])
	if !bytes.Equal(rebuilt.Bytes(), after) {
		t.Fatalf("rebuilt %q, want %q", rebuilt.Bytes(), after)
	}
	if len(splices) < 3 {
		t.Fatalf("separated insertions collapsed: %+v", splices)
	}
}
