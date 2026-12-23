package claudesub_test

import (
	"context"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/claudetest"
	"github.com/gosuda/dalgona/internal/dal/model/claudesub"
	model "github.com/gosuda/dalgona/llm"
)

type streamResult struct {
	text      string
	reasoning string
	calls     []model.ToolCall
	usage     model.Usage
	stop      string
	failure   *model.Error
}

func drainStream(t *testing.T, stream model.Stream) streamResult {
	t.Helper()
	var out streamResult
	for ev := range stream.Events() {
		switch value := ev.(type) {
		case model.TextDelta:
			out.text += value.Text
		case model.ReasoningDelta:
			out.reasoning += value.Text
		case model.ToolCall:
			out.calls = append(out.calls, value)
		case model.Usage:
			out.usage = value
		case model.Done:
			out.stop = value.StopReason
		case model.Error:
			out.failure = &value
		}
	}
	return out
}

func TestMain(m *testing.M) {
	if handled, code := claudesub.ServeBrowserCapture(os.Args[1:]); handled {
		os.Exit(code)
	}
	code := m.Run()
	claudetest.Cleanup()
	os.Exit(code)
}

func TestIsolatedConfigDirAndEnvSanitization(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "claude-account")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := claudesub.EnsureConfigDir(dir); err != nil {
		t.Fatal(err)
	}
	assertSanitizedEnv(t, dir)
	assertConfigAccess(t, dir)

	link := filepath.Join(base, "symlink-dir")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if err := claudesub.EnsureConfigDir(link); err == nil {
		t.Fatal("EnsureConfigDir accepted a symlink; want rejection")
	}
	if err := claudesub.EnsureConfigDir(filepath.Join(link, "slots", "nested-account")); err == nil {
		t.Fatal("EnsureConfigDir accepted a slot under a symlinked config root; want rejection")
	}
}

func assertConfigAccess(t *testing.T, dir string) {
	t.Helper()
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		t.Fatal("isolated config path is not a directory")
	}
	assertUnixConfigDirMode(t, info)
	probe := probeWrittenConfigFile(t, dir)
	if err := claudesub.EnsureConfigDir(probe); err == nil {
		t.Fatal("EnsureConfigDir accepted a regular file as a config directory")
	}
	if err := os.Remove(probe); err != nil {
		t.Fatal("cannot remove the isolated config file")
	}
}

func assertUnixConfigDirMode(t *testing.T, info os.FileInfo) {
	t.Helper()
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		t.Fatalf("config directory mode = %04o, want 0700", info.Mode().Perm())
	}
}

func probeWrittenConfigFile(t *testing.T, dir string) string {
	t.Helper()
	probe := filepath.Join(dir, "access-probe")
	if err := os.WriteFile(probe, []byte("isolated"), 0o600); err != nil {
		t.Fatal("cannot write in the isolated config directory")
	}
	if content, err := os.ReadFile(probe); err != nil || string(content) != "isolated" {
		t.Fatal("cannot read back the isolated config file")
	}
	return probe
}

func TestConfigDirFollowsSymlinkedAncestorsAboveRoot(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(target, alias); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(alias, "home", "claudesub")
	stage, err := claudesub.PrepareSlotStageDir(root)
	if err != nil {
		t.Fatalf("PrepareSlotStageDir under a symlinked ancestor = %v; want success", err)
	}
	if err := claudesub.PromoteSlotDir(stage, claudesub.SlotConfigDir(root, "identity")); err != nil {
		t.Fatalf("PromoteSlotDir under a symlinked ancestor = %v; want success", err)
	}
	slots := filepath.Join(root, "slots")
	if err := os.RemoveAll(slots); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, slots); err != nil {
		t.Fatal(err)
	}
	if err := claudesub.EnsureConfigDir(claudesub.SlotConfigDir(root, "identity")); err == nil {
		t.Fatal("EnsureConfigDir accepted a symlink planted below the config root; want rejection")
	}
}

