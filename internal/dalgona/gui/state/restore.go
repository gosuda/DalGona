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
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
)

const (
	restoreVersion   = 1
	manifestName     = "restore.json"
	draftSuffix      = ".draft"
	draftNameBytes   = 16
	manifestLimit    = 1 << 20
	endpointRefLimit = 32
	threadRefLimit   = 32
	draftRefLimit    = 64
	draftFileLimit   = 1 << 20
	draftBudget      = 16 << 20
	frameExtent      = 1 << 15
	tempFileGrace    = 10 * time.Minute
	setAsideDir      = "unrecovered"
	scanEntryLimit   = 1 << 12
	scanSizeLimit    = manifestLimit + draftBudget + blobBudget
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
		committedDrafts   map[DraftKey]Draft
		omitted           []DraftKey
		saveErr           error
		cleanupErr        error
	}
	manifest struct {
		Version   int              `json:"version"`
		Endpoints []string         `json:"endpoints"`
		Windows   []manifestWindow `json:"windows"`
		Drafts    []manifestDraft  `json:"drafts"`
		Retired   bool             `json:"retired,omitzero"`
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
		Text  string `json:"text,omitzero"`
		URL   string `json:"url,omitzero"`
		Blob  string `json:"blob,omitzero"`
		Size  int64  `json:"size,omitzero"`
		Media string `json:"media,omitzero"`
	}
	stagedDraft struct {
		key      DraftKey
		draft    Draft
		revision uint64
		data     []byte
		sum      draftDigest
		cost     draftCost
		images   []stagedImage
	}
	draftStore struct {
		known      map[string]draftDigest
		held       map[DraftKey]draftCost
		unread     bool
		keepImages bool
	}
	savePlan struct {
		dir             string
		store           *draftStore
		ledger          *saveLedger
		held            map[DraftKey]draftCost
		windows         []manifestWindow
		writes          []stagedDraft
		images          map[string]stagedImage
		omitted         []DraftKey
		listed          map[DraftKey]bool
		committed       map[DraftKey]uint64
		committedDrafts map[DraftKey]Draft
		cleanup         error
	}
	asideFile struct {
		name string
		text []byte
	}
	strayDraft struct {
		view manifestView
		at   time.Time
	}
	tempTarget struct {
		name  string
		limit int64
	}
	tempFile struct {
		name   string
		target tempTarget
		data   []byte
		at     time.Time
	}
	stateScan struct {
		dir      string
		store    *draftStore
		files    map[string]bool
		blobs    map[string]bool
		temps    []tempFile
		manifest manifest
		saveErr  error
		savedAt  time.Time
		unread   bool
		saved    map[DraftKey]savedDraft
		drafts   map[DraftKey]Draft
		stray    map[WindowID]strayDraft
		urls     map[blobURLKey]string
		raws     map[blobURLKey][]byte
		windows  []manifestWindow
		unneeded []string
		broken   []asideFile
		junk     map[string]bool
		lines    []string
		opened   int64
		limited  bool
	}
	blobURLKey struct {
		blob  string
		media string
	}
)

var (
	errRestoreFormat = errors.New("the saved windows use an unknown format")
	errReadLimit     = errors.New("size limit")
	errNotAFile      = errors.New("is not a regular file")
	errNotAFolder    = errors.New("is not a folder")
	errScanLimit     = errors.New("the state folder holds more than one start reads")
)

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
		m.committedDrafts[key] = d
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
		m.committedDrafts = maps.Clone(msg.committedDrafts)
		if m.committedDrafts == nil {
			m.committedDrafts = map[DraftKey]Draft{}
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
	for _, id := range m.windowIDs() {
		windows[id] = slices.Clone(m.windows[id])
	}
	drafts := make(map[DraftKey]Draft, len(m.drafts))
	for key, d := range m.drafts {
		if !d.empty() {
			drafts[key] = d
		}
	}
	return restoreImage{windows: windows, frames: maps.Clone(m.frames), drafts: drafts}
}

