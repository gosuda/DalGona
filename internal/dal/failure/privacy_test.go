package failure

import (
	"encoding/json/jsontext"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestFailureStepRejectsSensitiveArguments(t *testing.T) {
	token := "ghp_" + strings.Repeat("a", 36)
	for _, tc := range []struct{ tool, args, reason string }{
		{"search", `{"pattern":"` + token + `"}`, ReasonMaskedNotExact},
		{"exec", `{"command":"ls","justification":"contact user@example.org"}`, ReasonPrivateContent},
		{"todo", `{"items":[{"text":"check /home/alice/file"}]}`, ReasonPrivateContent},
		{"todo", `{"items":[{"text":"email user@example.org"}]}`, ReasonPrivateContent},
	} {
		step, err := BuildFailureStep(t.Context(), mapMasker{}, convertInput(tc.tool, tc.args))
		if err != nil {
			t.Fatal(err)
		}
		if step.Status != StatusUnavailable || step.Reason != tc.reason {
			t.Errorf("%s: status %q, reason %q", tc.tool, step.Status, step.Reason)
		}
	}
}

func TestReportRejectsSensitiveSuppliedStep(t *testing.T) {
	for _, tc := range []struct{ text, reason string }{
		{"sk-ant-api03-" + strings.Repeat("d", 24), ReasonMaskedNotExact},
		{"user@example.org", ReasonPrivateContent},
	} {
		step := buildTargetStep(t)
		step.Call.Arguments = jsontext.Value(`{"command":"echo ` + tc.text + `"}`)
		step.Steps[0].ToolCall.Arguments = step.Call.Arguments
		input := testInput()
		input.FailingStep = &step
		report := ReportText(buildOrFail(t, input, mapMasker{}))
		if strings.Contains(report, tc.text) || !strings.Contains(report, tc.reason) {
			t.Errorf("expected report to omit sensitive step with reason %q", tc.reason)
		}
	}
}

func TestCaptureRepairsInvalidUTF8(t *testing.T) {
	store := testStore(t, "dalgona", nil)
	input := testInput()
	input.Tool = "todo"
	input.Err = errors.New("open a\xff.go")
	input.Args = "a\xff.go"
	input.Output = "failed a\xff.go"
	record := captureRecord(t, store, input)
	stored, err := store.List(t.Context(), Query{ID: record.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != 1 || stored[0].Error != "open a\uFFFD.go" || stored[0].Args != "a\uFFFD.go" || stored[0].Output != "failed a\uFFFD.go" {
		t.Fatalf("stored records = %+v", stored)
	}
}

func TestCaptureDoesNotRestoreExpiredContent(t *testing.T) {
	store := testStore(t, "dalgona", nil)
	input := testInput()
	input.Time = time.Now().Add(-maxAge - time.Hour)
	expired := captureRecord(t, store, input)
	captureRecord(t, store, testInput())
	if _, err := store.List(t.Context(), Query{ID: expired.ID}); !errors.Is(err, ErrRecordNotFound) {
		t.Fatalf("expired record lookup: %v", err)
	}
	fresh := testInput()
	fresh.ID = expired.ID
	fresh.Err = errors.New("new failure")
	if got := captureRecord(t, store, fresh); got.Error != fresh.Err.Error() {
		t.Fatalf("expired error restored: %q", got.Error)
	}
}
