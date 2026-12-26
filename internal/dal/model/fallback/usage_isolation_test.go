package fallback_test

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/auth/pool"
	"github.com/gosuda/dalgona/internal/dal/model/fallback"
	model "github.com/gosuda/dalgona/llm"
)

func newUsageIsolationRouter(t *testing.T) (*fallback.Router, fallback.Plan) {
	t.Helper()
	for _, provider := range auth.Providers() {
		for _, env := range auth.ProviderEnvNames(provider) {
			t.Setenv(env, "")
		}
	}
	store, err := auth.Load(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_ = store.AddSlot("anthropic", auth.Credential{Type: "api_key", Key: "sk-ant-only"})
	_ = store.AddSlot("openai", auth.Credential{Type: "api_key", Key: "sk-oai-only"})
	router := fallback.NewRouter(pool.New(pool.Options{Store: store}))
	plan := fallback.Plan{
		SessionID:     "sess-usage",
		Role:          "default",
		Primary:       fallback.Candidate{Provider: "anthropic", Model: "claude-opus-5-5", Wire: "anthropic-messages"},
		FallbackChain: []fallback.Candidate{{Provider: "openai", Model: "gpt-6.1-sol", Wire: "openai-responses"}},
	}
	return router, plan
}

func TestRouterDropsPreContentFailedAttemptUsageWhenFallbackHasNoUsage(t *testing.T) {
	router, plan := newUsageIsolationRouter(t)
	var emitted []model.Event
	outcome, err := router.Execute(t.Context(), plan, model.Request{Model: "claude-opus-5-5"}, fallback.Callbacks{
		SkipTransientRetry: true,
		Open: func(ctx context.Context, target fallback.Candidate, _ pool.Lease, _ model.Request) (model.Stream, error) {
			if target.Provider == "anthropic" {
				return scriptedStream(ctx,
					model.Usage{Input: 100},
					model.Error{Status: http.StatusServiceUnavailable, Err: errors.New("upstream down")},
				), nil
			}
			return scriptedStream(ctx, model.TextDelta{Text: "from fallback"}, model.Done{StopReason: "stop"}), nil
		},
		Emit: func(e model.Event) { emitted = append(emitted, e) },
	})
	if err != nil || outcome.ServingProvider != "openai" || outcome.ServingModel != "gpt-6.1-sol" {
		t.Fatalf("outcome=%+v err=%v", outcome, err)
	}
	want := []model.Event{model.TextDelta{Text: "from fallback"}, model.Done{StopReason: "stop"}}
	if !reflect.DeepEqual(emitted, want) {
		t.Fatalf("emitted = %#v, want %#v with zero leaked usage", emitted, want)
	}
}

func TestRouterAttributesOnlyFallbackUsage(t *testing.T) {
	router, plan := newUsageIsolationRouter(t)
	var usages []model.Usage
	outcome, err := router.Execute(t.Context(), plan, model.Request{Model: "claude-opus-5-5"}, fallback.Callbacks{
		SkipTransientRetry: true,
		Open: func(ctx context.Context, target fallback.Candidate, _ pool.Lease, _ model.Request) (model.Stream, error) {
			if target.Provider == "anthropic" {
				return scriptedStream(ctx,
					model.Usage{Input: 100},
					model.Error{Status: http.StatusTooManyRequests, Body: []byte(`{"error":{"type":"rate_limit_error"}}`), Err: errors.New("busy")},
				), nil
			}
			return scriptedStream(ctx, model.Usage{Input: 7}, model.TextDelta{Text: "ok"}, model.Done{StopReason: "stop"}), nil
		},
		Emit: func(e model.Event) {
			if u, ok := e.(model.Usage); ok {
				usages = append(usages, u)
			}
		},
	})
	if err != nil || outcome.ServingProvider != "openai" || !reflect.DeepEqual(usages, []model.Usage{{Input: 7}}) {
		t.Fatalf("outcome=%+v usages=%+v err=%v", outcome, usages, err)
	}
}

func TestRouterPreservesSingleProviderEarlyUsage(t *testing.T) {
	router, plan := newUsageIsolationRouter(t)
	var emitted []model.Event
	_, err := router.Execute(t.Context(), plan, model.Request{Model: "claude-opus-5-5"}, fallback.Callbacks{
		Open: func(ctx context.Context, _ fallback.Candidate, _ pool.Lease, _ model.Request) (model.Stream, error) {
			return scriptedStream(ctx, model.Usage{Input: 42}, model.TextDelta{Text: "solo"}, model.Done{StopReason: "stop"}), nil
		},
		Emit: func(e model.Event) { emitted = append(emitted, e) },
	})
	want := []model.Event{model.Usage{Input: 42}, model.TextDelta{Text: "solo"}, model.Done{StopReason: "stop"}}
	if err != nil || !reflect.DeepEqual(emitted, want) {
		t.Fatalf("emitted=%#v want=%#v err=%v", emitted, want, err)
	}
}

func TestRouterPostContentErrorDisablesFallback(t *testing.T) {
	router, plan := newUsageIsolationRouter(t)
	calls := 0
	outcome, err := router.Execute(t.Context(), plan, model.Request{Model: "claude-opus-5-5"}, fallback.Callbacks{
		Open: func(ctx context.Context, _ fallback.Candidate, _ pool.Lease, _ model.Request) (model.Stream, error) {
			calls++
			return scriptedStream(ctx,
				model.Usage{Input: 100},
				model.TextDelta{Text: "partial"},
				model.Error{Status: http.StatusTooManyRequests, Err: errors.New("cut")},
			), nil
		},
	})
	if err == nil || calls != 1 || outcome.State != fallback.StateTerminalExhausted {
		t.Fatalf("calls=%d outcome=%+v err=%v", calls, outcome, err)
	}
}
