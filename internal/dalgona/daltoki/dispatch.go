package daltoki

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/scripthost"
	"github.com/gosuda/dalgona/internal/dalgona/github"
	model "github.com/gosuda/dalgona/llm"
)

const (
	dispatchPeriod    = 30 * time.Second
	draftBodyLimit    = 60000
	pullTitleLimit    = 256
	workflowsDir      = ".github/workflows/"
	interruptedRun    = "daltoki: run was interrupted"
	interruptedSend   = "daltoki: send was interrupted"
	rejectedDraft     = "daltoki: draft was rejected"
	maxJobAttempts    = 5
	jobRetryDelay     = time.Minute
	maxJobRetryDelay  = time.Hour
	triageInstruction = "Triage the GitHub issue below in this checkout against SOUL.md, INVARIANTS.md, and TASTE.md. " +
		"Read the code it concerns and do not change any file or mutate GitHub state. " +
		"Classify scope as in_scope, needs_clarification, or out_of_scope, or reply with the maintainer comment text naming likely cause, affected files, and next step."
	planInstruction = "Investigate the GitHub issue below in this checkout. Do not change any file. " +
		"Name the root cause and the smallest change that fixes it, with the files and functions to edit."
	fixInstruction = "Fix the GitHub issue below in this checkout with the smallest correct change, " +
		"following the plan. Add or update a test that fails without the fix. Do not edit files under " +
		".github/workflows. Finish with a short pull request description of the change."
)

type jobOutcome struct {
	state    JobState
	reason   string
	usage    Usage
	draft    *draftRecord
	attempts int
	retryAt  time.Time
	review   keptReview
}

var errHeadMoved = errors.New("daltoki: the pull request head moved after the review")

type keptReview struct {
	Body string
	Head string
}

type unsavedOutcome struct {
	job     string
	outcome jobOutcome
}

func (s *serviceStore) Finish(ctx context.Context, id string, outcome jobOutcome) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(); err != nil {
		return err
	}
	if job, ok := s.jobs[id]; ok && job.State != JobRunning {
		return nil
	}
	var records []serviceRecord
	if outcome.draft != nil && s.drafts[outcome.draft.ID] == nil {
		records = append(records, s.draftRecordOf(kindDraftCreated, *outcome.draft))
	}
	usage := outcome.usage
	record := s.jobStateRecord(id, outcome.state, outcome.reason, &usage)
	record.Job.Attempts, record.Job.RetryAt = outcome.attempts, outcome.retryAt
	record.Job.Review, record.Job.ReviewHead = outcome.review.Body, outcome.review.Head
	records = append(records, record)
	return s.commit(ctx, records...)
}

func (s *Service) wake() {
	select {
	case s.wakeup <- struct{}{}:
	default:
	}
}

func (s *Service) budgetLimits() BudgetLimits {
	return BudgetLimits{
		JobsPerDay: s.cfg.JobsPerDay,
		Job:        Usage{Tokens: int64(s.cfg.JobTokenLimit), CostUSDMicros: s.cfg.JobCostLimitUSDMicros},
		Daily:      Usage{Tokens: int64(s.cfg.DailyTokenLimit), CostUSDMicros: s.cfg.DailyCostLimitUSDMicros},
	}
}

func (s *Service) dispatchLoop(ctx context.Context) {
	ticker := time.NewTicker(dispatchPeriod)
	defer ticker.Stop()
	for {
		s.storeUnsaved(ctx)
		s.startQueued(ctx)
		if s.publicationOpen() {
			s.publishApproved(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wakeup:
		case <-ticker.C:
		}
	}
}

func (s *Service) takeSlot() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.active >= s.cfg.Concurrency {
		return false
	}
	s.active++
	return true
}

func (s *Service) releaseSlot() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.active--
}

func (s *Service) startQueued(ctx context.Context) {
	for ctx.Err() == nil && s.takeSlot() {
		job, started, err := s.store.StartNext(ctx, s.budgetLimits())
		if err != nil {
			s.deps.Logger.Error("daltoki: job dispatch failed", "error", err)
		}
		if !started {
			s.releaseSlot()
			return
		}
		s.workers.Add(1)
		go s.runJob(ctx, job)
	}
}

