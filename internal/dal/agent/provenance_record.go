package agent

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dal/tool/snapshot"
)

func (w *worker) attachProvenanceEnv(env *tool.Env, p *prepared) {
	if env == nil || p == nil {
		return
	}
	cwd := w.t.created.Cwd
	env.ExcludeCapture = func(target string) bool {
		return w.t.host.IsProvenanceExcluded(cwd, target)
	}
	env.RecordReceipt = func(rctx context.Context, receipt tool.EditReceipt) (string, error) {
		return w.recordToolReceipt(rctx, p, receipt)
	}
}

type receiptBuildCtx struct {
	proj         *provenanceProjection
	cwd          string
	wsID         string
	appID        string
	startedFiles []event.FileChange
}

func (w *worker) recordToolReceipt(ctx context.Context, p *prepared, receipt tool.EditReceipt) (string, error) {
	w.t.host.provenanceMu.Lock()
	defer w.t.host.provenanceMu.Unlock()

	proj, err := w.t.host.buildProvenanceProjection()
	if err != nil {
		return "", err
	}
	p.receiptCount++
	wsID, repoID, cwd := ResolveWorkspaceIdentity(w.t.created.Cwd)
	editID := mintEditID(w.t.id, p.startSeq, p.startHash, p.call.ID, p.call.Name)
	appID := mintApplicationID(editID, p.receiptCount, string(receipt.Outcome))
	pathReceipts := receipt.Paths
	if receipt.Outcome == tool.ReceiptNoop && len(pathReceipts) == 0 && p.plan != nil {
		pathReceipts = w.synthesizeNoopPaths(ctx, cwd, p.plan.RequestedPaths)
	}
	bctx := receiptBuildCtx{proj: proj, cwd: cwd, wsID: wsID, appID: appID, startedFiles: p.files}
	appliedPaths := make([]event.AppliedPath, 0, len(pathReceipts))
	for _, pr := range pathReceipts {
		appliedPaths = append(appliedPaths, w.buildAppliedPathFromReceipt(bctx, pr))
	}
	ev := event.EditApplied{
		SchemaVersion:   event.ProvenanceSchemaVersion,
		EditID:          editID,
		ApplicationID:   appID,
		WorkspaceID:     wsID,
		RepoID:          repoID,
		OriginThreadID:  w.t.id,
		OriginTurnID:    w.turnID,
		OriginStartSeq:  p.startSeq,
		OriginStartHash: p.startHash,
		CallID:          p.call.ID,
		InvocationID:    p.invocation,
		Tool:            p.call.Name,
		Style:           receipt.Style,
		Outcome:         string(receipt.Outcome),
		CommitState:     string(receipt.Commit),
		Interference:    string(receipt.Interference),
		SupersededBy:    receipt.SupersededBy,
		RecordedAt:      w.t.host.clock().UTC(),
		Paths:           appliedPaths,
	}
	if _, aerr := w.t.appendEvents(context.WithoutCancel(ctx), ev); aerr != nil {
		return "", aerr
	}
	p.receiptRecorded = true
	return appID, nil
}

func (w *worker) synthesizeNoopPaths(ctx context.Context, cwd string, requested []string) []tool.PathReceipt {
	out := make([]tool.PathReceipt, 0, len(requested))
	for _, raw := range requested {
		rel := cleanRelSlashPath(cwd, raw)
		if rel == "" {
			continue
		}
		var sha string
		var size int
		if !w.t.host.IsProvenanceExcluded(cwd, rel) {
			if data, err := w.t.runner.ReadFile(ctx, absPath(cwd, rel)); err == nil {
				sha = snapshot.Digest(data)
				size = len(data)
			}
		}
		out = append(out, tool.PathReceipt{
			Path:        rel,
			Op:          tool.EditOpUpdate,
			PreSHA:      sha,
			PostSHA:     sha,
			BeforeBytes: size,
			AfterBytes:  size,
			PathState:   tool.PathBefore,
			Outcome:     tool.ReceiptNoop,
		})
	}
	return out
}

