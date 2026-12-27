package journal

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/cockroachdb/pebble/v2"
)

type reconcileResult struct {
	head     SessionHead
	lastHash string
	rebuild  bool
}

type tailLine struct {
	raw      []byte
	lineOff  int64
	complete bool
	overlong bool
}

type scanState struct {
	orig       []byte
	origSize   int64
	streamed   bool
	rebuilt    []byte
	emits      []emitRec
	lastHash   string
	lines      []record
	tail       []tailLine
	endsNL     bool
	stopOff    int64
	damagedSeq uint64
	torn       bool
	changed    bool
	rebuild    bool
}

func (sc *scanState) unchanged() bool {
	if sc.streamed {
		return !sc.changed && sc.stopOff < 0 && int64(len(sc.rebuilt)) == sc.origSize
	}
	return bytes.Equal(sc.orig, sc.rebuilt)
}

func (sc *scanState) tailLen() int64 {
	if sc.streamed {
		return max(0, sc.origSize-sc.stopOff)
	}
	return max(0, int64(len(sc.orig))-sc.stopOff)
}

var journalOpenHook = func(path string) (io.ReadCloser, error) {
	return os.Open(path)
}

func (s *Store) missingFromReconciliation(sid string, row sessionRow) bool {
	return row.headSeq > 0 && s.sessions[sid] == nil && validSessionID(sid)
}

func (s *Store) markMissingJournals() error {
	for sid, row := range s.idx.sessions {
		if !s.missingFromReconciliation(sid, row) {
			continue
		}
		if s.shared {
			exists, err := fileExists(s.journalPath(sid))
			if err != nil {
				return fmt.Errorf("journal: stat %s: %w", sid, err)
			}
			if exists {
				continue
			}
		}
		s.sessions[sid] = &sessionState{seq: row.headSeq, damaged: true, damagedSeq: 1}
	}
	return nil
}

func (s *Store) journalStillMissing(sid string) bool {
	s.mu.Lock()
	st := s.sessions[sid]
	damaged := st != nil && st.damaged && st.seq > 0
	s.mu.Unlock()
	if !damaged {
		return false
	}
	_, err := os.Stat(s.journalPath(sid))
	return errors.Is(err, fs.ErrNotExist)
}

func (s *Store) reconcileAll() (bool, error) {
	entries, err := os.ReadDir(s.sessionDir(""))
	if err != nil {
		return false, fmt.Errorf("journal: read sessions: %w", err)
	}
	needsRebuild := false
	for _, entry := range entries {
		if !entry.IsDir() || !validSessionID(entry.Name()) {
			continue
		}
		rebuilt, err := s.reconcileOne(entry.Name())
		if err != nil {
			return false, err
		}
		needsRebuild = needsRebuild || rebuilt
	}
	return needsRebuild, nil
}

func (s *Store) reconcileOne(sid string) (bool, error) {
	exists, err := fileExists(s.journalPath(sid))
	if err != nil {
		return false, fmt.Errorf("journal: stat %s: %w", sid, err)
	}
	if !exists {
		return false, nil
	}
	si, err := loadSessionEvents(s.mirror, sid)
	if err != nil {
		return false, fmt.Errorf("journal: load mirror index %s: %w", sid, err)
	}
	reconciled, clean, err := s.reconcileClean(sid, si)
	if err != nil {
		return false, err
	}
	if clean {
		s.sessions[sid] = stateOf(reconciled)
		return false, nil
	}
	result, err := s.reconcileSession(sid, si)
	if err != nil {
		return false, err
	}
	s.sessions[sid] = stateOf(result)
	return result.rebuild, nil
}

func (s *Store) reconcileClean(sid string, si *sessIndex) (reconcileResult, bool, error) {
	verified, clean, err := s.verifyCleanJournal(sid, si)
	if err != nil || !clean {
		return reconcileResult{}, false, err
	}
	if err := upsertSession(s.mirror, sid, string(SessionOK), verified.head.HeadSeq); err != nil {
		return reconcileResult{}, false, err
	}
	return verified, true, nil
}

