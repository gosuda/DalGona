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

func commitChain(t *testing.T, ctx context.Context, trees *Worktrees, repo github.Repository) (string, string, string) {
	t.Helper()
	tree, err := trees.Prepare(ctx, WorktreeRequest{JobID: "j-chain", Repository: repo, Base: "main", Branch: "daltoki/j-chain"})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	writeFile(t, filepath.Join(tree.Dir, "step.txt"), "A1\n")
	a1, err := trees.Commit(ctx, tree.Dir, "commit A1")
	if err != nil {
		t.Fatalf("Commit A1: %v", err)
	}
	writeFile(t, filepath.Join(tree.Dir, "step.txt"), "A2\n")
	a2, err := trees.Commit(ctx, tree.Dir, "commit A2")
	if err != nil {
		t.Fatalf("Commit A2: %v", err)
	}
	writeFile(t, filepath.Join(tree.Dir, "step.txt"), "B\n")
	b, err := trees.Commit(ctx, tree.Dir, "commit B")
	if err != nil {
		t.Fatalf("Commit B: %v", err)
	}
	return a1, a2, b
}

func remoteRefSHA(t *testing.T, ctx context.Context, bare, branch string) string {
	t.Helper()
	out, err := runGit(ctx, bare, nil, "rev-parse", "refs/heads/"+branch)
	if err != nil {
		t.Fatalf("rev-parse %s: %v", branch, err)
	}
	return strings.TrimSpace(out)
}

func TestPublishRejectsConcurrentAncestorBranchCreationWithoutCreatingPR(t *testing.T) {
	ctx := context.Background()
	remoteBase := t.TempDir() + string(filepath.Separator)
	seedRemote(t, remoteBase)
	bare := filepath.Join(remoteBase, "octo", "repo.git")
	repo := github.Repository{Owner: "octo", Name: "repo"}
	trees := NewWorktrees(t.TempDir(), remoteBase, nil)
	a1, _, b := commitChain(t, ctx, trees, repo)

	srv, client := newPublishProbeServer(t)
	deps := fakeDeps(t, t.TempDir())
	deps.Client = client
	deps.Worktrees = trees
	svc := newService(t, enabledConfig(), deps)
	defer func() { _ = svc.Close(ctx) }()
	svc.publishing = true

	draft := setupWaitingFixDraftWithCommit(t, svc, repo, b, "")
	mirror := trees.mirror(repo)
	trees.afterHeadCheck = func(intent PushIntent) {
		if _, err := runGit(ctx, mirror, nil, "push", "--quiet", bare, a1+":refs/heads/"+intent.Branch); err != nil {
			t.Errorf("competing ancestor push: %v", err)
		}
	}

	err := svc.publish(ctx, draft)
	var stale *StaleDraftError
	if !errors.As(err, &stale) || stale.Expected != "" || stale.Current != a1 {
		t.Fatalf("publish race err = %v, want StaleDraftError(\"\", %s)", err, a1)
	}
	if got := remoteRefSHA(t, ctx, bare, draft.Head); got != a1 {
		t.Fatalf("remote head = %s, want competing ancestor %s", got, a1)
	}
	if srv.createdPRs() != 0 {
		t.Fatalf("created PRs = %d, want 0", srv.createdPRs())
	}
	assertJobWaiting(t, svc, draft.JobID)
}

type pushFixture struct {
	ctx   context.Context
	trees *Worktrees
	repo  github.Repository
	bare  string
	a1    string
	a2    string
	b     string
}

func TestWorktreesPushLeaseRetryAndNoHistoryRewrite(t *testing.T) {
	ctx := context.Background()
	remoteBase := t.TempDir() + string(filepath.Separator)
	seedRemote(t, remoteBase)
	bare := filepath.Join(remoteBase, "octo", "repo.git")
	repo := github.Repository{Owner: "octo", Name: "repo"}
	trees := NewWorktrees(t.TempDir(), remoteBase, nil)
	a1, a2, b := commitChain(t, ctx, trees, repo)

	fx := pushFixture{ctx: ctx, trees: trees, repo: repo, bare: bare, a1: a1, a2: a2, b: b}
	assertFreshPushRetry(t, fx)
	assertStaleAncestorRejected(t, fx)
	assertValidRetryAndRewriteRejection(t, fx)
}

