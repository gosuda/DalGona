//go:build windows

package journal

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

func lockRange(f *os.File, flags uint32) error {
	overlapped := &windows.Overlapped{}
	return windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, overlapped)
}

func lockFile(f *os.File) error {
	return lockRange(f, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY)
}

func waitFile(f *os.File) error {
	return lockRange(f, windows.LOCKFILE_EXCLUSIVE_LOCK)
}

func waitFileShared(f *os.File) error {
	return lockRange(f, 0)
}

func unlockFile(f *os.File) error {
	overlapped := &windows.Overlapped{}
	return windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, overlapped)
}

func isLockBusy(err error) bool {
	return errors.Is(err, windows.ERROR_LOCK_VIOLATION) ||
		errors.Is(err, windows.ERROR_IO_PENDING)
}

func lockGateBounded(path string, d time.Duration) (*os.File, error) {
	file, err := openLockFile(path)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(d)
	for {
		err := lockFile(file)
		if err == nil {
			return file, nil
		}
		if !isLockBusy(err) {
			return nil, errors.Join(err, file.Close())
		}
		if !time.Now().Before(deadline) {
			return nil, errors.Join(errMirrorBusy, file.Close())
		}
		time.Sleep(time.Millisecond)
	}
}

func releaseGate(file *os.File) error {
	return releaseLock(file)
}
