package report

import (
	"context"
	json "encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/github"
)

type spyBundleGitHub struct {
	creates   []github.CreateIssue
	createErr error
}

func (s *spyBundleGitHub) Repository(context.Context, github.Repository) (github.RepositoryInfo, github.ResponseMeta, error) {
	return github.RepositoryInfo{}, github.ResponseMeta{}, nil
}

func (s *spyBundleGitHub) SearchIssues(context.Context, github.IssueSearch) (github.SearchResult, github.ResponseMeta, error) {
	return github.SearchResult{}, github.ResponseMeta{}, nil
}

func (s *spyBundleGitHub) CreateIssue(_ context.Context, input github.CreateIssue) (github.Issue, github.ResponseMeta, error) {
	s.creates = append(s.creates, input)
	if s.createErr != nil {
		return github.Issue{}, github.ResponseMeta{}, s.createErr
	}
	return github.Issue{Number: 42, URL: "https://github.com/gosuda/dalgona/issues/42"}, github.ResponseMeta{Status: 201}, nil
}

func (s *spyBundleGitHub) ReactIssue(context.Context, github.IssueReaction) (github.ResponseMeta, error) {
	return github.ResponseMeta{}, nil
}

func TestSubmitBugBundleGatesConsentAndSecrets(t *testing.T) {
	spy := &spyBundleGitHub{}
	assertBundleRejected(t, spy, BugBundleSubmitOptions{
		Submit: false,
		Title:  "bug",
		Body:   "clean diagnostic report",
		Client: spy,
	}, "Submit=false")

	fakeToken := "ghp_" + strings.Repeat("a", 36)
	assertBundleRejected(t, spy, BugBundleSubmitOptions{
		Submit: true,
		Title:  "bug",
		Body:   "leaked token " + fakeToken,
		Client: spy,
	}, "unredacted secret")

	url, err := SubmitBugBundle(t.Context(), BugBundleSubmitOptions{
		Submit: true,
		Title:  "[dalgona] test bug",
		Body:   "redacted diagnostic body",
		Client: spy,
	})
	if err != nil {
		t.Fatalf("SubmitBugBundle: %v", err)
	}
	if url != "https://github.com/gosuda/dalgona/issues/42" || len(spy.creates) != 1 {
		t.Fatalf("url=%q creates=%+v", url, spy.creates)
	}
	created := spy.creates[0]
	if created.Owner != "gosuda" || created.Repo != "dalgona" || len(created.Labels) != 0 {
		t.Fatalf("create input = %+v, want gosuda/dalgona title+body only", created)
	}
}

func TestSubmitBugBundleSendsTheApprovedBodyWholeOrNotAtAll(t *testing.T) {
	spy := &spyBundleGitHub{}
	assertBundleRejected(t, spy, BugBundleSubmitOptions{
		Submit: true,
		Title:  "bug",
		Body:   strings.Repeat("a", rpc.BugBundleMaxBytes+1),
		Client: spy,
	}, "body past the preview bound")
	approved := "  indented report\n"
	if _, err := SubmitBugBundle(t.Context(), BugBundleSubmitOptions{Submit: true, Title: "bug", Body: approved, Client: spy}); err != nil {
		t.Fatalf("SubmitBugBundle: %v", err)
	}
	if len(spy.creates) != 1 || spy.creates[0].Body != approved {
		t.Fatalf("created = %+v, want the approved body unchanged", spy.creates)
	}
}

func TestSubmitBugBundleCutsALongTitleOnACharacter(t *testing.T) {
	for _, title := range []string{strings.Repeat("가", 100), "a" + strings.Repeat("가", 100)} {
		spy := &spyBundleGitHub{}
		if _, err := SubmitBugBundle(t.Context(), BugBundleSubmitOptions{Submit: true, Title: title, Body: "report", Client: spy}); err != nil {
			t.Fatalf("SubmitBugBundle: %v", err)
		}
		if sent := spy.creates[0].Title; !utf8.ValidString(sent) || len(sent) > rpc.BugBundleMaxTitleBytes || !strings.HasPrefix(title, sent) {
			t.Fatalf("title = %d bytes, valid=%v: %q", len(sent), utf8.ValidString(sent), sent)
		}
	}
}

func assertBundleRejected(t *testing.T, spy *spyBundleGitHub, opts BugBundleSubmitOptions, label string) {
	t.Helper()
	if _, err := SubmitBugBundle(t.Context(), opts); err == nil || len(spy.creates) != 0 {
		t.Fatalf("%s: err=%v creates=%d, want refusal and 0 creates", label, err, len(spy.creates))
	}
}

func TestSubmitBugBundleRequiresStoredConsentWhenUsingLiveClient(t *testing.T) {
	home := t.TempDir()
	_, err := SubmitBugBundle(t.Context(), BugBundleSubmitOptions{
		Home:   home,
		Method: consentMethodGH,
		Submit: true,
		Title:  "bug",
		Body:   "clean body",
	})
	if err == nil || !strings.Contains(err.Error(), "consent") {
		t.Fatalf("missing consent err = %v, want consent error", err)
	}

	if writeErr := WriteConsent(home, consentMethodGH, time.Now()); writeErr != nil {
		t.Fatal(writeErr)
	}
	spy := &spyBundleGitHub{}
	url, err := SubmitBugBundle(t.Context(), BugBundleSubmitOptions{
		Home:        home,
		Method:      consentMethodGH,
		Version:     "test",
		Submit:      true,
		Title:       "bug",
		Body:        "clean body",
		Credentials: &staticBundleCred{access: "tok"},
		NewClient:   func(string, CredentialSource) (GitHub, error) { return spy, nil },
	})
	if err != nil || url == "" || len(spy.creates) != 1 {
		t.Fatalf("consented submit: url=%q err=%v creates=%d", url, err, len(spy.creates))
	}
}

