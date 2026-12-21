package openai

import (
	"encoding/json/jsontext"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	json "encoding/json/v2"

	model "github.com/gosuda/dalgona/llm"
)

func TestReasoningItemCaptureAndReplayToolCall(t *testing.T) {
	t.Parallel()
	sse := strings.Join([]string{
		`data: {"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs_1"}}`,
		``,
		`data: {"type":"response.reasoning_summary_text.delta","output_index":0,"delta":"plan step"}`,
		``,
		`data: {"type":"response.output_item.done","output_index":0,"item":{"id":"rs_1","type":"reasoning","summary":[{"type":"summary_text","text":"plan step"}],"encrypted_content":"enc_blob_1"}}`,
		``,
		`data: {"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","call_id":"call-1","name":"read"}}`,
		``,
		`data: {"type":"response.output_item.done","output_index":1,"item":{"type":"function_call","call_id":"call-1","name":"read","arguments":"{\"path\":\"a\"}"}}`,
		``,
		`data: {"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":10,"output_tokens":4}}}`,
		``,
	}, "\n")
	server := fixtureServer([]byte(sse))
	defer server.Close()
	provider := New(Config{BaseURL: server.URL, APIKey: testKey})
	first := drainStream(t, provider, model.Request{Model: "gpt-6.1-sol", Reasoning: "high", Messages: []model.Message{{Role: "user", Text: "hi"}}})
	if len(first.calls) != 1 || !strings.HasPrefix(first.calls[0].Signature, "openai_rs:") {
		t.Fatalf("calls = %+v, want openai_rs: prefix signature", first.calls)
	}
	replay := slices.Clone(first.calls)
	replay = append(replay, model.ToolCall{ID: "call-2", Name: "read", Args: jsontext.Value(`{"path":"b"}`), Signature: first.calls[0].Signature})
	items := captureInputItems(t, []model.Message{
		{Role: "assistant", Reasoning: first.reasoning, ToolCalls: replay},
		{Role: "user", ToolResults: []model.ToolResult{
			{ID: "call-1", Output: jsontext.Value(`"done"`)},
			{ID: "call-2", Output: jsontext.Value(`"done2"`)},
		}},
	})
	if len(items) != 5 {
		t.Fatalf("input items = %d, want 5 (1 deduplicated reasoning + 2 calls + 2 outputs): %s", len(items), items)
	}
	assertReasoningInputItem(t, items[0], "rs_1", "enc_blob_1")
	unsignedItems := captureInputItems(t, []model.Message{
		{Role: "assistant", Reasoning: "ignored", ToolCalls: []model.ToolCall{{ID: "call-3", Name: "read", Args: jsontext.Value(`{}`)}}},
		{Role: "user", ToolResults: []model.ToolResult{{ID: "call-3", Output: jsontext.Value(`"ok"`)}}},
	})
	if len(unsignedItems) != 2 {
		t.Fatalf("unsigned tool call emitted unexpected reasoning item: %s", unsignedItems)
	}
}

func TestRepeatedTextReplaysReasoningForEachHistoryPrefix(t *testing.T) {
	t.Parallel()
	replies := make(chan string, 3)
	for _, id := range []string{"first", "second", "other"} {
		replies <- fmt.Sprintf(`data: {"type":"response.output_item.done","item":{"type":"reasoning","id":"rs_%[1]s","encrypted_content":"enc_%[1]s"}}

data: {"type":"response.output_text.delta","delta":"OK"}

`, id)
	}
	close(replies)
	server, requestBody := responseBodyServer(t, func() []byte {
		return append([]byte(<-replies), successFixture()...)
	})
	p := New(Config{BaseURL: server.URL, APIKey: testKey, OmitReasoningSummary: true})
	req := model.Request{Model: "gpt-test", Reasoning: "high"}
	for range 2 {
		req.Messages = append(req.Messages, model.Message{Role: "user", Text: "repeat"})
		reply := drainStream(t, p, req)
		if reply.text != "OK" || reply.reasoning != "" {
			t.Fatalf("unexpected reply: %+v", reply)
		}
		req.Messages = append(req.Messages, model.Message{Role: "assistant", Text: reply.text})
	}
	other := req
	other.System = "Different instructions"
	other.Messages = req.Messages[:1]
	drainStream(t, p, other)
	req.Messages = append(req.Messages, model.Message{Role: "user", Text: "again"})
	drainStream(t, p, req)
	items := decodeInputItems(t, requestBody().body)
	if len(items) != 7 {
		t.Fatalf("want two reasoning items beside their replies: %s", items)
	}
	assertReasoningInputItem(t, items[1], "rs_first", "enc_first")
	assertReasoningInputItem(t, items[4], "rs_second", "enc_second")
}

