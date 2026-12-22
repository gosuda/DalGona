package messages

import (
	"strconv"
	"strings"
)

const FolderCopied = "Copied folder path."

func FollowUps(n int) string {
	return counted(n, "1 follow-up queued", "{count} follow-ups queued")
}

func Requests(n int) string {
	return counted(n, "1 request", "{count} requests")
}

func RequestCoverage(n int, incomplete bool) string {
	if n == 0 {
		return "Open the thread to load waiting requests."
	}
	if incomplete {
		return counted(n, "1 known request. Some threads are unavailable.", "{count} known requests. Some threads are unavailable.")
	}
	return Requests(n)
}

type Unconfirmed struct {
	Endpoint string
	Action   string
}

func (u Unconfirmed) CheckThread() string {
	const text = "{endpoint} lost the connection before confirming whether it could {action}. Check the thread before sending it again."
	return u.describe(text)
}

func (u Unconfirmed) CheckReceipt() string {
	const text = "{endpoint} lost the connection before confirming whether it could {action}. Check its receipt before sending again."
	return u.describe(text)
}

func (u Unconfirmed) describe(text string) string {
	if strings.TrimSpace(u.Endpoint) == "" {
		u.Endpoint = "The endpoint"
	}
	if strings.TrimSpace(u.Action) == "" {
		u.Action = "complete the operation"
	}
	return strings.NewReplacer("{endpoint}", u.Endpoint, "{action}", u.Action).Replace(text)
}

func InterruptFailed(cause string) string {
	if strings.TrimSpace(cause) == "" {
		return "Interrupt failed: no cause was reported."
	}
	return strings.Replace("Interrupt failed: {cause}", "{cause}", cause, 1)
}

func StatusWindowTitle(title string) string {
	return strings.Replace("dalgona · {title}", "{title}", title, 1)
}

func StatusTaggedWindowTitle(title, status string) string {
	return strings.NewReplacer("{title}", title, "{status}", status).Replace("dalgona · {title} · {status}")
}

func StatusEndpoint(endpoint, phase string) string {
	return strings.NewReplacer("{endpoint}", endpoint, "{phase}", phase).Replace("{endpoint} · {phase}")
}

func StatusBackTo(title string) string {
	return strings.Replace("Back to {title}", "{title}", title, 1)
}

func StatusRenamed(title string) string {
	return strings.Replace("Renamed thread to {title}", "{title}", title, 1)
}

func StatusRename(title string) string {
	return strings.Replace("Rename {title}", "{title}", title, 1)
}

func StatusRenameHint(title string) string {
	return strings.Replace("{title} · Click to rename", "{title}", title, 1)
}

func StatusShowSidebar(shortcut string) string {
	return strings.Replace("Show sidebar ({shortcut})", "{shortcut}", shortcut, 1)
}

func StatusHideSidebar(shortcut string) string {
	return strings.Replace("Hide sidebar ({shortcut})", "{shortcut}", shortcut, 1)
}

func StatusHideDrawer(shortcut string) string {
	return strings.Replace("Hide drawer ({shortcut})", "{shortcut}", shortcut, 1)
}

func StatusShowInspectionDrawer(shortcut string, terminalActive bool) string {
	return inspectionDrawerOutcome(strings.Replace("Show inspection drawer ({shortcut})", "{shortcut}", shortcut, 1), terminalActive)
}

func StatusHideInspectionDrawer(shortcut string, terminalActive bool) string {
	return inspectionDrawerOutcome(strings.Replace("Hide inspection drawer ({shortcut})", "{shortcut}", shortcut, 1), terminalActive)
}

func inspectionDrawerOutcome(tip string, terminalActive bool) string {
	if !terminalActive {
		return tip
	}
	return strings.Replace("{tip} · Terminal session active", "{tip}", tip, 1)
}

func StatusWaitingCount(count int) string {
	return strings.Replace("Waiting {count}", "{count}", strconv.Itoa(count), 1)
}

