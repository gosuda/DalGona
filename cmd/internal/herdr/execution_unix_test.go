//go:build unix

package herdr

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const (
	fifoAssertWindow    = 1500 * time.Millisecond
	fifoPollSliceMillis = 20
)

type fifoObservation struct {
	data     []byte
	revents  int16
	cleanEOF bool
}

type fifoHooks struct {
	read func(int, []byte) (int, error)
	poll func([]unix.PollFd, int) (int, error)
}

func defaultFIFOHooks() fifoHooks {
	return fifoHooks{read: unix.Read, poll: unix.Poll}
}

func TestBareExecutableDoesNotSearchPath(t *testing.T) {
	local, _ := fakeExecutable(t, "printf local\n")
	other, _ := fakeExecutable(t, "printf other\n")
	t.Chdir(filepath.Dir(local))
	t.Setenv("PATH", filepath.Dir(other))
	out, err := execute(t.Context(), filepath.Base(local), nil)
	if err != nil || string(out) != "local" {
		t.Fatalf("ran %q, want local: %v", out, err)
	}
}

func TestOversizedOutputIsRejected(t *testing.T) {
	t.Parallel()
	binary, _ := fakeExecutable(t, "printf '%070000d' 1\n")
	out, err := execute(t.Context(), binary, nil)
	if err == nil || len(out) > 65536 {
		t.Fatalf("accepted %d bytes: %v", len(out), err)
	}
}

func TestTimeoutStopsDescendants(t *testing.T) {
	t.Parallel()
	binary, record := fakeExecutable(t, "(sleep 1; echo survived > \"$1\") &\nwait\n")
	marker := record + ".child"
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	if _, err := execute(ctx, binary, []string{marker}); err == nil || ctx.Err() == nil {
		t.Fatalf("expected timeout: %v", err)
	}
	waitRecords(t, record, 1)
	time.Sleep(time.Second)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("descendant survived timeout: %v", err)
	}
}

func TestWaitDelayStopsDescendantAfterLeaderExits(t *testing.T) {
	t.Parallel()
	binary, record := fakeExecutable(t, `exec 3>"$1" 4<"$2"
	(read -r release <&4 && echo survived >&3) &
	`)
	result := openFIFO(t, record+".result", os.O_RDONLY|unix.O_NONBLOCK)
	release := openFIFO(t, record+".release", os.O_RDWR)
	_, err := execute(t.Context(), binary, []string{result.Name(), release.Name()})
	if _, writeErr := release.WriteString("release\n"); writeErr != nil {
		t.Fatal(writeErr)
	}
	if !errors.Is(err, exec.ErrWaitDelay) {
		t.Fatalf("expected inherited stdout timeout: %v", err)
	}
	obs, err := readFIFOUntilEOF(t, result, fifoAssertWindow)
	if err != nil || !obs.cleanEOF || len(obs.data) != 0 {
		t.Fatalf("descendant survived inherited stdout timeout: bytes=%q revents=%#x cleanEOF=%t err=%v", obs.data, obs.revents, obs.cleanEOF, err)
	}
}

func TestFIFODrainControlsAndCleanup(t *testing.T) {
	t.Parallel()
	t.Run("closed_writer_before_polling", testFIFOClosedWriterControl)
	t.Run("surviving_writer_emits_marker", testFIFOSurvivingWriterControl)
	t.Run("silent_open_writer_times_out_and_cleans_up", testFIFOSilentWriterControl)
	t.Run("interrupted_reads_and_polls_recompute_deadline", testFIFOInterruptedReadAndPollControl)
}

func testFIFOClosedWriterControl(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "closed.fifo")
	reader := openFIFO(t, path, os.O_RDONLY|unix.O_NONBLOCK)
	writer, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if closeErr := writer.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	obs, err := readFIFOUntilEOF(t, reader, 300*time.Millisecond)
	if err != nil || !obs.cleanEOF || len(obs.data) != 0 {
		t.Fatalf("closed writer control: bytes=%q revents=%#x cleanEOF=%t err=%v", obs.data, obs.revents, obs.cleanEOF, err)
	}
}

func testFIFOSurvivingWriterControl(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "marker.fifo")
	reader := openFIFO(t, path, os.O_RDONLY|unix.O_NONBLOCK)
	writer, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(25 * time.Millisecond)
		_, _ = writer.WriteString("survived\n")
		_ = writer.Close()
	}()
	obs, err := readFIFOUntilEOF(t, reader, 500*time.Millisecond)
	if err != nil || string(obs.data) != "survived\n" {
		t.Fatalf("surviving writer control: bytes=%q revents=%#x err=%v", obs.data, obs.revents, err)
	}
}

func testFIFOSilentWriterControl(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "silent.fifo")
	reader := openFIFO(t, path, os.O_RDONLY|unix.O_NONBLOCK)
	cmd, cleanup := startSilentFIFOHolder(t, path)
	pid := cmd.Process.Pid

	start := time.Now()
	obs, err := readFIFOUntilEOF(t, reader, 180*time.Millisecond)
	elapsed := time.Since(start)
	if !errors.Is(err, os.ErrDeadlineExceeded) || obs.cleanEOF {
		t.Fatalf("silent writer control: cleanEOF=%t bytes=%q revents=%#x err=%v, want deadline exceeded", obs.cleanEOF, obs.data, obs.revents, err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("silent writer control exceeded short deadline: %v", elapsed)
	}
	cleanup()
	if err := reader.Close(); err != nil {
		t.Fatalf("close reader: %v", err)
	}
	if killErr := unix.Kill(pid, 0); !errors.Is(killErr, unix.ESRCH) {
		t.Fatalf("fixture process %d still present after cleanup: %v", pid, killErr)
	}
}

