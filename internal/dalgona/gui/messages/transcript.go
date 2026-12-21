package messages

import (
	"strconv"
	"strings"
)

const (
	ReaderNoContent                 = "No content was recorded for this item."
	ReaderEmptyOutput               = "Empty output."
	ReaderLoadingSelection          = "Loading the full selection for copy."
	ReaderCopyThreadChanged         = "Copy stopped because the thread changed. Reopen the original thread to copy its text."
	ReaderCopyingFullText           = "Copying the full text"
	ReaderCopiedSelection           = "Copied the selection."
	ReaderChooseFullTextDestination = "Choose where to save the full text"
	ReaderExportStopped             = "Export stopped."
	ReaderChooseOneDestination      = "Export failed: choose exactly one destination file."
	ReaderFindPrompt                = "Type text to find."
)

func ReaderLoadingStopped(offset uint64, cause string) string {
	return strings.NewReplacer("{offset}", strconv.FormatUint(offset, 10), "{cause}", cause).Replace("Loading stopped at byte {offset}: {cause}")
}

func ReaderReleasedOutput(base, total uint64) string {
	return strings.NewReplacer("{base}", strconv.FormatUint(base, 10), "{total}", strconv.FormatUint(total, 10)).Replace("Showing from byte {base} of {total}; earlier output was released from memory.")
}

func ReaderLoadingProgress(shown, total string) string {
	return strings.NewReplacer("{shown}", shown, "{total}", total).Replace("Showing {shown} of {total}.")
}

func ReaderCopyAllFailed(cause string) string {
	return strings.Replace("Copy all failed: {cause}", "{cause}", cause, 1)
}

func ReaderCopiedFullText(size string) string {
	return strings.Replace("Copied the full text: {size}", "{size}", size, 1)
}

func ReaderExportedFullText(path string) string {
	return strings.Replace("Exported the full text to {path}", "{path}", path, 1)
}

func ReaderFindStopped(cause string) string {
	return strings.Replace("Find stopped: {cause}", "{cause}", cause, 1)
}

func ReaderFullTextMatches(matches, sections int) string {
	return strings.NewReplacer(
		"{matches}", counted(matches, "1 match", "{count} matches"),
		"{sections}", counted(sections, "1 section", "{count} sections"),
	).Replace("{matches} in {sections} of the full text")
}

func FoldedLines(n int) string {
	return counted(n, "… 1 more line folded", "… {count} more lines folded")
}

func MoreLines(n int) string {
	return counted(n, "… 1 more line", "… {count} more lines")
}

func ReaderPreviewFailed(name, cause string) string {
	return strings.NewReplacer("{name}", name, "{cause}", cause).Replace("The preview for {name} could not load: {cause}")
}

func ReaderDiff(heading string) string {
	return strings.Replace("diff {heading}", "{heading}", heading, 1)
}

func ReaderOmittedLines(n int) string {
	return counted(n, "… 1 more line omitted; open the full text to see them", "… {count} more lines omitted; open the full text to see them")
}

func ReaderMoreSymbols(summary string, remaining int) string {
	return strings.NewReplacer("{summary}", summary, "{remaining}", strconv.Itoa(remaining)).Replace("{summary} +{remaining} more")
}

func ReaderChooseDestination(title string) string {
	return strings.Replace("Choose where to save the {title}.", "{title}", title, 1)
}

func ReaderExportFailed(cause string) string {
	return strings.Replace("Export failed: {cause}", "{cause}", cause, 1)
}

func ReaderDestinationUnchanged(cause string) string {
	return strings.Replace("Export failed; the destination was not replaced: {cause}", "{cause}", cause, 1)
}

func ReaderFigureExport(format string) string {
	return strings.Replace("figure as {format}", "{format}", format, 1)
}

func ReaderFormulaExport(format string) string {
	return strings.Replace("formula as {format}", "{format}", format, 1)
}

const readerDisplaySuffix = " (this display)"

func ReaderDisplayScale(scale string) string {
	return strings.Replace("{scale}"+readerDisplaySuffix, "{scale}", scale, 1)
}

func ReaderSave(title string) string {
	return strings.Replace("Save {title}", "{title}", title, 1)
}

