package agent

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/journal"
	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dal/tool/snapshot"
)

type projectedApp struct {
	event       event.EditApplied
	fingerprint string
	legacy      bool
	order       uint64
	receiptSeq  uint64
	preBlobs    map[string]*event.BlobRef
	postBlobs   map[string]*event.BlobRef
}

type versionNode struct {
	versionID         string
	fileID            string
	workspaceID       string
	repoID            string
	path              string
	op                string
	contentSHA        string
	totalBytes        int
	parentVersionID   string
	restoresVersionID string
	producingAppID    string
	producingAliasID  string
	capturePolicy     string
	evidence          string
	splices           []event.AppliedSplice
	surviving         []event.AliasSurvivingSpan
	preBlob           *event.BlobRef
	postBlob          *event.BlobRef
	unavailableReason string
	order             uint64
	spansResolved     bool
	spans             []rawSpan
}

type liveFileState struct {
	fileID     string
	versionID  string
	path       string
	contentSHA string
	deleted    bool
	capturePol string
	order      uint64
}

type threadReplayData struct {
	id        string
	created   event.SessionCreated
	records   []event.Seqd
	hashes    []string
	watermark BlameThreadWatermark
}

type provenanceProjection struct {
	host          *Host
	threads       []threadReplayData
	threadsByID   map[string]*threadReplayData
	aliasWM       BlameAliasWatermark
	appsByID      map[string]*projectedApp
	appsByEditID  map[string][]*projectedApp
	appsByCallKey map[string]*projectedApp
	appOrder      []*projectedApp
	aliasesByID   map[string]event.BlameAliasRecorded
	aliasOrder    []event.BlameAliasRecorded
	versions      map[string]*versionNode
	versionsBySHA map[string][]*versionNode
	commitPaths   map[string]string
	aliasPathSHAs map[string]*versionNode
	livePaths     map[string]liveFileState
	filesSeen     map[string]struct{}
	excludedPaths map[string]struct{}
	nextOrder     uint64
}

func newProvenanceProjection(h *Host) *provenanceProjection {
	return &provenanceProjection{
		host:          h,
		threadsByID:   make(map[string]*threadReplayData),
		appsByID:      make(map[string]*projectedApp),
		appsByEditID:  make(map[string][]*projectedApp),
		appsByCallKey: make(map[string]*projectedApp),
		aliasesByID:   make(map[string]event.BlameAliasRecorded),
		versions:      make(map[string]*versionNode),
		versionsBySHA: make(map[string][]*versionNode),
		commitPaths:   make(map[string]string),
		aliasPathSHAs: make(map[string]*versionNode),
		livePaths:     make(map[string]liveFileState),
		filesSeen:     make(map[string]struct{}),
		excludedPaths: make(map[string]struct{}),
	}
}

func callLookupKey(threadID, callID string, startSeq uint64) string {
	return fmt.Sprintf("%s\x00%s\x00%d", threadID, callID, startSeq)
}

func wsPathKey(workspaceID, relPath string) string {
	return workspaceID + "\x00" + relPath
}

func commitPathKey(workspaceID, commit, relPath string) string {
	return workspaceID + "\x00" + commit + "\x00" + relPath
}

func (h *Host) buildProvenanceProjection() (*provenanceProjection, error) {
	proj := newProvenanceProjection(h)
	heads, err := h.journal.Sessions()
	if err != nil {
		return nil, err
	}
	slices.SortFunc(heads, func(a, b journal.SessionHead) int { return cmp.Compare(a.ID, b.ID) })
	for _, head := range heads {
		td, rerr := h.replayThreadForProvenance(head)
		if rerr != nil {
			return nil, rerr
		}
		proj.threads = append(proj.threads, td)
	}
	for i := range proj.threads {
		proj.threadsByID[proj.threads[i].id] = &proj.threads[i]
	}
	if err := proj.ingestThreads(); err != nil {
		return nil, err
	}
	if err := proj.ingestAliases(); err != nil {
		return nil, err
	}
	proj.resolveAllSpans()
	return proj, nil
}

func (h *Host) replayThreadForProvenance(head journal.SessionHead) (threadReplayData, error) {
	td := threadReplayData{
		id: head.ID,
		watermark: BlameThreadWatermark{
			ThreadID:   head.ID,
			Status:     string(head.Status),
			HeadSeq:    head.HeadSeq,
			DamagedSeq: head.DamagedSeq,
		},
	}
	var acc event.State
	err := h.journal.ReplayRecords(head.ID, func(seq uint64, hash string, raw []byte) error {
		decoded, derr := event.Decode(raw)
		if derr != nil {
			return &journal.DamageError{Session: head.ID, Seq: seq}
		}
		if aerr := acc.Apply(seq, decoded); aerr != nil {
			return &journal.DamageError{Session: head.ID, Seq: seq}
		}
		if created, ok := decoded.(event.SessionCreated); ok && seq == 1 {
			td.created = created
		}
		td.records = append(td.records, event.Seqd{Seq: seq, Event: decoded})
		td.hashes = append(td.hashes, hash)
		td.watermark.VerifiedSeq = seq
		td.watermark.VerifiedHash = hash
		return nil
	})
	var dmg *journal.DamageError
	if errors.As(err, &dmg) {
		td.watermark.Status = "damaged"
		td.watermark.DamagedSeq = dmg.Seq
		return td, nil
	}
	if err != nil {
		return td, err
	}
	if td.watermark.Status == "" {
		td.watermark.Status = "ok"
	}
	return td, nil
}

type rawReceiptEntry struct {
	edit      event.EditApplied
	preBlobs  map[string]*event.BlobRef
	postBlobs map[string]*event.BlobRef
}

