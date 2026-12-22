//go:build linux

package runner

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
)

type procStat struct {
	state   string
	ppid    int
	pgrp    int
	session int
	start   uint64
}

type runTarget struct {
	shimPID  int
	pgid     int
	runID    string
	minStart uint64
	adopts   bool
}

func enableSubreaper() bool {
	return unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0) == nil
}

func reapChildren() {
	var status unix.WaitStatus
	for {
		pid, err := unix.Wait4(-1, &status, unix.WNOHANG, nil)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil || pid <= 0 {
			return
		}
	}
}

func scanProcPIDs(visit func(int) bool) bool {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false
	}
	for _, entry := range entries {
		pid, convErr := strconv.Atoi(entry.Name())
		if convErr != nil {
			continue
		}
		if !visit(pid) {
			return false
		}
	}
	return true
}

const treePasses = 8

var treeLimit = 4096

var readProcFile = os.ReadFile

var signalPermission = syscall.Kill

var procChildrenListed = sync.OnceValue(func() bool {
	_, err := os.Stat("/proc/thread-self/children")
	return err == nil
})

type procRef struct {
	pid   int
	start uint64
}

type descendantPass struct {
	target   runTarget
	verified map[int]uint64
	climb    []procRef
	walked   bool
}

func newDescendantPass(target runTarget) *descendantPass {
	return &descendantPass{target: target, verified: map[int]uint64{}}
}

func scanRunCandidates(target runTarget, visit func(pid int, listed bool) bool) (complete bool, walked bool) {
	pids, settled, ok := runTreePIDs(target)
	if !ok {
		return scanProcPIDs(func(pid int) bool { return visit(pid, false) }), false
	}
	for _, pid := range pids {
		if !visit(pid, true) {
			return false, true
		}
	}
	return settled && rootListsOnly(target, pids), true
}

func runTreePIDs(target runTarget) (pids []int, settled bool, ok bool) {
	if !target.adopts || !procChildrenListed() || !treeRootRuns(target) {
		return nil, false, false
	}
	pids, settled, err := walkRunPasses(target.shimPID)
	if err != nil || !treeRootRuns(target) {
		return nil, false, false
	}
	return pids, settled, true
}

func walkRunPasses(root int) (pids []int, settled bool, err error) {
	seen := map[int]bool{root: true}
	for pass := range treePasses {
		added, truncated, err := walkRunTree(root, seen)
		if err != nil {
			return nil, false, err
		}
		pids = append(pids, added...)
		if truncated {
			break
		}
		if pass > 0 && len(added) == 0 {
			return pids, true, nil
		}
	}
	return pids, false, nil
}

func rootListsOnly(target runTarget, pids []int) bool {
	children, err := procChildren(target.shimPID)
	if err != nil || len(children) > treeLimit {
		return false
	}
	unknown := slices.ContainsFunc(children, func(child int) bool { return !slices.Contains(pids, child) })
	return !unknown && treeRootRuns(target)
}

func treeRootRuns(target runTarget) bool {
	stat, ok := readProcStat(target.shimPID)
	return ok && stat.state != "Z" && stat.start == target.minStart
}

func walkRunTree(root int, seen map[int]bool) (added []int, truncated bool, err error) {
	queue := []int{root}
	walked := map[int]bool{root: true}
	for next := 0; next < len(queue) && !truncated; next++ {
		children, err := procChildren(queue[next])
		if err != nil {
			return nil, false, err
		}
		queue, truncated = enqueueChildren(queue, walked, children)
	}
	for _, pid := range queue[1:] {
		if !seen[pid] {
			seen[pid] = true
			added = append(added, pid)
		}
	}
	return added, truncated, nil
}

func enqueueChildren(queue []int, walked map[int]bool, children []int) (grown []int, truncated bool) {
	for _, child := range children {
		if walked[child] {
			continue
		}
		if len(walked) > treeLimit {
			return queue, true
		}
		walked[child] = true
		queue = append(queue, child)
	}
	return queue, false
}

func procChildren(pid int) ([]int, error) {
	dir := "/proc/" + strconv.Itoa(pid) + "/task"
	tasks, err := os.ReadDir(dir)
	if err != nil {
		return nil, ignoreExited(err)
	}
	var children []int
	for _, task := range tasks {
		if len(children) > treeLimit {
			break
		}
		data, err := readProcFile(dir + "/" + task.Name() + "/children")
		if err = ignoreExited(err); err != nil {
			return nil, err
		}
		for field := range strings.FieldsSeq(string(data)) {
			child, err := strconv.Atoi(field)
			if err != nil {
				return nil, fmt.Errorf("runner: read children: %w", err)
			}
			children = append(children, child)
		}
	}
	return children, nil
}

func ignoreExited(err error) error {
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, unix.ESRCH) {
		return nil
	}
	return err
}

func processGroupDrained(pgid int) bool {
	return scanProcPIDs(func(pid int) bool {
		return !memberRunsGroup(pid, pgid)
	})
}

func memberRunsGroup(pid int, pgid int) bool {
	stat, ok := readProcStat(pid)
	return ok && stat.pgrp == pgid && stat.state != "Z"
}

func isProtectedCandidate(pid int, target runTarget) bool {
	return pid <= 1 || pid == target.shimPID || pid == os.Getpid() || pid == os.Getppid()
}

