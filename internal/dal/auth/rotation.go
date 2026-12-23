package auth

import (
	"context"
	"encoding/json/jsontext"
	"fmt"
)

type slotRef struct{ provider, slotID string }

type Mark struct{ rotations map[slotRef]int }

type markKey struct{}

func (s *Store) Asked(ctx context.Context) context.Context {
	if _, ok := ctx.Value(markKey{}).(Mark); ok || s == nil {
		return ctx
	}
	return context.WithValue(ctx, markKey{}, s.Mark())
}

func (s *Store) MarkOf(ctx context.Context) Mark {
	if mark, ok := ctx.Value(markKey{}).(Mark); ok {
		return mark
	}
	return s.Mark()
}

func (s *Store) Mark() Mark {
	_, raw, err := readSecureInfo(s.authPath())
	if err != nil {
		return Mark{}
	}
	rotations, err := readRotations(raw)
	if err != nil {
		return Mark{}
	}
	return Mark{rotations: rotations}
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
