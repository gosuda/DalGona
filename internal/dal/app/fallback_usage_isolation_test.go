package app

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestAppFallbackNeverAttributesFailedAnthropicStartUsageToFallbackReply(t *testing.T) {
	clearProviderKeys(t)
	for _, fallbackTokens := range []int{0, 7} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/primary/models":
				_, _ = io.WriteString(w, `{"data":[{"id":"claude-m1"}],"has_more":false}`)
			case "/fallback/models":
				_, _ = io.WriteString(w, `{"data":[{"id":"chat-m2"}]}`)
			case "/primary/messages":
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w,
					"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":100}}}\n\n"+
						"event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\",\"code\":\"529\",\"message\":\"overloaded\"}}\n\n",
				)
			case "/fallback/chat/completions":
				w.Header().Set("Content-Type", "text/event-stream")
				if fallbackTokens == 0 {
					_, _ = io.WriteString(w,
						"data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"from b\"},\"finish_reason\":\"stop\"}],\"usage\":null}\n\ndata: [DONE]\n\n",
					)
					return
				}
				_, _ = io.WriteString(w,
					"data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"from b\"},\"finish_reason\":\"stop\"}]}\n\n"+
						"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":7,\"completion_tokens\":0}}\n\ndata: [DONE]\n\n",
				)
			default:
				http.NotFound(w, r)
			}
		}))
		runAppFallbackUsageCase(t, srv, fallbackTokens)
		srv.Close()
	}
}

func runAppFallbackUsageCase(t *testing.T, srv *httptest.Server, wantFallbackInput int) {
	t.Helper()
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("DAL_HOME", home)
	cfgBody := `
preset = "fb-clean"
tool_mode = "normal"

[presets.fb-clean]
default = "primary/claude-m1"
fallbacks = ["fallback/chat-m2"]

[providers.primary]
wire = "anthropic-messages"
base_url = "` + srv.URL + `/primary"

[providers.fallback]
wire = "chat-completions"
base_url = "` + srv.URL + `/fallback"

[models."primary/claude-m1"]
input_usd_per_mtok = 100.0
output_usd_per_mtok = 100.0

[models."fallback/chat-m2"]
input_usd_per_mtok = 10.0
output_usd_per_mtok = 10.0
`
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(cfgBody), 0o600); err != nil {
		t.Fatal(err)
	}
	host, closeHost, err := NewHost(t.Context(), Options{Product: config.ProductDal, Cwd: cwd})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = closeHost() }()
	seedSlots(host.Auth(), "primary", "sk-prim")
	seedSlots(host.Auth(), "fallback", "sk-fb")

	thread, err := host.Start(t.Context(), agent.ThreadSpec{Cwd: cwd, Model: "primary/claude-m1", Approval: config.ApprovalYolo})
	if err != nil {
		t.Fatal(err)
	}
	updates := thread.Subscribe()
	defer thread.Unsubscribe(updates)
	if err = thread.Submit(t.Context(), agent.Input{Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	awaitTurnCompleted(t, updates)
	records, _, err := thread.Records()
	if err != nil {
		t.Fatal(err)
	}
	assertAssistantAndSpendClean(t, records, host.Config(), thread.ID(), wantFallbackInput)
}

func lastAssistantMessage(records []event.Seqd) *event.AssistantMessage {
	var assistant *event.AssistantMessage
	for _, rec := range records {
		if msg, ok := rec.Event.(event.AssistantMessage); ok {
			copyMsg := msg
			assistant = &copyMsg
		}
	}
	return assistant
}

func assertAssistantAndSpendClean(t *testing.T, records []event.Seqd, cfg config.Config, threadID string, wantInput int) {
	t.Helper()
	assistant := lastAssistantMessage(records)
	if assistant == nil || assistant.Model != "fallback/chat-m2" || assistant.Usage.Input != wantInput {
		t.Fatalf("assistant record = %+v, want fallback/chat-m2 with input %d", assistant, wantInput)
	}
	sess := agent.SummarizeSessionEvents(records, records[len(records)-1].Seq)
	ledger := agent.ReduceSpend(map[string]*agent.CachedSessionSpend{threadID: sess}, cfg, threadID)
	assertFallbackSpendLedger(t, ledger, wantInput)
}

func assertFallbackSpendLedger(t *testing.T, ledger agent.SpendLedger, wantInput int) {
	t.Helper()
	if wantInput == 0 {
		if len(ledger.Models) != 0 || ledger.TotalMicros != 0 {
			t.Fatalf("ledger = %+v, want zero spend when fallback reported no usage", ledger)
		}
		return
	}
	if len(ledger.Models) != 1 || ledger.Models[0].Provider != "fallback" {
		t.Fatalf("ledger = %+v, want single fallback row", ledger)
	}
	if ledger.Models[0].InputTokens != int64(wantInput) || ledger.TotalMicros != int64(wantInput*10) {
		t.Fatalf("ledger = %+v, want %d input tokens", ledger, wantInput)
	}
}
