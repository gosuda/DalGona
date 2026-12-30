package agent

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"io/fs"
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

const undoCleanupTimeout = 5 * time.Second

var (
	ErrUndoNothing          = errors.New("undo-files: no completed turn with file edits to undo")
	ErrUndoExecRan          = errors.New("undo-files: refused because last turn ran exec")
	ErrUndoFileDrift        = errors.New("undo-files: refused because file drifted externally")
	ErrUndoMissingPreImage  = errors.New("undo-files: refused because pre-image blob is missing or masked")
	ErrUndoUnsafePath       = errors.New("undo-files: refused unsafe target path")
	ErrUndoTurnMismatch     = errors.New("undo-files: preview turn no longer matches latest completed turn")
	ErrUndoHistoryGap       = errors.New("undo-files: refused because turn file edit history has a gap")
	ErrUndoUncertainOutcome = errors.New("undo-files: refused because a file edit outcome is uncertain")
)

const UndoModeUnknown = "unknown"

type UndoFileEntry struct {
	Path         string
	RestoredSHA  string
	DefaultMode  bool
	Mode         string
	RestoredMode string
	ModeFallback bool
}

type UndoFilesResult struct {
	TurnID string
	Files  []UndoFileEntry
}

type undoTarget struct {
	path                  string
	firstPreSHA           string
	firstPreBlob          *event.BlobRef
	firstPreMode          uint32
	firstPreModeKnown     bool
	firstRemovalMode      uint32
	firstRemovalModeKnown bool
	lastPostSHA           string
}

type undoPlan struct {
	relPath     string
	absPath     string
	remove      bool
	data        []byte
	perm        fs.FileMode
	defaultMode bool
	restoredSHA string
	liveExisted bool
	liveData    []byte
	livePerm    fs.FileMode
}

type undoStart struct {
	view  view
	token uint64
	err   error
}

func (t *Thread) idleView(ctx context.Context) (view, error) {
	res, err := t.admitUndo(ctx, false)
	if err != nil {
		return view{}, err
	}
	return res.view, nil
}

func (t *Thread) admitUndo(ctx context.Context, reserve bool) (undoStart, error) {
	if !reserve {
		res, err := ask(ctx, t, func(a *actor) undoStart { return a.beginUndo(false) })
		if err != nil {
			return undoStart{}, err
		}
		return res, res.err
	}
	return t.admitUndoReservation(ctx)
}

func (t *Thread) admitUndoReservation(ctx context.Context) (undoStart, error) {
	reply, err := t.dispatchUndoAdmit(ctx)
	if err != nil {
		return undoStart{}, err
	}
	var res undoStart
	select {
	case res = <-reply:
	case <-t.stopped:
		return undoStart{}, ErrClosed
	}
	return t.settleUndoAdmit(ctx, res)
}

func (t *Thread) dispatchUndoAdmit(ctx context.Context) (<-chan undoStart, error) {
	reply := make(chan undoStart, 1)
	fn := func(a *actor) {
		res := a.beginUndo(true)
		if a.t.onUndoAdmit != nil {
			a.t.onUndoAdmit()
		}
		reply <- res
	}
	select {
	case t.inbox <- fn:
		return reply, nil
	case <-t.quit:
		return nil, ErrClosed
	case <-t.stopped:
		return nil, ErrClosed
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	}
}

