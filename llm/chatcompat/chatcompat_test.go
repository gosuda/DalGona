package chatcompat

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	json "encoding/json/v2"

	model "github.com/gosuda/dalgona/llm"
)

type streamSummary struct {
	text      string
	reasoning string
	calls     []model.ToolCall
	usage     model.Usage
	stop      string
	failure   *model.Error
}

func TestStreamFixture(t *testing.T) {
	t.Parallel()
	fixture, err := os.ReadFile("testdata/basic.sse")
	if err != nil {
		t.Fatal(err)
	}
	server := newStreamServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(fixture)
	})
	provider := New(Config{BaseURL: server.URL, APIKey: testKey})
	summary := collectStream(t, provider, model.Request{Model: "test-model"})
	if summary.failure != nil {
		t.Fatalf("stream error: %v", summary.failure.Err)
	}
	if summary.text != "hello" || summary.reasoning != "think" {
		t.Fatalf("text = %q, reasoning = %q", summary.text, summary.reasoning)
	}
	assertFixtureCalls(t, summary.calls)
	if summary.usage != (model.Usage{Input: 15, Output: 7, CacheRead: 3, CacheWrite: 2}) || summary.stop != "toolUse" {
		t.Fatalf("usage = %+v, stop = %q", summary.usage, summary.stop)
	}
}

func assertFixtureCalls(t *testing.T, calls []model.ToolCall) {
	t.Helper()
	if len(calls) != 2 || calls[0].ID != "call-1" || string(calls[0].Args) != `{"path":"a"}` {
		t.Fatalf("calls = %+v", calls)
	}
	if calls[1].ID != "call-2" || calls[1].Name != "exec" || string(calls[1].Args) != `{"command":"pwd"}` {
		t.Fatalf("second call = %+v", calls[1])
	}
}

func TestRequestBody(t *testing.T) {
	t.Parallel()
	var body []byte
	server := newStreamServer(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(successFixture())
	})
	provider := New(Config{BaseURL: server.URL, APIKey: testKey})
	request := model.Request{
		Model:  "test-model",
		System: "system text",
		Messages: []model.Message{
			{Role: "assistant", Text: "prior", Reasoning: "why", ToolCalls: []model.ToolCall{{ID: "call-1", Name: "read", Args: jsontext.Value(`{"path":"a"}`)}}},
			{Role: "user", Text: "after tools", ToolResults: []model.ToolResult{{ID: "call-1", Output: jsontext.Value(`"done"`)}}},
		},
		Tools: []model.Tool{
			{Name: "read", Parameters: jsontext.Value(`{"type":"object"}`)},
			{Name: "apply_patch", Freeform: true},
		},
		Reasoning: "high",
	}
	_ = collectStream(t, provider, request)
	assertRequestBody(t, body)
}

func TestFreeformToolRoundTrip(t *testing.T) {
	t.Parallel()
	var body []byte
	server := newStreamServer(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"p\",\"function\":{\"name\":\"apply_patch\",\"arguments\":\"{\\\"input\\\":\\\"patch\\\"}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n"))
	})
	provider := New(Config{BaseURL: server.URL, APIKey: testKey})
	request := model.Request{
		Model:    "test-model",
		Messages: []model.Message{{Role: "assistant", ToolCalls: []model.ToolCall{{ID: "p", Name: "apply_patch", Args: jsontext.Value("patch"), Freeform: true}}}},
		Tools:    []model.Tool{{Name: "apply_patch", Freeform: true}},
	}
	summary := collectStream(t, provider, request)
	if summary.failure != nil || len(summary.calls) != 1 || !summary.calls[0].Freeform || string(summary.calls[0].Args) != "patch" {
		t.Fatalf("summary = %+v", summary)
	}
	if !bytes.Contains(body, []byte(`"arguments":"{\"input\":\"patch\"}"`)) {
		t.Fatalf("freeform history = %s", body)
	}
}

func TestUsageFallback(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		body string
		want model.Usage
	}{
		{name: "top-level usage wins", body: "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\",\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":2}}],\"usage\":{\"prompt_tokens\":20,\"completion_tokens\":7}}\n\n", want: model.Usage{Input: 20, Output: 7}},
		{name: "choice usage is fallback", body: "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\",\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":2}}]}\n\n", want: model.Usage{Input: 5, Output: 2}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			server := newStreamServer(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte(test.body))
			})
			provider := New(Config{BaseURL: server.URL, APIKey: testKey})
			summary := collectStream(t, provider, model.Request{Model: "test-model"})
			if summary.failure != nil || summary.usage != test.want {
				t.Fatalf("summary = %+v, want usage %+v", summary, test.want)
			}
		})
	}
}

func TestNullUsageIsAbsentAndExplicitZeroWins(t *testing.T) {
	t.Parallel()
	const (
		choiceCounts    = `data: {"choices":[{"index":0,"delta":{},"usage":{"prompt_tokens":5,"completion_tokens":2}}]}` + "\n\n"
		topNull         = `data: {"choices":[{"index":0,"delta":{},"usage":{"prompt_tokens":5,"completion_tokens":2}}],"usage":null}` + "\n\n"
		topNullFirst    = `data: {"usage":null,"choices":[{"index":0,"delta":{},"usage":{"prompt_tokens":5,"completion_tokens":2}}]}` + "\n\n"
		bothNull        = `data: {"choices":[{"index":0,"delta":{},"usage":null}],"usage":null}` + "\n\n"
		onlyTopNull     = `data: {"choices":[],"usage":null}` + "\n\n"
		onlyChoiceNull  = `data: {"choices":[{"index":0,"delta":{},"usage":null}]}` + "\n\n"
		topZero         = `data: {"choices":[{"index":0,"delta":{},"usage":{"prompt_tokens":9,"completion_tokens":4}}],"usage":{"prompt_tokens":0,"completion_tokens":0}}` + "\n\n"
		choiceZero      = `data: {"choices":[{"index":0,"delta":{},"usage":{"prompt_tokens":0,"completion_tokens":0}}],"usage":null}` + "\n\n"
		topCountsNullIn = `data: {"choices":[{"index":0,"delta":{},"usage":null}],"usage":{"prompt_tokens":5,"completion_tokens":2}}` + "\n\n"
	)
	counted := model.Usage{Input: 5, Output: 2}
	for _, tc := range []struct {
		name string
		body string
		want model.Usage
	}{
		{"top-level null uses choice counts", topNull + chatFinishFrame, counted},
		{"top-level null before choices uses choice counts", topNullFirst + chatFinishFrame, counted},
		{"choice null keeps top-level counts", topCountsNullIn + chatFinishFrame, counted},
		{"top-level counts survive null at both levels", chatUsageFrame + bothNull + chatFinishFrame, counted},
		{"choice counts survive null at both levels", choiceCounts + bothNull + chatFinishFrame, counted},
		{"counts survive top-level null", chatUsageFrame + onlyTopNull + chatFinishFrame, counted},
		{"counts survive choice null", chatUsageFrame + onlyChoiceNull + chatFinishFrame, counted},
		{"counts survive null after finish", chatFinishFrame + chatUsageFrame + bothNull, counted},
		{"top-level zeros beat choice counts", chatUsageFrame + topZero + chatFinishFrame, model.Usage{}},
		{"choice zeros replace earlier counts", chatUsageFrame + choiceZero + chatFinishFrame, model.Usage{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := finiteChatTerminator(t, tc.body+chatDoneFrame)
			if got.failure != nil || got.done != 1 || got.usageAtDone != tc.want {
				t.Fatalf("got %+v; want one completion with usage %+v", got, tc.want)
			}
		})
	}
}

