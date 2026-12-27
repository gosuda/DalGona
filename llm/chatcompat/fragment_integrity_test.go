package chatcompat

import (
	"encoding/json/jsontext"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	model "github.com/gosuda/dalgona/llm"
)

func TestConflictingOrUnnamedToolFragmentsFailWithoutEmittingCalls(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		sse  string
	}{
		{
			name: "conflicting ids at one index",
			sse: "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call-a\",\"function\":{\"name\":\"read\",\"arguments\":\"{\\\"path\\\":\\\"a\\\"\"}}]}}]}\n\n" +
				"data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call-b\",\"function\":{\"arguments\":\"}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n",
		},
		{
			name: "conflicting names at one index",
			sse: "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call-a\",\"function\":{\"name\":\"read\",\"arguments\":\"{}\"}}]}}]}\n\n" +
				"data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"name\":\"search\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n",
		},
		{
			name: "one id reused across two indices",
			sse: "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call-a\",\"function\":{\"name\":\"read\",\"arguments\":\"{}\"}}]}}]}\n\n" +
				"data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":1,\"id\":\"call-a\",\"function\":{\"name\":\"search\",\"arguments\":\"{}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n",
		},
		{
			name: "arguments only orphan without name",
			sse:  "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call-orphan\",\"function\":{\"arguments\":\"{\\\"x\\\":1}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n",
		},
		{
			name: "valid first call paired with orphan second call emits neither",
			sse: "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call-ok\",\"function\":{\"name\":\"read\",\"arguments\":\"{}\"}},{\"index\":1,\"id\":\"call-orphan\",\"function\":{\"arguments\":\"{}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n" +
				"data: [DONE]\n\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var requests atomic.Int32
			server := newStreamServer(t, func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte(tc.sse))
			})
			provider := New(Config{BaseURL: server.URL, APIKey: testKey, Retry: fastRetry()})
			summary := collectStream(t, provider, model.Request{Model: "test-model"})
			if summary.failure == nil || len(summary.calls) != 0 || summary.stop != "" || requests.Load() != 1 {
				t.Fatalf("case %q: summary=%+v requests=%d", tc.name, summary, requests.Load())
			}
		})
	}
}

func TestToolOnlyUsageStaysPendingUntilCallsEmit(t *testing.T) {
	t.Parallel()
	sse := "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call-1\",\"function\":{\"name\":\"read\",\"arguments\":\"{}\"}}]}}],\"usage\":{\"prompt_tokens\":100,\"completion_tokens\":1}}\n\n" +
		"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\",\"usage\":{\"prompt_tokens\":100,\"completion_tokens\":12}}]}\n\n" +
		"data: [DONE]\n\n"
	summary, usageEvents := collectChatUsageEvents(t, sse)
	if summary.failure != nil || summary.stop != "toolUse" || usageEvents != 1 || summary.usage != (model.Usage{Input: 100, Output: 12}) {
		t.Fatalf("summary=%+v usageEvents=%d", summary, usageEvents)
	}
}

func TestInterleavedLateIdentifiedAndFreeformToolFragments(t *testing.T) {
	t.Parallel()
	sse := "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"{\\\"path\\\":\"}},{\"index\":1,\"id\":\"call-2\",\"function\":{\"name\":\"search\",\"arguments\":\"{\\\"q\\\":\"}}]}}]}\n\n" +
		"data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":1,\"function\":{\"arguments\":\"\\\"needle\\\"}\"}},{\"index\":0,\"id\":\"call-1\",\"function\":{\"name\":\"read\",\"arguments\":\"\\\"a/b.go\\\"}\"}}]}}]}\n\n" +
		"data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":2,\"id\":\"call-3\",\"custom\":{\"name\":\"apply_patch\",\"input\":\"*** Begin\"}}]} }]}\n\n" +
		"data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":2,\"custom\":{\"input\":\" Patch\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n" +
		"data: [DONE]\n\n"
	server := newStreamServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(sse))
	})
	provider := New(Config{BaseURL: server.URL, APIKey: testKey})
	req := model.Request{
		Model: "test-model",
		Tools: []model.Tool{{Name: "apply_patch", Freeform: true}},
	}
	summary := collectStream(t, provider, req)
	if summary.failure != nil || summary.stop != "toolUse" || len(summary.calls) != 3 {
		t.Fatalf("summary = %+v", summary)
	}
	assertToolCall(t, summary.calls[0], model.ToolCall{ID: "call-1", Name: "read", Args: jsontext.Value(`{"path":"a/b.go"}`)})
	assertToolCall(t, summary.calls[1], model.ToolCall{ID: "call-2", Name: "search", Args: jsontext.Value(`{"q":"needle"}`)})
	assertToolCall(t, summary.calls[2], model.ToolCall{ID: "call-3", Name: "apply_patch", Args: jsontext.Value("*** Begin Patch"), Freeform: true})
}

func assertToolCall(t *testing.T, got, want model.ToolCall) {
	t.Helper()
	if got.ID != want.ID || got.Name != want.Name || got.Freeform != want.Freeform || string(got.Args) != string(want.Args) {
		t.Fatalf("call = %+v, want %+v", got, want)
	}
}