func (w *worker) buildAppliedPathFromReceipt(bctx receiptBuildCtx, pr tool.PathReceipt) event.AppliedPath {
	rel := cleanRelSlashPath(bctx.cwd, pr.Path)
	fromRel := cleanRelSlashPath(bctx.cwd, pr.FromPath)
	op := normalizeAppliedOp(pr.Op)
	excluded := w.t.host.IsProvenanceExcluded(bctx.cwd, rel) || (fromRel != "" && w.t.host.IsProvenanceExcluded(bctx.cwd, fromRel))
	fileID, parentVer := bctx.proj.resolveLineageForPath(bctx.wsID, bctx.appID, rel, fromRel, op, pr.PreSHA)
	policy := event.CaptureCaptured
	var splices []event.AppliedSplice
	totalBytes := pr.AfterBytes
	if excluded {
		policy = event.CaptureExcluded
		totalBytes = 0
	} else {
		if isMaskedInStartedFiles(bctx.cwd, bctx.startedFiles, rel, fromRel) {
			policy = event.CaptureMasked
		}
		if pr.PathState == tool.PathAfter {
			splices = toEventSplices(pr.Splices)
		}
	}
	resVer := ""
	if pr.PathState == tool.PathAfter && op != "delete" {
		resVer = mintVersionID(bctx.appID, rel, pr.PostSHA)
	}
	pState := cmp.Or(pr.PathState, tool.PathUnknown)
	return event.AppliedPath{
		Path:            maskPathSafe(w.t.host, rel),
		FromPath:        maskPathSafe(w.t.host, fromRel),
		FileID:          fileID,
		Op:              op,
		PathState:       pState,
		Outcome:         string(pr.Outcome),
		ParentVersionID: parentVer,
		ResultVersionID: resVer,
		PreSHA:          pr.PreSHA,
		PostSHA:         pr.PostSHA,
		ObservedSHA:     pr.ObservedSHA,
		TotalBytes:      totalBytes,
		CapturePolicy:   policy,
		Splices:         splices,
	}
}

func normalizeAppliedOp(op tool.EditOp) string {
	switch op {
	case tool.EditOpCreate, tool.EditOpUpdate, tool.EditOpDelete, tool.EditOpRename:
		return string(op)
	case tool.EditOpNoop:
		return "update"
	default:
		return "update"
	}
}

func isMaskedInStartedFiles(cwd string, files []event.FileChange, rel, fromRel string) bool {
	for _, fc := range files {
		fcRel := cleanRelSlashPath(cwd, fc.Path)
		if fcRel != rel && (fromRel == "" || fcRel != fromRel) {
			continue
		}
		if isFileChangeBlobMasked(fc) {
			return true
		}
	}
	return false
}

func isFileChangeBlobMasked(fc event.FileChange) bool {
	preMasked := fc.PreBlob != nil && fc.PreSHA != "" && fc.PreBlob.Blob != fc.PreSHA
	postMasked := fc.PostBlob != nil && fc.PostSHA != "" && fc.PostBlob.Blob != fc.PostSHA
	return preMasked || postMasked
}

func (t *Thread) currentJournalHead() (uint64, string) {
	type headAnchor struct {
		seq  uint64
		hash string
	}
	res, err := ask(context.Background(), t, func(a *actor) headAnchor {
		var out headAnchor
		if n := len(a.records); n > 0 {
			out.seq = a.records[n-1].Seq
		}
		if n := len(a.hashes); n > 0 {
			out.hash = a.hashes[n-1]
		}
		return out
	})
	if err != nil {
		return 0, ""
	}
	return res.seq, res.hash
}

func (w *worker) buildDeclinedEditEvent(p *prepared, requestID string, planned []tool.FileChange) event.EditApplied {
	wsID, repoID, cwd := ResolveWorkspaceIdentity(w.t.created.Cwd)
	style := ""
	if prof, ok := profileOf(p.tool); ok {
		style = prof.Style
	}
	var editID string
	if p.startSeq > 0 {
		editID = mintEditID(w.t.id, p.startSeq, p.startHash, p.call.ID, p.call.Name)
	} else {
		anchorSeq, anchorHash := w.t.currentJournalHead()
		editID = mintDeclinedEditID(w.t.id, w.turnID, requestID, anchorSeq, anchorHash, p.call.ID, p.call.Name)
	}
	appID := mintApplicationID(editID, 1, "declined")
	paths := make([]event.AppliedPath, 0, len(planned))
	for _, fc := range planned {
		rel := cleanRelSlashPath(cwd, fc.Path)
		pol := event.CaptureCaptured
		if w.t.host.IsProvenanceExcluded(cwd, rel) {
			pol = event.CaptureExcluded
		}
		paths = append(paths, event.AppliedPath{
			Path:          maskPathSafe(w.t.host, rel),
			Op:            classifyLegacyOp(event.FileChange{PreSHA: fc.PreSHA, PostSHA: fc.PostSHA}),
			PathState:     tool.PathBefore,
			Outcome:       "declined",
			PreSHA:        fc.PreSHA,
			PostSHA:       fc.PostSHA,
			CapturePolicy: pol,
		})
	}
	return event.EditApplied{
		SchemaVersion:   event.ProvenanceSchemaVersion,
		EditID:          editID,
		ApplicationID:   appID,
		WorkspaceID:     wsID,
		RepoID:          repoID,
		OriginThreadID:  w.t.id,
		OriginTurnID:    w.turnID,
		OriginStartSeq:  p.startSeq,
		OriginStartHash: p.startHash,
		CallID:          p.call.ID,
		InvocationID:    p.invocation,
		Tool:            p.call.Name,
		Style:           style,
		Outcome:         "declined",
		CommitState:     string(tool.CommitNone),
		RecordedAt:      w.t.host.clock().UTC(),
		Paths:           paths,
	}
}