func TestNullUsageCountKeepsTheEarlierValue(t *testing.T) {
	t.Parallel()
	const earlier = `data: {"choices":[],"usage":{"prompt_tokens":20,"completion_tokens":7,"prompt_tokens_details":{"cached_tokens":4,"cache_write_tokens":1}}}` + "\n\n"
	for _, tc := range []struct {
		name  string
		event string
		want  model.Usage
	}{
		{"null prompt", `{"choices":[],"usage":{"prompt_tokens":null,"completion_tokens":9}}`, model.Usage{Input: 15, Output: 9, CacheRead: 4, CacheWrite: 1}},
		{"null completion", `{"choices":[],"usage":{"prompt_tokens":30,"completion_tokens":null}}`, model.Usage{Input: 25, Output: 7, CacheRead: 4, CacheWrite: 1}},
		{"null choice count", `{"choices":[{"index":0,"delta":{},"usage":{"prompt_tokens":null,"completion_tokens":9}}]}`, model.Usage{Input: 15, Output: 9, CacheRead: 4, CacheWrite: 1}},
		{"missing counts", `{"choices":[],"usage":{"completion_tokens":9}}`, model.Usage{Input: 15, Output: 9, CacheRead: 4, CacheWrite: 1}},
		{"null nested cache counts", `{"choices":[],"usage":{"prompt_tokens":30,"prompt_tokens_details":{"cached_tokens":null,"cache_write_tokens":null}}}`, model.Usage{Input: 25, Output: 7, CacheRead: 4, CacheWrite: 1}},
		{"null flat cache counts", `{"choices":[],"usage":{"prompt_cache_hit_tokens":null,"cached_tokens":null}}`, model.Usage{Input: 15, Output: 7, CacheRead: 4, CacheWrite: 1}},
		{"null details count yields to the next source", `{"choices":[],"usage":{"prompt_cache_hit_tokens":6,"prompt_tokens_details":{"cached_tokens":null}}}`, model.Usage{Input: 13, Output: 7, CacheRead: 6, CacheWrite: 1}},
		{"null reasoning count", `{"choices":[],"usage":{"completion_tokens":9,"completion_tokens_details":{"reasoning_tokens":null}}}`, model.Usage{Input: 15, Output: 9, CacheRead: 4, CacheWrite: 1}},
		{"explicit zeros", `{"choices":[],"usage":{"prompt_tokens":20,"completion_tokens":0,"prompt_tokens_details":{"cached_tokens":0,"cache_write_tokens":0}}}`, model.Usage{Input: 20}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := finiteChatTerminator(t, earlier+"data: "+tc.event+"\n\n"+chatFinishFrame+chatDoneFrame)
			if got.failure != nil || got.done != 1 || got.usageAtDone != tc.want {
				t.Fatalf("got %+v; want one completion with usage %+v", got, tc.want)
			}
		})
	}
}

func TestMalformedUsageFailsTheStream(t *testing.T) {
	t.Parallel()
	for _, value := range []string{`7`, `"5"`, `true`, `[]`, `{"prompt_tokens":"5"}`, `{"completion_tokens":true}`, `{"cached_tokens":{}}`, `{"prompt_cache_hit_tokens":false}`, `{"prompt_tokens_details":{"cached_tokens":"4"}}`, `{"prompt_tokens_details":{"cache_write_tokens":[]}}`} {
		for _, tc := range []struct{ name, event string }{
			{"top level", `{"choices":[],"usage":` + value + `}`},
			{"choice", `{"choices":[{"index":0,"delta":{},"usage":` + value + `}]}`},
		} {
			t.Run(tc.name+" "+value, func(t *testing.T) {
				t.Parallel()
				got := finiteChatTerminator(t, chatTextFrame+chatUsageFrame+"data: "+tc.event+"\n\n"+chatFinishFrame+chatDoneFrame)
				if got.failure == nil || string(got.failure.Body) != tc.event || got.done != 0 {
					t.Fatalf("got %+v; want a failure retaining %s", got, tc.event)
				}
			})
		}
	}
}

func TestUsageCachePrecedence(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		body string
		want model.Usage
	}{
		{name: "details beat top-level cached tokens", body: "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":20,\"completion_tokens\":7,\"prompt_tokens_details\":{\"cached_tokens\":4,\"cache_write_tokens\":1},\"cached_tokens\":9}}\n\n", want: model.Usage{Input: 15, Output: 7, CacheRead: 4, CacheWrite: 1}},
		{name: "cached tokens first still loses to details", body: "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":20,\"completion_tokens\":7,\"cached_tokens\":9,\"prompt_tokens_details\":{\"cached_tokens\":4,\"cache_write_tokens\":1}}}\n\n", want: model.Usage{Input: 15, Output: 7, CacheRead: 4, CacheWrite: 1}},
		{name: "prompt cache hit beats top-level cached tokens", body: "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":20,\"completion_tokens\":7,\"cached_tokens\":9,\"prompt_cache_hit_tokens\":6}}\n\n", want: model.Usage{Input: 14, Output: 7, CacheRead: 6}},
		{name: "details beat prompt cache hit", body: "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":20,\"completion_tokens\":7,\"prompt_cache_hit_tokens\":6,\"prompt_tokens_details\":{\"cached_tokens\":4,\"cache_write_tokens\":1}}}\n\n", want: model.Usage{Input: 15, Output: 7, CacheRead: 4, CacheWrite: 1}},
		{name: "input floors at zero", body: "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":2,\"completion_tokens\":7,\"cached_tokens\":9}}\n\n", want: model.Usage{Input: 0, Output: 7, CacheRead: 9}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			server := newStreamServer(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte(test.body))
			})
			provider := New(Config{BaseURL: server.URL, APIKey: testKey})
			summary := collectStream(t, provider, model.Request{Model: "test-model"})
			if summary.failure != nil || summary.usage != test.want {
				t.Fatalf("summary = %+v, want usage %+v", summary, test.want)
			}
		})
	}
}

