//go:build linux

package runner

import (
	"bufio"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestProcessGroupDrainedZombieOnly(t *testing.T) {
	cmd := exec.Command("true")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pgid := cmd.Process.Pid
	var exited unix.Siginfo
	if err := unix.Waitid(unix.P_PID, pgid, &exited, unix.WEXITED|unix.WNOWAIT, nil); err != nil {
		t.Fatalf("wait for zombie child = %v, want nil", err)
	}
	if processGroupGone(pgid) {
		t.Fatal("processGroupGone zombie-only group = true, want false")
	}
	if !processGroupDrained(pgid) {
		t.Fatal("processGroupDrained zombie-only group = false, want true")
	}
	if waitErr := cmd.Wait(); waitErr != nil {
		t.Fatalf("zombie reap = %v, want nil", waitErr)
	}
	if !processGroupGone(pgid) {
		t.Fatal("processGroupGone reaped group = false, want true")
	}
}

func TestProcessGroupDrainedLiveGroup(t *testing.T) {
	cmd := exec.Command("sh", "-c", "echo ready; exec sleep 30")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pgid := cmd.Process.Pid
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	ready, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if ready != "ready\n" {
		t.Fatalf("child said %q, want ready", ready)
	}
	if processGroupStopped(pgid) {
		t.Fatal("processGroupStopped live group = true, want false")
	}
	if processGroupDrained(pgid) {
		t.Fatal("processGroupDrained live group = true, want false")
	}
}

func TestLocal_killsEscapedDescendantsAndReaps(t *testing.T) {
	dir := t.TempDir()
	local := newTestLocal(t, filepath.Join(dir, "runs"))
	outsider := exec.Command("sleep", "300")
	outsider.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := outsider.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = outsider.Process.Kill()
		_ = outsider.Wait()
	})
	t.Run("setsid-pipe-holder-on-exit", func(t *testing.T) {
		runEscapedExitCase(t, local, dir)
	})
	t.Run("setsid-term-ignored-canceled", func(t *testing.T) {
		runEscapedCancelCase(t, local, dir)
	})
	t.Run("setpgid-env-cleared", func(t *testing.T) {
		runSetpgidClearedEnvCase(t, local, dir)
	})
	t.Run("setsid-reopened-local", func(t *testing.T) {
		runEscapedReopenCase(t, dir)
	})
	t.Run("setsid-abort-spawn", func(t *testing.T) {
		runEscapedAbortSpawnCase(t, local, dir)
	})
	if !processIsAlive(outsider.Process.Pid) {
		t.Fatal("unrelated setsid process was killed")
	}
}

func runEscapedExitCase(t *testing.T, local *Local, dir string) {
	t.Helper()
	scratch := t.TempDir()
	pidFile := filepath.Join(scratch, "pid")
	ready := filepath.Join(scratch, "ready")
	script := `setsid sh -c 'echo $$ > "$1"; : > "$2"; exec sleep 300' _ "$1" "$2" &`
	startTestProcess(t, local, ProcessSpec{
		ID:      "esc-exit",
		Argv:    []string{"sh", "-c", script, "_", pidFile, ready},
		Dir:     dir,
		Sandbox: Sandbox{Mode: SandboxOff},
	})
	waitForReadyFile(t, ready)
	state := waitForBoundedExit(t, local, "esc-exit")
	if state.Exit.Code != 0 {
		t.Fatalf("exit = %+v, want 0", state.Exit)
	}
	pid := readTestPID(t, pidFile)
	requireProcGone(t, pid)
}

