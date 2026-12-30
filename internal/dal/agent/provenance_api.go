package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/textdiff"
	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dal/tool/snapshot"
)

var (
	osStat        = os.Stat
	readFileBytes = os.ReadFile
)

func (p *provenanceProjection) resolveWorkspaceRoot(explicitRoot, threadID string) (string, error) {
	if trimmed := strings.TrimSpace(explicitRoot); trimmed != "" {
		return trimmed, nil
	}
	if tid := strings.TrimSpace(threadID); tid != "" {
		if td := p.threadsByID[tid]; td != nil && td.created.Cwd != "" {
			return td.created.Cwd, nil
		}
		return "", fmt.Errorf("%w: thread %s", ErrProvenanceNotFound, tid)
	}
	for i := len(p.threads) - 1; i >= 0; i-- {
		if p.threads[i].created.Cwd != "" {
			return p.threads[i].created.Cwd, nil
		}
	}
	return "", errors.New("provenance: workspaceRoot or threadId is required")
}

func (h *Host) BlameStatus(ctx context.Context, params BlameStatusParams) (BlameStatusResult, error) {
	if err := ctx.Err(); err != nil {
		return BlameStatusResult{}, err
	}
	h.provenanceMu.Lock()
	defer h.provenanceMu.Unlock()

	proj, err := h.buildProvenanceProjection()
	if err != nil {
		return BlameStatusResult{}, err
	}
	var filterWS, repoID string
	if strings.TrimSpace(params.WorkspaceRoot) != "" || strings.TrimSpace(params.ThreadID) != "" {
		wsRoot, werr := proj.resolveWorkspaceRoot(params.WorkspaceRoot, params.ThreadID)
		if werr != nil {
			return BlameStatusResult{}, werr
		}
		filterWS, repoID, _ = ResolveWorkspaceIdentity(wsRoot)
	}
	return proj.computeStatus(filterWS, repoID), nil
}

func (p *provenanceProjection) computeStatus(filterWS, repoID string) BlameStatusResult {
	res := BlameStatusResult{
		SchemaVersion:  event.ProvenanceSchemaVersion,
		WorkspaceID:    filterWS,
		RepoID:         repoID,
		Threads:        p.collectScopedThreads(filterWS),
		AliasWatermark: p.aliasWM,
	}
	res.ThreadCount = len(res.Threads)
	for _, tw := range res.Threads {
		if tw.Status == "damaged" {
			res.DamagedThreadCount++
		}
	}
	p.populateScopedAppCounts(&res, filterWS)
	counts := p.countScopedArtifacts(filterWS)
	res.VersionCount = counts.versions
	res.FileCount = counts.files
	res.AliasCount = counts.aliases
	res.ExcludedPathCount = counts.excluded
	return res
}

func (p *provenanceProjection) collectScopedThreads(filterWS string) []BlameThreadWatermark {
	out := make([]BlameThreadWatermark, 0, len(p.threads))
	for _, td := range p.threads {
		if !matchesWorkspaceFilter(td.created.Cwd, filterWS) {
			continue
		}
		out = append(out, td.watermark)
	}
	return out
}

func matchesWorkspaceFilter(cwd, filterWS string) bool {
	if filterWS == "" {
		return true
	}
	ws, _, _ := ResolveWorkspaceIdentity(cwd)
	return ws == filterWS
}

func (p *provenanceProjection) populateScopedAppCounts(res *BlameStatusResult, filterWS string) {
	editsSeen := make(map[string]bool)
	for _, app := range p.appOrder {
		if filterWS != "" && app.event.WorkspaceID != filterWS {
			continue
		}
		res.ApplicationCount++
		editsSeen[app.event.EditID] = true
		if app.legacy {
			res.LegacyApplicationCount++
		}
		if isApplicationInstalled(app.event) {
			res.InstalledApplicationCount++
		}
	}
	res.EditCount = len(editsSeen)
}

type scopedArtifactCounts struct {
	versions int
	files    int
	aliases  int
	excluded int
}

func (p *provenanceProjection) countScopedArtifacts(filterWS string) scopedArtifactCounts {
	var out scopedArtifactCounts
	for _, node := range p.versions {
		if filterWS == "" || node.workspaceID == filterWS {
			out.versions++
		}
	}
	out.files = countScopedSetKeys(p.filesSeen, filterWS)
	out.excluded = countScopedSetKeys(p.excludedPaths, filterWS)
	for _, al := range p.aliasOrder {
		if filterWS == "" || al.WorkspaceID == filterWS {
			out.aliases++
		}
	}
	return out
}

func countScopedSetKeys(set map[string]struct{}, filterWS string) int {
	if filterWS == "" {
		return len(set)
	}
	prefix := filterWS + "\x00"
	n := 0
	for key := range set {
		if strings.HasPrefix(key, prefix) {
			n++
		}
	}
	return n
}

func isApplicationInstalled(edit event.EditApplied) bool {
	for _, ap := range edit.Paths {
		if ap.PathState == tool.PathAfter {
			return true
		}
	}
	return false
}