func TestReasoningPrecedenceSkipsNonStrings(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		delta string
		want  string
	}{
		{name: "skips empty and non-string fields", delta: `{"reasoning_content":"","reasoning":{"thinking":"nested"},"reasoning_text":"fallback"}`, want: "fallback"},
		{name: "reasoning content wins", delta: `{"reasoning_content":"primary","reasoning":"secondary","reasoning_text":"tertiary"}`, want: "primary"},
		{name: "reasoning beats reasoning text", delta: `{"reasoning_content":"","reasoning":"mid","reasoning_text":"last"}`, want: "mid"},
		{name: "non-string reasoning content skipped", delta: `{"reasoning_content":{"x":1},"reasoning":"mid","reasoning_text":"last"}`, want: "mid"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			server := newStreamServer(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":" + test.delta + ",\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
			})
			provider := New(Config{BaseURL: server.URL, APIKey: testKey})
			summary := collectStream(t, provider, model.Request{Model: "test-model"})
			if summary.failure != nil || summary.reasoning != test.want {
				t.Fatalf("summary = %+v, want reasoning %q", summary, test.want)
			}
		})
	}
}

func TestRawJSONToolArguments(t *testing.T) {
	t.Parallel()
	server := newStreamServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"r\",\"function\":{\"name\":\"read\",\"arguments\":{\"path\":\"a\", \"limit\":2}}}]},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n"))
	})
	provider := New(Config{BaseURL: server.URL, APIKey: testKey})
	summary := collectStream(t, provider, model.Request{Model: "test-model"})
	if summary.failure != nil || len(summary.calls) != 1 || string(summary.calls[0].Args) != `{"path":"a", "limit":2}` {
		t.Fatalf("summary = %+v", summary)
	}
}

func TestModels(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /models", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"large","context_length":200000,"top_provider":{"context_length":100000,"max_completion_tokens":8192},"architecture":{"input_modalities":["text","image"]}},{"id":"routed","context_length":null,"top_provider":{"context_length":32000,"max_completion_tokens":null},"architecture":{"input_modalities":["text"]}},{"id":"configured"},{"id":"pinned","context_length":999999,"top_provider":{"context_length":1,"max_completion_tokens":null}},{"id":"basic"}]}`))
	})
	server := newProviderOnlyServer(t, http.MethodGet, "/models", mux)
	provider := New(Config{BaseURL: server.URL, APIKey: testKey, ContextWindows: map[string]int{"configured": 64000, "pinned": 64000}})
	models, err := provider.Models(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []model.Model{
		{ID: "large", Context: 200000, MaxOutput: 8192, ToolChoice: true, Images: true},
		{ID: "routed", Context: 32000, ToolChoice: true},
		{ID: "configured", Context: 64000, ToolChoice: true},
		{ID: "pinned", Context: 64000, ToolChoice: true},
		{ID: "basic", Context: 128000, ToolChoice: true},
	}
	if !reflect.DeepEqual(models, want) {
		t.Fatalf("models = %+v, want %+v", models, want)
	}
}

const (
	chatTextFrame    = `data: {"choices":[{"index":0,"delta":{"content":"ok"}}]}` + "\n\n"
	chatFinishFrame  = `data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n"
	chatUsageFrame   = `data: {"choices":[],"usage":{"prompt_tokens":5,"completion_tokens":2}}` + "\n\n"
	chatDoneFrame    = "data: [DONE]\n\n"
	chatFinishedBody = chatTextFrame + chatFinishFrame + chatUsageFrame
)

func TestChatTerminatorReleasesBodyBeforeEOF(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	defer close(release)
	canceled := make(chan struct{})
	var requests, retries atomic.Int32
	server := newStreamServer(t, func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) != 1 {
			http.Error(w, "unexpected retry", http.StatusBadRequest)
			return
		}
		if err := flushChatTerminator(w, r); err != nil {
			t.Errorf("serving stream: %v", err)
			return
		}
		select {
		case <-r.Context().Done():
			close(canceled)
			<-release
		case <-release:
		}
	})
	retry := fastRetry()
	retry.OnRetry = func(int, model.Verdict, int, time.Duration) { retries.Add(1) }
	provider := New(Config{BaseURL: server.URL, APIKey: testKey, Retry: retry})
	got := drainChatTerminator(t, provider)
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("stream closed but the server did not observe request cancellation")
	}
	if requests.Load() != 1 || retries.Load() != 0 {
		t.Fatalf("requests = %d, retries = %d; want one request without retry", requests.Load(), retries.Load())
	}
	requireChatCompletion(t, got)
}

func flushChatTerminator(w http.ResponseWriter, r *http.Request) error {
	if _, err := io.Copy(io.Discard, r.Body); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/event-stream")
	if _, err := io.WriteString(w, chatFinishedBody+chatDoneFrame); err != nil {
		return err
	}
	return http.NewResponseController(w).Flush()
}

func TestChatTerminatorRejectsInvalidStreams(t *testing.T) {
	t.Parallel()
	const unfinished = `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c","function":{"name":"read","arguments":"{"}}]}}]}` + "\n\n"
	const malformed = `data: {"choices":7}` + "\n\n"
	for _, tc := range []struct{ name, tail string }{
		{"missing finish reason", chatDoneFrame},
		{"unfinished tool", unfinished + chatDoneFrame},
		{"unfinished tool after finish", chatFinishFrame + unfinished + chatDoneFrame},
		{"invalid event after finish", chatFinishFrame + malformed + chatDoneFrame},
		{"incomplete EOF", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := finiteChatTerminator(t, chatTextFrame+tc.tail)
			if got.text != "ok" || got.failure == nil || got.failure.Err == nil || got.done != 0 || len(got.calls) != 0 {
				t.Fatalf("got %+v; want partial text and an error without completion or tool calls", got)
			}
		})
	}
}