func draftFile(key DraftKey) string {
	sum := sha256.Sum256([]byte(string(key.Endpoint) + "\x00" + string(key.Window) + "\x00" + key.Thread))
	return hex.EncodeToString(sum[:draftNameBytes]) + draftSuffix
}

func validDraftFile(name string) bool {
	stem := hex.EncodedLen(draftNameBytes)
	if len(name) != stem+len(draftSuffix) || !strings.HasSuffix(name, draftSuffix) {
		return false
	}
	_, err := hex.DecodeString(name[:stem])
	return err == nil
}

func loadRestore(dir string) (restoredMsg, *draftStore) {
	store := &draftStore{known: map[string]draftDigest{}, held: map[DraftKey]draftCost{}}
	msg := restoredMsg{drafts: map[DraftKey]Draft{}}
	if dir == "" {
		return msg, store
	}
	s := &stateScan{
		dir: dir, store: store, files: map[string]bool{}, blobs: map[string]bool{}, saved: map[DraftKey]savedDraft{}, drafts: map[DraftKey]Draft{},
		stray: map[WindowID]strayDraft{}, urls: map[blobURLKey]string{}, raws: map[blobURLKey][]byte{}, junk: map[string]bool{},
	}
	if err := s.scan(); err != nil {
		store.unread = true
		msg.problems = append(msg.problems, messages.EndpointDraftsUnreadable(err))
		return msg, store
	}
	if err := s.openWindows(); err != nil {
		msg.problems = append(msg.problems, messages.EndpointWindowsRestoreFailed(err))
	}
	msg.drafts, msg.windows = s.drafts, s.windows
	msg.problems = append(msg.problems, s.notices()...)
	return msg, store
}

