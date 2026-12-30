package runner

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"testing/synctest"
	"time"
)

func pauseAfterHandshake(t *testing.T, writer rpcWriter, msg rpcMessage, ready <-chan struct{}) {
	t.Helper()
	info, err := encodeInitialize()
	if err != nil {
		t.Error(err)
		return
	}
	if err := writeRPCResult(writer, msg.id, info); err != nil {
		t.Error(err)
		return
	}
	select {
	case <-ready:
	case <-t.Context().Done():
	}
}

func pausedSignalPeer(t *testing.T, ready <-chan struct{}) (*Remote, <-chan string) {
	t.Helper()
	client, server := net.Pipe()
	calls := make(chan string, 3)
	go serveFakeTerminal(server, func(writer rpcWriter, msg rpcMessage) {
		if msg.method == "initialize" {
			pauseAfterHandshake(t, writer, msg, ready)
			return
		}
		id, err := requireProcessID(msg.params)
		if err != nil {
			t.Error(err)
			return
		}
		calls <- id
		if err := writeRPCResult(writer, msg.id, emptyObject()); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(func() {
		if err := server.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	r, err := NewRemote(ctx, "paused", client)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	})
	return r, calls
}

func sendRemoteSignal(ctx context.Context, r *Remote, id string) <-chan error {
	result := make(chan error, 1)
	go func() { result <- r.Signal(ctx, id, SignalTerm) }()
	synctest.Wait()
	return result
}

func TestRemoteStopsWritingToAnUnresponsivePeer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, _ := pausedSignalPeer(t, make(chan struct{}))
		ctx, cancel := context.WithCancel(t.Context())
		done := sendRemoteSignal(ctx, r, "active")
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) || !errors.Is(err, errRemoteClosed) {
				t.Fatalf("interrupted write = %v, want cancellation and closed stream", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("interrupted write still owns the stream")
		}
		if err := r.Signal(t.Context(), "next", SignalTerm); !errors.Is(err, errRemoteClosed) {
			t.Fatalf("reused an unfinished frame: %v", err)
		}
	})
}

func TestRemoteWriteRetainsCancellationOnStreamLoss(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, _ := pausedSignalPeer(t, make(chan struct{}))
		ctx, cancel := context.WithCancel(t.Context())
		done := sendRemoteSignal(ctx, r, "interrupted")
		cancel()
		synctest.Wait()
		if err := r.Close(); err != nil {
			t.Fatal(err)
		}
		if err := <-done; !errors.Is(err, context.Canceled) || !errors.Is(err, errRemoteClosed) {
			t.Fatalf("concurrent interruption and stream close = %v, want both causes", err)
		}
	})
}

func TestRemoteDropsCanceledWaiterAndKeepsWriter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ready := make(chan struct{})
		r, calls := pausedSignalPeer(t, ready)
		first := sendRemoteSignal(t.Context(), r, "first")
		ctx, cancel := context.WithCancel(t.Context())
		queued := sendRemoteSignal(ctx, r, "withdrawn")
		cancel()
		synctest.Wait()
		select {
		case err := <-queued:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("queued request = %v, want cancellation", err)
			}
		default:
			t.Fatal("canceled request still waits for the writer")
		}
		close(ready)
		if err := <-first; err != nil {
			t.Fatal(err)
		}
		if err := r.Signal(t.Context(), "next", SignalTerm); err != nil {
			t.Fatal(err)
		}
		if a, b := <-calls, <-calls; a != "first" || b != "next" {
			t.Fatalf("peer received %q then %q, want first then next", a, b)
		}
	})
}

