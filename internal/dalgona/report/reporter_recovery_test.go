package report

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/failure"
	"github.com/gosuda/dalgona/internal/dalgona/github"
)

type scriptedGitHub struct {
	mu          sync.Mutex
	searches    int
	createCalls int
	onSearch    func()
	createErr   error
}

func (g *scriptedGitHub) Repository(context.Context, github.Repository) (github.RepositoryInfo, github.ResponseMeta, error) {
	return github.RepositoryInfo{}, github.ResponseMeta{}, nil
}

func (g *scriptedGitHub) SearchIssues(context.Context, github.IssueSearch) (github.SearchResult, github.ResponseMeta, error) {
	g.mu.Lock()
	g.searches++
	hook := g.onSearch
	g.mu.Unlock()
	if hook != nil {
		hook()
	}
	return github.SearchResult{}, github.ResponseMeta{}, nil
}

func (g *scriptedGitHub) CreateIssue(ctx context.Context, _ github.CreateIssue) (github.Issue, github.ResponseMeta, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.createCalls++
	if ctx.Err() != nil {
		return github.Issue{}, github.ResponseMeta{}, &github.AmbiguousWriteError{Operation: "create issue"}
	}
	return github.Issue{}, github.ResponseMeta{}, g.createErr
}

func (g *scriptedGitHub) ReactIssue(context.Context, github.IssueReaction) (github.ResponseMeta, error) {
	return github.ResponseMeta{}, nil
}

func (g *scriptedGitHub) counts() (int, int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.searches, g.createCalls
}