type rawLegacyEntry struct {
	ctx       legacyThreadOutcomes
	seq       uint64
	startHash string
	st        event.ToolStarted
}

type timelineEntry struct {
	td            *threadReplayData
	seq           uint64
	effectiveTime time.Time
	inherited     bool
	durable       *rawReceiptEntry
	legacy        *rawLegacyEntry
}

func (p *provenanceProjection) ingestThreads() error {
	coveredCalls := p.collectCoveredReceiptCalls()
	originTurns := p.collectOriginTurnCalls()
	var timeline []timelineEntry
	for i := range p.threads {
		timeline = append(timeline, collectThreadTimeline(&p.threads[i], coveredCalls, originTurns)...)
	}
	slices.SortStableFunc(timeline, compareTimelineEntries)
	for _, item := range timeline {
		if err := p.applyTimelineEntry(item); err != nil {
			return err
		}
	}
	return nil
}

func (p *provenanceProjection) collectCoveredReceiptCalls() map[string]bool {
	covered := make(map[string]bool)
	for i := range p.threads {
		for _, rec := range p.threads[i].records {
			edit, ok := rec.Event.(event.EditApplied)
			if !ok {
				continue
			}
			covered[callLookupKey(edit.OriginThreadID, edit.CallID, edit.OriginStartSeq)] = true
			covered[edit.OriginThreadID+"\x00"+edit.OriginTurnID+"\x00"+edit.CallID] = true
		}
	}
	return covered
}

func collectThreadTimeline(td *threadReplayData, covered map[string]bool, originTurns map[string]string) []timelineEntry {
	blobs := collectThreadToolBlobs(td)
	wsID, repoID, _ := ResolveWorkspaceIdentity(td.created.Cwd)
	lctx := legacyThreadOutcomes{td: td, wsID: wsID, repoID: repoID}
	lctx.completions, lctx.declines, lctx.invocations = indexLegacyCallOutcomes(td.records)

	var out []timelineEntry
	var monotonic time.Time
	for idx, rec := range td.records {
		if edit, ok := rec.Event.(event.EditApplied); ok {
			preB, postB := blobs.lookup(edit.OriginStartSeq, edit.CallID)
			eff := advanceMonotonicTime(&monotonic, edit.RecordedAt, edit.Inherited)
			out = append(out, timelineEntry{
				td:            td,
				seq:           rec.Seq,
				effectiveTime: eff,
				inherited:     edit.Inherited,
				durable:       &rawReceiptEntry{edit: edit, preBlobs: preB, postBlobs: postB},
			})
			continue
		}
		st, ok := shouldImportLegacyCall(td, rec, covered, originTurns)
		if !ok {
			continue
		}
		rawAt := legacyRecordedAt(st, lctx.completions[rec.Seq])
		eff := advanceMonotonicTime(&monotonic, rawAt, false)
		out = append(out, timelineEntry{
			td:            td,
			seq:           rec.Seq,
			effectiveTime: eff,
			legacy:        &rawLegacyEntry{ctx: lctx, seq: rec.Seq, startHash: td.hashes[idx], st: st},
		})
	}
	return out
}

func legacyRecordedAt(st event.ToolStarted, done event.ToolCompleted) time.Time {
	if !done.CompletedAt.IsZero() {
		return done.CompletedAt.UTC()
	}
	if !st.StartedAt.IsZero() {
		return st.StartedAt.UTC()
	}
	return time.Time{}
}

func advanceMonotonicTime(last *time.Time, candidate time.Time, inherited bool) time.Time {
	c := candidate
	if !c.IsZero() {
		c = c.UTC()
	}
	if inherited {
		return c
	}
	if c.Before(*last) {
		return *last
	}
	*last = c
	return c
}

func compareTimelineEntries(a, b timelineEntry) int {
	if a.inherited != b.inherited {
		if a.inherited {
			return 1
		}
		return -1
	}
	if !a.effectiveTime.Equal(b.effectiveTime) {
		return a.effectiveTime.Compare(b.effectiveTime)
	}
	if c := cmp.Compare(a.td.id, b.td.id); c != 0 {
		return c
	}
	return cmp.Compare(a.seq, b.seq)
}

func (p *provenanceProjection) applyTimelineEntry(item timelineEntry) error {
	if item.durable != nil {
		return p.registerEditApplied(item.durable.edit, false, item.seq, item.durable.preBlobs, item.durable.postBlobs)
	}
	leg := item.legacy
	app := p.synthesizeLegacyEdit(leg.ctx, leg.seq, leg.startHash, leg.st)
	preMap, postMap := singleCallBlobMaps(leg.ctx.td.created.Cwd, leg.st.Files)
	return p.registerEditApplied(app, true, leg.seq, preMap, postMap)
}

type threadToolBlobIndex struct {
	preBySeq   map[uint64]map[string]*event.BlobRef
	postBySeq  map[uint64]map[string]*event.BlobRef
	preByCall  map[string]map[string]*event.BlobRef
	postByCall map[string]map[string]*event.BlobRef
}

func (idx threadToolBlobIndex) lookup(startSeq uint64, callID string) (map[string]*event.BlobRef, map[string]*event.BlobRef) {
	if startSeq > 0 {
		if pre, ok := idx.preBySeq[startSeq]; ok {
			return pre, idx.postBySeq[startSeq]
		}
	}
	return idx.preByCall[callID], idx.postByCall[callID]
}

