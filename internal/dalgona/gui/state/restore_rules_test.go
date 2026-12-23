package state

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/internal/dalgona/client"
)

func expectNoSends(t *testing.T, sent int) {
	t.Helper()
	if sent != 0 {
		t.Fatalf("restoring dispatched %d calls or connections", sent)
	}
}

func expectDraftText(t *testing.T, v *View, key DraftKey, text string) {
	t.Helper()
	if got := v.Draft(key); got.Text != text {
		t.Fatalf("the composer of %v holds %+v, want %q", key, got, text)
	}
}

func TestAWindowThatHoldsOnlyANewDraftIsSavedAndReopened(t *testing.T) {
	dir := t.TempDir()
	key := DraftKey{Window: "w9"}
	saveDrafts(t, dir, map[DraftKey]Draft{key: {Text: "typed without a thread"}})
	v, sent := restoredView(t, dir)
	expectNoSends(t, sent)
	expectDraftText(t, v, key, "typed without a thread")
	if ws := v.Windows(); len(ws) != 1 || ws[0].ID != "w9" || len(ws[0].Threads) != 0 {
		t.Fatalf("windows %+v, want only w9 without a thread", ws)
	}
	v = editDrafts(t, dir, map[DraftKey]Draft{key: {Text: "typed more"}})
	expectDraftText(t, v, key, "typed more")
}

func TestNoticesAboutDraftsAreOneSummary(t *testing.T) {
	dir := t.TempDir()
	keys := sevenDraftsWithMissingImages(t, dir)
	for start := 1; start <= 2; start++ {
		v, sent := restoredView(t, dir)
		expectOneSummary(t, start, v, sent, keys)
	}
}

func sevenDraftsWithMissingImages(t *testing.T, dir string) []DraftKey {
	t.Helper()
	keys := numberedKeys(7)
	drafts := map[DraftKey]Draft{}
	for i, key := range keys {
		drafts[key] = imageDraft("kept", imageBytes(64, byte(i+1)))
	}
	saveDrafts(t, dir, drafts)
	for i := range keys {
		mustRemove(t, filepath.Join(dir, blobName(imageBytes(64, byte(i+1)))))
	}
	for i := 7; i < 14; i++ {
		key := DraftKey{Endpoint: "e", Window: "w2", Thread: fmt.Sprintf("k%02d", i)}
		mustWrite(t, filepath.Join(dir, draftFile(key)), `{"endpoint":`)
	}
	return keys
}

func expectOneSummary(t *testing.T, start int, v *View, sent int, keys []DraftKey) {
	t.Helper()
	notices := noticeTexts(v)
	switch {
	case sent != 0, len(notices) != 2:
		t.Fatalf("start %d dispatched %d calls and showed %d notices %q, want none and two", start, sent, len(notices), notices)
	case !strings.Contains(notices[0], "7 saved files"):
		t.Fatalf("start %d shows %q as the first notice, want one that counts seven set-aside files", start, notices[0])
	}
	for i, key := range keys {
		got := v.Draft(key)
		if got.Text != "kept" || !got.Attachments[0].Missing() || !strings.Contains(notices[1], fmt.Sprintf("thread k%02d on e", i)) {
			t.Fatalf("start %d: draft %v reads %+v and the summary %q does not name it", start, key, got, notices[1])
		}
	}
}

type linkedOutside struct {
	dir, outside string
	kept         []string
}

func TestLinksFoldersPipesAndOversizedFilesAreNotOpened(t *testing.T) {
	raw := imageBytes(3000, 1)
	links := linkedOutside{dir: t.TempDir(), outside: t.TempDir()}
	saveDrafts(t, links.dir, map[DraftKey]Draft{boxDraft: {Text: "box draft"}, otherWindow: imageDraft("with an image", raw)})
	linkOutside(t, &links, raw)
	v, sent := restoredView(t, links.dir)
	expectNothingFromOutsideOpened(t, v, sent, links)
	editDrafts(t, links.dir, map[DraftKey]Draft{boxDraft: {Text: "trigger"}})
	v, _ = restoredView(t, links.dir)
	expectSetAsideAndSummary(t, v, 3, links.dir, "shot.png is missing")
	expectKept(t, links.dir, links.kept...)
}

