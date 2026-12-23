package e2e

import (
	"bytes"
	"context"
	json "encoding/json/v2"
	"errors"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gosuda/dalgona/llmstub"
)

const (
	documentedTermGrace         = 5 * time.Second
	documentedShimCleanup       = 2 * time.Second
	documentedOutputDrain       = time.Second
	documentedSignalToExitLimit = documentedTermGrace + documentedShimCleanup + documentedOutputDrain
)

func TestDalSignalPreservesExport(t *testing.T) {
	bin := buildPTYBinaries(t)
	stub := httptest.NewServer(llmstub.NewHandler(loadFixture(t), llmstub.Options{Key: ptyStubKey}))
	t.Cleanup(stub.Close)
	t.Run("interrupt/before-first-turn", func(t *testing.T) {
		s := startSignalTerminal(t, bin, stub.URL)
		requireTerminalExit(t, s, syscall.SIGINT)
	})
	t.Run("interrupt/capture", func(t *testing.T) {
		checkSignalDuringLoginShellCapture(t, bin.dal)
	})
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String()+"/idle", func(t *testing.T) {
			checkTerminalSignal(t, bin, stub.URL, sig, "hello")
		})
		if sig == syscall.SIGHUP {
			continue
		}
		t.Run(sig.String()+"/stream", func(t *testing.T) {
			checkTerminalSignal(t, bin, stub.URL, sig, "take your time")
		})
		t.Run(sig.String()+"/exec", func(t *testing.T) {
			checkCommandSignal(t, bin.dal, sig)
		})
	}
}

func startSignalTerminal(t *testing.T, bin ptyBinaries, url string) *ptySession {
	t.Helper()
	ws := newPTYWorkspace(t)
	s := startPTYSession(t, ptyLaunchOpts{
		bin: bin, baseURL: url + "/v1", wsDir: ws, term: "xterm-256color", cols: 120, rows: 36,
	})
	waitForStartupDock(t, s, filepath.Base(ws), 36)
	return s
}

func checkTerminalSignal(t *testing.T, bin ptyBinaries, url string, sig syscall.Signal, prompt string) {
	t.Helper()
	s := startSignalTerminal(t, bin, url)
	s.sendInput(t, prompt+"\r")
	status := "completed"
	if prompt == "take your time" {
		status = "interrupted"
	}
	s.waitUntil(t, "provider reply", ptyWaitTimeout, func(_, screen, _ string) bool {
		if status == "interrupted" {
			return strings.Contains(screen, "Starting.")
		}
		return strings.Contains(screen, "Hello.") && !strings.Contains(screen, "Working")
	})
	if status == "completed" {
		s.sendInput(t, "\x1b")
		s.waitUntil(t, "idle composer", ptyWaitTimeout, func(_, screen, _ string) bool {
			return strings.Contains(screen, "Esc again to rewind")
		})
	}
	requireTerminalExit(t, s, sig)
	turn := requireSignalExport(t, exportMarkerThread(t, s), prompt, status)
	_, reply, _ := turn.exchange()
	if status == "completed" && reply != "Hello." {
		t.Fatalf("lost completed response after %s: %q", sig, reply)
	}
}

func requireTerminalExit(t *testing.T, s *ptySession, sig syscall.Signal) {
	t.Helper()
	if err := s.cmd.Process.Signal(sig); err != nil {
		t.Fatal(err)
	}
	if code := s.waitExit(t); sig != syscall.SIGHUP && code != 0 {
		_, screen, _ := s.snapshot()
		t.Fatalf("%s: interactive exit %d, want 0:\n%s", sig, code, screen)
	}
}

func requireSignalExport(t *testing.T, raw []byte, prompt, status string) durabilityTurn {
	t.Helper()
	var thread struct {
		Turns []durabilityTurn `json:"turns"`
	}
	if err := json.Unmarshal(raw, &thread); err != nil || len(thread.Turns) != 1 {
		t.Fatalf("want one exported turn: %v: %s", err, raw)
	}
	turn := thread.Turns[0]
	if got, _, _ := turn.exchange(); got != prompt || turn.Status != status {
		t.Fatalf("want %q %s, got %s", prompt, status, raw)
	}
	return turn
}

func commandSignalContext(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	if deadline, ok := t.Deadline(); ok {
		return context.WithTimeout(t.Context(), time.Until(deadline)/2)
	}
	return context.WithCancel(t.Context())
}

