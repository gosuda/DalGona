package pool

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/auth/oauth"
)

const (
	DefaultReservePct      = 10
	defaultRateLimitWait   = 30 * time.Second
	defaultOverloadedWait  = 45 * time.Second
	defaultQuotaWait       = 30 * time.Minute
	defaultAuthFailureWait = time.Minute
	refreshLeadMargin      = time.Minute
	exchangeLimit          = 30 * time.Second
)

var (
	ErrPostDeltaNoFallback = errors.New("auth pool: cannot rotate credentials after stream delta")
	ErrExhausted           = errors.New("auth pool: all credential slots exhausted")
	ErrLoginRequired       = errors.New("auth pool: the refresh grant was refused; log in again")
)

type SlotStatus uint8

const (
	SlotReady SlotStatus = iota
	SlotRateLimited
	SlotQuotaExhausted
	SlotExpired
	SlotReserved
)

func (s SlotStatus) String() string {
	switch s {
	case SlotReady:
		return "ready"
	case SlotRateLimited:
		return "rate-limited"
	case SlotQuotaExhausted:
		return "quota-exhausted"
	case SlotExpired:
		return "expired"
	case SlotReserved:
		return "reserved-for-lead"
	default:
		return "unknown"
	}
}

type Action uint8

const (
	ActionNone Action = iota
	ActionRefreshSame
	ActionRotateSlot
)

type SlotSummary struct {
	Provider string
	SlotID   string
	Label    string
	Status   SlotStatus
	Until    time.Time
	Reason   string
}

type ExhaustedError struct {
	Provider string
	Slots    []SlotSummary
}

func (e *ExhaustedError) Error() string {
	if len(e.Slots) == 0 {
		return fmt.Sprintf("auth pool: no credentials enrolled for %s", e.Provider)
	}
	parts := make([]string, 0, len(e.Slots))
	for _, slot := range e.Slots {
		detail := slot.Status.String()
		if slot.Reason != "" {
			detail += " (" + slot.Reason + ")"
		}
		parts = append(parts, slot.Label+": "+detail)
	}
	return fmt.Sprintf("auth pool: %s slots exhausted: %s", e.Provider, strings.Join(parts, "; "))
}

func (e *ExhaustedError) Unwrap() error { return ErrExhausted }

type Options struct {
	Store          *auth.Store
	Lookup         func(string) (oauth.Provider, bool)
	Refresh        func(context.Context, oauth.Provider, string) (oauth.Token, error)
	Now            func() time.Time
	ReservePct     int
	DisableReserve bool
	RemainingPct   func(provider, slotID string) (int, bool)
}

type Lease struct {
	Provider   string
	SlotIndex  int
	SlotID     string
	Label      string
	Credential auth.Credential
	Bearer     string
}

type ResolveRequest struct {
	SessionID  string
	Provider   string
	APIKeyEnv  string
	Role       string
	ReservePct *int
	Tried      map[string]bool
}

type RecoverRequest struct {
	ResolveRequest
	Current          Lease
	Status           int
	Body             []byte
	Err              error
	RetryAfter       time.Duration
	EmittedDelta     bool
	RefreshedCurrent bool
}

type Recovery struct {
	Lease  Lease
	Action Action
	Notice string
}

type sessionKey struct {
	session     string
	provider    string
	interactive bool
}

type slotState struct {
	status      SlotStatus
	until       time.Time
	reason      string
	fingerprint string
}

type refusal struct {
	fingerprint string
	err         error
}

type candidate struct {
	index      int
	slotID     string
	label      string
	credential auth.Credential
}

type Pool struct {
	store        *auth.Store
	lookup       func(string) (oauth.Provider, bool)
	refresh      func(context.Context, oauth.Provider, string) (oauth.Token, error)
	now          func() time.Time
	reservePct   int
	remainingPct func(provider, slotID string) (int, bool)

	exchanges sync.WaitGroup
	mu        sync.Mutex
	closed    bool
	sticky    map[sessionKey]string
	states    map[string]slotState
	refused   map[string]refusal
}

func New(opts Options) *Pool {
	lookup := opts.Lookup
	if lookup == nil {
		lookup = oauth.ProviderByID
	}
	refresh := opts.Refresh
	if refresh == nil {
		refresh = oauth.Refresh
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	reservePct := opts.ReservePct
	if opts.DisableReserve {
		reservePct = 0
	} else if reservePct <= 0 {
		reservePct = DefaultReservePct
	}
	return &Pool{
		store:        opts.Store,
		lookup:       lookup,
		refresh:      refresh,
		now:          now,
		reservePct:   reservePct,
		remainingPct: opts.RemainingPct,
		sticky:       make(map[sessionKey]string),
		states:       make(map[string]slotState),
		refused:      make(map[string]refusal),
	}
}

func (p *Pool) Close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
	p.exchanges.Wait()
}

