package state

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/gosuda/dalgona/internal/dalgona/client"
)

func remoteKeys() []DraftKey {
	keys := make([]DraftKey, endpointRefLimit)
	for i := range keys {
		keys[i] = DraftKey{Endpoint: client.EndpointID(fmt.Sprintf("e%02d", i)), Window: "w1", Thread: "t"}
	}
	return keys
}

func TestDraftsOverTheTextBudgetAllOpen(t *testing.T) {
	dir := t.TempDir()
	count := draftBudget/draftFileLimit + 1
	writeReferenceManifest(t, dir, referenceLimits{views: 1, endpoints: 1, drafts: count})
	keys := make([]DraftKey, count)
	for i := range keys {
		keys[i] = DraftKey{Endpoint: "e0", Window: "w1", Thread: fmt.Sprintf("d%d", i)}
		mustWrite(t, filepath.Join(dir, draftFile(keys[i])), padded(draftBody(keys[i], "kept"), draftFileLimit))
	}
	v, sent := restoredView(t, dir)
	if got := draftsOf(v, keys...); !sameDrafts(got, textDrafts(keys, "kept")) || sent != 0 {
		t.Fatalf("%d draft files of 1 MiB restored %d drafts after %d sends, want all of them and none", count, len(got), sent)
	}
	editDrafts(t, dir, map[DraftKey]Draft{localDraft: {Text: "trigger"}})
	v, sent = restoredView(t, dir)
	if got := draftsOf(v, keys...); !sameDrafts(got, textDrafts(keys, "kept")) || sent != 0 {
		t.Fatalf("after the save a restart opens %d of %d drafts after %d sends, want all", len(got), count, sent)
	}
}

func TestOpenThreadsBesideADraftWithAMissingImageKeepTheManifestReadable(t *testing.T) {
	dir := t.TempDir()
	x := imageBytes(4096, 11)
	saveDrafts(t, dir, map[DraftKey]Draft{boxDraft: imageDraft("kept text", x)})
	mustRemove(t, filepath.Join(dir, blobName(x)))
	var views []ThreadKey
	for _, key := range remoteKeys() {
		views = append(views, ThreadKey{Endpoint: key.Endpoint, Thread: key.Thread})
	}
	before, store := loadRestore(dir)
	saved := writeRestore(dir, restoreImage{windows: map[WindowID][]ThreadKey{"w1": views}, drafts: before.drafts}, store)
	if saved.saveErr != nil || saved.cleanupErr != nil || len(saved.omitted) != 0 {
		t.Fatalf("the save failed: %v, cleanup %v, omitted %+v, want the saved draft kept before any open thread", saved.saveErr, saved.cleanupErr, saved.omitted)
	}
	restored, _ := loadRestore(dir)
	if len(restored.windows) != 2 || len(restored.windows[0].Threads) != endpointRefLimit-1 || strings.Contains(strings.Join(restored.problems, " "), "Could not restore") {
		t.Fatalf("restored windows %+v with problems %q, want the window with %d threads, the draft's window and no refusal", restored.windows, restored.problems, endpointRefLimit-1)
	}
}

func TestGrowingDraftNeverEvictsASavedDraft(t *testing.T) {
	dir := t.TempDir()
	untouched := imageDraft("untouched", imageBytes(40<<20, 1))
	saveDrafts(t, dir, map[DraftKey]Draft{localDraft: {Text: "first version"}, otherWindow: untouched})
	grown := imageDraft("grown", imageBytes(30<<20, 2))
	v := editDrafts(t, dir, map[DraftKey]Draft{localDraft: grown})
	expectOnlyUnsaved(t, v, []DraftKey{localDraft, otherWindow}, localDraft)
	if !keptUnsaved(v, localDraft, grown) {
		t.Fatal("the draft that did not fit is not complete in memory")
	}
	v, _ = restoredView(t, dir)
	want := map[DraftKey]Draft{localDraft: {Text: "first version"}, otherWindow: untouched}
	if got := draftsOf(v, localDraft, otherWindow); !sameDrafts(got, want) {
		t.Fatalf("after a restart %d drafts returned with notices %q, want both last saved versions", len(got), noticeTexts(v))
	}
	expectNotices(t, v)
}

