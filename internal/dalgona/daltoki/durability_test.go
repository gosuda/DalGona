package daltoki

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/journal"
	"github.com/gosuda/dalgona/internal/dalgona/github"
)

func TestUnknownSendRecordIsNotAppendedTwice(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the journal syncs the filesystem after an append only on Linux")
	}
	syncRoot := filepath.Join(t.TempDir(), "sync")
	linkSyncRoot(t, syncRoot)
	t.Setenv("DALGONA_SYNCFS", syncRoot)
	w := newLookupWorld(t, DraftComment)
	if err := os.Remove(syncRoot); err != nil {
		t.Fatalf("break the sync root: %v", err)
	}
	if err := w.svc.publish(t.Context(), w.draft); err == nil {
		t.Fatal("publish succeeded although the send record returned an error")
	}
	linkSyncRoot(t, syncRoot)

	w.svc.publishApproved(t.Context())
	w.requirePublications(t, 0)
	w.requireState(t, DraftUncertain)
	current := draftState(w.svc, w.draft.ID)
	if err := w.svc.DecideDraft(t.Context(), current.ID, current.Revision(), true); err != nil {
		t.Fatalf("approve again: %v", err)
	}
	w.svc.publishApproved(t.Context())
	requireClosed(t, w.svc)

	w.reopen(t)
	if err := w.svc.store.Damaged(); err != nil {
		t.Fatalf("the reopened store is damaged: %v", err)
	}
	w.requireState(t, DraftPosted)
	w.requirePublications(t, 1)
}

var errWriteLost = errors.New("daltoki test: the write failed")

type faultJournal struct {
	serviceJournal
	writes, failAt, landed int
	crash, fired, dead     bool
}

func (f *faultJournal) Append(ctx context.Context, session string, events ...[]byte) (uint64, error) {
	if f.dead {
		return 0, errWriteLost
	}
	f.writes++
	if f.writes != f.failAt {
		return f.serviceJournal.Append(ctx, session, events...)
	}
	f.fired, f.dead = true, f.crash
	if landed := min(f.landed, len(events)); landed > 0 {
		if _, err := f.serviceJournal.Append(ctx, session, events[:landed]...); err != nil {
			return 0, err
		}
	}
	return 0, errWriteLost
}

type beginningWorktrees struct{ *fakeWorktrees }

func (w beginningWorktrees) Push(ctx context.Context, intent PushIntent, begin func() error) error {
	if err := begin(); err != nil {
		return err
	}
	return w.fakeWorktrees.Push(ctx, intent, begin)
}

type unreadableOnce struct {
	*faultJournal
	broken bool
}

func (u *unreadableOnce) Replay(session string, fn func(seq uint64, ev []byte) error) error {
	if u.broken {
		u.broken = false
		return errWriteLost
	}
	return u.faultJournal.Replay(session, fn)
}

func TestNoRecordIsAppendedUntilTheJournalIsReadAgain(t *testing.T) {
	w := newLookupWorld(t, DraftComment)
	store := w.svc.store
	fault := &faultJournal{serviceJournal: store.journal, failAt: 1, landed: 1}
	store.journal = &unreadableOnce{faultJournal: fault, broken: true}
	if _, err := store.MarkSending(t.Context(), w.draft.ID, w.draft.Revision()); !errors.Is(err, errWriteLost) {
		t.Fatalf("MarkSending = %v, want the failed write", err)
	}

	_, err := store.MarkSending(t.Context(), w.draft.ID, w.draft.Revision())

	if !errors.Is(err, errJournalReread) {
		t.Fatalf("MarkSending before the journal was read = %v, want %v", err, errJournalReread)
	}
	w.requireState(t, DraftUncertain)
	requireClosed(t, w.svc)
	requireRecords(t, w.home, kindDraftSending, 1)
}

type lifecycle struct {
	t     *testing.T
	kind  DraftKind
	deps  Dependencies
	gh    *fakeGitHub
	svc   *Service
	fault *faultJournal
}

