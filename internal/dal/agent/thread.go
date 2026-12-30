package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/agent/prompt"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/journal"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
	asktool "github.com/gosuda/dalgona/internal/dal/tool/ask"
	"github.com/gosuda/dalgona/internal/dal/tool/patch"
	"github.com/gosuda/dalgona/internal/dal/tool/snapshot"
	model "github.com/gosuda/dalgona/llm"
)

const subscriberBuffer = 4096

var errInterrupted = errors.New("the turn was interrupted")

type loadedSession struct {
	created event.SessionCreated
	records []event.Seqd
	sizes   []int
	hashes  []string
	state   event.State
	damage  error
}

type Thread struct {
	host              *Host
	id                string
	created           event.SessionCreated
	fixedTools        []tool.Tool
	toolsStateMu      sync.Mutex
	closers           []io.Closer
	sandboxStateMu    sync.Mutex
	gateStateMu       sync.Mutex
	gateCommand       string
	sandboxPending    *sandboxAsk
	outerSandboxNoted bool
	privateDecisions  sync.Map
	toolset           *toolset
	ext               Extension
	system            string
	runner            runner.Runner
	snapshots         *snapshot.Store
	restoredRefs      map[string]struct{}
	openGeneration    uint64
	release           func() error

	inbox           chan func(*actor)
	closing         chan struct{}
	closingOnce     sync.Once
	quit            chan struct{}
	stopped         chan struct{}
	closed          chan struct{}
	beginCloseOnce  sync.Once
	closeOnce       sync.Once
	closeErr        error
	workers         sync.WaitGroup
	effortSlot      chan struct{}
	mailMu          sync.Mutex
	output          outputRelay
	shellNotice     atomic.Pointer[shellNotice]
	shellNoticeSeen atomic.Uint64
	onUndoAdmit     func()
	skipped         *skippedCompaction
	images          verifiedImages
}

type shellNotice struct {
	generation uint64
	text       string
}

type actor struct {
	t                  *Thread
	records            []event.Seqd
	sizes              []int
	hashes             []string
	state              event.State
	damage             error
	subs               map[chan Update]struct{}
	seededSubs         map[chan Update]*atomic.Bool
	activeDeltas       activeDeltas
	busy               bool
	undoing            bool
	undoOwner          uint64
	undoSeq            uint64
	closing            bool
	cancel             context.CancelCauseFunc
	approvals          map[string]*pendingApproval
	questions          map[string]*pendingQuestion
	requestSeq         uint64
	autoContinue       bool
	hook               BoundaryHook
	interruptOperation string
	decidedTurn        string
	unsettled          *unsettledTurn
	warnedTurn         string
}

func (h *Host) load(id string) (loadedSession, error) {
	var out loadedSession
	var acc event.State
	err := h.journal.ReplayRecords(id, func(seq uint64, hash string, raw []byte) error {
		decoded, err := event.Decode(raw)
		if err != nil {
			return &journal.DamageError{Session: id, Seq: seq}
		}
		status := acc.Status
		if err := acc.Apply(seq, decoded); err != nil {
			acc.Status = status
			return &journal.DamageError{Session: id, Seq: seq}
		}
		if created, ok := decoded.(event.SessionCreated); ok && seq == 1 {
			out.created = created
		}
		out.records = append(out.records, event.Seqd{Seq: seq, Event: decoded})
		out.sizes = append(out.sizes, len(raw))
		out.hashes = append(out.hashes, hash)
		return nil
	})
	if _, damaged := errors.AsType[*journal.DamageError](err); damaged {
		out.damage = err
		err = nil
	}
	out.state = acc
	if err != nil {
		return out, fmt.Errorf("agent: replay %s: %w", id, err)
	}
	if out.created.ID == "" {
		return out, fmt.Errorf("agent: session %s has no session.created", id)
	}
	return out, nil
}

func (h *Host) openThread(ctx context.Context, loaded loadedSession, overrides Overrides) (*Thread, error) {
	if !h.beginOpen() {
		return nil, hostClosedError()
	}
	defer h.endOpen()
	openCtx, stop := h.withClosing(ctx)
	defer stop()
	return h.openThreadLocked(openCtx, loaded, overrides)
}