func (s *Service) runJob(ctx context.Context, job Job) {
	defer s.workers.Done()
	defer s.wake()
	defer s.releaseSlot()
	outcome := s.execute(ctx, job)
	if outcome.state != JobUncertain {
		s.discard(ctx, job)
	}
	s.finish(ctx, unsavedOutcome{job: job.ID, outcome: outcome})
}

func (s *Service) finish(ctx context.Context, finished unsavedOutcome) {
	err := s.store.Finish(context.WithoutCancel(ctx), finished.job, finished.outcome)
	if err == nil {
		return
	}
	s.deps.Logger.Error("daltoki: job outcome was not recorded", "job", finished.job, "error", err)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unsaved = append(s.unsaved, finished)
}

func (s *Service) storeUnsaved(ctx context.Context) {
	s.mu.Lock()
	unsaved := s.unsaved
	s.unsaved = nil
	s.mu.Unlock()
	for _, finished := range unsaved {
		s.finish(ctx, finished)
	}
}

func (s *Service) settle(ctx context.Context, job Job, usage Usage, err error) jobOutcome {
	if ctx.Err() != nil || s.isClosed() {
		return jobOutcome{state: JobUncertain, reason: interruptedRun, usage: usage}
	}
	outcome := jobOutcome{state: JobFailed, reason: err.Error(), usage: usage, attempts: job.Attempts + 1}
	if definiteFailure(err) || outcome.attempts >= maxJobAttempts {
		return outcome
	}
	outcome.state, outcome.retryAt = JobQueued, retryTime(s.store.clock().UTC(), outcome.attempts, err)
	return outcome
}

type definiteError struct{ error }

func (e definiteError) Unwrap() error {
	return e.error
}

var definiteStatuses = []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusGone, http.StatusUnprocessableEntity}

func definiteFailure(err error) bool {
	if _, marked := errors.AsType[definiteError](err); marked || errors.Is(err, errJobBudget) {
		return true
	}
	api, ok := errors.AsType[*github.APIError](err)
	return ok && slices.Contains(definiteStatuses, api.Status) && !api.Throttled()
}

func retryTime(now time.Time, attempts int, err error) time.Time {
	delay := jobRetryDelay << (attempts - 1)
	at := now.Add(delay)
	if reset := rateLimitReset(err); reset.After(at) {
		at = reset
	}
	if latest := now.Add(maxJobRetryDelay); at.After(latest) {
		at = latest
	}
	return at
}

func rateLimitReset(err error) time.Time {
	if latched, ok := errors.AsType[*github.WriteLatchedError](err); ok {
		return latched.Latch.RetryAt
	}
	if api, ok := errors.AsType[*github.APIError](err); ok && (api.RateLimited || api.Status == http.StatusTooManyRequests) {
		return api.RetryAt
	}
	return time.Time{}
}

func fixBranch(job string) string {
	return "daltoki/" + job
}

func (s *Service) execute(ctx context.Context, job Job) jobOutcome {
	if job.Review.Body != "" {
		return s.postReview(ctx, job, job.Usage, job.Review)
	}
	request, graph, err := s.prepareJobExecution(ctx, job)
	if err != nil {
		return s.settle(ctx, job, job.Usage, err)
	}
	tree, err := s.deps.Worktrees.Prepare(ctx, request)
	if err != nil {
		return s.settle(ctx, job, job.Usage, err)
	}
	if job.Kind == JobTriage {
		if _, err = LoadCharter(tree.Dir); err != nil {
			return s.settle(ctx, job, job.Usage, definiteError{err})
		}
	}
	result, err := s.deps.Graphs.Run(ctx, GraphRun{
		JobID: job.ID, Graph: graph, Workspace: tree.Dir, Model: s.cfg.Model,
		Limit: s.budgetLimits().Job, Spent: job.Usage,
		UntrustedWorkspace: job.Kind == JobTaste,
		Thread: func(ctx context.Context, node, thread string) error {
			return s.store.RecordThread(ctx, job.ID, node, thread)
		},
		Changes: s.deps.Worktrees.Changes,
	})
	if err != nil {
		return s.settle(ctx, job, result.Usage, err)
	}
	return s.settleJobOutcome(ctx, job, tree, request.HeadSHA, result)
}