func TestTextOnlyReasoningCacheAndBound(t *testing.T) {
	t.Parallel()
	sse := strings.Join([]string{
		`data: {"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs_txt"}}`,
		``,
		`data: {"type":"response.reasoning_summary_text.delta","output_index":0,"delta":"openai-reason-1"}`,
		``,
		`data: {"type":"response.output_item.done","output_index":0,"item":{"id":"rs_txt","type":"reasoning","summary":[{"type":"summary_text","text":"openai-reason-1"}],"encrypted_content":"enc_text_only"}}`,
		``,
		`data: {"type":"response.output_text.delta","output_index":1,"delta":"openai-answer-1"}`,
		``,
		`data: {"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":5,"output_tokens":2}}}`,
		``,
	}, "\n")
	server, requestBody := responseBodyServer(t, func() []byte { return []byte(sse) })
	provider := New(Config{BaseURL: server.URL, APIKey: testKey})
	first := drainStream(t, provider, model.Request{Model: "gpt-6.1-sol", Reasoning: "high", Messages: []model.Message{{Role: "user", Text: "q1"}}})
	if first.text != "openai-answer-1" || first.reasoning != "openai-reason-1" || len(first.calls) != 0 {
		t.Fatalf("first = %+v", first)
	}
	_ = drainStream(t, provider, model.Request{
		Model:     "gpt-6.1-sol",
		Reasoning: "high",
		Messages: []model.Message{
			{Role: "user", Text: "q1"},
			{Role: "assistant", Text: "openai-answer-1", Reasoning: "openai-reason-1"},
			{Role: "user", Text: "q2"},
		},
	})
	items := decodeInputItems(t, requestBody().body)
	if len(items) != 4 {
		t.Fatalf("replayed items = %d, want 4 (user + reasoning + message + user): %s", len(items), items)
	}
	assertReasoningInputItem(t, items[1], "rs_txt", "enc_text_only")
	uncached := captureInputItems(t, []model.Message{
		{Role: "assistant", Text: "never-seen-openai-answer", Reasoning: "never-seen-openai-reason"},
		{Role: "user", Text: "q2"},
	})
	if len(uncached) != 2 {
		t.Fatalf("uncached text turn emitted unexpected reasoning item: %s", uncached)
	}
	assertOpenAICacheEvictsAt256(t)
}

func assertOpenAICacheEvictsAt256(t *testing.T) {
	t.Helper()
	var sequence atomic.Uint32
	server, requestBody := responseBodyServer(t, func() []byte {
		currentID := fmt.Sprintf("rs_evict_%d", sequence.Add(1)-1)
		sse := strings.Join([]string{
			fmt.Sprintf(`data: {"type":"response.reasoning_summary_text.delta","output_index":0,"delta":"reason-%s"}`, currentID),
			``,
			fmt.Sprintf(`data: {"type":"response.output_item.done","output_index":0,"item":{"id":%q,"type":"reasoning","encrypted_content":"enc"}}`, currentID),
			``,
			fmt.Sprintf(`data: {"type":"response.output_text.delta","output_index":1,"delta":"answer-%s"}`, currentID),
			``,
			`data: {"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":1,"output_tokens":1}}}`,
			``,
		}, "\n")
		return []byte(sse)
	})
	p := New(Config{BaseURL: server.URL, APIKey: testKey})
	_ = drainStream(t, p, model.Request{Model: "gpt-6.1-sol", Reasoning: "high", Messages: []model.Message{{Role: "user", Text: "seed"}}})
	for range 256 {
		_ = drainStream(t, p, model.Request{Model: "gpt-6.1-sol", Reasoning: "high", Messages: []model.Message{{Role: "user", Text: "fill"}}})
	}
	_ = drainStream(t, p, model.Request{
		Model:     "gpt-6.1-sol",
		Reasoning: "high",
		Messages: []model.Message{
			{Role: "user", Text: "seed"},
			{Role: "assistant", Text: "answer-rs_evict_0", Reasoning: "reason-rs_evict_0"},
			{Role: "user", Text: "check-evicted"},
		},
	})
	evictedItems := decodeInputItems(t, requestBody().body)
	if len(evictedItems) != 3 {
		t.Fatalf("evicted sentinel entry was still replayed: %s", evictedItems)
	}
	_ = drainStream(t, p, model.Request{
		Model:     "gpt-6.1-sol",
		Reasoning: "high",
		Messages: []model.Message{
			{Role: "user", Text: "fill"},
			{Role: "assistant", Text: "answer-rs_evict_256", Reasoning: "reason-rs_evict_256"},
			{Role: "user", Text: "check-retained"},
		},
	})
	retainedItems := decodeInputItems(t, requestBody().body)
	if len(retainedItems) != 4 {
		t.Fatalf("newest entry missing after eviction: %s", retainedItems)
	}
	assertReasoningInputItem(t, retainedItems[1], "rs_evict_256", "enc")
}

