package daltoki

import (
	"cmp"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dalgona/github"
)

func refusedFix(ctx context.Context, t *testing.T) (*Service, *fakeGitHub, *Worktrees) {
	t.Helper()
	trees, intent := localFix(ctx, t)
	pushFault(refuseAtRemote).install(trees, intent.Repository)
	svc, gh := localFixService(t, trees)
	if err := svc.publish(ctx, approveLocalFix(ctx, t, svc, intent)); err == nil {
		t.Fatal("the refused push succeeded")
	}
	return svc, gh, trees
}

func TestRefusedPushLeavesADraftTheOperatorCanReject(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	svc, _, _ := refusedFix(ctx, t)
	draft := svc.Drafts()[0]
	requireReason(t, draft, "refused", "approve it again")

	if err := svc.DecideDraft(ctx, draft.ID, draft.Revision(), false); err != nil {
		t.Fatalf("reject after a refused push: %v", err)
	}
	if job := svc.Jobs()[0]; job.State != JobCompleted {
		t.Fatalf("job = %s, want completed", job.State)
	}
}

func TestRefusedPushDraftCanBeEditedAndApprovedAgain(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	svc, gh, trees := refusedFix(ctx, t)
	draft := svc.Drafts()[0]
	if _, err := runGit(ctx, trees.remote(draft.Repository), nil, "config", "--unset", "receive.hideRefs"); err != nil {
		t.Fatalf("lift the refusal: %v", err)
	}
	trees.publishGit = startGit
	if err := svc.EditDraft(ctx, draft.ID, draft.Revision(), "Fix again", "Edited body"); err != nil {
		t.Fatalf("edit: %v", err)
	}
	if err := svc.DecideDraft(ctx, draft.ID, svc.Drafts()[0].Revision(), true); err != nil {
		t.Fatalf("approve: %v", err)
	}
	svc.publishApproved(ctx)
	requirePostedFix(t, svc, len(gh.createdPulls()), nil)
}

func legacyRefusedStore(t *testing.T, home string, state JobState) {
	t.Helper()
	records := []string{
		kindJobCreated + ` "job":{"id":"j-1","kind":"fix","repository":"octo/repo","issue":9,"state":"queued"}`,
		kindJobState + ` "job":{"id":"j-1","state":"running"}`,
		kindDraftCreated + ` "draft":{"id":"d-1","jobId":"j-1","kind":"comment","body":"Looks like a nil map."}`,
		kindJobState + ` "job":{"id":"j-1","state":"waiting-approval"}`,
		kindDraftDecided + ` "draft":{"id":"d-1","decision":"approved"}`,
		kindJobState + ` "job":{"id":"j-1","state":"` + string(state) + `","reason":"the push was refused"}`,
	}
	appendRawRecords(t, home, records...)
}

func TestEarlierStoreWithARefusedDraftCanBeRejected(t *testing.T) {
	home := t.TempDir()
	legacyRefusedStore(t, home, JobFailed)
	svc := newService(t, enabledConfig(), fakeDeps(t, home))
	defer requireClosed(t, svc)
	draft := svc.Drafts()[0]

	if err := svc.DecideDraft(t.Context(), draft.ID, draft.Revision(), false); err != nil {
		t.Fatalf("reject: %v", err)
	}
}

func TestRecoveryRevivesAnEarlierRefusedDraft(t *testing.T) {
	home := t.TempDir()
	legacyRefusedStore(t, home, JobFailed)
	svc := newService(t, enabledConfig(), fakeDeps(t, home))
	defer requireClosed(t, svc)

	if err := svc.recoverState(t.Context()); err != nil {
		t.Fatalf("recoverState: %v", err)
	}

	job, draft := svc.Jobs()[0], svc.Drafts()[0]
	if job.State != JobWaitingApproval || draft.State != DraftPending {
		t.Fatalf("job %s, draft %s, want a pending draft of a waiting job", job.State, draft.State)
	}
	requireReason(t, draft, "the push was refused")
	if err := svc.EditDraft(t.Context(), draft.ID, draft.Revision(), "", "Edited"); err != nil {
		t.Fatalf("edit: %v", err)
	}
}

