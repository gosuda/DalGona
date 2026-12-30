package state

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
)

var (
	boxThread   = ThreadKey{Endpoint: "box", Thread: "t9"}
	boxDraft    = DraftKey{Endpoint: "box", Window: "w2", Thread: "t9"}
	otherWindow = DraftKey{Endpoint: "local", Window: "w2", Thread: "t1"}
	savedDrafts = map[DraftKey]Draft{
		localDraft:  {Text: "unsent plan", Attachments: []Attachment{{ID: "a1", Kind: AttachmentText, Name: "notes.txt", Text: "context"}}},
		boxDraft:    {Text: "box draft"},
		otherWindow: {Text: "same thread in another window"},
	}
)

func saveSession(t *testing.T, dir string) {
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
			p.owner.Submit(OpenView{Window: "w2", Thread: boxThread})
			p.owner.Submit(OpenView{Window: "w2", Thread: localThread})
			for key, d := range savedDrafts {
				d.Revision = 4
				p.owner.Submit(PutDraft{Key: key, Draft: d})
			}
			synctest.Wait()
		})
	})
}

func restoredView(t *testing.T, dir string) (*View, int) {
	var v *View
	sent := 0
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			v = settled(p)
			p.mu.Lock()
			sent = len(p.log) + p.connects["local"] + p.connects["box"]
			p.mu.Unlock()
		})
	})
	return v, sent
}

func draftsOf(v *View, keys ...DraftKey) map[DraftKey]Draft {
	out := map[DraftKey]Draft{}
	for _, key := range keys {
		if d := v.Draft(key); !d.empty() {
			out[key] = Draft{Text: d.Text, Attachments: d.Attachments}
		}
	}
	return out
}

func sameDrafts(a, b map[DraftKey]Draft) bool {
	return maps.EqualFunc(a, b, func(x, y Draft) bool {
		return x.Text == y.Text && slices.Equal(x.Attachments, y.Attachments)
	})
}

func sameWindows(a, b []WindowView) bool {
	return slices.EqualFunc(a, b, func(x, y WindowView) bool { return x.ID == y.ID && slices.Equal(x.Threads, y.Threads) })
}

func TestSameLengthBlobCorruptionIsRepairedBeforeSaveAcknowledgment(t *testing.T) {
	dir := t.TempDir()
	payload := "12345678"
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			attachment := Attachment{ID: "a", Kind: AttachmentText, Name: "note.txt", Text: payload}
			p.owner.Submit(PutDraft{Key: localDraft, Draft: Draft{Text: "first", Attachments: []Attachment{attachment}, Revision: 1}})
			settled(p)
			name := blobFile([]byte(payload))
			mustWrite(t, filepath.Join(dir, name), "87654321")
			p.owner.Submit(PutDraft{Key: localDraft, Draft: Draft{Text: "edited", Attachments: []Attachment{attachment}, Revision: 2}})
			v := settled(p)
			if v.Unsaved(localDraft) {
				t.Fatal("edited draft remained unsaved after its save was acknowledged")
			}
			if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(got) != payload {
				t.Fatalf("blob after save = %q (%v), want original payload %q", got, err, payload)
			}
		})
	})
	v, _ := restoredView(t, dir)
	if got := v.Draft(localDraft); got.Text != "edited" || len(got.Attachments) != 1 || got.Attachments[0].Text != payload {
		t.Fatalf("restored draft = %+v, want edited text and original attachment payload", got)
	}
}

func TestRestoreRecreatesWindowsAndDraftsWithoutSendingAnything(t *testing.T) {
	dir := t.TempDir()
	saveSession(t, dir)
	v, sent := restoredView(t, dir)
	want := []WindowView{{ID: "w1", Threads: []ThreadKey{localThread}}, {ID: "w2", Threads: []ThreadKey{boxThread, localThread}}}
	if !sameWindows(v.Windows(), want) || sent != 0 {
		t.Fatalf("restored windows %+v after %d sends, want %+v and none", v.Windows(), sent, want)
	}
	if got := draftsOf(v, localDraft, boxDraft, otherWindow); !sameDrafts(got, savedDrafts) {
		t.Fatalf("restored drafts %+v, want %+v", got, savedDrafts)
	}
	tv, ok := v.Thread(boxThread)
	if !ok || tv.Live || tv.Offline {
		t.Fatalf("a restored remote thread reads %+v, want an idle reference", tv)
	}
}

