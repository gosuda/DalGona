package daltoki

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/gosuda/dalgona/internal/dalgona/github"
)

const (
	reconcilePages     = 10
	receiptUnconfirmed = "daltoki: the receipt was not stored; restart the daemon to check it again"
	unsentSend         = "daltoki: the send record returned an error before any request. Approve again to publish"
	draftReasonLimit   = 2048
)

var (
	errPublicationClosed = errors.New("daltoki: publication is paused until the service resumes")
	errPullConflict      = errors.New("daltoki: check the pull requests on the draft branch")
	errMissingReceipt    = errors.New("daltoki: publication returned no receipt")

	ErrUnknownDraft    = errors.New("daltoki: unknown draft")
	ErrDraftState      = errors.New("daltoki: draft state does not allow this change")
	ErrEmptyDraft      = errors.New("daltoki: draft body is empty")
	ErrStaleRevision   = errors.New("daltoki: stale_revision")
	ErrServiceDisabled = errors.New("daltoki: service is disabled")
	ErrServiceStopped  = errors.New("daltoki: service is not running")
)

type StaleDraftError struct {
	Expected string
	Current  string
}

func (e *StaleDraftError) Error() string {
	return "daltoki: stale_revision: draft changed since it was read"
}

func (e *StaleDraftError) Unwrap() error {
	return ErrStaleRevision
}

type DraftKind string

const (
	DraftComment     DraftKind = "comment"
	DraftPullRequest DraftKind = "pull-request"
)

type DraftState string

const (
	DraftPending   DraftState = "pending"
	DraftApproved  DraftState = "approved"
	DraftRejected  DraftState = "rejected"
	DraftSending   DraftState = "sending"
	DraftUncertain DraftState = "uncertain"
	DraftPosted    DraftState = "posted"
)

var draftSources = map[string][]DraftState{
	kindDraftEdited:    {DraftPending, DraftApproved},
	kindDraftDecided:   {DraftPending, DraftApproved, DraftUncertain},
	kindDraftSending:   {DraftApproved},
	kindDraftUncertain: {DraftApproved, DraftSending},
	kindDraftReceipt:   {DraftSending, DraftUncertain},
}

type Draft struct {
	ID              string
	JobID           string
	Kind            DraftKind
	Repository      github.Repository
	Issue           int64
	Title           string
	Body            string
	Head            string
	Base            string
	Commit          string
	ExpectedHeadSHA string
	State           DraftState
	Reason          string
	Sent            bool
	SendingAt       time.Time
	ReceiptID       int64
	URL             string
}

type draftRecord struct {
	ID              string     `json:"id"`
	JobID           string     `json:"jobId,omitempty"`
	Kind            DraftKind  `json:"kind,omitempty"`
	Title           string     `json:"title,omitempty"`
	Body            string     `json:"body,omitempty"`
	Head            string     `json:"head,omitempty"`
	Base            string     `json:"base,omitempty"`
	Commit          string     `json:"commit,omitempty"`
	ExpectedHeadSHA string     `json:"expectedHeadSha,omitempty"`
	Decision        DraftState `json:"decision,omitempty"`
	Reason          string     `json:"reason,omitempty"`
	ReceiptID       int64      `json:"receiptId,omitempty"`
	URL             string     `json:"url,omitempty"`
}

type draftReceipt struct {
	ID  int64
	URL string
}

func draftID(job string) string {
	return "d-" + strings.TrimPrefix(job, "j-")
}

func draftMarker(id string) string {
	return "<!-- daltoki:draft:" + id + " -->"
}

func (d Draft) publishedBody() string {
	return d.Body + "\n\n" + draftMarker(d.ID)
}

func (s *serviceStore) checkDraft(kind string, record draftRecord) error {
	if kind == kindDraftCreated {
		return s.checkDraftCreated(record)
	}
	draft, ok := s.drafts[record.ID]
	if !ok || !draftPayloadValid(kind, record) {
		return errJournalDamaged
	}
	if kind == kindDraftReceipt && draft.State == DraftApproved && draft.Sent {
		return nil
	}
	if !slices.Contains(draftSources[kind], draft.State) {
		return errJournalDamaged
	}
	return nil
}