func (h *Host) ChangeRead(ctx context.Context, params ChangeReadParams) (ChangeReadResult, error) {
	if err := ctx.Err(); err != nil {
		return ChangeReadResult{}, err
	}
	h.provenanceMu.Lock()
	defer h.provenanceMu.Unlock()

	proj, err := h.buildProvenanceProjection()
	if err != nil {
		return ChangeReadResult{}, err
	}
	app, err := proj.lookupApplication(params)
	if err != nil {
		return ChangeReadResult{}, err
	}
	return formatChangeReadResult(app), nil
}

func (p *provenanceProjection) lookupApplication(params ChangeReadParams) (*projectedApp, error) {
	if id := strings.TrimSpace(params.ApplicationID); id != "" {
		if app := p.appsByID[id]; app != nil {
			return app, nil
		}
		return nil, fmt.Errorf("%w: application %s", ErrProvenanceNotFound, id)
	}
	if eid := strings.TrimSpace(params.EditID); eid != "" {
		list := p.appsByEditID[eid]
		if len(list) > 0 {
			return list[len(list)-1], nil
		}
		return nil, fmt.Errorf("%w: edit %s", ErrProvenanceNotFound, eid)
	}
	if tid := strings.TrimSpace(params.ThreadID); tid != "" && strings.TrimSpace(params.CallID) != "" {
		if app := p.appsByCallKey[callLookupKey(tid, strings.TrimSpace(params.CallID), params.StartSeq)]; app != nil {
			return app, nil
		}
		return nil, fmt.Errorf("%w: call %s in thread %s", ErrProvenanceNotFound, params.CallID, tid)
	}
	return nil, errors.New("provenance: applicationId, editId, or (threadId, callId) is required")
}

func formatChangeReadResult(app *projectedApp) ChangeReadResult {
	e := app.event
	paths := make([]ChangePathDetail, 0, len(e.Paths))
	for _, ap := range e.Paths {
		var splices []event.AppliedSplice
		if ap.CapturePolicy != event.CaptureExcluded {
			splices = slices.Clone(ap.Splices)
		}
		paths = append(paths, ChangePathDetail{
			Path:            ap.Path,
			FromPath:        ap.FromPath,
			FileID:          ap.FileID,
			Op:              ap.Op,
			PathState:       ap.PathState,
			Installed:       ap.PathState == tool.PathAfter,
			Outcome:         ap.Outcome,
			ParentVersionID: ap.ParentVersionID,
			ResultVersionID: ap.ResultVersionID,
			PreSHA:          ap.PreSHA,
			PostSHA:         ap.PostSHA,
			ObservedSHA:     ap.ObservedSHA,
			TotalBytes:      ap.TotalBytes,
			CapturePolicy:   ap.CapturePolicy,
			Splices:         splices,
		})
	}
	return ChangeReadResult{
		SchemaVersion: e.SchemaVersion,
		EditID:        e.EditID,
		ApplicationID: e.ApplicationID,
		WorkspaceID:   e.WorkspaceID,
		RepoID:        e.RepoID,
		Origin: BlameOriginRef{
			ThreadID:     e.OriginThreadID,
			TurnID:       e.OriginTurnID,
			StartSeq:     e.OriginStartSeq,
			StartHash:    e.OriginStartHash,
			CallID:       e.CallID,
			InvocationID: e.InvocationID,
		},
		Tool:                  e.Tool,
		Style:                 e.Style,
		Outcome:               e.Outcome,
		CommitState:           e.CommitState,
		Installed:             isApplicationInstalled(e),
		Legacy:                app.legacy,
		Interference:          e.Interference,
		SupersededBy:          e.SupersededBy,
		RestoresApplicationID: e.RestoresApplicationID,
		RecordedAt:            e.RecordedAt,
		Paths:                 paths,
	}
}

func (h *Host) BlameContextRead(ctx context.Context, params BlameContextParams) (BlameContextResult, error) {
	if err := ctx.Err(); err != nil {
		return BlameContextResult{}, err
	}
	maxBytes, err := resolveContextMaxBytes(params.MaxBytes)
	if err != nil {
		return BlameContextResult{}, err
	}
	h.provenanceMu.Lock()
	defer h.provenanceMu.Unlock()

	proj, err := h.buildProvenanceProjection()
	if err != nil {
		return BlameContextResult{}, err
	}
	app, err := proj.lookupApplication(ChangeReadParams{
		ApplicationID: params.ApplicationID,
		EditID:        params.EditID,
	})
	if err != nil {
		return BlameContextResult{}, err
	}
	return proj.buildBlameContext(app, params, maxBytes)
}

func resolveContextMaxBytes(requested int) (int, error) {
	if requested < 0 || requested > MaxContextResponseBytes {
		return 0, fmt.Errorf("%w: maxBytes %d outside [0, %d]", ErrProvenanceLimit, requested, MaxContextResponseBytes)
	}
	if requested == 0 {
		return DefaultContextMaxBytes, nil
	}
	return requested, nil
}