type cleanJournal struct {
	result reconcileResult
	info   fs.FileInfo
	ok     bool
}

func (s *Store) verifyCleanJournal(sid string, si *sessIndex) (reconcileResult, bool, error) {
	check, err := s.verifyCleanJournalInfo(sid, si)
	return check.result, check.ok, err
}

func (s *Store) verifyCleanJournalInfo(sid string, si *sessIndex) (cleanJournal, error) {
	file, skip, err := s.openCleanJournal(sid)
	if err != nil || skip {
		return cleanJournal{}, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return cleanJournal{}, err
	}
	result, ok, err := scanCleanJournal(sid, file, si)
	if err != nil || !ok {
		return cleanJournal{}, err
	}
	return cleanJournal{result: result, info: info, ok: true}, nil
}

func (s *Store) openCleanJournal(sid string) (*os.File, bool, error) {
	_, marked, err := readMarker(s.sessionDir(sid))
	if err != nil {
		return nil, false, err
	}
	if marked {
		return nil, true, nil
	}
	file, err := os.Open(s.journalPath(sid))
	if err != nil {
		return nil, false, err
	}
	return file, false, nil
}

func scanCleanJournal(sid string, file *os.File, si *sessIndex) (reconcileResult, bool, error) {
	rc, err := journalOpenHook(file.Name())
	if err != nil {
		return reconcileResult{}, false, err
	}
	defer func() { _ = rc.Close() }()
	return scanCleanReader(sid, rc, si)
}

func scanCleanReader(sid string, r io.Reader, si *sessIndex) (reconcileResult, bool, error) {
	empty := reconcileResult{}
	reader := bufio.NewReaderSize(r, 64*1024)
	var scratch []byte
	prev := genesisPrev
	var seq uint64
	for {
		line, hadNL, readErr := readJournalLine(reader, &scratch)
		if line != nil {
			if !hadNL {
				return empty, false, nil
			}
			seq++
			next, ok := checkCleanLine(si, line, seq, prev)
			if !ok {
				return empty, false, nil
			}
			prev = next
		}
		done, clean, err := scanCleanReadResult(readErr)
		if !clean {
			return empty, false, err
		}
		if done {
			break
		}
	}
	return cleanResult(sid, si, seq, prev)
}

func scanCleanReadResult(readErr error) (bool, bool, error) {
	if readErr == nil {
		return false, true, nil
	}
	if errors.Is(readErr, io.EOF) {
		return true, true, nil
	}
	if errors.Is(readErr, errLineTooLong) {
		return true, false, nil
	}
	return true, false, readErr
}

func cleanResult(sid string, si *sessIndex, seq uint64, prev string) (reconcileResult, bool, error) {
	if si != nil && si.head != seq {
		return reconcileResult{}, false, nil
	}
	return reconcileResult{
		head:     SessionHead{ID: sid, HeadSeq: seq, Status: SessionOK},
		lastHash: prev,
	}, true, nil
}

func checkCleanLine(si *sessIndex, line []byte, seq uint64, prev string) (string, bool) {
	verified := verifyRecord(line, seq, prev)
	if verified.kind != lineOK {
		return "", false
	}
	if si == nil || si.head < seq || si.hashes[seq] != verified.hash {
		return "", false
	}
	return verified.hash, true
}

func stateOf(result reconcileResult) *sessionState {
	return &sessionState{
		seq:        result.head.HeadSeq,
		hash:       result.lastHash,
		damaged:    result.head.Status == SessionDamaged,
		damagedSeq: result.head.DamagedSeq,
	}
}

func fileExists(path string) (bool, error) {
	_, err := os.Stat(path)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return false, err
}

