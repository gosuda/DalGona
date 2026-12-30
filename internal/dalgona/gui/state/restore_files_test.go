package state

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const damagedManifest = `{"version":1,`

func expectNotices(t *testing.T, v *View, want ...string) {
	t.Helper()
	if got := noticeTexts(v); !slices.Equal(got, want) {
		t.Fatalf("notices %q, want %q", got, want)
	}
}

func expectSetAsideAndSummary(t *testing.T, v *View, count int, dir, text string) {
	t.Helper()
	notices := noticeTexts(v)
	if len(notices) != 2 || !strings.Contains(notices[0], fmt.Sprintf("%d saved file", count)) || !strings.Contains(notices[0], filepath.Join(dir, setAsideDir)) || !strings.Contains(notices[1], text) {
		t.Fatalf("notices %q, want one that names %d files and one that contains %q", notices, count, text)
	}
}

func expectSummary(t *testing.T, v *View, text string) {
	t.Helper()
	if notices := noticeTexts(v); len(notices) == 0 || !strings.Contains(notices[len(notices)-1], text) {
		t.Fatalf("notices %q, want the last one to contain %q", notices, text)
	}
}

func expectSetAside(t *testing.T, v *View, count int, dir string) {
	t.Helper()
	folder := filepath.Join(dir, setAsideDir)
	notices := noticeTexts(v)
	if len(notices) != 1 || !strings.Contains(notices[0], fmt.Sprintf("%d saved file", count)) || !strings.Contains(notices[0], folder) {
		t.Fatalf("notices %q, want one that names %d files and %s", notices, count, folder)
	}
}

func setAsideFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dir, setAsideDir))
	if err != nil {
		t.Fatalf("read the set-aside folder: %v", err)
	}
	names := make([]string, len(entries))
	for i, entry := range entries {
		names[i] = entry.Name()
	}
	return names
}

func expectKept(t *testing.T, dir string, names ...string) {
	t.Helper()
	if got := setAsideFiles(t, dir); !slices.Equal(got, slices.Sorted(slices.Values(names))) {
		t.Fatalf("the set-aside folder holds %q, want %q", got, names)
	}
}

func expectFileIntact(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != want {
		t.Fatalf("%s holds %d bytes (%v), want its %d bytes intact", filepath.Base(path), len(got), err, len(want))
	}
}

func mustAge(t *testing.T, path string, age time.Duration) {
	t.Helper()
	at := time.Now().Add(-age)
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

func blobBody(key DraftKey, text string, raw []byte) string {
	return fmt.Sprintf(`{"endpoint":%q,"window":%q,"thread":%q,"text":%q,"attachments":[{"id":"img","kind":1,"name":"shot.png","blob":%q,"size":%d,"media":"image/png"}]}`, key.Endpoint, key.Window, key.Thread, text, blobName(raw), len(raw))
}

func expectWindowsOpen(t *testing.T, v *View, keys ...DraftKey) {
	t.Helper()
	var want []WindowView
	for _, key := range keys {
		want = append(want, WindowView{ID: key.Window, Threads: []ThreadKey{key.thread()}})
	}
	if !sameWindows(v.Windows(), want) {
		t.Fatalf("open windows %+v, want %+v", v.Windows(), want)
	}
}

func TestEveryDraftFileThatCannotBeReadMovesToTheSetAsideFolder(t *testing.T) {
	cases := []struct {
		name   string
		damage func(t *testing.T, path, body string)
	}{
		{"truncated", truncateDraft},
		{"not JSON", notJSON},
		{"unreadable", unreadableDraft},
		{"over 1 MiB", oversizedDraft},
		{"a folder", folderInPlaceOfDraft},
		{"a symbolic link", linkOutsideDraft},
		{"a named pipe", pipeInPlaceOfDraft},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			saveDrafts(t, dir, map[DraftKey]Draft{localDraft: {Text: "kept"}, otherWindow: {Text: "fine"}})
			path := filepath.Join(dir, draftFile(localDraft))
			body, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			c.damage(t, path, string(body))
			v, sent := restoredView(t, dir)
			expectNoSends(t, sent)
			expectDraftText(t, v, localDraft, "")
			expectDraftText(t, v, otherWindow, "fine")
			expectSetAside(t, v, 1, dir)
			expectKept(t, dir, draftFile(localDraft))
		})
	}
}