func (h *Host) openThreadLocked(ctx context.Context, loaded loadedSession, overrides Overrides) (*Thread, error) {
	release, err := sessionRelease(h, loaded.created.ID)
	if err != nil {
		return nil, err
	}
	return h.openLocked(ctx, loaded, overrides, release)
}

func (h *Host) openLocked(ctx context.Context, loaded loadedSession, overrides Overrides, release func() error) (*Thread, error) {
	gateCmd := ""
	if !loaded.created.ReadOnly {
		gateCmd = strings.TrimSpace(h.cfg.GateCommand)
	}
	t := &Thread{
		host: h, id: loaded.created.ID, created: loaded.created, snapshots: snapshot.New(), openGeneration: uint64(len(loaded.records)),
		inbox: make(chan func(*actor)), closing: make(chan struct{}), quit: make(chan struct{}), stopped: make(chan struct{}), closed: make(chan struct{}),
		ext: baseExtension{}, release: release,
		gateCommand: gateCmd,
		effortSlot:  make(chan struct{}, 1),
		output:      outputRelay{ch: make(chan Update, outputBuffer)},
	}
	if err := t.prepare(ctx, loaded, overrides); err != nil {
		return nil, errors.Join(cancellationCause(ctx, err), t.release())
	}
	h.hostStateMu.Lock()
	if h.closed {
		h.hostStateMu.Unlock()
		return nil, errors.Join(hostClosedError(), t.runner.Close(), t.release())
	}
	if existing, ok := h.threads[t.id]; ok {
		h.hostStateMu.Unlock()
		cleanup := errors.Join(t.runner.Close(), t.release())
		if !existing.isClosing() {
			return existing, cleanup
		}
		return nil, errors.Join(ErrClosed, cleanup)
	}
	h.threads[t.id] = t
	h.hostStateMu.Unlock()
	a := &actor{
		t: t, records: loaded.records, sizes: loaded.sizes, hashes: loaded.hashes, state: loaded.state, damage: loaded.damage,
		subs: make(map[chan Update]struct{}), approvals: make(map[string]*pendingApproval), questions: make(map[string]*pendingQuestion), autoContinue: !endedByInterrupt(loaded.records),
	}
	err := a.resumeOpenTurn(ctx)
	go a.loop()
	if err != nil {
		return nil, errors.Join(cancellationCause(ctx, err), t.Close())
	}
	if generation, notice := h.retainedShellNotice(); notice != "" {
		t.offerShellNotice(generation, notice)
	}
	return t, nil
}

func sessionRelease(h *Host, id string) (func() error, error) {
	if h.cfg.Product != config.ProductDal {
		return func() error { return nil }, nil
	}
	release, err := h.journal.LockSession(id)
	if err != nil {
		return nil, fmt.Errorf("%w", err)
	}
	return release, nil
}

func endedByInterrupt(records []event.Seqd) bool {
	for _, item := range slices.Backward(records) {
		switch value := item.Event.(type) {
		case event.UserMessage:
			return false
		case event.TurnCompleted:
			return value.Status == statusInterrupted
		}
	}
	return false
}

func (t *Thread) prepare(ctx context.Context, loaded loadedSession, overrides Overrides) error {
	t.fixedTools = overrides.Tools
	if t.fixedTools == nil && t.host.cfg.Extension != nil {
		t.ext = t.host.cfg.Extension(t)
	}
	system, err := t.systemPrompt(overrides.System)
	if err != nil {
		return err
	}
	t.system = system
	run, err := t.host.cfg.Runner(ctx, t.id, t.created.Runner)
	if err != nil {
		return fmt.Errorf("agent: runner %s: %w", t.created.Runner, err)
	}
	t.runner = run
	if err := t.restoreSnapshots(loaded.state); err != nil {
		return err
	}
	return nil
}

var ErrIncompleteTools = errors.New("incomplete tool discovery")

