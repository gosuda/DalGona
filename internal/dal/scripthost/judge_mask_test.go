package scripthost_test

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/decide"
	"github.com/gosuda/dalgona/internal/dal/script"
	"github.com/gosuda/dalgona/internal/dal/scripthost"
)

type failingJudge struct{ err error }

func (j failingJudge) Ask(context.Context, jsontext.Value, map[string]decide.Question) (decide.Result, error) {
	return decide.Result{}, j.err
}

func TestJudgeMasksFallbackBeforeReturnAndRecord(t *testing.T) {
	t.Parallel()
	const secret = "registered-judge-credential-98234"
	h, thread := judgeMaskThread(t, secret)
	fx := scripthost.NewEffects(thread, h.scripts)
	request := script.JudgeRequest{State: jsontext.Value(`"state"`), Questions: jsontext.Value(`{"ok":{"type":"noul"}}`)}
	slot := script.Slot{Run: "judge-mask", N: 1, Op: script.OpJudge, ArgsSHA: script.ArgsSHA(jsontext.Value(`{"state":"state","questions":{"ok":{"type":"noul"}},"model":""}`))}
	live, err := fx.Judge(t.Context(), slot, request)
	if err != nil {
		t.Fatal(err)
	}
	if err = fx.Record(slot, live); err != nil {
		t.Fatal(err)
	}
	recorded, ok := fx.Lookup(slot.Run, slot.N)
	if !ok || !bytes.Equal(recorded.Result, live) {
		t.Fatal("recorded judge result differs from live result")
	}
	var result struct {
		Fallback string `json:"fallback"`
	}
	if err = json.Unmarshal(live, &result); err != nil {
		t.Fatal(err)
	}
	want, err := thread.MaskBytes([]byte("primary: rejected " + secret))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(result.Fallback, secret) || result.Fallback != string(want) {
		t.Fatal("judge fallback did not preserve the masked primary failure")
	}
}

func judgeMaskThread(t *testing.T, secret string) (*harness, *agent.Thread) {
	t.Helper()
	store, err := auth.Load(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = store.SetAPIKey("anthropic", secret); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, func(h *harness) { h.cfg.Auth = store })
	thread, err := h.host.Start(t.Context(), agent.ThreadSpec{Cwd: h.cwd})
	if err != nil {
		t.Fatal(err)
	}
	smol, err := newJudgeServer(t, nil).client(t.Context(), "smol", "")
	if err != nil {
		t.Fatal(err)
	}
	primary := failingJudge{err: errors.New("rejected " + secret)}
	h.scripts.Judge = func(context.Context, string, string) (decide.Client, error) {
		return decide.WithFallback(decide.Named{Model: "primary", Client: primary}, nil, decide.Named{Model: "smol", Client: smol}), nil
	}
	srcBlob, err := thread.PutBlob([]byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	if err = thread.Append(t.Context(),
		event.TurnStarted{TurnID: "turn-judge-mask"},
		event.UserMessage{TurnID: "turn-judge-mask", ItemID: "msg-1", Kind: string(agent.InputPrompt), Text: "judge", Verbatim: true},
		event.ScriptStarted{RunID: "judge-mask", SourceBlob: srcBlob, Entry: "judge", Args: jsontext.Value("null")},
	); err != nil {
		t.Fatal(err)
	}
	return h, thread
}
