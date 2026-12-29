package agent

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/fsutil"
)

var aliasGenesisPrev = strings.Repeat("0", 64)

type aliasLogRecord struct {
	Seq   uint64
	Hash  string
	Event event.BlameAliasRecorded
}

type parsedAliasEnvelope struct {
	seq    uint64
	hasSeq bool
	prev   string
	hash   string
	crc    string
	ev     []byte
}

func aliasLogPath(home string) string {
	return filepath.Join(home, "provenance", "aliases.jsonl")
}

func hashAliasEnvelope(prev string, seq uint64, ev []byte) string {
	var seqBuf [8]byte
	binary.BigEndian.PutUint64(seqBuf[:], seq)
	h := sha256.New()
	_, _ = h.Write([]byte(prev))
	_, _ = h.Write(seqBuf[:])
	_, _ = h.Write(ev)
	return hex.EncodeToString(h.Sum(nil))
}

func crcAliasPayload(ev []byte) string {
	sum := crc32.ChecksumIEEE(ev)
	var raw [4]byte
	binary.BigEndian.PutUint32(raw[:], sum)
	return hex.EncodeToString(raw[:])
}

func encodeAliasEnvelope(seq uint64, prev string, ev []byte) ([]byte, string) {
	hash := hashAliasEnvelope(prev, seq, ev)
	crc := crcAliasPayload(ev)
	var buf bytes.Buffer
	buf.WriteString(`{"seq":`)
	buf.WriteString(strconv.FormatUint(seq, 10))
	buf.WriteString(`,"prev":"`)
	buf.WriteString(prev)
	buf.WriteString(`","hash":"`)
	buf.WriteString(hash)
	buf.WriteString(`","crc":"`)
	buf.WriteString(crc)
	buf.WriteString(`","ev":`)
	buf.Write(ev)
	buf.WriteString("}\n")
	return buf.Bytes(), hash
}

func replayAliasLog(home string) ([]aliasLogRecord, BlameAliasWatermark, error) {
	wm := BlameAliasWatermark{Status: "ok"}
	if home == "" {
		return nil, wm, nil
	}
	file, err := os.Open(aliasLogPath(home))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, wm, nil
	}
	if err != nil {
		return nil, wm, err
	}
	defer func() { _ = file.Close() }()
	records, wm := scanAliasLog(file)
	return records, wm, nil
}

func scanAliasLog(r io.Reader) ([]aliasLogRecord, BlameAliasWatermark) {
	wm := BlameAliasWatermark{Status: "ok"}
	reader := bufio.NewReaderSize(r, 64*1024)
	var out []aliasLogRecord
	seen := make(map[string]string)
	prev := aliasGenesisPrev
	wantSeq := uint64(1)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) == 0 && errors.Is(err, io.EOF) {
			break
		}
		rec, ok := verifyAliasLine(line, wantSeq, prev, seen)
		if !ok {
			wm.Status = "damaged"
			wm.DamagedSeq = wantSeq
			break
		}
		out = append(out, rec)
		wm.VerifiedSeq = rec.Seq
		wm.VerifiedHash = rec.Hash
		wm.AliasCount = len(out)
		prev = rec.Hash
		wantSeq++
		if errors.Is(err, io.EOF) {
			break
		}
	}
	return out, wm
}

func verifyAliasLine(line []byte, wantSeq uint64, wantPrev string, seen map[string]string) (aliasLogRecord, bool) {
	env, ok := verifyRawAliasEnvelope(line, wantSeq, wantPrev)
	if !ok {
		return aliasLogRecord{}, false
	}
	alias, ok := decodeAliasPayload(env.ev, seen)
	if !ok {
		return aliasLogRecord{}, false
	}
	return aliasLogRecord{Seq: env.seq, Hash: env.hash, Event: alias}, true
}

func verifyRawAliasEnvelope(line []byte, wantSeq uint64, wantPrev string) (parsedAliasEnvelope, bool) {
	if len(line) == 0 || line[len(line)-1] != '\n' {
		return parsedAliasEnvelope{}, false
	}
	env, ok := parseAliasEnvelopeFields(bytes.TrimSuffix(line, []byte{'\n'}))
	if !ok || env.seq != wantSeq || env.prev != wantPrev {
		return parsedAliasEnvelope{}, false
	}
	if env.crc != crcAliasPayload(env.ev) || env.hash != hashAliasEnvelope(env.prev, env.seq, env.ev) {
		return parsedAliasEnvelope{}, false
	}
	return env, true
}

func decodeAliasPayload(evRaw []byte, seen map[string]string) (event.BlameAliasRecorded, bool) {
	decoded, err := event.Decode(evRaw)
	if err != nil {
		return event.BlameAliasRecorded{}, false
	}
	alias, ok := decoded.(event.BlameAliasRecorded)
	if !ok {
		return event.BlameAliasRecorded{}, false
	}
	fp := alias.Fingerprint()
	if existing, exists := seen[alias.AliasID]; exists && existing != fp {
		return event.BlameAliasRecorded{}, false
	}
	seen[alias.AliasID] = fp
	return alias, true
}

