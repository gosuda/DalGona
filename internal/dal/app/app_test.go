package app

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/auth/oauth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/script"
	"github.com/gosuda/dalgona/internal/dal/scripthost"
	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dal/tool/snapshot"
	model "github.com/gosuda/dalgona/llm"
)

type keyRecorder struct {
	mu   sync.Mutex
	keys []string
}

func (k *keyRecorder) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && r.URL.Path == "/" && r.Header.Get("Authorization") == "" && r.UserAgent() == "Go-http-client/1.1" && r.Close {
		return
	}
	k.mu.Lock()
	k.keys = append(k.keys, r.Header.Get("Authorization"))
	k.mu.Unlock()
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = io.WriteString(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n")
}

func (k *keyRecorder) seen() []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return slices.Clone(k.keys)
}

func streamOnce(t *testing.T, registry *model.Registry) {
	t.Helper()
	stream, err := registry.Stream(t.Context(), "openai", model.Request{Model: "gpt-test", Messages: []model.Message{{Role: "user", Text: "hi"}}})
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := stream.Next(t.Context()); err != nil {
			break
		}
	}
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRegistryReadsKeysStoredByAnotherProcess(t *testing.T) {
	home := t.TempDir()
	recorder := &keyRecorder{}
	server := httptest.NewServer(http.HandlerFunc(recorder.serve))
	t.Cleanup(server.Close)
	t.Setenv("OPENAI_BASE_URL", server.URL)
	t.Setenv("OPENAI_API_KEY", "")
	daemonStore, err := auth.Load(t.Context(), home)
	if err != nil {
		t.Fatal(err)
	}
	creds := newCredentials(daemonStore, config.ProductDalgona, nil)
	cfg := config.Config{StreamStartTimeout: time.Minute, StreamIdleTimeout: time.Minute}
	registry, err := creds.registry(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	login, err := auth.Load(t.Context(), home)
	if err != nil {
		t.Fatal(err)
	}
	if err := Login(t.Context(), login, "openai", CLIEnv{Stdin: strings.NewReader("first-key\n"), Stdout: io.Discard}); err != nil {
		t.Fatal(err)
	}
	streamOnce(t, registry)
	if err := login.SetAPIKey("openai", "second-key"); err != nil {
		t.Fatal(err)
	}
	streamOnce(t, registry)
	want := []string{"Bearer first-key", "Bearer second-key"}
	if got := recorder.seen(); !slices.Equal(got, want) {
		t.Fatalf("Authorization headers = %q, want %q", got, want)
	}
}

func refreshServer(t *testing.T, refreshes *atomic.Int32) func(string) (oauth.Provider, bool) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !bytes.Contains(body, []byte("stale-refresh")) {
			http.Error(w, "wrong refresh token", http.StatusBadRequest)
			return
		}
		refreshes.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"fresh-access","refresh_token":"fresh-refresh","expires_in":3600}`)
	}))
	t.Cleanup(server.Close)
	return func(id string) (oauth.Provider, bool) {
		provider, ok := oauth.ProviderByID(id)
		if id == "chatgpt" && ok {
			return withTokenURL(provider, server.URL), true
		}
		return provider, ok
	}
}

func TestOAuthRefreshIsSavedThroughTheHostStore(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CHATGPT_API_KEY", "")
	var refreshes atomic.Int32
	lookup := refreshServer(t, &refreshes)
	store := loadStore(t, home)
	expired := auth.Credential{Type: "oauth", Access: "stale-access", Refresh: "stale-refresh", Expires: "2020-01-01T00:00:00Z", Account: "acct-7"}
	if setErr := store.SetCredential("chatgpt", expired); setErr != nil {
		t.Fatal(setErr)
	}
	token, err := newCredentials(store, config.ProductDalgona, nil, lookup).chatgptToken(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if token.Expires.Before(time.Now()) || refreshes.Load() != 1 {
		t.Fatalf("token expires %v after %d refreshes", token.Expires, refreshes.Load())
	}
	token.Expires = time.Time{}
	if want := (oauth.Token{Access: "fresh-access", Refresh: "fresh-refresh", Account: "acct-7"}); token != want {
		t.Fatalf("token = %+v, want %+v", token, want)
	}
	requireSavedRefresh(t, home)
}

func requireSavedRefresh(t *testing.T, home string) {
	t.Helper()
	saved, err := loadCredential(t, home, "chatgpt")
	if err != nil || saved.Expires == "" || saved.ID == "" {
		t.Fatalf("saved credential = %+v, %v", saved, err)
	}
	saved.Expires = ""
	saved.ID = ""
	if want := (auth.Credential{Type: "oauth", Access: "fresh-access", Refresh: "fresh-refresh", Rotation: 1, Account: "acct-7"}); saved != want {
		t.Fatalf("saved credential = %+v, want %+v", saved, want)
	}
}

func loadStore(t *testing.T, home string) *auth.Store {
	t.Helper()
	store, err := auth.Load(t.Context(), home)
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func loadCredential(t *testing.T, home, provider string) (auth.Credential, error) {
	t.Helper()
	store, err := auth.Load(t.Context(), home)
	if err != nil {
		return auth.Credential{}, err
	}
	return store.Token(t.Context(), provider)
}

func TestOAuthReloginInAnotherProcessReplacesCachedToken(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CHATGPT_API_KEY", "")
	store := loadStore(t, home)
	first := auth.Credential{Type: "oauth", Access: "first-access", Refresh: "first-refresh", Account: "acct-1"}
	if err := store.SetCredential("chatgpt", first); err != nil {
		t.Fatal(err)
	}
	creds := newCredentials(store, config.ProductDalgona, nil)
	if token, err := creds.chatgptToken(t.Context()); err != nil || token.Access != "first-access" {
		t.Fatalf("first token = %+v, %v", token, err)
	}
	second := auth.Credential{Type: "oauth", Access: "second-access", Refresh: "second-refresh", Account: "acct-2"}
	if err := loadStore(t, home).SetCredential("chatgpt", second); err != nil {
		t.Fatal(err)
	}
	if token, err := creds.chatgptToken(t.Context()); err != nil || token.Access != "second-access" || token.Account != "acct-2" {
		t.Fatalf("token after relogin = %+v, %v", token, err)
	}
}

func clearProviderKeys(t *testing.T) {
	t.Helper()
	for _, id := range auth.Providers() {
		for _, envName := range auth.ProviderEnvNames(id) {
			t.Setenv(envName, "")
		}
	}
	for _, key := range []string{
		"CHATGPT_API_KEY", "ANTIGRAVITY_API_KEY", "CURSOR_API_KEY", "GOOGLE_API_KEY",
		"OPENAI_BASE_URL", "XAI_BASE_URL", "OPENROUTER_BASE_URL", "DEEPSEEK_BASE_URL",
		"OPENCODE_BASE_URL", "COMMAND_CODE_BASE_URL", "MINIMAX_BASE_URL", "QWEN_BASE_URL",
		"KIMI_BASE_URL", "KIMI_OAUTH_HOST", "KIMI_CODE_OAUTH_HOST", "MOONSHOT_BASE_URL", "ZAI_BASE_URL",
	} {
		t.Setenv(key, "")
	}
}

func modelIDs(t *testing.T, host *agent.Host) []string {
	t.Helper()
	models, err := host.Models(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(models))
	for _, item := range models {
		ids = append(ids, item.ID)
	}
	return ids
}

func TestModelListOffersOnlyProvidersWithACredential(t *testing.T) {
	home := t.TempDir()
	t.Setenv("DALGONA_HOME", home)
	clearProviderKeys(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" || r.Header.Get("Authorization") != "Bearer listed-key" {
			http.Error(w, "unexpected request", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[{"id":"gpt-test"}]}`)
	}))
	t.Cleanup(server.Close)
	t.Setenv("OPENAI_BASE_URL", server.URL)
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	host, closeHost, err := NewHost(t.Context(), Options{Product: config.ProductDalgona, Cwd: t.TempDir(), Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeHost() })
	if ids := modelIDs(t, host); len(ids) != 0 {
		t.Fatalf("models with an empty home = %q, want none", ids)
	}
	if text := logs.String(); strings.Contains(text, "level=WARN") || !strings.Contains(text, "level=DEBUG msg=\"app: model listing skipped a provider without a credential\" provider=chatgpt") {
		t.Fatalf("skipped providers must log at debug only:\n%s", text)
	}
	if err := loadStore(t, home).SetAPIKey("openai", "listed-key"); err != nil {
		t.Fatal(err)
	}
	if ids, want := modelIDs(t, host), []string{"openai/gpt-test"}; !slices.Equal(ids, want) {
		t.Fatalf("models after openai login = %q, want %q", ids, want)
	}
}

