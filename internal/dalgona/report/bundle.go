package report

import (
	"cmp"
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/secrets"
	"github.com/gosuda/dalgona/internal/dalgona/github"
)

type BugBundleSubmitOptions struct {
	Home           string
	Method         string
	Version        string
	Submit         bool
	HomeOverridden bool
	Title          string
	Body           string
	Client         GitHub
	Credentials    CredentialSource
	NewGHSource    func() CredentialSource
	NewAppSource   func(home string, now func() time.Time) (CredentialSource, error)
	NewClient      func(version string, source CredentialSource) (GitHub, error)
	Now            func() time.Time
}

const (
	bugSettleAge = 2 * time.Minute
	bugListSlack = 5 * time.Minute
	bugListPage  = 100
)

type issueLister interface {
	Issues(context.Context, github.IssuesRequest) (github.IssuesPage, github.ResponseMeta, error)
}

func SubmitBugBundle(ctx context.Context, opts BugBundleSubmitOptions) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !opts.Submit {
		return "", errors.New("bug bundle: submission requires explicit submit consent")
	}
	title, body, err := sanitizeBugBundlePayload(opts.Title, opts.Body)
	if err != nil {
		return "", err
	}
	client, err := resolveBugBundleClient(opts)
	if err != nil {
		return "", err
	}
	if err = bugBundleLatched(opts.Home); err != nil {
		return "", err
	}
	ctx = context.WithValue(ctx, dispatchCheckKey{}, func() error { return bugBundleLatched(opts.Home) })
	issue, _, err := client.CreateIssue(ctx, github.CreateIssue{
		Owner: reportOwner,
		Repo:  reportRepo,
		Title: title,
		Body:  body,
	})
	if err != nil {
		if status, ok := apiStatus(err); ok && stopStatus(status) {
			return "", latchBugBundleHome(opts.Home, status)
		}
		return "", err
	}
	return cmp.Or(issue.URL, fmt.Sprintf("https://github.com/%s/%s/issues/%d", reportOwner, reportRepo, issue.Number)), nil
}

func FindBugBundle(ctx context.Context, opts BugBundleSubmitOptions, marker string, started time.Time) (string, error) {
	client, err := resolveBugBundleClient(opts)
	if err != nil {
		return "", err
	}
	lister, ok := client.(issueLister)
	if !ok {
		return "", errors.New("bug bundle: this client cannot list issues")
	}
	page, _, err := lister.Issues(ctx, github.IssuesRequest{
		Repository: github.Repository{Owner: reportOwner, Name: reportRepo},
		Since:      started.Add(-bugListSlack),
	})
	if err != nil {
		return "", err
	}
	for _, item := range page.Items {
		if item.PullRequest == nil && strings.Contains(item.Body, marker) {
			return cmp.Or(item.HTMLURL, fmt.Sprintf("https://github.com/%s/issues/%d", reportFullName, item.Number)), nil
		}
	}
	return "", bugAbsence(opts.Now, started, len(page.Items))
}

func bugAbsence(now func() time.Time, started time.Time, listed int) error {
	if now == nil {
		now = time.Now
	}
	switch {
	case listed >= bugListPage:
		return errors.New("bug bundle: too many newer issues to rule the report out")
	case now().Sub(started) < bugSettleAge:
		return errors.New("bug bundle: the send is too recent to rule the report out")
	}
	return nil
}

func sanitizeBugBundlePayload(rawTitle, body string) (string, string, error) {
	title := cmp.Or(strings.TrimSpace(rawTitle), "dalgona bug bundle")
	if strings.TrimSpace(body) == "" {
		return "", "", errors.New("bug bundle: empty body")
	}
	if len(secrets.Scan(title)) > 0 || len(secrets.Scan(body)) > 0 {
		return "", "", errors.New("bug bundle: refused unredacted secret in issue payload")
	}
	if len(body) > rpc.BugBundleMaxBytes {
		return "", "", errors.New("bug bundle: refused a body longer than the preview bound")
	}
	return rpc.ClipBugBundleTitle(title), body, nil
}

func bugBundleLatched(home string) error {
	if home == "" {
		return nil
	}
	dir := filepath.Join(home, reportDirName)
	liveMu.Lock()
	defer liveMu.Unlock()
	if live := liveReporters[dir]; live != nil {
		return live.latched()
	}
	state, err := readStateFile(dir)
	if err != nil {
		return err
	}
	if state.StoppedStatus != 0 {
		return latchError(state.StoppedStatus)
	}
	return nil
}

func latchBugBundleHome(home string, status int) error {
	if home == "" {
		return latchError(status)
	}
	dir := filepath.Join(home, reportDirName)
	liveMu.Lock()
	defer liveMu.Unlock()
	if live := liveReporters[dir]; live != nil {
		return live.setLatch(status)
	}
	if err := storeBugBundleLatch(dir, status); err != nil {
		return errors.Join(latchError(status), err)
	}
	return latchError(status)
}

func storeBugBundleLatch(dir string, status int) (err error) {
	if err = ensureReporterDir(dir); err != nil {
		return err
	}
	release, err := lockReporterDir(dir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, release()) }()
	state, err := readStateFile(dir)
	if err != nil {
		return err
	}
	state.StoppedStatus = status
	encoded, err := json.Marshal(state)
	if err != nil {
		return fmt.Errorf("failure reporting write local state: %w", err)
	}
	return atomicWriteFile(dir, stateFileName, encoded)
}

func resolveBugBundleClient(opts BugBundleSubmitOptions) (GitHub, error) {
	if err := bugBundleLatched(opts.Home); err != nil {
		return nil, err
	}
	if opts.Client != nil {
		return opts.Client, nil
	}
	if opts.HomeOverridden {
		return nil, errors.New("bug bundle submission is off for an overridden home")
	}
	method := cmp.Or(opts.Method, consentMethodGH)
	if !ConsentValid(opts.Home, method) {
		return nil, errors.New("bug bundle submission requires failure reporting consent")
	}
	source, err := resolveBugBundleSource(opts, method)
	if err != nil {
		return nil, err
	}
	newClient := opts.NewClient
	if newClient == nil {
		newClient = func(version string, cred CredentialSource) (GitHub, error) {
			return NewReporterClient("https://api.github.com", nil, version, cred)
		}
	}
	return newClient(opts.Version, source)
}

func resolveBugBundleSource(opts BugBundleSubmitOptions, method string) (CredentialSource, error) {
	if opts.Credentials != nil {
		return opts.Credentials, nil
	}
	source, err := buildSource(OpenParams{
		Home:         opts.Home,
		Method:       method,
		Now:          opts.Now,
		NewGHSource:  opts.NewGHSource,
		NewAppSource: opts.NewAppSource,
	}, io.Discard)
	if err != nil {
		return nil, err
	}
	if source == nil {
		return nil, errors.New("bug bundle submission credential unavailable")
	}
	return source, nil
}