func startSilentFIFOHolder(t *testing.T, fifoPath string) (*exec.Cmd, func()) {
	t.Helper()
	writer, err := os.OpenFile(fifoPath, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", "exec sleep 30")
	cmd.ExtraFiles = []*os.File{writer}
	if err := cmd.Start(); err != nil {
		_ = writer.Close()
		t.Fatal(err)
	}
	_ = writer.Close()
	var cleaned bool
	cleanup := func() {
		if cleaned {
			return
		}
		cleaned = true
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}
	t.Cleanup(cleanup)
	return cmd, cleanup
}

func testFIFOInterruptedReadAndPollControl(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "eintr.fifo")
	reader := openFIFO(t, path, os.O_RDONLY|unix.O_NONBLOCK)
	writer, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(40 * time.Millisecond)
		_ = writer.Close()
	}()
	var readCalls, pollCalls int
	hooks := fifoHooks{
		read: func(fd int, buf []byte) (int, error) {
			readCalls++
			if readCalls == 1 {
				return 0, unix.EINTR
			}
			return unix.Read(fd, buf)
		},
		poll: func(fds []unix.PollFd, ms int) (int, error) {
			pollCalls++
			if pollCalls == 1 {
				time.Sleep(15 * time.Millisecond)
				return 0, unix.EINTR
			}
			return unix.Poll(fds, ms)
		},
	}
	obs, err := readFIFOWithHooks(t, reader, 600*time.Millisecond, hooks)
	if err != nil || !obs.cleanEOF || len(obs.data) != 0 || pollCalls < 1 {
		t.Fatalf("EINTR control: bytes=%q cleanEOF=%t polls=%d err=%v", obs.data, obs.cleanEOF, pollCalls, err)
	}
}

func openFIFO(t *testing.T, path string, flags int) *os.File {
	t.Helper()
	if err := unix.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(path, flags, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	return file
}

func readFIFOUntilEOF(t *testing.T, file *os.File, window time.Duration) (fifoObservation, error) {
	t.Helper()
	return readFIFOWithHooks(t, file, window, defaultFIFOHooks())
}

func readFIFOWithHooks(t *testing.T, file *os.File, window time.Duration, hooks fifoHooks) (fifoObservation, error) {
	t.Helper()
	conn, err := file.SyscallConn()
	if err != nil {
		return fifoObservation{}, err
	}
	deadline := fifoDeadline(t, window)
	var obs fifoObservation
	var drainErr error
	if err := conn.Control(func(fd uintptr) {
		obs, drainErr = drainFIFO(fdInt32(fd), deadline, hooks)
	}); err != nil {
		return fifoObservation{}, err
	}
	return obs, drainErr
}

func drainFIFO(fd int32, deadline time.Time, hooks fifoHooks) (fifoObservation, error) {
	var obs fifoObservation
	buf := make([]byte, 512)
	for {
		done, err := readAvailableFIFO(int(fd), buf, &obs, hooks.read)
		if done || err != nil {
			return obs, err
		}
		if err := waitFIFOReady(fd, deadline, &obs, hooks.poll); err != nil {
			return obs, err
		}
	}
}

func readAvailableFIFO(fd int, buf []byte, obs *fifoObservation, readFn func(int, []byte) (int, error)) (bool, error) {
	for {
		n, err := readFn(fd, buf)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if errors.Is(err, unix.EAGAIN) {
			return false, nil
		}
		if err != nil {
			return true, fmt.Errorf("fifo read (bytes=%d, revents=%#x): %w", len(obs.data), obs.revents, err)
		}
		if n == 0 {
			obs.cleanEOF = true
			return true, nil
		}
		obs.data = append(obs.data, buf[:n]...)
	}
}

func waitFIFOReady(fd int32, deadline time.Time, obs *fifoObservation, pollFn func([]unix.PollFd, int) (int, error)) error {
	for {
		rem := time.Until(deadline)
		if rem <= 0 {
			return fmt.Errorf("fifo deadline reached (bytes=%d, revents=%#x): %w", len(obs.data), obs.revents, os.ErrDeadlineExceeded)
		}
		fds := []unix.PollFd{{Fd: fd, Events: unix.POLLIN}}
		slice := int(min(max(rem.Milliseconds(), 1), fifoPollSliceMillis))
		ready, err := pollFn(fds, slice)
		obs.revents = fds[0].Revents
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return fmt.Errorf("fifo poll (bytes=%d, revents=%#x): %w", len(obs.data), obs.revents, err)
		}
		if ready == 0 && time.Until(deadline) <= 0 {
			return fmt.Errorf("fifo poll timed out (bytes=%d, revents=%#x): %w", len(obs.data), obs.revents, os.ErrDeadlineExceeded)
		}
		return nil
	}
}

func fifoDeadline(t *testing.T, window time.Duration) time.Time {
	target := time.Now().Add(window)
	if pkgDeadline, ok := t.Deadline(); ok && pkgDeadline.Before(target) {
		return pkgDeadline
	}
	return target
}

func fdInt32(fd uintptr) int32 {
	if fd > math.MaxInt32 {
		return -1
	}
	return int32(fd)
}