func TestRestoreSetsADamagedDraftAsideAndIgnoresAnInterruptedWrite(t *testing.T) {
	dir := t.TempDir()
	saveSession(t, dir)
	damaged := `{"endpoint":"win`
	mustWrite(t, filepath.Join(dir, draftFile(boxDraft)), damaged)
	mustWrite(t, filepath.Join(dir, "."+manifestName+"-interrupted"), `{"version":1,"windows":[`)
	v, sent := restoredView(t, dir)
	wantDrafts := maps.Clone(savedDrafts)
	delete(wantDrafts, boxDraft)
	got := draftsOf(v, localDraft, boxDraft, otherWindow)
	if !sameDrafts(got, wantDrafts) || len(v.Windows()) != 2 || sent != 0 {
		t.Fatalf("after damage: drafts %+v windows %+v sends %d", got, v.Windows(), sent)
	}
	expectSetAside(t, v, 1, dir)
	expectKept(t, dir, draftFile(boxDraft))
	if got, err := os.ReadFile(filepath.Join(dir, setAsideDir, draftFile(boxDraft))); err != nil || string(got) != damaged {
		t.Fatalf("the set-aside file reads %q (%v), want the damaged bytes", got, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "."+manifestName+"-interrupted")); err != nil {
		t.Fatalf("a fresh interrupted write was removed: %v", err)
	}
}

