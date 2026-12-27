package state

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
)

const (
	restoreVersion   = 1
	manifestName     = "restore.json"
	draftSuffix      = ".draft"
	blobSuffix       = ".blob"
	manifestLimit    = 1 << 20
	endpointRefLimit = 32
	threadRefLimit   = 32
	draftRefLimit    = 64
	draftFileLimit   = 1 << 20
	draftBudget      = 16 << 20
	attachmentBudget = 64 << 20
	frameExtent      = 1 << 15
)

type (
	draftDigest  [sha256.Size]byte
	restoreImage struct {
		windows map[WindowID][]ThreadKey
		frames  map[WindowID]WindowFrame
		drafts  map[DraftKey]Draft
	}
	restoredMsg struct {
		windows  []manifestWindow
		drafts   map[DraftKey]Draft
		problems []string
	}
	savedMsg struct {
		manifestCommitted bool
		committed         map[DraftKey]uint64
		saveErr           error
		cleanupErr        error
	}
	manifest struct {
		Version   int              `json:"version"`
		Endpoints []string         `json:"endpoints"`
		Windows   []manifestWindow `json:"windows"`
		Drafts    []manifestDraft  `json:"drafts"`
	}
	manifestWindow struct {
		ID      string         `json:"id"`
		Threads []manifestView `json:"threads"`
		Frame   WindowFrame    `json:"frame,omitzero"`
	}
	manifestView struct {
		Endpoint string `json:"endpoint"`
		Thread   string `json:"thread"`
	}
	manifestDraft struct {
		Endpoint string `json:"endpoint"`
		Window   string `json:"window"`
		Thread   string `json:"thread"`
		File     string `json:"file"`
	}
	savedDraft struct {
		Endpoint    string            `json:"endpoint"`
		Window      string            `json:"window"`
		Thread      string            `json:"thread"`
		Text        string            `json:"text"`
		Attachments []savedAttachment `json:"attachments"`
	}
	savedAttachment struct {
		ID    string `json:"id"`
		Kind  uint8  `json:"kind"`
		Name  string `json:"name"`
		Media string `json:"media,omitzero"`
		Blob  string `json:"blob,omitzero"`
		Text  string `json:"text,omitzero"`
		URL   string `json:"url,omitzero"`
	}
)

var errRestoreFormat = errors.New("the saved windows use an unknown format")

func (msg restoredMsg) apply(m *machine) {
	for _, w := range msg.windows {
		if w.Frame.valid() {
			m.frames[WindowID(w.ID)] = w.Frame
		}
		for _, v := range w.Threads {
			m.watch(m.endpoint(client.EndpointID(v.Endpoint)), WindowID(w.ID), ThreadKey{Endpoint: client.EndpointID(v.Endpoint), Thread: v.Thread})
		}
	}
	for key, d := range msg.drafts {
		m.drafts[key] = d
		m.committed[key] = d.Revision
	}
	for _, problem := range msg.problems {
		m.notify(Notice{Text: problem})
	}
}

func (msg savedMsg) apply(m *machine) {
	if msg.manifestCommitted {
		m.committed = maps.Clone(msg.committed)
		if m.committed == nil {
			m.committed = map[DraftKey]uint64{}
		}
	}
	if msg.saveErr != nil {
		m.notify(Notice{Text: messages.EndpointWindowsSaveFailed(msg.saveErr)})
	}
	if msg.cleanupErr != nil {
		m.notify(Notice{Text: messages.EndpointRestoreCleanupFailed(msg.cleanupErr)})
	}
}

func (m *machine) restoreImage() restoreImage {
	windows := make(map[WindowID][]ThreadKey, len(m.windows))
	for id, keys := range m.windows {
		windows[id] = slices.Clone(keys)
	}
	drafts := maps.Clone(m.drafts)
	maps.DeleteFunc(drafts, func(_ DraftKey, d Draft) bool { return d.empty() })
	return restoreImage{windows: windows, frames: maps.Clone(m.frames), drafts: drafts}
}

func draftFile(key DraftKey) string {
	sum := sha256.Sum256([]byte(string(key.Endpoint) + "\x00" + string(key.Window) + "\x00" + key.Thread))
	return hex.EncodeToString(sum[:16]) + draftSuffix
}

func blobFile(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]) + blobSuffix
}

func validBlobName(name string) bool {
	hexPart, ok := strings.CutSuffix(name, blobSuffix)
	if !ok || len(hexPart) != sha256.Size*2 {
		return false
	}
	for i := range len(hexPart) {
		c := hexPart[i]
		if !isLowerHex(c) {
			return false
		}
	}
	return true
}

func isLowerHex(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')
}

