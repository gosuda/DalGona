package agent

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/hosttest"
	"github.com/gosuda/dalgona/internal/dal/runner"
)

type readFailingRunner struct {
	runner.Runner
	mu      sync.Mutex
	signals []runner.Signal
	readErr error
	stopsOn runner.Signal
	exited  bool
}

func (f *readFailingRunner) Read(context.Context, string, int64) (runner.Output, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.exited {
		return runner.Output{Exit: &runner.Exit{Code: -1}}, nil
	}
	return runner.Output{Alive: true}, f.readErr
}

func (f *readFailingRunner) Signal(_ context.Context, _ string, s runner.Signal) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.signals = append(f.signals, s)
	f.exited = s == f.stopsOn
	return nil
}

func TestCollectExecStopsWhenReadFailsWhileAlive(t *testing.T) {
	for _, test := range []struct {
		name    string
		stopsOn runner.Signal
		spec    ExecSpec
	}{
		{name: "exit confirmed", stopsOn: runner.SignalTerm},
		{name: "exit unconfirmed"},
		{name: "timeout passes during the stop", stopsOn: runner.SignalKill, spec: ExecSpec{Timeout: time.Second}},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { requireReadFailureStops(t, test.stopsOn, test.spec) })
		})
	}
}

func requireReadFailureStops(t *testing.T, stopsOn runner.Signal, spec ExecSpec) {
	t.Helper()
	readErr := errors.New("read failed")
	run := &readFailingRunner{readErr: readErr, stopsOn: stopsOn}
	result, err := collectExec(t.Context(), run, "exec-1", spec)
	want := []runner.Signal{runner.SignalTerm, runner.SignalKill}
	if stopsOn == runner.SignalTerm {
		want = want[:1]
	}
	if !errors.Is(err, readErr) || !slices.Equal(run.signals, want) {
		t.Fatalf("err = %v, signals = %v; want the read error after %v", err, run.signals, want)
	}
	unconfirmed := !slices.Contains(want, stopsOn)
	if errors.Is(err, errStopUnconfirmed) != unconfirmed || result.TimedOut {
		t.Fatalf("result = %+v, err = %v; want an unconfirmed exit reported = %t", result, err, unconfirmed)
	}
}

type slowSignalRunner struct {
	runner.Runner
	exits   bool
	exitAt  time.Time
	signals []runner.Signal
}

func (r *slowSignalRunner) Read(ctx context.Context, _ string, _ int64) (runner.Output, error) {
	if err := ctx.Err(); err != nil {
		return runner.Output{}, err
	}
	if r.exitAt.IsZero() || time.Now().Before(r.exitAt) {
		return runner.Output{Alive: true}, nil
	}
	return runner.Output{Exit: &runner.Exit{Code: -1}}, nil
}

func (r *slowSignalRunner) Signal(ctx context.Context, _ string, signal runner.Signal) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.signals = append(r.signals, signal)
	time.Sleep(execTermGrace + time.Second)
	if signal == runner.SignalTerm && r.exits {
		r.exitAt = time.Now().Add(execPoll)
	}
	return nil
}

func TestCollectExecStopGraceExcludesSignalTime(t *testing.T) {
	t.Run("exit recorded", func(t *testing.T) { synctest.Test(t, requireSlowStopConfirmed) })
	t.Run("exit never recorded", func(t *testing.T) { synctest.Test(t, requireSlowStopUnconfirmed) })
}

func requireSlowStopConfirmed(t *testing.T) {
	t.Helper()
	run := &slowSignalRunner{exits: true}
	result, err := collectExec(t.Context(), run, "exec-1", ExecSpec{Timeout: time.Second})
	if err != nil || !result.TimedOut || result.ExitCode != execExitTimeout {
		t.Fatalf("result = %+v, err = %v; want confirmed timeout", result, err)
	}
	if !slices.Equal(run.signals, []runner.Signal{runner.SignalTerm}) {
		t.Fatalf("signals = %v, want TERM alone to end the command", run.signals)
	}
}

func requireSlowStopUnconfirmed(t *testing.T) {
	t.Helper()
	result, err := collectExec(t.Context(), &slowSignalRunner{}, "exec-1", ExecSpec{Timeout: time.Second})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("result = %+v, err = %v; want unconfirmed exit", result, err)
	}
}

type delayedKillRunner struct {
	runner.Runner
	exitAt time.Time
}

func (r *delayedKillRunner) Signal(_ context.Context, _ string, signal runner.Signal) error {
	if signal == runner.SignalKill {
		time.Sleep(2 * time.Second)
		r.exitAt = time.Now().Add(150 * time.Millisecond)
	}
	return nil
}

