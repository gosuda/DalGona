package agent

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/fsutil"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

const modeScript = "#!/bin/sh\necho old\n"

func skipWithoutUnixModes(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("permission bits need a Unix host")
	}
}

func chmod(t *testing.T, path string, mode fs.FileMode) {
	t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func requireDiskFile(t *testing.T, path, content string, mode fs.FileMode) {
	t.Helper()
	assertDiskContent(t, path, content)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode() & fsutil.ModeBits; got != mode {
		t.Fatalf("%s mode = %04o, want %04o", path, fsutil.UnixMode(got), fsutil.UnixMode(mode))
	}
}

func (h *harness) writeMode(rel, content string, mode fs.FileMode) string {
	h.t.Helper()
	h.write(rel, content)
	path := filepath.Join(h.cwd, rel)
	chmod(h.t, path, mode)
	return path
}

func (h *harness) restart(id string) *Thread {
	h.t.Helper()
	if err := h.host.Close(); err != nil {
		h.t.Fatal(err)
	}
	h.host = h.newHost()
	return resumeOrFail(h.t, h.host, id)
}

func previewedMode(t *testing.T, thread *Thread, path string) (string, string) {
	t.Helper()
	preview, err := thread.PreviewUndoFiles(t.Context())
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	i := slices.IndexFunc(preview.Files, func(entry UndoFileEntry) bool { return entry.Path == path })
	if i < 0 {
		t.Fatalf("preview lacks %s: %+v", path, preview.Files)
	}
	return preview.TurnID, preview.Files[i].Mode
}

type modeUndo struct {
	name    string
	mode    fs.FileMode
	edits   []string
	between fs.FileMode
	want    fs.FileMode
	label   string
}

func (c modeUndo) run(t *testing.T) {
	h := newHarness(t, withApproval(config.ApprovalYolo))
	path := h.writeMode("run.sh", modeScript, c.mode)
	thread := h.start()
	replies := make([]response, 0, len(c.edits)+1)
	for i, args := range c.edits {
		replies = append(replies, calls(call{id: "p" + string(rune('1'+i)), name: "patch", args: args}))
	}
	completeUndoTurn(t, h, thread, "change run.sh", append(replies, text("done"))...)
	if c.between != 0 {
		chmod(t, path, c.between)
	}
	id := thread.ID()
	closeThread(t, thread)
	thread = h.restart(id)

	turnID, label := previewedMode(t, thread, "run.sh")
	if label != c.label {
		t.Fatalf("previewed mode = %q, want %q", label, c.label)
	}
	if _, err := thread.UndoFiles(t.Context(), turnID); err != nil {
		t.Fatalf("undo: %v", err)
	}
	requireDiskFile(t, path, modeScript, c.want)
}

func TestUndoFilesRestoresPermissionBits(t *testing.T) {
	skipWithoutUnixModes(t)
	t.Parallel()
	const remove = `{"changes":[{"path":"run.sh","delete":true}]}`
	for _, test := range []modeUndo{
		{name: "deleted executable", mode: 0o755, edits: []string{remove}, want: 0o755, label: "0755"},
		{name: "deleted private file", mode: 0o600, edits: []string{remove}, want: 0o600, label: "0600"},
		{
			name: "deleted and created again", mode: 0o755, want: 0o755, label: "0644 -> 0755",
			edits: []string{remove, `{"changes":[{"path":"run.sh","create":"echo new\n"}]}`},
		},
		{
			name: "deleted, created again and deleted again", mode: 0o755, want: 0o755, label: "0755",
			edits: []string{remove, `{"changes":[{"path":"run.sh","create":"echo new\n"}]}`, remove},
		},
		{
			name: "renamed away", mode: 0o750, want: 0o750, label: "0750",
			edits: []string{`{"changes":[{"path":"run.sh","rename":"moved.sh"}]}`},
		},
		{
			name: "edited in place then changed by the user", mode: 0o755, between: 0o700, want: 0o700, label: "0700",
			edits: []string{patchArgs("run.sh", [2]string{"echo old", "echo new"})},
		},
		{name: "deleted setuid script", mode: 0o755 | fs.ModeSetuid, edits: []string{remove}, want: 0o755 | fs.ModeSetuid, label: "4755"},
		{name: "deleted setgid script", mode: 0o755 | fs.ModeSetgid, edits: []string{remove}, want: 0o755 | fs.ModeSetgid, label: "2755"},
		{name: "deleted sticky file", mode: 0o640 | fs.ModeSticky, edits: []string{remove}, want: 0o640 | fs.ModeSticky, label: "1640"},
		{
			name: "special bit added by the user after the turn", mode: 0o755, between: 0o755 | fs.ModeSetgid, want: 0o755 | fs.ModeSetgid, label: "2755",
			edits: []string{patchArgs("run.sh", [2]string{"echo old", "echo new"})},
		},
		{
			name: "created again and changed by the user", mode: 0o755, between: 0o600, want: 0o755, label: "0600 -> 0755",
			edits: []string{remove, `{"changes":[{"path":"run.sh","create":"echo new\n"}]}`},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			test.run(t)
		})
	}
}