func (s *Store) reconcileSession(sid string, mirror *sessIndex) (reconcileResult, error) {
	scan, badSeq, err := readJournalScan(s.journalPath(sid))
	if err != nil {
		return reconcileResult{}, fmt.Errorf("journal: read %s: %w", sid, err)
	}
	markerSeq, hasMarker, err := readMarker(s.sessionDir(sid))
	if err != nil {
		return reconcileResult{}, err
	}
	if hasMarker {
		mirror = nil
	}
	spec := loadSessionSpec{sid: sid, scan: &scan, badSeq: badSeq, hasMarker: hasMarker, markerSeq: markerSeq}
	step, err := s.scanSessionInDB(spec, mirror)
	if err != nil {
		return reconcileResult{}, err
	}
	rebuild := step.rebuild
	if !step.applied {
		if perr := s.persistRepair(sid, &scan, hasMarker); perr != nil {
			return reconcileResult{}, perr
		}
		rebuild, err = s.finishMirrorReconcile(sid, reconcilePlan{scan: &scan, head: step.head, hasMarker: hasMarker, mirror: mirror})
		if err != nil {
			return reconcileResult{}, err
		}
	}
	return reconcileResult{head: step.head, lastHash: scan.lastHash, rebuild: rebuild}, nil
}

type sessionStepResult struct {
	head    SessionHead
	rebuild bool
	applied bool
}

func (s *Store) scanSessionInDB(spec loadSessionSpec, mirror *sessIndex) (sessionStepResult, error) {
	var step sessionStepResult
	if err := s.mirror.withDB(func(db *pebble.DB) error {
		var serr error
		step, serr = s.completeSessionStep(db, spec, mirror)
		return serr
	}); err != nil {
		return sessionStepResult{}, err
	}
	return step, nil
}

func (s *Store) completeSessionStep(db *pebble.DB, spec loadSessionSpec, mirror *sessIndex) (sessionStepResult, error) {
	if err := completeJournalScan(spec.scan, spec.badSeq, mirror, func(seq uint64) (fetchResult, error) {
		return fetchRowDB(db, spec.sid, seq)
	}); err != nil {
		return sessionStepResult{}, err
	}
	if spec.hasMarker {
		spec.scan.damagedSeq = spec.markerSeq
	}
	head := sessionHeadFromScan(spec.sid, spec.scan)
	if persistRepairNeeded(spec.scan, spec.hasMarker) {
		return sessionStepResult{head: head}, nil
	}
	plan := reconcilePlan{scan: spec.scan, head: head, hasMarker: spec.hasMarker, mirror: mirror}
	rebuild, err := applyMirrorReconcile(db, spec.sid, plan, s.shared)
	return sessionStepResult{head: head, rebuild: rebuild, applied: true}, err
}

func (s *Store) finishMirrorReconcile(sid string, plan reconcilePlan) (bool, error) {
	var rebuild bool
	if err := s.mirror.withDB(func(db *pebble.DB) error {
		var rerr error
		rebuild, rerr = applyMirrorReconcile(db, sid, plan, s.shared)
		return rerr
	}); err != nil {
		return false, err
	}
	return rebuild, nil
}

func persistRepairNeeded(scan *scanState, hasMarker bool) bool {
	if scan.stopOff >= 0 || (scan.damagedSeq > 0 && !hasMarker) {
		return true
	}
	return (scan.changed || scan.damagedSeq > 0) && !scan.unchanged()
}

func sessionHeadFromScan(sid string, scan *scanState) SessionHead {
	head := SessionHead{ID: sid, HeadSeq: uint64(len(scan.emits)), Status: SessionOK}
	if scan.damagedSeq > 0 {
		head.Status = SessionDamaged
		head.DamagedSeq = scan.damagedSeq
	}
	return head
}

type streamedLine struct {
	raw      []byte
	consumed int64
	hadNL    bool
	overlong bool
	eof      bool
}

func readJournalScan(path string) (scanState, uint64, error) {
	rc, err := journalOpenHook(path)
	if err != nil {
		return scanState{}, 0, err
	}
	defer func() { _ = rc.Close() }()
	return streamJournalScan(rc)
}

func streamJournalScan(r io.Reader) (scanState, uint64, error) {
	scan := scanState{
		streamed: true,
		rebuilt:  make([]byte, 0, 4096),
		emits:    make([]emitRec, 0),
		lastHash: genesisPrev,
		stopOff:  -1,
	}
	reader := bufio.NewReaderSize(r, 64*1024)
	var scratch []byte
	cursor := streamedScanCursor{seq: 1}
	for {
		done, next, err := advanceStreamedScan(reader, &scratch, &scan, cursor)
		if err != nil {
			return scanState{}, 0, err
		}
		cursor = next
		if done {
			break
		}
	}
	return scan, cursor.badSeq, nil
}

