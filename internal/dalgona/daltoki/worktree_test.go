package daltoki

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dalgona/github"
)

func seedRemote(t *testing.T, remoteBase string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	bare := filepath.Join(remoteBase, "octo", "repo.git")
	work := t.TempDir()
	if err := os.MkdirAll(bare, 0o700); err != nil {
		t.Fatalf("mkdir remote: %v", err)
	}
	if err := os.WriteFile(filepath.Join(work, "README.md"), []byte("seed\n"), 0o600); err != nil {
		t.Fatalf("write seed: %v", err)
	}
	steps := [][]string{
		{bare, "init", "--quiet", "--bare"},
		{work, "init", "--quiet", "--initial-branch", "main"},
		{work, "add", "README.md"},
		{work, "commit", "--quiet", "--message", "seed"},
		{work, "push", "--quiet", bare, "main"},
	}
	for _, step := range steps {
		if _, err := runGit(ctx, step[0], nil, step[1:]...); err != nil {
			t.Fatalf("seed remote: %v", err)
		}
	}
}

func digestOf(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func TestWorktreesPrepareCommitAndPush(t *testing.T) {
	ctx := context.Background()
	remoteBase := t.TempDir() + string(filepath.Separator)
	seedRemote(t, remoteBase)
	repo := github.Repository{Owner: "octo", Name: "repo"}
	trees := NewWorktrees(t.TempDir(), remoteBase, nil)
	request := WorktreeRequest{JobID: "j-1", Repository: repo, Base: "main", Branch: "daltoki/j-1"}
	tree := requireSeededTree(t, ctx, trees, request)
	commit := requireFixCommitted(t, ctx, trees, tree)
	requirePushSent(t, ctx, trees, repo, commit)
	requireRemoteBranch(t, ctx, remoteBase, commit)
	requireRerunClean(t, ctx, trees, request, repo)
}

func requireSeededTree(t *testing.T, ctx context.Context, trees *Worktrees, request WorktreeRequest) Worktree {
	t.Helper()
	tree, err := trees.Prepare(ctx, request)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if seed, seedErr := os.ReadFile(filepath.Join(tree.Dir, "README.md")); seedErr != nil || string(seed) != "seed\n" {
		t.Fatalf("checkout README = %q, %v", seed, seedErr)
	}
	writeFile(t, filepath.Join(tree.Dir, "README.md"), "fixed\n")
	writeFile(t, filepath.Join(tree.Dir, "pkg", "fix.go"), "package pkg\n")
	changes, err := trees.Changes(ctx, tree.Dir)
	if err != nil {
		t.Fatalf("Changes: %v", err)
	}
	want := map[string]string{"README.md": digestOf("fixed\n"), "pkg/fix.go": digestOf("package pkg\n")}
	if len(changes) != len(want) || changes["README.md"] != want["README.md"] || changes["pkg/fix.go"] != want["pkg/fix.go"] {
		t.Fatalf("changes = %v, want %v", changes, want)
	}
	return tree
}

func requireFixCommitted(t *testing.T, ctx context.Context, trees *Worktrees, tree Worktree) string {
	t.Helper()
	commit, err := trees.Commit(ctx, tree.Dir, "Fix #7: crash")
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	return commit
}

func requirePushSent(t *testing.T, ctx context.Context, trees *Worktrees, repo github.Repository, commit string) {
	t.Helper()
	if pushErr := trees.Push(ctx, PushIntent{Repository: repo, Branch: "daltoki/j-1", Commit: commit}, nil); pushErr != nil {
		t.Fatalf("Push: %v", pushErr)
	}
}

func requireRemoteBranch(t *testing.T, ctx context.Context, remoteBase, commit string) {
	t.Helper()
	pushed, err := runGit(ctx, filepath.Join(remoteBase, "octo", "repo.git"), nil, "rev-parse", "refs/heads/daltoki/j-1")
	if err != nil || strings.TrimSpace(pushed) != commit {
		t.Fatalf("remote branch = %q, %v, want %s", pushed, err, commit)
	}
}

func requireRerunClean(t *testing.T, ctx context.Context, trees *Worktrees, request WorktreeRequest, repo github.Repository) {
	t.Helper()
	rerun, err := trees.Prepare(ctx, request)
	if err != nil {
		t.Fatalf("Prepare rerun: %v", err)
	}
	if again, err := trees.Changes(ctx, rerun.Dir); err != nil || len(again) != 0 {
		t.Fatalf("rerun changes = %v, %v", again, err)
	}
	if _, err := os.Stat(filepath.Join(rerun.Dir, "pkg", "fix.go")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("rerun kept prior output: %v", err)
	}
	if err := trees.Remove(ctx, repo, "j-1"); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := os.Stat(rerun.Dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("worktree still present: %v", err)
	}
}

func TestWorktreesPushGuardsAdvertisedHead(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	t.Setenv("HOME", t.TempDir())
	remoteBase := t.TempDir() + string(filepath.Separator)
	seedRemote(t, remoteBase)
	bare := filepath.Join(remoteBase, "octo", "repo.git")
	repo := github.Repository{Owner: "octo", Name: "repo"}
	home := t.TempDir()
	trees := NewWorktrees(home, remoteBase, nil)
	tree := requireSeededTree(t, ctx, trees, WorktreeRequest{JobID: "j-1", Repository: repo, Base: "main", Branch: "daltoki/j-1"})
	ancestor := requireFixCommitted(t, ctx, trees, tree)
	writeFile(t, filepath.Join(tree.Dir, "README.md"), "final fix\n")
	proposed := requireFixCommitted(t, ctx, trees, tree)
	if _, err := runGit(ctx, bare, nil, "fetch", "--quiet", "--no-tags", tree.Dir, "refs/heads/"+tree.Branch); err != nil {
		t.Fatalf("stage competing objects: %v", err)
	}

	t.Run("write-latched", func(t *testing.T) {
		intent := PushIntent{Repository: repo, Branch: "daltoki/j-latched", Commit: proposed}
		latched := NewWorktrees(home, remoteBase, nil)
		fixture := pushInterleaving{name: "latched"}.intercept(t, latched, intent)
		checkLatchedFix(ctx, t, latched, intent)
		if fixture.attempts != 0 {
			t.Fatalf("latched push attempts = %d, want none", fixture.attempts)
		}
	})
	for _, tc := range []pushInterleaving{
		{name: "created-at-ancestor", competitor: ancestor, wantHead: ancestor},
		{name: "moved-to-ancestor", expected: tree.BaseSHA, competitor: ancestor, wantHead: ancestor},
		{name: "created-at-proposal", competitor: proposed, wantHead: proposed},
		{name: "absent", wantHead: proposed},
		{name: "lost-receipt", wantHead: proposed, failReadback: true},
		{name: "identical-lost-receipt", competitor: proposed, wantHead: proposed, failReadback: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.publish(ctx, t, NewWorktrees(home, remoteBase, nil), PushIntent{
				Repository: repo, Branch: "daltoki/j-" + tc.name, Commit: proposed, ExpectedHeadSHA: tc.expected,
			})
		})
	}
}

