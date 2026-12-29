package journal

import (
	"context"
	"errors"
	"fmt"
)

func (s *Store) Dir() string {
	if s == nil {
		return ""
	}
	return s.dir
}

func (s *Store) AppendRecords(ctx context.Context, session string, events ...[]byte) (uint64, []string, error) {
	if err := ctx.Err(); err != nil {
		return 0, nil, err
	}
	if !validSessionID(session) {
		return 0, nil, fmt.Errorf("journal: invalid session id %q", session)
	}
	l := s.lockFor(session)
	l.Lock()
	defer l.Unlock()
	st, err := s.appendState(session)
	if err != nil {
		return 0, nil, err
	}
	if st.damaged {
		return st.seq, nil, fmt.Errorf("journal: thread %s is damaged at seq %d", session, st.damagedSeq)
	}
	if len(events) == 0 {
		return st.seq, nil, nil
	}
	return s.writeBatchRecords(session, st, events)
}

func (s *Store) writeBatchRecords(session string, st *sessionState, events [][]byte) (uint64, []string, error) {
	prevSeq := st.seq
	batch, err := buildBatch(st, events)
	if err != nil {
		return st.seq, nil, err
	}
	file, err := s.appendFile(session, st)
	if err != nil {
		return st.seq, nil, err
	}
	head, perr := s.persistBatch(session, st, batch, file)
	var hashes []string
	if head > prevSeq {
		written := min(int(head-prevSeq), len(batch.recs)) //nolint:gosec // bounded by len(batch.recs)
		hashes = make([]string, written)
		for i := range written {
			hashes[i] = batch.recs[i].hash
		}
	}
	return head, hashes, perr
}

func (s *Store) ReplayRecords(session string, fn func(seq uint64, hash string, ev []byte) error) error {
	snap, err := s.beginReplay(session)
	if err != nil {
		return err
	}
	if snap.reader == nil {
		return nil
	}
	cursor := replayCursor{
		session:  session,
		seq:      1,
		prevHash: genesisPrev,
		recordFn: fn,
		openTail: s.shared,
	}
	replayErr := replayStream(snap.reader, snap.file, snap.limit, &cursor)
	if closeErr := snap.reader.Close(); closeErr != nil || replayErr != nil {
		return errors.Join(replayErr, closeErr)
	}
	if snap.damaged {
		return &DamageError{Session: session, Seq: snap.damagedSeq}
	}
	return nil
}
