//go:build unix

package herdr

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/sys/unix"
)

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
	result := newFIFOReader(t, record+".result")
	release := openFIFO(t, record+".release", os.O_RDWR)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	_, err := execute(ctx, binary, []string{result.file.Name(), release.Name()})
	if !errors.Is(err, exec.ErrWaitDelay) {
		t.Errorf("expected inherited stdout timeout: %v", err)
	}
	if _, err := release.WriteString("release\n"); err != nil {
		t.Fatal(err)
	}
	if got := result.observe(t); !got.cleanEOF() {
		t.Fatalf("expected descendant exit after inherited stdout timeout: %s", got)
	}
}

func TestFIFOClosedWriterNeedsNoPoll(t *testing.T) {
	result := newFIFOReader(t, filepath.Join(t.TempDir(), "result"))
	writer, err := os.OpenFile(result.file.Name(), os.O_WRONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if got := result.observe(t); !got.cleanEOF() || got.polls != 0 {
		t.Fatalf("expected immediate EOF: %s", got)
	}
}

func TestFIFOReleaseMarkerSurvivesInterruptedReadAndPoll(t *testing.T) {
	t.Parallel()
	withFIFOWriter(t, func(result *fifoReader, release io.Writer) {
		result.read = func(int, []byte) (int, error) {
			result.read = unix.Read
			return -1, unix.EINTR
		}
		result.poll = func([]unix.PollFd, int) (int, error) {
			result.poll = unix.Poll
			if _, err := io.WriteString(release, "release\n"); err != nil {
				return -1, err
			}
			return -1, unix.EINTR
		}
		got := result.observe(t)
		if got.cleanEOF() || got.err != nil || string(got.data) != "survived\n" {
			t.Fatalf("expected released writer's marker: %s", got)
		}
	})
}

func TestFIFOInterruptedPollsKeepOriginalDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const interruptions = 3
		const interval = 7 * time.Millisecond
		deadline := time.Now().Add(interruptions * interval)
		reads, polls := 0, 0
		reader := fifoReader{
			read: func(int, []byte) (int, error) {
				reads++
				if reads > interruptions {
					t.Fatal("FIFO kept retrying reads without making progress")
				}
				return -1, unix.EAGAIN
			},
			poll: func(_ []unix.PollFd, timeout int) (int, error) {
				left := time.Until(deadline)
				want := int64((min(left, fifoPollSlice) + time.Millisecond - 1) / time.Millisecond)
				if left <= 0 || int64(timeout) != want {
					t.Fatalf("poll timeout = %d ms with %v left until original deadline, want %d ms", timeout, left, want)
				}
				polls++
				time.Sleep(interval)
				return -1, unix.EINTR
			},
		}

		got := reader.drain(-1, deadline)
		if polls != interruptions || !time.Now().Equal(deadline) {
			t.Fatalf("expected %d interruptions ending at deadline, got %d with %v left", interruptions, polls, time.Until(deadline))
		}
		if got.cleanEOF() || !errors.Is(got.err, os.ErrDeadlineExceeded) || len(got.data) != 0 {
			t.Fatalf("expected timeout without bytes after interrupted polls: %s", got)
		}
	})
}

func TestFIFOSilentWriterIsNotEOF(t *testing.T) {
	t.Parallel()
	withFIFOWriter(t, func(result *fifoReader, _ io.Writer) {
		got := result.observe(t)
		if got.cleanEOF() || !errors.Is(got.err, os.ErrDeadlineExceeded) || len(got.data) != 0 || got.polls == 0 {
			t.Fatalf("expected local deadline with writer still open: %s", got)
		}
	})
}

func withFIFOWriter(t *testing.T, observe func(*fifoReader, io.Writer)) {
	t.Helper()
	withFIFOWriterIn(t, t.TempDir(), observe)
}

