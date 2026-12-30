//go:build windows

package scripthost

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func lockWorktreeFile(dir string) (func() error, error) {
	file, err := os.OpenFile(filepath.Join(dir, worktreeLockName), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("scripthost: open worktree lock: %w", err)
	}
	handle := windows.Handle(file.Fd())
	if err := windows.LockFileEx(handle, windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &windows.Overlapped{}); err != nil {
		return nil, errors.Join(fmt.Errorf("scripthost: lock worktree operations: %w", err), file.Close())
	}
	return func() error {
		return errors.Join(windows.UnlockFileEx(handle, 0, 1, 0, &windows.Overlapped{}), file.Close())
	}, nil
}