func runEscapedCancelCase(t *testing.T, local *Local, dir string) {
	t.Helper()
	scratch := t.TempDir()
	pidFile := filepath.Join(scratch, "pid")
	ready := filepath.Join(scratch, "ready")
	script := `setsid sh -c 'trap "" TERM; echo $$ > "$1"; : > "$2"; exec sleep 300' _ "$1" "$2" & sleep 300`
	startTestProcess(t, local, ProcessSpec{
		ID:      "esc-cancel",
		Argv:    []string{"sh", "-c", script, "_", pidFile, ready},
		Dir:     dir,
		Sandbox: Sandbox{Mode: SandboxOff},
	})
	waitForReadyFile(t, ready)
	pid := readTestPID(t, pidFile)
	if err := local.Signal(t.Context(), "esc-cancel", SignalTerm); err != nil {
		t.Fatal(err)
	}
	if err := local.Signal(t.Context(), "esc-cancel", SignalKill); err != nil {
		t.Fatal(err)
	}
	state := waitForBoundedExit(t, local, "esc-cancel")
	if state.Exit.Code == 0 {
		t.Fatalf("exit = %+v, want nonzero signal exit", state.Exit)
	}
	requireProcGone(t, pid)
}

func runSetpgidClearedEnvCase(t *testing.T, local *Local, dir string) {
	t.Helper()
	scratch := t.TempDir()
	pidFile := filepath.Join(scratch, "pid")
	ready := filepath.Join(scratch, "ready")
	script := `set -m; env -i sh -c 'echo $$ > "$1"; : > "$2"; exec sleep 300' _ "$1" "$2" >/dev/null 2>&1 & sleep 300`
	startTestProcess(t, local, ProcessSpec{
		ID:      "esc-setpgid",
		Argv:    []string{"sh", "-c", script, "_", pidFile, ready},
		Dir:     dir,
		Sandbox: Sandbox{Mode: SandboxOff},
	})
	waitForReadyFile(t, ready)
	pid := readTestPID(t, pidFile)
	if err := local.Signal(t.Context(), "esc-setpgid", SignalTerm); err != nil {
		t.Fatal(err)
	}
	state := waitForBoundedExit(t, local, "esc-setpgid")
	if state.Exit.Code == 0 {
		t.Fatalf("exit = %+v, want nonzero exit", state.Exit)
	}
	requireProcGone(t, pid)
}

func runEscapedReopenCase(t *testing.T, dir string) {
	t.Helper()
	runsDir := filepath.Join(t.TempDir(), "runs")
	first := newTestLocal(t, runsDir)
	scratch := t.TempDir()
	pidFile := filepath.Join(scratch, "pid")
	ready := filepath.Join(scratch, "ready")
	script := `setsid sh -c 'echo $$ > "$1"; : > "$2"; exec sleep 300' _ "$1" "$2" >/dev/null 2>&1 & sleep 300`
	startTestProcess(t, first, ProcessSpec{
		ID:      "esc-reopen",
		Argv:    []string{"sh", "-c", script, "_", pidFile, ready},
		Dir:     dir,
		Sandbox: Sandbox{Mode: SandboxOff},
	})
	waitForReadyFile(t, ready)
	pid := readTestPID(t, pidFile)
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := newTestLocal(t, runsDir)
	defer func() { _ = reopened.Close() }()
	if err := reopened.Signal(t.Context(), "esc-reopen", SignalKill); err != nil {
		t.Fatal(err)
	}
	waitForBoundedExit(t, reopened, "esc-reopen")
	requireProcGone(t, pid)
}

