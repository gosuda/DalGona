package patch

import (
	"slices"
	"sync"

	"github.com/gosuda/dalgona/internal/dal/tool"
)

type pathLock struct {
	sync.Mutex
	users int
}

type pathTransition struct {
	fromSHA string
	toSHA   string
	appID   string
}

const maxPathTransitions = 64

type pathLockSet struct {
	mu      sync.Mutex
	locks   map[string]*pathLock
	history map[string][]pathTransition
}

var pathLocks = &pathLockSet{
	locks:   make(map[string]*pathLock),
	history: make(map[string][]pathTransition),
}

func lockPaths(files []*stagedFile) []string {
	paths := make([]string, 0, len(files)*2)
	for _, file := range files {
		paths = append(paths, file.absolute)
		if file.renameTo != "" {
			paths = append(paths, file.renameAbs)
		}
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}

func (l *pathLockSet) acquire(paths []string) {
	for _, path := range paths {
		l.claim(path).Lock()
	}
}

func (l *pathLockSet) claim(path string) *pathLock {
	l.mu.Lock()
	defer l.mu.Unlock()
	lock := l.locks[path]
	if lock == nil {
		lock = new(pathLock)
		l.locks[path] = lock
	}
	lock.users++
	return lock
}

func (l *pathLockSet) release(paths []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, path := range paths {
		lock := l.locks[path]
		lock.users--
		if lock.users == 0 {
			delete(l.locks[path]
			)
		}
		lock.Unlock()
	}
}

func (l *pathLockSet) recordTransition(absPath, fromSHA, toSHA, appID string) {
	if absPath == "" || appID == "" || fromSHA == toSHA {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.history[absPath] = append(l.history[absPath], pathTransition{
		fromSHA: fromSHA,
		toSHA:   toSHA,
		appID:   appID,
	})
	if entries := l.history[absPath]; len(entries) > maxPathTransitions {
		l.history[absPath] = slices.Clone(entries[len(entries)-maxPathTransitions:])
	}
}

func (l *pathLockSet) classifyConflict(absPath, expectedSHA, observedSHA string) (tool.InterferenceKind, string) {
	l.mu.Lock()
	entries := slices.Clone(l.history[absPath])
	l.mu.Unlock()
	if winner := matchTransitionChain(entries, expectedSHA, observedSHA); winner != "" {
		return tool.InterferenceCoordinated, winner
	}
	return tool.InterferenceExternal, ""
}

func matchTransitionChain(entries []pathTransition, expectedSHA, observedSHA string) string {
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].toSHA != observedSHA {
			continue
		}
		if reachesExpectedSHA(entries[:i], entries[i].fromSHA, expectedSHA) {
			return entries[i].appID
		}
	}
	return ""
}

func reachesExpectedSHA(prefix []pathTransition, curSHA, expectedSHA string) bool {
	if curSHA == expectedSHA {
		return true
	}
	for j := len(prefix) - 1; j >= 0; j-- {
		if prefix[j].toSHA == curSHA {
			curSHA = prefix[j].fromSHA
			if curSHA == expectedSHA {
				return true
			}
		}
	}
	return false
}
