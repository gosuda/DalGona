package exec

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

type deadlineReadRunner struct {
	runner.Runner
	mu       sync.Mutex
	signaled bool
	ioErr    error
}

func (f *deadlineReadRunner) Start(context.Context, runner.ProcessSpec) error {
	return nil
}

func (f *deadlineReadRunner) Signal(context.Context, string, runner.Signal) error {
	f.mu.Lock()
	f.signaled = true
	f.mu.Unlock()
	return nil
}

func (f *deadlineReadRunner) Read(ctx context.Context, _ string, _ int64) (runner.Output, error) {
	f.mu.Lock()
	signaled := f.signaled
	f.mu.Unlock()
	if signaled {
		return runner.Output{
			Data: []byte("early"),
			Next: int64(len("early")),
			Exit: &runner.Exit{Code: 143},
			Path: "runs/timeout-race/out",
		}, nil
	}
	<-ctx.Done()
	if f.ioErr != nil {
		return runner.Output{}, errors.Join(ctx.Err(), f.ioErr)
	}
	return runner.Output{}, fmt.Errorf("runner: read: %w", ctx.Err())
}

func TestExecTimeoutReadDeadline(t *testing.T) {
	fake := &deadlineReadRunner{}
	env := tool.Env{
		Runner:  fake,
		Cwd:     t.TempDir(),
		Sandbox: runner.Sandbox{Mode: runner.SandboxOff},
	}
	toolExec := New()
	toolExec.grace = 300 * time.Millisecond
	result, runErr := toolExec.Run(t.Context(), tool.Call{
		ID:   "timeout-race",
		Args: jsontext.Value(`{"command":"true","timeout_ms":200}`),
	}, env)
	if runErr == nil {
		t.Fatal("timeout race run returned no error")
	}
	if !strings.Contains(runErr.Error(), "timed out") {
		t.Fatalf("error = %v", runErr)
	}
	if result.OK {
		t.Fatal("timed out call reported success")
	}
	if result.ExitCode == nil {
		t.Fatal("timed out call settled without an exit record")
	}
	if !strings.Contains(string(result.Output), "early") {
		t.Fatalf("output before the timeout is missing: %q", result.Output)
	}
}

func TestExecInitialReadJoinedDeadlineKeepsIOErrorAndTerminalOutput(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		boom := errors.New("output read failed")
		env := tool.Env{
			Runner:  &deadlineReadRunner{ioErr: boom},
			Cwd:     t.TempDir(),
			Sandbox: runner.Sandbox{Mode: runner.SandboxOff},
		}
		result, err := New().Run(t.Context(), tool.Call{
			ID:   "timeout-race",
			Args: jsontext.Value(`{"command":"true","timeout_ms":100}`),
		}, env)
		if !errors.Is(err, boom) {
			t.Errorf("error = %v, want the joined I/O failure", err)
		}
		if result.ExitCode == nil || *result.ExitCode != 143 {
			t.Errorf("exit code = %v, want 143", result.ExitCode)
		}
		if string(result.Output) != "early" || result.ObservedOutputBytes != int64(len("early")) {
			t.Errorf("output = %q (%d bytes observed), want early exactly once", result.Output, result.ObservedOutputBytes)
		}
	})
}

type ioErrorAfterDeadlineRunner struct {
	runner.Runner
	mu       sync.Mutex
	signaled bool
	failure  error
}

func (f *ioErrorAfterDeadlineRunner) Start(context.Context, runner.ProcessSpec) error {
	return nil
}

func (f *ioErrorAfterDeadlineRunner) Signal(context.Context, string, runner.Signal) error {
	f.mu.Lock()
	f.signaled = true
	f.mu.Unlock()
	return nil
}

func (f *ioErrorAfterDeadlineRunner) Read(ctx context.Context, _ string, _ int64) (runner.Output, error) {
	f.mu.Lock()
	signaled := f.signaled
	f.mu.Unlock()
	if signaled {
		return runner.Output{
			Data: []byte("early"),
			Next: int64(len("early")),
			Exit: &runner.Exit{Code: 143},
			Path: "runs/io-error/out",
		}, nil
	}
	<-ctx.Done()
	return runner.Output{}, f.failure
}

func TestExecToolTimeoutKeepsRealIOError(t *testing.T) {
	boom := errors.New("exec test disk boom")
	fake := &ioErrorAfterDeadlineRunner{failure: boom}
	env := tool.Env{
		Runner:  fake,
		Cwd:     t.TempDir(),
		Sandbox: runner.Sandbox{Mode: runner.SandboxOff},
	}
	toolExec := New()
	toolExec.grace = 300 * time.Millisecond
	result, runErr := toolExec.Run(t.Context(), tool.Call{
		ID:   "io-error",
		Args: jsontext.Value(`{"command":"true","timeout_ms":100}`),
	}, env)
	if runErr == nil {
		t.Fatal("failed run returned no error")
	}
	if strings.Contains(runErr.Error(), "timed out") {
		t.Fatalf("I/O error reports timeout: %v", runErr)
	}
	if !errors.Is(runErr, boom) {
		t.Fatalf("error = %v, want the I/O failure", runErr)
	}
	if result.OK {
		t.Fatal("failed call reported success")
	}
}