func newLifecycle(t *testing.T, kind DraftKind, fault *faultJournal) *lifecycle {
	t.Helper()
	gh, client := newFakeGitHub(t)
	deps := fakeDeps(t, t.TempDir())
	deps.Client = client
	deps.Worktrees = beginningWorktrees{&fakeWorktrees{dir: t.TempDir()}}
	l := &lifecycle{t: t, kind: kind, deps: deps, gh: gh, fault: fault}
	l.open()
	fault.serviceJournal = l.svc.store.journal
	l.svc.store.journal = fault
	t.Cleanup(func() { l.note("close", l.svc.store.Close()) })
	return l
}

func (l *lifecycle) open() {
	l.t.Helper()
	l.svc = newService(l.t, enabledConfig(), l.deps)
	l.svc.publishing = true
}

func (l *lifecycle) note(step string, err error) {
	l.t.Helper()
	if err != nil {
		l.t.Logf("write %d: %s: %v", l.fault.failAt, step, err)
	}
}

func (l *lifecycle) restart() {
	l.t.Helper()
	if err := l.svc.store.Close(); err != nil {
		l.t.Fatalf("close store: %v", err)
	}
	l.open()
	if err := l.svc.store.Damaged(); err != nil {
		l.t.Fatalf("the reopened store is damaged: %v", err)
	}
	l.note("recover", l.svc.recoverState(l.t.Context()))
}

func (l *lifecycle) advance() {
	l.t.Helper()
	ctx := l.t.Context()
	job := &jobRecord{ID: "j-1", Kind: JobTriage, Repository: "octo/repo", Issue: 7, Title: "Crash", Trigger: "poll|1", State: JobQueued}
	draft := &draftRecord{ID: "d-1", JobID: "j-1", Kind: l.kind, Body: "Looks like a nil map."}
	if l.kind == DraftPullRequest {
		job.Kind = JobFix
		draft.Title, draft.Head, draft.Base, draft.Commit = "Fix #7", "daltoki/j-1", "main", strings.Repeat("a", 40)
	}
	_, err := l.svc.store.accept(ctx, deliveryRecord{Source: "poll", Key: "poll|1"}, job)
	l.note("accept", err)
	_, started, err := l.svc.store.StartNext(ctx, l.svc.budgetLimits())
	l.note("start", err)
	if started {
		l.note("finish", l.svc.store.Finish(ctx, "j-1", jobOutcome{state: JobWaitingApproval, draft: draft}))
	}
	for _, current := range l.svc.Drafts() {
		l.approve(current)
	}
	l.svc.publishApproved(ctx)
}

func (l *lifecycle) approve(draft Draft) {
	l.t.Helper()
	if draft.State != DraftPending && draft.State != DraftUncertain {
		return
	}
	if draft.State == DraftPending && l.gh.publications(l.kind) != 0 {
		l.t.Fatal("the draft was published before its approval")
	}
	l.note("approve", l.svc.DecideDraft(l.t.Context(), draft.ID, draft.Revision(), true))
}

func (l *lifecycle) requireOnePublication() {
	l.t.Helper()
	drafts, jobs := l.svc.Drafts(), l.svc.Jobs()
	if len(drafts) != 1 || len(jobs) != 1 || drafts[0].State != DraftPosted || jobs[0].State != JobCompleted {
		l.t.Fatalf("write %d: drafts = %+v, jobs = %+v, want one posted draft of a completed job", l.fault.failAt, drafts, jobs)
	}
	if got := l.gh.publications(l.kind); got != 1 {
		l.t.Fatalf("write %d: publications = %d, want one", l.fault.failAt, got)
	}
}

func driveLostWrite(t *testing.T, kind DraftKind, fault faultJournal) bool {
	t.Helper()
	l := newLifecycle(t, kind, &fault)
	l.advance()
	if !fault.crash {
		l.advance()
	}
	l.restart()
	l.advance()
	l.advance()
	l.restart()
	l.requireOnePublication()
	return fault.fired
}

