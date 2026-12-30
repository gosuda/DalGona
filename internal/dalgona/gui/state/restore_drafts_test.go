package state

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
)

func imageBytes(size int, seed byte) []byte {
	raw := make([]byte, size)
	pattern := []byte("dalgona image ")
	pattern[0] = seed
	for off := 0; off < len(raw); off += len(pattern) {
		copy(raw[off:], pattern)
	}
	return raw
}

func imageAttachment(id, name string, raw []byte) Attachment {
	return Attachment{ID: id, Kind: AttachmentImage, Name: name, URL: "data:image/png;base64," + base64.StdEncoding.EncodeToString(raw)}
}

func imageDraft(text string, raw []byte) Draft {
	return Draft{Text: text, Attachments: []Attachment{imageAttachment("img", "shot.png", raw)}}
}

func twoImageDraft(x, y []byte) Draft {
	return Draft{Text: "kept text", Attachments: []Attachment{
		imageAttachment("x", "shot.png", x),
		imageAttachment("y", "other.png", y),
	}}
}

func blobName(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]) + blobSuffix
}

func putDrafts(p *fakePort, drafts map[DraftKey]Draft, rev uint64) {
	for key, d := range drafts {
		p.owner.Submit(PutDraft{Key: key, Draft: Draft{Text: d.Text, Attachments: d.Attachments, Revision: rev}})
	}
}

func saveDrafts(t *testing.T, dir string, drafts map[DraftKey]Draft) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			putDrafts(p, drafts, 1)
			saved := settled(p)
			for key := range drafts {
				if saved.Unsaved(key) {
					t.Fatalf("draft %v stayed unsaved, so its state was never committed", key)
				}
			}
		})
	})
}

func editDrafts(t *testing.T, dir string, drafts map[DraftKey]Draft) *View {
	t.Helper()
	var v *View
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			putDrafts(p, drafts, 1)
			v = settled(p)
		})
	})
	return v
}

func submitIntent(t *testing.T, dir string, intent Intent) (*View, int) {
	t.Helper()
	var v *View
	sent := 0
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			synctest.Wait()
			p.owner.Submit(intent)
			v = settled(p)
			sent = sentCalls(p)
		})
	})
	return v, sent
}

func sentCalls(p *fakePort) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := len(p.log)
	for _, connects := range p.connects {
		n += connects
	}
	return n
}

func stateBlobs(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), blobSuffix) {
			out = append(out, entry.Name())
		}
	}
	return out
}

func expectBlob(t *testing.T, dir string, raw []byte) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(dir, blobName(raw)))
	if err != nil || !bytes.Equal(got, raw) {
		t.Fatalf("blob %s holds %d bytes (%v), want the exact %d image bytes", blobName(raw), len(got), err, len(raw))
	}
}

func expectBlobRef(t *testing.T, dir string, key DraftKey, blob string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, draftFile(key)))
	if err != nil || len(data) >= draftFileLimit || !strings.Contains(string(data), blob) || strings.Contains(string(data), "base64") {
		t.Fatalf("draft %s holds %d bytes (%v), want a reference to %s instead of an inline image", draftFile(key), len(data), err, blob)
	}
}

func keptUnsaved(v *View, key DraftKey, want Draft) bool {
	got := v.Draft(key)
	return v.Unsaved(key) && got.Text == want.Text && slices.Equal(got.Attachments, want.Attachments)
}

