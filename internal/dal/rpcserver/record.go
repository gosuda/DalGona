package rpcserver

import (
	"cmp"
	"encoding/json/jsontext"
	"regexp"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
)

const (
	targetLimit     = 1024
	diagnosticLimit = 200
)

var anchorLine = regexp.MustCompile(`^\[.*\S(?:#[0-9A-F]{4}(?:[0-9A-F]{4})?|@r[0-9a-f]{32}\.[0-9a-z]+)\]$`)

var targetArguments = map[string][]string{
	"read": {"path"}, "read_file": {"path"}, "write": {"path"}, "edit": {"path"},
	"ls": {"path"}, "list": {"path"}, "list_dir": {"path"},
	"search": {"pattern", "path"}, "grep": {"pattern", "path"}, "glob": {"pattern", "path"}, "find": {"pattern", "path"},
	"web_fetch": {"url"}, "websearch": {"query"}, "thread_search": {"query"}, "task": {"prompt"},
}

func firstContentLine(text string, limit int) string {
	for line := range strings.FieldsFuncSeq(text, func(r rune) bool { return r == '\n' || r == '\r' }) {
		if line = strings.TrimSpace(line); line != "" && !anchorLine.MatchString(line) {
			return strings.Clone(event.CutText(line, limit))
		}
	}
	return ""
}

func (t *tracker) targetLine(value string) string {
	return firstContentLine(t.commandField(value), targetLimit)
}

func (t *tracker) argumentTarget(call event.ToolCall) string {
	for _, key := range targetArguments[call.Name] {
		if value := argString(call.Args, key); value != "" {
			return t.targetLine(value)
		}
	}
	return ""
}

func (t *tracker) changeTarget(call event.ToolCall, changes []rpc.FileChange) string {
	if len(changes) > 0 {
		return firstContentLine(changes[0].Path, targetLimit)
	}
	paths := proposedPaths(call.Args)
	if len(paths) == 0 || !validDeclinedTarget(paths[0]) {
		return ""
	}
	return t.targetLine(paths[0])
}

func declinedTarget(args jsontext.Value) string {
	var first string
	_ = decodeParams(args, func(name string, d *jsontext.Decoder) error {
		if name != "paths" {
			return d.SkipValue()
		}
		return rpc.ReadArray(d, func() error {
			path, err := rpc.ReadString(d)
			first = cmp.Or(first, path)
			return err
		})
	})
	return firstContentLine(first, targetLimit)
}

func stripEscapes(text string) string {
	if strings.IndexByte(text, '\x1b') < 0 {
		return text
	}
	var out strings.Builder
	out.Grow(len(text))
	for i := 0; i < len(text); {
		if end, ok := textinput.EscapeEnd(text, i); ok {
			i = end
			continue
		}
		out.WriteByte(text[i])
		i++
	}
	return out.String()
}

func (t *tracker) diagnostic(it *rpc.Item) string {
	failed := it.Status == rpc.StatusFailed || it.Status == rpc.StatusDeclined
	tailOnly := it.Type == rpc.KindCommand && it.Spill != nil
	if !failed || tailOnly || it.Output == privateAskClosed {
		return ""
	}
	message, decoded := it.FailureText()
	shown := stripEscapes(message)
	if decoded || shown != message {
		shown = t.commandField(shown)
	}
	return firstContentLine(shown, diagnosticLimit)
}