func TestChatTerminatorIgnoresTrailingDataAndAcceptsFinishedEOF(t *testing.T) {
	t.Parallel()
	const tool = `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c","function":{"name":"read","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}` + "\n\n"
	for _, tc := range []struct{ name, tail string }{
		{"finished EOF", ""},
		{"text after terminator", chatDoneFrame + chatTextFrame},
		{"tool after terminator", chatDoneFrame + tool},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requireChatCompletion(t, finiteChatTerminator(t, chatFinishedBody+tc.tail))
		})
	}
}

func TestChatTerminatorPreservesOrdinaryEOFFinishReasons(t *testing.T) {
	t.Parallel()
	const tool = `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call-7","function":{"name":"read","arguments":{"path":"a", "limit":2}}}]}}]}` + "\n\n"
	calls := []model.ToolCall{{ID: "call-7", Name: "read", Args: jsontext.Value(`{"path":"a", "limit":2}`)}}
	for _, tc := range []struct {
		reason string
		frame  string
		want   streamSummary
	}{
		{"stop", tool, streamSummary{calls: calls, stop: "stop"}},
		{"end", tool, streamSummary{calls: calls, stop: "stop"}},
		{"length", tool, streamSummary{calls: calls, stop: "length"}},
		{"tool_calls", chatTextFrame, streamSummary{text: "ok", stop: "toolUse"}},
		{"function_call", chatTextFrame, streamSummary{text: "ok", stop: "toolUse"}},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			finish := `data: {"choices":[{"index":0,"delta":{},"finish_reason":"` + tc.reason + `"}]}` + "\n\n"
			got := finiteChatTerminator(t, tc.frame+finish)
			requireOrdinaryEOF(t, got, tc.want)
		})
	}
}

func TestChatTerminatorRepeatedFinishReason(t *testing.T) {
	t.Parallel()
	frame := func(delta, reason string) string {
		return `data: {"choices":[{"index":0,"delta":` + delta + `,"finish_reason":"` + reason + `"}],"usage":{"prompt_tokens":5,"completion_tokens":2}}` + "\n\n"
	}
	const call = `"tool_calls":[{"index":0,"id":"c","function":{"name":"read","arguments":"{}"}}]`
	finish := frame(`{"content":"ok",`+call+`}`, "tool_calls")
	repeated := frame(`{"content":""}`, "tool_calls")
	want := streamSummary{
		text:  "ok",
		calls: []model.ToolCall{{ID: "c", Name: "read", Args: jsontext.Value(`{}`)}},
		usage: model.Usage{Input: 5, Output: 2},
		stop:  "toolUse",
	}
	for _, tc := range []struct{ name, tail string }{
		{"repeated before terminator", repeated + chatDoneFrame},
		{"repeated twice", repeated + repeated + chatDoneFrame},
		{"repeated before EOF", repeated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requireOrdinaryEOF(t, finiteChatTerminator(t, finish+tc.tail), want)
		})
	}
	for _, tc := range []struct{ name, tail string }{
		{"changed reason", frame(`{"content":""}`, "stop")},
		{"provider failure reason", frame(`{"content":""}`, "content_filter")},
		{"added content", frame(`{"content":"more"}`, "tool_calls")},
		{"added reasoning", frame(`{"reasoning":"more"}`, "tool_calls")},
		{"added tool call", frame(`{`+call+`}`, "tool_calls")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := finiteChatTerminator(t, finish+tc.tail+chatDoneFrame)
			if got.failure == nil || got.done != 0 || got.text != "ok" {
				t.Fatalf("got %+v; want one attempt that fails without completion", got)
			}
		})
	}
}

func TestChatTerminatorSettlesCompletedCalls(t *testing.T) {
	t.Parallel()
	const completed = `data: {"choices":[{"index":0,"delta":{"content":"ok","tool_calls":[{"index":0,"id":"a","function":{"name":"read","arguments":"{}"}},{"index":1,"id":"b","function":{"name":"read","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}` + "\n\n"
	const unfinished = `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":2,"id":"c","function":{"name":"read","arguments":"{"}}]}}]}` + "\n\n"
	t.Run("accepted", func(t *testing.T) {
		got := finiteChatTerminator(t, completed+chatDoneFrame)
		requireOrdinaryEOF(t, got, streamSummary{
			text: "ok",
			calls: []model.ToolCall{
				{ID: "a", Name: "read", Args: jsontext.Value(`{}`)},
				{ID: "b", Name: "read", Args: jsontext.Value(`{}`)},
			},
			stop: "toolUse",
		})
		if got.callsAtDone != 2 {
			t.Fatalf("calls before Done = %d, want 2", got.callsAtDone)
		}
	})
	t.Run("rejected", func(t *testing.T) {
		got := finiteChatTerminator(t, completed+unfinished+chatDoneFrame)
		if got.failure == nil || got.done != 0 || got.text != "ok" {
			t.Fatalf("got %+v; want one attempt that fails without completion", got)
		}
	})
}

func requireOrdinaryEOF(t *testing.T, got chatTermination, want streamSummary) {
	t.Helper()
	if got.failure != nil {
		t.Fatalf("ordinary EOF failure = %+v, want no failure", got.failure)
	}
	if got.done != 1 {
		t.Fatalf("ordinary EOF done = %d, want 1", got.done)
	}
	if got.stop != want.stop {
		t.Fatalf("ordinary EOF stop = %q, want %q", got.stop, want.stop)
	}
	if got.text != want.text {
		t.Fatalf("ordinary EOF text = %q, want %q", got.text, want.text)
	}
	if got.reasoning != want.reasoning {
		t.Fatalf("ordinary EOF reasoning = %q, want %q", got.reasoning, want.reasoning)
	}
	if got.usage != want.usage || got.usageAtDone != want.usage {
		t.Fatalf("ordinary EOF usage = %+v (at Done %+v), want %+v", got.usage, got.usageAtDone, want.usage)
	}
	if !reflect.DeepEqual(got.calls, want.calls) {
		t.Fatalf("ordinary EOF calls = %+v, want %+v", got.calls, want.calls)
	}
}

func finiteChatTerminator(t *testing.T, body string) chatTermination {
	t.Helper()
	provider := New(Config{
		BaseURL: "https://chat.invalid", APIKey: testKey,
		Client: &http.Client{Transport: toolFragmentResponse(body), Timeout: 5 * time.Second},
		Retry:  fastRetry(),
	})
	return drainChatTerminator(t, provider)
}