func draftPayloadValid(kind string, record draftRecord) bool {
	switch kind {
	case kindDraftEdited:
		return strings.TrimSpace(record.Body) != ""
	case kindDraftDecided:
		return record.Decision == DraftApproved || record.Decision == DraftRejected
	case kindDraftReceipt:
		return record.ReceiptID > 0
	}
	return true
}

func draftShapeValid(record draftRecord) bool {
	switch record.Kind {
	case DraftComment:
		return true
	case DraftPullRequest:
		return record.Title != "" && record.Head != "" && record.Base != "" && record.Commit != ""
	}
	return false
}

func (s *serviceStore) checkDraftCreated(record draftRecord) error {
	_, exists := s.drafts[record.ID]
	job, known := s.jobs[record.JobID]
	if exists || !known || record.ID == "" || job.State != JobRunning || strings.TrimSpace(record.Body) == "" || !draftShapeValid(record) {
		return errJournalDamaged
	}
	return nil
}

func (s *serviceStore) applyDraft(kind string, record draftRecord, at time.Time) {
	if kind == kindDraftCreated {
		job := s.jobs[record.JobID]
		s.drafts[record.ID] = &Draft{
			ID: record.ID, JobID: record.JobID, Kind: record.Kind, Repository: job.Repository, Issue: job.Issue,
			Title: record.Title, Body: record.Body, Head: record.Head, Base: record.Base, Commit: record.Commit,
			ExpectedHeadSHA: record.ExpectedHeadSHA, State: DraftPending,
		}
		s.draftOrder = append(s.draftOrder, record.ID)
		return
	}
	draft := s.drafts[record.ID]
	switch kind {
	case kindDraftEdited:
		s.jobs[draft.JobID].endPush()
		draft.Title, draft.Body, draft.State = cmp.Or(record.Title, draft.Title), record.Body, DraftPending
		draft.Reason = record.Reason
	case kindDraftDecided:
		draft.State = record.Decision
	case kindDraftSending:
		s.jobs[draft.JobID].endPush()
		draft.State, draft.Reason = DraftSending, errPushUncertain.Error()
		if record.Head == "" {
			draft.Sent, draft.SendingAt, draft.Reason = true, at, ""
		}
	case kindDraftUncertain:
		draft.State, draft.Reason = DraftUncertain, record.Reason
	case kindDraftReceipt:
		draft.State, draft.ReceiptID, draft.URL = DraftPosted, record.ReceiptID, record.URL
	}
}

func (s *serviceStore) Drafts() []Draft {
	s.mu.Lock()
	defer s.mu.Unlock()
	drafts := make([]Draft, 0, len(s.draftOrder))
	for _, id := range s.draftOrder {
		drafts = append(drafts, *s.drafts[id])
	}
	return drafts
}

func (s *serviceStore) draftRecordOf(kind string, record draftRecord) serviceRecord {
	out := s.record(kind, s.clock().UTC())
	out.Draft = &record
	return out
}

func (s *serviceStore) closeJobRecords(jobID, reason string) []serviceRecord {
	if job, ok := s.jobs[jobID]; ok && job.State == JobWaitingApproval {
		return []serviceRecord{s.jobStateRecord(jobID, JobCompleted, reason, nil)}
	}
	return nil
}

func (d Draft) Revision() string {
	sum := sha256.New()
	for _, part := range []string{string(d.State), d.Title, d.Body} {
		_, _ = sum.Write([]byte(part))
		_, _ = sum.Write([]byte{0})
	}
	return hex.EncodeToString(sum.Sum(nil))
}

func (s *serviceStore) changeable(id, revision, kind string) (*Draft, error) {
	draft, ok := s.drafts[id]
	if !ok {
		return nil, ErrUnknownDraft
	}
	if current := draft.Revision(); current != revision {
		return nil, &StaleDraftError{Expected: revision, Current: current}
	}
	job := s.jobs[draft.JobID]
	if !slices.Contains(draftSources[kind], draft.State) || job.pushStarted() || kind != kindDraftDecided && job.State != JobWaitingApproval {
		return nil, ErrDraftState
	}
	return draft, nil
}

