package agent

import (
	"context"
	"fmt"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
)

const (
	maxRecoveryAttempts = 3
	recoveryGaveUp      = "recovery gave up after 3 attempts"
	recoveryHalted      = "agent: recovery halted after 3 attempts"
)

func (a *actor) resumeOpenTurn(ctx context.Context) error {
	turnID := a.state.TurnID
	if turnID == "" || a.damage != nil {
		return nil
	}
	ended, ok, err := a.openEnding(turnID)
	if err != nil {
		return err
	}
	if ok {
		a.autoContinue = a.autoContinue && ended.status != statusInterrupted
		if err := a.closeTurn(ctx, turnID, ended); err != nil {
			return fmt.Errorf("agent: journal turn.completed for %s: %w", turnID, err)
		}
		return nil
	}
	attempts := a.state.RecoveryAttempts(turnID)
	if attempts >= maxRecoveryAttempts {
		return a.abandonTurn(ctx, turnID)
	}
	if _, err := a.append(ctx, event.TurnRecovery{TurnID: turnID, Attempt: attempts + 1}); err != nil {
		return fmt.Errorf("agent: journal turn.recovery for %s: %w", turnID, err)
	}
	a.spawn(func(ctx context.Context) { (&worker{t: a.t, turnID: turnID}).recoverTurn(ctx) })
	return nil
}

func (a *actor) abandonTurn(ctx context.Context, turnID string) error {
	if err := a.closeTurn(ctx, turnID, outcome{status: statusFailed, failure: recoveryGaveUp}); err != nil {
		return fmt.Errorf("agent: journal turn.completed for %s: %w", turnID, err)
	}
	a.t.host.log.Warn(recoveryHalted, "thread", a.t.id, "turn", turnID)
	a.captureRecoveryHalt(ctx, turnID)
	return nil
}