func startedOriginFromView(v view, callID string) (uint64, string) {
	for i, item := range slices.Backward(v.records) {
		if st, ok := item.Event.(event.ToolStarted); ok && st.CallID == callID {
			var hash string
			if i < len(v.hashes) {
				hash = v.hashes[i]
			}
			return item.Seq, hash
		}
	}
	return 0, ""
}

func hasRecordedReceiptInView(v view, callID string, startSeq uint64) bool {
	for _, item := range v.records {
		if edit, ok := item.Event.(event.EditApplied); ok {
			if edit.CallID == callID && (startSeq == 0 || edit.OriginStartSeq == startSeq) {
				return true
			}
		}
	}
	return false
}

type recoveryReceiptInput struct {
	view         view
	callID       string
	toolName     string
	style        string
	invocationID string
	outcome      string
	commit       tool.CommitState
	files        []event.FileChange
	states       []tool.PathState
}

func (w *worker) buildRecoveryEditEvent(in recoveryReceiptInput) (event.EditApplied, bool) {
	startSeq, startHash := startedOriginFromView(in.view, in.callID)
	if startSeq == 0 || len(startHash) != 64 || hasRecordedReceiptInView(in.view, in.callID, startSeq) {
		return event.EditApplied{}, false
	}
	w.t.host.provenanceMu.Lock()
	defer w.t.host.provenanceMu.Unlock()

	proj, err := w.t.host.buildProvenanceProjection()
	if err != nil {
		return event.EditApplied{}, false
	}
	wsID, repoID, cwd := ResolveWorkspaceIdentity(w.t.created.Cwd)
	editID := mintEditID(w.t.id, startSeq, startHash, in.callID, in.toolName)
	appID := mintApplicationID(editID, 1, in.outcome)
	stateMap := make(map[string]string, len(in.states))
	for _, st := range in.states {
		stateMap[st.Path] = st.State
	}
	paths := proj.buildLegacyAppliedPaths(legacyPathsBuildSpec{
		cwd: cwd, wsID: wsID, appID: appID,
		files: in.files, stateMap: stateMap, batchOutcome: in.outcome, hasDone: true,
	})
	return event.EditApplied{
		SchemaVersion:   event.ProvenanceSchemaVersion,
		EditID:          editID,
		ApplicationID:   appID,
		WorkspaceID:     wsID,
		RepoID:          repoID,
		OriginThreadID:  w.t.id,
		OriginTurnID:    w.turnID,
		OriginStartSeq:  startSeq,
		OriginStartHash: startHash,
		CallID:          in.callID,
		InvocationID:    in.invocationID,
		Tool:            in.toolName,
		Style:           in.style,
		Outcome:         in.outcome,
		CommitState:     string(in.commit),
		RecordedAt:      w.t.host.clock().UTC(),
		Paths:           paths,
	}, true
}

func (t *Thread) recordUndoApplied(ctx context.Context, turnID string, plans []undoPlan) error {
	t.host.provenanceMu.Lock()
	defer t.host.provenanceMu.Unlock()

	proj, err := t.host.buildProvenanceProjection()
	if err != nil {
		return err
	}
	wsID, repoID, cwd := ResolveWorkspaceIdentity(t.created.Cwd)
	restoresAppID := findLastInstalledTurnApp(proj, t.id, turnID)
	seed := provenanceHash("undo", t.id, turnID, t.host.clock().UTC().String())
	editID := "edit-undo-" + seed[:20]
	appID := mintApplicationID(editID, 1, "complete")
	paths := make([]event.AppliedPath, 0, len(plans))
	for _, plan := range plans {
		paths = append(paths, t.buildUndoAppliedPath(proj, cwd, wsID, appID, turnID, plan))
	}
	ev := event.EditApplied{
		SchemaVersion:         event.ProvenanceSchemaVersion,
		EditID:                editID,
		ApplicationID:         appID,
		WorkspaceID:           wsID,
		RepoID:                repoID,
		OriginThreadID:        t.id,
		OriginTurnID:          turnID,
		Tool:                  "undo",
		Style:                 "undo",
		Outcome:               "complete",
		CommitState:           string(tool.CommitComplete),
		RestoresApplicationID: restoresAppID,
		RecordedAt:            t.host.clock().UTC(),
		Paths:                 paths,
	}
	_, err = t.appendEvents(context.WithoutCancel(ctx), ev)
	return err
}

func findLastInstalledTurnApp(proj *provenanceProjection, threadID, turnID string) string {
	var found string
	for _, app := range proj.appOrder {
		if app.event.OriginThreadID == threadID && app.event.OriginTurnID == turnID && app.event.Tool != "undo" {
			found = app.event.ApplicationID
		}
	}
	return found
}

