//go:build unix

package figure

import (
	"os/exec"
	"syscall"
)

func configureWorkerCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		killWorkerProcess(cmd)
		return nil
	}
}

func killWorkerProcess(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil && processAlive(cmd.Process.Pid) {
		_ = cmd.Process.Kill()
	}
}