type chatTermination struct {
	streamSummary
	done        int
	usageAtDone model.Usage
	callsAtDone int
}

func drainChatTerminator(t *testing.T, provider *Provider) chatTermination {
	t.Helper()
	stream, err := provider.Stream(t.Context(), stubRequest())
	if err != nil {
		t.Fatal(err)
	}
	var got chatTermination
	events := stream.Events()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatalf("stream did not close; events so far: %+v", got)
		case event, ok := <-events:
			if !ok {
				return got
			}
			got.record(event)
		}
	}
}

func (got *chatTermination) record(event any) {
	switch value := event.(type) {
	case model.TextDelta:
		got.text += value.Text
	case model.ToolCall:
		got.calls = append(got.calls, value)
	case model.Usage:
		got.usage = value
	case model.Done:
		got.done++
		got.stop = value.StopReason
		got.usageAtDone = got.usage
		got.callsAtDone = len(got.calls)
	case model.Error:
		got.failure = &value
	}
}

func requireChatCompletion(t *testing.T, got chatTermination) {
	t.Helper()
	if got.text != "ok" || got.failure != nil || len(got.calls) != 0 || got.done != 1 || got.stop != "stop" {
		t.Fatalf("got %+v; want only text ok and one successful stop", got)
	}
	want := model.Usage{Input: 5, Output: 2}
	if got.usageAtDone != want || got.usage != want {
		t.Fatalf("usage at Done = %+v, final usage = %+v; want %+v", got.usageAtDone, got.usage, want)
	}
}

func TestMalformedEventRetainsBody(t *testing.T) {
	t.Parallel()
	server := newStreamServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":7}\n\n"))
	})
	provider := New(Config{BaseURL: server.URL, APIKey: testKey, Retry: fastRetry()})
	summary := collectStream(t, provider, model.Request{Model: "test-model"})
	if summary.failure == nil || string(summary.failure.Body) != `{"choices":7}` {
		t.Fatalf("failure = %+v", summary.failure)
	}
}

func TestInvalidToolArgumentsFailTheStream(t *testing.T) {
	t.Parallel()
	const event = `{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"r","function":{"name":"read","arguments":"{\"path\":"}}]},"finish_reason":"tool_calls"}]}`
	var requests atomic.Int32
	server := newStreamServer(t, func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: " + event + "\n\ndata: [DONE]\n\n"))
	})
	provider := New(Config{BaseURL: server.URL, APIKey: testKey, Retry: fastRetry()})
	summary := collectStream(t, provider, model.Request{Model: "test-model"})
	if summary.failure == nil || string(summary.failure.Body) != event || len(summary.calls) != 0 || summary.stop != "" || requests.Load() != 1 {
		t.Fatalf("summary = %+v, requests = %d", summary, requests.Load())
	}
}