func collectThreadToolBlobs(td *threadReplayData) threadToolBlobIndex {
	idx := threadToolBlobIndex{
		preBySeq:   make(map[uint64]map[string]*event.BlobRef),
		postBySeq:  make(map[uint64]map[string]*event.BlobRef),
		preByCall:  make(map[string]map[string]*event.BlobRef),
		postByCall: make(map[string]map[string]*event.BlobRef),
	}
	for _, rec := range td.records {
		started, ok := rec.Event.(event.ToolStarted)
		if !ok || len(started.Files) == 0 {
			continue
		}
		preByPath, postByPath := singleCallBlobMaps(td.created.Cwd, started.Files)
		idx.preBySeq[rec.Seq] = preByPath
		idx.postBySeq[rec.Seq] = postByPath
		idx.preByCall[started.CallID] = preByPath
		idx.postByCall[started.CallID] = postByPath
	}
	return idx
}

func (p *provenanceProjection) registerEditApplied(edit event.EditApplied, legacy bool, receiptSeq uint64, preBlobs, postBlobs map[string]*event.BlobRef) error {
	fp := edit.Fingerprint()
	if existing, ok := p.appsByID[edit.ApplicationID]; ok {
		if existing.fingerprint != fp {
			return fmt.Errorf("%w: application %s collision", ErrProvenanceConflict, edit.ApplicationID)
		}
		return nil
	}
	if edit.Inherited {
		return nil
	}
	if err := p.checkVersionCollisions(edit); err != nil {
		return err
	}
	p.nextOrder++
	clean := edit
	clean.Inherited = false
	app := &projectedApp{
		event:       clean,
		fingerprint: fp,
		legacy:      legacy,
		order:       p.nextOrder,
		receiptSeq:  receiptSeq,
		preBlobs:    preBlobs,
		postBlobs:   postBlobs,
	}
	p.appsByID[clean.ApplicationID] = app
	p.appsByEditID[clean.EditID] = append(p.appsByEditID[clean.EditID], app)
	if clean.CallID != "" {
		p.appsByCallKey[callLookupKey(clean.OriginThreadID, clean.CallID, clean.OriginStartSeq)] = app
		if clean.OriginStartSeq > 0 {
			p.appsByCallKey[callLookupKey(clean.OriginThreadID, clean.CallID, 0)] = app
		}
	}
	p.appOrder = append(p.appOrder, app)
	p.installEditPaths(app)
	return nil
}

func (p *provenanceProjection) checkVersionCollisions(edit event.EditApplied) error {
	for _, ap := range edit.Paths {
		if ap.ResultVersionID == "" {
			continue
		}
		if existing, ok := p.versions[ap.ResultVersionID]; ok {
			if existing.contentSHA != ap.PostSHA || existing.path != ap.Path || existing.producingAppID != edit.ApplicationID {
				return fmt.Errorf("%w: version %s collision", ErrProvenanceConflict, ap.ResultVersionID)
			}
		}
	}
	return nil
}

func (p *provenanceProjection) installEditPaths(app *projectedApp) {
	edit := app.event
	evKind := EvidenceSpliceLineage
	if app.legacy {
		evKind = EvidenceLegacyDiff
	}
	for _, ap := range edit.Paths {
		if ap.FileID != "" {
			p.filesSeen[edit.WorkspaceID+"\x00"+ap.FileID] = struct{}{}
		}
		if ap.CapturePolicy == event.CaptureExcluded {
			p.excludedPaths[wsPathKey(edit.WorkspaceID, ap.Path)] = struct{}{}
		}
		if ap.PathState != tool.PathAfter {
			continue
		}
		p.applyInstalledPath(app, ap, evKind)
	}
}

func (p *provenanceProjection) applyInstalledPath(app *projectedApp, ap event.AppliedPath, evKind string) {
	edit := app.event
	if ap.Op == "rename" && ap.FromPath != "" {
		p.livePaths[wsPathKey(edit.WorkspaceID, ap.FromPath)] = liveFileState{
			fileID: ap.FileID, path: ap.FromPath, deleted: true, order: app.order,
		}
	}
	if ap.Op == "delete" {
		p.livePaths[wsPathKey(edit.WorkspaceID, ap.Path)] = liveFileState{
			fileID: ap.FileID, path: ap.Path, deleted: true, order: app.order,
		}
		return
	}
	if ap.ResultVersionID == "" {
		return
	}
	node := &versionNode{
		versionID:         ap.ResultVersionID,
		fileID:            ap.FileID,
		workspaceID:       edit.WorkspaceID,
		repoID:            edit.RepoID,
		path:              ap.Path,
		op:                ap.Op,
		contentSHA:        ap.PostSHA,
		totalBytes:        ap.TotalBytes,
		parentVersionID:   ap.ParentVersionID,
		restoresVersionID: p.findRestoredTargetVersion(edit, ap),
		producingAppID:    edit.ApplicationID,
		capturePolicy:     ap.CapturePolicy,
		evidence:          evKind,
		splices:           slices.Clone(ap.Splices),
		preBlob:           lookupBlobMap(app.preBlobs, ap.Path, ap.FromPath),
		postBlob:          lookupBlobMap(app.postBlobs, ap.Path, ap.FromPath),
		order:             app.order,
	}
	node.unavailableReason = sparseVersionUnavailableReason(app.legacy, ap)
	p.versions[node.versionID] = node
	if node.contentSHA != "" {
		shaKey := wsPathKey(edit.WorkspaceID, node.contentSHA)
		p.versionsBySHA[shaKey] = append(p.versionsBySHA[shaKey], node)
	}
	p.livePaths[wsPathKey(edit.WorkspaceID, ap.Path)] = liveFileState{
		fileID: ap.FileID, versionID: node.versionID, path: ap.Path,
		contentSHA: ap.PostSHA, capturePol: ap.CapturePolicy, order: app.order,
	}
}

func sparseVersionUnavailableReason(legacy bool, ap event.AppliedPath) string {
	if len(ap.Splices) > 0 || ap.CapturePolicy == event.CaptureExcluded {
		return ""
	}
	if !legacy && ap.CapturePolicy == event.CaptureCaptured {
		return ""
	}
	return legacyUnavailableReason(ap.CapturePolicy)
}

