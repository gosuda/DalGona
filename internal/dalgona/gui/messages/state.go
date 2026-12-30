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

func EndpointDraftsSetAside(count int, folder string) string {
	return strings.Replace(counted(count, "1 saved file was set aside. It is kept in {folder} until you delete it", "{count} saved files were set aside. They are kept in {folder} until you delete them"), "{folder}", folder, 1)
}

func EndpointFileNotMoved(file string, cause error) string {
	return strings.NewReplacer("{file}", file, "{cause}", fmt.Sprint(cause)).Replace("The saved file {file} could not be moved aside: {cause}")
}

func EndpointBlobsSetAside(folder string) string {
	return strings.Replace("Unreadable image files were moved to {folder}", "{folder}", folder, 1)
}

func EndpointDraftNotFinished(file string, cause error) string {
	return strings.NewReplacer("{file}", file, "{cause}", fmt.Sprint(cause)).Replace("The interrupted save of {file} could not be finished: {cause}")
}

func EndpointFolderUnreadable(cause error) string {
	return strings.Replace("The folder of kept draft files could not be read: {cause}", "{cause}", fmt.Sprint(cause), 1)
}

func EndpointStateFolderLimit(files, mib int) string {
	return strings.NewReplacer("{files}", strconv.Itoa(files), "{mib}", strconv.Itoa(mib)).Replace("The state folder holds more than {files} files or {mib} MiB. Dalgona opened only part of it and left the rest untouched.")
}

func EndpointDraftImageMissing(thread, endpoint, name string) string {
	if thread == "" {
		return strings.NewReplacer("{name}", name, "{endpoint}", endpoint).Replace("The image {name} is missing from an unsent new message on {endpoint}. Remove or replace it before sending")
	}
	return strings.NewReplacer("{name}", name, "{endpoint}", endpoint, "{thread}", thread).Replace("The image {name} is missing from the unsent message for thread {thread} on {endpoint}. Remove or replace it before sending")
}

func EndpointDraftImageBlocked(name string) string {
	return strings.Replace("{name} is missing. Remove or replace the image before sending", "{name}", name, 1)
}

func EndpointDraftsUnreadable(cause error) string {
	return strings.Replace("Dalgona cannot read the saved drafts ({cause}), so it saves none in this session. Messages typed now are kept only until this window closes", "{cause}", fmt.Sprint(cause), 1)
}

func EndpointDraftsOwnedElsewhere() string {
	return "Another dalgona window owns the saved drafts. Messages typed in this one are kept only until it closes"
}

func EndpointDraftsNotLocked(cause error) string {
	return strings.Replace("Dalgona cannot lock its state folder ({cause}), so it does not read or change the saved drafts. Messages typed now are kept only until this window closes", "{cause}", fmt.Sprint(cause), 1)
}
