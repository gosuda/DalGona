package syntax

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
)

const (
	windowsErrorDirectory   syscall.Errno = 267
	windowsErrorInvalidName syscall.Errno = 123
)

func TestQueryFlowMaskedPathRejectsLiteralCollisionAndSymbolOverride(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	const masked = "src/{{secret:EDIT_PROBE_TOKEN}}/target.go"
	const normal = "src/plain/target.go"
	writeWorkspaceFiles(t, root, map[string]string{
		normal:      "package plain\nfunc Visible() {}\n",
		"caller.go": "package caller\nfunc Call() { Visible() }\n",
	})
	writeLiteralCollision(t, filepath.Join(root, filepath.FromSlash(masked)))
	for _, symbols := range [][]string{nil, {"Visible"}} {
		q := FlowQuery{Root: root, Symbols: symbols, TargetPath: masked}
		got, err := QueryFlow(t.Context(), q)
		if err != nil || len(got.Symbols)+len(got.Updated)+len(got.Untouched) != 0 || got.Truncated {
			t.Errorf("masked path with symbols %v resolved: %+v, %v", symbols, got, err)
		}
		q.TargetPath = normal
		got, err = QueryFlow(t.Context(), q)
		if err != nil || !slices.Equal(got.Symbols, []string{"Visible"}) || len(got.Untouched) != 1 || got.Untouched[0].Path != "caller.go" {
			t.Errorf("normal path with symbols %v missed Visible or its caller: %+v, %v", symbols, got, err)
		}
	}
}

func TestMaskedNameRefusedAcceptsOnlyWindowsNameErrors(t *testing.T) {
	t.Parallel()
	const (
		dir    = `src\{{secret:EDIT_PROBE_TOKEN}}`
		target = dir + `\target.go`
	)
	mkdir := func(err error) error {
		return &os.PathError{Op: "mkdir", Path: dir, Err: err}
	}
	lookup := func(err error) error {
		return &os.PathError{Op: "CreateFile", Path: target, Err: err}
	}
	for _, tc := range []struct {
		name     string
		mkdirErr error
		statErr  error
		want     bool
	}{
		{"documented refusal", mkdir(windowsErrorDirectory), lookup(windowsErrorInvalidName), true},
		{"refusal with missing path", mkdir(windowsErrorDirectory), lookup(syscall.ENOENT), true},
		{"invalid name from mkdir", mkdir(windowsErrorInvalidName), lookup(windowsErrorInvalidName), false},
		{"directory error from lookup", mkdir(windowsErrorDirectory), lookup(windowsErrorDirectory), false},
		{"missing path from mkdir", mkdir(syscall.ENOENT), lookup(windowsErrorInvalidName), false},
		{"denied mkdir", mkdir(syscall.EACCES), lookup(windowsErrorInvalidName), false},
		{"denied lookup", mkdir(windowsErrorDirectory), lookup(syscall.EACCES), false},
		{"present after refusal", mkdir(windowsErrorDirectory), nil, false},
	} {
		if got := maskedNameRefused(tc.mkdirErr, tc.statErr); got != tc.want {
			t.Errorf("%s: maskedNameRefused = %t, want %t", tc.name, got, tc.want)
		}
	}
}

func maskedNameRefused(mkdirErr, statErr error) bool {
	return errors.Is(mkdirErr, windowsErrorDirectory) &&
		(errors.Is(statErr, windowsErrorInvalidName) || errors.Is(statErr, fs.ErrNotExist))
}

func writeLiteralCollision(t *testing.T, full string) {
	t.Helper()
	if err := os.Mkdir(filepath.Dir(full), 0o755); err != nil {
		if _, statErr := os.Lstat(full); !maskedNameRefused(err, statErr) {
			t.Fatalf("literal collision directory unavailable: %v, lookup: %v", err, statErr)
		}
		return
	}
	if err := os.WriteFile(full, []byte("package collision\nfunc Literal() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}
