package messages

import (
	"strconv"
	"strings"
)

func CodeDiffSyntax(what string) string {
	return strings.Replace("code: refuse diff: {what}; send a unified diff with ---/+++/@@ headers", "{what}", what, 1)
}

func CodeDiffMismatch(hunk, line int) string {
	return strings.NewReplacer("{hunk}", strconv.Itoa(hunk), "{line}", strconv.Itoa(line)).Replace("code: refuse patch of hunk {hunk} at old line {line}: context does not match the source")
}

func CodeDiffBudget(oldName, newName string, bytes, limit int) string {
	return strings.NewReplacer("{old}", oldName, "{new}", newName, "{bytes}", strconv.Itoa(bytes), "{limit}", strconv.Itoa(limit)).Replace("code: diff-budget: {old} to {new} is {bytes} bytes over the {limit}-byte diff limit; showing the omitted state")
}

func CodeDiffOverLimit(bytes, limit int) string {
	return strings.NewReplacer("{bytes}", strconv.Itoa(bytes), "{limit}", strconv.Itoa(limit)).Replace("{bytes} bytes over the {limit}-byte diff limit")
}

func CodeDiffBinary(oldName, newName string) string {
	return strings.NewReplacer("{old}", oldName, "{new}", newName).Replace("Binary files {old} and {new} differ")
}

func CodeDiffUnavailable(newName string) string {
	return strings.Replace("Content unavailable for {new}", "{new}", newName, 1)
}

func CodeDiffOmitted(reason string) string {
	return strings.Replace("Diff omitted: {reason}", "{reason}", reason, 1)
}

func CodeDiffRenamed(oldName, newName string) string {
	return strings.NewReplacer("{old}", oldName, "{new}", newName).Replace("Renamed from {old} to {new}")
}

func CodeDiffGap(count int) string {
	return strings.Replace("… {count} unchanged lines …", "{count}", strconv.Itoa(count), 1)
}

func CodeHighlightEncoding(language string, bytes int) string {
	return strings.NewReplacer("{language}", language, "{bytes}", strconv.Itoa(bytes)).Replace("code: refuse {language} block of {bytes} bytes: invalid UTF-8; send valid UTF-8 source")
}

func CodeHighlightBudget(name, language string, bytes, limit int) string {
	return strings.NewReplacer("{name}", name, "{language}", language, "{bytes}", strconv.Itoa(bytes), "{limit}", strconv.Itoa(limit)).Replace("code: {name}: {language} block of {bytes} bytes exceeds the {limit}-byte highlighting budget; showing plain code")
}

func DocumentMarkdownSize(size, limit int) string {
	return strings.NewReplacer("{size}", strconv.Itoa(size), "{limit}", strconv.Itoa(limit)).Replace("This message has {size} bytes, above the {limit} byte Markdown limit, so it shows as literal source.")
}

func DocumentMarkdownLine(start, length, limit int) string {
	return strings.NewReplacer("{start}", strconv.Itoa(start), "{length}", strconv.Itoa(length), "{limit}", strconv.Itoa(limit)).Replace("Line at byte {start} has {length} bytes, above the {limit} byte Markdown line limit, so this message shows as literal source.")
}

func DocumentNesting(start, max int) string {
	return strings.NewReplacer("{start}", strconv.Itoa(start), "{max}", strconv.Itoa(max)).Replace("Markdown at byte {start} nests deeper than {max} levels, so its deeper levels show at level {max}.")
}

func DocumentInlineNesting(start, max int) string {
	return strings.NewReplacer("{start}", strconv.Itoa(start), "{max}", strconv.Itoa(max)).Replace("Inline Markdown at byte {start} nests deeper than {max} levels, so this block shows as literal source.")
}

func DocumentRow(start, limit int) string {
	return strings.NewReplacer("{start}", strconv.Itoa(start), "{limit}", strconv.Itoa(limit)).Replace("Text at byte {start} runs longer than {limit} bytes without a break, so it wraps at a character boundary.")
}