func localFix(ctx context.Context, t *testing.T) (*Worktrees, PushIntent) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	remoteBase := t.TempDir() + string(filepath.Separator)
	seedRemote(t, remoteBase)
	repo := github.Repository{Owner: "octo", Name: "repo"}
	trees := NewWorktrees(t.TempDir(), remoteBase, nil)
	tree := requireSeededTree(t, ctx, trees, WorktreeRequest{JobID: "j-1", Repository: repo, Base: "main", Branch: "daltoki/j-1"})
	return trees, PushIntent{Repository: repo, Branch: "daltoki/j-1", Commit: requireFixCommitted(t, ctx, trees, tree)}
}

func localFixServiceAt(t *testing.T, home string, trees *Worktrees) (*Service, *fakeGitHub) {
	t.Helper()
	deps, gh, _ := fixDeps(t, home, map[string]string{"README.md": "d1"})
	deps.Worktrees = trees
	svc := newService(t, enabledConfig(), deps)
	t.Cleanup(func() { _ = svc.Close(context.Background()) })
	svc.publishing = true
	return svc, gh
}

func localFixService(t *testing.T, trees *Worktrees) (*Service, *fakeGitHub) {
	t.Helper()
	return localFixServiceAt(t, t.TempDir(), trees)
}

type lostPush struct {
	offline bool
	pushes  int
}

func (l *lostPush) run(ctx context.Context, dir string, extra [][2]string, started func(pid int), args ...string) (string, error) {
	if l.offline {
		return "", errors.New("daltoki test: the remote is unreachable")
	}
	out, err := startGit(ctx, dir, extra, started, args...)
	if args[0] == "push" && err == nil {
		l.pushes++
		l.offline = true
		return "", errors.New("daltoki test: the push response was lost")
	}
	return out, err
}

func requireHeld(ctx context.Context, t *testing.T, svc *Service, draft Draft, want error) {
	t.Helper()
	err := svc.publish(ctx, draft)
	job, got := svc.Jobs()[0], svc.Drafts()[0]
	if !errors.Is(err, want) || got != draft || job.State != JobWaitingApproval {
		t.Fatalf("held publication = %v, job %s, draft %+v, want %v and the draft unchanged: %+v", err, job.State, got, want, draft)
	}
}

func requireUncertainThenApprove(ctx context.Context, t *testing.T, svc *Service, draft Draft) Draft {
	t.Helper()
	publishErr := svc.publish(ctx, draft)
	job, got := svc.Jobs()[0], svc.Drafts()[0]
	if publishErr == nil || got.State != DraftUncertain || job.State != JobWaitingApproval {
		t.Fatalf("publish = %v, draft %s, job %s, want an uncertain draft of a waiting job", publishErr, got.State, job.State)
	}
	if err := svc.DecideDraft(t.Context(), got.ID, got.Revision(), true); err != nil {
		t.Fatalf("approve again: %v", err)
	}
	return svc.Drafts()[0]
}

func TestRepeatedPushWithUnreadableBranchStaysUncertain(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	trees, intent := localFix(ctx, t)
	fault := &lostPush{}
	trees.publishGit = fault.run
	svc, gh := localFixService(t, trees)
	draft := approveLocalFix(ctx, t, svc, intent)
	for range 2 {
		draft = requireUncertainThenApprove(ctx, t, svc, draft)
	}
	if pulls := len(gh.createdPulls()); pulls != 0 {
		t.Fatalf("pull requests before a readable branch = %d, want none", pulls)
	}
	fault.offline = false
	err := svc.publish(ctx, draft)
	requirePostedFix(t, svc, len(gh.createdPulls()), err)
	if fault.pushes != 1 {
		t.Fatalf("pushes = %d, want one", fault.pushes)
	}
}

type outage struct {
	source string
	down   bool
	pushes int
}

func (o *outage) Token(context.Context, github.CredentialRequest) (github.Token, error) {
	if o.down {
		return github.Token{}, errors.New("daltoki test: no token is available")
	}
	return github.Token{Value: "test-token"}, nil
}

func (o *outage) run(ctx context.Context, dir string, extra [][2]string, started func(pid int), args ...string) (string, error) {
	switch {
	case o.down && args[0] == "push":
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		return startGit(canceled, dir, extra, started, args...)
	case o.down && o.source == "branch-read":
		return "", errors.New("daltoki test: the remote is unreachable")
	case args[0] == "push":
		o.pushes++
	}
	return startGit(ctx, dir, extra, started, args...)
}

