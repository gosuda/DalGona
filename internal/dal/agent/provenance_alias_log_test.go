package agent

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
)

func TestAppendAliasLogSerializesIndependentWriters(t *testing.T) {
	home := t.TempDir()
	const writers = 64
	start := make(chan struct{})
	errs := make(chan error, writers)
	var wg sync.WaitGroup
	for i := range writers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			alias := event.BlameAliasRecorded{
				SchemaVersion: event.ProvenanceSchemaVersion,
				AliasID:       fmt.Sprintf("alias-%03d", i),
				WorkspaceID:   "ws",
				Kind:          event.AliasKindCommit,
				TargetCommit:  "commit",
				Files:         []event.AliasFileBinding{{Path: "f.txt", Op: "update"}},
				RecordedAt:    time.Unix(1, 0).UTC(),
			}
			_, err := appendAliasLogRecord(home, alias)
			errs <- err
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("appendAliasLogRecord: %v", err)
		}
	}
	records, wm, err := replayAliasLog(home)
	if err != nil {
		t.Fatal(err)
	}
	if wm.Status != "ok" || len(records) != writers {
		t.Fatalf("alias log records=%d watermark=%+v, want %d ok records", len(records), wm, writers)
	}
}

func TestInferAliasTotalBytesUsesRecordedTargetLength(t *testing.T) {
	p := &provenanceProjection{}
	got := p.inferAliasTotalBytes(event.AliasFileBinding{
		BlobSHA:       "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		CapturePolicy: event.CaptureMasked,
		TotalBytes:    11,
		SurvivingSpans: []event.AliasSurvivingSpan{{
			TargetStart: 0, TargetEnd: 5, SourceStart: 0, SourceEnd: 5,
		}},
	})
	if got != 11 {
		t.Fatalf("inferAliasTotalBytes = %d, want recorded target length 11", got)
	}
}

func TestAppendNonOverlappingSpansPreservesUncoveredPieces(t *testing.T) {
	primary := []event.AliasSurvivingSpan{{
		TargetStart: 5, TargetEnd: 10, SourceVersionID: "primary", SourceStart: 15, SourceEnd: 20,
	}}
	parent := []event.AliasSurvivingSpan{{
		TargetStart: 0, TargetEnd: 20, SourceVersionID: "parent", SourceStart: 10, SourceEnd: 30,
	}}
	got := appendNonOverlappingSpans(primary, parent)
	if len(got) != 3 {
		t.Fatalf("appendNonOverlappingSpans len = %d, want 3: %+v", len(got), got)
	}
	want := []event.AliasSurvivingSpan{
		{TargetStart: 0, TargetEnd: 5, SourceVersionID: "parent", SourceStart: 10, SourceEnd: 15},
		{TargetStart: 5, TargetEnd: 10, SourceVersionID: "primary", SourceStart: 15, SourceEnd: 20},
		{TargetStart: 10, TargetEnd: 20, SourceVersionID: "parent", SourceStart: 20, SourceEnd: 30},
	}
	for i := range want {
		g, w := got[i], want[i]
		if g.TargetStart != w.TargetStart || g.TargetEnd != w.TargetEnd || g.SourceVersionID != w.SourceVersionID || g.SourceStart != w.SourceStart || g.SourceEnd != w.SourceEnd {
			t.Fatalf("span %d = %+v, want %+v (all %+v)", i, got[i], want[i], got)
		}
	}
}