type streamedScanCursor struct {
	seq    uint64
	badSeq uint64
}

type streamedScanStep struct {
	item    streamedLine
	lineOff int64
	seq     uint64
	atEnd   bool
}

func advanceStreamedScan(reader *bufio.Reader, scratch *[]byte, scan *scanState, cursor streamedScanCursor) (bool, streamedScanCursor, error) {
	item, err := nextStreamedLine(reader, scratch)
	if err != nil {
		return true, cursor, err
	}
	if item.consumed == 0 && item.eof {
		return true, cursor, nil
	}
	lineOff := scan.origSize
	scan.origSize += item.consumed
	atEnd, err := readerAtEOF(reader, item.eof)
	if err != nil {
		return true, cursor, err
	}
	cursor.badSeq = stepStreamedScan(scan, streamedScanStep{
		item:    item,
		lineOff: lineOff,
		seq:     cursor.seq,
		atEnd:   atEnd,
	}, cursor.badSeq)
	if scan.stopOff < 0 {
		cursor.seq++
	}
	return scan.torn || item.eof, cursor, nil
}

func stepStreamedScan(scan *scanState, step streamedScanStep, badSeq uint64) uint64 {
	if scan.stopOff >= 0 {
		scan.tail = append(scan.tail, makeTailLine(step.item, step.lineOff))
		return badSeq
	}
	if step.item.overlong && step.atEnd {
		scan.stopOff = step.lineOff
		scan.torn = true
		scan.changed = true
		return 0
	}
	if !step.item.overlong {
		verified := verifyRecord(step.item.raw, step.seq, scan.lastHash)
		if verified.kind == lineOK && step.item.hadNL {
			appendScannedRecord(scan, step.item.raw, verified)
			return 0
		}
		if tornTail(step.atEnd, step.item.hadNL, verified.kind) {
			scan.stopOff = step.lineOff
			scan.torn = true
			scan.changed = true
			return 0
		}
	}
	scan.stopOff = step.lineOff
	scan.tail = append(scan.tail, makeTailLine(step.item, step.lineOff))
	return step.seq
}

func makeTailLine(item streamedLine, lineOff int64) tailLine {
	var raw []byte
	if !item.overlong {
		raw = slices.Clone(item.raw)
	}
	return tailLine{raw: raw, lineOff: lineOff, complete: item.hadNL, overlong: overlongFlag(item)}
}

func overlongFlag(item streamedLine) bool { return item.overlong }

func readerAtEOF(reader *bufio.Reader, sawEOF bool) (bool, error) {
	if sawEOF {
		return true, nil
	}
	_, err := reader.Peek(1)
	if err == nil {
		return false, nil
	}
	if errors.Is(err, io.EOF) {
		return true, nil
	}
	return false, err
}

func nextStreamedLine(reader *bufio.Reader, scratch *[]byte) (streamedLine, error) {
	acc := (*scratch)[:0]
	var consumed int64
	for {
		frag, err := reader.ReadSlice('\n')
		consumed += int64(len(frag))
		if len(acc)+len(frag) > maxLine {
			*scratch = acc[:0]
			return finishOverlongStreamed(reader, frag, consumed, err)
		}
		acc = append(acc, frag...)
		if !errors.Is(err, bufio.ErrBufferFull) {
			*scratch = acc
			return finishBoundedStreamed(acc, consumed, err)
		}
	}
}

func finishOverlongStreamed(reader *bufio.Reader, frag []byte, consumed int64, err error) (streamedLine, error) {
	for errors.Is(err, bufio.ErrBufferFull) {
		frag, err = reader.ReadSlice('\n')
		consumed += int64(len(frag))
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return streamedLine{}, err
	}
	hadNL := len(frag) > 0 && frag[len(frag)-1] == '\n'
	return streamedLine{consumed: consumed, hadNL: hadNL, overlong: true, eof: errors.Is(err, io.EOF)}, nil
}

