package auth

import (
	"context"
	"encoding/json/jsontext"
	"fmt"
	"sync"
)

type slotRef struct{ provider, slotID string }

type Mark struct {
	rotations map[slotRef]int
	failures  uint64
}

type asked struct {
	mark   Mark
	looked sync.Map
}

type markKey struct{}

func (s *Store) Asked(ctx context.Context) context.Context {
	if _, ok := ctx.Value(markKey{}).(*asked); ok || s == nil {
		return ctx
	}
	return context.WithValue(ctx, markKey{}, &asked{mark: s.Mark()})
}

func (s *Store) MarkOf(ctx context.Context, provider string) Mark {
	ask, ok := ctx.Value(markKey{}).(*asked)
	if !ok {
		return s.Mark()
	}
	mark := ask.mark
	if _, again := ask.looked.LoadOrStore(provider, struct{}{}); again {
		mark.failures = s.failures.count()
	}
	return mark
}

func (s *Store) FailureMark() Mark {
	return Mark{failures: s.failures.count()}
}

func (s *Store) Mark() Mark {
	mark := s.FailureMark()
	_, raw, err := readSecureInfo(s.authPath())
	if err != nil {
		return mark
	}
	rotations, err := readRotations(raw)
	if err != nil {
		return mark
	}
	mark.rotations = rotations
	return mark
}

func readRotations(raw []byte) (map[slotRef]int, error) {
	rotations := map[slotRef]int{}
	if raw == nil {
		return rotations, nil
	}
	err := readObject(raw, func(provider string, value jsontext.Value) error {
		slots, _, err := decodeProviderSlots(provider, value)
		for _, slot := range slots {
			rotations[slotRef{provider: provider, slotID: slot.ID}] = slot.Rotation
		}
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("auth.json: %w", err)
	}
	return rotations, nil
}

func (m Mark) Precedes(provider string, current Credential) bool {
	asked, known := m.rotations[slotRef{provider: provider, slotID: current.ID}]
	return known && current.Rotation > asked
}

type refreshFailure struct {
	sequence uint64
	grant    string
	err      error
}

type failureLog struct {
	mu     sync.Mutex
	noted  uint64
	latest map[slotRef]refreshFailure
}

func (l *failureLog) count() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.noted
}

func (s *Store) NoteRefreshFailure(provider, slotID, grant string, err error) {
	log := &s.failures
	log.mu.Lock()
	defer log.mu.Unlock()
	if log.latest == nil {
		log.latest = make(map[slotRef]refreshFailure)
	}
	log.noted++
	log.latest[slotRef{provider: provider, slotID: slotID}] = refreshFailure{sequence: log.noted, grant: grant, err: err}
}

func (s *Store) RefreshFailureSince(mark Mark, provider, slotID, grant string) error {
	log := &s.failures
	log.mu.Lock()
	defer log.mu.Unlock()
	failure, ok := log.latest[slotRef{provider: provider, slotID: slotID}]
	if !ok || failure.sequence <= mark.failures || failure.grant != grant {
		return nil
	}
	return failure.err
}
