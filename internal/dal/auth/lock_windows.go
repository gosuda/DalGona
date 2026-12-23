//go:build windows

package auth

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func lockHome(file *os.File) (func() error, error) {
	release, err := lockRange(file, windows.LOCKFILE_EXCLUSIVE_LOCK)
	return release, err
}

func tryLock(file *os.File) (func() error, bool, error) {
	release, err := lockRange(file, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY)
	switch {
	case err == nil:
		return release, true, nil
	case errors.Is(err, windows.ERROR_LOCK_VIOLATION):
		return nil, false, nil
	}
	return nil, false, err
}

func lockRange(file *os.File, flags uint32) (func() error, error) {
	handle, overlapped := windows.Handle(file.Fd()), &windows.Overlapped{}
	if err := windows.LockFileEx(handle, flags, 0, 1, 0, overlapped); err != nil {
		return nil, errors.Join(fmt.Errorf("lock %s: %w", filepath.Base(file.Name()), err), file.Close())
	}
	return func() error {
		return errors.Join(windows.UnlockFileEx(handle, 0, 1, 0, overlapped), file.Close())
	}, nil
}