func runStopped(target runTarget) bool {
	complete, walked := scanRunCandidates(target, func(pid int, listed bool) bool {
		return !isRunDescendant(pid, target, listed)
	})
	return complete && (walked || processGroupStopped(target.pgid))
}

func eligibleProcStat(pid int, target runTarget) (procStat, bool) {
	if isProtectedCandidate(pid, target) {
		return procStat{}, false
	}
	stat, ok := readProcStat(pid)
	if !ok || stat.state == "Z" || stat.ppid == 2 {
		return procStat{}, false
	}
	if target.minStart > 0 && stat.start < target.minStart {
		return procStat{}, false
	}
	return stat, true
}

func isRunDescendant(pid int, target runTarget, listed bool) bool {
	stat, ok := eligibleProcStat(pid, target)
	if !ok {
		return false
	}
	if target.pgid > 0 && stat.pgrp == target.pgid {
		return true
	}
	return listed && maySignal(pid) || matchesEscapedTarget(pid, stat, target)
}

func isEscapedDescendant(pid int, target runTarget, listed bool) bool {
	stat, ok := eligibleProcStat(pid, target)
	if !ok {
		return false
	}
	if target.pgid > 0 && stat.pgrp == target.pgid {
		return false
	}
	return listed && maySignal(pid) || matchesEscapedTarget(pid, stat, target)
}

func maySignal(pid int) bool {
	return !errors.Is(signalPermission(pid, 0), syscall.EPERM)
}

func signalDescendantPIDs(target runTarget, signal Signal) error {
	pass := newDescendantPass(target)
	sig := unixSignal(signal)
	var firstErr error
	for _, pid := range pass.find() {
		if err := signalDescendant(pid, pass, sig); err != nil && firstErr == nil {
			firstErr = fmt.Errorf("runner: signal descendant %d: %w", pid, err)
		}
	}
	return firstErr
}

func runDescendantPIDs(target runTarget) []int {
	return newDescendantPass(target).find()
}

func (pass *descendantPass) find() []int {
	var pids []int
	_, pass.walked = scanRunCandidates(pass.target, func(pid int, listed bool) bool {
		if isEscapedDescendant(pid, pass.target, listed) {
			pids = append(pids, pid)
		}
		return true
	})
	return pids
}

func signalDescendant(pid int, pass *descendantPass, signal syscall.Signal) error {
	process, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	defer func() { _ = process.Release() }()
	if !pass.holds(pid) {
		return nil
	}
	if err := process.Signal(signal); !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	return nil
}

func (pass *descendantPass) holds(pid int) bool {
	if !pass.walked {
		return isEscapedDescendant(pid, pass.target, false)
	}
	_, live := eligibleProcStat(pid, pass.target)
	return live && pass.descendsFromShim(pid)
}

func (pass *descendantPass) descendsFromShim(pid int) bool {
	if !pass.target.adopts {
		return false
	}
	pass.climb = pass.climb[:0]
	if !pass.climbToShim(pid) {
		return false
	}
	for _, ref := range pass.climb {
		pass.verified[ref.pid] = ref.start
	}
	return true
}

func (pass *descendantPass) climbToShim(pid int) bool {
	for range treeLimit {
		stat, ok := readProcStat(pid)
		if !ok {
			return false
		}
		if start, known := pass.verified[pid]; known && start == stat.start {
			return true
		}
		pass.climb = append(pass.climb, procRef{pid: pid, start: stat.start})
		if stat.ppid == pass.target.shimPID {
			return treeRootRuns(pass.target)
		}
		if stat.ppid <= 1 {
			return false
		}
		pid = stat.ppid
	}
	return false
}

func matchesEscapedTarget(pid int, stat procStat, target runTarget) bool {
	if target.pgid > 0 && stat.session == target.pgid {
		return true
	}
	return processHasRunID(pid, target.runID)
}

func processHasRunID(pid int, runID string) bool {
	if runID == "" {
		return false
	}
	data, err := readProcFile("/proc/" + strconv.Itoa(pid) + "/environ")
	if err != nil {
		return false
	}
	needle := []byte(runIDEnvironment + "=" + runID)
	for entry := range bytes.SplitSeq(data, []byte{0}) {
		if bytes.Equal(entry, needle) {
			return true
		}
	}
	return false
}

func readProcStat(pid int) (procStat, bool) {
	data, err := readProcFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return procStat{}, false
	}
	_, fieldsText, found := strings.CutLast(string(data), ")")
	if !found {
		return procStat{}, false
	}
	fields := strings.Fields(fieldsText)
	if len(fields) <= 19 {
		return procStat{}, false
	}
	return parseProcStatFields(fields)
}

func parseProcStatFields(fields []string) (procStat, bool) {
	ppid, err1 := strconv.Atoi(fields[1])
	pgrp, err2 := strconv.Atoi(fields[2])
	session, err3 := strconv.Atoi(fields[3])
	start, err4 := strconv.ParseUint(fields[19], 10, 64)
	if errors.Join(err1, err2, err3, err4) != nil {
		return procStat{}, false
	}
	return procStat{state: fields[0], ppid: ppid, pgrp: pgrp, session: session, start: start}, true
}