func (p *provenanceProjection) buildBlameContext(app *projectedApp, params BlameContextParams, maxBytes int) (BlameContextResult, error) {
	e := app.event
	td := p.threadsByID[e.OriginThreadID]
	remaining := maxBytes
	promptRef, err := p.resolvePromptRef(td, e.OriginTurnID, params.IncludePrompt, remaining)
	if err != nil {
		return BlameContextResult{}, err
	}
	if params.IncludePrompt {
		remaining = max(remaining-len(promptRef.Text), 0)
	}
	planRef, usedPlan, err := p.resolvePlanRef(td, e.OriginStartSeq, params.IncludePlan, remaining)
	if err != nil {
		return BlameContextResult{}, err
	}
	if params.IncludePlan {
		remaining = max(remaining-usedPlan, 0)
	}
	callRef := p.resolveToolCallRef(td, app)
	var diffs []BlameDiffEntry
	if params.IncludeDiff {
		diffs, err = p.resolveBoundedDiffs(app, remaining)
		if err != nil {
			return BlameContextResult{}, err
		}
	}
	return BlameContextResult{
		SchemaVersion: e.SchemaVersion,
		EditID:        e.EditID,
		ApplicationID: e.ApplicationID,
		WorkspaceID:   e.WorkspaceID,
		RepoID:        e.RepoID,
		Origin: BlameOriginRef{
			ThreadID:     e.OriginThreadID,
			TurnID:       e.OriginTurnID,
			StartSeq:     e.OriginStartSeq,
			StartHash:    e.OriginStartHash,
			CallID:       e.CallID,
			InvocationID: e.InvocationID,
		},
		PromptRef:   promptRef,
		PlanRef:     planRef,
		ToolCallRef: callRef,
		Diffs:       diffs,
	}, nil
}

func (p *provenanceProjection) resolvePromptRef(td *threadReplayData, turnID string, include bool, maxBytes int) (BlamePromptRef, error) {
	if td == nil || turnID == "" {
		return BlamePromptRef{TurnID: turnID}, nil
	}
	for i, rec := range td.records {
		msg, ok := rec.Event.(event.UserMessage)
		if !ok || msg.TurnID != turnID {
			continue
		}
		text, err := p.host.loadText(msg.Text, msg.TextBlob)
		if err != nil {
			return BlamePromptRef{
				ThreadID: td.id, TurnID: turnID, ItemID: msg.ItemID, Seq: rec.Seq, Hash: td.hashes[i], Kind: msg.Kind,
			}, nil
		}
		masked, merr := p.host.mask(text)
		if merr != nil {
			return BlamePromptRef{}, merr
		}
		ref := BlamePromptRef{
			ThreadID:  td.id,
			TurnID:    turnID,
			ItemID:    msg.ItemID,
			Seq:       rec.Seq,
			Hash:      td.hashes[i],
			Kind:      msg.Kind,
			Available: true,
			Bytes:     len(masked),
		}
		if include {
			ref.Text, ref.Truncated = truncateUTF8Bounded(masked, maxBytes)
		}
		return ref, nil
	}
	return BlamePromptRef{ThreadID: td.id, TurnID: turnID}, nil
}

func (p *provenanceProjection) resolvePlanRef(td *threadReplayData, cutoffSeq uint64, include bool, maxBytes int) (BlamePlanRef, int, error) {
	if td == nil {
		return BlamePlanRef{}, 0, nil
	}
	ref, items := p.findLastTodoPlan(td, cutoffSeq)
	if !ref.Available || !include {
		return ref, 0, nil
	}
	res, err := p.maskAndBoundTodoItems(items, maxBytes)
	if err != nil {
		return BlamePlanRef{}, 0, err
	}
	ref.Items = res.items
	ref.Truncated = res.truncated
	return ref, res.used, nil
}

func (p *provenanceProjection) findLastTodoPlan(td *threadReplayData, cutoffSeq uint64) (BlamePlanRef, []event.TodoItem) {
	ref := BlamePlanRef{ThreadID: td.id}
	var items []event.TodoItem
	for i, rec := range td.records {
		if cutoffSeq > 0 && rec.Seq > cutoffSeq {
			break
		}
		st, ok := rec.Event.(event.ToolStarted)
		if !ok || st.Tool != "todo" {
			continue
		}
		parsed, ok := p.extractTodoItems(st)
		if !ok {
			continue
		}
		ref = BlamePlanRef{
			ThreadID:  td.id,
			TurnID:    st.TurnID,
			CallID:    st.CallID,
			Seq:       rec.Seq,
			Hash:      td.hashes[i],
			Available: true,
			ItemCount: len(parsed),
		}
		items = parsed
	}
	return ref, items
}

func (p *provenanceProjection) extractTodoItems(st event.ToolStarted) ([]event.TodoItem, bool) {
	var acc event.State
	_ = acc.Apply(1, event.SessionCreated{
		ID: "tmp", Cwd: "/w", Model: "m", Approval: "auto", Sandbox: "off", Runner: "local",
	})
	_ = acc.Apply(2, event.TurnStarted{TurnID: cmp.Or(st.TurnID, "t")})
	rawArgs, err := p.host.loadRaw(st.Args, st.ArgsBlob)
	if err != nil {
		return nil, false
	}
	assistant := event.AssistantMessage{
		ItemID:     "a",
		TurnID:     cmp.Or(st.TurnID, "t"),
		StopReason: "tool_calls",
		ToolCalls:  []event.ToolCall{{ID: st.CallID, Name: "todo", Args: rawArgs}},
	}
	if err := acc.Apply(3, assistant); err != nil {
		return nil, false
	}
	stCopy := st
	stCopy.TurnID = cmp.Or(st.TurnID, "t")
	stCopy.Args, stCopy.ArgsBlob = rawArgs, nil
	if err := acc.Apply(4, stCopy); err != nil {
		return nil, false
	}
	completed := event.ToolCompleted{CallID: st.CallID, OK: true, Recovered: "none"}
	if err := acc.Apply(5, completed); err != nil {
		return nil, false
	}
	return acc.Todos, len(acc.Todos) > 0
}

