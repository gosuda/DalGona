//go:build !windows

package auth

import (
	"errors"
	"fmt"

	"golang.org/x/sys/unix"
)

func LockHome(dir string) (func() error, error) {
	return lockHome(dir, unix.LOCK_EX)
}

func tryLockHome(dir string) (func() error, error) {
	return lockHome(dir, unix.LOCK_EX|unix.LOCK_NB)
}

func lockHome(dir string, flags int) (func() error, error) {
	file, err := openAuthLock(dir)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(file.Fd()), flags); err != nil {
		if flags&unix.LOCK_NB != 0 && errors.Is(err, unix.EWOULDBLOCK) {
			return nil, file.Close()
		}
		return nil, errors.Join(fmt.Errorf("lock auth.lock: %w", err), file.Close())
	}
	return func() error {
		return errors.Join(unix.Flock(int(file.Fd()), unix.LOCK_UN), file.Close())
	}, nil
}