func TestMissingCredentialNamesTheLoginCommand(t *testing.T) {
	clearProviderKeys(t)
	store := loadStore(t, t.TempDir())
	for _, test := range []struct {
		product config.Product
		want    string
	}{
		{config.ProductDal, "auth: no credential for openai; run dal login openai"},
		{config.ProductDalgona, "auth: no credential for openai; run dalgona login openai"},
		{"", "auth: no credential for openai; run dalgona login openai"},
	} {
		_, err := newCredentials(store, test.product, nil).apiKey("openai", "")(t.Context())
		if err == nil || err.Error() != test.want || !errors.Is(err, auth.ErrNoCredential) {
			t.Fatalf("product %q error = %v, want %q", test.product, err, test.want)
		}
	}
}

func withTokenURL(provider oauth.Provider, url string) oauth.Provider {
	provider.TokenURL = url
	return provider
}

func TestLoginRejectsUnknownAndEmpty(t *testing.T) {
	store, err := auth.Load(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	err = Login(t.Context(), store, "nope", CLIEnv{Stdin: strings.NewReader(""), Stdout: io.Discard})
	want := `unknown provider "nope"; known providers: ` + strings.Join(auth.Providers(), ", ")
	if err == nil || err.Error() != want {
		t.Fatalf("unknown provider error = %v", err)
	}
	err = Login(t.Context(), store, "openai", CLIEnv{Stdin: strings.NewReader("\n"), Stdout: io.Discard})
	if err == nil || err.Error() != "login openai: no API key was entered" {
		t.Fatalf("empty key error = %v", err)
	}
	err = Login(t.Context(), store, "anthropic", CLIEnv{Stdin: strings.NewReader("\n"), Stdout: io.Discard})
	if err == nil || err.Error() != "login anthropic: oauth paste returned no authorization code" {
		t.Fatalf("empty anthropic login error = %v, want the OAuth paste failure", err)
	}
	if _, statErr := os.Stat(filepath.Join(store.Dir(), "auth.json")); !os.IsNotExist(statErr) {
		t.Fatalf("failed logins wrote auth.json: %v", statErr)
	}
}

func TestProviderIDsIncludeConfiguredEndpoints(t *testing.T) {
	ids := providerIDs(config.Config{Providers: map[string]config.ProviderSpec{"OpenRouter": {BaseURL: "https://openrouter.ai/api/v1"}, "openai": {}, "custom-edge": {}}})
	want := []string{
		"anthropic", "antigravity", "chatgpt", "commandcode", "copilot", "cursor", "custom-edge",
		"deepseek", "devin", "google", "kimi", "minimax", "moonshot", "muse-code",
		"openai", "opencode-go", "openrouter", "qwen", "xai", "zai",
	}
	if !slices.Equal(ids, want) {
		t.Fatalf("provider ids = %q, want %q", ids, want)
	}
}

func TestDeclarativeProvidersSelectConfiguredWireAndCapabilities(t *testing.T) {
	clearProviderKeys(t)
	var seenResponses, seenAnthropic bool
	responsesServer := httptest.NewServer(responsesWireHandler(&seenResponses))
	t.Cleanup(responsesServer.Close)
	anthropicServer := httptest.NewServer(anthropicWireHandler(&seenAnthropic))
	t.Cleanup(anthropicServer.Close)

	t.Setenv("ACME_RESP_KEY", "resp-secret")
	t.Setenv("ACME_ANTH_KEY", "anth-secret")
	home := t.TempDir()
	store := loadStore(t, home)
	falseVal := false
	cfg := config.Config{
		Home: home,
		Providers: map[string]config.ProviderSpec{
			"acme-resp": {Wire: config.WireOpenAIResponses, BaseURL: responsesServer.URL, APIKeyEnv: "ACME_RESP_KEY"},   //nolint:gosec // G101: environment variable name in test config
			"acme-anth": {Wire: config.WireAnthropicMessages, BaseURL: anthropicServer.URL, APIKeyEnv: "ACME_ANTH_KEY"}, //nolint:gosec // G101: environment variable name in test config
		},
		Models: map[string]config.ModelSpec{
			"acme-resp/acme-coder": {ContextWindow: 262144, MaxOutput: 32768, Efforts: []string{"low", "high"}, ToolChoice: &falseVal},
		},
	}
	reg, err := newCredentials(store, config.ProductDalgona, nil).registry(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkDeclarativeModelMetadata(t, reg)
	drainDeclarativeStream(t, reg, "acme-resp", "acme-coder")
	drainDeclarativeStream(t, reg, "acme-anth", "claude-proxy-1")
	if !seenResponses || !seenAnthropic {
		t.Fatalf("wire dispatch seenResponses=%v seenAnthropic=%v, want both true", seenResponses, seenAnthropic)
	}
}

func responsesWireHandler(seen *bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"acme-coder"}]}`)
		case "/responses":
			*seen = true
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"resp\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n")
		default:
			http.NotFound(w, r)
		}
	}
}

func anthropicWireHandler(seen *bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"claude-proxy-1"}]}`)
		case "/messages":
			*seen = true
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, ""+
				"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":1}}}\n\n"+
				"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n"+
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"anth\"}}\n\n"+
				"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n"+
				"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":1}}\n\n"+
				"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
		default:
			http.NotFound(w, r)
		}
	}
}

