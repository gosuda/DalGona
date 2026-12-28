package journal

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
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
	complete bool
	overlong bool
}

type scanState struct {
	orig       []byte
	origSize   int64
	rebuilt    []byte
	emits      []emitRec
	lastHash   string
	tail       []tailLine
	endsNL     bool
	stopOff    int64
	damagedSeq uint64
	torn       bool
	changed    bool
	rebuild    bool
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
	opened, err := s.openCleanJournal(sid)
	if err != nil || opened.skip {
		return cleanJournal{}, err
	}
	defer func() { _ = opened.rc.Close() }()
	result, ok, err := scanCleanJournal(sid, opened.rc, si)
	if err != nil || !ok {
		return cleanJournal{}, err
	}
	return cleanJournal{result: result, info: opened.info, ok: true}, nil
}

type openedCleanJournal struct {
	rc   io.ReadCloser
	info fs.FileInfo
	skip bool
}

func (s *Store) openCleanJournal(sid string) (openedCleanJournal, error) {
	_, marked, err := readMarker(s.sessionDir(sid))
	if err != nil {
		return openedCleanJournal{}, err
	}
	if marked {
		return openedCleanJournal{skip: true}, nil
	}
	path := s.journalPath(sid)
	info, err := os.Stat(path)
	if err != nil {
		return openedCleanJournal{}, err
	}
	stream, err := s.openJournalStream(path)
	if err != nil {
		return openedCleanJournal{}, err
	}
	return openedCleanJournal{rc: stream.rc, info: info}, nil
}