func (t *Thread) settleUndoAdmit(ctx context.Context, res undoStart) (undoStart, error) {
	if res.err != nil {
		if ctx.Err() != nil {
			return undoStart{}, context.Cause(ctx)
		}
		return undoStart{}, res.err
	}
	if ctx.Err() != nil {
		t.endUndo(res.token)
		return undoStart{}, context.Cause(ctx)
	}
	return res, nil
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

func (a *actor) beginUndo(reserve bool) undoStart {
	if err := a.requireIdle(); err != nil {
		return undoStart{err: err}
	}
	var token uint64
	if reserve {
		a.undoSeq++
		token = a.undoSeq
		a.undoing = true
		a.undoOwner = token
	}
	return undoStart{view: a.view(), token: token}
}

func (t *Thread) endUndo(token uint64) {
	if token == 0 {
		return
	}
	_, err := ask(context.Background(), t, func(a *actor) struct{} {
		if a.undoOwner == token {
			a.undoOwner = 0
			a.undoing = false
		}
		return struct{}{}
	})
	if err != nil {
		t.host.log.Debug("agent: clear undo reservation after close", "thread", t.id)
	}
}

func (t *Thread) UndoFiles(ctx context.Context, expectedTurnID string, dryRun bool) (UndoFilesResult, error) {
	res, err := t.admitUndo(ctx, !dryRun)
	if err != nil {
		return UndoFilesResult{}, err
	}
	if !dryRun {
		defer t.endUndo(res.token)
	}
	turnID, turnEvents, err := resolveUndoTurn(res.view, strings.TrimSpace(expectedTurnID), dryRun)
	if err != nil {
		return UndoFilesResult{}, err
	}
	targets, err := collectUndoTargets(turnEvents)
	if err != nil {
		return UndoFilesResult{}, err
	}
	plans, entries, err := t.verifyUndoTargets(ctx, res.view, targets)
	if err != nil {
		return UndoFilesResult{}, err
	}
	if dryRun {
		return UndoFilesResult{TurnID: turnID, Files: entries}, nil
	}
	if err = t.applyUndoPlans(ctx, plans); err != nil {
		return UndoFilesResult{}, err
	}
	if rerr := t.recordUndoApplied(ctx, turnID, plans); rerr != nil {
		t.host.log.Warn("agent: record undo provenance", "thread", t.id, "turn", turnID, "error", rerr)
	}
	return UndoFilesResult{TurnID: turnID, Files: entries}, nil
}

func resolveUndoTurn(v view, expected string, dryRun bool) (string, []event.Event, error) {
	if !dryRun && expected == "" {
		return "", nil, fmt.Errorf("%w: expectedTurnId is required", ErrUndoTurnMismatch)
	}
	turnID, turnEvents, ok := lastCompletedTurnEvents(event.ActivePath(v.records))
	if !ok {
		return "", nil, ErrUndoNothing
	}
	if expected != "" && expected != turnID {
		return "", nil, fmt.Errorf("%w: expected %s, latest is %s", ErrUndoTurnMismatch, expected, turnID)
	}
	return turnID, turnEvents, nil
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
	completions := turnCompletionsByID(turnEvents)
	byPath := make(map[string]*undoTarget)
	for _, item := range turnEvents {
		started, ok := item.(event.ToolStarted)
		if !ok {
			continue
		}
		if started.Class == "exec" {
			return nil, ErrUndoExecRan
		}
		if err := foldCallFileChanges(byPath, started, completions); err != nil {
			return nil, err
		}
	}
	targets := sortedUndoTargets(byPath)
	if len(targets) == 0 {
		return nil, ErrUndoNothing
	}
	return targets, nil
}

func turnCompletionsByID(turnEvents []event.Event) map[string]event.ToolCompleted {
	out := make(map[string]event.ToolCompleted)
	for _, item := range turnEvents {
		if done, ok := item.(event.ToolCompleted); ok {
			out[done.CallID] = done
		}
	}
	return out
}

type parsedCommitMeta struct {
	commit     tool.CommitState
	pathStates map[string]string
}

func parseCommitMeta(raw jsontext.Value) (parsedCommitMeta, bool) { //nolint:cyclop,gocognit // streaming JSON member validation is one state machine
	if len(raw) == 0 {
		return parsedCommitMeta{}, false
	}
	decoder := jsontext.NewDecoder(bytes.NewReader(raw))
	if decoder.PeekKind() != jsontext.KindBeginObject {
		return parsedCommitMeta{}, false
	}
	if token, err := decoder.ReadToken(); err != nil || token.Kind() != jsontext.KindBeginObject {
		return parsedCommitMeta{}, false
	}
	var meta parsedCommitMeta
	found := false
	for decoder.PeekKind() != jsontext.KindEndObject {
		member, err := decoder.ReadToken()
		if err != nil {
			return parsedCommitMeta{}, false
		}
		if member.String() != "hashline" {
			if decoder.SkipValue() != nil {
				return parsedCommitMeta{}, false
			}
			continue
		}
		if !decodeHashlineCommitMeta(decoder, &meta) {
			return parsedCommitMeta{}, false
		}
		found = true
	}
	if token, err := decoder.ReadToken(); err != nil || token.Kind() != jsontext.KindEndObject || !found {
		return parsedCommitMeta{}, false
	}
	if _, err := decoder.ReadToken(); !errors.Is(err, io.EOF) {
		return parsedCommitMeta{}, false
	}
	return meta, true
}

func decodeHashlineCommitMeta(decoder *jsontext.Decoder, meta *parsedCommitMeta) bool { //nolint:cyclop,gocognit // streaming JSON member validation is one state machine
	if decoder.PeekKind() != jsontext.KindBeginObject {
		return false
	}
	if token, err := decoder.ReadToken(); err != nil || token.Kind() != jsontext.KindBeginObject {
		return false
	}
	states := make(map[string]string)
	for decoder.PeekKind() != jsontext.KindEndObject {
		member, err := decoder.ReadToken()
		if err != nil {
			return false
		}
		switch member.String() {
		case "commit_state":
			commit, ok := readJSONString(decoder)
			if !ok {
				return false
			}
			meta.commit = tool.CommitState(commit)
		case "path_states":
			if !decodePathStates(decoder, states) {
				return false
			}
		default:
			if decoder.SkipValue() != nil {
				return false
			}
		}
	}
	token, err := decoder.ReadToken()
	if err != nil || token.Kind() != jsontext.KindEndObject {
		return false
	}
	meta.pathStates = states
	return true
}

func decodePathStates(decoder *jsontext.Decoder, states map[string]string) bool {
	if decoder.PeekKind() == jsontext.KindNull {
		_, err := decoder.ReadToken()
		return err == nil
	}
	if decoder.PeekKind() != jsontext.KindBeginArray {
		return false
	}
	if token, err := decoder.ReadToken(); err != nil || token.Kind() != jsontext.KindBeginArray {
		return false
	}
	for decoder.PeekKind() != jsontext.KindEndArray {
		path, state, ok := decodePathState(decoder)
		if !ok {
			return false
		}
		states[path] = state
	}
	token, err := decoder.ReadToken()
	return err == nil && token.Kind() == jsontext.KindEndArray
}

func decodePathState(decoder *jsontext.Decoder) (string, string, bool) { //nolint:cyclop,gocognit // streaming JSON object validation is one state machine
	if decoder.PeekKind() != jsontext.KindBeginObject {
		return "", "", false
	}
	if token, err := decoder.ReadToken(); err != nil || token.Kind() != jsontext.KindBeginObject {
		return "", "", false
	}
	var path, state string
	for decoder.PeekKind() != jsontext.KindEndObject {
		member, err := decoder.ReadToken()
		if err != nil {
			return "", "", false
		}
		switch member.String() {
		case "path":
			value, ok := readJSONString(decoder)
			if !ok {
				return "", "", false
			}
			path = value
		case "state":
			value, ok := readJSONString(decoder)
			if !ok {
				return "", "", false
			}
			state = value
		default:
			if decoder.SkipValue() != nil {
				return "", "", false
			}
		}
	}
	token, err := decoder.ReadToken()
	if err != nil || token.Kind() != jsontext.KindEndObject {
		return "", "", false
	}
	return path, state, true
}

func readJSONString(decoder *jsontext.Decoder) (string, bool) {
	token, err := decoder.ReadToken()
	if err != nil || token.Kind() != jsontext.KindString {
		return "", false
	}
	return token.String(), true
}

func foldCallFileChanges(byPath map[string]*undoTarget, started event.ToolStarted, completions map[string]event.ToolCompleted) error {
	done, hasDone := completions[started.CallID]
	if !hasDone {
		if len(started.Files) > 0 || started.Class == "edit" {
			return fmt.Errorf("%w: %s has no completion", ErrUndoUncertainOutcome, started.CallID)
		}
		return nil
	}
	if len(started.Files) == 0 {
		return verifyEmptyEditCall(started, done)
	}
	if done.OK {
		return applyChainChanges(byPath, started.Files)
	}
	return foldFailedEditCall(byPath, started, done)
}

func verifyEmptyEditCall(started event.ToolStarted, done event.ToolCompleted) error {
	if done.OK || started.Class != "edit" {
		return nil
	}
	meta, ok := parseCommitMeta(done.Meta)
	if ok && meta.commit == tool.CommitNone {
		return nil
	}
	return fmt.Errorf("%w: %s failed without verified no-op outcome", ErrUndoUncertainOutcome, started.CallID)
}

func foldFailedEditCall(byPath map[string]*undoTarget, started event.ToolStarted, done event.ToolCompleted) error { //nolint:cyclop // commit outcomes and chain validation are one ordered decision tree
	meta, ok := parseCommitMeta(done.Meta)
	if !ok {
		return fmt.Errorf("%w: %s failed without commit metadata", ErrUndoUncertainOutcome, started.CallID)
	}
	switch meta.commit {
	case tool.CommitNone:
		if !verifyOptionalPathStates(started.Files, meta.pathStates, tool.PathBefore) {
			return fmt.Errorf("%w: %s reported conflicting path state", ErrUndoUncertainOutcome, started.CallID)
		}
		return verifyChainPredecessors(byPath, started.Files)
	case tool.CommitRestored:
		if !verifyRequiredPathStates(started.Files, meta.pathStates, tool.PathBefore) {
			return fmt.Errorf("%w: %s rollback lacked verified before states", ErrUndoUncertainOutcome, started.CallID)
		}
		return verifyChainPredecessors(byPath, started.Files)
	case tool.CommitComplete:
		if !verifyRequiredPathStates(started.Files, meta.pathStates, tool.PathAfter) {
			return fmt.Errorf("%w: %s completion lacked verified after states", ErrUndoUncertainOutcome, started.CallID)
		}
		return applyChainChanges(byPath, started.Files)
	case tool.CommitPartial, tool.CommitUnknown:
		return fmt.Errorf("%w: %s commit state %q", ErrUndoUncertainOutcome, started.CallID, meta.commit)
	default:
		return fmt.Errorf("%w: %s commit state %q", ErrUndoUncertainOutcome, started.CallID, meta.commit)
	}
}

func verifyOptionalPathStates(files []event.FileChange, states map[string]string, want string) bool {
	if len(states) == 0 {
		return true
	}
	for _, fc := range files {
		if st, ok := states[fc.Path]; ok && st != want {
			return false
		}
	}
	return true
}

func verifyRequiredPathStates(files []event.FileChange, states map[string]string, want string) bool {
	for _, fc := range files {
		if states[fc.Path] != want {
			return false
		}
	}
	return true
}

func verifyChainPredecessors(byPath map[string]*undoTarget, files []event.FileChange) error {
	for _, fc := range files {
		if existing, ok := byPath[fc.Path]; ok && existing.lastPostSHA != fc.PreSHA {
			return fmt.Errorf("%w: %s", ErrUndoHistoryGap, fc.Path)
		}
	}
	return nil
}

func applyChainChanges(byPath map[string]*undoTarget, files []event.FileChange) error {
	for _, fc := range files {
		existing, ok := byPath[fc.Path]
		if !ok {
			existing = &undoTarget{
				path:              fc.Path,
				firstPreSHA:       fc.PreSHA,
				firstPreBlob:      fc.PreBlob,
				firstPreMode:      fc.PreMode,
				firstPreModeKnown: fc.PreModeKnown,
			}
			byPath[fc.Path] = existing
		} else if existing.lastPostSHA != fc.PreSHA {
			return fmt.Errorf("%w: %s", ErrUndoHistoryGap, fc.Path)
		}
		if fc.PostSHA == "" && !existing.firstRemovalModeKnown && fc.PreModeKnown {
			existing.firstRemovalMode = fc.PreMode
			existing.firstRemovalModeKnown = true
		}
		existing.lastPostSHA = fc.PostSHA
	}
	return nil
}

func sortedUndoTargets(byPath map[string]*undoTarget) []undoTarget {
	paths := make([]string, 0, len(byPath))
	for path := range byPath {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	out := make([]undoTarget, 0, len(paths))
	for _, path := range paths {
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
		roots, unmaskErr := t.host.unmaskSandboxRoots(v.state.SandboxRoots)
		if unmaskErr != nil {
			return fmt.Errorf("%w: restoring writable roots: %w", ErrUndoUnsafePath, unmaskErr)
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
		plan, skip, err := t.verifySingleUndoTarget(ctx, target)
		if err != nil {
			return nil, nil, err
		}
		if skip {
			continue
		}
		plans = append(plans, plan)
		entries = append(entries, plan.entry())
	}
	if len(entries) == 0 {
		return nil, nil, ErrUndoNothing
	}
	return plans, entries, nil
}

type liveUndoState struct {
	data    []byte
	existed bool
	perm    fs.FileMode
}

func (p undoPlan) entry() UndoFileEntry {
	entry := UndoFileEntry{Path: p.relPath, RestoredSHA: p.restoredSHA, DefaultMode: p.defaultMode}
	if p.remove {
		return entry
	}
	if p.defaultMode {
		entry.Mode = UndoModeUnknown
		entry.ModeFallback = true
		return entry
	}
	entry.RestoredMode = fmt.Sprintf("%04o", fsutil.UnixMode(p.perm))
	entry.Mode = entry.RestoredMode
	if p.liveExisted && p.livePerm != p.perm {
		entry.Mode = fmt.Sprintf("%04o -> %s", fsutil.UnixMode(p.livePerm), entry.RestoredMode)
	}
	return entry
}

func (t *Thread) verifySingleUndoTarget(ctx context.Context, target undoTarget) (undoPlan, bool, error) {
	absPath, err := resolveUndoPath(t.created.Cwd, target.path)
	if err != nil {
		return undoPlan{}, false, err
	}
	live, err := t.verifyLivePostSHA(ctx, absPath, target.path, target.lastPostSHA)
	if err != nil {
		return undoPlan{}, false, err
	}
	var preBytes []byte
	if target.firstPreSHA != "" {
		preBytes, err = t.loadVerifiedPreBlob(target)
		if err != nil {
			return undoPlan{}, false, err
		}
	}
	if isVerifiedUndoNoop(target, live) {
		return undoPlan{}, true, nil
	}
	if target.firstPreSHA == "" {
		return undoPlan{
			relPath:     target.path,
			absPath:     absPath,
			remove:      true,
			liveExisted: live.existed,
			liveData:    live.data,
			livePerm:    live.perm,
		}, false, nil
	}
	perm, defaultMode := restoredUndoMode(target, live)
	return undoPlan{
		relPath:     target.path,
		absPath:     absPath,
		data:        preBytes,
		perm:        perm,
		defaultMode: defaultMode,
		restoredSHA: target.firstPreSHA,
		liveExisted: live.existed,
		liveData:    live.data,
		livePerm:    live.perm,
	}, false, nil
}

func isVerifiedUndoNoop(target undoTarget, live liveUndoState) bool {
	if target.firstPreSHA != target.lastPostSHA {
		return false
	}
	if target.firstPreSHA == "" {
		return !live.existed
	}
	if target.firstPreModeKnown && live.perm != fsutil.FromUnixMode(target.firstPreMode) {
		return false
	}
	return true
}

func restoredUndoMode(target undoTarget, live liveUndoState) (fs.FileMode, bool) {
	if live.existed {
		return live.perm, false
	}
	if target.firstRemovalModeKnown {
		return fsutil.FromUnixMode(target.firstRemovalMode), false
	}
	if target.firstPreModeKnown {
		return fsutil.FromUnixMode(target.firstPreMode), false
	}
	return 0o644, true
}

func (t *Thread) verifyLivePostSHA(ctx context.Context, absPath, relPath, wantPostSHA string) (liveUndoState, error) { //nolint:cyclop // live file state classification is one ordered decision tree
	if wantPostSHA == "" {
		_, statErr := t.runner.Stat(ctx, absPath)
		if errors.Is(statErr, fs.ErrNotExist) {
			return liveUndoState{perm: 0o644}, nil
		}
		if statErr != nil {
			return liveUndoState{}, fmt.Errorf("undo-files: stat %s: %w", relPath, statErr)
		}
		return liveUndoState{}, fmt.Errorf("%w: %s", ErrUndoFileDrift, relPath)
	}
	info, statErr := t.runner.Stat(ctx, absPath)
	if errors.Is(statErr, fs.ErrNotExist) {
		return liveUndoState{}, fmt.Errorf("%w: %s: %w", ErrUndoFileDrift, relPath, statErr)
	}
	if statErr != nil {
		return liveUndoState{}, fmt.Errorf("undo-files: stat %s: %w", relPath, statErr)
	}
	if !info.Mode.IsRegular() {
		return liveUndoState{}, fmt.Errorf("%w: %s is not a regular file", ErrUndoFileDrift, relPath)
	}
	live, readErr := t.runner.ReadFile(ctx, absPath)
	if errors.Is(readErr, fs.ErrNotExist) {
		return liveUndoState{}, fmt.Errorf("%w: %s: %w", ErrUndoFileDrift, relPath, readErr)
	}
	if readErr != nil {
		return liveUndoState{}, fmt.Errorf("undo-files: read %s: %w", relPath, readErr)
	}
	if snapshot.Digest(live) != wantPostSHA {
		return liveUndoState{}, fmt.Errorf("%w: %s", ErrUndoFileDrift, relPath)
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
	if int64(len(preBytes)) != target.firstPreBlob.Bytes || snapshot.Digest(preBytes) != target.firstPreSHA {
		return nil, fmt.Errorf("%w: %s", ErrUndoMissingPreImage, target.path)
	}
	return preBytes, nil
}

func (t *Thread) applyUndoPlans(ctx context.Context, plans []undoPlan) error {
	applied := make([]undoPlan, 0, len(plans))
	for _, plan := range plans {
		if err := t.applySingleUndoPlan(ctx, plan); err != nil {
			recErr := t.reconcileFailedUndo(ctx, plan, applied)
			return errors.Join(err, recErr)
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

type observedDiskFile struct {
	present bool
	absent  bool
	data    []byte
	perm    fs.FileMode
	err     error
}

func (t *Thread) observeUndoDiskFile(ctx context.Context, path string) observedDiskFile {
	info, statErr := t.runner.Stat(ctx, path)
	if errors.Is(statErr, fs.ErrNotExist) {
		return observedDiskFile{absent: true}
	}
	if statErr != nil {
		return observedDiskFile{err: statErr}
	}
	if !info.Mode.IsRegular() {
		return observedDiskFile{err: errors.New("not a regular file")}
	}
	data, readErr := t.runner.ReadFile(ctx, path)
	if errors.Is(readErr, fs.ErrNotExist) {
		return observedDiskFile{absent: true}
	}
	if readErr != nil {
		return observedDiskFile{err: readErr}
	}
	return observedDiskFile{present: true, data: data, perm: info.Mode & fsutil.ModeBits}
}

func (t *Thread) reconcileFailedUndo(ctx context.Context, failed undoPlan, applied []undoPlan) error {
	cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), undoCleanupTimeout)
	defer cancel()
	var errs []error
	if err := t.reconcileOneUndoPlan(cleanCtx, failed); err != nil {
		errs = append(errs, err)
	}
	for _, prev := range slices.Backward(applied) {
		if err := t.reconcileOneUndoPlan(cleanCtx, prev); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (t *Thread) reconcileOneUndoPlan(ctx context.Context, plan undoPlan) error {
	t.snapshots.Invalidate(plan.relPath)
	obs := t.observeUndoDiskFile(ctx, plan.absPath)
	if obs.err != nil {
		return fmt.Errorf("undo-files: unresolved path %s: %w", plan.relPath, obs.err)
	}
	if matchesPreUndoState(obs, plan) {
		return nil
	}
	if matchesUndoInstalledState(obs, plan) {
		return t.compensateUndoPlan(ctx, plan)
	}
	return fmt.Errorf("undo-files: unresolved path %s: concurrent modification preserved", plan.relPath)
}

func matchesPreUndoState(obs observedDiskFile, plan undoPlan) bool {
	if !plan.liveExisted {
		return obs.absent
	}
	return obs.present && snapshot.Digest(obs.data) == snapshot.Digest(plan.liveData) && obs.perm == plan.livePerm
}

func matchesUndoInstalledState(obs observedDiskFile, plan undoPlan) bool {
	if plan.remove {
		return obs.absent
	}
	return obs.present && snapshot.Digest(obs.data) == snapshot.Digest(plan.data) && obs.perm == plan.perm
}

func (t *Thread) compensateUndoPlan(ctx context.Context, plan undoPlan) error {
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
