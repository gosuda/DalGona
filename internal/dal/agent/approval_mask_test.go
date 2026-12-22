package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

func TestHumanDeclinesWhenApprovalMaskingFails(t *testing.T) {
	authHome := t.TempDir()
	store, err := auth.NewWithPatterns(t.Context(), authHome, []string{`token-[a-z0-9]{8,}`})
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, func(h *harness) {
		h.cfg.Auth = store
	})
	thread := h.start()
	updates := thread.Subscribe()
	defer thread.Unsubscribe(updates)
	breakAuthHome(t, authHome)
	w := &worker{t: thread}
	gc := gateCall{
		call:  event.ToolCall{ID: "call-edit", Name: "patch"},
		class: tool.ClassEdit,
		files: []tool.FileChange{{Path: "a.txt", PreSHA: "a", PostSHA: "b", Pre: []byte("token-abcdefgh1234\n"), Post: []byte("two\n")}},
	}
	v := w.human(t.Context(), gc, "req-edit")
	if v.decision != "decline" || v.reason != "declined: secret masking failed" {
		t.Fatalf("verdict = %+v, want decline with secret masking failed", v)
	}
	for drained := false; !drained; {
		select {
		case update := <-updates:
			if update.Kind == UpdateApproval {
				t.Fatalf("approval prompt offered after masking failed: %+v", update.Approval)
			}
		default:
			drained = true
		}
	}
}

func TestDenialAndSkipOutputsAreMasked(t *testing.T) {
	store, err := auth.NewWithPatterns(t.Context(), t.TempDir(), []string{`token-[a-z0-9]{8,}`})
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, func(h *harness) {
		h.cfg.Auth = store
	})
	thread := h.start()
	if err := thread.Append(t.Context(), event.TurnStarted{TurnID: "t"}, startedCall("call-skip", "read", "read", `{}`), startedCall("call-deny", "exec", "exec", `{}`)); err != nil {
		t.Fatal(err)
	}
	w := &worker{t: thread}
	reason := "not allowed: token-abcdefgh1234"
	if err := w.skip(t.Context(), []event.ToolCall{{ID: "call-skip", Name: "read"}}, reason); err != nil {
		t.Fatal(err)
	}
	if err := w.declineCall(t.Context(), event.ToolCall{ID: "call-deny", Name: "exec"}, "", verdict{decision: "decline", by: "rule", reason: reason}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"call-skip", "call-deny"} {
		output := completedOutputs(h.events(thread.ID()))[id].Output
		if strings.Contains(output, "token-abcdefgh1234") || !strings.Contains(output, "{{secret:") {
			t.Fatalf("%s output not masked: %q", id, output)
		}
	}
}

func TestDenialReasonIsMasked(t *testing.T) {
	store, err := auth.NewWithPatterns(t.Context(), t.TempDir(), []string{`token-[a-z0-9]{8,}`})
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, func(h *harness) {
		h.cfg.Auth = store
	})
	thread := h.start()
	if err := thread.Append(t.Context(), event.TurnStarted{TurnID: "t"}, startedCall("call-deny", "exec", "exec", `{}`)); err != nil {
		t.Fatal(err)
	}
	w := &worker{t: thread}
	reason := "not allowed: token-abcdefgh1234"
	if err := w.declineCall(t.Context(), event.ToolCall{ID: "call-deny", Name: "exec"}, "", verdict{decision: "decline", by: "rule", reason: reason}); err != nil {
		t.Fatal(err)
	}
	for _, item := range h.events(thread.ID()) {
		if resolved, ok := item.Event.(event.ApprovalResolved); ok && resolved.Reason != "" {
			if strings.Contains(resolved.Reason, "token-abcdefgh1234") || !strings.Contains(resolved.Reason, "{{secret:") {
				t.Fatalf("resolved reason not masked: %q", resolved.Reason)
			}
		}
	}
}

func TestInBandDenialReasonIsMasked(t *testing.T) {
	store, err := auth.NewWithPatterns(t.Context(), t.TempDir(), []string{`token-[a-z0-9]{8,}`})
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, func(h *harness) {
		h.cfg.Auth = store
	})
	thread := h.start()
	if err := thread.Append(t.Context(), event.TurnStarted{TurnID: "t"}); err != nil {
		t.Fatal(err)
	}
	w := &worker{t: thread, turnID: "t", inBand: newInBandCalls()}
	reason := "not allowed: token-abcdefgh1234"
	denial := inBandDenial{text: "exec", verdict: verdict{decision: "decline", by: "rule", reason: reason}}
	if _, err := w.denyInBand(t.Context(), event.ToolCall{ID: "call-deny", Name: "exec", Args: jsontext.Value(`{}`)}, "req-1", denial); err != nil {
		t.Fatal(err)
	}
	for _, item := range h.events(thread.ID()) {
		text, ok := maskedDenialText(item)
		if !ok {
			continue
		}
		if strings.Contains(text, "token-abcdefgh1234") || !strings.Contains(text, "{{secret:") {
			t.Fatalf("inband denial not masked: %q", text)
		}
	}
}

