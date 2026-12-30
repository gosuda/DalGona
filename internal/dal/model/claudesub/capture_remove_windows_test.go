//go:build windows

package claudesub

import (
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

func forceRemovalFailure(t *testing.T, dir, sink string) func() {
	t.Helper()
	path, err := windows.UTF16PtrFromString(sink)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(path, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := windows.CloseHandle(handle); err != nil {
			t.Errorf("close capture sink handle: %v", err)
		}
		if err := os.RemoveAll(dir); err != nil {
			t.Errorf("remove capture dir: %v", err)
		}
	}
}
