//go:build !windows

package auth

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func lockHome(file *os.File) (func() error, error) {
	release, err := holdLock(file, unix.LOCK_EX)
	return release, err
}

func tryLock(file *os.File) (func() error, bool, error) {
	release, err := holdLock(file, unix.LOCK_EX|unix.LOCK_NB)
	switch {
	case err == nil:
		return release, true, nil
	case errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN):
		return nil, false, nil
	}
	return nil, false, err
}

func holdLock(file *os.File, how int) (func() error, error) {
	if err := unix.Flock(int(file.Fd()), how); err != nil {
		return nil, errors.Join(fmt.Errorf("lock %s: %w", filepath.Base(file.Name()), err), file.Close())
	}
	return func() error {
		return errors.Join(unix.Flock(int(file.Fd()), unix.LOCK_UN), file.Close())
	}, nil
}
