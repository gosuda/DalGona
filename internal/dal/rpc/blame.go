package rpc

import "encoding/json/jsontext"

const (
	MethodBlameQuery       = "dalgona/blame/query"
	MethodChangeRead       = "dalgona/change/read"
	MethodBlameContextRead = "dalgona/blame/context/read"
	MethodBlameStatus      = "dalgona/blame/status"
	MethodBlameAliasRecord = "dalgona/blame/alias/record"
)

type (
	BlameOriginRef struct {
		ThreadID     string `json:"threadId"`
		TurnID       string `json:"turnId,omitzero"`
		StartSeq     uint64 `json:"startSeq,omitzero"`
		StartHash    string `json:"startHash,omitzero"`
		CallID       string `json:"callId,omitzero"`
		InvocationID string `json:"invocationId,omitzero"`
	}
	BlameAttribution struct {
		EditID        string         `json:"editId"`
		ApplicationID string         `json:"applicationId"`
		Tool          string         `json:"tool"`
		Style         string         `json:"style,omitzero"`
		Outcome       string         `json:"outcome"`
		Origin        BlameOriginRef `json:"origin"`
	}
	BlameSpan struct {
		StartByte       int                `json:"startByte"`
		EndByte         int                `json:"endByte"`
		StartLine       int                `json:"startLine,omitzero"`
		EndLine         int                `json:"endLine,omitzero"`
		State           string             `json:"state"`
		Evidence        string             `json:"evidence"`
		Reason          string             `json:"reason,omitzero"`
		Attributions    []BlameAttribution `json:"attributions,omitzero"`
		SourceVersionID string             `json:"sourceVersionId,omitzero"`
	}
	BlameQueryParams struct {
		WorkspaceRoot string `json:"workspaceRoot,omitzero"`
		ThreadID      string `json:"threadId,omitzero"`
		Path          string `json:"path,omitzero"`
		VersionID     string `json:"versionId,omitzero"`
		Commit        string `json:"commit,omitzero"`
		ExpectedSHA   string `json:"expectedSha,omitzero"`
		StartByte     *int   `json:"startByte,omitzero"`
		EndByte       *int   `json:"endByte,omitzero"`
		StartLine     *int   `json:"startLine,omitzero"`
		EndLine       *int   `json:"endLine,omitzero"`
	}
	BlameQueryResult struct {
		SchemaVersion   int         `json:"schemaVersion"`
		WorkspaceID     string      `json:"workspaceId"`
		RepoID          string      `json:"repoId,omitzero"`
		TargetKind      string      `json:"targetKind"`
		Path            string      `json:"path"`
		FileID          string      `json:"fileId,omitzero"`
		VersionID       string      `json:"versionId,omitzero"`
		Commit          string      `json:"commit,omitzero"`
		ContentSHA      string      `json:"contentSha,omitzero"`
		TotalBytes      int         `json:"totalBytes"`
		TotalLines      int         `json:"totalLines"`
		ValidUTF8       bool        `json:"validUtf8"`
		LineEnding      string      `json:"lineEnding"`
		HasFinalNewline bool        `json:"hasFinalNewline"`
		CapturePolicy   string      `json:"capturePolicy"`
		Spans           []BlameSpan `json:"spans"`
	}
	BlameByteSplice struct {
		BeforeOffset int `json:"beforeOffset"`
		BeforeLen    int `json:"beforeLen"`
		AfterOffset  int `json:"afterOffset"`
		AfterLen     int `json:"afterLen"`
	}
	ChangePathDetail struct {
		Path            string            `json:"path"`
		FromPath        string            `json:"fromPath,omitzero"`
		FileID          string            `json:"fileId,omitzero"`
		Op              string            `json:"op"`
		PathState       string            `json:"pathState"`
		Installed       bool              `json:"installed"`
		Outcome         string            `json:"outcome,omitzero"`
		ParentVersionID string            `json:"parentVersionId,omitzero"`
		ResultVersionID string            `json:"resultVersionId,omitzero"`
		PreSHA          string            `json:"preSha,omitzero"`
		PostSHA         string            `json:"postSha,omitzero"`
		ObservedSHA     string            `json:"observedSha,omitzero"`
		TotalBytes      int               `json:"totalBytes"`
		CapturePolicy   string            `json:"capturePolicy"`
		Splices         []BlameByteSplice `json:"splices,omitzero"`
	}
	ChangeReadParams struct {
		ApplicationID string `json:"applicationId,omitzero"`
		EditID        string `json:"editId,omitzero"`
		ThreadID      string `json:"threadId,omitzero"`
		CallID        string `json:"callId,omitzero"`
		StartSeq      uint64 `json:"startSeq,omitzero"`
	}
	ChangeReadResult struct {
		SchemaVersion         int                `json:"schemaVersion"`
		EditID                string             `json:"editId"`
		ApplicationID         string             `json:"applicationId"`
		WorkspaceID           string             `json:"workspaceId"`
		RepoID                string             `json:"repoId,omitzero"`
		Origin                BlameOriginRef     `json:"origin"`
		Tool                  string             `json:"tool"`
		Style                 string             `json:"style,omitzero"`
		Outcome               string             `json:"outcome"`
		CommitState           string             `json:"commitState"`
		Installed             bool               `json:"installed"`
		Legacy                bool               `json:"legacy,omitzero"`
		Interference          string             `json:"interference,omitzero"`
		SupersededBy          string             `json:"supersededBy,omitzero"`
		RestoresApplicationID string             `json:"restoresApplicationId,omitzero"`
		RecordedAt            string             `json:"recordedAt,omitzero"`
		Paths                 []ChangePathDetail `json:"paths"`
	}
	BlameTodoItem struct {
		Text   string `json:"text"`
		Status string `json:"status"`
	}
	BlamePromptRef struct {
		ThreadID  string `json:"threadId,omitzero"`
		TurnID    string `json:"turnId,omitzero"`
		ItemID    string `json:"itemId,omitzero"`
		Seq       uint64 `json:"seq,omitzero"`
		Hash      string `json:"hash,omitzero"`
		Kind      string `json:"kind,omitzero"`
		Available bool   `json:"available"`
		Bytes     int    `json:"bytes"`
		Truncated bool   `json:"truncated,omitzero"`
		Text      string `json:"text,omitzero"`
	}
	BlamePlanRef struct {
		ThreadID  string          `json:"threadId,omitzero"`
		TurnID    string          `json:"turnId,omitzero"`
		CallID    string          `json:"callId,omitzero"`
		Seq       uint64          `json:"seq,omitzero"`
		Hash      string          `json:"hash,omitzero"`
		Available bool            `json:"available"`
		ItemCount int             `json:"itemCount"`
		Truncated bool            `json:"truncated,omitzero"`
		Items     []BlameTodoItem `json:"items,omitzero"`
	}
	BlameToolCallRef struct {
		ThreadID      string `json:"threadId"`
		TurnID        string `json:"turnId,omitzero"`
		CallID        string `json:"callId,omitzero"`
		Tool          string `json:"tool"`
		Style         string `json:"style,omitzero"`
		StartSeq      uint64 `json:"startSeq,omitzero"`
		StartHash     string `json:"startHash,omitzero"`
		CompletedSeq  uint64 `json:"completedSeq,omitzero"`
		CompletedHash string `json:"completedHash,omitzero"`
		Outcome       string `json:"outcome"`
	}
	BlameDiffEntry struct {
		Path          string `json:"path"`
		Op            string `json:"op"`
		CapturePolicy string `json:"capturePolicy"`
		Withheld      bool   `json:"withheld,omitzero"`
		Unavailable   bool   `json:"unavailable,omitzero"`
		Truncated     bool   `json:"truncated,omitzero"`
		Diff          string `json:"diff,omitzero"`
	}
	BlameContextReadParams struct {
		ApplicationID string `json:"applicationId,omitzero"`
		EditID        string `json:"editId,omitzero"`
		IncludePrompt bool   `json:"includePrompt,omitzero"`
		IncludePlan   bool   `json:"includePlan,omitzero"`
		IncludeDiff   bool   `json:"includeDiff,omitzero"`
		MaxBytes      int    `json:"maxBytes,omitzero"`
	}
	BlameContextReadResult struct {
		SchemaVersion int              `json:"schemaVersion"`
		EditID        string           `json:"editId"`
		ApplicationID string           `json:"applicationId"`
		WorkspaceID   string           `json:"workspaceId"`
		RepoID        string           `json:"repoId,omitzero"`
		Origin        BlameOriginRef   `json:"origin"`
		PromptRef     BlamePromptRef   `json:"promptRef"`
		PlanRef       BlamePlanRef     `json:"planRef"`
		ToolCallRef   BlameToolCallRef `json:"toolCallRef"`
		Diffs         []BlameDiffEntry `json:"diffs,omitzero"`
	}
	BlameThreadWatermark struct {
		ThreadID     string `json:"threadId"`
		Status       string `json:"status"`
		HeadSeq      uint64 `json:"headSeq"`
		VerifiedSeq  uint64 `json:"verifiedSeq"`
		VerifiedHash string `json:"verifiedHash,omitzero"`
		DamagedSeq   uint64 `json:"damagedSeq,omitzero"`
	}
	BlameAliasWatermark struct {
		Status       string `json:"status"`
		VerifiedSeq  uint64 `json:"verifiedSeq"`
		VerifiedHash string `json:"verifiedHash,omitzero"`
		DamagedSeq   uint64 `json:"damagedSeq,omitzero"`
		AliasCount   int    `json:"aliasCount"`
	}
	BlameStatusParams struct {
		WorkspaceRoot string `json:"workspaceRoot,omitzero"`
		ThreadID      string `json:"threadId,omitzero"`
	}
	BlameStatusResult struct {
		SchemaVersion             int                    `json:"schemaVersion"`
		WorkspaceID               string                 `json:"workspaceId,omitzero"`
		RepoID                    string                 `json:"repoId,omitzero"`
		ThreadCount               int                    `json:"threadCount"`
		DamagedThreadCount        int                    `json:"damagedThreadCount"`
		EditCount                 int                    `json:"editCount"`
		ApplicationCount          int                    `json:"applicationCount"`
		InstalledApplicationCount int                    `json:"installedApplicationCount"`
		LegacyApplicationCount    int                    `json:"legacyApplicationCount"`
		VersionCount              int                    `json:"versionCount"`
		FileCount                 int                    `json:"fileCount"`
		AliasCount                int                    `json:"aliasCount"`
		ExcludedPathCount         int                    `json:"excludedPathCount"`
		Threads                   []BlameThreadWatermark `json:"threads"`
		AliasWatermark            BlameAliasWatermark    `json:"aliasWatermark"`
	}
	BlameAliasSourceInput struct {
		Commit    string `json:"commit,omitzero"`
		Path      string `json:"path,omitzero"`
		VersionID string `json:"versionId,omitzero"`
		Content   string `json:"content,omitzero"`
	}
	BlameAliasFileInput struct {
		Path            string                  `json:"path"`
		FromPath        string                  `json:"fromPath,omitzero"`
		Op              string                  `json:"op,omitzero"`
		SourceVersionID string                  `json:"sourceVersionId,omitzero"`
		BlobSHA         string                  `json:"blobSha,omitzero"`
		Content         string                  `json:"content,omitzero"`
		Sources         []BlameAliasSourceInput `json:"sources,omitzero"`
	}
	BlameAliasRecordParams struct {
		WorkspaceRoot string                `json:"workspaceRoot,omitzero"`
		ThreadID      string                `json:"threadId,omitzero"`
		AliasID       string                `json:"aliasId,omitzero"`
		Kind          string                `json:"kind"`
		TargetCommit  string                `json:"targetCommit"`
		SourceCommits []string              `json:"sourceCommits,omitzero"`
		ParentCommits []string              `json:"parentCommits,omitzero"`
		Files         []BlameAliasFileInput `json:"files"`
	}
	BlameAliasFileResult struct {
		Path            string `json:"path"`
		FromPath        string `json:"fromPath,omitzero"`
		FileID          string `json:"fileId,omitzero"`
		Op              string `json:"op"`
		SourceVersionID string `json:"sourceVersionId,omitzero"`
		ResultVersionID string `json:"resultVersionId,omitzero"`
		BlobSHA         string `json:"blobSha,omitzero"`
		CapturePolicy   string `json:"capturePolicy"`
		SurvivingCount  int    `json:"survivingCount"`
	}
	BlameAliasRecordResult struct {
		SchemaVersion int                    `json:"schemaVersion"`
		AliasID       string                 `json:"aliasId"`
		WorkspaceID   string                 `json:"workspaceId"`
		RepoID        string                 `json:"repoId,omitzero"`
		Kind          string                 `json:"kind"`
		TargetCommit  string                 `json:"targetCommit"`
		Replayed      bool                   `json:"replayed"`
		Files         []BlameAliasFileResult `json:"files"`
	}
)