func ReaderSaved(title, path, scale string) string {
	if scale == "" {
		return strings.NewReplacer("{title}", title, "{path}", path).Replace("Saved the {title} to {path}")
	}
	return strings.NewReplacer("{title}", title, "{scale}", strings.TrimSuffix(scale, readerDisplaySuffix), "{path}", path).Replace("Saved the {title} at {scale} to {path}")
}

func ReaderCopiedSource(source string) string {
	return strings.Replace("Copied the {source}.", "{source}", source, 1)
}

func ReaderCopyFailed(cause string) string {
	return strings.Replace("Copy failed: {cause}", "{cause}", cause, 1)
}

func ReaderFigure(kind string) string {
	return strings.Replace("{kind} figure", "{kind}", kind, 1)
}

func ReaderFigureSource(kind string) string {
	return strings.Replace("{kind} source", "{kind}", kind, 1)
}

func ReaderRendering(kind string) string {
	return strings.Replace("Rendering the {kind} figure", "{kind}", kind, 1)
}

func ReaderFigureFailed(kind, cause string) string {
	return strings.NewReplacer("{kind}", kind, "{cause}", cause).Replace("The {kind} figure did not render: {cause}")
}

func ReaderFormulaFailed(cause string) string {
	return strings.Replace("The formula did not render: {cause}", "{cause}", cause, 1)
}

func ReaderFormula(source string) string {
	return strings.Replace("formula: {source}", "{source}", source, 1)
}

func ReaderPanLeft(target string) string {
	return strings.Replace("Pan left{target}", "{target}", target, 1)
}

func ReaderPanRight(target string) string {
	return strings.Replace("Pan right{target}", "{target}", target, 1)
}

func ReaderZoomIn(target string) string {
	return strings.Replace("Zoom in{target}", "{target}", target, 1)
}

func ReaderZoomOut(target string) string {
	return strings.Replace("Zoom out{target}", "{target}", target, 1)
}

func ReaderFit(target string) string {
	return strings.Replace("Fit{target}", "{target}", target, 1)
}

func ReaderFindOpenFailed(cause string) string {
	return strings.Replace("Find could not open: {cause}", "{cause}", cause, 1)
}

func ReaderFindFailed(cause string) string {
	return strings.Replace("Find failed: {cause}", "{cause}", cause, 1)
}

type ReaderFind struct{ At, Total, Documents, Available, Partial int }

func (f ReaderFind) Status() string {
	scope := counted(f.Documents, "1 transcript item", "{count} transcript items")
	var status string
	if f.Available == 0 {
		status = strings.Replace("No matches in {scope}.", "{scope}", scope, 1)
	} else {
		status = strings.NewReplacer("{at}", strconv.Itoa(f.At), "{total}", strconv.Itoa(f.Total), "{scope}", scope).Replace("Match {at} of {total} in {scope}.")
		if f.Total > f.Available {
			status += strings.Replace(" Find moves through the first {available}.", "{available}", strconv.Itoa(f.Available), 1)
		}
	}
	if f.Partial > 0 {
		status += counted(f.Partial, " 1 item is only partly loaded here; open Full text to search all of its text.", " {count} items are only partly loaded here; open Full text to search all of its text.")
	}
	return status
}

func ReaderFold(subject string, hidden int) string {
	if hidden > 0 {
		return strings.Replace("Expand {subject}", "{subject}", subject, 1)
	}
	return strings.Replace("Collapse {subject}", "{subject}", subject, 1)
}

func ReaderImageCopied(name string) string {
	return strings.Replace("Copied {name}.", "{name}", name, 1)
}

func ReaderImageCopyFailed(cause string) string {
	return strings.Replace("Copy image failed: {cause}", "{cause}", cause, 1)
}

func ReaderImageSaveFailed(cause string) string {
	return strings.Replace("Save image failed: {cause}", "{cause}", cause, 1)
}

func ReaderThumbnail(name string) string {
	return strings.Replace("Show thumbnail for {name}", "{name}", name, 1)
}

func ReaderFullSize(name string) string {
	return strings.Replace("View full size for {name}", "{name}", name, 1)
}

