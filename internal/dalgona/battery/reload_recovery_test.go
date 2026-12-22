package battery_test

import (
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/app"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dalgona/battery"
)

func TestCancelledReconnectStillPublishesStoppedServers(t *testing.T) {
	server := buildMCPServer(t)
	home, _ := trustEnv(t, "")
	if err := config.WriteSettings(home, config.SettingEdit{
		Key: "mcp_servers.fix", Value: map[string]any{"command": server},
	}); err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	cfg, err := config.Load(config.ProductDalgona, cwd, config.Flags{})
	if err != nil {
		t.Fatal(err)
	}
	d := &battery.Daemon{}
	extra := loadDaemon(t, d, cfg)
	if !hasToolName(batteryTools(t, extra, cwd), "fix__echo") {
		t.Fatal("configured MCP tool is absent")
	}
	before := extra.ToolsGeneration()
	if err := config.WriteSettings(home,
		config.SettingEdit{Key: "mcp_servers.fix"},
		config.SettingEdit{Key: "mcp_servers.other", Value: map[string]any{"command": server}},
	); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := d.ReconnectUserMCP(ctx, []string{"other"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("reconnect error = %v, want context.Canceled", err)
	}
	if extra.ToolsGeneration() == before {
		t.Fatal("tools generation did not advance after a removed server stopped")
	}
	if hasToolName(batteryTools(t, extra, cwd), "fix__echo") {
		t.Fatal("removed MCP tool is still offered")
	}
}

func TestCancelledReconnectStillRealignsWorkspaceServers(t *testing.T) {
	server := buildMCPServer(t)
	fixture := newTrustFixture(t, server)
	d := sightedDaemon(&approvalSight{decision: battery.TrustAccept, wantServer: server})
	extra := loadDaemon(t, d, fixture.cfg)
	requireWorkspaceEcho(t, extra, fixture.cwd)
	if err := os.Remove(filepath.Join(fixture.cwd, ".mcp.json")); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteSettings(fixture.dalHome, config.SettingEdit{
		Key: "mcp_servers.other", Value: map[string]any{"command": server},
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := d.ReconnectUserMCP(ctx, []string{"other"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("reconnect error = %v, want context.Canceled", err)
	}
	requireNoWorkspaceEcho(t, extra, fixture.cwd)
}

func TestWorkspaceServersAppearAfterBrokenMCPFileIsFixed(t *testing.T) {
	server := buildMCPServer(t)
	fixture := newTrustFixture(t, server)
	sight := &approvalSight{decision: battery.TrustAccept, wantServer: server}
	submit := recoverySubmitter(t, fixture, sightedDaemon(sight))
	if err := os.WriteFile(filepath.Join(fixture.cwd, ".mcp.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	submit("before", false)
	if sight.calls != 0 {
		t.Fatalf("approver calls = %d, want none for a broken file", sight.calls)
	}
	writeWorkspaceMCP(t, fixture.cwd, server)
	submit("after", true)
	if sight.calls != 1 || !sight.single {
		t.Fatalf("approver calls = %d, single = %v, want one prompt after the fix", sight.calls, sight.single)
	}
	requireOneStart(t, fixture.startLog)
}

func recoveryModel(t *testing.T, requests chan<- map[string]bool) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			_, _ = io.WriteString(w, `{"data":[{"id":"probe"}]}`)
			return
		}
		if r.URL.Path != "/responses" {
			http.NotFound(w, r)
			return
		}
		var request struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		}
		if err := json.UnmarshalRead(r.Body, &request); err != nil {
			t.Error(err)
			return
		}
		names := make(map[string]bool, len(request.Tools))
		for _, item := range request.Tools {
			names[item.Name] = true
		}
		select {
		case requests <- names:
		default:
			t.Error("unexpected extra model request")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n")
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func recoverySubmitter(t *testing.T, fixture trustFixture, daemon *battery.Daemon) func(string, bool) {
	t.Helper()
	requests := make(chan map[string]bool, 2)
	url := recoveryModel(t, requests)
	t.Setenv("RECOVERY_KEY", "probe-key")
	configTOML := "tool_mode = \"normal\"\n[discovery]\nsources = [\"claude\"]\n[providers.local]\nwire = \"openai-responses\"\nbase_url = \"" + url + "\"\napi_key_env = \"RECOVERY_KEY\"\n"
	if err := os.WriteFile(filepath.Join(fixture.dalHome, "config.toml"), []byte(configTOML), 0o600); err != nil {
		t.Fatal(err)
	}
	host, closeHost, err := app.NewHost(t.Context(), app.Options{Product: config.ProductDalgona, Cwd: fixture.cwd, Batteries: daemon.Load})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeHost() })
	thread, err := host.Start(t.Context(), agent.ThreadSpec{Cwd: fixture.cwd, Model: "local/probe", Approval: config.ApprovalYolo})
	if err != nil {
		t.Fatal(err)
	}
	updates := thread.Subscribe()
	t.Cleanup(func() { thread.Unsubscribe(updates) })
	return func(text string, wantEcho bool) {
		t.Helper()
		submitRecoveryTurn(t, thread, updates, text)
		select {
		case names := <-requests:
			if !names["read"] || names["wsfix__echo"] != wantEcho {
				t.Fatalf("%s: tools = %v, want read and workspace echo=%v", text, names, wantEcho)
			}
		default:
			t.Fatal("no model request")
		}
	}
}

func submitRecoveryTurn(t *testing.T, thread *agent.Thread, updates <-chan agent.Update, text string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if err := thread.Submit(ctx, agent.Input{Text: text}); err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case update := <-updates:
			done, ok := update.Event.(event.TurnCompleted)
			if !ok {
				continue
			}
			if done.Status != "completed" {
				t.Fatalf("turn status = %q, error = %v", done.Status, done.Error)
			}
			return
		}
	}
}
