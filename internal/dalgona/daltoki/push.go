package daltoki

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const (
	pushGuardPrefix  = "push-"
	pushGuardOwner   = "owner"
	pushGuardRefused = "refused"
)

var (
	errPushUncertain = errors.New("daltoki: branch update outcome unknown. Check the branch before approving again")
	errPushRejected  = errors.New("daltoki: branch update was refused")
	errPushUnread    = errors.New("daltoki: the branch could not be read after the push")
	errGitNotStarted = errors.New("daltoki: git did not start")
)

const prePushGuard = `#!/bin/sh
set -eu
refuse() {
	: > "${0%/*}/refused"
	exit 1
}
IFS= read -r expected < "${0%/*}/expected" || exit 1
IFS=' ' read -r source commit ref old || [ -n "$source" ] || exit 0
[ "$commit $ref $old" = "$expected" ] || refuse
if IFS= read -r extra || [ -n "$extra" ]
then
	refuse
fi
`

func installPushGuard(dir string, intent PushIntent) error {
	old := strings.ToLower(intent.ExpectedHeadSHA)
	if old == "" {
		old = strings.Repeat("0", len(intent.Commit))
	}
	expected := strings.ToLower(intent.Commit) + " refs/heads/" + intent.Branch + " " + old + "\n"
	if err := os.WriteFile(filepath.Join(dir, "expected"), []byte(expected), 0o400); err != nil {
		return fmt.Errorf("daltoki: write expected branch update: %w", err)
	}
	hook := filepath.Join(dir, "pre-push")
	if err := writePushHook(hook); err != nil {
		return fmt.Errorf("daltoki: install push guard: %w", err)
	}
	if runtime.GOOS == "windows" {
		script, err := os.ReadFile(hook)
		if err != nil {
			return fmt.Errorf("daltoki: read push guard: %w", err)
		}
		if string(script) != prePushGuard {
			return errors.New("daltoki: invalid push guard script")
		}
		return nil
	}
	if _, err := exec.LookPath(hook); err != nil {
		return fmt.Errorf("daltoki: push guard is not executable: %w", err)
	}
	return nil
}

func writePushHook(path string) error {
	hook, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err = hook.WriteString(prePushGuard); err == nil {
		err = hook.Chmod(0o500)
	}
	return errors.Join(err, hook.Close())
}

func processStart(pid int) (string, error) {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return "", fmt.Errorf("daltoki: read process status: %w", err)
	}
	_, text, found := strings.CutLast(string(data), ")")
	fields := strings.Fields(text)
	if !found || len(fields) < 20 {
		return "", errors.New("daltoki: invalid process status")
	}
	return fields[19], nil
}

func recordGuardOwner(dir string, pid int) error {
	if runtime.GOOS != "linux" {
		return nil
	}
	start, err := processStart(pid)
	if err != nil {
		return err
	}
	owner := strconv.Itoa(pid) + " " + start + "\n"
	if err := os.WriteFile(filepath.Join(dir, pushGuardOwner), []byte(owner), 0o400); err != nil {
		return fmt.Errorf("daltoki: record push guard owner: %w", err)
	}
	return nil
}

func readGuardOwner(dir string) (pid int, start string, ok bool) {
	data, err := os.ReadFile(filepath.Join(dir, pushGuardOwner))
	if err != nil {
		return 0, "", false
	}
	owner, complete := strings.CutSuffix(string(data), "\n")
	pidText, start, _ := strings.Cut(owner, " ")
	pid, err = strconv.Atoi(pidText)
	return pid, start, complete && err == nil && pid > 0 && start != ""
}

func guardAbandoned(dir string) bool {
	if runtime.GOOS != "linux" {
		return false
	}
	if _, err := processStart(os.Getpid()); err != nil {
		return false
	}
	pid, start, ok := readGuardOwner(dir)
	if !ok {
		return false
	}
	current, err := processStart(pid)
	return errors.Is(err, fs.ErrNotExist) || err == nil && current != start
}

