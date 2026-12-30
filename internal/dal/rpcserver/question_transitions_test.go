package rpcserver

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	asktool "github.com/gosuda/dalgona/internal/dal/tool/ask"
	"github.com/gosuda/dalgona/internal/dal/tool/exec"
)

type askTransition struct {
	Arguments jsontext.Value `json:"arguments"`
	Reply     jsontext.Value `json:"reply,omitempty"`
	Draft     jsontext.Value `json:"draft,omitempty"`
}

func readAskTransition(t *testing.T, name string) askTransition {
	t.Helper()
	raw, err := os.ReadFile("../tool/ask/testdata/transitions/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var fx askTransition
	if err := json.Unmarshal(raw, &fx, json.RejectUnknownMembers(true)); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if len(fx.Arguments) == 0 {
		t.Fatalf("%s has no arguments", name)
	}
	return fx
}

func loadReplyTransition(t *testing.T, name string) askTransition {
	t.Helper()
	fx := readAskTransition(t, name)
	if len(fx.Reply) == 0 || len(fx.Draft) > 0 {
		t.Fatalf("%s does not match the answered transition schema", name)
	}
	return fx
}

func loadPendingTransition(t *testing.T, name string) askTransition {
	t.Helper()
	fx := readAskTransition(t, name)
	if len(fx.Reply) > 0 || len(fx.Draft) > 0 {
		t.Fatalf("%s does not match the pending transition schema", name)
	}
	return fx
}

func awaitToolOutcome(t *testing.T, done <-chan toolOutcome) toolOutcome {
	t.Helper()
	synctest.Wait()
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatalf("ask failed: %+v", got)
		}
		return got
	default:
		t.Fatal("ask did not resolve")
	}
	return toolOutcome{}
}

func offeredIDWithDefaults(t *testing.T, window *rawWindow) jsontext.Value {
	t.Helper()
	id, offer := window.offer()
	if len(offer.Questions) != 2 || offer.Questions[0].Default == nil || offer.Questions[1].Default == nil {
		t.Fatalf("structured offer lost its defaults: %+v", offer.Questions)
	}
	if !slices.Equal(offer.Questions[0].Default.Picks, []string{"o2"}) || offer.Questions[1].Default.Text != "7" {
		t.Fatalf("structured offer defaults changed: %+v", offer.Questions)
	}
	return id
}

func runStructuredReplyTransition(t *testing.T, fixture, wantText, wantResolution, closure string) {
	t.Helper()
	fx := loadReplyTransition(t, fixture)
	r := prepareDalgonaRig(t, exec.New())
	synctest.Test(t, func(t *testing.T) {
		r.t = t
		r.openHost()
		ctx, thread := startWindowThread(t, r)
		window := askSubscriber(t, r, thread, structuredInit)
		done := startAskTool(ctx, thread, fx.Arguments)
		id := offeredIDWithDefaults(t, window)
		window.respond(id, string(fx.Reply))
		got := awaitToolOutcome(t, done)
		label := strings.TrimSuffix(fixture, ".json")
		if !got.result.OK || string(got.result.Output) != wantText || string(got.result.Resolution) != wantResolution {
			t.Fatalf("%s = %+v, want %q / %s", label, got.result, wantText, wantResolution)
		}
		requireNoDefaultApplied(t, string(got.result.Output), label)
		window.requireClosure(thread.ID(), id, closure)
		if openQuestions(t, thread) != 0 {
			t.Fatalf("%s question stayed open", label)
		}
	})
}

func requireNoDefaultApplied(t *testing.T, output, label string) {
	t.Helper()
	if strings.Contains(output, "Disk") || strings.Contains(output, "defaults") {
		t.Fatalf("%s applied a default: %s", label, output)
	}
}

func TestAskTransitionDismissalAppliesNoDefaults(t *testing.T) {
	t.Parallel()
	runStructuredReplyTransition(t, "dismissal.json", string(asktool.TextCancelled), string(asktool.ResolutionDismissed), "cancelled")
}

func TestAskTransitionSkipAppliesNoDefaults(t *testing.T) {
	t.Parallel()
	runStructuredReplyTransition(t, "skip.json", string(asktool.TextSkipped), string(asktool.ResolutionSkipped), "answered")
}

func requireTimeoutCorrection(t *testing.T, window *rawWindow, id jsontext.Value) {
	t.Helper()
	synctest.Wait()
	if len(window.warnings) != 1 {
		t.Fatalf("invalid draft gave %d warnings, want one correction", len(window.warnings))
	}
	warning := (<-window.warnings).Params
	if fieldOf(t, warning, "requestId") != strings.Trim(string(id), `"`) || bytes.Contains(warning, []byte("unsent-draft-note")) {
		t.Fatalf("correction warning is wrong or disclosing: %s", warning)
	}
}

func requireTimedOutDefaults(t *testing.T, got toolOutcome) {
	t.Helper()
	if !got.result.OK || got.result.Resolution != asktool.ResolutionTimedOut {
		t.Fatalf("timeout = %+v, want successful timed_out defaults", got.result)
	}
	checkModelDecisions(t, got.result.Output, modelDecisions{Outcome: "timed_out", Defaults: map[string]modelDecision{
		"q1": {Selected: []string{"Disk"}},
		"q2": {Text: "7"},
	}})
	output := string(got.result.Output)
	if strings.Contains(output, "unsent-draft-note") || strings.Contains(output, "Memory") || strings.Contains(output, `"answers"`) {
		t.Fatalf("timeout leaked answers or the unsent draft: %s", output)
	}
}