func checkDeclarativeModelMetadata(t *testing.T, reg *model.Registry) {
	t.Helper()
	respProvider, ok := reg.Provider("acme-resp")
	if !ok {
		t.Fatal("missing provider acme-resp")
	}
	listed, err := respProvider.Models(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].ID != "acme-coder" || listed[0].Context != 262144 || listed[0].MaxOutput != 32768 || !slices.Equal(listed[0].Efforts, []string{"low", "high"}) || listed[0].ToolChoice {
		t.Fatalf("acme-coder metadata = %+v", listed)
	}
}

func drainDeclarativeStream(t *testing.T, reg *model.Registry, providerName, modelName string) {
	t.Helper()
	stream, err := reg.Stream(t.Context(), providerName, model.Request{Model: modelName, Messages: []model.Message{{Role: "user", Text: "hi"}}})
	if err != nil {
		t.Fatal(err)
	}
	for event := range stream.Events() {
		if fail, ok := event.(model.Error); ok {
			t.Fatalf("stream %s/%s error: %v", providerName, modelName, fail.Err)
		}
	}
}

func TestContextWindowsSplitProviderAndModel(t *testing.T) {
	windows := contextWindows(map[string]config.ModelSpec{
		"openai/gpt-test": {ContextWindow: 1000}, "bad": {ContextWindow: 5}, "google/g": {},
	})
	if len(windows) != 1 || windows["openai"]["gpt-test"] != 1000 {
		t.Fatalf("context windows = %v", windows)
	}
}