func TestShrinkingDraftMakesRoomInTheSameSave(t *testing.T) {
	dir := t.TempDir()
	saveDrafts(t, dir, map[DraftKey]Draft{localDraft: {Text: "small"}, otherWindow: imageDraft("large", imageBytes(40<<20, 1))})
	_, store := loadRestore(dir)
	want := map[DraftKey]Draft{localDraft: imageDraft("large now", imageBytes(40<<20, 2)), otherWindow: {Text: "small now"}}
	saved := writeRestore(dir, restoreImage{drafts: want}, store)
	if saved.saveErr != nil || saved.cleanupErr != nil || len(saved.omitted) != 0 {
		t.Fatalf("the save omitted %+v with error %v and cleanup %v, want both drafts saved", saved.omitted, saved.saveErr, saved.cleanupErr)
	}
	v, _ := restoredView(t, dir)
	if got := draftsOf(v, localDraft, otherWindow); !sameDrafts(got, want) {
		t.Fatalf("after a restart %d drafts are complete with notices %q, want both", len(got), noticeTexts(v))
	}
}

func TestDraftThatOutgrowsALimitKeepsItsLastSavedVersion(t *testing.T) {
	dir := t.TempDir()
	over := Draft{Text: strings.Repeat("x", draftFileLimit)}
	var v *View
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			putDrafts(p, map[DraftKey]Draft{localDraft: {Text: "first"}}, 1)
			settled(p)
			putDrafts(p, map[DraftKey]Draft{localDraft: {Text: "second"}}, 2)
			settled(p)
			putDrafts(p, map[DraftKey]Draft{localDraft: over}, 3)
			v = settled(p)
		})
	})
	if !keptUnsaved(v, localDraft, over) {
		t.Fatalf("the oversized draft reads unsaved %v with %d bytes", v.Unsaved(localDraft), len(v.Draft(localDraft).Text))
	}
	expectManifestRestart(t, dir, Draft{Text: "second"})
}

func TestDraftsSurviveASaveAfterTheManifestIsDamaged(t *testing.T) {
	dir := t.TempDir()
	raw := imageBytes(3000, 1)
	want := map[DraftKey]Draft{localDraft: imageDraft("with an image", raw), otherWindow: {Text: "plain"}}
	saveDrafts(t, dir, want)
	mustWrite(t, filepath.Join(dir, manifestName), `{"version":1,`)
	lost := draftFile(DraftKey{Endpoint: "lost", Window: "w1", Thread: "t"})
	mustWrite(t, filepath.Join(dir, lost), `{"endpoint":`)
	v := editDrafts(t, dir, map[DraftKey]Draft{boxDraft: {Text: "trigger"}})
	if notices := noticeTexts(v); len(notices) != 2 || !strings.Contains(notices[0], "Could not restore the saved windows") {
		t.Fatalf("beside a damaged manifest and an unreadable draft file notices read %q, want one about the windows and one about the file", notices)
	}
	expectFileIntact(t, filepath.Join(dir, setAsideDir, lost), `{"endpoint":`)
	v, _ = restoredView(t, dir)
	if got := draftsOf(v, localDraft, otherWindow); !sameDrafts(got, want) {
		t.Fatalf("after the damaged manifest was replaced %d drafts returned with notices %q, want both", len(got), noticeTexts(v))
	}
	expectSetAside(t, v, 1, dir)
}

func TestOversizedBlobIsSetAsideAndChargesNothing(t *testing.T) {
	dir := t.TempDir()
	x := imageBytes(4096, 11)
	saveDrafts(t, dir, map[DraftKey]Draft{localDraft: imageDraft("kept text", x)})
	if err := os.Truncate(filepath.Join(dir, blobName(x)), blobBudget+1); err != nil {
		t.Fatal(err)
	}
	v, sent := restoredView(t, dir)
	if got := v.Draft(localDraft); sent != 0 || got.Text != "kept text" || len(got.Attachments) != 1 || !got.Attachments[0].Missing() {
		t.Fatalf("beside an oversized blob the composer holds %+v after %d sends, want the text and the missing image", got, sent)
	}
	expectKept(t, dir, blobName(x))
	fits, over := imageBytes(blobBudget, 12), imageBytes(1, 13)
	keys := []DraftKey{localDraft, boxDraft, otherWindow}
	v = editDrafts(t, dir, map[DraftKey]Draft{boxDraft: imageDraft("fits", fits)})
	expectOnlyUnsaved(t, v, keys)
	v = editDrafts(t, dir, map[DraftKey]Draft{otherWindow: imageDraft("one byte over", over)})
	expectOnlyUnsaved(t, v, keys, otherWindow)
}

