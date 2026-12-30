package agent

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/runner"
)

const (
	execExitTimeout = 124
	execTermGrace   = 5 * time.Second
	execCancelGrace = 3 * time.Second
	execKillGrace   = time.Second
	execReadLimit   = 500 * time.Millisecond
	execSignalLimit = 500 * time.Millisecond
	execPoll        = 20 * time.Millisecond
)

const ExecLongestStop = execTermGrace + execKillGrace + 2*(execSignalLimit+execReadLimit)

var errExecTimedOut = errors.New("agent: execution deadline reached")

var errStopUnconfirmed = errors.New("agent: exec stop without confirmed exit")

type ExecSpec struct {
	Argv      []string
	Dir       string
	Env       map[string]*string
	Sandbox   config.SandboxMode
	Timeout   time.Duration
	OutputCap int64
	OnOutput  func([]byte)
}

type ExecResult struct {
	ExitCode   int
	Output     []byte
	CapReached bool
	TimedOut   bool
}

func (h *Host) Exec(ctx context.Context, id string, spec ExecSpec) (ExecResult, error) {
	run, err := h.execRunner()
	if err != nil {
		return ExecResult{}, fmt.Errorf("agent: exec runner: %w", err)
	}
	compiled, err := h.compileHostSandbox(spec.Sandbox, spec.Dir, nil)
	if err != nil {
		return ExecResult{}, fmt.Errorf("agent: exec start: %w", err)
	}
	process := runner.ProcessSpec{
		ID: id, Argv: spec.Argv, Dir: spec.Dir, Env: execEnvironment(h.cfg.ShellEnv.Resolve(ctx, os.Environ()), spec.Env), EnvResolved: true,
		Sandbox: compiled.Sandbox(),
	}
	if err := run.Start(ctx, process); err != nil {
		return ExecResult{}, fmt.Errorf("agent: exec start: %w", err)
	}
	return collectExec(ctx, run, id, spec)
}

func (h *Host) execRunner() (*runner.Local, error) {
	h.execStateMu.Lock()
	defer h.execStateMu.Unlock()
	if h.exec == nil {
		local, err := runner.NewLocalWithShellEnv(filepath.Join(h.Config().Home, "exec"), h.cfg.ShellEnv)
		if err != nil {
			return nil, err
		}
		h.exec = local
	}
	return h.exec, nil
}

func execSandboxMode(mode config.SandboxMode) runner.SandboxMode {
	switch mode {
	case config.SandboxOff:
		return runner.SandboxOff
	case config.SandboxReadOnly:
		return runner.SandboxReadOnly
	case config.SandboxWorkspaceWrite:
		return runner.SandboxWorkspaceWrite
	}
	return runner.SandboxWorkspaceWrite
}

func execEnvironment(base []string, overrides map[string]*string) []string {
	env := slices.Clone(base)
	for _, key := range slices.Sorted(maps.Keys(overrides)) {
		env = slices.DeleteFunc(env, func(entry string) bool {
			name, _, _ := strings.Cut(entry, "=")
			return name == key
		})
		if value := overrides[key]; value != nil {
			env = append(env, key+"="+*value)
		}
	}
	return env
}

type execCollector struct {
	run    runner.Runner
	id     string
	spec   ExecSpec
	offset int64
	result ExecResult
}

func collectExec(ctx context.Context, run runner.Runner, id string, spec ExecSpec) (ExecResult, error) {
	collector := execCollector{run: run, id: id, spec: spec}
	running := ctx
	if spec.Timeout > 0 {
		var cancel context.CancelFunc
		running, cancel = context.WithTimeoutCause(ctx, spec.Timeout, errExecTimedOut)
		defer cancel()
	}
	err := collector.poll(running)
	if err == nil {
		return collector.result, nil
	}
	cause := context.Cause(running)
	grace := execCancelGrace
	if errors.Is(cause, errExecTimedOut) {
		grace = execTermGrace
	}
	unconfirmed := collector.settle(context.WithoutCancel(ctx), grace)
	if unconfirmed != nil {
		err = errors.Join(err, fmt.Errorf("%w: %w", errStopUnconfirmed, unconfirmed))
	}
	if cause == nil || unconfirmed != nil {
		return collector.result, err
	}
	if grace == execTermGrace {
		collector.result.TimedOut = true
		collector.result.ExitCode = execExitTimeout
	}
	return collector.result, nil
}

func (c *execCollector) poll(ctx context.Context) error {
	ticker := time.NewTicker(execPoll)
	defer ticker.Stop()
	for {
		exited, err := c.read(ctx)
		if exited || err != nil {
			return err
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (c *execCollector) read(ctx context.Context) (bool, error) {
	out, err := c.run.Read(ctx, c.id, c.offset)
	if err != nil {
		return false, fmt.Errorf("agent: exec read: %w", err)
	}
	c.offset = out.Next
	c.result.keep(out.Data, c.spec.OutputCap, c.spec.OnOutput)
	if out.Exit == nil {
		return false, nil
	}
	c.result.ExitCode = out.Exit.Code
	return true, nil
}

func (c *execCollector) settle(ctx context.Context, termGrace time.Duration) error {
	if c.stop(ctx, runner.SignalTerm, termGrace) == nil {
		return nil
	}
	return c.stop(ctx, runner.SignalKill, execKillGrace)
}

func (c *execCollector) stop(ctx context.Context, signal runner.Signal, wait time.Duration) error {
	c.signal(ctx, signal)
	waiting, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	ticker := time.NewTicker(execPoll)
	defer ticker.Stop()
	for waiting.Err() == nil {
		if exited, _ := c.read(waiting); exited {
			return nil
		}
		<-ticker.C
	}
	last, cancelLast := context.WithTimeout(ctx, execReadLimit)
	defer cancelLast()
	exited, err := c.read(last)
	if exited {
		return nil
	}
	if err != nil {
		return err
	}
	return waiting.Err()
}

func (c *execCollector) signal(ctx context.Context, signal runner.Signal) {
	ctx, cancel := context.WithTimeout(ctx, execSignalLimit)
	defer cancel()
	_ = c.run.Signal(ctx, c.id, signal)
}

func (r *ExecResult) keep(data []byte, limit int64, sink func([]byte)) {
	if limit > 0 {
		room := max(limit-int64(len(r.Output)), 0)
		if int64(len(data)) > room {
			data = data[:room]
			r.CapReached = true
		}
	}
	if len(data) == 0 {
		return
	}
	r.Output = append(r.Output, data...)
	if sink != nil {
		sink(data)
	}
}