func checkCommandSignal(t *testing.T, bin string, sig syscall.Signal) {
	t.Helper()
	const script = `{"models":[{"id":"qwen-test","context_length":32000}],"turns":[
		{"id":"writer","when":{"user_exact":"start writer"},"steps":[{"tool_call":{"id":"write","name":"exec","arguments":{"command":"echo $$ > marker; read -r line < release; echo leaked >> marker"}}},{"finish":"tool_calls"}]}]}`
	fixture, err := llmstub.Parse("writer.json", []byte(script))
	if err != nil {
		t.Fatal(err)
	}
	stub := newStub(t, fixture, new(bytes.Buffer))
	home := filepath.Join(t.TempDir(), "달 home")
	writePTYConfig(t, home, stub.URL+"/v1")
	inheritShellEnvironmentToIsolateSignalPhases(t, home)
	cmd := exec.CommandContext(t.Context(), bin, "--approval", "yolo", "--sandbox", "off", "-p", "start writer", "--json")
	cmd.Dir = newPTYWorkspace(t)
	cmd.Env = cleanProcessEnv([]string{"HOME=" + t.TempDir(), "DAL_HOME=" + home, "LOCAL_LLM_KEY=" + stubKey})
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, os.Stderr
	gate := writerGate(t, cmd.Dir)
	defer gate.Close()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = cmd.Wait()
		close(exited)
	}()
	defer func() {
		select {
		case <-exited:
		default:
			_ = cmd.Process.Kill()
			<-exited
		}
		if t.Failed() {
			t.Logf("writer output: %s", &output)
		}
	}()
	marker := filepath.Join(cmd.Dir, "marker")
	started, cancelStart := commandSignalContext(t)
	defer cancelStart()
	pid := waitForWriter(t, started, marker, exited)
	refusal, cancelRefusal := commandSignalContext(t)
	defer cancelRefusal()
	requireSessionRefusal(t, refusal, cmd, home)
	requireSignalStops(t, cmd.Process, sig, exited)
	if cmd.ProcessState.ExitCode() != 1 {
		t.Fatalf("stop: %s: want interrupted exit 1: %v: %s", sig, waitErr, &output)
	}
	checkWriterStopped(t, pid, marker)
	if _, err := gate.WriteString("resume\n"); err != nil {
		t.Fatal(err)
	}
	requireSignalExport(t, exportMarkerThread(t, &ptySession{cmd: cmd}), "start writer", "interrupted")
	checkWriterStopped(t, pid, marker)
}

func requireSignalStops(t *testing.T, dal *os.Process, sig syscall.Signal, exited <-chan struct{}) {
	t.Helper()
	if err := dal.Signal(sig); err != nil {
		t.Fatalf("stop: send %s: %v", sig, err)
	}
	select {
	case <-exited:
	case <-time.After(documentedSignalToExitLimit):
		t.Fatalf("stop: dal still runs %s after %s", documentedSignalToExitLimit, sig)
	}
}

func inheritShellEnvironmentToIsolateSignalPhases(t *testing.T, home string) {
	t.Helper()
	path := filepath.Join(home, "config.toml")
	settings, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append([]byte("shell_env = \"inherit\"\n"), settings...), 0o600); err != nil {
		t.Fatal(err)
	}
}

func checkSignalDuringLoginShellCapture(t *testing.T, bin string) {
	t.Helper()
	const script = `{"models":[{"id":"qwen-test","context_length":32000}],"turns":[
		{"id":"writer","when":{"user_exact":"start writer"},"steps":[{"tool_call":{"id":"write","name":"exec","arguments":{"command":"echo $$ > marker; read -r line < release; echo leaked >> marker"}}},{"finish":"tool_calls"}]}]}`
	fixture, err := llmstub.Parse("writer.json", []byte(script))
	if err != nil {
		t.Fatal(err)
	}
	stub := newStub(t, fixture, new(bytes.Buffer))
	home := filepath.Join(t.TempDir(), "달 home")
	writePTYConfig(t, home, stub.URL+"/v1")
	cmd := exec.CommandContext(t.Context(), bin, "--approval", "yolo", "--sandbox", "off", "-p", "start writer", "--json")
	cmd.Dir = newPTYWorkspace(t)
	started := filepath.Join(cmd.Dir, "capture-started")
	shellPID := filepath.Join(cmd.Dir, "capture-shell.pid")
	shell := writeSlowLoginShell(t, filepath.Join(cmd.Dir, "slow-shell"), started, shellPID)
	t.Cleanup(func() { killLoginShellCaptureGroup(shellPID) })
	cmd.Env = cleanProcessEnv([]string{"HOME=" + t.TempDir(), "DAL_HOME=" + home, "LOCAL_LLM_KEY=" + stubKey, "SHELL=" + shell})
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = cmd.Wait()
		close(exited)
	}()
	defer func() {
		select {
		case <-exited:
		default:
			_ = cmd.Process.Kill()
			<-exited
		}
		if t.Failed() {
			t.Logf("capture output: %s", &output)
		}
	}()
	captureCtx, cancelCapture := commandSignalContext(t)
	defer cancelCapture()
	waitForPath(t, captureCtx, started, exited)
	requireSignalStops(t, cmd.Process, syscall.SIGINT, exited)
	if cmd.ProcessState.ExitCode() != 1 {
		t.Fatalf("capture: want interrupted exit 1: %v: %s", waitErr, &output)
	}
}