type toolset struct {
	model      string
	generation uint64
	toolMode   config.ToolMode
	editStyle  string
	byName     map[string]tool.Tool
	specs      []model.Tool
	names      []string
	duplicate  string
	allowed    []string
	incomplete bool
}

func (s *toolset) lookup(name string) (tool.Tool, bool) {
	if s == nil {
		return nil, false
	}
	if s.allowed != nil {
		if _, allowed := slices.BinarySearch(s.allowed, name); !allowed {
			return nil, false
		}
	}
	item, ok := s.byName[name]
	return item, ok
}

func (t *Thread) Settings() (Settings, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	v, err := t.view(ctx)
	if err != nil {
		return Settings{}, err
	}
	return t.SettingsAt(ctx, v.records)
}

func (t *Thread) SettingsAt(ctx context.Context, records []event.Seqd) (Settings, error) {
	providers, err := t.host.authenticatedProviders(ctx)
	if err != nil {
		return Settings{}, err
	}
	return effectiveSettings(t.created, records, t.host.Config(), providers), nil
}

func (t *Thread) currentTools() *toolset {
	t.toolsStateMu.Lock()
	defer t.toolsStateMu.Unlock()
	return t.toolset
}

func (t *Thread) toolNames() []string {
	set := t.currentTools()
	if set == nil {
		return nil
	}
	return set.names
}

func (t *Thread) ensureTools(ctx context.Context) error {
	if current := t.currentTools(); current != nil && !current.incomplete && current.generation == t.toolsGeneration() {
		return nil
	}
	v, err := t.view(ctx)
	if err != nil {
		return err
	}
	settings, err := t.SettingsAt(ctx, v.records)
	if err != nil {
		return err
	}
	_, err = t.toolsFor(ctx, settings.Model)
	return err
}

func (t *Thread) toolsFor(ctx context.Context, modelID string) (*toolset, error) {
	previous := t.currentTools()
	if previous != nil && !previous.incomplete {
		previous = nil
	}
	return t.loadToolset(ctx, modelID, t.host.Config().EditStyle.EditStyle(modelID), previous)
}

func (t *Thread) toolsForStyle(ctx context.Context, modelID, style string) (*toolset, error) {
	return t.loadToolset(ctx, modelID, style, nil)
}

func (t *Thread) toolStyle(style string) string {
	if t.created.Profile != "" || t.fixedTools != nil {
		return t.created.Profile
	}
	return style
}

