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

func TestWorktreesPushLeaseRetryAndNoHistoryRewrite(t *testing.T) {
	ctx := context.Background()
	remoteBase := t.TempDir() + string(filepath.Separator)
	seedRemote(t, remoteBase)
	bare := filepath.Join(remoteBase, "octo", "repo.git")
	repo := github.Repository{Owner: "octo", Name: "repo"}
	trees := NewWorktrees(t.TempDir(), remoteBase, nil)
	a1, a2, b := commitChain(t, ctx, trees, repo)

	assertInitialAndRetryPush(t, ctx, trees, bare, a1)
	assertCompetingAncestorRejected(t, ctx, trees, bare, [3]string{a1, a2, b})
	assertFastForwardAndNoRewrite(t, ctx, trees, bare, [3]string{a1, a2, b})
}

func assertInitialAndRetryPush(t *testing.T, ctx context.Context, trees *Worktrees, bare, a1 string) {
	t.Helper()
	repo := github.Repository{Owner: "octo", Name: "repo"}
	if err := trees.Push(ctx, PushIntent{Repository: repo, Branch: "daltoki/fresh", Commit: a1}); err != nil {
		t.Fatalf("initial Push: %v", err)
	}
	if got := remoteRefSHA(t, ctx, bare, "daltoki/fresh"); got != a1 {
		t.Fatalf("fresh head = %s, want %s", got, a1)
	}
	if err := trees.Push(ctx, PushIntent{Repository: repo, Branch: "daltoki/fresh", Commit: a1}); err != nil {
		t.Fatalf("identical retry Push: %v", err)
	}
}

func assertCompetingAncestorRejected(t *testing.T, ctx context.Context, trees *Worktrees, bare string, shas [3]string) {
	t.Helper()
	repo := github.Repository{Owner: "octo", Name: "repo"}
	a1, a2, b := shas[0], shas[1], shas[2]
	mirror := trees.mirror(repo)
	trees.afterHeadCheck = func(intent PushIntent) {
		_, _ = runGit(ctx, mirror, nil, "push", "--quiet", bare, a2+":refs/heads/"+intent.Branch)
	}
	err := trees.Push(ctx, PushIntent{Repository: repo, Branch: "daltoki/fresh", Commit: b, ExpectedHeadSHA: a1})
	var stale *StaleDraftError
	if !errors.As(err, &stale) || stale.Expected != a1 || stale.Current != a2 {
		t.Fatalf("moved ancestor err = %v, want StaleDraftError(%s, %s)", err, a1, a2)
	}
	trees.afterHeadCheck = nil
	if got := remoteRefSHA(t, ctx, bare, "daltoki/fresh"); got != a2 {
		t.Fatalf("head after rejected update = %s, want %s", got, a2)
	}
}

func assertFastForwardAndNoRewrite(t *testing.T, ctx context.Context, trees *Worktrees, bare string, shas [3]string) {
	t.Helper()
	repo := github.Repository{Owner: "octo", Name: "repo"}
	a1, a2, b := shas[0], shas[1], shas[2]
	if err := trees.Push(ctx, PushIntent{Repository: repo, Branch: "daltoki/fresh", Commit: b, ExpectedHeadSHA: a2}); err != nil {
		t.Fatalf("valid fast-forward Push: %v", err)
	}
	if err := trees.Push(ctx, PushIntent{Repository: repo, Branch: "daltoki/fresh", Commit: b, ExpectedHeadSHA: a2}); err != nil {
		t.Fatalf("settled retry Push: %v", err)
	}
	if err := trees.Push(ctx, PushIntent{Repository: repo, Branch: "daltoki/fresh", Commit: a1, ExpectedHeadSHA: b}); err == nil {
		t.Fatal("non-fast-forward history rewrite succeeded")
	}
	if got := remoteRefSHA(t, ctx, bare, "daltoki/fresh"); got != b {
		t.Fatalf("head after refused rewrite = %s, want %s", got, b)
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
	snap := s.recordAndSnap(r)
	if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/comments") {
		writeLookupReply(w, snap.hook, snap.failComments, snap.comments)
		return
	}
	if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/pulls") {
		writeLookupReply(w, snap.hook, snap.failPulls, snap.pulls)
		return
	}
	if r.Method == http.MethodPost {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":77,"number":77,"html_url":"https://github.test/item/77"}`))
		return
	}
	_, _ = w.Write([]byte(`[]`))
}

