package exec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

const (
	interruptedPrefix = "before-stop"
	interruptedPath   = "runs/interrupted/out"
	interruptedTail   = "<last fragment>"
)

type interruptedPage struct {
	data      []byte
	afterKill time.Duration
	exit      *runner.Exit
}

type interruptedPager struct {
	runner.Runner
	t        *testing.T
	pages    []interruptedPage
	failure  error
	termAt   time.Time
	killAt   time.Time
	lastData time.Time
	next     int64
	reads    int
	extra    []byte
}

func (p *interruptedPager) Signal(_ context.Context, _ string, signal runner.Signal) error {
	switch {
	case signal == runner.SignalTerm && p.termAt.IsZero():
		p.termAt = time.Now()
	case signal == runner.SignalKill && !p.termAt.IsZero() && p.killAt.IsZero():
		p.killAt = time.Now()
	default:
		p.t.Fatalf("unexpected signal %d (TERM %v, KILL %v)", signal, p.termAt, p.killAt)
	}
	return nil
}

func (p *interruptedPager) ReadPage(ctx context.Context, _ string, offset, limit int64) (runner.Output, error) {
	p.reads++
	if p.reads > 600 || p.termAt.IsZero() {
		p.t.Fatalf("read %d at %d outside bounded termination", p.reads, offset)
	}
	if offset != p.next {
		p.t.Fatalf("requested offset %d, want %d after previously delivered bytes", offset, p.next)
	}
	select {
	case <-ctx.Done():
		return runner.Output{}, fmt.Errorf("page interrupted: %w", ctx.Err())
	case <-time.After(3 * time.Millisecond):
	}
	page, err := p.nextPage()
	if err != nil {
		return runner.Output{}, err
	}
	if int64(len(page.data)) > limit {
		p.t.Fatalf("page size %d exceeds requested limit %d", len(page.data), limit)
	}
	if len(page.data) != 0 {
		p.lastData = time.Now()
	}
	p.next += int64(len(page.data))
	return runner.Output{Data: page.data, Next: p.next, Path: interruptedPath, Exit: page.exit, Alive: page.exit == nil}, nil
}

func (p *interruptedPager) nextPage() (interruptedPage, error) {
	if len(p.pages) == 0 {
		if p.failure != nil {
			return interruptedPage{}, p.failure
		}
		b := byte('A' + len(p.extra)%26)
		p.extra = append(p.extra, b)
		return interruptedPage{data: []byte{b}}, nil
	}
	page := p.pages[0]
	if page.afterKill > 0 && (p.killAt.IsZero() || time.Since(p.killAt) < page.afterKill) {
		return interruptedPage{}, nil
	}
	p.pages = p.pages[1:]
	return page, nil
}

type interruptedCase struct {
	name     string
	pages    []interruptedPage
	failure  error
	canceled bool
	wantCode int
	wantKill bool
	lastByte byte
}

func TestInterruptedProcessPages(t *testing.T) {
	first := interruptedPage{data: bytes.Repeat([]byte{'a'}, 1<<20)}
	second := interruptedPage{data: bytes.Repeat([]byte{'b'}, 1<<20)}
	tail := []byte(interruptedTail)
	term := interruptedPage{data: tail, exit: &runner.Exit{Code: 143}}
	killed := []interruptedPage{
		first,
		{data: second.data, afterKill: time.Millisecond},
		{data: tail, afterKill: 30 * time.Millisecond, exit: &runner.Exit{Code: 137}},
	}
	live := []interruptedPage{first, second, {data: tail}}
	full := interruptedPage{data: bytes.Repeat([]byte{'c'}, 1<<20), exit: &runner.Exit{Code: 143}}
	for _, tc := range []interruptedCase{
		{name: "exit_during_TERM", pages: []interruptedPage{first, second, term}, wantCode: 143, lastByte: 'b'},
		{name: "delayed_exit_after_KILL", pages: killed, wantCode: 137, wantKill: true, lastByte: 'b'},
		{name: "canceled_short_wait", pages: killed, canceled: true, wantCode: 137, wantKill: true, lastByte: 'b'},
		{name: "live_until_deadline", pages: live, wantCode: -1, wantKill: true, lastByte: 'b'},
		{name: "read_failure_retains_output", pages: live, failure: errors.New("page unavailable"), wantCode: -1, wantKill: true, lastByte: 'b'},
		{name: "full_terminal_page_drains_tail", pages: []interruptedPage{first, second, full, term}, wantCode: 143, lastByte: 'c'},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, tc.run)
		})
	}
}