func linkOutside(t *testing.T, links *linkedOutside, raw []byte) {
	t.Helper()
	draft := draftBody(localDraft, "FROM OUTSIDE")
	mustWrite(t, filepath.Join(links.outside, "draft"), draft)
	mustWrite(t, filepath.Join(links.outside, "manifest"), `{"version":1,"windows":[{"id":"w7","threads":[{"endpoint":"local","thread":"t7"}]}],"drafts":[]}`)
	mustWrite(t, filepath.Join(links.outside, "blob"), string(raw))
	pipe := draftFile(DraftKey{Window: "w5"})
	if err := makePipe(filepath.Join(links.dir, pipe)); err != nil {
		t.Skip(err)
	}
	for name, file := range map[string]string{manifestName: "manifest", draftFile(localDraft): "draft", blobName(raw): "blob"} {
		if err := os.Remove(filepath.Join(links.dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(links.outside, file), filepath.Join(links.dir, name)); err != nil {
			t.Skip(err)
		}
	}
	links.kept = []string{draftFile(localDraft), pipe, blobName(raw)}
}

func expectNothingFromOutsideOpened(t *testing.T, v *View, sent int, links linkedOutside) {
	t.Helper()
	got := v.Draft(otherWindow)
	switch {
	case sent != 0, v.Draft(localDraft).Text != "":
		t.Fatalf("a link to a file outside the state folder loaded %q after %d sends", v.Draft(localDraft).Text, sent)
	case slices.ContainsFunc(v.Windows(), func(w WindowView) bool { return w.ID == "w7" }):
		t.Fatalf("a link to a manifest outside the state folder opened %+v", v.Windows())
	case got.Text != "with an image" || len(got.Attachments) != 1 || !got.Attachments[0].Missing():
		t.Fatalf("a link to an image outside the state folder restored %+v", got)
	case len(noticeTexts(v)) != 3:
		t.Fatalf("notices %q, want one about the windows, one about the set-aside files and one about the missing image", noticeTexts(v))
	}
	expectFileIntact(t, filepath.Join(links.outside, "draft"), draftBody(localDraft, "FROM OUTSIDE"))
	expectKept(t, links.dir, links.kept...)
}

func TestAScanStopsAfterItsEntryLimitAndLeavesTheRestUntouched(t *testing.T) {
	dir := t.TempDir()
	late, ok := lateDraftKey()
	if !ok {
		t.Fatal("no draft key whose file name sorts after the filler entries")
	}
	mustWrite(t, filepath.Join(dir, draftFile(late)), draftBody(late, "beyond the limit"))
	for i := range scanEntryLimit {
		mustWrite(t, filepath.Join(dir, fmt.Sprintf("0zzz%04d", i)), "filler")
	}
	v, sent := restoredView(t, dir)
	expectNoSends(t, sent)
	expectDraftText(t, v, late, "")
	expectLimitNotice(t, v)
	editDrafts(t, dir, map[DraftKey]Draft{boxDraft: {Text: "trigger"}})
	expectFileIntact(t, filepath.Join(dir, draftFile(late)), draftBody(late, "beyond the limit"))
	expectFillersIntact(t, dir)
	v = editDrafts(t, dir, map[DraftKey]Draft{late: {Text: "typed over it"}})
	expectDraftText(t, v, late, "typed over it")
	expectFileIntact(t, filepath.Join(dir, setAsideDir, draftFile(late)), draftBody(late, "beyond the limit"))
	expectFillersIntact(t, dir)
}

func expectFillersIntact(t *testing.T, dir string) {
	t.Helper()
	if fillers, err := filepath.Glob(filepath.Join(dir, "0zzz*")); err != nil || len(fillers) != scanEntryLimit {
		t.Fatalf("%d entries beyond the limit remain (%v), want %d untouched", len(fillers), err, scanEntryLimit)
	}
}

func TestAScanStopsAfterItsSizeLimitAndLeavesTheRestUntouched(t *testing.T) {
	dir := t.TempDir()
	key := DraftKey{Endpoint: "local", Window: "w1", Thread: "a"}
	first, second := imageBytes(1, 1), imageBytes(2, 2)
	body := fmt.Sprintf(`{"endpoint":"local","window":"w1","thread":"a","text":"kept","attachments":[{"id":"a","kind":1,"name":"first.png","blob":%q,"size":1,"media":"image/png"},{"id":"b","kind":1,"name":"second.png","blob":%q,"size":1,"media":"image/png"}]}`, blobName(first), blobName(second))
	mustWrite(t, filepath.Join(dir, draftFile(key)), body)
	writeSparseBlobs(t, dir, first, second)
	v, sent := saveOverSizeLimit(t, dir, first, second)
	if got := v.Draft(key); sent != 0 || got.Text != "kept" || len(got.Attachments) != 2 || !got.Attachments[1].Missing() {
		t.Fatalf("beside %d MiB of images the composer holds %+v after %d sends, want the text and the second image missing", (scanSizeLimit+1)>>20, got, sent)
	}
	expectLimitNotice(t, v)
}

func saveOverSizeLimit(t *testing.T, dir string, first, second []byte) (*View, int) {
	t.Helper()
	var v *View
	sent := 0
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			v = settled(p)
			sent = sentCalls(p)
			putDrafts(p, map[DraftKey]Draft{boxDraft: {Text: "trigger"}}, 1)
			settled(p)
		})
	})
	expectKept(t, dir, blobName(first))
	expectBlobPresent(t, dir, second)
	return v, sent
}