func openScriptedReporter(t *testing.T, home string, gh GitHub, clock *manualClock) *Reporter {
	t.Helper()
	r, err := Open(t.Context(), Options{
		Home:        home,
		Client:      gh,
		Credentials: &stubSource{access: "token", expires: time.Now().Add(time.Hour)},
		Eligibility: Eligibility{Origin: failure.OriginTest, Test: true},
		Now:         clock.Now,
		Notice:      io.Discard,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return r
}

func openIdleScriptedReporter(t *testing.T, home string, gh *scriptedGitHub, clock *manualClock) *Reporter {
	t.Helper()
	r := openScriptedReporter(t, home, gh, clock)
	if err := r.Close(t.Context()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	return r
}

func receiptState(t *testing.T, home, fp string) string {
	t.Helper()
	for _, receipt := range readState(t, home).Receipts {
		if receipt.Fingerprint == fp {
			return receipt.State
		}
	}
	return ""
}

func requireSearchChargeOnly(t *testing.T, home string) {
	t.Helper()
	state := readState(t, home)
	if state.Creates != 0 || state.Rests != 1 || !state.LastWrite.IsZero() {
		t.Errorf("creates=%d REST=%d last write=%v; want only one search", state.Creates, state.Rests, state.LastWrite)
	}
}

func TestReporterCanceledBeforeCreateKeepsEntry(t *testing.T) {
	fp := strings.Repeat("e", 64)
	home := t.TempDir()
	clock := &manualClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	gh := &scriptedGitHub{onSearch: cancel}
	r := openIdleScriptedReporter(t, home, gh, clock)
	if err := r.Enqueue(t.Context(), testRecord(fp)); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	if err := r.Drain(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Drain = %v; want context canceled", err)
	}
	if _, creates := gh.counts(); creates != 0 {
		t.Fatalf("create calls = %d; want 0 after cancellation", creates)
	}
	if state := receiptState(t, home, fp); state != "" {
		t.Fatalf("receipt = %q; want none for an undispatched create", state)
	}
	requireSearchChargeOnly(t, home)
	if entries := readQueueEntries(t, home); len(entries) != 1 {
		t.Fatalf("queued = %d; want 1 retained", len(entries))
	}
}

func TestReporterPreDispatchCreateErrorRollsBack(t *testing.T) {
	fp := strings.Repeat("e", 63) + "f"
	home := t.TempDir()
	clock := &manualClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	gh := &scriptedGitHub{createErr: errors.New("github: create issue: failure reporting gh credential unavailable")}
	r := openIdleScriptedReporter(t, home, gh, clock)
	if err := r.Enqueue(t.Context(), testRecord(fp)); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	if err := r.Drain(t.Context()); err == nil {
		t.Fatal("Drain = nil; want the pre-dispatch error")
	}
	if state := receiptState(t, home, fp); state != "" {
		t.Fatalf("receipt = %q; want none for an undispatched create", state)
	}
	requireSearchChargeOnly(t, home)
	if entries := readQueueEntries(t, home); len(entries) != 1 {
		t.Fatalf("queued = %d; want 1 retained", len(entries))
	}
}

func TestReporterUncertainEntryDropsAfterResolvingSearch(t *testing.T) {
	fp := strings.Repeat("f", 63) + "0"
	home := t.TempDir()
	clock := &manualClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	gh := &scriptedGitHub{createErr: &github.AmbiguousWriteError{Operation: "create issue"}}
	r := openIdleScriptedReporter(t, home, gh, clock)
	if err := r.Enqueue(t.Context(), testRecord(fp)); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	for range 3 {
		if err := r.Drain(t.Context()); err != nil {
			t.Fatalf("Drain: %v", err)
		}
		clock.Advance(61 * time.Second)
	}
	searches, creates := gh.counts()
	if searches != 2 || creates != 1 {
		t.Fatalf("searches=%d creates=%d; want 2 and 1", searches, creates)
	}
	if entries := readQueueEntries(t, home); len(entries) != 0 {
		t.Fatalf("queued = %d; want the uncertain entry dropped", len(entries))
	}
	if state := receiptState(t, home, fp); state != receiptUncertain {
		t.Fatalf("receipt = %q; want %q kept", state, receiptUncertain)
	}
}

func TestReporterLiveLatchFromBugBundle(t *testing.T) {
	home := t.TempDir()
	clock := &manualClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	gh := &scriptedGitHub{}
	r := openScriptedReporter(t, home, gh, clock)
	defer func() { _ = r.Close(t.Context()) }()
	spy := &spyBundleGitHub{createErr: &github.APIError{Operation: "create issue", Status: http.StatusUnauthorized}}
	want := "failure reporting stopped after HTTP 401; review access before enabling again"
	_, err := SubmitBugBundle(t.Context(), BugBundleSubmitOptions{Home: home, Submit: true, Title: "bug", Body: "clean body", Client: spy})
	if err == nil || err.Error() != want {
		t.Fatalf("SubmitBugBundle = %v; want %q", err, want)
	}
	if err := r.Drain(t.Context()); err == nil || err.Error() != want {
		t.Fatalf("Drain = %v; want %q", err, want)
	}
	if err := r.Close(t.Context()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := readState(t, home).StoppedStatus; got != http.StatusUnauthorized {
		t.Fatalf("stored latch = %d; want 401", got)
	}
}

func TestReporterBundleStopsActiveDrain(t *testing.T) {
	home := t.TempDir()
	clock := &manualClock{now: time.Now()}
	spy := &spyBundleGitHub{createErr: &github.APIError{Operation: "create issue", Status: http.StatusTooManyRequests}}
	gh := &scriptedGitHub{onSearch: func() {
		_, err := SubmitBugBundle(t.Context(), BugBundleSubmitOptions{Home: home, Submit: true, Title: "bug", Body: "clean body", Client: spy})
		if err == nil || !strings.Contains(err.Error(), "HTTP 429") {
			t.Errorf("SubmitBugBundle = %v; want HTTP 429", err)
		}
	}}
	r := openScriptedReporter(t, home, gh, clock)
	defer func() { _ = r.Close(t.Context()) }()
	r.cancelDrain()
	if err := r.Enqueue(t.Context(), testRecord(strings.Repeat("a", 64))); err != nil {
		t.Fatal(err)
	}
	if err := r.Drain(t.Context()); err == nil || !strings.Contains(err.Error(), "HTTP 429") {
		t.Errorf("Drain = %v; want HTTP 429", err)
	}
	if searches, creates := gh.counts(); searches != 1 || creates != 0 {
		t.Errorf("searches = %d, creates = %d; want one search and no create", searches, creates)
	}
	requireSearchCredentialOnly(t, r)
}

func requireSearchCredentialOnly(t *testing.T, r *Reporter) {
	t.Helper()
	source, ok := r.source.(*stubSource)
	if !ok {
		t.Fatalf("unexpected source %T", r.source)
	}
	if source.calls != 1 {
		t.Errorf("credential calls = %d; want only the search credential", source.calls)
	}
}

func TestReporterCredentialFailurePersistsDrainProgress(t *testing.T) {
	home := t.TempDir()
	clock := &manualClock{now: time.Now()}
	source := &stubSource{access: "token"}
	gh := &scriptedGitHub{onSearch: func() { source.err = errAuthorizationExpired }}
	r := openIdleScriptedReporter(t, home, gh, clock)
	r.source = source
	if err := r.Enqueue(t.Context(), testRecord(strings.Repeat("a", 64))); err != nil {
		t.Fatal(err)
	}
	clock.Advance(6 * 24 * time.Hour)
	fresh := strings.Repeat("b", 64)
	if err := r.Enqueue(t.Context(), testRecord(fresh)); err != nil {
		t.Fatal(err)
	}
	clock.Advance(2 * 24 * time.Hour)
	if err := r.Drain(t.Context()); !errors.Is(err, errAuthorizationExpired) {
		t.Fatalf("Drain = %v; want expired credential", err)
	}
	if entries := readQueueEntries(t, home); len(entries) != 1 || entries[0].Fingerprint != fresh {
		t.Errorf("stored queue = %v; want only fresh entry", entries)
	}
	if got := readState(t, home).Rests; got != 1 {
		t.Errorf("stored REST charges = %d; want one search", got)
	}
}
