package tui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestDraftEditsReportUnwritableCacheWithoutLosingInput(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "blocked-cache")
	if err := os.WriteFile(cache, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("LOCALAPPDATA", cache)
	t.Setenv("HOME", cache)
	m := humaneModel(t, new(humaneCaller), t.TempDir())
	m = typeKeys(t, m, "r")
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 512, Height: 30})
	assertContains(t, stripANSI(m.View().Content), cache)
	m = typeKeys(t, m, "etained")
	assertContains(t, stripANSI(m.View().Content), "retained")
}

func TestDraftSaveNoticeTracksFailureChanges(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "cache")
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("LOCALAPPDATA", cache)
	t.Setenv("HOME", cache)
	ws := t.TempDir()
	m := humaneModel(t, new(humaneCaller), ws)
	path, ok := workspaceDraftPath("", ws)
	if !ok {
		t.Fatal("no draft path")
	}
	if err := os.WriteFile(cache, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	m = typeKeys(t, m, "a")
	assertContains(t, m.notice, "Draft save failed")
	m = typeKeys(t, m, "b")
	if m.noticeError {
		t.Fatalf("repeated keystroke reported %q", m.notice)
	}
	checkRepeatedEditorSave(t, m)
	if err := os.Remove(cache); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	m = typeKeys(t, m, "c")
	assertContains(t, m.notice, "Draft save failed")
	m = typeKeys(t, m, "d")
	if m.noticeError {
		t.Fatalf("repeated rename replaced notice: %q", m.notice)
	}
	checkDraftSaveRecovery(t, m, path)
}

func checkRepeatedEditorSave(t *testing.T, m model) {
	t.Helper()
	edited := filepath.Join(t.TempDir(), "edited")
	if err := os.WriteFile(edited, []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	m, _ = drive(t, m, externalEditorMsg{path: edited})
	if m.notice != "Draft updated from editor" || m.noticeError {
		t.Fatalf("repeated save replaced notice: %q", m.notice)
	}
}

func checkDraftSaveRecovery(t *testing.T, m model, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	m = typeKeys(t, m, "e")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	m = typeKeys(t, m, "f")
	assertContains(t, m.notice, "Draft save failed")
}

func TestEditorImportKeepsDraftSaveFailureVisible(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "blocked-cache")
	if err := os.WriteFile(cache, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("LOCALAPPDATA", cache)
	t.Setenv("HOME", cache)
	path := filepath.Join(t.TempDir(), "edited")
	if err := os.WriteFile(path, []byte("edited prompt"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := humaneModel(t, new(humaneCaller), t.TempDir())
	m.input.composer.SetValue("edited prompt")
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 512, Height: 30})
	m, _ = drive(t, m, externalEditorMsg{path: path})
	view := stripANSI(m.View().Content)
	assertContains(t, view, "edited prompt")
	assertContains(t, view, cache)
}

func TestDraftEraseReportsCacheLostAfterSave(t *testing.T) {
	if err := removeAsWindowsPathNotFound(""); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("injected Windows error is not reported as missing: %v", err)
	}
	states := []struct {
		name    string
		arrange func(t *testing.T, cache, path string)
		blocked bool
	}{
		{"MissingLeaf", loseDraftLeaf, false},
		{"AbsentTree", loseDraftTree, false},
		{"BlockedParent", replaceCacheWithFile, true},
	}
	removers := []struct {
		name   string
		remove func(string) error
	}{
		{"HostError", os.Remove},
		{"WindowsError", removeAsWindowsPathNotFound},
	}
	for _, key := range []struct {
		name string
		key  tea.KeyPressMsg
	}{
		{"Backspace", press(tea.KeyBackspace, 0, "")},
		{"CtrlC", press('c', tea.ModCtrl, "")},
	} {
		for _, state := range states {
			for _, remover := range removers {
				t.Run(key.name+"/"+state.name+"/"+remover.name, func(t *testing.T) {
					checkDraftErase(t, key.key, state.arrange, state.blocked, remover.remove)
				})
			}
		}
	}
}

func checkDraftErase(t *testing.T, key tea.KeyPressMsg, arrange func(t *testing.T, cache, path string), blocked bool, remove func(string) error) {
	t.Helper()
	m, cache, path := savedDraftForErase(t)
	arrange(t, cache, path)
	m.input.draftRemover = remove
	cleared := eraseDraftAndExpireHint(t, m, key)
	if blocked {
		assertBlockedParentReportsRemoval(t, cache, cleared)
		return
	}
	assertAbsentDraftStaysQuiet(t, cache, cleared)
}

type windowsPathNotFound struct{}

func (windowsPathNotFound) Error() string { return "The system cannot find the path specified." }

func (windowsPathNotFound) Is(target error) bool { return target == os.ErrNotExist }

func removeAsWindowsPathNotFound(path string) error {
	return &os.PathError{Op: "remove", Path: path, Err: windowsPathNotFound{}}
}

func loseDraftLeaf(t *testing.T, _, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

func loseDraftTree(t *testing.T, cache, _ string) {
	t.Helper()
	if err := os.RemoveAll(cache); err != nil {
		t.Fatal(err)
	}
}

func replaceCacheWithFile(t *testing.T, cache, _ string) {
	t.Helper()
	if err := os.Rename(cache, cache+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cache, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertAbsentDraftStaysQuiet(t *testing.T, cache string, cleared model) {
	t.Helper()
	view := stripANSI(cleared.View().Content)
	if cleared.noticeError || strings.Contains(view, cache) {
		t.Fatalf("missing draft reported an error: %q\n%s", cleared.notice, view)
	}
}

func assertBlockedParentReportsRemoval(t *testing.T, cache string, cleared model) {
	t.Helper()
	view := stripANSI(cleared.View().Content)
	if !cleared.noticeError {
		t.Fatalf("blocked cache did not report a draft removal error: %q\n%s", cleared.notice, view)
	}
	assertContains(t, view, "Draft removal failed")
	assertContains(t, view, cache)
	assertContains(t, view, "Check cache permissions")
}

func savedDraftForErase(t *testing.T) (model, string, string) {
	t.Helper()
	cache := filepath.Join(t.TempDir(), "lost-cache")
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("LOCALAPPDATA", cache)
	t.Setenv("HOME", cache)
	ws := t.TempDir()
	m := humaneModel(t, new(humaneCaller), ws)
	m = typeKeys(t, m, "x")
	path, ok := workspaceDraftPath(m.conn.remote, ws)
	if !ok {
		t.Fatal("no draft path")
	}
	if rel, err := filepath.Rel(cache, path); err != nil || !filepath.IsLocal(rel) {
		t.Fatalf("draft %q outside test cache %q", path, cache)
	}
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("expected saved draft at %q: %v", path, err)
	}
	return m, cache, path
}

func eraseDraftAndExpireHint(t *testing.T, m model, key tea.KeyPressMsg) model {
	t.Helper()
	cleared, _ := drive(t, m, key)
	cleared, _ = drive(t, cleared, tea.WindowSizeMsg{Width: 512, Height: 30})
	const hint = "Ctrl+C again to exit"
	if key.Code == 'c' {
		assertContains(t, stripANSI(cleared.View().Content), hint)
		cleared, _ = drive(t, cleared, hintExpiredMsg{id: cleared.hint.id})
	}
	view := stripANSI(cleared.View().Content)
	if strings.Contains(view, hint) || cleared.input.composer.Value() != "" {
		t.Fatalf("draft or exit hint still visible after clearing:\n%s", view)
	}
	return cleared
}