type probeSnap struct {
	failComments bool
	failPulls    bool
	hook         func()
	comments     []map[string]any
	pulls        []map[string]any
}

func (s *publishProbeServer) recordAndSnap(r *http.Request) probeSnap {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/comments") {
		s.postComments++
	}
	if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/pulls") {
		s.postPulls++
	}
	return probeSnap{
		failComments: s.failGetComments,
		failPulls:    s.failGetPulls,
		hook:         s.onLookup,
		comments:     s.comments,
		pulls:        s.pulls,
	}
}

func writeLookupReply(w http.ResponseWriter, hook func(), fail bool, items []map[string]any) {
	if hook != nil {
		hook()
	}
	if fail {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"message":"upstream lookup failure"}`))
		return
	}
	raw, _ := json.Marshal(items)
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
	t.Run("comment lookup failure settles uncertain and reconciles matching receipt on restart", testCommentLookupUncertainReconcile)
	t.Run("PR lookup failure without match requires explicit decision before retry", testPRLookupUncertainRequiresDecision)
	t.Run("cancellation during lookup with injected store error preserves both causes", testLookupCancelPreservesStoreError)
}

func testCommentLookupUncertainReconcile(t *testing.T) {
	ctx := context.Background()
	repo := github.Repository{Owner: "octo", Name: "repo"}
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
	assertUncertainCommentHeld(t, ctx, svc, srv)
	_ = svc.Close(ctx)

	seedMatchingCommentReceipt(srv, draft.publishedBody())
	assertCommentReconciledOnRestart(t, ctx, home, client, srv)
}

func assertUncertainCommentHeld(t *testing.T, ctx context.Context, svc *Service, srv *publishProbeServer) {
	t.Helper()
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
}

func seedMatchingCommentReceipt(srv *publishProbeServer, body string) {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	srv.comments = []map[string]any{{
		"id":       301,
		"html_url": "https://github.test/c/301",
		"body":     body,
		"user":     map[string]any{"login": testBotLogin},
	}}
}

func assertCommentReconciledOnRestart(t *testing.T, ctx context.Context, home string, client *github.Client, srv *publishProbeServer) {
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

func testPRLookupUncertainRequiresDecision(t *testing.T) {
	ctx := context.Background()
	repo := github.Repository{Owner: "octo", Name: "repo"}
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
	assertPRRequiresDecisionOnRestart(t, ctx, home, client, srv)
}

func assertPRRequiresDecisionOnRestart(t *testing.T, ctx context.Context, home string, client *github.Client, srv *publishProbeServer) {
	t.Helper()
	restartedDeps := fakeDeps(t, home)
	restartedDeps.Client = client
	restarted := newService(t, enabledConfig(), restartedDeps)
	defer func() { _ = restarted.Close(ctx) }()
	restarted.running = true
	if err := restarted.Resume(ctx); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if err := restarted.recoverState(ctx); err != nil {
		t.Fatalf("recover: %v", err)
	}
	restarted.publishApproved(ctx)
	cur := restarted.Drafts()[0]
	if cur.State != DraftUncertain || srv.createdPRs() != 0 {
		t.Fatalf("without operator decision: draft=%+v, prs=%d", cur, srv.createdPRs())
	}
	if err := restarted.DecideDraft(ctx, cur.ID, cur.Revision(), true); err != nil {
		t.Fatalf("DecideDraft: %v", err)
	}
	restarted.publishApproved(ctx)
	if restarted.Drafts()[0].State != DraftPosted || srv.createdPRs() != 1 {
		t.Fatalf("after explicit re-approval: draft=%+v, prs=%d", restarted.Drafts()[0], srv.createdPRs())
	}
}

func testLookupCancelPreservesStoreError(t *testing.T) {
	ctx := context.Background()
	repo := github.Repository{Owner: "octo", Name: "repo"}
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