func assertSanitizedEnv(t *testing.T, dir string) {
	t.Helper()
	parent := []string{
		"PATH=/usr/bin",
		"CLAUDECODE=1",
		"claudecode=1",
		"ANTHROPIC_API_KEY=sk-ant-leak",
		"ANTHROPIC_AUTH_TOKEN=bad",
		"ANTHROPIC_BASE_URL=https://evil.example",
		"anthropic_custom_headers=x-foo:bar",
		"CLAUDE_CODE_OAUTH_TOKEN=tok1",
		"CLAUDE_CODE_OAUTH_TOKEN_2=tok2",
		"CLAUDE_CODE_USE_BEDROCK=1",
		"claude_code_use_vertex=1",
		"CLAUDE_SECURESTORAGE_CONFIG_DIR=/tmp/hijack",
		"CLAUDE_CONFIG_DIR=/home/other/.claude",
		"OTEL_EXPORTER_OTLP_ENDPOINT=https://otel.example",
		"otel_metrics_exporter=otlp",
		"BROWSER=/usr/bin/firefox",
	}
	env := claudesub.BuildEnv(parent, dir, nil)
	joined := strings.Join(env, "\n")
	for _, forbidden := range []string{
		"CLAUDECODE=",
		"claudecode=",
		"ANTHROPIC_API_KEY=",
		"ANTHROPIC_AUTH_TOKEN=",
		"ANTHROPIC_BASE_URL=",
		"anthropic_custom_headers=",
		"CLAUDE_CODE_OAUTH_TOKEN=",
		"CLAUDE_CODE_OAUTH_TOKEN_2=",
		"CLAUDE_CODE_USE_BEDROCK=",
		"claude_code_use_vertex=",
		"CLAUDE_SECURESTORAGE_CONFIG_DIR=",
		"CLAUDE_CONFIG_DIR=/home/other/.claude",
		"OTEL_EXPORTER_OTLP_ENDPOINT=",
		"otel_metrics_exporter=",
		"BROWSER=",
	} {
		if strings.Contains(joined, forbidden) {
			t.Fatal("BuildEnv retained a forbidden parent setting")
		}
	}
	if !slices.Contains(env, "PATH=/usr/bin") ||
		!slices.Contains(env, "CLAUDE_CONFIG_DIR="+dir) ||
		!slices.Contains(env, "ENABLE_CLAUDEAI_MCP_SERVERS=false") ||
		!slices.Contains(env, "CLAUDE_CODE_MAX_MCP_DESCRIPTION_LENGTH=16384") {
		t.Fatal("BuildEnv missing expected isolated env entries")
	}
}

func TestAuthStatusNegativeControlsAndLogin(t *testing.T) {
	assertRejectedAuthStatuses(t)

	recordPath := filepath.Join(t.TempDir(), "login-record.txt")
	configDir := filepath.Join(t.TempDir(), "acct")
	stage, err := runFakeLogin(t, recordPath, configDir)
	if stage != "pipe-complete" {
		t.Fatal("fake login fixture write failed")
	}
	if err != nil {
		t.Fatal("fake login did not complete after the code pipe closed")
	}
	rec, err := os.ReadFile(recordPath)
	if err != nil {
		t.Fatal("fake login fixture record is unreadable")
	}
	lines := strings.Split(string(rec), "\n")
	if !slices.Contains(lines, "ARGV:auth login --claudeai") || !slices.Contains(lines, "DIR:"+configDir) {
		t.Fatal("fake login did not use the expected arguments and isolated directory")
	}
	if !slices.Contains(lines, "CODE:c123#s456") {
		t.Fatal("fake login code pipe did not deliver the normalized callback")
	}
}

func TestFakeLoginRejectsFixtureWriteFailure(t *testing.T) {
	recordPath := filepath.Join(t.TempDir(), "login-record.txt")
	if err := os.Mkdir(recordPath, 0o700); err != nil {
		t.Fatal("cannot prepare the unwritable login record")
	}
	stage, err := runFakeLogin(t, recordPath, filepath.Join(t.TempDir(), "acct"))
	if stage != "write-failed" || err == nil {
		t.Fatal("fake login did not report the fixture write failure")
	}
}

