package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/journal"
)

const failedBeforeRestart = "agent: the turn failed before the host restarted"

type unsettledTurn struct {
	turnID  string
	outcome outcome
	err     error
}

func (a *actor) decideEnd(turnID string, o outcome) outcome {
	decided, err := a.recordDecision(turnID, o)
	if err != nil {
		a.t.host.log.Error("agent: journal the end of the turn", "thread", a.t.id, "turn", turnID, "error", err)
	}
	return decided
}

func (a *actor) recordDecision(turnID string, o outcome) (outcome, error) {
	if a.decidedTurn == turnID {
		return o, nil
	}
	return a.journalEnding(context.Background(), turnID, o)
}

func (a *actor) journalEnding(ctx context.Context, turnID string, o outcome) (outcome, error) {
	if turnID == "" || a.state.TurnID != turnID || a.damage != nil {
		return o, nil
	}
	if ending, ok := recordedEnding(a.records, turnID); ok {
		o.status, o.failure = ending.Status, ending.Error
		return o, nil
	}
	if o.status == statusCompleted {
		return o, nil
	}
	pick := replayedEffort(a.records, turnID)
	unpicked := pick.TurnID == ""
	pick.TurnID = turnID
	ending := event.TurnEnding{Pick: pick, Unpicked: unpicked, Status: o.status, Error: o.failure, Operation: a.interruptOperation}
	_, err := a.append(ctx, ending)
	return o, err
}

func (a *actor) stopTurn() error {
	a.autoContinue = false
	if a.cancel == nil {
		a.writeUnsettled()
		return a.unsettledError()
	}
	turnID := a.state.TurnID
	_, err := a.recordDecision(turnID, outcome{status: statusInterrupted})
	if err != nil {
		a.warnUnwritten(turnID, err)
	}
	a.cancel(errInterrupted)
	return err
}

func (a *actor) warnUnwritten(turnID string, err error) {
	a.t.host.log.Error("agent: the end of the turn was not saved", "thread", a.t.id, "turn", turnID, "error", err)
	if a.warnedTurn == turnID {
		return
	}
	a.warnedTurn = turnID
	a.publish(Update{Kind: UpdateWarning, Thread: a.t.id, Warning: a.t.host.maskedText("the end of the turn was not saved: " + err.Error())})
}

func (a *actor) unsettledError() error {
	if a.unsettled == nil {
		return nil
	}
	return a.unsettled.err
}

func (a *actor) blockedError() error {
	if a.undoOwner != 0 {
		return runningError(a.t.id)
	}
	return a.unsettledError()
}

func (a *actor) writeUnsettled() {
	held := a.unsettled
	if held == nil {
		return
	}
	if a.state.TurnID == held.turnID {
		held.err = a.closeTurn(context.Background(), held.turnID, held.outcome)
	}
	if a.state.TurnID != held.turnID {
		a.unsettled = nil
		return
	}
	a.t.host.log.Error("agent: the end of the turn is still not saved", "thread", a.t.id, "turn", held.turnID, "error", held.err)
}

func (w *worker) decideCancel(v verdict) verdict {
	if !v.cancel {
		return v
	}
	if err := w.t.do(func(a *actor) { a.decideEnd(w.turnID, outcome{status: statusInterrupted}) }); err != nil {
		w.t.host.log.Debug("agent: interrupt after close", "thread", w.t.id, "turn", w.turnID, "error", err)
	}
	return v
}

func (a *actor) closeTurn(ctx context.Context, turnID string, o outcome) error {
	decided, err := a.journalEnding(ctx, turnID, o)
	if err != nil {
		return err
	}
	ending, _ := recordedEnding(a.records, turnID)
	if err := a.settle(decided.status); err != nil {
		return err
	}
	completed := event.TurnCompleted{TurnID: turnID, Status: decided.status, Error: decided.failure, Operation: cmp.Or(a.interruptOperation, ending.Operation)}
	if _, err := a.append(ctx, completed); err != nil {
		return err
	}
	a.interruptOperation = ""
	return nil
}

func (a *actor) openEnding(turnID string) (outcome, bool, error) {
	if ending, ok := recordedEnding(a.records, turnID); ok {
		return outcome{status: ending.Status, failure: ending.Error}, true, nil
	}
	if o, ok := unrecordedEnding(a.records); ok {
		return o, true, nil
	}
	return a.parentEnding()
}

func (a *actor) parentEnding() (outcome, bool, error) {
	created := a.t.created
	if created.Parent == "" || created.Advisor != "" || len(a.state.CompletedTurns) > 0 {
		return outcome{}, false, nil
	}
	ended, err := a.t.host.spawnTurnEnded(created.Parent, a.t.id)
	return outcome{status: statusInterrupted}, ended, err
}

func (h *Host) spawnTurnEnded(parent, child string) (bool, error) {
	var turn, spawned string
	ended := false
	err := h.journal.Replay(parent, func(_ uint64, raw []byte) error {
		decoded, err := event.Decode(raw)
		if err != nil {
			return fmt.Errorf("decode: %w", err)
		}
		switch value := decoded.(type) {
		case event.TurnStarted:
			turn = value.TurnID
		case event.ChildSpawned:
			if value.ChildID == child {
				spawned = turn
			}
		case event.TurnEnding:
			ended = ended || value.Pick.TurnID == spawned
		}
		return nil
	})
	if _, damaged := errors.AsType[*journal.DamageError](err); damaged {
		err = nil
	}
	if err != nil {
		return false, fmt.Errorf("agent: read the parent of %s: %w", child, err)
	}
	return ended, nil
}

func recordedEnding(records []event.Seqd, turnID string) (event.TurnEnding, bool) {
	for _, item := range slices.Backward(records) {
		switch value := item.Event.(type) {
		case event.TurnEnding:
			if value.Pick.TurnID == turnID {
				return value, true
			}
		case event.TurnStarted:
			return event.TurnEnding{}, false
		}
	}
	return event.TurnEnding{}, false
}

func unrecordedEnding(records []event.Seqd) (outcome, bool) {
	for _, item := range slices.Backward(records) {
		switch value := item.Event.(type) {
		case event.AssistantMessage, event.ToolStarted, event.TurnRecovery, event.TurnStarted:
			return outcome{}, false
		case event.ToolCompleted:
			if o, ok := settledOutcome(value); ok {
				return o, true
			}
		case event.ApprovalResolved:
			if o, ok := cancelledOutcome(value); ok {
				return o, true
			}
		}
	}
	return outcome{}, false
}

func settledOutcome(completed event.ToolCompleted) (outcome, bool) {
	if completed.Recovered != recoveredStopped && completed.Recovered != "skipped" {
		return outcome{}, false
	}
	state, reason, _ := strings.Cut(completed.Output, ": ")
	if state != "interrupted" && state != "skipped" {
		return outcome{}, false
	}
	return reasonOutcome(reason)
}

func cancelledOutcome(resolved event.ApprovalResolved) (outcome, bool) {
	if resolved.Decision != "cancel" {
		return outcome{}, false
	}
	return reasonOutcome(resolved.Reason)
}

func reasonOutcome(reason string) (outcome, bool) {
	switch reason {
	case failedReason:
		return outcome{status: statusFailed, failure: failedBeforeRestart}, true
	case interruptedReason, cancelledReason:
		return outcome{status: statusInterrupted}, true
	}
	return outcome{}, false
}