func requireApprovedForRetry(ctx context.Context, t *testing.T, svc *Service) {
	t.Helper()
	svc.publishApproved(ctx)
	if job, draft := svc.Jobs()[0], svc.Drafts()[0]; job.State != JobWaitingApproval || draft.State != DraftApproved {
		t.Fatalf("after an error before the push: job %s, draft %s, want a waiting job and an approved draft", job.State, draft.State)
	}
}

func requireRetryAfterOutage(t *testing.T, source string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	trees, intent := localFix(ctx, t)
	fault := &outage{source: source, down: true}
	trees.publishGit = fault.run
	if source == "credential" {
		trees.credential = fault
	}
	svc, gh := localFixService(t, trees)
	approveLocalFix(ctx, t, svc, intent)
	for range 2 {
		requireApprovedForRetry(ctx, t, svc)
	}
	fault.down = false
	svc.publishApproved(ctx)
	requirePostedFix(t, svc, len(gh.createdPulls()), nil)
	if fault.pushes != 1 {
		t.Fatalf("pushes = %d, want one", fault.pushes)
	}
}

func TestErrorBeforePushRetriesWithoutNewApproval(t *testing.T) {
	for _, source := range []string{"branch-read", "credential", "push-start"} {
		t.Run(source, func(t *testing.T) { requireRetryAfterOutage(t, source) })
	}
}

func failingGitHub(t *testing.T) *github.Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "daltoki test: the lookup failed", http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)
	client, err := github.NewClient(github.ClientConfig{
		BaseURL: server.URL, Repositories: []github.Repository{{Owner: "octo", Name: "repo"}}, Policy: "bot",
	}, stubCredential{}, nil)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return client
}

func TestEarlyErrorReturnsUnresolvedPushToUncertain(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	trees, intent := localFix(ctx, t)
	pushFault(loseConnection).install(trees, intent.Repository)
	svc, gh := localFixService(t, trees)
	draft := requireUncertainThenApprove(ctx, t, svc, approveLocalFix(ctx, t, svc, intent))
	trees.publishGit = startGit

	client := svc.deps.Client
	svc.deps.Client = failingGitHub(t)
	draft = requireUncertainThenApprove(ctx, t, svc, draft)
	svc.deps.Client = client

	svc.publishing = false
	requireHeld(ctx, t, svc, draft, errPublicationClosed)
	svc.publishing = true

	limited, limitedClient := newTasteServer(t)
	limited.failStatus, limited.failBody = http.StatusTooManyRequests, "rate limit exceeded"
	svc.deps.Client = limitedClient
	if _, err := svc.UpsertTasteComment(ctx, TasteCommentRequest{Repository: intent.Repository, PullRequest: 9, Body: "Review"}); err == nil {
		t.Fatal("the rate limited write succeeded")
	}
	requireHeld(ctx, t, svc, draft, github.ErrWriteLatched)
	svc.deps.Client = client

	canceled, stop := context.WithCancel(ctx)
	stop()
	requireHeld(canceled, t, svc, draft, context.Canceled)

	err := svc.publish(ctx, draft)
	requirePostedFix(t, svc, len(gh.createdPulls()), err)
}

func TestShutdownKeepsUnresolvedApprovalAcrossRestart(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	trees, intent := localFix(ctx, t)
	fault := &lostPush{}
	trees.publishGit = fault.run
	home := t.TempDir()
	svc, _ := localFixServiceAt(t, home, trees)
	draft := requireUncertainThenApprove(ctx, t, svc, approveLocalFix(ctx, t, svc, intent))

	running, shutdown := context.WithCancel(ctx)
	defer shutdown()
	trees.publishGit = func(ctx context.Context, dir string, extra [][2]string, started func(pid int), args ...string) (string, error) {
		shutdown()
		return startGit(ctx, dir, extra, started, args...)
	}
	requireHeld(running, t, svc, draft, context.Canceled)
	if err := svc.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}

	restartedTrees := NewWorktrees(filepath.Dir(trees.root), trees.remoteBase, nil)
	fault.offline = false
	restartedTrees.publishGit = fault.run
	restarted, gh := localFixServiceAt(t, home, restartedTrees)
	if err := restarted.recoverState(ctx); err != nil {
		t.Fatalf("recoverState: %v", err)
	}
	requireHeld(ctx, t, restarted, draft, errPublicationClosed)
	if err := restarted.store.RecordControl(ctx, controlRecord{Shutdown: false}); err != nil {
		t.Fatalf("lifting the shutdown hold: %v", err)
	}
	err := restarted.publish(ctx, draft)
	requirePostedFix(t, restarted, len(gh.createdPulls()), err)
	if fault.pushes != 1 {
		t.Fatalf("pushes = %d, want one", fault.pushes)
	}
}

func TestCancellationAfterPushStartIsUncertain(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	trees, intent := localFix(ctx, t)
	running, shutdown := context.WithCancel(ctx)
	defer shutdown()
	pushFault(func(_ context.Context, _, _ string, push gitPush) (string, error) {
		out, err := push()
		shutdown()
		return out, errors.Join(err, context.Canceled)
	}).install(trees, intent.Repository)
	svc, gh := localFixService(t, trees)
	draft := requireUncertainThenApprove(running, t, svc, approveLocalFix(ctx, t, svc, intent))
	trees.publishGit = startGit
	err := svc.publish(ctx, draft)
	requirePostedFix(t, svc, len(gh.createdPulls()), err)
}

