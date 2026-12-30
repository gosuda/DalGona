package patch

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/fsutil"
)

type committedMode struct{ planned, committed fs.FileMode }

func (c committedMode) run(t *testing.T) {
	env, cwd := editTestEnv(t)
	writeFixture(t, cwd, "run.sh", "before\n")
	path := filepath.Join(cwd, "run.sh")
	if err := os.Chmod(path, c.planned); err != nil {
		t.Fatal(err)
	}
	plan := planFor(t, env, `{"changes":[{"path":"run.sh","old":"before","new":"after"}]}`)
	if change := plan.Files[0]; !change.PreModeKnown || change.PreMode != c.planned {
		t.Fatalf("recorded mode = %v (known %v), want %v", change.PreMode, change.PreModeKnown, c.planned)
	}
	if err := os.Chmod(path, c.committed); err != nil {
		t.Fatal(err)
	}
	if _, err := plan.Apply(t.Context()); err != nil {
		t.Fatalf("apply: %v", err)
	}
	requireFile(t, path, "after\n")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode() & fsutil.ModeBits; got != c.committed {
		t.Fatalf("mode = %v, want %v", got, c.committed)
	}
}

func TestPatchEditKeepsTheModeTheFileHasAtCommit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits need a Unix host")
	}
	t.Parallel()
	for name, test := range map[string]committedMode{
		"changed during approval":     {planned: 0o644, committed: 0o700},
		"special bit kept by an edit": {planned: 0o755 | fs.ModeSetgid, committed: 0o755 | fs.ModeSetgid},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test.run(t)
		})
	}
}

func TestMagicPlanRecordsSpecialBits(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits need a Unix host")
	}
	t.Parallel()
	env, cwd := editTestEnv(t)
	writeFixture(t, cwd, "sample.ts", "export const a = 1;\n")
	mode := 0o755 | fs.ModeSetgid
	if err := os.Chmod(filepath.Join(cwd, "sample.ts"), mode); err != nil {
		t.Fatal(err)
	}
	completer := &scriptedCompleter{t: t, turns: []scriptedTurn{toolTurn(replaceCall("a = 1", "a = 2")), textTurn("DONE")}}
	plan, err := magicPlan(t, env, completer, "# sample.ts\n- set a to 2")
	if err != nil {
		t.Fatal(err)
	}
	defer plan.Discard()
	if change := plan.Files[0]; !change.PreModeKnown || change.PreMode != mode {
		t.Fatalf("recorded mode = %v (known %v), want %v", change.PreMode, change.PreModeKnown, mode)
	}
}

func assertRenameKeepsSpecialBits(t *testing.T, mode fs.FileMode) {
	env, cwd := editTestEnv(t)
	writeFixture(t, cwd, "run.sh", "echo\n")
	path := filepath.Join(cwd, "run.sh")
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	plan := planFor(t, env, `{"changes":[{"path":"run.sh","rename":"moved.sh"}]}`)
	if _, err := plan.Apply(t.Context()); err != nil {
		t.Fatalf("apply: %v", err)
	}
	moved := filepath.Join(cwd, "moved.sh")
	requireFile(t, moved, "echo\n")
	info, err := os.Stat(moved)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode() & fsutil.ModeBits; got != mode {
		t.Fatalf("mode = %v, want %v", got, mode)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("run.sh stat err = %v, want not exist", err)
	}
}

func TestPatchRenameKeepsSpecialBits(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits need a Unix host")
	}
	t.Parallel()
	for name, mode := range map[string]fs.FileMode{
		"setuid": 0o755 | fs.ModeSetuid,
		"setgid": 0o755 | fs.ModeSetgid,
		"sticky": 0o755 | fs.ModeSticky,
		"all":    0o755 | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assertRenameKeepsSpecialBits(t, mode)
		})
	}
}

func TestPatchRollbackKeepsSpecialBits(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits need a Unix host")
	}
	t.Parallel()
	f := newOutcomeFixture(t)
	twoFiles(t, f)
	mode := 0o755 | fs.ModeSetgid
	path := filepath.Join(f.cwd, "a.txt")
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	failSecondFile(t, f)
	err := f.run(t, HashlineLight, twoFileEdit)
	if err == nil {
		t.Fatal("run succeeded, want failure")
	}
	requireFile(t, path, "a-before\n")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode() & fsutil.ModeBits; got != mode {
		t.Fatalf("mode = %v, want %v", got, mode)
	}
}