type namedTool struct{ tool.Tool }

func (namedTool) Spec() tool.Spec { return tool.Spec{Name: "fix__echo"} }

func TestToolSetAppendsBatteryToolsForEveryModel(t *testing.T) {
	var asked string
	set := toolSet(config.Config{EditStyle: config.EditStyleSpec{Default: "anchor"}}, func(ctx context.Context, cwd string) ([]tool.Tool, error) {
		asked = cwd
		return []tool.Tool{namedTool{}}, nil
	})
	tools, err := set(t.Context(), "gpt-test", "/project")
	if asked != "/project" {
		t.Fatalf("battery tools built for cwd %q, want /project", asked)
	}
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(tools))
	for _, item := range tools {
		names = append(names, item.Spec().Name)
	}
	for _, want := range []string{"read", "exec", "todo", "web_fetch", "fix__echo"} {
		if !slices.Contains(names, want) {
			t.Fatalf("tool set %q lacks %s", names, want)
		}
	}
}

func TestToolSetListsRewriteAfterPatch(t *testing.T) {
	set := toolSet(config.Config{EditStyle: config.EditStyleSpec{Default: "anchor"}}, func(context.Context, string) ([]tool.Tool, error) { return nil, nil })
	tools, err := set(t.Context(), "gpt-test", "/project")
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(tools))
	for _, item := range tools {
		names = append(names, item.Spec().Name)
	}
	at := slices.Index(names, "patch")
	if at < 0 || at+1 >= len(names) || names[at+1] != "rewrite" {
		t.Fatalf("tool set %q lists rewrite after patch in no position", names)
	}
}

func TestDeciderUsesTheActionThreadModel(t *testing.T) {
	t.Setenv("DALGONA_HOME", t.TempDir())
	host, closeHost, err := NewHost(t.Context(), Options{Product: config.ProductDalgona, Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeHost() })
	thread, err := host.Start(t.Context(), agent.ThreadSpec{Cwd: t.TempDir(), Model: "anthropic/claude-test"})
	if err != nil {
		t.Fatal(err)
	}
	roles := &roleResolver{}
	if got := roles.threadModel(thread.ID(), "openai/fallback"); got != "openai/fallback" {
		t.Fatalf("model before the host is attached = %q", got)
	}
	roles.set(host)
	if got := roles.threadModel(thread.ID(), "openai/fallback"); got != "anthropic/claude-test" {
		t.Fatalf("thread model = %q, want anthropic/claude-test", got)
	}
	if got := roles.threadModel("missing", "openai/fallback"); got != "openai/fallback" {
		t.Fatalf("unknown thread model = %q", got)
	}
}