func (p *Pool) startExchange(run func()) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return errors.New("auth pool: closed")
	}
	p.exchanges.Go(run)
	return nil
}

func (p *Pool) Asked(ctx context.Context) context.Context {
	if p == nil {
		return ctx
	}
	return p.store.Asked(ctx)
}

func (p *Pool) Resolve(ctx context.Context, req ResolveRequest) (Lease, error) {
	ctx = p.Asked(ctx)
	if err := ctx.Err(); err != nil {
		return Lease{}, err
	}
	mark := p.store.MarkOf(ctx, req.Provider)
	if err := p.store.AdoptExternalChanges(ctx); err != nil {
		return Lease{}, fmt.Errorf("adopt external auth changes: %w", err)
	}
	candidates, err := p.orderedCandidates(ctx, req)
	if err != nil {
		return Lease{}, err
	}
	if len(candidates) == 0 {
		return Lease{}, &ExhaustedError{Provider: req.Provider}
	}
	summaries := make([]SlotSummary, 0, len(candidates))
	for _, item := range candidates {
		lease, summary, ok := p.tryCandidate(ctx, req, item, mark)
		if err := ctx.Err(); err != nil {
			return Lease{}, err
		}
		if ok {
			p.pinSticky(req.SessionID, req.Provider, isInteractiveLeadRole(req.Role), lease.SlotID)
			return lease, nil
		}
		summaries = append(summaries, summary)
	}
	return Lease{}, &ExhaustedError{Provider: req.Provider, Slots: summaries}
}

func (p *Pool) EnsureFresh(ctx context.Context, provider string, slot int) (auth.Credential, error) {
	if p.store == nil {
		return auth.Credential{}, errors.New("auth pool: nil store")
	}
	mark := p.store.MarkOf(ctx, provider)
	if err := ctx.Err(); err != nil {
		return auth.Credential{}, err
	}
	cred, err := p.loadSlot(ctx, provider, slot)
	if err != nil {
		return auth.Credential{}, err
	}
	slotID := provider + ":" + cred.ID
	if refused := p.refusalOf(slotID, cred); refused != nil {
		return auth.Credential{}, refused
	}
	if !needsProactiveRefresh(cred, p.now()) {
		return cred, nil
	}
	refreshed, err := p.refreshExpiring(ctx, provider, cred, mark)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return auth.Credential{}, ctxErr
	}
	if err != nil {
		p.stampRefreshError(ctx, slotID, cred, err)
		return auth.Credential{}, err
	}
	p.clearState(slotID)
	return refreshed, nil
}

func (p *Pool) refuse(slotID string, cred auth.Credential, cause error) error {
	err := fmt.Errorf("%w: %w", ErrLoginRequired, cause)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.refused[slotID] = refusal{fingerprint: fingerprint(cred), err: err}
	return err
}

func (p *Pool) refusalOf(slotID string, cred auth.Credential) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.refusalLocked(slotID, cred)
}

func (p *Pool) refusalLocked(slotID string, cred auth.Credential) error {
	held, ok := p.refused[slotID]
	if !ok || held.fingerprint != fingerprint(cred) {
		return nil
	}
	return held.err
}

func (p *Pool) loadSlot(ctx context.Context, provider string, slot int) (auth.Credential, error) {
	if err := p.store.AdoptExternalChanges(ctx); err != nil {
		return auth.Credential{}, fmt.Errorf("adopt external auth changes: %w", err)
	}
	slots, err := p.store.StoredSlots(ctx, provider)
	if err != nil {
		return auth.Credential{}, err
	}
	if slot < 0 || slot >= len(slots) {
		return auth.Credential{}, fmt.Errorf("%w for %s slot %d", auth.ErrNoCredential, provider, slot)
	}
	return slots[slot], nil
}