func (s *stateScan) scan() error {
	entries, err := os.ReadDir(s.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	s.limited = len(entries) > scanEntryLimit
	for _, entry := range entries[:min(len(entries), scanEntryLimit)] {
		s.classify(entry.Name())
	}
	s.readSaved()
	s.readDrafts()
	s.readTemps()
	s.readImages()
	s.setAside()
	s.store.keepImages = s.unread || s.limited
	return nil
}

func (s *stateScan) readSaved() {
	s.manifest, s.saveErr = readManifest(s.dir)
	if info, err := os.Lstat(filepath.Join(s.dir, manifestName)); err == nil {
		s.savedAt = info.ModTime()
	}
}

func (s *stateScan) classify(name string) {
	switch {
	case validDraftFile(name):
		s.files[name] = true
	case storedBlob(name):
		s.blobs[name] = true
	default:
		if target, temp := tempOf(name); temp {
			s.temps = append(s.temps, tempFile{name: name, target: target})
		}
	}
}

func tempOf(name string) (tempTarget, bool) {
	rest, hidden := strings.CutPrefix(name, ".")
	core, random, _ := strings.Cut(rest, "-")
	target := tempTarget{name: core, limit: draftFileLimit}
	switch {
	case !hidden || random == "":
		return tempTarget{}, false
	case validDraftFile(core), core == manifestName:
	case storedBlob(core):
		target.limit = blobBudget
	default:
		return tempTarget{}, false
	}
	return target, true
}

func (t tempTarget) holds(data []byte) bool {
	if storedBlob(t.name) {
		return intactBlob(t.name, data)
	}
	_, err := parseDraft(t.name, data)
	return err == nil
}

func (s *stateScan) readTemps() {
	read := []tempFile{}
	for _, t := range s.temps {
		data, at, err := s.read(t.name, t.target.limit)
		if err != nil {
			s.unread = s.unread || validDraftFile(t.target.name)
			continue
		}
		t.data, t.at = data, at
		read = append(read, t)
	}
	slices.SortStableFunc(read, func(a, b tempFile) int { return b.at.Compare(a.at) })
	for _, t := range read {
		s.settle(t)
	}
}

func (s *stateScan) settle(t tempFile) {
	switch {
	case !t.target.holds(t.data):
		if time.Since(t.at) > tempFileGrace {
			s.store.known[t.name] = draftDigest{}
		}
	case s.finishes(t):
		s.finish(t)
	default:
		s.move(t.name)
	}
}

func (s *stateScan) finishes(t tempFile) bool {
	info, err := os.Lstat(filepath.Join(s.dir, t.target.name))
	if storedBlob(t.target.name) {
		return errors.Is(err, fs.ErrNotExist)
	}
	if !t.at.After(s.savedAt) {
		return false
	}
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	_, parsed := s.store.known[t.target.name]
	return err == nil && parsed && t.at.After(info.ModTime())
}

func (s *stateScan) finish(t tempFile) {
	if err := os.Rename(filepath.Join(s.dir, t.name), filepath.Join(s.dir, t.target.name)); err != nil {
		s.unread = true
		s.lines = append(s.lines, messages.EndpointDraftNotFinished(t.name, err))
		return
	}
	if storedBlob(t.target.name) {
		s.blobs[t.target.name] = true
		return
	}
	if saved, err := parseDraft(t.target.name, t.data); err == nil {
		s.hold(t.target.name, t.data, saved, t.at)
	}
}

func (s *stateScan) read(name string, limit int64) ([]byte, time.Time, error) {
	path := filepath.Join(s.dir, name)
	info, err := os.Lstat(path)
	if err != nil {
		return nil, time.Time{}, err
	}
	if info.Mode().IsRegular() && info.Size() <= limit {
		if s.opened+info.Size() > scanSizeLimit {
			s.limited = true
			return nil, time.Time{}, errScanLimit
		}
		s.opened += info.Size()
	}
	data, err := readRegular(path, limit)
	return data, info.ModTime(), err
}

func readRegular(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s %w", filepath.Base(path), errNotAFile)
	}
	if info.Size() > limit {
		return nil, fmt.Errorf("%s exceeds %d bytes (%w)", filepath.Base(path), limit, errReadLimit)
	}
	return os.ReadFile(path)
}

func readManifest(dir string) (manifest, error) {
	data, err := readRegular(filepath.Join(dir, manifestName), manifestLimit)
	var saved manifest
	if err == nil {
		err = json.Unmarshal(data, &saved)
	}
	if err != nil {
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
		return manifest{}, fmt.Errorf("%w: %w", errRestoreFormat, errReferenceLimit)
	}
	return saved, nil
}

func parseDraft(name string, data []byte) (savedDraft, error) {
	var saved savedDraft
	if err := json.Unmarshal(data, &saved); err != nil {
		return savedDraft{}, fmt.Errorf("%w: %w", errRestoreFormat, err)
	}
	if draftFile(saved.key()) != name {
		return savedDraft{}, fmt.Errorf("%w: draft file %q names another key", errRestoreFormat, name)
	}
	return saved, nil
}

func (saved savedDraft) key() DraftKey {
	return DraftKey{Endpoint: client.EndpointID(saved.Endpoint), Window: WindowID(saved.Window), Thread: saved.Thread}
}

func (s *stateScan) readDrafts() {
	for _, name := range slices.Sorted(maps.Keys(s.files)) {
		data, at, err := s.read(name, draftFileLimit)
		var saved savedDraft
		if err == nil {
			saved, err = parseDraft(name, data)
		}
		switch {
		case errors.Is(err, errScanLimit):
			s.unread = true
		case err != nil:
			s.unread = true
			s.broken = append(s.broken, asideFile{name: name, text: data})
		case s.dropped(name, at):
			s.move(name)
		default:
			s.hold(name, data, saved, at)
		}
	}
}