func (t *Thread) loadToolset(ctx context.Context, modelID, style string, stale *toolset) (*toolset, error) {
	style = t.toolStyle(style)
	for {
		current := t.currentTools()
		generation := t.toolsGeneration()
		if current != stale && t.reuses(current, modelID, style, generation) {
			return current, nil
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		built, err := t.buildToolset(ctx, modelID, style, generation)
		if err != nil {
			if t.toolsGeneration() != generation {
				continue
			}
			return nil, err
		}
		if published := t.publishToolset(built); published != nil {
			return published, nil
		}
	}
}

func (t *Thread) buildToolset(ctx context.Context, modelID, style string, generation uint64) (*toolset, error) {
	tools, incomplete, err := t.buildTools(ctx, modelID, style)
	if err != nil {
		return nil, err
	}
	built := t.newToolset(modelID, tools)
	built.incomplete = incomplete
	built.generation = generation
	built.editStyle = style
	if built.duplicate != "" {
		return nil, fmt.Errorf("agent: duplicate tool name %q", built.duplicate)
	}
	if t.delegated() {
		built.allowed, err = t.ceiling()
		if err != nil {
			return nil, err
		}
	}
	return built, nil
}

func (t *Thread) publishToolset(built *toolset) *toolset {
	t.toolsStateMu.Lock()
	defer t.toolsStateMu.Unlock()
	if generation := t.toolsGeneration(); generation != built.generation {
		return nil
	}
	if t.reuses(t.toolset, built.model, built.editStyle, built.generation) && !t.toolset.incomplete {
		return t.toolset
	}
	t.toolset = built
	t.trackClosers(built)
	return built
}

func (t *Thread) trackClosers(set *toolset) {
	for _, item := range set.byName {
		closer, ok := item.(io.Closer)
		if ok && !slices.Contains(t.closers, closer) {
			t.closers = append(t.closers, closer)
		}
	}
}

func (t *Thread) reuses(set *toolset, modelID, style string, generation uint64) bool {
	return set != nil && set.editStyle == style && set.generation == generation && set.toolMode == t.host.Config().ToolMode && (t.fixedTools != nil || set.model == modelID)
}

func (t *Thread) toolsGeneration() uint64 {
	if t.fixedTools != nil || t.host.cfg.ToolsGeneration == nil {
		return 0
	}
	return t.host.cfg.ToolsGeneration()
}

func (t *Thread) buildTools(ctx context.Context, modelID, style string) ([]tool.Tool, bool, error) {
	if t.fixedTools != nil {
		tools, err := t.confine(withProfile(t.fixedTools, style))
		return tools, false, err
	}
	built, err := t.host.cfg.Tools(ContextWithThread(ctx, t), modelID, t.created.Cwd)
	incomplete := errors.Is(err, ErrIncompleteTools)
	if err != nil && !incomplete {
		return nil, false, fmt.Errorf("agent: build tools: %w", err)
	}
	tools, err := t.confine(t.ext.Tools(t.withThreadTools(withProfile(built, style))))
	return tools, incomplete, err
}

func withProfile(tools []tool.Tool, style string) []tool.Tool {
	if style == "" {
		return tools
	}
	var out []tool.Tool
	for i, item := range tools {
		if name := item.Spec().Name; name != "patch" && name != "apply_patch" {
			continue
		}
		if out == nil {
			out = slices.Clone(tools)
		}
		if ed, ok := item.(patch.Editor); ok {
			out[i] = ed.WithStyle(style)
		} else {
			out[i] = patch.New(style)
		}
	}
	if out == nil {
		return tools
	}
	return out
}

func (t *Thread) newToolset(modelID string, tools []tool.Tool) *toolset {
	out := &toolset{model: modelID, toolMode: t.host.Config().ToolMode, byName: make(map[string]tool.Tool, len(tools))}
	specs := make([]tool.Spec, len(tools))
	for i, item := range tools {
		specs[i] = item.Spec()
		if _, dup := out.byName[specs[i].Name]; dup && out.duplicate == "" {
			out.duplicate = specs[i].Name
		}
		out.byName[specs[i].Name] = item
	}
	visible := t.ext.Visible(specs)
	out.specs = make([]model.Tool, len(visible))
	out.names = make([]string, len(visible))
	for i, spec := range visible {
		out.names[i] = spec.Name
		out.specs[i] = model.Tool{Name: spec.Name, Description: spec.Description, Schema: spec.Schema, Freeform: spec.Freeform}
	}
	return out
}

func (t *Thread) systemPrompt(override string) (string, error) {
	if override != "" {
		return override, nil
	}
	instructions, err := t.host.loadText("", t.created.InstructionsBlob)
	if err != nil {
		return "", err
	}
	in := prompt.Input{
		ToolNotes: t.host.cfg.ToolNotes, Instructions: instructions, CWD: t.created.Cwd,
		OS: runtime.GOOS, Shell: shellName(),
	}
	if t.created.UntrustedWorkspace {
		if in.Skills, err = prompt.LoadSkills(t.host.Config().Home, ""); err != nil {
			return "", fmt.Errorf("agent: skills for home: %w", err)
		}
	} else {
		if in.Skills, err = t.host.Skills(t.created.Cwd); err != nil {
			return "", fmt.Errorf("agent: skills for %s: %w", t.created.Cwd, err)
		}
	}
	return prompt.Assemble(in), nil
}

func shellName() string {
	if runtime.GOOS == "windows" {
		return "cmd"
	}
	return cmp.Or(os.Getenv("SHELL"), "sh")
}

func (t *Thread) restoreSnapshots(state event.State) error {
	snapshots := make([]event.Snapshot, 0, len(state.Snapshots))
	for _, item := range state.Snapshots {
		snapshots = append(snapshots, item)
	}
	slices.SortFunc(snapshots, func(a, b event.Snapshot) int {
		return cmp.Or(cmp.Compare(a.Epoch, b.Epoch), cmp.Compare(a.Revision, b.Revision), cmp.Compare(a.Ref, b.Ref))
	})
	restored := make(map[string]struct{}, len(snapshots))
	for _, item := range snapshots {
		masked, err := t.host.journal.Blob(item.Blob)
		if err != nil {
			t.host.log.Warn("agent: restore read snapshot", "thread", t.id, "ref", item.Ref, "error", err)
			continue
		}
		if digest := snapshot.Digest(masked); digest != item.Blob {
			t.host.log.Warn("agent: restore read snapshot", "thread", t.id, "ref", item.Ref, "error", "blob digest mismatch")
			continue
		}
		raw, err := t.host.unmaskStrict(string(masked))
		if err != nil {
			return fmt.Errorf("agent: restore snapshot %s: %w", item.Ref, err)
		}
		if err := t.snapshots.Restore(snapshotMetaWithDigest(item, snapshot.Digest([]byte(raw))), []byte(raw)); err != nil {
			t.host.log.Warn("agent: restore read snapshot", "thread", t.id, "ref", item.Ref, "error", err)
			continue
		}
		restored[item.Ref] = struct{}{}
	}
	t.restoredRefs = restored
	return nil
}

func snapshotMetaWithDigest(item event.Snapshot, digest string) []byte {
	shown := make([]snapshot.Range, len(item.Shown))
	for i, line := range item.Shown {
		shown[i] = snapshot.Range{Start: line.Start, End: line.End}
	}
	entry := snapshot.Entry{Ref: item.Ref, Path: item.Path, Blob: digest, Shown: shown, Revision: item.Revision, Epoch: item.Epoch}
	return entry.Meta()
}

func (t *Thread) ID() string { return t.id }

func (t *Thread) TopLevel() bool { return t.created.Parent == "" && t.created.Advisor == "" }

func (t *Thread) delegated() bool { return t.created.Parent != "" && t.created.Advisor == "" }

func (a *actor) loop() {
	defer close(a.t.stopped)
	defer a.t.privateDecisions.Clear()
	for {
		select {
		case fn := <-a.t.inbox:
			a.drainOutput()
			if a.panicked(fn) {
				a.beginClose()
				go func() { _ = a.t.Close() }()
				return
			}
		case update := <-a.t.output.ch:
			a.publishOutput(update)
		case <-a.t.quit:
			a.beginClose()
			return
		}
	}
}

func (a *actor) beginClose() {
	a.closing = true
	a.autoContinue = false
	a.activeDeltas.clear()
	if a.cancel != nil {
		a.cancel(ErrClosed)
	}
	a.cancelQuestions()
	a.closeSubscribers()
	a.t.closeClosing()
}

func (a *actor) cancelQuestions() {
	for _, requestID := range slices.Sorted(maps.Keys(a.questions)) {
		a.resolveQuestion(requestID, asktool.Reply{Outcome: asktool.OutcomeInterrupted})
	}
}

func (a *actor) closeSubscribers() {
	for ch := range a.subs {
		close(ch)
	}
	a.subs = nil
	a.seededSubs = nil
}

func (t *Thread) isClosing() bool {
	select {
	case <-t.closing:
		return true
	default:
		return false
	}
}

func (t *Thread) closeClosing() {
	t.closingOnce.Do(func() { close(t.closing) })
}

func (t *Thread) beginClose() {
	t.beginCloseOnce.Do(func() {
		_, _ = ask(context.Background(), t, func(a *actor) struct{} {
			a.writeUnsettled()
			if a.cancel != nil {
				a.decideEnd(a.state.TurnID, outcome{status: statusInterrupted})
			}
			a.beginClose()
			return struct{}{}
		})
		t.closeClosing()
	})
}

func (t *Thread) do(fn func(*actor)) error {
	select {
	case t.inbox <- fn:
		return nil
	case <-t.quit:
		return ErrClosed
	case <-t.stopped:
		return ErrClosed
	}
}

func ask[T any](ctx context.Context, t *Thread, fn func(*actor) T) (T, error) {
	reply := make(chan T, 1)
	return exchange(ctx, t, reply, func(a *actor) { reply <- fn(a) })
}

func exchange[T any](ctx context.Context, t *Thread, reply <-chan T, request func(*actor)) (T, error) {
	var zero T
	if err := t.do(request); err != nil {
		return zero, err
	}
	select {
	case value := <-reply:
		return value, nil
	case <-t.stopped:
		return zero, ErrClosed
	case <-ctx.Done():
		return zero, context.Cause(ctx)
	}
}

func askErr(ctx context.Context, t *Thread, fn func(*actor) error) error {
	result, transport := ask(ctx, t, fn)
	return errors.Join(transport, result)
}

func (t *Thread) Close() error {
	t.closeOnce.Do(func() {
		t.beginClose()
		t.workers.Wait()
		close(t.quit)
		<-t.stopped
		t.closeErr = errors.Join(t.closeTools(), t.runner.Close(), t.release())
		t.host.forget(t.id)
		close(t.closed)
	})
	return t.closeErr
}

func (t *Thread) closeTools() error {
	t.toolsStateMu.Lock()
	closers := slices.Clone(t.closers)
	t.closers = nil
	t.toolsStateMu.Unlock()
	for _, item := range t.fixedTools {
		closer, ok := item.(io.Closer)
		if ok && !slices.Contains(closers, closer) {
			closers = append(closers, closer)
		}
	}
	var errs []error
	for _, closer := range closers {
		errs = append(errs, closer.Close())
	}
	return errors.Join(errs...)
}

type appendResult struct {
	head uint64
	err  error
}

type appendRecordsResult struct {
	head   uint64
	hashes []string
	err    error
}

func (t *Thread) appendEvents(ctx context.Context, events ...event.Event) (uint64, error) {
	head, _, err := t.appendEventsWithHashes(ctx, events...)
	return head, err
}

func (t *Thread) appendEventsWithHashes(ctx context.Context, events ...event.Event) (uint64, []string, error) {
	result, err := ask(ctx, t, func(a *actor) appendRecordsResult {
		head, hashes, aerr := a.appendWithHashes(ctx, events...)
		return appendRecordsResult{head: head, hashes: hashes, err: aerr}
	})
	return result.head, result.hashes, errors.Join(err, result.err)
}

func (a *actor) head() uint64 { return uint64(len(a.records)) }

func (a *actor) append(ctx context.Context, events ...event.Event) (uint64, error) {
	head, _, err := a.appendWithHashes(ctx, events...)
	return head, err
}

func (a *actor) appendWithHashes(ctx context.Context, events ...event.Event) (uint64, []string, error) {
	if a.damage != nil {
		return a.head(), nil, fmt.Errorf("%w: %w", ErrDamaged, a.damage)
	}
	if len(events) == 0 {
		return a.head(), nil, nil
	}
	events = stampTimes(events, a.t.host.clock().UTC())
	state, raws, err := a.prepareAppend(events)
	if err != nil {
		return a.head(), nil, err
	}
	last, hashes, err := a.t.host.journal.AppendRecords(ctx, a.t.id, raws...)
	result := a.finishAppendWithHashes(ctx, events, state, raws, appendRecordsResult{head: last, hashes: hashes, err: err})
	return result.head, result.hashes, result.err
}

func (a *actor) finishAppend(ctx context.Context, events []event.Event, state appendState, raws [][]byte, result appendResult) appendResult {
	res := a.finishAppendWithHashes(ctx, events, state, raws, appendRecordsResult{head: result.head, err: result.err})
	return appendResult{head: res.head, err: res.err}
}

func (a *actor) finishAppendWithHashes(ctx context.Context, events []event.Event, state appendState, raws [][]byte, result appendRecordsResult) appendRecordsResult {
	last, err := result.head, result.err
	_, failed := errors.AsType[*journal.AppendError](err)
	end := a.head() + uint64(len(events))
	if failed && last > a.head() && last < end {
		if foldErr := a.recordPartialPrefix(events, raws, result.hashes, last); foldErr != nil {
			return appendRecordsResult{head: a.head(), err: errors.Join(err, foldErr)}
		}
	}
	if last == end {
		a.recordAppendWithHashes(events, state, raws, result.hashes)
		if !failed {
			if err != nil {
				a.t.host.log.Warn("agent: journal mirror or volume sync failed after the fsynced append", "thread", a.t.id, "seq", last, "error", err)
			}
			return appendRecordsResult{head: a.head(), hashes: result.hashes}
		}
	}
	if err != nil {
		a.captureJournalFailure(ctx, err)
		return appendRecordsResult{head: a.head(), err: cancellationCause(ctx, err)}
	}
	a.damage = fmt.Errorf("agent: append to %s: journal head %d after appending %d events at %d", a.t.id, last, len(events), a.head())
	a.captureJournalFailure(ctx, a.damage)
	return appendRecordsResult{head: a.head(), err: a.damage}
}

func (a *actor) recordPartialPrefix(events []event.Event, raws [][]byte, hashes []string, last uint64) error {
	count := min(int(last-a.head()), len(events)) //nolint:gosec // bounded by len(events)
	prefix := events[:count]
	partial, _, foldErr := a.prepareAppend(prefix)
	if foldErr != nil {
		a.damage = foldErr
		return foldErr
	}
	var prefixHashes []string
	if count <= len(hashes) {
		prefixHashes = hashes[:count]
	}
	a.recordAppendWithHashes(prefix, partial, raws, prefixHashes)
	return nil
}

func (a *actor) recordAppendWithHashes(events []event.Event, state appendState, raws [][]byte, hashes []string) {
	a.state = state.state
	for i, item := range events {
		seq := a.head() + 1
		if public, private := state.redacted[i]; private {
			a.t.privateDecisions.Store(seq, item)
			item = public
		}
		a.records = append(a.records, event.Seqd{Seq: seq, Event: item})
		a.sizes = append(a.sizes, len(raws[i]))
		var h string
		if i < len(hashes) {
			h = hashes[i]
		}
		a.hashes = append(a.hashes, h)
		a.publish(Update{Kind: UpdateEvent, Thread: a.t.id, Seq: seq, Event: item})
		if effort, ok := item.(event.TurnEffort); ok && effort.CacheWarning {
			a.publish(Update{Kind: UpdateWarning, Thread: a.t.id, Warning: "Changing thinking effort can invalidate the prompt cache and increase costs. Keep the same effort to reuse cached prompts."})
		}
	}
	a.t.host.noteAppend(a.t.id, a.head(), state.state)
}

func privateCalls(e event.AssistantMessage) (event.Event, bool) {
	first := slices.IndexFunc(e.ToolCalls, func(c event.ToolCall) bool { return c.Name == "ask" })
	if first < 0 {
		return e, false
	}
	e.ToolCalls = slices.Clone(e.ToolCalls)
	for i := first; i < len(e.ToolCalls); i++ {
		if e.ToolCalls[i].Name == "ask" {
			e.ToolCalls[i].Args = []byte("{}")
			e.ToolCalls[i].ArgsBlob = nil
		}
	}
	return e, true
}

func decisionRecord(item event.Event, state *event.State) (event.Event, bool) {
	switch e := item.(type) {
	case event.AssistantMessage:
		return privateCalls(e)
	case event.ToolCompleted:
		if e.Recovered == "none" && (state.InFlight[e.CallID].Tool == "ask" || state.PendingCalls[e.CallID].Name == "ask") {
			e.Output = "Private question closed."
			e.Spill = nil
			return e, true
		}
	}
	return item, false
}

type appendState struct {
	state    event.State
	redacted map[int]event.Event
}

func (a *actor) prepareAppend(events []event.Event) (appendState, [][]byte, error) {
	acc := appendState{state: a.state.Clone()}
	raws := make([][]byte, len(events))
	for i, item := range events {
		if public, private := decisionRecord(item, &acc.state); private {
			if acc.redacted == nil {
				acc.redacted = make(map[int]event.Event)
			}
			acc.redacted[i] = public
			item = public
		}
		raw, err := event.Encode(item)
		if err != nil {
			return appendState{}, nil, err
		}
		if err := acc.state.Apply(a.head()+uint64(i)+1, item); err != nil {
			return appendState{}, nil, err
		}
		raws[i] = raw
	}
	return acc, raws, nil
}

func (a *actor) publish(update Update) {
	switch update.Kind {
	case UpdateTextDelta, UpdateReasoningDelta:
		a.rememberDelta(update)
	case UpdateEvent:
		a.activeDeltas.update(update.Event)
	case UpdateApproval, UpdateExecOutput, UpdateRetryWait, UpdateQuestion, UpdateWarning:
	}
	for ch := range a.subs {
		a.sendUpdate(ch, update)
	}
}

func (t *Thread) publish(update Update) {
	update.Thread = t.id
	if err := t.do(func(a *actor) { a.publish(update) }); err != nil {
		t.host.log.Debug("agent: drop update after close", "thread", t.id)
	}
}

func (t *Thread) offerShellNotice(generation uint64, notice string) {
	t.shellNotice.Store(&shellNotice{generation: generation, text: notice})
	if err := t.do(func(a *actor) { a.deliverShellNotice() }); err != nil {
		t.host.log.Debug("agent: drop shell notice after close", "thread", t.id)
	}
}

func (a *actor) deliverShellNotice() {
	notice := a.t.shellNotice.Load()
	if notice == nil || len(a.subs) == 0 || a.t.shellNoticeSeen.Load() >= notice.generation {
		return
	}
	a.t.shellNoticeSeen.Store(notice.generation)
	a.publish(Update{Kind: UpdateWarning, Thread: a.t.id, Warning: notice.text})
}

func (t *Thread) Subscribe() <-chan Update {
	ch := make(chan Update, subscriberBuffer)
	if err := t.do(func(a *actor) { a.subscribe(ch); a.deliverShellNotice() }); err != nil {
		close(ch)
	}
	return ch
}

func (t *Thread) Unsubscribe(ch <-chan Update) {
	if err := t.do(func(a *actor) { a.unsubscribe(ch) }); err != nil {
		t.host.log.Debug("agent: unsubscribe after close", "thread", t.id)
	}
}

func (a *actor) unsubscribe(target <-chan Update) {
	for ch := range a.subs {
		if ch == target {
			a.drop(ch)
		}
	}
	a.settleQuestions()
	a.settleApprovals()
}

type view struct {
	records []event.Seqd
	sizes   []int
	hashes  []string
	state   event.State
}

func (v view) head() uint64 { return uint64(len(v.records)) }

func (v view) contextPath() []event.Seqd {
	start := v.state.ClearedAt
	if start != 0 {
		start--
	}
	return event.ActivePath(v.records[start:])
}

func (a *actor) view() view {
	return view{records: a.records, sizes: a.sizes, hashes: a.hashes, state: a.state}
}

func (t *Thread) view(ctx context.Context) (view, error) {
	return ask(ctx, t, (*actor).view)
}

func (t *Thread) Done() <-chan struct{} { return t.stopped }

func (t *Thread) Status() (Status, error) {
	return ask(context.Background(), t, func(a *actor) Status {
		state := a.state.Status
		if a.damage != nil {
			state = event.StatusDamaged
		}
		return Status{
			State: state, Busy: a.busy, Closing: a.closing, AutoContinue: a.autoContinue, Head: a.head(),
			Turn: a.state.TurnID, Subscribers: len(a.subs), Questions: len(a.questions), OutputDropped: a.t.output.dropped.Load(),
		}
	})
}
