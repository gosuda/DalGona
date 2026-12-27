package agent

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/fsutil"
	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dal/tool/snapshot"
)

var (
	ErrUndoNothing         = errors.New("undo-files: no completed turn with file edits to undo")
	ErrUndoExecRan         = errors.New("undo-files: refused because last turn ran exec")
	ErrUndoFileDrift       = errors.New("undo-files: refused because file drifted externally")
	ErrUndoMissingPreImage = errors.New("undo-files: refused because pre-image blob is missing or masked")
	ErrUndoUnsafePath      = errors.New("undo-files: refused unsafe target path")
	ErrUndoStalePreview    = errors.New("undo-files: refused because the previewed turn is no longer the latest completed turn")
	ErrUndoTurnRequired    = errors.New("undo-files: turnId is required")
	ErrUndoUncertainEdit   = errors.New("undo-files: refused because an edit of the last turn has no proven outcome")
	ErrUndoUnknownMode     = errors.New("undo-files: refused because a file mode cannot be verified")
	ErrUndoRollbackSkipped = errors.New("undo-files: rollback skipped a file")
)

const (
	UndoModeUnknown    = "unknown"
	undoCleanupTimeout = 15 * time.Second
)

type UndoDriftError struct {
	Restored bool
	cause    error
}

func (e *UndoDriftError) Error() string { return e.cause.Error() }

func (e *UndoDriftError) Unwrap() error { return e.cause }

type UndoIncompleteError struct {
	cause error
}

func (e *UndoIncompleteError) Error() string { return e.cause.Error() }

func (e *UndoIncompleteError) Unwrap() error { return e.cause }

type UndoFileEntry struct {
	Path         string
	RestoredSHA  string
	Mode         string
	RestoredMode string
	ModeFallback bool
}

type UndoFilesResult struct {
	TurnID string
	Files  []UndoFileEntry
}

type undoTarget struct {
	path         string
	firstPreSHA  string
	firstPreBlob *event.BlobRef
	removalMode  *fs.FileMode
	lastPostSHA  string
	removed      bool
}

type undoPlan struct {
	relPath     string
	absPath     string
	remove      bool
	data        []byte
	perm        *fs.FileMode
	restoredSHA string
	before      liveUndoState
}

type undoStart struct {
	view   view
	owner  uint64
	events []event.Seqd
	err    error
}

func (t *Thread) idleView(ctx context.Context) (view, error) {
	start, err := t.beginUndo(ctx, "")
	return start.view, err
}

func (t *Thread) beginUndo(ctx context.Context, turnID string) (undoStart, error) {
	if ctx.Err() != nil {
		return undoStart{}, context.Cause(ctx)
	}
	started := make(chan struct{})
	reply := make(chan undoStart)
	_, err := exchange(ctx, t, started, func(a *actor) {
		select {
		case started <- struct{}{}:
		case <-ctx.Done():
			return
		}
		reply <- a.beginUndo(turnID)
	})
	if err != nil {
		return undoStart{}, err
	}
	var res undoStart
	select {
	case res = <-reply:
	case <-t.stopped:
		return undoStart{}, ErrClosed
	}
	if ctx.Err() != nil {
		t.endUndo(res.owner)
		return undoStart{}, context.Cause(ctx)
	}
	return res, res.err
}

func (a *actor) requireIdle() error {
	if a.closing {
		return ErrClosed
	}
	if a.damage != nil {
		return fmt.Errorf("%w: %w", ErrDamaged, a.damage)
	}
	if a.busy || a.undoOwner != 0 || a.state.Status == event.StatusTurnRunning || a.state.Status == event.StatusAwaitingApproval {
		return runningError(a.t.id)
	}
	return nil
}

func (a *actor) beginUndo(turnID string) undoStart {
	if a.t.undoAdmitHook != nil {
		a.t.undoAdmitHook()
	}
	if err := a.requireIdle(); err != nil {
		return undoStart{err: err}
	}
	v := a.view()
	if turnID == "" {
		return undoStart{view: v}
	}
	latest, turnEvents, ok := lastCompletedTurnEvents(event.ActivePath(v.records))
	if !ok || turnID != latest {
		return undoStart{err: ErrUndoStalePreview}
	}
	a.undoSeq++
	a.undoOwner = a.undoSeq
	return undoStart{view: v, owner: a.undoOwner, events: turnEvents}
}

