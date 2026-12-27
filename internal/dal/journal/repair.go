package journal

import (
	"bufio"
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/cockroachdb/pebble/v2"
)

const noSeq = ^uint64(0)

type reconcileResult struct {
	head     SessionHead
	lastHash string
	rebuild  bool
}

type scanState struct {
	orig       []byte
	omitted    int64
	rebuilt    []byte
	mirrorFork []byte
	emits      []emitRec
	lastHash   string
	lines      []record
	endsNL     bool
	stopOff    int64
	damagedSeq uint64
	ceiling    uint64
	torn       bool
	changed    bool
	rebuild    bool
}

func (scan *scanState) unchanged() bool {
	return scan.omitted == 0 && bytes.Equal(scan.orig, scan.rebuilt)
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
		rebuilt, reconcileErr := s.reconcileOne(entry.Name())
		if reconcileErr != nil {
			return false, reconcileErr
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
	if err = upsertSession(s.mirror, sid, string(SessionOK), verified.head.HeadSeq); err != nil {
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
	result, ok, err := scanCleanReader(sid, file, si)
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

func scanCleanReader(sid string, r io.Reader, si *sessIndex) (reconcileResult, bool, error) {
	reader := bufio.NewReaderSize(r, 64*1024)
	var scratch []byte
	prev := genesisPrev
	var seq uint64
	for {
		line, readErr := readJournalLine(reader, &scratch)
		if errors.Is(readErr, io.EOF) && line.data == nil {
			return cleanResult(sid, si, seq, prev)
		}
		if errors.Is(readErr, errLineTooLong) || errors.Is(readErr, io.EOF) {
			return reconcileResult{}, false, nil
		}
		if readErr != nil {
			return reconcileResult{}, false, fmt.Errorf("journal: read %s: %w", sid, readErr)
		}
		seq++
		next, ok := checkCleanLine(si, line.data, seq, prev)
		if !ok {
			return reconcileResult{}, false, nil
		}
		prev = next
	}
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
	scan, badSeq, err := s.scanJournalFile(sid)
	if err != nil {
		return reconcileResult{}, err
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
	head        SessionHead
	rebuild     bool
	applied     bool
	unpublished error
}

func (s *Store) scanSessionInDB(spec loadSessionSpec, mirror *sessIndex) (sessionStepResult, error) {
	var step sessionStepResult
	if err := s.mirror.withDB(func(db *pebble.DB) error {
		var serr error
		step, serr = s.completeSessionStep(db, spec, mirror)
		return cmp.Or(serr, step.unpublished)
	}); err != nil {
		return sessionStepResult{}, err
	}
	return step, nil
}

func (s *Store) completeSessionStep(db *pebble.DB, spec loadSessionSpec, mirror *sessIndex) (sessionStepResult, error) {
	evidence := mirror
	if spec.hasMarker {
		if err := syncMarker(s.sessionDir(spec.sid), s.dirSync); err != nil {
			return sessionStepResult{}, err
		}
		var err error
		if evidence, err = mirrorBeforeMarker(db, spec); err != nil {
			return sessionStepResult{}, err
		}
		spec.scan.ceiling = spec.markerSeq - 1
	}
	if err := completeJournalScan(spec.scan, spec.badSeq, evidence, func(seq uint64) (fetchResult, error) {
		return fetchRowDB(db, spec.sid, seq)
	}); err != nil {
		return sessionStepResult{}, err
	}
	if spec.hasMarker {
		cutAtMarker(spec.scan, spec.markerSeq)
	}
	head := sessionHeadFromScan(spec.sid, spec.scan)
	if persistRepairNeeded(spec.scan, spec.hasMarker) {
		return sessionStepResult{head: head}, nil
	}
	plan := reconcilePlan{scan: spec.scan, head: head, hasMarker: spec.hasMarker, mirror: mirror}
	rebuild, err := applyMirrorReconcile(db, spec.sid, plan, s.shared)
	return sessionStepResult{head: head, rebuild: rebuild, applied: true, unpublished: err}, nil
}

func mirrorBeforeMarker(db *pebble.DB, spec loadSessionSpec) (*sessIndex, error) {
	events := map[string]*sessIndex{}
	if err := scanSessionEvents(db, spec.sid, func(seq uint64, hash string) {
		if seq < spec.markerSeq {
			indexEvent(events, spec.sid, seq, hash)
		}
	}); err != nil {
		return nil, fmt.Errorf("journal: load mirror index %s: %w", spec.sid, err)
	}
	return events[spec.sid], nil
}

func cutAtMarker(scan *scanState, markerSeq uint64) {
	cutChain(scan, markerSeq)
	markDamaged(scan)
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
	if scan.stopOff >= 0 || len(scan.mirrorFork) > 0 || (scan.damagedSeq > 0 && !hasMarker) {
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

func (s *Store) scanJournalFile(sid string) (scanState, uint64, error) {
	file, err := os.Open(s.journalPath(sid))
	if err != nil {
		return scanState{}, 0, fmt.Errorf("journal: read %s: %w", sid, err)
	}
	defer func() { _ = file.Close() }()
	kept, omitted, err := readBoundedJournal(file)
	if err != nil {
		return scanState{}, 0, fmt.Errorf("journal: read %s: %w", sid, err)
	}
	scan, badSeq := scanJournalPrefix(kept)
	scan.omitted = omitted
	return scan, badSeq, nil
}

func readBoundedJournal(source io.Reader) ([]byte, int64, error) {
	reader := bufio.NewReaderSize(source, 64*1024)
	var scratch, kept []byte
	var omitted int64
	for {
		line, err := readJournalLine(reader, &scratch)
		kept = append(kept, line.data...)
		if line.ended {
			kept = append(kept, '\n')
		}
		omitted += line.omitted
		if errors.Is(err, io.EOF) {
			return kept, omitted, nil
		}
		if err != nil && !errors.Is(err, errLineTooLong) {
			return nil, 0, err
		}
	}
}

func (scan *scanState) size() int64 {
	return int64(len(scan.orig)) + scan.omitted
}

func scanJournalPrefix(data []byte) (scanState, uint64) {
	scan := scanState{
		orig:     data,
		rebuilt:  make([]byte, 0, len(data)),
		emits:    make([]emitRec, 0),
		lastHash: genesisPrev,
		stopOff:  -1,
		ceiling:  noSeq,
	}
	lines := splitLines(data)
	endsNL := len(data) > 0 && data[len(data)-1] == '\n'
	scan.lines = lines
	scan.endsNL = endsNL
	for i := range lines {
		badSeq, stop := scanPrefixLine(&scan, i, uint64(i)+1)
		if badSeq > 0 {
			return scan, badSeq
		}
		if stop {
			break
		}
	}
	return scan, 0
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
	raw := scan.orig[line.record.lineOff:line.record.lineEnd]
	verified := verifyRecord(raw, line.seq, scan.lastHash)
	if verified.kind == lineOK && line.complete {
		appendScannedRecord(scan, raw, emitRec{seq: verified.seq, hash: verified.hash, ev: verified.ev})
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

func appendScannedRecord(scan *scanState, raw []byte, rec emitRec) {
	scan.rebuilt = append(scan.rebuilt, raw...)
	scan.rebuilt = append(scan.rebuilt, '\n')
	scan.lastHash = rec.hash
	scan.emits = append(scan.emits, rec)
}

type rowFetcher func(seq uint64) (fetchResult, error)

type sourceRecord struct {
	emitRec
	prev   string
	raw    []byte
	usable bool
}

type chainEvidence struct {
	prefix     []emitRec
	records    map[uint64]sourceRecord
	mirrored   []sourceRecord
	unread     uint64
	unreadLast bool
	restored   uint64
	head       uint64
	conflict   uint64
	repeat     uint64
	repeated   uint64
}

func completeJournalScan(scan *scanState, badSeq uint64, si *sessIndex, fetch rowFetcher) error {
	evidence := chainEvidence{
		prefix:   scan.emits,
		records:  map[uint64]sourceRecord{},
		head:     uint64(len(scan.emits)),
		conflict: noSeq,
		repeat:   noSeq,
	}
	if badSeq > 0 {
		scan.changed = true
		evidence.addJournalTail(scan)
	}
	if err := evidence.addMirror(si, scan.ceiling, fetch); err != nil {
		return err
	}
	stop := min(evidence.conflict, evidence.repeat)
	extendChain(scan, evidence.records, stop)
	reached := uint64(len(scan.emits))
	if reached < evidence.head || reached+1 == stop || evidence.hidesRecord() {
		markDamaged(scan)
		scan.mirrorFork = evidence.displacedMirror(reached)
		return nil
	}
	scan.rebuild = si != nil && si.head > reached
	return nil
}

func (e *chainEvidence) addJournalTail(scan *scanState) {
	for _, line := range scan.lines[len(scan.emits):] {
		raw := scan.orig[line.lineOff:line.lineEnd]
		rec := verifyRecordBody(raw)
		if rec.seq == 0 || !authenticRecord(rec) {
			e.unread++
			e.unreadLast = true
			continue
		}
		if e.hashAt(rec.seq) == rec.hash {
			e.repeat = min(e.repeat, e.head+1)
			e.repeated = max(e.repeated, rec.seq)
		}
		if rec.seq > e.head {
			e.unreadLast = false
		}
		e.add(sourceRecord{
			emitRec: emitRec{seq: rec.seq, hash: rec.hash, ev: rec.ev},
			prev:    rec.prev,
			raw:     raw,
			usable:  rec.kind == lineOK,
		})
	}
}

func (e *chainEvidence) addMirror(si *sessIndex, ceiling uint64, fetch rowFetcher) error {
	if si == nil {
		return nil
	}
	previous, complete, broken := "", uint64(1), si.head+1
	for seq := uint64(1); seq <= si.head; seq++ {
		if e.agrees(si, seq) {
			previous = ""
			continue
		}
		row, err := fetch(seq)
		if err != nil {
			return err
		}
		known := e.hashAt(seq - 1)
		if rec, ok := verifyMirrorRow(row, seq, previous, known, si.hashes[seq-1]); ok {
			e.mirrored = append(e.mirrored, rec)
			previous = rec.hash
			continue
		}
		previous = hexOfSum(hashRecord(cmp.Or(previous, known), seq, row.ev))
		complete = seq + 1
		broken = min(broken, seq)
	}
	if min(e.repeated, ceiling) < broken {
		e.repeat = noSeq
	}
	for _, rec := range e.mirrored {
		rec.usable = rec.seq >= complete
		if e.hashAt(rec.seq) == "" {
			e.restored++
		}
		e.add(rec)
	}
	return nil
}

func (e *chainEvidence) agrees(si *sessIndex, seq uint64) bool {
	if e.repeat != noSeq || seq >= e.conflict || seq > uint64(len(e.prefix)) {
		return false
	}
	hash, ok := si.hashes[seq]
	return !ok || hash == e.prefix[seq-1].hash
}

func verifyMirrorRow(row fetchResult, seq uint64, parents ...string) (sourceRecord, bool) {
	if !row.ok || validEventJSON(row.ev) != nil {
		return sourceRecord{}, false
	}
	for _, prev := range parents {
		if prev == "" || hexOfSum(hashRecord(prev, seq, row.ev)) != row.hash {
			continue
		}
		line := encodeLine(nil, seq, prev, row.hash, row.ev)
		return sourceRecord{
			emitRec: emitRec{seq: seq, hash: row.hash, ev: row.ev},
			prev:    prev,
			raw:     line[:len(line)-1],
		}, true
	}
	return sourceRecord{}, false
}

func (e *chainEvidence) hashAt(seq uint64) string {
	if seq == 0 {
		return genesisPrev
	}
	if seq <= uint64(len(e.prefix)) {
		return e.prefix[seq-1].hash
	}
	return e.records[seq].hash
}

func (e *chainEvidence) add(rec sourceRecord) {
	e.head = max(e.head, rec.seq)
	known := e.hashAt(rec.seq)
	if known != "" && known != rec.hash {
		e.conflict = min(e.conflict, rec.seq)
		return
	}
	if !e.records[rec.seq].usable {
		e.records[rec.seq] = rec
	}
}

func extendChain(scan *scanState, records map[uint64]sourceRecord, stop uint64) {
	cutChain(scan, stop)
	for next := uint64(len(scan.emits)) + 1; next != stop; next++ {
		rec, ok := records[next]
		if !ok || !rec.usable || rec.prev != scan.lastHash {
			return
		}
		appendScannedRecord(scan, rec.raw, rec.emitRec)
		scan.changed = true
	}
}

func (e *chainEvidence) hidesRecord() bool {
	return e.unreadLast || e.unread > e.restored
}

func (e *chainEvidence) displacedMirror(reached uint64) []byte {
	var lines []byte
	for _, rec := range e.mirrored {
		if rec.seq > reached {
			lines = append(lines, rec.raw...)
			lines = append(lines, '\n')
		}
	}
	return lines
}

func markDamaged(scan *scanState) {
	scan.damagedSeq = uint64(len(scan.emits)) + 1
	scan.torn = false
	scan.rebuild = false
}

func cutChain(scan *scanState, seq uint64) {
	if uint64(len(scan.emits)) < seq {
		return
	}
	for uint64(len(scan.emits)) >= seq {
		scan.emits = scan.emits[:len(scan.emits)-1]
		previous := bytes.LastIndexByte(scan.rebuilt[:len(scan.rebuilt)-1], '\n')
		scan.rebuilt = scan.rebuilt[:previous+1]
	}
	scan.lastHash = genesisPrev
	if n := len(scan.emits); n > 0 {
		scan.lastHash = scan.emits[n-1].hash
	}
	cut := int64(len(scan.rebuilt))
	if scan.stopOff < 0 || cut < scan.stopOff {
		scan.stopOff = cut
	}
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
	if scan.stopOff >= 0 || len(scan.mirrorFork) > 0 {
		if err := s.quarantineSuffix(sid, scan); err != nil {
			return err
		}
	}
	if scan.damagedSeq > 0 && !hasMarker {
		if err := writeMarker(s.sessionDir(sid), scan.damagedSeq, s.dirSync); err != nil {
			return err
		}
	}
	return persistRebuiltJournal(s.sessionDir(sid), scan)
}

func (s *Store) quarantineSuffix(sid string, scan *scanState) error {
	offset := scan.stopOff
	if offset < 0 {
		offset = scan.size()
	}
	name, err := s.quarantineJournal(sid, scan, offset)
	if err != nil {
		return err
	}
	forkName, err := s.quarantineBytes(sid, offset, memorySection(scan.mirrorFork))
	if err != nil {
		return err
	}
	if message := quarantineMessage(sid, scan, cmp.Or(name, forkName)); message != "" {
		slog.Warn(strings.ReplaceAll(strings.ReplaceAll(message, "\r", `\r`), "\n", `\n`))
	}
	return nil
}

func (s *Store) quarantineJournal(sid string, scan *scanState, offset int64) (string, error) {
	if scan.omitted == 0 {
		return s.quarantineBytes(sid, offset, memorySection(scan.orig[offset:]))
	}
	file, err := os.Open(s.journalPath(sid))
	if err != nil {
		return "", fmt.Errorf("journal: quarantine %s: %w", sid, err)
	}
	defer func() { _ = file.Close() }()
	return s.quarantineBytes(sid, offset, io.NewSectionReader(file, offset, scan.size()-offset))
}

func memorySection(content []byte) *io.SectionReader {
	return io.NewSectionReader(bytes.NewReader(content), 0, int64(len(content)))
}

func (s *Store) quarantineBytes(sid string, offset int64, source *io.SectionReader) (string, error) {
	if source.Size() == 0 {
		return "", nil
	}
	dir := s.quarantineDir()
	base := fmt.Sprintf("%s-%d", sid, offset)
	for attempt := range 100 {
		candidate := base + ".bin"
		if attempt > 0 {
			candidate = fmt.Sprintf("%s-%d.bin", base, quarantineSeq.Add(1))
		}
		writeErr := writeQuarantine(dir, candidate, source)
		if writeErr == nil {
			return candidate, nil
		}
		if !errors.Is(writeErr, os.ErrExist) {
			return "", fmt.Errorf("journal: quarantine %s: %w", sid, writeErr)
		}
	}
	return "", fmt.Errorf("journal: quarantine %s: names exhausted", sid)
}

func quarantineMessage(sid string, scan *scanState, name string) string {
	if scan.torn {
		return fmt.Sprintf("journal: %s: torn tail of %d bytes quarantined", sid, scan.size()-scan.stopOff)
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
		if hash, ok := si.hashes[rec.seq]; ok && hash != rec.hash {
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
	text := strings.TrimSpace(string(data))
	if text == "" {
		return 0, false, nil
	}
	seq, err := strconv.ParseUint(text, 10, 64)
	if err != nil {
		return 0, false, fmt.Errorf("journal: bad damaged marker: %w", err)
	}
	return max(seq, 1), true, nil
}

func writeMarker(dir string, seq uint64, dirSync func(string) error) error {
	if err := writeFileSync(filepath.Join(dir, "damaged"), []byte(strconv.FormatUint(seq, 10)+"\n")); err != nil {
		return err
	}
	return dirSync(dir)
}

func syncMarker(dir string, dirSync func(string) error) error {
	file, err := os.OpenFile(filepath.Join(dir, "damaged"), os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("journal: open damaged marker: %w", err)
	}
	if err = errors.Join(file.Sync(), file.Close()); err != nil {
		return fmt.Errorf("journal: sync damaged marker: %w", err)
	}
	return dirSync(dir)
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
	if err = file.Truncate(int64(size)); err != nil {
		return err
	}
	if err = file.Sync(); err != nil {
		return err
	}
	return syncDir(filepath.Dir(path))
}

func writeQuarantine(dir, name string, source *io.SectionReader) (retErr error) {
	path := filepath.Join(dir, name)
	file, openErr := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if openErr != nil {
		return openErr
	}
	if _, copyErr := io.CopyN(file, source, source.Size()); copyErr != nil {
		return errors.Join(fmt.Errorf("journal: copy to %s: %w", path, copyErr), file.Close(), os.Remove(path))
	}
	defer func() {
		retErr = errors.Join(retErr, file.Close())
	}()
	if syncErr := file.Sync(); syncErr != nil {
		return syncErr
	}
	return syncDir(dir)
}