func StatusWaitingFilter(active bool, count int) string {
	state := "off"
	if active {
		state = "active"
	}
	if count == 0 {
		return strings.Replace("Filter waiting threads ({state})", "{state}", state, 1)
	}
	return strings.NewReplacer("{state}", state, "{count}", strconv.Itoa(count)).Replace("Filter waiting threads ({state}, {count} waiting)")
}

func BandModel(model string) string {
	return strings.Replace("Model: {model}", "{model}", model, 1)
}

func BandModelDetail(model string) string {
	return strings.Replace("model {model}", "{model}", model, 1)
}

func BandApproval(mode string) (label, detail string) {
	return strings.Replace("Approval {mode}", "{mode}", mode, 1), strings.Replace("approval {mode}", "{mode}", mode, 1)
}

func BandEffort(effort string) (label, detail string) {
	return strings.Replace("Effort {effort}", "{effort}", effort, 1), strings.Replace("effort {effort}", "{effort}", effort, 1)
}

func BandSandbox(mode string, outer bool) (label, detail string) {
	label, detail = "Sandbox {mode}", "sandbox {mode}"
	if outer {
		label, detail = "Sandbox {mode} · outer sandbox", "sandbox {mode} · outer sandbox"
	}
	return strings.Replace(label, "{mode}", mode, 1), strings.Replace(detail, "{mode}", mode, 1)
}

func BandContext(percent string) (label, detail string) {
	return strings.Replace("Context {percent} used", "{percent}", percent, 1), strings.Replace("context {percent} used", "{percent}", percent, 1)
}

func BandFolder(path string) string {
	return strings.Replace("folder {path}", "{path}", path, 1)
}

func StatusWorkingDirectory(path string) string {
	return strings.Replace("Working directory {path}", "{path}", path, 1)
}

func BandFolderCopyFailed(cause string) string {
	return strings.Replace("Could not copy folder path: {cause}", "{cause}", cause, 1)
}

func StatusLabel(word string) string {
	return strings.Replace("Status {word}", "{word}", word, 1)
}

type StatusMark struct {
	Variant string
	Word    string
}

func (m StatusMark) MarkDetail() string {
	return strings.NewReplacer("{variant}", m.Variant, "{word}", m.Word).Replace("mark dalgona · {variant} · {word}")
}

func (m StatusMark) StatusDetail() string {
	return strings.NewReplacer("{variant}", m.Variant, "{word}", m.Word).Replace("status {variant} · {word}")
}

func (m StatusMark) Description(role string) string {
	return strings.NewReplacer("{role}", role, "{variant}", m.Variant, "{word}", m.Word).Replace("{role} · {variant} · {word}")
}

func BandMarkTooltip(word, label string) string {
	return strings.NewReplacer("{word}", word, "{label}", label).Replace("{word} · {label}")
}

func StatusPanelUnavailable(panel string) string {
	return strings.Replace("The {panel} panel is not part of this build; update dalgona to use it", "{panel}", panel, 1)
}

func StatusSandboxMode(mode string) string {
	return strings.Replace("sandbox mode: {mode}", "{mode}", mode, 1)
}

func StatusRequestedMode(mode string) string {
	return strings.Replace("requested mode: {mode}", "{mode}", mode, 1)
}

func StatusBackend(backend string, available bool, cause string) string {
	if available {
		return strings.Replace("backend: {backend} (available)", "{backend}", backend, 1)
	}
	if cause == "" {
		return strings.Replace("backend: {backend} (unavailable)", "{backend}", backend, 1)
	}
	return strings.NewReplacer("{backend}", backend, "{cause}", cause).Replace("backend: {backend} (unavailable: {cause})")
}

func StatusOuterSandbox(outer bool, reason string) string {
	if !outer {
		return "outer sandbox: no"
	}
	if reason == "" {
		return "outer sandbox: yes"
	}
	return strings.Replace("outer sandbox: yes ({reason})", "{reason}", reason, 1)
}