func truncateDraft(t *testing.T, path, body string) { mustWrite(t, path, body[:len(body)/2]) }

func notJSON(t *testing.T, path, _ string) { mustWrite(t, path, "not json") }

func unreadableDraft(t *testing.T, path, _ string) {
	t.Helper()
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(path); err == nil {
		t.Skip("this user reads files without permission bits")
	}
}

func oversizedDraft(t *testing.T, path, body string) {
	mustWrite(t, path, padded(body, draftFileLimit+1))
}

func folderInPlaceOfDraft(t *testing.T, path, _ string) {
	t.Helper()
	mustRemove(t, path)
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
}

func linkOutsideDraft(t *testing.T, path, _ string) {
	t.Helper()
	outside := filepath.Join(t.TempDir(), "outside.draft")
	mustWrite(t, outside, draftBody(localDraft, "FROM OUTSIDE"))
	mustRemove(t, path)
	if err := os.Symlink(outside, path); err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { expectFileIntact(t, outside, draftBody(localDraft, "FROM OUTSIDE")) })
}

func pipeInPlaceOfDraft(t *testing.T, path, _ string) {
	t.Helper()
	mustRemove(t, path)
	if err := makePipe(path); err != nil {
		t.Skip(err)
	}
}

func TestTheSetAsideFolderIsNamedAtEveryStartUntilTheUserEmptiesIt(t *testing.T) {
	dir := t.TempDir()
	saveDrafts(t, dir, map[DraftKey]Draft{localDraft: {Text: "kept"}})
	mustWrite(t, filepath.Join(dir, draftFile(boxDraft)), `{"endpoint":`)
	v, _ := restoredView(t, dir)
	expectSetAside(t, v, 1, dir)
	editDrafts(t, dir, map[DraftKey]Draft{otherWindow: {Text: "typed later"}})
	v, _ = restoredView(t, dir)
	expectSetAside(t, v, 1, dir)
	if err := os.Remove(filepath.Join(dir, setAsideDir, draftFile(boxDraft))); err != nil {
		t.Fatal(err)
	}
	v, _ = restoredView(t, dir)
	expectNotices(t, v)
}

func TestUnusableFilesMoveAsideAndBlobCleanupContinues(t *testing.T) {
	dir := t.TempDir()
	x, y := imageBytes(4096, 11), imageBytes(2048, 12)
	lost := blobName(imageBytes(10, 6))
	saveDrafts(t, dir, map[DraftKey]Draft{localDraft: twoImageDraft(x, y), otherWindow: imageDraft("other", y)})
	mustWrite(t, filepath.Join(dir, lost), "left by an interrupted save")
	mustWrite(t, filepath.Join(dir, draftFile(boxDraft)), `{"endpoint":"box","window":"w2"`)
	path := filepath.Join(dir, draftFile(localDraft))
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, path, string(body[:len(body)-8]))
	v, sent := restoredView(t, dir)
	expectSetAside(t, v, 3, dir)
	if sent != 0 || v.Draft(otherWindow).Text != "other" {
		t.Fatalf("beside two files that cannot be read the composer holds %+v after %d sends", v.Draft(otherWindow), sent)
	}
	if _, err := os.Stat(filepath.Join(dir, lost)); err != nil {
		t.Fatalf("a blob was removed before a manifest committed: %v", err)
	}
	editDrafts(t, dir, map[DraftKey]Draft{{Endpoint: "local", Window: "w3"}: {Text: "trigger"}})
	expectBlob(t, dir, y)
	expectKept(t, dir, draftFile(localDraft), draftFile(boxDraft), blobName(x))
	if got := stateBlobs(t, dir); !slices.Equal(got, []string{blobName(y)}) {
		t.Fatalf("the state directory holds blobs %q, want only the one a live draft uses", got)
	}
	v, _ = restoredView(t, dir)
	expectSetAside(t, v, 3, dir)
}

