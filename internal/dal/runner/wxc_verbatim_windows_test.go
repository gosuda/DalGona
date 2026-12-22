//go:build windows

package runner

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestWrapWXCPreservesVerbatimShellQuotes(t *testing.T) {
	const exe = `C:\Program Files\Dalgona\wxc-exec.exe`
	probe := wxcProbeOnce
	t.Cleanup(func() { wxcProbeOnce = probe })
	wxcProbeOnce = func() wxcProbeState {
		return wxcProbeState{available: true, exePath: exe}
	}
	dir := t.TempDir()
	argv := WindowsShellArgv(`echo "a b"`)
	cmd := &exec.Cmd{Path: argv[0], Args: argv}
	configureShimCommand(cmd, argv)
	if err := wrapWXCCommand(cmd, dir, Sandbox{Mode: SandboxReadOnly, Network: NetworkDeny}); err != nil {
		t.Fatal(err)
	}
	want := `"` + exe + `" --policy "` + filepath.Join(dir, "wxc-policy.json") + `" -- cmd /S /C "echo "a b""`
	if got := cmd.SysProcAttr.CmdLine; got != want {
		t.Fatalf("wrapped command line = %q, want %q", got, want)
	}
}