type staticBundleCred struct{ access string }

func (s *staticBundleCred) Credential(context.Context) (Credential, error) {
	return Credential{Access: s.access}, nil
}

type latchingCredential struct{ home string }

func (s latchingCredential) Credential(context.Context) (Credential, error) {
	_ = latchBugBundleHome(s.home, http.StatusTooManyRequests)
	return Credential{Access: "token"}, nil
}

func stoppedDuringCredentialClient(t *testing.T, home string) *github.Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		t.Errorf("unexpected dispatch: %s", req.Method)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)
	client, err := NewReporterClient(server.URL, server.Client(), "test", latchingCredential{home: home})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestSubmitBugBundleStoppedDuringCredential(t *testing.T) {
	home := t.TempDir()
	client := stoppedDuringCredentialClient(t, home)
	_, err := SubmitBugBundle(t.Context(), BugBundleSubmitOptions{Home: home, Submit: true, Title: "bug", Body: "clean body", Client: client})
	if err == nil || !strings.Contains(err.Error(), "HTTP 429") {
		t.Fatalf("err=%v, want HTTP 429 stop error", err)
	}
}

func TestDrainStoppedDuringCredential(t *testing.T) {
	home := t.TempDir()
	r := openScriptedReporter(t, home, stoppedDuringCredentialClient(t, home), &manualClock{now: time.Now()})
	defer func() { _ = r.Close(t.Context()) }()
	r.cancelDrain()
	if err := r.Enqueue(t.Context(), testRecord(strings.Repeat("a", 64))); err != nil {
		t.Fatal(err)
	}
	if err := r.Drain(t.Context()); err == nil || !strings.Contains(err.Error(), "HTTP 429") {
		t.Fatalf("err=%v, want HTTP 429 stop error", err)
	}
}

func TestSubmitBugBundleRefusesStoppedReporter(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, reportDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(reporterState{StoppedStatus: http.StatusTooManyRequests})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, stateFileName), encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	spy := &spyBundleGitHub{}
	_, err = SubmitBugBundle(t.Context(), BugBundleSubmitOptions{Home: home, Submit: true, Title: "bug", Body: "clean body", Client: spy})
	want := "failure reporting stopped after HTTP 429; review access before enabling again"
	if err == nil || err.Error() != want || len(spy.creates) != 0 {
		t.Fatalf("err=%v creates=%d, want %q and 0 creates", err, len(spy.creates), want)
	}
}

func TestSubmitBugBundleLatchesOnRestriction(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests} {
		home := t.TempDir()
		spy := &spyBundleGitHub{createErr: &github.APIError{Operation: "create issue", Status: status}}
		opts := BugBundleSubmitOptions{Home: home, Submit: true, Title: "bug", Body: "clean body", Client: spy}
		want := fmt.Sprintf("failure reporting stopped after HTTP %d; review access before enabling again", status)
		if _, err := SubmitBugBundle(t.Context(), opts); err == nil || err.Error() != want {
			t.Fatalf("status %d: err=%v, want %q", status, err, want)
		}
		if got := readState(t, home).StoppedStatus; got != status {
			t.Fatalf("status %d: stored latch = %d", status, got)
		}
		if _, err := SubmitBugBundle(t.Context(), opts); err == nil || err.Error() != want || len(spy.creates) != 1 {
			t.Fatalf("status %d: second submit err=%v creates=%d, want latch refusal", status, err, len(spy.creates))
		}
	}
}

func TestSubmitBugBundleClipsTitleAndRefusesOversizedBody(t *testing.T) {
	spy := &spyBundleGitHub{}
	titleKeep := strings.Repeat("t", maxTitleBytes-1)
	_, err := SubmitBugBundle(t.Context(), BugBundleSubmitOptions{
		Submit: true,
		Title:  titleKeep + "é",
		Body:   "body",
		Client: spy,
	})
	if err != nil || len(spy.creates) != 1 {
		t.Fatalf("err=%v creates=%d", err, len(spy.creates))
	}
	if created := spy.creates[0]; !utf8.ValidString(created.Title) || created.Title != titleKeep {
		t.Fatalf("title len=%d valid=%v, want whole runes within %d bytes", len(created.Title), utf8.ValidString(created.Title), maxTitleBytes)
	}
	_, err = SubmitBugBundle(t.Context(), BugBundleSubmitOptions{
		Submit: true,
		Title:  "title",
		Body:   strings.Repeat("b", rpc.BugBundleMaxBytes) + "é",
		Client: spy,
	})
	if err == nil || len(spy.creates) != 1 {
		t.Fatalf("oversized body err=%v creates=%d, want a refusal and no create", err, len(spy.creates))
	}
}
