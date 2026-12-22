package agent

import (
	"encoding/json/jsontext"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	model "github.com/gosuda/dalgona/llm"
)

func coverCall(t *testing.T, items []event.Seqd, id string) event.ToolCall {
	t.Helper()
	for _, item := range items {
		if message, ok := item.Event.(event.AssistantMessage); ok {
			for _, call := range message.ToolCalls {
				if call.ID == id {
					return call
				}
			}
		}
	}
	t.Fatalf("no journaled cover for call %s", id)
	return event.ToolCall{}
}

func TestInBandLargeArgsJournalAsBlob(t *testing.T) {
	t.Parallel()
	h, thread, w := inBandHarness(t)
	args := `{"content":"` + strings.Repeat("x", 70<<10) + `"}`
	completed, err := w.inBandEvents(t.Context(), model.ToolCall{ID: "c1", Name: "durable", Args: jsontext.Value(args)})
	if err != nil {
		t.Fatalf("in-band call with %d argument bytes: %v", len(args), err)
	}
	if !completed.OK {
		t.Fatalf("completion = %+v, want the tool to run", completed)
	}
	call := coverCall(t, h.events(thread.ID()), "c1")
	if call.ArgsBlob == nil || call.ArgsBlob.Bytes != int64(len(args)) || len(call.Args) != 0 {
		t.Fatalf("cover args = %d inline bytes, blob %+v, want a %d byte blob reference", len(call.Args), call.ArgsBlob, len(args))
	}
	stored, err := h.journal.Blob(call.ArgsBlob.Blob)
	if err != nil || string(stored) != args {
		t.Fatalf("stored blob = %d bytes, err %v, want the original arguments", len(stored), err)
	}
}

func TestInBandEmptyArgsJournalAsEmptyObject(t *testing.T) {
	t.Parallel()
	h, thread, w := inBandHarness(t)
	if _, err := w.inBandEvents(t.Context(), model.ToolCall{ID: "c1", Name: "durable"}); err != nil {
		t.Fatalf("in-band call with empty arguments: %v", err)
	}
	if call := coverCall(t, h.events(thread.ID()), "c1"); string(call.Args) != "{}" || call.ArgsBlob != nil {
		t.Fatalf("cover args = %q, blob %+v, want {}", call.Args, call.ArgsBlob)
	}
}
