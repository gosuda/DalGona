package agent

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	asktool "github.com/gosuda/dalgona/internal/dal/tool/ask"
)

func requireNoPendingReplay(t *testing.T, thread *Thread, updates <-chan Update) {
	t.Helper()
	if _, err := thread.Status(); err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case update := <-updates:
			if update.Kind == UpdateQuestion || update.Kind == UpdateApproval {
				t.Fatalf("late subscriber got a %v update for a closed request", update.Kind)
			}
		default:
			return
		}
	}
}

func runningTurnID(t *testing.T, h *harness, thread *Thread) string {
	t.Helper()
	for _, item := range h.events(thread.ID()) {
		if started, ok := item.Event.(event.TurnStarted); ok && started.TurnID != "" {
			return started.TurnID
		}
	}
	t.Fatal("no running turn")
	return ""
}

func nextApprovalResolvedEvent(t *testing.T, updates <-chan Update) event.ApprovalResolved {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case update, ok := <-updates:
			if !ok {
				t.Fatal("subscriber closed before the resolution")
			}
			if resolved, ok := update.Event.(event.ApprovalResolved); ok {
				return resolved
			}
		case <-deadline:
			t.Fatal("no approval.resolved event")
		}
	}
}

func TestLateSubscriberReplaysOpenApproval(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalAsk))
	h.model.push(calls(call{id: "x", name: "exec", args: `{"command":"go version"}`}), text("done"))
	thread := h.start()
	first := thread.Subscribe()
	h.submit(thread, "run it")
	prompt := nextApprovalPrompt(t, first)
	second := thread.Subscribe()
	replayed := nextApprovalPrompt(t, second)
	if replayed.RequestID != prompt.RequestID || replayed.CallID != prompt.CallID || replayed.Tool != prompt.Tool {
		t.Fatalf("replayed = %+v, want the open approval %+v", replayed, prompt)
	}
	if err := thread.Answer(replayed.RequestID, ReplyAccept); err != nil {
		t.Fatalf("Answer by the late window: %v", err)
	}
	h.waitIdle(thread)
	events := h.events(thread.ID())
	if resolved := resolutions(events)["x"]; resolved.Decision != "accept" || !started(events, "x") {
		t.Fatalf("resolved = %+v, want the call accepted by the late window", resolved)
	}
}

func TestLateSubscriberGetsNothingAfterApprovalAnswered(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalAsk))
	h.model.push(calls(call{id: "x", name: "exec", args: `{"command":"go version"}`}), text("done"))
	thread := h.start()
	first := thread.Subscribe()
	h.submit(thread, "run it")
	prompt := nextApprovalPrompt(t, first)
	if err := thread.Answer(prompt.RequestID, ReplyDecline); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	h.waitIdle(thread)
	late := thread.Subscribe()
	requireNoPendingReplay(t, thread, late)
}

func TestLateSubscriberApprovalInterruptClosesLateWindow(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalAsk))
	h.model.push(calls(call{id: "x", name: "exec", args: `{"command":"go version"}`}), text("done"))
	thread := h.start()
	first := thread.Subscribe()
	h.submit(thread, "run it")
	prompt := nextApprovalPrompt(t, first)
	second := thread.Subscribe()
	replayed := nextApprovalPrompt(t, second)
	if replayed.RequestID != prompt.RequestID {
		t.Fatalf("replayed request %q, want %q", replayed.RequestID, prompt.RequestID)
	}
	turnID := runningTurnID(t, h, thread)
	if err := thread.InterruptTurn(t.Context(), turnID); err != nil {
		t.Fatalf("InterruptTurn: %v", err)
	}
	resolved := nextApprovalResolvedEvent(t, second)
	if resolved.RequestID != prompt.RequestID || resolved.Decision != "cancel" {
		t.Fatalf("resolved = %+v, want the open approval cancelled", resolved)
	}
	h.waitIdle(thread)
	late := thread.Subscribe()
	requireNoPendingReplay(t, thread, late)
}

