//go:build unix

package e2e

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const (
	firstUseModel = "chatgpt/first-use"
	firstUseDraft = "keep this draft for first use"
	firstUseTx    = "tx-first-use"
)

var errFirstUseNoModel = &rpc.RPCError{Code: -32600, Message: "agent: no model is configured; pick one with /model"}

type firstUseStats struct {
	providers          int
	authStarts         int
	authSubmits        int
	turnStarts         int
	turnSteers         int
	startAttempts      int
	startSuccesses     int
	modelListsBefore   int
	modelListsAfter    int
	modelsListedBefore int
	modelsListedAfter  int
	successfulModel    string
	successfulCwd      string
}

type firstUsePTYServer struct {
	product       string
	ws            string
	release       chan struct{}
	releaseOnce   sync.Once
	entered       chan struct{}
	enterOnce     sync.Once
	mu            sync.Mutex
	stats         firstUseStats
	authenticated bool
	completed     bool
	configured    bool
}

func newFirstUsePTYServer(product string) *firstUsePTYServer {
	return &firstUsePTYServer{
		product: product,
		release: make(chan struct{}),
		entered: make(chan struct{}),
	}
}

func (s *firstUsePTYServer) releaseGate() {
	s.releaseOnce.Do(func() { close(s.release) })
}

func (s *firstUsePTYServer) handlerFor(ws string) rpc.Handler {
	s.ws = ws
	return s.handle
}

func (s *firstUsePTYServer) handle(ctx context.Context, method string, params jsontext.Value) (jsontext.Value, error) {
	switch method {
	case "initialize":
		return marshalPTYValue(rpc.InitializeResult{UserAgent: s.product + "/0.1-test", PlatformFamily: "unix"})
	case "dalgona/settings/read":
		return jsontext.Value(`{"settings":[{"key":"theme","value":"night"}]}`), nil
	case "dalgona/capabilities/read":
		return jsontext.Value(`{}`), nil
	case "dalgona/keywords/list":
		return jsontext.Value(`[{"word":"ultrathink"},{"word":"verify"}]`), nil
	case "dalgona/keywords/match":
		return jsontext.Value(`{"matches":[]}`), nil
	case "model/list":
		return s.modelList()
	case "thread/start", "turn/start", "turn/steer":
		return s.startCall(ctx, method, params)
	default:
		return s.handleAuth(method, params)
	}
}

func (s *firstUsePTYServer) handleAuth(method string, params jsontext.Value) (jsontext.Value, error) {
	switch method {
	case rpc.MethodAuthProviders:
		s.mu.Lock()
		s.stats.providers++
		s.mu.Unlock()
		return marshalPTYValue(rpc.AuthProvidersResponse{Targets: []rpc.AuthDescriptor{{
			Target:      rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "chatgpt"},
			DisplayName: "ChatGPT",
			Flows:       []string{rpc.AuthFlowBrowserCallback},
		}}})
	case rpc.MethodAuthStart:
		return s.authStart()
	case rpc.MethodAuthSubmit:
		s.mu.Lock()
		s.stats.authSubmits++
		s.mu.Unlock()
		return jsontext.Value(`{}`), nil
	case "config/value/write":
		return s.configWrite(params)
	default:
		return humanePTYFeatureHandler(method, params)
	}
}

func (s *firstUsePTYServer) modelList() (jsontext.Value, error) {
	data := []rpc.Model{}
	s.mu.Lock()
	if s.authenticated {
		data = []rpc.Model{{ID: firstUseModel, DisplayName: "First Use Test"}}
	}
	if s.completed {
		s.stats.modelListsAfter++
		s.stats.modelsListedAfter += len(data)
	} else {
		s.stats.modelListsBefore++
		s.stats.modelsListedBefore += len(data)
	}
	s.mu.Unlock()
	return marshalPTYValue(rpc.ModelListResponse{Data: data})
}

func (s *firstUsePTYServer) startCall(ctx context.Context, method string, params jsontext.Value) (jsontext.Value, error) {
	switch method {
	case "turn/start":
		s.mu.Lock()
		s.stats.turnStarts++
		s.mu.Unlock()
		return jsontext.Value(`{}`), nil
	case "turn/steer":
		s.mu.Lock()
		s.stats.turnSteers++
		s.mu.Unlock()
		return jsontext.Value(`{}`), nil
	}
	return s.threadStart(ctx, params)
}