func expectOnlyUnsaved(t *testing.T, v *View, keys []DraftKey, want ...DraftKey) {
	t.Helper()
	var got []DraftKey
	for _, key := range keys {
		if v.Unsaved(key) {
			got = append(got, key)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("unsaved drafts %+v, want %+v, with notices %q", got, want, noticeTexts(v))
	}
}

func writeInlineDraft(t *testing.T, dir string, key DraftKey, d Draft) {
	t.Helper()
	body := fmt.Sprintf(`{"endpoint":%q,"window":%q,"thread":%q,"text":%q,"attachments":[{"id":%q,"kind":1,"name":%q,"url":%q}]}`, key.Endpoint, key.Window, key.Thread, d.Text, d.Attachments[0].ID, d.Attachments[0].Name, d.Attachments[0].URL)
	mustWrite(t, filepath.Join(dir, draftFile(key)), body)
	mustWrite(t, filepath.Join(dir, manifestName), fmt.Sprintf(`{"version":1,"endpoints":[%q],"windows":[],"drafts":[{"endpoint":%q,"window":%q,"thread":%q,"file":%q}]}`, key.Endpoint, key.Endpoint, key.Window, key.Thread, draftFile(key)))
}

func textBudgetKeys() []DraftKey {
	keys := make([]DraftKey, 17)
	for i := range keys {
		keys[i] = DraftKey{Endpoint: "e", Window: "w1", Thread: fmt.Sprintf("d%02d", i)}
	}
	return keys
}

func putTexts(p *fakePort, keys []DraftKey, texts []string, rev uint64) {
	for i, text := range texts {
		p.owner.Submit(PutDraft{Key: keys[i], Draft: Draft{Text: text, Revision: rev}})
	}
}

func unsavedTexts(v *View, keys []DraftKey) []int {
	var out []int
	for i, key := range keys {
		if v.Unsaved(key) {
			out = append(out, i)
		}
	}
	return out
}

func textSizes(t *testing.T, dir string, keys []DraftKey) []int {
	t.Helper()
	v, _ := restoredView(t, dir)
	sizes := make([]int, len(keys))
	for i, key := range keys {
		sizes[i] = len(v.Draft(key).Text)
	}
	return sizes
}

func numberedKeys(count int) []DraftKey {
	keys := make([]DraftKey, count)
	for i := range keys {
		keys[i] = DraftKey{Endpoint: "e", Window: "w1", Thread: fmt.Sprintf("k%02d", i)}
	}
	return keys
}

func textDrafts(keys []DraftKey, text string) map[DraftKey]Draft {
	drafts := make(map[DraftKey]Draft, len(keys))
	for _, key := range keys {
		drafts[key] = Draft{Text: text}
	}
	return drafts
}

func expectDraftFilesGone(t *testing.T, dir string, key DraftKey) {
	t.Helper()
	saved, err := os.ReadFile(filepath.Join(dir, manifestName))
	if err != nil || strings.Contains(string(saved), draftFile(key)) {
		t.Fatalf("the manifest reads %s (%v), want no reference to %s", saved, err, draftFile(key))
	}
	if _, err = os.Stat(filepath.Join(dir, draftFile(key))); !os.IsNotExist(err) {
		t.Fatalf("the discarded draft file remains: %v", err)
	}
	if got := stateBlobs(t, dir); len(got) != 0 {
		t.Fatalf("the discarded draft left blobs %q", got)
	}
}

func TestDraftImagesRoundTripThroughOneSharedBlob(t *testing.T) {
	dir := t.TempDir()
	raw := imageBytes(800<<10, 1)
	shared := imageAttachment("img", "shot.png", raw)
	want := map[DraftKey]Draft{
		localDraft:  {Text: "short prompt", Attachments: []Attachment{shared, {ID: "notes", Kind: AttachmentText, Name: "notes.txt", Text: "context"}}},
		otherWindow: {Text: "same image elsewhere", Attachments: []Attachment{{ID: "earlier", Kind: AttachmentText, Name: "notes.txt", Text: "context"}, shared}},
	}
	saveDrafts(t, dir, want)
	wantBlobs := []string{blobName([]byte("context")), blobName(raw)}
	slices.Sort(wantBlobs)
	if got := stateBlobs(t, dir); !slices.Equal(got, wantBlobs) {
		t.Fatalf("the state directory holds blobs %q, want %q", got, wantBlobs)
	}
	expectBlob(t, dir, raw)
	if got := stateFiles(t, dir); !slices.Contains(got, private(blobName(raw))[0]) {
		t.Fatalf("the blob is not a private file: %q", got)
	}
	for _, key := range []DraftKey{localDraft, otherWindow} {
		expectBlobRef(t, dir, key, blobName(raw))
	}
	v, sent := restoredView(t, dir)
	if got := draftsOf(v, localDraft, otherWindow); !sameDrafts(got, want) || sent != 0 {
		t.Fatalf("after a restart the drafts read %+v after %d sends, want %+v restored and none", got, sent, want)
	}
	expectNotices(t, v)
}

func TestDraftTextFileAtOneMiBSavesAndOneByteMoreStaysUnsaved(t *testing.T) {
	dir := t.TempDir()
	atLimit := draftFileLimit - len(draftBody(localDraft, ""))
	fits := Draft{Text: strings.Repeat("x", atLimit)}
	over := Draft{Text: strings.Repeat("x", atLimit+1)}
	var fitsView, overView *View
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			putDrafts(p, map[DraftKey]Draft{localDraft: fits}, 1)
			fitsView = settled(p)
		})
	})
	data, err := os.ReadFile(filepath.Join(dir, draftFile(localDraft)))
	if err != nil || len(data) != draftFileLimit || fitsView.Unsaved(localDraft) {
		t.Fatalf("a draft file of %d bytes (%v) reads unsaved %v, want exactly %d bytes and saved", len(data), err, fitsView.Unsaved(localDraft), draftFileLimit)
	}
	expectManifestRestart(t, dir, fits)
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			putDrafts(p, map[DraftKey]Draft{localDraft: over, boxDraft: {Text: "small"}}, 1)
			overView = settled(p)
		})
	})
	if !keptUnsaved(overView, localDraft, over) || overView.Unsaved(boxDraft) {
		t.Fatalf("one byte over reads unsaved %v with %d bytes in memory and the small draft unsaved %v", overView.Unsaved(localDraft), len(overView.Draft(localDraft).Text), overView.Unsaved(boxDraft))
	}
	v, _ := restoredView(t, dir)
	if v.Draft(localDraft).Text != fits.Text || v.Draft(boxDraft).Text != "small" {
		t.Fatalf("after a restart the refused draft holds %d bytes and the small draft reads %q, want the last saved %d bytes and the small draft", len(v.Draft(localDraft).Text), v.Draft(boxDraft).Text, len(fits.Text))
	}
}