func (r *delayedKillRunner) Read(ctx context.Context, _ string, offset int64) (runner.Output, error) {
	if err := ctx.Err(); err != nil {
		return runner.Output{}, err
	}
	if r.exitAt.IsZero() || time.Now().Before(r.exitAt) {
		return runner.Output{Alive: true, Next: offset}, nil
	}
	return runner.Output{Data: []byte("tail"), Next: offset + 4, Exit: &runner.Exit{Code: 137}}, nil
}

func TestCollectExecConfirmsExitAfterSlowKill(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		result, err := collectExec(ctx, &delayedKillRunner{}, "exec-1", ExecSpec{})
		if err != nil || result.ExitCode != 137 || string(result.Output) != "tail" {
			t.Fatalf("slow KILL lost confirmed exit or final output: %+v, %v", result, err)
		}
	})
}

type stalledExecRunner struct {
	runner.Runner
	stop       context.Context
	signals    []runner.Signal
	stallReads bool
}

func (r *stalledExecRunner) Read(ctx context.Context, _ string, _ int64) (runner.Output, error) {
	if !r.stallReads {
		return runner.Output{Alive: true}, nil
	}
	return runner.Output{}, r.await(ctx)
}

func (r *stalledExecRunner) Signal(ctx context.Context, _ string, signal runner.Signal) error {
	r.signals = append(r.signals, signal)
	return r.await(ctx)
}

func (r *stalledExecRunner) await(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-r.stop.Done():
		return errors.New("the runner never replied")
	}
}

func TestCollectExecBoundsUnresponsiveRunner(t *testing.T) {
	for _, test := range []struct {
		name       string
		stallReads bool
		timeout    time.Duration
		budget     time.Duration
	}{
		{name: "read and signal", stallReads: true, budget: ExecLongestStop - execTermGrace + execCancelGrace},
		{name: "signal only", budget: ExecLongestStop - execTermGrace + execCancelGrace},
		{name: "timed out", stallReads: true, timeout: time.Second, budget: ExecLongestStop},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				stop, release := context.WithTimeout(t.Context(), 20*time.Second)
				defer release()
				callerLimit := 6 * time.Second
				ctx, cancel := context.WithTimeout(t.Context(), callerLimit)
				defer cancel()
				run := &stalledExecRunner{stop: stop, stallReads: test.stallReads}
				started := time.Now()
				result, err := collectExec(ctx, run, "exec-1", ExecSpec{Timeout: test.timeout})
				stopping := time.Since(started) - cmp.Or(test.timeout, callerLimit)
				if budget := test.budget + execPoll; err == nil || stopping > budget {
					t.Fatalf("no confirmed exit: result = %+v, err = %v, stop took %v; want an error within %v", result, err, stopping, budget)
				}
				synctest.Wait()
				if !slices.Equal(run.signals, []runner.Signal{runner.SignalTerm, runner.SignalKill}) {
					t.Fatalf("signals = %v; want TERM then KILL", run.signals)
				}
			})
		})
	}
}

type stopRunner struct {
	runner.Runner
	exitDelay   time.Duration
	readTime    time.Duration
	failedReads int
	stoppedBy   runner.Signal
	exitAt      time.Time
	termAt      time.Time
	killAt      time.Time
}

func (r *stopRunner) Read(ctx context.Context, _ string, _ int64) (runner.Output, error) {
	select {
	case <-time.After(r.readTime):
	case <-ctx.Done():
	}
	if err := ctx.Err(); err != nil {
		return runner.Output{}, err
	}
	if r.exitAt.IsZero() {
		return runner.Output{Alive: true}, nil
	}
	if r.failedReads > 0 {
		r.failedReads--
		return runner.Output{}, errors.New("read failed once")
	}
	if time.Now().Before(r.exitAt) {
		return runner.Output{Alive: true}, nil
	}
	return runner.Output{Exit: &runner.Exit{Code: -1}}, nil
}

func (r *stopRunner) Signal(_ context.Context, _ string, signal runner.Signal) error {
	switch signal {
	case runner.SignalTerm:
		r.termAt = time.Now()
	case runner.SignalKill:
		r.killAt = time.Now()
	}
	if signal == r.stoppedBy {
		r.exitAt = time.Now().Add(r.exitDelay)
	}
	return nil
}

func TestCollectExecReadsExitAfterCallerDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		result, err := collectExec(ctx, &stopRunner{stoppedBy: runner.SignalTerm}, "exec-1", ExecSpec{})
		if err != nil || result.ExitCode != -1 || result.TimedOut {
			t.Fatalf("result = %+v, err = %v; want the recorded exit", result, err)
		}
	})
}

func TestCollectExecKeepsWaitingAfterAFailedRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		run := &stopRunner{stoppedBy: runner.SignalKill, exitDelay: execKillGrace / 2, failedReads: 1}
		result, err := collectExec(t.Context(), run, "exec-1", ExecSpec{Timeout: time.Second})
		if err != nil || !result.TimedOut {
			t.Fatalf("result = %+v, err = %v; want confirmed timeout", result, err)
		}
	})
}

