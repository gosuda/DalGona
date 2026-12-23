package daltoki

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/github"
)

type latchTestServer struct {
	mu         sync.Mutex
	failStatus int
	prs        []map[string]any
	pullPosts  int
}

func newLatchTestServer(t *testing.T) (*latchTestServer, *github.Client) {
	t.Helper()
	srv := &latchTestServer{}
	mux := http.NewServeMux()
	mux.Handle("/", srv)
	mux.HandleFunc("POST /repos/octo/repo/pulls", func(w http.ResponseWriter, r *http.Request) {
		srv.mu.Lock()
		srv.pullPosts++
		srv.mu.Unlock()
		srv.ServeHTTP(w, r)
	})
	httpSrv := httptest.NewServer(mux)
	t.Cleanup(httpSrv.Close)

	client, err := github.NewClient(github.ClientConfig{
		BaseURL:      httpSrv.URL,
		Repositories: []github.Repository{{Owner: "octo", Name: "repo"}},
		Policy:       "bot",
	}, stubCredential{}, nil)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return srv, client
}

func (s *latchTestServer) setFailStatus(status int) {
	s.mu.Lock()
	s.failStatus = status
	s.mu.Unlock()
}

func (s *latchTestServer) setPRs(prs []map[string]any) {
	s.mu.Lock()
	s.prs = prs
	s.mu.Unlock()
}

func (s *latchTestServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	failStatus := s.failStatus
	prs := s.prs
	s.mu.Unlock()

	if failStatus != 0 && r.Method != http.MethodGet {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(failStatus)
		_, _ = w.Write([]byte(`{"message":"API rate limit exceeded"}`))
		return
	}

	w.Header().Set("Content-Type", "application/json")
	if strings.HasSuffix(r.URL.Path, "/pulls") && r.Method == http.MethodGet {
		raw, _ := json.Marshal(prs)
		_, _ = w.Write(raw) //nolint:gosec // test fake serves canned JSON fixtures, not user input
		return
	}
	if strings.HasSuffix(r.URL.Path, "/comments") && r.Method == http.MethodPost {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":1,"html_url":"https://github.test/c/1"}`))
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`[]`))
}

type latchedPushWorktrees struct {
	fakeWorktrees
	pushErr error
}

func (w *latchedPushWorktrees) Push(ctx context.Context, intent PushIntent, begin func() error) error {
	if w.pushErr != nil {
		return w.pushErr
	}
	return w.fakeWorktrees.Push(ctx, intent, begin)
}

func setupWaitingFixDraft(t *testing.T, svc *Service, repo github.Repository, expectedHeadSHA string) Draft {
	t.Helper()
	ctx := context.Background()
	job := &jobRecord{
		ID: "j-fix", Kind: JobFix, Repository: repositoryName(repo),
		Issue: 9, Title: "Fix", Trigger: "poll|fix", State: JobQueued,
	}
	if _, err := svc.store.accept(ctx, deliveryRecord{Source: "poll", Key: "poll|fix"}, job); err != nil {
		t.Fatalf("accept: %v", err)
	}
	limits := BudgetLimits{JobsPerDay: 5, Job: Usage{Tokens: 1000, CostUSDMicros: 1000}, Daily: Usage{Tokens: 5000, CostUSDMicros: 5000}}
	if _, _, err := svc.store.StartNext(ctx, limits); err != nil {
		t.Fatalf("StartNext: %v", err)
	}
	draftRec := &draftRecord{
		ID: "d-fix", JobID: "j-fix", Kind: DraftPullRequest, Title: "Fix #9", Body: "Fix body",
		Head: "daltoki/j-fix", Base: "main", Commit: strings.Repeat("a", 40),
		ExpectedHeadSHA: expectedHeadSHA,
	}
	if err := svc.store.Finish(ctx, "j-fix", jobOutcome{state: JobWaitingApproval, draft: draftRec}); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	rev := svc.store.drafts["d-fix"].Revision()
	if err := svc.store.DecideDraft(ctx, "d-fix", rev, DraftApproved); err != nil {
		t.Fatalf("DecideDraft: %v", err)
	}
	return svc.store.Publishable()[0]
}

func assertJobWaiting(t *testing.T, svc *Service, jobID string) {
	t.Helper()
	job, ok := svc.store.Job(jobID)
	if !ok || job.State != JobWaitingApproval {
		t.Fatalf("job state = %v (ok=%v), want JobWaitingApproval", job.State, ok)
	}
}