func (p *Pool) Recover(ctx context.Context, req RecoverRequest) (Recovery, error) {
	if req.EmittedDelta {
		return Recovery{}, ErrPostDeltaNoFallback
	}
	if err := ctx.Err(); err != nil {
		return Recovery{}, err
	}
	kind := ClassifyFailure(req.Status, req.Body, req.Err)
	if kind == FailureNone {
		return Recovery{}, req.Err
	}
	if kind == FailureAuthRefresh && !req.RefreshedCurrent && canRefreshSlot(req.Current) {
		if refreshed, ok := p.tryStepBRefresh(ctx, req); ok {
			return refreshed, nil
		}
	}
	return p.rotateAfterFailure(ctx, req, kind)
}

func (p *Pool) rotateAfterFailure(ctx context.Context, req RecoverRequest, kind FailureKind) (Recovery, error) {
	if err := ctx.Err(); err != nil {
		return Recovery{}, err
	}
	p.recordFailure(req, kind)
	nextReq := req.ResolveRequest
	nextReq.Tried = cloneTried(req.Tried, req.Current.SlotID)
	lease, err := p.Resolve(ctx, nextReq)
	if err != nil {
		return Recovery{}, err
	}
	notice := fmt.Sprintf("switched %s to %s (%s)", req.Provider, lease.Label, kind.String())
	return Recovery{Lease: lease, Action: ActionRotateSlot, Notice: notice}, nil
}

func (p *Pool) Summaries(ctx context.Context, provider, apiEnv string) ([]SlotSummary, error) {
	if err := p.store.AdoptExternalChanges(ctx); err != nil {
		return nil, fmt.Errorf("adopt external auth changes: %w", err)
	}
	candidates, err := p.orderedCandidates(ctx, ResolveRequest{Provider: provider, APIKeyEnv: apiEnv})
	if err != nil {
		return nil, err
	}
	now := p.now()
	out := make([]SlotSummary, 0, len(candidates))
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, item := range candidates {
		state := p.effectiveStateLocked(item, now)
		out = append(out, SlotSummary{
			Provider: provider,
			SlotID:   item.slotID,
			Label:    item.label,
			Status:   state.status,
			Until:    state.until,
			Reason:   state.reason,
		})
	}
	return out, nil
}

func (p *Pool) orderedCandidates(ctx context.Context, req ResolveRequest) ([]candidate, error) {
	stored, err := p.store.StoredSlots(ctx, req.Provider)
	if err != nil {
		return nil, err
	}
	envCreds := p.store.EnvCredentials(req.Provider, req.APIKeyEnv)
	seen := make(map[string]bool, len(stored)+len(envCreds))
	items := make([]candidate, 0, len(stored)+len(envCreds))
	for idx, envCred := range envCreds {
		id := req.Provider + ":" + envCred.IdentityKey()
		if seen[id] {
			continue
		}
		seen[id] = true
		items = append(items, candidate{
			index:      -1 - idx,
			slotID:     id,
			label:      cmp.Or(req.APIKeyEnv, "env"),
			credential: envCred,
		})
	}
	for index, cred := range stored {
		id := req.Provider + ":" + cred.IdentityKey()
		if seen[id] {
			continue
		}
		seen[id] = true
		items = append(items, candidate{
			index:      index,
			slotID:     req.Provider + ":" + cred.ID,
			label:      cred.DisplayLabel(index),
			credential: cred,
		})
	}
	return p.prioritizeSticky(req.SessionID, req.Provider, isInteractiveLeadRole(req.Role), items), nil
}

func (p *Pool) prioritizeSticky(sessionID, provider string, interactive bool, items []candidate) []candidate {
	if len(items) < 2 {
		return items
	}
	p.mu.Lock()
	stickyID := p.sticky[sessionKey{session: sessionID, provider: provider, interactive: interactive}]
	p.mu.Unlock()
	if stickyID == "" {
		return items
	}
	for index, item := range items {
		if item.slotID == stickyID && index > 0 {
			ordered := make([]candidate, 0, len(items))
			ordered = append(ordered, item)
			ordered = append(ordered, items[:index]...)
			ordered = append(ordered, items[index+1:]...)
			return ordered
		}
	}
	return items
}