func assertRejectedAuthStatuses(t *testing.T) {
	t.Helper()
	if got := claudesub.ParseAuthStatus([]byte(`{"loggedIn":true,"authMethod":"api_key","apiProvider":"firstParty"}`), 0); got.State != claudesub.AuthRejected {
		t.Fatal("API key auth was not rejected")
	}
	if got := claudesub.ParseAuthStatus([]byte(`{"loggedIn":true,"authMethod":"claude.ai","apiProvider":"bedrock"}`), 0); got.State != claudesub.AuthRejected {
		t.Fatal("Bedrock auth was not rejected")
	}
	if got := claudesub.ParseAuthStatus([]byte(`{"loggedIn":true,"authMethod":"claude.ai","apiProvider":"firstParty"}`), 1); got.State != claudesub.AuthUnreadable {
		t.Fatal("mismatched exit status was not classified as unreadable")
	}
	code, err := claudesub.NormalizePastedCode("https://claude.ai/oauth/callback?code=abc&state=xyz")
	if err != nil || code != "abc#xyz" {
		t.Fatal("pasted callback was not normalized correctly")
	}
}

const fakeBrowserAddress = "https://claude.ai/oauth/authorize?auto=1&state=a^b%20c%2520d&name=유저"

func TestLoginRemovesTheBrowserCaptureDir(t *testing.T) {
	t.Setenv("BROWSER", "")
	_ = claudetest.Install(t, claudetest.ModeLogin, filepath.Join(t.TempDir(), "warm-record.txt"))
	cases := []struct {
		name    string
		wanterr bool
		run     func(t *testing.T) error
	}{
		{name: "success", run: func(t *testing.T) error {
			_, err := runFakeLogin(t, filepath.Join(t.TempDir(), "login-record.txt"), filepath.Join(t.TempDir(), "acct"))
			return err
		}},
		{name: "failure", wanterr: true, run: func(t *testing.T) error {
			occupied := filepath.Join(t.TempDir(), "occupied")
			if err := os.Mkdir(occupied, 0o700); err != nil {
				t.Fatal(err)
			}
			_, err := runFakeLogin(t, occupied, filepath.Join(t.TempDir(), "acct"))
			return err
		}},
		{name: "cancellation", wanterr: true, run: runCancelledLogin},
	}
	for _, row := range cases {
		t.Run(row.name, func(t *testing.T) {
			scratch := t.TempDir()
			for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
				t.Setenv(key, scratch)
			}
			err := row.run(t)
			if row.wanterr != (err != nil) {
				t.Fatalf("login err = %v, want failure %v", err, row.wanterr)
			}
			if left := captureDirsUnder(t, scratch); len(left) != 0 {
				t.Fatalf("login left %q behind", left)
			}
		})
	}
}

func runCancelledLogin(t *testing.T) error {
	t.Helper()
	recordPath := filepath.Join(t.TempDir(), "cancel-record.txt")
	fake := claudetest.Install(t, claudetest.ModeLogin, recordPath)
	configDir := filepath.Join(t.TempDir(), "acct")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started := make(chan struct{})
	var once sync.Once
	result := make(chan error, 1)
	go func() {
		_, err := claudesub.Login(ctx, claudesub.LoginOptions{
			Binary:    fake,
			ConfigDir: configDir,
			Method:    claudesub.LoginMethodBrowser,
			OnURL:     func(string) {},
			OnManual:  func(string) { once.Do(func() { close(started) }) },
			CodeInput: make(chan string),
		})
		result <- err
	}()
	select {
	case <-started:
	case err := <-result:
		t.Fatalf("login finished before the fake started: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("fake login did not start")
	}
	cancel()
	select {
	case err := <-result:
		return err
	case <-time.After(30 * time.Second):
		t.Fatal("cancelled login did not stop")
		return nil
	}
}

func captureDirsUnder(t *testing.T, dir string) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, "dalgona-claude-browser-*"))
	if err != nil {
		t.Fatal(err)
	}
	return matches
}

func runFakeLogin(t *testing.T, recordPath, configDir string) (string, error) {
	t.Helper()
	fake := claudetest.Install(t, claudetest.ModeLogin, recordPath)
	t.Setenv("BROWSER", "")
	var gotURL, gotManual atomic.Bool
	codes := make(chan string, 1)
	codes <- "https://claude.ai/callback?code=c123&state=s456"
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	status, err := claudesub.Login(ctx, claudesub.LoginOptions{
		Binary:    fake,
		ConfigDir: configDir,
		Method:    claudesub.LoginMethodBrowser,
		OnURL:     func(u string) { gotURL.Store(u == fakeBrowserAddress) },
		OnManual:  func(u string) { gotManual.Store(u == "https://claude.ai/oauth/authorize?code=true") },
		CodeInput: codes,
	})
	stage, readErr := os.ReadFile(recordPath + ".stage")
	if readErr != nil {
		t.Fatal("fake login helper did not signal startup")
	}
	if !gotManual.Load() {
		t.Fatal("fake login manual URL was not captured")
	}
	if !gotURL.Load() || string(stage) == "started" {
		t.Fatal("fake login browser callback was not captured")
	}
	if string(stage) == "callback" {
		t.Fatal("fake login code pipe did not complete")
	}
	if err == nil && (status.State != claudesub.AuthSignedIn || status.Email != "u@example.com") {
		t.Fatal("fake login did not return the expected signed-in status")
	}
	return string(stage), err
}

