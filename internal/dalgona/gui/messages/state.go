package messages

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	EndpointDraftChanged      = "The message changed before it was sent; send it again"
	EndpointComposerOccupied  = "Clear the composer before restoring a message into it"
	EndpointNoTurnToSteer     = "No turn is running to steer; send the message instead"
	EndpointSteerTurnEnded    = "That turn is no longer running; nothing was sent"
	EndpointTurnEnded         = "That turn is no longer running; nothing was interrupted"
	EndpointAnswerUnavailable = "This request can no longer be answered from here"
	EndpointRequestEnded      = "This request is no longer waiting for an answer"
	EndpointCorrectionFailed  = "Could not send the corrected answer"
	EndpointQuestionTimedOut  = "Question timed out"
	EndpointRequestTimedOut   = "Request timed out"
)

func EndpointHistoryFull(endpoint string) string {
	return strings.Replace("{endpoint} has no free history slot; close another thread view and try again", "{endpoint}", endpoint, 1)
}

func EndpointQueueFull(limit, kib int) string {
	message := counted(limit, "The follow-up queue is full (1 message or {kib} KiB)", "The follow-up queue is full ({count} messages or {kib} KiB)")
	return strings.Replace(message, "{kib}", strconv.Itoa(kib), 1)
}

func EndpointWatchFull(endpoint string, threads int) string {
	text := counted(threads, "{endpoint} already shows 1 thread; close it before opening another", "{endpoint} already shows {count} threads; close one before opening another")
	return strings.Replace(text, "{endpoint}", endpoint, 1)
}

func EndpointCorrectionFailure(cause string) string {
	return strings.Replace("Could not send the corrected answer: {cause}", "{cause}", cause, 1)
}

func EndpointKeywords(words []string) string {
	return strings.Replace("Keywords: {words}", "{words}", strings.Join(words, ", "), 1)
}

func EndpointAutomaticEffort(level string) string {
	return strings.Replace("auto · {level}", "{level}", level, 1)
}

func EndpointStreamRestarted(endpoint string, cause error) string {
	return strings.NewReplacer("{endpoint}", endpoint, "{cause}", fmt.Sprint(cause)).Replace("{endpoint} restarted its event stream: {cause}")
}

func EndpointConnectFailed(endpoint string, cause error) string {
	return strings.NewReplacer("{endpoint}", endpoint, "{cause}", fmt.Sprint(cause)).Replace("Could not connect to {endpoint}: {cause}")
}

func EndpointAttachFailed(endpoint string, cause error) string {
	return strings.NewReplacer("{endpoint}", endpoint, "{cause}", fmt.Sprint(cause)).Replace("Could not keep {endpoint} connected: {cause}")
}

func EndpointRequestClosed(endpoint, resolution string) string {
	message := "Another client closed a request on {endpoint}"
	switch resolution {
	case "answered":
		message = "Another client answered a request on {endpoint}"
	case "declined":
		message = "Another client declined a request on {endpoint}"
	case "cancelled":
		message = "Another client cancelled a request on {endpoint}"
	case "interrupted":
		message = "An interrupt closed a request on {endpoint}"
	}
	return strings.Replace(message, "{endpoint}", endpoint, 1)
}

func EndpointQuestionClosed(resolution string) string {
	switch resolution {
	case "answered":
		return "Question answered"
	case "timedOut":
		return EndpointQuestionTimedOut
	case "cancelled":
		return "Question dismissed"
	case "interrupted":
		return "Question interrupted"
	case "declined":
		return "Question closed without an answer"
	default:
		return "Question closed"
	}
}

func EndpointActionsFull(endpoint string, limit int) string {
	message := counted(limit, "{endpoint} has 1 unfinished action; wait for it or resolve it first", "{endpoint} has {count} unfinished actions; wait for them or resolve them first")
	return strings.Replace(message, "{endpoint}", endpoint, 1)
}

func EndpointSendRefused(endpoint, phase string) string {
	return strings.NewReplacer("{endpoint}", endpoint, "{phase}", phase).Replace("{endpoint} is {phase}; reconnect before sending")
}

func EndpointSendAbandoned(endpoint, phase string) string {
	return strings.NewReplacer("{endpoint}", endpoint, "{phase}", phase).Replace("{endpoint} is {phase}; reconnect to send")
}

func EndpointCallRefused(endpoint, phase string) string {
	return strings.NewReplacer("{endpoint}", endpoint, "{phase}", phase).Replace("{endpoint} is {phase}; reconnect first")
}

func EndpointSaveDisconnected(endpoint string) string {
	return strings.Replace("{endpoint} disconnected; reconnect to save", "{endpoint}", endpoint, 1)
}

func EndpointWindowsSaveFailed(cause error) string {
	return strings.Replace("Could not save open windows and drafts: {cause}", "{cause}", fmt.Sprint(cause), 1)
}

func EndpointRestoreCleanupFailed(cause error) string {
	return strings.Replace("Saved open windows and drafts, but could not remove old restore files: {cause}", "{cause}", fmt.Sprint(cause), 1)
}

func EndpointWindowsRestoreFailed(cause error) string {
	return strings.Replace("Could not restore the saved windows: {cause}", "{cause}", fmt.Sprint(cause), 1)
}

func EndpointDraftRestoreFailed(thread, endpoint, file string, cause error) string {
	return strings.NewReplacer("{thread}", thread, "{endpoint}", endpoint, "{file}", file, "{cause}", fmt.Sprint(cause)).Replace("Could not restore a saved draft for thread {thread} on {endpoint} ({file}): {cause}")
}