func TestCrashDuringPushNeedsNewApproval(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	trees, intent := localFix(ctx, t)
	home, crashed := t.TempDir(), t.TempDir()
	pushFault(func(context.Context, string, string, gitPush) (string, error) {
		copyErr := os.CopyFS(filepath.Join(serviceJournalDir(crashed), "sessions"), os.DirFS(filepath.Join(serviceJournalDir(home), "sessions")))
		if copyErr != nil {
			t.Errorf("copy the journal of the running push: %v", copyErr)
		}
		return "", errors.New("daltoki test: the daemon died")
	}).install(trees, intent.Repository)
	svc, _ := localFixServiceAt(t, home, trees)
	if err := svc.publish(ctx, approveLocalFix(ctx, t, svc, intent)); err == nil {
		t.Fatal("the interrupted push succeeded")
	}

	restartedTrees := NewWorktrees(filepath.Dir(trees.root), trees.remoteBase, nil)
	counter := &outage{}
	restartedTrees.publishGit = counter.run
	restarted, gh := localFixServiceAt(t, crashed, restartedTrees)
	if err := restarted.recoverState(ctx); err != nil {
		t.Fatalf("recoverState: %v", err)
	}
	restarted.publishApproved(ctx)
	draft := restarted.Drafts()[0]
	if draft.State != DraftUncertain || !draft.pushUnresolved() || counter.pushes != 0 {
		t.Fatalf("after the crash: draft %s (%q), pushes %d, want uncertain and none", draft.State, draft.Reason, counter.pushes)
	}
	if err := restarted.DecideDraft(ctx, draft.ID, draft.Revision(), true); err != nil {
		t.Fatalf("approve again: %v", err)
	}
	restarted.publishApproved(ctx)
	requirePostedFix(t, restarted, len(gh.createdPulls()), nil)
	if counter.pushes != 1 {
		t.Fatalf("pushes after the new approval = %d, want one", counter.pushes)
	}
}

func TestEditDuringPushIsRefusedAndKeepsUnknownOutcome(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	trees, intent := localFix(ctx, t)
	svc, _ := localFixService(t, trees)
	draft := approveLocalFix(ctx, t, svc, intent)
	var editErr error
	pushFault(func(context.Context, string, string, gitPush) (string, error) {
		editErr = svc.EditDraft(ctx, draft.ID, draft.Revision(), "", "Changed during the push")
		return "", errors.New("daltoki test: the connection was lost")
	}).install(trees, intent.Repository)
	got := requireUncertainThenApprove(ctx, t, svc, draft)
	if !errors.Is(editErr, ErrDraftState) || got.Body != draft.Body || !got.pushUnresolved() {
		t.Fatalf("edit = %v, draft %+v, want %v and the unknown outcome kept", editErr, got, ErrDraftState)
	}
}

func TestUnknownPushOutcomeDoesNotMarkDraftSent(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	trees, intent := localFix(ctx, t)
	pushFault(loseConnection).install(trees, intent.Repository)
	svc, _ := localFixService(t, trees)
	got := requireUncertainThenApprove(ctx, t, svc, approveLocalFix(ctx, t, svc, intent))
	if got.Sent || !got.SendingAt.IsZero() {
		t.Fatalf("draft after a push without a pull request request = %+v, want it not sent", got)
	}
}

func TestInterruptedUncertainRecordKeepsUnresolvedPush(t *testing.T) {
	ctx := t.Context()
	svc, _ := localFixService(t, NewWorktrees(t.TempDir(), t.TempDir()+string(filepath.Separator), nil))
	draft := approveLocalFix(ctx, t, svc, PushIntent{Branch: "daltoki/j-1", Commit: strings.Repeat("a", 40)})
	if err := svc.store.commit(ctx, svc.store.draftRecordOf(kindDraftSending, draftRecord{ID: draft.ID, Head: draft.Head})); err != nil {
		t.Fatalf("record the first half: %v", err)
	}
	if err := svc.recoverState(ctx); err != nil {
		t.Fatalf("recoverState: %v", err)
	}
	if got := svc.Drafts()[0]; got.State != DraftUncertain || !got.pushUnresolved() {
		t.Fatalf("draft = %s (%q), want an uncertain draft with an unresolved push", got.State, got.Reason)
	}
}

type branchPull struct {
	number     int64
	marked     bool
	advanced   bool
	retargeted bool
	state      string
}

func (p branchPull) payload(draft Draft) map[string]any {
	head, base, body := draft.Commit, draft.Base, "Opened by someone else"
	if p.marked {
		body = draft.publishedBody()
	}
	if p.advanced {
		head = strings.Repeat("c", 40)
	}
	if p.retargeted {
		base = "release"
	}
	return map[string]any{
		"id": 1000 + p.number, "number": p.number, "state": cmp.Or(p.state, "open"), "body": body,
		"html_url": "https://github.test/pull/" + strconv.FormatInt(p.number, 10),
		"head":     map[string]any{"ref": draft.Head, "sha": head, "repo": map[string]any{"full_name": "octo/repo"}},
		"base":     map[string]any{"ref": base},
	}
}

func (s *latchTestServer) setPulls(draft Draft, pulls []branchPull) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prs = nil
	for _, pull := range pulls {
		s.prs = append(s.prs, pull.payload(draft))
	}
}

