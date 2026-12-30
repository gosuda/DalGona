package agent

import (
	"context"
	"fmt"
)

type pendingApproval struct {
	prompt    ApprovalPrompt
	thread    string
	opened    uint64
	replies   chan Reply
	refused   map[<-chan Update]struct{}
	journaled bool
}

func newPendingApproval(prompt ApprovalPrompt, thread string, opened uint64, replies chan Reply, journaled bool) *pendingApproval {
	return &pendingApproval{prompt: prompt, thread: thread, opened: opened, replies: replies, refused: map[<-chan Update]struct{}{}, journaled: journaled}
}

func (t *Thread) CannotAnswerApproval(requestID string, window <-chan Update) error {
	return askErr(context.Background(), t, func(a *actor) error {
		pending, ok := a.approvals[requestID]
		if !ok {
			return fmt.Errorf("%w: %s", ErrUnknownRequest, requestID)
		}
		if !a.attached(window) {
			return nil
		}
		pending.refused[window] = struct{}{}
		a.settleApprovals()
		return nil
	})
}

func (a *actor) settleApprovals() {
	for requestID, pending := range a.approvals {
		if a.allRefused(pending.refused) {
			a.resolveApproval(requestID, ReplyDecline)
		}
	}
}

func (a *actor) resolveApproval(requestID string, reply Reply) {
	pending, ok := a.approvals[requestID]
	if !ok {
		return
	}
	delete(a.approvals, requestID)
	select {
	case pending.replies <- reply:
	default:
	}
	if !pending.journaled {
		prompt := pending.prompt
		prompt.Resolved = true
		prompt.Resolution = replyResolution(reply)
		a.publish(Update{Kind: UpdateApproval, Thread: pending.thread, Approval: prompt})
	}
}
