package agent

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/runner"
)

type faultPoints map[string]func() error

func (f faultPoints) fire(point, path string) error {
	key := point + " " + filepath.Base(path)
	fault, armed := f[key]
	if !armed {
		return nil
	}
	delete(f, key)
	return fault()
}

func newFaultyUndoHarness(t *testing.T, faults faultPoints) *harness {
	t.Helper()
	return newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.cfg.Runner = func(ctx context.Context, id, name string) (runner.Runner, error) {
			base, err := h.runner(ctx, id, name)
			if err != nil {
				return nil, err
			}
			return interceptUndoRunner{
				Runner:      base,
				onStat:      func(path string) error { return faults.fire("stat", path) },
				onWrite:     func(path string, _ []byte, _ fs.FileMode) error { return faults.fire("write", path) },
				afterWrite:  func(path string) error { return faults.fire("wrote", path) },
				onRemove:    func(path string) error { return faults.fire("remove", path) },
				afterRemove: func(path string) error { return faults.fire("removed", path) },
			}, nil
		}
	})
}

type diskState struct {
	content string
	mode    fs.FileMode
}

func readDiskState(t *testing.T, path string) diskState {
	t.Helper()
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return diskState{}
	}
	if err != nil {
		t.Fatal(err)
	}
	return diskState{content: mustReadDisk(t, path), mode: info.Mode().Perm()}
}

func (h *harness) fourFileTurn() (*Thread, string) {
	h.t.Helper()
	h.writeMode("a.txt", "a-before\n", 0o755)
	h.writeMode("b.txt", "b-before\n", 0o600)
	h.writeMode("gone.txt", "gone\n", 0o640)
	thread := h.start()
	turnID := completeUndoTurn(h.t, h, thread, "change four files",
		calls(call{id: "p1", name: "patch", args: patchArgs("a.txt", [2]string{"a-before", "a-after"})}),
		calls(call{id: "p2", name: "patch", args: patchArgs("b.txt", [2]string{"b-before", "b-after"})}),
		calls(call{id: "p3", name: "patch", args: `{"changes":[{"path":"gone.txt","delete":true}]}`}),
		calls(call{id: "p4", name: "patch", args: `{"changes":[{"path":"new.txt","create":"created\n"}]}`}),
		text("done"))
	chmod(h.t, filepath.Join(h.cwd, "new.txt"), 0o700)
	return thread, turnID
}

type brokenUndo struct {
	name    string
	at      string
	replace map[string]diskState
	also    map[string]error
	cause   error
	want    []error
	reports []string
	stuck   map[string]diskState
}

func (c brokenUndo) arm(h *harness, faults faultPoints) {
	faults[c.at] = func() error {
		for rel, state := range c.replace {
			h.writeMode(rel, state.content, state.mode)
		}
		for point, err := range c.also {
			faults[point] = func() error { return err }
		}
		return c.cause
	}
}

func (c brokenUndo) requireError(t *testing.T, err error) {
	t.Helper()
	for _, want := range c.want {
		if !errors.Is(err, want) {
			t.Fatalf("UndoFiles err = %v, want %v", err, want)
		}
	}
	report := err.Error()
	for _, want := range c.reports {
		if !strings.Contains(report, want) {
			t.Fatalf("UndoFiles err = %q, want it to report %q", report, want)
		}
	}
	if got := strings.Count(report, "undo-files: rollback "); got != len(c.reports) {
		t.Fatalf("UndoFiles err = %q, has %d rollback reports, want %d", report, got, len(c.reports))
	}
	if _, incomplete := errors.AsType[*UndoIncompleteError](err); incomplete != (len(c.reports) > 0) {
		t.Fatalf("UndoFiles err = %q, incomplete = %t, want %t", report, incomplete, len(c.reports) > 0)
	}
}

func (c brokenUndo) run(t *testing.T) {
	faults := faultPoints{}
	h := newFaultyUndoHarness(t, faults)
	thread, turnID := h.fourFileTurn()
	c.arm(h, faults)

	_, err := thread.UndoFiles(t.Context(), turnID)

	disk := map[string]diskState{
		"a.txt": {"a-after\n", 0o755}, "b.txt": {"b-after\n", 0o600}, "gone.txt": {}, "new.txt": {"created\n", 0o700},
	}
	maps.Copy(disk, c.replace)
	maps.Copy(disk, c.stuck)
	for rel, want := range disk {
		if got := readDiskState(t, filepath.Join(h.cwd, rel)); got != want {
			t.Errorf("%s = %q mode %04o, want %q mode %04o (err = %v)", rel, got.content, got.mode, want.content, want.mode, err)
		}
	}
	c.requireError(t, err)
}

