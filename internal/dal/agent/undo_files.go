package agent

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dal/tool/snapshot"
)

var (
	ErrUndoNothing         = errors.New("undo-files: no completed turn with file edits to undo")
	ErrUndoExecRan         = errors.New("undo-files: refused because last turn ran exec")
	ErrUndoFileDrift       = errors.New("undo-files: refused because file drifted externally")
	ErrUndoMissingPreImage = errors.New("undo-files: refused because pre-image blob is missing or masked")
	ErrUndoUnsafePath      = errors.New("undo-files: refused unsafe target path")
	ErrUndoStaleTurn       = errors.New("undo-files: preview turn is stale, preview again")
	ErrUndoHistoryGap      = errors.New("undo-files: refused because edit history has a gap or uncertain outcome")
)

const undoCleanupTimeout = 15 * time.Second

type UndoFileEntry struct {
	Path         string
	RestoredSHA  string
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
	firstPreMode string
	firstPreBlob *event.BlobRef
	lastPostSHA  string
}

type undoPlan struct {
	relPath      string
	absPath      string
	remove       bool
	data         []byte
	perm         fs.FileMode
	restoredSHA  string
	restoredMode string
	modeFallback bool
	liveExisted  bool
	liveData     []byte
	livePerm     fs.FileMode
}

type undoStart struct {
	view  view
	owner uint64
	err   error
}

func (t *Thread) idleView(ctx context.Context) (view, error) {
	v, _, err := t.beginUndo(ctx, false)
	return v, err
}

func (t *Thread) beginUndo(ctx context.Context, reserve bool) (view, uint64, error) {
	if err := ctx.Err(); err != nil {
		return view{}, 0, context.Cause(ctx)
	}
	reply := make(chan undoStart, 1)
	if err := t.sendUndoAdmit(ctx, reserve, reply); err != nil {
		return view{}, 0, err
	}
	return t.settleUndoAdmit(ctx, reply)
}

