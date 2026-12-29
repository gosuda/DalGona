package event_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
)

func TestProvenanceEventsRoundTripAndFold(t *testing.T) {
	t.Parallel()
	ts := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	edit := event.EditApplied{
		SchemaVersion:   event.ProvenanceSchemaVersion,
		EditID:          "edit-1",
		ApplicationID:   "app-1",
		WorkspaceID:     "ws-1",
		RepoID:          "repo-1",
		OriginThreadID:  "thread-1",
		OriginTurnID:    "turn-1",
		OriginStartSeq:  4,
		OriginStartHash: digest,
		CallID:          "call-1",
		InvocationID:    digest,
		Tool:            "patch",
		Style:           "hashline",
		Outcome:         "complete",
		CommitState:     "complete",
		RecordedAt:      ts,
		Paths: []event.AppliedPath{{
			Path:            "a.txt",
			FileID:          "file-1",
			Op:              "update",
			PathState:       "after",
			Outcome:         "complete",
			ParentVersionID: "ver-0",
			ResultVersionID: "ver-1",
			PreSHA:          digest,
			PostSHA:         digest,
			TotalBytes:      12,
			CapturePolicy:   event.CaptureCaptured,
			Splices: []event.AppliedSplice{{
				BeforeOffset: 0,
				BeforeLen:    4,
				AfterOffset:  0,
				AfterLen:     6,
			}},
		}},
	}
	rawEdit, err := event.Encode(edit)
	if err != nil {
		t.Fatalf("Encode EditApplied: %v", err)
	}
	gotEdit, err := event.Decode(rawEdit)
	if err != nil {
		t.Fatalf("Decode EditApplied: %v", err)
	}
	if !reflect.DeepEqual(gotEdit, event.Event(edit)) {
		t.Fatalf("EditApplied mismatch:\ngot  %#v\nwant %#v", gotEdit, edit)
	}
	inherited := edit
	inherited.Inherited = true
	inherited.RecordedAt = ts.Add(time.Minute)
	if inherited.Fingerprint() != edit.Fingerprint() {
		t.Fatalf("Inherited Fingerprint() = %q, want %q", inherited.Fingerprint(), edit.Fingerprint())
	}

	alias := event.BlameAliasRecorded{
		SchemaVersion: event.ProvenanceSchemaVersion,
		AliasID:       "alias-1",
		WorkspaceID:   "ws-1",
		RepoID:        "repo-1",
		Kind:          event.AliasKindSquash,
		TargetCommit:  "deadbeef",
		SourceCommits: []string{"c1", "c2"},
		ParentCommits: []string{"base"},
		RecordedAt:    ts,
		Files: []event.AliasFileBinding{{
			Path:            "a.txt",
			FileID:          "file-1",
			Op:              "update",
			SourceVersionID: "ver-1",
			ResultVersionID: "ver-2",
			BlobSHA:         digest,
			CapturePolicy:   event.CaptureCaptured,
			TotalBytes:      12,
			SurvivingSpans: []event.AliasSurvivingSpan{{
				TargetStart:     0,
				TargetEnd:       12,
				SourceVersionID: "ver-1",
				SourceStart:     0,
				SourceEnd:       12,
				Ambiguous:       true,
				CandidateSourceRanges: []event.AliasSourceRange{
					{Start: 0, End: 4},
					{Start: 8, End: 12},
				},
			}},
		}},
	}
	rawAlias, err := event.Encode(alias)
	if err != nil {
		t.Fatalf("Encode BlameAliasRecorded: %v", err)
	}
	gotAlias, err := event.Decode(rawAlias)
	if err != nil {
		t.Fatalf("Decode BlameAliasRecorded: %v", err)
	}
	if !reflect.DeepEqual(gotAlias, event.Event(alias)) {
		t.Fatalf("BlameAliasRecorded mismatch:\ngot  %#v\nwant %#v", gotAlias, alias)
	}

	if _, ferr := foldEvents(t, event.SessionCreated{ID: "thread-1", Cwd: "/w", Model: "p/m", Approval: "auto", Sandbox: "workspace-write", Runner: "local"}, edit, alias); ferr != nil {
		t.Fatalf("fold provenance events: %v", ferr)
	}
}
