//go:build gui

package composer

import (
	"slices"
	"strings"
	"time"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
)

const (
	interruptWindow = 2 * time.Second
	settleDelay     = 120 * time.Millisecond
)

type interruptGuard struct {
	until time.Time
	turn  string
}

func (g *interruptGuard) sync(turn string) {
	if turn == "" || g.turn != turn {
		*g = interruptGuard{}
	}
}

func (g *interruptGuard) escape(now time.Time, turn string, rateLimited bool) bool {
	if turn == "" {
		*g = interruptGuard{}
		return false
	}
	if rateLimited || (g.turn == turn && now.Before(g.until)) {
		*g = interruptGuard{}
		return true
	}
	*g = interruptGuard{until: now.Add(interruptWindow), turn: turn}
	return false
}

func (g interruptGuard) armed(now time.Time) bool { return g.turn != "" && now.Before(g.until) }

type recall struct {
	browsing int
	saved    textinput.Draft
}

func recallHistory(prompts, sent []string) []string {
	texts := make([]string, 0, len(prompts)+len(sent))
	for _, p := range prompts {
		if p != "" && (len(texts) == 0 || texts[len(texts)-1] != p) {
			texts = append(texts, p)
		}
	}
	for _, s := range sent {
		if s != "" && !slices.Contains(texts, s) {
			texts = append(texts, s)
		}
	}
	return texts
}

func (r *recall) idle() bool { return r.browsing < 0 }

func (r *recall) older(history []string, current textinput.Draft) (textinput.Draft, bool) {
	at := r.browsing - 1
	if r.idle() {
		at = len(history) - 1
	}
	if at < 0 {
		return textinput.Draft{}, false
	}
	if r.idle() {
		r.saved = current
	}
	r.browsing = at
	return textinput.Draft{Text: history[at]}, true
}

func (r *recall) newer(history []string) (textinput.Draft, bool) {
	if r.idle() {
		return textinput.Draft{}, false
	}
	r.browsing++
	if r.browsing < len(history) {
		return textinput.Draft{Text: history[r.browsing]}, true
	}
	saved := r.saved
	r.reset()
	return saved, true
}

func (r *recall) reset() { r.browsing, r.saved = -1, textinput.Draft{} }

func shellChipName(n, exit, lines int, truncated bool) string {
	return messages.ComposerShellChip(n, exit, lines, truncated)
}

func shellOutput(raw string) (string, int) {
	output := strings.TrimRight(strings.ToValidUTF8(raw, "\uFFFD"), "\n")
	return output, lineCount(output)
}

func shellText(command string, exit int, output string, truncated bool) string {
	longest, run := 0, 0
	for i := 0; i < len(output); i++ {
		if output[i] != '`' {
			run = 0
			continue
		}
		run++
		longest = max(longest, run)
	}
	fence := strings.Repeat("`", max(3, longest+1))
	if truncated {
		return messages.ComposerShellTextTruncated(command, exit, fence, output)
	}
	return messages.ComposerShellText(command, exit, fence, output)
}