func (s *serviceStore) EditDraft(ctx context.Context, id, revision, title, body string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(body) == "" {
		return ErrEmptyDraft
	}
	if _, err := s.changeable(id, revision, kindDraftEdited); err != nil {
		return err
	}
	return s.commit(ctx, s.draftRecordOf(kindDraftEdited, draftRecord{ID: id, Title: title, Body: body}))
}

func (s *serviceStore) DecideDraft(ctx context.Context, id, revision string, decision DraftState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	draft, err := s.changeable(id, revision, kindDraftDecided)
	if err != nil {
		return err
	}
	if decision == DraftApproved && (draft.State == DraftApproved || s.jobs[draft.JobID].State != JobWaitingApproval) {
		return ErrDraftState
	}
	records := []serviceRecord{s.draftRecordOf(kindDraftDecided, draftRecord{ID: id, Decision: decision})}
	if decision == DraftRejected {
		records = append(records, s.closeJobRecords(draft.JobID, rejectedDraft)...)
	}
	return s.commit(ctx, records...)
}

func (s *serviceStore) verifyRevision(id, revision string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.changeable(id, revision, kindDraftSending)
	return err
}

func (s *serviceStore) MarkSending(ctx context.Context, id, revision string) (*Draft, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.changeable(id, revision, kindDraftSending); err != nil {
		return nil, err
	}
	if err := s.commit(ctx, s.draftRecordOf(kindDraftSending, draftRecord{ID: id})); err != nil {
		return nil, errors.Join(err, s.releaseUnsent(context.WithoutCancel(ctx), id))
	}
	admitted := *s.drafts[id]
	return &admitted, nil
}

func (s *serviceStore) releaseUnsent(ctx context.Context, id string) error {
	if s.drafts[id].State != DraftSending {
		return nil
	}
	return s.commit(ctx, s.draftRecordOf(kindDraftUncertain, draftRecord{ID: id, Reason: unsentSend}))
}

func (s *serviceStore) markPushUncertain(ctx context.Context, draft Draft, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.drafts[draft.ID]
	if !ok {
		return ErrUnknownDraft
	}
	if expected, revision := draft.Revision(), current.Revision(); revision != expected {
		return &StaleDraftError{Expected: expected, Current: revision}
	}
	return s.commit(ctx,
		s.draftRecordOf(kindDraftSending, draftRecord{ID: draft.ID, Head: draft.Head}),
		s.draftRecordOf(kindDraftUncertain, draftRecord{ID: draft.ID, Reason: reason}),
	)
}

func (s *serviceStore) MarkUncertain(ctx context.Context, id, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.commit(ctx, s.draftRecordOf(kindDraftUncertain, draftRecord{ID: id, Reason: reason}))
}

func (s *serviceStore) MarkPosted(ctx context.Context, id string, receipt draftReceipt) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	draft, ok := s.drafts[id]
	if !ok {
		return ErrUnknownDraft
	}
	record := s.draftRecordOf(kindDraftReceipt, draftRecord{ID: id, ReceiptID: receipt.ID, URL: receipt.URL})
	if err := s.check(record); err != nil {
		return err
	}
	records := append([]serviceRecord{record}, s.closeJobRecords(draft.JobID, "")...)
	if err := s.commit(ctx, records...); err != nil {
		s.unconfirmed[id] = true
		s.holdUnconfirmed()
		return err
	}
	return nil
}

func (s *serviceStore) holdUnconfirmed() {
	for id := range s.unconfirmed {
		if draft := s.drafts[id]; draft.State != DraftPosted {
			draft.State, draft.Reason = DraftSending, receiptUnconfirmed
		}
	}
}

func (s *serviceStore) returnRefused(ctx context.Context, draft Draft, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.drafts[draft.ID]
	if !ok {
		return ErrUnknownDraft
	}
	if expected, revision := draft.Revision(), current.Revision(); revision != expected {
		return &StaleDraftError{Expected: expected, Current: revision}
	}
	return s.commit(ctx, s.draftRecordOf(kindDraftEdited, draftRecord{ID: draft.ID, Body: current.Body, Reason: reason}))
}