func sweepPushGuards(root string) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return fmt.Errorf("daltoki: list push guards: %w", err)
	}
	var errs []error
	for _, entry := range entries {
		dir := filepath.Join(root, entry.Name())
		if entry.IsDir() && strings.HasPrefix(entry.Name(), pushGuardPrefix) && guardAbandoned(dir) {
			errs = append(errs, os.RemoveAll(dir))
		}
	}
	return errors.Join(errs...)
}

func (w *Worktrees) pushBranch(ctx context.Context, mirror string, auth [][2]string, intent PushIntent, begin func() error) error {
	root, err := filepath.Abs(mirror)
	if err != nil {
		return fmt.Errorf("daltoki: locate mirror for push guard: %w", err)
	}
	if sweepErr := sweepPushGuards(root); sweepErr != nil {
		slog.WarnContext(ctx, "daltoki: leftover push guards were not removed", "mirror", root, "error", sweepErr)
	}
	dir, err := os.MkdirTemp(root, pushGuardPrefix)
	if err != nil {
		return fmt.Errorf("daltoki: create push guard directory: %w", err)
	}
	defer func() {
		if removeErr := os.RemoveAll(dir); removeErr != nil {
			slog.WarnContext(ctx, "daltoki: push guard was not removed", "guard", dir, "error", removeErr)
		}
	}()
	if err := installPushGuard(dir, intent); err != nil {
		return err
	}
	settings := make([][2]string, len(auth)+1)
	copy(settings, auth)
	settings[len(auth)] = [2]string{"core.hooksPath", filepath.ToSlash(dir)}
	started := func(pid int) {
		if ownerErr := recordGuardOwner(dir, pid); ownerErr != nil {
			slog.WarnContext(ctx, "daltoki: push guard owner was not recorded", "guard", dir, "error", ownerErr)
		}
	}
	if err := begin(); err != nil {
		return err
	}
	refspec := intent.Commit + ":refs/heads/" + intent.Branch
	out, pushErr := w.publishGit(ctx, mirror, settings, started, "push", "--quiet", "--porcelain", w.remote(intent.Repository), refspec)
	if errors.Is(pushErr, errGitNotStarted) {
		return pushErr
	}
	return w.pushOutcome(ctx, mirror, auth, intent, classifyPushError(dir, out, refspec, pushErr))
}

func classifyPushError(dir, out, refspec string, pushErr error) error {
	if pushErr == nil {
		return nil
	}
	if _, err := os.Stat(filepath.Join(dir, pushGuardRefused)); err == nil || remoteRefused(out, refspec) {
		return errors.Join(errPushRejected, pushErr)
	}
	return pushErr
}

func remoteRefused(out, refspec string) bool {
	for line := range strings.Lines(out) {
		status, ok := strings.CutPrefix(line, "!\t"+refspec+"\t")
		if ok && (strings.HasPrefix(status, "[rejected]") || strings.HasPrefix(status, "[remote rejected]")) {
			return true
		}
	}
	return false
}

func (w *Worktrees) pushOutcome(ctx context.Context, mirror string, auth [][2]string, intent PushIntent, pushErr error) error {
	if pushErr == nil {
		return nil
	}
	done, readErr := w.checkPushHead(ctx, mirror, auth, intent)
	stale := errors.Is(readErr, ErrStaleRevision)
	switch {
	case done:
		return nil
	case errors.Is(pushErr, errPushRejected) && readErr != nil && !stale:
		return errors.Join(pushErr, errPushUnread, readErr)
	case errors.Is(pushErr, errPushRejected):
		return errors.Join(pushErr, readErr)
	case stale:
		return errors.Join(errPushUncertain, pushErr, errors.New(movedBranch(intent.Branch, readErr).Error()))
	default:
		return errors.Join(errPushUncertain, pushErr, readErr)
	}
}
