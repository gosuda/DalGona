package rpc

import "testing"

func TestBlameSchemasValidateEncodedPayloads(t *testing.T) {
	t.Parallel()
	one := 1
	origin := BlameOriginRef{
		ThreadID: "t-1", TurnID: "turn-1", StartSeq: 10,
		StartHash: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", CallID: "c-1",
	}
	cases := []struct {
		schema string
		msg    Encoder
	}{
		{"dalgona.blame.query.params.json", BlameQueryParams{WorkspaceRoot: "/w", Path: "a.go", StartLine: &one, EndLine: &one}},
		{"dalgona.blame.query.result.json", sampleBlameQueryResult(origin)},
		{"dalgona.change.read.params.json", ChangeReadParams{ApplicationID: "app-1", StartSeq: 10}},
		{"dalgona.change.read.result.json", sampleChangeReadResult(origin)},
		{"dalgona.blame.context.read.params.json", BlameContextReadParams{ApplicationID: "app-1", IncludePrompt: true, MaxBytes: 256}},
		{"dalgona.blame.context.read.result.json", sampleBlameContextResult(origin)},
		{"dalgona.blame.status.params.json", BlameStatusParams{WorkspaceRoot: "/w"}},
		{"dalgona.blame.status.result.json", sampleBlameStatusResult()},
		{"dalgona.blame.alias.record.params.json", sampleBlameAliasParams()},
		{"dalgona.blame.alias.record.result.json", sampleBlameAliasResult()},
	}
	for _, tc := range cases {
		raw, err := Marshal(tc.msg)
		if err != nil {
			t.Fatalf("Marshal(%s): %v", tc.schema, err)
		}
		if verr := validateDalgona(t, tc.schema, raw); verr != nil {
			t.Fatalf("validateDalgona(%s, %s): %v", tc.schema, raw, verr)
		}
	}
}

func sampleBlameQueryResult(origin BlameOriginRef) BlameQueryResult {
	return BlameQueryResult{
		SchemaVersion: 1, WorkspaceID: "ws-1", RepoID: "repo-1", TargetKind: "working_tree",
		Path: "a.go", FileID: "file-1", VersionID: "ver-1", ContentSHA: "abc",
		TotalBytes: 12, TotalLines: 1, ValidUTF8: true, LineEnding: "lf",
		HasFinalNewline: true, CapturePolicy: "captured",
		Spans: []BlameSpan{{
			StartByte: 0, EndByte: 12, StartLine: 1, EndLine: 1, State: "exact", Evidence: "splice_lineage",
			SourceVersionID: "ver-1",
			Attributions: []BlameAttribution{{
				EditID: "edit-1", ApplicationID: "app-1", Tool: "patch", Style: "replace", Outcome: "complete", Origin: origin,
			}},
		}},
	}
}

func sampleChangeReadResult(origin BlameOriginRef) ChangeReadResult {
	return ChangeReadResult{
		SchemaVersion: 1, EditID: "edit-1", ApplicationID: "app-1", WorkspaceID: "ws-1",
		Origin: origin, Tool: "patch", Style: "replace", Outcome: "complete",
		CommitState: "complete", Installed: true, RecordedAt: "2026-12-28T10:00:00Z",
		Paths: []ChangePathDetail{{
			Path: "a.go", FileID: "file-1", Op: "create", PathState: "after", Installed: true,
			Outcome: "complete", ResultVersionID: "ver-1", PostSHA: "abc", TotalBytes: 12,
			CapturePolicy: "captured", Splices: []BlameByteSplice{{BeforeOffset: 0, BeforeLen: 0, AfterOffset: 0, AfterLen: 12}},
		}},
	}
}

func sampleBlameContextResult(origin BlameOriginRef) BlameContextReadResult {
	return BlameContextReadResult{
		SchemaVersion: 1, EditID: "edit-1", ApplicationID: "app-1", WorkspaceID: "ws-1",
		Origin:      origin,
		PromptRef:   BlamePromptRef{ThreadID: "t-1", TurnID: "turn-1", Seq: 3, Available: true, Bytes: 10, Text: "add func a"},
		PlanRef:     BlamePlanRef{ThreadID: "t-1", Available: false, ItemCount: 0},
		ToolCallRef: BlameToolCallRef{ThreadID: "t-1", CallID: "c-1", Tool: "patch", StartSeq: 10, Outcome: "complete"},
		Diffs:       []BlameDiffEntry{{Path: "a.go", Op: "create", CapturePolicy: "captured", Diff: "+package a\n"}},
	}
}

func sampleBlameStatusResult() BlameStatusResult {
	return BlameStatusResult{
		SchemaVersion: 1, WorkspaceID: "ws-1", ThreadCount: 1, EditCount: 1,
		ApplicationCount: 1, InstalledApplicationCount: 1, VersionCount: 1, FileCount: 1,
		Threads:        []BlameThreadWatermark{{ThreadID: "t-1", Status: "ok", HeadSeq: 14, VerifiedSeq: 14}},
		AliasWatermark: BlameAliasWatermark{Status: "ok", VerifiedSeq: 1, AliasCount: 1},
	}
}

func sampleBlameAliasParams() BlameAliasRecordParams {
	return BlameAliasRecordParams{
		WorkspaceRoot: "/w", Kind: "squash", TargetCommit: "c-2", SourceCommits: []string{"c-1"},
		Files: []BlameAliasFileInput{{
			Path: "a.go", Content: "package a\n",
			Sources: []BlameAliasSourceInput{{Commit: "c-1", Content: "package a\n"}},
		}},
	}
}

func sampleBlameAliasResult() BlameAliasRecordResult {
	return BlameAliasRecordResult{
		SchemaVersion: 1, AliasID: "alias-1", WorkspaceID: "ws-1", Kind: "squash",
		TargetCommit: "c-2", Replayed: false,
		Files: []BlameAliasFileResult{{
			Path: "a.go", FileID: "file-1", Op: "update", ResultVersionID: "ver-2",
			CapturePolicy: "captured", SurvivingCount: 1,
		}},
	}
}