func ReaderCopyImage(number int) string {
	return strings.Replace("Copy image {number}", "{number}", strconv.Itoa(number), 1)
}

func ReaderRetryImage(number int) string {
	return strings.Replace("Retry image {number}", "{number}", strconv.Itoa(number), 1)
}

func ReaderSaveImage(number int) string {
	return strings.Replace("Save image {number}", "{number}", strconv.Itoa(number), 1)
}

func ReaderImageTitle(number int) string {
	return strings.Replace("image {number}", "{number}", strconv.Itoa(number), 1)
}

func ReaderImageTarget(number int) string {
	return strings.Replace(" image {number}", "{number}", strconv.Itoa(number), 1)
}

func ReaderImage(number int) string {
	return strings.Replace("Image {number}", "{number}", strconv.Itoa(number), 1)
}

func ReaderFullImage(number int) string {
	return strings.Replace("Image {number} full size", "{number}", strconv.Itoa(number), 1)
}

func ReaderImageFailed(cause string) string {
	return strings.Replace("the image could not be shown: {cause}", "{cause}", cause, 1)
}

func ReaderPixels(width, height int) string {
	return strings.NewReplacer("{width}", strconv.Itoa(width), "{height}", strconv.Itoa(height)).Replace("{width} × {height} pixels")
}

func ReaderHidePreview(name string) string {
	return strings.Replace("Hide preview for {name}", "{name}", name, 1)
}

func ReaderShowPreview(name string) string {
	return strings.Replace("Show preview for {name}", "{name}", name, 1)
}

func ReaderOpened(target string) string {
	return strings.Replace("Opened {target}", "{target}", target, 1)
}

func ReaderLinkFailed(cause string) string {
	return strings.Replace("The link did not open: {cause}", "{cause}", cause, 1)
}

func ReaderLatestTurnFailed(cause *string) string {
	if cause != nil {
		return strings.Replace("The turn failed: {cause}. Send your message again to retry, or start a new thread.", "{cause}", *cause, 1)
	}
	return "The turn failed. Send your message again to retry, or start a new thread."
}

func ReaderTurnFailed(cause *string) string {
	if cause != nil {
		return strings.Replace("The turn failed: {cause}", "{cause}", *cause, 1)
	}
	return "The turn failed."
}

func ReaderRetrying(cause string) string {
	return strings.Replace("Retrying after an error: {cause}", "{cause}", cause, 1)
}

func ReaderDirectory(path string) string {
	return strings.Replace("Directory: {path}", "{path}", path, 1)
}

func ReaderCappedOutputLines(lines int) string {
	return strings.Replace("more than {lines} lines", "{lines}", strconv.Itoa(lines), 1)
}

func ReaderOutputLines(lines int) string {
	return strings.Replace("{lines} lines", "{lines}", strconv.Itoa(lines), 1)
}

func ReaderCodeLines(lines int) string {
	return counted(lines, "1 line of code", "{count} lines of code")
}

func ReaderJumpToTurn(number int, preview string) string {
	return strings.NewReplacer("{number}", strconv.Itoa(number), "{preview}", preview).Replace("Jump to turn {number}: {preview}")
}

func ReaderTurn(number int) string {
	return strings.Replace("Turn {number}", "{number}", strconv.Itoa(number), 1)
}

func ReaderTaskState(state string) string {
	return strings.Replace("Task {state}", "{state}", state, 1)
}

func ReaderFullSource(field string) string {
	return strings.Replace("Full source: {field}", "{field}", field, 1)
}

func ReaderSourceRanges(start, end uint64) string {
	return strings.NewReplacer("{start}", strconv.FormatUint(start, 10), "{end}", strconv.FormatUint(end, 10)).Replace("Source ranges from byte {start} to {end}")
}

func ReaderSourceBytes(start, end uint64) string {
	return strings.NewReplacer("{start}", strconv.FormatUint(start, 10), "{end}", strconv.FormatUint(end, 10)).Replace("Source bytes {start} to {end}")
}

func ReaderTextLoadFailed(cause string) string {
	return strings.Replace("Text could not load: {cause}", "{cause}", cause, 1)
}