func withFIFOWriterIn(t *testing.T, dir string, observe func(*fifoReader, io.Writer)) {
	t.Helper()
	result := newFIFOReader(t, filepath.Join(dir, "result"))
	writer, err := os.OpenFile(result.file.Name(), os.O_WRONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "if read -r release; then echo survived; fi")
	cmd.Stdout = writer
	release, err := cmd.StdinPipe()
	if err != nil {
		_ = writer.Close()
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		_ = writer.Close()
		_ = release.Close()
		t.Fatal(err)
	}
	defer func() {
		_ = release.Close()
		if err := cmd.Wait(); err != nil {
			t.Errorf("reap FIFO writer: %v", err)
		}
		if got := result.observe(t); !got.cleanEOF() {
			t.Errorf("expected EOF after writer cleanup: %s", got)
		}
	}()
	if err := os.WriteFile(filepath.Join(dir, "writer.pid"), []byte(strconv.Itoa(cmd.Process.Pid)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	observe(result, release)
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

const fifoPollSlice = 5 * time.Millisecond

type fifoReader struct {
	file *os.File
	read func(int, []byte) (int, error)
	poll func([]unix.PollFd, int) (int, error)
}

func newFIFOReader(t *testing.T, path string) *fifoReader {
	t.Helper()
	return &fifoReader{
		file: openFIFO(t, path, os.O_RDONLY|unix.O_NONBLOCK),
		read: unix.Read,
		poll: unix.Poll,
	}
}

type fifoObservation struct {
	data    []byte
	polls   int
	revents int16
	err     error
}

func (o fifoObservation) cleanEOF() bool {
	return o.err == nil && len(o.data) == 0
}

func (o fifoObservation) String() string {
	return fmt.Sprintf("bytes=%q polls=%d revents=%#x err=%v", o.data, o.polls, o.revents, o.err)
}

func (r *fifoReader) observe(t *testing.T) fifoObservation {
	t.Helper()
	now := time.Now()
	budget := 250 * time.Millisecond
	if deadline, ok := t.Deadline(); ok {
		budget = min(budget, deadline.Sub(now)/2)
	}
	conn, err := r.file.SyscallConn()
	if err != nil {
		return fifoObservation{err: err}
	}
	var got fifoObservation
	if err := conn.Control(func(fd uintptr) {
		got = r.drain(fdInt32(fd), now.Add(budget))
	}); err != nil {
		got.err = err
	}
	return got
}

func (r *fifoReader) drain(fd int32, deadline time.Time) (got fifoObservation) {
	var buf [512]byte
	fds := []unix.PollFd{{Fd: fd, Events: unix.POLLIN}}
	for time.Until(deadline) > 0 {
		n, err := r.read(int(fd), buf[:])
		switch {
		case errors.Is(err, unix.EINTR):
			continue
		case errors.Is(err, unix.EAGAIN):
			if pollErr := r.pollOnce(fds, deadline, &got); pollErr != nil {
				got.err = pollErr
				return got
			}
		case err != nil || n == 0:
			got.err = err
			return got
		default:
			got.data = append(got.data, buf[:n]...)
		}
	}
	got.err = os.ErrDeadlineExceeded
	return got
}

func (r *fifoReader) pollOnce(fds []unix.PollFd, deadline time.Time, got *fifoObservation) error {
	left := time.Until(deadline)
	if left <= 0 {
		return os.ErrDeadlineExceeded
	}
	got.polls++
	slice := min(left, fifoPollSlice)
	_, err := r.poll(fds, int((slice+time.Millisecond-1)/time.Millisecond))
	got.revents = fds[0].Revents
	if errors.Is(err, unix.EINTR) {
		return nil
	}
	if err != nil {
		return err
	}
	return nil
}

func fdInt32(fd uintptr) int32 {
	if fd > math.MaxInt32 {
		return -1
	}
	return int32(fd)
}

const (
	fifoCleanupChildEnv = "HERDR_FIFO_CLEANUP_CHILD"
	fifoCleanupDirEnv   = "HERDR_FIFO_CLEANUP_DIR"
)

func TestFIFOFailureReleasesWriterChild(t *testing.T) {
	if os.Getenv(fifoCleanupChildEnv) == "" || os.Getenv(fifoCleanupDirEnv) == "" {
		t.Skip("only runs as the child of TestFIFOFailurePathReleasesWriter")
	}
	dir := os.Getenv(fifoCleanupDirEnv)
	defer func() {
		alive := fifoWriterAlive(filepath.Join(dir, "writer.pid"))
		eof := fifoWriterClosed(filepath.Join(dir, "result"))
		report := fmt.Sprintf("alive=%v eof=%v", alive, eof)
		_ = os.WriteFile(filepath.Join(dir, "report.txt"), []byte(report), 0o600)
	}()
	withFIFOWriterIn(t, dir, func(*fifoReader, io.Writer) {
		t.Fatal("deliberate failure inside the FIFO observation")
	})
}

func fifoWriterAlive(pidPath string) bool {
	data, err := os.ReadFile(pidPath)
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return false
	}
	err = unix.Kill(pid, 0)
	return err == nil || errors.Is(err, unix.EPERM)
}

func fifoWriterClosed(path string) bool {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	defer func() { _ = unix.Close(fd) }()
	var buf [1]byte
	n, err := unix.Read(fd, buf[:])
	return err == nil && n == 0
}

func TestFIFOFailurePathReleasesWriter(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run", "^TestFIFOFailureReleasesWriterChild$", "-test.v")
	cmd.Env = append(os.Environ(),
		fifoCleanupChildEnv+"=1",
		fifoCleanupDirEnv+"="+dir,
	)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected child test to fail, got success: %s", out)
	}
	if !strings.Contains(string(out), "deliberate failure inside the FIFO observation") {
		t.Fatalf("expected child failure %q, got err=%v: %s", "deliberate failure inside the FIFO observation", err, out)
	}
	report, err := os.ReadFile(filepath.Join(dir, "report.txt"))
	if err != nil {
		t.Fatalf("read child report: %v; child output: %s", err, out)
	}
	if string(report) != "alive=false eof=true" {
		t.Fatalf("expected report %q, got %q; child output: %s", "alive=false eof=true", report, out)
	}
}