func lookupBlobMap(m map[string]*event.BlobRef, path, fromPath string) *event.BlobRef {
	if len(m) == 0 {
		return nil
	}
	if ref := m[path]; ref != nil {
		return ref
	}
	if fromPath != "" {
		return m[fromPath]
	}
	return nil
}

func legacyUnavailableReason(policy string) string {
	if policy == event.CaptureMasked {
		return "masked_blob_domain_mismatch"
	}
	return "blob_unavailable"
}

func (p *provenanceProjection) findRestoredTargetVersion(edit event.EditApplied, ap event.AppliedPath) string {
	if edit.Tool != "undo" || ap.PostSHA == "" {
		return ""
	}
	undoneTurnID := p.resolveUndoneTurnID(edit)
	if ver := p.findTurnPathParent(edit.OriginThreadID, undoneTurnID, ap); ver != "" {
		return ver
	}
	if undone := p.appsByID[edit.RestoresApplicationID]; undone != nil {
		return matchRestoredPathParent(undone.event.Paths, ap)
	}
	return ""
}

func (p *provenanceProjection) resolveUndoneTurnID(edit event.EditApplied) string {
	if undone := p.appsByID[edit.RestoresApplicationID]; undone != nil && undone.event.OriginTurnID != "" {
		return undone.event.OriginTurnID
	}
	return edit.OriginTurnID
}

func (p *provenanceProjection) findTurnPathParent(threadID, turnID string, ap event.AppliedPath) string {
	if turnID == "" {
		return ""
	}
	for _, cand := range p.appOrder {
		if !isTurnNonUndoApp(cand.event, threadID, turnID) {
			continue
		}
		if ver := matchRestoredPathParent(cand.event.Paths, ap); ver != "" {
			return ver
		}
	}
	return ""
}

func isTurnNonUndoApp(ce event.EditApplied, threadID, turnID string) bool {
	return ce.Tool != "undo" && ce.OriginThreadID == threadID && ce.OriginTurnID == turnID
}

func matchRestoredPathParent(paths []event.AppliedPath, ap event.AppliedPath) string {
	for _, up := range paths {
		if (up.Path == ap.Path || up.FromPath == ap.Path) && up.PreSHA == ap.PostSHA && up.ParentVersionID != "" {
			return up.ParentVersionID
		}
	}
	return ""
}

func (p *provenanceProjection) collectOriginTurnCalls() map[string]string {
	origin := make(map[string]string)
	depths := make(map[string]int)
	depthOf := make(map[string]int, len(p.threads))
	for i := range p.threads {
		p.threadDepth(&p.threads[i], depthOf)
	}
	for i := range p.threads {
		td := &p.threads[i]
		depth := depthOf[td.id]
		for _, rec := range td.records {
			if st, ok := rec.Event.(event.ToolStarted); ok {
				key := st.TurnID + "\x00" + st.CallID
				if priorDepth, exists := depths[key]; exists && priorDepth <= depth {
					continue
				}
				origin[key] = td.id
				depths[key] = depth
			}
		}
	}
	return origin
}

func (p *provenanceProjection) threadDepth(td *threadReplayData, memo map[string]int) int {
	if depth, ok := memo[td.id]; ok {
		return depth
	}
	depth := 0
	if td.created.ForkOf != "" {
		depth = 1
		for i := range p.threads {
			if p.threads[i].id == td.created.ForkOf {
				depth = 1 + p.threadDepth(&p.threads[i], memo)
				break
			}
		}
	}
	memo[td.id] = depth
	return depth
}

type legacyThreadOutcomes struct {
	td          *threadReplayData
	wsID        string
	repoID      string
	completions map[uint64]event.ToolCompleted
	declines    map[uint64]bool
	invocations map[uint64]string
}

func shouldImportLegacyCall(td *threadReplayData, rec event.Seqd, covered map[string]bool, originTurns map[string]string) (event.ToolStarted, bool) {
	st, ok := rec.Event.(event.ToolStarted)
	if !ok || (st.Class != "edit" && len(st.Files) == 0) {
		return event.ToolStarted{}, false
	}
	if covered[callLookupKey(td.id, st.CallID, rec.Seq)] || covered[td.id+"\x00"+st.TurnID+"\x00"+st.CallID] {
		return event.ToolStarted{}, false
	}
	if td.created.ForkOf != "" {
		if owner, exists := originTurns[st.TurnID+"\x00"+st.CallID]; exists && owner != td.id {
			return event.ToolStarted{}, false
		}
	}
	return st, true
}

func singleCallBlobMaps(cwd string, files []event.FileChange) (map[string]*event.BlobRef, map[string]*event.BlobRef) {
	pre := make(map[string]*event.BlobRef, len(files))
	post := make(map[string]*event.BlobRef, len(files))
	for _, fc := range files {
		rel := cleanRelSlashPath(cwd, fc.Path)
		if fc.PreBlob != nil {
			cp := *fc.PreBlob
			pre[rel] = &cp
		}
		if fc.PostBlob != nil {
			cp := *fc.PostBlob
			post[rel] = &cp
		}
	}
	return pre, post
}

type legacyOutcomeTracker struct {
	openSeq         map[string]uint64
	reqToCall       map[string]string
	pendingDeclines map[string]bool
	completions     map[uint64]event.ToolCompleted
	declines        map[uint64]bool
	invocations     map[uint64]string
}

func indexLegacyCallOutcomes(records []event.Seqd) (map[uint64]event.ToolCompleted, map[uint64]bool, map[uint64]string) {
	tr := legacyOutcomeTracker{
		openSeq:         make(map[string]uint64),
		reqToCall:       make(map[string]string),
		pendingDeclines: make(map[string]bool),
		completions:     make(map[uint64]event.ToolCompleted),
		declines:        make(map[uint64]bool),
		invocations:     make(map[uint64]string),
	}
	for _, rec := range records {
		tr.observe(rec)
	}
	return tr.completions, tr.declines, tr.invocations
}

