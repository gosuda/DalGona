package event

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"
)

const (
	TypeEditApplied        = "edit.applied"
	TypeBlameAliasRecorded = "blame.alias_recorded"

	ProvenanceSchemaVersion = 1

	CaptureCaptured    = "captured"
	CaptureMasked      = "masked"
	CaptureExcluded    = "excluded"
	CaptureUnavailable = "unavailable"

	AliasKindCommit      = "commit"
	AliasKindSquash      = "squash"
	AliasKindRebase      = "rebase"
	AliasKindAmend       = "amend"
	AliasKindCherryPick  = "cherry_pick"
	AliasKindPostRewrite = "post_rewrite"
)

type AppliedSplice struct {
	BeforeOffset int `json:"before_offset"`
	BeforeLen    int `json:"before_len"`
	AfterOffset  int `json:"after_offset"`
	AfterLen     int `json:"after_len"`
}

func (s AppliedSplice) Validate() error {
	if s.BeforeOffset < 0 || s.BeforeLen < 0 || s.AfterOffset < 0 || s.AfterLen < 0 {
		return errors.New("splice offsets and lengths must not be negative")
	}
	return nil
}

type AppliedPath struct {
	Path            string
	FromPath        string
	FileID          string
	Op              string
	PathState       string
	Outcome         string
	ParentVersionID string
	ResultVersionID string
	PreSHA          string
	PostSHA         string
	ObservedSHA     string
	TotalBytes      int
	CapturePolicy   string
	Splices         []AppliedSplice
}

func (p AppliedPath) Validate() error {
	if err := p.validateFields(); err != nil {
		return err
	}
	if p.TotalBytes < 0 {
		return errors.New("total_bytes must not be negative")
	}
	if p.CapturePolicy == CaptureExcluded && len(p.Splices) > 0 {
		return errors.New("excluded applied path must not carry splices")
	}
	return validateSpliceList(p.Splices)
}

func (p AppliedPath) validateFields() error {
	if p.Path == "" || !utf8.ValidString(p.Path) {
		return errors.New("applied path must be non-empty valid UTF-8")
	}
	if err := oneOf("op", p.Op, "create", "update", "delete", "rename"); err != nil {
		return err
	}
	if err := oneOf("path_state", p.PathState, "before", "after", "unknown"); err != nil {
		return err
	}
	if err := oneOf("capture_policy", p.CapturePolicy, CaptureCaptured, CaptureMasked, CaptureExcluded, CaptureUnavailable); err != nil {
		return err
	}
	return validateOptionalDigests(p.PreSHA, p.PostSHA, p.ObservedSHA)
}

func validateOptionalDigests(digests ...string) error {
	for _, d := range digests {
		if d != "" && !isLowerHexSHA256(d) {
			return fmt.Errorf("invalid sha256 digest %q", d)
		}
	}
	return nil
}

func validateSpliceList(splices []AppliedSplice) error {
	prevBeforeEnd := 0
	prevAfterEnd := 0
	for _, sp := range splices {
		if err := sp.Validate(); err != nil {
			return err
		}
		if sp.BeforeOffset < prevBeforeEnd || sp.AfterOffset < prevAfterEnd {
			return errors.New("applied splices must be ordered and non-overlapping")
		}
		prevBeforeEnd = sp.BeforeOffset + sp.BeforeLen
		prevAfterEnd = sp.AfterOffset + sp.AfterLen
	}
	return nil
}

type EditApplied struct {
	SchemaVersion         int
	EditID                string
	ApplicationID         string
	WorkspaceID           string
	RepoID                string
	OriginThreadID        string
	OriginTurnID          string
	OriginStartSeq        uint64
	OriginStartHash       string
	CallID                string
	InvocationID          string
	Tool                  string
	Style                 string
	Outcome               string
	CommitState           string
	Interference          string
	SupersededBy          string
	RestoresApplicationID string
	Inherited             bool
	RecordedAt            time.Time
	Paths                 []AppliedPath
}

func (EditApplied) Type() string { return TypeEditApplied }