func (tc interruptedCase) run(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	cause := errors.New("original interruption")
	worker := &Tool{grace: 91 * time.Millisecond, killWait: 73 * time.Millisecond}
	if tc.canceled {
		canceled, cancel := context.WithCancelCause(ctx)
		cancel(cause)
		ctx = canceled
		worker = New()
	}
	start := int64(len(interruptedPrefix))
	state := waitState{tail: []byte(interruptedPrefix), total: start, offset: start, path: interruptedPath}
	p := &interruptedPager{t: t, pages: tc.pages, failure: tc.failure, next: start}
	result, err := worker.terminate(ctx, p, "interrupted", state, cause)
	if !errors.Is(err, cause) || result.OK {
		t.Errorf("interruption lost: OK=%v, error=%v", result.OK, err)
	}
	if tc.failure != nil && !errors.Is(err, tc.failure) {
		t.Errorf("missing read failure: %v", err)
	}
	if len(p.pages) != 0 || p.termAt.IsZero() || tc.wantKill != !p.killAt.IsZero() {
		t.Fatalf("undelivered pages=%d, TERM=%v, KILL=%v, error=%v", len(p.pages), p.termAt, p.killAt, err)
	}
	tc.checkStop(t, p, result.ExitCode, err)
	tc.checkOutput(t, p.extra, result)
}

func (tc interruptedCase) checkStop(t *testing.T, p *interruptedPager, code *int, err error) {
	t.Helper()
	if tc.wantCode < 0 {
		if code != nil {
			t.Errorf("reported exit %d without a terminal record", *code)
		}
	} else if code == nil || *code != tc.wantCode || errors.Is(err, errNoExit) {
		t.Errorf("missing exit %d or spurious no-exit error: %v", tc.wantCode, err)
	}
	if tc.canceled {
		if p.killAt.Sub(p.termAt) > 500*time.Millisecond || time.Since(p.killAt) > time.Second {
			t.Errorf("canceled termination took %s", time.Since(p.termAt))
		}
		return
	}
	tc.checkDeadlines(t, p, err)
}

func (tc interruptedCase) checkDeadlines(t *testing.T, p *interruptedPager, err error) {
	t.Helper()
	if tc.wantKill && p.killAt.Sub(p.termAt) != 91*time.Millisecond {
		t.Errorf("TERM grace lasted %s", p.killAt.Sub(p.termAt))
	}
	if tc.wantCode < 0 && tc.failure == nil {
		if !errors.Is(err, errNoExit) || time.Since(p.killAt) != 73*time.Millisecond {
			t.Errorf("live process stopped polling after %s with %v", time.Since(p.killAt), err)
		}
		if !p.lastData.After(p.killAt) {
			t.Error("no live output consumed after KILL")
		}
	}
}

func (tc interruptedCase) checkOutput(t *testing.T, extra []byte, result tool.Result) {
	t.Helper()
	suffix := append([]byte(interruptedTail), extra...)
	want := bytes.Repeat([]byte{tc.lastByte}, 64<<10)
	copy(want[len(want)-len(suffix):], suffix)
	total := int64(len(interruptedPrefix) + (len(tc.pages)-1)*(1<<20) + len(suffix))
	if result.ObservedOutputBytes != total || !result.OutputTruncated || result.Path != interruptedPath {
		t.Errorf("observed %d bytes, want %d; truncated=%v, path=%q", result.ObservedOutputBytes, total, result.OutputTruncated, result.Path)
	}
	tail, notice, found := bytes.Cut(result.Output, []byte("\n"))
	if !bytes.Equal(tail, want) || !found || !bytes.Contains(notice, fmt.Appendf(nil, " %d bytes total", total)) {
		t.Errorf("projected %d tail bytes without the expected final bytes or total %d", len(tail), total)
	}
}

