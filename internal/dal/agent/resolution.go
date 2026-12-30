package agent

const (
	interruptedReason = "the turn was interrupted"
	failedReason      = "the turn failed"
	cancelledReason   = "cancelled by user"
)

func ApprovalResolution(decision, reason string) string {
	switch {
	case decision == "accept" || decision == "accept_session":
		return "answered"
	case decision == "cancel" && reason == cancelledReason:
		return "cancelled"
	case decision == "cancel" && reason == interruptedReason:
		return "interrupted"
	}
	return "declined"
}

func replyResolution(reply Reply) string {
	switch reply {
	case ReplyAccept, ReplyAcceptSession:
		return "answered"
	case ReplyCancel:
		return "cancelled"
	case ReplyDecline:
		return "declined"
	default:
		return "declined"
	}
}
