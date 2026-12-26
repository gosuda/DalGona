package anthropic

import (
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	model "github.com/gosuda/dalgona/llm"
)

func TestMessageStopEndsStreamWithoutWaitingForEOF(t *testing.T) {
	t.Parallel()
	const hold = 5 * time.Second
	var requests atomic.Int32
	server := newStreamServer(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(
			"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":5}}}\n\n" +
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\n" +
				"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}\n\n" +
				"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
		))
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(hold):
		}
	})
	provider := New(Config{BaseURL: server.URL, APIKey: testKey, Retry: fastRetry()})
	start := time.Now()
	summary, doneCount := drainAnthropicStream(t, provider)
	if elapsed := time.Since(start); elapsed >= hold {
		t.Fatalf("stream waited %v for EOF after message_stop", elapsed)
	}
	assertAnthropicStopSummary(t, summary, doneCount, requests.Load())
}

func drainAnthropicStream(t *testing.T, provider model.Provider) (streamSummary, int) {
	t.Helper()
	stream, err := provider.Stream(t.Context(), model.Request{Model: "claude-test"})
	if err != nil {
		t.Fatal(err)
	}
	var doneCount int
	var summary streamSummary
	for ev := range stream.Events() {
		switch v := ev.(type) {
		case model.TextDelta:
			summary.text += v.Text
		case model.Usage:
			summary.usage = v
		case model.Done:
			doneCount++
			summary.stop = v.StopReason
		case model.Error:
			summary.failure = &v
		}
	}
	return summary, doneCount
}

func assertAnthropicStopSummary(t *testing.T, summary streamSummary, doneCount int, requests int32) {
	t.Helper()
	if summary.failure != nil || doneCount != 1 || requests != 1 {
		t.Fatalf("doneCount=%d requests=%d summary=%+v", doneCount, requests, summary)
	}
	if summary.text != "ok" || summary.stop != "stop" || summary.usage != (model.Usage{Input: 5, Output: 2}) {
		t.Fatalf("summary=%+v, want ok/stop/Usage{5,2}", summary)
	}
}

func TestMessageStopRejectsIncompleteStreamsWithoutWaitingForEOF(t *testing.T) {
	t.Parallel()
	const hold = 5 * time.Second
	cases := []struct {
		name string
		sse  string
	}{
		{
			name: "missing message_delta before message_stop",
			sse: "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":5}}}\n\n" +
				"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
		},
		{
			name: "unfinished tool call before message_stop",
			sse: "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":5}}}\n\n" +
				"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"t1\",\"name\":\"read\",\"input\":{}}}\n\n" +
				"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\"}}\n\n" +
				"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var requests atomic.Int32
			server := newStreamServer(t, func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte(tc.sse))
				w.(http.Flusher).Flush()
				select {
				case <-r.Context().Done():
				case <-time.After(hold):
				}
			})
			provider := New(Config{BaseURL: server.URL, APIKey: testKey, Retry: fastRetry()})
			start := time.Now()
			summary := collectStream(t, provider, model.Request{Model: "claude-test"})
			if elapsed := time.Since(start); elapsed >= hold {
				t.Fatalf("case %q waited %v for EOF", tc.name, elapsed)
			}
			if summary.failure == nil || summary.stop != "" || requests.Load() != 1 {
				t.Fatalf("case %q: summary=%+v requests=%d", tc.name, summary, requests.Load())
			}
		})
	}
}

func TestPreContentRetryDiscardsFailedMessageStartUsageAndKeepsSingleAttemptEarlyUsage(t *testing.T) {
	t.Parallel()
	var requests atomic.Int32
	server := newStreamServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if requests.Add(1) == 1 {
			_, _ = w.Write([]byte(
				"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":100}}}\n\n" +
					"data: {\"error\":{\"code\":429,\"message\":\"rate limited\"}}\n\n",
			))
			return
		}
		_, _ = w.Write([]byte(
			"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":7}}}\n\n" +
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\n" +
				"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"}}\n\n" +
				"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
		))
	})
	provider := New(Config{BaseURL: server.URL, APIKey: testKey, Retry: fastRetry()})
	stream, err := provider.Stream(t.Context(), model.Request{Model: "claude-test"})
	if err != nil {
		t.Fatal(err)
	}
	var usages []model.Usage
	for ev := range stream.Events() {
		if u, ok := ev.(model.Usage); ok {
			usages = append(usages, u)
		}
	}
	if requests.Load() != 2 || len(usages) != 1 || usages[0] != (model.Usage{Input: 7}) {
		t.Fatalf("requests=%d usages=%+v, want single Usage{Input: 7}", requests.Load(), usages)
	}
}
