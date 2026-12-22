//go:build !windows

package auth

import (
	"errors"
	"os"
)

func ProtectHomeTree(dir string) error {
	return os.MkdirAll(dir, 0o700)
}

func ProtectHomeDir(dir string) error {
	return os.MkdirAll(dir, 0o700)
}

func CheckHomeDir(string) error {
	return nil
}

func publishSlotKey(temporary, path string) error {
	if err := os.Link(temporary, path); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return os.Remove(temporary)
}