func killLoginShellCaptureGroup(pidFile string) {
	data, err := os.ReadFile(pidFile)
	if err != nil {
		return
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err == nil && pid > 1 {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
}

func writeSlowLoginShell(t *testing.T, path, started, pidFile string) string {
	t.Helper()
	body := "#!/bin/sh\n" +
		"echo $$ > '" + pidFile + "'\n" +
		": > '" + started + "'\n" +
		"printf '%s\\n' 'RC_VAR=from_capture' '__DALGONA_ENV_END__'\n" +
		"sleep 30 &\n"
	if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func waitForPath(t *testing.T, ctx context.Context, path string, exited <-chan struct{}) {
	t.Helper()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		select {
		case <-exited:
			t.Fatalf("capture: dal exited before the login shell capture started")
		case <-ctx.Done():
			t.Fatalf("capture: login shell capture did not start: %v", ctx.Err())
		case <-tick.C:
		}
	}
}

func writerGate(t *testing.T, dir string) *os.File {
	t.Helper()
	release := filepath.Join(dir, "release")
	if err := syscall.Mkfifo(release, 0o600); err != nil {
		t.Fatal(err)
	}
	gate, err := os.OpenFile(release, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	return gate
}

func requireSessionRefusal(t *testing.T, ctx context.Context, owner *exec.Cmd, home string) {
	t.Helper()
	journals, err := filepath.Glob(filepath.Join(home, "sessions", "*", "journal.jsonl"))
	if err != nil || len(journals) != 1 {
		t.Fatalf("expected one active journal: %v: %v", journals, err)
	}
	id := filepath.Base(filepath.Dir(journals[0]))
	other := exec.CommandContext(ctx, owner.Path, "--resume", id, "-p", "overwrite writer")
	other.Dir, other.Env = owner.Dir, owner.Env
	out, err := other.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("refusal: the second dal did not end: %v: %s", ctx.Err(), out)
	}
	if err == nil || !bytes.Contains(out, []byte("another dal process owns session "+id)) {
		t.Fatalf("refusal: want named session refusal: %v: %s", err, out)
	}
}

func waitForWriter(t *testing.T, ctx context.Context, marker string, exited <-chan struct{}) int {
	t.Helper()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		data, err := os.ReadFile(marker)
		if err == nil && bytes.HasSuffix(data, []byte("\n")) {
			return liveWriterPID(t, data)
		}
		select {
		case <-exited:
			t.Fatalf("start: writer command exited before publishing its marker: %v", err)
		case <-ctx.Done():
			t.Fatalf("start: no writer marker: %v: %v", ctx.Err(), err)
		case <-tick.C:
		}
	}
}

func liveWriterPID(t *testing.T, marker []byte) int {
	t.Helper()
	pid, err := strconv.Atoi(strings.TrimSpace(string(marker)))
	if err != nil || pid <= 1 || syscall.Kill(pid, 0) != nil {
		t.Fatalf("start: expected live writer, marker %q", marker)
	}
	return pid
}

func checkWriterStopped(t *testing.T, pid int, marker string) {
	t.Helper()
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("writer %d not reaped: %v", pid, err)
	}
	if data, err := os.ReadFile(marker); err != nil || string(data) != strconv.Itoa(pid)+"\n" {
		t.Fatalf("writer continued: %q: %v", data, err)
	}
}

func TestDaemonRefusesSecondOwnerUntilCleanSignalExit(t *testing.T) {
	run := newDurabilityRun(t)
	var id string
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		daemon, client := run.start(t, make(durabilityEvents, 1))
		if id == "" {
			id = run.prompt(t, "-p", "remember cedar", "--json")
		}
		requireRefusedOwner(t, run)
		turns := durabilityExport(t, client, id)
		if len(turns) != 1 || turns[0].Status != "completed" {
			t.Fatalf("owner lost thread: %+v", turns)
		}
		if prompt, reply, command := turns[0].exchange(); prompt != "remember cedar" || reply != "Cedar recorded." || command != "" {
			t.Fatalf("thread changed: %+v", turns)
		}
		requireDaemonShutdown(t, daemon, run.home, sig)
	}
}

func requireDaemonShutdown(t *testing.T, daemon *exec.Cmd, home string, sig syscall.Signal) {
	t.Helper()
	if err := daemon.Process.Signal(sig); err != nil {
		t.Fatal(err)
	}
	stop := time.AfterFunc(5*time.Second, func() { _ = daemon.Process.Kill() })
	err := daemon.Wait()
	stop.Stop()
	if err != nil {
		t.Fatalf("daemon shutdown on %s: %v", sig, err)
	}
	if _, err := os.Lstat(filepath.Join(home, "dalgona.sock")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket not removed on %s: %v", sig, err)
	}
}

func requireRefusedOwner(t *testing.T, run durabilityRun) {
	t.Helper()
	socket := filepath.Join(run.home, "dalgona.sock")
	before, err := os.Stat(socket)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	other := exec.CommandContext(ctx, run.bin, "daemon")
	other.Dir, other.Env = run.workspace, run.env
	out, err := other.CombinedOutput()
	if err == nil || !bytes.Contains(out, []byte("another dalgona process owns "+run.home)) {
		t.Fatalf("expected named ownership refusal: %v: %s", err, out)
	}
	if after, err := os.Stat(socket); err != nil || !os.SameFile(before, after) {
		t.Fatalf("contender changed owner socket: %v", err)
	}
}