func TestDefaultToolModeShowsOnlyTheEvalFirstList(t *testing.T) {
	for _, product := range []config.Product{config.ProductDal, config.ProductDalgona} {
		home := "DALGONA_HOME"
		if product == config.ProductDal {
			home = "DAL_HOME"
		}
		t.Setenv(home, t.TempDir())
		cfg, err := config.Load(product, t.TempDir(), config.Flags{})
		if err != nil {
			t.Fatal(err)
		}
		builtin, err := toolSet(cfg, func(context.Context, string) ([]tool.Tool, error) { return nil, nil })(t.Context(), "openai/gpt-test", t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		ext := scripthost.New(scripthost.Config{Mode: cfg.ToolMode})(nil)
		tools := ext.Tools(builtin)
		var names []string
		for _, spec := range ext.Visible(toolSpecs(tools)) {
			names = append(names, spec.Name)
		}
		if want := []string{"read", "search", "patch", "exec", "eval"}; !slices.Equal(names, want) {
			t.Fatalf("%s visible tools = %v, want %v", product, names, want)
		}
		runProductCell(t, string(product), cfg.ToolMode, tools)
	}
}

type productCellCase struct {
	name   string
	mode   config.ToolMode
	uses   []string
	set    bool
	status string
}

func toolSpecs(tools []tool.Tool) []tool.Spec {
	specs := make([]tool.Spec, 0, len(tools))
	for _, item := range tools {
		specs = append(specs, item.Spec())
	}
	return specs
}

func runProductCell(t *testing.T, product string, mode config.ToolMode, tools []tool.Tool) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "fixture.txt"), []byte("product cell bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	local, err := runner.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = local.Close() })
	env := tool.Env{Runner: local, Cwd: dir, Snapshots: snapshot.New()}
	for _, c := range []productCellCase{
		{product + " eval-first", mode, nil, false, "completed"},
		{product + " normal", config.ToolModeNormal, nil, false, "completed"},
		{product + " empty uses", mode, []string{}, true, "denied"},
	} {
		runProductCellCase(t, c, tools, env)
	}
	specs := toolSpecs(tools)
	withoutEval := make([]tool.Spec, 0, len(specs))
	for _, spec := range specs {
		if spec.Name != script.EvalName {
			withoutEval = append(withoutEval, spec)
		}
	}
	if slices.Contains(specNames(script.ModelTools(mode, withoutEval)), script.EvalName) {
		t.Fatalf("%s offers eval after it was dropped from the tool list", product)
	}
	if err := script.CheckDirect(mode, "web_fetch"); err == nil {
		t.Fatalf("%s allows a direct folded call when no cell tool exists", product)
	}
}

func runProductCellCase(t *testing.T, c productCellCase, tools []tool.Tool, env tool.Env) {
	t.Helper()
	env.Home = t.TempDir()
	j := &cellJournal{tools: tools, env: env}
	eval := script.NewEval(j, script.EvalOptions{Mode: c.mode, Tools: toolSpecs(tools), Config: config.EvalConfig{Uses: c.uses, Set: c.set}})
	got := runCell(t, eval, `{"code":"tools.read(path = 'fixture.txt')"}`)
	if got.Status != c.status {
		t.Fatalf("%s cell status = %s, want %s, error = %+v", c.name, got.Status, c.status, got.Error)
	}
	if c.status == "completed" {
		requireCompletedRead(t, c.name, got, j)
		return
	}
	if j.calls != 0 {
		t.Fatalf("%s denied cell still performed %d reads", c.name, j.calls)
	}
}

func requireCompletedRead(t *testing.T, name string, got cellReply, j *cellJournal) {
	t.Helper()
	if !strings.Contains(decodeString(t, got.Value), "1:product cell bytes\n") || j.calls != 1 {
		t.Fatalf("%s cell value = %s, calls = %d", name, got.Value, j.calls)
	}
}