func TestUndoFilesRestoresTheModeTheFileHadWhenTheTurnRemovedIt(t *testing.T) {
	skipWithoutUnixModes(t)
	t.Parallel()
	var h *harness
	h = newHookedUndoHarness(t, func(callID string, result tool.Result, err error) (tool.Result, error) {
		if callID == "p1" {
			if chmodErr := os.Chmod(filepath.Join(h.cwd, "run.sh"), 0o400); chmodErr != nil {
				t.Error(chmodErr)
			}
		}
		return result, err
	})
	path := h.writeMode("run.sh", modeScript, 0o755)
	thread := h.start()
	turnID := completeUndoTurn(t, h, thread, "edit then delete",
		calls(call{id: "p1", name: "patch", args: patchArgs("run.sh", [2]string{"echo old", "echo new"})}),
		calls(call{id: "p2", name: "patch", args: `{"changes":[{"path":"run.sh","delete":true}]}`}),
		text("done"))
	if _, err := thread.UndoFiles(t.Context(), turnID); err != nil {
		t.Fatalf("undo: %v", err)
	}
	requireDiskFile(t, path, modeScript, 0o400)
}

func TestUndoFilesRefusesAnUnreadableModeBeforeAnyWrite(t *testing.T) {
	skipWithoutUnixModes(t)
	t.Parallel()
	failing := false
	h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.cfg.Runner = func(ctx context.Context, id, name string) (runner.Runner, error) {
			base, err := h.runner(ctx, id, name)
			if err != nil {
				return nil, err
			}
			return interceptUndoRunner{Runner: base, onStat: func(path string) error {
				if failing && filepath.Base(path) == "b.sh" {
					return fs.ErrPermission
				}
				return nil
			}}, nil
		}
	})
	first := h.writeMode("a.sh", "a-before\n", 0o755)
	second := h.writeMode("b.sh", "b-before\n", 0o755)
	thread := h.start()
	turnID := completeUndoTurn(t, h, thread, "edit both",
		calls(call{id: "p1", name: "patch", args: patchArgs("a.sh", [2]string{"a-before", "a-after"})}),
		calls(call{id: "p2", name: "patch", args: patchArgs("b.sh", [2]string{"b-before", "b-after"})}),
		text("done"))

	failing = true
	_, previewErr := thread.PreviewUndoFiles(t.Context())
	_, applyErr := thread.UndoFiles(t.Context(), turnID)
	for operation, err := range map[string]error{"preview": previewErr, "apply": applyErr} {
		drift, ok := errors.AsType[*UndoDriftError](err)
		if !ok || drift.Restored || !errors.Is(err, ErrUndoUnknownMode) || !errors.Is(err, fs.ErrPermission) {
			t.Fatalf("%s: got %v, want unreadable permissions with restored=false", operation, err)
		}
	}
	requireDiskFile(t, first, "a-after\n", 0o755)
	requireDiskFile(t, second, "b-after\n", 0o755)
}