func (s *Service) prepareJobExecution(ctx context.Context, job Job) (WorktreeRequest, scripthost.Graph, error) {
	if job.Kind == JobTaste {
		return s.prepareTasteJob(ctx, job)
	}
	info, _, err := s.deps.Client.Repository(ctx, job.Repository)
	if err != nil {
		return WorktreeRequest{}, scripthost.Graph{}, fmt.Errorf("daltoki: read repository: %w", err)
	}
	request := WorktreeRequest{JobID: job.ID, Repository: job.Repository, Base: info.DefaultBranch}
	if job.Kind == JobFix {
		request.Branch = fixBranch(job.ID)
	}
	graph, err := jobGraph(job, s.cfg.Profile)
	if err != nil {
		return WorktreeRequest{}, scripthost.Graph{}, err
	}
	return request, graph, nil
}

func (s *Service) prepareTasteJob(ctx context.Context, job Job) (WorktreeRequest, scripthost.Graph, error) {
	resolved, err := s.hydrateTasteReview(ctx, TasteReviewRequest{Repository: job.Repository, PullRequest: job.Issue})
	if err != nil {
		return WorktreeRequest{}, scripthost.Graph{}, err
	}
	resolved.Title = cmp.Or(resolved.Title, job.Title)
	resolved.Body = cmp.Or(resolved.Body, job.Body)
	return tasteWorktreeRequest(job.ID, resolved), tasteReviewGraph(resolved), nil
}

func (s *Service) settleJobOutcome(ctx context.Context, job Job, tree Worktree, head string, result GraphResult) jobOutcome {
	switch job.Kind {
	case JobTriage:
		return s.triaged(job, result)
	case JobTaste:
		return s.tasted(ctx, job, head, result)
	case JobFix:
		return s.fixed(ctx, job, tree, result)
	default:
		return jobOutcome{state: JobFailed, reason: "daltoki: unsupported job kind", usage: result.Usage}
	}
}

func issueBrief(job Job) string {
	return "\n\nIssue: " + repositoryName(job.Repository) + "#" + strconv.FormatInt(job.Issue, 10) +
		"\nTitle: " + job.Title + "\n\n" + job.Body
}

func jobGraph(job Job, profile string) (scripthost.Graph, error) {
	brief := issueBrief(job)
	switch job.Kind {
	case JobTriage:
		return scripthost.Graph{Nodes: []scripthost.Node{{ID: "triage", Prompt: triageInstruction + brief}}}, nil
	case JobFix:
		plan, err := BuildFixGraph(brief, profile)
		return plan.Graph, err
	case JobTaste:
		return scripthost.Graph{}, fmt.Errorf("daltoki: unsupported job kind %q", job.Kind)
	default:
		return scripthost.Graph{}, fmt.Errorf("daltoki: unsupported job kind %q", job.Kind)
	}
}

func (s *Service) discard(ctx context.Context, job Job) {
	if err := s.deps.Worktrees.Remove(context.WithoutCancel(ctx), job.Repository, job.ID); err != nil {
		s.deps.Logger.Warn("daltoki: worktree was not removed", "job", job.ID, "error", err)
	}
}

func (s *Service) triaged(job Job, result GraphResult) jobOutcome {
	reply := boundedText(strings.TrimSpace(result.Final), draftBodyLimit)
	if reply == "" {
		return jobOutcome{state: JobFailed, reason: "daltoki: triage produced no reply", usage: result.Usage}
	}
	if eval, err := ParseScopeVerdict(reply); err == nil {
		reply = FormatScopeDraft(eval)
	}
	draft := &draftRecord{ID: draftID(job.ID), JobID: job.ID, Kind: DraftComment, Body: reply}
	return jobOutcome{state: JobWaitingApproval, usage: result.Usage, draft: draft}
}

func (s *Service) tasted(ctx context.Context, job Job, head string, result GraphResult) jobOutcome {
	body, err := formatTasteResult(job.Issue, result.Final)
	if err != nil {
		return jobOutcome{state: JobFailed, reason: err.Error(), usage: result.Usage}
	}
	review := keptReview{Body: body + "\n\nReviewed commit: `" + head + "`", Head: head}
	return s.postReview(ctx, job, result.Usage, review)
}