func TestStreamedToolIdentityRejectsInvalidBatch(t *testing.T) {
	t.Parallel()
	const start = `{"index":0,"id":"a","function":{"name":"read"}}`
	const valid = `{"index":0,"id":"a","function":{"name":"read","arguments":"{}"}}`
	const orphan = `{"index":1,"function":{"arguments":"{\"path\":\"lost\"}"}}`
	for name, fragments := range map[string][]string{
		"reassigned ID": {
			start, `{"index":0,"id":"b","function":{"name":"read","arguments":"{}"}}`,
		},
		"reassigned name": {
			start, `{"index":0,"id":"a","function":{"name":"search","arguments":"{}"}}`,
		},
		"ID on two indices": {
			valid, `{"index":1,"id":"a","function":{"name":"read","arguments":"{}"}}`,
		},
		"orphan arguments":           {orphan},
		"orphan after resolved call": {valid, orphan},
		"conflicting names in one fragment": {
			`{"index":0,"id":"a","function":{"name":"read","arguments":"{}"},"custom":{"name":"search"}}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			summary := collectToolFragments(t, fragments...)
			if summary.failure == nil || summary.failure.Err == nil || !bytes.Contains(summary.failure.Body, []byte(fragments[len(fragments)-1])) {
				t.Errorf("want decode error on the invalid fragment, got %+v", summary.failure)
			}
			if len(summary.calls) != 0 || summary.stop != "" {
				t.Errorf("invalid batch emitted calls = %+v, stop = %q", summary.calls, summary.stop)
			}
		})
	}
}

func TestStreamedToolIdentityPreservesInterleavedCalls(t *testing.T) {
	t.Parallel()
	summary := collectToolFragments(t,
		`{"index":3,"function":{"arguments":"{\"path\":"}}`,
		`{"index":0,"id":"b","function":{"name":"search","arguments":"{\"query\":"}}`,
		`{"index":3,"id":"a","function":{"name":"read","arguments":" \"a\""}}`,
		`{"index":0,"function":{"arguments":"\"needle\""}}`,
		`{"index":3,"function":{"arguments":"}"}}`,
		`{"index":0,"id":"b","function":{"name":"search","arguments":"}"}}`,
	)
	if summary.failure != nil || summary.stop != "toolUse" || len(summary.calls) != 2 {
		t.Fatalf("calls = %+v, stop = %q, error = %+v", summary.calls, summary.stop, summary.failure)
	}
	for i, want := range []struct{ id, name, args string }{
		{"a", "read", `{"path": "a"}`},
		{"b", "search", `{"query":"needle"}`},
	} {
		got := summary.calls[i]
		if got.ID != want.id || got.Name != want.name || string(got.Args) != want.args || got.Freeform {
			t.Errorf("call %d = %+v, want %+v", i, got, want)
		}
	}
}

func TestStreamedToolIdentityPreservesCustomInput(t *testing.T) {
	t.Parallel()
	summary := collectToolFragments(t,
		`{"index":0,"id":"p","custom":{"name":"apply_patch","input":"first\n"}}`,
		`{"index":0,"custom":{"input":" second"}}`,
	)
	if summary.failure != nil || summary.stop != "toolUse" || len(summary.calls) != 1 {
		t.Fatalf("calls = %+v, stop = %q, error = %+v", summary.calls, summary.stop, summary.failure)
	}
	if call := summary.calls[0]; call.ID != "p" || call.Name != "apply_patch" || !call.Freeform || string(call.Args) != "first\n second" {
		t.Fatalf("custom call = %+v", call)
	}
}

type toolFragmentResponse string

func (body toolFragmentResponse) RoundTrip(req *http.Request) (*http.Response, error) {
	defer req.Body.Close()
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(string(body))),
	}, nil
}

func collectToolFragments(t *testing.T, fragments ...string) streamSummary {
	t.Helper()
	const prefix = `data: {"choices":[{"index":0,"delta":{"tool_calls":[`
	const separator = "]}}]}\n\n" + prefix
	const finish = `]},"finish_reason":"tool_calls"}]}` + "\n\ndata: [DONE]\n\n"
	body := prefix + strings.Join(fragments, separator) + finish
	provider := New(Config{
		BaseURL: "https://chat.invalid", APIKey: testKey,
		Client: &http.Client{Transport: toolFragmentResponse(body), Timeout: 5 * time.Second},
		Retry: model.RetryOptions{Sleep: func(context.Context, time.Duration) error {
			return errors.New("unexpected tool stream retry")
		}},
	})
	return collectStream(t, provider, stubRequest())
}

type streamTimeoutTransport struct {
	attempts atomic.Int32
	partial  io.Reader
	cancel   context.CancelFunc
}

func (tr *streamTimeoutTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	defer req.Body.Close()
	var body io.Reader
	if tr.attempts.Add(1) == 1 {
		timeout := fmt.Errorf("upstream read: %w", context.DeadlineExceeded)
		if tr.cancel != nil {
			tr.cancel()
		}
		if tr.partial == nil {
			return nil, timeout
		}
		body = io.MultiReader(tr.partial, iotest.ErrReader(timeout))
	} else {
		body = io.MultiReader(transportDelta("recovered"), bytes.NewReader(successFixture()))
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"text/event-stream"}},
		Body:       io.NopCloser(body),
	}, nil
}

func transportDelta(text string) io.Reader {
	return strings.NewReader("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"" + text + "\"}}]}\n\n")
}

func TestStreamTransportTimeoutRetriesOnlyBeforeContent(t *testing.T) {
	t.Parallel()
	t.Run("before content", testTimeoutRecoversBeforeContent)
	t.Run("after content", testTimeoutDoesNotReplayContent)
	t.Run("caller canceled", testCallerCancellationStopsRetries)
}

func testTimeoutRecoversBeforeContent(t *testing.T) {
	text, done, failure := runStreamTimeout(t.Context(), t, &streamTimeoutTransport{}, 2)
	if text != "recovered" || done != 1 || failure != nil {
		t.Fatalf("text = %q, completions = %d, failure = %+v; want recovered once without error", text, done, failure)
	}
}

func testTimeoutDoesNotReplayContent(t *testing.T) {
	text, done, failure := runStreamTimeout(t.Context(), t, &streamTimeoutTransport{partial: transportDelta("partial")}, 1)
	if text != "partial" || done != 0 || failure == nil || !errors.Is(failure.Err, context.DeadlineExceeded) {
		t.Fatalf("text = %q, completions = %d, failure = %+v; want partial text then deadline", text, done, failure)
	}
}

func testCallerCancellationStopsRetries(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	text, done, failure := runStreamTimeout(ctx, t, &streamTimeoutTransport{cancel: cancel}, 1)
	if text != "" || done != 0 || (failure != nil && !errors.Is(failure.Err, context.Canceled)) {
		t.Fatalf("canceled stream produced text = %q, completions = %d, failure = %+v", text, done, failure)
	}
}

func runStreamTimeout(ctx context.Context, t *testing.T, tr *streamTimeoutTransport, wantAttempts int) (string, int, *model.Error) {
	t.Helper()
	retry := fastRetry()
	var retries int
	retry.OnRetry = func(_ int, verdict model.Verdict, status int, _ time.Duration) {
		retries++
		if verdict != model.Retry || status != 0 {
			t.Errorf("retry verdict = %v, status = %d; want transport retry without HTTP response", verdict, status)
		}
	}
	provider := New(Config{
		BaseURL: "https://chat.invalid", APIKey: testKey,
		Client: &http.Client{Transport: tr}, Retry: retry,
	})
	text, done, failure := collectTimeoutStream(ctx, t, provider)
	if attempts := int(tr.attempts.Load()); attempts != wantAttempts || retries != wantAttempts-1 {
		t.Errorf("attempts = %d, retries = %d; want %d, %d", attempts, retries, wantAttempts, wantAttempts-1)
	}
	return text, done, failure
}

func collectTimeoutStream(ctx context.Context, t *testing.T, provider *Provider) (string, int, *model.Error) {
	t.Helper()
	stream, err := provider.Stream(ctx, model.Request{Model: "test-model"})
	if err != nil {
		t.Fatal(err)
	}
	var text string
	var done int
	var failure *model.Error
	deadline := time.After(2 * time.Second)
	events := stream.Events()
	for {
		select {
		case <-deadline:
			t.Fatal("stream did not close")
		case event, ok := <-events:
			if !ok {
				return text, done, failure
			}
			switch value := event.(type) {
			case model.TextDelta:
				text += value.Text
			case model.Done:
				done++
			case model.Error:
				failure = &value
			}
		}
	}
}

type retryScenario struct {
	name         string
	handler      http.HandlerFunc
	startTimeout time.Duration
	wantRetries  int
	wantError    bool
}

func TestRetryContract(t *testing.T) {
	t.Parallel()
	scenarios := []retryScenario{
		{name: "two rate limits then success", handler: rateLimitHandler(), wantRetries: 2},
		{name: "in-band rate limit", handler: inBandRateLimitHandler(), wantRetries: 1},
		{name: "bad request", handler: badRequestHandler, wantError: true},
		{name: "tool call then drop", handler: toolDropHandler, wantError: true},
		{name: "headers then silence", handler: silentHandler, startTimeout: 100 * time.Millisecond, wantRetries: 3, wantError: true},
	}
	for _, scenario := range scenarios {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()
			runRetryScenario(t, scenario)
		})
	}
}

func TestRetryDropsFailedAttemptUsage(t *testing.T) {
	t.Parallel()
	var requests atomic.Int32
	retry := fastRetry()
	var retries atomic.Int32
	retry.OnRetry = func(int, model.Verdict, int, time.Duration) { retries.Add(1) }
	server := newStreamServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if requests.Add(1) == 1 {
			_, _ = w.Write([]byte(`data: {"choices":[],"usage":{"prompt_tokens":20,"completion_tokens":7,"prompt_tokens_details":{"cached_tokens":4,"cache_write_tokens":1}}}

` +
				`{"error":{"code":503,"message":"overloaded"}}
`))
			return
		}
		_, _ = w.Write([]byte(`data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"completion_tokens":2}}

data: [DONE]

`))
	})
	provider := New(Config{BaseURL: server.URL, APIKey: testKey, Retry: retry})
	summary := collectStream(t, provider, model.Request{Model: "test-model"})
	want := model.Usage{Output: 2}
	if requests.Load() != 2 || retries.Load() != 1 || summary.failure != nil || summary.stop != "stop" || summary.usage != want {
		t.Fatalf("requests = %d, retries = %d, summary = %+v; want one retry and usage %+v", requests.Load(), retries.Load(), summary, want)
	}
}

func rateLimitHandler() http.HandlerFunc {
	var requests atomic.Int32
	return func(w http.ResponseWriter, _ *http.Request) {
		if requests.Add(1) <= 2 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(successFixture())
	}
}

func inBandRateLimitHandler() http.HandlerFunc {
	var requests atomic.Int32
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if requests.Add(1) == 1 {
			_, _ = w.Write([]byte("{\"error\":{\"code\":429,\"message\":\"slow down\"}}\n"))
			return
		}
		_, _ = w.Write(successFixture())
	}
}

func badRequestHandler(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusBadRequest)
	_, _ = w.Write([]byte(`{"error":{"message":"bad"}}`))
}

func toolDropHandler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c\",\"function\":{\"name\":\"read\"}}]}}]}\n\n"))
}

func silentHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
	<-r.Context().Done()
}

func runRetryScenario(t *testing.T, scenario retryScenario) {
	t.Helper()
	server := newStreamServer(t, scenario.handler)
	retry := fastRetry()
	retry.StartTimeout = scenario.startTimeout
	provider := New(Config{BaseURL: server.URL, APIKey: testKey, Retry: retry})
	var retries int
	provider.cfg.Retry.OnRetry = func(int, model.Verdict, int, time.Duration) { retries++ }
	summary := collectStream(t, provider, model.Request{Model: "test-model"})
	if retries != scenario.wantRetries || (summary.failure != nil) != scenario.wantError {
		t.Fatalf("retries = %d, failure = %+v; want %d, error %v", retries, summary.failure, scenario.wantRetries, scenario.wantError)
	}
}

func testKey(context.Context) (string, error) { return "test", nil }

func newStreamServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	return newProviderOnlyServer(t, http.MethodPost, "/chat/completions", handler)
}

func newProviderOnlyServer(t *testing.T, method, path string, handler http.Handler) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != method || r.URL.Path != path || r.Header.Get("Authorization") != "Bearer test" {
			http.NotFound(w, r)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	return server
}

func fastRetry() model.RetryOptions {
	return model.RetryOptions{
		Sleep:  func(context.Context, time.Duration) error { return nil },
		Random: func() float64 { return 0.5 },
	}
}

func successFixture() []byte {
	return []byte("data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":1}}\n\ndata: [DONE]\n\n")
}

func collectStream(t *testing.T, provider *Provider, request model.Request) streamSummary {
	t.Helper()
	stream, err := provider.Stream(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	var summary streamSummary
	for event := range stream.Events() {
		switch value := event.(type) {
		case model.TextDelta:
			summary.text += value.Text
		case model.ReasoningDelta:
			summary.reasoning += value.Text
		case model.ToolCall:
			summary.calls = append(summary.calls, value)
		case model.Usage:
			summary.usage = value
		case model.Done:
			summary.stop = value.StopReason
		case model.Error:
			summary.failure = &value
		}
	}
	return summary
}

type requestMessage struct {
	Role       string         `json:"role"`
	Content    jsontext.Value `json:"content"`
	ToolCallID string         `json:"tool_call_id"`
	ToolCalls  []struct {
		Type string `json:"type"`
	} `json:"tool_calls"`
}

type requestTool struct {
	Type     string `json:"type"`
	Function struct {
		Name       string         `json:"name"`
		Parameters jsontext.Value `json:"parameters"`
		Strict     bool           `json:"strict"`
	} `json:"function"`
}

func assertRequestBody(t *testing.T, body []byte) {
	t.Helper()
	var value struct {
		Messages        []requestMessage `json:"messages"`
		Tools           []requestTool    `json:"tools"`
		ReasoningEffort string           `json:"reasoning_effort"`
		StreamOptions   struct {
			IncludeUsage bool `json:"include_usage"`
		} `json:"stream_options"`
	}
	if err := json.Unmarshal(body, &value); err != nil {
		t.Fatalf("request JSON: %v\n%s", err, body)
	}
	assertHistory(t, value.Messages)
	assertRequestTools(t, value.Tools)
	if value.ReasoningEffort != "high" || !value.StreamOptions.IncludeUsage {
		t.Fatalf("reasoning = %q, stream options = %+v", value.ReasoningEffort, value.StreamOptions)
	}
}

func assertRequestTools(t *testing.T, tools []requestTool) {
	t.Helper()
	if len(tools) != 2 || tools[0].Type != "function" || tools[0].Function.Strict || tools[1].Function.Name != "apply_patch" {
		t.Fatalf("tools = %+v", tools)
	}
	if tools[1].Type != "function" || !bytes.Contains(tools[1].Function.Parameters, []byte(`"input"`)) {
		t.Fatalf("freeform tool = %+v", tools[1])
	}
}

func assertHistory(t *testing.T, messages []requestMessage) {
	t.Helper()
	if len(messages) != 4 || messages[0].Role != "system" || string(messages[0].Content) != `"system text"` {
		t.Fatalf("messages = %+v", messages)
	}
	assertToolHistory(t, messages)
}

func assertToolHistory(t *testing.T, messages []requestMessage) {
	t.Helper()
	if messages[1].Role != "assistant" || len(messages[1].ToolCalls) != 1 || messages[2].Role != "tool" || messages[2].ToolCallID != "call-1" {
		t.Fatalf("history = %+v", messages)
	}
	if string(messages[2].Content) != `"done"` || !bytes.Contains(messages[1].Content, []byte("prior")) {
		t.Fatalf("tool result or assistant text = %+v", messages)
	}
	if messages[3].Role != "user" || string(messages[3].Content) != `"after tools"` {
		t.Fatalf("user text = %+v", messages)
	}
}

type chatcompatPart struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	ImageURL *struct {
		URL string `json:"url"`
	} `json:"image_url"`
}

func chatcompatUserContent(t *testing.T, message model.Message) jsontext.Value {
	t.Helper()
	body, err := encodeRequest(model.Request{Messages: []model.Message{message}})
	if err != nil {
		t.Fatal(err)
	}
	var value struct {
		Messages []struct {
			Role    string         `json:"role"`
			Content jsontext.Value `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &value); err != nil {
		t.Fatalf("request JSON: %v\n%s", err, body)
	}
	if len(value.Messages) != 1 || value.Messages[0].Role != "user" {
		t.Fatalf("messages = %+v, want one user message: %s", value.Messages, body)
	}
	return value.Messages[0].Content
}