func (p *Pool) tryCandidate(ctx context.Context, req ResolveRequest, item candidate, mark auth.Mark) (Lease, SlotSummary, bool) {
	now := p.now()
	if req.Tried[item.slotID] {
		return Lease{}, p.summaryFor(req.Provider, item, now, "already tried this turn"), false
	}
	if blocked, summary := p.checkBlocked(req.Provider, item, now); blocked {
		return Lease{}, summary, false
	}
	if reserved, summary := p.checkReserve(req, item); reserved {
		return Lease{}, summary, false
	}
	cred := item.credential
	if needsProactiveRefresh(cred, now) && item.index >= 0 {
		refreshed, err := p.refreshExpiring(ctx, req.Provider, cred, mark)
		if ctx.Err() != nil {
			return Lease{}, SlotSummary{}, false
		}
		if err != nil {
			p.stampRefreshError(ctx, item.slotID, item.credential, err)
			return Lease{}, p.summaryFor(req.Provider, item, now, ""), false
		}
		cred = refreshed
	}
	bearer := bearerOf(cred)
	if bearer == "" {
		p.setState(item.slotID, slotState{status: SlotExpired, reason: "empty credential", fingerprint: fingerprint(cred)})
		return Lease{}, SlotSummary{Provider: req.Provider, SlotID: item.slotID, Label: item.label, Status: SlotExpired, Reason: "empty credential"}, false
	}
	return Lease{
		Provider:   req.Provider,
		SlotIndex:  item.index,
		SlotID:     item.slotID,
		Label:      item.label,
		Credential: cred,
		Bearer:     bearer,
	}, SlotSummary{}, true
}

func (p *Pool) checkBlocked(provider string, item candidate, now time.Time) (bool, SlotSummary) {
	p.mu.Lock()
	defer p.mu.Unlock()
	state := p.effectiveStateLocked(item, now)
	if state.status == SlotReady {
		return false, SlotSummary{}
	}
	return true, SlotSummary{
		Provider: provider,
		SlotID:   item.slotID,
		Label:    item.label,
		Status:   state.status,
		Until:    state.until,
		Reason:   state.reason,
	}
}

func isInteractiveLeadRole(role string) bool {
	return role == "" || role == "lead" || role == "default"
}

func (p *Pool) checkReserve(req ResolveRequest, item candidate) (bool, SlotSummary) {
	limit := p.reservePct
	if req.ReservePct != nil {
		limit = *req.ReservePct
	}
	if p.remainingPct == nil || limit <= 0 || isInteractiveLeadRole(req.Role) {
		return false, SlotSummary{}
	}
	remaining, ok := p.remainingPct(req.Provider, req.Provider+":"+item.credential.IdentityKey())
	if !ok || remaining > limit {
		return false, SlotSummary{}
	}
	reason := fmt.Sprintf("%d%% remaining <= %d%% lead reserve", remaining, limit)
	return true, SlotSummary{
		Provider: req.Provider,
		SlotID:   item.slotID,
		Label:    item.label,
		Status:   SlotReserved,
		Reason:   reason,
	}
}

func (p *Pool) tryStepBRefresh(ctx context.Context, req RecoverRequest) (Recovery, bool) {
	refreshed, err := p.RefreshRejected(ctx, req.Provider, req.Current.Credential)
	if ctx.Err() != nil {
		return Recovery{}, false
	}
	if err != nil {
		return Recovery{}, false
	}
	bearer := bearerOf(refreshed)
	if bearer == "" || bearer == req.Current.Bearer {
		return Recovery{}, false
	}
	lease := req.Current
	lease.Credential = refreshed
	lease.Bearer = bearer
	p.clearState(lease.SlotID)
	notice := fmt.Sprintf("refreshed %s slot %s", req.Provider, lease.Label)
	return Recovery{Lease: lease, Action: ActionRefreshSame, Notice: notice}, true
}

func (p *Pool) refreshExpiring(ctx context.Context, provider string, seen auth.Credential, mark auth.Mark) (auth.Credential, error) {
	return p.refreshUnless(ctx, provider, seen.ID, mark, func(current auth.Credential, now time.Time) bool {
		if !needsProactiveRefresh(current, now) {
			return true
		}
		return mark.Precedes(provider, current) && !expiresWithin(current, now, 0)
	})
}

func (p *Pool) RefreshRejected(ctx context.Context, provider string, seen auth.Credential) (auth.Credential, error) {
	slotID := provider + ":" + seen.ID
	mark := p.store.FailureMark()
	refreshed, err := p.refreshUnless(ctx, provider, seen.ID, mark, func(current auth.Credential, now time.Time) bool {
		return grantReplaced(current, seen) && !expiresWithin(current, now, 0)
	})
	if err != nil {
		p.stampRefreshError(ctx, slotID, seen, err)
		return auth.Credential{}, err
	}
	p.clearState(slotID)
	return refreshed, nil
}