func (s *serviceStore) reviveDraft(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	draft := s.drafts[id]
	job := s.jobs[draft.JobID]
	unsent := draft.State == DraftPending || draft.State == DraftApproved
	if job.State != JobFailed || !unsent {
		return nil
	}
	if holder := s.issueJobs[issueKey(job.Kind, repositoryName(job.Repository), job.Issue)]; holder != job.ID {
		return s.supersede(ctx, draft, holder)
	}
	return s.commit(ctx,
		s.jobStateRecord(job.ID, JobWaitingApproval, "", nil),
		s.draftRecordOf(kindDraftEdited, draftRecord{ID: id, Body: draft.Body, Reason: job.Reason}),
	)
}

func (s *serviceStore) supersede(ctx context.Context, draft *Draft, holder string) error {
	reason := "daltoki: job " + holder + " holds the issue. You can only reject this draft"
	if draft.Reason == reason {
		return nil
	}
	return s.commit(ctx, s.draftRecordOf(kindDraftEdited, draftRecord{ID: draft.ID, Body: draft.Body, Reason: reason}))
}

func (s *serviceStore) pushRecord(jobID string, push JobPush) serviceRecord {
	record := s.record(kindJobPush, s.clock().UTC())
	record.Job = &jobRecord{ID: jobID, Branch: push.Branch, Commit: push.Commit, Started: push.Started}
	return record
}

func (s *serviceStore) RecordPush(ctx context.Context, jobID string, push JobPush) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.commit(ctx, s.pushRecord(jobID, push))
}

func (s *serviceStore) StartPush(ctx context.Context, draft Draft, push JobPush) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.changeable(draft.ID, draft.Revision(), kindDraftSending); err != nil {
		return err
	}
	push.Started = true
	err := s.commit(ctx, s.pushRecord(draft.JobID, push))
	if err != nil && s.jobs[draft.JobID].pushStarted() {
		push.Started = false
		return errors.Join(err, s.commit(context.WithoutCancel(ctx), s.pushRecord(draft.JobID, push)))
	}
	return err
}

func (s *serviceStore) FinishPush(ctx context.Context, jobID string, push JobPush) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.jobs[jobID].pushStarted() {
		return nil
	}
	return s.commit(ctx, s.pushRecord(jobID, push))
}

func (s *serviceStore) Publishable() []Draft {
	s.mu.Lock()
	defer s.mu.Unlock()
	var drafts []Draft
	for _, id := range s.draftOrder {
		draft := s.drafts[id]
		job := s.jobs[draft.JobID]
		if draft.State == DraftApproved && job.State == JobWaitingApproval && !job.pushStarted() {
			drafts = append(drafts, *draft)
		}
	}
	return drafts
}

func (s *Service) Jobs() []Job {
	if s.store == nil {
		return nil
	}
	return s.store.Jobs()
}

func (s *Service) Drafts() []Draft {
	if s.store == nil {
		return nil
	}
	return s.store.Drafts()
}

func (s *Service) EditDraft(ctx context.Context, id, revision, title, body string) error {
	if s.store == nil {
		return ErrServiceDisabled
	}
	return s.store.EditDraft(ctx, id, revision, title, body)
}

func (s *Service) DecideDraft(ctx context.Context, id, revision string, approve bool) error {
	if s.store == nil {
		return ErrServiceDisabled
	}
	decision := DraftRejected
	if approve {
		decision = DraftApproved
	}
	if err := s.store.DecideDraft(ctx, id, revision, decision); err != nil {
		return err
	}
	s.wake()
	return nil
}

func (s *Service) Resume(ctx context.Context) error {
	if s.store == nil {
		return ErrServiceDisabled
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || !s.running {
		return ErrServiceStopped
	}
	if s.store.ShutdownHeld() {
		if err := s.store.RecordControl(ctx, controlRecord{Shutdown: false}); err != nil {
			return err
		}
	}
	s.publishing = true
	s.wake()
	return nil
}

func (s *Service) publicationOpen() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || !s.publishing {
		return false
	}
	return s.store == nil || !s.store.ShutdownHeld()
}