func TestEncodeRequestSendsImageURL(t *testing.T) {
	t.Parallel()
	png := []byte("\x89PNG\r\n\x1a\n")
	content := chatcompatUserContent(t, model.Message{Role: "user", Text: "What is this?", Images: []model.Image{{Mime: "image/png", Data: png}}})
	var parts []chatcompatPart
	if err := json.Unmarshal(content, &parts); err != nil {
		t.Fatalf("content %s: %v", content, err)
	}
	if len(parts) != 2 || parts[0].Type != "image_url" || parts[0].ImageURL == nil {
		t.Fatalf("parts = %+v, want an image_url part then a text part", parts)
	}
	requireImageDataURL(t, parts[0].ImageURL.URL, "data:image/png;base64,", png)
	if parts[1].Type != "text" || parts[1].Text != "What is this?" {
		t.Fatalf("text part = %+v, want the prompt after the image", parts[1])
	}
	plain := chatcompatUserContent(t, model.Message{Role: "user", Text: "What is this?"})
	if string(plain) != `"What is this?"` {
		t.Fatalf("text-only content = %s, want the plain string", plain)
	}
}

func requireImageDataURL(t *testing.T, url, prefix string, want []byte) {
	t.Helper()
	payload, ok := strings.CutPrefix(url, prefix)
	if !ok {
		t.Fatalf("image url = %q, want a %s data URL", url, prefix)
	}
	data, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		t.Fatalf("image data %q is not standard base64: %v", payload, err)
	}
	if !bytes.Equal(data, want) {
		t.Fatalf("image bytes = %x, want the submitted bytes", data)
	}
}

