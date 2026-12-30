package main

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode"
)

var generatedContent = generatedThread{"gen-content.jsonl", 16, 11793, "95547e717738226e417526a5c69252fbd19d6b416a375f5185d7bd350fd79b26"}

func (p wordPools) lines(count int, format, lang string, size int) string {
	var b strings.Builder
	for i := range count {
		fmt.Fprintf(&b, format, i, p.take(lang, size))
	}
	return b.String()
}

func (p wordPools) contentAnswers() []string {
	return []string{
		"[first](https://example.com/one) then [second](https://example.com/two): " + p.take("en", 90),
		"See https://example.com/bare/page and /srv/dalgona/config.toml or ./internal/dal/tui/rows.go:455 " + p.take("en", 90),
		"$$\nE = mc^2 + \\sum_{i=0}^{n} x_i\n$$\n\nInline $a+b$ " + p.take("ko", 90),
		"Run `go test ./...` with *one* **two** _three_ ***four*** ~~five~~ " + p.take("en", 90),
		"1. " + p.take("en", 30) + "\n   - [ ] " + p.take("ko", 30) + "\n   - [x] " + p.take("zh", 30) + "\n      > " + p.take("en", 30),
		"| left | center | right |\n|:-----|:------:|------:|\n" + p.lines(3, "| %d | %s | 漢字 |\n", "ko", 20),
		"<details><summary>" + p.take("en", 30) + "</summary>\n<p>x<br/>y</p>\n</details>\n\n<!-- hidden -->\n<span style=\"color:red\">" + p.take("en", 30) + "</span>",
		"first\r\nsecond\rthird " + p.take("en", 60) + "\r\n\r\n- " + p.take("en", 20) + "\r\n- " + p.take("en", 20),
		"bell\a back\b vt\v ff\f esc\x1b[31mred\x1b[0m osc\x1b]0;title\a del\x7f csi\u009b2J nul\x00 " + p.take("en", 60),
		"a\u200bb\u200cc\u200dd\u2060e\ufefff " + p.take("en", 90),
		"\u202eright to left\u202c \u200f\u200e \u2066isolated\u2069 עברית العربية " + p.take("en", 90),
		"Title " + p.take("en", 30) + "\n===\n\n> " + p.take("zh", 60) + "\n\n---\n\n" + p.take("ko", 60),
		"## Nested\n\n" + p.lines(10, "- %d %s\n", "en", 40) + p.lines(10, "  - %d %s\n", "ko", 40) + p.lines(10, "    1. %d %s\n", "zh", 40),
		"```go\n" + p.lines(40, "\tlog(%d, %s)\n", "en", 30) + "```",
		p.lines(16, "%d %s\n\n", "en", 300),
		"An open fence follows.\n\n```go\nfunc open() {\n" + p.lines(3, "\t// %d %s\n", "en", 30),
	}
}

func (p wordPools) content() ([]byte, error) {
	var turns []generatedTurn
	for i, answer := range p.contentAnswers() {
		prompt := fmt.Sprintf("%d. %s", i+1, p.take([]string{"en", "ko"}[i%2], 40))
		turns = append(turns, generatedTurn{"user", prompt}, generatedTurn{"assistant", answer})
	}
	turns[6], turns[7] = turns[7], generatedTurn{Role: "user"}
	raw, err := encodeTurns("generated-content", turns)
	return escapeInvisible(raw), err
}

func escapeInvisible(raw []byte) []byte {
	var b bytes.Buffer
	for _, r := range string(bytes.TrimSuffix(raw, []byte("\n"))) {
		if unicode.IsPrint(r) {
			b.WriteRune(r)
		} else {
			fmt.Fprintf(&b, `\u%04x`, r)
		}
	}
	b.WriteByte('\n')
	return b.Bytes()
}

func TestGeneratedContentShape(t *testing.T) {
	inputs, refs, err := parseTranscripts(generatedRaw(t, generatedContent))
	if err != nil || len(inputs) != 1 || len(inputs[0].Turns) != 32 || len(refs) != 16 {
		t.Fatalf("invalid content shape: %v", err)
	}
	contentTurnOrder(t, inputs[0].Turns)
	answers := make([]string, len(refs))
	for i, ref := range refs {
		answers[i] = ref.Text
	}
	contentConstructs(t, strings.Join(answers, "\x01"))
	contentSizes(t, answers)
}

func contentTurnOrder(t *testing.T, turns []turnInput) {
	t.Helper()
	if !slices.ContainsFunc(turns, func(turn turnInput) bool { return turn.Role == "user" && turn.Text == "" }) {
		t.Error("no empty user turn")
	}
	for i := 1; i < len(turns); i++ {
		if turns[i-1].Role == "assistant" && turns[i].Role == "assistant" {
			return
		}
	}
	t.Error("no two assistant turns in a row")
}

func contentConstructs(t *testing.T, all string) {
	t.Helper()
	for _, want := range []string{
		"](https://example.com/one)", "](https://example.com/two)", " https://example.com/bare/page ", " /srv/dalgona/config.toml ",
		"$$\n", "`go test ./...`", "**two**", "_three_", "~~five~~", "\n   - [ ] ", "|:-----|:------:|------:|", "<details>", "<br/>",
		"\r\n", "d\rt", "\x1b[31m", "\x00", "\a", "\x7f", "\u009b", "\u200b", "\u200d", "\ufeff", "\u202e", "\u200f", "\u2066",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("content thread lacks %q", want)
		}
	}
}

func contentSizes(t *testing.T, answers []string) {
	t.Helper()
	seen := map[string]bool{}
	long, open := 0, false
	for _, answer := range answers {
		seen[answer] = true
		open = open || strings.Count(answer, "```")%2 == 1
		if strings.Count(answer, "\n") > 24 && len(answer) > 1024 {
			long++
		}
	}
	if len(seen) != len(answers) || long < 3 || !open {
		t.Errorf("distinct=%d long=%d unclosed=%t, want %d, at least 3 and true", len(seen), long, open, len(answers))
	}
}