func grantReplaced(current, seen auth.Credential) bool {
	return current.Rotation > seen.Rotation || seen.Access != "" && current.Access != "" && current.Access != seen.Access
}

type grantLookup struct {
	def      oauth.Provider
	provider string
	slotID   string
	mark     auth.Mark
}

type refreshOutcome struct {
	credential auth.Credential
	err        error
}

func (p *Pool) refreshUnless(ctx context.Context, provider, slotID string, mark auth.Mark, usable func(auth.Credential, time.Time) bool) (auth.Credential, error) {
	def, ok := p.lookup(provider)
	if !ok {
		return auth.Credential{}, fmt.Errorf("no OAuth provider definition for %s", provider)
	}
	if err := ctx.Err(); err != nil {
		return auth.Credential{}, err
	}
	lookup := grantLookup{def: def, provider: provider, slotID: slotID, mark: mark}
	done := make(chan refreshOutcome, 1)
	exchangeCtx, cancelExchange := context.WithTimeout(context.WithoutCancel(ctx), exchangeLimit)
	err := p.startExchange(func() {
		credential, err := p.store.RefreshSlotUnderLock(exchangeCtx, provider, slotID, func(callCtx context.Context, current auth.Credential) (auth.Credential, bool, error) {
			if err := p.refusalOf(provider+":"+slotID, current); err != nil {
				return auth.Credential{}, false, err
			}
			if usable(current, p.now()) {
				return current, false, nil
			}
			return p.renewGrant(context.WithoutCancel(callCtx), lookup, current)
		})
		done <- refreshOutcome{credential: credential, err: err}
	})
	if err != nil {
		cancelExchange()
		return auth.Credential{}, err
	}
	select {
	case outcome := <-done:
		cancelExchange()
		return outcome.credential, outcome.err
	case <-ctx.Done():
		cancelExchange()
		return auth.Credential{}, ctx.Err()
	}
}

func (p *Pool) renewGrant(ctx context.Context, lookup grantLookup, current auth.Credential) (auth.Credential, bool, error) {
	slotID := lookup.provider + ":" + lookup.slotID
	if current.Refresh == "" {
		return auth.Credential{}, false, p.refuse(slotID, current, fmt.Errorf("%s token expired and has no refresh token; log in again", lookup.provider))
	}
	if failed := p.store.RefreshFailureSince(lookup.mark, lookup.provider, lookup.slotID, current.Refresh); failed != nil {
		return auth.Credential{}, false, failed
	}
	ctx, cancel := context.WithTimeout(ctx, exchangeLimit)
	defer cancel()
	next, changed, err := p.exchangeGrant(ctx, lookup.def, current)
	switch {
	case err == nil:
	case IsDefinitiveRefreshError(err):
		err = p.refuse(slotID, current, err)
	default:
		p.store.NoteRefreshFailure(lookup.provider, lookup.slotID, cmp.Or(next.Refresh, current.Refresh), err)
	}
	return next, changed, err
}

func (p *Pool) exchangeGrant(ctx context.Context, def oauth.Provider, current auth.Credential) (auth.Credential, bool, error) {
	token, err := p.refresh(ctx, def, current.Refresh)
	if err != nil {
		return auth.Credential{}, false, err
	}
	if token.Expires.IsZero() || token.Expires.After(p.now()) {
		return mergeRefreshedCredential(current, token), true, nil
	}
	kept := current
	kept.Refresh = cmp.Or(token.Refresh, current.Refresh)
	return kept, kept.Refresh != current.Refresh, fmt.Errorf("%s: refresh returned a token that already expired", def.ID)
}

func mergeRefreshedCredential(current auth.Credential, token oauth.Token) auth.Credential {
	updated := current
	updated.Type = "oauth"
	updated.Access = token.Access
	if token.Refresh != "" {
		updated.Refresh = token.Refresh
	}
	updated.Expires = ""
	if !token.Expires.IsZero() {
		updated.Expires = token.Expires.UTC().Format(time.RFC3339)
	}
	updated.Account = cmp.Or(token.Account, current.Account)
	updated.Email = cmp.Or(token.Email, current.Email)
	updated.OrgID = cmp.Or(token.OrgID, current.OrgID)
	updated.OrgName = cmp.Or(token.OrgName, current.OrgName)
	return updated
}