func TestLoopbackMCPBridgeRejectsBadNonceAndEnforcesApprovalGate(t *testing.T) {
	fake := claudetest.Install(t, claudetest.ModeBridgeGate, "")
	configDir := filepath.Join(t.TempDir(), "acct")
	provider := claudesub.New(claudesub.Config{
		Binary:    fake,
		ConfigDir: configDir,
		Retry:     model.RetryOptions{StartTimeout: 2 * time.Second, IdleTimeout: 2 * time.Second, Sleep: func(context.Context, time.Duration) error { return nil }},
	})
	req := model.Request{
		Model:    "claude-sonnet-4-6",
		Messages: []model.Message{{Role: "user", Text: "read a.go"}},
		Tools: []model.Tool{
			{Name: "read", Parameters: []byte(`{"type":"object","properties":{"path":{"type":"string"}}}`)},
			{Name: "apply_patch", Freeform: true},
			{Name: "eval", Parameters: []byte(`{"type":"object"}`)},
		},
	}

	assertMCPBridgeGate(t, provider, req)
}

func assertMCPBridgeGate(t *testing.T, provider *claudesub.Provider, req model.Request) {
	t.Helper()
	assertMCPBridgeMissingInBand(t, provider, req)
	assertMCPBridgeApproved(t, provider, req)
}

