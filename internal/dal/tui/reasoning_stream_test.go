package tui

import (
	"encoding/json/jsontext"
	"strings"
	"testing"
)

func TestReasoningSplitControlStaysPending(t *testing.T) {
	t.Parallel()
	settles := map[string]func(*testing.T, model) model{
		"item completed": func(t *testing.T, m model) model {
			return notifyItem(t, m, "item/completed", `{"type":"reasoning","id":"r1","status":"completed"}`)
		},
		"answer starts": func(t *testing.T, m model) model {
			params := []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"a1","delta":"ok"}`)
			return rawUpdate(t, m, newNotification("item/agentMessage/delta", params))
		},
	}
	for name, settle := range settles {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := verbosityModel(t, "medium")
			m = feedReasoningDeltas(t, m, "x\x1b[3", "1mred")
			if got := liveFreeText(m); got != "xred" {
				t.Fatalf("live row = %q, want xred", got)
			}
			m = settle(t, m)
			review := entryText(t, m, fixtureItemKey("r1"))
			if !strings.Contains(review, "xred") || strings.Contains(review, "1m") || strings.Contains(review, "\x1b") {
				t.Fatalf("settled Thinking leaked an escape fragment:\n%q", review)
			}
		})
	}
}

func feedReasoningDeltas(t *testing.T, m model, deltas ...string) model {
	t.Helper()
	for _, delta := range deltas {
		quoted, err := jsontext.AppendQuote(nil, delta)
		if err != nil {
			t.Fatal(err)
		}
		params := []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"r1","delta":` + string(quoted) + `}`)
		m = rawUpdate(t, m, newNotification("item/reasoning/textDelta", params))
	}
	return m
}
