package agent

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	model "github.com/gosuda/dalgona/llm"
	"github.com/gosuda/dalgona/llm/openai"
)

func waitIdleWithin(t *testing.T, thread *Thread, limit time.Duration) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		status, err := thread.Status()
		if err != nil {
			t.Fatal(err)
		}
		if !status.Busy {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("thread %s did not become idle within %v", thread.ID(), limit)
}

func withSlowStreamTimeouts(h *harness) {
	h.cfg.Providers = func(onRetry RetryFunc) (*model.Registry, error) {
		registry := model.NewRegistry()
		retry := model.DefaultRetryOptions()
		retry.StartTimeout, retry.IdleTimeout = time.Hour, time.Hour
		retry.OnRetry = onRetry
		provider := openai.New(openai.Config{
			BaseURL: fakeModelURL,
			Client:  &http.Client{Transport: handlerTransport{handler: h.model.handler}},
			Retry:   retry,
			APIKey:  func(context.Context) (string, error) { return "test-key", nil },
		})
		return registry, registry.Register("openai", provider)
	}
}

func TestRetryAfterLongerThanSemanticTimeoutIsWaitedOut(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, func(h *harness) { h.sleep = model.DefaultRetryOptions().Sleep })
		h.model.push(response{status: http.StatusTooManyRequests, retryAfter: "150", body: rateLimitBody}, text("done"))
		thread := h.start()
		updates := thread.Subscribe()
		drained := make(chan struct{})
		go func() {
			defer close(drained)
			for range updates {
			}
		}()
		started := time.Now()
		h.submit(thread, "wait out the rate limit")
		waitIdleWithin(t, thread, 10*time.Minute)
		thread.Unsubscribe(updates)
		<-drained

		turn := lastTurn(h.events(thread.ID()))
		if turn.Status != statusCompleted {
			t.Fatalf("turn = %+v, want completed after the 150 s retry wait", turn)
		}
		if h.model.count() != 2 {
			t.Fatalf("model requests = %d, want 2", h.model.count())
		}
		if elapsed := time.Since(started); elapsed < 150*time.Second {
			t.Fatalf("turn finished after %v, want the full 150 s retry wait", elapsed)
		}
	})
}

func TestSemanticStallAfterRetryWaitStillTrips(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, withSlowStreamTimeouts)
		never := make(chan struct{})
		h.model.push(response{status: http.StatusTooManyRequests, retryAfter: "30", body: rateLimitBody}, response{gate: never})
		thread := h.start()
		started := time.Now()
		h.submit(thread, "stall after the retry")
		waitIdleWithin(t, thread, 30*time.Minute)
		elapsed := time.Since(started)

		turn := lastTurn(h.events(thread.ID()))
		if turn.Status != statusFailed || !strings.Contains(turn.Error, errStreamSemanticStall.Error()) {
			t.Fatalf("turn = %+v, want a semantic stall failure", turn)
		}
		if h.model.count() != 2 {
			t.Fatalf("model requests = %d, want 2", h.model.count())
		}
		want := 30*time.Second + defaultSemanticTimeout
		if elapsed < want || elapsed > want+5*time.Second {
			t.Fatalf("stall tripped after %v, want about %v", elapsed, want)
		}
	})
}
