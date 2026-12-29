package journal_test

import (
	"reflect"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/journal"
)

func TestAppendRecordsAndReplayRecordsRoundTripHashes(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store, err := journal.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if got := store.Dir(); got != dir {
		t.Fatalf("Dir() = %q, want %q", got, dir)
	}
	head, hashes, err := store.AppendRecords(
		t.Context(),
		"s1",
		[]byte(`{"type":"session.created","id":"s1"}`),
		[]byte(`{"type":"turn.started","turn_id":"t1"}`),
	)
	if err != nil {
		t.Fatalf("AppendRecords: %v", err)
	}
	if head != 2 || len(hashes) != 2 {
		t.Fatalf("head=%d hashes=%v, want 2 hashes", head, hashes)
	}
	var gotSeqs []uint64
	var gotHashes []string
	if err := store.ReplayRecords("s1", func(seq uint64, hash string, _ []byte) error {
		gotSeqs = append(gotSeqs, seq)
		gotHashes = append(gotHashes, hash)
		return nil
	}); err != nil {
		t.Fatalf("ReplayRecords: %v", err)
	}
	if !reflect.DeepEqual(gotSeqs, []uint64{1, 2}) {
		t.Fatalf("seqs = %v, want [1 2]", gotSeqs)
	}
	if !reflect.DeepEqual(gotHashes, hashes) {
		t.Fatalf("replayed hashes = %v, want %v", gotHashes, hashes)
	}
}
