package journal

import (
	"errors"
	"io"
	"os"
	"slices"
)

type journalMark struct {
	info       os.FileInfo
	end        int64
	seq        uint64
	hash       string
	damagedSeq uint64
}

func (s *Store) listedHead(id string, held bool) (SessionHead, bool, *sessionState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.sessions[id]
	if held && st != nil {
		return s.freshHead(id, st), true, st
	}
	if row, ok := s.idx.sessions[id]; ok {
		return mirrorRowHead(id, row), true, nil
	}
	return SessionHead{ID: id, Status: SessionOK}, false, nil
}

func (s *Store) listedIDs() ([]string, error) {
	ids := s.sessionIDs()
	if !s.shared {
		return ids, nil
	}
	entries, err := os.ReadDir(s.sessionDir(""))
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if entry.IsDir() && validSessionID(entry.Name()) {
			ids = append(ids, entry.Name())
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids), nil
}

func (s *Store) cover(head SessionHead, st *sessionState) SessionHead {
	if !s.shared || head.Status != SessionOK || !validSessionID(head.ID) {
		return head
	}
	if st != nil {
		head.HeadSeq = max(head.HeadSeq, st.seq)
	}
	mark, ok := s.journalMarkOf(head.ID, st)
	switch {
	case !ok:
	case mark.damagedSeq > 0:
		return SessionHead{ID: head.ID, HeadSeq: mark.damagedSeq - 1, Status: SessionDamaged, DamagedSeq: mark.damagedSeq}
	default:
		head.HeadSeq = max(head.HeadSeq, mark.seq)
	}
	return head
}

func (s *Store) journalMarkOf(id string, st *sessionState) (journalMark, bool) {
	info, err := os.Stat(s.journalPath(id))
	if err != nil {
		return journalMark{}, false
	}
	if st != nil && sameState(st.info, info) {
		return journalMark{seq: st.seq}, true
	}
	s.mu.Lock()
	mark := s.marks[id]
	s.mu.Unlock()
	if sameState(mark.info, info) {
		return mark, true
	}
	mark, err = s.extendMark(id, info, markBase(info, mark, st))
	if err != nil {
		return journalMark{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.marks[id] = mark
	return mark, true
}

func markBase(info os.FileInfo, mark journalMark, st *sessionState) journalMark {
	if mark.damagedSeq == 0 && os.SameFile(mark.info, info) && info.Size() >= mark.end {
		return mark
	}
	if st != nil && !st.damaged && os.SameFile(st.info, info) && info.Size() >= st.info.Size() {
		return journalMark{end: st.info.Size(), seq: st.seq, hash: st.hash}
	}
	return journalMark{hash: genesisPrev}
}

func (s *Store) extendMark(id string, info os.FileInfo, base journalMark) (journalMark, error) {
	file, err := os.Open(s.journalPath(id))
	if err != nil {
		return journalMark{}, err
	}
	defer func() { _ = file.Close() }()
	_, err = file.Seek(base.end, io.SeekStart)
	if err != nil {
		return journalMark{}, err
	}
	cursor := replayCursor{session: id, seq: base.seq + 1, prevHash: base.hash, openTail: true}
	err = replayFile(file, info.Size()-base.end, &cursor)
	mark := journalMark{info: info, end: base.end + cursor.end, seq: cursor.seq - 1, hash: cursor.prevHash}
	_, broken := errors.AsType[*DamageError](err)
	switch {
	case broken && base.end > 0:
		return s.extendMark(id, info, journalMark{hash: genesisPrev})
	case broken && mark.end+cursor.bad < info.Size():
		mark.damagedSeq = cursor.seq
	case broken:
	case err != nil:
		return journalMark{}, err
	}
	return mark, nil
}