func (s *firstUsePTYServer) threadStart(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	s.mu.Lock()
	s.stats.startAttempts++
	attempt := s.stats.startAttempts
	s.mu.Unlock()
	if attempt == 1 {
		s.enterOnce.Do(func() { close(s.entered) })
		select {
		case <-s.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return nil, errFirstUseNoModel
	}
	s.mu.Lock()
	configured := s.configured
	s.mu.Unlock()
	if !configured {
		return nil, errFirstUseNoModel
	}
	var p rpc.ThreadStartParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.stats.startSuccesses++
	s.stats.successfulModel = p.Model
	s.stats.successfulCwd = p.Cwd
	s.mu.Unlock()
	return marshalPTYValue(rpc.ThreadStartResponse{
		Thread:         rpc.Thread{ID: "first-use-thread", Name: "First use", Status: rpc.ThreadStatus{Type: "idle"}},
		Model:          firstUseModel,
		Cwd:            s.ws,
		ApprovalPolicy: "untrusted",
		Sandbox:        rpc.SandboxPolicy{Type: "workspaceWrite"},
	})
}

func (s *firstUsePTYServer) authStart() (jsontext.Value, error) {
	s.mu.Lock()
	s.stats.authStarts++
	s.mu.Unlock()
	return marshalPTYValue(rpc.AuthStatus{
		TransactionID: firstUseTx,
		Target:        rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "chatgpt"},
		State:         rpc.AuthStateWaiting,
		Challenge:     &rpc.AuthChallenge{Kind: rpc.AuthFlowBrowserCallback, AuthorizationURL: "https://example.test/first-use"},
	})
}

func (s *firstUsePTYServer) markAuthCompleted() {
	s.mu.Lock()
	s.authenticated = true
	s.completed = true
	s.mu.Unlock()
}

func (s *firstUsePTYServer) configWrite(params jsontext.Value) (jsontext.Value, error) {
	var p rpc.ConfigValueWriteParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	if p.KeyPath == "model" {
		if _, ok := p.Value.(string); ok {
			s.mu.Lock()
			s.configured = true
			s.mu.Unlock()
		}
	}
	return jsontext.Value(`{}`), nil
}

func (s *firstUsePTYServer) snapshot() firstUseStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats
}

func TestTUIPTYFirstUse(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("LC_ALL", "C.UTF-8")
	t.Setenv("KITTY_WINDOW_ID", "")
	for _, product := range []string{"dal", "dalgona"} {
		t.Run(product, func(t *testing.T) {
			runFirstUsePTY(t, product)
		})
	}
}

func runFirstUsePTY(t *testing.T, product string) {
	t.Helper()
	server := newFirstUsePTYServer(product)
	env := startHumanePTYSessionWithHandler(t, 120, 36, server.handlerFor, func(history, screen string) bool {
		return strings.Contains(history+"\n"+screen, product) && strings.Contains(screen, "Starting")
	})
	t.Cleanup(server.releaseGate)
	s := env.session
	authorFirstUseDraft(t, s, server)
	expectFirstUseProviderChooser(t, s, server)
	cancelFirstUseLogin(t, s, server)
	signInFirstUse(t, env, s, server)
	chooseFirstUseModel(t, s, server)
	assertFirstUseCalls(t, server)
	if exitCode := s.quitCleanly(t); exitCode != 0 {
		t.Fatalf("%s first-use exit code = %d, want 0", product, exitCode)
	}
}

func authorFirstUseDraft(t *testing.T, s *ptySession, server *firstUsePTYServer) {
	t.Helper()
	s.sendInput(t, firstUseDraft)
	s.waitUntil(t, "authored draft visible during startup", ptyWaitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(screen, firstUseDraft)
	})
	select {
	case <-server.entered:
	case <-time.After(ptyWaitTimeout):
		t.Fatal("initial thread/start never reached the local handler")
	}
	server.releaseGate()
}

func expectFirstUseProviderChooser(t *testing.T, s *ptySession, server *firstUsePTYServer) {
	t.Helper()
	s.waitUntil(t, "no-model provider chooser", ptyWaitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(screen, "No model yet") &&
			strings.Contains(screen, "chatgpt") &&
			!strings.Contains(screen, "Ready")
	})
	s.waitSettled(t, ptySettleQuiet)
	stats := server.snapshot()
	if stats.startAttempts != 1 || stats.startSuccesses != 0 || stats.providers != 1 || stats.turnStarts != 0 {
		t.Fatalf("provider chooser followed calls = %#v, want one failed start and one provider listing", stats)
	}
	if stats.modelListsBefore == 0 || stats.modelsListedBefore != 0 {
		t.Fatalf("provider chooser followed model lists = %#v, want model lists before completion with no models listed", stats)
	}
}

func cancelFirstUseLogin(t *testing.T, s *ptySession, server *firstUsePTYServer) {
	t.Helper()
	s.sendInput(t, "\x1b")
	s.waitUntil(t, "login cancelled with draft kept", ptyWaitTimeout, func(_, screen, _ string) bool {
		return !strings.Contains(screen, "No model yet") &&
			strings.Contains(screen, "/login to sign in") &&
			strings.Contains(screen, firstUseDraft) &&
			!strings.Contains(screen, "Ready")
	})
	s.sendInput(t, "\r")
	s.waitSettled(t, ptySettleQuiet)
	_, screen, _ := s.snapshot()
	stats := server.snapshot()
	if stats.providers != 1 || stats.startAttempts != 1 || stats.turnStarts != 0 ||
		!strings.Contains(screen, firstUseDraft) || strings.Contains(screen, "No model yet") {
		t.Fatalf("cancel or Enter after cancel issued work or lost the draft: calls = %#v\nscreen:\n%s", stats, screen)
	}
}