type boundedTodoResult struct {
	items     []event.TodoItem
	used      int
	truncated bool
}

func (p *provenanceProjection) maskAndBoundTodoItems(items []event.TodoItem, maxBytes int) (boundedTodoResult, error) {
	if maxBytes <= 0 {
		return boundedTodoResult{truncated: len(items) > 0}, nil
	}
	var res boundedTodoResult
	for _, item := range items {
		masked, err := p.host.mask(item.Text)
		if err != nil {
			return boundedTodoResult{}, err
		}
		if appendBoundedTodoItem(&res, masked, item.Status, maxBytes) {
			break
		}
	}
	return res, nil
}

func appendBoundedTodoItem(res *boundedTodoResult, masked, status string, maxBytes int) bool {
	if res.used+len(masked) <= maxBytes {
		res.used += len(masked)
		res.items = append(res.items, event.TodoItem{Text: masked, Status: status})
		return false
	}
	if rem := max(maxBytes-res.used, 0); rem > 0 {
		cut, _ := truncateUTF8Bounded(masked, rem)
		res.used += len(cut)
		res.items = append(res.items, event.TodoItem{Text: cut, Status: status})
	}
	res.truncated = true
	return true
}

func (p *provenanceProjection) resolveToolCallRef(td *threadReplayData, app *projectedApp) BlameToolCallRef {
	e := app.event
	ref := BlameToolCallRef{
		ThreadID:  e.OriginThreadID,
		TurnID:    e.OriginTurnID,
		CallID:    e.CallID,
		Tool:      e.Tool,
		Style:     e.Style,
		StartSeq:  e.OriginStartSeq,
		StartHash: e.OriginStartHash,
		Outcome:   e.Outcome,
	}
	if td == nil || e.CallID == "" {
		return ref
	}
	return scanToolCompletionRef(td, e, app.receiptSeq, ref)
}

func scanToolCompletionRef(td *threadReplayData, e event.EditApplied, receiptSeq uint64, ref BlameToolCallRef) BlameToolCallRef {
	for i, rec := range td.records {
		if rec.Seq <= max(e.OriginStartSeq, receiptSeq) {
			continue
		}
		if completionScanBoundary(rec.Event, e.OriginTurnID) {
			break
		}
		if done, ok := rec.Event.(event.ToolCompleted); ok && done.CallID == e.CallID {
			ref.CompletedSeq = rec.Seq
			ref.CompletedHash = td.hashes[i]
			break
		}
	}
	return ref
}

func completionScanBoundary(ev event.Event, originTurnID string) bool {
	if originTurnID == "" {
		return false
	}
	if started, ok := ev.(event.TurnStarted); ok {
		return started.TurnID != originTurnID
	}
	if completed, ok := ev.(event.TurnCompleted); ok {
		return completed.TurnID == originTurnID
	}
	return false
}

func (p *provenanceProjection) resolveBoundedDiffs(app *projectedApp, maxBytes int) ([]BlameDiffEntry, error) {
	out := make([]BlameDiffEntry, 0, len(app.event.Paths))
	remaining := maxBytes
	for _, ap := range app.event.Paths {
		if ap.CapturePolicy == event.CaptureExcluded {
			out = append(out, BlameDiffEntry{
				Path:          ap.Path,
				Op:            ap.Op,
				CapturePolicy: ap.CapturePolicy,
				Withheld:      true,
			})
			continue
		}
		entry, used, err := p.buildSingleBoundedDiff(app, ap, remaining)
		if err != nil {
			return nil, err
		}
		remaining = max(remaining-used, 0)
		out = append(out, entry)
	}
	return out, nil
}

func (p *provenanceProjection) buildSingleBoundedDiff(app *projectedApp, ap event.AppliedPath, limit int) (BlameDiffEntry, int, error) {
	entry := BlameDiffEntry{
		Path:          ap.Path,
		Op:            ap.Op,
		CapturePolicy: ap.CapturePolicy,
	}
	preText, preOK := p.loadVerifiedDisplayBlob(lookupBlobMap(app.preBlobs, ap.Path, ap.FromPath), ap.PreSHA == "")
	postText, postOK := p.loadVerifiedDisplayBlob(lookupBlobMap(app.postBlobs, ap.Path, ap.FromPath), ap.PostSHA == "")
	if !preOK || !postOK {
		entry.Unavailable = true
		return entry, 0, nil
	}
	oldName := "a/" + cmp.Or(ap.FromPath, ap.Path)
	diffText, _, derr := textdiff.Unified(oldName, "b/"+ap.Path, []byte(preText), []byte(postText), 3)
	if derr != nil {
		entry.Unavailable = true
		return entry, 0, nil
	}
	masked, err := p.host.mask(diffText)
	if err != nil {
		return BlameDiffEntry{}, 0, err
	}
	entry.Diff, entry.Truncated = truncateUTF8Bounded(masked, limit)
	return entry, len(entry.Diff), nil
}

