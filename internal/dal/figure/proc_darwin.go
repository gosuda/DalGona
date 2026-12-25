//go:build darwin

package figure

import "golang.org/x/sys/unix"

const stateZombie = 5

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return false
	}
	return info.Proc.P_stat != stateZombie
}