func TestFailedJobDraftRefusesEditAndApproval(t *testing.T) {
	home := t.TempDir()
	legacyRefusedStore(t, home, JobFailed)
	svc := newService(t, enabledConfig(), fakeDeps(t, home))
	defer requireClosed(t, svc)
	draft := svc.Drafts()[0]

	if err := svc.EditDraft(t.Context(), draft.ID, draft.Revision(), "", "Edited"); !errors.Is(err, ErrDraftState) {
		t.Fatalf("edit = %v, want %v", err, ErrDraftState)
	}
	if err := svc.DecideDraft(t.Context(), draft.ID, draft.Revision(), true); !errors.Is(err, ErrDraftState) {
		t.Fatalf("approve = %v, want %v", err, ErrDraftState)
	}
}

func TestPendingDraftOfAFailedJobRefusesApproval(t *testing.T) {
	home := t.TempDir()
	appendRawRecords(t, home,
		kindJobCreated+` "job":{"id":"j-1","kind":"fix","repository":"octo/repo","issue":9,"state":"queued"}`,
		kindJobState+` "job":{"id":"j-1","state":"running"}`,
		kindDraftCreated+` "draft":{"id":"d-1","jobId":"j-1","kind":"comment","body":"Looks like a nil map."}`,
		kindJobState+` "job":{"id":"j-1","state":"waiting-approval"}`,
		kindJobState+` "job":{"id":"j-1","state":"failed"}`,
	)
	svc := newService(t, enabledConfig(), fakeDeps(t, home))
	defer requireClosed(t, svc)
	draft := svc.Drafts()[0]

	if err := svc.DecideDraft(t.Context(), draft.ID, draft.Revision(), true); !errors.Is(err, ErrDraftState) {
		t.Fatalf("approve = %v, want %v", err, ErrDraftState)
	}
}

type reviewSite struct {
	mu     sync.Mutex
	posts  int
	status int
	body   string
	head   string
	posted []string
}

func (r *reviewSite) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	status, body := http.StatusOK, `[]`
	switch {
	case req.Method == http.MethodPost:
		r.posts++
		sent, _ := io.ReadAll(req.Body)
		r.posted = append(r.posted, string(sent))
		status, body = http.StatusCreated, `{"id":1,"html_url":"https://github.test/c/1"}`
		if r.posts == 1 && r.status != 0 {
			status, body = r.status, r.body
			if r.status == http.StatusTooManyRequests {
				w.Header().Set("Retry-After", "1")
			}
		}
	case strings.HasSuffix(req.URL.Path, "/pulls/9"):
		body = `{"number":9,"base":{"ref":"main"},"head":{"ref":"topic","sha":"` + cmp.Or(r.head, strings.Repeat("a", 40)) + `"}}`
	}
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

func (r *reviewSite) postCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.posts
}

