//go:build windows

package auth

import (
	"errors"
	"fmt"

	"golang.org/x/sys/windows"
)

func LockHome(dir string) (func() error, error) {
	return lockHome(dir, windows.LOCKFILE_EXCLUSIVE_LOCK)
}

func tryLockHome(dir string) (func() error, error) {
	return lockHome(dir, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY)
}

func lockHome(dir string, flags uint32) (func() error, error) {
	file, err := openAuthLock(dir)
	if err != nil {
		return nil, err
	}
	handle := windows.Handle(file.Fd())
	if err := windows.LockFileEx(handle, flags, 0, 1, 0, &windows.Overlapped{}); err != nil {
		if flags&windows.LOCKFILE_FAIL_IMMEDIATELY != 0 && errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return nil, file.Close()
		}
		return nil, errors.Join(fmt.Errorf("lock auth.lock: %w", err), file.Close())
	}
	return func() error {
		return errors.Join(windows.UnlockFileEx(handle, 0, 1, 0, &windows.Overlapped{}), file.Close())
	}, nil
}