func TestCollectExecReadsOnceMoreAfterTheKillWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		run := &stopRunner{stoppedBy: runner.SignalKill, exitDelay: execKillGrace + time.Millisecond, readTime: execPoll / 2}
		result, err := collectExec(t.Context(), run, "exec-1", ExecSpec{Timeout: time.Second})
		if err != nil || !result.TimedOut {
			t.Fatalf("result = %+v, err = %v; want the exit read after the KILL wait", result, err)
		}
	})
}

func TestCollectExecGraceAfterTerm(t *testing.T) {
	t.Run("timeout", func(t *testing.T) { requireTermGrace(t, ExecSpec{Timeout: time.Second}, time.Hour, execTermGrace) })
	t.Run("cancellation", func(t *testing.T) { requireTermGrace(t, ExecSpec{}, time.Second, execCancelGrace) })
	t.Run("caller deadline at the timeout", func(t *testing.T) {
		requireTermGrace(t, ExecSpec{Timeout: time.Second}, time.Second+execKillGrace, execTermGrace)
	})
}

func requireTermGrace(t *testing.T, spec ExecSpec, cancelAfter, grace time.Duration) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		defer time.AfterFunc(cancelAfter, cancel).Stop()
		run := &stopRunner{stoppedBy: runner.SignalKill}
		_, err := collectExec(ctx, run, "exec-1", spec)
		if got := run.killAt.Sub(run.termAt); err != nil || got != grace && got != grace+execPoll {
			t.Fatalf("waited %v after TERM, err = %v; want %v", got, err, grace)
		}
	})
}

type hostExecCmds struct {
	env, cap, fail, slow []string
}

func portableHostExecCmds(t *testing.T) hostExecCmds {
	return hostExecCmds{
		env:  hosttest.Argv(t, "env", "DAL_SET", "env", "DAL_DROP", "cwd"),
		cap:  hosttest.Argv(t, "print", "0123456789abcdef"),
		fail: hosttest.Argv(t, "exit", "7"),
		slow: hosttest.Argv(t, "sleep", "5s"),
	}
}

func requireHostExecEnv(t *testing.T, h *harness, argv []string) {
	t.Helper()
	setVal := "present-val"
	t.Setenv("DAL_DROP", "should-be-unset")
	got, err := h.host.Exec(t.Context(), "env-check", ExecSpec{
		Argv:    argv,
		Dir:     h.cwd,
		Env:     map[string]*string{"DAL_SET": &setVal, "DAL_DROP": nil},
		Sandbox: config.SandboxOff,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.ExitCode != 0 || !strings.Contains(string(got.Output), "present-val|unset|") {
		t.Fatalf("env result = %+v (%q)", got, got.Output)
	}
	if _, statErr := os.Stat(filepath.Join(h.home, "exec")); statErr != nil {
		t.Fatalf("exec runner dir missing under configured home: %v", statErr)
	}
}

func requireHostExecCap(t *testing.T, h *harness, argv []string) {
	t.Helper()
	var streamed bytes.Buffer
	got, err := h.host.Exec(t.Context(), "cap-check", ExecSpec{
		Argv:      argv,
		Dir:       h.cwd,
		Sandbox:   config.SandboxOff,
		OutputCap: 6,
		OnOutput:  func(chunk []byte) { streamed.Write(chunk) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if !got.CapReached || len(got.Output) != 6 || streamed.Len() == 0 {
		t.Fatalf("cap result = %+v (%q), streamed=%q", got, got.Output, streamed.String())
	}
}

func TestHostExecEnvCapAndTimeout(t *testing.T) {
	h := newHarness(t)
	cmds := portableHostExecCmds(t)
	requireHostExecEnv(t, h, cmds.env)
	requireHostExecCap(t, h, cmds.cap)

	gotFail, err := h.host.Exec(t.Context(), "exit-check", ExecSpec{
		Argv:    cmds.fail,
		Dir:     h.cwd,
		Sandbox: config.SandboxOff,
	})
	if err != nil || gotFail.ExitCode != 7 {
		t.Fatalf("exit result = %+v, err = %v, want code 7", gotFail, err)
	}

	gotSlow, err := h.host.Exec(t.Context(), "timeout-check", ExecSpec{
		Argv:    cmds.slow,
		Dir:     h.cwd,
		Sandbox: config.SandboxOff,
		Timeout: 100 * time.Millisecond,
	})
	if err != nil || !gotSlow.TimedOut || gotSlow.ExitCode != execExitTimeout {
		t.Fatalf("timeout result = %+v, err = %v, want TimedOut with code %d", gotSlow, err, execExitTimeout)
	}
}