func (p *provenanceProjection) loadVerifiedDisplayBlob(ref *event.BlobRef, emptyAllowed bool) (string, bool) {
	if emptyAllowed && ref == nil {
		return "", true
	}
	if ref == nil {
		return "", false
	}
	data, err := p.host.journal.Blob(ref.Blob)
	if err != nil {
		return "", false
	}
	if int64(len(data)) != ref.Bytes || snapshot.Digest(data) != ref.Blob {
		return "", false
	}
	return string(data), true
}

func truncateUTF8Bounded(text string, limit int) (string, bool) {
	if len(text) <= limit {
		return text, false
	}
	if limit <= 0 {
		return "", len(text) > 0
	}
	return event.CutText(text, limit), true
}

func (h *Host) BlameQuery(ctx context.Context, params BlameQueryParams) (BlameQueryResult, error) {
	if err := ctx.Err(); err != nil {
		return BlameQueryResult{}, err
	}
	if err := validateQueryRangeMode(params); err != nil {
		return BlameQueryResult{}, err
	}
	h.provenanceMu.Lock()
	defer h.provenanceMu.Unlock()

	proj, err := h.buildProvenanceProjection()
	if err != nil {
		return BlameQueryResult{}, err
	}
	switch {
	case strings.TrimSpace(params.VersionID) != "":
		return proj.queryByVersionID(ctx, params)
	case strings.TrimSpace(params.Commit) != "":
		return proj.queryByCommit(ctx, params)
	default:
		return proj.queryWorkingTree(ctx, params)
	}
}

func validateQueryRangeMode(params BlameQueryParams) error {
	hasBytes := params.StartByte != nil || params.EndByte != nil
	hasLines := params.StartLine != nil || params.EndLine != nil
	if hasBytes && hasLines {
		return fmt.Errorf("%w: specify either byte range or line range, not both", ErrProvenanceInvalidRange)
	}
	if hasBytes && !validOptionalRange(params.StartByte, params.EndByte, 0) {
		return ErrProvenanceInvalidRange
	}
	if hasLines && !validOptionalRange(params.StartLine, params.EndLine, 1) {
		return ErrProvenanceInvalidRange
	}
	return nil
}

func validOptionalRange(start, end *int, minStart int) bool {
	return start != nil && end != nil && *start >= minStart && *end >= *start
}

func (p *provenanceProjection) queryByVersionID(ctx context.Context, params BlameQueryParams) (BlameQueryResult, error) {
	vid := strings.TrimSpace(params.VersionID)
	node := p.versions[vid]
	if node == nil {
		return BlameQueryResult{}, fmt.Errorf("%w: version %s", ErrProvenanceNotFound, vid)
	}
	if node.capturePolicy == event.CaptureExcluded {
		return withheldQueryResult(node.workspaceID, node.repoID, "version", node.path, node.fileID, node.versionID, ""), nil
	}
	rawBytes, hasRaw := p.loadNodeRawBytes(ctx, params, node)
	return p.formatNodeQueryResult("version", "", node, rawBytes, hasRaw, params)
}

func (p *provenanceProjection) loadNodeRawBytes(ctx context.Context, params BlameQueryParams, node *versionNode) ([]byte, bool) {
	if data, ok := p.rawBytesForVersion(node); ok {
		return data, true
	}
	wsRoot, err := p.resolveWorkspaceRoot(params.WorkspaceRoot, params.ThreadID)
	if err != nil || wsRoot == "" || node.contentSHA == "" {
		return nil, false
	}
	return loadMatchingWorkspaceOrGitBytes(ctx, wsRoot, params.Commit, node.path, node.contentSHA)
}

func loadMatchingWorkspaceOrGitBytes(ctx context.Context, wsRoot, commit, relPath, wantSHA string) ([]byte, bool) {
	if live, rerr := readBoundedDiskFile(absPath(wsRoot, relPath)); rerr == nil && snapshot.Digest(live) == wantSHA {
		return live, true
	}
	if strings.TrimSpace(commit) == "" {
		return nil, false
	}
	gitBytes, ok := readGitCommitFile(ctx, wsRoot, commit, relPath)
	return gitBytes, ok && snapshot.Digest(gitBytes) == wantSHA
}

type queryByteBounds struct {
	start           int
	end             int
	unavailableOnly bool
}