func (s *Service) admitPublication(record func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.publishing {
		return errPublicationClosed
	}
	return record()
}

func (s *Service) admitDraft(ctx context.Context, draft Draft) (*Draft, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.publishing {
		return nil, errPublicationClosed
	}
	return s.store.MarkSending(ctx, draft.ID, draft.Revision())
}

func (s *Service) publishApproved(ctx context.Context) {
	for _, draft := range s.store.Publishable() {
		if ctx.Err() != nil {
			return
		}
		if err := s.publish(ctx, draft); err != nil && !errors.Is(err, errPublicationClosed) {
			s.deps.Logger.Error("daltoki: draft publication failed", "draft", draft.ID, "error", err)
		}
	}
}

func (s *Service) preflightPublish(ctx context.Context, draft Draft) (bool, error) {
	if err := s.checkWriteAllowed(draft.Repository); err != nil {
		return false, err
	}
	settled, err := s.reconcile(ctx, draft)
	if err != nil || settled {
		return settled, err
	}
	return false, s.store.verifyRevision(draft.ID, draft.Revision())
}

func (s *Service) prepareDraft(ctx context.Context, draft Draft) (bool, error) {
	settled, err := s.preflightPublish(ctx, draft)
	if err != nil || settled || draft.Kind != DraftPullRequest {
		return settled, err
	}
	return false, s.pushDraft(ctx, draft)
}

func publicationHeld(ctx context.Context, err error) bool {
	return ctx.Err() != nil || errors.Is(err, errPublicationClosed) ||
		errors.Is(err, github.ErrWriteLatched) ||
		errors.Is(err, ErrServiceDisabled) ||
		errors.Is(err, errWorktreesClosed)
}

func needsNewDecision(err error) bool {
	_, moved := errors.AsType[*movedBranchError](err)
	return moved || errors.Is(err, errPushRejected) || errors.Is(err, errPushUncertain) || errors.Is(err, errPullConflict)
}

func (s *Service) settleUnprepared(ctx context.Context, draft Draft, err error) error {
	settle := context.WithoutCancel(ctx)
	rejected, unresolved := errors.Is(err, errPushRejected), draft.pushUnresolved()
	switch {
	case rejected && (!unresolved || !errors.Is(err, errPushUnread)):
		reason := boundedText(err.Error(), draftReasonLimit) + ". Reject the draft, or approve it again"
		return errors.Join(err, s.store.returnRefused(settle, draft, reason))
	case !needsNewDecision(err) && (!unresolved || publicationHeld(ctx, err)):
		return err
	default:
		return errors.Join(err, s.store.markPushUncertain(settle, draft, draft.uncertainReason(err)))
	}
}

func (s *Service) publish(ctx context.Context, draft Draft) error {
	settled, err := s.prepareDraft(ctx, draft)
	if err != nil {
		return s.settleUnprepared(ctx, draft, err)
	}
	if settled {
		return nil
	}
	admitted, err := s.admitDraft(ctx, draft)
	if err != nil {
		return err
	}
	return s.settleAdmitted(ctx, *admitted)
}

func (s *Service) settleAdmitted(ctx context.Context, admitted Draft) error {
	settle := context.WithoutCancel(ctx)
	receipt, found, err := s.findPublished(ctx, admitted)
	if err == nil && !found {
		receipt, err = s.send(ctx, admitted)
	}
	if err != nil {
		return errors.Join(err, s.store.MarkUncertain(settle, admitted.ID, err.Error()))
	}
	return s.store.MarkPosted(settle, admitted.ID, receipt)
}

func (d Draft) pushIntent() PushIntent {
	return PushIntent{
		Repository:      d.Repository,
		Branch:          d.Head,
		Commit:          d.Commit,
		ExpectedHeadSHA: d.ExpectedHeadSHA,
	}
}

func (d Draft) pushUnresolved() bool {
	return strings.HasPrefix(d.Reason, errPushUncertain.Error())
}

