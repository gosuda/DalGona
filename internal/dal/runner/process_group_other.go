//go:build !windows && !darwin && !linux

package runner

func processGroupDrained(pgid int) bool {
	return false
}

type runTarget struct {
	shimPID  int
	pgid     int
	runID    string
	minStart uint64
	adopts   bool
}

func enableSubreaper() bool { return false }

func reapChildren() {}

func signalDescendantPIDs(runTarget, Signal) error { return nil }

func runStopped(target runTarget) bool { return processGroupStopped(target.pgid) }