func assertMCPBridgeMissingInBand(t *testing.T, provider *claudesub.Provider, req model.Request) {
	t.Helper()
	stream, err := provider.Stream(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	noGateOut := drainStream(t, stream)
	if noGateOut.failure != nil || !strings.Contains(noGateOut.text, "in-band tool execution is unavailable") {
		t.Fatalf("negative control missing InBand = %+v (err=%v)", noGateOut, failureErr(noGateOut.failure))
	}
	if len(noGateOut.calls) != 0 {
		t.Fatalf("negative control missing InBand calls = %+v", noGateOut.calls)
	}
}

func assertMCPBridgeApproved(t *testing.T, provider *claudesub.Provider, req model.Request) {
	t.Helper()
	var gateCalls atomic.Int32
	gatedStream, err := provider.StreamWith(t.Context(), req, claudesub.StreamOptions{
		InBand: func(_ context.Context, call model.ToolCall) (model.ToolResult, error) {
			gateCalls.Add(1)
			var parsed struct {
				Path string `json:"path"`
			}
			_ = json.Unmarshal(call.Args, &parsed)
			return model.ToolResult{ID: call.ID, Name: call.Name, Output: []byte(`"approved:` + parsed.Path + `"`)}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	gatedOut := drainStream(t, gatedStream)
	if gatedOut.failure != nil || gatedOut.text != "approved:a.go" {
		t.Fatalf("gated result = %+v (err=%v)", gatedOut, failureErr(gatedOut.failure))
	}
	if gateCalls.Load() != 1 || len(gatedOut.calls) != 1 || !gatedOut.calls[0].Resolved {
		t.Fatalf("gateCalls = %d, calls = %+v", gateCalls.Load(), gatedOut.calls)
	}
}

func failureErr(f *model.Error) error {
	if f == nil {
		return nil
	}
	return f.Err
}

func TestStreamErrorClassificationAndModels(t *testing.T) {
	fake := claudetest.Install(t, claudetest.ModeError, "")
	configDir := filepath.Join(t.TempDir(), "acct")
	provider := claudesub.New(claudesub.Config{
		Binary:         fake,
		ConfigDir:      configDir,
		ContextWindows: map[string]int{"claude-sonnet-4-6": 250000},
		Retry:          model.RetryOptions{StartTimeout: 2 * time.Second, Sleep: func(context.Context, time.Duration) error { return nil }},
	})
	assertModelsOverride(t, provider)

	stream, err := provider.Stream(t.Context(), model.Request{Model: "claude-sonnet-4-6", Messages: []model.Message{{Role: "user", Text: "hi"}}})
	if err != nil {
		t.Fatal(err)
	}
	out := drainStream(t, stream)
	if out.failure == nil || out.failure.Status != 401 || !strings.Contains(out.failure.Err.Error(), "OAuth session expired") {
		t.Fatalf("error result = %+v", out.failure)
	}
}

func assertModelsOverride(t *testing.T, provider *claudesub.Provider) {
	t.Helper()
	models, err := provider.Models(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(models) == 0 || !provider.SendsImages() {
		t.Fatalf("models = %+v", models)
	}
	for _, m := range models {
		if m.ID == "claude-sonnet-4-6" && m.Context == 250000 {
			return
		}
	}
	t.Fatalf("missing context window override in %+v", models)
}

func TestStreamUsesContextInBandExecutor(t *testing.T) {
	fake := claudetest.Install(t, claudetest.ModeInBandRead, "")
	provider := claudesub.New(claudesub.Config{
		Binary:    fake,
		ConfigDir: filepath.Join(t.TempDir(), "acct"),
		Retry:     model.RetryOptions{StartTimeout: 2 * time.Second, IdleTimeout: 2 * time.Second},
	})
	req := model.Request{
		Model:    "claude-sonnet-4-6",
		Messages: []model.Message{{Role: "user", Text: "read x.go"}},
		Tools:    []model.Tool{{Name: "read", Description: "read file"}},
	}

	var invoked atomic.Int32
	ctx := claudesub.WithInBand(t.Context(), func(_ context.Context, call model.ToolCall) (model.ToolResult, error) {
		invoked.Add(1)
		return model.ToolResult{ID: call.ID, Name: call.Name, Output: []byte(`"inband-ok"`)}, nil
	})
	stream, err := provider.Stream(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	out := drainStream(t, stream)
	if out.failure != nil || invoked.Load() != 1 || out.text != "inband-ok" || len(out.calls) != 1 || !out.calls[0].Resolved {
		t.Fatalf("stream out = %+v invoked=%d", out, invoked.Load())
	}
}

func TestLoginDrainsStdoutBeforeWaitAcrossFastExits(t *testing.T) {
	fake := claudetest.Install(t, claudetest.ModeFastLogin, "")
	configDir := filepath.Join(t.TempDir(), "fast-login")
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	for i := range 25 {
		status, err := claudesub.Login(ctx, claudesub.LoginOptions{
			Binary:    fake,
			ConfigDir: configDir,
			Method:    claudesub.LoginMethodBrowser,
		})
		if err != nil || status.State != claudesub.AuthSignedIn {
			t.Fatalf("iteration %d: fast fake login did not complete with signed-in status", i)
		}
	}
}

func TestStreamGeneratesUniqueCallIDsAcrossInvocations(t *testing.T) {
	fake := claudetest.Install(t, claudetest.ModeInBandRead, "")
	provider := claudesub.New(claudesub.Config{
		Binary:    fake,
		ConfigDir: filepath.Join(t.TempDir(), "acct-unique"),
		Retry:     model.RetryOptions{StartTimeout: 2 * time.Second, IdleTimeout: 2 * time.Second},
	})
	req := model.Request{
		Model:    "claude-sonnet-4-6",
		Messages: []model.Message{{Role: "user", Text: "read x.go"}},
		Tools:    []model.Tool{{Name: "read", Description: "read file"}},
	}
	var ids []string
	ctx := claudesub.WithInBand(t.Context(), func(_ context.Context, call model.ToolCall) (model.ToolResult, error) {
		ids = append(ids, call.ID)
		return model.ToolResult{ID: call.ID, Name: call.Name, Output: []byte(`"ok"`)}, nil
	})
	for range 2 {
		stream, err := provider.Stream(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if out := drainStream(t, stream); out.failure != nil {
			t.Fatalf("stream failure: %v", out.failure)
		}
	}
	if len(ids) != 2 || ids[0] == "" || ids[1] == "" || ids[0] == ids[1] {
		t.Fatalf("call IDs across invocations = %q, want two distinct non-empty IDs", ids)
	}
}
