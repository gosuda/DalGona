package messages

import (
	"fmt"
	"strings"
)

func NoticeWaiting(count int, thread, endpoint string) string {
	return strings.NewReplacer("{requests}", Requests(count), "{thread}", thread, "{endpoint}", endpoint).Replace("{requests} waiting on another thread: {thread} on {endpoint}.")
}

func NoticeOlderFailed(thread, endpoint, cause string) string {
	return strings.NewReplacer("{thread}", thread, "{endpoint}", endpoint, "{cause}", cause).Replace("Could not load older history of {thread} on {endpoint}: {cause}")
}

func NoticeOffline(endpoint string) string {
	return strings.Replace("{endpoint} is offline after its reconnect attempts. Reconnect to load its threads and send to it.", "{endpoint}", endpoint, 1)
}

func NoticeConnectFailed(endpoint string, cause error) string {
	if cause == nil {
		return strings.Replace("Could not connect to {endpoint}: no cause was reported", "{endpoint}", endpoint, 1)
	}
	return EndpointConnectFailed(endpoint, cause)
}

func NoticeIncompatible(endpoint string, cause error) string {
	reason := "no cause was reported"
	if cause != nil {
		reason = cause.Error()
	}
	return strings.NewReplacer("{endpoint}", endpoint, "{cause}", reason).Replace("{endpoint} cannot serve this desktop: {cause}")
}

func NoticeMutationFailed(action, endpoint, cause string) string {
	return strings.NewReplacer("{action}", action, "{endpoint}", endpoint, "{cause}", cause).Replace("Could not {action} on {endpoint}: {cause}")
}

func NoticeChecking(action, endpoint string) string {
	return strings.NewReplacer("{action}", action, "{endpoint}", endpoint).Replace("Checking whether {action} reached {endpoint}…")
}

func NoticeWaitingForConnection(endpoint, action string) string {
	return strings.NewReplacer("{endpoint}", endpoint, "{action}", action).Replace("Waiting for {endpoint} to connect to {action}.")
}

func NoticeChannel(label, latest string) string {
	return strings.NewReplacer("{label}", label, "{latest}", latest).Replace("{label}: {latest}")
}

func NoticeOpenFailed(thread, endpoint string, cause error) string {
	return strings.NewReplacer("{thread}", thread, "{endpoint}", endpoint, "{cause}", fmt.Sprint(cause)).Replace("Could not open {thread} on {endpoint}: {cause}")
}

func NoticeOpenFailedClosed(thread, endpoint string, cause error) string {
	return strings.Replace("{failure}. This window closed it.", "{failure}", NoticeOpenFailed(thread, endpoint, cause), 1)
}

func NoticeSwitchReverted(cause error) string {
	if cause == nil {
		return "The thread did not open, so its queued follow-ups stay with the current thread"
	}
	return strings.Replace("The thread did not open ({cause}), so the queued follow-ups stay with the current thread", "{cause}", fmt.Sprint(cause), 1)
}

func NoticeSwitchDiscard(thread string, count int, target string) string {
	text := counted(count, "{thread} has 1 queued follow-up. Opening {target} discards them after it opens. Choose Keep thread to keep its queue.", "{thread} has {count} queued follow-ups. Opening {target} discards them after it opens. Choose Keep thread to keep its queue.")
	return strings.NewReplacer("{thread}", thread, "{target}", target).Replace(text)
}