func (s *stateScan) dropped(name string, at time.Time) bool {
	listed := slices.ContainsFunc(s.manifest.Drafts, func(d manifestDraft) bool { return d.File == name })
	return s.saveErr == nil && !s.manifest.Retired && !listed && at.Before(s.savedAt)
}

func (s *stateScan) hold(name string, data []byte, saved savedDraft, at time.Time) {
	key := saved.key()
	sum := draftDigest(sha256.Sum256(data))
	s.store.held[key] = draftCost{text: int64(len(data))}
	s.store.known[name] = sum
	s.saved[key] = saved
	if saved.Thread != "" && at.After(s.stray[WindowID(saved.Window)].at) {
		s.stray[WindowID(saved.Window)] = strayDraft{view: manifestView{Endpoint: saved.Endpoint, Thread: saved.Thread}, at: at}
	}
}

func (s *stateScan) readImages() {
	refs := map[string]bool{}
	for _, key := range slices.SortedFunc(maps.Keys(s.saved), compareDraftKeys) {
		d := Draft{Text: s.saved[key].Text}
		for _, a := range s.saved[key].Attachments {
			d.Attachments = append(d.Attachments, s.attachment(key, a, refs))
		}
		s.drafts[key] = d
	}
	s.orphans(refs)
}

func (s *stateScan) attachment(key DraftKey, a savedAttachment, refs map[string]bool) Attachment {
	c := Attachment{ID: a.ID, Kind: AttachmentKind(a.Kind), Name: a.Name, Text: a.Text, URL: a.URL}
	if a.Blob == "" {
		return c
	}
	raw := s.image(key, a, refs)
	if raw == nil {
		if c.Kind == AttachmentImage {
			c.URL = ""
			c.lost = imageRef{blob: a.Blob, media: a.Media, size: a.Size}
		}
		return c
	}
	if c.Kind == AttachmentText {
		c.Text = string(raw)
		return c
	}
	if a.Media != "" {
		key := blobURLKey{blob: a.Blob, media: a.Media}
		if url, ok := s.urls[key]; ok {
			c.URL = url
		} else {
			c.URL = dataURLPrefix + a.Media + dataURLBase64 + base64.StdEncoding.EncodeToString(raw)
			s.urls[key] = c.URL
		}
	} else {
		c.URL = string(raw)
	}
	return c
}

func (s *stateScan) image(key DraftKey, a savedAttachment, refs map[string]bool) []byte {
	refs[a.Blob] = true
	cacheKey := blobURLKey{blob: a.Blob, media: a.Media}
	if raw, ok := s.raws[cacheKey]; ok {
		held := s.store.held[key]
		if held.blobs == nil {
			held.blobs = map[string]int64{}
		}
		held.blobs[a.Blob] = int64(len(raw))
		s.store.held[key] = held
		return raw
	}
	raw := s.blob(a.Blob)
	if raw == nil {
		if AttachmentKind(a.Kind) == AttachmentImage {
			s.lines = append(s.lines, messages.EndpointDraftImageMissing(key.Thread, string(key.Endpoint), a.Name))
		}
		return nil
	}
	held := s.store.held[key]
	if held.blobs == nil {
		held.blobs = map[string]int64{}
	}
	held.blobs[a.Blob] = int64(len(raw))
	s.store.held[key], s.store.known[a.Blob] = held, draftDigest(sha256.Sum256(raw))
	s.raws[cacheKey] = raw
	return raw
}

func (s *stateScan) blob(name string) []byte {
	if !s.blobs[name] {
		return nil
	}
	raw, _, err := s.read(name, blobBudget)
	if err == nil && intactBlob(name, raw) {
		return raw
	}
	if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, errScanLimit) {
		s.junk[name] = true
	}
	return nil
}

func (s *stateScan) orphans(refs map[string]bool) {
	for _, name := range slices.Sorted(maps.Keys(s.blobs)) {
		if refs[name] {
			continue
		}
		switch _, _, err := s.read(name, blobBudget); {
		case err == nil:
			s.unneeded = append(s.unneeded, name)
		case !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, errScanLimit):
			s.junk[name] = true
		}
	}
}

