package transcript

import (
	"bytes"
	"cmp"
	json "encoding/json/v2"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
)

func summaryText(text string) string {
	const limit = 256
	if len(text) > limit {
		text = string(validPrefix([]byte(text[:limit]))) + "…"
	}
	return textinput.ApprovalText(strings.ReplaceAll(singleLine(text), "\t", " "))
}

func hasToolTarget(e Entry) bool {
	if e.Item.Header.Type != rpc.KindDynamic {
		return false
	}
	switch e.Facts.tool {
	case "read", "write", "edit", "find", "grep", "ls", "eval":
		return true
	}
	return false
}

func toolTarget(e Entry, args fieldText) string {
	if !hasToolTarget(e) || args.absent || !completeField(args) {
		return ""
	}
	var fields struct {
		Path string `json:"path"`
		Code string `json:"code"`
	}
	if json.Unmarshal([]byte(args.text), &fields) != nil {
		return ""
	}
	if e.Facts.tool == "eval" {
		if fields.Code == "" {
			return ""
		}
		return messages.ReaderCodeLines(lineCount(fields.Code))
	}
	return summaryText(fields.Path)
}

func changeProgress(changes []change) string {
	files := countLabel(len(changes), "file", "files")
	plus, minus := 0, 0
	for _, c := range changes {
		if c.Omitted || !c.Counted || !c.DeleteCount {
			return files
		}
		plus += c.Additions
		minus += c.Deletions
	}
	return files + " · +" + strconv.Itoa(plus) + " −" + strconv.Itoa(minus)
}

func firstDiagnostic(text string) string {
	for line := range strings.SplitSeq(text, "\n") {
		if line = strings.TrimSpace(line); line != "" && !anchorLine.MatchString(line) {
			return strings.Clone(summaryText(line))
		}
	}
	return ""
}

func (s *sheet) outputSummary(e Entry, out fieldText) {
	s.failed = cmp.Or(s.failed, out.failed)
	switch {
	case out.counted && out.capped:
		s.progress = messages.ReaderCappedOutputLines(out.lines)
	case out.counted:
		s.progress = messages.ReaderOutputLines(out.lines)
	case out.large:
		s.progress = byteSize(out.total)
	case out.ready && out.text != "":
		s.progress = countLabel(strings.Count(strings.TrimSuffix(out.text, "\n"), "\n")+1, "line", "lines")
	}
	if e.Failed() || e.status() == rpc.StatusDeclined {
		s.diagnostic = toolOutputDiagnostic(out)
	}
}

func toolOutputDiagnostic(out fieldText) string {
	if out.diagnostic != "" || !completeField(out) {
		return out.diagnostic
	}
	return firstDiagnostic(out.text)
}

func outputTail(tail []byte) []byte {
	cut := max(0, len(tail)-tailKeep)
	for cut < len(tail) && !utf8.RuneStart(tail[cut]) {
		cut++
	}
	start := max(0, cut-tailKeep)
	if esc := bytes.LastIndexByte(tail[start:cut], '\x1b'); esc >= 0 {
		if end, ok := textinput.EscapeEnd(string(tail[start+esc:]), 0); ok {
			cut = max(cut, start+esc+end)
		}
	}
	return validPrefix(tail[cut:])
}