type interruptedErrorPager struct {
	*interruptedPager
	wantKill bool
}

func (p *interruptedErrorPager) ReadPage(ctx context.Context, id string, offset, limit int64) (runner.Output, error) {
	if len(p.pages) == 0 || offset != p.next {
		p.t.Fatalf("read at %d, next offset %d, remaining pages %d", offset, p.next, len(p.pages))
	}
	if p.reads == 1 {
		p.reads++
		return runner.Output{}, p.deadlineError(ctx)
	}
	if p.reads == 2 && !p.wantKill {
		p.reads++
		return runner.Output{}, p.failure
	}
	if p.reads == 2 && p.killAt.IsZero() {
		p.t.Fatal("read after TERM grace expired but before KILL")
	}
	return p.interruptedPager.ReadPage(ctx, id, offset, limit)
}

func (p *interruptedErrorPager) deadlineError(ctx context.Context) error {
	want := time.Now().Add(time.Second)
	if p.wantKill {
		want = p.termAt.Add(91 * time.Millisecond)
	}
	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		p.t.Fatal("page read did not reach its deadline")
	}
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		p.t.Fatalf("page read ended with %v, want deadline exceeded", ctx.Err())
	}
	if !time.Now().Equal(want) {
		p.t.Fatalf("page deadline at %v, want %v", time.Now(), want)
	}
	if p.wantKill && p.failure != nil {
		return errors.Join(ctx.Err(), p.failure)
	}
	return fmt.Errorf("page interrupted: %w", ctx.Err())
}

func TestInterruptedProcessPagesTerminalErrors(t *testing.T) {
	failure := errors.New("output storage unavailable")
	for _, tc := range []interruptedCase{
		{name: "IO_after_operation_timeout", failure: failure, wantCode: 143},
		{name: "IO_joined_with_TERM_deadline", failure: failure, wantKill: true, wantCode: 137},
		{name: "wrapped_TERM_deadline_only", wantKill: true, wantCode: 137},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, tc.runTerminalErrors)
		})
	}
}

func (tc interruptedCase) runTerminalErrors(t *testing.T) {
	t.Helper()
	worker := &Tool{grace: 3 * time.Second, killWait: 73 * time.Millisecond}
	if tc.wantKill {
		worker.grace = 91 * time.Millisecond
	}
	start := int64(len(interruptedPrefix))
	state := waitState{tail: []byte(interruptedPrefix), total: start, offset: start, path: interruptedPath}
	pages := []interruptedPage{
		{data: []byte("<live>")},
		{data: []byte(interruptedTail), exit: &runner.Exit{Code: tc.wantCode}},
	}
	p := &interruptedPager{t: t, pages: pages, next: start, failure: tc.failure}
	run := &interruptedErrorPager{interruptedPager: p, wantKill: tc.wantKill}
	cause := errors.New("original interruption")
	result, err := worker.terminate(t.Context(), run, "interrupted", state, cause)
	if tc.wantKill != !p.killAt.IsZero() {
		t.Errorf("TERM=%v, KILL=%v, want KILL=%v", p.termAt, p.killAt, tc.wantKill)
	}
	tc.checkStop(t, p, result.ExitCode, err)
	tc.checkTerminalResult(t, result, err, cause)
}

func (tc interruptedCase) checkTerminalResult(t *testing.T, result tool.Result, err, cause error) {
	t.Helper()
	if result.OK || !errors.Is(err, cause) {
		t.Errorf("interruption lost: OK=%v, error=%v", result.OK, err)
	}
	if tc.failure != nil && !errors.Is(err, tc.failure) {
		t.Errorf("missing independent I/O error: %v", err)
	}
	if tc.failure == nil && errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("successful escalation reported a TERM deadline: %v", err)
	}
	const want = interruptedPrefix + "<live>" + interruptedTail
	if string(result.Output) != want || result.ObservedOutputBytes != int64(len(want)) {
		t.Errorf("output %q (%d bytes), want %q once", result.Output, result.ObservedOutputBytes, want)
	}
}