func findUndoneTurnPreAncestry(proj *provenanceProjection, threadID, turnID, rel, postSHA string) (string, string) {
	for _, app := range proj.appOrder {
		if !isTurnNonUndoApp(app.event, threadID, turnID) {
			continue
		}
		if fid, pver := matchPathPreAncestry(app.event.Paths, rel, postSHA); fid != "" {
			return fid, pver
		}
	}
	return "", ""
}

func matchPathPreAncestry(paths []event.AppliedPath, rel, postSHA string) (string, string) {
	for _, up := range paths {
		if (up.Path != rel && up.FromPath != rel) || up.FileID == "" {
			continue
		}
		if postSHA != "" && up.PreSHA == postSHA {
			return up.FileID, up.ParentVersionID
		}
		return up.FileID, ""
	}
	return "", ""
}

func undoPlanOpAndHashes(plan undoPlan) (op, preSHA, postSHA string) {
	if plan.liveExisted {
		preSHA = snapshot.Digest(plan.liveData)
	}
	if plan.remove {
		return "delete", preSHA, ""
	}
	if !plan.liveExisted {
		return "create", preSHA, plan.restoredSHA
	}
	return "update", preSHA, plan.restoredSHA
}

func undoCaptureAndSplices(host *Host, cwd, rel string, plan undoPlan) (string, int, []event.AppliedSplice) {
	if host.IsProvenanceExcluded(cwd, rel) {
		return event.CaptureExcluded, 0, nil
	}
	if plan.remove {
		return event.CaptureCaptured, 0, nil
	}
	return event.CaptureCaptured, len(plan.data), toEventSplices(tool.DiffByteSplices(plan.liveData, plan.data))
}

func (t *Thread) buildUndoAppliedPath(proj *provenanceProjection, cwd, wsID, appID, turnID string, plan undoPlan) event.AppliedPath { //nolint:revive // undo path builder needs projection, workspace context, undone turn, and plan
	rel := cleanRelSlashPath(cwd, plan.relPath)
	op, preSHA, postSHA := undoPlanOpAndHashes(plan)
	fileID, parentVer := proj.resolveLineageForPath(wsID, appID, rel, "", op, preSHA)
	if op == "create" {
		origFileID, origParent := findUndoneTurnPreAncestry(proj, t.id, turnID, rel, postSHA)
		fileID = cmp.Or(origFileID, fileID)
		parentVer = cmp.Or(parentVer, origParent)
	}
	pol, totalBytes, splices := undoCaptureAndSplices(t.host, cwd, rel, plan)
	resVer := ""
	if !plan.remove {
		resVer = mintVersionID(appID, rel, postSHA)
	}
	return event.AppliedPath{
		Path:            maskPathSafe(t.host, rel),
		FileID:          fileID,
		Op:              op,
		PathState:       tool.PathAfter,
		Outcome:         "complete",
		ParentVersionID: parentVer,
		ResultVersionID: resVer,
		PreSHA:          preSHA,
		PostSHA:         postSHA,
		TotalBytes:      totalBytes,
		CapturePolicy:   pol,
		Splices:         splices,
	}
}

type aliasBuildEnv struct {
	proj    *provenanceProjection
	wsRoot  string
	wsID    string
	aliasID string
	params  BlameAliasRecordParams
}

func (h *Host) BlameAliasRecord(ctx context.Context, params BlameAliasRecordParams) (BlameAliasRecordResult, error) {
	if err := ctx.Err(); err != nil {
		return BlameAliasRecordResult{}, err
	}
	h.provenanceMu.Lock()
	defer h.provenanceMu.Unlock()

	proj, err := h.buildProvenanceProjection()
	if err != nil {
		return BlameAliasRecordResult{}, err
	}
	wsRoot, err := proj.resolveWorkspaceRoot(params.WorkspaceRoot, params.ThreadID)
	if err != nil {
		return BlameAliasRecordResult{}, err
	}
	wsID, repoID, canonicalRoot := ResolveWorkspaceIdentity(wsRoot)
	aliasID := cmp.Or(strings.TrimSpace(params.AliasID), mintAliasID(wsID, params.Kind, params.TargetCommit, params.SourceCommits))
	if existing, ok := proj.aliasesByID[aliasID]; ok {
		params = aliasParamsWithRecordedSources(params, existing)
	}
	benv := aliasBuildEnv{proj: proj, wsRoot: canonicalRoot, wsID: wsID, aliasID: aliasID, params: params}
	bindings, fileResults, err := h.buildAliasBindings(ctx, benv)
	if err != nil {
		return BlameAliasRecordResult{}, err
	}
	alias := event.BlameAliasRecorded{
		SchemaVersion: event.ProvenanceSchemaVersion,
		AliasID:       aliasID,
		WorkspaceID:   wsID,
		RepoID:        repoID,
		Kind:          params.Kind,
		TargetCommit:  strings.TrimSpace(params.TargetCommit),
		SourceCommits: slices.Clone(params.SourceCommits),
		ParentCommits: slices.Clone(params.ParentCommits),
		Files:         bindings,
		RecordedAt:    h.clock().UTC(),
	}
	if verr := alias.Validate(); verr != nil {
		return BlameAliasRecordResult{}, verr
	}
	if cerr := proj.validateAliasCandidate(alias); cerr != nil {
		return BlameAliasRecordResult{}, cerr
	}
	replayed, err := appendAliasLogRecord(h.journal.Dir(), alias)
	if err != nil {
		return BlameAliasRecordResult{}, err
	}
	return BlameAliasRecordResult{
		SchemaVersion: event.ProvenanceSchemaVersion,
		AliasID:       aliasID,
		WorkspaceID:   wsID,
		RepoID:        repoID,
		Kind:          alias.Kind,
		TargetCommit:  alias.TargetCommit,
		Replayed:      replayed,
		Files:         fileResults,
	}, nil
}