func encodeUint64(o *Writer, name string, value uint64) {
	o.Key(name)
	o.Token(jsontext.Uint(value))
}

func encodeOptUint64(o *Writer, name string, value uint64) {
	if value != 0 {
		encodeUint64(o, name, value)
	}
}

func encodeOptIntPtr(o *Writer, name string, value *int) {
	if value != nil {
		o.Int(name, int64(*value))
	}
}

func (r BlameOriginRef) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, r) }

func (r BlameOriginRef) Encode(o *Writer) {
	o.Open()
	o.Str("threadId", r.ThreadID)
	o.OptStr("turnId", r.TurnID)
	encodeOptUint64(o, "startSeq", r.StartSeq)
	o.OptStr("startHash", r.StartHash)
	o.OptStr("callId", r.CallID)
	o.OptStr("invocationId", r.InvocationID)
	o.Close()
}

func (a BlameAttribution) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, a) }

func (a BlameAttribution) Encode(o *Writer) {
	o.Open()
	o.Str("editId", a.EditID)
	o.Str("applicationId", a.ApplicationID)
	o.Str("tool", a.Tool)
	o.OptStr("style", a.Style)
	o.Str("outcome", a.Outcome)
	o.Key("origin")
	a.Origin.Encode(o)
	o.Close()
}