func TestEncodeRequestSendsImageAfterToolResults(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"look", ""} {
		t.Run("text="+text, func(t *testing.T) {
			t.Parallel()
			checkImageAfterToolResults(t, text)
		})
	}
}

func checkImageAfterToolResults(t *testing.T, text string) {
	t.Helper()
	messages := decodedImageAfterToolMessages(t, text)
	if len(messages) != 2 || messages[0].Role != "tool" || messages[1].Role != "user" {
		t.Fatalf("text %q: messages = %+v", text, messages)
	}
	checkImageContentParts(t, text, messages[1].Content)
}

func decodedImageAfterToolMessages(t *testing.T, text string) []requestMessage {
	t.Helper()
	body, err := encodeRequest(model.Request{Messages: []model.Message{{
		Role:        "user",
		Text:        text,
		ToolResults: []model.ToolResult{{ID: "call-1", Output: jsontext.Value(`"done"`)}},
		Images:      []model.Image{{Mime: "image/gif", Data: []byte("GIF89a")}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	var value struct {
		Messages []requestMessage `json:"messages"`
	}
	if err := json.Unmarshal(body, &value); err != nil {
		t.Fatalf("request JSON: %v\n%s", err, body)
	}
	return value.Messages
}

func checkImageContentParts(t *testing.T, text string, content jsontext.Value) {
	t.Helper()
	var parts []chatcompatPart
	if err := json.Unmarshal(content, &parts); err != nil {
		t.Fatal(err)
	}
	wantParts := 1
	if text != "" {
		wantParts++
	}
	if len(parts) != wantParts || parts[0].Type != "image_url" || parts[0].ImageURL == nil {
		t.Fatalf("text %q: user parts = %+v", text, parts)
	}
	requireImageDataURL(t, parts[0].ImageURL.URL, "data:image/gif;base64,", []byte("GIF89a"))
	if text != "" && (parts[1].Type != "text" || parts[1].Text != text) {
		t.Fatalf("text part = %+v, want %q", parts[1], text)
	}
}

func TestDecodeModelsReadsInputModalities(t *testing.T) {
	t.Parallel()
	models, err := decodeModels(strings.NewReader(`{"data":[{"id":"a/text-only","architecture":{"input_modalities":["text"]}},{"id":"a/vision","architecture":{"input_modalities":["text","image"]}},{"id":"b/plain"}]}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []bool
	for _, m := range models {
		got = append(got, m.Images)
	}
	if !reflect.DeepEqual(got, []bool{false, true, false}) {
		t.Fatalf("images = %v, want [false true false]", got)
	}
	if _, ok := any(New(Config{})).(model.ImageSender); ok {
		t.Fatal("chat-compatible provider must not claim image input for a model outside its listing")
	}
}

func TestQuotedChoiceIndexFailsTheStream(t *testing.T) {
	t.Parallel()
	const event = `{"choices":[{"index":"0","delta":{"content":"x"}}]}`
	server := newStreamServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: " + event + "\n\ndata: [DONE]\n\n"))
	})
	provider := New(Config{BaseURL: server.URL, APIKey: testKey, Retry: fastRetry()})
	summary := collectStream(t, provider, model.Request{Model: "test-model"})
	if summary.failure == nil || string(summary.failure.Body) != event || summary.text != "" {
		t.Fatalf("summary = %+v", summary)
	}
}

func TestEncodeRequestSendsNoNullAssistantContent(t *testing.T) {
	t.Parallel()
	body, err := encodeRequest(model.Request{Messages: []model.Message{
		{Role: "user", Text: "first"},
		{Role: "assistant"},
		{Role: "assistant", Reasoning: "thought only"},
		{Role: "user", Text: "second"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	var value struct {
		Messages []requestMessage `json:"messages"`
	}
	if err := json.Unmarshal(body, &value); err != nil {
		t.Fatalf("request JSON: %v\n%s", err, body)
	}
	if len(value.Messages) != 3 || value.Messages[0].Role != "user" || value.Messages[1].Role != "assistant" || value.Messages[2].Role != "user" || string(value.Messages[1].Content) != `""` {
		t.Fatalf("messages = %+v, want user, reasoning-only assistant with empty content, user: %s", value.Messages, body)
	}
	if !bytes.Contains(body, []byte(`"reasoning_content":"thought only"`)) {
		t.Fatalf("body %s dropped the reasoning content", body)
	}
}
