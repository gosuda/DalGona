//go:build unix

package exec

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"os"
	osExec "os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

func TestHelperSpawnLeasedBackgroundAndExit(t *testing.T) {
	runsDir := os.Getenv("DALGONA_TEST_LEASE_RUNS_DIR")
	if runsDir == "" {
		return
	}
	pidFile := os.Getenv("DALGONA_TEST_LEASE_PID_FILE")
	cwd := os.Getenv("DALGONA_TEST_LEASE_CWD")
	local, err := runner.NewLocal(runsDir)
	if err != nil {
		t.Fatal(err)
	}
	et := New()
	cmd := fmt.Sprintf("echo $$ > %q; exec sleep 900", pidFile)
	args := fmt.Sprintf(`{"command":%q,"background":true,"job_id":"orphan-lease","lease_ms":120000}`, cmd)
	env := tool.Env{Runner: local, Cwd: cwd, Sandbox: runner.Sandbox{Mode: runner.SandboxOff}}
	if _, err := et.Run(t.Context(), tool.Call{ID: "call-orphan", Args: jsontext.Value(args)}, env); err != nil {
		t.Fatal(err)
	}
	waitFileNonEmpty(t, pidFile, 30*time.Second)
	if !pidAlive(readPIDFromFile(t, pidFile)) {
		t.Fatal("writer exited before lease renewal")
	}
	if err := local.RenewLease(t.Context(), "call-orphan", 800*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	syscall.Exit(0)
}

func TestExecBackgroundLeaseEnforcedAfterHostExit(t *testing.T) {
	runsDir := t.TempDir()
	cwd := t.TempDir()
	pidFile := filepath.Join(t.TempDir(), "child.pid")

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	helper := osExec.CommandContext(t.Context(), exe, "-test.run=^TestHelperSpawnLeasedBackgroundAndExit$")
	helper.Env = append(os.Environ(),
		"DALGONA_TEST_LEASE_RUNS_DIR="+runsDir,
		"DALGONA_TEST_LEASE_PID_FILE="+pidFile,
		"DALGONA_TEST_LEASE_CWD="+cwd,
	)
	if runErr := helper.Run(); runErr != nil {
		t.Fatalf("helper failed: %v", runErr)
	}

	pid := readPIDFromFile(t, pidFile)
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	lease := shimLeaseDeadline(t, filepath.Join(runsDir, "call-orphan"))

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if !pidAlive(pid) && exitFileExists(runsDir, "call-orphan") {
			requireLeaseElapsedAtExit(t, runsDir, lease)
			if _, err := os.Stat(filepath.Join(runsDir, "call-orphan", "cancel")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("cancel file exists after lease expiry (err=%v); want detached shim lease enforcement without host cancel", err)
			}
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatalf("background process pid=%d survived past 800ms lease after owner exit (alive=%v exitFile=%v)", pid, pidAlive(pid), exitFileExists(runsDir, "call-orphan"))
}

func requireLeaseElapsedAtExit(t *testing.T, runsDir string, deadline time.Time) {
	t.Helper()
	local, err := runner.NewLocal(runsDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = local.Close() }()
	out, err := local.Read(t.Context(), "call-orphan", 0)
	if err != nil {
		t.Fatal(err)
	}
	if out.Exit == nil || out.Exit.EndedAt.Before(deadline) {
		t.Fatalf("exit %+v before orphan lease deadline %v", out.Exit, deadline)
	}
}

func TestExecBackgroundLeaseRenewalKeepsShimAliveThenExpires(t *testing.T) {
	synctest.Test(t, checkBackgroundLeaseClock)
	runsDir := t.TempDir()
	local, err := runner.NewLocal(runsDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = local.Close() })
	et := New()
	t.Cleanup(func() { _ = et.Close() })
	env := tool.Env{Runner: local, Cwd: t.TempDir(), Sandbox: runner.Sandbox{Mode: runner.SandboxOff}}

	runDir := filepath.Join(runsDir, "renew-start")
	pid, checkpoint := startRenewalWriter(t, et, env, runDir)
	renewRunningShim(t, et, env, runDir)
	requireRenewalCheckpoint(t, checkpoint, env.Cwd, runDir, pid)
	if err := local.RenewLease(t.Context(), "renew-start", time.Nanosecond); err != nil {
		t.Fatal(err)
	}
	if deadline := shimLeaseDeadline(t, runDir); deadline.After(time.Now()) {
		t.Fatalf("expected past lease deadline, got %v", deadline)
	}
	if err := runner.AwaitExit(t.Context(), local, "renew-start", 30*time.Second); err != nil {
		t.Fatalf("shim did not expire after polling stopped: %v", err)
	}
	if pidAlive(pid) {
		t.Fatalf("writer %d survived shim expiry", pid)
	}
	if _, err := os.Stat(filepath.Join(runDir, "cancel")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected shim expiry without host cancellation, stat cancel: %v", err)
	}
}

func startRenewalWriter(t *testing.T, et *Tool, env tool.Env, runDir string) (int, *os.File) {
	t.Helper()
	path := filepath.Join(env.Cwd, "checkpoint")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	gate, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = gate.Close() })
	cmd := fmt.Sprintf(`echo $$ > ready; read -r token < checkpoint; read -r deadline < %q; echo "$deadline" > observed; exec sleep 900`, filepath.Join(runDir, "lease"))
	args := fmt.Sprintf(`{"command":%q,"background":true,"job_id":"renew-job","lease_ms":120000}`, cmd)
	mustExecCall(t, et, env, "renew-start", args)
	pidFile := filepath.Join(env.Cwd, "ready")
	waitFileNonEmpty(t, pidFile, 30*time.Second)
	return readPIDFromFile(t, pidFile), gate
}

