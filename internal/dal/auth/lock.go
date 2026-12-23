package auth

import (
	"fmt"
	"os"
	"path/filepath"
)

const ownerLock = "owner.lock"

func LockHome(dir string) (func() error, error) {
	file, err := openAuthLock(dir)
	if err != nil {
		return nil, err
	}
	return lockHome(file)
}

func tryLockHome(dir string) (func() error, error) {
	file, err := openAuthLock(dir)
	if err != nil {
		return nil, err
	}
	release, _, err := tryLock(file)
	return release, err
}

func TryLockHome(dir string) (func() error, bool, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, false, fmt.Errorf("auth: create %s: %w", dir, err)
	}
	path := filepath.Join(dir, ownerLock)
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return nil, false, fmt.Errorf("auth: %s is not a regular file", ownerLock)
	}
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, false, fmt.Errorf("auth: open %s: %w", ownerLock, err)
	}
	return tryLock(file)
}