func (s *stateScan) setAside() {
	for _, f := range s.broken {
		s.moveMentioned(f.text)
		s.move(f.name)
	}
	for _, name := range slices.Sorted(maps.Keys(s.junk)) {
		s.move(name)
	}
	if len(s.junk) > 0 {
		s.lines = append(s.lines, messages.EndpointBlobsSetAside(s.folder()))
	}
	for _, name := range s.unneeded {
		s.store.known[name] = draftDigest{}
	}
}

func (s *stateScan) moveMentioned(text []byte) {
	kept := s.unneeded[:0]
	for _, name := range s.unneeded {
		if text == nil || bytes.Contains(text, []byte(name)) {
			s.move(name)
		} else {
			kept = append(kept, name)
		}
	}
	s.unneeded = kept
}

func (s *stateScan) folder() string { return filepath.Join(s.dir, setAsideDir) }

func (s *stateScan) move(name string) {
	if err := moveAside(s.dir, name); err != nil {
		s.lines = append(s.lines, messages.EndpointFileNotMoved(name, err))
	}
}

func moveAside(dir, name string) error {
	folder := filepath.Join(dir, setAsideDir)
	if err := os.Mkdir(folder, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	if err := requireFolder(folder); err != nil {
		return err
	}
	for n := 0; ; n++ {
		to := filepath.Join(folder, name)
		if n > 0 {
			dot := strings.LastIndexByte(name, '.')
			to = filepath.Join(folder, name[:dot]+"."+strconv.Itoa(n)+name[dot:])
		}
		if _, err := os.Lstat(to); err == nil {
			continue
		}
		return os.Rename(filepath.Join(dir, name), to)
	}
}

func requireFolder(path string) error {
	info, err := os.Lstat(path)
	if err == nil && !info.IsDir() {
		err = fmt.Errorf("%s %w", filepath.Base(path), errNotAFolder)
	}
	return err
}

func keptEntries(folder string) ([]fs.DirEntry, error) {
	err := requireFolder(folder)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return os.ReadDir(folder)
}

func (s *stateScan) notices() []string {
	kept, err := keptEntries(s.folder())
	var out []string
	switch {
	case err != nil:
		s.lines = append(s.lines, messages.EndpointFolderUnreadable(err))
	case len(kept) > 0:
		out = append(out, messages.EndpointDraftsSetAside(len(kept), s.folder()))
	}
	if s.limited {
		s.lines = append(s.lines, messages.EndpointStateFolderLimit(scanEntryLimit, scanSizeLimit>>20))
	}
	if lines := slices.Compact(slices.Sorted(slices.Values(s.lines))); len(lines) > 0 {
		out = append(out, sentences(lines))
	}
	return out
}

func sentences(lines []string) string {
	ended := make([]string, len(lines))
	for i, line := range lines {
		ended[i] = strings.TrimSuffix(line, ".") + "."
	}
	return strings.Join(ended, " ")
}

func (s *stateScan) openWindows() error {
	err := s.saveErr
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	s.reserve()
	s.windows = s.manifest.Windows
	for _, id := range slices.Sorted(maps.Keys(s.stray)) {
		if !slices.ContainsFunc(s.manifest.Windows, func(w manifestWindow) bool { return w.ID == string(id) }) {
			w := manifestWindow{ID: string(id)}
			if view := s.stray[id].view; view.Thread != "" {
				w.Threads = []manifestView{view}
			}
			s.windows = append(s.windows, w)
		}
	}
	return err
}

func (s *stateScan) reserve() {
	for _, d := range s.manifest.Drafts {
		if _, parsed := s.store.known[d.File]; parsed || !validDraftFile(d.File) {
			continue
		}
		if _, err := os.Lstat(filepath.Join(s.dir, d.File)); err != nil {
			continue
		}
		if _, ok := s.stray[WindowID(d.Window)]; !ok {
			s.stray[WindowID(d.Window)] = strayDraft{view: manifestView{Endpoint: d.Endpoint, Thread: d.Thread}}
		}
	}
}

func writeRestore(dir string, img restoreImage, store *draftStore) savedMsg {
	if dir == "" {
		return savedMsg{}
	}
	plan, err := newSavePlan(dir, img, store)
	if err == nil {
		err = plan.commit()
	}
	if err != nil {
		return savedMsg{saveErr: err}
	}
	return savedMsg{manifestCommitted: true, committed: plan.committed, committedDrafts: plan.committedDrafts, omitted: plan.omitted, cleanupErr: plan.cleanup}
}

func newSavePlan(dir string, img restoreImage, store *draftStore) (*savePlan, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	p := &savePlan{dir: dir, store: store, ledger: &saveLedger{open: map[string]bool{}, costs: map[DraftKey]draftCost{}}, held: map[DraftKey]draftCost{}, images: map[string]stagedImage{}, listed: map[DraftKey]bool{}, committed: map[DraftKey]uint64{}, committedDrafts: map[DraftKey]Draft{}}
	p.chargeSaved(img.drafts)
	p.admitWindows(img.windows, img.frames)
	if err := p.admitDrafts(img.drafts); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *savePlan) admitWindows(windows map[WindowID][]ThreadKey, frames map[WindowID]WindowFrame) {
	p.windows = []manifestWindow{}
	views := 0
	for _, id := range slices.Sorted(maps.Keys(windows)) {
		w := manifestWindow{ID: string(id), Frame: frames[id]}
		for _, key := range windows[id] {
			if views < threadRefLimit && p.ledger.watch(string(key.Endpoint)) {
				w.Threads = append(w.Threads, manifestView{Endpoint: string(key.Endpoint), Thread: key.Thread})
				views++
			}
		}
		p.windows = append(p.windows, w)
	}
}

func (p *savePlan) chargeSaved(drafts map[DraftKey]Draft) {
	for key := range drafts {
		if held, ok := p.store.held[key]; ok {
			p.ledger.costs[key] = held
		}
	}
}

func (p *savePlan) admitDrafts(drafts map[DraftKey]Draft) error {
	staged := map[DraftKey]stagedDraft{}
	for key, d := range drafts {
		s, err := p.store.stage(key, d)
		if err != nil {
			return fmt.Errorf("encode draft: %w", err)
		}
		s.revision = d.Revision
		staged[key] = s
	}
	waiting := slices.SortedFunc(maps.Keys(drafts), compareDraftKeys)
	var refused []DraftKey
	for progress := true; progress; {
		refused = nil
		for _, key := range waiting {
			if !p.admit(key, staged[key]) {
				refused = append(refused, key)
			}
		}
		progress, waiting = len(refused) < len(waiting), refused
	}
	for _, key := range refused {
		p.omitted = append(p.omitted, key)
		if kept, ok := p.store.held[key]; ok {
			p.held[key] = kept
		}
	}
	return nil
}

func (p *savePlan) admit(key DraftKey, d stagedDraft) bool {
	if p.ledger.admit(key, d.cost) != nil {
		return false
	}
	p.held[key] = d.cost
	p.listed[key] = true
	p.committed[key] = d.revision
	p.committedDrafts[key] = d.draft
	p.writes = append(p.writes, d)
	for _, img := range d.images {
		p.images[img.attachment.Blob] = img
	}
	return true
}

func compareDraftKeys(a, b DraftKey) int {
	return cmp.Or(cmp.Compare(a.Endpoint, b.Endpoint), cmp.Compare(a.Window, b.Window), cmp.Compare(a.Thread, b.Thread))
}

func (p *savePlan) commit() error {
	retired := p.removeUnused(func(name string) bool { return !storedBlob(name) })
	if err := storeImages(p.dir, p.images, p.store.known); err != nil {
		return err
	}
	if err := p.storeDrafts(); err != nil {
		return err
	}
	p.cleanup = errors.Join(retired, p.removeImages())
	data, err := json.Marshal(p.references())
	if err != nil {
		return fmt.Errorf("encode %s: %w", manifestName, err)
	}
	if err = writeAtomic(p.dir, manifestName, data); err != nil {
		return err
	}
	p.store.held = p.held
	return nil
}

func (p *savePlan) removeImages() error {
	if p.store.keepImages {
		return nil
	}
	return p.removeUnused(storedBlob)
}

func (p *savePlan) storeDrafts() error {
	for _, d := range p.writes {
		name := draftFile(d.key)
		if p.store.known[name] == d.sum {
			continue
		}
		if err := p.vacate(name); err != nil {
			return fmt.Errorf("set aside %s: %w", name, err)
		}
		if err := writeAtomic(p.dir, name, d.data); err != nil {
			return err
		}
		p.store.known[name], p.store.held[d.key] = d.sum, p.held[d.key]
	}
	return nil
}

func (p *savePlan) vacate(name string) error {
	if _, known := p.store.known[name]; known {
		return nil
	}
	_, err := os.Lstat(filepath.Join(p.dir, name))
	switch {
	case err == nil:
		return moveAside(p.dir, name)
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	return nil
}

func (p *savePlan) references() manifest {
	saved := manifest{Version: restoreVersion, Windows: p.windows, Retired: true}
	for key := range p.listed {
		saved.Endpoints = append(saved.Endpoints, string(key.Endpoint))
	}
	for endpoint := range p.ledger.open {
		saved.Endpoints = append(saved.Endpoints, endpoint)
	}
	saved.Endpoints = slices.Compact(slices.Sorted(slices.Values(saved.Endpoints)))
	for _, key := range slices.SortedFunc(maps.Keys(p.listed), compareDraftKeys) {
		saved.Drafts = append(saved.Drafts, manifestDraft{Endpoint: string(key.Endpoint), Window: string(key.Window), Thread: key.Thread, File: draftFile(key)})
	}
	return saved
}

func writeAtomic(dir, name string, data []byte) error {
	f, err := os.CreateTemp(dir, "."+name+"-*")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	err = errors.Join(err, f.Sync(), f.Close())
	if err == nil {
		err = os.Rename(f.Name(), filepath.Join(dir, name))
	}
	if err != nil {
		err = errors.Join(err, os.Remove(f.Name()))
	}
	return err
}

func (p *savePlan) keptFiles() map[string]bool {
	kept := map[string]bool{}
	for key, h := range p.held {
		kept[draftFile(key)] = true
		for name := range h.blobs {
			kept[name] = true
		}
	}
	return kept
}

func (p *savePlan) removalCandidates() (map[string]bool, error) {
	names := map[string]bool{}
	for name := range p.store.known {
		names[name] = true
	}
	entries, readErr := os.ReadDir(p.dir)
	if readErr != nil {
		return names, readErr
	}
	if !p.store.keepImages {
		for _, entry := range entries {
			name := entry.Name()
			if strings.HasSuffix(name, draftSuffix) || strings.HasSuffix(name, blobSuffix) {
				names[name] = true
			}
		}
	}
	return names, nil
}

func (p *savePlan) removeUnused(selected func(string) bool) error {
	kept, errs := p.keptFiles(), []error{}
	names, readErr := p.removalCandidates()
	if readErr != nil {
		errs = append(errs, readErr)
	}
	for _, name := range slices.Sorted(maps.Keys(names)) {
		if kept[name] || !selected(name) {
			continue
		}
		if err := os.Remove(filepath.Join(p.dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
			continue
		}
		delete(p.store.known, name)
	}
	return errors.Join(errs...)
}