func requirePullOutcome(t *testing.T, svc *Service, api *latchTestServer, receipt int64, named []string) {
	t.Helper()
	state, url := DraftUncertain, ""
	if receipt != 0 {
		state, url = DraftPosted, "https://github.test/pull/87"
	}
	draft := svc.Drafts()[0]
	if draft.State != state || draft.ReceiptID != receipt || draft.URL != url {
		t.Fatalf("draft = %+v, want %s with receipt %d at %q", draft, state, receipt, url)
	}
	for _, name := range named {
		if !strings.Contains(draft.Reason, name) {
			t.Fatalf("reason = %q, want it to name %s", draft.Reason, name)
		}
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	if api.pullPosts != 1 {
		t.Fatalf("pull request creations = %d, want one", api.pullPosts)
	}
}

func TestOtherPullRequestOnBranchBlocksSecondOne(t *testing.T) {
	for _, tc := range []struct {
		name    string
		pulls   []branchPull
		receipt int64
		named   []string
	}{
		{name: "marker", pulls: []branchPull{{number: 87, marked: true}}, receipt: 1087},
		{name: "advanced-head-with-marker", pulls: []branchPull{{number: 87, marked: true, advanced: true}}, receipt: 1087},
		{name: "changed-base-with-marker", pulls: []branchPull{{number: 87, marked: true, retargeted: true}}, receipt: 1087},
		{name: "closed-with-marker", pulls: []branchPull{{number: 87, marked: true, state: "closed"}}, receipt: 1087},
		{name: "marker-beside-unmarked", pulls: []branchPull{{number: 88}, {number: 87, marked: true}}, receipt: 1087},
		{name: "no-marker", pulls: []branchPull{{number: 87}}, named: []string{"#87"}},
		{name: "advanced-head", pulls: []branchPull{{number: 87, advanced: true}}, named: []string{"#87"}},
		{name: "changed-base", pulls: []branchPull{{number: 87, retargeted: true}}, named: []string{"#87"}},
		{name: "closed-without-marker", pulls: []branchPull{{number: 87, state: "closed"}}, named: []string{"#87"}},
		{name: "two-markers", pulls: []branchPull{{number: 87, marked: true}, {number: 88, marked: true, retargeted: true}}, named: []string{"#87", "#88"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			trees, intent := localFix(ctx, t)
			svc, _ := localFixService(t, trees)
			api, client := newLatchTestServer(t)
			svc.deps.Client = client
			draft := requireUncertainThenApprove(ctx, t, svc, approveLocalFix(ctx, t, svc, intent))
			api.setPulls(draft, tc.pulls)
			if tc.receipt == 0 {
				draft = requireUncertainThenApprove(ctx, t, svc, draft)
			}
			if err := svc.publish(ctx, draft); (err == nil) != (tc.receipt != 0) {
				t.Fatalf("publish = %v, want receipt %d", err, tc.receipt)
			}
			requirePullOutcome(t, svc, api, tc.receipt, tc.named)
		})
	}
}

func TestMissingExpectedBranchIsStaleOnlyWithoutPushError(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	trees, intent := localFix(ctx, t)
	bare, ref := trees.remote(intent.Repository), "refs/heads/"+intent.Branch
	tip, err := runGit(ctx, bare, nil, "rev-parse", "refs/heads/main")
	if err != nil {
		t.Fatalf("read the expected tip: %v", err)
	}
	intent.ExpectedHeadSHA = strings.TrimSpace(tip)
	if _, createErr := runGit(ctx, bare, nil, "update-ref", ref, intent.ExpectedHeadSHA); createErr != nil {
		t.Fatalf("create the expected branch: %v", createErr)
	}
	trees.publishGit = func(ctx context.Context, dir string, extra [][2]string, started func(pid int), args ...string) (string, error) {
		if args[0] != "push" {
			return startGit(ctx, dir, extra, started, args...)
		}
		_, deleteErr := runGit(ctx, bare, nil, "update-ref", "-d", ref)
		return "", errors.Join(errors.New("daltoki test: the connection was lost"), deleteErr)
	}
	if pushErr := trees.Push(ctx, intent, nil); !errors.Is(pushErr, errPushUncertain) || errors.Is(pushErr, ErrStaleRevision) {
		t.Fatalf("lost push with a missing branch = %v, want uncertain and not stale", pushErr)
	}
	if pushErr := trees.Push(ctx, intent, nil); !errors.Is(pushErr, ErrStaleRevision) || errors.Is(pushErr, errPushUncertain) {
		t.Fatalf("missing branch before a push = %v, want stale", pushErr)
	}
}

type gitPush func() (string, error)

type pushFault func(ctx context.Context, bare, refspec string, push gitPush) (string, error)

func (fault pushFault) install(trees *Worktrees, repo github.Repository) {
	trees.publishGit = func(ctx context.Context, dir string, extra [][2]string, started func(pid int), args ...string) (string, error) {
		run := func() (string, error) { return startGit(ctx, dir, extra, started, args...) }
		if args[0] == "push" {
			return fault(ctx, trees.remote(repo), args[len(args)-1], run)
		}
		return run()
	}
}

func refuseAtRemote(ctx context.Context, bare, _ string, push gitPush) (string, error) {
	if _, err := runGit(ctx, bare, nil, "config", "receive.hideRefs", "refs/heads/daltoki"); err != nil {
		return "", err
	}
	return push()
}

func refuseAtGuard(ctx context.Context, bare, refspec string, push gitPush) (string, error) {
	_, ref, _ := strings.Cut(refspec, ":")
	if _, err := runGit(ctx, bare, nil, "update-ref", ref, "refs/heads/main"); err != nil {
		return "", err
	}
	out, pushErr := push()
	_, err := runGit(ctx, bare, nil, "update-ref", "-d", ref)
	return out, errors.Join(pushErr, err)
}

func refuseForCompetitor(ctx context.Context, bare, refspec string, push gitPush) (string, error) {
	_, ref, _ := strings.Cut(refspec, ":")
	if _, err := runGit(ctx, bare, nil, "update-ref", ref, "refs/heads/main"); err != nil {
		return "", err
	}
	return push()
}

func refuseThenLoseRemote(ctx context.Context, bare, refspec string, push gitPush) (string, error) {
	out, pushErr := refuseAtRemote(ctx, bare, refspec, push)
	return out, errors.Join(pushErr, os.Rename(bare, bare+".gone"))
}

func loseConnectionToCompetitor(ctx context.Context, bare, refspec string, _ gitPush) (string, error) {
	_, ref, _ := strings.Cut(refspec, ":")
	_, err := runGit(ctx, bare, nil, "update-ref", ref, "refs/heads/main")
	return "", errors.Join(errors.New("daltoki test: the connection was lost"), err)
}

func loseConnection(context.Context, string, string, gitPush) (string, error) {
	return "", errors.New("daltoki test: the connection was lost")
}

func loseReport(_ context.Context, _, refspec string, _ gitPush) (string, error) {
	return "!\t" + refspec + "\t[remote failure] (remote failed to report status)\n", errors.New("daltoki test: the report was lost")
}

func approveNewFix(ctx context.Context, t *testing.T, svc *Service, _ *Worktrees, intent PushIntent) Draft {
	t.Helper()
	return approveLocalFix(ctx, t, svc, intent)
}

func approveFixWithEarlierPush(ctx context.Context, t *testing.T, svc *Service, trees *Worktrees, intent PushIntent) Draft {
	t.Helper()
	pushFault(loseConnection).install(trees, intent.Repository)
	return requireUncertainThenApprove(ctx, t, svc, approveLocalFix(ctx, t, svc, intent))
}

func TestPushReturnsDraftOnlyAfterDefiniteRejection(t *testing.T) {
	for _, tc := range []struct {
		name    string
		approve func(context.Context, *testing.T, *Service, *Worktrees, PushIntent) Draft
		fault   pushFault
		job     JobState
		draft   DraftState
	}{
		{name: "remote-refused", approve: approveNewFix, fault: refuseAtRemote, job: JobWaitingApproval, draft: DraftPending},
		{name: "guard-refused", approve: approveNewFix, fault: refuseAtGuard, job: JobWaitingApproval, draft: DraftPending},
		{name: "competitor-refused", approve: approveNewFix, fault: refuseForCompetitor, job: JobWaitingApproval, draft: DraftPending},
		{name: "refused-then-unreadable", approve: approveNewFix, fault: refuseThenLoseRemote, job: JobWaitingApproval, draft: DraftPending},
		{name: "lost-with-competitor", approve: approveNewFix, fault: loseConnectionToCompetitor, job: JobWaitingApproval, draft: DraftUncertain},
		{name: "connection-lost", approve: approveNewFix, fault: loseConnection, job: JobWaitingApproval, draft: DraftUncertain},
		{name: "report-lost", approve: approveNewFix, fault: loseReport, job: JobWaitingApproval, draft: DraftUncertain},
		{name: "refused-then-unreadable-after-earlier-push", approve: approveFixWithEarlierPush, fault: refuseThenLoseRemote, job: JobWaitingApproval, draft: DraftUncertain},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			trees, intent := localFix(ctx, t)
			svc, gh := localFixService(t, trees)
			approved := tc.approve(ctx, t, svc, trees, intent)
			tc.fault.install(trees, intent.Repository)
			err := svc.publish(ctx, approved)
			job, draft := svc.Jobs()[0], svc.Drafts()[0]
			if err == nil || job.State != tc.job || draft.State != tc.draft {
				t.Fatalf("publish = %v, job %s, draft %s, want job %s, draft %s", err, job.State, draft.State, tc.job, tc.draft)
			}
			if pulls := len(gh.createdPulls()); pulls != 0 {
				t.Fatalf("pull requests = %d, want none", pulls)
			}
		})
	}
}