type lostWrite struct {
	kind   DraftKind
	landed int
	crash  bool
}

func (tc lostWrite) name() string {
	return fmt.Sprintf("%s/landed=%d/crash=%t", tc.kind, tc.landed, tc.crash)
}

func (tc lostWrite) drive(t *testing.T) {
	t.Parallel()
	for failAt := 1; ; failAt++ {
		if !driveLostWrite(t, tc.kind, faultJournal{failAt: failAt, landed: tc.landed, crash: tc.crash}) {
			return
		}
	}
}

func lostWriteCases() []lostWrite {
	var cases []lostWrite
	for _, kind := range []DraftKind{DraftComment, DraftPullRequest} {
		for _, landed := range []int{0, 1, 2} {
			for _, crash := range []bool{true, false} {
				cases = append(cases, lostWrite{kind: kind, landed: landed, crash: crash})
			}
		}
	}
	return cases
}

func TestLostWriteAtEveryStepPublishesOnce(t *testing.T) {
	for _, tc := range lostWriteCases() {
		t.Run(tc.name(), tc.drive)
	}
}

type failingPrepare struct {
	*fakeWorktrees
	err error
}

func (w *failingPrepare) Prepare(ctx context.Context, request WorktreeRequest) (Worktree, error) {
	if w.err != nil {
		return Worktree{}, w.err
	}
	return w.fakeWorktrees.Prepare(ctx, request)
}

type retryWorld struct {
	now   time.Time
	deps  Dependencies
	trees *failingPrepare
	svc   *Service
}

