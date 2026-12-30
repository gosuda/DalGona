package state

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"strings"
)

const (
	blobSuffix       = ".blob"
	blobBudget       = 64 << 20
	attachmentBudget = blobBudget
	dataURLPrefix    = "data:"
	dataURLBase64    = ";base64,"
)

var (
	errReferenceLimit   = errors.New("more references than the limits allow")
	errDraftBudget      = fmt.Errorf("the saved drafts exceed %d MiB", draftBudget>>20)
	errAttachmentBudget = fmt.Errorf("the saved attachments exceed %d MiB", blobBudget>>20)
	errBlobDigest       = errors.New("does not match its saved digest")
)

type (
	stagedImage struct {
		attachment savedAttachment
		sum        draftDigest
		raw        []byte
	}
	draftCost struct {
		text  int64
		blobs map[string]int64
	}
	saveLedger struct {
		open  map[string]bool
		costs map[DraftKey]draftCost
	}
)

func (l *saveLedger) endpoints() map[string]bool {
	all := maps.Clone(l.open)
	for key := range l.costs {
		all[string(key.Endpoint)] = true
	}
	return all
}

func (l *saveLedger) watch(endpoint string) bool {
	all := l.endpoints()
	all[endpoint] = true
	if len(all) > endpointRefLimit {
		return false
	}
	l.open[endpoint] = true
	return true
}

func (l *saveLedger) admit(key DraftKey, next draftCost) error {
	if next.text > draftFileLimit {
		return errReadLimit
	}
	old, replaced := l.costs[key]
	l.costs[key] = next
	err := l.check()
	if err == nil {
		return nil
	}
	delete(l.costs, key)
	if replaced {
		l.costs[key] = old
	}
	return err
}

func (l *saveLedger) check() error {
	var text, stored int64
	blobs := map[string]int64{}
	for _, cost := range l.costs {
		text += cost.text
		for name, size := range cost.blobs {
			stored += max(0, size-blobs[name])
			blobs[name] = max(size, blobs[name])
		}
	}
	switch {
	case len(l.costs) > draftRefLimit, len(l.endpoints()) > endpointRefLimit:
		return errReferenceLimit
	case text > draftBudget:
		return errDraftBudget
	case stored > blobBudget:
		return errAttachmentBudget
	}
	return nil
}

func storeImages(dir string, images map[string]stagedImage, known map[string]draftDigest) error {
	for name, img := range images {
		if _, err := readBlob(dir, name); err != nil {
			if err := writeAtomic(dir, name, img.raw); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			if _, err := readBlob(dir, name); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
		}
		known[name] = img.sum
	}
	return nil
}

func (s *draftStore) stage(key DraftKey, d Draft) (stagedDraft, error) {
	saved := savedDraft{Endpoint: string(key.Endpoint), Window: string(key.Window), Thread: key.Thread, Text: d.Text, Attachments: []savedAttachment{}}
	staged := stagedDraft{key: key, draft: d, cost: draftCost{blobs: map[string]int64{}}}
	for _, a := range d.Attachments {
		img := stageAttachment(a)
		saved.Attachments = append(saved.Attachments, img.attachment)
		if img.attachment.Blob == "" {
			continue
		}
		if img.raw == nil {
			staged.cost.blobs[img.attachment.Blob] = 0
			continue
		}
		staged.cost.blobs[img.attachment.Blob] = img.attachment.Size
		staged.images = append(staged.images, img)
	}
	data, err := json.Marshal(saved)
	staged.data, staged.sum, staged.cost.text = data, sha256.Sum256(data), int64(len(data))
	return staged, err
}

func attachmentPayload(a Attachment) (string, []byte) {
	if a.Kind == AttachmentText {
		return "", []byte(a.Text)
	}
	media, raw, ok := base64Image(a.URL)
	if ok {
		return media, raw
	}
	return "", nil
}

func stageAttachment(a Attachment) stagedImage {
	saved := savedAttachment{ID: a.ID, Kind: uint8(a.Kind), Name: a.Name, Text: a.Text, URL: a.URL}
	if a.Missing() {
		saved.Blob, saved.Size, saved.Media = a.lost.blob, a.lost.size, a.lost.media
		return stagedImage{attachment: saved}
	}
	media, raw := attachmentPayload(a)
	if len(raw) == 0 {
		return stagedImage{attachment: saved}
	}
	sum := draftDigest(sha256.Sum256(raw))
	saved.Text, saved.URL = "", ""
	saved.Blob, saved.Size, saved.Media = blobFile(raw), int64(len(raw)), media
	return stagedImage{attachment: saved, sum: sum, raw: raw}
}

func blobFile(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]) + blobSuffix
}

func storedBlob(name string) bool {
	decoded, err := hex.DecodeString(strings.TrimSuffix(name, blobSuffix))
	return err == nil && len(decoded) == sha256.Size && strings.HasSuffix(name, blobSuffix)
}

func intactBlob(name string, data []byte) bool {
	return blobFile(data) == name
}

func readBlob(dir, name string) ([]byte, error) {
	data, err := readRegular(filepath.Join(dir, name), blobBudget)
	if err == nil && !intactBlob(name, data) {
		err = fmt.Errorf("%s %w", name, errBlobDigest)
	}
	return data, err
}

func base64Image(url string) (string, []byte, bool) {
	media, payload, ok := strings.Cut(url, dataURLBase64)
	if !ok || !strings.HasPrefix(media, dataURLPrefix) {
		return "", nil, false
	}
	src := []byte(payload)
	raw := make([]byte, 0, base64.StdEncoding.DecodedLen(len(src)))
	raw, err := base64.StdEncoding.AppendDecode(raw, src)
	if err != nil {
		return "", nil, false
	}
	return strings.TrimPrefix(media, dataURLPrefix), raw, true
}