func assertFreshPushRetry(t *testing.T, fx pushFixture) {
	t.Helper()
	if err := fx.trees.Push(fx.ctx, PushIntent{Repository: fx.repo, Branch: "daltoki/fresh", Commit: fx.a1}); err != nil {
		t.Fatalf("initial Push: %v", err)
	}
	if got := remoteRefSHA(t, fx.ctx, fx.bare, "daltoki/fresh"); got != fx.a1 {
		t.Fatalf("fresh head = %s, want %s", got, fx.a1)
	}
	if err := fx.trees.Push(fx.ctx, PushIntent{Repository: fx.repo, Branch: "daltoki/fresh", Commit: fx.a1}); err != nil {
		t.Fatalf("identical retry Push: %v", err)
	}
}

func assertStaleAncestorRejected(t *testing.T, fx pushFixture) {
	t.Helper()
	mirror := fx.trees.mirror(fx.repo)
	fx.trees.afterHeadCheck = func(intent PushIntent) {
		_, _ = runGit(fx.ctx, mirror, nil, "push", "--quiet", fx.bare, fx.a2+":refs/heads/"+intent.Branch)
	}
	err := fx.trees.Push(fx.ctx, PushIntent{Repository: fx.repo, Branch: "daltoki/fresh", Commit: fx.b, ExpectedHeadSHA: fx.a1})
	var stale *StaleDraftError
	if !errors.As(err, &stale) || stale.Expected != fx.a1 || stale.Current != fx.a2 {
		t.Fatalf("moved ancestor err = %v, want StaleDraftError(%s, %s)", err, fx.a1, fx.a2)
	}
	fx.trees.afterHeadCheck = nil
	if got := remoteRefSHA(t, fx.ctx, fx.bare, "daltoki/fresh"); got != fx.a2 {
		t.Fatalf("head after rejected update = %s, want %s", got, fx.a2)
	}
}

func assertValidRetryAndRewriteRejection(t *testing.T, fx pushFixture) {
	t.Helper()
	if err := fx.trees.Push(fx.ctx, PushIntent{Repository: fx.repo, Branch: "daltoki/fresh", Commit: fx.b, ExpectedHeadSHA: fx.a2}); err != nil {
		t.Fatalf("valid fast-forward Push: %v", err)
	}
	if err := fx.trees.Push(fx.ctx, PushIntent{Repository: fx.repo, Branch: "daltoki/fresh", Commit: fx.b, ExpectedHeadSHA: fx.a2}); err != nil {
		t.Fatalf("settled retry Push: %v", err)
	}
	if err := fx.trees.Push(fx.ctx, PushIntent{Repository: fx.repo, Branch: "daltoki/fresh", Commit: fx.a1, ExpectedHeadSHA: fx.b}); err == nil {
		t.Fatal("non-fast-forward history rewrite succeeded")
	}
	if got := remoteRefSHA(t, fx.ctx, fx.bare, "daltoki/fresh"); got != fx.b {
		t.Fatalf("head after refused rewrite = %s, want %s", got, fx.b)
	}
}

type publishProbeServer struct {
	mu              sync.Mutex
	failGetComments bool
	failGetPulls    bool
	onLookup        func()
	comments        []map[string]any
	pulls           []map[string]any
	postComments    int
	postPulls       int
}

func newPublishProbeServer(t *testing.T) (*publishProbeServer, *github.Client) {
	t.Helper()
	srv := &publishProbeServer{}
	httpSrv := httptest.NewServer(srv)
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

func (s *publishProbeServer) createdPRs() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.postPulls
}

func (s *publishProbeServer) createdComments() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.postComments
}

func (s *publishProbeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == "/app" {
		_, _ = w.Write([]byte(`{"slug":"daltoki"}`))
		return
	}
	s.recordPost(r)
	if strings.HasSuffix(r.URL.Path, "/comments") && r.Method == http.MethodGet {
		s.serveCommentLookup(w)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/pulls") && r.Method == http.MethodGet {
		s.servePullLookup(w)
		return
	}
	if r.Method == http.MethodPost {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":77,"number":77,"html_url":"https://github.test/item/77"}`))
		return
	}
	_, _ = w.Write([]byte(`[]`))
}

func (s *publishProbeServer) recordPost(r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.HasSuffix(r.URL.Path, "/comments") && r.Method == http.MethodPost {
		s.postComments++
	}
	if strings.HasSuffix(r.URL.Path, "/pulls") && r.Method == http.MethodPost {
		s.postPulls++
	}
}

type publishLookupState struct {
	hook         func()
	failComments bool
	failPulls    bool
	comments     []map[string]any
	pulls        []map[string]any
}

func (s *publishProbeServer) lookupState() publishLookupState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return publishLookupState{
		hook: s.onLookup, failComments: s.failGetComments, failPulls: s.failGetPulls,
		comments: s.comments, pulls: s.pulls,
	}
}