func (h *harness) seedCompletedEdit(files ...event.FileChange) *Thread {
	h.t.Helper()
	args := `{"changes":[]}`
	h.seed(prefix(openTurn("edit"), []event.Event{assistantCall("c1", "patch", args)}, approved("c1", "edit"), []event.Event{
		startedCall("c1", "patch", "edit", args, files...),
		event.ToolCompleted{CallID: "c1", OK: true, Recovered: "none"},
		event.TurnCompleted{TurnID: "t", Status: statusCompleted},
	})...)
	return resumeOrFail(h.t, h.host, crashSession)
}

func (h *harness) deletion(path, content string) event.FileChange {
	change := h.fileChange(path, content, "")
	change.PostSHA = ""
	return change
}

func TestUndoFilesKeepsAnUnrecordedModeUnverified(t *testing.T) {
	skipWithoutUnixModes(t)
	t.Parallel()
	h := newHarness(t)
	edited := h.writeMode("a.sh", "a-after\n", 0o755)
	thread := h.seedCompletedEdit(h.fileChange("a.sh", "a-before\n", "a-after\n"), h.deletion("gone.sh", modeScript))

	turnID, label := previewedMode(t, thread, "gone.sh")
	if label != UndoModeUnknown {
		t.Fatalf("previewed mode = %q, want %q", label, UndoModeUnknown)
	}
	if _, present := previewedMode(t, thread, "a.sh"); present != "0755" {
		t.Fatalf("mode of the present file = %q, want 0755", present)
	}
	if _, err := thread.UndoFiles(t.Context(), turnID); !errors.Is(err, ErrUndoUnknownMode) {
		t.Fatalf("apply err = %v, want ErrUndoUnknownMode", err)
	}
	requireDiskFile(t, edited, "a-after\n", 0o755)
	if _, err := os.Stat(filepath.Join(h.cwd, "gone.sh")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("refused undo recreated gone.sh: %v", err)
	}
}

func TestRecoverEditRestoresTheModesOfMissingAndPresentFiles(t *testing.T) {
	skipWithoutUnixModes(t)
	t.Parallel()
	h := newHarness(t)
	h.write("b.txt", "b-old\n")
	deleted := h.deletion("run.sh", modeScript)
	mode := 0o755 | fs.ModeSetgid
	deleted.PreMode = &mode
	present := h.writeMode("c.txt", "c-new\n", 0o750|fs.ModeSetgid)
	got := completedOutputs(h.recoverMixedEdit(deleted, h.fileChange("b.txt", "b-old\n", "b-new\n"), h.fileChange("c.txt", "c-old\n", "c-new\n")))["c1"]
	if got.Recovered != "interrupted" {
		t.Fatalf("completion = %+v", got)
	}
	requireDiskFile(t, filepath.Join(h.cwd, "run.sh"), modeScript, mode)
	requireDiskFile(t, present, "c-old\n", 0o750|fs.ModeSetgid)
}

func TestRecoverEditKeepsTheLiveModeOfAPresentFile(t *testing.T) {
	skipWithoutUnixModes(t)
	t.Parallel()
	h := newHarness(t)
	path := h.writeMode("c.txt", "c-new\n", 0o750|fs.ModeSetgid)
	change := h.fileChange("c.txt", "c-old\n", "c-new\n")
	preMode := fs.FileMode(0o600)
	change.PreMode = &preMode
	h.write("b.txt", "b-old\n")
	completion := completedOutputs(h.recoverMixedEdit(change, h.fileChange("b.txt", "b-old\n", "b-new\n")))["c1"]
	if completion.Recovered != "interrupted" {
		t.Fatalf("completion = %+v", completion)
	}
	requireDiskFile(t, path, "c-old\n", 0o750|fs.ModeSetgid)
}
