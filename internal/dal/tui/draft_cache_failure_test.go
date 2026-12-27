package tui

import (
	"os"
	"path/filepath"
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
	cache := filepath.Join(t.TempDir(), "lost-cache")
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("LOCALAPPDATA", cache)
	t.Setenv("HOME", cache)
	ws := t.TempDir()
	assertAbsentDraftEraseQuiet(t, ws)
	m := humaneModel(t, new(humaneCaller), ws)
	m = typeKeys(t, m, "x")
	if err := os.Rename(cache, cache+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cache, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, key := range []tea.KeyPressMsg{press(tea.KeyBackspace, 0, ""), press('c', tea.ModCtrl, "")} {
		cleared, _ := drive(t, m, key)
		cleared, _ = drive(t, cleared, tea.WindowSizeMsg{Width: 512, Height: 30})
		if key.Code == 'c' {
			assertContains(t, stripANSI(cleared.View().Content), "Ctrl+C again to exit")
			cleared, _ = drive(t, cleared, hintExpiredMsg{id: cleared.hint.id})
		}
		assertContains(t, stripANSI(cleared.View().Content), "Draft removal failed")
		assertContains(t, stripANSI(cleared.View().Content), cache)
	}
}

func assertAbsentDraftEraseQuiet(t *testing.T, ws string) {
	t.Helper()
	m := humaneModel(t, new(humaneCaller), ws)
	m = typeKeys(t, m, "x")
	draftPath, ok := workspaceDraftPath("", ws)
	if !ok {
		t.Fatal("expected workspaceDraftPath")
	}
	if err := os.Remove(draftPath); err != nil {
		t.Fatal(err)
	}
	for _, key := range []tea.KeyPressMsg{press(tea.KeyBackspace, 0, ""), press('c', tea.ModCtrl, "")} {
		quiet, _ := drive(t, m, key)
		if quiet.noticeError {
			t.Fatalf("absent draft under valid cache parent reported error %q", quiet.notice)
		}
	}
}

func TestMissingDraftFollowsDirectorySymlink(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "real-drafts")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "drafts")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if !isGenuineMissingDraft(filepath.Join(link, "current.txt"), os.ErrNotExist) {
		t.Fatal("valid directory symlink was not accepted as a usable drafts parent")
	}
	regular := filepath.Join(root, "regular-drafts")
	if err := os.WriteFile(regular, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if isGenuineMissingDraft(filepath.Join(regular, "current.txt"), os.ErrNotExist) {
		t.Fatal("regular-file drafts parent was accepted as usable")
	}
}