func (e EditApplied) Validate() error {
	if e.SchemaVersion != ProvenanceSchemaVersion {
		return fmt.Errorf("unsupported edit.applied schema_version %d", e.SchemaVersion)
	}
	if err := required(map[string]string{
		"edit_id":          e.EditID,
		"application_id":   e.ApplicationID,
		"workspace_id":     e.WorkspaceID,
		"origin_thread_id": e.OriginThreadID,
		"tool":             e.Tool,
		"outcome":          e.Outcome,
		"commit_state":     e.CommitState,
	}); err != nil {
		return err
	}
	if err := e.validateEnums(); err != nil {
		return err
	}
	for _, ap := range e.Paths {
		if err := ap.Validate(); err != nil {
			return err
		}
	}
	return nil
}

func (e EditApplied) validateEnums() error {
	if err := oneOf(
		"outcome", e.Outcome,
		"pending", "declined", "noop", "complete", "complete_with_error",
		"partial", "restored", "none", "indeterminate", "conflict",
	); err != nil {
		return err
	}
	if err := oneOf("commit_state", e.CommitState, "none", "restored", "complete", "partial", "unknown"); err != nil {
		return err
	}
	if e.Interference != "" {
		if err := oneOf("interference", e.Interference, "coordinated_conflict", "external_interference"); err != nil {
			return err
		}
	}
	if e.OriginStartHash != "" && !isLowerHexSHA256(e.OriginStartHash) {
		return fmt.Errorf("origin_start_hash %q must be lowercase sha256", e.OriginStartHash)
	}
	return nil
}