func (tr *legacyOutcomeTracker) observe(rec event.Seqd) {
	switch val := rec.Event.(type) {
	case event.ApprovalRequested:
		tr.reqToCall[val.RequestID] = val.CallID
	case event.ApprovalResolved:
		tr.observeApproval(val)
	case event.ToolStarted:
		tr.openSeq[val.CallID] = rec.Seq
		if tr.pendingDeclines[val.CallID] {
			tr.declines[rec.Seq] = true
			delete(tr.pendingDeclines, val.CallID)
		}
	case event.HashlineInvocationStarted:
		if sseq, ok := tr.openSeq[val.CallID]; ok {
			tr.invocations[sseq] = val.Identity
		}
	case event.ToolCompleted:
		if sseq, ok := tr.openSeq[val.CallID]; ok {
			tr.completions[sseq] = val
			delete(tr.openSeq, val.CallID)
		}
		delete(tr.pendingDeclines, val.CallID)
	}
}

func (tr *legacyOutcomeTracker) observeApproval(val event.ApprovalResolved) {
	callID := tr.reqToCall[val.RequestID]
	if callID == "" || val.Decision == "accept" || val.Decision == "accept_session" {
		return
	}
	if sseq, ok := tr.openSeq[callID]; ok {
		tr.declines[sseq] = true
		return
	}
	tr.pendingDeclines[callID] = true
}

type legacyPathsBuildSpec struct {
	cwd          string
	wsID         string
	appID        string
	files        []event.FileChange
	stateMap     map[string]string
	batchOutcome string
	hasDone      bool
}

func (p *provenanceProjection) synthesizeLegacyEdit(ctx legacyThreadOutcomes, startSeq uint64, startHash string, st event.ToolStarted) event.EditApplied {
	editID := mintEditID(ctx.td.id, startSeq, startHash, st.CallID, st.Tool)
	done, hasDone := ctx.completions[startSeq]
	outcome, commitState, stateMap := classifyLegacyCompletion(st, done, hasDone, ctx.declines[startSeq])
	appID := mintApplicationID(editID, 1, outcome)
	paths := p.buildLegacyAppliedPaths(legacyPathsBuildSpec{
		cwd: ctx.td.created.Cwd, wsID: ctx.wsID, appID: appID,
		files: st.Files, stateMap: stateMap, batchOutcome: outcome, hasDone: hasDone,
	})
	recAt := st.StartedAt
	if hasDone && !done.CompletedAt.IsZero() {
		recAt = done.CompletedAt
	}
	return event.EditApplied{
		SchemaVersion:   event.ProvenanceSchemaVersion,
		EditID:          editID,
		ApplicationID:   appID,
		WorkspaceID:     ctx.wsID,
		RepoID:          ctx.repoID,
		OriginThreadID:  ctx.td.id,
		OriginTurnID:    st.TurnID,
		OriginStartSeq:  startSeq,
		OriginStartHash: startHash,
		CallID:          st.CallID,
		InvocationID:    ctx.invocations[startSeq],
		Tool:            st.Tool,
		Outcome:         outcome,
		CommitState:     commitState,
		RecordedAt:      recAt,
		Paths:           paths,
	}
}

func classifyLegacyCompletion(st event.ToolStarted, done event.ToolCompleted, hasDone, declined bool) (string, string, map[string]string) {
	if !hasDone {
		return "indeterminate", string(tool.CommitUnknown), nil
	}
	if declined {
		return "declined", string(tool.CommitNone), nil
	}
	if done.OK {
		if len(st.Files) == 0 {
			return "noop", string(tool.CommitNone), nil
		}
		states := make(map[string]string, len(st.Files))
		for _, fc := range st.Files {
			states[fc.Path] = tool.PathAfter
		}
		return "complete", string(tool.CommitComplete), states
	}
	meta, ok := parseCommitMeta(done.Meta)
	if !ok {
		if len(st.Files) == 0 {
			return "none", string(tool.CommitNone), nil
		}
		return "indeterminate", string(tool.CommitUnknown), nil
	}
	return mapLegacyCommitMeta(meta)
}

func mapLegacyCommitMeta(meta parsedCommitMeta) (string, string, map[string]string) {
	switch meta.commit {
	case tool.CommitComplete:
		return "complete_with_error", string(tool.CommitComplete), meta.pathStates
	case tool.CommitPartial:
		return "partial", string(tool.CommitPartial), meta.pathStates
	case tool.CommitRestored:
		return "restored", string(tool.CommitRestored), meta.pathStates
	case tool.CommitNone:
		return "none", string(tool.CommitNone), meta.pathStates
	case tool.CommitUnknown:
		return "indeterminate", string(tool.CommitUnknown), meta.pathStates
	default:
		return "indeterminate", string(tool.CommitUnknown), meta.pathStates
	}
}