func assertNoModelBeforeCompletion(t *testing.T, server *firstUsePTYServer) {
	t.Helper()
	stats := server.snapshot()
	if stats.modelListsBefore == 0 {
		t.Fatalf("no model/list before completion: %#v", stats)
	}
	value, err := server.modelList()
	if err != nil {
		t.Fatalf("probe model/list before completion: %v", err)
	}
	var decoded rpc.ModelListResponse
	if err := json.Unmarshal(value, &decoded); err != nil {
		t.Fatalf("decode model/list before completion: %v", err)
	}
	if len(decoded.Data) != 0 {
		t.Fatalf("model/list before completion = %#v, want empty Data", decoded.Data)
	}
	stats = server.snapshot()
	if stats.modelsListedBefore != 0 {
		t.Fatalf("models listed before completion = %#v, want 0 models listed before completion", stats)
	}
}

func signInFirstUse(t *testing.T, env *humanePTYEnv, s *ptySession, server *firstUsePTYServer) {
	t.Helper()
	s.sendInput(t, "\x15")
	s.waitUntil(t, "draft cleared for /login", ptyWaitTimeout, func(_, screen, _ string) bool {
		return !strings.Contains(screen, firstUseDraft)
	})
	s.sendInput(t, "/login \r")
	s.waitUntil(t, "provider chooser reopened by /login", ptyWaitTimeout, func(_, screen, _ string) bool {
		return containsAll(screen, "No model yet", "chatgpt")
	})
	s.sendInput(t, "\r")
	s.waitUntil(t, "provider sign-in method", ptyWaitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(screen, "Browser")
	})
	s.sendInput(t, "\r")
	s.waitUntil(t, "sign-in waiting for provider", ptyWaitTimeout, func(history, screen, _ string) bool {
		return strings.Contains(history+"\n"+screen, "Sign-in URL: https://example.test/first-use")
	})
	stats := server.snapshot()
	if stats.authStarts != 1 || stats.authSubmits != 0 || stats.startSuccesses != 0 {
		t.Fatalf("sign-in start calls = %#v, want one browser start and no submit or thread", stats)
	}
	assertNoModelBeforeCompletion(t, server)
	complete := rpc.AuthCompletedNotification{
		TransactionID: firstUseTx,
		Target:        rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "chatgpt"},
		Provider:      "chatgpt",
		State:         rpc.AuthStateSucceeded,
		Success:       true,
	}
	server.markAuthCompleted()
	if err := env.server.Notify(rpc.MethodAuthCompleted, complete); err != nil {
		t.Fatalf("notify sign-in completion: %v", err)
	}
	s.waitUntil(t, "signed in offers model choice", ptyWaitTimeout, func(_, screen, _ string) bool {
		return containsAll(screen, "Signed in to chatgpt", "/model", "/preset") && !strings.Contains(screen, "No model yet")
	})
	s.waitSettled(t, ptySettleQuiet)
	if stats = server.snapshot(); stats.startSuccesses != 0 || stats.turnStarts != 0 {
		t.Fatalf("sign-in alone started work: calls = %#v", stats)
	}
}

func chooseFirstUseModel(t *testing.T, s *ptySession, server *firstUsePTYServer) {
	t.Helper()
	s.sendInput(t, "/model \r")
	s.waitUntil(t, "model picker", ptyWaitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(screen, "Choose a model") && strings.Contains(screen, firstUseModel)
	})
	s.sendInput(t, "\r")
	s.waitUntil(t, "configured thread ready", ptyWaitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(screen, firstUseModel) && strings.Contains(screen, "Ready")
	})
	s.waitSettled(t, ptySettleQuiet)
}

func assertFirstUseCalls(t *testing.T, server *firstUsePTYServer) {
	t.Helper()
	stats := server.snapshot()
	cwdOK := strings.HasSuffix(stats.successfulCwd, "pty-ws")
	got := stats
	got.successfulCwd = "pty-ws"
	got.modelListsBefore = 0
	got.modelListsAfter = 0
	got.modelsListedBefore = 0
	got.modelsListedAfter = 0
	want := firstUseStats{providers: 2, authStarts: 1, startAttempts: 2, startSuccesses: 1, successfulModel: firstUseModel, successfulCwd: "pty-ws"}
	if !cwdOK || got != want {
		t.Fatalf("first-use RPC effects = %#v, want one failed start, one successful start of %s in the workspace, and no prompt sent", stats, firstUseModel)
	}
	if stats.modelListsBefore <= 0 || stats.modelListsAfter <= 0 || stats.modelsListedBefore != 0 || stats.modelsListedAfter <= 0 {
		t.Fatalf("first-use model phases = %#v, want model lists before and after completion, no models listed before completion, and models listed after completion", stats)
	}
}
