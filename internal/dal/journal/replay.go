package journal

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
)

var errLineTooLong = errors.New("journal: line exceeds 16 MiB")

func (s *Store) Replay(session string, fn func(seq uint64, ev []byte) error) error {
	snap, err := s.beginReplay(session)
	if err != nil {
		return err
	}
	if snap.reader == nil {
		return nil
	}
	cursor := replayCursor{session: session, seq: 1, prevHash: genesisPrev, fn: fn, openTail: s.shared}
	replayErr := replayStream(snap.reader, snap.file, snap.limit, &cursor)
	if closeErr := snap.reader.Close(); closeErr != nil || replayErr != nil {
		return errors.Join(replayErr, closeErr)
	}
	if snap.damaged {
		return &DamageError{Session: session, Seq: snap.damagedSeq}
	}
	return nil
}

type replaySnapshot struct {
	reader     io.ReadCloser
	file       *os.File
	limit      int64
	damaged    bool
	damagedSeq uint64
}

func (s *Store) beginReplay(session string) (replaySnapshot, error) {
	l := s.lockFor(session)
	l.Lock()
	defer l.Unlock()
	if s.shared && !s.journalStillMissing(session) {
		if err := s.refreshUnowned(session); err != nil {
			return replaySnapshot{}, err
		}
	}
	s.mu.Lock()
	st := s.sessions[session]
	var snap replaySnapshot
	known := false
	if st != nil {
		known = st.seq != 0
		snap.damaged, snap.damagedSeq = st.damaged, st.damagedSeq
	}
	s.mu.Unlock()
	return s.openReplay(session, known, snap)
}

func (s *Store) openReplay(session string, known bool, snap replaySnapshot) (replaySnapshot, error) {
	stream, err := s.openJournalStream(s.journalPath(session))
	if errors.Is(err, fs.ErrNotExist) {
		if !known {
			return replaySnapshot{}, nil
		}
		return replaySnapshot{}, fmt.Errorf("journal: thread %s journal missing", session)
	}
	if err != nil {
		return replaySnapshot{}, err
	}
	snap.reader, snap.file, snap.limit = stream.rc, stream.file, stream.size
	return snap, nil
}

type journalStream struct {
	rc   io.ReadCloser
	file *os.File
	size int64
}

func (s *Store) openJournalStream(path string) (journalStream, error) {
	if s != nil && s.openJournalRead != nil {
		rc, size, err := s.openJournalRead(path)
		return journalStream{rc: rc, size: size}, err
	}
	file, err := os.Open(path)
	if err != nil {
		return journalStream{}, err
	}
	info, err := file.Stat()
	if err != nil {
		return journalStream{}, errors.Join(err, file.Close())
	}
	return journalStream{rc: file, file: file, size: info.Size()}, nil
}

type replayCursor struct {
	session     string
	seq         uint64
	prevHash    string
	fn          func(uint64, []byte) error
	recordFn    func(uint64, string, []byte) error
	openTail    bool
	collectFrom uint64
	records     []emitRec
	collect     func(emitRec)
	end         int64
	bad         int64
}

type replayScanner struct {
	file    *os.File
	limit   int64
	cursor  *replayCursor
	reader  *bufio.Reader
	scratch []byte
}

func replayFile(file *os.File, limit int64, cursor *replayCursor) error {
	return replayStream(file, file, limit, cursor)
}

func replayStream(rc io.Reader, file *os.File, limit int64, cursor *replayCursor) error {
	scanner := &replayScanner{
		file:   file,
		limit:  limit,
		cursor: cursor,
		reader: bufio.NewReaderSize(io.LimitReader(rc, limit), 64*1024),
	}
	for {
		counted, readErr := readJournalLineCounted(scanner.reader, &scanner.scratch)
		stop, err := scanner.chunk(counted.line, counted.hadNL, counted.count, readErr)
		if err != nil {
			return err
		}
		if stop {
			return nil
		}
	}
}

func (s *replayScanner) chunk(line []byte, hadNL bool, count int64, readErr error) (bool, error) {
	if errors.Is(readErr, errLineTooLong) {
		s.cursor.bad = count
		return true, s.overlongErr(hadNL)
	}
	if line != nil && (hadNL || !s.cursor.openTail) {
		if s.cutShort(hadNL, readErr) {
			return true, nil
		}
		if err := s.cursor.replayLine(line, hadNL); err != nil {
			s.cursor.bad = count
			return true, err
		}
		s.cursor.end += count
	}
	if readErr == nil {
		return false, nil
	}
	if errors.Is(readErr, io.EOF) {
		return true, nil
	}
	return true, readErr
}

