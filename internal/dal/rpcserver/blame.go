package rpcserver

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func blameMethods() map[string]method {
	return map[string]method{
		rpc.MethodBlameQuery:       deadline(PageDeadline, (*server).blameQuery),
		rpc.MethodChangeRead:       deadline(MetadataDeadline, (*server).changeRead),
		rpc.MethodBlameContextRead: deadline(PageDeadline, (*server).blameContextRead),
		rpc.MethodBlameStatus:      deadline(MetadataDeadline, (*server).blameStatus),
		rpc.MethodBlameAliasRecord: deadline(PageDeadline, (*server).blameAliasRecord),
	}
}

func (s *server) blameQuery(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	p, err := decodeBlameQueryParams(params)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Path) == "" && strings.TrimSpace(p.VersionID) == "" && strings.TrimSpace(p.Commit) == "" {
		return nil, invalidParams("path, versionId, or commit is required")
	}
	res, err := s.host.BlameQuery(ctx, agent.BlameQueryParams(p))
	if err != nil {
		return nil, s.blameError(err)
	}
	return rpc.Marshal(toRPCBlameQueryResult(res))
}

func (s *server) changeRead(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	p, err := decodeChangeReadParams(params)
	if err != nil {
		return nil, err
	}
	hasAppOrEdit := strings.TrimSpace(p.ApplicationID) != "" || strings.TrimSpace(p.EditID) != ""
	hasThreadCall := strings.TrimSpace(p.ThreadID) != "" && strings.TrimSpace(p.CallID) != ""
	if !hasAppOrEdit && !hasThreadCall {
		return nil, invalidParams("applicationId, editId, or threadId and callId are required")
	}
	res, err := s.host.ChangeRead(ctx, agent.ChangeReadParams(p))
	if err != nil {
		return nil, s.blameError(err)
	}
	return rpc.Marshal(toRPCChangeReadResult(res))
}

func (s *server) blameContextRead(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	p, err := decodeBlameContextReadParams(params)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.ApplicationID) == "" && strings.TrimSpace(p.EditID) == "" {
		return nil, invalidParams("applicationId or editId is required")
	}
	res, err := s.host.BlameContextRead(ctx, agent.BlameContextParams(p))
	if err != nil {
		return nil, s.blameError(err)
	}
	return rpc.Marshal(toRPCBlameContextResult(res))
}

func (s *server) blameStatus(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	var p rpc.BlameStatusParams
	err := decodeParams(params, stringMembers(map[string]*string{
		"workspaceRoot": &p.WorkspaceRoot,
		"threadId":      &p.ThreadID,
	}))
	if err != nil {
		return nil, err
	}
	res, err := s.host.BlameStatus(ctx, agent.BlameStatusParams(p))
	if err != nil {
		return nil, s.blameError(err)
	}
	return rpc.Marshal(toRPCBlameStatusResult(res))
}

func (s *server) blameAliasRecord(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	p, err := decodeBlameAliasRecordParams(params)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Kind) == "" || strings.TrimSpace(p.TargetCommit) == "" || len(p.Files) == 0 {
		return nil, invalidParams("kind, targetCommit, and non-empty files are required")
	}
	res, err := s.host.BlameAliasRecord(ctx, toAgentAliasRecordParams(p))
	if err != nil {
		return nil, s.blameError(err)
	}
	return rpc.Marshal(toRPCBlameAliasRecordResult(res))
}

func (s *server) blameError(err error) error {
	msg, merr := maskEditText(s.host.Auth(), err.Error())
	if merr != nil {
		msg = "provenance: error details withheld"
	}
	switch {
	case errors.Is(err, agent.ErrProvenanceInvalidRange), errors.Is(err, agent.ErrProvenanceLimit):
		return invalidParams(msg)
	case errors.Is(err, agent.ErrProvenanceNotFound),
		errors.Is(err, agent.ErrProvenanceConflict),
		errors.Is(err, agent.ErrProvenanceStale):
		return invalidRequest(msg)
	default:
		return invalidParams(msg)
	}
}

func readUint64Member(d *jsontext.Decoder) (uint64, error) {
	t, ok, err := rpc.ReadToken(d, jsontext.KindNumber)
	if !ok {
		return 0, err
	}
	v, err := strconv.ParseUint(t.String(), 10, 64)
	if err != nil {
		return 0, errors.New("expected a non-negative integer")
	}
	return v, nil
}

