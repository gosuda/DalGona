package messages

import (
	"fmt"
	"strconv"
	"strings"
)

func WindowThreadList(endpoint string) string {
	return strings.Replace("Conversation threads on {endpoint}", "{endpoint}", endpoint, 1)
}

func WindowThreadLoadFailed(reason string) string {
	return strings.Replace("Could not load threads: {reason}", "{reason}", reason, 1)
}

func WindowStartEndpoint(endpoint string) string {
	return strings.Replace("on {endpoint}", "{endpoint}", endpoint, 1)
}

func WindowConnect(endpoint string) string {
	return strings.Replace("Connect to {endpoint}", "{endpoint}", endpoint, 1)
}

func WindowSubagentWaiting(reason string) string {
	return strings.Replace("Subagent waiting · {reason}", "{reason}", reason, 1)
}

func WindowQuestion(thread string) string {
	return strings.Replace("Question in {thread}", "{thread}", thread, 1)
}

func WindowApproval(thread string) string {
	return strings.Replace("Approval in {thread}", "{thread}", thread, 1)
}

func WindowUnsent(draft bool, queued int, thread string) string {
	text := "unsent draft in {thread}"
	if queued > 0 {
		if draft {
			text = counted(queued, "unsent draft and 1 queued follow-up in {thread}", "unsent draft and {count} queued follow-ups in {thread}")
		} else {
			text = counted(queued, "1 queued follow-up in {thread}", "{count} queued follow-ups in {thread}")
		}
	}
	return strings.Replace(text, "{thread}", thread, 1)
}

const WindowNoEndpoint = "no endpoint"

func WindowEndpoint(endpoint string, items []string) string {
	return strings.NewReplacer("{endpoint}", endpoint, "{items}", strings.Join(items, "; ")).Replace("On {endpoint}: {items}")
}

func WindowCloseTitle(reasons []string) string {
	return strings.Replace("Close with {reasons}?", "{reasons}", strings.Join(reasons, ", "), 1)
}

func WindowDivider(width string, maximum bool) string {
	text := "{width} dp. Use Left or Right to resize, Shift for larger steps, Home or End for limits."
	if maximum {
		text = "{width} dp. Use Left or Right to resize, Shift for larger steps, Home or End for limits. At maximum width."
	}
	return strings.Replace(text, "{width}", width, 1)
}

func WindowCandyFailures(failures int) string {
	return strings.Replace("Stuck · {failures} fails", "{failures}", strconv.Itoa(failures), 1)
}

func WindowAgentsWaiting(waiting int) string {
	return strings.Replace("{waiting} waiting", "{waiting}", strconv.Itoa(waiting), 1)
}

func WindowAgentsWorking(working int) string {
	return strings.Replace("{working} working", "{working}", strconv.Itoa(working), 1)
}

func WindowAgentsFailed(failed int) string {
	return strings.Replace("{failed} failed", "{failed}", strconv.Itoa(failed), 1)
}

func WindowRetry(minutes, seconds int64) string {
	return strings.NewReplacer("{minutes}", strconv.FormatInt(minutes, 10), "{seconds}", fmt.Sprintf("%02d", seconds)).Replace("rate limited · retrying in {minutes}m {seconds}s · esc stops")
}
