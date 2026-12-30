package journal

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"slices"
	"time"
)

const (
	publishBatchRecords = 64
	publishBatchBytes   = 256 << 10
	publishRetryFirst   = 250 * time.Millisecond
	publishRetryMax     = 30 * time.Second
)

type unpublishedError struct{ err error }

func (e *unpublishedError) Error() string { return e.err.Error() }

func (e *unpublishedError) Unwrap() error { return e.err }

var errMirrorBehind = errors.New("journal: state.db is behind the journal; a later call publishes the pending records")

func isUnpublished(err error) bool {
	_, ok := errors.AsType[*unpublishedError](err)
	return ok
}

func mirrorLag(mirror *sessIndex, emits []emitRec) (uint64, bool) {
	if mirror == nil {
		mirror = &sessIndex{}
	}
	var kept uint64
	for _, rec := range emits {
		hash, ok := mirror.hashes[rec.seq]
		if !ok {
			continue
		}
		if hash != rec.hash {
			return 0, false
		}
		kept++
	}
	return mirror.head + 1, kept == mirror.head && uint64(len(mirror.hashes)) == kept
}

func (s *Store) owePublication(sid string, cause error, mirror *sessIndex, emits []emitRec) error {
	if cause == nil {
		return nil
	}
	st := s.state(sid)
	next, behind := mirrorLag(mirror, emits)
	if !behind || next > st.seq {
		next = 1
	}
	st.unmirrored = next
	return &unpublishedError{cause}
}

func (s *Store) state(session string) *sessionState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessions[session]
}

func (s *Store) retryDue() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.now().Before(s.retryAt)
}

func (s *Store) settleRetry(failure error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if failure == nil {
		s.retryWait, s.retryAt = 0, time.Time{}
		return
	}
	s.retryWait = min(max(2*s.retryWait, publishRetryFirst), publishRetryMax)
	s.retryAt = s.now().Add(s.retryWait)
}

func (s *Store) publishBatch(session string, st *sessionState, batch appendBatch) error {
	if st.unmirrored != 0 {
		err := s.publishPending(session, st)
		if err == nil && st.unmirrored != 0 {
			return errMirrorBehind
		}
		return err
	}
	err := mirrorAppend(s.mirror, session, batch.recs, batch.seq)
	if err != nil {
		st.unmirrored = batch.recs[0].seq
	}
	s.settleRetry(err)
	return err
}

func (s *Store) publishPending(session string, st *sessionState) error {
	p, found := s.prepare(session, st, st.info)
	if p == nil {
		s.settleRetry(found)
		return found
	}
	return errors.Join(found, s.commit(p))
}

type publication struct {
	session string
	st      *sessionState
	recs    []emitRec
	size    int
	through uint64
	seen    string
}

func (p *publication) add(rec emitRec) {
	if rec.seq == p.st.seq {
		p.seen = rec.hash
	}
	if rec.seq < p.st.unmirrored || rec.seq > p.through {
		return
	}
	if len(p.recs) >= publishBatchRecords || p.size >= publishBatchBytes {
		return
	}
	rec.ev = slices.Clone(rec.ev)
	p.recs = append(p.recs, rec)
	p.size += len(rec.ev)
}

func (s *Store) prepare(session string, st *sessionState, observed os.FileInfo) (*publication, error) {
	file, err := os.Open(s.journalPath(session))
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	limit, err := observedSize(file, observed)
	if err != nil {
		return nil, err
	}
	extends := s.shared && !st.damaged
	p := &publication{session: session, st: st, through: st.seq, seen: genesisPrev}
	if extends {
		p.through = math.MaxUint64
	}
	cursor := replayCursor{session: session, seq: 1, prevHash: genesisPrev, openTail: s.shared, collect: p.add}
	readErr := replayFile(file, limit, &cursor)
	if _, broken := errors.AsType[*DamageError](readErr); broken {
		st.damaged, st.damagedSeq = true, cursor.seq
		st.seq, st.hash = cursor.seq-1, cursor.prevHash
		return p, readErr
	}
	if err := p.accept(cursor, readErr); err != nil {
		return nil, err
	}
	if extends {
		st.adopt(cursor, observed)
	}
	return p, nil
}

func (p *publication) accept(cursor replayCursor, readErr error) error {
	if readErr != nil {
		return readErr
	}
	if p.seen != p.st.hash || cursor.seq-1 > p.through {
		return errors.New("journal: journal changed during mirror retry")
	}
	return nil
}

func (st *sessionState) adopt(cursor replayCursor, observed os.FileInfo) {
	st.seq, st.hash = cursor.seq-1, cursor.prevHash
	if observed != nil && cursor.end == observed.Size() {
		st.info = observed
	}
}

func observedSize(file *os.File, observed os.FileInfo) (int64, error) {
	if observed == nil {
		return math.MaxInt64, nil
	}
	info, err := file.Stat()
	if err != nil {
		return 0, err
	}
	if !os.SameFile(observed, info) {
		return 0, errors.New("journal: journal changed during mirror retry")
	}
	return observed.Size(), nil
}

func (s *Store) commit(p *publication) error {
	if len(p.recs) == 0 {
		p.st.unmirrored = 0
		return nil
	}
	if err := mirrorRetry(s.mirror, p.session, p.recs, p.st.seq); err != nil {
		s.settleRetry(err)
		return &unpublishedError{err}
	}
	last := p.recs[len(p.recs)-1].seq
	p.st.unmirrored = last + 1
	if last >= p.st.seq {
		p.st.unmirrored = 0
	}
	s.settleRetry(nil)
	return nil
}

func (s *Store) nextPublication(ids []string) *publication {
	if !s.retryDue() {
		return nil
	}
	var failure error
	for _, id := range ids {
		st := s.state(id)
		if st == nil || st.unmirrored == 0 {
			continue
		}
		p, err := s.prepare(id, st, s.observedNow(id, st))
		if err != nil {
			slog.Warn("journal: retry mirror publication", "session", id, "error", err)
			failure = err
		}
		if p == nil {
			continue
		}
		if len(p.recs) > 0 {
			return p
		}
		st.unmirrored = 0
	}
	if failure != nil {
		s.settleRetry(failure)
	}
	return nil
}

func (s *Store) observedNow(session string, st *sessionState) os.FileInfo {
	if !s.shared {
		return st.info
	}
	info, err := os.Stat(s.journalPath(session))
	if err != nil {
		return nil
	}
	return info
}

func (s *Store) publishAndLoad(ids []string) error {
	p := s.nextPublication(ids)
	release, err := s.holdMirror()
	if err != nil {
		return err
	}
	defer release()
	if p != nil {
		if err := s.commit(p); err != nil {
			slog.Warn("journal: retry mirror publication", "session", p.session, "error", err)
		}
	}
	if !s.shared {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reloadIndex()
}

func (s *Store) holdMirror() (func(), error) {
	if !s.shared {
		return func() {}, nil
	}
	release, err := s.mirror.hold()
	if err != nil {
		return nil, fmt.Errorf("journal: load mirror index: %w", err)
	}
	return release, nil
}

func (s *Store) tolerateUnpublished(sid string, err error) error {
	if !isUnpublished(err) {
		return err
	}
	s.settleRetry(err)
	slog.Warn("journal: reload left the mirror behind", "session", sid, "error", err)
	return nil
}
