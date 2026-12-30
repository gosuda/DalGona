package rpcserver

import (
	"context"
	"log/slog"
	"testing"
	"testing/synctest"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/tool/exec"
)

func bubbleWindowIdle(t *testing.T, ctx context.Context, r *rig, thread *agent.Thread) *bubbleWindow {
	t.Helper()
	serverEnd, clientEnd := memPipe()
	w := &bubbleWindow{
		conn: rpc.NewConn(ctx, serverEnd, nil), requests: make(chan struct{}, 1),
		answers: make(chan any, 1), resolved: make(chan string, 4), thread: thread,
	}
	w.server = &server{
		host: r.host, log: slog.New(slog.DiscardHandler), conn: w.conn,
		watches: map[string]*watch{}, pending: map[string]context.CancelFunc{}, threads: map[string]string{}, refused: map[string]struct{}{},
	}
	w.watch = &watch{thread: thread}
	w.watch.tracker = w.server.newTracker(thread.ID())
	w.watch.tracker.sink = liveSink{s: w.server, thread: thread.ID()}
	w.server.watches[thread.ID()] = w.watch
	updates := thread.Subscribe()
	if !w.watch.setChannel(updates) {
		t.Fatal("setChannel failed")
	}
	w.client = rpc.Dial(ctx, clientEnd, windowHandler{t: t, w: w})
	t.Cleanup(func() { _ = w.conn.Close() })
	return w
}

func feedRequestedApproval(w *bubbleWindow, threadID string) {
	w.server.applyUpdate(w.watch, agent.Update{
		Kind: agent.UpdateEvent, Seq: 1, Thread: threadID,
		Event: event.ApprovalRequested{RequestID: "req-guard", CallID: "call-guard"},
	})
}

func feedResolvedApproval(w *bubbleWindow, threadID string) {
	w.server.applyUpdate(w.watch, agent.Update{
		Kind: agent.UpdateEvent, Seq: 2, Thread: threadID,
		Event: event.ApprovalResolved{RequestID: "req-guard", Decision: "decline", By: "user", Reason: "declined by user"},
	})
}

func askGuardPrompt(ctx context.Context, w *bubbleWindow, threadID string) {
	w.server.ask(ctx, w.watch, w.watch.channel(), agent.Update{
		Kind: agent.UpdateApproval, Thread: threadID,
		Approval: agent.ApprovalPrompt{RequestID: "req-guard", CallID: "call-guard", Tool: "exec", Summary: "echo hi"},
	})
}

func expectDeclinedResolution(t *testing.T, window *bubbleWindow) {
	t.Helper()
	select {
	case resolution := <-window.resolved:
		if resolution != "declined" {
			t.Fatalf("catch-up resolution = %q, want declined", resolution)
		}
	default:
		t.Fatal("catch-up sent no resolution notice")
	}
}

func expectNoOpenRequest(t *testing.T, window *bubbleWindow) {
	t.Helper()
	select {
	case <-window.requests:
		t.Fatal("approval resolved before the drain was re-sent as open")
	default:
	}
}

func expectNoSecondResolution(t *testing.T, window *bubbleWindow) {
	t.Helper()
	select {
	case extra := <-window.resolved:
		t.Fatalf("second resolution notice %q for one approval", extra)
	default:
	}
}

func expectOpenRequest(t *testing.T, window *bubbleWindow) {
	t.Helper()
	select {
	case <-window.requests:
	default:
		t.Fatal("open approval was not sent to the window")
	}
}

func TestAskAfterCatchUpResolvedDoesNotResendApproval(t *testing.T) {
	r := prepareDalgonaRig(t, exec.New())
	synctest.Test(t, func(t *testing.T) {
		r.t = t
		r.openHost()
		thread, err := r.host.Start(t.Context(), agent.ThreadSpec{Cwd: r.cwd})
		if err != nil {
			t.Fatal(err)
		}
		resolved := bubbleWindowIdle(t, t.Context(), r, thread)
		feedRequestedApproval(resolved, thread.ID())
		feedResolvedApproval(resolved, thread.ID())
		synctest.Wait()
		expectDeclinedResolution(t, resolved)
		askGuardPrompt(t.Context(), resolved, thread.ID())
		synctest.Wait()
		expectNoOpenRequest(t, resolved)
		expectNoSecondResolution(t, resolved)
		open := bubbleWindowIdle(t, t.Context(), r, thread)
		feedRequestedApproval(open, thread.ID())
		synctest.Wait()
		askGuardPrompt(t.Context(), open, thread.ID())
		synctest.Wait()
		expectOpenRequest(t, open)
		open.answers <- map[string]any{"decision": "decline"}
		open.server.tasks.Wait()
	})
}