func writeSparseBlobs(t *testing.T, dir string, images ...[]byte) {
	t.Helper()
	for _, image := range images {
		mustWrite(t, filepath.Join(dir, blobName(image)), "")
		if err := os.Truncate(filepath.Join(dir, blobName(image)), (scanSizeLimit+1)/2); err != nil {
			t.Fatal(err)
		}
	}
}

func expectBlobPresent(t *testing.T, dir string, image []byte) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(dir, blobName(image))); err != nil {
		t.Fatalf("a blob beyond the size limit was moved or deleted: %v", err)
	}
}

func lateDraftKey() (DraftKey, bool) {
	for i := range 1000 {
		key := DraftKey{Endpoint: "local", Window: "w1", Thread: fmt.Sprintf("late-%d", i)}
		if strings.HasPrefix(draftFile(key), "f") {
			return key, true
		}
	}
	return DraftKey{}, false
}

func expectLimitNotice(t *testing.T, v *View) {
	t.Helper()
	if !slices.ContainsFunc(noticeTexts(v), func(n string) bool { return strings.Contains(n, "left the rest untouched") }) {
		t.Fatalf("notices %q, want one that says the limit was reached", noticeTexts(v))
	}
}

func TestAProcessWithoutTheStateFolderLockNeitherRestoresCleansNorOverwrites(t *testing.T) {
	dir := t.TempDir()
	want := map[DraftKey]Draft{localDraft: imageDraft("owned by the first process", imageBytes(3000, 1)), otherWindow: {Text: "also owned"}}
	saveDrafts(t, dir, want)
	mustWrite(t, filepath.Join(dir, blobName(imageBytes(10, 6))), "left by an interrupted save")
	before := slices.Sorted(slices.Values(stateFiles(t, dir)))
	release, owned, err := client.TryLockHome(dir)
	if err != nil || !owned {
		t.Fatalf("the first process: owned %v, err %v", owned, err)
	}
	var v *View
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			putDrafts(p, map[DraftKey]Draft{boxDraft: {Text: "typed in the second process"}}, 1)
			v = settled(p)
		})
	})
	if err = release(); err != nil {
		t.Fatal(err)
	}
	expectSecondProcessChangedNothing(t, v, dir, before)
	expectFirstProcessDraftsIntact(t, dir, want)
}