func (p *provenanceProjection) buildLegacyAppliedPaths(spec legacyPathsBuildSpec) []event.AppliedPath {
	out := make([]event.AppliedPath, 0, len(spec.files))
	for _, fc := range spec.files {
		rel := cleanRelSlashPath(spec.cwd, fc.Path)
		op := classifyLegacyOp(fc)
		pState := legacyPathState(fc.Path, rel, spec.stateMap, spec.batchOutcome, spec.hasDone)
		pOut := legacyPathOutcome(pState, spec.batchOutcome, spec.hasDone)
		fileID, parentVer := p.resolveLineageForPath(spec.wsID, spec.appID, rel, "", op, fc.PreSHA)
		policy, splices, totalBytes := p.extractLegacySplices(spec.cwd, rel, fc, pState)
		resVer := ""
		if pState == tool.PathAfter && op != "delete" {
			resVer = mintVersionID(spec.appID, rel, fc.PostSHA)
		}
		out = append(out, event.AppliedPath{
			Path:            rel,
			FileID:          fileID,
			Op:              op,
			PathState:       pState,
			Outcome:         pOut,
			ParentVersionID: parentVer,
			ResultVersionID: resVer,
			PreSHA:          fc.PreSHA,
			PostSHA:         fc.PostSHA,
			TotalBytes:      totalBytes,
			CapturePolicy:   policy,
			Splices:         splices,
		})
	}
	return out
}

func classifyLegacyOp(fc event.FileChange) string {
	switch {
	case fc.PreSHA == "" && fc.PostSHA != "":
		return "create"
	case fc.PreSHA != "" && fc.PostSHA == "":
		return "delete"
	default:
		return "update"
	}
}

func legacyPathState(rawPath, relPath string, stateMap map[string]string, batchOutcome string, hasDone bool) string {
	if !hasDone {
		return tool.PathUnknown
	}
	if st, ok := stateMap[rawPath]; ok {
		return st
	}
	if st, ok := stateMap[relPath]; ok {
		return st
	}
	if batchOutcome == "declined" || batchOutcome == "none" || batchOutcome == "restored" || batchOutcome == "noop" {
		return tool.PathBefore
	}
	return tool.PathUnknown
}

func legacyPathOutcome(pathState, batchOutcome string, hasDone bool) string {
	if !hasDone {
		return "indeterminate"
	}
	if batchOutcome == "declined" {
		return "declined"
	}
	switch pathState {
	case tool.PathAfter:
		if batchOutcome == "complete" {
			return "complete"
		}
		return "complete_with_error"
	case tool.PathBefore:
		if batchOutcome == "restored" || batchOutcome == "partial" {
			return "restored"
		}
		return "none"
	default:
		return "indeterminate"
	}
}

func (p *provenanceProjection) extractLegacySplices(cwd, rel string, fc event.FileChange, pState string) (string, []event.AppliedSplice, int) {
	if p.host.IsProvenanceExcluded(cwd, rel) {
		return event.CaptureExcluded, nil, 0
	}
	if fc.PostSHA == "" {
		return event.CaptureCaptured, nil, 0
	}
	postBytes, postPolicy := p.loadVerifiedRawBlob(fc.PostBlob, fc.PostSHA)
	if postPolicy != event.CaptureCaptured {
		return postPolicy, nil, 0
	}
	var preBytes []byte
	if fc.PreSHA != "" {
		var prePolicy string
		preBytes, prePolicy = p.loadVerifiedRawBlob(fc.PreBlob, fc.PreSHA)
		if prePolicy != event.CaptureCaptured {
			return prePolicy, nil, len(postBytes)
		}
	}
	if pState != tool.PathAfter {
		return event.CaptureCaptured, nil, len(postBytes)
	}
	return event.CaptureCaptured, toEventSplices(tool.DiffByteSplices(preBytes, postBytes)), len(postBytes)
}

func (p *provenanceProjection) loadVerifiedRawBlob(ref *event.BlobRef, rawSHA string) ([]byte, string) {
	if ref == nil {
		return nil, event.CaptureUnavailable
	}
	data, err := p.host.journal.Blob(ref.Blob)
	if err != nil {
		return nil, event.CaptureUnavailable
	}
	if int64(len(data)) != ref.Bytes || snapshot.Digest(data) != ref.Blob {
		return nil, event.CaptureUnavailable
	}
	if ref.Blob != rawSHA {
		return nil, event.CaptureMasked
	}
	return data, event.CaptureCaptured
}

func toEventSplices(splices []tool.ByteSplice) []event.AppliedSplice {
	if len(splices) == 0 {
		return nil
	}
	out := make([]event.AppliedSplice, 0, len(splices))
	delta := 0
	for _, sp := range splices {
		out = append(out, event.AppliedSplice{
			BeforeOffset: sp.Offset,
			BeforeLen:    sp.Deleted,
			AfterOffset:  sp.Offset + delta,
			AfterLen:     sp.Inserted,
		})
		delta += sp.Inserted - sp.Deleted
	}
	return out
}

func (p *provenanceProjection) resolveLineageForPath(wsID, appID, path, fromPath, op, preSHA string) (string, string) { //nolint:revive // lineage key includes workspace, application, paths, operation, and pre-digest
	if op == "create" || preSHA == "" {
		return mintFileID(wsID, appID, path), ""
	}
	srcPath := path
	if op == "rename" && fromPath != "" {
		srcPath = fromPath
	}
	return p.resolvePreExistingLineage(wsID, appID, srcPath, preSHA)
}

func (p *provenanceProjection) resolvePreExistingLineage(wsID, appID, srcPath, preSHA string) (string, string) {
	live, hasLive := p.livePaths[wsPathKey(wsID, srcPath)]
	if hasLive && !live.deleted && live.contentSHA == preSHA {
		return live.fileID, live.versionID
	}
	if aliasNode := p.aliasPathSHAs[commitPathKey(wsID, srcPath, preSHA)]; aliasNode != nil {
		return aliasNode.fileID, aliasNode.versionID
	}
	extVer := mintExternalVersionID(wsID, srcPath, preSHA)
	if hasLive && !live.deleted && live.fileID != "" {
		return live.fileID, extVer
	}
	return mintFileID(wsID, appID, srcPath), extVer
}