func captureInputItems(t *testing.T, messages []model.Message) []jsontext.Value {
	t.Helper()
	server, requestBody := requestBodyServer(t)
	provider := New(Config{BaseURL: server.URL, APIKey: testKey})
	_ = drainStream(t, provider, model.Request{Model: "gpt-6.1-sol", Reasoning: "high", Messages: messages})
	captured := requestBody()
	if captured.err != nil {
		t.Fatal(captured.err)
	}
	return decodeInputItems(t, captured.body)
}

func decodeInputItems(t *testing.T, body []byte) []jsontext.Value {
	t.Helper()
	var payload struct {
		Input []jsontext.Value `json:"input"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("unmarshal %s: %v", body, err)
	}
	return payload.Input
}

func assertReasoningInputItem(t *testing.T, raw jsontext.Value, wantID, wantEncrypted string) {
	t.Helper()
	var item struct {
		Type             string `json:"type"`
		ID               string `json:"id"`
		EncryptedContent string `json:"encrypted_content"`
	}
	if err := json.Unmarshal(raw, &item); err != nil {
		t.Fatalf("unmarshal item %s: %v", raw, err)
	}
	if item.Type != "reasoning" || item.ID != wantID || item.EncryptedContent != wantEncrypted {
		t.Fatalf("replayed reasoning item = %+v, want type=reasoning id=%q encrypted=%q", item, wantID, wantEncrypted)
	}
}

func TestLengthStoppedReasoningOnlyReplyReplaysNoDanglingReasoning(t *testing.T) {
	t.Parallel()
	sse := strings.Join([]string{
		`data: {"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs_len"}}`,
		``,
		`data: {"type":"response.reasoning_summary_text.delta","output_index":0,"delta":"openai-reason-cut"}`,
		``,
		`data: {"type":"response.output_item.done","output_index":0,"item":{"id":"rs_len","type":"reasoning","summary":[{"type":"summary_text","text":"openai-reason-cut"}],"encrypted_content":"enc_cut"}}`,
		``,
		`data: {"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"usage":{"input_tokens":5,"output_tokens":9}}}`,
		``,
	}, "\n")
	server, requestBody := responseBodyServer(t, func() []byte { return []byte(sse) })
	provider := New(Config{BaseURL: server.URL, APIKey: testKey})
	first := drainStream(t, provider, model.Request{Model: "gpt-6.1-sol", Reasoning: "high", Messages: []model.Message{{Role: "user", Text: "length-q1"}}})
	if first.text != "" || first.reasoning != "openai-reason-cut" || len(first.calls) != 0 {
		t.Fatalf("first = %+v", first)
	}
	_ = drainStream(t, provider, model.Request{
		Model:     "gpt-6.1-sol",
		Reasoning: "high",
		Messages: []model.Message{
			{Role: "user", Text: "length-q1"},
			{Role: "assistant", Reasoning: "openai-reason-cut"},
			{Role: "user", Text: "length-q2"},
		},
	})
	items := decodeInputItems(t, requestBody().body)
	if len(items) != 2 {
		t.Fatalf("replayed items = %d, want 2 (user + user): %s", len(items), items)
	}
	for _, item := range items {
		if strings.Contains(string(item), `"reasoning"`) {
			t.Fatalf("dangling reasoning item replayed: %s", items)
		}
	}
}