func attachmentPayload(a Attachment) (string, []byte) {
	if a.Kind == AttachmentText {
		return "", []byte(a.Text)
	}
	prefix, encoded, ok := strings.Cut(a.URL, ";base64,")
	if ok && strings.HasPrefix(prefix, "data:") {
		raw, err := base64.StdEncoding.DecodeString(encoded)
		if err == nil && base64.StdEncoding.EncodeToString(raw) == encoded {
			return strings.TrimPrefix(prefix, "data:"), raw
		}
	}
	return "", []byte(a.URL)
}

type blobLoader struct {
	seen      map[string]bool
	remaining int64
}

type draftBlobs struct {
	parent *blobLoader
	added  map[string]bool
	bytes  int64
}

func newBlobLoader() *blobLoader {
	return &blobLoader{seen: map[string]bool{}, remaining: attachmentBudget}
}

func (b *blobLoader) begin() *draftBlobs {
	return &draftBlobs{parent: b, added: map[string]bool{}}
}

func (d *draftBlobs) charge(size int64) error {
	if size > d.parent.remaining-d.bytes {
		return fmt.Errorf("the saved attachments exceed %d MiB", attachmentBudget>>20)
	}
	d.bytes += size
	return nil
}

func (d *draftBlobs) read(dir, name string) ([]byte, error) {
	data, err := readLimited(filepath.Join(dir, name), attachmentBudget)
	if err != nil {
		return nil, err
	}
	if blobFile(data) != name {
		return nil, fmt.Errorf("%w: damaged attachment %s", errRestoreFormat, name)
	}
	if !d.parent.seen[name] && !d.added[name] {
		if err := d.charge(int64(len(data))); err != nil {
			return nil, err
		}
		d.added[name] = true
	}
	return data, nil
}

func (d *draftBlobs) commit() {
	for name := range d.added {
		d.parent.seen[name] = true
	}
	d.parent.remaining -= d.bytes
}

func loadRestore(dir string) (restoredMsg, map[string]draftDigest) {
	written := map[string]draftDigest{}
	msg := restoredMsg{drafts: map[DraftKey]Draft{}}
	if dir == "" {
		return msg, written
	}
	saved, err := readManifest(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return msg, written
	}
	if err != nil {
		msg.problems = append(msg.problems, messages.EndpointWindowsRestoreFailed(err))
		return msg, written
	}
	msg.windows = saved.Windows
	budget := draftBudget
	blobs := newBlobLoader()
	for _, ref := range saved.Drafts {
		staged := blobs.begin()
		d, data, err := readDraft(dir, ref, staged)
		if err == nil && len(data) > budget {
			err = fmt.Errorf("the saved drafts exceed %d MiB", draftBudget>>20)
		}
		if err != nil {
			msg.problems = append(msg.problems, messages.EndpointDraftRestoreFailed(ref.Thread, ref.Endpoint, ref.File, err))
			continue
		}
		budget -= len(data)
		staged.commit()
		msg.drafts[ref.key()] = d
		written[ref.File] = sha256.Sum256(data)
	}
	return msg, written
}

func readManifest(dir string) (manifest, error) {
	data, err := readLimited(filepath.Join(dir, manifestName), manifestLimit)
	if err != nil {
		return manifest{}, err
	}
	var saved manifest
	if err := json.Unmarshal(data, &saved); err != nil {
		return manifest{}, fmt.Errorf("%w: %w", errRestoreFormat, err)
	}
	views := 0
	for _, w := range saved.Windows {
		views += len(w.Threads)
	}
	switch {
	case saved.Version != restoreVersion:
		return manifest{}, fmt.Errorf("%w: version %d", errRestoreFormat, saved.Version)
	case len(saved.Endpoints) > endpointRefLimit, views > threadRefLimit, len(saved.Drafts) > draftRefLimit:
		return manifest{}, fmt.Errorf("%w: more references than the limits allow", errRestoreFormat)
	}
	return saved, nil
}

func (ref manifestDraft) key() DraftKey {
	return DraftKey{Endpoint: client.EndpointID(ref.Endpoint), Window: WindowID(ref.Window), Thread: ref.Thread}
}

func readDraft(dir string, ref manifestDraft, blobs *draftBlobs) (Draft, []byte, error) {
	if ref.File != draftFile(ref.key()) {
		return Draft{}, nil, fmt.Errorf("%w: draft file %q", errRestoreFormat, ref.File)
	}
	data, err := readLimited(filepath.Join(dir, ref.File), draftFileLimit)
	if err != nil {
		return Draft{}, nil, err
	}
	var saved savedDraft
	if err := json.Unmarshal(data, &saved); err != nil {
		return Draft{}, nil, fmt.Errorf("%w: %w", errRestoreFormat, err)
	}
	if saved.Endpoint != ref.Endpoint || saved.Window != ref.Window || saved.Thread != ref.Thread {
		return Draft{}, nil, fmt.Errorf("%w: draft %s belongs to another thread", errRestoreFormat, ref.File)
	}
	d := Draft{Text: saved.Text}
	for _, a := range saved.Attachments {
		restored, err := restoreAttachment(dir, a, blobs)
		if err != nil {
			return Draft{}, nil, err
		}
		d.Attachments = append(d.Attachments, restored)
	}
	return d, data, nil
}