func (e EditApplied) Fingerprint() string {
	norm := e
	norm.Inherited = false
	norm.RecordedAt = time.Time{}
	raw, err := Encode(norm)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

type AliasSourceRange struct {
	Start int
	End   int
}

func (r AliasSourceRange) Validate() error {
	if r.Start < 0 || r.End <= r.Start {
		return errors.New("candidate source range bounds must satisfy 0 <= start < end")
	}
	return nil
}

type AliasSurvivingSpan struct {
	TargetStart           int
	TargetEnd             int
	SourceVersionID       string
	SourceStart           int
	SourceEnd             int
	Ambiguous             bool
	CandidateVersionIDs   []string
	CandidateSourceRanges []AliasSourceRange
}

func (s AliasSurvivingSpan) Validate() error {
	if s.TargetStart < 0 || s.TargetEnd <= s.TargetStart {
		return errors.New("surviving span target bounds must satisfy 0 <= target_start < target_end")
	}
	if s.SourceStart < 0 || s.SourceEnd < s.SourceStart {
		return errors.New("surviving span source bounds must satisfy 0 <= source_start <= source_end")
	}
	if !s.Ambiguous && s.SourceVersionID == "" {
		return errors.New("unambiguous surviving span requires source_version_id")
	}
	return validateCandidateSourceRanges(s.CandidateSourceRanges)
}

func validateCandidateSourceRanges(ranges []AliasSourceRange) error {
	prevEnd := 0
	for _, r := range ranges {
		if err := r.Validate(); err != nil {
			return err
		}
		if r.Start < prevEnd {
			return errors.New("candidate source ranges must be ordered and non-overlapping")
		}
		prevEnd = r.End
	}
	return nil
}

type AliasFileBinding struct {
	Path            string
	FromPath        string
	FileID          string
	Op              string
	SourceVersionID string
	ResultVersionID string
	BlobSHA         string
	CapturePolicy   string
	TotalBytes      int
	SurvivingSpans  []AliasSurvivingSpan
}

func (b AliasFileBinding) Validate() error {
	if err := b.validateHeader(); err != nil {
		return err
	}
	if b.TotalBytes < 0 {
		return errors.New("alias file total_bytes must not be negative")
	}
	if b.CapturePolicy == CaptureExcluded && len(b.SurvivingSpans) > 0 {
		return errors.New("excluded alias file binding must not carry surviving_spans")
	}
	return validateSurvivingSpans(b.SurvivingSpans)
}

func (b AliasFileBinding) validateHeader() error {
	if b.Path == "" || !utf8.ValidString(b.Path) {
		return errors.New("alias file path must be non-empty valid UTF-8")
	}
	if b.Op != "" {
		if err := oneOf("op", b.Op, "create", "update", "delete", "rename"); err != nil {
			return err
		}
	}
	if b.CapturePolicy != "" {
		if err := oneOf("capture_policy", b.CapturePolicy, CaptureCaptured, CaptureMasked, CaptureExcluded, CaptureUnavailable); err != nil {
			return err
		}
	}
	return validateOptionalDigests(b.BlobSHA)
}

func validateSurvivingSpans(spans []AliasSurvivingSpan) error {
	prevEnd := 0
	for _, sp := range spans {
		if err := sp.Validate(); err != nil {
			return err
		}
		if sp.TargetStart < prevEnd {
			return errors.New("surviving spans must be ordered and non-overlapping")
		}
		prevEnd = sp.TargetEnd
	}
	return nil
}

type BlameAliasRecorded struct {
	SchemaVersion int
	AliasID       string
	WorkspaceID   string
	RepoID        string
	Kind          string
	TargetCommit  string
	SourceCommits []string
	ParentCommits []string
	Files         []AliasFileBinding
	RecordedAt    time.Time
}

func (BlameAliasRecorded) Type() string { return TypeBlameAliasRecorded }

func (e BlameAliasRecorded) Validate() error {
	if e.SchemaVersion != ProvenanceSchemaVersion {
		return fmt.Errorf("unsupported blame.alias_recorded schema_version %d", e.SchemaVersion)
	}
	if err := required(map[string]string{
		"alias_id":      e.AliasID,
		"workspace_id":  e.WorkspaceID,
		"kind":          e.Kind,
		"target_commit": e.TargetCommit,
	}); err != nil {
		return err
	}
	if err := oneOf(
		"kind", e.Kind,
		AliasKindCommit, AliasKindSquash, AliasKindRebase,
		AliasKindAmend, AliasKindCherryPick, AliasKindPostRewrite,
	); err != nil {
		return err
	}
	if len(e.Files) == 0 {
		return errors.New("blame.alias_recorded requires at least one file binding")
	}
	for _, fb := range e.Files {
		if err := fb.Validate(); err != nil {
			return err
		}
	}
	return nil
}

func (e BlameAliasRecorded) Fingerprint() string {
	norm := e
	norm.RecordedAt = time.Time{}
	raw, err := Encode(norm)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func provenanceMembers(e Event) ([]member, error) {
	switch value := e.(type) {
	case EditApplied:
		return editAppliedMembers(value), nil
	case BlameAliasRecorded:
		return blameAliasMembers(value), nil
	default:
		return nil, fmt.Errorf("event: %T does not match type %s", e, e.Type())
	}
}

func editAppliedMembers(e EditApplied) []member {
	fields := []member{
		field("schema_version", intValue(e.SchemaVersion)),
		field("edit_id", stringValue(e.EditID)),
		field("application_id", stringValue(e.ApplicationID)),
		field("workspace_id", stringValue(e.WorkspaceID)),
	}
	fields = optionalString(fields, "repo_id", e.RepoID)
	fields = append(fields, field("origin_thread_id", stringValue(e.OriginThreadID)))
	fields = optionalString(fields, "origin_turn_id", e.OriginTurnID)
	if e.OriginStartSeq > 0 {
		fields = append(fields, field("origin_start_seq", uint64Value(e.OriginStartSeq)))
	}
	fields = optionalString(fields, "origin_start_hash", e.OriginStartHash)
	fields = optionalString(fields, "call_id", e.CallID)
	fields = optionalString(fields, "invocation_id", e.InvocationID)
	fields = append(fields, field("tool", stringValue(e.Tool)))
	fields = optionalString(fields, "style", e.Style)
	fields = append(fields,
		field("outcome", stringValue(e.Outcome)),
		field("commit_state", stringValue(e.CommitState)),
	)
	fields = optionalString(fields, "interference", e.Interference)
	fields = optionalString(fields, "superseded_by", e.SupersededBy)
	fields = optionalString(fields, "restores_application_id", e.RestoresApplicationID)
	if e.Inherited {
		fields = append(fields, field("inherited", boolValue(true)))
	}
	fields = timeField(fields, "recorded_at", e.RecordedAt)
	return append(fields, field("paths", arrayValue(e.Paths, appliedPathValue)))
}

func appliedPathValue(p AppliedPath) jsontext.Value {
	fields := []member{
		field("path", stringValue(p.Path)),
		field("op", stringValue(p.Op)),
		field("path_state", stringValue(p.PathState)),
		field("capture_policy", stringValue(p.CapturePolicy)),
	}
	fields = optionalString(fields, "from_path", p.FromPath)
	fields = optionalString(fields, "file_id", p.FileID)
	fields = optionalString(fields, "outcome", p.Outcome)
	fields = optionalString(fields, "parent_version_id", p.ParentVersionID)
	fields = optionalString(fields, "result_version_id", p.ResultVersionID)
	fields = optionalString(fields, "pre_sha", p.PreSHA)
	fields = optionalString(fields, "post_sha", p.PostSHA)
	fields = optionalString(fields, "observed_sha", p.ObservedSHA)
	if p.TotalBytes > 0 {
		fields = append(fields, field("total_bytes", intValue(p.TotalBytes)))
	}
	if len(p.Splices) > 0 {
		fields = append(fields, field("splices", arrayValue(p.Splices, appliedSpliceValue)))
	}
	return objectValue(fields...)
}

func appliedSpliceValue(s AppliedSplice) jsontext.Value {
	return objectValue(
		field("before_offset", intValue(s.BeforeOffset)),
		field("before_len", intValue(s.BeforeLen)),
		field("after_offset", intValue(s.AfterOffset)),
		field("after_len", intValue(s.AfterLen)),
	)
}

func blameAliasMembers(e BlameAliasRecorded) []member {
	fields := []member{
		field("schema_version", intValue(e.SchemaVersion)),
		field("alias_id", stringValue(e.AliasID)),
		field("workspace_id", stringValue(e.WorkspaceID)),
	}
	fields = optionalString(fields, "repo_id", e.RepoID)
	fields = append(fields,
		field("kind", stringValue(e.Kind)),
		field("target_commit", stringValue(e.TargetCommit)),
	)
	if len(e.SourceCommits) > 0 {
		fields = append(fields, field("source_commits", arrayValue(e.SourceCommits, stringValue)))
	}
	if len(e.ParentCommits) > 0 {
		fields = append(fields, field("parent_commits", arrayValue(e.ParentCommits, stringValue)))
	}
	fields = timeField(fields, "recorded_at", e.RecordedAt)
	return append(fields, field("files", arrayValue(e.Files, aliasFileBindingValue)))
}

func aliasFileBindingValue(b AliasFileBinding) jsontext.Value {
	fields := []member{field("path", stringValue(b.Path))}
	fields = optionalString(fields, "from_path", b.FromPath)
	fields = optionalString(fields, "file_id", b.FileID)
	fields = optionalString(fields, "op", b.Op)
	fields = optionalString(fields, "source_version_id", b.SourceVersionID)
	fields = optionalString(fields, "result_version_id", b.ResultVersionID)
	fields = optionalString(fields, "blob_sha", b.BlobSHA)
	fields = optionalString(fields, "capture_policy", b.CapturePolicy)
	if b.TotalBytes > 0 {
		fields = append(fields, field("total_bytes", intValue(b.TotalBytes)))
	}
	if len(b.SurvivingSpans) > 0 {
		fields = append(fields, field("surviving_spans", arrayValue(b.SurvivingSpans, aliasSurvivingSpanValue)))
	}
	return objectValue(fields...)
}

func aliasSurvivingSpanValue(s AliasSurvivingSpan) jsontext.Value {
	fields := []member{
		field("target_start", intValue(s.TargetStart)),
		field("target_end", intValue(s.TargetEnd)),
		field("source_start", intValue(s.SourceStart)),
		field("source_end", intValue(s.SourceEnd)),
	}
	fields = optionalString(fields, "source_version_id", s.SourceVersionID)
	if s.Ambiguous {
		fields = append(fields, field("ambiguous", boolValue(true)))
	}
	if len(s.CandidateVersionIDs) > 0 {
		fields = append(fields, field("candidate_version_ids", arrayValue(s.CandidateVersionIDs, stringValue)))
	}
	if len(s.CandidateSourceRanges) > 0 {
		fields = append(fields, field("candidate_source_ranges", arrayValue(s.CandidateSourceRanges, aliasSourceRangeValue)))
	}
	return objectValue(fields...)
}

func aliasSourceRangeValue(r AliasSourceRange) jsontext.Value {
	return objectValue(
		field("start", intValue(r.Start)),
		field("end", intValue(r.End)),
	)
}

func decodeProvenanceEvent(kind string, r *objectReader) (Event, error) {
	switch kind {
	case TypeEditApplied:
		return decodeEditApplied(r), nil
	case TypeBlameAliasRecorded:
		return decodeBlameAliasRecorded(r), nil
	default:
		return nil, fmt.Errorf("unsupported provenance event %q", kind)
	}
}

func decodeEditApplied(r *objectReader) EditApplied {
	var paths []AppliedPath
	r.array("paths", func(raw jsontext.Value) error {
		ap, err := decodeAppliedPath(raw)
		if err == nil {
			paths = append(paths, ap)
		}
		return err
	})
	return EditApplied{
		SchemaVersion:         r.number("schema_version"),
		EditID:                r.str("edit_id"),
		ApplicationID:         r.str("application_id"),
		WorkspaceID:           r.str("workspace_id"),
		RepoID:                r.str("repo_id"),
		OriginThreadID:        r.str("origin_thread_id"),
		OriginTurnID:          r.str("origin_turn_id"),
		OriginStartSeq:        r.uint64("origin_start_seq"),
		OriginStartHash:       r.str("origin_start_hash"),
		CallID:                r.str("call_id"),
		InvocationID:          r.str("invocation_id"),
		Tool:                  r.str("tool"),
		Style:                 r.str("style"),
		Outcome:               r.str("outcome"),
		CommitState:           r.str("commit_state"),
		Interference:          r.str("interference"),
		SupersededBy:          r.str("superseded_by"),
		RestoresApplicationID: r.str("restores_application_id"),
		Inherited:             r.boolean("inherited"),
		RecordedAt:            r.timestamp("recorded_at"),
		Paths:                 paths,
	}
}

func decodeAppliedPath(raw jsontext.Value) (AppliedPath, error) {
	fields, err := decodeObject(raw)
	if err != nil {
		return AppliedPath{}, err
	}
	r := objectReader{fields: fields}
	for _, req := range []string{"path", "op", "path_state", "capture_policy"} {
		r.require(req)
	}
	var splices []AppliedSplice
	r.array("splices", func(item jsontext.Value) error {
		sp, serr := decodeAppliedSplice(item)
		if serr == nil {
			splices = append(splices, sp)
		}
		return serr
	})
	out := AppliedPath{
		Path:            r.str("path"),
		FromPath:        r.str("from_path"),
		FileID:          r.str("file_id"),
		Op:              r.str("op"),
		PathState:       r.str("path_state"),
		Outcome:         r.str("outcome"),
		ParentVersionID: r.str("parent_version_id"),
		ResultVersionID: r.str("result_version_id"),
		PreSHA:          r.str("pre_sha"),
		PostSHA:         r.str("post_sha"),
		ObservedSHA:     r.str("observed_sha"),
		TotalBytes:      r.number("total_bytes"),
		CapturePolicy:   r.str("capture_policy"),
		Splices:         splices,
	}
	return out, r.err
}

func decodeAppliedSplice(raw jsontext.Value) (AppliedSplice, error) {
	fields, err := decodeObject(raw)
	if err != nil {
		return AppliedSplice{}, err
	}
	r := objectReader{fields: fields}
	for _, req := range []string{"before_offset", "before_len", "after_offset", "after_len"} {
		r.require(req)
	}
	out := AppliedSplice{
		BeforeOffset: r.number("before_offset"),
		BeforeLen:    r.number("before_len"),
		AfterOffset:  r.number("after_offset"),
		AfterLen:     r.number("after_len"),
	}
	return out, r.err
}

func decodeBlameAliasRecorded(r *objectReader) BlameAliasRecorded {
	var files []AliasFileBinding
	r.array("files", func(raw jsontext.Value) error {
		fb, err := decodeAliasFileBinding(raw)
		if err == nil {
			files = append(files, fb)
		}
		return err
	})
	return BlameAliasRecorded{
		SchemaVersion: r.number("schema_version"),
		AliasID:       r.str("alias_id"),
		WorkspaceID:   r.str("workspace_id"),
		RepoID:        r.str("repo_id"),
		Kind:          r.str("kind"),
		TargetCommit:  r.str("target_commit"),
		SourceCommits: r.stringList("source_commits"),
		ParentCommits: r.stringList("parent_commits"),
		RecordedAt:    r.timestamp("recorded_at"),
		Files:         files,
	}
}

func decodeAliasFileBinding(raw jsontext.Value) (AliasFileBinding, error) {
	fields, err := decodeObject(raw)
	if err != nil {
		return AliasFileBinding{}, err
	}
	r := objectReader{fields: fields}
	r.require("path")
	var spans []AliasSurvivingSpan
	r.array("surviving_spans", func(item jsontext.Value) error {
		sp, serr := decodeAliasSurvivingSpan(item)
		if serr == nil {
			spans = append(spans, sp)
		}
		return serr
	})
	out := AliasFileBinding{
		Path:            r.str("path"),
		FromPath:        r.str("from_path"),
		FileID:          r.str("file_id"),
		Op:              r.str("op"),
		SourceVersionID: r.str("source_version_id"),
		ResultVersionID: r.str("result_version_id"),
		BlobSHA:         r.str("blob_sha"),
		CapturePolicy:   r.str("capture_policy"),
		TotalBytes:      r.number("total_bytes"),
		SurvivingSpans:  spans,
	}
	return out, r.err
}

func decodeAliasSurvivingSpan(raw jsontext.Value) (AliasSurvivingSpan, error) {
	fields, err := decodeObject(raw)
	if err != nil {
		return AliasSurvivingSpan{}, err
	}
	r := objectReader{fields: fields}
	for _, req := range []string{"target_start", "target_end", "source_start", "source_end"} {
		r.require(req)
	}
	var candRanges []AliasSourceRange
	r.array("candidate_source_ranges", func(item jsontext.Value) error {
		cr, cerr := decodeAliasSourceRange(item)
		if cerr == nil {
			candRanges = append(candRanges, cr)
		}
		return cerr
	})
	out := AliasSurvivingSpan{
		TargetStart:           r.number("target_start"),
		TargetEnd:             r.number("target_end"),
		SourceVersionID:       r.str("source_version_id"),
		SourceStart:           r.number("source_start"),
		SourceEnd:             r.number("source_end"),
		Ambiguous:             r.boolean("ambiguous"),
		CandidateVersionIDs:   r.stringList("candidate_version_ids"),
		CandidateSourceRanges: candRanges,
	}
	return out, r.err
}

func decodeAliasSourceRange(raw jsontext.Value) (AliasSourceRange, error) {
	fields, err := decodeObject(raw)
	if err != nil {
		return AliasSourceRange{}, err
	}
	r := objectReader{fields: fields}
	r.require("start")
	r.require("end")
	out := AliasSourceRange{
		Start: r.number("start"),
		End:   r.number("end"),
	}
	return out, r.err
}

func foldProvenanceEvent(s *State, e Event) error {
	if s.SessionID == "" {
		return errors.New("event: provenance record requires an initialized session")
	}
	switch e.(type) {
	case EditApplied, BlameAliasRecorded:
		return nil
	default:
		return fmt.Errorf("event: fold: %T does not match %s", e, e.Type())
	}
}

func isLowerHexSHA256(d string) bool {
	if len(d) != 64 {
		return false
	}
	for i := range len(d) {
		c := d[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
