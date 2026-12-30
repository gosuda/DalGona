package state

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

var zeroBlob = strings.Repeat("0", 64) + blobSuffix

func writeSparse(t *testing.T, path string, size int64) {
	t.Helper()
	mustWrite(t, path, "")
	if err := os.Truncate(path, size); err != nil {
		t.Fatal(err)
	}
}

func fillEntries(t *testing.T, dir, prefix string) {
	t.Helper()
	mustFillEntries(t, dir, func(i int) string { return fmt.Sprintf("%s%05d", prefix, i) }, "")
}

const entryWorkers = 8

func mustFillEntries(t *testing.T, dir string, name func(i int) string, body string) {
	t.Helper()
	jobs := make(chan int)
	errs := make(chan error, entryWorkers)
	var wg sync.WaitGroup
	for range entryWorkers {
		wg.Go(func() { entryWorker(dir, name, body, jobs, errs) })
	}
	for i := range scanEntryLimit {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	close(errs)
	if err := <-errs; err != nil {
		t.Fatal(err)
	}
}

func entryWorker(dir string, name func(i int) string, body string, jobs <-chan int, errs chan<- error) {
	var firstErr error
	for i := range jobs {
		if firstErr == nil {
			firstErr = writeEntryFile(dir, name, body, i)
		}
	}
	if firstErr != nil {
		errs <- firstErr
	}
}

func writeEntryFile(dir string, name func(i int) string, body string, i int) error {
	return os.WriteFile(filepath.Join(dir, name(i)), []byte(body), 0o600)
}

func expectPresent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("a file the start never read, or that unsent content may need, is gone: %v", err)
	}
}

func saveTrigger(t *testing.T, dir string) {
	t.Helper()
	editDrafts(t, dir, map[DraftKey]Draft{boxDraft: {Text: "trigger"}})
}

func TestAnUnreadOversizedFileCostsNothingFromTheScanBudget(t *testing.T) {
	dir := t.TempDir()
	raw := imageBytes(3000, 1)
	saveDrafts(t, dir, map[DraftKey]Draft{localDraft: imageDraft("kept", raw)})
	writeSparse(t, filepath.Join(dir, strings.Repeat("0", 32)+draftSuffix), scanSizeLimit+1)
	v, _ := restoredView(t, dir)
	if got := v.Draft(localDraft); got.Text != "kept" || len(got.Attachments) != 1 || got.Attachments[0].Missing() {
		t.Fatalf("beside an unread file over the budget the composer holds %+v, want the text and image", got)
	}
}

func TestDraftFilesPastTheSizeBudgetStayInPlace(t *testing.T) {
	dir := t.TempDir()
	count := int(scanSizeLimit/draftFileLimit) + 1
	name := func(i int) string { return filepath.Join(dir, fmt.Sprintf("%032d", i)+draftSuffix) }
	for i := range count {
		writeSparse(t, name(i), draftFileLimit)
	}
	v, _ := restoredView(t, dir)
	expectLimitNotice(t, v)
	expectPresent(t, name(count-1))
}

func TestNoImageIsDeletedWhileADraftPastTheEntryLimitIsUnread(t *testing.T) {
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, zeroBlob), "image of an unread draft")
	fillEntries(t, dir, "1")
	saveTrigger(t, dir)
	expectPresent(t, filepath.Join(dir, zeroBlob))
}

func TestATemporaryFilePastTheEntryLimitIsNeverDeleted(t *testing.T) {
	dir := t.TempDir()
	fillEntries(t, dir, "!")
	temp := filepath.Join(dir, "."+draftFile(localDraft)+"-123")
	mustWrite(t, temp, draftBody(localDraft, "only copy"))
	mustAge(t, temp, time.Hour)
	_, store := loadRestore(dir)
	if saved := writeRestore(dir, restoreImage{}, store); saved.saveErr != nil {
		t.Fatal(saved.saveErr)
	}
	expectPresent(t, temp)
}

func TestNoImageIsDeletedInTheRunThatFindsATruncatedDraft(t *testing.T) {
	dir := t.TempDir()
	raw := imageBytes(3000, 1)
	saveDrafts(t, dir, map[DraftKey]Draft{localDraft: imageDraft("cut", raw)})
	mustWrite(t, filepath.Join(dir, draftFile(localDraft)), "{\"endpoint\"")
	saveTrigger(t, dir)
	expectPresent(t, filepath.Join(dir, blobName(raw)))
}

func TestAnUnreadableDraftTakesItsImagesAside(t *testing.T) {
	dir := t.TempDir()
	raw := imageBytes(3000, 1)
	saveDrafts(t, dir, map[DraftKey]Draft{localDraft: imageDraft("big", raw)})
	writeSparse(t, filepath.Join(dir, draftFile(localDraft)), draftFileLimit+1)
	saveTrigger(t, dir)
	saveTrigger(t, dir)
	expectPresent(t, filepath.Join(dir, setAsideDir, blobName(raw)))
}

func TestAMissingImageKeepsItsReferenceThroughLaterSaves(t *testing.T) {
	dir := t.TempDir()
	raw := imageBytes(3000, 1)
	saveDrafts(t, dir, map[DraftKey]Draft{localDraft: imageDraft("kept", raw)})
	blob, away := filepath.Join(dir, blobName(raw)), filepath.Join(t.TempDir(), "away")
	if err := os.Rename(blob, away); err != nil {
		t.Fatal(err)
	}
	saveTrigger(t, dir)
	if err := os.Rename(away, blob); err != nil {
		t.Fatal(err)
	}
	saveTrigger(t, dir)
	v, _ := restoredView(t, dir)
	if got := v.Draft(localDraft); len(got.Attachments) != 1 || got.Attachments[0].Missing() {
		t.Fatalf("after the image returned the composer holds %+v, want it loaded", got)
	}
	expectPresent(t, blob)
}