func (p *provenanceProjection) formatNodeQueryResult( //nolint:revive // internal formatter combines node, raw bytes, and request bounds
	targetKind, commit string,
	node *versionNode,
	rawBytes []byte,
	hasRaw bool,
	params BlameQueryParams,
) (BlameQueryResult, error) {
	var table fileLineTable
	totalBytes := node.totalBytes
	if hasRaw {
		table = indexFileLines(rawBytes)
		totalBytes = table.totalBytes
	}
	bounds, err := resolveTargetByteBounds(params, totalBytes, table, hasRaw)
	if err != nil {
		return BlameQueryResult{}, err
	}
	res := BlameQueryResult{
		SchemaVersion:   event.ProvenanceSchemaVersion,
		WorkspaceID:     node.workspaceID,
		RepoID:          node.repoID,
		TargetKind:      targetKind,
		Path:            node.path,
		FileID:          node.fileID,
		VersionID:       node.versionID,
		Commit:          commit,
		ContentSHA:      node.contentSHA,
		TotalBytes:      totalBytes,
		TotalLines:      len(table.lines),
		ValidUTF8:       !hasRaw || table.validUTF8,
		LineEnding:      cmp.Or(table.lineEnding, "none"),
		HasFinalNewline: table.hasFinalNewline,
		CapturePolicy:   node.capturePolicy,
	}
	if bounds.unavailableOnly {
		res.Spans = []BlameSpan{{
			StartLine: *params.StartLine,
			EndLine:   *params.EndLine,
			State:     AttrUnavailable,
			Evidence:  EvidenceBlobUnavailable,
			Reason:    cmp.Or(node.unavailableReason, "raw_line_index_unavailable"),
		}}
		return res, nil
	}
	if node.unavailableReason != "" {
		sLine, eLine := table.bytesToLineRange(bounds.start, bounds.end)
		res.Spans = []BlameSpan{{
			StartByte: bounds.start, EndByte: bounds.end, StartLine: sLine, EndLine: eLine,
			State: AttrUnavailable, Evidence: EvidenceBlobUnavailable, Reason: node.unavailableReason,
		}}
		return res, nil
	}
	filled := fillUnknownGaps(node.spans, bounds.start, bounds.end)
	res.Spans = p.materializeBlameSpans(filled, table, hasRaw)
	return res, nil
}

func resolveTargetByteBounds(params BlameQueryParams, totalBytes int, table fileLineTable, hasRaw bool) (queryByteBounds, error) {
	if params.StartLine != nil {
		if !hasRaw {
			return queryByteBounds{unavailableOnly: true}, nil
		}
		s, e, err := table.lineRangeToBytes(*params.StartLine, *params.EndLine)
		return queryByteBounds{start: s, end: e}, err
	}
	if params.StartByte != nil {
		if (totalBytes > 0 && *params.EndByte > totalBytes) || (hasRaw && totalBytes == 0 && *params.EndByte > 0) {
			return queryByteBounds{}, ErrProvenanceInvalidRange
		}
		return queryByteBounds{start: *params.StartByte, end: *params.EndByte}, nil
	}
	return queryByteBounds{start: 0, end: totalBytes}, nil
}

func (p *provenanceProjection) materializeBlameSpans(spans []rawSpan, table fileLineTable, hasRaw bool) []BlameSpan {
	out := make([]BlameSpan, 0, len(spans))
	for _, sp := range spans {
		var sLine, eLine int
		if hasRaw {
			sLine, eLine = table.bytesToLineRange(sp.start, sp.end)
		}
		out = append(out, BlameSpan{
			StartByte:       sp.start,
			EndByte:         sp.end,
			StartLine:       sLine,
			EndLine:         eLine,
			State:           sp.state,
			Evidence:        sp.ev,
			Reason:          sp.reason,
			Attributions:    p.expandAttributions(sp.appIDs),
			SourceVersionID: sp.srcVer,
		})
	}
	return out
}

func (p *provenanceProjection) expandAttributions(appIDs []string) []BlameAttribution {
	if len(appIDs) == 0 {
		return nil
	}
	out := make([]BlameAttribution, 0, len(appIDs))
	for _, id := range appIDs {
		app := p.appsByID[id]
		if app == nil {
			continue
		}
		e := app.event
		out = append(out, BlameAttribution{
			EditID:        e.EditID,
			ApplicationID: e.ApplicationID,
			Tool:          e.Tool,
			Style:         e.Style,
			Outcome:       e.Outcome,
			Origin: BlameOriginRef{
				ThreadID:     e.OriginThreadID,
				TurnID:       e.OriginTurnID,
				StartSeq:     e.OriginStartSeq,
				StartHash:    e.OriginStartHash,
				CallID:       e.CallID,
				InvocationID: e.InvocationID,
			},
		})
	}
	return out
}

func withheldQueryResult(wsID, repoID, targetKind, relPath, fileID, verID, commit string) BlameQueryResult { //nolint:revive // internal helper constructs complete withheld envelope
	return BlameQueryResult{
		SchemaVersion: event.ProvenanceSchemaVersion,
		WorkspaceID:   wsID,
		RepoID:        repoID,
		TargetKind:    targetKind,
		Path:          relPath,
		FileID:        fileID,
		VersionID:     verID,
		Commit:        commit,
		ValidUTF8:     true,
		LineEnding:    "none",
		CapturePolicy: event.CaptureExcluded,
		Spans: []BlameSpan{{
			State:    AttrWithheld,
			Evidence: EvidencePolicyWithheld,
			Reason:   "path_excluded_by_policy",
		}},
	}
}

type rawSnapshotQuerySpec struct {
	wsID       string
	repoID     string
	targetKind string
	path       string
	fileID     string
	commit     string
	sha        string
	rawBytes   []byte
	spans      []rawSpan
}