func newRetryWorld(t *testing.T, err error) *retryWorld {
	t.Helper()
	w := &retryWorld{now: testNow, deps: fakeDeps(t, t.TempDir()), trees: &failingPrepare{fakeWorktrees: &fakeWorktrees{dir: seedCharterDir(t)}, err: err}}
	w.deps.Clock = func() time.Time { return w.now }
	w.deps.Worktrees = w.trees
	w.svc = newService(t, enabledConfig(), w.deps)
	t.Cleanup(func() {
		if err := w.svc.store.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	admitIssues(t, w.svc, 7)
	return w
}

func (w *retryWorld) runDue(t *testing.T) bool {
	t.Helper()
	job, started, err := w.svc.store.StartNext(t.Context(), w.svc.budgetLimits())
	if err != nil {
		t.Fatalf("StartNext: %v", err)
	}
	if !started {
		return false
	}
	if !w.svc.takeSlot() {
		t.Fatal("no free worker slot")
	}
	w.svc.workers.Add(1)
	w.svc.runJob(t.Context(), job)
	return true
}

func (w *retryWorld) requireRunsAfter(t *testing.T, wait time.Duration) {
	t.Helper()
	failed := w.now
	w.now = failed.Add(wait - time.Second)
	if w.runDue(t) {
		t.Fatalf("the job ran again before %s had passed", wait)
	}
	w.now = failed.Add(wait + wait/4)
	if !w.runDue(t) {
		t.Fatalf("the job did not run again within a quarter over %s: %+v", wait, w.svc.Jobs())
	}
}

func (w *retryWorld) requireJob(t *testing.T, state JobState, reason string) {
	t.Helper()
	job := w.svc.Jobs()[0]
	if job.State != state || !strings.Contains(job.Reason, reason) {
		t.Fatalf("job = %s (%q), want %s with %q", job.State, job.Reason, state, reason)
	}
}

func TestTemporaryJobFailureIsRetriedABoundedNumberOfTimes(t *testing.T) {
	refused := &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
	w := newRetryWorld(t, fmt.Errorf("daltoki: git fetch: %w", refused))
	if !w.runDue(t) {
		t.Fatal("the admitted job did not start")
	}
	for _, wait := range []time.Duration{time.Minute, 2 * time.Minute} {
		w.requireJob(t, JobQueued, "connection refused")
		w.requireRunsAfter(t, wait)
	}
	if err := w.svc.store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	w.svc = newService(t, enabledConfig(), w.deps)
	for _, wait := range []time.Duration{4 * time.Minute, 8 * time.Minute} {
		w.requireJob(t, JobQueued, "connection refused")
		w.requireRunsAfter(t, wait)
	}
	w.requireJob(t, JobFailed, "connection refused")
}

func TestOnlyDefiniteFailureEndsAJobAtOnce(t *testing.T) {
	latch := github.WriteLatchState{Host: "api.github.test", Status: 429, RetryAt: testNow.Add(20 * time.Minute)}
	for _, tc := range []struct {
		name string
		err  error
		wait time.Duration
	}{
		{"rate limit", &github.APIError{Operation: "get repository", Status: 429, RetryAt: testNow.Add(30 * time.Minute)}, 30 * time.Minute},
		{"write latch", &github.WriteLatchedError{Latch: latch}, 20 * time.Minute},
		{"server error", &github.APIError{Operation: "get repository", Status: 500, RetryAt: testNow.Add(30 * time.Minute)}, time.Minute},
		{"cancelled context", fmt.Errorf("orchestrate: node triage: %w", context.Canceled), time.Minute},
		{"missing repository", &github.APIError{Operation: "get repository", Status: 404, RetryAt: testNow.Add(30 * time.Minute)}, 0},
		{"job budget", fmt.Errorf("orchestrate: node triage: %w", errJobBudget), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newRetryWorld(t, tc.err)
			if !w.runDue(t) {
				t.Fatal("the admitted job did not start")
			}
			if tc.wait == 0 {
				w.requireJob(t, JobFailed, tc.err.Error())
				return
			}
			w.requireJob(t, JobQueued, tc.err.Error())
			w.trees.err = nil
			w.requireRunsAfter(t, tc.wait)
			w.requireJob(t, JobWaitingApproval, "")
		})
	}
}

func moveRemoteBranch(ctx context.Context, t *testing.T, trees *Worktrees, intent PushIntent) string {
	t.Helper()
	bare := trees.remote(intent.Repository)
	head, err := runGit(ctx, bare, nil, "rev-parse", "refs/heads/main")
	if err != nil {
		t.Fatalf("read main: %v", err)
	}
	if _, err := runGit(ctx, bare, nil, "update-ref", "refs/heads/"+intent.Branch, strings.TrimSpace(head)); err != nil {
		t.Fatalf("move the branch: %v", err)
	}
	return strings.TrimSpace(head)
}

func requireReason(t *testing.T, draft Draft, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(draft.Reason, part) {
			t.Fatalf("draft %s reason = %q, want it to contain %q", draft.State, draft.Reason, part)
		}
	}
}

func TestUnresolvedDraftStoresTheUnknownOutcomeAndTheLastCheck(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	trees, intent := localFix(ctx, t)
	pushFault(loseConnection).install(trees, intent.Repository)
	svc, _ := localFixService(t, trees)
	draft := requireUncertainThenApprove(ctx, t, svc, approveLocalFix(ctx, t, svc, intent))
	trees.publishGit = startGit

	client := svc.deps.Client
	svc.deps.Client = failingGitHub(t)
	draft = requireUncertainThenApprove(ctx, t, svc, draft)
	requireReason(t, draft, errPushUncertain.Error(), "status 500")
	svc.deps.Client = client

	competitor := moveRemoteBranch(ctx, t, trees, intent)
	draft = requireUncertainThenApprove(ctx, t, svc, draft)
	requireReason(t, draft, errPushUncertain.Error(), intent.Branch, competitor)
}

func TestPushThatFindsAMovedBranchStoresWhatItFound(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	trees, intent := localFix(ctx, t)
	var competitor string
	pushFault(func(context.Context, string, string, gitPush) (string, error) {
		competitor = moveRemoteBranch(ctx, t, trees, intent)
		return "", errors.New("daltoki test: the connection was lost")
	}).install(trees, intent.Repository)
	svc, _ := localFixService(t, trees)

	draft := requireUncertainThenApprove(ctx, t, svc, approveLocalFix(ctx, t, svc, intent))

	requireReason(t, draft, errPushUncertain.Error(), "the connection was lost", competitor)
}

