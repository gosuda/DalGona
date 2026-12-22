//go:build linux

package client

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSpawnReapsExitedDaemon(t *testing.T) {
	dir := t.TempDir()
	pidPath := filepath.Join(dir, "pid")
	exe := filepath.Join(dir, "fake-dal")
	script := "#!/bin/sh\necho $$ > " + pidPath + ".tmp && mv " + pidPath + ".tmp " + pidPath + "\n"
	if err := os.WriteFile(exe, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := spawn(dir, exe); err != nil {
		t.Fatalf("spawn: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	pid := waitForSpawnedPID(t, pidPath, deadline)
	waitForReaped(t, pid, deadline)
}

func waitForSpawnedPID(t *testing.T, pidPath string, deadline time.Time) int {
	t.Helper()
	for {
		data, err := os.ReadFile(pidPath)
		if err == nil {
			pid, parseErr := strconv.Atoi(strings.TrimSpace(string(data)))
			if parseErr != nil {
				t.Fatalf("parse pid %q: %v", data, parseErr)
			}
			return pid
		}
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatal("spawned daemon never ran")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func waitForReaped(t *testing.T, pid int, deadline time.Time) {
	t.Helper()
	statPath := "/proc/" + strconv.Itoa(pid) + "/stat"
	for {
		stat, err := os.ReadFile(statPath)
		if errors.Is(err, os.ErrNotExist) {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatalf("daemon %d was not reaped: %s", pid, stat)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