func expectSecondProcessChangedNothing(t *testing.T, v *View, dir string, before []string) {
	t.Helper()
	notices := noticeTexts(v)
	switch {
	case len(draftsOf(v, localDraft, otherWindow)) != 0:
		t.Fatalf("the second process restored %+v", draftsOf(v, localDraft, otherWindow))
	case !v.Unsaved(boxDraft) || v.Draft(boxDraft).Text != "typed in the second process":
		t.Fatalf("the draft typed in the second process reads %+v unsaved %v, want it kept and unsaved", v.Draft(boxDraft), v.Unsaved(boxDraft))
	case len(notices) != 1 || !strings.Contains(notices[0], "Another dalgona window owns the saved drafts"):
		t.Fatalf("notices %q, want one that says another window owns the saved drafts", notices)
	}
	if after := slices.Sorted(slices.Values(stateFiles(t, dir))); !slices.Equal(after, before) {
		t.Fatalf("the second process changed the state directory from %q to %q", before, after)
	}
}

func expectFirstProcessDraftsIntact(t *testing.T, dir string, want map[DraftKey]Draft) {
	t.Helper()
	v, sent := restoredView(t, dir)
	if got := draftsOf(v, localDraft, otherWindow); sent != 0 || !sameDrafts(got, want) {
		t.Fatalf("after the second process closed the first one's drafts read %+v after %d sends", got, sent)
	}
}

func TestAStateFolderThatCannotBeUsedIsLeftAloneAndNamed(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	mustWrite(t, dir, "a file in the place of the folder")
	v := editDrafts(t, dir, map[DraftKey]Draft{localDraft: {Text: "typed beside a broken state folder"}})
	if got, err := os.ReadFile(dir); err != nil || string(got) != "a file in the place of the folder" {
		t.Fatalf("the entry in the place of the folder reads %q (%v)", got, err)
	}
	expectUnsavedWithNotice(t, v, "cannot lock its state folder")
}

func TestAStateFolderThatCannotBeReadIsNotWrittenTo(t *testing.T) {
	dir := t.TempDir()
	saveDrafts(t, dir, map[DraftKey]Draft{localDraft: {Text: "kept"}})
	before, err := os.ReadFile(filepath.Join(dir, draftFile(localDraft)))
	if err != nil {
		t.Fatal(err)
	}
	if err = setMode(dir, 0o300); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = setMode(dir, 0o700) })
	if _, err = os.ReadDir(dir); err == nil {
		t.Skip("this user lists a folder without read permission")
	}
	v := editDrafts(t, dir, map[DraftKey]Draft{localDraft: {Text: "typed"}})
	if err = setMode(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if after, err := os.ReadFile(filepath.Join(dir, draftFile(localDraft))); err != nil || !bytes.Equal(after, before) {
		t.Fatalf("the saved draft reads %q (%v), want its %d bytes", after, err, len(before))
	}
	expectUnsavedWithNotice(t, v, "cannot read the saved drafts")
}

func expectUnsavedWithNotice(t *testing.T, v *View, notice string) {
	t.Helper()
	notices := noticeTexts(v)
	if !v.Unsaved(localDraft) || len(notices) != 1 || !strings.Contains(notices[0], notice) || !strings.Contains(notices[0], "kept only until") {
		t.Fatalf("the draft reads unsaved %v with notices %q, want it unsaved and one notice with %q", v.Unsaved(localDraft), notices, notice)
	}
}

func TestAnOlderDraftOfAKeyNeverReturnsAfterTheNewerOneIsGone(t *testing.T) {
	dir := t.TempDir()
	raw := imageBytes(3000, 1)
	mustWrite(t, filepath.Join(dir, blobName(raw)), string(raw))
	body := blobBody(localDraft, "older", raw)
	sum := sha256.Sum256([]byte(string(localDraft.Endpoint) + "\x00" + string(localDraft.Window) + "\x00" + localDraft.Thread + "\x00" + body))
	older := hex.EncodeToString(sum[:draftNameBytes]) + draftSuffix
	mustWrite(t, filepath.Join(dir, older), body)
	mustWrite(t, filepath.Join(dir, draftFile(localDraft)), draftBody(localDraft, "newer"))
	mustAge(t, filepath.Join(dir, older), 2*time.Hour)
	v, sent := restoredView(t, dir)
	expectNoSends(t, sent)
	expectDraftText(t, v, localDraft, "newer")
	expectSetAside(t, v, 2, dir)
	submitIntent(t, dir, PutDraft{Key: localDraft, Draft: Draft{Revision: 1}})
	expectDraftFilesGone(t, dir, localDraft)
	v, sent = restoredView(t, dir)
	expectNoSends(t, sent)
	expectDraftText(t, v, localDraft, "")
	expectSetAside(t, v, 2, dir)
	expectKept(t, dir, older, blobName(raw))
}