func parseAliasEnvelopeFields(raw []byte) (parsedAliasEnvelope, bool) {
	dec := jsontext.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.ReadToken()
	if err != nil || tok.Kind() != jsontext.KindBeginObject {
		return parsedAliasEnvelope{}, false
	}
	var env parsedAliasEnvelope
	for dec.PeekKind() != jsontext.KindEndObject {
		keyTok, kerr := dec.ReadToken()
		if kerr != nil {
			return parsedAliasEnvelope{}, false
		}
		key := keyTok.String()
		val, verr := dec.ReadValue()
		if verr != nil {
			return parsedAliasEnvelope{}, false
		}
		if !env.assignField(key, val) {
			return parsedAliasEnvelope{}, false
		}
	}
	if _, err := dec.ReadToken(); err != nil {
		return parsedAliasEnvelope{}, false
	}
	return env, env.hasSeq && len(env.ev) > 0
}

func (e *parsedAliasEnvelope) assignField(key string, val jsontext.Value) bool {
	switch key {
	case "seq":
		parsed, err := strconv.ParseUint(strings.TrimSpace(string(val)), 10, 64)
		if err != nil {
			return false
		}
		e.seq, e.hasSeq = parsed, true
		return true
	case "prev":
		s, ok := unquoteJSONString(val)
		e.prev = s
		return ok
	case "hash":
		s, ok := unquoteJSONString(val)
		e.hash = s
		return ok
	case "crc":
		s, ok := unquoteJSONString(val)
		e.crc = s
		return ok
	case "ev":
		e.ev = bytes.Clone(val)
		return true
	default:
		return true
	}
}

func unquoteJSONString(val jsontext.Value) (string, bool) {
	dec := jsontext.NewDecoder(bytes.NewReader(val))
	tok, err := dec.ReadToken()
	if err != nil || tok.Kind() != jsontext.KindString {
		return "", false
	}
	return tok.String(), true
}

func appendAliasLogRecord(home string, alias event.BlameAliasRecorded) (replayed bool, err error) {
	if home == "" {
		return false, errors.New("provenance: missing journal home directory")
	}
	release, err := lockAliasLog(home)
	if err != nil {
		return false, err
	}
	defer func() { err = errors.Join(err, release()) }()
	replayed, prev, nextSeq, err := checkExistingAliasRecords(home, alias)
	if err != nil || replayed {
		return replayed, err
	}
	evRaw, err := event.Encode(alias)
	if err != nil {
		return false, err
	}
	line, _ := encodeAliasEnvelope(nextSeq, prev, evRaw)
	if err := writeSyncedAliasLine(aliasLogPath(home), line); err != nil {
		return false, err
	}
	return false, nil
}

func lockAliasLog(home string) (func() error, error) {
	if err := os.MkdirAll(filepath.Dir(aliasLogPath(home)), 0o700); err != nil {
		return nil, err
	}
	path := aliasLogPath(home) + ".lock"
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := fsutil.LockExclusive(file); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return func() error {
		return errors.Join(fsutil.UnlockExclusive(file), file.Close())
	}, nil
}

func checkExistingAliasRecords(home string, alias event.BlameAliasRecorded) (bool, string, uint64, error) { //nolint:revive // internal helper returns replay status, previous hash, and next sequence
	records, wm, err := replayAliasLog(home)
	if err != nil {
		return false, "", 0, err
	}
	if wm.Status == "damaged" {
		return false, "", 0, fmt.Errorf("provenance: alias log damaged at seq %d", wm.DamagedSeq)
	}
	fp := alias.Fingerprint()
	for _, rec := range records {
		if rec.Event.AliasID != alias.AliasID {
			continue
		}
		if rec.Event.Fingerprint() != fp {
			return false, "", 0, fmt.Errorf("%w: alias %s differs from recorded binding", ErrProvenanceConflict, alias.AliasID)
		}
		return true, "", 0, nil
	}
	prev := aliasGenesisPrev
	if wm.VerifiedSeq > 0 {
		prev = wm.VerifiedHash
	}
	return false, prev, wm.VerifiedSeq + 1, nil
}

func writeSyncedAliasLine(target string, line []byte) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	file, err := os.OpenFile(target, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	n, werr := file.Write(line)
	if werr == nil && n != len(line) {
		werr = io.ErrShortWrite
	}
	serr := file.Sync()
	cerr := file.Close()
	return errors.Join(werr, serr, cerr)
}

func readGitCommitFile(ctx context.Context, workspaceRoot, commit, relPath string) ([]byte, bool) {
	repoRoot := findGitRepoRoot(workspaceRoot)
	if repoRoot == "" || commit == "" || relPath == "" {
		return nil, false
	}
	gitRel := relPath
	if absTarget := filepath.Join(workspaceRoot, filepath.FromSlash(relPath)); strings.HasPrefix(absTarget, repoRoot) {
		if sub, err := filepath.Rel(repoRoot, absTarget); err == nil {
			gitRel = filepath.ToSlash(sub)
		}
	}
	runCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "git", "-C", repoRoot, "cat-file", "-p", commit+":"+gitRel)
	out, err := cmd.Output()
	if err != nil || len(out) > MaxBlameFileBytes {
		return nil, false
	}
	return out, true
}