func restoreAttachment(dir string, a savedAttachment, blobs *draftBlobs) (Attachment, error) {
	if a.Blob == "" {
		out := Attachment{ID: a.ID, Kind: AttachmentKind(a.Kind), Name: a.Name, Text: a.Text, URL: a.URL}
		_, payload := attachmentPayload(out)
		if len(payload) > 0 {
			if err := blobs.charge(int64(len(payload))); err != nil {
				return Attachment{}, err
			}
		}
		return out, nil
	}
	if !validBlobName(a.Blob) || a.Text != "" || a.URL != "" {
		return Attachment{}, fmt.Errorf("%w: attachment blob %q", errRestoreFormat, a.Blob)
	}
	raw, err := blobs.read(dir, a.Blob)
	if err != nil {
		return Attachment{}, err
	}
	return decodeAttachmentBlob(a, raw), nil
}

func decodeAttachmentBlob(a savedAttachment, raw []byte) Attachment {
	kind := AttachmentKind(a.Kind)
	if kind == AttachmentText {
		return Attachment{ID: a.ID, Kind: AttachmentText, Name: a.Name, Text: string(raw)}
	}
	url := string(raw)
	if a.Media != "" {
		url = "data:" + a.Media + ";base64," + base64.StdEncoding.EncodeToString(raw)
	}
	return Attachment{ID: a.ID, Kind: kind, Name: a.Name, URL: url}
}

func readLimited(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && int64(len(data)) > limit {
		err = fmt.Errorf("%s exceeds %d bytes", filepath.Base(path), limit)
	}
	return data, err
}

func writeRestore(dir string, img restoreImage, written map[string]draftDigest) savedMsg {
	if dir == "" {
		return savedMsg{}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return savedMsg{saveErr: err}
	}
	saved := manifest{Version: restoreVersion, Windows: manifestWindows(img.windows, img.frames)}
	plan, err := writeDrafts(dir, img.drafts, written, &saved)
	if err != nil {
		return savedMsg{saveErr: err}
	}
	saved.Endpoints = manifestEndpoints(saved)
	data, err := json.Marshal(saved)
	if err != nil {
		return savedMsg{saveErr: err}
	}
	if err := writeAtomic(dir, manifestName, data); err != nil {
		return savedMsg{saveErr: err}
	}
	cleanupErr := removeOrphans(dir, saved, plan.keptBlobs, written)
	return savedMsg{manifestCommitted: true, committed: plan.committed, cleanupErr: cleanupErr}
}

func manifestWindows(windows map[WindowID][]ThreadKey, frames map[WindowID]WindowFrame) []manifestWindow {
	out := []manifestWindow{}
	views := 0
	for _, id := range slices.Sorted(maps.Keys(windows)) {
		w := manifestWindow{ID: string(id), Frame: frames[id]}
		for _, key := range windows[id] {
			if views == threadRefLimit {
				break
			}
			w.Threads = append(w.Threads, manifestView{Endpoint: string(key.Endpoint), Thread: key.Thread})
			views++
		}
		out = append(out, w)
	}
	return out
}

