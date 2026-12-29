package agent

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"strconv"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
)

var (
	ErrProvenanceNotFound     = errors.New("provenance: target not found")
	ErrProvenanceConflict     = errors.New("provenance: identity collision")
	ErrProvenanceInvalidRange = errors.New("provenance: invalid range")
	ErrProvenanceLimit        = errors.New("provenance: resource limit exceeded")
	ErrProvenanceStale        = errors.New("provenance: expected digest mismatch")
)

const (
	MaxBlameFileBytes       = 16 << 20
	DefaultContextMaxBytes  = 32 << 10
	MaxContextResponseBytes = 256 << 10

	AttrExact       = "exact"
	AttrCandidate   = "candidate"
	AttrAmbiguous   = "ambiguous"
	AttrUnknown     = "unknown"
	AttrWithheld    = "withheld"
	AttrUnavailable = "unavailable"

	EvidenceSpliceLineage   = "splice_lineage"
	EvidenceAliasLineage    = "alias_lineage"
	EvidenceLegacyDiff      = "legacy_diff"
	EvidenceCorrespondence  = "correspondence"
	EvidenceUnattributed    = "unattributed"
	EvidencePolicyWithheld  = "policy_withheld"
	EvidenceBlobUnavailable = "blob_unavailable"
)

func provenanceHash(parts ...string) string {
	h := sha256.New()
	var size [8]byte
	for _, p := range parts {
		binary.BigEndian.PutUint64(size[:], uint64(len(p)))
		_, _ = h.Write(size[:])
		_, _ = io.WriteString(h, p)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func mintEditID(threadID string, startSeq uint64, startHash, callID, toolName string) string {
	return "edit-" + provenanceHash("edit", threadID, strconv.FormatUint(startSeq, 10), startHash, callID, toolName)[:24]
}

func mintDeclinedEditID(threadID, turnID, requestID string, anchorSeq uint64, anchorHash, callID, toolName string) string { //nolint:revive // declined edit identity binds thread, turn, gate request, head anchor, call, and tool
	return "edit-" + provenanceHash(
		"edit-declined",
		threadID,
		turnID,
		requestID,
		strconv.FormatUint(anchorSeq, 10),
		anchorHash,
		callID,
		toolName,
	)[:24]
}

func mintApplicationID(editID string, attempt int, outcome string) string {
	return "app-" + provenanceHash("app", editID, strconv.Itoa(attempt), outcome)[:24]
}

func mintFileID(wsID, ownerID, path string) string {
	return "file-" + provenanceHash("file", wsID, ownerID, path)[:24]
}

func mintVersionID(ownerID, path, contentSHA string) string {
	return "ver-" + provenanceHash("ver", ownerID, path, contentSHA)[:24]
}

func mintExternalVersionID(wsID, path, contentSHA string) string {
	return "ver-ext-" + provenanceHash("ver-ext", wsID, path, contentSHA)[:20]
}

func mintAliasID(wsID, kind, targetCommit string, sourceCommits []string) string {
	parts := make([]string, 0, 4+len(sourceCommits))
	parts = append(parts, "alias", wsID, kind, targetCommit)
	parts = append(parts, sourceCommits...)
	return "alias-" + provenanceHash(parts...)[:24]
}

type BlameOriginRef struct {
	ThreadID     string
	TurnID       string
	StartSeq     uint64
	StartHash    string
	CallID       string
	InvocationID string
}

type BlameAttribution struct {
	EditID        string
	ApplicationID string
	Tool          string
	Style         string
	Outcome       string
	Origin        BlameOriginRef
}

type BlameSpan struct {
	StartByte       int
	EndByte         int
	StartLine       int
	EndLine         int
	State           string
	Evidence        string
	Reason          string
	Attributions    []BlameAttribution
	SourceVersionID string
}

type BlameQueryParams struct {
	WorkspaceRoot string
	ThreadID      string
	Path          string
	VersionID     string
	Commit        string
	ExpectedSHA   string
	StartByte     *int
	EndByte       *int
	StartLine     *int
	EndLine       *int
}

type BlameQueryResult struct {
	SchemaVersion   int
	WorkspaceID     string
	RepoID          string
	TargetKind      string
	Path            string
	FileID          string
	VersionID       string
	Commit          string
	ContentSHA      string
	TotalBytes      int
	TotalLines      int
	ValidUTF8       bool
	LineEnding      string
	HasFinalNewline bool
	CapturePolicy   string
	Spans           []BlameSpan
}

type ChangeReadParams struct {
	ApplicationID string
	EditID        string
	ThreadID      string
	CallID        string
	StartSeq      uint64
}

type ChangePathDetail struct {
	Path            string
	FromPath        string
	FileID          string
	Op              string
	PathState       string
	Installed       bool
	Outcome         string
	ParentVersionID string
	ResultVersionID string
	PreSHA          string
	PostSHA         string
	ObservedSHA     string
	TotalBytes      int
	CapturePolicy   string
	Splices         []event.AppliedSplice
}

type ChangeReadResult struct {
	SchemaVersion         int
	EditID                string
	ApplicationID         string
	WorkspaceID           string
	RepoID                string
	Origin                BlameOriginRef
	Tool                  string
	Style                 string
	Outcome               string
	CommitState           string
	Installed             bool
	Legacy                bool
	Interference          string
	SupersededBy          string
	RestoresApplicationID string
	RecordedAt            time.Time
	Paths                 []ChangePathDetail
}

type BlameContextParams struct {
	ApplicationID string
	EditID        string
	IncludePrompt bool
	IncludePlan   bool
	IncludeDiff   bool
	MaxBytes      int
}

type BlamePromptRef struct {
	ThreadID  string
	TurnID    string
	ItemID    string
	Seq       uint64
	Hash      string
	Kind      string
	Available bool
	Bytes     int
	Truncated bool
	Text      string
}

type BlamePlanRef struct {
	ThreadID  string
	TurnID    string
	CallID    string
	Seq       uint64
	Hash      string
	Available bool
	ItemCount int
	Truncated bool
	Items     []event.TodoItem
}

type BlameToolCallRef struct {
	ThreadID      string
	TurnID        string
	CallID        string
	Tool          string
	Style         string
	StartSeq      uint64
	StartHash     string
	CompletedSeq  uint64
	CompletedHash string
	Outcome       string
}

type BlameDiffEntry struct {
	Path          string
	Op            string
	CapturePolicy string
	Withheld      bool
	Unavailable   bool
	Truncated     bool
	Diff          string
}

type BlameContextResult struct {
	SchemaVersion int
	EditID        string
	ApplicationID string
	WorkspaceID   string
	RepoID        string
	Origin        BlameOriginRef
	PromptRef     BlamePromptRef
	PlanRef       BlamePlanRef
	ToolCallRef   BlameToolCallRef
	Diffs         []BlameDiffEntry
}

type BlameThreadWatermark struct {
	ThreadID     string
	Status       string
	HeadSeq      uint64
	VerifiedSeq  uint64
	VerifiedHash string
	DamagedSeq   uint64
}

type BlameAliasWatermark struct {
	Status       string
	VerifiedSeq  uint64
	VerifiedHash string
	DamagedSeq   uint64
	AliasCount   int
}

type BlameStatusParams struct {
	WorkspaceRoot string
	ThreadID      string
}

type BlameStatusResult struct {
	SchemaVersion             int
	WorkspaceID               string
	RepoID                    string
	ThreadCount               int
	DamagedThreadCount        int
	EditCount                 int
	ApplicationCount          int
	InstalledApplicationCount int
	LegacyApplicationCount    int
	VersionCount              int
	FileCount                 int
	AliasCount                int
	ExcludedPathCount         int
	Threads                   []BlameThreadWatermark
	AliasWatermark            BlameAliasWatermark
}

type BlameAliasSourceInput struct {
	Commit    string
	Path      string
	VersionID string
	Content   string
}

type BlameAliasFileInput struct {
	Path            string
	FromPath        string
	Op              string
	SourceVersionID string
	BlobSHA         string
	Content         string
	Sources         []BlameAliasSourceInput
}

type BlameAliasRecordParams struct {
	WorkspaceRoot string
	ThreadID      string
	AliasID       string
	Kind          string
	TargetCommit  string
	SourceCommits []string
	ParentCommits []string
	Files         []BlameAliasFileInput
}

type BlameAliasFileResult struct {
	Path            string
	FromPath        string
	FileID          string
	Op              string
	SourceVersionID string
	ResultVersionID string
	BlobSHA         string
	CapturePolicy   string
	SurvivingCount  int
}

type BlameAliasRecordResult struct {
	SchemaVersion int
	AliasID       string
	WorkspaceID   string
	RepoID        string
	Kind          string
	TargetCommit  string
	Replayed      bool
	Files         []BlameAliasFileResult
}
