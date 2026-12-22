package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

type secretDenialHook struct{ baseExtension }

func (secretDenialHook) ToolCall(context.Context, tool.Call) (HookVerdict, error) {
	return HookVerdict{Decision: HookDeny, By: "hook:policy", Reason: "blocked token-abcdefgh1234"}, nil
}

func TestHookDenialReasonIsMasked(t *testing.T) {
	store, err := auth.NewWithPatterns(t.Context(), t.TempDir(), []string{`token-[a-z0-9]{8,}`})
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.cfg.Auth = store
		h.cfg.Extension = func(*Thread) Extension { return secretDenialHook{} }
	})
	events := runCalls(t, h, call{id: "x", name: "exec", args: `{"command":"echo hi"}`})
	resolved := resolutions(events)["x"]
	if resolved.Decision != "decline" || resolved.By != "hook:policy" || !strings.HasPrefix(resolved.Reason, "blocked {{secret:") || strings.Contains(resolved.Reason, "token-abcdefgh1234") {
		t.Fatalf("expected masked hook denial, got %+v", resolved)
	}
}