type cellReply struct {
	Status string         `json:"status"`
	Value  jsontext.Value `json:"value"`
	Error  *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func specNames(list []tool.Spec) []string {
	out := make([]string, len(list))
	for i, spec := range list {
		out[i] = spec.Name
	}
	return out
}

func runCell(t *testing.T, eval *script.Eval, args string) cellReply {
	t.Helper()
	result, err := eval.Run(t.Context(), tool.Call{ID: "cell-1", Name: script.EvalName, Args: jsontext.Value(args)}, tool.Env{})
	if err != nil {
		t.Fatalf("cell run: %v", err)
	}
	var reply cellReply
	if err := json.Unmarshal(result.Output, &reply); err != nil {
		t.Fatalf("decode cell reply %s: %v", result.Output, err)
	}
	return reply
}

type cellJournal struct {
	tools []tool.Tool
	env   tool.Env
	calls int
}

func (c *cellJournal) Started(start script.RunStart) (script.RunStart, *script.Outcome, error) {
	return start, nil, nil
}

func (c *cellJournal) Lookup(string, int) (script.Recorded, bool) { return script.Recorded{}, false }

func (c *cellJournal) Record(script.Slot, jsontext.Value) error { return nil }

func (c *cellJournal) Completed(string, script.Outcome) error { return nil }

func (c *cellJournal) CallTool(ctx context.Context, _ script.Slot, name string, args jsontext.Value) (jsontext.Value, error) {
	for _, item := range c.tools {
		if item.Spec().Name != name {
			continue
		}
		c.calls++
		result, err := item.Run(ctx, tool.Call{ID: "cell-tool", Name: name, Args: args}, c.env)
		if err != nil {
			return nil, err
		}
		return jsontext.AppendQuote(nil, string(result.Output))
	}
	return nil, fmt.Errorf("cell journal: tool %s is not registered", name)
}

func (c *cellJournal) Spawn(context.Context, script.Slot, string, script.SpawnOpts) (string, error) {
	return "", errors.New("cell journal: spawn is unused")
}

func (c *cellJournal) Wait(context.Context, []string) ([]string, error) {
	return nil, errors.New("cell journal: wait is unused")
}

func (c *cellJournal) Judge(context.Context, script.Slot, script.JudgeRequest) (jsontext.Value, error) {
	return nil, errors.New("cell journal: judge is unused")
}

func (c *cellJournal) Log(string, string) {}

func decodeString(t *testing.T, v jsontext.Value) string {
	t.Helper()
	var s string
	if err := json.Unmarshal([]byte(v), &s); err != nil {
		t.Fatalf("reply value is not a JSON string: %v", err)
	}
	return s
}

func TestNewHostForwardsGateCommand(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("DAL_HOME", home)
	host, closeHost, err := NewHost(t.Context(), Options{
		Product: config.ProductDal,
		Cwd:     cwd,
		Flags:   config.Flags{Model: "openai/gpt-test", Gate: "go test ./..."},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = closeHost() }()
	if host.Config().Gate != "go test ./..." {
		t.Fatalf("host.Config().Gate = %q, want %q", host.Config().Gate, "go test ./...")
	}
	thread, err := host.Start(t.Context(), agent.ThreadSpec{Cwd: cwd, Model: "openai/gpt-test"})
	if err != nil {
		t.Fatal(err)
	}
	if thread.GateCommand() != "go test ./..." {
		t.Fatalf("thread.GateCommand() = %q, want %q", thread.GateCommand(), "go test ./...")
	}
}

func TestBackgroundJobSurvivesModelSwitchOnSameThread(t *testing.T) {
	run, worker := startModelSwitchJob(t)
	poll := run("poll")
	if !poll.OK || !strings.Contains(poll.Output, "job_id=job-switch") || !strings.Contains(poll.Output, "status=running") {
		t.Fatalf("poll after model switch = %+v, want job-switch still running", poll)
	}
	if _, err := io.WriteString(worker, "?"); err != nil {
		t.Fatal(err)
	}
	expectWorkerSignal(t, worker, "alive")

	stop := run("stop")
	if !stop.OK || !strings.Contains(stop.Output, "status=stopped") {
		t.Fatalf("stop after model switch = %+v, want OK with status=stopped", stop)
	}
	expectWorkerDisconnected(t, worker)
}

func TestBackgroundJobFinalPollRetiresNormallyExitedWorker(t *testing.T) {
	run, worker := startModelSwitchJob(t)
	if _, err := io.WriteString(worker, "x"); err != nil {
		t.Fatal(err)
	}
	expectWorkerDisconnected(t, worker)
	poll, finished := awaitModelSwitchWorkerExit(t, run)
	header, _, _ := strings.Cut(poll.Output, "\n")
	if !finished || !strings.Contains(header+" ", "status=exited exit_code=0 ") {
		t.Fatalf("want status=exited exit_code=0 and worker-finished, got %+v (finished=%t)", poll, finished)
	}
	again := run("poll")
	retired := !again.OK && strings.Contains(again.Output, "unknown background job \"job-switch\"")
	if !retired {
		t.Fatalf("poll after final poll = %+v, want unknown background job \"job-switch\"", again)
	}
}

func awaitModelSwitchWorkerExit(t *testing.T, run func(string) event.ToolCompleted) (event.ToolCompleted, bool) {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	finished := false
	for {
		poll := run("poll")
		header, output, _ := strings.Cut(poll.Output, "\n")
		if !poll.OK || !strings.Contains(header, "job_id=job-switch") {
			t.Fatalf("poll of released worker = %+v, want job-switch until final poll", poll)
		}
		finished = finished || strings.Contains(output, "worker-finished")
		if !strings.Contains(header, "status=running") {
			return poll, finished
		}
		select {
		case <-deadline.C:
			t.Fatalf("released worker still running: %+v", poll)
		case <-tick.C:
		}
	}
}

func TestModelSwitchWorker(t *testing.T) {
	if len(os.Args) < 3 || os.Args[len(os.Args)-2] != "model-switch-worker" {
		return
	}
	port, parseErr := strconv.Atoi(os.Args[len(os.Args)-1])
	if parseErr != nil || port < 1 || port > 65535 {
		t.Fatalf("invalid model-switch worker port %q", os.Args[len(os.Args)-1])
	}
	addr := net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}
	dialer := net.Dialer{Timeout: 5 * time.Second}
	conn, err := dialer.DialContext(t.Context(), "tcp4", addr.String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(30 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(conn, "ready"); err != nil {
		t.Fatal(err)
	}
	serveModelSwitchWorker(t, conn)
}

func serveModelSwitchWorker(t *testing.T, conn net.Conn) {
	t.Helper()
	var command [1]byte
	for {
		if _, err := io.ReadFull(conn, command[:]); err != nil {
			t.Fatal(err)
		}
		switch command[0] {
		case '?':
			if _, err := io.WriteString(conn, "alive"); err != nil {
				t.Fatal(err)
			}
		case 'x':
			if _, err := io.WriteString(os.Stdout, "worker-finished\n"); err != nil {
				t.Fatal(err)
			}
			return
		default:
			t.Fatalf("unexpected worker command %q", command)
		}
	}
}

func expectWorkerSignal(t *testing.T, conn net.Conn, want string) {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len(want))
	if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != want {
		t.Fatalf("worker signal = %q, %v; want %q", buf, err, want)
	}
}

func expectWorkerDisconnected(t *testing.T, conn net.Conn) {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var buf [1]byte
	if n, err := conn.Read(buf[:]); n != 0 || err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("worker connection still open: read %d bytes, err=%v", n, err)
	}
}

func modelSwitchWorkerCommand(t *testing.T, cwd string, port int) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var command string
	if runtime.GOOS == "windows" {
		copyWindowsModelSwitchWorker(t, exe, filepath.Join(cwd, "switch-worker.exe"))
		command = `.\switch-worker.exe`
	} else {
		command = "exec '" + strings.ReplaceAll(exe, "'", `'\''`) + "'"
	}
	return fmt.Sprintf("%s -test.run=TestModelSwitchWorker -- model-switch-worker %d", command, port)
}