func aliasParamsWithRecordedSources(params BlameAliasRecordParams, existing event.BlameAliasRecorded) BlameAliasRecordParams {
	out := params
	out.Files = slices.Clone(params.Files)
	for i := range out.Files {
		if i >= len(existing.Files) {
			break
		}
		if out.Files[i].SourceVersionID == "" {
			out.Files[i].SourceVersionID = existing.Files[i].SourceVersionID
		}
	}
	return out
}

func (p *provenanceProjection) validateAliasCandidate(alias event.BlameAliasRecorded) error {
	if existing, ok := p.aliasesByID[alias.AliasID]; ok && existing.Fingerprint() != alias.Fingerprint() {
		return fmt.Errorf("%w: alias %s collision", ErrProvenanceConflict, alias.AliasID)
	}
	for _, fb := range alias.Files {
		if fb.ResultVersionID == "" {
			continue
		}
		if ex := p.versions[fb.ResultVersionID]; ex != nil && (ex.contentSHA != fb.BlobSHA || ex.path != fb.Path) {
			return fmt.Errorf("%w: alias version %s collision", ErrProvenanceConflict, fb.ResultVersionID)
		}
	}
	return nil
}

func (h *Host) buildAliasBindings(ctx context.Context, benv aliasBuildEnv) ([]event.AliasFileBinding, []BlameAliasFileResult, error) {
	if len(benv.params.Files) == 0 {
		return nil, nil, errors.New("provenance: alias record requires at least one file")
	}
	bindings := make([]event.AliasFileBinding, 0, len(benv.params.Files))
	results := make([]BlameAliasFileResult, 0, len(benv.params.Files))
	for _, fi := range benv.params.Files {
		fb, res, err := h.buildSingleAliasBinding(ctx, benv, fi)
		if err != nil {
			return nil, nil, err
		}
		bindings = append(bindings, fb)
		results = append(results, res)
	}
	return bindings, results, nil
}

func (h *Host) buildSingleAliasBinding(ctx context.Context, benv aliasBuildEnv, fi BlameAliasFileInput) (event.AliasFileBinding, BlameAliasFileResult, error) {
	rel := cleanRelSlashPath(benv.wsRoot, fi.Path)
	fromRel := cleanRelSlashPath(benv.wsRoot, fi.FromPath)
	if rel == "" {
		return event.AliasFileBinding{}, BlameAliasFileResult{}, errors.New("provenance: alias file path must not be empty")
	}
	op := cmp.Or(fi.Op, "update")
	if fromRel != "" && fi.Op == "" {
		op = "rename"
	}
	if h.IsProvenanceExcluded(benv.wsRoot, rel) || (fromRel != "" && h.IsProvenanceExcluded(benv.wsRoot, fromRel)) {
		fb := event.AliasFileBinding{
			Path: maskPathSafe(h, rel), FromPath: maskPathSafe(h, fromRel), Op: op, CapturePolicy: event.CaptureExcluded,
		}
		return fb, aliasBindingResult(fb), nil
	}
	if op == "delete" {
		fb := event.AliasFileBinding{
			Path: maskPathSafe(h, rel), FromPath: maskPathSafe(h, fromRel), Op: "delete", CapturePolicy: event.CaptureCaptured,
		}
		return fb, aliasBindingResult(fb), nil
	}
	return h.buildCapturedAliasBinding(ctx, benv, fi, rel, fromRel, op)
}

