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
	"os"
	"path/filepath"
	"slices"
	"strings"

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

const UndoModeUnknown = "unknown"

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
	Path        string
	RestoredSHA string
	Mode        string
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
	turn   string
	events []event.Event
	err    error
}

func (t *Thread) idleView(ctx context.Context) (view, error) {
	res, err := ask(ctx, t, func(a *actor) undoStart { return a.idleView() })
	if err != nil {
		return view{}, err
	}
	return res.view, res.err
}

func (t *Thread) startUndo(ctx context.Context, turnID string) (undoStart, error) {
	reply := make(chan undoStart)
	res, err := exchange(ctx, t, reply, func(a *actor) {
		start := a.startUndo(turnID)
		select {
		case reply <- start:
		case <-ctx.Done():
			a.undoing = a.undoing && start.err != nil
		}
	})
	if err != nil {
		return undoStart{}, err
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
	if a.busy || a.undoing || a.state.Status == event.StatusTurnRunning || a.state.Status == event.StatusAwaitingApproval {
		return runningError(a.t.id)
	}
	return nil
}

func (a *actor) idleView() undoStart {
	if err := a.requireIdle(); err != nil {
		return undoStart{err: err}
	}
	return undoStart{view: a.view()}
}

func (a *actor) startUndo(turnID string) undoStart {
	if err := a.requireIdle(); err != nil {
		return undoStart{err: err}
	}
	v := a.view()
	latest, turnEvents, ok := lastCompletedTurnEvents(event.ActivePath(v.records))
	if !ok || turnID != latest {
		return undoStart{err: ErrUndoStalePreview}
	}
	a.undoing = true
	return undoStart{view: v, turn: latest, events: turnEvents}
}

func (t *Thread) endUndo() {
	if err := t.do(func(a *actor) { a.undoing = false }); err != nil {
		t.host.log.Debug("agent: clear undo reservation after close", "thread", t.id)
	}
}

func (t *Thread) UndoFiles(ctx context.Context, turnID string) (UndoFilesResult, error) {
	if turnID == "" {
		return UndoFilesResult{}, ErrUndoTurnRequired
	}
	start, err := t.startUndo(ctx, turnID)
	if err != nil {
		return UndoFilesResult{}, err
	}
	defer t.endUndo()
	plans, entries, err := t.planUndo(ctx, start.view, start.events)
	if err != nil {
		return UndoFilesResult{}, err
	}
	if err := t.applyUndoPlans(ctx, plans); err != nil {
		return UndoFilesResult{}, err
	}
	return UndoFilesResult{TurnID: start.turn, Files: entries}, nil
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

func (t *Thread) planUndo(ctx context.Context, v view, turnEvents []event.Event) ([]undoPlan, []UndoFileEntry, error) {
	targets, err := collectUndoTargets(turnEvents)
	if err != nil {
		return nil, nil, err
	}
	return t.verifyUndoTargets(ctx, v, targets)
}

func lastCompletedTurnEvents(path []event.Seqd) (string, []event.Event, bool) {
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
	startIdx := 0
	for i := endIdx; i >= 0; i-- {
		if started, ok := path[i].Event.(event.TurnStarted); ok && started.TurnID == turnID {
			startIdx = i
			break
		}
	}
	out := make([]event.Event, 0, endIdx-startIdx+1)
	for i := startIdx; i <= endIdx; i++ {
		out = append(out, path[i].Event)
	}
	return turnID, out, true
}

func collectUndoTargets(turnEvents []event.Event) ([]undoTarget, error) {
	results := make(map[string]event.ToolCompleted)
	byPath := make(map[string]*undoTarget)
	for _, item := range slices.Backward(turnEvents) {
		switch item := item.(type) {
		case event.ToolCompleted:
			results[item.CallID] = item
		case event.ToolStarted:
			if err := recordUndoCall(byPath, item, results[item.CallID]); err != nil {
				return nil, err
			}
			delete(results, item.CallID)
		}
	}
	targets := sortedUndoTargets(byPath)
	if len(targets) == 0 {
		return nil, ErrUndoNothing
	}
	return targets, nil
}

func recordUndoCall(byPath map[string]*undoTarget, started event.ToolStarted, result event.ToolCompleted) error {
	if started.Class == "exec" {
		return ErrUndoExecRan
	}
	if result.OK {
		return prependFileChanges(byPath, started.Files)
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
		} `json:"hashline"`
	}
	if err := json.Unmarshal(meta, &record); err != nil {
		return false
	}
	state := record.Hashline.CommitState
	return state == tool.CommitNone || state == tool.CommitRestored
}

func prependFileChanges(byPath map[string]*undoTarget, files []event.FileChange) error {
	for _, fc := range slices.Backward(files) {
		later, ok := byPath[fc.Path]
		if !ok {
			later = &undoTarget{path: fc.Path, firstPreSHA: fc.PreSHA, firstPreBlob: fc.PreBlob, lastPostSHA: fc.PostSHA}
			byPath[fc.Path] = later
		} else {
			if fc.PostSHA != later.firstPreSHA {
				return fmt.Errorf("%w: %s: changed between two edits of the last turn", ErrUndoFileDrift, fc.Path)
			}
			later.firstPreSHA, later.firstPreBlob = fc.PreSHA, fc.PreBlob
		}
		if fc.PostSHA == "" {
			later.removed, later.removalMode = true, fc.PreMode
		}
	}
	return nil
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
	default:
		return fmt.Errorf("%w: %s: unknown sandbox mode", ErrUndoUnsafePath, targets[0].path)
	}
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
		entries = append(entries, UndoFileEntry{Path: plan.relPath, RestoredSHA: plan.restoredSHA, Mode: plan.modeLabel()})
	}
	if len(plans) == 0 {
		return nil, nil, ErrUndoNothing
	}
	return plans, entries, nil
}

