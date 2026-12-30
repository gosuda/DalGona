package figure

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type worker struct {
	cmd         *exec.Cmd
	stdin       io.WriteCloser
	stdout      io.ReadCloser
	pid         int
	stopMonitor chan struct{}
	monitorDone chan struct{}
	dead        atomic.Bool
	teardown    sync.Once
	counted     bool
}

func (s *Service) spawnWorker(deadline time.Time) (*worker, error) {
	timeout := workerStartTimeout
	if !deadline.IsZero() {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, context.DeadlineExceeded
		}
		if remaining < timeout {
			timeout = remaining
		}
	}
	parent := s.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	cmd := exec.CommandContext(context.Background(), s.executable, s.args...)
	configureWorkerCmd(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	w := &worker{
		cmd: cmd, stdin: stdin, stdout: stdout, pid: cmd.Process.Pid,
		stopMonitor: make(chan struct{}), monitorDone: make(chan struct{}), counted: true,
	}
	s.mu.Lock()
	s.alive++
	s.mu.Unlock()
	go s.monitorWorker(w)
	if err := s.handshakeWorker(ctx, w); err != nil {
		s.teardownWorker(w)
		return nil, err
	}
	return w, nil
}

func (s *Service) handshakeWorker(ctx context.Context, w *worker) error {
	done := make(chan error, 1)
	go func() {
		done <- writeInitFrame(w.stdin, s.cfg.MathFont, s.cfg.TextFaces)
	}()
	select {
	case err := <-done:
		if err != nil {
			return err
		}
	case <-ctx.Done():
		killWorkerProcess(w.cmd)
		_ = w.stdin.Close()
		return ctx.Err()
	}
	return s.awaitReady(ctx, w)
}

func (s *Service) awaitReady(ctx context.Context, w *worker) error {
	type outcome struct{ err error }
	done := make(chan outcome, 1)
	go func() {
		_, _, err := readFrame(w.stdout, maxJobFrame)
		done <- outcome{err: err}
	}()
	select {
	case out := <-done:
		return out.err
	case <-ctx.Done():
		killWorkerProcess(w.cmd)
		_ = w.stdout.Close()
		return ctx.Err()
	}
}

func (s *Service) monitorWorker(w *worker) {
	defer close(w.monitorDone)
	ticker := time.NewTicker(memorySamplePeriod)
	defer ticker.Stop()
	for {
		select {
		case <-w.stopMonitor:
			return
		case <-ticker.C:
			if !processAlive(w.pid) {
				w.dead.Store(true)
				return
			}
			if rss, err := processRSSBytes(w.pid); err == nil && rss > s.memoryLimit {
				killWorkerProcess(w.cmd)
				return
			}
		}
	}
}

func processRSSBytes(pid int) (int64, error) {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		return 0, err
	}
	for line := range strings.Lines(string(data)) {
		if value, ok := strings.CutPrefix(line, "VmRSS:"); ok {
			fields := strings.Fields(value)
			if len(fields) == 0 {
				return 0, errors.New("missing VmRSS value")
			}
			kb, err := strconv.ParseInt(fields[0], 10, 64)
			if err != nil {
				return 0, err
			}
			return kb * 1024, nil
		}
	}
	return 0, errors.New("missing VmRSS")
}

func (s *Service) teardownWorker(w *worker) {
	w.teardown.Do(func() {
		w.dead.Store(true)
		close(w.stopMonitor)
		_ = w.stdin.Close()
		killWorkerProcess(w.cmd)
		_ = w.cmd.Wait()
		_ = w.stdout.Close()
		<-w.monitorDone
		if w.counted {
			s.mu.Lock()
			s.alive--
			s.mu.Unlock()
		}
	})
}

func (w *worker) isDead() bool {
	return w.dead.Load() || !processAlive(w.pid)
}

func (s *Service) killIdleWorkers() {
	for {
		select {
		case w := <-s.idle:
			s.teardownWorker(w)
		default:
			return
		}
	}
}