func (a *actor) endUndo(owner uint64) {
	if a.undoOwner == owner {
		a.undoOwner = 0
	}
}

func (t *Thread) endUndo(owner uint64) {
	if owner == 0 {
		return
	}
	done := make(chan struct{})
	select {
	case t.inbox <- func(a *actor) {
		a.endUndo(owner)
		close(done)
	}:
		select {
		case <-done:
		case <-t.stopped:
		}
	case <-t.quit:
	case <-t.stopped:
	}
}

func (t *Thread) UndoFiles(ctx context.Context, turnID string) (UndoFilesResult, error) {
	if strings.TrimSpace(turnID) == "" {
		return UndoFilesResult{}, ErrUndoTurnRequired
	}
	start, err := t.beginUndo(ctx, turnID)
	if err != nil {
		return UndoFilesResult{}, err
	}
	defer t.endUndo(start.owner)
	plans, entries, err := t.planUndo(ctx, start.view, start.events)
	if err != nil {
		return UndoFilesResult{}, err
	}
	if applyErr := t.applyUndoPlans(ctx, plans); applyErr != nil {
		return UndoFilesResult{}, applyErr
	}
	return UndoFilesResult{TurnID: turnID, Files: entries}, nil
}

func (t *Thread) PreviewUndoFiles(ctx context.Context) (UndoFilesResult, error) {
	v, err := t.idleView(ctx)
	if err != nil {
		return UndoFilesResult{}, err
	}
	latest, turnEvents, ok := lastCompletedTurnEvents(event.ActivePath(v.records))
	if !ok {
		return UndoFilesResult{}, ErrUndoNothing
	}
	_, entries, err := t.planUndo(ctx, v, turnEvents)
	if err != nil {
		return UndoFilesResult{}, err
	}
	return UndoFilesResult{TurnID: latest, Files: entries}, nil
}

func (t *Thread) planUndo(ctx context.Context, v view, turnEvents []event.Seqd) ([]undoPlan, []UndoFileEntry, error) {
	targets, err := t.collectUndoTargets(turnEvents)
	if err != nil {
		return nil, nil, err
	}
	return t.verifyUndoTargets(ctx, v, targets)
}

func lastCompletedTurnEvents(path []event.Seqd) (string, []event.Seqd, bool) {
	endIdx := -1
	turnID := ""
	for i, p := range slices.Backward(path) {
		if done, ok := p.Event.(event.TurnCompleted); ok {
			endIdx = i
			turnID = done.TurnID
			break
		}
	}
	if endIdx < 0 {
		return "", nil, false
	}
	for i := endIdx; i >= 0; i-- {
		if started, ok := path[i].Event.(event.TurnStarted); ok && started.TurnID == turnID {
			return turnID, path[i : endIdx+1], true
		}
	}
	return "", nil, false
}

func (t *Thread) collectUndoTargets(turnEvents []event.Seqd) ([]undoTarget, error) {
	results := make(map[string]event.ToolCompleted)
	byPath := make(map[string]*undoTarget)
	for _, item := range slices.Backward(turnEvents) {
		switch ev := item.Event.(type) {
		case event.ToolCompleted:
			results[ev.CallID] = ev
		case event.ToolStarted:
			if err := t.recordUndoCall(byPath, ev, results[ev.CallID]); err != nil {
				return nil, err
			}
			delete(results, ev.CallID)
		}
	}
	if len(byPath) == 0 {
		return nil, ErrUndoNothing
	}
	return sortedUndoTargets(byPath), nil
}

func (t *Thread) recordUndoCall(byPath map[string]*undoTarget, started event.ToolStarted, result event.ToolCompleted) error {
	if started.Class == "exec" {
		return ErrUndoExecRan
	}
	if result.OK {
		return t.prependFileChanges(byPath, started.Files)
	}
	if len(started.Files) == 0 || installedNothing(result.Meta) {
		return nil
	}
	return fmt.Errorf("%w: %s", ErrUndoUncertainEdit, started.Files[0].Path)
}

func installedNothing(meta jsontext.Value) bool {
	var record struct {
		Hashline struct {
			CommitState tool.CommitState `json:"commit_state"`
			PathStates  []struct {
				Path  string `json:"path"`
				State string `json:"state"`
			} `json:"path_states"`
		} `json:"hashline"`
	}
	if err := json.Unmarshal(meta, &record); err != nil {
		return false
	}
	state := record.Hashline.CommitState
	if state != tool.CommitNone && state != tool.CommitRestored {
		return false
	}
	for _, path := range record.Hashline.PathStates {
		if path.Path == "" || path.State != tool.PathBefore {
			return false
		}
	}
	return true
}