func (p *provenanceProjection) queryByCommit(ctx context.Context, params BlameQueryParams) (BlameQueryResult, error) {
	if strings.TrimSpace(params.Path) == "" {
		return BlameQueryResult{}, errors.New("provenance: path is required when querying a commit")
	}
	wsRoot, err := p.resolveWorkspaceRoot(params.WorkspaceRoot, params.ThreadID)
	if err != nil {
		return BlameQueryResult{}, err
	}
	wsID, repoID, canonicalRoot := ResolveWorkspaceIdentity(wsRoot)
	rel := cleanRelSlashPath(canonicalRoot, params.Path)
	commit := strings.TrimSpace(params.Commit)
	if p.host.IsProvenanceExcluded(canonicalRoot, rel) {
		return withheldQueryResult(wsID, repoID, "commit", maskPathSafe(p.host, rel), "", "", commit), nil
	}
	if vid := p.commitPaths[commitPathKey(wsID, commit, rel)]; vid != "" {
		if node := p.versions[vid]; node != nil {
			return p.queryBoundCommitNode(ctx, canonicalRoot, commit, rel, node, params)
		}
	}
	gitBytes, ok := readGitCommitFile(ctx, canonicalRoot, commit, rel)
	if !ok {
		return BlameQueryResult{}, fmt.Errorf("%w: commit %s path %s", ErrProvenanceNotFound, commit, rel)
	}
	sha := snapshot.Digest(gitBytes)
	return p.formatRawBytesResult(rawSnapshotQuerySpec{
		wsID: wsID, repoID: repoID, targetKind: "commit", path: maskPathSafe(p.host, rel),
		commit: commit, sha: sha, rawBytes: gitBytes,
		spans: p.correspondenceSpansForSHA(wsID, sha, len(gitBytes)),
	}, params)
}

func (p *provenanceProjection) queryBoundCommitNode( //nolint:revive // internal helper formats bound commit version node
	ctx context.Context,
	canonicalRoot, commit, rel string,
	node *versionNode,
	params BlameQueryParams,
) (BlameQueryResult, error) {
	if node.capturePolicy == event.CaptureExcluded {
		return withheldQueryResult(node.workspaceID, node.repoID, "commit", node.path, node.fileID, node.versionID, commit), nil
	}
	rawBytes, hasRaw := readGitCommitFile(ctx, canonicalRoot, commit, rel)
	if hasRaw && node.contentSHA != "" {
		sha := snapshot.Digest(rawBytes)
		if sha != node.contentSHA {
			return p.formatRawBytesResult(rawSnapshotQuerySpec{
				wsID: node.workspaceID, repoID: node.repoID, targetKind: "commit", path: maskPathSafe(p.host, rel),
				commit: commit, sha: sha, rawBytes: rawBytes,
				spans: p.correspondenceSpansForSHA(node.workspaceID, sha, len(rawBytes)),
			}, params)
		}
	}
	if !hasRaw {
		rawBytes, hasRaw = p.loadNodeRawBytes(ctx, params, node)
	}
	return p.formatNodeQueryResult("commit", commit, node, rawBytes, hasRaw, params)
}

func (p *provenanceProjection) queryWorkingTree(ctx context.Context, params BlameQueryParams) (BlameQueryResult, error) {
	_ = ctx
	if strings.TrimSpace(params.Path) == "" {
		return BlameQueryResult{}, errors.New("provenance: path, versionId, or commit is required")
	}
	wsRoot, err := p.resolveWorkspaceRoot(params.WorkspaceRoot, params.ThreadID)
	if err != nil {
		return BlameQueryResult{}, err
	}
	wsID, repoID, canonicalRoot := ResolveWorkspaceIdentity(wsRoot)
	rel := cleanRelSlashPath(canonicalRoot, params.Path)
	maskedRel := maskPathSafe(p.host, rel)
	if p.host.IsProvenanceExcluded(canonicalRoot, rel) {
		return withheldQueryResult(wsID, repoID, "working_tree", maskedRel, "", "", ""), nil
	}
	liveBytes, err := readBoundedDiskFile(absPath(canonicalRoot, rel))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return BlameQueryResult{}, fmt.Errorf("%w: %s", ErrProvenanceNotFound, maskedRel)
		}
		return BlameQueryResult{}, err
	}
	liveSHA := snapshot.Digest(liveBytes)
	if exp := strings.TrimSpace(params.ExpectedSHA); exp != "" && exp != liveSHA {
		return BlameQueryResult{}, fmt.Errorf("%w: expected %s, observed %s", ErrProvenanceStale, exp, liveSHA)
	}
	if node := p.matchDirectWorkingTreeNode(wsID, rel, liveSHA); node != nil {
		return p.formatNodeQueryResult("working_tree", "", node, liveBytes, true, params)
	}
	spans, fileID := p.driftedWorkingTreeSpans(wsID, rel, liveSHA, liveBytes)
	return p.formatRawBytesResult(rawSnapshotQuerySpec{
		wsID: wsID, repoID: repoID, targetKind: "working_tree", path: maskedRel,
		fileID: fileID, sha: liveSHA, rawBytes: liveBytes, spans: spans,
	}, params)
}