func TestDraftFileWaitsForItsBlobs(t *testing.T) {
	dir := t.TempDir()
	raw := imageBytes(3000, 1)
	saveDrafts(t, dir, map[DraftKey]Draft{localDraft: {Text: "old"}})
	next := imageDraft("new", raw)
	var v *View
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			synctest.Wait()
			if err := os.Mkdir(filepath.Join(dir, blobName(raw)), 0o700); err != nil {
				t.Fatal(err)
			}
			putDrafts(p, map[DraftKey]Draft{localDraft: next}, 1)
			v = settled(p)
		})
	})
	if !keptUnsaved(v, localDraft, next) {
		t.Fatalf("a failed blob write left the draft unsaved %v", v.Unsaved(localDraft))
	}
	expectManifestRestart(t, dir, Draft{Text: "old"})
}

func TestBlobThatReadsBackDamagedStopsTheSave(t *testing.T) {
	dir := t.TempDir()
	raw := imageBytes(3000, 1)
	saveDrafts(t, dir, map[DraftKey]Draft{localDraft: {Text: "old"}})
	_, store := loadRestore(dir)
	plan, err := newSavePlan(dir, restoreImage{drafts: map[DraftKey]Draft{localDraft: imageDraft("new", raw)}}, store)
	if err != nil {
		t.Fatal(err)
	}
	img := plan.images[blobName(raw)]
	img.raw = img.raw[:len(img.raw)-1]
	plan.images[blobName(raw)] = img
	if err = plan.commit(); err == nil || !strings.Contains(err.Error(), "does not match its saved digest") {
		t.Fatalf("a blob that reads back damaged gave %v, want a digest error", err)
	}
	expectManifestRestart(t, dir, Draft{Text: "old"})
}

func TestDiscardingADraftWithAMissingImageReleasesItsFiles(t *testing.T) {
	for name, discard := range map[string]Intent{
		"closing its window":    CloseWindow{Window: localDraft.Window},
		"clearing its composer": PutDraft{Key: localDraft, Draft: Draft{Revision: 1}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			x, y := imageBytes(4096, 11), imageBytes(2048, 12)
			saveDrafts(t, dir, map[DraftKey]Draft{localDraft: twoImageDraft(x, y), otherWindow: {Text: "kept"}})
			mustRemove(t, filepath.Join(dir, blobName(x)))
			submitIntent(t, dir, discard)
			expectDraftFilesGone(t, dir, localDraft)
			v, _ := restoredView(t, dir)
			if v.Draft(otherWindow).Text != "kept" {
				t.Fatalf("after the discard the other draft reads %q", v.Draft(otherWindow).Text)
			}
			expectNotices(t, v)
		})
	}
}

func TestADiscardedDraftNeverReturnsWhenTheManifestCannotBeWritten(t *testing.T) {
	dir := t.TempDir()
	x, y := imageBytes(4096, 11), imageBytes(2048, 12)
	saveDrafts(t, dir, map[DraftKey]Draft{localDraft: twoImageDraft(x, y), otherWindow: {Text: "kept"}})
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			synctest.Wait()
			blockManifest(t, dir)
			p.owner.Submit(CloseWindow{Window: localDraft.Window})
			settled(p)
		})
	})
	v, sent := restoredView(t, dir)
	expectNoSends(t, sent)
	expectDraftText(t, v, localDraft, "")
	expectDraftText(t, v, otherWindow, "kept")
	if got := stateBlobs(t, dir); len(got) != 0 {
		t.Fatalf("the discarded draft left blobs %q", got)
	}
}

func TestADraftFileThatVanishedIsDroppedWithoutANotice(t *testing.T) {
	dir := t.TempDir()
	x, y := imageBytes(4096, 11), imageBytes(2048, 12)
	saveDrafts(t, dir, map[DraftKey]Draft{localDraft: twoImageDraft(x, y)})
	mustRemove(t, filepath.Join(dir, draftFile(localDraft)))
	v, sent := restoredView(t, dir)
	expectNotices(t, v)
	if sent != 0 {
		t.Fatalf("a missing draft file dispatched %d calls", sent)
	}
	expectBlob(t, dir, x)
	editDrafts(t, dir, map[DraftKey]Draft{boxDraft: {Text: "trigger"}})
	expectDraftFilesGone(t, dir, localDraft)
}