func (t *Thread) prependFileChanges(byPath map[string]*undoTarget, files []event.FileChange) error {
	for _, fc := range slices.Backward(files) {
		later, ok := byPath[fc.Path]
		if !ok {
			later = &undoTarget{path: fc.Path, lastPostSHA: fc.PostSHA}
			byPath[fc.Path] = later
		} else if err := t.verifyUndoLink(fc, later); err != nil {
			return err
		}
		later.firstPreSHA, later.firstPreBlob = fc.PreSHA, fc.PreBlob
		if fc.PostSHA == "" {
			later.removed, later.removalMode = true, fc.PreMode
		}
	}
	return nil
}

func (t *Thread) verifyUndoLink(change event.FileChange, later *undoTarget) error {
	if change.PostSHA != later.firstPreSHA {
		return fmt.Errorf("%w: %s: changed between two edits of the last turn", ErrUndoFileDrift, change.Path)
	}
	if later.firstPreSHA == "" {
		return nil
	}
	_, err := t.loadVerifiedPreBlob(*later)
	return err
}

func sortedUndoTargets(byPath map[string]*undoTarget) []undoTarget {
	out := make([]undoTarget, 0, len(byPath))
	for _, path := range slices.Sorted(maps.Keys(byPath)) {
		out = append(out, *byPath[path])
	}
	return out
}

func (t *Thread) checkUndoBoundary(ctx context.Context, v view, targets []undoTarget) error {
	settings, err := t.SettingsAt(ctx, v.records)
	if err != nil {
		return err
	}
	switch requestedSandboxMode(settings, false) {
	case config.SandboxOff:
		return nil
	case config.SandboxReadOnly:
		return fmt.Errorf("%w: %s: read-only sandbox", ErrUndoUnsafePath, targets[0].path)
	case config.SandboxWorkspaceWrite:
		return t.checkWritableUndoRoots(v, targets)
	default:
		return fmt.Errorf("%w: %s: unknown sandbox mode", ErrUndoUnsafePath, targets[0].path)
	}
}

func (t *Thread) checkWritableUndoRoots(v view, targets []undoTarget) error {
	roots, err := t.host.unmaskSandboxRoots(v.state.SandboxRoots)
	if err != nil {
		return fmt.Errorf("%w: restoring writable roots: %w", ErrUndoUnsafePath, err)
	}
	paths := make([]string, len(targets))
	for i, target := range targets {
		paths[i] = target.path
	}
	if outside := t.host.outsideRoots(t.created.Cwd, roots, paths); len(outside) != 0 {
		return fmt.Errorf("%w: %s: outside current writable roots", ErrUndoUnsafePath, outside[0])
	}
	return nil
}

func (t *Thread) verifyUndoTargets(ctx context.Context, v view, targets []undoTarget) ([]undoPlan, []UndoFileEntry, error) {
	if err := t.checkUndoBoundary(ctx, v, targets); err != nil {
		return nil, nil, err
	}
	plans := make([]undoPlan, 0, len(targets))
	entries := make([]UndoFileEntry, 0, len(targets))
	for _, target := range targets {
		plan, err := t.verifySingleUndoTarget(ctx, target)
		if err != nil {
			return nil, nil, t.describeDrift(ctx, targets, err)
		}
		if plan.remove && !plan.before.existed {
			continue
		}
		plans = append(plans, plan)
		entries = append(entries, plan.entry())
	}
	if len(plans) == 0 {
		return nil, nil, ErrUndoNothing
	}
	return plans, entries, nil
}

func (t *Thread) describeDrift(ctx context.Context, targets []undoTarget, err error) error {
	if errors.Is(err, ErrUndoUnknownMode) {
		return &UndoDriftError{cause: err}
	}
	if !errors.Is(err, ErrUndoFileDrift) {
		return err
	}
	return &UndoDriftError{Restored: t.alreadyRestored(ctx, targets), cause: err}
}