func (s *Service) postReview(ctx context.Context, job Job, usage Usage, review keptReview) jobOutcome {
	current, err := s.sendReview(ctx, job, review)
	if err == nil {
		return jobOutcome{state: JobCompleted, usage: usage}
	}
	outcome := s.settle(ctx, job, usage, err)
	outcome.review = review
	if errors.Is(err, errHeadMoved) {
		outcome.review = keptReview{Head: current}
	}
	return outcome
}

func (s *Service) sendReview(ctx context.Context, job Job, review keptReview) (string, error) {
	pr, _, err := s.deps.Client.PullRequest(ctx, job.Repository, job.Issue)
	if err != nil {
		return "", fmt.Errorf("daltoki: read pull request head: %w", err)
	}
	if pr.Head.SHA != review.Head {
		return pr.Head.SHA, errHeadMoved
	}
	_, err = s.UpsertTasteComment(ctx, TasteCommentRequest{
		Repository: job.Repository, PullRequest: job.Issue, Body: review.Body,
	})
	return review.Head, err
}

func isWorkflowPath(raw string) bool {
	normalized := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	cleaned := strings.TrimPrefix(path.Clean(normalized), "./")
	lower := strings.ToLower(cleaned)
	return lower == ".github/workflows" || strings.HasPrefix(lower, workflowsDir)
}

func workflowChange(changes map[string]string) (string, bool) {
	for _, changed := range slices.Sorted(maps.Keys(changes)) {
		if isWorkflowPath(changed) {
			return changed, true
		}
	}
	return "", false
}

func verifyFixTaste(result GraphResult) error {
	raw, hasNode := result.Outputs["taste-verify"]
	if hasNode {
		audit, err := ParseTasteVerifyOutput(raw)
		if err != nil {
			return err
		}
		if audit.Verdict != TastePass {
			return fmt.Errorf("daltoki: taste-verify failed: %s", audit.Summary)
		}
		return nil
	}
	if audit, err := ParseTasteVerifyOutput(result.Final); err == nil && audit.Verdict != TastePass {
		return fmt.Errorf("daltoki: taste-verify failed: %s", audit.Summary)
	}
	return nil
}

func fixSummaryText(result GraphResult) string {
	if fixOut := strings.TrimSpace(result.Outputs["fix"]); fixOut != "" {
		return boundedText(fixOut, draftBodyLimit)
	}
	return boundedText(strings.TrimSpace(result.Final), draftBodyLimit)
}

func (s *Service) fixed(ctx context.Context, job Job, tree Worktree, result GraphResult) jobOutcome {
	changes, err := s.deps.Worktrees.Changes(ctx, tree.Dir)
	if err != nil {
		return s.settle(ctx, job, result.Usage, err)
	}
	if len(changes) == 0 {
		return jobOutcome{state: JobCompleted, reason: "daltoki: fix produced no change", usage: result.Usage}
	}
	if wfPath, touched := workflowChange(changes); touched {
		return jobOutcome{state: JobFailed, reason: "daltoki: fix changes workflow file " + wfPath, usage: result.Usage}
	}
	if tasteErr := verifyFixTaste(result); tasteErr != nil {
		return jobOutcome{state: JobFailed, reason: tasteErr.Error(), usage: result.Usage}
	}
	issue := "#" + strconv.FormatInt(job.Issue, 10)
	commit, err := s.deps.Worktrees.Commit(ctx, tree.Dir, "Fix "+issue+": "+job.Title)
	if err != nil {
		return s.settle(ctx, job, result.Usage, err)
	}
	summary := fixSummaryText(result)
	draft := &draftRecord{
		ID: draftID(job.ID), JobID: job.ID, Kind: DraftPullRequest,
		Title: boundedText("Fix "+issue+": "+job.Title, pullTitleLimit),
		Body:  strings.TrimSpace(summary + "\n\nFixes " + issue),
		Head:  tree.Branch, Base: tree.Base, Commit: commit,
	}
	return jobOutcome{state: JobWaitingApproval, usage: result.Usage, draft: draft}
}

