package tui

import (
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/document"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

var sanitizeText = document.SanitizeText

var appendSanitized = document.AppendSanitized

var controlEscape = document.ControlEscape

var stringEnd = document.StringEnd

var stringTerminator = document.StringTerminator

func displayText(text string) string {
	for i := 0; i < len(text); i++ {
		if b := text[i]; b == '\n' || b == '\t' || b >= ' ' && b < 0x7f {
			continue
		}
		return string(appendDisplay(nil, text))
	}
	return text
}

func appendDisplay(dst []byte, src string) []byte {
	for i := 0; i < len(src); {
		r, size := utf8.DecodeRuneInString(src[i:])
		if r == utf8.RuneError && size <= 1 {
			dst = append(dst, src[i])
			i++
			continue
		}
		if esc, ok := controlEscape(r); ok {
			dst = append(dst, esc...)
		} else {
			dst = append(dst, src[i:i+size]...)
		}
		i += size
	}
	return dst
}

func controlDisplay(cluster string) string {
	if r, size := utf8.DecodeRuneInString(cluster); size == len(cluster) {
		if esc, ok := controlEscape(r); ok {
			return esc
		}
	}
	return cluster
}

func sanitizeItem(item rpc.Item) rpc.Item {
	if isAskItem(item) {
		return rpc.Item{Type: item.Type, ID: item.ID, Tool: item.Tool, Status: item.Status, Questions: item.Questions, Resolution: sanitizeText(item.Resolution)}
	}
	item.Text = sanitizeText(item.Text)
	item.Diagnostic = sanitizeText(item.Diagnostic)
	item.Output = sanitizeText(item.Output)
	item.Tool = sanitizeText(item.Tool)
	item.Server = sanitizeText(item.Server)
	item.Type = sanitizeText(item.Type)
	item.Status = sanitizeText(item.Status)
	if item.Changes != nil {
		changes := make([]rpc.FileChange, len(item.Changes))
		for i, change := range item.Changes {
			change.Path = sanitizeText(change.Path)
			change.Diff = sanitizeText(change.Diff)
			changes[i] = change
		}
		item.Changes = changes
	}
	return item
}