func TestDraftsAtSixteenMiBSaveAndOneByteMoreStaysUnsaved(t *testing.T) {
	dir := t.TempDir()
	keys := textBudgetKeys()
	overhead := len(draftBody(keys[0], ""))
	full, slack := draftFileLimit-overhead, 4096
	last := len(keys) - 1
	texts := make([]string, len(keys))
	for i := range texts {
		texts[i] = strings.Repeat("x", full)
	}
	texts[last-1] = strings.Repeat("x", full-slack)
	texts[last] = strings.Repeat("x", slack-overhead)
	want := append(slices.Repeat([]int{full}, last-1), full-slack, slack-overhead)
	var atLimitView, overView *View
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			putTexts(p, keys, texts, 1)
			atLimitView = settled(p)
		})
	})
	sizes := textSizes(t, dir, keys)
	if got := unsavedTexts(atLimitView, keys); len(got) != 0 || !slices.Equal(sizes, want) {
		t.Fatalf("drafts that fill exactly 16 MiB stayed unsaved %v and restored as %d bytes, want none unsaved and %d bytes", got, sizes, want)
	}
	over := Draft{Text: strings.Repeat("x", slack+1-overhead)}
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			p.owner.Submit(PutDraft{Key: keys[last], Draft: over})
			overView = settled(p)
		})
	})
	if got := unsavedTexts(overView, keys); !slices.Equal(got, []int{last}) || !keptUnsaved(overView, keys[last], over) {
		t.Fatalf("one byte over left drafts %v unsaved with %d bytes in memory, want only draft %d unsaved with all of its bytes kept", got, len(overView.Draft(keys[last]).Text), last)
	}
	if got := textSizes(t, dir, keys); !slices.Equal(got, want) {
		t.Fatalf("after a restart the drafts hold %d bytes, want every last saved size: %d", got, want)
	}
}

func TestBlobBudgetCountsEachImageOnceAndRefusesOneByteOver(t *testing.T) {
	dir := t.TempDir()
	raw := imageBytes(blobBudget, 7)
	large := imageAttachment("large", "large.png", raw)
	tiny := Draft{Text: "one byte over", Attachments: []Attachment{imageAttachment("tiny", "tiny.png", imageBytes(1, 9))}}
	want := map[DraftKey]Draft{
		localDraft:  {Text: "at the limit", Attachments: []Attachment{large}},
		otherWindow: {Text: "shares the large image", Attachments: []Attachment{large}},
	}
	var atLimitView, overView, sharedView *View
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			putDrafts(p, map[DraftKey]Draft{localDraft: want[localDraft]}, 1)
			atLimitView = settled(p)
			putDrafts(p, map[DraftKey]Draft{otherWindow: tiny}, 1)
			overView = settled(p)
			if got := stateBlobs(t, dir); !slices.Equal(got, []string{blobName(raw)}) {
				t.Fatalf("after refusing one byte over the directory holds blobs %q, want only the 64 MiB blob", got)
			}
			putDrafts(p, map[DraftKey]Draft{otherWindow: want[otherWindow]}, 2)
			sharedView = settled(p)
		})
	})
	if atLimitView.Unsaved(localDraft) {
		t.Fatal("a 64 MiB blob at the limit left its draft unsaved")
	}
	if !keptUnsaved(overView, otherWindow, tiny) || overView.Unsaved(localDraft) {
		t.Fatalf("one byte over reads unsaved %v for the new draft and %v for the saved one, want the new draft complete in memory and unsaved", overView.Unsaved(otherWindow), overView.Unsaved(localDraft))
	}
	expectBlob(t, dir, raw)
	v, sent := restoredView(t, dir)
	if sent != 0 {
		t.Fatalf("restoring a shared blob dispatched %d calls or connections", sent)
	}
	if sharedView.Unsaved(localDraft) || sharedView.Unsaved(otherWindow) {
		t.Fatalf("sharing a stored blob left the drafts unsaved (%v, %v)", sharedView.Unsaved(otherWindow), sharedView.Unsaved(localDraft))
	}
	if got := draftsOf(v, localDraft, otherWindow); !sameDrafts(got, want) {
		t.Fatalf("after a restart the drafts read %+v with notices %q, want %+v", got, noticeTexts(v), want)
	}
	expectNotices(t, v)
}