func TestPushFixBranchCASSettlesOnlyPublishedTarget(t *testing.T) {
	ctx := t.Context()
	remote := t.TempDir() + string(filepath.Separator)
	branch := "feature/published"
	expected := seedPRBranchRemote(t, remote, branch)
	intended := pushConcurrentCommit(t, remote, branch)
	head, err := runGit(ctx, filepath.Join(remote, "octo", "repo.git"), nil, "rev-parse", "refs/heads/"+branch)
	if err != nil || strings.TrimSpace(head) != intended {
		t.Fatalf("published head = %q, err=%v, want %s", head, err, intended)
	}

	api, client := newTasteServer(t)
	api.pr[73] = map[string]any{
		"id": 1073, "number": 73, "state": "open",
		"head": map[string]any{"ref": branch, "sha": strings.TrimSpace(head)},
	}
	trees := &fakeWorktrees{}
	deps := fakeDeps(t, t.TempDir())
	deps.Client, deps.Worktrees = client, trees
	svc := newService(t, enabledConfig(), deps)
	defer func() { _ = svc.Close(ctx) }()
	svc.publishing = true
	req := FixPushRequest{
		Repository: github.Repository{Owner: "octo", Name: "repo"}, PullRequest: 73,
		Branch: branch, Commit: intended, ExpectedRevision: expected,
	}
	if err := svc.PushFixBranchCAS(ctx, req); err != nil {
		t.Errorf("already published target: %v", err)
	}
	other := req
	other.Branch = "feature/other"
	if err := svc.PushFixBranchCAS(ctx, other); err == nil {
		t.Error("same commit on another branch settled the requested branch")
	}
	other = req
	other.Commit = strings.Repeat("c", 40)
	assertStaleRevisionError(t, svc.PushFixBranchCAS(ctx, other), intended)
	if pushes := trees.pushed(); len(pushes) != 0 {
		t.Fatalf("replayed or redirected publication: %+v", pushes)
	}
}

func publishedDraftFixture(t *testing.T) (*Service, *latchTestServer, Draft) {
	t.Helper()
	api, client := newLatchTestServer(t)
	trees := &fakeWorktrees{}
	deps := fakeDeps(t, t.TempDir())
	deps.Client, deps.Worktrees = client, trees
	svc := newService(t, enabledConfig(), deps)
	svc.publishing = true
	t.Cleanup(func() {
		_ = svc.Close(context.Background())
		api.mu.Lock()
		defer api.mu.Unlock()
		if pushes := trees.pushed(); len(pushes) != 0 || api.pullPosts != 0 {
			t.Errorf("unexpected publication: pushes=%+v PR creations=%d", pushes, api.pullPosts)
		}
	})
	repo := github.Repository{Owner: "octo", Name: "repo"}
	return svc, api, setupWaitingFixDraft(t, svc, repo, strings.Repeat("b", 40))
}

func TestDraftPublishReconcilesOnlyIntendedPullRequest(t *testing.T) {
	svc, api, draft := publishedDraftFixture(t)
	api.setPRs([]map[string]any{
		{
			"id": 1041, "number": 41, "state": "open", "html_url": "https://github.test/pull/41",
			"head": map[string]any{"ref": "daltoki/other", "sha": draft.Commit},
		},
		{
			"id": 1087, "number": 87, "state": "open", "html_url": "https://github.test/pull/87", "body": draft.publishedBody(),
			"head": map[string]any{"ref": draft.Head, "sha": draft.Commit},
			"base": map[string]any{"ref": draft.Base},
		},
	})
	if err := svc.publish(t.Context(), draft); err != nil {
		t.Fatalf("publish already landed fix: %v", err)
	}
	got := draftState(svc, draft.ID)
	if got.State != DraftPosted || got.ReceiptID != 1087 || got.URL != "https://github.test/pull/87" {
		t.Fatalf("draft = %+v, want existing PR #87 with receipt 1087", got)
	}
	if job, ok := svc.store.Job(draft.JobID); !ok || job.State != JobCompleted {
		t.Fatalf("job = %+v, want completed", job)
	}
}

type remoteHeadWorktrees struct {
	fakeWorktrees
	head    string
	readErr error
}

func (w *remoteHeadWorktrees) publishedBranchHead(context.Context, PushIntent) (string, error) {
	return w.head, w.readErr
}