func (s *Service) replaceWorker() {
	if s.isClosed() {
		return
	}
	w, err := s.spawnWorker(time.Time{})
	if err != nil {
		return
	}
	if s.isClosed() {
		s.teardownWorker(w)
		return
	}
	select {
	case s.idle <- w:
	case <-s.done:
		s.teardownWorker(w)
	default:
		s.teardownWorker(w)
	}
}

func (s *Service) launchReplaceWorker() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.spawnWG.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.spawnWG.Done()
		s.replaceWorker()
	}()
}

func (s *Service) releaseWorker(w *worker, reusable bool) {
	if reusable && !w.isDead() && !s.isClosed() {
		select {
		case s.idle <- w:
			return
		default:
		}
	}
	s.teardownWorker(w)
	s.launchReplaceWorker()
}

var (
	errAcquireTimeout = errors.New("figure job timed out waiting for a worker")
	errAcquireClosed  = errors.New("figure service closed waiting for a worker")
)

func (s *Service) acquireWorker(ctx context.Context, deadline time.Time) (*worker, error) {
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	for attempt := 0; attempt < 4; attempt++ {
		w, err := s.acquireOnce(ctx, timer)
		if err != nil {
			return nil, err
		}
		if !w.isDead() {
			s.mu.Lock()
			s.waiting--
			s.running++
			s.mu.Unlock()
			return w, nil
		}
		s.teardownWorker(w)
		s.launchReplaceWorker()
	}
	s.leaveWaiting()
	return nil, errAcquireTimeout
}

func (s *Service) acquireOnce(ctx context.Context, timer *time.Timer) (*worker, error) {
	select {
	case w := <-s.idle:
		return w, nil
	case <-ctx.Done():
		s.leaveWaiting()
		return nil, ctx.Err()
	case <-s.done:
		s.leaveWaiting()
		return nil, errAcquireClosed
	case <-timer.C:
		s.leaveWaiting()
		return nil, errAcquireTimeout
	}
}

func (s *Service) leaveWaiting() {
	s.mu.Lock()
	s.waiting--
	s.mu.Unlock()
}

func (s *Service) admit() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	if s.waiting+s.running >= s.workers+s.waitingCap {
		return false
	}
	s.waiting++
	s.inflight.Add(1)
	return true
}

func (s *Service) finishRunning() {
	s.mu.Lock()
	s.running--
	s.mu.Unlock()
}

type jobOutcome struct {
	header   resultHeader
	png      []byte
	reusable bool
	reason   Reason
	detail   string
}

func (s *Service) runJob(ctx context.Context, deadline time.Time, w *worker, ref Ref, source []byte) jobOutcome {
	jobCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	stopKill := context.AfterFunc(jobCtx, func() {
		killWorkerProcess(w.cmd)
		_ = w.stdout.Close()
	})
	defer stopKill()
	if err := writeJobFrame(w.stdin, ref, source); err != nil {
		return jobOutcome{reason: ReasonCrash, detail: err.Error()}
	}
	header, png, err := readResultFrame(w.stdout)
	if err != nil {
		detail := err.Error()
		if errors.Is(jobCtx.Err(), context.DeadlineExceeded) {
			detail = context.DeadlineExceeded.Error()
		}
		return jobOutcome{reason: crashReasonFor(jobCtx), detail: detail}
	}
	return outcomeFromHeader(header, png)
}

func crashReasonFor(ctx context.Context) Reason {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return ReasonTimeout
	}
	return ReasonCrash
}

func outcomeFromHeader(header resultHeader, png []byte) jobOutcome {
	out := jobOutcome{header: header, png: png, reusable: true, detail: header.Message}
	switch header.Status {
	case statusOK:
	case statusLimit:
		out.reason = ReasonLimits
	case statusUnsupported:
		out.reason = ReasonUnsupported
	default:
		out.reason = ReasonCrash
	}
	return out
}

func (s *Service) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		close(s.done)
		s.cancelCtx()
		s.killIdleWorkers()
		s.inflight.Wait()
		s.spawnWG.Wait()
		s.killIdleWorkers()
	})
	return nil
}

func pngDims(pngBytes []byte) (int, int, error) {
	cfg, err := decodePNGConfig(bytes.NewReader(pngBytes))
	if err != nil {
		return 0, 0, err
	}
	return cfg.Width, cfg.Height, nil
}