func (t *Thread) sendUndoAdmit(ctx context.Context, reserve bool, reply chan undoStart) error {
	select {
	case t.inbox <- func(a *actor) { reply <- a.beginUndo(reserve) }:
		return nil
	case <-t.quit:
		return ErrClosed
	case <-t.stopped:
		return ErrClosed
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

func (t *Thread) settleUndoAdmit(ctx context.Context, reply chan undoStart) (view, uint64, error) {
	var res undoStart
	select {
	case res = <-reply:
	case <-t.stopped:
		return view{}, 0, ErrClosed
	}
	if err := ctx.Err(); err != nil {
		if res.owner != 0 {
			t.endUndo(res.owner)
		}
		return view{}, 0, context.Cause(ctx)
	}
	if res.err != nil {
		return view{}, 0, res.err
	}
	return res.view, res.owner, nil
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

func (a *actor) beginUndo(reserve bool) undoStart {
	if a.t.undoAdmitHook != nil {
		a.t.undoAdmitHook()
	}
	if err := a.requireIdle(); err != nil {
		return undoStart{err: err}
	}
	var owner uint64
	if reserve {
		a.undoSeq++
		owner = a.undoSeq
		a.undoOwner = owner
	}
	return undoStart{view: a.view(), owner: owner}
}

func (t *Thread) endUndo(owner uint64) {
	if owner == 0 {
		return
	}
	done := make(chan struct{})
	select {
	case t.inbox <- func(a *actor) {
		if a.undoOwner == owner {
			a.undoOwner = 0
		}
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

func (t *Thread) UndoFiles(ctx context.Context, dryRun bool, expectedTurnID ...string) (UndoFilesResult, error) {
	v, owner, err := t.beginUndo(ctx, !dryRun)
	if err != nil {
		return UndoFilesResult{}, err
	}
	if owner != 0 {
		defer t.endUndo(owner)
	}
	turnID, turnEvents, ok := lastCompletedTurnEvents(event.ActivePath(v.records))
	if turnErr := checkUndoTurn(dryRun, ok, turnID, expectedTurnID); turnErr != nil {
		return UndoFilesResult{}, turnErr
	}
	targets, err := t.collectUndoTargets(turnEvents)
	if err != nil {
		return UndoFilesResult{}, err
	}
	plans, entries, err := t.verifyUndoTargets(ctx, v, targets)
	if err != nil {
		return UndoFilesResult{}, err
	}
	if dryRun {
		return UndoFilesResult{TurnID: turnID, Files: entries}, nil
	}
	if err := t.applyUndoPlans(ctx, plans); err != nil {
		return UndoFilesResult{}, err
	}
	return UndoFilesResult{TurnID: turnID, Files: entries}, nil
}

func checkUndoTurn(dryRun, hasTurn bool, turnID string, expected []string) error {
	if !dryRun && len(expected) > 0 && strings.TrimSpace(expected[0]) == "" {
		return fmt.Errorf("%w: turnId is required", ErrUndoStaleTurn)
	}
	if !hasTurn {
		return ErrUndoNothing
	}
	if !dryRun && len(expected) > 0 && expected[0] != turnID {
		return fmt.Errorf("%w: previewed %s, current %s", ErrUndoStaleTurn, expected[0], turnID)
	}
	return nil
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
	startIdx := 0
	for i := endIdx; i >= 0; i-- {
		if started, ok := path[i].Event.(event.TurnStarted); ok && started.TurnID == turnID {
			startIdx = i
			break
		}
	}
	out := slices.Clone(path[startIdx : endIdx+1])
	return turnID, out, true
}

func (t *Thread) collectUndoTargets(turnEvents []event.Seqd) ([]undoTarget, error) {
	completed := completedCallsByID(turnEvents)
	byPath := make(map[string]*undoTarget)
	for _, item := range turnEvents {
		started, ok := item.Event.(event.ToolStarted)
		if !ok {
			continue
		}
		if err := t.foldStartedTool(byPath, started, completed); err != nil {
			return nil, err
		}
	}
	targets := sortedUndoTargets(byPath)
	if len(targets) == 0 {
		return nil, ErrUndoNothing
	}
	return targets, nil
}

func (t *Thread) foldStartedTool(byPath map[string]*undoTarget, started event.ToolStarted, completed map[string]event.ToolCompleted) error {
	if started.Class == "exec" {
		return ErrUndoExecRan
	}
	if len(started.Files) == 0 {
		return nil
	}
	done, ok := completed[started.CallID]
	if !ok {
		return fmt.Errorf("%w: unfinished edit call %s", ErrUndoHistoryGap, started.CallID)
	}
	changes, err := t.verifiedCallChanges(started, done)
	if err != nil {
		return err
	}
	return recordTurnFileChanges(byPath, changes)
}

type parsedCallOutcome struct {
	commit string
	paths  map[string]string
}

func (t *Thread) verifiedCallChanges(started event.ToolStarted, done event.ToolCompleted) ([]event.FileChange, error) {
	if done.OK {
		return started.Files, nil
	}
	if done.Recovered == "skipped" {
		return nil, nil
	}
	parsed, ok := parseCallOutcomeMeta(done.Meta)
	if !ok {
		return nil, fmt.Errorf("%w: unverified failed edit call %s", ErrUndoHistoryGap, started.CallID)
	}
	return t.failedCommitChanges(started, parsed)
}

func (t *Thread) failedCommitChanges(started event.ToolStarted, parsed parsedCallOutcome) ([]event.FileChange, error) {
	switch tool.CommitState(parsed.commit) {
	case tool.CommitNone, tool.CommitRestored:
		if hasInstalledOrUnknownState(parsed.paths) {
			return nil, fmt.Errorf("%w: inconsistent rollback state on %s", ErrUndoHistoryGap, started.CallID)
		}
		return nil, nil
	case tool.CommitComplete:
		if !t.allChangesConfirmedAfter(started.Files, parsed.paths) {
			return nil, fmt.Errorf("%w: incomplete path verification on %s", ErrUndoHistoryGap, started.CallID)
		}
		return started.Files, nil
	case tool.CommitPartial, tool.CommitUnknown:
		return nil, fmt.Errorf("%w: %s outcome on %s", ErrUndoHistoryGap, parsed.commit, started.CallID)
	default:
		return nil, fmt.Errorf("%w: %s outcome on %s", ErrUndoHistoryGap, parsed.commit, started.CallID)
	}
}

func hasInstalledOrUnknownState(paths map[string]string) bool {
	for _, st := range paths {
		if st != tool.PathBefore {
			return true
		}
	}
	return false
}

func (t *Thread) allChangesConfirmedAfter(files []event.FileChange, states map[string]string) bool {
	for _, fc := range files {
		masked, err := t.host.mask(fc.Path)
		if err != nil {
			return false
		}
		if states[fc.Path] != tool.PathAfter && states[masked] != tool.PathAfter {
			return false
		}
	}
	return len(files) > 0
}

func parseCallOutcomeMeta(meta jsontext.Value) (parsedCallOutcome, bool) {
	trimmed := bytes.TrimSpace(meta)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return parsedCallOutcome{}, false
	}
	dec := jsontext.NewDecoder(bytes.NewReader(trimmed))
	if _, err := dec.ReadToken(); err != nil {
		return parsedCallOutcome{}, false
	}
	for dec.PeekKind() != '}' {
		tok, err := dec.ReadToken()
		if err != nil {
			return parsedCallOutcome{}, false
		}
		if tok.String() == "hashline" {
			return decodeHashlineOutcome(dec)
		}
		if err := dec.SkipValue(); err != nil {
			return parsedCallOutcome{}, false
		}
	}
	return parsedCallOutcome{}, false
}

func decodeHashlineOutcome(dec *jsontext.Decoder) (parsedCallOutcome, bool) {
	tok, err := dec.ReadToken()
	if err != nil || tok.Kind() != '{' {
		return parsedCallOutcome{}, false
	}
	out := parsedCallOutcome{paths: make(map[string]string)}
	for dec.PeekKind() != '}' {
		key, err := dec.ReadToken()
		if err != nil {
			return parsedCallOutcome{}, false
		}
		if !readHashlineField(dec, key.String(), &out) {
			return parsedCallOutcome{}, false
		}
	}
	return out, out.commit != ""
}

func readHashlineField(dec *jsontext.Decoder, name string, out *parsedCallOutcome) bool {
	switch name {
	case "commit_state":
		val, err := dec.ReadToken()
		if err != nil || val.Kind() != '"' {
			return false
		}
		out.commit = val.String()
		return true
	case "path_states":
		return readOutcomePathStates(dec, out.paths)
	default:
		return dec.SkipValue() == nil
	}
}

func readOutcomePathStates(dec *jsontext.Decoder, paths map[string]string) bool {
	if dec.PeekKind() == 'n' {
		return dec.SkipValue() == nil
	}
	tok, err := dec.ReadToken()
	if err != nil || tok.Kind() != '[' {
		return false
	}
	for dec.PeekKind() != ']' {
		path, state, ok := readSinglePathState(dec)
		if !ok {
			return false
		}
		paths[path] = state
	}
	_, err = dec.ReadToken()
	return err == nil
}

func readSinglePathState(dec *jsontext.Decoder) (string, string, bool) {
	tok, err := dec.ReadToken()
	if err != nil || tok.Kind() != '{' {
		return "", "", false
	}
	var path, state string
	for dec.PeekKind() != '}' {
		if !readPathStateKV(dec, &path, &state) {
			return "", "", false
		}
	}
	_, err = dec.ReadToken()
	return path, state, err == nil && path != ""
}

func readPathStateKV(dec *jsontext.Decoder, path, state *string) bool {
	k, err := dec.ReadToken()
	if err != nil {
		return false
	}
	v, err := dec.ReadToken()
	if err != nil || v.Kind() != '"' {
		return false
	}
	switch k.String() {
	case "path":
		*path = v.String()
	case "state":
		*state = v.String()
	}
	return true
}

func sortedUndoTargets(byPath map[string]*undoTarget) []undoTarget {
	paths := make([]string, 0, len(byPath))
	for path, target := range byPath {
		if target.firstPreSHA == "" && target.lastPostSHA == "" {
			continue
		}
		paths = append(paths, path)
	}
	slices.Sort(paths)
	out := make([]undoTarget, 0, len(paths))
	for _, path := range paths {
		out = append(out, *byPath[path])
	}
	return out
}

func recordTurnFileChanges(byPath map[string]*undoTarget, files []event.FileChange) error {
	for _, fc := range files {
		existing, ok := byPath[fc.Path]
		if !ok {
			byPath[fc.Path] = &undoTarget{
				path:         fc.Path,
				firstPreSHA:  fc.PreSHA,
				firstPreMode: fc.PreMode,
				firstPreBlob: fc.PreBlob,
				lastPostSHA:  fc.PostSHA,
			}
			continue
		}
		if fc.PreSHA != existing.lastPostSHA {
			return fmt.Errorf("%w: %s changed externally between edits", ErrUndoHistoryGap, fc.Path)
		}
		existing.lastPostSHA = fc.PostSHA
	}
	return nil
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
			return nil, nil, err
		}
		plans = append(plans, plan)
		entries = append(entries, UndoFileEntry{
			Path:         plan.relPath,
			RestoredSHA:  plan.restoredSHA,
			RestoredMode: plan.restoredMode,
			ModeFallback: plan.modeFallback,
		})
	}
	return plans, entries, nil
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
	live, err := t.verifyLivePostSHA(ctx, absPath, target.path, target.lastPostSHA)
	if err != nil {
		return undoPlan{}, err
	}
	if target.firstPreSHA == "" {
		return undoPlan{
			relPath:     target.path,
			absPath:     absPath,
			remove:      true,
			liveExisted: live.existed,
			liveData:    live.data,
			livePerm:    live.perm,
		}, nil
	}
	preBytes, wasMasked, err := t.loadVerifiedPreBlob(target)
	if err != nil {
		return undoPlan{}, err
	}
	perm, restoredMode, fallback := resolveRestoredMode(live, wasMasked, target.firstPreMode)
	return undoPlan{
		relPath:      target.path,
		absPath:      absPath,
		data:         preBytes,
		perm:         perm,
		restoredSHA:  target.firstPreSHA,
		restoredMode: restoredMode,
		modeFallback: fallback,
		liveExisted:  live.existed,
		liveData:     live.data,
		livePerm:     live.perm,
	}, nil
}

func resolveRestoredMode(live liveUndoState, wasMasked bool, preMode string) (fs.FileMode, string, bool) {
	if live.existed {
		return live.perm, "", false
	}
	if preMode != "" {
		if value, err := strconv.ParseUint(preMode, 8, 32); err == nil {
			return fs.FileMode(value), preMode, false
		}
	}
	if wasMasked {
		return 0o600, "0600", true
	}
	return 0o644, "0644", true
}

func (t *Thread) verifyLivePostSHA(ctx context.Context, absPath, relPath, wantPostSHA string) (liveUndoState, error) {
	if wantPostSHA == "" {
		_, err := t.runner.Stat(ctx, absPath)
		if errors.Is(err, fs.ErrNotExist) {
			return liveUndoState{perm: 0o644}, nil
		}
		if err != nil {
			return liveUndoState{}, fmt.Errorf("undo-files: stat %s: %w", relPath, err)
		}
		return liveUndoState{}, fmt.Errorf("%w: %s", ErrUndoFileDrift, relPath)
	}
	info, statErr := t.runner.Stat(ctx, absPath)
	if statErr != nil {
		if errors.Is(statErr, fs.ErrNotExist) {
			return liveUndoState{}, fmt.Errorf("%w: %s: %w", ErrUndoFileDrift, relPath, statErr)
		}
		return liveUndoState{}, fmt.Errorf("undo-files: stat %s: %w", relPath, statErr)
	}
	live, err := t.runner.ReadFile(ctx, absPath)
	if err != nil {
		return liveUndoState{}, fmt.Errorf("%w: %s: %w", ErrUndoFileDrift, relPath, err)
	}
	if snapshot.Digest(live) != wantPostSHA {
		return liveUndoState{}, fmt.Errorf("%w: %s", ErrUndoFileDrift, relPath)
	}
	perm := fs.FileMode(0o644)
	if info.Mode.Perm() != 0 {
		perm = info.Mode.Perm()
	}
	return liveUndoState{data: live, existed: true, perm: perm}, nil
}

func (t *Thread) loadVerifiedPreBlob(target undoTarget) ([]byte, bool, error) {
	if target.firstPreBlob == nil {
		return nil, false, fmt.Errorf("%w: %s", ErrUndoMissingPreImage, target.path)
	}
	preBytes, err := t.host.journal.Blob(target.firstPreBlob.Blob)
	if err != nil {
		return nil, false, fmt.Errorf("%w: %s: %w", ErrUndoMissingPreImage, target.path, err)
	}
	if int64(len(preBytes)) != target.firstPreBlob.Bytes || snapshot.Digest(preBytes) != target.firstPreBlob.Blob {
		return nil, false, fmt.Errorf("%w: %s", ErrUndoMissingPreImage, target.path)
	}
	raw, err := t.host.unmaskStrict(string(preBytes))
	if err != nil {
		return nil, false, fmt.Errorf("%w: %s", ErrUndoMissingPreImage, target.path)
	}
	out := []byte(raw)
	if snapshot.Digest(out) != target.firstPreSHA {
		return nil, false, fmt.Errorf("%w: %s", ErrUndoMissingPreImage, target.path)
	}
	return out, !bytes.Equal(preBytes, out), nil
}

func (t *Thread) applyUndoPlans(ctx context.Context, plans []undoPlan) error {
	applied := make([]undoPlan, 0, len(plans))
	for _, plan := range plans {
		if err := t.applySingleUndoPlan(ctx, plan); err != nil {
			cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), undoCleanupTimeout)
			defer cancel()
			failErr := t.reconcileUndoPlan(cleanupCtx, plan)
			rbErr := t.rollbackUndoPlans(cleanupCtx, applied)
			return errors.Join(err, failErr, rbErr)
		}
		t.snapshots.Invalidate(plan.relPath)
		applied = append(applied, plan)
	}
	return nil
}

func (t *Thread) applySingleUndoPlan(ctx context.Context, plan undoPlan) error {
	if plan.remove {
		if err := t.runner.Remove(ctx, plan.absPath); err != nil {
			return fmt.Errorf("undo-files: remove %s: %w", plan.relPath, err)
		}
		return nil
	}
	if err := t.runner.WriteFile(ctx, plan.absPath, plan.data, plan.perm); err != nil {
		return fmt.Errorf("undo-files: write %s: %w", plan.relPath, err)
	}
	return nil
}

func (t *Thread) rollbackUndoPlans(ctx context.Context, applied []undoPlan) error {
	var errs []error
	for _, plan := range slices.Backward(applied) {
		if err := t.reconcileUndoPlan(ctx, plan); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (t *Thread) reconcileUndoPlan(ctx context.Context, plan undoPlan) error {
	t.snapshots.Invalidate(plan.relPath)
	cur, existed, err := t.inspectCurrentFile(ctx, plan.absPath)
	if err != nil {
		return fmt.Errorf("undo-files: inspect %s during rollback: %w", plan.relPath, err)
	}
	if matchesPreUndoState(plan, cur, existed) {
		return nil
	}
	if !matchesInstalledUndoState(plan, cur, existed) {
		return fmt.Errorf("undo-files: preserved concurrent edit at unresolved path %s", plan.relPath)
	}
	return t.restoreLiveState(ctx, plan)
}

func (t *Thread) inspectCurrentFile(ctx context.Context, absPath string) ([]byte, bool, error) {
	_, err := t.runner.Stat(ctx, absPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	data, err := t.runner.ReadFile(ctx, absPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return data, true, nil
}

func matchesPreUndoState(plan undoPlan, cur []byte, existed bool) bool {
	if !plan.liveExisted {
		return !existed
	}
	return existed && bytes.Equal(cur, plan.liveData)
}

func matchesInstalledUndoState(plan undoPlan, cur []byte, existed bool) bool {
	if plan.remove {
		return !existed
	}
	return existed && bytes.Equal(cur, plan.data)
}

func (t *Thread) restoreLiveState(ctx context.Context, plan undoPlan) error {
	if !plan.liveExisted {
		if err := t.runner.Remove(ctx, plan.absPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("undo-files: rollback remove %s: %w", plan.relPath, err)
		}
		return nil
	}
	if err := t.runner.WriteFile(ctx, plan.absPath, plan.liveData, plan.livePerm); err != nil {
		return fmt.Errorf("undo-files: rollback write %s: %w", plan.relPath, err)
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