func TestBranchHoldingAnotherCommitWaitsForANewDecision(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	trees, intent := localFix(ctx, t)
	svc, gh := localFixService(t, trees)
	approveLocalFix(ctx, t, svc, intent)
	competitor := moveRemoteBranch(ctx, t, trees, intent)
	reads := 0
	trees.publishGit = func(ctx context.Context, dir string, extra [][2]string, started func(pid int), args ...string) (string, error) {
		reads++
		return startGit(ctx, dir, extra, started, args...)
	}

	svc.publishApproved(ctx)
	svc.publishApproved(ctx)

	draft := svc.Drafts()[0]
	requireReason(t, draft, intent.Branch, competitor, "approve again")
	if draft.State != DraftUncertain || draft.pushUnresolved() || reads != 1 {
		t.Fatalf("draft %s (%q) after %d branch reads, want an uncertain draft after one read", draft.State, draft.Reason, reads)
	}
	if _, err := runGit(ctx, trees.remote(intent.Repository), nil, "update-ref", "-d", "refs/heads/"+intent.Branch); err != nil {
		t.Fatalf("restore the branch: %v", err)
	}
	if err := svc.DecideDraft(ctx, draft.ID, draft.Revision(), true); err != nil {
		t.Fatalf("approve again: %v", err)
	}
	svc.publishApproved(ctx)
	requirePostedFix(t, svc, len(gh.createdPulls()), nil)
}

func appendRawRecords(t *testing.T, home string, records ...string) {
	t.Helper()
	j, err := journal.Open(serviceJournalDir(home))
	if err != nil {
		t.Fatalf("open journal: %v", err)
	}
	defer func() {
		if err := j.Close(); err != nil {
			t.Errorf("close journal: %v", err)
		}
	}()
	for _, record := range records {
		kind, payload, _ := strings.Cut(record, " ")
		raw := fmt.Sprintf(`{"version":1,"type":%q,"kind":%q,"at":"2026-11-24T12:00:00Z",%s}`, kind, kind, payload)
		if _, err := j.Append(t.Context(), journalSession, []byte(raw)); err != nil {
			t.Fatalf("append %s: %v", kind, err)
		}
	}
}

func TestStoreWrittenByTheEarlierFormatLoads(t *testing.T) {
	home := t.TempDir()
	appendRawRecords(t, home,
		kindDeliveryAccepted+` "delivery":{"source":"poll","key":"poll|1"}`,
		kindJobCreated+` "job":{"id":"j-1","kind":"fix","repository":"octo/repo","issue":9,"state":"queued"}`,
		kindBudgetReserved+` "budget":{"jobId":"j-1","day":"2026-11-24","tokens":1000,"costUsdMicros":1000}`,
		kindJobState+` "job":{"id":"j-1","state":"running"}`,
		kindJobThread+` "job":{"id":"j-1","node":"fix","thread":"thread-1"}`,
		kindDraftCreated+` "draft":{"id":"d-1","jobId":"j-1","kind":"comment","body":"Looks like a nil map."}`,
		kindJobState+` "job":{"id":"j-1","state":"waiting-approval","usage":{"tokens":10,"costUsdMicros":1}}`,
		kindJobState+` "job":{"id":"j-1","state":"failed","reason":"the push was refused"}`,
		kindDraftEdited+` "draft":{"id":"d-1","body":"Edited after the job failed."}`,
	)
	svc := newService(t, enabledConfig(), fakeDeps(t, home))
	defer requireClosed(t, svc)

	if err := svc.store.Damaged(); err != nil {
		t.Fatalf("the earlier store is damaged: %v", err)
	}
	job, draft := svc.Jobs()[0], svc.Drafts()[0]
	if job.State != JobFailed || job.Attempts != 0 || draft.State != DraftPending || draft.Body != "Edited after the job failed." {
		t.Fatalf("job = %+v, draft = %+v", job, draft)
	}
}
