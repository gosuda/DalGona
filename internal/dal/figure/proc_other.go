//go:build !unix && !windows

package figure

import "os/exec"

func configureWorkerCmd(*exec.Cmd) {}

func killWorkerProcess(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
}

func processAlive(pid int) bool {
	return pid > 0
}
