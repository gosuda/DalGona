package event_test

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"reflect"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
)

func TestTurnEndingRoundTrip(t *testing.T) {
	t.Parallel()
	original := event.TurnEnding{
		Pick:      event.TurnEffort{TurnID: "t1", Effort: "high", Model: "openai/gpt-test", Auto: true},
		Status:    "interrupted",
		Error:     "",
		Operation: "",
	}
	raw, err := event.Encode(original)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := event.Decode(raw)
	if err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	if !reflect.DeepEqual(decoded, original) {
		t.Fatalf("decoded = %#v, want %#v", decoded, original)
	}
	fields := map[string]jsontext.Value{}
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"turn_id", "effort", "model", "auto", "ending_status"} {
		if _, ok := fields[name]; !ok {
			t.Fatalf("%s is missing from %s", name, raw)
		}
	}
	for _, name := range []string{"ending_error", "ending_operation"} {
		if _, ok := fields[name]; ok {
			t.Fatalf("%s carries an empty optional member: %s", name, raw)
		}
	}
}

func TestDecodeTurnEffortIgnoresMissingEnding(t *testing.T) {
	t.Parallel()
	decoded, err := event.Decode([]byte(`{"type":"turn.effort","turn_id":"t1","effort":"low"}`))
	if err != nil {
		t.Fatal(err)
	}
	if pick, ok := decoded.(event.TurnEffort); !ok || pick.Effort != "low" {
		t.Fatalf("decoded = %#v", decoded)
	}
}

func TestFoldRejectsTurnEndingOutsideATurn(t *testing.T) {
	t.Parallel()
	state := event.State{}
	if err := state.Apply(1, event.TurnEnding{Pick: event.TurnEffort{TurnID: "t1"}, Status: "interrupted"}); err == nil {
		t.Fatal("out-of-turn ending accepted")
	}
}

func TestDecodeRejectsInvalidTurnEnding(t *testing.T) {
	t.Parallel()
	for _, raw := range []jsontext.Value{
		jsontext.Value(`{"type":"turn.effort","turn_id":"t1","effort":"","ending_status":"completed"}`),
		jsontext.Value(`{"type":"turn.effort","turn_id":"t1","effort":"","ending_status":"failed","ending_operation":"` + strings.Repeat("o", event.MaxOperationBytes+1) + `"}`),
	} {
		if _, err := event.Decode(raw); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}