func (h *Host) buildCapturedAliasBinding( //nolint:revive // internal helper combines resolved path and operation context
	ctx context.Context,
	benv aliasBuildEnv,
	fi BlameAliasFileInput,
	rel, fromRel, op string,
) (event.AliasFileBinding, BlameAliasFileResult, error) {
	tgt, err := resolveAliasTargetContent(ctx, benv.wsRoot, benv.params.TargetCommit, rel, fi)
	if err != nil {
		return event.AliasFileBinding{}, BlameAliasFileResult{}, err
	}
	srcNode, srcCommit := benv.proj.resolveAliasSourceNode(benv, rel, fromRel, op, fi)
	fileID := resolveAliasFileID(benv.wsID, benv.aliasID, rel, op, srcNode)
	resVer := mintVersionID(benv.aliasID, rel, tgt.sha)
	srcVerID := ""
	if srcNode != nil {
		srcVerID = srcNode.versionID
	}
	pol, perr := h.captureAliasTargetBlob(tgt)
	if perr != nil {
		return event.AliasFileBinding{}, BlameAliasFileResult{}, perr
	}
	spans := benv.proj.computeAliasSurviving(ctx, benv, fi, rel, fromRel, srcNode, srcCommit, tgt)
	totalBytes := 0
	if tgt.hasData {
		totalBytes = len(tgt.data)
	}
	fb := event.AliasFileBinding{
		Path:            maskPathSafe(h, rel),
		FromPath:        maskPathSafe(h, fromRel),
		FileID:          fileID,
		Op:              op,
		SourceVersionID: srcVerID,
		ResultVersionID: resVer,
		BlobSHA:         tgt.sha,
		CapturePolicy:   pol,
		TotalBytes:      totalBytes,
		SurvivingSpans:  spans,
	}
	return fb, aliasBindingResult(fb), nil
}

func (h *Host) captureAliasTargetBlob(tgt resolvedAliasTarget) (string, error) {
	if !tgt.hasData {
		return event.CaptureCaptured, nil
	}
	ref, err := h.maskedBlob(tgt.data)
	if err != nil {
		return "", err
	}
	if ref.Blob != tgt.sha {
		return event.CaptureMasked, nil
	}
	return event.CaptureCaptured, nil
}

func aliasBindingResult(fb event.AliasFileBinding) BlameAliasFileResult {
	return BlameAliasFileResult{
		Path:            fb.Path,
		FromPath:        fb.FromPath,
		FileID:          fb.FileID,
		Op:              fb.Op,
		SourceVersionID: fb.SourceVersionID,
		ResultVersionID: fb.ResultVersionID,
		BlobSHA:         fb.BlobSHA,
		CapturePolicy:   fb.CapturePolicy,
		SurvivingCount:  len(fb.SurvivingSpans),
	}
}

func resolveAliasFileID(wsID, aliasID, rel, op string, srcNode *versionNode) string {
	if op == "create" || srcNode == nil || srcNode.fileID == "" {
		return mintFileID(wsID, aliasID, rel)
	}
	return srcNode.fileID
}

type resolvedAliasTarget struct {
	data    []byte
	sha     string
	hasData bool
}

func resolveAliasTargetContent(ctx context.Context, wsRoot, commit, rel string, fi BlameAliasFileInput) (resolvedAliasTarget, error) {
	if fi.Content != "" {
		return resolveInlineAliasTarget(fi)
	}
	if gitBytes, ok := readGitCommitFile(ctx, wsRoot, commit, rel); ok {
		sha := snapshot.Digest(gitBytes)
		if fi.BlobSHA == "" || fi.BlobSHA == sha {
			return resolvedAliasTarget{data: gitBytes, sha: sha, hasData: true}, nil
		}
	}
	if live, err := readBoundedDiskFile(absPath(wsRoot, rel)); err == nil {
		sha := snapshot.Digest(live)
		if fi.BlobSHA != "" && fi.BlobSHA == sha {
			return resolvedAliasTarget{data: live, sha: sha, hasData: true}, nil
		}
	}
	if fi.BlobSHA != "" {
		return resolvedAliasTarget{sha: fi.BlobSHA}, nil
	}
	return resolvedAliasTarget{}, fmt.Errorf("provenance: unable to resolve target content or blobSha for %s at %s", rel, commit)
}

func resolveInlineAliasTarget(fi BlameAliasFileInput) (resolvedAliasTarget, error) {
	if len(fi.Content) > MaxBlameFileBytes {
		return resolvedAliasTarget{}, ErrProvenanceLimit
	}
	raw := []byte(fi.Content)
	sha := snapshot.Digest(raw)
	if fi.BlobSHA != "" && fi.BlobSHA != sha {
		return resolvedAliasTarget{}, fmt.Errorf("provenance: target content SHA %s does not match blobSha %s", sha, fi.BlobSHA)
	}
	return resolvedAliasTarget{data: raw, sha: sha, hasData: true}, nil
}