func finishBoundedStreamed(acc []byte, consumed int64, err error) (streamedLine, error) {
	if err != nil && !errors.Is(err, io.EOF) {
		return streamedLine{}, err
	}
	hadNL := len(acc) > 0 && acc[len(acc)-1] == '\n'
	raw := acc
	if hadNL {
		raw = acc[:len(acc)-1]
	}
	return streamedLine{raw: raw, consumed: consumed, hadNL: hadNL, eof: errors.Is(err, io.EOF)}, nil
}

func scanJournalPrefix(data []byte) (scanState, uint64) {
	scan := scanState{
		orig:     data,
		origSize: int64(len(data)),
		rebuilt:  make([]byte, 0, len(data)),
		emits:    make([]emitRec, 0),
		lastHash: genesisPrev,
		stopOff:  -1,
	}
	lines := splitLines(data)
	endsNL := len(data) > 0 && data[len(data)-1] == '\n'
	scan.lines = lines
	scan.endsNL = endsNL
	for i := range lines {
		badSeq, stop := scanPrefixLine(&scan, i, uint64(i)+1)
		if badSeq > 0 {
			populateBytesTail(&scan, i)
			return scan, badSeq
		}
		if stop {
			break
		}
	}
	return scan, 0
}

func populateBytesTail(scan *scanState, from int) {
	for j := from; j < len(scan.lines); j++ {
		rec := scan.lines[j]
		rawLen := rec.lineEnd - rec.lineOff
		overlong := rawLen+1 > maxLine
		var raw []byte
		if !overlong {
			raw = scan.orig[rec.lineOff:rec.lineEnd]
		}
		complete := j < len(scan.lines)-1 || scan.endsNL
		scan.tail = append(scan.tail, tailLine{raw: raw, lineOff: rec.lineOff, complete: complete, overlong: overlong})
	}
}

type linePosition struct {
	record   record
	seq      uint64
	last     bool
	complete bool
}

func scanPrefixLine(scan *scanState, idx int, seq uint64) (uint64, bool) {
	line := linePosition{
		record:   scan.lines[idx],
		seq:      seq,
		last:     idx == len(scan.lines)-1,
		complete: idx < len(scan.lines)-1 || scan.endsNL,
	}
	rawLen := line.record.lineEnd - line.record.lineOff
	if rawLen+1 > maxLine {
		scan.stopOff = line.record.lineOff
		if line.last {
			scan.torn = true
			scan.changed = true
			return 0, true
		}
		return seq, true
	}
	raw := scan.orig[line.record.lineOff:line.record.lineEnd]
	verified := verifyRecord(raw, line.seq, scan.lastHash)
	if verified.kind == lineOK && line.complete {
		appendScannedRecord(scan, raw, verified)
		return 0, false
	}
	scan.stopOff = line.record.lineOff
	if tornTail(line.last, line.complete, verified.kind) {
		scan.torn = true
		scan.changed = true
		return 0, true
	}
	return seq, true
}

func tornTail(last, complete bool, kind lineKind) bool {
	if !last {
		return false
	}
	return !complete || kind == lineParse || kind == lineCRC || kind == lineHash
}

func appendScannedRecord(scan *scanState, raw []byte, verified record) {
	scan.rebuilt = append(scan.rebuilt, raw...)
	scan.rebuilt = append(scan.rebuilt, '\n')
	scan.lastHash = verified.hash
	scan.emits = append(scan.emits, emitRec{seq: verified.seq, hash: verified.hash, ev: slices.Clone(verified.ev)})
}

type rowFetcher func(seq uint64) (fetchResult, error)

func completeJournalScan(scan *scanState, badSeq uint64, si *sessIndex, fetch rowFetcher) error {
	if badSeq > 0 {
		return repairDamagedLineWith(scan, badSeq, si, fetch)
	}
	if scan.damagedSeq == 0 {
		return restoreTailWith(scan, si, fetch)
	}
	return nil
}