func TestRemoteDisarmsShutdownAfterFrameDrains(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ready := make(chan struct{})
		r, calls := pausedSignalPeer(t, ready)
		ctx, cancel := context.WithCancel(t.Context())
		active := sendRemoteSignal(ctx, r, "draining")
		cancel()
		synctest.Wait()
		close(ready)
		if err := <-active; err != nil && !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		<-time.After(2 * time.Second)
		if err := r.Signal(t.Context(), "later", SignalTerm); err != nil {
			t.Fatalf("completed frame left a shutdown armed: %v", err)
		}
		if a, b := <-calls, <-calls; a != "draining" || b != "later" {
			t.Fatalf("peer received %q then %q, want draining then later", a, b)
		}
	})
}

type finalReplyConn struct {
	net.Conn
	eof        chan struct{}
	resumeEOF  chan struct{}
	readerDone <-chan struct{}
}

func (c *finalReplyConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if errors.Is(err, io.EOF) {
		close(c.eof)
		select {
		case <-c.resumeEOF:
		case <-time.After(time.Second):
			return n, context.DeadlineExceeded
		}
	}
	return n, err
}

func (c *finalReplyConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if err == nil && c.readerDone != nil {
		select {
		case <-c.readerDone:
		case <-time.After(2 * time.Second):
			return n, context.DeadlineExceeded
		}
	}
	return n, err
}

type finalReadReply func(rpcWriter, rpcMessage) error

func replyWithLastOutput(writer rpcWriter, msg rpcMessage) error {
	result, err := encodeOutput(Output{Data: []byte("last"), Next: 11, Alive: true})
	if err != nil {
		return err
	}
	return writeRPCResult(writer, msg.id, result)
}

func replyWithMissingProcess(writer rpcWriter, msg rpcMessage) error {
	return writeRPCError(writer, msg.id, rpcProcessMissing, "unknown job")
}

func recordFinalSignal(t *testing.T, signals map[string]int, msg rpcMessage) {
	t.Helper()
	id, err := requireProcessID(msg.params)
	if err != nil {
		t.Error(err)
		return
	}
	signals[id]++
}

func (reply finalReadReply) replyFinalReadAndClose(t *testing.T, server net.Conn, signals map[string]int, writer rpcWriter, msg rpcMessage) error {
	t.Helper()
	if signals["unanswered"] != 1 || signals["canceled"] != 1 {
		t.Errorf("signals before final read = %v, want one per job", signals)
	}
	err := reply(writer, msg)
	if closeErr := server.Close(); closeErr != nil {
		t.Error(closeErr)
	}
	return err
}

func serveFinalReply(t *testing.T, server net.Conn, reply finalReadReply) {
	t.Helper()
	info, initErr := encodeInitialize()
	if initErr != nil {
		t.Fatal(initErr)
	}
	signals := make(map[string]int)
	go serveFakeTerminal(server, func(writer rpcWriter, msg rpcMessage) {
		var replyErr error
		switch msg.method {
		case "initialize":
			replyErr = writeRPCResult(writer, msg.id, info)
		case "process/signal":
			recordFinalSignal(t, signals, msg)
		case "process/read":
			replyErr = reply.replyFinalReadAndClose(t, server, signals, writer, msg)
		default:
			t.Errorf("unexpected RPC %q", msg.method)
		}
		if replyErr != nil {
			t.Error(replyErr)
		}
	})
}

func settledReply[T any](t *testing.T, ch <-chan T, operation string) T {
	t.Helper()
	synctest.Wait()
	select {
	case value := <-ch:
		return value
	default:
		t.Fatalf("%s still blocked", operation)
		var zero T
		return zero
	}
}

type finalReplyBarrier struct {
	resumeEOF    chan struct{}
	signal       <-chan error
	cancelSignal context.CancelFunc
	cancelRead   context.CancelFunc
}

type finalReplyOrder func(*testing.T, finalReplyBarrier)

func cancelSignalAtEOF(t *testing.T, barrier finalReplyBarrier) {
	t.Helper()
	barrier.cancelSignal()
	if err := settledReply(t, barrier.signal, "canceled signal during EOF"); !errors.Is(err, context.Canceled) {
		t.Fatalf("withdrawn signal = %v, want cancellation", err)
	}
	close(barrier.resumeEOF)
}