func (t *Thread) alreadyRestored(ctx context.Context, targets []undoTarget) bool {
	for _, target := range targets {
		absPath, err := resolveUndoPath(t.created.Cwd, target.path)
		if err != nil {
			return false
		}
		live, err := t.verifyLiveSHA(ctx, absPath, target.path, target.firstPreSHA)
		if err != nil || (live.existed && target.removalMode != nil && live.perm != *target.removalMode) {
			return false
		}
	}
	return true
}

type liveUndoState struct {
	data    []byte
	existed bool
	perm    fs.FileMode
}

func (t *Thread) verifySingleUndoTarget(ctx context.Context, target undoTarget) (undoPlan, error) {
	absPath, err := resolveUndoPath(t.created.Cwd, target.path)
	if err != nil {
		return undoPlan{}, err
	}
	live, err := t.verifyLiveSHA(ctx, absPath, target.path, target.lastPostSHA)
	if err != nil {
		return undoPlan{}, err
	}
	plan := undoPlan{relPath: target.path, absPath: absPath, before: live, restoredSHA: target.firstPreSHA}
	if target.firstPreSHA == "" {
		plan.remove = true
		return plan, nil
	}
	plan.data, err = t.loadVerifiedPreBlob(target)
	if err != nil {
		return undoPlan{}, err
	}
	plan.perm = &live.perm
	if target.removed {
		plan.perm = target.removalMode
	}
	return plan, nil
}

func (p undoPlan) entry() UndoFileEntry {
	entry := UndoFileEntry{Path: p.relPath, RestoredSHA: p.restoredSHA}
	if p.remove {
		return entry
	}
	if p.perm == nil {
		entry.Mode = UndoModeUnknown
		entry.ModeFallback = true
		return entry
	}
	entry.RestoredMode = fmt.Sprintf("%04o", fsutil.UnixMode(*p.perm))
	entry.Mode = entry.RestoredMode
	if p.before.existed && p.before.perm != *p.perm {
		entry.Mode = fmt.Sprintf("%04o -> %s", fsutil.UnixMode(p.before.perm), entry.RestoredMode)
	}
	return entry
}

func (t *Thread) verifyLiveSHA(ctx context.Context, absPath, relPath, wantSHA string) (liveUndoState, error) {
	info, err := t.runner.Stat(ctx, absPath)
	if errors.Is(err, fs.ErrNotExist) {
		if wantSHA == "" {
			return liveUndoState{}, nil
		}
		return liveUndoState{}, fmt.Errorf("%w: %s: %w", ErrUndoFileDrift, relPath, err)
	}
	if err != nil {
		return liveUndoState{}, fmt.Errorf("%w: stat %s: %w", ErrUndoUnknownMode, relPath, err)
	}
	if wantSHA == "" {
		return liveUndoState{}, fmt.Errorf("%w: %s", ErrUndoFileDrift, relPath)
	}
	live, err := t.runner.ReadFile(ctx, absPath)
	if err != nil {
		return liveUndoState{}, fmt.Errorf("%w: %s: %w", ErrUndoFileDrift, relPath, err)
	}
	if snapshot.Digest(live) != wantSHA {
		return liveUndoState{}, fmt.Errorf("%w: %s", ErrUndoFileDrift, relPath)
	}
	return liveUndoState{data: live, existed: true, perm: info.Mode & fsutil.ModeBits}, nil
}

func (t *Thread) loadVerifiedPreBlob(target undoTarget) ([]byte, error) {
	ref := target.firstPreBlob
	if ref == nil {
		return nil, fmt.Errorf("%w: %s", ErrUndoMissingPreImage, target.path)
	}
	stored, err := t.host.journal.Blob(ref.Blob)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrUndoMissingPreImage, target.path, err)
	}
	if int64(len(stored)) != ref.Bytes || snapshot.Digest(stored) != ref.Blob {
		return nil, fmt.Errorf("%w: %s", ErrUndoMissingPreImage, target.path)
	}
	raw, err := t.host.unmaskStrict(string(stored))
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrUndoMissingPreImage, target.path)
	}
	if ref.Blob == target.firstPreSHA && raw == string(stored) {
		return stored, nil
	}
	original := []byte(raw)
	if snapshot.Digest(original) != target.firstPreSHA {
		return nil, fmt.Errorf("%w: %s", ErrUndoMissingPreImage, target.path)
	}
	return original, nil
}

func requireUndoModes(plans []undoPlan) error {
	for _, plan := range plans {
		if !plan.remove && plan.perm == nil {
			return fmt.Errorf("%w: %s: the journal holds no mode for it", ErrUndoUnknownMode, plan.relPath)
		}
	}
	return nil
}

