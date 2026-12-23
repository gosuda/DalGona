package state

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestDraftWithAnUnreadableImageKeepsItsTextAndAsksBeforeSending(t *testing.T) {
	cases := []struct {
		name   string
		damage func(t *testing.T, path string)
	}{
		{"removed", mustRemove},
		{"damaged", truncateBlob},
		{"a folder in its place", folderInPlaceOfBlob},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			x, y := imageBytes(4096, 11), imageBytes(2048, 12)
			want := twoImageDraft(x, y)
			saveDrafts(t, dir, map[DraftKey]Draft{localDraft: want, boxDraft: {Text: "text only"}})
			c.damage(t, filepath.Join(dir, blobName(x)))
			v, sent := restoredView(t, dir)
			d := expectTextWithMissingImage(t, v, sent, want, y)
			expectSummary(t, v, "shot.png is missing from the unsent message for thread t1 on local")
			if keys := v.WindowDrafts(localDraft.Window); !slices.Contains(keys, localDraft) {
				t.Fatalf("the close dialog lists %+v, want %v with its draft", keys, localDraft)
			}
			expectTypingAndSendingKeepIt(t, dir, d)
		})
	}
}

func truncateBlob(t *testing.T, path string) { mustWrite(t, path, "truncated") }

func folderInPlaceOfBlob(t *testing.T, path string) {
	t.Helper()
	mustRemove(t, path)
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
}

func expectTextWithMissingImage(t *testing.T, v *View, sent int, want Draft, kept []byte) Draft {
	t.Helper()
	d := v.Draft(localDraft)
	second := imageAttachment("y", "other.png", kept)
	switch {
	case sent != 0, d.Text != want.Text:
		t.Fatalf("the composer holds %+v after %d sends, want the text %q", d, sent, want.Text)
	case len(d.Attachments) != 2, d.Attachments[1] != second:
		t.Fatalf("the attachments read %+v, want the missing image and %+v", d.Attachments, second)
	case !d.Attachments[0].Missing(), d.Attachments[0].Name != "shot.png":
		t.Fatalf("the first attachment reads %+v, want shot.png shown as missing", d.Attachments[0])
	}
	return d
}

func expectTypingAndSendingKeepIt(t *testing.T, dir string, d Draft) {
	t.Helper()
	typed := Draft{Text: d.Text + "!", Attachments: d.Attachments, Revision: 1}
	editDrafts(t, dir, map[DraftKey]Draft{localDraft: typed})
	v, sent := restoredView(t, dir)
	restored := v.Draft(localDraft)
	if sent != 0 || !sameDrafts(map[DraftKey]Draft{localDraft: {Text: restored.Text, Attachments: restored.Attachments}}, map[DraftKey]Draft{localDraft: typed}) {
		t.Fatalf("after typing over the draft and a restart the composer holds %+v after %d sends, want %+v", restored, sent, typed)
	}
	v, sent = submitIntent(t, dir, Send{Key: localDraft, Draft: typed})
	if sent != 0 || v.Draft(localDraft).Text != typed.Text {
		t.Fatalf("sending left %+v after %d sends, want the draft kept and nothing sent", v.Draft(localDraft), sent)
	}
	expectSummary(t, v, "shot.png is missing. Remove or replace the image before sending")
	submitIntent(t, dir, CloseWindow{Window: localDraft.Window})
	expectDraftFilesGone(t, dir, localDraft)
}

func TestANewThreadAndAFollowUpWithAMissingImageAreRefused(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		missing := Draft{Text: "unsent", Attachments: []Attachment{{ID: "img", Kind: AttachmentImage, Name: "shot.png"}}}
		p.owner.Submit(NewThread{Window: "w1", Endpoint: "local", Draft: missing})
		p.owner.Submit(Enqueue{Key: boxDraft, Draft: missing})
		v := settled(p)
		notices := noticeTexts(v)
		asked := func(n string) bool {
			return strings.Contains(n, "shot.png is missing. Remove or replace the image before sending")
		}
		if sentCalls(p) != 0 || len(v.FollowUps(boxDraft)) != 0 || len(notices) != 2 || !slices.ContainsFunc(notices, asked) {
			t.Fatalf("a new thread and a follow-up with a missing image sent %d calls, queued %d follow-ups and showed %q", sentCalls(p), len(v.FollowUps(boxDraft)), notices)
		}
	})
}

func TestDraftRewrittenByAFailedSaveKeepsItsNewBlobs(t *testing.T) {
	dir := t.TempDir()
	first := imageBytes(3000, 1)
	second := imageBytes(3000, 2)
	want := imageDraft("second", second)
	saveDrafts(t, dir, map[DraftKey]Draft{localDraft: imageDraft("first", first)})
	var failed *View
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			synctest.Wait()
			blockManifest(t, dir)
			putDrafts(p, map[DraftKey]Draft{localDraft: want}, 1)
			failed = settled(p)
			expectBlob(t, dir, second)
			expectBlobRef(t, dir, localDraft, blobName(second))
			mustRemove(t, filepath.Join(dir, manifestName))
			putDrafts(p, map[DraftKey]Draft{localDraft: {Text: strings.Repeat("x", draftFileLimit)}}, 2)
			settled(p)
		})
	})
	expectSaveFailureNotices(t, failed)
	expectManifestDraft(t, failed, want, true)
	expectManifestRestart(t, dir, want)
}

