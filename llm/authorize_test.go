package model_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	model "github.com/gosuda/dalgona/llm"
	"github.com/gosuda/dalgona/llm/chatcompat"
)

func TestOnlyAnEndpointRejectionIsReauthorized(t *testing.T) {
	cases := map[string]struct {
		lookup    error
		refreshes int32
		requests  int32
	}{
		"the endpoint answers 401": {refreshes: 1, requests: 2},
		"the token lookup fails":   {lookup: errors.New("token exchange failed (HTTP 403)")},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var refreshes, requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = io.WriteString(w, `{"error":{"message":"rejected"}}`)
			}))
			t.Cleanup(server.Close)
			provider := reauthorizedProvider(server, tc.lookup, &refreshes)

			stream, err := provider.Stream(t.Context(), model.Request{Model: "m", Messages: []model.Message{{Role: "user", Text: "hi"}}})
			if err != nil {
				t.Fatal(err)
			}
			status := finalStatus(stream)

			if status != http.StatusUnauthorized || refreshes.Load() != tc.refreshes || requests.Load() != tc.requests {
				t.Fatalf("status %d, refreshes %d, requests %d", status, refreshes.Load(), requests.Load())
			}
		})
	}
}

func TestAnUnrepeatableRejectionSpendsNoRefresh(t *testing.T) {
	rejected := &model.HTTPError{Status: http.StatusUnauthorized, Err: errors.New("status 401")}
	cases := map[string]func(context.CancelFunc) model.AttemptResult{
		"cancelled request": func(cancel context.CancelFunc) model.AttemptResult {
			cancel()
			return model.AttemptResult{Status: http.StatusUnauthorized, Err: rejected}
		},
		"text output": func(context.CancelFunc) model.AttemptResult {
			return model.AttemptResult{Status: http.StatusUnauthorized, SawContent: true, Err: rejected}
		},
		"tool output": func(context.CancelFunc) model.AttemptResult {
			return model.AttemptResult{Status: http.StatusUnauthorized, SawTool: true, Err: rejected}
		},
	}
	for name, answer := range cases {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var attempts, refreshes int
			options := model.RetryOptions{Authorize: func(ctx context.Context) (context.Context, func(context.Context) bool) {
				return ctx, func(context.Context) bool { refreshes++; return true }
			}}
			model.RunRetries(ctx, options, func(context.Context) model.AttemptResult {
				attempts++
				return answer(cancel)
			})
			if attempts != 1 || refreshes != 0 {
				t.Fatalf("attempts = %d, refreshes = %d, want 1 and 0", attempts, refreshes)
			}
		})
	}
}

func reauthorizedProvider(server *httptest.Server, lookup error, refreshes *atomic.Int32) *chatcompat.Provider {
	return chatcompat.New(chatcompat.Config{
		BaseURL: server.URL,
		APIKey:  func(context.Context) (string, error) { return "token", lookup },
		Client:  server.Client(),
		Retry: model.RetryOptions{
			StartTimeout: time.Minute,
			IdleTimeout:  time.Minute,
			Authorize: func(ctx context.Context) (context.Context, func(context.Context) bool) {
				return ctx, func(context.Context) bool { refreshes.Add(1); return true }
			},
		},
	})
}

func finalStatus(stream model.Stream) int {
	status := 0
	for event := range stream.Events() {
		if failure, ok := event.(model.Error); ok {
			status = failure.Status
		}
	}
	return status
}