func requireRenewalCheckpoint(t *testing.T, gate *os.File, cwd, runDir string, pid int) {
	t.Helper()
	deadline := shimLeaseDeadline(t, runDir)
	if _, err := gate.WriteString("observe\n"); err != nil {
		t.Fatal(err)
	}
	observed := filepath.Join(cwd, "observed")
	waitFileNonEmpty(t, observed, 30*time.Second)
	data, err := os.ReadFile(observed)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(data)) != strconv.FormatInt(deadline.UnixNano(), 10) || !deadline.After(time.Now()) || !pidAlive(pid) {
		t.Fatalf("writer %d observed %q, want live with future lease %v", pid, data, deadline)
	}
}

func checkBackgroundLeaseClock(t *testing.T) {
	run := newBGCloseTestRunner(false)
	et := New()
	defer func() { _ = et.Close() }()
	env := tool.Env{Runner: run, Cwd: "/", Sandbox: runner.Sandbox{Mode: runner.SandboxOff}}
	mustExecCall(t, et, env, "leased", `{"command":"sleep 30","background":true,"lease_ms":1200}`)
	time.Sleep(750 * time.Millisecond)
	mustExecCall(t, et, env, "renew", `{"action":"poll","job_id":"leased"}`)
	time.Sleep(750 * time.Millisecond)
	synctest.Wait()
	listed := mustExecCall(t, et, env, "list", `{"action":"list"}`)
	if run.signalCount("leased") != 0 || !strings.Contains(string(listed.Output), "job_id=leased status=running") {
		t.Fatalf("job failed to survive its original lease: %s", listed.Output)
	}
	time.Sleep(450 * time.Millisecond)
	synctest.Wait()
	if run.signalCount("leased") != 1 {
		t.Fatal("unpolled job did not receive TERM at its renewed deadline")
	}
	time.Sleep(et.grace)
	synctest.Wait()
	expired := mustExecCall(t, et, env, "expired", `{"action":"poll","job_id":"leased"}`)
	if run.signalCount("leased") != 2 || !strings.Contains(string(expired.Output), "status=expired") {
		t.Fatalf("job not killed after renewed lease expired: %s", expired.Output)
	}
}

func renewRunningShim(t *testing.T, et *Tool, env tool.Env, runDir string) {
	t.Helper()
	job, ok := et.jobs.lookup("renew-job")
	if !ok {
		t.Fatal("missing renewed background job")
	}
	deadline := shimLeaseDeadline(t, runDir)
	for lease := 3 * time.Minute; lease <= 8*time.Minute; lease += time.Minute {
		args := fmt.Sprintf(`{"action":"poll","job_id":"renew-job","lease_ms":%d}`, lease.Milliseconds())
		earliest := time.Now().Add(lease)
		polled := mustExecCall(t, et, env, "renew-poll", args)
		if !strings.Contains(string(polled.Output), "status=running") {
			t.Fatalf("poll during renewal = %q, want status=running", polled.Output)
		}
		renewed := shimLeaseDeadline(t, runDir)
		job.mu.Lock()
		host := job.deadline
		job.mu.Unlock()
		if host.Before(earliest) {
			t.Fatalf("host lease ends at %v, want at least %v", host, earliest)
		}
		if !renewed.After(deadline) || renewed.Before(earliest) {
			t.Fatalf("poll did not extend shim lease: %v -> %v", deadline, renewed)
		}
		deadline = renewed
	}
}

func shimLeaseDeadline(t *testing.T, dir string) time.Time {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "lease"))
	if err != nil {
		t.Fatal(err)
	}
	ns, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return time.Unix(0, ns)
}

func waitFileNonEmpty(t *testing.T, path string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path)
		if err == nil && strings.TrimSpace(string(data)) != "" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", path)
}

func readPIDFromFile(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read pid file: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		t.Fatalf("invalid pid %q", string(data))
	}
	return pid
}

func pidAlive(pid int) bool {
	return syscall.Kill(pid, 0) == nil
}

func exitFileExists(runsDir, id string) bool {
	_, err := os.Stat(filepath.Join(runsDir, id, "exit"))
	return err == nil
}