func reviewWorld(t *testing.T, site *reviewSite) (*retryWorld, *fakeGraphs) {
	t.Helper()
	server := httptest.NewServer(site)
	t.Cleanup(server.Close)
	client, err := github.NewClient(github.ClientConfig{
		BaseURL: server.URL, Repositories: []github.Repository{{Owner: "octo", Name: "repo"}}, Policy: "bot",
	}, stubCredential{}, nil)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	graphs := &fakeGraphs{output: `{"verdict":"pass","summary":"Fine."}`}
	w := &retryWorld{now: testNow, deps: fakeDeps(t, t.TempDir())}
	w.deps.Client, w.deps.Graphs = client, graphs
	w.deps.Clock = func() time.Time { return w.now }
	w.svc = newService(t, enabledConfig(), w.deps)
	w.svc.publishing = true
	t.Cleanup(func() {
		if err := w.svc.store.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	job := &jobRecord{ID: "j-1", Kind: JobTaste, Repository: "octo/repo", Issue: 9, State: JobQueued}
	if _, err := w.svc.store.accept(t.Context(), deliveryRecord{Source: "poll", Key: "poll|taste"}, job); err != nil {
		t.Fatalf("accept: %v", err)
	}
	return w, graphs
}

func TestRateLimitedReviewIsSentAgainWithoutASecondRun(t *testing.T) {
	site := &reviewSite{status: http.StatusTooManyRequests, body: `{"message":"slow down"}`}
	w, graphs := reviewWorld(t, site)
	if !w.runDue(t) {
		t.Fatal("the job did not start")
	}
	w.requireJob(t, JobQueued, "status 429")
	waitFor(t, "the latch to clear", func() bool { _, latched := w.svc.WriteLatch(); return !latched })

	w.now = testNow.Add(2 * time.Hour)
	if !w.runDue(t) {
		t.Fatal("the job did not run again")
	}

	w.requireJob(t, JobCompleted, "")
	if _, _, runs := graphs.counts(); runs != 1 || site.postCount() != 2 {
		t.Fatalf("graph runs = %d, posts = %d, want one run and two posts", runs, site.postCount())
	}
}

func (r *reviewSite) move(head string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.head = head
}

func TestKeptReviewIsDroppedWhenTheHeadMoves(t *testing.T) {
	site := &reviewSite{status: http.StatusTooManyRequests, body: `{"message":"slow down"}`}
	w, graphs := reviewWorld(t, site)
	if !w.runDue(t) {
		t.Fatal("the job did not start")
	}
	waitFor(t, "the latch to clear", func() bool { _, latched := w.svc.WriteLatch(); return !latched })
	moved := strings.Repeat("b", 40)
	site.move(moved)

	w.now = testNow.Add(2 * time.Hour)
	if !w.runDue(t) {
		t.Fatal("the job did not run again")
	}
	w.requireJob(t, JobQueued, "head moved")
	if got := site.postCount(); got != 1 {
		t.Fatalf("posts = %d, want the old review not sent", got)
	}
	w.now = testNow.Add(4 * time.Hour)
	if !w.runDue(t) {
		t.Fatal("the job did not review the new head")
	}

	w.requireJob(t, JobCompleted, "")
	_, _, runs := graphs.counts()
	if runs != 2 || !strings.Contains(site.posted[1], "Reviewed commit: `"+moved) {
		t.Fatalf("graph runs = %d, last post = %s, want a second run naming %s", runs, site.posted[1], moved)
	}
}

func TestRefusedReviewCommentIsClassifiedByItsMessage(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		state      JobState
	}{
		{"locked", `{"message":"Unable to create comment because issue is locked."}`, http.StatusForbidden, JobFailed},
		{"archived", `{"message":"Repository was archived so is read-only."}`, http.StatusForbidden, JobFailed},
		{"not permitted", `{"message":"Resource not accessible by integration"}`, http.StatusForbidden, JobFailed},
		{"throttled", `{"message":"Validation Failed","errors":[{"message":"was submitted too quickly"}]}`, http.StatusUnprocessableEntity, JobQueued},
		{"invalid", `{"message":"Validation Failed","errors":["body is too long"]}`, http.StatusUnprocessableEntity, JobFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, _ := reviewWorld(t, &reviewSite{status: tc.status, body: tc.body})
			if !w.runDue(t) {
				t.Fatal("the job did not start")
			}
			w.requireJob(t, tc.state, "status ")
			if _, latched := w.svc.WriteLatch(); latched {
				t.Fatalf("writes stay latched after %s", tc.name)
			}
		})
	}
}

func TestReceiptFreezeSurvivesAJournalReread(t *testing.T) {
	w := newLookupWorld(t, DraftComment)
	store := w.svc.store
	admitted, err := store.MarkSending(t.Context(), w.draft.ID, w.draft.Revision())
	if err != nil {
		t.Fatalf("MarkSending: %v", err)
	}
	if err := store.MarkUncertain(t.Context(), admitted.ID, "send timed out"); err != nil {
		t.Fatalf("MarkUncertain: %v", err)
	}
	real := store.journal
	store.journal = &unreadableOnce{faultJournal: &faultJournal{serviceJournal: real, failAt: 1}, broken: true}
	if err := store.MarkPosted(t.Context(), admitted.ID, draftReceipt{ID: 1}); !errors.Is(err, errWriteLost) {
		t.Fatalf("MarkPosted = %v, want the failed write", err)
	}
	if err := store.SaveRelayAfter(t.Context(), "1"); !errors.Is(err, errJournalReread) {
		t.Fatalf("SaveRelayAfter = %v, want %v", err, errJournalReread)
	}

	current := draftState(w.svc, admitted.ID)

	if current.State != DraftSending || current.Reason != receiptUnconfirmed {
		t.Fatalf("draft = %s (%q), want it held", current.State, current.Reason)
	}
	if err := w.svc.DecideDraft(t.Context(), current.ID, current.Revision(), false); !errors.Is(err, ErrDraftState) {
		t.Fatalf("reject = %v, want %v", err, ErrDraftState)
	}
	requireClosed(t, w.svc)
}

