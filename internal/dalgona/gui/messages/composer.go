package messages

import (
	"image"
	"strconv"
	"strings"
)

func PastedText(lines int) string {
	return counted(lines, "Pasted text · 1 line", "Pasted text · {count} lines")
}

func ComposerSkippedImage(name string, images, mib int) string {
	return strings.NewReplacer("{name}", name, "{images}", strconv.Itoa(images), "{mib}", strconv.Itoa(mib)).Replace("{name}: skipped; attachments hold at most {images} images and {mib} MiB per message")
}

func ComposerImageError(cause string) string {
	return strings.Replace("This image cannot be shown: {cause}", "{cause}", cause, 1)
}

func ComposerImageMissing(name string) string {
	return strings.Replace("Image · {name} · missing", "{name}", name, 1)
}

func ComposerImageLabel(name, format, size string) string {
	return strings.NewReplacer("{name}", name, "{format}", format, "{size}", size).Replace("Image · {name} · {format} · {size}")
}

func ComposerAttachmentPreview(prefix string, remaining int) string {
	return strings.NewReplacer("{prefix}", prefix, "{remaining}", strconv.Itoa(remaining)).Replace("{prefix}… {remaining} more bytes in the attachment")
}

func ComposerImageDetails(name, format string, dimensions image.Point, size string) string {
	return strings.NewReplacer("{name}", name, "{format}", format, "{width}", strconv.Itoa(dimensions.X), "{height}", strconv.Itoa(dimensions.Y), "{size}", size).Replace("{name} · {format} · {width} × {height} pixels · {size}")
}

func ComposerPreview(name string) string {
	return strings.Replace("Preview of {name}", "{name}", name, 1)
}

func ComposerThumbnail(name string) string {
	return strings.Replace("Thumbnail of {name}", "{name}", name, 1)
}

func ComposerNoFiles(query, root string) string {
	return strings.NewReplacer("{query}", query, "{root}", root).Replace("No files match @{query} in {root}")
}

func ComposerNoFilesYet(query string) string {
	return strings.Replace("No files match @{query} so far; the search stopped before checking every file", "{query}", query, 1)
}

func ComposerSearchFailed(cause string) string {
	return strings.Replace("File search failed: {cause}. Type the file path instead.", "{cause}", cause, 1)
}

func ComposerHistorySearch(match, total int) string {
	if total == 0 {
		return "Reverse history search (Ctrl+R) · No matching prompts"
	}
	return strings.NewReplacer("{match}", strconv.Itoa(match), "{total}", strconv.Itoa(total)).Replace("Reverse history search (Ctrl+R) · Match {match}/{total}")
}

func ComposerShellHelp(root string) string {
	return strings.Replace("Enter runs the command in {root}. It is not sent to the agent.", "{root}", root, 1)
}

func ComposerShellHelpLocal(root string) string {
	return strings.Replace("Enter runs the command locally in {root}. Output is excluded from agent context.", "{root}", root, 1)
}

func ComposerQueueLabel(count int) string {
	return strings.Replace("Queued follow-ups · {count}", "{count}", strconv.Itoa(count), 1)
}

func ComposerQueueHeldLabel(count int) string {
	return strings.Replace("Queued follow-ups · {count} · Held after the last turn — select Send next to continue", "{count}", strconv.Itoa(count), 1)
}

func ComposerFollowUpSummary(line string, attachments int) string {
	if attachments == 0 {
		return line
	}
	suffix := counted(attachments, "1 attachment", "{count} attachments")
	if line == "" {
		return suffix
	}
	return line + " · " + suffix
}

func ComposerThinkingEffortSet(value string) string {
	return strings.Replace("Thinking effort set to {value}", "{value}", value, 1)
}

func ComposerApprovalModeSet(value string) string {
	return strings.Replace("Approval mode set to {value}", "{value}", value, 1)
}

func ComposerSelectorModel(label string) string {
	return strings.Replace("Model: {label}", "{label}", label, 1)
}

func ComposerSelectorEffort(shown string) string {
	return strings.Replace("Effort: {shown}", "{shown}", shown, 1)
}

func ComposerSelectorApproval(value string) string {
	return strings.Replace("Approval: {value}", "{value}", value, 1)
}

func ComposerSelectorSandbox(shown string) string {
	return strings.Replace("Sandbox: {shown}", "{shown}", shown, 1)
}

func ComposerShellFailure(err error) string {
	if err == nil {
		return "The shell command failed before it ran."
	}
	return strings.Replace("The shell command failed: {cause}", "{cause}", err.Error(), 1)
}

func ComposerShellChip(number, exit, lines int, truncated bool) string {
	text := counted(lines, "[Shell #{number} exit {exit}, 1 line]", "[Shell #{number} exit {exit}, {count} lines]")
	return composerShellOutcome(strings.NewReplacer("{number}", strconv.Itoa(number), "{exit}", strconv.Itoa(exit)).Replace(text), truncated)
}

func ComposerShellTitle(number int, command string) string {
	return strings.NewReplacer("{number}", strconv.Itoa(number), "{command}", command).Replace("Shell #{number} · {command}")
}

func ComposerShellTransient(status string) string {
	return strings.Replace("{status} · Not saved to history", "{status}", status, 1)
}

func ComposerShellRunning(root string) string {
	return strings.Replace("Running in {root}", "{root}", root, 1)
}

func ComposerShellTimeout(truncated bool) string {
	return composerShellOutcome("Timed out after 120 s", truncated)
}

func ComposerShellStopped(truncated bool) string {
	return composerShellOutcome("Stopped before it finished", truncated)
}

func ComposerShellNoExitCode(truncated bool) string {
	return composerShellOutcome("Exited without an exit code", truncated)
}

func ComposerShellExit(exit, lines int, truncated bool) string {
	status := strings.Replace(counted(lines, "exit {exit}, 1 line", "exit {exit}, {count} lines"), "{exit}", strconv.Itoa(exit), 1)
	return composerShellOutcome(status, truncated)
}

func ComposerShellText(command string, exit int, fence, output string) string {
	return strings.NewReplacer("{command}", command, "{exit}", strconv.Itoa(exit), "{fence}", fence, "{output}", output).Replace("Output of `{command}` (exit {exit}):\n{fence}\n{output}\n{fence}")
}

func ComposerShellTextTruncated(command string, exit int, fence, output string) string {
	return strings.NewReplacer("{command}", command, "{exit}", strconv.Itoa(exit), "{fence}", fence, "{output}", output).Replace("Output of `{command}` (exit {exit}, truncated at 64 KiB):\n{fence}\n{output}\n{fence}")
}

func composerShellOutcome(status string, truncated bool) string {
	if !truncated {
		return status
	}
	return strings.Replace("{status} · output truncated at 64 KiB", "{status}", status, 1)
}