func stageMirrorSuffix(scan *scanState, start, end uint64, fetch rowFetcher) (bool, error) {
	staged := make([]emitRec, 0, end-start+1)
	prevHash := scan.lastHash
	for seq := start; seq <= end; seq++ {
		rec, ok, err := fetchVerifiedWith(seq, prevHash, fetch)
		if err != nil || !ok {
			return false, err
		}
		staged = append(staged, rec)
		prevHash = rec.hash
	}
	prevHash = scan.lastHash
	for _, rec := range staged {
		scan.rebuilt = encodeLine(scan.rebuilt, rec.seq, prevHash, rec.hash, rec.ev)
		scan.emits = append(scan.emits, rec)
		scan.lastHash = rec.hash
		prevHash = rec.hash
	}
	scan.changed = true
	return true, nil
}

func repairDamagedLineWith(scan *scanState, start uint64, si *sessIndex, fetch rowFetcher) error {
	if si == nil || si.head < start {
		scan.damagedSeq = start
		return nil
	}
	ok, err := stageMirrorSuffix(scan, start, si.head, fetch)
	if err != nil {
		return err
	}
	if !ok {
		scan.damagedSeq = start
		return nil
	}
	appendValidTail(scan, start, si.head)
	return nil
}

type tailResumeCursor struct {
	start       uint64
	resume      uint64
	lastCovered uint64
	wantSeq     uint64
	continuing  bool
}

func appendValidTail(scan *scanState, start, resume uint64) {
	cur := tailResumeCursor{
		start:       start,
		resume:      resume,
		lastCovered: start - 1,
		wantSeq:     resume + 1,
	}
	for idx, tl := range scan.tail {
		if idx == 0 && replacedByMirror(tl, start) {
			cur.lastCovered = start
			continue
		}
		if !stepValidTail(scan, tl, &cur) {
			scan.damagedSeq = cur.wantSeq
			return
		}
	}
}

func stepValidTail(scan *scanState, tl tailLine, cur *tailResumeCursor) bool {
	if tl.overlong || !tl.complete {
		return false
	}
	parsed, ok := parseEnvelope(tl.raw)
	if !ok {
		return false
	}
	if !cur.continuing && parsed.seq <= cur.resume {
		if !matchesCoveredMirror(scan, tl.raw, parsed, cur.start, cur.lastCovered) {
			return false
		}
		cur.lastCovered = parsed.seq
		return true
	}
	if validEventJSON(parsed.ev) != nil {
		return false
	}
	cur.continuing = true
	verified := verifyRecord(tl.raw, cur.wantSeq, scan.lastHash)
	if verified.kind != lineOK {
		return false
	}
	appendScannedRecord(scan, tl.raw, verified)
	cur.wantSeq++
	return true
}

func matchesCoveredMirror(scan *scanState, raw []byte, parsed parsedEnvelope, start, lastCovered uint64) bool {
	if parsed.seq < start || parsed.seq <= lastCovered || parsed.seq > uint64(len(scan.emits)) {
		return false
	}
	prev := genesisPrev
	if parsed.seq > 1 {
		prev = scan.emits[parsed.seq-2].hash
	}
	verified := verifyRecord(raw, parsed.seq, prev)
	if verified.kind == lineOK && verified.hash == scan.emits[parsed.seq-1].hash {
		return true
	}
	if parsed.seq != lastCovered+1 {
		return false
	}
	declared, ok := parseHex32(parsed.hash)
	if !ok {
		return true
	}
	computed := hashRecord(parsed.prev, parsed.seq, parsed.ev)
	return !bytes.Equal(declared[:], computed[:])
}

func replacedByMirror(tl tailLine, start uint64) bool {
	if tl.overlong || !tl.complete {
		return true
	}
	parsed, ok := parseEnvelope(tl.raw)
	if !ok || validEventJSON(parsed.ev) != nil {
		return true
	}
	if crc32.Checksum(parsed.ev, castagnoli) != parsed.crc {
		return true
	}
	sum := hashRecord(parsed.prev, parsed.seq, parsed.ev)
	want, ok := parseHex32(parsed.hash)
	if !ok || !bytes.Equal(want[:], sum[:]) {
		return true
	}
	return parsed.seq == start
}