func scanCleanJournal(sid string, rc io.Reader, si *sessIndex) (reconcileResult, bool, error) { //nolint:gocognit // journal corruption classes must stay in one ordered scanner
	empty := reconcileResult{}
	reader := bufio.NewReaderSize(rc, 64*1024)
	var scratch []byte
	prev := genesisPrev
	var seq uint64
	for {
		line, hadNL, readErr := readJournalLine(reader, &scratch)
		if errors.Is(readErr, errLineTooLong) {
			return empty, false, nil
		}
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
		if readErr == nil {
			continue
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		return empty, false, readErr
	}
	return cleanResult(sid, si, seq, prev)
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

func (s *Store) scanJournalFile(sid string) (scanState, uint64, error) {
	stream, err := s.openJournalStream(s.journalPath(sid))
	if err != nil {
		return scanState{}, 0, fmt.Errorf("journal: read %s: %w", sid, err)
	}
	defer func() { _ = stream.rc.Close() }()
	scan, badSeq, scanErr := scanJournalReader(stream.rc, stream.size)
	if scanErr != nil {
		return scanState{}, 0, fmt.Errorf("journal: read %s: %w", sid, scanErr)
	}
	return scan, badSeq, nil
}

func scanJournalReader(rc io.Reader, size int64) (scanState, uint64, error) {
	capHint := int(min(size, maxLine))
	if capHint < 0 {
		capHint = 0
	}
	scan := scanState{
		origSize: size,
		rebuilt:  make([]byte, 0, capHint),
		emits:    make([]emitRec, 0),
		lastHash: genesisPrev,
		stopOff:  -1,
	}
	reader := bufio.NewReaderSize(rc, 64*1024)
	var scratch []byte
	var offset int64
	var seq uint64
	for {
		counted, readErr := readJournalLineCounted(reader, &scratch)
		if counted.count == 0 && errors.Is(readErr, io.EOF) {
			scan.endsNL = offset > 0
			return scan, 0, nil
		}
		seq++
		atEOF, peekErr := readerAtEOF(reader, readErr)
		if peekErr != nil {
			return scanState{}, 0, peekErr
		}
		badSeq, stop, err := consumeScannedLine(&scan, reader, &scratch, scannedChunk{
			offset: offset, seq: seq, line: counted.line, hadNL: counted.hadNL, atEOF: atEOF, readErr: readErr,
		})
		if err != nil {
			return scanState{}, 0, err
		}
		if stop {
			return scan, badSeq, nil
		}
		offset += counted.count
	}
}

type scannedChunk struct {
	offset  int64
	seq     uint64
	line    []byte
	hadNL   bool
	atEOF   bool
	readErr error
}

func readerAtEOF(reader *bufio.Reader, readErr error) (bool, error) {
	if errors.Is(readErr, io.EOF) {
		return true, nil
	}
	if readErr != nil && !errors.Is(readErr, errLineTooLong) {
		return false, readErr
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

func consumeScannedLine(scan *scanState, reader *bufio.Reader, scratch *[]byte, chunk scannedChunk) (uint64, bool, error) { //nolint:cyclop // journal corruption classes must stay in one ordered scanner
	if chunk.readErr != nil && !errors.Is(chunk.readErr, io.EOF) && !errors.Is(chunk.readErr, errLineTooLong) {
		return 0, true, chunk.readErr
	}
	overlong := errors.Is(chunk.readErr, errLineTooLong)
	kind := lineParse
	var verified record
	if !overlong {
		verified = verifyRecord(chunk.line, chunk.seq, scan.lastHash)
		kind = verified.kind
	}
	if !overlong && kind == lineOK && chunk.hadNL {
		appendScannedRecord(scan, chunk.line, verified)
		return 0, chunk.atEOF, nil
	}
	scan.stopOff = chunk.offset
	if tornTail(chunk.atEOF, chunk.hadNL, kind) {
		scan.torn = true
		scan.changed = true
		return 0, true, nil
	}
	first := tailLine{complete: chunk.hadNL, overlong: overlong}
	if !overlong {
		first.raw = slices.Clone(chunk.line)
	}
	scan.tail = append(scan.tail, first)
	if !chunk.atEOF {
		if err := collectRemainingTail(scan, reader, scratch); err != nil {
			return 0, true, err
		}
	}
	return chunk.seq, true, nil
}

func collectRemainingTail(scan *scanState, reader *bufio.Reader, scratch *[]byte) error {
	for {
		counted, readErr := readJournalLineCounted(reader, scratch)
		if counted.count == 0 && errors.Is(readErr, io.EOF) {
			return nil
		}
		if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, errLineTooLong) {
			return readErr
		}
		overlong := errors.Is(readErr, errLineTooLong)
		item := tailLine{complete: counted.hadNL, overlong: overlong}
		if !overlong {
			item.raw = slices.Clone(counted.line)
		}
		scan.tail = append(scan.tail, item)
		if errors.Is(readErr, io.EOF) {
			return nil
		}
	}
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
	return (scan.changed || scan.damagedSeq > 0) && !scanMatchesOrig(scan)
}

func scanMatchesOrig(scan *scanState) bool {
	if scan.orig != nil {
		return bytes.Equal(scan.orig, scan.rebuilt)
	}
	return scan.stopOff < 0 && !scan.changed && int64(len(scan.rebuilt)) == scan.origSize
}

func sessionHeadFromScan(sid string, scan *scanState) SessionHead {
	head := SessionHead{ID: sid, HeadSeq: uint64(len(scan.emits)), Status: SessionOK}
	if scan.damagedSeq > 0 {
		head.Status = SessionDamaged
		head.DamagedSeq = scan.damagedSeq
	}
	return head
}

func scanJournalPrefix(data []byte) (scanState, uint64) {
	scan, badSeq, _ := scanJournalReader(bytes.NewReader(data), int64(len(data)))
	scan.orig = data
	return scan, badSeq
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
	reconcileTail(scan, start, si.head-start+1)
	return nil
}

type tailReconciler struct {
	scan          *scanState
	baseEmits     int
	baseRebuilt   int
	baseHash      string
	corruptBudget uint64
	corruptUsed   uint64
	mirroredSeen  map[uint64]bool
	minSeq        uint64
	inTail        bool
}

func reconcileTail(scan *scanState, start, corruptBudget uint64) {
	rec := tailReconciler{
		scan:          scan,
		baseEmits:     len(scan.emits),
		baseRebuilt:   len(scan.rebuilt),
		baseHash:      scan.lastHash,
		corruptBudget: corruptBudget,
		mirroredSeen:  make(map[uint64]bool),
		minSeq:        1,
	}
	if start > 1 {
		rec.minSeq = start - 1
	}
	for _, item := range scan.tail {
		if !rec.step(item, start) {
			return
		}
	}
	scan.changed = true
}

func (r *tailReconciler) step(item tailLine, start uint64) bool {
	if item.overlong || !item.complete {
		return r.consumeCorrupt()
	}
	env, ok := parseEnvelope(item.raw)
	if !ok {
		return r.consumeCorrupt()
	}
	if r.matchesKnownEmit(item.raw, env) {
		return r.consumeKnown(env.seq, start)
	}
	wantSeq := uint64(len(r.scan.emits)) + 1
	verified := verifyRecord(item.raw, wantSeq, r.scan.lastHash)
	if verified.kind == lineOK {
		appendScannedRecord(r.scan, item.raw, verified)
		r.minSeq = wantSeq
		r.inTail = true
		return true
	}
	return r.conflictOrCorrupt(item.raw, env)
}

func (r *tailReconciler) conflictOrCorrupt(raw []byte, env parsedEnvelope) bool {
	if env.seq >= uint64(r.baseEmits)+1 && env.seq <= uint64(len(r.scan.emits)) { //nolint:gosec // nonnegative int lengths cannot overflow uint64
		expectedPrev := genesisPrev
		if env.seq > 1 {
			expectedPrev = r.scan.emits[env.seq-2].hash
		}
		if env.prev != expectedPrev {
			return true
		}
		if verifyRecord(raw, env.seq, env.prev).kind == lineOK {
			r.rollbackAmbiguous(env.seq)
			return false
		}
	}
	if env.seq > uint64(r.baseEmits) { //nolint:gosec // baseEmits is a nonnegative int length
		r.failCurrent()
		return false
	}
	return r.consumeCorrupt()
}

func (r *tailReconciler) matchesKnownEmit(raw []byte, env parsedEnvelope) bool {
	if env.seq == 0 || env.seq > uint64(len(r.scan.emits)) {
		return false
	}
	prev := genesisPrev
	if env.seq > 1 {
		prev = r.scan.emits[env.seq-2].hash
	}
	verified := verifyRecord(raw, env.seq, prev)
	return verified.kind == lineOK && verified.hash == r.scan.emits[env.seq-1].hash
}

func (r *tailReconciler) consumeKnown(seq, start uint64) bool {
	if seq < r.minSeq {
		r.failCurrent()
		return false
	}
	r.minSeq = seq
	if seq >= start && seq <= uint64(r.baseEmits) && !r.mirroredSeen[seq] { //nolint:gosec // baseEmits is a nonnegative int length
		r.mirroredSeen[seq] = true
		if uint64(len(r.mirroredSeen))+r.corruptUsed > r.corruptBudget {
			r.failCurrent()
			return false
		}
	}
	return true
}

func (r *tailReconciler) consumeCorrupt() bool {
	if !r.inTail && r.corruptUsed+uint64(len(r.mirroredSeen)) < r.corruptBudget {
		r.corruptUsed++
		return true
	}
	r.failCurrent()
	return false
}

func (r *tailReconciler) failCurrent() {
	r.scan.damagedSeq = uint64(len(r.scan.emits)) + 1
}

func (r *tailReconciler) rollbackAmbiguous(conflictSeq uint64) {
	keep := int(conflictSeq - 1) //nolint:gosec // conflictSeq is bounded by the in-memory emits length at the sole call site
	if keep <= r.baseEmits {
		r.scan.emits = r.scan.emits[:r.baseEmits]
		r.scan.rebuilt = r.scan.rebuilt[:r.baseRebuilt]
		r.scan.lastHash = r.baseHash
		r.scan.damagedSeq = uint64(r.baseEmits) + 1 //nolint:gosec // baseEmits is a nonnegative int length
		return
	}
	r.scan.emits = r.scan.emits[:keep]
	r.scan.lastHash = r.scan.emits[keep-1].hash
	rebuilt := r.scan.rebuilt[:r.baseRebuilt]
	prev := r.baseHash
	for _, rec := range r.scan.emits[r.baseEmits:] {
		rebuilt = encodeLine(rebuilt, rec.seq, prev, rec.hash, rec.ev)
		prev = rec.hash
	}
	r.scan.rebuilt = rebuilt
	r.scan.damagedSeq = conflictSeq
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
		quarantinedBytes, writeErr := s.writeQuarantineSource(sid, dir, candidate, scan)
		if writeErr == nil {
			if message := quarantineMessage(sid, scan, candidate, quarantinedBytes); message != "" {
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

func (s *Store) writeQuarantineSource(sid, dir, name string, scan *scanState) (int64, error) {
	if scan.orig != nil {
		data := scan.orig[scan.stopOff:]
		return int64(len(data)), writeQuarantine(dir, name, data)
	}
	src, err := os.Open(s.journalPath(sid))
	if err != nil {
		return 0, err
	}
	defer func() { _ = src.Close() }()
	if _, err := src.Seek(scan.stopOff, io.SeekStart); err != nil {
		return 0, err
	}
	return writeQuarantineReader(dir, name, src)
}

func quarantineMessage(sid string, scan *scanState, name string, quarantinedBytes int64) string {
	if scan.torn {
		return fmt.Sprintf("journal: %s: torn tail of %d bytes quarantined", sid, quarantinedBytes)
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
	if (!scan.changed && scan.damagedSeq == 0) || scanMatchesOrig(scan) {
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

func writeQuarantine(dir, name string, data []byte) error {
	_, err := writeQuarantineReader(dir, name, bytes.NewReader(data))
	return err
}

func writeQuarantineReader(dir, name string, src io.Reader) (_ int64, retErr error) {
	path := filepath.Join(dir, name)
	file, openErr := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if openErr != nil {
		return 0, openErr
	}
	defer func() {
		retErr = errors.Join(retErr, file.Close())
	}()
	written, copyErr := io.Copy(file, src)
	if copyErr != nil {
		return written, copyErr
	}
	if syncErr := file.Sync(); syncErr != nil {
		return written, syncErr
	}
	if dirErr := syncDir(dir); dirErr != nil {
		return written, dirErr
	}
	return written, nil
}