func TestLateSubscriberQuestionKeepsOriginalDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		thread := newHarness(t).start()
		first := thread.Subscribe()
		results := askAsync(t.Context(), thread, testQuestions())
		prompt := nextQuestionUpdate(t, first, false)
		time.Sleep(time.Minute)
		synctest.Wait()
		second := thread.Subscribe()
		replayed := nextQuestionUpdate(t, second, false)
		if replayed.RequestID != prompt.RequestID {
			t.Fatalf("replayed request %q, want %q", replayed.RequestID, prompt.RequestID)
		}
		if !replayed.ExpiresAt.Equal(prompt.ExpiresAt) {
			t.Fatalf("replayed deadline %v, want the original %v", replayed.ExpiresAt, prompt.ExpiresAt)
		}
		answer := asktool.Reply{Outcome: asktool.OutcomeAnswered, Answers: [][]string{{"SQLite"}}}
		if err := thread.AnswerQuestion(replayed.RequestID, answer); err != nil {
			t.Fatalf("AnswerQuestion by the late window: %v", err)
		}
		if reply := waitQuestionResult(t, results); reply.Outcome != asktool.OutcomeAnswered {
			t.Fatalf("outcome = %v, want answered", reply.Outcome)
		}
	})
}

func TestLateSubscriberQuestionAfterTimeoutGetsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		thread := newHarness(t).start()
		first := thread.Subscribe()
		results := askAsync(t.Context(), thread, testQuestions())
		nextQuestionUpdate(t, first, false)
		time.Sleep(asktool.Timeout + time.Second)
		synctest.Wait()
		if reply := waitQuestionResult(t, results); reply.Outcome != asktool.OutcomeTimedOut {
			t.Fatalf("outcome = %v, want timedOut", reply.Outcome)
		}
		late := thread.Subscribe()
		requireNoPendingReplay(t, thread, late)
	})
}

func TestLateSubscriberQuestionAfterInterruptGetsNothing(t *testing.T) {
	t.Parallel()
	thread := newHarness(t).start()
	first := thread.Subscribe()
	ctx, cancel := context.WithCancel(t.Context())
	results := askAsync(ctx, thread, testQuestions())
	nextQuestionUpdate(t, first, false)
	second := thread.Subscribe()
	replayed := nextQuestionUpdate(t, second, false)
	if replayed.RequestID == "" {
		t.Fatal("late subscriber got no replay of the open question")
	}
	cancel()
	if reply := waitQuestionResult(t, results); reply.Outcome != asktool.OutcomeInterrupted {
		t.Fatalf("outcome = %v, want interrupted", reply.Outcome)
	}
	if resolved := nextQuestionUpdate(t, second, true); resolved.Resolution != asktool.OutcomeInterrupted {
		t.Fatalf("resolution = %v, want interrupted", resolved.Resolution)
	}
	late := thread.Subscribe()
	requireNoPendingReplay(t, thread, late)
}

func TestLateSubscribeSlowWindowDropsWithoutPanic(t *testing.T) {
	t.Parallel()
	thread := newHarness(t).start()
	first := thread.Subscribe()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	firstResult := askAsync(ctx, thread, testQuestions())
	nextQuestionUpdate(t, first, false)
	secondResult := askAsync(ctx, thread, testQuestions())
	nextQuestionUpdate(t, first, false)
	thirdResult := askAsync(ctx, thread, testQuestions())
	nextQuestionUpdate(t, first, false)

	slow := make(chan Update, 1)
	if err := thread.do(func(a *actor) {
		a.subscribe(slow)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := thread.Status(); err != nil {
		t.Fatal(err)
	}
	count := 0
	for range slow {
		count++
	}
	if count != 1 {
		t.Fatalf("slow subscriber got %d updates, want exactly 1 before its window was dropped", count)
	}

	cancel()
	if reply := waitQuestionResult(t, firstResult); reply.Outcome != asktool.OutcomeInterrupted {
		t.Fatalf("first outcome = %v, want interrupted", reply.Outcome)
	}
	if reply := waitQuestionResult(t, secondResult); reply.Outcome != asktool.OutcomeInterrupted {
		t.Fatalf("second outcome = %v, want interrupted", reply.Outcome)
	}
	if reply := waitQuestionResult(t, thirdResult); reply.Outcome != asktool.OutcomeInterrupted {
		t.Fatalf("third outcome = %v, want interrupted", reply.Outcome)
	}
}