func (s *publishProbeServer) serveCommentLookup(w http.ResponseWriter) {
	state := s.lookupState()
	if state.hook != nil {
		state.hook()
	}
	if state.failComments {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"message":"upstream lookup failure"}`))
		return
	}
	raw, _ := json.Marshal(state.comments)
	_, _ = w.Write(raw)
}

func (s *publishProbeServer) servePullLookup(w http.ResponseWriter) {
	state := s.lookupState()
	if state.hook != nil {
		state.hook()
	}
	if state.failPulls {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"message":"upstream pulls failure"}`))
		return
	}
	raw, _ := json.Marshal(state.pulls)
	_, _ = w.Write(raw)
}

func setupWaitingFixDraftWithCommit(t *testing.T, svc *Service, repo github.Repository, commit, expectedHeadSHA string) Draft {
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
		Head: "daltoki/j-fix", Base: "main", Commit: commit, ExpectedHeadSHA: expectedHeadSHA,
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

func setupWaitingCommentDraft(t *testing.T, svc *Service, repo github.Repository) Draft {
	t.Helper()
	ctx := context.Background()
	job := &jobRecord{
		ID: "j-c", Kind: JobTriage, Repository: repositoryName(repo),
		Issue: 5, Title: "Triage", Trigger: "poll|c", State: JobQueued,
	}
	if _, err := svc.store.accept(ctx, deliveryRecord{Source: "poll", Key: "poll|c"}, job); err != nil {
		t.Fatalf("accept: %v", err)
	}
	limits := BudgetLimits{JobsPerDay: 5, Job: Usage{Tokens: 1000, CostUSDMicros: 1000}, Daily: Usage{Tokens: 5000, CostUSDMicros: 5000}}
	if _, _, err := svc.store.StartNext(ctx, limits); err != nil {
		t.Fatalf("StartNext: %v", err)
	}
	draftRec := &draftRecord{ID: "d-c", JobID: "j-c", Kind: DraftComment, Body: "Triage summary"}
	if err := svc.store.Finish(ctx, "j-c", jobOutcome{state: JobWaitingApproval, draft: draftRec}); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	rev := svc.store.drafts["d-c"].Revision()
	if err := svc.store.DecideDraft(ctx, "d-c", rev, DraftApproved); err != nil {
		t.Fatalf("DecideDraft: %v", err)
	}
	return svc.store.Publishable()[0]
}

func TestPublishPostAdmissionReceiptLookupFailureSettlesUncertainAndReconciles(t *testing.T) {
	ctx := context.Background()
	repo := github.Repository{Owner: "octo", Name: "repo"}
	t.Run("comment lookup failure settles uncertain and reconciles matching receipt on restart", func(t *testing.T) {
		testCommentLookupFailureReconciliation(t, ctx, repo)
	})
	t.Run("PR lookup failure without match requires explicit decision before retry", func(t *testing.T) {
		testPRLookupFailureRequiresDecision(t, ctx, repo)
	})
	t.Run("cancellation during lookup with injected store error preserves both causes", func(t *testing.T) {
		testLookupCancellationPreservesCauses(t, ctx, repo)
	})
}

func testCommentLookupFailureReconciliation(t *testing.T, ctx context.Context, repo github.Repository) {
	t.Helper()
	home := t.TempDir()
	srv, client := newPublishProbeServer(t)
	srv.failGetComments = true
	deps := fakeDeps(t, home)
	deps.Client = client
	svc := newService(t, enabledConfig(), deps)
	svc.publishing = true
	draft := setupWaitingCommentDraft(t, svc, repo)

	if err := svc.publish(ctx, draft); err == nil {
		t.Fatal("expected post-admission comment lookup error")
	}
	if srv.createdComments() != 0 {
		t.Fatalf("created comments = %d, want 0", srv.createdComments())
	}
	got := svc.Drafts()[0]
	if got.State != DraftUncertain || got.Reason == "" {
		t.Fatalf("draft state = %s (reason=%q), want uncertain with reason", got.State, got.Reason)
	}
	srv.mu.Lock()
	srv.failGetComments = false
	srv.mu.Unlock()
	svc.publishApproved(ctx)
	if srv.createdComments() != 0 {
		t.Fatalf("next pass sent %d comments without decision, want 0", srv.createdComments())
	}
	_ = svc.Close(ctx)
	installMatchingCommentReceipt(srv, draft)
	assertRestartReconcilesCommentReceipt(t, ctx, home, client, srv)
}

func installMatchingCommentReceipt(srv *publishProbeServer, draft Draft) {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	srv.comments = []map[string]any{{
		"id":       301,
		"html_url": "https://github.test/c/301",
		"body":     draft.publishedBody(),
		"user":     map[string]any{"login": testBotLogin},
	}}
}

func assertRestartReconcilesCommentReceipt(t *testing.T, ctx context.Context, home string, client *github.Client, srv *publishProbeServer) {
	t.Helper()
	restartedDeps := fakeDeps(t, home)
	restartedDeps.Client = client
	restarted := newService(t, enabledConfig(), restartedDeps)
	defer func() { _ = restarted.Close(ctx) }()
	if err := restarted.recoverState(ctx); err != nil {
		t.Fatalf("recover: %v", err)
	}
	settled := restarted.Drafts()[0]
	if settled.State != DraftPosted || settled.ReceiptID != 301 || srv.createdComments() != 0 {
		t.Fatalf("restarted draft = %+v, posts=%d, want posted receipt 301 with 0 sends", settled, srv.createdComments())
	}
	_ = restarted.Close(ctx)
	if receipts := recordsOfKind(t, home, kindDraftReceipt); len(receipts) != 1 {
		t.Fatalf("receipt records = %d, want 1", len(receipts))
	}
}

func testPRLookupFailureRequiresDecision(t *testing.T, ctx context.Context, repo github.Repository) {
	t.Helper()
	home := t.TempDir()
	srv, client := newPublishProbeServer(t)
	srv.failGetPulls = true
	deps := fakeDeps(t, home)
	deps.Client = client
	svc := newService(t, enabledConfig(), deps)
	svc.publishing = true
	draft := setupWaitingFixDraftWithCommit(t, svc, repo, strings.Repeat("c", 40), "")

	if err := svc.publish(ctx, draft); err == nil {
		t.Fatal("expected post-admission PR lookup error")
	}
	if srv.createdPRs() != 0 {
		t.Fatalf("created PRs = %d, want 0", srv.createdPRs())
	}
	_ = svc.Close(ctx)

	srv.mu.Lock()
	srv.failGetPulls = false
	srv.mu.Unlock()
	assertRestartedPRDraftNeedsDecision(t, restartedPRProbe{ctx: ctx, home: home, client: client, srv: srv, draft: draft})
}

type restartedPRProbe struct {
	ctx    context.Context
	home   string
	client *github.Client
	srv    *publishProbeServer
	draft  Draft
}

func assertRestartedPRDraftNeedsDecision(t *testing.T, probe restartedPRProbe) {
	t.Helper()
	restartedDeps := fakeDeps(t, probe.home)
	restartedDeps.Client = probe.client
	restarted := newService(t, enabledConfig(), restartedDeps)
	defer func() { _ = restarted.Close(probe.ctx) }()
	restarted.running = true
	if err := restarted.Resume(probe.ctx); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if err := restarted.recoverState(probe.ctx); err != nil {
		t.Fatalf("recover: %v", err)
	}
	restarted.publishApproved(probe.ctx)
	if restarted.Drafts()[0].State != DraftUncertain || probe.srv.createdPRs() != 0 {
		t.Fatalf("without operator decision: draft=%+v, prs=%d", restarted.Drafts()[0], probe.srv.createdPRs())
	}
	rev := restarted.Drafts()[0].Revision()
	if err := restarted.DecideDraft(probe.ctx, probe.draft.ID, rev, true); err != nil {
		t.Fatalf("DecideDraft: %v", err)
	}
	restarted.publishApproved(probe.ctx)
	if restarted.Drafts()[0].State != DraftPosted || probe.srv.createdPRs() != 1 {
		t.Fatalf("after explicit re-approval: draft=%+v, prs=%d", restarted.Drafts()[0], probe.srv.createdPRs())
	}
}

func testLookupCancellationPreservesCauses(t *testing.T, ctx context.Context, repo github.Repository) {
	t.Helper()
	srv, client := newPublishProbeServer(t)
	deps := fakeDeps(t, t.TempDir())
	deps.Client = client
	svc := newService(t, enabledConfig(), deps)
	defer func() { _ = svc.Close(ctx) }()
	svc.publishing = true
	draft := setupWaitingCommentDraft(t, svc, repo)

	lookupCtx, cancel := context.WithCancel(ctx)
	injectedStoreErr := errors.New("injected journal append failure")
	srv.onLookup = func() {
		cancel()
		svc.store.mu.Lock()
		svc.store.damaged = injectedStoreErr
		svc.store.mu.Unlock()
	}

	err := svc.publish(lookupCtx, draft)
	if !errors.Is(err, context.Canceled) || !errors.Is(err, injectedStoreErr) {
		t.Fatalf("err = %v, want both context.Canceled and injectedStoreErr", err)
	}
}
