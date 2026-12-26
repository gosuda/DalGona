package exec

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

type interruptMode int

const (
	modeExitDuringTerm interruptMode = iota
	modeExitAfterKill
	modeNoExitEndless
	modeReadFailure
)

type pagedInterruptRunner struct {
	runner.Runner
	mu      sync.Mutex
	mode    interruptMode
	stream  []byte
	readErr error
	termed  bool
	killed  bool
	offsets []int64
	signals []runner.Signal
}

func newPagedInterruptRunner(mode interruptMode, stream []byte) *pagedInterruptRunner {
	return &pagedInterruptRunner{mode: mode, stream: stream}
}

func (r *pagedInterruptRunner) Start(context.Context, runner.ProcessSpec) error { return nil }

func (r *pagedInterruptRunner) Signal(_ context.Context, _ string, sig runner.Signal) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.signals = append(r.signals, sig)
	if sig == runner.SignalTerm {
		r.termed = true
	}
	if sig == runner.SignalKill {
		r.killed = true
	}
	return nil
}

func (r *pagedInterruptRunner) Read(_ context.Context, _ string, offset int64) (runner.Output, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.offsets = append(r.offsets, offset)
	if !r.termed {
		return runner.Output{Alive: true, Next: offset, Path: "runs/paged/out"}, nil
	}
	if r.mode == modeNoExitEndless {
		r.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
		r.mu.Lock()
		chunk := bytes.Repeat([]byte("E"), runner.MaxProcessPageBytes)
		return runner.Output{
			Data:  chunk,
			Next:  offset + int64(len(chunk)),
			Alive: true,
			Path:  "runs/paged/out",
		}, nil
	}
	return r.readBufferedPage(offset)
}

func (r *pagedInterruptRunner) readBufferedPage(offset int64) (runner.Output, error) {
	if r.mode == modeExitAfterKill && !r.killed && offset >= int64(runner.MaxProcessPageBytes) {
		return runner.Output{Alive: true, Next: offset, Path: "runs/paged/out"}, nil
	}
	if r.mode == modeReadFailure && offset >= int64(2*runner.MaxProcessPageBytes) {
		return runner.Output{}, r.readErr
	}
	end := min(int(offset)+runner.MaxProcessPageBytes, len(r.stream))
	var data []byte
	if int(offset) < end {
		data = r.stream[offset:end]
	}
	out := runner.Output{
		Data:  data,
		Next:  int64(end),
		Alive: true,
		Path:  "runs/paged/out",
	}
	if end == len(r.stream) {
		if r.mode == modeExitDuringTerm || (r.mode == modeExitAfterKill && r.killed) {
			code := 143
			if r.killed {
				code = 137
			}
			out.Alive = false
			out.Exit = &runner.Exit{Code: code}
		}
	}
	return out, nil
}

func buildTwoPagesAndTail() ([]byte, string) {
	page1 := bytes.Repeat([]byte("A"), runner.MaxProcessPageBytes)
	page2 := bytes.Repeat([]byte("B"), runner.MaxProcessPageBytes)
	tail := "DISTINCTIVE-SHORT-TAIL\n"
	full := slices.Concat(page1, page2, []byte(tail))
	return full, tail
}

func TestExecInterruptedProcessAdvancesPagesDuringExitWaits(t *testing.T) {
	t.Parallel()
	t.Run("exit during SIGTERM grace", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			stream, tail := buildTwoPagesAndTail()
			fake := newPagedInterruptRunner(modeExitDuringTerm, stream)
			res, err := runTimedOutExec(t, fake)
			if err == nil || !strings.Contains(err.Error(), "timed out") {
				t.Fatalf("err = %v, want timeout cause", err)
			}
			assertExactPagedProjection(t, fake, res, int64(len(stream)), tail, 143)
		})
	})

	t.Run("exit after SIGKILL escalation", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			stream, tail := buildTwoPagesAndTail()
			fake := newPagedInterruptRunner(modeExitAfterKill, stream)
			res, err := runTimedOutExec(t, fake)
			if err == nil || !strings.Contains(err.Error(), "timed out") {
				t.Fatalf("err = %v, want timeout cause", err)
			}
			assertExactPagedProjection(t, fake, res, int64(len(stream)), tail, 137)
			requireTermThenKill(t, fake.signals)
		})
	})

	t.Run("no exit stops polling at deadline despite endless output", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			fake := newPagedInterruptRunner(modeNoExitEndless, nil)
			res, err := runTimedOutExec(t, fake)
			if !errors.Is(err, errNoExit) || !strings.Contains(err.Error(), "timed out") {
				t.Fatalf("err = %v, want timeout joined with errNoExit", err)
			}
			if res.ExitCode != nil || res.ObservedOutputBytes == 0 {
				t.Fatalf("result = %+v, want nil exit code and observed output > 0", res)
			}
			requireTermThenKill(t, fake.signals)
		})
	})

	t.Run("read failure surfaces cause and retains prior pages without duplicates", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			stream, _ := buildTwoPagesAndTail()
			fake := newPagedInterruptRunner(modeReadFailure, stream)
			ioBoom := errors.New("runner disk I/O error")
			fake.readErr = ioBoom
			res, err := runTimedOutExec(t, fake)
			if !errors.Is(err, ioBoom) || !strings.Contains(err.Error(), "timed out") {
				t.Fatalf("err = %v, want timeout and ioBoom", err)
			}
			wantBytes := int64(2 * runner.MaxProcessPageBytes)
			if res.ObservedOutputBytes != wantBytes {
				t.Fatalf("observed bytes = %d, want %d", res.ObservedOutputBytes, wantBytes)
			}
			if strings.Contains(string(res.Output), "A") {
				t.Fatal("tail retained first page instead of most recent second page")
			}
		})
	})
}

func runTimedOutExec(t *testing.T, fake *pagedInterruptRunner) (tool.Result, error) {
	t.Helper()
	env := tool.Env{Runner: fake, Cwd: t.TempDir(), Sandbox: runner.Sandbox{Mode: runner.SandboxOff}}
	toolExec := New()
	toolExec.grace = 80 * time.Millisecond
	toolExec.killWait = 80 * time.Millisecond
	call := tool.Call{ID: "paged", Args: jsontext.Value(`{"command":"true","timeout_ms":25}`)}
	return toolExec.Run(t.Context(), call, env)
}

func assertExactPagedProjection(t *testing.T, fake *pagedInterruptRunner, res tool.Result, wantTotal int64, tail string, wantCode int) {
	t.Helper()
	if res.ExitCode == nil || *res.ExitCode != wantCode {
		t.Fatalf("exit code = %v, want %d", res.ExitCode, wantCode)
	}
	if res.ObservedOutputBytes != wantTotal || !res.OutputTruncated {
		t.Fatalf("observed=%d truncated=%v, want %d and true", res.ObservedOutputBytes, res.OutputTruncated, wantTotal)
	}
	outText := string(res.Output)
	if strings.Count(outText, strings.TrimSpace(tail)) != 1 {
		t.Fatalf("tail count in %q != 1", outText)
	}
	var postTerm []int64
	for _, off := range fake.offsets {
		if off > 0 || len(postTerm) > 0 {
			postTerm = append(postTerm, off)
		}
	}
	for i := 1; i < len(postTerm); i++ {
		if postTerm[i] < postTerm[i-1] {
			t.Fatalf("offsets regressed: %v", fake.offsets)
		}
	}
}
