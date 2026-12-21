//go:build !windows

package exec

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

type cancelSignalRunner struct {
	runner.Runner
	signals []runner.Signal
	times   []time.Time
}

func (r *cancelSignalRunner) Signal(ctx context.Context, id string, signal runner.Signal) error {
	r.times = append(r.times, time.Now())
	r.signals = append(r.signals, signal)
	return r.Runner.Signal(ctx, id, signal)
}

func checkCancelGrace(t *testing.T) {
	run := &cancelSignalRunner{Runner: &exitAfterKillRunner{after: 1}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := New().wait(ctx, run, runner.ProcessSpec{ID: "pipe-cancel"}, time.Minute)
		done <- err
	}()
	synctest.Wait()
	started := time.Now()
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel error = %v", err)
	}
	if !slices.Equal(run.signals, []runner.Signal{runner.SignalTerm, runner.SignalKill}) {
		t.Fatalf("cancel signals = %v, want TERM then KILL", run.signals)
	}
	if elapsed := run.times[1].Sub(run.times[0]); elapsed != 500*time.Millisecond {
		t.Fatalf("TERM to KILL = %s, want cancellation grace 500ms", elapsed)
	}
	if elapsed := time.Since(started); elapsed > 4*time.Second {
		t.Fatalf("cancellation to return = %s, want at most 4s", elapsed)
	}
}

func TestExecCancelWithPipeHoldingGrandchildReturnsPromptlyAndReaps(t *testing.T) {
	synctest.Test(t, checkCancelGrace)
	env, closeRunner := testEnv(t)
	defer closeRunner()
	run := &cancelSignalRunner{Runner: env.Runner}
	env.Runner = run
	scratch := t.TempDir()
	pidFile := filepath.Join(scratch, "pid")
	ready := filepath.Join(scratch, "ready")
	script := `trap "" TERM; ` + pipeHoldGrandchildScript(pidFile, ready)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan execOutcome, 1)
	go func() {
		args := jsontext.Value(`{"command":` + strconv.Quote(script) + `,"escalate":true}`)
		result, err := New().Run(ctx, tool.Call{ID: "pipe-cancel", Args: args}, env)
		done <- execOutcome{result: result, runErr: err}
	}()
	waitForPath(t, ready, cancel)
	cancel()
	outcome := awaitExecOutcome(t, done)
	if !slices.Equal(run.signals, []runner.Signal{runner.SignalTerm, runner.SignalKill}) {
		t.Fatalf("cancel signals = %v, want TERM then KILL", run.signals)
	}
	if !errors.Is(outcome.runErr, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", outcome.runErr)
	}
	if outcome.result.OK {
		t.Fatal("canceled run reported OK")
	}
	requireGrandchildReaped(t, pidFile)
}

type readyProcessRunner struct {
	runner.Runner
	ready string
}

func (r readyProcessRunner) Start(ctx context.Context, spec runner.ProcessSpec) error {
	if err := r.Runner.Start(ctx, spec); err != nil {
		return err
	}
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		_, err := os.Stat(r.ready)
		if err == nil {
			return nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return errors.Join(err, runner.StopAndAwaitExit(ctx, r.Runner, spec.ID, time.Second))
		}
		select {
		case <-ctx.Done():
			return errors.Join(context.Cause(ctx), runner.StopAndAwaitExit(ctx, r.Runner, spec.ID, time.Second))
		case <-tick.C:
		}
	}
}

func TestExecTimeoutWithPipeHoldingGrandchildReapsAndSettles(t *testing.T) {
	env, closeRunner := testEnv(t)
	defer closeRunner()
	scratch := t.TempDir()
	pidFile := filepath.Join(scratch, "pid")
	ready := filepath.Join(scratch, "ready")
	script := pipeHoldGrandchildScript(pidFile, ready)
	env.Runner = readyProcessRunner{Runner: env.Runner, ready: ready}
	ctx := t.Context()
	if deadline, ok := t.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Until(deadline)/2)
		defer cancel()
	}
	toolExec := New()
	toolExec.grace = 200 * time.Millisecond
	toolExec.killWait = 5 * time.Second
	args := jsontext.Value(`{"command":` + strconv.Quote(script) + `,"timeout_ms":500,"escalate":true}`)
	result, err := toolExec.Run(ctx, tool.Call{ID: "pipe-timeout", Args: args}, env)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("error = %v, want timeout", err)
	}
	if result.OK || result.ExitCode == nil {
		t.Fatalf("result = %+v, want nonzero settled exit", result)
	}
	requireGrandchildReaped(t, pidFile)
}

func pipeHoldGrandchildScript(pidFile, ready string) string {
	inner := `trap "" TERM; echo $$ > ` + strconv.Quote(pidFile) + `; : > ` + strconv.Quote(ready) + `; exec sleep 300`
	if runtime.GOOS == "linux" {
		return `setsid sh -c ` + strconv.Quote(inner) + ` & sleep 300`
	}
	return `sh -c ` + strconv.Quote(inner) + ` & sleep 300`
}

func requireGrandchildReaped(t *testing.T, pidFile string) {
	t.Helper()
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("read grandchild pid: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		t.Fatalf("parse grandchild pid %q: %v", data, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if grandchildGone(pid) {
			return
		}
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("grandchild %d survived cancellation", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func grandchildGone(pid int) bool {
	if runtime.GOOS == "linux" {
		_, err := os.Stat("/proc/" + strconv.Itoa(pid) + "/stat")
		return errors.Is(err, fs.ErrNotExist)
	}
	return syscall.Kill(pid, 0) != nil
}
