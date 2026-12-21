//go:build !windows

package runner

import (
	"bufio"
	"context"
	"io"
	"os/exec"
	"testing"
	"time"
)

func TestWatchCancelSendsTermOnce(t *testing.T) {
	dir := t.TempDir()
	if err := requestCancel(dir, SignalTerm); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", `
stopped=
trap 'echo TERM; stopped=yes' TERM
echo ready
while [ -z "$stopped" ]; do sleep 0.02; done
sleep 0.5
exit 0
`)
	configureProcessGroup(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(stdout)
	if line, err := reader.ReadString('\n'); err != nil || line != "ready\n" {
		cancel()
		_ = cmd.Wait()
		t.Fatalf("waiting for trap: %q, %v", line, err)
	}
	done := make(chan struct{})
	watcherDone := make(chan struct{})
	go func() {
		defer close(watcherDone)
		watchCancelWhileWaiting(dir, cmd.Process.Pid, "", done)
	}()
	output, readErr := io.ReadAll(reader)
	close(done)
	<-watcherDone
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if readErr != nil || string(output) != "TERM\n" {
		t.Fatalf("expected one TERM during shutdown, got %q, %v", output, readErr)
	}
}
