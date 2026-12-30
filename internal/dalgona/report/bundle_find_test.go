package report

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dalgona/github"
)

type issueListSpy struct {
	items   []github.IssueItem
	request github.IssuesRequest
	err     error
}

func (s *issueListSpy) CreateIssue(context.Context, github.CreateIssue) (github.Issue, github.ResponseMeta, error) {
	return github.Issue{}, github.ResponseMeta{}, errors.New("unexpected create")
}

func (s *issueListSpy) Repository(context.Context, github.Repository) (github.RepositoryInfo, github.ResponseMeta, error) {
	return github.RepositoryInfo{}, github.ResponseMeta{}, errors.New("unexpected repository read")
}

func (s *issueListSpy) SearchIssues(context.Context, github.IssueSearch) (github.SearchResult, github.ResponseMeta, error) {
	return github.SearchResult{}, github.ResponseMeta{}, errors.New("unexpected search")
}

func (s *issueListSpy) ReactIssue(context.Context, github.IssueReaction) (github.ResponseMeta, error) {
	return github.ResponseMeta{}, errors.New("unexpected reaction")
}

func (s *issueListSpy) Issues(_ context.Context, request github.IssuesRequest) (github.IssuesPage, github.ResponseMeta, error) {
	s.request = request
	return github.IssuesPage{Items: s.items}, github.ResponseMeta{}, s.err
}

func pullRequestItem(t *testing.T, number int64, marker string) github.IssueItem {
	t.Helper()
	var item github.IssueItem
	raw, err := json.Marshal(map[string]any{"number": number, "body": marker, "pull_request": map[string]string{"url": "https://api.github.com/repos/gosuda/dalgona/pulls/" + fmt.Sprint(number)}})
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &item); err != nil {
		t.Fatal(err)
	}
	return item
}

func TestFindBugBundleReadsTheIssuesUpdatedSinceTheSend(t *testing.T) {
	const marker = "dalgona-report-0123456789abcdef0123456789abcdef"
	started := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		items  []github.IssueItem
		now    time.Time
		err    error
		want   string
		refuse string
	}{
		"found": {
			items: []github.IssueItem{{Number: 3}, {Number: 9, Body: "# title\n- Report ID: " + marker + "\n", HTMLURL: "https://github.com/gosuda/dalgona/issues/9"}},
			want:  "https://github.com/gosuda/dalgona/issues/9",
		},
		"found without a link": {
			items: []github.IssueItem{{Number: 4, Body: "- Report ID: " + marker}},
			want:  "https://github.com/gosuda/dalgona/issues/4",
		},
		"absent once the send had time to settle": {
			now:  started.Add(bugSettleAge),
			want: "",
		},
		"too recent to rule out": {
			now:    started.Add(bugSettleAge - time.Second),
			refuse: "too recent",
		},
		"too many newer issues": {
			items:  make([]github.IssueItem, bugListPage),
			now:    started.Add(time.Hour),
			refuse: "too many newer issues",
		},
		"listing failed": {
			err:    errors.New("github: issues: status 503"),
			refuse: "status 503",
		},
		"a pull request carrying the marker is not the report": {
			items: []github.IssueItem{pullRequestItem(t, 5, marker)},
			now:   started.Add(bugSettleAge),
			want:  "",
		},
	} {
		t.Run(name, func(t *testing.T) {
			spy := &issueListSpy{items: tc.items, err: tc.err}
			now := tc.now
			opts := BugBundleSubmitOptions{Submit: true, Client: spy, Now: func() time.Time { return now }}
			got, err := FindBugBundle(t.Context(), opts, marker, started)
			requireBugLookup(t, got, err, tc.want, tc.refuse)
			if spy.request.Repository.Owner != reportOwner || spy.request.Repository.Name != reportRepo {
				t.Fatalf("listed %+v, want %s", spy.request.Repository, reportFullName)
			}
			if len(tc.items) == 0 && !spy.request.Since.Equal(started.Add(-bugListSlack)) {
				t.Fatalf("listed since %v, want %v", spy.request.Since, started.Add(-bugListSlack))
			}
		})
	}
}

func requireBugLookup(t *testing.T, got string, err error, want, refuse string) {
	t.Helper()
	if refuse != "" {
		if err == nil || !strings.Contains(err.Error(), refuse) {
			t.Fatalf("FindBugBundle = %q, %v, want a refusal with %q", got, err, refuse)
		}
		return
	}
	if err != nil || got != want {
		t.Fatalf("FindBugBundle = %q, %v, want %q", got, err, want)
	}
}
