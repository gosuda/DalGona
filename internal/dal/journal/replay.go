package journal

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
)

var errLineTooLong = errors.New("journal: line exceeds 16 MiB")

func (s *Store) Replay(session string, fn func(seq uint64, ev []byte) error) error {
	snap, err := s.beginReplay(session)
	if err != nil {
		return err
	}
	if snap.file == nil {
		return nil
	}
	cursor := replayCursor{session: session, seq: 1, prevHash: genesisPrev, fn: fn, openTail: s.shared}
	replayErr := replayFile(snap.file, snap.limit, &cursor)
	if closeErr := snap.file.Close(); closeErr != nil || replayErr != nil {
		return errors.Join(replayErr, closeErr)
	}
	if snap.damaged {
		return &DamageError{Session: session, Seq: snap.damagedSeq}
	}
	return nil
}

type replaySnapshot struct {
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
	file, err := os.Open(s.journalPath(session))
	if errors.Is(err, fs.ErrNotExist) {
		if !known {
			return replaySnapshot{}, nil
		}
		return replaySnapshot{}, fmt.Errorf("journal: thread %s journal missing", session)
	}
	if err != nil {
		return replaySnapshot{}, err
	}
	info, err := file.Stat()
	if err != nil {
		return replaySnapshot{}, errors.Join(err, file.Close())
	}
	snap.file, snap.limit = file, info.Size()
	return snap, nil
}

type replayCursor struct {
	session  string
	seq      uint64
	prevHash string
	fn       func(uint64, []byte) error
	openTail bool
	end      int64
	bad      int64
	omitted  int64
	collect  func(emitRec)
}

type replayScanner struct {
	file    *os.File
	limit   int64
	cursor  *replayCursor
	reader  *bufio.Reader
	scratch []byte
}

func replayFile(file *os.File, limit int64, cursor *replayCursor) error {
	scanner := &replayScanner{
		file:   file,
		limit:  limit,
		cursor: cursor,
		reader: bufio.NewReaderSize(io.LimitReader(file, limit), 64*1024),
	}
	for {
		line, readErr := readJournalLine(scanner.reader, &scanner.scratch)
		cursor.omitted = line.omitted
		stop, err := scanner.chunk(line.data, line.ended, readErr)
		if err != nil {
			return err
		}
		if stop {
			return nil
		}
	}
}

func (s *replayScanner) chunk(line []byte, hadNL bool, readErr error) (bool, error) {
	if line != nil && (hadNL || !s.cursor.openTail) {
		if s.cutShort(hadNL, readErr) {
			return true, nil
		}
		if err := s.cursor.replayLine(line, hadNL); err != nil {
			return true, err
		}
	}
	if readErr == nil {
		return false, nil
	}
	if errors.Is(readErr, io.EOF) {
		return true, nil
	}
	return true, readErr
}

func (s *replayScanner) cutShort(hadNL bool, readErr error) bool {
	if hadNL || s.cursor.openTail || !errors.Is(readErr, io.EOF) {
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
		c.bad = int64(len(line)) + 1 + c.omitted
		return &DamageError{Session: c.session, Seq: c.seq, LineTooLong: c.omitted > 0}
	}
	if c.fn != nil {
		if err := c.fn(verified.seq, verified.ev); err != nil {
			return err
		}
	}
	if c.collect != nil {
		c.collect(emitRec{seq: verified.seq, hash: verified.hash, ev: verified.ev})
	}
	c.prevHash = verified.hash
	c.seq++
	c.end += int64(len(line)) + 1
	return nil
}

type journalLine struct {
	data    []byte
	ended   bool
	omitted int64
}

func readJournalLine(reader *bufio.Reader, scratch *[]byte) (journalLine, error) {
	acc := (*scratch)[:0]
	for {
		frag, err := reader.ReadSlice('\n')
		if len(frag) > maxLine-len(acc) {
			*scratch = acc[:0]
			return skipOversizedLine(reader, acc, frag, err)
		}
		acc = append(acc, frag...)
		if !errors.Is(err, bufio.ErrBufferFull) {
			*scratch = acc
			return finishJournalLine(acc, err)
		}
	}
}

func finishJournalLine(line []byte, err error) (journalLine, error) {
	if err != nil && !errors.Is(err, io.EOF) {
		return journalLine{}, err
	}
	data, ended := bytes.CutSuffix(line, []byte{'\n'})
	if err != nil && len(data) == 0 {
		return journalLine{}, err
	}
	return journalLine{data: data, ended: ended}, err
}

func skipOversizedLine(reader *bufio.Reader, head, frag []byte, err error) (journalLine, error) {
	size := int64(len(head))
	if len(head) == 0 {
		head = append(head, frag[0])
	}
	for errors.Is(err, bufio.ErrBufferFull) {
		size += int64(len(frag))
		frag, err = reader.ReadSlice('\n')
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return journalLine{}, err
	}
	body, ended := bytes.CutSuffix(frag, []byte{'\n'})
	return journalLine{data: head[:1], ended: ended, omitted: size + int64(len(body)) - 1}, errors.Join(errLineTooLong, err)
}