func seedPushGuards(ctx context.Context, t *testing.T, mirror string) {
	t.Helper()
	self := strconv.Itoa(os.Getpid())
	start, err := processStart(os.Getpid())
	if err != nil {
		t.Fatalf("processStart: %v", err)
	}
	for name, owner := range map[string]string{
		"push-live": self + " " + start + "\n", "push-reused": self + " 0\n", "push-truncated": self + " 0", "push-unknown": "", "push-exited": "",
	} {
		writeFile(t, filepath.Join(mirror, name, "pre-push"), prePushGuard)
		if owner != "" {
			writeFile(t, filepath.Join(mirror, name, pushGuardOwner), owner)
		}
	}
	var ownerErr error
	if _, runErr := startGit(ctx, mirror, nil, func(pid int) {
		ownerErr = recordGuardOwner(filepath.Join(mirror, "push-exited"), pid)
	}, "version"); runErr != nil || ownerErr != nil {
		t.Fatalf("record an exited owner: %v, %v", runErr, ownerErr)
	}
}

func TestWorktreesPushRemovesOnlyAbandonedGuards(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only Linux proves that the owner of a guard is dead")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	trees, intent := localFix(ctx, t)
	mirror := trees.mirror(intent.Repository)
	seedPushGuards(ctx, t, mirror)
	recorded := false
	trees.publishGit = func(ctx context.Context, dir string, extra [][2]string, started func(pid int), args ...string) (string, error) {
		return startGit(ctx, dir, extra, func(pid int) {
			if started != nil {
				started(pid)
				owner, _, ok := readGuardOwner(extra[len(extra)-1][1])
				recorded = ok && owner == pid
			}
		}, args...)
	}
	requirePushSent(t, ctx, trees, intent.Repository, intent.Commit)
	if !recorded {
		t.Fatal("the running push did not own its guard")
	}
	left, err := filepath.Glob(filepath.Join(mirror, "push-*"))
	want := []string{filepath.Join(mirror, "push-live"), filepath.Join(mirror, "push-truncated"), filepath.Join(mirror, "push-unknown")}
	if err != nil || !slices.Equal(left, want) {
		t.Fatalf("guards after push = %v, %v, want %v", left, err, want)
	}
}