func (s *replayScanner) overlongErr(hadNL bool) error {
	if !hadNL && (s.cursor.openTail || s.cutShort(false, io.EOF)) {
		return nil
	}
	return &DamageError{Session: s.cursor.session, Seq: s.cursor.seq, LineTooLong: true}
}

func (s *replayScanner) cutShort(hadNL bool, readErr error) bool {
	if hadNL || s.cursor.openTail || !errors.Is(readErr, io.EOF) || s.file == nil {
		return false
	}
	grown, err := fileGrownBeyond(s.file, s.limit)
	return err == nil && grown
}

func fileGrownBeyond(file *os.File, limit int64) (bool, error) {
	info, err := file.Stat()
	if err != nil {
		return false, err
	}
	return info.Size() > limit, nil
}

func (c *replayCursor) replayLine(line []byte, hadNL bool) error {
	verified := verifyRecord(line, c.seq, c.prevHash)
	if verified.kind != lineOK || !hadNL {
		return &DamageError{Session: c.session, Seq: c.seq}
	}
	if err := c.emit(verified); err != nil {
		return err
	}
	c.prevHash = verified.hash
	c.seq++
	return nil
}

func (c *replayCursor) emit(verified record) error {
	if c.fn != nil {
		if err := c.fn(verified.seq, verified.ev); err != nil {
			return err
		}
	}
	if c.recordFn != nil {
		if err := c.recordFn(verified.seq, verified.hash, verified.ev); err != nil {
			return err
		}
	}
	rec := emitRec{seq: verified.seq, hash: verified.hash, ev: verified.ev}
	if c.collectFrom != 0 && verified.seq >= c.collectFrom {
		c.records = append(c.records, emitRec{seq: verified.seq, hash: verified.hash, ev: slices.Clone(verified.ev)})
	}
	if c.collect != nil {
		c.collect(rec)
	}
	return nil
}

func readJournalLine(reader *bufio.Reader, scratch *[]byte) ([]byte, bool, error) {
	counted, err := readJournalLineCounted(reader, scratch)
	return counted.line, counted.hadNL, err
}

type countedJournalLine struct {
	count int64
	line  []byte
	hadNL bool
}

func readJournalLineCounted(reader *bufio.Reader, scratch *[]byte) (countedJournalLine, error) {
	acc := (*scratch)[:0]
	var total int64
	for {
		frag, err := reader.ReadSlice('\n')
		total += int64(len(frag))
		if int64(len(acc))+int64(len(frag)) > maxLine {
			drained, hadNL, drainErr := drainOverlongLine(reader, frag, err)
			total += drained
			if drainErr != nil && !errors.Is(drainErr, io.EOF) {
				return countedJournalLine{count: total}, drainErr
			}
			return countedJournalLine{count: total, hadNL: hadNL}, errLineTooLong
		}
		acc = append(acc, frag...)
		if !errors.Is(err, bufio.ErrBufferFull) {
			*scratch = acc
			line, hadNL, ferr := finishJournalLine(acc, err)
			return countedJournalLine{count: total, line: line, hadNL: hadNL}, ferr
		}
	}
}

func drainOverlongLine(reader *bufio.Reader, frag []byte, sliceErr error) (int64, bool, error) {
	if len(frag) > 0 && frag[len(frag)-1] == '\n' {
		return 0, true, nil
	}
	if !errors.Is(sliceErr, bufio.ErrBufferFull) {
		return 0, false, sliceErr
	}
	var drained int64
	for {
		chunk, err := reader.ReadSlice('\n')
		drained += int64(len(chunk))
		if len(chunk) > 0 && chunk[len(chunk)-1] == '\n' {
			return drained, true, nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return drained, false, err
		}
	}
}

func finishJournalLine(line []byte, err error) ([]byte, bool, error) {
	hadNL := len(line) > 0 && line[len(line)-1] == '\n'
	if hadNL {
		line = line[:len(line)-1]
	}
	if err == nil {
		return line, hadNL, nil
	}
	if errors.Is(err, io.EOF) && len(line) > 0 {
		return line, hadNL, io.EOF
	}
	if errors.Is(err, io.EOF) {
		return nil, false, io.EOF
	}
	return nil, false, err
}