func TestPushFixBranchCASRejectsMatchingPullWithMovedBranch(t *testing.T) {
	commit, moved := strings.Repeat("a", 40), strings.Repeat("c", 40)
	api, client := newTasteServer(t)
	api.pr[73] = map[string]any{
		"id": 1073, "number": 73, "state": "open",
		"head": map[string]any{"ref": "feature/published", "sha": commit},
	}
	deps := fakeDeps(t, t.TempDir())
	deps.Client, deps.Worktrees = client, &remoteHeadWorktrees{head: moved}
	svc := newService(t, enabledConfig(), deps)
	t.Cleanup(func() { _ = svc.Close(context.Background()) })
	svc.publishing = true
	err := svc.PushFixBranchCAS(t.Context(), FixPushRequest{
		Repository: github.Repository{Owner: "octo", Name: "repo"}, PullRequest: 73,
		Branch: "feature/published", Commit: commit, ExpectedRevision: strings.Repeat("b", 40),
	})
	assertStaleRevisionError(t, err, moved)
}

func TestRestartSettlesPullRequestAfterBranchDeletion(t *testing.T) {
	for _, tc := range []struct {
		name    string
		head    string
		readErr error
	}{
		{name: "deleted"},
		{name: "moved", head: strings.Repeat("c", 40)},
		{name: "unreadable", readErr: errors.New("daltoki test: the branch read failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			svc, api, draft := publishedDraftFixture(t)
			svc.deps.Worktrees = &remoteHeadWorktrees{head: tc.head, readErr: tc.readErr}
			if _, err := svc.store.MarkSending(ctx, draft.ID, draft.Revision()); err != nil {
				t.Fatalf("MarkSending: %v", err)
			}
			api.setPRs([]map[string]any{{
				"id": 1087, "number": 87, "state": "closed", "html_url": "https://github.test/pull/87", "body": draft.publishedBody(),
				"head": map[string]any{"ref": draft.Head, "sha": draft.Commit},
				"base": map[string]any{"ref": draft.Base},
			}})
			if err := svc.recoverState(ctx); err != nil {
				t.Fatalf("recoverState: %v", err)
			}
			if got := draftState(svc, draft.ID); got.State != DraftPosted || got.ReceiptID != 1087 {
				t.Fatalf("draft = %+v, want posted with receipt 1087", got)
			}
		})
	}
}

func TestPullRequestFromOtherRepositoryIsNoMatch(t *testing.T) {
	svc, api, draft := publishedDraftFixture(t)
	api.setPRs([]map[string]any{{
		"id": 1087, "number": 87, "state": "open", "html_url": "https://github.test/pull/87", "body": draft.publishedBody(),
		"head": map[string]any{"ref": draft.Head, "sha": draft.Commit, "repo": map[string]any{"full_name": "octo/other"}},
		"base": map[string]any{"ref": draft.Base},
	}})
	if receipt, found, err := svc.findPullRequest(t.Context(), draft); found || err != nil {
		t.Fatalf("lookup = %+v, %t, %v, want no match", receipt, found, err)
	}
}

func TestDraftRetryRejectsUnrelatedPullHead(t *testing.T) {
	ctx := t.Context()
	svc, api, draft := publishedDraftFixture(t)
	sent, err := svc.store.MarkSending(ctx, draft.ID, draft.Revision())
	if err != nil {
		t.Fatalf("MarkSending: %v", err)
	}
	if err := svc.store.MarkUncertain(ctx, sent.ID, "lost response"); err != nil {
		t.Fatalf("MarkUncertain: %v", err)
	}
	uncertain := draftState(svc, draft.ID)
	if err := svc.store.DecideDraft(ctx, draft.ID, uncertain.Revision(), DraftApproved); err != nil {
		t.Fatalf("approve retry: %v", err)
	}
	unrelated := strings.Repeat("c", 40)
	api.setPRs([]map[string]any{
		{
			"id": 1041, "number": 41, "state": "open",
			"head": map[string]any{"ref": "daltoki/other", "sha": draft.Commit},
		},
		{
			"id": 1087, "number": 87, "state": "open",
			"head": map[string]any{"ref": draft.Head, "sha": unrelated},
			"base": map[string]any{"ref": draft.Base},
		},
	})
	if err := svc.publish(ctx, draftState(svc, draft.ID)); !errors.Is(err, errPullConflict) {
		t.Fatalf("publish = %v, want %v", err, errPullConflict)
	}
	if got := draftState(svc, draft.ID); got.State != DraftUncertain || got.ReceiptID != 0 || !strings.Contains(got.Reason, "#87") {
		t.Fatalf("draft = %+v, want uncertain with pull request #87 in the reason", got)
	}
	assertJobWaiting(t, svc, draft.JobID)
}

