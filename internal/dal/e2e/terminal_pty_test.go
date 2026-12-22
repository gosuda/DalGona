//go:build unix

package e2e

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosuda/dalgona/llmstub"
)

func TestTerminalMatrixQuietStreamPTY(t *testing.T) {
	bin := buildPTYBinaries(t)
	var turns atomic.Int32
	cancelled := make(chan struct{}, 1)
	server := terminalQuietProvider(t, &turns, cancelled)
	s := startPTYSession(t, ptyLaunchOpts{
		bin: bin, baseURL: server.URL + "/v1", wsDir: newPTYWorkspace(t),
		term: "xterm-256color", cols: 120, rows: 40,
		extraEnv: []string{"DAL_NO_MOTION=1"},
	})
	startQuietProbe(t, s)
	for _, size := range []termMatrixSize{{80, 24}, {40, 12}, {32, 5}, {120, 40}} {
		resizeTermMatrix(t, s, size, termMatrixMainScreen)
	}
	if turns.Load() != 1 || len(cancelled) != 0 {
		t.Fatalf("resize changed the live request: turns=%d cancellations=%d", turns.Load(), len(cancelled))
	}
	s.sendInput(t, "\x1b")
	s.waitUntil(t, "armed interrupt", 4*time.Second, func(_, screen, _ string) bool {
		return strings.Contains(screen, "Esc again to interrupt")
	})
	s.sendInput(t, "\x1b")
	s.waitUntil(t, "Stopped without another provider byte", 5*time.Second, func(_, screen, _ string) bool {
		return strings.Contains(screen, "Stopped")
	})
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("Stopped did not cancel the provider request")
	}
	s.sendInput(t, "next probe\r")
	s.waitUntil(t, "next answer and usable prompt", ptyWaitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(screen, "SecondWitness") && strings.Contains(screen, "Send a prompt")
	})
	s.sendInput(t, "/exit\r")
	if code := s.waitExit(t); code != 0 || turns.Load() != 2 {
		t.Fatalf("exit=%d provider turns=%d, want clean exit after exactly two turns", code, turns.Load())
	}
	assertNoLeakedProcesses(t, bin.dir)
}

func startQuietProbe(t *testing.T, s *ptySession) {
	t.Helper()
	s.waitUntil(t, "initialized local thread", ptyWaitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(screen, "Send a prompt") && strings.Contains(s.physicalRow(38), "Ready") &&
			strings.Contains(s.physicalRow(39), "local/qwen-test")
	})
	s.sendInput(t, "quiet probe\r")
	s.waitUntil(t, "first delta before the stalled stream", ptyWaitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(screen, "SilentWitness")
	})
}

func terminalQuietProvider(t *testing.T, turns *atomic.Int32, cancelled chan<- struct{}) *httptest.Server {
	t.Helper()
	stub := llmstub.NewHandler(llmstub.Script{
		Models: []llmstub.Model{{ID: "qwen-test", ContextLength: 32000}},
		Turns: []llmstub.Turn{
			{When: llmstub.When{UserExact: "quiet probe"}, Steps: []llmstub.Step{{Text: "SilentWitness"}, {Finish: "stop"}}},
			{When: llmstub.When{UserExact: "next probe"}, Steps: []llmstub.Step{{Text: "SecondWitness"}, {Finish: "stop"}}},
		},
	}, llmstub.Options{Key: ptyStubKey})
	mux := http.NewServeMux()
	mux.Handle("/", stub)
	mux.HandleFunc("POST /", func(w http.ResponseWriter, r *http.Request) {
		if turns.Add(1) != 1 {
			stub.ServeHTTP(w, r)
			return
		}
		rec := httptest.NewRecorder()
		stub.ServeHTTP(rec, r)
		first, _, found := bytes.Cut(rec.Body.Bytes(), []byte("\n\n"))
		if !found || !bytes.Contains(first, []byte("SilentWitness")) {
			t.Errorf("missing initial scripted delta: status %d, event %q", rec.Code, first)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if _, err := w.Write(rec.Body.Bytes()[:len(first)+2]); err != nil {
			t.Errorf("write first delta: %v", err)
			return
		}
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Errorf("flush first delta: %v", err)
			return
		}
		select {
		case <-r.Context().Done():
			cancelled <- struct{}{}
		case <-time.After(30 * time.Second):
			t.Error("quiet provider reached its safety deadline")
		}
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}