func TestPushKeepsLandedResultWhenGuardCleanupFails(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	trees, intent := localFix(ctx, t)
	mirror := trees.mirror(intent.Repository)
	moved := mirror + ".moved"
	trees.publishGit = func(ctx context.Context, dir string, extra [][2]string, started func(pid int), args ...string) (string, error) {
		out, err := startGit(ctx, dir, extra, started, args...)
		if args[0] == "push" && err == nil {
			err = errors.Join(os.Rename(mirror, moved), os.WriteFile(mirror, nil, 0o600))
		}
		return out, err
	}
	requirePushSent(t, ctx, trees, intent.Repository, intent.Commit)
	requireRemoteBranch(t, ctx, trees.remoteBase, intent.Commit)
	left, err := filepath.Glob(filepath.Join(moved, "push-*"))
	if err != nil || len(left) != 1 {
		t.Fatalf("guards after failed cleanup = %v, %v, want one", left, err)
	}
	mirrorInfo, mirrorErr := os.Stat(mirror)
	if mirrorErr != nil || mirrorInfo.IsDir() {
		t.Fatal("the cleanup fault did not fire")
	}
	if _, err := os.Stat(left[0]); err != nil {
		t.Fatal("the cleanup fault did not fire")
	}
}

type pushInterleaving struct {
	name, expected, competitor, wantHead string
	failReadback                         bool
}

func (tc pushInterleaving) publish(ctx context.Context, t *testing.T, trees *Worktrees, intent PushIntent) {
	t.Helper()
	bare := trees.remote(intent.Repository)
	ref := "refs/heads/" + intent.Branch
	if tc.expected != "" {
		if _, err := runGit(ctx, bare, nil, "update-ref", ref, tc.expected, ""); err != nil {
			t.Fatalf("create expected branch: %v", err)
		}
	}
	fixture := tc.intercept(t, trees, intent)
	if tc.expected != "" {
		tc.requireStale(t, trees.Push(ctx, intent, nil))
	} else {
		tc.checkPublication(ctx, t, trees, intent)
	}
	fixture.checkPush()
	head, err := runGit(ctx, bare, nil, "rev-parse", ref)
	if err != nil || strings.TrimSpace(head) != tc.wantHead {
		t.Fatalf("remote %s = %q, %v, want %s", ref, head, err, tc.wantHead)
	}
}

func (tc pushInterleaving) requireStale(t *testing.T, err error) {
	t.Helper()
	stale, ok := errors.AsType[*StaleDraftError](err)
	if !errors.Is(err, ErrStaleRevision) || !ok || stale.Expected != tc.expected || stale.Current != tc.competitor {
		t.Errorf("push = %v, want stale_revision from %q to %q", err, tc.expected, tc.competitor)
	}
}

func (tc pushInterleaving) checkPublication(ctx context.Context, t *testing.T, trees *Worktrees, intent PushIntent) {
	t.Helper()
	deps, gh, _ := fixDeps(t, t.TempDir(), map[string]string{"README.md": "d1"})
	deps.Worktrees = trees
	svc := newService(t, enabledConfig(), deps)
	defer func() { _ = svc.Close(ctx) }()
	svc.publishing = true
	draft := approveLocalFix(ctx, t, svc, intent)
	err := svc.publish(ctx, draft)
	switch {
	case tc.failReadback:
		requireUncertainFix(ctx, t, svc, err)
	case tc.competitor != "" && tc.competitor != intent.Commit:
		tc.requireStale(t, err)
	default:
		requirePostedFix(t, svc, len(gh.createdPulls()), err)
		if retryErr := trees.Push(ctx, intent, nil); retryErr != nil {
			t.Fatalf("identical retry: %v", retryErr)
		}
		return
	}
	if len(gh.createdPulls()) != 0 {
		t.Errorf("created %d PRs after rejected or uncertain push", len(gh.createdPulls()))
	}
}

func requireUncertainFix(ctx context.Context, t *testing.T, svc *Service, err error) {
	t.Helper()
	if err == nil || errors.Is(err, ErrStaleRevision) {
		t.Errorf("unreadable push outcome = %v, want uncertainty", err)
	}
	if job, draft := svc.Jobs()[0], svc.Drafts()[0]; job.State != JobWaitingApproval || draft.State != DraftUncertain {
		t.Errorf("unreadable push: job %s, draft %s, want an uncertain draft of a waiting job", job.State, draft.State)
	}
	svc.publishApproved(ctx)
}

func requirePostedFix(t *testing.T, svc *Service, pulls int, err error) {
	t.Helper()
	if err != nil || pulls != 1 || svc.Drafts()[0].State != DraftPosted {
		t.Fatalf("publish = %v, pulls = %d, state = %s, want one posted PR", err, pulls, svc.Drafts()[0].State)
	}
}

func checkLatchedFix(ctx context.Context, t *testing.T, trees *Worktrees, intent PushIntent) {
	t.Helper()
	ts, client := newTasteServer(t)
	ts.failStatus, ts.failBody = 429, "rate limit exceeded"
	deps := fakeDeps(t, t.TempDir())
	deps.Client, deps.Worktrees = client, trees
	svc := newService(t, enabledConfig(), deps)
	defer func() { _ = svc.Close(ctx) }()
	svc.publishing = true
	draft := approveLocalFix(ctx, t, svc, intent)
	_, err := svc.UpsertTasteComment(ctx, TasteCommentRequest{Repository: intent.Repository, PullRequest: 9, Body: "Review"})
	if err == nil || !svc.Status().WriteLatched {
		t.Fatalf("rate limit did not latch writes: %v", err)
	}
	if publishErr := svc.publish(ctx, draft); !errors.Is(publishErr, github.ErrWriteLatched) || svc.Drafts()[0].Sent {
		t.Fatalf("latched publication = %v, sent = %t", publishErr, svc.Drafts()[0].Sent)
	}
	head, err := runGit(ctx, trees.remote(intent.Repository), nil, "for-each-ref", "refs/heads/"+intent.Branch)
	if err != nil || head != "" {
		t.Fatalf("latched branch = %q, %v, want absent", head, err)
	}
}

