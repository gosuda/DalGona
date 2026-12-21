package orchestrate_test

import (
	"encoding/json/jsontext"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	corescript "github.com/gosuda/dalgona/internal/dal/script"
	"github.com/gosuda/dalgona/internal/dalgona/orchestrate"
)

func TestOrchestrateRecoveryPreservesRecordedRecipeFailure(t *testing.T) {
	t.Parallel()
	h := newHostHarness(t)
	thread, err := h.host.Start(t.Context(), agent.ThreadSpec{Cwd: h.cwd})
	if err != nil {
		t.Fatal(err)
	}
	srcBlob, err := thread.PutBlob([]byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	turnID := "turn-recipe-fail"
	runID := "run-recipe-fail"
	if err = thread.Append(t.Context(),
		event.TurnStarted{TurnID: turnID},
		event.UserMessage{TurnID: turnID, ItemID: "msg-1", Kind: string(agent.InputPrompt), Text: "run boost", Verbatim: true},
		event.ScriptStarted{RunID: runID, SourceBlob: srcBlob, Entry: "boost", Args: jsontext.Value("null")},
		event.ScriptCompleted{RunID: runID, OK: false, Status: string(corescript.StatusFailed), Error: "orchestrate node failed"},
	); err != nil {
		t.Fatal(err)
	}
	ext := orchestrate.NewExtension(h.scripts)(thread)
	rec, ok := ext.(agent.ExternalTurnResumer)
	if !ok {
		t.Fatal("orchestrate extension does not implement ExternalTurnResumer")
	}
	matched, err := rec.MatchExternalTurn(t.Context(), turnID)
	if err != nil || !matched {
		t.Fatalf("MatchExternalTurn = (%v, %v), want (true, nil)", matched, err)
	}
	resumeErr := rec.ResumeExternalTurn(t.Context())
	if resumeErr == nil || !strings.Contains(resumeErr.Error(), "orchestrate node failed") {
		t.Fatalf("ResumeExternalTurn = %v, want recorded failure error", resumeErr)
	}
}

func TestOrchestrateRecoveryInterruptsCrashedPluginTurnsWithoutModel(t *testing.T) {
	t.Parallel()
	for prompt, suffix := range map[string]string{"dalgona command echo-cmd": "/command/echo-cmd", "dalgona session_start thread": "/session_start/hook:start.star:start"} {
		t.Run(prompt, func(t *testing.T) {
			t.Parallel()
			assertCrashedPluginTurnInterrupted(t, prompt, suffix)
		})
	}
}

func TestOrchestrateRecoveryResumesBetweenSessionStartHooks(t *testing.T) {
	t.Parallel()
	configure := func(h *hostHarness) {
		h.scripts.Plugins = loadPlugins(t, map[string]string{"a.star": startRecordHook, "b.star": startRecordHook})
	}
	crashed := newHostHarness(t, configure)
	thread, err := crashed.host.Start(t.Context(), agent.ThreadSpec{Cwd: crashed.cwd})
	if err != nil {
		t.Fatal(err)
	}
	srcBlob, err := thread.PutBlob([]byte(startRecordHook))
	if err != nil {
		t.Fatal(err)
	}
	turnID := "turn-between-hooks"
	prefix := thread.ID() + "/session_start/hook:"
	first := prefix + "a.star:opened"
	if err = thread.Append(t.Context(),
		event.TurnStarted{TurnID: turnID},
		event.UserMessage{TurnID: turnID, ItemID: "msg-1", Kind: string(agent.InputPrompt), Text: "dalgona session_start " + thread.ID(), Verbatim: true},
		event.ScriptStarted{RunID: first, SourceBlob: srcBlob, Entry: "plugins/a.star", Args: jsontext.Value(`{"thread":"` + thread.ID() + `"}`)},
		event.ScriptCompleted{RunID: first, OK: true, Status: string(corescript.StatusCompleted), Value: jsontext.Value("null")},
	); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	copyHome(t, crashed.home, home)
	revived := newHostHarness(t, configure, func(h *hostHarness) { h.cwd, h.cfg.Config.Cwd = crashed.cwd, crashed.cwd })
	revived.open(home)
	if err = revived.host.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	resumed, err := revived.host.Resume(t.Context(), thread.ID())
	if err != nil {
		t.Fatal(err)
	}
	assertSessionHooksCompleted(t, revived.idle(resumed), prefix)
}

func assertSessionHooksCompleted(t *testing.T, events []event.Seqd, prefix string) {
	t.Helper()
	_, turn := workflowOutcome(events)
	var completed []string
	for _, item := range events {
		if done, ok := item.Event.(event.ScriptCompleted); ok && done.OK {
			completed = append(completed, done.RunID)
		}
	}
	if turn.Status != "completed" || len(completed) != 2 || completed[0] != prefix+"a.star:opened" || completed[1] != prefix+"b.star:opened" {
		t.Fatalf("recovered turn = %+v, completed hooks = %v, want a then b exactly once", turn, completed)
	}
}

func TestOrchestrateRecoveryCompletesHookNamedCommand(t *testing.T) {
	t.Parallel()
	h := newHostHarness(t)
	thread, err := h.host.Start(t.Context(), agent.ThreadSpec{Cwd: h.cwd})
	if err != nil {
		t.Fatal(err)
	}
	srcBlob, err := thread.PutBlob([]byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	turnID := "turn-hook-named-command"
	runID := thread.ID() + "/command/hook:report"
	if err = thread.Append(t.Context(),
		event.TurnStarted{TurnID: turnID},
		event.UserMessage{TurnID: turnID, ItemID: "msg-1", Kind: string(agent.InputPrompt), Text: "dalgona command hook:report", Verbatim: true},
		event.ScriptStarted{RunID: runID, SourceBlob: srcBlob, Entry: "plugins/report.star", Args: jsontext.Value(`""`)},
		event.ScriptCompleted{RunID: runID, OK: true, Status: string(corescript.StatusCompleted), Value: jsontext.Value("null")},
	); err != nil {
		t.Fatal(err)
	}
	rec, ok := orchestrate.NewExtension(h.scripts)(thread).(agent.ExternalTurnResumer)
	if !ok {
		t.Fatal("orchestrate extension does not implement ExternalTurnResumer")
	}
	if err = rec.ResumeExternalTurn(t.Context()); err != nil {
		t.Fatalf("completed hook:report command recovered as %v", err)
	}
}

func TestOrchestrateRecoveryInterruptsMissingOwnerAfterTurnEnd(t *testing.T) {
	t.Parallel()
	for _, prompt := range []string{"dalgona command echo-cmd", "run boost"} {
		t.Run(prompt, func(t *testing.T) {
			t.Parallel()
			crashed := newHostHarness(t)
			thread, err := crashed.host.Start(t.Context(), agent.ThreadSpec{Cwd: crashed.cwd})
			if err != nil {
				t.Fatal(err)
			}
			srcBlob, err := thread.PutBlob([]byte("{}"))
			if err != nil {
				t.Fatal(err)
			}
			turnID := "turn-before-owner"
			hookID := turnID + "/turn_end/hook:end.star:end"
			if err = thread.Append(t.Context(),
				event.TurnStarted{TurnID: turnID},
				event.UserMessage{TurnID: turnID, ItemID: "msg-1", Kind: string(agent.InputPrompt), Text: prompt, Verbatim: true},
				event.ScriptStarted{RunID: hookID, SourceBlob: srcBlob, Entry: "plugins/end.star", Args: jsontext.Value("{}")},
				event.ScriptCompleted{RunID: hookID, OK: true, Status: string(corescript.StatusCompleted), Value: jsontext.Value("null")},
			); err != nil {
				t.Fatal(err)
			}
			assertRecoveredTurnInterrupted(t, crashed, thread, turnID)
		})
	}
}

func assertCrashedPluginTurnInterrupted(t *testing.T, prompt, suffix string) {
	t.Helper()
	crashed := newHostHarness(t)
	thread, err := crashed.host.Start(t.Context(), agent.ThreadSpec{Cwd: crashed.cwd})
	if err != nil {
		t.Fatal(err)
	}
	srcBlob, err := thread.PutBlob([]byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	turnID := "turn-plugin-crash"
	runID := thread.ID() + suffix
	hookID := runID + "/call/tool_call/hook:check.star:check"
	if err = thread.Append(t.Context(),
		event.TurnStarted{TurnID: turnID},
		event.UserMessage{TurnID: turnID, ItemID: "msg-1", Kind: string(agent.InputPrompt), Text: prompt, Verbatim: true},
		event.ScriptStarted{RunID: runID, SourceBlob: srcBlob, Entry: "echo-cmd", Args: jsontext.Value("null")},
		event.ScriptStarted{RunID: hookID, SourceBlob: srcBlob, Entry: "check", Args: jsontext.Value("null")},
		event.ScriptCompleted{RunID: hookID, OK: true, Status: string(corescript.StatusCompleted), Value: jsontext.Value("null")},
	); err != nil {
		t.Fatal(err)
	}
	assertRecoveredTurnInterrupted(t, crashed, thread, turnID)
}

func assertRecoveredTurnInterrupted(t *testing.T, crashed *hostHarness, thread *agent.Thread, turnID string) {
	t.Helper()
	home := t.TempDir()
	copyHome(t, crashed.home, home)
	revived := newHostHarness(t, func(h *hostHarness) { h.cwd, h.cfg.Config.Cwd = crashed.cwd, crashed.cwd })
	revived.open(home)
	if err := revived.host.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	resumed, err := revived.host.Resume(t.Context(), thread.ID())
	if err != nil {
		t.Fatal(err)
	}
	events := revived.idle(resumed)
	if body := revived.model.body(0); body != "" {
		t.Fatalf("recovered plugin turn called the model with %s", body)
	}
	_, turn := workflowOutcome(events)
	if turn.TurnID != turnID || turn.Status != "interrupted" {
		t.Fatalf("recovered turn = %+v, want %s interrupted", turn, turnID)
	}
}