func (s BlameSpan) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, s) }

func (s BlameSpan) Encode(o *Writer) {
	o.Open()
	o.Int("startByte", int64(s.StartByte))
	o.Int("endByte", int64(s.EndByte))
	encodeOptInt(o, "startLine", int64(s.StartLine))
	encodeOptInt(o, "endLine", int64(s.EndLine))
	o.Str("state", s.State)
	o.Str("evidence", s.Evidence)
	o.OptStr("reason", s.Reason)
	if len(s.Attributions) > 0 {
		encodeSlice(o, "attributions", s.Attributions)
	}
	o.OptStr("sourceVersionId", s.SourceVersionID)
	o.Close()
}

func (p BlameQueryParams) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, p) }

func (p BlameQueryParams) Encode(o *Writer) {
	o.Open()
	o.OptStr("workspaceRoot", p.WorkspaceRoot)
	o.OptStr("threadId", p.ThreadID)
	o.OptStr("path", p.Path)
	o.OptStr("versionId", p.VersionID)
	o.OptStr("commit", p.Commit)
	o.OptStr("expectedSha", p.ExpectedSHA)
	encodeOptIntPtr(o, "startByte", p.StartByte)
	encodeOptIntPtr(o, "endByte", p.EndByte)
	encodeOptIntPtr(o, "startLine", p.StartLine)
	encodeOptIntPtr(o, "endLine", p.EndLine)
	o.Close()
}

