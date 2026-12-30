package agent

import (
	"os"
	"path"
	"path/filepath"
	"strings"
)

var defaultProvenanceExcludes = []string{
	".git",
	".git/**",
	".dal/auth*",
	".dalgona/auth*",
	".dal/provenance-ignore",
	".dalgona/provenance-ignore",
}

func ResolveWorkspaceIdentity(cwd string) (string, string, string) {
	canonical := canonicalWorkspacePath(cwd)
	wsID := "ws-" + provenanceHash("ws", filepath.ToSlash(canonical))[:24]
	repoRoot := findGitRepoRoot(canonical)
	var repoID string
	if repoRoot != "" {
		repoID = "repo-" + provenanceHash("repo", filepath.ToSlash(repoRoot))[:24]
	}
	return wsID, repoID, canonical
}

func canonicalWorkspacePath(cwd string) string {
	trimmed := strings.TrimSpace(cwd)
	if trimmed == "" {
		return ""
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		abs = filepath.Clean(trimmed)
	}
	if resolved, rerr := filepath.EvalSymlinks(abs); rerr == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(abs)
}

func findGitRepoRoot(start string) string {
	if start == "" {
		return ""
	}
	cur := canonicalWorkspacePath(start)
	for cur != "" {
		if _, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return ""
}

func cleanRelSlashPath(cwd, raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if cwd != "" && filepath.IsAbs(trimmed) {
		if rel, err := filepath.Rel(cwd, trimmed); err == nil {
			trimmed = rel
		}
	}
	slashed := strings.ReplaceAll(trimmed, "\\", "/")
	cleaned := path.Clean(slashed)
	cleaned = strings.TrimPrefix(cleaned, "./")
	if cleaned == "." || cleaned == "" {
		return ""
	}
	return cleaned
}

func (h *Host) IsProvenanceExcluded(cwd, target string) bool {
	rel := cleanRelSlashPath(cwd, target)
	if rel == "" {
		return false
	}
	if matchesAnyExcludePattern(rel, defaultProvenanceExcludes) {
		return true
	}
	if h != nil && matchesAnyExcludePattern(rel, h.cfg.ProvenanceExcludes) {
		return true
	}
	if cwd == "" {
		return false
	}
	return matchesAnyExcludePattern(rel, loadWorkspaceIgnorePatterns(cwd))
}

func loadWorkspaceIgnorePatterns(cwd string) []string {
	var patterns []string
	for _, relFile := range []string{".dalgona/provenance-ignore", ".dal/provenance-ignore"} {
		data, err := os.ReadFile(filepath.Join(cwd, filepath.FromSlash(relFile)))
		if err != nil {
			continue
		}
		for line := range strings.SplitSeq(string(data), "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			patterns = append(patterns, trimmed)
		}
	}
	return patterns
}

func matchesAnyExcludePattern(relPath string, patterns []string) bool {
	for _, rawPat := range patterns {
		if matchSingleExcludePattern(relPath, rawPat) {
			return true
		}
	}
	return false
}

func matchSingleExcludePattern(relPath, rawPat string) bool {
	pat := normalizeExcludePattern(rawPat)
	if pat == "" {
		return false
	}
	if prefix, isTree := cutExcludeTreePrefix(pat); isTree {
		return relPath == prefix || strings.HasPrefix(relPath, prefix+"/")
	}
	if matchPathGlob(pat, relPath) {
		return true
	}
	if !strings.Contains(pat, "/") && matchPathGlob(pat, path.Base(relPath)) {
		return true
	}
	return strings.HasPrefix(relPath, pat+"/")
}

func normalizeExcludePattern(rawPat string) string {
	pat := strings.TrimSpace(strings.ReplaceAll(rawPat, "\\", "/"))
	pat = strings.TrimPrefix(pat, "./")
	return strings.TrimPrefix(pat, "/")
}

func cutExcludeTreePrefix(pat string) (string, bool) {
	if prefix, ok := strings.CutSuffix(pat, "/**"); ok {
		return prefix, true
	}
	if prefix, ok := strings.CutSuffix(pat, "/"); ok {
		return prefix, true
	}
	return "", false
}

func matchPathGlob(pat, target string) bool {
	ok, err := path.Match(pat, target)
	return err == nil && ok
}