func (t *Thread) describeDrift(ctx context.Context, targets []undoTarget, err error) error {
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
	if target.firstPreSHA == "" {
		return undoPlan{
			relPath: target.path,
			absPath: absPath,
			remove:  true,
			before:  live,
		}, nil
	}
	preBytes, err := t.loadVerifiedPreBlob(target)
	if err != nil {
		return undoPlan{}, err
	}
	perm := &live.perm
	if target.removed {
		perm = target.removalMode
	}
	return undoPlan{
		relPath:     target.path,
		absPath:     absPath,
		data:        preBytes,
		perm:        perm,
		restoredSHA: target.firstPreSHA,
		before:      live,
	}, nil
}

func (p undoPlan) modeLabel() string {
	switch {
	case p.remove:
		return ""
	case p.perm == nil:
		return UndoModeUnknown
	case p.before.existed && p.before.perm != *p.perm:
		return fmt.Sprintf("%04o -> %04o", fsutil.UnixMode(p.before.perm), fsutil.UnixMode(*p.perm))
	}
	return fmt.Sprintf("%04o", fsutil.UnixMode(*p.perm))
}

func (t *Thread) verifyLiveSHA(ctx context.Context, absPath, relPath, wantSHA string) (liveUndoState, error) {
	if wantSHA == "" {
		_, err := t.runner.Stat(ctx, absPath)
		if errors.Is(err, os.ErrNotExist) {
			return liveUndoState{}, nil
		}
		return liveUndoState{}, fmt.Errorf("%w: %s", ErrUndoFileDrift, relPath)
	}
	live, err := t.runner.ReadFile(ctx, absPath)
	if err != nil {
		return liveUndoState{}, fmt.Errorf("%w: %s: %w", ErrUndoFileDrift, relPath, err)
	}
	if snapshot.Digest(live) != wantSHA {
		return liveUndoState{}, fmt.Errorf("%w: %s", ErrUndoFileDrift, relPath)
	}
	info, err := t.runner.Stat(ctx, absPath)
	if err != nil {
		return liveUndoState{}, fmt.Errorf("%w: %s: %w", ErrUndoUnknownMode, relPath, err)
	}
	return liveUndoState{data: live, existed: true, perm: info.Mode & fsutil.ModeBits}, nil
}

func (t *Thread) loadVerifiedPreBlob(target undoTarget) ([]byte, error) {
	if target.firstPreBlob == nil || target.firstPreBlob.Blob != target.firstPreSHA {
		return nil, fmt.Errorf("%w: %s", ErrUndoMissingPreImage, target.path)
	}
	preBytes, err := t.host.journal.Blob(target.firstPreBlob.Blob)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrUndoMissingPreImage, target.path, err)
	}
	if snapshot.Digest(preBytes) != target.firstPreSHA {
		return nil, fmt.Errorf("%w: %s", ErrUndoMissingPreImage, target.path)
	}
	return preBytes, nil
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
	if errors.Is(err, os.ErrNotExist) {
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
		if err := t.putUndoState(ctx, plan.absPath, plan.after()); err != nil {
			return t.abortUndo(ctx, fmt.Errorf("undo-files: %s %s: %w", plan.after().verb(), plan.relPath, err), plans[:i+1])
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
	ctx = context.WithoutCancel(ctx)
	errs := []error{cause}
	for _, plan := range slices.Backward(attempted) {
		if err := t.rollbackUndoPlan(ctx, plan); err != nil {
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
	now, err := t.readUndoState(ctx, plan.absPath)
	switch {
	case err != nil:
		return fmt.Errorf("%w: %s: %w", ErrUndoRollbackSkipped, plan.relPath, err)
	case now.equal(plan.before):
		return nil
	case !now.equal(plan.after()):
		return fmt.Errorf("%w: %s: it changed during undo", ErrUndoRollbackSkipped, plan.relPath)
	}
	if err := t.putUndoState(ctx, plan.absPath, plan.before); err != nil {
		return fmt.Errorf("undo-files: rollback %s %s: %w", plan.before.verb(), plan.relPath, err)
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