func (r BlameQueryResult) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, r) }

func (r BlameQueryResult) Encode(o *Writer) {
	o.Open()
	o.Int("schemaVersion", int64(r.SchemaVersion))
	o.Str("workspaceId", r.WorkspaceID)
	o.OptStr("repoId", r.RepoID)
	o.Str("targetKind", r.TargetKind)
	o.Str("path", r.Path)
	o.OptStr("fileId", r.FileID)
	o.OptStr("versionId", r.VersionID)
	o.OptStr("commit", r.Commit)
	o.OptStr("contentSha", r.ContentSHA)
	o.Int("totalBytes", int64(r.TotalBytes))
	o.Int("totalLines", int64(r.TotalLines))
	o.Bool("validUtf8", r.ValidUTF8)
	o.Str("lineEnding", r.LineEnding)
	o.Bool("hasFinalNewline", r.HasFinalNewline)
	o.Str("capturePolicy", r.CapturePolicy)
	encodeSlice(o, "spans", r.Spans)
	o.Close()
}

func (s BlameByteSplice) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, s) }

func (s BlameByteSplice) Encode(o *Writer) {
	o.Open()
	o.Int("beforeOffset", int64(s.BeforeOffset))
	o.Int("beforeLen", int64(s.BeforeLen))
	o.Int("afterOffset", int64(s.AfterOffset))
	o.Int("afterLen", int64(s.AfterLen))
	o.Close()
}