func (p undoPlan) after() liveUndoState {
	if p.remove {
		return liveUndoState{}
	}
	return liveUndoState{data: p.data, existed: true, perm: *p.perm}
}

func (s liveUndoState) equal(other liveUndoState) bool {
	return s.existed == other.existed && s.perm == other.perm && bytes.Equal(s.data, other.data)
}

func (s liveUndoState) verb() string {
	if s.existed {
		return "write"
	}
	return "remove"
}

func (t *Thread) readUndoState(ctx context.Context, absPath string) (liveUndoState, error) {
	info, err := t.runner.Stat(ctx, absPath)
	if errors.Is(err, fs.ErrNotExist) {
		return liveUndoState{}, nil
	}
	if err != nil {
		return liveUndoState{}, err
	}
	data, err := t.runner.ReadFile(ctx, absPath)
	if err != nil {
		return liveUndoState{}, err
	}
	return liveUndoState{data: data, existed: true, perm: info.Mode & fsutil.ModeBits}, nil
}

func (t *Thread) putUndoState(ctx context.Context, absPath string, state liveUndoState) error {
	if state.existed {
		return t.runner.WriteFile(ctx, absPath, state.data, state.perm)
	}
	return t.runner.Remove(ctx, absPath)
}

func (t *Thread) applyUndoPlans(ctx context.Context, plans []undoPlan) error {
	if err := requireUndoModes(plans); err != nil {
		return err
	}
	for i, plan := range plans {
		if err := t.requireUnchanged(ctx, plan); err != nil {
			return t.abortUndo(ctx, err, plans[:i])
		}
		after := plan.after()
		if err := t.putUndoState(ctx, plan.absPath, after); err != nil {
			return t.abortUndo(ctx, fmt.Errorf("undo-files: %s %s: %w", after.verb(), plan.relPath, err), plans[:i+1])
		}
		t.snapshots.Invalidate(plan.relPath)
	}
	return nil
}

func (t *Thread) requireUnchanged(ctx context.Context, plan undoPlan) error {
	now, err := t.readUndoState(ctx, plan.absPath)
	if err != nil {
		return fmt.Errorf("undo-files: read %s: %w", plan.relPath, err)
	}
	if !now.equal(plan.before) {
		return fmt.Errorf("%w: %s", ErrUndoFileDrift, plan.relPath)
	}
	return nil
}

func (t *Thread) abortUndo(ctx context.Context, cause error, attempted []undoPlan) error {
	cleanupCtx := context.WithoutCancel(ctx)
	errs := []error{cause}
	for _, plan := range slices.Backward(attempted) {
		if err := t.rollbackUndoPlan(cleanupCtx, plan); err != nil {
			errs = append(errs, err)
		}
		t.snapshots.Invalidate(plan.relPath)
	}
	if len(errs) == 1 {
		return cause
	}
	return &UndoIncompleteError{cause: errors.Join(errs...)}
}

func (t *Thread) rollbackUndoPlan(ctx context.Context, plan undoPlan) error {
	ctx, cancel := context.WithTimeout(ctx, undoCleanupTimeout)
	defer cancel()
	now, err := t.readUndoState(ctx, plan.absPath)
	switch {
	case err != nil:
		return fmt.Errorf("%w: %s: %w", ErrUndoRollbackSkipped, plan.relPath, err)
	case now.equal(plan.before):
		return nil
	case !now.equal(plan.after()):
		return fmt.Errorf("%w: %s: it changed during undo", ErrUndoRollbackSkipped, plan.relPath)
	}
	if restoreErr := t.putUndoState(ctx, plan.absPath, plan.before); restoreErr != nil {
		return fmt.Errorf("undo-files: rollback %s %s: %w", plan.before.verb(), plan.relPath, restoreErr)
	}
	return nil
}

func resolveUndoPath(cwd, target string) (string, error) {
	if target == "" {
		return "", ErrUndoUnsafePath
	}
	if filepath.IsAbs(target) {
		return filepath.Clean(target), nil
	}
	clean := filepath.Clean(filepath.FromSlash(target))
	if clean == ".." || filepath.IsAbs(clean) || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %s", ErrUndoUnsafePath, target)
	}
	return filepath.Join(cwd, clean), nil
}