func approveLocalFix(ctx context.Context, t *testing.T, svc *Service, intent PushIntent) Draft {
	t.Helper()
	id := strings.TrimPrefix(intent.Branch, "daltoki/")
	job := &jobRecord{ID: id, Kind: JobFix, Repository: "octo/repo", Issue: 9, Title: "Fix", Trigger: "poll|fix", State: JobQueued}
	if _, err := svc.store.accept(ctx, deliveryRecord{Source: "poll", Key: job.Trigger}, job); err != nil {
		t.Fatal(err)
	}
	limits := BudgetLimits{JobsPerDay: 5, Job: Usage{Tokens: 1000, CostUSDMicros: 1000}, Daily: Usage{Tokens: 5000, CostUSDMicros: 5000}}
	if _, _, err := svc.store.StartNext(ctx, limits); err != nil {
		t.Fatal(err)
	}
	record := &draftRecord{ID: draftID(id), JobID: id, Kind: DraftPullRequest, Title: "Fix #9", Body: "Fix", Head: intent.Branch, Base: "main", Commit: intent.Commit}
	if err := svc.store.Finish(ctx, id, jobOutcome{state: JobWaitingApproval, draft: record}); err != nil {
		t.Fatal(err)
	}
	if err := svc.store.DecideDraft(ctx, record.ID, svc.Drafts()[0].Revision(), DraftApproved); err != nil {
		t.Fatal(err)
	}
	return svc.Drafts()[0]
}

func TestWorktreesRefuseUnsafeRefs(t *testing.T) {
	ctx := context.Background()
	trees := NewWorktrees(t.TempDir(), t.TempDir()+string(filepath.Separator), nil)
	repo := github.Repository{Owner: "octo", Name: "repo"}
	if _, err := trees.Prepare(ctx, WorktreeRequest{JobID: "j-1", Repository: repo, Base: "--upload-pack=x"}); err == nil {
		t.Fatal("Prepare accepted an option-shaped base branch")
	}
	if _, err := trees.Prepare(ctx, WorktreeRequest{JobID: "j-1", Repository: repo, Base: "main:evil"}); err == nil {
		t.Fatal("Prepare accepted a refspec-shaped base branch")
	}
	if err := trees.Push(ctx, PushIntent{Repository: repo, Branch: "daltoki/j-1", Commit: "HEAD:refs/heads/main"}, nil); err == nil {
		t.Fatal("Push accepted a refspec-shaped commit")
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
}

func TestCommitKeepsHeadWhenNodeCommittedItsWork(t *testing.T) {
	ctx := context.Background()
	remoteBase := t.TempDir() + string(filepath.Separator)
	seedRemote(t, remoteBase)
	repo := github.Repository{Owner: "octo", Name: "repo"}
	trees := NewWorktrees(t.TempDir(), remoteBase, nil)
	tree, err := trees.Prepare(ctx, WorktreeRequest{JobID: "j-1", Repository: repo, Base: "main", Branch: "daltoki/j-1"})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	writeFile(t, filepath.Join(tree.Dir, "fix.go"), "package fix\n")
	if _, addErr := runGit(ctx, tree.Dir, nil, "add", "--all"); addErr != nil {
		t.Fatalf("node add: %v", addErr)
	}
	if _, nodeErr := runGit(ctx, tree.Dir, nil, "-c", "user.name=node", "-c", "user.email=node@example.test", "commit", "--quiet", "--message", "node work"); nodeErr != nil {
		t.Fatalf("node commit: %v", nodeErr)
	}
	head, err := runGit(ctx, tree.Dir, nil, "rev-parse", "HEAD")
	if err != nil {
		t.Fatalf("rev-parse: %v", err)
	}
	if changes, changesErr := trees.Changes(ctx, tree.Dir); changesErr != nil || len(changes) != 1 {
		t.Fatalf("changes = %v, %v", changes, changesErr)
	}
	commit, err := trees.Commit(ctx, tree.Dir, "Fix #7: crash")
	if err != nil {
		t.Fatalf("Commit after node commit: %v", err)
	}
	if commit != strings.TrimSpace(head) {
		t.Fatalf("commit = %q, want node head %q", commit, strings.TrimSpace(head))
	}
}

func TestChangesSeesCommittedWork(t *testing.T) {
	ctx := context.Background()
	remoteBase := t.TempDir() + string(filepath.Separator)
	seedRemote(t, remoteBase)
	repo := github.Repository{Owner: "octo", Name: "repo"}
	trees := NewWorktrees(t.TempDir(), remoteBase, nil)
	tree, err := trees.Prepare(ctx, WorktreeRequest{JobID: "j-1", Repository: repo, Base: "main", Branch: "daltoki/j-1"})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	writeFile(t, filepath.Join(tree.Dir, "fix.go"), "package fix\n")
	if _, commitErr := trees.Commit(ctx, tree.Dir, "Fix #7: crash"); commitErr != nil {
		t.Fatalf("Commit: %v", commitErr)
	}
	writeFile(t, filepath.Join(tree.Dir, "notes.txt"), "follow-up\n")
	changes, err := trees.Changes(ctx, tree.Dir)
	if err != nil {
		t.Fatalf("Changes: %v", err)
	}
	if changes["fix.go"] != digestOf("package fix\n") {
		t.Fatalf("committed change missing: %v", changes)
	}
	if changes["notes.txt"] != digestOf("follow-up\n") {
		t.Fatalf("uncommitted change missing: %v", changes)
	}
}