func (d ChangePathDetail) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, d) }

func (d ChangePathDetail) Encode(o *Writer) {
	o.Open()
	o.Str("path", d.Path)
	o.OptStr("fromPath", d.FromPath)
	o.OptStr("fileId", d.FileID)
	o.Str("op", d.Op)
	o.Str("pathState", d.PathState)
	o.Bool("installed", d.Installed)
	o.OptStr("outcome", d.Outcome)
	o.OptStr("parentVersionId", d.ParentVersionID)
	o.OptStr("resultVersionId", d.ResultVersionID)
	o.OptStr("preSha", d.PreSHA)
	o.OptStr("postSha", d.PostSHA)
	o.OptStr("observedSha", d.ObservedSHA)
	o.Int("totalBytes", int64(d.TotalBytes))
	o.Str("capturePolicy", d.CapturePolicy)
	if len(d.Splices) > 0 {
		encodeSlice(o, "splices", d.Splices)
	}
	o.Close()
}

func (p ChangeReadParams) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, p) }

func (p ChangeReadParams) Encode(o *Writer) {
	o.Open()
	o.OptStr("applicationId", p.ApplicationID)
	o.OptStr("editId", p.EditID)
	o.OptStr("threadId", p.ThreadID)
	o.OptStr("callId", p.CallID)
	encodeOptUint64(o, "startSeq", p.StartSeq)
	o.Close()
}

func (r ChangeReadResult) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, r) }

func (r ChangeReadResult) Encode(o *Writer) {
	o.Open()
	o.Int("schemaVersion", int64(r.SchemaVersion))
	o.Str("editId", r.EditID)
	o.Str("applicationId", r.ApplicationID)
	o.Str("workspaceId", r.WorkspaceID)
	o.OptStr("repoId", r.RepoID)
	o.Key("origin")
	r.Origin.Encode(o)
	o.Str("tool", r.Tool)
	o.OptStr("style", r.Style)
	o.Str("outcome", r.Outcome)
	o.Str("commitState", r.CommitState)
	o.Bool("installed", r.Installed)
	encodeOptBool(o, "legacy", r.Legacy)
	o.OptStr("interference", r.Interference)
	o.OptStr("supersededBy", r.SupersededBy)
	o.OptStr("restoresApplicationId", r.RestoresApplicationID)
	o.OptStr("recordedAt", r.RecordedAt)
	encodeSlice(o, "paths", r.Paths)
	o.Close()
}

func (t BlameTodoItem) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, t) }

func (t BlameTodoItem) Encode(o *Writer) {
	o.Open()
	o.Str("text", t.Text)
	o.Str("status", t.Status)
	o.Close()
}

func (r BlamePromptRef) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, r) }

func (r BlamePromptRef) Encode(o *Writer) {
	o.Open()
	o.OptStr("threadId", r.ThreadID)
	o.OptStr("turnId", r.TurnID)
	o.OptStr("itemId", r.ItemID)
	encodeOptUint64(o, "seq", r.Seq)
	o.OptStr("hash", r.Hash)
	o.OptStr("kind", r.Kind)
	o.Bool("available", r.Available)
	o.Int("bytes", int64(r.Bytes))
	encodeOptBool(o, "truncated", r.Truncated)
	o.OptStr("text", r.Text)
	o.Close()
}

func (r BlamePlanRef) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, r) }