func (p *provenanceProjection) ingestAliases() error {
	records, wm, err := replayAliasLog(p.host.journal.Dir())
	if err != nil {
		return err
	}
	p.aliasWM = wm
	for _, rec := range records {
		if err := p.registerAlias(rec.Event); err != nil {
			return err
		}
	}
	for i := range p.threads {
		for _, rec := range p.threads[i].records {
			if alias, ok := rec.Event.(event.BlameAliasRecorded); ok {
				if err := p.registerAlias(alias); err != nil {
					return err
				}
			}
		}
	}
	p.aliasWM.AliasCount = len(p.aliasOrder)
	return nil
}

func (p *provenanceProjection) registerAlias(alias event.BlameAliasRecorded) error {
	fp := alias.Fingerprint()
	if existing, ok := p.aliasesByID[alias.AliasID]; ok {
		if existing.Fingerprint() != fp {
			return fmt.Errorf("%w: alias %s collision", ErrProvenanceConflict, alias.AliasID)
		}
		return nil
	}
	for _, fb := range alias.Files {
		if fb.ResultVersionID == "" {
			continue
		}
		if ex := p.versions[fb.ResultVersionID]; ex != nil && (ex.contentSHA != fb.BlobSHA || ex.path != fb.Path) {
			return fmt.Errorf("%w: alias version %s collision", ErrProvenanceConflict, fb.ResultVersionID)
		}
	}
	p.aliasesByID[alias.AliasID] = alias
	p.aliasOrder = append(p.aliasOrder, alias)
	for _, fb := range alias.Files {
		p.installAliasFile(alias, fb)
	}
	return nil
}

func (p *provenanceProjection) installAliasFile(alias event.BlameAliasRecorded, fb event.AliasFileBinding) {
	p.nextOrder++
	op := cmp.Or(fb.Op, "update")
	pol := cmp.Or(fb.CapturePolicy, event.CaptureCaptured)
	if pol == event.CaptureExcluded {
		p.excludedPaths[wsPathKey(alias.WorkspaceID, fb.Path)] = struct{}{}
	}
	if op == "delete" {
		return
	}
	resVer := cmp.Or(fb.ResultVersionID, mintVersionID(alias.AliasID, fb.Path, fb.BlobSHA))
	fileID := p.inferAliasBindingFileID(alias, fb)
	p.filesSeen[alias.WorkspaceID+"\x00"+fileID] = struct{}{}
	node := &versionNode{
		versionID:        resVer,
		fileID:           fileID,
		workspaceID:      alias.WorkspaceID,
		repoID:           alias.RepoID,
		path:             fb.Path,
		op:               op,
		contentSHA:       fb.BlobSHA,
		totalBytes:       p.inferAliasTotalBytes(fb),
		parentVersionID:  fb.SourceVersionID,
		producingAliasID: alias.AliasID,
		capturePolicy:    pol,
		evidence:         EvidenceAliasLineage,
		surviving:        slices.Clone(fb.SurvivingSpans),
		order:            p.nextOrder,
	}
	p.versions[resVer] = node
	p.commitPaths[commitPathKey(alias.WorkspaceID, alias.TargetCommit, fb.Path)] = resVer
	if fb.BlobSHA != "" {
		p.aliasPathSHAs[commitPathKey(alias.WorkspaceID, fb.Path, fb.BlobSHA)] = node
	}
}

func (p *provenanceProjection) inferAliasBindingFileID(alias event.BlameAliasRecorded, fb event.AliasFileBinding) string {
	if fb.FileID != "" {
		return fb.FileID
	}
	if fb.SourceVersionID != "" {
		if src := p.versions[fb.SourceVersionID]; src != nil && src.fileID != "" {
			return src.fileID
		}
	}
	return mintFileID(alias.WorkspaceID, alias.AliasID, fb.Path)
}

func (p *provenanceProjection) loadUnmaskedJournalBlob(sha, policy string) ([]byte, bool) {
	if sha == "" || policy == event.CaptureExcluded || policy == event.CaptureMasked {
		return nil, false
	}
	data, err := p.host.journal.Blob(sha)
	if err != nil || snapshot.Digest(data) != sha {
		return nil, false
	}
	return data, true
}

func (p *provenanceProjection) inferAliasTotalBytes(fb event.AliasFileBinding) int {
	if fb.TotalBytes > 0 {
		return fb.TotalBytes
	}
	if data, ok := p.loadUnmaskedJournalBlob(fb.BlobSHA, fb.CapturePolicy); ok {
		return len(data)
	}
	var total int
	if len(fb.SurvivingSpans) > 0 {
		total = fb.SurvivingSpans[len(fb.SurvivingSpans)-1].TargetEnd
	}
	if src := p.versions[fb.SourceVersionID]; src != nil && src.contentSHA == fb.BlobSHA {
		total = max(total, src.totalBytes)
	}
	return total
}

func (p *provenanceProjection) resolveAllSpans() {
	visiting := make(map[string]bool)
	for id := range p.versions {
		_ = p.resolveVersionSpans(id, visiting)
	}
}

func (p *provenanceProjection) resolveVersionSpans(versionID string, visiting map[string]bool) []rawSpan {
	node := p.versions[versionID]
	if node == nil {
		return nil
	}
	if node.spansResolved {
		return node.spans
	}
	if visiting[versionID] {
		return nil
	}
	visiting[versionID] = true
	defer delete(visiting, versionID)

	node.spans = p.computeNodeSpans(node, visiting)
	node.spansResolved = true
	return node.spans
}