func TestARestartInsideASaveKeepsEveryTextThatWasWritten(t *testing.T) {
	raw := imageBytes(3000, 1)
	newer := imageDraft("newer", raw)
	steps := []struct {
		name string
		text string
		run  func(t *testing.T, dir string, data []byte)
	}{
		{"the retired draft removed", "older", func(t *testing.T, dir string, _ []byte) {
			mustRemove(t, filepath.Join(dir, draftFile(boxDraft)))
		}},
		{"the blob's temporary file", "older", func(t *testing.T, dir string, _ []byte) {
			mustWrite(t, filepath.Join(dir, "."+blobName(raw)+"-1"), string(raw))
		}},
		{"the blob", "older", func(t *testing.T, dir string, _ []byte) {
			mustWrite(t, filepath.Join(dir, blobName(raw)), string(raw))
		}},
		{"the draft's temporary file", "newer", func(t *testing.T, dir string, data []byte) {
			mustWrite(t, filepath.Join(dir, "."+draftFile(localDraft)+"-1"), string(data))
		}},
		{"the draft file", "newer", func(t *testing.T, dir string, data []byte) {
			mustWrite(t, filepath.Join(dir, draftFile(localDraft)), string(data))
		}},
	}
	for stop, last := range steps {
		t.Run("after "+last.name, func(t *testing.T) {
			dir := t.TempDir()
			saveDrafts(t, dir, map[DraftKey]Draft{localDraft: {Text: "older"}, boxDraft: {Text: "retired meanwhile"}})
			mustAge(t, filepath.Join(dir, manifestName), time.Hour)
			mustAge(t, filepath.Join(dir, draftFile(localDraft)), time.Hour)
			_, store := loadRestore(dir)
			plan, err := newSavePlan(dir, restoreImage{drafts: map[DraftKey]Draft{localDraft: newer}}, store)
			if err != nil {
				t.Fatal(err)
			}
			for _, step := range steps[:stop+1] {
				step.run(t, dir, plan.writes[0].data)
			}
			v, sent := restoredView(t, dir)
			expectTextsAfterCrash(t, v, sent, last.text)
		})
	}
}

func expectTextsAfterCrash(t *testing.T, v *View, sent int, text string) {
	t.Helper()
	got := v.Draft(localDraft)
	switch {
	case sent != 0, got.Text != text:
		t.Fatalf("the composer holds %+v after %d sends, want %q", got, sent, text)
	case text == "newer" && (len(got.Attachments) != 1 || got.Attachments[0].Missing()):
		t.Fatalf("the composer holds %+v, want the image the save had written", got)
	case v.Draft(boxDraft).Text != "":
		t.Fatalf("a retired draft returned as %+v", v.Draft(boxDraft))
	}
}

func TestAnUnlistedDraftNewerThanItsManifestStaysVisible(t *testing.T) {
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, manifestName), `{"version":1,"windows":[],"drafts":[]}`)
	mustAge(t, filepath.Join(dir, manifestName), time.Hour)
	mustWrite(t, filepath.Join(dir, draftFile(localDraft)), draftBody(localDraft, "written after its manifest"))
	v, sent := restoredView(t, dir)
	expectNoSends(t, sent)
	expectDraftText(t, v, localDraft, "written after its manifest")
	if notices := noticeTexts(v); len(notices) != 0 {
		t.Fatalf("notices %q, want none for a draft written after its manifest", notices)
	}
}

func setMode(path string, mode fs.FileMode) error { return os.Chmod(path, mode) }