func (p *provenanceProjection) resolveAliasSourceNode(benv aliasBuildEnv, rel, fromRel, op string, fi BlameAliasFileInput) (*versionNode, string) {
	if op == "create" {
		return nil, ""
	}
	if fi.SourceVersionID != "" {
		return p.versions[fi.SourceVersionID], ""
	}
	if node, commit := p.matchExplicitAliasSources(benv.wsID, rel, fromRel, fi.Sources); node != nil {
		return node, commit
	}
	srcPath := cmp.Or(fromRel, rel)
	if benv.params.Kind != event.AliasKindCommit {
		if node, commit := p.matchSourceCommitNodes(benv.wsID, benv.params.SourceCommits, rel, fromRel); node != nil {
			return node, commit
		}
	}
	if live, ok := p.livePaths[wsPathKey(benv.wsID, srcPath)]; ok && !live.deleted && live.versionID != "" {
		return p.versions[live.versionID], ""
	}
	return nil, ""
}

func (p *provenanceProjection) matchExplicitAliasSources(wsID, rel, fromRel string, sources []BlameAliasSourceInput) (*versionNode, string) {
	for _, src := range slices.Backward(sources) {
		if src.VersionID != "" && p.versions[src.VersionID] != nil {
			return p.versions[src.VersionID], src.Commit
		}
		if src.Commit == "" {
			continue
		}
		sp := cmp.Or(cleanRelSlashPath("", src.Path), fromRel, rel)
		if vid := p.commitPaths[commitPathKey(wsID, src.Commit, sp)]; vid != "" {
			return p.versions[vid], src.Commit
		}
	}
	return nil, ""
}

func (p *provenanceProjection) matchSourceCommitNodes(wsID string, commits []string, rel, fromRel string) (*versionNode, string) {
	srcPath := cmp.Or(fromRel, rel)
	for _, sc := range slices.Backward(commits) {
		if vid := p.commitPaths[commitPathKey(wsID, sc, srcPath)]; vid != "" {
			return p.versions[vid], sc
		}
		if fromRel != "" {
			if vid := p.commitPaths[commitPathKey(wsID, sc, rel)]; vid != "" {
				return p.versions[vid], sc
			}
		}
	}
	return nil, ""
}

func (p *provenanceProjection) computeAliasSurviving( //nolint:revive // internal helper combines resolved source and target context
	ctx context.Context,
	benv aliasBuildEnv,
	fi BlameAliasFileInput,
	rel, fromRel string,
	srcNode *versionNode,
	srcCommit string,
	tgt resolvedAliasTarget,
) []event.AliasSurvivingSpan {
	if srcNode == nil {
		return nil
	}
	if tgt.sha != "" && srcNode.contentSHA == tgt.sha {
		end := srcNode.totalBytes
		if tgt.hasData {
			end = len(tgt.data)
		}
		if end <= 0 {
			return nil
		}
		return []event.AliasSurvivingSpan{{
			TargetStart: 0, TargetEnd: end, SourceVersionID: srcNode.versionID, SourceStart: 0, SourceEnd: end,
		}}
	}
	if !tgt.hasData {
		return nil
	}
	srcPath := cmp.Or(fromRel, rel)
	srcBytes, ok := p.loadAliasSourceBytes(ctx, benv.wsRoot, srcNode, srcCommit, srcPath, fi.Sources)
	if !ok {
		return nil
	}
	primary := alignSurvivingSpans(srcNode.versionID, srcBytes, tgt.data)
	return p.mergeParentBaseSpans(ctx, benv, rel, fi.Sources, tgt.data, primary)
}

func (p *provenanceProjection) loadAliasSourceBytes( //nolint:revive // internal helper resolves inline, git, or journal source bytes
	ctx context.Context,
	wsRoot string,
	srcNode *versionNode,
	srcCommit, srcPath string,
	sources []BlameAliasSourceInput,
) ([]byte, bool) {
	if raw, ok := matchInlineAliasSourceBytes(srcNode, srcCommit, sources); ok {
		return raw, true
	}
	if srcCommit != "" {
		if gitBytes, ok := readGitCommitFile(ctx, wsRoot, srcCommit, srcPath); ok {
			if srcNode.contentSHA == "" || snapshot.Digest(gitBytes) == srcNode.contentSHA {
				return gitBytes, true
			}
		}
	}
	return p.rawBytesForVersion(srcNode)
}

func matchInlineAliasSourceBytes(srcNode *versionNode, srcCommit string, sources []BlameAliasSourceInput) ([]byte, bool) {
	for _, s := range slices.Backward(sources) {
		if s.Content == "" {
			continue
		}
		raw := []byte(s.Content)
		if matchesInlineSource(s, raw, srcNode, srcCommit) {
			return raw, true
		}
	}
	return nil, false
}

func matchesInlineSource(s BlameAliasSourceInput, raw []byte, srcNode *versionNode, srcCommit string) bool {
	if srcNode.contentSHA != "" && snapshot.Digest(raw) != srcNode.contentSHA {
		return false
	}
	if s.VersionID != "" {
		return s.VersionID == srcNode.versionID
	}
	if s.Commit != "" {
		return srcCommit != "" && s.Commit == srcCommit
	}
	return srcNode.contentSHA != ""
}