func (d Draft) uncertainReason(err error) string {
	cause := err.Error()
	if _, moved := errors.AsType[*movedBranchError](err); moved {
		cause += ". Restore the branch and approve again, or reject the draft"
	}
	unknown := errPushUncertain.Error()
	if (d.pushUnresolved() || errors.Is(err, errPushUncertain)) && !strings.HasPrefix(cause, unknown) {
		cause = unknown + ". Last check failed: " + cause
	}
	return boundedText(cause, draftReasonLimit)
}

func (s *Service) ensurePushRecorded(ctx context.Context, job Job, push JobPush) error {
	if job.Push != nil && *job.Push == push {
		return nil
	}
	return s.admitPublication(func() error { return s.store.RecordPush(ctx, job.ID, push) })
}

func (s *Service) pushDraft(ctx context.Context, draft Draft) error {
	job, ok := s.store.Job(draft.JobID)
	if !ok || draft.Repository != job.Repository {
		return errJournalDamaged
	}
	if err := s.checkWriteAllowed(job.Repository); err != nil {
		return err
	}
	if draft.ExpectedHeadSHA != "" {
		if _, published, err := s.findPullRequest(ctx, draft); err != nil || published {
			return err
		}
	}
	push := JobPush{Branch: draft.Head, Commit: draft.Commit}
	if err := s.ensurePushRecorded(ctx, job, push); err != nil {
		return err
	}
	return s.runPush(ctx, draft, push)
}

func (s *Service) runPush(ctx context.Context, draft Draft, push JobPush) error {
	err := s.deps.Worktrees.Push(ctx, draft.pushIntent(), func() error {
		if held := s.checkWriteAllowed(draft.Repository); held != nil {
			return held
		}
		return s.admitPublication(func() error { return s.store.StartPush(ctx, draft, push) })
	})
	if err == nil || errors.Is(err, errGitNotStarted) {
		return errors.Join(err, s.store.FinishPush(context.WithoutCancel(ctx), draft.JobID, push))
	}
	return err
}

func (s *Service) send(ctx context.Context, draft Draft) (draftReceipt, error) {
	if err := ctx.Err(); err != nil {
		return draftReceipt{}, err
	}
	var receipt draftReceipt
	var err error
	switch draft.Kind {
	case DraftComment:
		var comment github.Comment
		comment, _, err = s.deps.Client.CreateComment(ctx, github.CreateCommentRequest{
			Repository: draft.Repository, Number: draft.Issue, Body: draft.publishedBody(),
		})
		receipt = draftReceipt{ID: comment.ID, URL: comment.HTMLURL}
	case DraftPullRequest:
		var pull github.PullRequest
		pull, _, err = s.deps.Client.CreatePullRequest(ctx, github.CreatePullRequestRequest{
			Repository: draft.Repository, Title: draft.Title, Body: draft.publishedBody(),
			Head: draft.Head, Base: draft.Base, Draft: true,
		})
		receipt = draftReceipt{ID: pull.ID, URL: pull.HTMLURL}
	}
	if err == nil && receipt.ID == 0 {
		err = errMissingReceipt
	}
	return receipt, err
}

func (s *Service) reconcile(ctx context.Context, draft Draft) (bool, error) {
	receipt, found, err := s.findPublished(ctx, draft)
	if err != nil || !found {
		return false, err
	}
	if !draft.Sent {
		if _, err := s.admitDraft(ctx, draft); err != nil {
			return false, err
		}
	}
	return true, s.store.MarkPosted(context.WithoutCancel(ctx), draft.ID, receipt)
}

func (s *Service) findPublished(ctx context.Context, draft Draft) (draftReceipt, bool, error) {
	if !draft.Sent && (draft.Kind != DraftPullRequest || draft.State != DraftApproved) {
		return draftReceipt{}, false, nil
	}
	if draft.Kind == DraftPullRequest {
		return s.findPullRequest(ctx, draft)
	}
	return s.findComment(ctx, draft)
}