func (r BlamePlanRef) Encode(o *Writer) {
	o.Open()
	o.OptStr("threadId", r.ThreadID)
	o.OptStr("turnId", r.TurnID)
	o.OptStr("callId", r.CallID)
	encodeOptUint64(o, "seq", r.Seq)
	o.OptStr("hash", r.Hash)
	o.Bool("available", r.Available)
	o.Int("itemCount", int64(r.ItemCount))
	encodeOptBool(o, "truncated", r.Truncated)
	if len(r.Items) > 0 {
		encodeSlice(o, "items", r.Items)
	}
	o.Close()
}

func (r BlameToolCallRef) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, r) }

func (r BlameToolCallRef) Encode(o *Writer) {
	o.Open()
	o.Str("threadId", r.ThreadID)
	o.OptStr("turnId", r.TurnID)
	o.OptStr("callId", r.CallID)
	o.Str("tool", r.Tool)
	o.OptStr("style", r.Style)
	encodeOptUint64(o, "startSeq", r.StartSeq)
	o.OptStr("startHash", r.StartHash)
	encodeOptUint64(o, "completedSeq", r.CompletedSeq)
	o.OptStr("completedHash", r.CompletedHash)
	o.Str("outcome", r.Outcome)
	o.Close()
}

func (d BlameDiffEntry) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, d) }

func (d BlameDiffEntry) Encode(o *Writer) {
	o.Open()
	o.Str("path", d.Path)
	o.Str("op", d.Op)
	o.Str("capturePolicy", d.CapturePolicy)
	encodeOptBool(o, "withheld", d.Withheld)
	encodeOptBool(o, "unavailable", d.Unavailable)
	encodeOptBool(o, "truncated", d.Truncated)
	o.OptStr("diff", d.Diff)
	o.Close()
}

func (p BlameContextReadParams) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, p) }

func (p BlameContextReadParams) Encode(o *Writer) {
	o.Open()
	o.OptStr("applicationId", p.ApplicationID)
	o.OptStr("editId", p.EditID)
	encodeOptBool(o, "includePrompt", p.IncludePrompt)
	encodeOptBool(o, "includePlan", p.IncludePlan)
	encodeOptBool(o, "includeDiff", p.IncludeDiff)
	encodeOptInt(o, "maxBytes", int64(p.MaxBytes))
	o.Close()
}

func (r BlameContextReadResult) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, r) }

func (r BlameContextReadResult) Encode(o *Writer) {
	o.Open()
	o.Int("schemaVersion", int64(r.SchemaVersion))
	o.Str("editId", r.EditID)
	o.Str("applicationId", r.ApplicationID)
	o.Str("workspaceId", r.WorkspaceID)
	o.OptStr("repoId", r.RepoID)
	o.Key("origin")
	r.Origin.Encode(o)
	o.Key("promptRef")
	r.PromptRef.Encode(o)
	o.Key("planRef")
	r.PlanRef.Encode(o)
	o.Key("toolCallRef")
	r.ToolCallRef.Encode(o)
	if len(r.Diffs) > 0 {
		encodeSlice(o, "diffs", r.Diffs)
	}
	o.Close()
}

func (w BlameThreadWatermark) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, w) }

func (w BlameThreadWatermark) Encode(o *Writer) {
	o.Open()
	o.Str("threadId", w.ThreadID)
	o.Str("status", w.Status)
	encodeUint64(o, "headSeq", w.HeadSeq)
	encodeUint64(o, "verifiedSeq", w.VerifiedSeq)
	o.OptStr("verifiedHash", w.VerifiedHash)
	encodeOptUint64(o, "damagedSeq", w.DamagedSeq)
	o.Close()
}

func (w BlameAliasWatermark) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, w) }

func (w BlameAliasWatermark) Encode(o *Writer) {
	o.Open()
	o.Str("status", w.Status)
	encodeUint64(o, "verifiedSeq", w.VerifiedSeq)
	o.OptStr("verifiedHash", w.VerifiedHash)
	encodeOptUint64(o, "damagedSeq", w.DamagedSeq)
	o.Int("aliasCount", int64(w.AliasCount))
	o.Close()
}

func (p BlameStatusParams) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, p) }