func TestAnOlderLeftoverNeverReplacesANewerDraft(t *testing.T) {
	dir := t.TempDir()
	saveDrafts(t, dir, map[DraftKey]Draft{localDraft: {Text: "NEWER"}})
	temp := filepath.Join(dir, "."+draftFile(localDraft)+"-123")
	mustWrite(t, temp, draftBody(localDraft, "old"))
	mustAge(t, temp, time.Hour)
	v, _ := restoredView(t, dir)
	expectDraftText(t, v, localDraft, "NEWER")
	expectSetAside(t, v, 1, dir)
}

func TestALeftoverOlderThanTheManifestNeverBringsASentDraftBack(t *testing.T) {
	dir := t.TempDir()
	saveDrafts(t, dir, map[DraftKey]Draft{boxDraft: {Text: "other"}})
	temp := filepath.Join(dir, "."+draftFile(localDraft)+"-123")
	mustWrite(t, temp, draftBody(localDraft, "sent long ago"))
	mustAge(t, temp, time.Hour)
	v, _ := restoredView(t, dir)
	expectDraftText(t, v, localDraft, "")
	expectSetAside(t, v, 1, dir)
}

func TestADraftAnOlderVersionRetiredButDidNotRemoveStaysRetired(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, draftFile(localDraft))
	mustWrite(t, path, draftBody(localDraft, "sent"))
	mustAge(t, path, time.Hour)
	mustWrite(t, filepath.Join(dir, manifestName), `{"version":1,"windows":[],"drafts":[]}`)
	v, _ := restoredView(t, dir)
	expectDraftText(t, v, localDraft, "")
	expectSetAside(t, v, 1, dir)
}

func TestAFailedRemovalOfASentDraftIsRetried(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, draftFile(localDraft))
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			putDrafts(p, map[DraftKey]Draft{localDraft: {Text: "sent"}}, 1)
			synctest.Wait()
			blockRemoval(t, path)
			p.owner.Submit(PutDraft{Key: localDraft, Draft: Draft{Revision: 2}})
			synctest.Wait()
			unblockRemoval(t, path)
			putDrafts(p, map[DraftKey]Draft{boxDraft: {Text: "next"}}, 1)
			synctest.Wait()
		})
	})
	expectDraftFilesGone(t, dir, localDraft)
}

func blockRemoval(t *testing.T, path string) {
	t.Helper()
	if err := os.Rename(path, path+".held"); err != nil {
		t.Error(err)
	}
	if err := os.MkdirAll(filepath.Join(path, "keep"), 0o700); err != nil {
		t.Error(err)
	}
}

func unblockRemoval(t *testing.T, path string) {
	t.Helper()
	if err := os.RemoveAll(path); err != nil {
		t.Error(err)
	}
	if err := os.Rename(path+".held", path); err != nil {
		t.Error(err)
	}
}

func TestTheWindowOfAnUnreadDraftStaysReserved(t *testing.T) {
	dir := t.TempDir()
	key := DraftKey{Endpoint: "local", Window: "w5", Thread: "a"}
	saveDrafts(t, dir, map[DraftKey]Draft{key: {Text: "unread"}})
	mustWrite(t, filepath.Join(dir, manifestName), fmt.Sprintf(`{"version":1,"retired":true,"windows":[],"drafts":[{"endpoint":"local","window":"w5","thread":"a","file":%q}]}`, draftFile(key)))
	fillEntries(t, dir, "!")
	v, _ := restoredView(t, dir)
	if !slices.ContainsFunc(v.Windows(), func(w WindowView) bool { return w.ID == "w5" }) {
		t.Fatalf("windows %+v, want w5 reserved for its unread draft", v.Windows())
	}
}

func TestALinkInPlaceOfTheSetAsideFolderIsNotFollowed(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, setAsideDir)); err != nil {
		t.Skip(err)
	}
	broken := filepath.Join(dir, draftFile(localDraft))
	mustWrite(t, broken, "{")
	restoredView(t, dir)
	expectPresent(t, broken)
}

func TestASetAsideImageIsCountedAtEveryStart(t *testing.T) {
	dir := t.TempDir()
	raw := imageBytes(3000, 1)
	saveDrafts(t, dir, map[DraftKey]Draft{localDraft: imageDraft("damaged", raw)})
	mustWrite(t, filepath.Join(dir, blobName(raw)), "truncated")
	restoredView(t, dir)
	v, _ := restoredView(t, dir)
	expectSetAsideAndSummary(t, v, 1, dir, "shot.png is missing")
}

func TestJoinedSentencesEndWithAFullStop(t *testing.T) {
	if got, want := sentences([]string{"One", "Two.", "Three"}), "One. Two. Three."; got != want {
		t.Fatalf("joined %q, want %q", got, want)
	}
}

func TestASaveThatStopsAtItsWritesHasAlreadyRetiredTheSentDraft(t *testing.T) {
	dir := t.TempDir()
	raw := imageBytes(3000, 1)
	saveDrafts(t, dir, map[DraftKey]Draft{boxDraft: {Text: "sent"}})
	_, store := loadRestore(dir)
	if err := os.MkdirAll(filepath.Join(dir, blobName(raw), "keep"), 0o700); err != nil {
		t.Fatal(err)
	}
	if saved := writeRestore(dir, restoreImage{drafts: map[DraftKey]Draft{localDraft: imageDraft("new", raw)}}, store); saved.saveErr == nil {
		t.Fatal("the save wrote an image over a folder, want it to stop there")
	}
	v, _ := restoredView(t, dir)
	expectDraftText(t, v, boxDraft, "")
}