func restoreTailWith(scan *scanState, si *sessIndex, fetch rowFetcher) error {
	if si == nil || si.head <= uint64(len(scan.emits)) {
		return nil
	}
	ok, err := stageMirrorSuffix(scan, uint64(len(scan.emits))+1, si.head, fetch)
	if err != nil {
		return err
	}
	if !ok {
		scan.rebuild = true
	}
	return nil
}

func fetchVerifiedWith(seq uint64, prevHash string, fetch rowFetcher) (emitRec, bool, error) {
	result, err := fetch(seq)
	if err != nil || !result.ok {
		return emitRec{}, false, err
	}
	if hexOfSum(hashRecord(prevHash, seq, result.ev)) != result.hash || !isEventJSON(result.ev) {
		return emitRec{}, false, nil
	}
	return emitRec{seq: seq, hash: result.hash, ev: result.ev}, true, nil
}

func isEventJSON(ev []byte) bool {
	return validEventJSON(ev) == nil
}

type reconcilePlan struct {
	scan      *scanState
	head      SessionHead
	hasMarker bool
	mirror    *sessIndex
}

func applyMirrorReconcile(db *pebble.DB, sid string, plan reconcilePlan, shared bool) (bool, error) {
	if plan.scan.damagedSeq > 0 {
		if mirrorMatches(plan.mirror, plan.scan.emits) {
			return plan.scan.rebuild, upsertSessionDB(db, sid, string(plan.head.Status), plan.head.HeadSeq)
		}
		return plan.scan.rebuild, replaceSessionDB(db, sid, plan.scan.emits, plan.head)
	}
	if !shared && (plan.scan.rebuild || mirrorHashMismatch(plan.mirror, plan.scan.emits)) {
		return true, nil
	}
	if mirrorMatches(plan.mirror, plan.scan.emits) {
		return false, upsertSessionDB(db, sid, string(plan.head.Status), plan.head.HeadSeq)
	}
	return false, replaceSessionDB(db, sid, plan.scan.emits, plan.head)
}

func mirrorMatches(si *sessIndex, emits []emitRec) bool {
	if si == nil || len(si.hashes) != len(emits) {
		return false
	}
	for _, rec := range emits {
		if si.hashes[rec.seq] != rec.hash {
			return false
		}
	}
	return true
}

func (s *Store) persistRepair(sid string, scan *scanState, hasMarker bool) error {
	if scan.stopOff >= 0 {
		if err := s.quarantineSuffix(sid, scan); err != nil {
			return err
		}
	}
	if scan.damagedSeq > 0 && !hasMarker {
		if err := writeMarker(s.sessionDir(sid), scan.damagedSeq); err != nil {
			return err
		}
	}
	return persistRebuiltJournal(s.sessionDir(sid), scan)
}

func (s *Store) quarantineSuffix(sid string, scan *scanState) error {
	dir := s.quarantineDir()
	base := fmt.Sprintf("%s-%d", sid, scan.stopOff)
	for attempt := range 100 {
		candidate := base + ".bin"
		if attempt > 0 {
			candidate = fmt.Sprintf("%s-%d.bin", base, quarantineSeq.Add(1))
		}
		writeErr := s.writeQuarantineSource(dir, candidate, sid, scan)
		if writeErr == nil {
			if message := quarantineMessage(sid, scan, candidate); message != "" {
				slog.Warn(strings.ReplaceAll(strings.ReplaceAll(message, "\r", `\r`), "\n", `\n`))
			}
			return nil
		}
		if !errors.Is(writeErr, os.ErrExist) {
			return fmt.Errorf("journal: quarantine %s: %w", sid, writeErr)
		}
	}
	return fmt.Errorf("journal: quarantine %s: names exhausted", sid)
}

func (s *Store) writeQuarantineSource(dir, name, sid string, scan *scanState) error {
	if !scan.streamed {
		return writeQuarantine(dir, name, scan.orig[scan.stopOff:])
	}
	src, err := os.Open(s.journalPath(sid))
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	if _, err := src.Seek(scan.stopOff, io.SeekStart); err != nil {
		return err
	}
	return streamQuarantine(dir, name, src)
}