func TestUnstoredOutcomeIsStoredOnTheNextPass(t *testing.T) {
	w := newRetryWorld(t, nil)
	store := w.svc.store
	job, started, err := store.StartNext(t.Context(), w.svc.budgetLimits())
	if err != nil || !started || !w.svc.takeSlot() {
		t.Fatalf("StartNext = %t, %v", started, err)
	}
	real := store.journal
	store.journal = &unreadableOnce{faultJournal: &faultJournal{serviceJournal: real, failAt: 1}, broken: true}
	if err := store.SaveRelayAfter(t.Context(), "1"); !errors.Is(err, errWriteLost) {
		t.Fatalf("SaveRelayAfter = %v, want the failed write", err)
	}
	w.svc.workers.Add(1)
	w.svc.runJob(t.Context(), job)

	w.svc.storeUnsaved(t.Context())

	w.requireJob(t, JobWaitingApproval, "")
	if drafts := w.svc.Drafts(); len(drafts) != 1 {
		t.Fatalf("drafts = %+v, want one", drafts)
	}
}

func TestFailedPushStartLeavesTheDraftEditable(t *testing.T) {
	ctx := t.Context()
	svc := newService(t, enabledConfig(), fakeDeps(t, t.TempDir()))
	defer requireClosed(t, svc)
	draft := approveLocalFix(ctx, t, svc, PushIntent{Branch: "daltoki/j-1", Commit: strings.Repeat("a", 40)})
	store := svc.store
	store.journal = &faultJournal{serviceJournal: store.journal, failAt: 1, landed: 1}

	if err := store.StartPush(ctx, draft, JobPush{Branch: draft.Head, Commit: draft.Commit}); !errors.Is(err, errWriteLost) {
		t.Fatalf("StartPush = %v, want the failed write", err)
	}

	if err := svc.EditDraft(ctx, draft.ID, draft.Revision(), "", "Edited"); err != nil {
		t.Fatalf("edit after a push that never started: %v", err)
	}
}

func TestRedeliveryAfterAPartialAdmissionAddsOnlyTheReceipt(t *testing.T) {
	home := t.TempDir()
	appendRawRecords(t, home, kindJobCreated+` "job":{"id":"j-1","kind":"fix","repository":"octo/repo","issue":9,"state":"queued"}`,
		kindJobState+` "job":{"id":"j-1","state":"blocked"}`)
	svc := newService(t, enabledConfig(), fakeDeps(t, home))
	defer requireClosed(t, svc)
	job := &jobRecord{ID: "j-1", Kind: JobFix, Repository: "octo/repo", Issue: 9, State: JobQueued}

	accepted, err := svc.store.accept(t.Context(), deliveryRecord{Source: "poll", Key: "poll|1"}, job)

	if err != nil || !accepted || len(svc.Jobs()) != 1 {
		t.Fatalf("redelivery = %t, %v with %d jobs", accepted, err, len(svc.Jobs()))
	}
}

func acceptJobs(t *testing.T, store *serviceStore, kinds ...JobKind) {
	t.Helper()
	for i, kind := range kinds {
		id := "j-" + strconv.Itoa(i+1)
		job := &jobRecord{ID: id, Kind: kind, Repository: "octo/repo", Issue: int64(i + 1), State: JobQueued}
		if _, err := store.accept(t.Context(), deliveryRecord{Source: "poll", Key: id}, job); err != nil {
			t.Fatalf("accept: %v", err)
		}
	}
}

func TestWaitingJobDoesNotStopADueRetry(t *testing.T) {
	ctx := t.Context()
	svc := newService(t, enabledConfig(), fakeDeps(t, t.TempDir()))
	defer requireClosed(t, svc)
	store := svc.store
	limits := BudgetLimits{JobsPerDay: 5, Job: Usage{Tokens: 10, CostUSDMicros: 10}, Daily: Usage{Tokens: 25, CostUSDMicros: 25}}
	acceptJobs(t, store, JobTaste, JobTriage, JobTriage)
	setShutdown := func(held bool) {
		if err := store.RecordControl(ctx, controlRecord{Shutdown: held}); err != nil {
			t.Fatalf("RecordControl: %v", err)
		}
	}
	setShutdown(true)
	for range 2 {
		if _, started, err := store.StartNext(ctx, limits); err != nil || !started {
			t.Fatalf("StartNext = %t, %v", started, err)
		}
	}
	if err := store.Finish(ctx, "j-2", jobOutcome{state: JobQueued}); err != nil {
		t.Fatalf("requeue: %v", err)
	}
	setShutdown(false)

	job, started, err := store.StartNext(ctx, limits)

	if err != nil || !started || job.ID != "j-2" {
		t.Fatalf("StartNext = %q %t %v, want the reserved retry j-2", job.ID, started, err)
	}
}

