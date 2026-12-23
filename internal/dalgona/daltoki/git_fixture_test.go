package daltoki

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type gitFixture struct {
	pushInterleaving
	t                         *testing.T
	mirror, bare, ref, commit string
	observations, attempts    int
	lostReceipt, failedRead   bool
}

func (tc pushInterleaving) intercept(t *testing.T, trees *Worktrees, intent PushIntent) *gitFixture {
	t.Helper()
	f := &gitFixture{
		pushInterleaving: tc, t: t,
		mirror: trees.mirror(intent.Repository), bare: trees.remote(intent.Repository),
		ref: "refs/heads/" + intent.Branch, commit: intent.Commit,
	}
	if !filepath.IsAbs(f.mirror) || !filepath.IsAbs(f.bare) || f.ref != "refs/heads/daltoki/j-"+tc.name {
		t.Fatal("unexpected publication fixture paths or ref")
	}
	if !validCommit(f.commit) || strings.Trim(f.commit, "0") == "" {
		t.Fatalf("invalid publication fixture commit %q", f.commit)
	}
	trees.publishGit = f.run
	return f
}

func (f *gitFixture) run(ctx context.Context, dir string, settings [][2]string, started func(pid int), args ...string) (string, error) {
	if dir != f.mirror {
		f.t.Errorf("publication directory = %q, want %q", dir, f.mirror)
		return "", errors.New("unexpected publication directory")
	}
	switch {
	case slices.Equal(args, []string{"ls-remote", "--heads", f.bare, f.ref}):
		if f.lostReceipt {
			f.failedRead = true
			return "", errors.New("fixture lost publication read-back")
		}
		out, err := runGit(ctx, dir, settings, args...)
		if err == nil {
			f.observations++
		}
		return out, err
	case slices.Equal(args, []string{"push", "--quiet", "--porcelain", f.bare, f.commit + ":" + f.ref}):
		return f.push(ctx, settings, started, args)
	default:
		f.t.Errorf("unexpected publication arguments: %q", args)
		return "", errors.New("unexpected Git operation outside publication fixture")
	}
}

func (f *gitFixture) push(ctx context.Context, settings [][2]string, started func(pid int), args []string) (string, error) {
	f.attempts++
	if f.observations == 0 || f.attempts != 1 {
		f.t.Errorf("push attempt %d after %d successful observations", f.attempts, f.observations)
		return "", errors.New("unexpected publication attempt")
	}
	if f.competitor != "" {
		if _, err := runGit(ctx, f.bare, nil, "update-ref", f.ref, f.competitor, f.expected); err != nil {
			f.t.Errorf("install competing head: %v", err)
			return "", err
		}
	}
	out, err := startGit(ctx, f.mirror, settings, started, args...)
	if !f.failReadback {
		return out, err
	}
	f.lostReceipt = true
	if err == nil {
		err = errors.New("fixture lost push receipt")
	}
	return out, err
}

func (f *gitFixture) checkPush() {
	f.t.Helper()
	if f.attempts != 1 {
		f.t.Fatalf("normal push attempts after observation = %d, want one", f.attempts)
	}
	if f.failReadback && !f.failedRead {
		f.t.Fatal("missing failed read-back after successful push")
	}
}