func TestAskTransitionTimeoutReturnsDefaultsOnly(t *testing.T) {
	t.Parallel()
	fx := readAskTransition(t, "timeout-defaults.json")
	if len(fx.Reply) > 0 || len(fx.Draft) == 0 {
		t.Fatal("timeout fixture does not match the timeout schema")
	}
	r := prepareDalgonaRig(t, exec.New())
	synctest.Test(t, func(t *testing.T) {
		r.t = t
		r.openHost()
		ctx, thread := startWindowThread(t, r)
		window := askSubscriber(t, r, thread, structuredInit)
		done := startAskTool(ctx, thread, fx.Arguments)
		id := offeredIDWithDefaults(t, window)
		window.respond(id, string(fx.Draft))
		requireTimeoutCorrection(t, window, id)
		if openQuestions(t, thread) != 1 {
			t.Fatal("rejected draft closed the question before expiry")
		}
		time.Sleep(5 * time.Minute)
		got := awaitToolOutcome(t, done)
		requireTimedOutDefaults(t, got)
		window.requireClosure(thread.ID(), id, "timedOut")
		time.Sleep(time.Second)
		synctest.Wait()
		if len(window.resolved) != 0 || openQuestions(t, thread) != 0 {
			t.Fatal("timed out question resolved again or stayed open")
		}
	})
}

func TestAskTransitionBasicOfferedLabelAnswer(t *testing.T) {
	t.Parallel()
	fx := loadReplyTransition(t, "basic-answer.json")
	r := prepareDalgonaRig(t, exec.New())
	synctest.Test(t, func(t *testing.T) {
		r.t = t
		r.openHost()
		ctx, thread := startWindowThread(t, r)
		window := askSubscriber(t, r, thread, "{}")
		done := startAskTool(ctx, thread, fx.Arguments)
		id, offer := window.offer()
		if len(offer.Questions) != 1 || offer.Questions[0].Default != nil {
			t.Fatalf("basic offer carries structured fields: %+v", offer.Questions)
		}
		window.respond(id, string(fx.Reply))
		got := awaitToolOutcome(t, done)
		if !got.result.OK || got.result.Resolution != asktool.ResolutionAnswered {
			t.Fatalf("basic answer = %+v, want successful answered", got.result)
		}
		checkModelDecisions(t, got.result.Output, modelDecisions{Outcome: "answered", Answers: map[string]modelDecision{
			"q1": {Selected: []string{"Disk"}},
		}})
		window.requireClosure(thread.ID(), id, "answered")
	})
}

func TestAskTransitionRefusalDeclinesWithoutDefaults(t *testing.T) {
	t.Parallel()
	fx := loadPendingTransition(t, "no-client.json")
	r := prepareDalgonaRig(t, exec.New())
	synctest.Test(t, func(t *testing.T) {
		r.t = t
		r.openHost()
		ctx, thread := startWindowThread(t, r)
		window := askSubscriber(t, r, thread, structuredInit)
		done := startAskTool(ctx, thread, fx.Arguments)
		id := offeredIDWithDefaults(t, window)
		if _, err := window.link.Write([]byte(`{"jsonrpc":"2.0","id":` + string(id) + `,"error":{"code":-32603,"message":"cannot show"}}` + "\n")); err != nil {
			t.Fatal(err)
		}
		got := awaitToolOutcome(t, done)
		if got.result.OK || string(got.result.Output) != asktool.TextNoClient || got.result.Resolution != asktool.ResolutionDeclined {
			t.Fatalf("refusal = %+v, want declined no-client text", got.result)
		}
		if strings.Contains(string(got.result.Output), "Disk") || strings.Contains(string(got.result.Output), "defaults") {
			t.Fatalf("refusal applied a default: %s", got.result.Output)
		}
		window.requireClosure(thread.ID(), id, "declined")
		if openQuestions(t, thread) != 0 {
			t.Fatal("refused question stayed open")
		}
	})
}

func TestAskTransitionInterruptAppliesNoDefaults(t *testing.T) {
	t.Parallel()
	fx := loadPendingTransition(t, "interrupt.json")
	r := prepareDalgonaRig(t, exec.New())
	synctest.Test(t, func(t *testing.T) {
		r.t = t
		r.openHost()
		ctx, thread := startWindowThread(t, r)
		askCtx, cancel := context.WithCancel(ctx)
		window := askSubscriber(t, r, thread, structuredInit)
		done := startAskTool(askCtx, thread, fx.Arguments)
		id := offeredIDWithDefaults(t, window)
		cancel()
		got := awaitToolOutcome(t, done)
		if got.result.OK || string(got.result.Output) != asktool.TextInterrupted || got.result.Resolution != asktool.ResolutionInterrupted {
			t.Fatalf("interrupt = %+v, want interrupted text", got.result)
		}
		if strings.Contains(string(got.result.Output), "Disk") || strings.Contains(string(got.result.Output), "defaults") {
			t.Fatalf("interrupt applied a default: %s", got.result.Output)
		}
		window.requireClosure(thread.ID(), id, "interrupted")
		if openQuestions(t, thread) != 0 {
			t.Fatal("interrupted question stayed open")
		}
	})
}