func copyWindowsModelSwitchWorker(t *testing.T, exe, path string) {
	t.Helper()
	src, err := os.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, copyErr := io.Copy(dst, src)
	if closeErr := errors.Join(copyErr, dst.Close()); closeErr != nil {
		t.Fatal(closeErr)
	}
}

func acceptModelSwitchWorker(t *testing.T, listener *net.TCPListener) net.Conn {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if err := listener.SetDeadline(deadline); err != nil {
			t.Fatal(err)
		}
		conn, err := listener.Accept()
		if err != nil {
			t.Fatalf("waiting for model A worker: %v", err)
		}
		if err := conn.SetReadDeadline(deadline); err != nil {
			_ = conn.Close()
			t.Fatal(err)
		}
		buf := make([]byte, len("ready"))
		if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != "ready" {
			_ = conn.Close()
			continue
		}
		return conn
	}
}

func startModelSwitchJob(t *testing.T) (func(string) event.ToolCompleted, net.Conn) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	clearProviderKeys(t)
	cwd := t.TempDir()
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	command := modelSwitchWorkerCommand(t, cwd, listener.Addr().(*net.TCPAddr).Port)
	run := newModelSwitchRunner(ctx, t, cwd, command)
	if start := run("start"); !start.OK || !strings.Contains(start.Output, "job_id=job-switch") {
		t.Fatalf("start on model A = %+v, want job-switch", start)
	}
	worker := acceptModelSwitchWorker(t, listener)
	t.Cleanup(func() { _ = worker.Close() })
	if err := worker.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	return run, worker
}