func readOptIntPtr(d *jsontext.Decoder) (*int, error) {
	if d.PeekKind() == jsontext.KindNull {
		return nil, d.SkipValue()
	}
	v, err := rpc.ReadInt(d)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func readStringSlice(d *jsontext.Decoder) ([]string, error) {
	var out []string
	err := rpc.ReadArray(d, func() error {
		v, rerr := rpc.ReadString(d)
		if rerr != nil {
			return rerr
		}
		out = append(out, v)
		return nil
	})
	return out, err
}

func decodeBlameQueryParams(params jsontext.Value) (rpc.BlameQueryParams, error) {
	var p rpc.BlameQueryParams
	strFields := map[string]*string{
		"workspaceRoot": &p.WorkspaceRoot,
		"threadId":      &p.ThreadID,
		"path":          &p.Path,
		"versionId":     &p.VersionID,
		"commit":        &p.Commit,
		"expectedSha":   &p.ExpectedSHA,
	}
	intFields := map[string]**int{
		"startByte": &p.StartByte,
		"endByte":   &p.EndByte,
		"startLine": &p.StartLine,
		"endLine":   &p.EndLine,
	}
	err := decodeParams(params, func(name string, d *jsontext.Decoder) error {
		if dst, ok := strFields[name]; ok {
			var rerr error
			*dst, rerr = rpc.ReadString(d)
			return rerr
		}
		if dst, ok := intFields[name]; ok {
			var rerr error
			*dst, rerr = readOptIntPtr(d)
			return rerr
		}
		return d.SkipValue()
	})
	return p, err
}

func decodeChangeReadParams(params jsontext.Value) (rpc.ChangeReadParams, error) {
	var p rpc.ChangeReadParams
	strFields := map[string]*string{
		"applicationId": &p.ApplicationID,
		"editId":        &p.EditID,
		"threadId":      &p.ThreadID,
		"callId":        &p.CallID,
	}
	err := decodeParams(params, func(name string, d *jsontext.Decoder) error {
		if dst, ok := strFields[name]; ok {
			var rerr error
			*dst, rerr = rpc.ReadString(d)
			return rerr
		}
		if name == "startSeq" {
			var rerr error
			p.StartSeq, rerr = readUint64Member(d)
			return rerr
		}
		return d.SkipValue()
	})
	return p, err
}

func decodeBlameContextReadParams(params jsontext.Value) (rpc.BlameContextReadParams, error) {
	var p rpc.BlameContextReadParams
	boolFields := map[string]*bool{
		"includePrompt": &p.IncludePrompt,
		"includePlan":   &p.IncludePlan,
		"includeDiff":   &p.IncludeDiff,
	}
	err := decodeParams(params, func(name string, d *jsontext.Decoder) error {
		switch name {
		case "applicationId":
			var rerr error
			p.ApplicationID, rerr = rpc.ReadString(d)
			return rerr
		case "editId":
			var rerr error
			p.EditID, rerr = rpc.ReadString(d)
			return rerr
		case "maxBytes":
			var rerr error
			p.MaxBytes, rerr = rpc.ReadInt(d)
			return rerr
		default:
			if dst, ok := boolFields[name]; ok {
				var rerr error
				*dst, rerr = rpc.ReadBool(d)
				return rerr
			}
			return d.SkipValue()
		}
	})
	return p, err
}

func decodeBlameAliasRecordParams(params jsontext.Value) (rpc.BlameAliasRecordParams, error) {
	var p rpc.BlameAliasRecordParams
	strFields := map[string]*string{
		"workspaceRoot": &p.WorkspaceRoot,
		"threadId":      &p.ThreadID,
		"aliasId":       &p.AliasID,
		"kind":          &p.Kind,
		"targetCommit":  &p.TargetCommit,
	}
	err := decodeParams(params, func(name string, d *jsontext.Decoder) error {
		if dst, ok := strFields[name]; ok {
			var rerr error
			*dst, rerr = rpc.ReadString(d)
			return rerr
		}
		return decodeAliasArrayField(&p, name, d)
	})
	return p, err
}

func decodeAliasArrayField(p *rpc.BlameAliasRecordParams, name string, d *jsontext.Decoder) error {
	var err error
	switch name {
	case "sourceCommits":
		p.SourceCommits, err = readStringSlice(d)
	case "parentCommits":
		p.ParentCommits, err = readStringSlice(d)
	case "files":
		err = rpc.ReadArray(d, func() error {
			fi, rerr := decodeAliasFileInput(d)
			if rerr != nil {
				return rerr
			}
			p.Files = append(p.Files, fi)
			return nil
		})
	default:
		err = d.SkipValue()
	}
	return err
}

func decodeAliasFileInput(d *jsontext.Decoder) (rpc.BlameAliasFileInput, error) {
	var fi rpc.BlameAliasFileInput
	strFields := map[string]*string{
		"path":            &fi.Path,
		"fromPath":        &fi.FromPath,
		"op":              &fi.Op,
		"sourceVersionId": &fi.SourceVersionID,
		"blobSha":         &fi.BlobSHA,
		"content":         &fi.Content,
	}
	err := rpc.ReadMembers(d, func(name string, dec *jsontext.Decoder) error {
		if dst, ok := strFields[name]; ok {
			var rerr error
			*dst, rerr = rpc.ReadString(dec)
			return rerr
		}
		if name == "sources" {
			return rpc.ReadArray(dec, func() error {
				src, rerr := decodeAliasSourceInput(dec)
				if rerr != nil {
					return rerr
				}
				fi.Sources = append(fi.Sources, src)
				return nil
			})
		}
		return dec.SkipValue()
	})
	return fi, err
}

func decodeAliasSourceInput(d *jsontext.Decoder) (rpc.BlameAliasSourceInput, error) {
	var src rpc.BlameAliasSourceInput
	strFields := map[string]*string{
		"commit":    &src.Commit,
		"path":      &src.Path,
		"versionId": &src.VersionID,
		"content":   &src.Content,
	}
	err := rpc.ReadMembers(d, func(name string, dec *jsontext.Decoder) error {
		if dst, ok := strFields[name]; ok {
			var rerr error
			*dst, rerr = rpc.ReadString(dec)
			return rerr
		}
		return dec.SkipValue()
	})
	return src, err
}

func toRPCBlameQueryResult(res agent.BlameQueryResult) rpc.BlameQueryResult {
	spans := make([]rpc.BlameSpan, len(res.Spans))
	for i, sp := range res.Spans {
		attrs := make([]rpc.BlameAttribution, len(sp.Attributions))
		for j, a := range sp.Attributions {
			attrs[j] = rpc.BlameAttribution{
				EditID:        a.EditID,
				ApplicationID: a.ApplicationID,
				Tool:          a.Tool,
				Style:         a.Style,
				Outcome:       a.Outcome,
				Origin:        rpc.BlameOriginRef(a.Origin),
			}
		}
		spans[i] = rpc.BlameSpan{
			StartByte:       sp.StartByte,
			EndByte:         sp.EndByte,
			StartLine:       sp.StartLine,
			EndLine:         sp.EndLine,
			State:           sp.State,
			Evidence:        sp.Evidence,
			Reason:          sp.Reason,
			Attributions:    attrs,
			SourceVersionID: sp.SourceVersionID,
		}
	}
	return rpc.BlameQueryResult{
		SchemaVersion:   res.SchemaVersion,
		WorkspaceID:     res.WorkspaceID,
		RepoID:          res.RepoID,
		TargetKind:      res.TargetKind,
		Path:            res.Path,
		FileID:          res.FileID,
		VersionID:       res.VersionID,
		Commit:          res.Commit,
		ContentSHA:      res.ContentSHA,
		TotalBytes:      res.TotalBytes,
		TotalLines:      res.TotalLines,
		ValidUTF8:       res.ValidUTF8,
		LineEnding:      res.LineEnding,
		HasFinalNewline: res.HasFinalNewline,
		CapturePolicy:   res.CapturePolicy,
		Spans:           spans,
	}
}

func toRPCChangeReadResult(res agent.ChangeReadResult) rpc.ChangeReadResult {
	paths := make([]rpc.ChangePathDetail, len(res.Paths))
	for i, pd := range res.Paths {
		splices := make([]rpc.BlameByteSplice, len(pd.Splices))
		for j, sp := range pd.Splices {
			splices[j] = rpc.BlameByteSplice(sp)
		}
		paths[i] = rpc.ChangePathDetail{
			Path:            pd.Path,
			FromPath:        pd.FromPath,
			FileID:          pd.FileID,
			Op:              pd.Op,
			PathState:       pd.PathState,
			Installed:       pd.Installed,
			Outcome:         pd.Outcome,
			ParentVersionID: pd.ParentVersionID,
			ResultVersionID: pd.ResultVersionID,
			PreSHA:          pd.PreSHA,
			PostSHA:         pd.PostSHA,
			ObservedSHA:     pd.ObservedSHA,
			TotalBytes:      pd.TotalBytes,
			CapturePolicy:   pd.CapturePolicy,
			Splices:         splices,
		}
	}
	var recordedAt string
	if !res.RecordedAt.IsZero() {
		recordedAt = res.RecordedAt.UTC().Format(time.RFC3339Nano)
	}
	return rpc.ChangeReadResult{
		SchemaVersion:         res.SchemaVersion,
		EditID:                res.EditID,
		ApplicationID:         res.ApplicationID,
		WorkspaceID:           res.WorkspaceID,
		RepoID:                res.RepoID,
		Origin:                rpc.BlameOriginRef(res.Origin),
		Tool:                  res.Tool,
		Style:                 res.Style,
		Outcome:               res.Outcome,
		CommitState:           res.CommitState,
		Installed:             res.Installed,
		Legacy:                res.Legacy,
		Interference:          res.Interference,
		SupersededBy:          res.SupersededBy,
		RestoresApplicationID: res.RestoresApplicationID,
		RecordedAt:            recordedAt,
		Paths:                 paths,
	}
}

func toRPCBlameContextResult(res agent.BlameContextResult) rpc.BlameContextReadResult {
	items := make([]rpc.BlameTodoItem, len(res.PlanRef.Items))
	for i, it := range res.PlanRef.Items {
		items[i] = rpc.BlameTodoItem(it)
	}
	diffs := make([]rpc.BlameDiffEntry, len(res.Diffs))
	for i, d := range res.Diffs {
		diffs[i] = rpc.BlameDiffEntry(d)
	}
	return rpc.BlameContextReadResult{
		SchemaVersion: res.SchemaVersion,
		EditID:        res.EditID,
		ApplicationID: res.ApplicationID,
		WorkspaceID:   res.WorkspaceID,
		RepoID:        res.RepoID,
		Origin:        rpc.BlameOriginRef(res.Origin),
		PromptRef:     rpc.BlamePromptRef(res.PromptRef),
		PlanRef: rpc.BlamePlanRef{
			ThreadID:  res.PlanRef.ThreadID,
			TurnID:    res.PlanRef.TurnID,
			CallID:    res.PlanRef.CallID,
			Seq:       res.PlanRef.Seq,
			Hash:      res.PlanRef.Hash,
			Available: res.PlanRef.Available,
			ItemCount: res.PlanRef.ItemCount,
			Truncated: res.PlanRef.Truncated,
			Items:     items,
		},
		ToolCallRef: rpc.BlameToolCallRef(res.ToolCallRef),
		Diffs:       diffs,
	}
}

func toRPCBlameStatusResult(res agent.BlameStatusResult) rpc.BlameStatusResult {
	threads := make([]rpc.BlameThreadWatermark, len(res.Threads))
	for i, tw := range res.Threads {
		threads[i] = rpc.BlameThreadWatermark(tw)
	}
	return rpc.BlameStatusResult{
		SchemaVersion:             res.SchemaVersion,
		WorkspaceID:               res.WorkspaceID,
		RepoID:                    res.RepoID,
		ThreadCount:               res.ThreadCount,
		DamagedThreadCount:        res.DamagedThreadCount,
		EditCount:                 res.EditCount,
		ApplicationCount:          res.ApplicationCount,
		InstalledApplicationCount: res.InstalledApplicationCount,
		LegacyApplicationCount:    res.LegacyApplicationCount,
		VersionCount:              res.VersionCount,
		FileCount:                 res.FileCount,
		AliasCount:                res.AliasCount,
		ExcludedPathCount:         res.ExcludedPathCount,
		Threads:                   threads,
		AliasWatermark:            rpc.BlameAliasWatermark(res.AliasWatermark),
	}
}

func toAgentAliasRecordParams(p rpc.BlameAliasRecordParams) agent.BlameAliasRecordParams {
	files := make([]agent.BlameAliasFileInput, len(p.Files))
	for i, fi := range p.Files {
		sources := make([]agent.BlameAliasSourceInput, len(fi.Sources))
		for j, src := range fi.Sources {
			sources[j] = agent.BlameAliasSourceInput(src)
		}
		files[i] = agent.BlameAliasFileInput{
			Path:            fi.Path,
			FromPath:        fi.FromPath,
			Op:              fi.Op,
			SourceVersionID: fi.SourceVersionID,
			BlobSHA:         fi.BlobSHA,
			Content:         fi.Content,
			Sources:         sources,
		}
	}
	return agent.BlameAliasRecordParams{
		WorkspaceRoot: p.WorkspaceRoot,
		ThreadID:      p.ThreadID,
		AliasID:       p.AliasID,
		Kind:          p.Kind,
		TargetCommit:  p.TargetCommit,
		SourceCommits: p.SourceCommits,
		ParentCommits: p.ParentCommits,
		Files:         files,
	}
}

func toRPCBlameAliasRecordResult(res agent.BlameAliasRecordResult) rpc.BlameAliasRecordResult {
	files := make([]rpc.BlameAliasFileResult, len(res.Files))
	for i, f := range res.Files {
		files[i] = rpc.BlameAliasFileResult(f)
	}
	return rpc.BlameAliasRecordResult{
		SchemaVersion: res.SchemaVersion,
		AliasID:       res.AliasID,
		WorkspaceID:   res.WorkspaceID,
		RepoID:        res.RepoID,
		Kind:          res.Kind,
		TargetCommit:  res.TargetCommit,
		Replayed:      res.Replayed,
		Files:         files,
	}
}
