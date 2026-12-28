package syntax

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
)

const (
	winErrInvalidParam = syscall.Errno(87)
	winErrInvalidName  = syscall.Errno(123)
	winErrBadPathname  = syscall.Errno(161)
	winErrDirectory    = syscall.Errno(267)
)

func TestQueryFlowMaskedPathRejectsLiteralCollisionAndSymbolOverride(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	const masked = "src/{{secret:EDIT_PROBE_TOKEN}}/target.go"
	const representable = "src/plain_collision/target.go"
	const normal = "src/plain/target.go"
	writeWorkspaceFiles(t, root, map[string]string{
		normal:        "package plain\nfunc Visible() {}\n",
		representable: "package collision\nfunc Representable() {}\n",
		"caller.go":   "package caller\nfunc Call() { Visible(); Representable() }\n",
	})
	created := writeLiteralCollision(t, filepath.Join(root, filepath.FromSlash(masked)))
	if runtime.GOOS != "windows" && !created {
		t.Fatal("expected literal colon collision file to be created on non-Windows host")
	}
	if !isExpectedColonNameRejection(winErrInvalidName) || isExpectedColonNameRejection(syscall.EACCES) {
		t.Fatal("colon invalid-name classifier accepted unrelated error or rejected Win32 123")
	}
	for _, symbols := range [][]string{nil, {"Visible"}} {
		assertMaskedAndNormalFlowControls(t, root, masked, normal, symbols)
	}
	repOut, err := QueryFlow(t.Context(), FlowQuery{Root: root, TargetPath: representable})
	if err != nil || !slices.Equal(repOut.Symbols, []string{"Representable"}) || len(repOut.Untouched) != 1 {
		t.Fatalf("representable control failed: %+v, %v", repOut, err)
	}
}

func assertMaskedAndNormalFlowControls(t *testing.T, root, masked, normal string, symbols []string) {
	t.Helper()
	got, err := QueryFlow(t.Context(), FlowQuery{Root: root, Symbols: symbols, TargetPath: masked})
	if err != nil || len(got.Symbols)+len(got.Updated)+len(got.Untouched) != 0 || got.Truncated {
		t.Errorf("masked path with symbols %v resolved: %+v, %v", symbols, got, err)
	}
	got, err = QueryFlow(t.Context(), FlowQuery{Root: root, Symbols: symbols, TargetPath: normal})
	if err != nil || !slices.Equal(got.Symbols, []string{"Visible"}) || len(got.Untouched) != 1 || got.Untouched[0].Path != "caller.go" {
		t.Errorf("normal path with symbols %v missed Visible or its caller: %+v, %v", symbols, got, err)
	}
}

func writeLiteralCollision(t *testing.T, full string) bool {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		if runtime.GOOS != "windows" || !isExpectedColonNameRejection(err) {
			t.Fatalf("unexpected collision directory error: %v", err)
		}
		if _, statErr := os.Lstat(full); !errors.Is(statErr, fs.ErrNotExist) && !isExpectedColonNameRejection(statErr) {
			t.Fatalf("collision name refused (%v) yet stat returned: %v", err, statErr)
		}
		return false
	}
	if err := os.WriteFile(full, []byte("package collision\nfunc Literal() {}\n"), 0o644); err != nil {
		if runtime.GOOS == "windows" && isExpectedColonNameRejection(err) {
			return false
		}
		t.Fatal(err)
	}
	return true
}

func isExpectedColonNameRejection(err error) bool {
	if errors.Is(err, winErrInvalidParam) || errors.Is(err, winErrInvalidName) || errors.Is(err, winErrBadPathname) || errors.Is(err, winErrDirectory) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "filename, directory name, or volume label syntax is incorrect") || strings.Contains(msg, "parameter is incorrect")
}