func TestDoneTerminatorEndsStreamWithoutWaitingForEOF(t *testing.T) {
	t.Parallel()
	const hold = 5 * time.Second
	var requests atomic.Int32
	server := newStreamServer(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(
			"data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"}}]}\n\n" +
				"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":null}\n\n" +
				"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":2}}\n\n" +
				"data: [DONE]\n\n",
		))
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(hold):
		}
	})
	provider := New(Config{BaseURL: server.URL, APIKey: testKey, Retry: fastRetry()})
	start := time.Now()
	stream, err := provider.Stream(t.Context(), model.Request{Model: "test-model"})
	if err != nil {
		t.Fatal(err)
	}
	var events []model.Event
	for ev := range stream.Events() {
		events = append(events, ev)
	}
	if elapsed := time.Since(start); elapsed >= hold {
		t.Fatalf("stream waited %v for EOF after [DONE]", elapsed)
	}
	assertHeldOpenChatEvents(t, events, requests.Load())
}

func assertHeldOpenChatEvents(t *testing.T, events []model.Event, requests int32) {
	t.Helper()
	if requests != 1 || len(events) != 3 {
		t.Fatalf("requests=%d events=%#v", requests, events)
	}
	if delta, ok := events[0].(model.TextDelta); !ok || delta.Text != "ok" {
		t.Fatalf("events[0] = %#v, want TextDelta ok", events[0])
	}
	if usage, ok := events[1].(model.Usage); !ok || usage != (model.Usage{Input: 5, Output: 2}) {
		t.Fatalf("events[1] = %#v, want Usage{5, 2} before Done", events[1])
	}
	if done, ok := events[2].(model.Done); !ok || done.StopReason != "stop" {
		t.Fatalf("events[2] = %#v, want single trailing Done", events[2])
	}
}

func TestDoneTerminatorRejectsIncompleteStreamsWithoutWaitingForEOF(t *testing.T) {
	t.Parallel()
	const hold = 5 * time.Second
	cases := []struct {
		name string
		sse  string
	}{
		{
			name: "missing finish reason before DONE",
			sse:  "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"}}]}\n\ndata: [DONE]\n\n",
		},
		{
			name: "empty stream with only DONE",
			sse:  "data: [DONE]\n\n",
		},
		{
			name: "unfinished tool call after finish reason before DONE",
			sse: "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"},\"finish_reason\":\"stop\"}]}\n\n" +
				"data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"function\":{\"name\":\"read\",\"arguments\":\"{}\"}}]}}]}\n\n" +
				"data: [DONE]\n\n",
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
			summary := collectStream(t, provider, model.Request{Model: "test-model"})
			if elapsed := time.Since(start); elapsed >= hold {
				t.Fatalf("case %q waited %v for EOF", tc.name, elapsed)
			}
			if summary.failure == nil || summary.stop != "" || requests.Load() != 1 {
				t.Fatalf("case %q: summary=%+v requests=%d", tc.name, summary, requests.Load())
			}
		})
	}
}

func TestNullUsageDoesNotEmitAndExplicitZerosDo(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		sse       string
		wantCount int
		wantUsage model.Usage
	}{
		{
			name:      "top-level null falls back to choice counts",
			sse:       "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\",\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":2}}],\"usage\":null}\n\ndata: [DONE]\n\n",
			wantCount: 1,
			wantUsage: model.Usage{Input: 5, Output: 2},
		},
		{
			name: "trailing null at both levels preserves prior counts",
			sse: "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"}}],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":2}}\n\n" +
				"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\",\"usage\":null}],\"usage\":null}\n\n" +
				"data: [DONE]\n\n",
			wantCount: 1,
			wantUsage: model.Usage{Input: 5, Output: 2},
		},
		{
			name: "explicit top-level zeros beat nonzero choice counts",
			sse: "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"}}],\"usage\":{\"prompt_tokens\":9,\"completion_tokens\":4}}\n\n" +
				"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\",\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":2}}],\"usage\":{\"prompt_tokens\":0,\"completion_tokens\":0}}\n\n" +
				"data: [DONE]\n\n",
			wantCount: 2,
			wantUsage: model.Usage{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			summary, usageCount := collectChatUsageEvents(t, tc.sse)
			if summary.failure != nil || usageCount != tc.wantCount || summary.usage != tc.wantUsage {
				t.Fatalf("summary=%+v usageCount=%d", summary, usageCount)
			}
		})
	}
}

func TestMalformedNonNullUsageFailsStream(t *testing.T) {
	t.Parallel()
	sse := "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}],\"usage\":[]}\n\ndata: [DONE]\n\n"
	summary, _ := collectChatUsageEvents(t, sse)
	if summary.failure == nil {
		t.Fatalf("expected failure for array usage, got %+v", summary)
	}
}

func collectChatUsageEvents(t *testing.T, sse string) (streamSummary, int) {
	t.Helper()
	server := newStreamServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(sse))
	})
	provider := New(Config{BaseURL: server.URL, APIKey: testKey, Retry: fastRetry()})
	stream, err := provider.Stream(t.Context(), model.Request{Model: "test-model"})
	if err != nil {
		t.Fatal(err)
	}
	var summary streamSummary
	usageEvents := 0
	for ev := range stream.Events() {
		switch v := ev.(type) {
		case model.TextDelta:
			summary.text += v.Text
		case model.Usage:
			usageEvents++
			summary.usage = v
		case model.Done:
			summary.stop = v.StopReason
		case model.Error:
			summary.failure = &v
		}
	}
	return summary, usageEvents
}