func (p *provenanceProjection) computeNodeSpans(node *versionNode, visiting map[string]bool) []rawSpan {
	if node.capturePolicy == event.CaptureExcluded {
		return []rawSpan{{start: 0, end: max(node.totalBytes, 1), state: AttrWithheld, ev: EvidencePolicyWithheld}}
	}
	if node.unavailableReason != "" {
		return []rawSpan{{start: 0, end: max(node.totalBytes, 1), state: AttrUnavailable, ev: EvidenceBlobUnavailable, reason: node.unavailableReason}}
	}
	if node.restoresVersionID != "" {
		return slices.Clone(p.resolveVersionSpans(node.restoresVersionID, visiting))
	}
	if node.producingAliasID != "" {
		return p.computeAliasNodeSpans(node, visiting)
	}
	var parentSpans []rawSpan
	if node.parentVersionID != "" {
		parentSpans = p.resolveVersionSpans(node.parentVersionID, visiting)
	}
	return projectVersionSpans(parentSpans, node.splices, spliceProjectionMeta{
		appID: node.producingAppID, evidence: node.evidence, versionID: node.versionID, totalBytes: node.totalBytes,
	})
}

func (p *provenanceProjection) computeAliasNodeSpans(node *versionNode, visiting map[string]bool) []rawSpan {
	if len(node.surviving) == 0 && node.parentVersionID != "" {
		src := p.versions[node.parentVersionID]
		if src != nil && (node.contentSHA == "" || src.contentSHA == node.contentSHA) {
			return relabelAliasEvidence(p.resolveVersionSpans(node.parentVersionID, visiting))
		}
	}
	var out []rawSpan
	for _, sv := range node.surviving {
		if sv.Ambiguous {
			cands := p.collectAmbiguousCandidates(sv, visiting)
			out = append(out, rawSpan{
				start:  sv.TargetStart,
				end:    sv.TargetEnd,
				state:  AttrAmbiguous,
				ev:     EvidenceAliasLineage,
				appIDs: cands,
				srcVer: sv.SourceVersionID,
			})
			continue
		}
		srcSpans := p.resolveVersionSpans(sv.SourceVersionID, visiting)
		sliced := sliceRawSpans(srcSpans, sv.SourceStart, sv.SourceEnd, sv.TargetStart-sv.SourceStart)
		out = append(out, relabelAliasEvidence(sliced)...)
	}
	return coalesceRawSpans(out)
}

func relabelAliasEvidence(spans []rawSpan) []rawSpan {
	out := make([]rawSpan, len(spans))
	for i, sp := range spans {
		cp := sp
		if cp.state == AttrExact || cp.state == AttrAmbiguous {
			cp.ev = EvidenceAliasLineage
		}
		out[i] = cp
	}
	return out
}

func (p *provenanceProjection) collectAmbiguousCandidates(sv event.AliasSurvivingSpan, visiting map[string]bool) []string {
	seen := make(map[string]bool)
	var out []string
	p.collectSourceVersionCandidates(sv, visiting, seen, &out)
	for _, vid := range sv.CandidateVersionIDs {
		p.appendVersionSpanCandidates(vid, 0, 0, visiting, seen, &out)
	}
	slices.Sort(out)
	return out
}

func (p *provenanceProjection) collectSourceVersionCandidates(
	sv event.AliasSurvivingSpan,
	visiting, seen map[string]bool,
	out *[]string,
) {
	if sv.SourceVersionID == "" {
		return
	}
	if len(sv.CandidateSourceRanges) == 0 {
		p.appendVersionSpanCandidates(sv.SourceVersionID, sv.SourceStart, sv.SourceEnd, visiting, seen, out)
		return
	}
	for _, r := range sv.CandidateSourceRanges {
		p.appendVersionSpanCandidates(sv.SourceVersionID, r.Start, r.End, visiting, seen, out)
	}
}

func (p *provenanceProjection) appendVersionSpanCandidates( //nolint:revive // internal accumulator passes version bounds and visited sets
	verID string,
	start, end int,
	visiting, seen map[string]bool,
	out *[]string,
) {
	spans := p.resolveVersionSpans(verID, visiting)
	if end > start {
		spans = sliceRawSpans(spans, start, end, 0)
	}
	for _, sp := range spans {
		appendUniqueAppIDs(sp.appIDs, seen, out)
	}
}

func appendUniqueAppIDs(ids []string, seen map[string]bool, out *[]string) {
	for _, id := range ids {
		if id != "" && !seen[id] {
			seen[id] = true
			*out = append(*out, id)
		}
	}
}

func (p *provenanceProjection) rawBytesForVersion(node *versionNode) ([]byte, bool) {
	if node == nil {
		return nil, false
	}
	if data, ok := p.loadUnmaskedJournalBlob(node.contentSHA, node.capturePolicy); ok {
		return data, true
	}
	return p.rawBytesFromPeerVersions(node)
}

func (p *provenanceProjection) rawBytesFromPeerVersions(node *versionNode) ([]byte, bool) {
	if node.capturePolicy == event.CaptureExcluded || node.capturePolicy == event.CaptureMasked || node.contentSHA == "" {
		return nil, false
	}
	if data, ok := p.tryLoadUnmaskedBlob(node.postBlob, node.contentSHA); ok {
		return data, true
	}
	for _, cand := range p.versionsBySHA[wsPathKey(node.workspaceID, node.contentSHA)] {
		if data, ok := p.tryLoadUnmaskedBlob(cand.postBlob, node.contentSHA); ok {
			return data, true
		}
	}
	return nil, false
}

func (p *provenanceProjection) tryLoadUnmaskedBlob(ref *event.BlobRef, contentSHA string) ([]byte, bool) {
	if ref == nil || ref.Blob != contentSHA {
		return nil, false
	}
	data, pol := p.loadVerifiedRawBlob(ref, contentSHA)
	return data, pol == event.CaptureCaptured
}

func maskPathSafe(h *Host, raw string) string {
	if h == nil || raw == "" {
		return raw
	}
	masked, err := h.mask(raw)
	if err != nil {
		return "[masked-path]"
	}
	return masked
}