func (p *provenanceProjection) matchDirectWorkingTreeNode(wsID, rel, liveSHA string) *versionNode {
	if live, ok := p.livePaths[wsPathKey(wsID, rel)]; ok && !live.deleted && live.contentSHA == liveSHA {
		return p.versions[live.versionID]
	}
	return p.aliasPathSHAs[commitPathKey(wsID, rel, liveSHA)]
}

func (p *provenanceProjection) driftedWorkingTreeSpans(wsID, rel, liveSHA string, liveBytes []byte) ([]rawSpan, string) {
	if corr := p.correspondenceSpansForSHA(wsID, liveSHA, len(liveBytes)); len(corr) > 0 {
		return corr, ""
	}
	live, ok := p.livePaths[wsPathKey(wsID, rel)]
	if !ok || live.deleted || live.versionID == "" {
		return nil, ""
	}
	prevNode := p.versions[live.versionID]
	prevBytes, hasPrev := p.rawBytesForVersion(prevNode)
	if !hasPrev {
		return nil, live.fileID
	}
	surviving := alignSurvivingSpans(prevNode.versionID, prevBytes, liveBytes)
	var out []rawSpan
	for _, sv := range surviving {
		if sv.Ambiguous {
			cands := p.collectAmbiguousCandidates(sv, map[string]bool{})
			if len(cands) > 0 {
				out = append(out, rawSpan{
					start: sv.TargetStart, end: sv.TargetEnd, state: AttrAmbiguous, ev: EvidenceCorrespondence, appIDs: cands, srcVer: sv.SourceVersionID,
				})
			}
			continue
		}
		sliced := sliceRawSpans(prevNode.spans, sv.SourceStart, sv.SourceEnd, sv.TargetStart-sv.SourceStart)
		out = append(out, downgradeSpansToCandidate(sliced, EvidenceCorrespondence)...)
	}
	return coalesceRawSpans(out), live.fileID
}

func (p *provenanceProjection) correspondenceSpansForSHA(wsID, sha string, totalBytes int) []rawSpan {
	usable := filterUsableVersionNodes(p.versionsBySHA[wsPathKey(wsID, sha)])
	if len(usable) == 0 {
		return nil
	}
	allSame, allApps := compareVersionSpanSignatures(usable)
	if allSame {
		return downgradeSpansToCandidate(usable[0].spans, EvidenceCorrespondence)
	}
	return []rawSpan{{
		start:  0,
		end:    totalBytes,
		state:  AttrAmbiguous,
		ev:     EvidenceCorrespondence,
		appIDs: allApps,
	}}
}

func filterUsableVersionNodes(matches []*versionNode) []*versionNode {
	var usable []*versionNode
	for _, m := range matches {
		if m.capturePolicy != event.CaptureExcluded && m.unavailableReason == "" {
			usable = append(usable, m)
		}
	}
	return usable
}

func compareVersionSpanSignatures(usable []*versionNode) (bool, []string) {
	firstSig := spanSignature(usable[0].spans)
	allSame := true
	seenApps := make(map[string]bool)
	var allApps []string
	for _, m := range usable {
		if spanSignature(m.spans) != firstSig {
			allSame = false
		}
		allApps = appendDistinctSpanAppIDs(allApps, seenApps, m.spans)
	}
	slices.Sort(allApps)
	return allSame, allApps
}

func appendDistinctSpanAppIDs(dst []string, seen map[string]bool, spans []rawSpan) []string {
	for _, sp := range spans {
		for _, id := range sp.appIDs {
			if id != "" && !seen[id] {
				seen[id] = true
				dst = append(dst, id)
			}
		}
	}
	return dst
}

func spanSignature(spans []rawSpan) string {
	var b strings.Builder
	for _, sp := range spans {
		fmt.Fprintf(&b, "%d:%d:%s:%s;", sp.start, sp.end, sp.state, strings.Join(sp.appIDs, ","))
	}
	return b.String()
}

func (p *provenanceProjection) formatRawBytesResult(spec rawSnapshotQuerySpec, params BlameQueryParams) (BlameQueryResult, error) {
	table := indexFileLines(spec.rawBytes)
	bounds, err := resolveTargetByteBounds(params, table.totalBytes, table, true)
	if err != nil {
		return BlameQueryResult{}, err
	}
	filled := fillUnknownGaps(spec.spans, bounds.start, bounds.end)
	return BlameQueryResult{
		SchemaVersion:   event.ProvenanceSchemaVersion,
		WorkspaceID:     spec.wsID,
		RepoID:          spec.repoID,
		TargetKind:      spec.targetKind,
		Path:            spec.path,
		FileID:          spec.fileID,
		Commit:          spec.commit,
		ContentSHA:      spec.sha,
		TotalBytes:      table.totalBytes,
		TotalLines:      len(table.lines),
		ValidUTF8:       table.validUTF8,
		LineEnding:      table.lineEnding,
		HasFinalNewline: table.hasFinalNewline,
		CapturePolicy:   event.CaptureCaptured,
		Spans:           p.materializeBlameSpans(filled, table, true),
	}, nil
}
