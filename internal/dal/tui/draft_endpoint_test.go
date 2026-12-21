package tui

import (
	"path/filepath"
	"testing"
)

func draftModel(t *testing.T, remote, cwd string) model {
	t.Helper()
	m := humaneModel(t, new(humaneCaller), cwd)
	if remote != "" {
		m.conn.link.Endpoint, m.conn.remote = remote, remote
	}
	m.input.draftRestored = ""
	return m
}

func restoredDraft(t *testing.T, remote, cwd string) string {
	t.Helper()
	m := draftModel(t, remote, cwd)
	m.restoreWorkspaceDraft()
	return m.input.composer.Expanded()
}

func TestWorkspaceDraftsStayOnTheirEndpoint(t *testing.T) {
	cases := []struct {
		name         string
		saved, other string
	}{
		{"remote draft hidden locally", "box", ""},
		{"local draft hidden remotely", "", "box"},
		{"remote drafts split by endpoint", "box", "lab"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cache := filepath.Join(t.TempDir(), "cache")
			t.Setenv("XDG_CACHE_HOME", cache)
			t.Setenv("LOCALAPPDATA", cache)
			t.Setenv("HOME", cache)
			ws := t.TempDir()
			m := draftModel(t, tc.saved, ws)
			m = typeKeys(t, m, "kept")
			if m.noticeError {
				t.Fatalf("save failed: %q", m.notice)
			}
			if got := restoredDraft(t, tc.other, ws); got != "" {
				t.Fatalf("draft from %q restored on %q: %q", tc.saved, tc.other, got)
			}
			if got := restoredDraft(t, tc.saved, ws); got != "kept" {
				t.Fatalf("origin restored %q, want %q", got, "kept")
			}
		})
	}
}

func TestRemoteDraftSurvivesPathMissingLocally(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "cache")
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("LOCALAPPDATA", cache)
	t.Setenv("HOME", cache)
	cwd := filepath.Join(t.TempDir(), "only-on-box")
	m := draftModel(t, "box", cwd)
	typeKeys(t, m, "kept")
	if got := restoredDraft(t, "box", cwd); got != "kept" {
		t.Fatalf("remote draft restored %q, want %q", got, "kept")
	}
}