func cancelReadAtEOF(t *testing.T, barrier finalReplyBarrier) {
	t.Helper()
	barrier.cancelRead()
	synctest.Wait()
	close(barrier.resumeEOF)
	if err := settledReply(t, barrier.signal, "second unanswered signal"); !errors.Is(err, errRemoteClosed) {
		t.Fatalf("second unanswered signal = %v, want closed stream", err)
	}
}

func readFinalReply(t *testing.T, reply finalReadReply, atEOF finalReplyOrder) (Output, error) {
	t.Helper()
	client, server := net.Pipe()
	defer func() {
		if err := server.Close(); err != nil {
			t.Error(err)
		}
	}()
	conn := &finalReplyConn{Conn: client, eof: make(chan struct{}), resumeEOF: make(chan struct{})}
	serveFinalReply(t, server, reply)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	r, initErr := NewRemote(ctx, "final-reply", conn)
	if initErr != nil {
		t.Fatal(initErr)
	}
	unanswered := sendRemoteSignal(ctx, r, "unanswered")
	withdraw, cancelSignal := context.WithCancel(ctx)
	defer cancelSignal()
	signal := sendRemoteSignal(withdraw, r, "canceled")
	readCtx, cancelRead := context.WithCancel(ctx)
	defer cancelRead()

	conn.readerDone = r.readerDone
	var out Output
	finished := make(chan error, 1)
	go func() {
		page, err := r.ReadPage(readCtx, "job", 7, 16)
		out = page
		finished <- err
	}()
	settledReply(t, conn.eof, "peer EOF after reply")
	atEOF(t, finalReplyBarrier{
		resumeEOF:    conn.resumeEOF,
		signal:       signal,
		cancelSignal: cancelSignal,
		cancelRead:   cancelRead,
	})
	settledReply(t, r.readerDone, "remote reader after EOF")
	if err := settledReply(t, unanswered, "unanswered signal"); !errors.Is(err, errRemoteClosed) {
		t.Fatalf("unanswered signal = %v, want closed stream", err)
	}
	readErr := settledReply(t, finished, "answered read")
	r.mu.Lock()
	pending := len(r.pending)
	r.mu.Unlock()
	if pending != 0 {
		t.Fatalf("%d calls still pending after EOF", pending)
	}
	return out, readErr
}

func requireDeliveredOutput(t *testing.T, i int, atEOF finalReplyOrder) {
	t.Helper()
	out, err := readFinalReply(t, replyWithLastOutput, atEOF)
	if err != nil || string(out.Data) != "last" || out.Next != 11 || !out.Alive {
		t.Fatalf("iteration %d: delivered read = %+v, %v; want last, next 11, alive", i, out, err)
	}
}

func requireDeliveredProcessError(t *testing.T, i int, atEOF finalReplyOrder) {
	t.Helper()
	_, err := readFinalReply(t, replyWithMissingProcess, atEOF)
	_, missing := errors.AsType[processMissingError](err)
	if !missing || !errors.Is(err, ErrProcessNotFound) || errors.Is(err, errRemoteClosed) || errors.Is(err, context.Canceled) {
		t.Fatalf("iteration %d: delivered read error = %T %v, want process not found without stream loss or cancellation", i, err, err)
	}
}

func TestRemoteDeliveredOutputSurvivesEOF(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for i := range 32 {
			requireDeliveredOutput(t, i, cancelSignalAtEOF)
		}
	})
}

func TestRemoteDeliveredProcessErrorSurvivesEOF(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for i := range 32 {
			requireDeliveredProcessError(t, i, cancelSignalAtEOF)
		}
	})
}

func TestRemoteDeliveredReplyWinsOverReadPageCancellationAtEOF(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for i := range 32 {
			requireDeliveredOutput(t, i, cancelReadAtEOF)
			requireDeliveredProcessError(t, i, cancelReadAtEOF)
		}
	})
}