func TestRestoreOfAnUnreadableManifestStartsEmptyAndSaysSo(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, manifestName), []byte(`{"version":9,"windows":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	v, sent := restoredView(t, dir)
	if notices := noticeTexts(v); len(v.Windows()) != 0 || sent != 0 || len(notices) != 1 || !strings.Contains(notices[0], "unknown format") {
		t.Fatalf("windows %+v sends %d notices %q", v.Windows(), sent, notices)
	}
}

func TestDraftsBeyondTheSizeLimitStayInMemoryMarkedUnsaved(t *testing.T) {
	dir := t.TempDir()
	huge := Draft{Text: strings.Repeat("x", draftFileLimit), Revision: 1}
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			p.owner.Submit(PutDraft{Key: localDraft, Draft: huge})
			p.owner.Submit(PutDraft{Key: boxDraft, Draft: Draft{Text: "small", Revision: 1}})
			v := settled(p)
			if !v.Unsaved(localDraft) || v.Unsaved(boxDraft) || v.Draft(localDraft).Text != huge.Text {
				t.Fatalf("unsaved local %v box %v, draft kept %v", v.Unsaved(localDraft), v.Unsaved(boxDraft), v.Draft(localDraft).Text == huge.Text)
			}
		})
	})
	v, _ := restoredView(t, dir)
	if v.Draft(localDraft).Text != "" || v.Draft(boxDraft).Text != "small" {
		t.Fatalf("restored oversized %d bytes and small %q", len(v.Draft(localDraft).Text), v.Draft(boxDraft).Text)
	}
}

func TestWindowDraftsListsOnlyThatWindowsUnsentContent(t *testing.T) {
	typed := DraftKey{Endpoint: "local", Window: "w1", Thread: "a"}
	attached := DraftKey{Endpoint: "box", Window: "w1", Thread: "a"}
	cleared := DraftKey{Endpoint: "local", Window: "w1", Thread: "e"}
	queued := DraftKey{Endpoint: "local", Window: "w1", Thread: "q"}
	elsewhere := DraftKey{Endpoint: "local", Window: "w2", Thread: "a"}
	v := Snapshot{
		Drafts: map[DraftKey]Draft{
			typed: {Text: "x"}, attached: {Attachments: []Attachment{{ID: "i", Kind: AttachmentImage}}},
			cleared: {Revision: 3}, elsewhere: {Text: "y"},
		},
		FollowUps: map[DraftKey][]FollowUp{queued: {{ID: 1, Text: "later"}}, cleared: {}, elsewhere: {{ID: 2}}},
	}.View()
	want := []DraftKey{attached, typed, queued}
	if got := v.WindowDrafts("w1"); !slices.Equal(got, want) {
		t.Fatalf("window drafts %+v, want %+v", got, want)
	}
	if got := v.WindowDrafts("w3"); len(got) != 0 {
		t.Fatalf("a window without drafts lists %+v", got)
	}
}

func TestWindowFrameSurvivesARestartAndABadSavedFrameIsDropped(t *testing.T) {
	dir := t.TempDir()
	frame := WindowFrame{Width: 900, Height: 700, X: -40, Y: 60, Placed: true, Maximized: true}
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
			p.owner.Submit(OpenView{Window: "w2", Thread: boxThread})
			p.owner.Submit(PlaceWindow{Window: "w1", Frame: frame})
			synctest.Wait()
		})
	})
	saved, err := os.ReadFile(filepath.Join(dir, manifestName))
	wire := `{"id":"w1","threads":[{"endpoint":"local","thread":"t1"}],"frame":{"width":900,"height":700,"x":-40,"y":60,"placed":true,"maximized":true}},{"id":"w2","threads":[{"endpoint":"box","thread":"t9"}]}`
	if err != nil || !strings.Contains(string(saved), wire) {
		t.Fatalf("the manifest reads %s (%v), want windows %s", saved, err, wire)
	}
	v, _ := restoredView(t, dir)
	if ws := v.Windows(); len(ws) != 2 || ws[0].Frame != frame || ws[1].Frame != (WindowFrame{}) {
		t.Fatalf("restored windows %+v, want %+v on w1 and no frame on w2", ws, frame)
	}
	expectBadFramesDropped(t, dir)
}

func expectBadFramesDropped(t *testing.T, dir string) {
	t.Helper()
	for _, bad := range []string{
		`{"width":0,"height":700}`,
		`{"width":900,"height":-1}`,
		`{"width":40000,"height":700}`,
		`{"width":900,"height":700,"x":-40000,"placed":true}`,
		`{"width":900,"height":700,"drawerWidth":-10}`,
		`{"width":900,"height":700,"drawerWidth":40000}`,
	} {
		manifest := `{"version":1,"endpoints":["local"],"windows":[{"id":"w1","threads":[{"endpoint":"local","thread":"t1"}],"frame":` + bad + `}],"drafts":[]}`
		if err := os.WriteFile(filepath.Join(dir, manifestName), []byte(manifest), 0o600); err != nil {
			t.Fatal(err)
		}
		v, _ := restoredView(t, dir)
		if ws := v.Windows(); len(ws) != 1 || ws[0].Frame != (WindowFrame{}) || !slices.Equal(ws[0].Threads, []ThreadKey{localThread}) {
			t.Fatalf("frame %s restored as %+v, want the window without a frame", bad, ws)
		}
	}
}

func TestWindowFramePersistsDrawerWidthWithoutDrawerOpenState(t *testing.T) {
	dir := t.TempDir()
	frame := WindowFrame{Width: 1280, Height: 820, DrawerWidth: 512}
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
			p.owner.Submit(PlaceWindow{Window: "w1", Frame: frame})
			synctest.Wait()
		})
	})
	saved, err := os.ReadFile(filepath.Join(dir, manifestName))
	if err != nil || !strings.Contains(string(saved), `"drawerWidth":512`) {
		t.Fatalf("manifest reads %s (%v), want drawerWidth 512", saved, err)
	}
	v, _ := restoredView(t, dir)
	if ws := v.Windows(); len(ws) != 1 || ws[0].Frame != frame {
		t.Fatalf("restored windows %+v, want frame %+v", ws, frame)
	}
}

func TestClosingAWindowForgetsItsFrame(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		frame := WindowFrame{Width: 640, Height: 480}
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		p.owner.Submit(PlaceWindow{Window: "w1", Frame: frame})
		if ws := settled(p).Windows(); len(ws) != 1 || ws[0].Frame != frame {
			t.Fatalf("placed windows %+v, want frame %+v", ws, frame)
		}
		p.owner.Submit(CloseWindow{Window: "w1"})
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		if ws := settled(p).Windows(); len(ws) != 1 || ws[0].Frame != (WindowFrame{}) {
			t.Fatalf("a reopened window id kept %+v", ws)
		}
	})
}

const ownerLock = "owner.lock"

func mustWrite(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func draftBody(key DraftKey, text string) string {
	return fmt.Sprintf(`{"endpoint":%q,"window":%q,"thread":%q,"text":%q,"attachments":[]}`, key.Endpoint, key.Window, key.Thread, text)
}

func padded(body string, size int) string {
	return body + strings.Repeat(" ", size-len(body))
}

func TestRestoreShowsOneNoticeForEveryDamagedDraft(t *testing.T) {
	dir := t.TempDir()
	saveSession(t, dir)
	for key := range savedDrafts {
		mustWrite(t, filepath.Join(dir, draftFile(key)), `{"endpoint":`)
	}
	v, sent := restoredView(t, dir)
	if got := draftsOf(v, localDraft, boxDraft, otherWindow); len(got) != 0 || sent != 0 {
		t.Fatalf("three damaged drafts restored %+v after %d sends, want none and none", got, sent)
	}
	if notices := noticeTexts(v); len(notices) != 1 || !strings.Contains(notices[0], "3 saved files") {
		t.Fatalf("notices %q, want one that counts three files", notices)
	}
	expectKept(t, dir, draftFile(localDraft), draftFile(boxDraft), draftFile(otherWindow))
}

type referenceLimits struct {
	name                     string
	views, endpoints, drafts int
	size                     int
	refusal                  string
}

func writeReferenceManifest(t *testing.T, dir string, c referenceLimits) {
	t.Helper()
	var views, endpoints, drafts []string
	for i := range c.views {
		views = append(views, fmt.Sprintf(`{"endpoint":"e%d","thread":"t%d"}`, i/8, i))
	}
	for i := range c.endpoints {
		endpoints = append(endpoints, fmt.Sprintf(`"e%d"`, i))
	}
	for i := range c.drafts {
		key := DraftKey{Endpoint: "e0", Window: "w1", Thread: fmt.Sprintf("d%d", i)}
		mustWrite(t, filepath.Join(dir, draftFile(key)), draftBody(key, "kept"))
		drafts = append(drafts, fmt.Sprintf(`{"endpoint":"e0","window":"w1","thread":"d%d","file":%q}`, i, draftFile(key)))
	}
	body := fmt.Sprintf(`{"version":1,"endpoints":[%s],"windows":[{"id":"w1","threads":[%s]}],"drafts":[%s]}`, strings.Join(endpoints, ","), strings.Join(views, ","), strings.Join(drafts, ","))
	if c.size > 0 {
		body = padded(body, c.size)
	}
	mustWrite(t, filepath.Join(dir, manifestName), body)
}

func restoredReferences(v *View, drafts int) (shown, kept int) {
	for _, w := range v.Windows() {
		shown += len(w.Threads)
	}
	for i := range drafts {
		if v.Draft(DraftKey{Endpoint: "e0", Window: "w1", Thread: fmt.Sprintf("d%d", i)}).Text == "kept" {
			kept++
		}
	}
	return shown, kept
}

func expectReferencesRefused(t *testing.T, v *View, sent int, c referenceLimits) {
	t.Helper()
	shown, kept := restoredReferences(v, c.drafts)
	notices := noticeTexts(v)
	if shown != min(1, c.drafts) || kept != c.drafts || sent != 0 || len(notices) != 1 || !strings.Contains(notices[0], c.refusal) {
		t.Fatalf("restored %d views and %d drafts after %d sends with notices %q, want %d views, %d drafts and one notice with %q", shown, kept, sent, notices, min(1, c.drafts), c.drafts, c.refusal)
	}
}

func expectReferencesRestored(t *testing.T, v *View, sent int, c referenceLimits) {
	t.Helper()
	shown, kept := restoredReferences(v, c.drafts)
	notices := noticeTexts(v)
	if shown != c.views || kept != c.drafts || sent != 0 || len(notices) != 0 {
		t.Fatalf("restored %d views and %d drafts after %d sends with notices %q, want %d, %d, none, none", shown, kept, sent, notices, c.views, c.drafts)
	}
}

func TestRestoreHoldsTheManifestToItsReferenceLimits(t *testing.T) {
	cases := []referenceLimits{
		{"at every limit", 32, 32, 64, 0, ""},
		{"33 thread references", 33, 1, 0, 0, "more references than the limits allow"},
		{"33 endpoint references", 1, 33, 0, 0, "more references than the limits allow"},
		{"65 draft references", 1, 1, 65, 0, "more references than the limits allow"},
		{"1 MiB", 1, 1, 0, 1 << 20, ""},
		{"1 MiB and one byte", 1, 1, 0, 1<<20 + 1, "restore.json exceeds 1048576 bytes"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			writeReferenceManifest(t, dir, c)
			v, sent := restoredView(t, dir)
			if c.refusal != "" {
				expectReferencesRefused(t, v, sent, c)
				return
			}
			expectReferencesRestored(t, v, sent, c)
		})
	}
}

func moveBoxReference(t *testing.T, dir string) {
	t.Helper()
	boxFile := draftFile(boxDraft)
	saved, err := os.ReadFile(filepath.Join(dir, manifestName))
	if err != nil || strings.Count(string(saved), boxFile) != 1 {
		t.Fatalf("the manifest %s (%v) does not name %s once", saved, err, boxFile)
	}
	mustWrite(t, filepath.Join(dir, manifestName), strings.Replace(string(saved), boxFile, "00000000000000000000000000000000.draft", 1))
	mustWrite(t, filepath.Join(dir, "00000000000000000000000000000000.draft"), draftBody(boxDraft, "moved"))
}

func TestRestoreSetsAsideADraftFileThatCannotBeRead(t *testing.T) {
	boxFile := draftFile(boxDraft)
	cases := []struct {
		name   string
		damage func(t *testing.T, dir string)
		text   string
	}{
		{"the file holds another key", func(t *testing.T, dir string) {
			mustWrite(t, filepath.Join(dir, boxFile), draftBody(otherWindow, "stolen"))
		}, ""},
		{"the manifest names another draft's file", moveBoxReference, "box draft"},
		{"1 MiB and one byte", func(t *testing.T, dir string) {
			mustWrite(t, filepath.Join(dir, boxFile), padded(draftBody(boxDraft, "fits"), 1<<20)+" ")
		}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			saveSession(t, dir)
			c.damage(t, dir)
			v, sent := restoredView(t, dir)
			others := draftsOf(v, localDraft, otherWindow)
			if v.Draft(boxDraft).Text != c.text || len(others) != 2 || others[otherWindow].Text != "same thread in another window" || len(v.Windows()) != 2 || sent != 0 {
				t.Fatalf("restored box draft %q beside %+v in windows %+v after %d sends, want %q and the two other drafts untouched", v.Draft(boxDraft).Text, others, v.Windows(), sent, c.text)
			}
			expectSetAside(t, v, 1, dir)
		})
	}
}

func TestRestoreReadsADraftFileOfExactlyOneMiB(t *testing.T) {
	dir := t.TempDir()
	saveSession(t, dir)
	mustWrite(t, filepath.Join(dir, draftFile(boxDraft)), padded(draftBody(boxDraft, "fits"), 1<<20))
	v, sent := restoredView(t, dir)
	if v.Draft(boxDraft).Text != "fits" || sent != 0 {
		t.Fatalf("a draft file of 1 MiB restored %q after %d sends, want its text and none", v.Draft(boxDraft).Text, sent)
	}
	expectNotices(t, v)
}

func stateFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, entry := range entries {
		if runtime.GOOS == "windows" {
			out = append(out, entry.Name())
			continue
		}
		info, err := entry.Info()
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%s %04o", entry.Name(), info.Mode().Perm()))
	}
	return out
}

func private(names ...string) []string {
	out := make([]string, 0, len(names))
	for _, name := range names {
		if runtime.GOOS == "windows" {
			out = append(out, name)
			continue
		}
		out = append(out, name+" 0600")
	}
	slices.Sort(out)
	return out
}

func expectPrivateDir(t *testing.T, dir string) {
	t.Helper()
	info, err := os.Stat(dir)
	if runtime.GOOS == "windows" {
		if err != nil || !info.IsDir() {
			t.Fatalf("the state directory status = %v (%v), want directory", info, err)
		}
		return
	}
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("the state directory has mode %v (%v), want 0700", info, err)
	}
}

func mustRemove(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

func blockManifest(t *testing.T, dir string) {
	t.Helper()
	mustRemove(t, filepath.Join(dir, manifestName))
	if err := os.Mkdir(filepath.Join(dir, manifestName), 0o700); err != nil {
		t.Fatal(err)
	}
}

func expectManifestRefs(t *testing.T, dir, local, other, dropped string) {
	t.Helper()
	saved, err := os.ReadFile(filepath.Join(dir, manifestName))
	if err != nil || !strings.Contains(string(saved), other) || !strings.Contains(string(saved), local) || strings.Contains(string(saved), dropped) {
		t.Fatalf("the manifest reads %s (%v), want references to %s and %s only", saved, err, local, other)
	}
}

func expectManifestDraft(t *testing.T, v *View, want Draft, unsaved bool) {
	t.Helper()
	got := v.Draft(localDraft)
	if got.Text != want.Text || !slices.Equal(got.Attachments, want.Attachments) || v.Unsaved(localDraft) != unsaved {
		t.Fatalf("local draft %+v, unsaved %v; want %+v, unsaved %v", got, v.Unsaved(localDraft), want, unsaved)
	}
}

func expectManifestRestart(t *testing.T, dir string, want Draft) {
	t.Helper()
	v, sent := restoredView(t, dir)
	if sent != 0 {
		t.Fatalf("restoring the draft dispatched %d calls or connections", sent)
	}
	expectManifestDraft(t, v, want, false)
}

func TestDraftManifestFailureKeepsWrittenDraftUnsavedUntilRetry(t *testing.T) {
	dir := t.TempDir()
	want := savedDrafts[localDraft]
	want.Revision = 1
	var failed, retried *View
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			p.owner.Submit(PutDraft{Key: boxDraft, Draft: Draft{Text: "seed", Revision: 1}})
			synctest.Wait()
			blockManifest(t, dir)
			p.owner.Submit(PutDraft{Key: localDraft, Draft: want})
			failed = settled(p)
			data, err := os.ReadFile(filepath.Join(dir, draftFile(localDraft)))
			blob, blobErr := os.ReadFile(filepath.Join(dir, blobFile([]byte(want.Attachments[0].Text))))
			if err != nil || !strings.Contains(string(data), want.Text) || blobErr != nil || string(blob) != want.Attachments[0].Text {
				t.Errorf("before the manifest retry, draft bytes %q (%v) and blob %q (%v), want text and attachment", data, err, blob, blobErr)
			}
			mustRemove(t, filepath.Join(dir, manifestName))
			p.owner.Submit(PutDraft{Key: boxDraft, Draft: Draft{Text: "retry", Revision: 2}})
			retried = settled(p)
		})
	})
	expectSaveFailureNotices(t, failed)
	expectManifestDraft(t, failed, want, true)
	expectManifestDraft(t, retried, want, false)
	expectManifestRestart(t, dir, want)
}

func TestDraftManifestCleanupFailureWarnsWithoutMarkingCommittedDraftUnsaved(t *testing.T) {
	dir := t.TempDir()
	want := savedDrafts[localDraft]
	want.Revision = 1
	var saved *View
	synctest.Test(t, func(t *testing.T) {
		orphan := filepath.Join(dir, blobName(imageBytes(16, 7)))
		mustWrite(t, orphan, string(imageBytes(16, 7)))
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			synctest.Wait()
			mustRemove(t, orphan)
			if err := os.MkdirAll(filepath.Join(orphan, "keep"), 0o700); err != nil {
				t.Error(err)
			}
			p.owner.Submit(PutDraft{Key: localDraft, Draft: want})
			saved = settled(p)
		})
	})
	expectManifestDraft(t, saved, want, false)
	notices := noticeTexts(saved)
	if !slices.ContainsFunc(notices, func(text string) bool { return strings.TrimSpace(text) != "" }) {
		t.Fatal("orphan removal failed without a warning")
	}
	for _, notice := range notices {
		if strings.Contains(notice, "Could not save open windows and drafts") {
			t.Fatalf("cleanup reported a failed save: %q", notice)
		}
	}
	expectManifestRestart(t, dir, want)
}

func manifestReply(t *testing.T, o *Owner) message {
	t.Helper()
	synctest.Wait()
	select {
	case msg := <-o.inbox:
		return msg
	default:
		t.Fatal("persistence did not acknowledge the queued draft")
		return nil
	}
}

func TestDraftManifestLateAcknowledgementCannotClearANewerEdit(t *testing.T) {
	saved := savedDrafts[localDraft]
	saved.Revision = 1
	for _, tc := range []struct {
		name string
		edit func(d *Draft)
	}{
		{"newer revision with the same content", func(d *Draft) { d.Revision = 2 }},
		{"changed text at the same revision", func(d *Draft) { d.Text += " and more" }},
		{"changed attachments at the same revision", func(d *Draft) { d.Attachments = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			newer := saved
			tc.edit(&newer)
			synctest.Test(t, func(t *testing.T) {
				o := New(func() {}, dir)
				defer o.shutdown()
				o.handle(PutDraft{Key: localDraft, Draft: saved})
				o.publish()
				expectManifestDraft(t, o.View(), saved, true)
				_, written := loadRestore(dir)
				o.saving.Go(func() { o.persist(written) })
				old := manifestReply(t, o)

				o.handle(PutDraft{Key: localDraft, Draft: newer})
				o.handle(old)
				expectManifestDraft(t, o.machine.view(), newer, true)
				o.publish()
				expectManifestDraft(t, o.View(), newer, true)
				o.handle(manifestReply(t, o))
				o.publish()
				expectManifestDraft(t, o.View(), newer, false)
			})
			expectManifestRestart(t, dir, newer)
		})
	}
}

func TestDraftRecreatedAfterItsWindowClosedStaysUnsavedUntilItsOwnManifest(t *testing.T) {
	dir := t.TempDir()
	draft := savedDrafts[localDraft]
	draft.Revision = 1
	synctest.Test(t, func(t *testing.T) {
		o := New(func() {}, dir)
		defer o.shutdown()
		o.handle(PutDraft{Key: localDraft, Draft: draft})
		o.publish()
		_, written := loadRestore(dir)
		o.saving.Go(func() { o.persist(written) })
		withDraft := manifestReply(t, o)

		o.handle(CloseWindow{Window: localDraft.Window})
		o.publish()
		withoutDraft := manifestReply(t, o)

		o.handle(PutDraft{Key: localDraft, Draft: draft})
		o.handle(withDraft)
		o.handle(withoutDraft)
		expectManifestDraft(t, o.machine.view(), draft, true)
		o.publish()
		o.handle(manifestReply(t, o))
		o.publish()
		expectManifestDraft(t, o.View(), draft, false)
	})
	expectManifestRestart(t, dir, draft)
}

func TestRestoreFilesArePrivateAndDraftsAreWrittenBeforeTheManifestAndOrphansRemovedBeforeIt(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	local, box, other := draftFile(localDraft), draftFile(boxDraft), draftFile(otherWindow)
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			p.owner.Submit(PutDraft{Key: localDraft, Draft: Draft{Text: "keep", Revision: 1}})
			p.owner.Submit(PutDraft{Key: boxDraft, Draft: Draft{Text: "drop", Revision: 1}})
			synctest.Wait()
			expectPrivateDir(t, dir)
			if got, want := stateFiles(t, dir), private(ownerLock, manifestName, local, box); !slices.Equal(got, want) {
				t.Fatalf("after the first save the directory holds %q, want %q", got, want)
			}
			blockManifest(t, dir)
			p.owner.Submit(PutDraft{Key: boxDraft, Draft: Draft{Revision: 2}})
			p.owner.Submit(PutDraft{Key: otherWindow, Draft: Draft{Text: "new", Revision: 1}})
			v := settled(p)
			blocked := manifestName
			if runtime.GOOS != "windows" {
				blocked += " 0700"
			}
			want := append(private(ownerLock, local, other), blocked)
			slices.Sort(want)
			if got := stateFiles(t, dir); !slices.Equal(got, want) {
				t.Fatalf("after a failed manifest write the directory holds %q, want the new draft, no discarded draft and no temporary file: %q", got, want)
			}
			expectSaveFailureNotices(t, v)
			mustRemove(t, filepath.Join(dir, manifestName))
			p.owner.Submit(PutDraft{Key: localDraft, Draft: Draft{Text: "keep more", Revision: 2}})
			synctest.Wait()
			if got, want := stateFiles(t, dir), private(ownerLock, manifestName, local, other); !slices.Equal(got, want) {
				t.Fatalf("after the manifest write the directory holds %q, want %q without the unreferenced draft", got, want)
			}
			expectManifestRefs(t, dir, local, other, box)
		})
	})
}

func expectSaveFailureNotices(t *testing.T, v *View) {
	t.Helper()
	notices := noticeTexts(v)
	if len(notices) < 1 || len(notices) > 2 {
		t.Fatalf("a failed manifest write showed %q", notices)
	}
	for _, notice := range notices {
		if !strings.Contains(notice, "Could not save open windows and drafts") {
			t.Fatalf("a failed manifest write showed %q", notices)
		}
	}
}
