//go:build linux

package runner

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func countScansByFirstPID(t *testing.T) func() int64 {
	t.Helper()
	var scans atomic.Int64
	previous := readProcFile
	readProcFile = func(name string) ([]byte, error) {
		if name == "/proc/1/stat" {
			scans.Add(1)
		}
		return previous(name)
	}
	t.Cleanup(func() { readProcFile = previous })
	processGroupDrained(syscall.Getpgrp())
	if scans.Swap(0) != 1 {
		t.Fatal("a /proc scan no longer reads pid 1 once; the counter is blind")
	}
	return scans.Load
}

func TestShellCaptureStopScansProcExponentially(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	ready, counter := filepath.Join(dir, "ready"), filepath.Join(dir, "runs")
	slowToStop := `sh -c 'trap "sleep 1; exit 0" TERM; echo ready > "$0"; while :; do sleep 0.05; done' '` + ready + `' &` + "\n" +
		"while [ ! -s '" + ready + "' ]; do sleep 0.01; done\n"
	shell := writeLoginShell(t, filepath.Join(dir, "zsh"), counter, slowToStop+loginShellEnvironment+"echo "+shellEnvEnd+"\n")
	snapshot, logs := newTestSnapshot(t, shell)
	snapshot.timeout = time.Minute
	scans := countScansByFirstPID(t)
	got := snapshot.Resolve(t.Context(), []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home})
	if count := scans(); count > 8 {
		t.Fatalf("stopping the capture group scanned /proc %d times, want at most 8", count)
	}
	if !slices.Contains(got, "RC_VAR=loaded_from_rc") {
		t.Fatalf("resolved environment = %q: %s", got, logs)
	}
}

func TestZombieOnlyGroupNeedsNoExitWait(t *testing.T) {
	zombie := exec.Command("true")
	zombie.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := zombie.Start(); err != nil {
		t.Fatal(err)
	}
	pgid := zombie.Process.Pid
	t.Cleanup(func() { _ = zombie.Wait() })
	for !descendantStopped(pgid) {
		time.Sleep(time.Millisecond)
	}
	if processGroupGone(pgid) {
		t.Fatal("the unreaped child left no process group to wait for")
	}
	scans := countScansByFirstPID(t)
	stopped := make(chan bool, 1)
	go func() { stopped <- awaitProcessGroup(pgid, time.Hour) }()
	select {
	case ok := <-stopped:
		if !ok || scans() != 1 {
			t.Fatalf("awaitProcessGroup = %v after %d scans, want true after 1", ok, scans())
		}
	case <-time.After(time.Minute):
		t.Fatal("a group of only zombies waited for the exit limit")
	}
}

func TestZombieOnlyGroupAfterLiveMemberNeedsNoExitWait(t *testing.T) {
	scans := countScansByFirstPID(t)
	release := filepath.Join(t.TempDir(), "release")
	child := exec.Command("sh", "-c", `while [ ! -e "$1" ]; do sleep 0.01; done`, "sh", release)
	child.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	pgid := child.Process.Pid
	t.Cleanup(func() { _ = child.Wait() })
	scannedChild := make(chan struct{}, 1)
	watchScannedChild(t, pgid, scannedChild)
	stopped := make(chan bool, 1)
	go func() { stopped <- awaitProcessGroup(pgid, time.Hour) }()
	releaseChildAfterScan(t, scannedChild, release)
	select {
	case ok := <-stopped:
		if !ok {
			t.Fatalf("awaitProcessGroup = %v, want true after %d scans", ok, scans())
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("a group that became zombie-only waited for the exit limit after %d scans", scans())
	}
}

func watchScannedChild(t *testing.T, pgid int, scanned chan<- struct{}) {
	t.Helper()
	previous := readProcFile
	childStat := "/proc/" + strconv.Itoa(pgid) + "/stat"
	readProcFile = func(name string) ([]byte, error) {
		data, err := previous(name)
		if name == childStat {
			select {
			case scanned <- struct{}{}:
			default:
			}
		}
		return data, err
	}
	t.Cleanup(func() { readProcFile = previous })
}

func releaseChildAfterScan(t *testing.T, scanned <-chan struct{}, release string) {
	t.Helper()
	select {
	case <-scanned:
	case <-time.After(10 * time.Second):
		t.Fatal("the first group scan never read the live child")
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}