func (s *Service) recoverState(ctx context.Context) error {
	for _, job := range s.store.Jobs() {
		if err := s.recoverJob(ctx, job); err != nil {
			return err
		}
	}
	for _, draft := range s.store.Drafts() {
		if err := s.recoverDraft(ctx, draft); err != nil {
			return err
		}
	}
	for _, draft := range s.store.Drafts() {
		if draft.State != DraftUncertain {
			continue
		}
		if _, err := s.reconcile(ctx, draft); err != nil {
			s.deps.Logger.Warn("daltoki: uncertain draft is not reconciled yet", "draft", draft.ID, "error", err)
		}
	}
	return nil
}

func (s *Service) recoverDraft(ctx context.Context, draft Draft) error {
	switch draft.State {
	case DraftSending:
		reason := interruptedSend
		if draft.pushUnresolved() {
			reason = draft.Reason
		}
		return s.store.MarkUncertain(ctx, draft.ID, reason)
	case DraftPending:
		return s.store.reviveDraft(ctx, draft.ID)
	case DraftPosted:
		return s.completeDecidedJob(ctx, draft.JobID, "")
	case DraftRejected:
		return s.completeDecidedJob(ctx, draft.JobID, rejectedDraft)
	case DraftApproved:
		return s.recoverApproved(ctx, draft)
	case DraftUncertain:
		return nil
	}
	return nil
}

func (s *Service) recoverApproved(ctx context.Context, draft Draft) error {
	if job, ok := s.store.Job(draft.JobID); ok && job.pushStarted() {
		return s.store.markPushUncertain(ctx, draft, errPushUncertain.Error())
	}
	return s.store.reviveDraft(ctx, draft.ID)
}

func (s *Service) completeDecidedJob(ctx context.Context, id, reason string) error {
	if job, ok := s.store.Job(id); !ok || job.State != JobWaitingApproval {
		return nil
	}
	return s.store.MoveJob(ctx, id, JobCompleted, reason, nil)
}

func (s *Service) recoverJob(ctx context.Context, job Job) error {
	if job.State == JobRunning {
		usage := s.reclaimJobThreads(ctx, job)
		if s.store.hasDraft(draftID(job.ID)) {
			return s.store.MoveJob(ctx, job.ID, JobWaitingApproval, "", &usage)
		}
		if err := s.store.MoveJob(ctx, job.ID, JobUncertain, interruptedRun, &usage); err != nil {
			return err
		}
		job.State = JobUncertain
	}
	if job.State != JobUncertain {
		return nil
	}
	return s.store.MoveJob(ctx, job.ID, JobQueued, "", nil)
}

type threadReclaimer interface {
	ReclaimThread(ctx context.Context, threadID string) (Usage, error)
}

func (s *Service) reclaimJobThreads(ctx context.Context, job Job) Usage {
	usage := job.Usage
	reclaimer := s.reclaimer
	if reclaimer == nil && s.host != nil {
		reclaimer = hostReclaimer{host: s.host}
	}
	if reclaimer == nil {
		return usage
	}
	for _, recorded := range job.Threads[job.runThreads:] {
		reclaimed, err := reclaimer.ReclaimThread(ctx, recorded.Thread)
		if err != nil {
			s.deps.Logger.Warn("daltoki: recovered thread was not reconciled", "job", job.ID, "thread", recorded.Thread, "error", err)
			continue
		}
		usage = usage.plus(reclaimed)
	}
	return usage
}

type hostReclaimer struct {
	host *agent.Host
}

func (r hostReclaimer) ReclaimThread(ctx context.Context, threadID string) (Usage, error) {
	thread, err := r.host.Resume(ctx, threadID)
	if err != nil {
		return Usage{}, err
	}
	defer func() { _ = thread.Close() }()
	thread.Interrupt()
	records, state, err := thread.Records()
	if err != nil {
		return Usage{}, err
	}
	price, priced := r.host.PriceOf(state.Model)
	if !priced {
		return Usage{}, fmt.Errorf("model %s has no price, so its cost budget cannot be enforced", state.Model)
	}
	return threadUsage(records, price), nil
}

func threadUsage(records []event.Seqd, price model.Price) Usage {
	var used Usage
	for i := range records {
		message, ok := records[i].Event.(event.AssistantMessage)
		if !ok {
			continue
		}
		used = used.plus(usageOf(price, message.Usage))
	}
	return used
}