func TestABlobTwoDraftsShareIsSetAsideOnce(t *testing.T) {
	dir := t.TempDir()
	x := imageBytes(4096, 11)
	shared := imageDraft("shared", x)
	saveDrafts(t, dir, map[DraftKey]Draft{localDraft: shared, otherWindow: shared})
	mustWrite(t, filepath.Join(dir, blobName(x)), "truncated")
	v, sent := restoredView(t, dir)
	expectNoSends(t, sent)
	expectDraftText(t, v, localDraft, "shared")
	expectSetAsideAndSummary(t, v, 1, dir, "Unreadable image files were moved to")
	expectNoFailedMove(t, v)
	expectKept(t, dir, blobName(x))
	v = editDrafts(t, dir, map[DraftKey]Draft{boxDraft: {Text: "trigger"}})
	expectNoFailedMove(t, v)
}

func expectNoFailedMove(t *testing.T, v *View) {
	t.Helper()
	if slices.ContainsFunc(noticeTexts(v), func(n string) bool {
		return strings.Contains(n, "could not be moved aside") || strings.Contains(n, "Window state was saved, but")
	}) {
		t.Fatalf("notices %q, want none about a failed move or a failed cleanup", noticeTexts(v))
	}
}

func TestDraftsReturnToTheirComposersWithoutAManifest(t *testing.T) {
	cases := []struct {
		name    string
		damage  func(t *testing.T, path string)
		problem string
	}{
		{"damaged", func(t *testing.T, path string) { mustWrite(t, path, damagedManifest) }, "Could not restore the saved windows"},
		{"missing", mustRemove, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			want := map[DraftKey]Draft{localDraft: imageDraft("a long message", imageBytes(3000, 1)), otherWindow: {Text: "plain"}}
			saveDrafts(t, dir, want)
			c.damage(t, filepath.Join(dir, manifestName))
			v := editDrafts(t, dir, map[DraftKey]Draft{boxDraft: {Text: "trigger"}})
			expectWindowsOpen(t, v, localDraft, otherWindow)
			if got := draftsOf(v, localDraft, otherWindow); !sameDrafts(got, want) || !slices.Contains(v.WindowDrafts(otherWindow.Window), otherWindow) {
				t.Fatalf("the composers hold %+v, want both saved drafts where the user sees them", got)
			}
			if notices := noticeTexts(v); len(notices) != min(len(c.problem), 1) || !strings.Contains(strings.Join(notices, "\n"), c.problem) {
				t.Fatalf("notices %q, want %q", notices, c.problem)
			}
			v, _ = restoredView(t, dir)
			expectWindowsOpen(t, v, localDraft, otherWindow)
			if got := draftsOf(v, localDraft, otherWindow); !sameDrafts(got, want) {
				t.Fatalf("after the next save %d drafts returned, want both", len(got))
			}
			expectNotices(t, v)
		})
	}
}

func TestFirstStartIsSilent(t *testing.T) {
	dir := t.TempDir()
	for _, start := range []string{dir, filepath.Join(dir, "absent")} {
		if v, sent := restoredView(t, start); sent != 0 || len(noticeTexts(v)) != 0 {
			t.Fatalf("a first start in %s dispatched %d calls and showed %q", start, sent, noticeTexts(v))
		}
	}
}

func TestAWindowTheManifestLostOpensOnItsNewestDraft(t *testing.T) {
	dir := t.TempDir()
	older, newest := DraftKey{Endpoint: "local", Window: "w1", Thread: "a"}, DraftKey{Endpoint: "local", Window: "w1", Thread: "b"}
	raw := imageBytes(3000, 1)
	if draftFile(newest) < draftFile(older) {
		older, newest = newest, older
	}
	saveDrafts(t, dir, map[DraftKey]Draft{older: {Text: "older"}, newest: imageDraft("newest", raw)})
	mustRemove(t, filepath.Join(dir, blobName(raw)))
	mustRemove(t, filepath.Join(dir, manifestName))
	mustAge(t, filepath.Join(dir, draftFile(older)), time.Hour)
	v, sent := restoredView(t, dir)
	expectWindowsOpen(t, v, newest)
	if got := v.Draft(newest); sent != 0 || got.Text != "newest" || len(got.Attachments) != 1 || !got.Attachments[0].Missing() {
		t.Fatalf("the rescued window's composer holds %+v after %d sends, want the newest draft with its image missing", got, sent)
	}
	if notices := noticeTexts(v); len(notices) != 1 || !strings.Contains(notices[0], "shot.png is missing") {
		t.Fatalf("notices %q, want one that names the missing image", notices)
	}
}