func maskedDenialText(item event.Seqd) (string, bool) {
	var text string
	switch value := item.Event.(type) {
	case event.ApprovalResolved:
		text = value.Reason
	case event.ToolCompleted:
		text = value.Output
	default:
		return "", false
	}
	return text, text != ""
}

func largeInBandExec(t *testing.T) (*harness, *worker, event.ToolCall) {
	t.Helper()
	store, err := auth.NewWithPatterns(t.Context(), t.TempDir(), []string{`token-[a-z0-9]{8,}`})
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, func(h *harness) { h.cfg.Auth = store })
	thread := h.start()
	if err = thread.Append(t.Context(), event.TurnStarted{TurnID: "t"}); err != nil {
		t.Fatal(err)
	}
	w := &worker{t: thread, turnID: "t", inBand: newInBandCalls()}
	args := jsontext.Value(`{"command":"token-\u0061bcdefgh1234 ` + strings.Repeat("x", 70<<10) + `" }`)
	return h, w, event.ToolCall{ID: "call-exec", Name: "exec", Args: args}
}

func TestInBandDeniedCoverMasksBlob(t *testing.T) {
	h, w, call := largeInBandExec(t)
	sum := sha256.Sum256(call.Args)
	reason := "not allowed: token-abcdefgh1234"
	denial := inBandDenial{text: "exec", verdict: verdict{decision: "decline", by: "rule", reason: reason}}
	if _, err := w.denyInBand(t.Context(), call, "req-1", denial); err != nil {
		t.Fatal(err)
	}
	call.Resolved = true
	if err := w.journalAssistant(t.Context(), &reply{itemID: "reply", calls: []event.ToolCall{call}}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.journal.Blob(hex.EncodeToString(sum[:])); err == nil {
		t.Fatal("resolved reply wrote unmasked arguments")
	}
	requireMaskedExecBlob(t, h, coverCall(t, h.events(w.t.ID()), call.ID).ArgsBlob)
}

func TestInBandAcceptedMasksStartedBlob(t *testing.T) {
	h, w, call := largeInBandExec(t)
	input := string(call.Args)
	if err := w.journalCover(t.Context(), call); err != nil {
		t.Fatal(err)
	}
	p := &prepared{call: call, class: tool.ClassExec, args: call.Args, verdict: verdict{allow: true}}
	if err := w.start(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	if string(p.toolCall().Args) != input {
		t.Fatal("masking changed execution input")
	}
	items := h.events(w.t.ID())
	requireMaskedExecBlob(t, h, coverCall(t, items, call.ID).ArgsBlob)
	requireMaskedExecBlob(t, h, journaledStart(t, items, call.ID).ArgsBlob)
}

func requireMaskedExecBlob(t *testing.T, h *harness, blob *event.BlobRef) {
	t.Helper()
	if blob == nil {
		t.Fatal("missing argument blob")
	}
	stored, err := h.journal.Blob(blob.Blob)
	if err != nil {
		t.Fatal(err)
	}
	if !jsontext.Value(stored).IsValid() || !strings.Contains(string(stored), strings.Repeat("x", 70<<10)) || strings.Contains(string(stored), "token-") {
		t.Fatal("expected valid masked arguments with intact filler")
	}
}

func TestPostStartMasksRecipientAndText(t *testing.T) {
	t.Parallel()
	store, err := auth.NewWithPatterns(t.Context(), t.TempDir(), []string{`token-[a-z0-9]{8,}`})
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, func(h *harness) { h.cfg.Auth = store })
	w := worker{t: h.start(), turnID: "turn"}
	const input = `{"text":"token-abcdefgh1234","to":"token-\u0061bcdefgh9876"}`
	p := &prepared{call: event.ToolCall{ID: "post", Name: postToolName}, class: tool.ClassAgent, args: jsontext.Value(input)}
	started, err := w.started(p, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(started.Args), "token-") || strings.Count(string(started.Args), "{{secret:") != 2 {
		t.Fatal("post start did not mask both recipient and text")
	}
	if string(p.toolCall().Args) != input {
		t.Fatal("masking changed post execution input")
	}
}