func (p *provenanceProjection) mergeParentBaseSpans( //nolint:revive // internal helper combines primary and parent commit surviving spans
	ctx context.Context,
	benv aliasBuildEnv,
	rel string,
	sources []BlameAliasSourceInput,
	tgtBytes []byte,
	primary []event.AliasSurvivingSpan,
) []event.AliasSurvivingSpan {
	if len(benv.params.ParentCommits) == 0 {
		return primary
	}
	parentCommit := benv.params.ParentCommits[0]
	parentVID := p.commitPaths[commitPathKey(benv.wsID, parentCommit, rel)]
	if parentVID == "" {
		return primary
	}
	parentNode := p.versions[parentVID]
	if parentNode == nil {
		return primary
	}
	parentBytes, ok := p.loadAliasSourceBytes(ctx, benv.wsRoot, parentNode, parentCommit, rel, sources)
	if !ok || bytes.Equal(parentBytes, tgtBytes) {
		return primary
	}
	baseSpans := alignSurvivingSpans(parentNode.versionID, parentBytes, tgtBytes)
	return appendNonOverlappingSpans(primary, baseSpans)
}

func appendNonOverlappingSpans(primary, extra []event.AliasSurvivingSpan) []event.AliasSurvivingSpan {
	if len(extra) == 0 {
		return primary
	}
	out := slices.Clone(primary)
	for _, cand := range extra {
		out = append(out, uncoveredSpanPieces(cand, out)...)
	}
	slices.SortFunc(out, func(a, b event.AliasSurvivingSpan) int {
		return cmp.Compare(a.TargetStart, b.TargetStart)
	})
	return coalesceSurvivingSpans(out)
}

func uncoveredSpanPieces(cand event.AliasSurvivingSpan, existing []event.AliasSurvivingSpan) []event.AliasSurvivingSpan {
	covering := overlappingSurvivingSpans(cand, existing)
	if len(covering) == 0 {
		return []event.AliasSurvivingSpan{cand}
	}
	slices.SortFunc(covering, func(a, b event.AliasSurvivingSpan) int {
		return cmp.Compare(a.TargetStart, b.TargetStart)
	})
	var out []event.AliasSurvivingSpan
	cursor := cand.TargetStart
	for _, ex := range covering {
		if ex.TargetEnd <= cursor {
			continue
		}
		if ex.TargetStart > cursor {
			if piece, ok := adjustedSpanPiece(cand, cursor, min(ex.TargetStart, cand.TargetEnd)); ok {
				out = append(out, piece)
			}
		}
		cursor = max(cursor, ex.TargetEnd)
		if cursor >= cand.TargetEnd {
			return out
		}
	}
	if piece, ok := adjustedSpanPiece(cand, cursor, cand.TargetEnd); ok {
		out = append(out, piece)
	}
	return out
}

func overlappingSurvivingSpans(cand event.AliasSurvivingSpan, existing []event.AliasSurvivingSpan) []event.AliasSurvivingSpan {
	covering := make([]event.AliasSurvivingSpan, 0, len(existing))
	for _, ex := range existing {
		if cand.TargetStart < ex.TargetEnd && cand.TargetEnd > ex.TargetStart {
			covering = append(covering, ex)
		}
	}
	return covering
}

func adjustedSpanPiece(cand event.AliasSurvivingSpan, start, end int) (event.AliasSurvivingSpan, bool) {
	if start >= end {
		return event.AliasSurvivingSpan{}, false
	}
	if start == cand.TargetStart && end == cand.TargetEnd {
		return cand, true
	}
	if cand.SourceEnd-cand.SourceStart != cand.TargetEnd-cand.TargetStart || len(cand.CandidateSourceRanges) > 0 {
		return event.AliasSurvivingSpan{}, false
	}
	piece := cand
	piece.TargetStart = start
	piece.TargetEnd = end
	piece.SourceStart = cand.SourceStart + start - cand.TargetStart
	piece.SourceEnd = piece.SourceStart + end - start
	return piece, true
}

func readBoundedDiskFile(abs string) ([]byte, error) {
	info, err := statRegularFile(abs)
	if err != nil {
		return nil, err
	}
	if info.Size() > MaxBlameFileBytes {
		return nil, ErrProvenanceLimit
	}
	data, err := readFileBytes(abs)
	if err != nil {
		return nil, err
	}
	if len(data) > MaxBlameFileBytes {
		return nil, ErrProvenanceLimit
	}
	return data, nil
}

func statRegularFile(abs string) (fs.FileInfo, error) {
	info, err := osStat(abs)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("provenance: %s is not a regular file", abs)
	}
	return info, nil
}