func scanPages[T any](fetch func(next string) ([]T, string, error), match func(T) (draftReceipt, bool)) (draftReceipt, bool, error) {
	next := ""
	for range reconcilePages {
		items, following, err := fetch(next)
		if err != nil {
			return draftReceipt{}, false, fmt.Errorf("daltoki: reconcile draft: %w", err)
		}
		for _, item := range items {
			if receipt, ok := match(item); ok {
				return receipt, true, nil
			}
		}
		if following == "" {
			return draftReceipt{}, false, nil
		}
		next = following
	}
	return draftReceipt{}, false, fmt.Errorf("daltoki: reconcile draft: history exceeds %d pages", reconcilePages)
}

func (s *Service) findComment(ctx context.Context, draft Draft) (draftReceipt, bool, error) {
	marker := draftMarker(draft.ID)
	since := draft.SendingAt.Add(-pollOverlap)
	match, err := s.ownMarkedComment(ctx, marker)
	if err != nil {
		return draftReceipt{}, false, err
	}
	return scanPages(func(next string) ([]github.Comment, string, error) {
		page, meta, err := s.deps.Client.Comments(ctx, github.CommentsRequest{
			Repository: draft.Repository, Number: draft.Issue, Since: since, NextURL: next,
		})
		return page.Items, meta.NextURL, err
	}, match)
}

func (s *Service) ownMarkedComment(ctx context.Context, marker string) (func(github.Comment) (draftReceipt, bool), error) {
	login, err := s.deps.Client.BotLogin(ctx)
	if err != nil {
		return nil, fmt.Errorf("daltoki: resolve bot login: %w", err)
	}
	return func(comment github.Comment) (draftReceipt, bool) {
		return draftReceipt{ID: comment.ID, URL: comment.HTMLURL}, comment.User.Login == login && strings.Contains(comment.Body, marker)
	}, nil
}

func (d Draft) ownsBranchOf(pull github.PullRequest) bool {
	head := pull.Head.Repo.FullName
	return pull.Head.Ref == d.Head && (head == "" || strings.EqualFold(head, repositoryName(d.Repository)))
}

func pullConflict(pulls []github.PullRequest) error {
	names := make([]string, 0, len(pulls))
	for _, pull := range pulls {
		names = append(names, fmt.Sprintf("#%d %s", pull.Number, pull.HTMLURL))
	}
	return fmt.Errorf("%w: %s", errPullConflict, strings.Join(names, ", "))
}

func pullReceipt(marked, others []github.PullRequest) (draftReceipt, bool, error) {
	switch {
	case len(marked) > 1:
		return draftReceipt{}, false, pullConflict(marked)
	case len(marked) == 0 && len(others) > 0:
		return draftReceipt{}, false, pullConflict(others)
	case len(marked) == 0:
		return draftReceipt{}, false, nil
	case marked[0].ID <= 0:
		return draftReceipt{}, false, errMissingReceipt
	default:
		return draftReceipt{ID: marked[0].ID, URL: marked[0].HTMLURL}, true, nil
	}
}

func (s *Service) findPullRequest(ctx context.Context, draft Draft) (draftReceipt, bool, error) {
	if draft.ExpectedHeadSHA != "" && !validCommit(draft.ExpectedHeadSHA) {
		return draftReceipt{}, false, errors.New("daltoki: expectedHeadSha must be a valid commit SHA")
	}
	marker := draftMarker(draft.ID)
	var marked, others []github.PullRequest
	_, _, err := scanPages(func(next string) ([]github.PullRequest, string, error) {
		page, meta, err := s.deps.Client.PullRequests(ctx, github.PullRequestsRequest{
			Repository: draft.Repository, Head: draft.Head, NextURL: next,
		})
		return page.Items, meta.NextURL, err
	}, func(pull github.PullRequest) (draftReceipt, bool) {
		switch {
		case !draft.ownsBranchOf(pull):
		case strings.Contains(pull.Body, marker):
			marked = append(marked, pull)
		default:
			others = append(others, pull)
		}
		return draftReceipt{}, false
	})
	if err != nil {
		return draftReceipt{}, false, err
	}
	return pullReceipt(marked, others)
}
