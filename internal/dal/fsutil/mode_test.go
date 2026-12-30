package fsutil

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

type strippedInfo struct{ fs.FileInfo }

func (i strippedInfo) Mode() fs.FileMode { return i.FileInfo.Mode() &^ fs.ModeSetgid }

func TestChmodKeptReportsABitThatTheSystemDropped(t *testing.T) {
	stat := statAfterChmod
	t.Cleanup(func() { statAfterChmod = stat })
	statAfterChmod = func(file *os.File) (fs.FileInfo, error) {
		info, err := stat(file)
		return strippedInfo{info}, err
	}
	file, err := os.Create(filepath.Join(t.TempDir(), "run.sh"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	if err := ChmodKept(file, 0o755|fs.ModeSetgid); !errors.Is(err, ErrModeNotKept) {
		t.Fatalf("ChmodKept with a dropped set-group-ID = %v, want ErrModeNotKept", err)
	}
	if err := ChmodKept(file, 0o755); err != nil {
		t.Fatalf("ChmodKept without special bits = %v", err)
	}
}
