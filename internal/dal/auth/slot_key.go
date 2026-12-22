package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"github.com/gosuda/dalgona/internal/dal/fsutil"
)

type slotKeyStamp struct {
	file os.FileInfo
	hash [sha256.Size]byte
}

func (stamp slotKeyStamp) current(dir string) bool {
	if stamp.file == nil {
		return true
	}
	info, key, err := readSlotKey(filepath.Join(dir, "auth-slots.key"))
	return err == nil && sameAuthFile(stamp.file, info) && stamp.hash == sha256.Sum256(key)
}

func loadSlotKey(dir string) ([]byte, slotKeyStamp, error) {
	path := filepath.Join(dir, "auth-slots.key")
	info, key, err := readSlotKey(path)
	if errors.Is(err, os.ErrNotExist) {
		if err = writeSecure(path, writeSlotKey, publishSlotKey); err != nil {
			return nil, slotKeyStamp{}, err
		}
		info, key, err = readSlotKey(path)
	}
	if err != nil {
		return nil, slotKeyStamp{}, err
	}
	return key, slotKeyStamp{file: info, hash: sha256.Sum256(key)}, nil
}

func validSlotKeyFile(info os.FileInfo) bool {
	return info.Mode().IsRegular() && info.Size() == sha256.Size &&
		(runtime.GOOS == "windows" || info.Mode() == 0o600)
}

func readSlotKey(path string) (os.FileInfo, []byte, error) {
	file, err := fsutil.OpenNoFollow(path)
	if err != nil {
		return nil, nil, fmt.Errorf("open auth-slots.key: %w", err)
	}
	info, err := file.Stat()
	if err != nil {
		return nil, nil, errors.Join(fmt.Errorf("stat opened auth-slots.key: %w", err), file.Close())
	}
	if !validSlotKeyFile(info) {
		return nil, nil, errors.Join(errors.New("auth: auth-slots.key must be a regular 32-byte file with mode 0600"), file.Close())
	}
	var key [sha256.Size + 1]byte
	n, readErr := file.ReadAt(key[:], 0)
	if errors.Is(readErr, io.EOF) {
		readErr = nil
	}
	if err = errors.Join(readErr, file.Close()); err != nil {
		return nil, nil, fmt.Errorf("read auth-slots.key: %w", err)
	}
	if n != sha256.Size {
		return nil, nil, errors.New("auth: auth-slots.key changed size during read")
	}
	return info, key[:n], nil
}

func writeSlotKey(file *os.File) error {
	var key [sha256.Size]byte
	_, _ = rand.Read(key[:])
	if _, err := file.Write(key[:]); err != nil {
		return fmt.Errorf("write auth-slots.key: %w", err)
	}
	return nil
}

func assignUnknownIDs(provider string, raw jsontext.Value, slots []Credential, key []byte) error {
	mac := hmac.New(sha256.New, key)
	return visitSlots(raw, func(index int, item jsontext.Value) error {
		if slots[index].ID != "" {
			return nil
		}
		canonical := item.Clone()
		if err := canonical.Canonicalize(); err != nil {
			return errors.New("cannot canonicalize unmanaged slot")
		}
		mac.Reset()
		_, _ = mac.Write([]byte(provider))
		_, _ = mac.Write(canonical)
		var digest [sha256.Size]byte
		slots[index].ID = hex.EncodeToString(mac.Sum(digest[:0])[:slotIDLength/2])
		return nil
	})
}