func (p *Pool) recordFailure(req RecoverRequest, kind FailureKind) {
	now := p.now()
	fp := fingerprint(req.Current.Credential)
	switch kind {
	case FailureRateLimit:
		wait := req.RetryAfter
		if wait <= 0 {
			wait = defaultRateLimitWait
			if req.Status == 529 {
				wait = defaultOverloadedWait
			}
		}
		p.setState(req.Current.SlotID, slotState{status: SlotRateLimited, until: now.Add(wait), reason: fmt.Sprintf("HTTP %d", req.Status), fingerprint: fp})
	case FailureQuota:
		wait := cmp.Or(req.RetryAfter, defaultQuotaWait)
		p.setState(req.Current.SlotID, slotState{status: SlotQuotaExhausted, until: now.Add(wait), reason: "quota exhausted", fingerprint: fp})
	case FailureExpired:
		p.setState(req.Current.SlotID, slotState{status: SlotExpired, reason: "subscription or grant expired", fingerprint: fp})
	case FailureAuthRefresh:
		if !canRefreshSlot(req.Current) {
			p.setState(req.Current.SlotID, slotState{status: SlotExpired, reason: "unauthorized credential", fingerprint: fp})
			return
		}
		p.setState(req.Current.SlotID, slotState{status: SlotRateLimited, until: now.Add(defaultAuthFailureWait), reason: "auth failed after refresh", fingerprint: fp})
	case FailureNone:
	}
}

func (p *Pool) stampRefreshError(ctx context.Context, slotID string, cred auth.Credential, err error) {
	if ctx.Err() != nil || errors.Is(err, ErrLoginRequired) {
		return
	}
	p.setState(slotID, slotState{status: SlotRateLimited, until: p.now().Add(defaultRateLimitWait), reason: "refresh failed transiently", fingerprint: fingerprint(cred)})
}

func (p *Pool) summaryFor(provider string, item candidate, now time.Time, fallbackReason string) SlotSummary {
	p.mu.Lock()
	state := p.effectiveStateLocked(item, now)
	p.mu.Unlock()
	reason := cmp.Or(state.reason, fallbackReason)
	return SlotSummary{
		Provider: provider,
		SlotID:   item.slotID,
		Label:    item.label,
		Status:   state.status,
		Until:    state.until,
		Reason:   reason,
	}
}

func (p *Pool) effectiveStateLocked(item candidate, now time.Time) slotState {
	if p.refusalLocked(item.slotID, item.credential) != nil {
		return slotState{status: SlotExpired, reason: "refresh grant refused; log in again"}
	}
	state, ok := p.states[item.slotID]
	if !ok {
		return slotState{status: SlotReady}
	}
	if state.fingerprint != "" && state.fingerprint != fingerprint(item.credential) {
		delete(p.states, item.slotID)
		return slotState{status: SlotReady}
	}
	if state.status != SlotExpired && !state.until.IsZero() && !now.Before(state.until) {
		delete(p.states, item.slotID)
		return slotState{status: SlotReady}
	}
	return state
}

func (p *Pool) setState(slotID string, state slotState) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.states[slotID] = state
}

func (p *Pool) clearState(slotID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.states, slotID)
}

func (p *Pool) pinSticky(sessionID, provider string, interactive bool, slotID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sticky[sessionKey{session: sessionID, provider: provider, interactive: interactive}] = slotID
}

func needsProactiveRefresh(cred auth.Credential, now time.Time) bool {
	return expiresWithin(cred, now, refreshLeadMargin)
}

func expiresWithin(cred auth.Credential, now time.Time, margin time.Duration) bool {
	if cred.Type != "oauth" || cred.Expires == "" {
		return false
	}
	expires, err := time.Parse(time.RFC3339, cred.Expires)
	if err != nil {
		return false
	}
	return expires.Sub(now) <= margin
}

func canRefreshSlot(lease Lease) bool {
	return lease.SlotIndex >= 0 && lease.Credential.Type == "oauth" && lease.Credential.Refresh != ""
}

func bearerOf(cred auth.Credential) string {
	if cred.Type == "api_key" {
		return cred.Key
	}
	return cmp.Or(cred.Access, cred.Key)
}

func fingerprint(cred auth.Credential) string {
	sum := sha256.Sum256([]byte(cred.Type + "\x00" + cred.Key + "\x00" + cred.Access + "\x00" + cred.Refresh + "\x00" + cred.Expires))
	return hex.EncodeToString(sum[:8])
}

func cloneTried(tried map[string]bool, add string) map[string]bool {
	next := make(map[string]bool, len(tried)+1)
	maps.Copy(next, tried)
	if add != "" {
		next[add] = true
	}
	return next
}