func newModelSwitchHost(ctx context.Context, t *testing.T, cwd string, replies <-chan modelSwitchCall) *agent.Host {
	t.Helper()
	home := t.TempDir()
	t.Setenv("DAL_HOME", home)
	srv := newModelSwitchExecServer(t, replies)
	body := `
tool_mode = "normal"

[sandbox]
mode = "off"

[providers.primary]
wire = "openai-responses"
base_url = "` + srv.URL + `"
`
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	host, closeHost, err := NewHost(ctx, Options{Product: config.ProductDal, Cwd: cwd})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeHost() })
	_ = host.Auth().AddSlot("primary", auth.Credential{Type: "api_key", Key: "sk-switch"})
	return host
}

func newModelSwitchRunner(ctx context.Context, t *testing.T, cwd, command string) func(string) event.ToolCompleted {
	t.Helper()
	replies := make(chan modelSwitchCall, 1)
	host := newModelSwitchHost(ctx, t, cwd, replies)
	thread, err := host.Start(ctx, agent.ThreadSpec{Cwd: cwd, Model: "primary/model-a", Approval: config.ApprovalYolo})
	if err != nil {
		t.Fatal(err)
	}
	updates := thread.Subscribe()
	t.Cleanup(func() { thread.Unsubscribe(updates) })

	var turn int
	return func(action string) event.ToolCompleted {
		t.Helper()
		turn++
		callID := fmt.Sprintf("call-%s-%d", action, turn)
		call := modelSwitchRequest(t, command, action, callID)
		queueModelSwitchCall(t, replies, call)
		if err := thread.Submit(ctx, agent.Input{Text: action + " job", Model: "primary/" + call.model}); err != nil {
			t.Fatal(err)
		}
		awaitTurnCompleted(t, updates)
		records, _, err := thread.Records()
		if err != nil {
			t.Fatal(err)
		}
		var result event.ToolCompleted
		count := 0
		for _, rec := range records {
			if done, ok := rec.Event.(event.ToolCompleted); ok && done.CallID == callID {
				result = done
				count++
			}
		}
		if count != 1 {
			t.Fatalf("%s completions = %d, want exactly one", callID, count)
		}
		return result
	}
}

func queueModelSwitchCall(t *testing.T, replies chan<- modelSwitchCall, call modelSwitchCall) {
	t.Helper()
	select {
	case replies <- call:
	default:
		t.Fatal("previous model call was not consumed")
	}
}

func modelSwitchRequest(t *testing.T, command, action, callID string) modelSwitchCall {
	t.Helper()
	modelID := "model-b"
	args := map[string]any{"job_id": "job-switch"}
	if action == "start" {
		modelID = "model-a"
		args["command"] = command
		args["background"] = true
		args["lease_ms"] = 60000
	} else {
		args["action"] = action
	}
	payload, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return modelSwitchCall{modelID, execCallSSE(callID, string(payload))}
}

type modelSwitchCall struct {
	model string
	reply string
}

func newModelSwitchExecServer(t *testing.T, replies <-chan modelSwitchCall) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"model-a"},{"id":"model-b"}]}`)
		case "/responses":
			w.Header().Set("Content-Type", "text/event-stream")
			select {
			case call := <-replies:
				var request struct {
					Model string `json:"model"`
				}
				if err := json.UnmarshalRead(r.Body, &request); err != nil || request.Model != call.model {
					t.Errorf("exec request model = %q, %v; want %q", request.Model, err, call.model)
				}
				_, _ = io.WriteString(w, call.reply)
			default:
				_, _ = io.WriteString(w, textSSE("done"))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func execCallSSE(callID, args string) string {
	quotedArgs, _ := json.Marshal(args)
	return "data: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"type\":\"function_call\",\"call_id\":\"" + callID + "\",\"name\":\"exec\"}}\n\n" +
		"data: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"type\":\"function_call\",\"call_id\":\"" + callID + "\",\"name\":\"exec\",\"arguments\":" + string(quotedArgs) + "}}\n\n" +
		"data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n"
}

func textSSE(text string) string {
	return "data: {\"type\":\"response.output_text.delta\",\"delta\":\"" + text + "\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n"
}
