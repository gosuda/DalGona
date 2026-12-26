package chatcompat

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	model "github.com/gosuda/dalgona/llm"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func TestPreContentTransportTimeoutRetriesOnceAndCompletes(t *testing.T) {
	t.Parallel()
	var attempts atomic.Int32
	client := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if attempts.Add(1) == 1 {
				return nil, &url.Error{Op: req.Method, URL: req.URL.String(), Err: context.DeadlineExceeded}
			}
			body := "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":4,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n"
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		}),
	}
	retry := fastRetry()
	retry.StartTimeout = time.Minute
	var retries atomic.Int32
	retry.OnRetry = func(int, model.Verdict, int, time.Duration) { retries.Add(1) }

	provider := New(Config{BaseURL: "https://example.invalid/v1", APIKey: testKey, Client: client, Retry: retry})
	summary := collectStream(t, provider, model.Request{Model: "test-model"})
	if summary.failure != nil {
		t.Fatalf("unexpected failure: %+v", summary.failure)
	}
	if attempts.Load() != 2 || retries.Load() != 1 || summary.text != "ok" || summary.stop != "stop" {
		t.Fatalf("attempts=%d retries=%d summary=%+v", attempts.Load(), retries.Load(), summary)
	}
}

type failAfterChunkBody struct {
	chunk string
	sent  bool
	err   error
}

func (b *failAfterChunkBody) Read(p []byte) (int, error) {
	if !b.sent {
		b.sent = true
		return copy(p, b.chunk), nil
	}
	return 0, b.err
}

func (b *failAfterChunkBody) Close() error { return nil }

func TestTransportTimeoutAfterContentDoesNotRetry(t *testing.T) {
	t.Parallel()
	var attempts atomic.Int32
	client := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			attempts.Add(1)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body: &failAfterChunkBody{
					chunk: "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"}}]}\n\n",
					err:   &url.Error{Op: "Read", URL: req.URL.String(), Err: context.DeadlineExceeded},
				},
			}, nil
		}),
	}
	retry := fastRetry()
	retry.StartTimeout = time.Minute
	var retries atomic.Int32
	retry.OnRetry = func(int, model.Verdict, int, time.Duration) { retries.Add(1) }
	provider := New(Config{BaseURL: "https://example.invalid/v1", APIKey: testKey, Client: client, Retry: retry})
	summary := collectStream(t, provider, model.Request{Model: "test-model"})
	if attempts.Load() != 1 || retries.Load() != 0 || summary.failure == nil || summary.text != "partial" {
		t.Fatalf("attempts=%d retries=%d summary=%+v", attempts.Load(), retries.Load(), summary)
	}
}

func TestTransportCancelUnderCallerCancelDoesNotRetry(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var attempts atomic.Int32
	client := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			attempts.Add(1)
			cancel()
			return nil, &url.Error{Op: req.Method, URL: req.URL.String(), Err: context.Canceled}
		}),
	}
	retry := fastRetry()
	retry.StartTimeout = time.Minute
	var retries atomic.Int32
	retry.OnRetry = func(int, model.Verdict, int, time.Duration) { retries.Add(1) }
	provider := New(Config{BaseURL: "https://example.invalid/v1", APIKey: testKey, Client: client, Retry: retry})
	stream, err := provider.Stream(ctx, model.Request{Model: "test-model"})
	if err != nil {
		t.Fatal(err)
	}
	for range stream.Events() {
	}
	if attempts.Load() != 1 || retries.Load() != 0 || !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatalf("attempts=%d retries=%d ctxErr=%v", attempts.Load(), retries.Load(), ctx.Err())
	}
}