func ReaderFullTextOpenFailed(cause string) string {
	return strings.Replace("Full text could not open: {cause}", "{cause}", cause, 1)
}

func ReaderOldLine(number int) string {
	return strings.Replace("Old line {number}", "{number}", strconv.Itoa(number), 1)
}

func ReaderNewLine(number int) string {
	return strings.Replace("New line {number}", "{number}", strconv.Itoa(number), 1)
}

func ReaderMilliseconds(ms int64) string {
	return strings.Replace("{ms} ms", "{ms}", strconv.FormatInt(ms, 10), 1)
}

func ReaderExit(code int64) string {
	return strings.Replace("exit {code}", "{code}", strconv.FormatInt(code, 10), 1)
}

func ReaderJumpLatest(unseen int) string {
	if unseen > 0 {
		return strings.Replace("Jump to latest · {count} new", "{count}", strconv.Itoa(unseen), 1)
	}
	return "Jump to latest"
}

func ReaderTurnAnnouncementFailed(cause *string) string {
	if cause != nil {
		return strings.Replace("Failed: {cause}", "{cause}", *cause, 1)
	}
	return "Failed"
}

func ReaderFigureFilename(kind string) string {
	return strings.Replace("figure.{kind}", "{kind}", kind, 1)
}

func ReaderActionFailed(action, cause string) string {
	return strings.NewReplacer("{action}", action, "{cause}", cause).Replace("{action} failed: {cause}")
}

func ReaderActionNeedsSourceOpen(action string) string {
	return strings.Replace("{action} needs the complete source; open Full text for this output.", "{action}", action, 1)
}

func ReaderActionNeedsSourceWait(action string) string {
	return strings.Replace("{action} needs the complete source; wait for it to finish loading.", "{action}", action, 1)
}

func ReaderContentLoadFailed(cause string) string {
	return strings.Replace("Content could not load: {cause}", "{cause}", cause, 1)
}

func ReaderContentDisplayFailed(cause string) string {
	return strings.Replace("Content could not be displayed: {cause}", "{cause}", cause, 1)
}

func ReaderCopyPatchFailed(cause string) string {
	return strings.Replace("Copy patch failed: {cause}", "{cause}", cause, 1)
}

func ReaderMarkdownExportFailed(cause string) string {
	return strings.Replace("Markdown export failed: {cause}", "{cause}", cause, 1)
}

func ReaderFileChangesReadFailed(cause string) string {
	return strings.Replace("The file changes could not be read: {cause}", "{cause}", cause, 1)
}

func ReaderHighlightFailed(cause string) string {
	return strings.Replace("Code highlighting failed: {cause}", "{cause}", cause, 1)
}

func ReaderAdvisorName(name string) string {
	return strings.Replace("advisor {name}", "{name}", name, 1)
}

func ReaderAdvisorLabel(label, severity string) string {
	return strings.NewReplacer("{label}", label, "{severity}", severity).Replace("{label} · {severity}:")
}

func ReaderByteSize(n uint64) string {
	switch {
	case n >= 1<<20:
		return strings.Replace("{size} MiB", "{size}", strconv.FormatFloat(float64(n)/(1<<20), 'f', 1, 64), 1)
	case n >= 1<<10:
		return strings.Replace("{size} KiB", "{size}", strconv.FormatFloat(float64(n)/(1<<10), 'f', 1, 64), 1)
	default:
		return strings.Replace("{size} bytes", "{size}", strconv.FormatUint(n, 10), 1)
	}
}

func ReaderMoreThan(count int) string {
	return strings.Replace("more than {count}", "{count}", strconv.Itoa(count), 1)
}

func ReaderShowingLast(tail int, total string) string {
	return strings.NewReplacer("{tail}", strconv.Itoa(tail), "{total}", total).Replace("Showing the last {tail} of {total} lines.")
}

func ReaderShowingEndCounting(size string) string {
	return strings.Replace("Showing the end of {size} of output; counting its lines.", "{size}", size, 1)
}

func ReaderShowingEnd(count, size string) string {
	return strings.NewReplacer("{count}", count, "{size}", size).Replace("Showing the end of {count} lines ({size}) of output; open the full text for all of it.")
}