func TestUndoFilesReconcilesEveryAttemptedFileAfterAFailure(t *testing.T) {
	skipWithoutUnixModes(t)
	t.Parallel()
	errLate := errors.New("injected late error")
	errRestore := errors.New("injected restore error")
	errInspect := errors.New("injected stat error")
	skipped := func(path string) string { return ErrUndoRollbackSkipped.Error() + ": " + path }
	for _, test := range []brokenUndo{
		{name: "sync error after the second write", at: "wrote b.txt", cause: errLate, want: []error{errLate}},
		{name: "error after a deleted file is written again", at: "wrote gone.txt", cause: errLate, want: []error{errLate}},
		{name: "error after a removal", at: "removed new.txt", cause: errLate, want: []error{errLate}},
		{
			name: "failing file replaced by another writer", at: "wrote b.txt", cause: errLate,
			replace: map[string]diskState{"b.txt": {"replaced\n", 0o600}},
			want:    []error{errLate, ErrUndoRollbackSkipped},
			reports: []string{skipped("b.txt")},
		},
		{
			name: "failing file given another mode", at: "wrote b.txt", cause: errLate,
			replace: map[string]diskState{"b.txt": {"b-before\n", 0o640}},
			want:    []error{errLate, ErrUndoRollbackSkipped},
			reports: []string{skipped("b.txt")},
		},
		{
			name: "removed path created again", at: "removed new.txt", cause: errLate,
			replace: map[string]diskState{"new.txt": {"replaced\n", 0o644}},
			want:    []error{errLate, ErrUndoRollbackSkipped},
			reports: []string{skipped("new.txt")},
		},
		{
			name: "failing file cannot be inspected", at: "wrote b.txt", cause: errLate,
			also:    map[string]error{"stat b.txt": errInspect},
			want:    []error{errLate, errInspect, ErrUndoRollbackSkipped},
			reports: []string{skipped("b.txt")},
			stuck:   map[string]diskState{"b.txt": {"b-before\n", 0o600}},
		},
		{
			name: "failure before a write, a replaced file and a failed restore", at: "remove new.txt", cause: errLate,
			replace: map[string]diskState{"a.txt": {"replaced\n", 0o755}},
			also:    map[string]error{"write b.txt": errRestore},
			want:    []error{errLate, errRestore, ErrUndoRollbackSkipped},
			reports: []string{skipped("a.txt"), "undo-files: rollback write b.txt"},
			stuck:   map[string]diskState{"b.txt": {"b-before\n", 0o600}},
		},
		{
			name: "later file replaced before its write", at: "wrote a.txt",
			replace: map[string]diskState{"b.txt": {"replaced\n", 0o600}},
			want:    []error{ErrUndoFileDrift},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			test.run(t)
		})
	}
}

func TestUndoDriftCountsARemovedFileAsRestoredOnlyWithItsFirstMode(t *testing.T) {
	skipWithoutUnixModes(t)
	t.Parallel()
	h := newFaultyUndoHarness(t, faultPoints{})
	thread, turnID := h.fourFileTurn()
	if _, err := thread.UndoFiles(t.Context(), turnID); err != nil {
		t.Fatal(err)
	}
	requireRestored := func(step string, want bool) {
		t.Helper()
		_, err := thread.PreviewUndoFiles(t.Context())
		if drift, ok := errors.AsType[*UndoDriftError](err); !ok || drift.Restored != want {
			t.Fatalf("%s: PreviewUndoFiles err = %v, want drift with restored %t", step, err, want)
		}
	}
	requireRestored("after the undo", true)
	chmod(t, filepath.Join(h.cwd, "a.txt"), 0o700)
	requireRestored("a kept file with another mode", true)
	chmod(t, filepath.Join(h.cwd, "gone.txt"), 0o600)
	requireRestored("a removed file with another mode", false)
}
