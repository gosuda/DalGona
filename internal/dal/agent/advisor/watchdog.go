package advisor

import (
	"html"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/agent/prompt"
)

const (
	watchdogFile  = "WATCHDOG.md"
	watchdogLimit = 32 * 1024
)

type watchdogCandidate struct {
	root string
	path string
}

func Watchdog(home, cwd string) string {
	var out strings.Builder
	for _, candidate := range watchdogPaths(home, cwd) {
		data, ok := readWatchdog(candidate.root, candidate.path)
		if !ok {
			continue
		}
		if out.Len() > 0 {
			out.WriteString("\n\n")
		}
		out.WriteString(`<watchdog path="`)
		out.WriteString(html.EscapeString(candidate.path))
		out.WriteString(`">`)
		out.Write(data)
		out.WriteString("</watchdog>")
	}
	return out.String()
}

func resolveWatchdog(root, path string) (string, bool) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", false
	}
	resolvedRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return "", false
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", false
	}
	return prompt.RegularWorkspaceFile(resolvedRoot, absPath)
}

func readWatchdog(root, path string) ([]byte, bool) {
	resolved, ok := resolveWatchdog(root, path)
	if !ok {
		return nil, false
	}
	file, err := os.Open(resolved)
	if err != nil {
		return nil, false
	}
	data, readErr := io.ReadAll(io.LimitReader(file, watchdogLimit+1))
	if closeErr := file.Close(); readErr != nil || closeErr != nil {
		return nil, false
	}
	if len(data) > watchdogLimit {
		data = trimPartialRune(data[:watchdogLimit])
	}
	return data, true
}

func trimPartialRune(data []byte) []byte {
	for i := len(data) - 1; i >= 0 && i >= len(data)-utf8.UTFMax; i-- {
		if utf8.RuneStart(data[i]) {
			if utf8.FullRune(data[i:]) {
				return data
			}
			return data[:i]
		}
	}
	return data
}

func watchdogPaths(home, cwd string) []watchdogCandidate {
	home = filepath.Clean(home)
	candidates := []watchdogCandidate{{root: home, path: filepath.Join(home, watchdogFile)}}
	if cwd == "" {
		return candidates
	}
	dirs := projectDirectories(filepath.Clean(cwd))
	for _, dir := range dirs {
		for _, path := range [...]string{filepath.Join(dir, watchdogFile), filepath.Join(dir, ".dalgona", watchdogFile)} {
			if !slices.ContainsFunc(candidates, func(c watchdogCandidate) bool { return c.path == path }) {
				candidates = append(candidates, watchdogCandidate{root: dirs[0], path: path})
			}
		}
	}
	return candidates
}

func projectDirectories(cwd string) []string {
	dirs := []string{cwd}
	for current := cwd; ; {
		if isRepositoryRoot(current) {
			slices.Reverse(dirs)
			return dirs
		}
		parent := filepath.Dir(current)
		if parent == current {
			return []string{cwd}
		}
		current = parent
		dirs = append(dirs, current)
	}
}

func isRepositoryRoot(dir string) bool {
	git := filepath.Join(dir, ".git")
	fi, err := os.Stat(git)
	if err != nil {
		return false
	}
	if fi.IsDir() {
		if _, headErr := os.Lstat(filepath.Join(git, "HEAD")); headErr == nil {
			return true
		}
		return false
	}
	if !fi.Mode().IsRegular() {
		return false
	}
	data, err := os.ReadFile(git)
	if err != nil {
		return false
	}
	line, _, _ := strings.Cut(string(data), "\n")
	rest, ok := strings.CutPrefix(line, "gitdir:")
	if !ok {
		return false
	}
	return strings.TrimSpace(rest) != ""
}