func (p BlameStatusParams) Encode(o *Writer) {
	o.Open()
	o.OptStr("workspaceRoot", p.WorkspaceRoot)
	o.OptStr("threadId", p.ThreadID)
	o.Close()
}

func (r BlameStatusResult) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, r) }

func (r BlameStatusResult) Encode(o *Writer) {
	o.Open()
	o.Int("schemaVersion", int64(r.SchemaVersion))
	o.OptStr("workspaceId", r.WorkspaceID)
	o.OptStr("repoId", r.RepoID)
	o.Int("threadCount", int64(r.ThreadCount))
	o.Int("damagedThreadCount", int64(r.DamagedThreadCount))
	o.Int("editCount", int64(r.EditCount))
	o.Int("applicationCount", int64(r.ApplicationCount))
	o.Int("installedApplicationCount", int64(r.InstalledApplicationCount))
	o.Int("legacyApplicationCount", int64(r.LegacyApplicationCount))
	o.Int("versionCount", int64(r.VersionCount))
	o.Int("fileCount", int64(r.FileCount))
	o.Int("aliasCount", int64(r.AliasCount))
	o.Int("excludedPathCount", int64(r.ExcludedPathCount))
	encodeSlice(o, "threads", r.Threads)
	o.Key("aliasWatermark")
	r.AliasWatermark.Encode(o)
	o.Close()
}

func (s BlameAliasSourceInput) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, s) }

func (s BlameAliasSourceInput) Encode(o *Writer) {
	o.Open()
	o.OptStr("commit", s.Commit)
	o.OptStr("path", s.Path)
	o.OptStr("versionId", s.VersionID)
	o.OptStr("content", s.Content)
	o.Close()
}

func (f BlameAliasFileInput) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, f) }

func (f BlameAliasFileInput) Encode(o *Writer) {
	o.Open()
	o.Str("path", f.Path)
	o.OptStr("fromPath", f.FromPath)
	o.OptStr("op", f.Op)
	o.OptStr("sourceVersionId", f.SourceVersionID)
	o.OptStr("blobSha", f.BlobSHA)
	o.OptStr("content", f.Content)
	if len(f.Sources) > 0 {
		encodeSlice(o, "sources", f.Sources)
	}
	o.Close()
}

func (p BlameAliasRecordParams) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, p) }

func (p BlameAliasRecordParams) Encode(o *Writer) {
	o.Open()
	o.OptStr("workspaceRoot", p.WorkspaceRoot)
	o.OptStr("threadId", p.ThreadID)
	o.OptStr("aliasId", p.AliasID)
	o.Str("kind", p.Kind)
	o.Str("targetCommit", p.TargetCommit)
	encodeOptStrings(o, "sourceCommits", p.SourceCommits)
	encodeOptStrings(o, "parentCommits", p.ParentCommits)
	encodeSlice(o, "files", p.Files)
	o.Close()
}

func (f BlameAliasFileResult) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, f) }

func (f BlameAliasFileResult) Encode(o *Writer) {
	o.Open()
	o.Str("path", f.Path)
	o.OptStr("fromPath", f.FromPath)
	o.OptStr("fileId", f.FileID)
	o.Str("op", f.Op)
	o.OptStr("sourceVersionId", f.SourceVersionID)
	o.OptStr("resultVersionId", f.ResultVersionID)
	o.OptStr("blobSha", f.BlobSHA)
	o.Str("capturePolicy", f.CapturePolicy)
	o.Int("survivingCount", int64(f.SurvivingCount))
	o.Close()
}

func (r BlameAliasRecordResult) MarshalJSONTo(enc *jsontext.Encoder) error { return marshalTo(enc, r) }

func (r BlameAliasRecordResult) Encode(o *Writer) {
	o.Open()
	o.Int("schemaVersion", int64(r.SchemaVersion))
	o.Str("aliasId", r.AliasID)
	o.Str("workspaceId", r.WorkspaceID)
	o.OptStr("repoId", r.RepoID)
	o.Str("kind", r.Kind)
	o.Str("targetCommit", r.TargetCommit)
	o.Bool("replayed", r.Replayed)
	encodeSlice(o, "files", r.Files)
	o.Close()
}