func supersededStore(t *testing.T, home string, newer JobState) {
	t.Helper()
	commit := strings.Repeat("a", 40)
	var records []string
	for _, id := range []string{"1", "2"} {
		job, draft := "j-"+id, "d-"+id
		records = append(records,
			kindJobCreated+` "job":{"id":"`+job+`","kind":"fix","repository":"octo/repo","issue":9,"state":"queued"}`,
			kindJobState+` "job":{"id":"`+job+`","state":"running"}`,
			kindDraftCreated+` "draft":{"id":"`+draft+`","jobId":"`+job+`","kind":"pull-request","title":"Fix","body":"Fix","head":"daltoki/`+job+`","base":"main","commit":"`+commit+`"}`,
			kindJobState+` "job":{"id":"`+job+`","state":"waiting-approval"}`,
		)
		if id == "1" {
			records = append(records,
				kindDraftDecided+` "draft":{"id":"d-1","decision":"approved"}`,
				kindJobState+` "job":{"id":"j-1","state":"failed","reason":"the push was refused"}`,
			)
		}
	}
	if newer != JobWaitingApproval {
		records = append(records, kindJobState+` "job":{"id":"j-2","state":"`+string(newer)+`"}`)
	}
	appendRawRecords(t, home, records...)
}

func requireSuperseded(t *testing.T, svc *Service) {
	t.Helper()
	draft := svc.Drafts()[0]
	reason := draft
	if err := svc.EditDraft(t.Context(), draft.ID, draft.Revision(), "", "Edited"); !errors.Is(err, ErrDraftState) {
		t.Errorf("edit = %v, want %v", err, ErrDraftState)
	}
	draft = svc.Drafts()[0]
	if err := svc.DecideDraft(t.Context(), draft.ID, draft.Revision(), true); !errors.Is(err, ErrDraftState) {
		t.Errorf("approve = %v, want %v", err, ErrDraftState)
	}
	requireReason(t, reason, "j-2 holds the issue", "reject")
}

func TestSupersededJobIsNotRevived(t *testing.T) {
	for _, tc := range []struct {
		name     string
		newer    JobState
		restarts int
	}{
		{"newer completed", JobCompleted, 1},
		{"newer waiting", JobWaitingApproval, 1},
		{"newer completed, second restart", JobCompleted, 2},
	} {
		t.Run(tc.name, func(t *testing.T) { requireEndedForGood(t, tc.newer, tc.restarts) })
	}
}

func recoveredService(t *testing.T, deps Dependencies, restarts int) *Service {
	t.Helper()
	var svc *Service
	for i := range restarts {
		if i > 0 {
			requireClosed(t, svc)
		}
		svc = newService(t, enabledConfig(), deps)
		if err := svc.recoverState(t.Context()); err != nil {
			t.Fatalf("recoverState: %v", err)
		}
	}
	return svc
}

func requireEndedForGood(t *testing.T, newer JobState, restarts int) {
	t.Helper()
	home := t.TempDir()
	supersededStore(t, home, newer)
	deps, gh, trees := fixDeps(t, home, nil)
	svc := recoveredService(t, deps, restarts)
	defer requireClosed(t, svc)
	svc.publishing = true

	requireSuperseded(t, svc)
	svc.publishApproved(t.Context())

	if pushes, pulls := len(trees.pushed()), len(gh.createdPulls()); pushes != 0 || pulls != 0 {
		t.Fatalf("pushes = %d, pull requests = %d, want none for the ended job", pushes, pulls)
	}
	draft := svc.Drafts()[0]
	if err := svc.DecideDraft(t.Context(), draft.ID, draft.Revision(), false); err != nil {
		t.Fatalf("reject: %v", err)
	}
}