func manifestEndpoints(saved manifest) []string {
	var ids []string
	for _, w := range saved.Windows {
		for _, v := range w.Threads {
			ids = append(ids, v.Endpoint)
		}
	}
	for _, d := range saved.Drafts {
		ids = append(ids, d.Endpoint)
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

func compareDraftKeys(a, b DraftKey) int {
	return cmp.Or(cmp.Compare(a.Endpoint, b.Endpoint), cmp.Compare(a.Window, b.Window), cmp.Compare(a.Thread, b.Thread))
}

type draftWritePlan struct {
	committed map[DraftKey]uint64
	keptBlobs map[string]bool
	draftLeft int
	blobLeft  int64
}

type stagedBlob struct {
	name string
	data []byte
}

type stagedDraft struct {
	draft savedDraft
	blobs []stagedBlob
	bytes int64
	fits  bool
}

type draftWriteContext struct {
	dir     string
	written map[string]draftDigest
	plan    *draftWritePlan
	saved   *manifest
}

func writeDrafts(dir string, drafts map[DraftKey]Draft, written map[string]draftDigest, saved *manifest) (draftWritePlan, error) {
	plan := draftWritePlan{
		committed: map[DraftKey]uint64{},
		keptBlobs: map[string]bool{},
		draftLeft: draftBudget,
		blobLeft:  attachmentBudget,
	}
	ctx := draftWriteContext{dir: dir, written: written, plan: &plan, saved: saved}
	for _, key := range slices.SortedFunc(maps.Keys(drafts), compareDraftKeys) {
		if len(saved.Drafts) == draftRefLimit {
			continue
		}
		if err := persistSingleDraft(&ctx, key, drafts[key]); err != nil {
			return plan, err
		}
	}
	return plan, nil
}

func persistSingleDraft(ctx *draftWriteContext, key DraftKey, d Draft) error {
	staged := stageSavedDraft(key, d, ctx.plan.keptBlobs, ctx.plan.blobLeft)
	if !staged.fits {
		return nil
	}
	data, err := json.Marshal(staged.draft)
	if err != nil {
		return err
	}
	if len(data) > draftFileLimit || len(data) > ctx.plan.draftLeft {
		return nil
	}
	for _, b := range staged.blobs {
		if err := ensureBlob(ctx.dir, b.name, b.data); err != nil {
			return err
		}
	}
	name := draftFile(key)
	if err := ensureDraft(ctx.dir, name, data, ctx.written); err != nil {
		return err
	}
	for _, b := range staged.blobs {
		ctx.plan.keptBlobs[b.name] = true
	}
	ctx.plan.blobLeft -= staged.bytes
	ctx.plan.draftLeft -= len(data)
	ctx.plan.committed[key] = d.Revision
	ctx.saved.Drafts = append(ctx.saved.Drafts, manifestDraft{Endpoint: string(key.Endpoint), Window: string(key.Window), Thread: key.Thread, File: name})
	return nil
}

func stageSavedDraft(key DraftKey, d Draft, kept map[string]bool, blobLeft int64) stagedDraft {
	sd := savedDraft{
		Endpoint: string(key.Endpoint), Window: string(key.Window), Thread: key.Thread,
		Text: d.Text, Attachments: make([]savedAttachment, 0, len(d.Attachments)),
	}
	pending := map[string]bool{}
	var blobs []stagedBlob
	var added int64
	for _, a := range d.Attachments {
		media, payload := attachmentPayload(a)
		if len(payload) == 0 {
			sd.Attachments = append(sd.Attachments, savedAttachment{ID: a.ID, Kind: uint8(a.Kind), Name: a.Name})
			continue
		}
		bname := blobFile(payload)
		if !kept[bname] && !pending[bname] {
			if int64(len(payload)) > blobLeft-added {
				return stagedDraft{}
			}
			pending[bname] = true
			added += int64(len(payload))
			blobs = append(blobs, stagedBlob{name: bname, data: payload})
		}
		sd.Attachments = append(sd.Attachments, savedAttachment{ID: a.ID, Kind: uint8(a.Kind), Name: a.Name, Media: media, Blob: bname})
	}
	return stagedDraft{draft: sd, blobs: blobs, bytes: added, fits: true}
}

func ensureBlob(dir, name string, data []byte) error {
	path := filepath.Join(dir, name)
	info, err := os.Stat(path)
	if err == nil && info.Mode().IsRegular() && info.Size() == int64(len(data)) {
		existing, readErr := os.ReadFile(path)
		if readErr == nil && bytes.Equal(existing, data) {
			return nil
		}
	}
	return writeAtomic(dir, name, data)
}

func ensureDraft(dir, name string, data []byte, written map[string]draftDigest) error {
	sum := sha256.Sum256(data)
	if written[name] == sum {
		if info, err := os.Stat(filepath.Join(dir, name)); err == nil && info.Mode().IsRegular() && info.Size() == int64(len(data)) {
			return nil
		}
	}
	if err := writeAtomic(dir, name, data); err != nil {
		return err
	}
	written[name] = sum
	return nil
}

func writeAtomic(dir, name string, data []byte) error {
	f, err := os.CreateTemp(dir, "."+name+"-*")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(f.Name(), filepath.Join(dir, name))
	}
	if err != nil {
		return errors.Join(err, os.Remove(f.Name()))
	}
	return nil
}

func removeOrphans(dir string, saved manifest, keptBlobs map[string]bool, written map[string]draftDigest) error {
	keptDrafts := map[string]bool{}
	for _, d := range saved.Drafts {
		keptDrafts[d.File] = true
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var errs []error
	for _, entry := range entries {
		name := entry.Name()
		switch {
		case strings.HasSuffix(name, draftSuffix) && !keptDrafts[name]:
			delete(written, name)
			errs = append(errs, os.Remove(filepath.Join(dir, name)))
		case strings.HasSuffix(name, blobSuffix) && !keptBlobs[name]:
			errs = append(errs, os.Remove(filepath.Join(dir, name)))
		}
	}
	return errors.Join(errs...)
}