func TestInlineDraftMovesItsImageToABlobAtTheNextSave(t *testing.T) {
	dir := t.TempDir()
	raw := imageBytes(3000, 5)
	want := Draft{Text: "saved by an older build", Attachments: []Attachment{imageAttachment("img", "shot.png", raw)}}
	writeInlineDraft(t, dir, localDraft, want)
	orphan := blobName(imageBytes(10, 6))
	mustWrite(t, filepath.Join(dir, orphan), "blob from an interrupted save")
	v, sent := restoredView(t, dir)
	if got := draftsOf(v, localDraft); !sameDrafts(got, map[DraftKey]Draft{localDraft: want}) || sent != 0 {
		t.Fatalf("an inline draft restored as %+v after %d sends, want the exact draft and none", got, sent)
	}
	expectNotices(t, v)
	if _, err := os.Stat(filepath.Join(dir, orphan)); err != nil {
		t.Fatalf("a blob no draft uses was removed before a commit: %v", err)
	}
	saveDrafts(t, dir, map[DraftKey]Draft{boxDraft: {Text: "trigger"}})
	expectBlob(t, dir, raw)
	expectBlobRef(t, dir, localDraft, blobName(raw))
	if _, err := os.Stat(filepath.Join(dir, orphan)); !os.IsNotExist(err) {
		t.Fatalf("after the manifest committed the unused blob reads %v, want it removed", err)
	}
	expectManifestRestart(t, dir, want)
}

func TestImageWithoutABase64DataURLStaysInlineAndNeverBlocksSaving(t *testing.T) {
	dir := t.TempDir()
	raw := imageBytes(2048, 4)
	odd := []Attachment{
		{ID: "link", Kind: AttachmentImage, Name: "linked.png", URL: "https://example.test/linked.png"},
		{ID: "broken", Kind: AttachmentImage, Name: "broken.png", URL: "data:image/png;base64,not base64!"},
	}
	want := map[DraftKey]Draft{
		localDraft:  {Text: "linked", Attachments: odd},
		otherWindow: {Text: "stored", Attachments: []Attachment{imageAttachment("img", "shot.png", raw)}},
	}
	saveDrafts(t, dir, want)
	expectBlob(t, dir, raw)
	data, err := os.ReadFile(filepath.Join(dir, draftFile(localDraft)))
	if err != nil || !strings.Contains(string(data), odd[0].URL) || !strings.Contains(string(data), odd[1].URL) {
		t.Fatalf("the draft holding undecodable image URLs holds %s (%v), want both URLs kept inline", data, err)
	}
	v, sent := restoredView(t, dir)
	if got := draftsOf(v, localDraft, otherWindow); !sameDrafts(got, want) || sent != 0 {
		t.Fatalf("after a restart the drafts read %+v after %d sends, want %+v and none", got, sent, want)
	}
	expectNotices(t, v)
}

func TestInlineDraftSurvivesAFailedManifestCommit(t *testing.T) {
	dir := t.TempDir()
	raw := imageBytes(3000, 8)
	want := Draft{Text: "saved by an older build", Attachments: []Attachment{imageAttachment("img", "shot.png", raw)}}
	writeInlineDraft(t, dir, localDraft, want)
	var failed *View
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			synctest.Wait()
			blockManifest(t, dir)
			putDrafts(p, map[DraftKey]Draft{boxDraft: {Text: "trigger"}}, 1)
			failed = settled(p)
		})
	})
	expectSaveFailureNotices(t, failed)
	expectManifestRestart(t, dir, want)
}

func TestInterruptedWriteTemporariesAreSweptOnlyOnceStale(t *testing.T) {
	dir := t.TempDir()
	raw := imageBytes(1024, 21)
	saveDrafts(t, dir, map[DraftKey]Draft{localDraft: {Text: "seed", Attachments: []Attachment{imageAttachment("img", "shot.png", raw)}}})
	stale := []string{
		"." + blobName(raw) + "-stale",
		"." + draftFile(localDraft) + "-stale",
		"." + manifestName + "-stale",
	}
	fresh := "." + blobName(imageBytes(512, 22)) + "-fresh"
	synctest.Test(t, func(t *testing.T) {
		old := time.Now().Add(-2 * tempFileGrace)
		for _, name := range stale {
			path := filepath.Join(dir, name)
			mustWrite(t, path, "partial")
			if err := os.Chtimes(path, old, old); err != nil {
				t.Fatal(err)
			}
		}
		mustWrite(t, filepath.Join(dir, fresh), "partial")
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			putDrafts(p, map[DraftKey]Draft{boxDraft: {Text: "trigger"}}, 1)
			settled(p)
		})
	})
	for _, name := range stale {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("stale temporary %s survived the cleanup: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, fresh)); err != nil {
		t.Fatalf("a temporary file a running write could still use was removed: %v", err)
	}
}

func TestDraftsSharingOneImageShareItsRestoredDataURL(t *testing.T) {
	dir := t.TempDir()
	raw := imageBytes(4<<20, 31)
	shared := imageAttachment("img", "shot.png", raw)
	keys := textBudgetKeys()[:8]
	drafts := make(map[DraftKey]Draft, len(keys))
	for _, key := range keys {
		drafts[key] = Draft{Text: "shared image", Attachments: []Attachment{shared}}
	}
	saveDrafts(t, dir, drafts)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	msg, _ := loadRestore(dir)
	runtime.ReadMemStats(&after)
	if len(msg.drafts) != len(drafts) {
		t.Fatalf("restoring the shared image loaded %d drafts, want %d", len(msg.drafts), len(drafts))
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 64<<20 {
		t.Fatalf("restoring %d drafts sharing a %d-byte image allocated %d bytes, want at most %d bytes", len(drafts), len(raw), allocated, 64<<20)
	}
}