func TestPushDraftWriteLatchPreservesWaitingJobState(t *testing.T) {
	ctx := context.Background()
	srv, client := newLatchTestServer(t)
	srv.setFailStatus(http.StatusTooManyRequests)

	trees := &latchedPushWorktrees{}
	deps := fakeDeps(t, t.TempDir())
	deps.Client = client
	deps.Worktrees = trees
	svc := newService(t, enabledConfig(), deps)
	defer func() { _ = svc.Close(ctx) }()
	svc.publishing = true

	repo := github.Repository{Owner: "octo", Name: "repo"}
	draft := setupWaitingFixDraft(t, svc, repo, "")

	_, latchErr := svc.UpsertTasteComment(ctx, TasteCommentRequest{
		Repository: repo, PullRequest: 9, Body: "Trigger latch.",
	})
	if latchErr == nil {
		t.Fatal("expected rate-limit error to trip WriteLatch")
	}
	srv.mu.Lock()
	srv.failStatus = 0
	srv.mu.Unlock()

	err := svc.pushDraft(ctx, draft)
	if !errors.Is(err, github.ErrWriteLatched) {
		t.Fatalf("pushDraft while latched err = %v, want ErrWriteLatched", err)
	}
	if len(trees.pushed()) != 0 {
		t.Fatalf("pushed = %d while latched, want 0", len(trees.pushed()))
	}
	assertJobWaiting(t, svc, draft.JobID)

	svc.ClearWriteLatch()
	trees.pushErr = &github.WriteLatchedError{Latch: github.WriteLatchState{Host: "127.0.0.1"}}
	if err := svc.pushDraft(ctx, draft); !errors.Is(err, github.ErrWriteLatched) {
		t.Fatalf("pushDraft with latched worktree err = %v, want ErrWriteLatched", err)
	}
	assertJobWaiting(t, svc, draft.JobID)

	trees.pushErr = nil
	if err := svc.pushDraft(ctx, draft); err != nil {
		t.Fatalf("pushDraft retry after ClearWriteLatch: %v", err)
	}
	if len(trees.pushed()) != 1 {
		t.Fatalf("pushed = %d after retry, want 1", len(trees.pushed()))
	}
}

func TestPushDraftRejectsDisallowedRepositoryBeforePush(t *testing.T) {
	ctx := context.Background()
	_, client := newLatchTestServer(t)
	trees := &fakeWorktrees{}
	deps := fakeDeps(t, t.TempDir())
	deps.Client = client
	deps.Worktrees = trees
	svc := newService(t, enabledConfig(), deps)
	defer func() { _ = svc.Close(ctx) }()
	svc.publishing = true

	disallowed := github.Repository{Owner: "other", Name: "forbidden"}
	draft := setupWaitingFixDraft(t, svc, disallowed, "")

	err := svc.pushDraft(ctx, draft)
	if err == nil || !strings.Contains(err.Error(), "not allowlisted") {
		t.Fatalf("pushDraft disallowed repo err = %v, want not allowlisted", err)
	}
	if len(trees.pushed()) != 0 {
		t.Fatalf("pushed = %d for disallowed repo, want 0", len(trees.pushed()))
	}
	job, ok := svc.store.Job(draft.JobID)
	if !ok || job.State != JobWaitingApproval {
		t.Fatalf("job state = %v (ok=%v), want JobWaitingApproval", job.State, ok)
	}
}

func TestPushDraftRefusesUnmarkedPullRequestWithoutPushing(t *testing.T) {
	ctx := context.Background()
	expectedHead := strings.Repeat("a", 40)
	concurrentHead := strings.Repeat("b", 40)

	srv, client := newLatchTestServer(t)
	srv.setPRs([]map[string]any{
		{
			"id":     99,
			"number": 99,
			"state":  "open",
			"head":   map[string]any{"ref": "daltoki/j-fix", "sha": concurrentHead},
		},
	})

	trees := &fakeWorktrees{}
	deps := fakeDeps(t, t.TempDir())
	deps.Client = client
	deps.Worktrees = trees
	svc := newService(t, enabledConfig(), deps)
	defer func() { _ = svc.Close(ctx) }()
	svc.publishing = true

	repo := github.Repository{Owner: "octo", Name: "repo"}
	draft := setupWaitingFixDraft(t, svc, repo, expectedHead)

	err := svc.pushDraft(ctx, draft)
	if !errors.Is(err, errPullConflict) || !strings.Contains(err.Error(), "#99") {
		t.Fatalf("pushDraft with an unmarked pull request = %v, want %v naming #99", err, errPullConflict)
	}
	if len(trees.pushed()) != 0 {
		t.Fatalf("pushed = %d on stale PR head, want 0", len(trees.pushed()))
	}
	job, _ := svc.store.Job(draft.JobID)
	if job.State != JobWaitingApproval {
		t.Fatalf("job state = %v, want JobWaitingApproval", job.State)
	}
}