func streamQuarantine(dir, name string, src io.Reader) (retErr error) {
	path := filepath.Join(dir, name)
	file, openErr := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if openErr != nil {
		return openErr
	}
	defer func() {
		retErr = errors.Join(retErr, file.Close())
	}()
	if _, copyErr := io.Copy(file, src); copyErr != nil {
		return copyErr
	}
	if syncErr := file.Sync(); syncErr != nil {
		return syncErr
	}
	return syncDir(dir)
}

func quarantineMessage(sid string, scan *scanState, name string) string {
	if scan.torn {
		return fmt.Sprintf("journal: %s: torn tail of %d bytes quarantined", sid, scan.tailLen())
	}
	if scan.damagedSeq > 0 {
		return fmt.Sprintf("journal: %s: damaged at seq %d; quarantined at quarantine/%s", sid, scan.damagedSeq, name)
	}
	return ""
}

func mirrorHashMismatch(si *sessIndex, emits []emitRec) bool {
	if si == nil {
		return false
	}
	for _, rec := range emits {
		hash, ok := si.hashes[rec.seq]
		if ok && hash != rec.hash {
			return true
		}
	}
	return false
}

func persistRebuiltJournal(dir string, scan *scanState) error {
	if (!scan.changed && scan.damagedSeq == 0) || scan.unchanged() {
		return nil
	}
	if scan.torn {
		return persistTornJournal(dir, scan)
	}
	return rewriteJournal(dir, scan.rebuilt)
}

func persistTornJournal(dir string, scan *scanState) error {
	path := filepath.Join(dir, "journal.jsonl")
	if err := truncateJournal(path, int(scan.stopOff)); err != nil {
		return err
	}
	if len(scan.rebuilt) == int(scan.stopOff) {
		return nil
	}
	if err := appendJournalTail(path, scan.rebuilt[scan.stopOff:]); err != nil {
		return err
	}
	return syncDir(dir)
}

func appendJournalTail(path string, data []byte) (retErr error) {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	n, err := file.Write(data)
	if err != nil {
		return err
	}
	if n != len(data) {
		return ioShortWrite(path, n, len(data))
	}
	return file.Sync()
}

func readMarker(dir string) (uint64, bool, error) {
	data, err := os.ReadFile(filepath.Join(dir, "damaged"))
	if errors.Is(err, fs.ErrNotExist) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	seq, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
	if err != nil {
		return 0, false, fmt.Errorf("journal: bad damaged marker: %w", err)
	}
	return seq, true, nil
}

func writeMarker(dir string, seq uint64) error {
	return writeFileSync(filepath.Join(dir, "damaged"), []byte(strconv.FormatUint(seq, 10)+"\n"))
}

func writeFileSync(path string, data []byte) (err error) {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	n, err := file.Write(data)
	if err != nil {
		return err
	}
	if n != len(data) {
		return ioShortWrite(path, n, len(data))
	}
	return file.Sync()
}

func ioShortWrite(path string, written, total int) error {
	return fmt.Errorf("journal: write %s: short write %d of %d", path, written, total)
}

func rewriteJournal(dir string, data []byte) error {
	tmp := filepath.Join(dir, "journal.jsonl.tmp")
	if err := writeFileSync(tmp, data); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dir, "journal.jsonl")); err != nil {
		return err
	}
	return syncDir(dir)
}

func truncateJournal(path string, size int) (retErr error) {
	file, err := os.OpenFile(path, os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	if err := file.Truncate(int64(size)); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	return syncDir(filepath.Dir(path))
}

func writeQuarantine(dir, name string, data []byte) (retErr error) {
	path := filepath.Join(dir, name)
	file, openErr := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if openErr != nil {
		return openErr
	}
	defer func() {
		retErr = errors.Join(retErr, file.Close())
	}()
	written, writeErr := file.Write(data)
	if writeErr != nil {
		return writeErr
	}
	if written != len(data) {
		return ioShortWrite(path, written, len(data))
	}
	if syncErr := file.Sync(); syncErr != nil {
		return syncErr
	}
	return syncDir(dir)
}