func runEscapedAbortSpawnCase(t *testing.T, local *Local, dir string) {
	t.Helper()
	id := "esc-abort"
	runDir := filepath.Join(local.dir, id)
	scratch := t.TempDir()
	pidFile := filepath.Join(scratch, "pid")
	ready := filepath.Join(scratch, "ready")
	gate := newShimGate(t, "group")
	oldWriteSpawnPID := writeSpawnPIDFunc
	writeSpawnPIDFunc = func(_ string, _ int) error {
		gate.await(t)
		waitForReadyFile(t, ready)
		gate.release()
		return errTestSpawnFailure
	}
	t.Cleanup(func() { writeSpawnPIDFunc = oldWriteSpawnPID })
	script := `setsid sh -c 'echo $$ > "$1"; : > "$2"; exec sleep 300' _ "$1" "$2" >/dev/null 2>&1 & sleep 300`
	spec := ProcessSpec{
		ID:      id,
		Argv:    []string{"sh", "-c", script, "_", pidFile, ready},
		Dir:     dir,
		Env:     gate.env(nil),
		Sandbox: Sandbox{Mode: SandboxOff},
	}
	if err := local.Start(t.Context(), spec); !errors.Is(err, errTestSpawnFailure) {
		t.Fatalf("Start error = %v, want test spawn failure", err)
	}
	pid := readTestPID(t, pidFile)
	requireProcGone(t, pid)
	if _, err := os.Stat(runDir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("run directory remains after abortSpawn: %v", err)
	}
}

func waitForReadyFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s did not appear", path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func readTestPID(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		data, err := os.ReadFile(path)
		if err == nil {
			if pid, convErr := strconv.Atoi(strings.TrimSpace(string(data))); convErr == nil && pid > 0 {
				return pid
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("read pid from %s: %v", path, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func requireProcGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		if errors.Is(err, fs.ErrNotExist) {
			return
		}
		if time.Now().After(deadline) {
			env, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("descendant pid %d still present in /proc (stat=%q err=%v envHasRunID=%v)", pid, strings.TrimSpace(string(stat)), err, strings.Contains(string(env), runIDEnvironment+"="))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

const escapee = `echo $$ > "$1"; sleep 300; :`

func TestStopSignalPassCostDoesNotGrowWithChainDepth(t *testing.T) {
	withAndWithoutListing(t, func(t *testing.T) {
		local := newTestLocal(t, filepath.Join(t.TempDir(), "runs"))
		gate, log := newGate(t, t.TempDir()), filepath.Join(t.TempDir(), "chain")
		target := startRunTarget(t, local, "deep", chainLink, gate, log, chainLink)
		const links = 64
		startChain(t, gate, log, links)
		reads := 0
		onProcRead(t, func(string) { reads++ })

		if err := signalDescendantPIDs(target, SignalTerm); err != nil {
			t.Fatal(err)
		}
		if budget := signalReadBudget(t, links); reads > budget {
			t.Fatalf("one signal pass read %d files over %d chained processes, want at most %d", reads, links, budget)
		}
		if err := signalDescendantPIDs(target, SignalKill); err != nil {
			t.Fatal(err)
		}
		requireChainGone(t, log, links)
	})
}

func startChain(t *testing.T, gate, log string, links int) {
	t.Helper()
	for link := 1; link <= links; link++ {
		openGate(t, gate)
		nthPID(t, log, link)
	}
}

func signalReadBudget(t *testing.T, links int) int {
	t.Helper()
	if !procChildrenListed() {
		return procEntryCount(t)*2 + links*24
	}
	return links * 16
}

func procEntryCount(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir("/proc")
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

func requireNeverSignalled(t *testing.T, target runTarget, reused int, echo func()) {
	t.Helper()
	for _, walked := range []bool{false, true} {
		pass := newDescendantPass(target)
		pass.walked = walked
		if err := signalDescendant(reused, pass, syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		echo()
	}
}

func TestStopAtExitKillsAProcessThatClearedItsEnvironment(t *testing.T) {
	local := newTestLocal(t, filepath.Join(t.TempDir(), "runs"))
	scratch := t.TempDir()
	report, pidFile := newGate(t, scratch), filepath.Join(scratch, "cleared")
	startTestProcess(t, local, ProcessSpec{
		ID: "at-exit",
		Argv: []string{
			"sh", "-c",
			`env -i setsid sh -c "$3" _ "$1" >/dev/null 2>&1 & read pid < "$1"; echo "$pid" > "$2"`,
			"_", report, pidFile, sleeper,
		},
		Dir:     scratch,
		Sandbox: Sandbox{Mode: SandboxOff},
	})
	waitForBoundedExit(t, local, "at-exit")
	cleared := readTestPID(t, pidFile)
	t.Cleanup(func() { _ = syscall.Kill(cleared, syscall.SIGKILL) })

	if procChildrenListed() {
		requireProcGone(t, cleared)
	}
}

func TestStopDoesNotWaitForAProcessItMayNotSignal(t *testing.T) {
	withAndWithoutListing(t, func(t *testing.T) {
		local := newTestLocal(t, filepath.Join(t.TempDir(), "runs"))
		scratch := t.TempDir()
		deniedFile, markedFile := filepath.Join(scratch, "denied"), filepath.Join(scratch, "marked")
		target := startRunTarget(t, local, "denied",
			`env -i setsid sh -c "$3" _ "$1" & setsid sh -c "$3" _ "$2" & sleep 300`, deniedFile, markedFile, sleeper)
		denied, marked := readTestPID(t, deniedFile), readTestPID(t, markedFile)
		t.Cleanup(func() { _ = syscall.Kill(denied, syscall.SIGKILL) })
		freezeProcess(t, target.shimPID)
		denySignals(t, denied)

		if found := runDescendantPIDs(target); !slices.Contains(found, marked) || slices.Contains(found, denied) {
			t.Fatalf("descendants = %v, want %d without the denied %d", found, marked, denied)
		}
		if err := signalRun(target.shim(), target.pgid, target.runID, SignalKill); err != nil {
			t.Fatalf("signal = %v, want nil", err)
		}
		waitForRunStopped(t, target)
		if stat, ok := readProcStat(denied); !ok || stat.state == "Z" {
			t.Fatalf("denied process %d was signalled", denied)
		}
	})
}

func denySignals(t *testing.T, denied int) {
	t.Helper()
	kill := signalPermission
	signalPermission = func(pid int, signal syscall.Signal) error {
		if pid == denied {
			return syscall.EPERM
		}
		return kill(pid, signal)
	}
	t.Cleanup(func() { signalPermission = kill })
}

func waitForRunStopped(t *testing.T, target runTarget) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !runStopped(target) {
		if time.Now().After(deadline) {
			t.Fatalf("runStopped = false with only denied processes left")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestStopCountsEveryDiscoveredProcessAgainstTheBound(t *testing.T) {
	withAndWithoutListing(t, func(t *testing.T) {
		const width = 32
		limit := treeLimit
		treeLimit = 8
		t.Cleanup(func() { treeLimit = limit })
		local := newTestLocal(t, filepath.Join(t.TempDir(), "runs"))
		log := filepath.Join(t.TempDir(), "wide")
		target := startRunTarget(t, local, "wide",
			`n=0; while [ $n -lt "$2" ]; do setsid sleep 300 & echo $! >> "$1"; n=$((n+1)); done; wait`,
			log, strconv.Itoa(width))
		nthPID(t, log, width)

		found := runDescendantPIDs(target)
		if bounded := len(found) <= treeLimit; bounded != procChildrenListed() {
			t.Fatalf("one pass found %d of %d processes with listing = %v", len(found), width, procChildrenListed())
		}
		if runStopped(target) {
			t.Fatal("runStopped = true for a wide tree")
		}
		if err := local.Signal(t.Context(), "wide", SignalKill); err != nil {
			t.Fatal(err)
		}
		waitForBoundedExit(t, local, "wide")
		requireChainGone(t, log, width)
	})
}

func TestStopReadsNoMoreThreadsPastTheBound(t *testing.T) {
	limit, read, reads := treeLimit, readProcFile, 0
	treeLimit = 2
	readProcFile = func(string) ([]byte, error) {
		reads++
		return []byte("2 3 4 "), nil
	}
	t.Cleanup(func() { treeLimit, readProcFile = limit, read })

	if children, err := procChildren(os.Getpid()); err != nil || len(children) != 3 || reads != 1 {
		t.Fatalf("children = %v after %d thread reads, error %v, want one read past the bound", children, reads, err)
	}
}

const sleeper = `echo $$ > "$1"; exec sleep 300`

func TestStopReadsOnlyTheRunsOwnProcesses(t *testing.T) {
	withAndWithoutListing(t, func(t *testing.T) {
		local := newTestLocal(t, filepath.Join(t.TempDir(), "runs"))
		scratch := t.TempDir()
		stopped := startRunTarget(t, local, "stopped",
			`(setsid sh -c "$2" _ "$1" &) ; sleep 300`, filepath.Join(scratch, "stopped"), escapee)
		other := startRunTarget(t, local, "other",
			`setsid sh -c "$2" _ "$1" & sleep 300`, filepath.Join(scratch, "other"), escapee)
		startUnrelated(t, 64)
		reparented := readTestPID(t, filepath.Join(scratch, "stopped"))
		bystander := readTestPID(t, filepath.Join(scratch, "other"))
		own := processSubtree(t, stopped.shimPID)
		var read []string
		onProcRead(t, func(path string) { read = append(read, path) })

		if runStopped(stopped) {
			t.Fatal("runStopped = true for a running command")
		}
		if found := runDescendantPIDs(stopped); !slices.Contains(found, reparented) || slices.Contains(found, bystander) {
			t.Fatalf("descendants = %v, want reparented %d without other command's %d", found, reparented, bystander)
		}
		if err := local.Signal(t.Context(), "stopped", SignalKill); err != nil {
			t.Fatal(err)
		}
		if procChildrenListed() {
			requireReadsWithin(t, read, own)
		}
		waitForBoundedExit(t, local, "stopped")
		requireProcGone(t, reparented)
		if !processIsAlive(bystander) || runStopped(other) {
			t.Fatal("stopping one command also stopped another")
		}
	})
}

func TestStopFindsProcessForkedDuringTheWalk(t *testing.T) {
	withAndWithoutListing(t, func(t *testing.T) {
		local := newTestLocal(t, filepath.Join(t.TempDir(), "runs"))
		scratch := t.TempDir()
		gate, child := newGate(t, scratch), filepath.Join(scratch, "child")
		target := startRunTarget(t, local, "forks",
			`read line < "$1"; setsid sh -c "$3" _ "$2" & wait`, gate, child, escapee)
		var fired bool
		var forked int
		onProcRead(t, func(path string) {
			if !fired && path == midWalk(target.pgid) {
				fired = true
				openGate(t, gate)
				forked = readTestPID(t, child)
			}
		})

		found := runDescendantPIDs(target)
		if !procChildrenListed() {
			found = runDescendantPIDs(target)
		}
		if forked == 0 || !slices.Contains(found, forked) {
			t.Fatalf("descendants = %v, want the process %d forked during the walk", found, forked)
		}
	})
}

func TestStopFindsProcessReparentedDuringTheWalk(t *testing.T) {
	withAndWithoutListing(t, func(t *testing.T) {
		local := newTestLocal(t, filepath.Join(t.TempDir(), "runs"))
		scratch := t.TempDir()
		gate, child := newGate(t, scratch), filepath.Join(scratch, "child")
		target := startRunTarget(t, local, "reparents",
			`sh -c 'setsid sh -c "$3" _ "$2" & read line < "$1"' _ "$1" "$2" "$3" & wait; sleep 300`, gate, child, escapee)
		orphan := readTestPID(t, child)
		released := false
		onProcRead(t, func(path string) {
			if !released && path == midWalk(target.pgid) {
				released = true
				parent := parentPID(t, orphan)
				openGate(t, gate)
				requireProcGone(t, parent)
			}
		})

		if found := runDescendantPIDs(target); !released || !slices.Contains(found, orphan) {
			t.Fatalf("descendants = %v, want the process %d reparented during the walk", found, orphan)
		}
	})
}

func TestStopSeesAProcessLeftByAParentThatExitsDuringTheWalk(t *testing.T) {
	withAndWithoutListing(t, func(t *testing.T) {
		local := newTestLocal(t, filepath.Join(t.TempDir(), "runs"))
		scratch := t.TempDir()
		gate, child := newGate(t, scratch), filepath.Join(scratch, "child")
		target := startRunTarget(t, local, "leaves",
			`read line < "$1"; sleep 300 >/dev/null 2>&1 & echo $! > "$2"`, gate, child)
		freezeProcess(t, target.shimPID)
		var left int
		handOff(t, target.pgid, func() {
			openGate(t, gate)
			left = readTestPID(t, child)
			waitForProcState(t, target.pgid, "Z")
		})

		if stopped := runStopped(target); left == 0 || stopped {
			t.Fatalf("runStopped = %v with process %d alive, want false", stopped, left)
		}
	})
}

func handOff(t *testing.T, pid int, act func()) {
	t.Helper()
	reads, done := 0, false
	if procChildrenListed() {
		onProcRead(t, func(path string) {
			if path != childrenPath(pid) {
				return
			}
			if reads++; reads == 2 {
				act()
			}
		})
		return
	}
	beforeProcRead(t, func(string) {
		if !done {
			done = true
			act()
		}
	})
}

func TestStopBoundsOnePassOverAForkingChain(t *testing.T) {
	withAndWithoutListing(t, func(t *testing.T) {
		const budget = 32
		limit := treeLimit
		treeLimit = 8
		t.Cleanup(func() { treeLimit = limit })
		local := newTestLocal(t, filepath.Join(t.TempDir(), "runs"))
		scratch := t.TempDir()
		gate, log := newGate(t, scratch), filepath.Join(scratch, "chain")
		target := startRunTarget(t, local, "chain", chainLink, gate, log, chainLink)
		tail, forks, forking := target.pgid, 0, true
		beforeProcRead(t, func(path string) {
			if forking && forks < budget && path == midWalk(tail) {
				openGate(t, gate)
				forks++
				tail = nthPID(t, log, forks)
			}
		})

		if runStopped(target) {
			t.Fatal("runStopped = true for a forking chain")
		}
		forking = false
		if forks == 0 || forks > treeLimit {
			t.Fatalf("one walk followed %d forks, want between 1 and %d", forks, treeLimit)
		}
		if _, settled, _ := runTreePIDs(target); settled {
			t.Fatal("walk that reached its bound reports a settled tree")
		}
		first := nthPID(t, log, 1)
		if err := signalDescendantPIDs(target, SignalKill); err != nil {
			t.Fatal(err)
		}
		requireProcGone(t, first)
		waitForBoundedExit(t, local, "chain")
		requireChainGone(t, log, forks)
	})
}

func requireChainGone(t *testing.T, log string, forks int) {
	t.Helper()
	for n := range forks {
		requireProcGone(t, nthPID(t, log, n+1))
	}
}

const chainLink = `trap "" TERM; until read line < "$1"; do :; done; setsid sh -c "$3" _ "$1" "$2" "$3" & echo $! >> "$2"; wait`

func TestStopKillsAProcessThatClearedItsEnvironment(t *testing.T) {
	withAndWithoutListing(t, func(t *testing.T) {
		local := newTestLocal(t, filepath.Join(t.TempDir(), "runs"))
		pidFile := filepath.Join(t.TempDir(), "cleared")
		target := startRunTarget(t, local, "cleared",
			`env -i setsid sh -c "$2" _ "$1" & sleep 300`, pidFile, sleeper)
		cleared := readTestPID(t, pidFile)
		t.Cleanup(func() { _ = syscall.Kill(cleared, syscall.SIGKILL) })
		outsider := exec.Command("cat")
		outsider.Env = []string{}
		echo := echoFromRunningProcess(t, outsider)

		if found := runDescendantPIDs(target); slices.Contains(found, cleared) != procChildrenListed() {
			t.Fatalf("descendants = %v, cleared process %d listed = %v", found, cleared, procChildrenListed())
		}
		requireNeverSignalled(t, target, outsider.Process.Pid, echo)
		if err := local.Signal(t.Context(), "cleared", SignalKill); err != nil {
			t.Fatal(err)
		}
		waitForBoundedExit(t, local, "cleared")
		if procChildrenListed() {
			requireProcGone(t, cleared)
		}
	})
}

func TestStopScansEveryProcessWhenTheKernelRefusesASubreaper(t *testing.T) {
	t.Setenv(refuseSubreaperEnvironment, "1")
	local := newTestLocal(t, filepath.Join(t.TempDir(), "runs"))
	pidFile := filepath.Join(t.TempDir(), "orphan")
	target := startRunTarget(t, local, "refused",
		`(setsid sh -c "$2" _ "$1" &) ; sleep 300`, pidFile, sleeper)
	orphan := readTestPID(t, pidFile)
	t.Cleanup(func() { _ = syscall.Kill(orphan, syscall.SIGKILL) })

	if parent := parentPID(t, orphan); target.adopts || parent == target.shimPID {
		t.Fatalf("adopts = %v, orphan parent = %d, want a shim %d without orphans", target.adopts, parent, target.shimPID)
	}
	if found := runDescendantPIDs(target); runStopped(target) || !slices.Contains(found, orphan) {
		t.Fatalf("descendants = %v, want the orphan %d", found, orphan)
	}
	if err := local.Signal(t.Context(), "refused", SignalKill); err != nil {
		t.Fatal(err)
	}
	waitForBoundedExit(t, local, "refused")
	requireProcGone(t, orphan)
}

func TestStopNeverTrustsAReusedPID(t *testing.T) {
	cmd := exec.Command("cat")
	cmd.Env = append(os.Environ(), runIDEnvironment+"=reused")
	echoFromRunningProcess(t, cmd)
	stat, ok := readProcStat(cmd.Process.Pid)
	if !ok {
		t.Fatal("read the child's stat")
	}
	if !isRunDescendant(cmd.Process.Pid, runTarget{runID: "reused", minStart: stat.start}, false) {
		t.Fatal("marked process started with the run is not its descendant")
	}
	if isRunDescendant(cmd.Process.Pid, runTarget{runID: "reused", minStart: stat.start + 1}, true) {
		t.Fatal("process older than the run is its descendant")
	}
	if _, _, ok := runTreePIDs(runTarget{shimPID: cmd.Process.Pid, minStart: stat.start + 1, adopts: true}); ok {
		t.Fatal("walked the tree of a PID that no longer names the run's shim")
	}
}

func startUnrelated(t *testing.T, count int) {
	t.Helper()
	for range count {
		cmd := exec.Command("sleep", "300")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		})
	}
}

func requireReadsWithin(t *testing.T, paths []string, own map[int]bool) {
	t.Helper()
	for _, path := range paths {
		pid, err := strconv.Atoi(strings.Split(path, "/")[2])
		if err != nil || !own[pid] {
			t.Fatalf("stop read %s outside its own processes %v", path, own)
		}
	}
}

func echoFromRunningProcess(t *testing.T, cmd *exec.Cmd) func() {
	t.Helper()
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	lines := bufio.NewReader(out)
	echo := func() {
		t.Helper()
		if _, err := io.WriteString(in, "up\n"); err != nil {
			t.Fatal(err)
		}
		if _, err := lines.ReadString('\n'); err != nil {
			t.Fatal(err)
		}
	}
	echo()
	return echo
}

func startRunTarget(t *testing.T, local *Local, id, script string, args ...string) runTarget {
	t.Helper()
	startTestProcess(t, local, ProcessSpec{
		ID:      id,
		Argv:    append([]string{"sh", "-c", script, "_"}, args...),
		Dir:     t.TempDir(),
		Sandbox: Sandbox{Mode: SandboxOff},
	})
	runDir := filepath.Join(local.dir, id)
	waitForReadyFile(t, filepath.Join(runDir, "pgid"))
	identity, err := readIdentity(filepath.Join(runDir, "pid"))
	if err != nil {
		t.Fatal(err)
	}
	pgid, err := readProcessGroup(runDir)
	if err != nil {
		t.Fatal(err)
	}
	return newRunTarget(identity, pgid, readRunID(runDir))
}

func onProcRead(t *testing.T, observe func(path string)) {
	t.Helper()
	read := readProcFile
	readProcFile = func(path string) ([]byte, error) {
		data, err := read(path)
		observe(path)
		return data, err
	}
	t.Cleanup(func() { readProcFile = read })
}

func beforeProcRead(t *testing.T, act func(path string)) {
	t.Helper()
	read := readProcFile
	readProcFile = func(path string) ([]byte, error) {
		act(path)
		return read(path)
	}
	t.Cleanup(func() { readProcFile = read })
}

func withAndWithoutListing(t *testing.T, test func(*testing.T)) {
	t.Helper()
	t.Run("kernel-listing", test)
	t.Run("full-scan", func(t *testing.T) {
		listed := procChildrenListed
		procChildrenListed = func() bool { return false }
		t.Cleanup(func() { procChildrenListed = listed })
		test(t)
	})
}

func midWalk(pid int) string {
	if procChildrenListed() {
		return childrenPath(pid)
	}
	return "/proc/" + strconv.Itoa(pid) + "/stat"
}

func newGate(t *testing.T, dir string) string {
	t.Helper()
	gate := filepath.Join(dir, "gate")
	if err := unix.Mkfifo(gate, 0o600); err != nil {
		t.Fatal(err)
	}
	return gate
}

func nthPID(t *testing.T, path string, n int) int {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		data, err := os.ReadFile(path)
		if lines := strings.Split(string(data), "\n"); err == nil && len(lines) > n {
			pid, convErr := strconv.Atoi(lines[n-1])
			if convErr != nil {
				t.Fatal(convErr)
			}
			return pid
		}
		if time.Now().After(deadline) {
			t.Fatalf("read pid %d from %s: %v", n, path, err)
		}
		time.Sleep(time.Millisecond)
	}
}

func freezeProcess(t *testing.T, pid int) {
	t.Helper()
	if err := syscall.Kill(pid, syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGCONT) })
	waitForProcState(t, pid, "T")
}

func waitForProcState(t *testing.T, pid int, state string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		if _, fields, found := strings.CutLast(string(data), ") "); found && strings.HasPrefix(fields, state) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("process %d did not reach state %s: %q %v", pid, state, data, err)
		}
		time.Sleep(time.Millisecond)
	}
}

func childrenPath(pid int) string {
	id := strconv.Itoa(pid)
	return "/proc/" + id + "/task/" + id + "/children"
}

func openGate(t *testing.T, gate string) {
	t.Helper()
	if err := os.WriteFile(gate, []byte("go\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func parentPID(t *testing.T, pid int) int {
	t.Helper()
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		t.Fatal(err)
	}
	_, fields, _ := strings.CutLast(string(data), ")")
	parent, err := strconv.Atoi(strings.Fields(fields)[1])
	if err != nil {
		t.Fatal(err)
	}
	return parent
}

func processSubtree(t *testing.T, root int) map[int]bool {
	t.Helper()
	entries, err := os.ReadDir("/proc")
	if err != nil {
		t.Fatal(err)
	}
	children := map[int][]int{}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		if stat, ok := readProcStat(pid); ok {
			children[stat.ppid] = append(children[stat.ppid], pid)
		}
	}
	tree := map[int]bool{}
	for queue := []int{root}; len(queue) > 0; queue = queue[1:] {
		tree[queue[0]] = true
		queue = append(queue, children[queue[0]]...)
	}
	return tree
}
