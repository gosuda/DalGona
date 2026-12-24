package tui

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/gosuda/marksani"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const (
	copyShell   = "go test ./..."
	copyGo      = "fmt.Println(\"```\")\n\treturn"
	copyCommand = "printf '%s' \\\n\t\"\x1b[31mtwo  spaces\""
)

func copyTurns() []rpc.Turn {
	answer := "Run this:\n\n```sh\n" + copyShell + "\n```\n\nThen:\n\n~~~~go title\n" + copyGo + "\n~~~~\n"
	return []rpc.Turn{
		{ID: "turn-1", Status: "completed", Items: []rpc.Item{
			{Type: "userMessage", ID: "u1", Text: "show me ```not a target```"},
			{Type: "agentMessage", ID: "a1", Text: answer},
			{Type: "commandExecution", ID: "c1", Command: copyCommand, Output: "ok"},
		}},
		{ID: "turn-2", Status: "completed", Items: []rpc.Item{{Type: "agentMessage", ID: "a2", Text: "All done."}}},
	}
}

func clipboardTexts(messages []tea.Msg) []string {
	var found []string
	for _, msg := range messages {
		if fmt.Sprintf("%T", msg) == "tea.setClipboardMsg" {
			found = append(found, reflect.ValueOf(msg).String())
		}
	}
	return found
}

func clipboardText(t *testing.T, messages []tea.Msg) string {
	t.Helper()
	found := clipboardTexts(messages)
	if len(found) != 1 {
		t.Fatalf("command set the clipboard %d times, want once", len(found))
	}
	return found[0]
}

func copyModel(t *testing.T, caller caller) model {
	t.Helper()
	m := idleRewindModel(caller)
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 100, Height: 30})
	return m
}

func TestCopyPickerListsTargetsNewestFirst(t *testing.T) {
	t.Parallel()
	caller := &treeCaller{turns: copyTurns()}
	m, command := submitSlash(t, copyModel(t, caller), "/copy")
	m, _ = drainCallResults(t, m, command)
	if got, want := callMethods(caller.calls), []string{"thread/read", rpc.MethodDocumentSnapshot, rpc.MethodDocumentSnapshot}; !slices.Equal(got, want) {
		t.Fatalf("calls = %q, want %q", got, want)
	}
	if read := caller.calls[0].params; read != (rpc.ThreadReadParams{ThreadID: "t1", IncludeTurns: true}) {
		t.Fatalf("read params = %#v", read)
	}
	if m.list == nil {
		t.Fatal("/copy opened no list")
	}
	var rows []string
	for _, item := range m.list.items {
		rows = append(rows, item.label+" — "+item.detail)
	}
	want := []string{
		"Answer · All done. — 1 line",
		"Command · printf '%s' \\ — 2 lines",
		"Code go · fmt.Println(\"```\") — 2 lines",
		"Code sh · go test ./... — 1 line",
		"Answer · Run this: — 12 lines",
	}
	if !slices.Equal(rows, want) {
		t.Fatalf("copy rows =\n%q\nwant\n%q", rows, want)
	}
	assertContains(t, stripANSI(m.View().Content), "Copy to the clipboard", "Code sh · go test ./...")
	m, _ = drive(t, m, press(tea.KeyDown, 0, ""))
	m, command = drive(t, m, press(tea.KeyEnter, 0, ""))
	m, messages := drainCallResults(t, m, command)
	if got := clipboardText(t, messages); got != copyCommand {
		t.Fatalf("clipboard = %q, want the command as the agent wrote it %q", got, copyCommand)
	}
	if m.list != nil {
		t.Fatal("the copy list stayed open after Enter")
	}
	if want := "sent command to the terminal clipboard · 2 lines"; m.notice != want {
		t.Fatalf("notice = %q, want %q", m.notice, want)
	}
}

func TestCopyLatestCodeAndCommand(t *testing.T) {
	t.Parallel()
	cases := []struct{ input, clipboard, notice string }{
		{"/copy code", copyGo, "sent code block to the terminal clipboard · 2 lines"},
		{"/copy cmd", copyCommand, "sent command to the terminal clipboard · 2 lines"},
	}
	for _, tc := range cases {
		t.Run(tc.input, func(t *testing.T) {
			t.Parallel()
			m, command := submitSlash(t, copyModel(t, &treeCaller{turns: copyTurns()}), tc.input)
			if command == nil {
				t.Fatalf("%s produced no command", tc.input)
			}
			var messages []tea.Msg
			m, messages = drainCallResults(t, m, command)
			if got := clipboardText(t, messages); got != tc.clipboard {
				t.Fatalf("clipboard = %q, want %q", got, tc.clipboard)
			}
			if m.list != nil {
				t.Fatalf("%s opened a list", tc.input)
			}
			if m.notice != tc.notice {
				t.Fatalf("notice = %q, want %q", m.notice, tc.notice)
			}
		})
	}
}

func TestCopyWithNothingToCopy(t *testing.T) {
	t.Parallel()
	prompts := []rpc.Turn{{ID: "turn-1", Items: []rpc.Item{{Type: "userMessage", ID: "u1", Text: "hello"}, {Type: "agentMessage", ID: "a1", Text: "plain answer"}}}}
	cases := []struct {
		input, notice string
		turns         []rpc.Turn
	}{
		{"/copy", "nothing to copy yet; send a prompt first", nil},
		{"/copy code", "no code block to copy yet", prompts},
		{"/copy cmd", "no command to copy yet", prompts},
	}
	for _, tc := range cases {
		t.Run(tc.input, func(t *testing.T) {
			t.Parallel()
			m, command := submitSlash(t, copyModel(t, &treeCaller{turns: tc.turns}), tc.input)
			if command == nil {
				t.Fatalf("%s produced no command", tc.input)
			}
			var messages []tea.Msg
			m, messages = drainCallResults(t, m, command)
			if len(clipboardTexts(messages)) != 0 || m.list != nil {
				t.Fatalf("%s with nothing to copy opened a list or set the clipboard", tc.input)
			}
			if m.notice != tc.notice {
				t.Fatalf("notice = %q, want %q", m.notice, tc.notice)
			}
		})
	}
}

func TestCopyRefusesUnknownArgumentAndMissingThread(t *testing.T) {
	t.Parallel()
	caller := &treeCaller{turns: copyTurns()}
	m, command := submitSlash(t, copyModel(t, caller), "/copy everything")
	flatten(command)
	if len(caller.calls) != 0 {
		t.Fatalf("/copy with an unknown argument sent %#v", caller.calls)
	}
	if want := "usage: /copy, /copy code, or /copy cmd"; m.notice != want {
		t.Fatalf("notice = %q, want %q", m.notice, want)
	}
	bare := newTestModel(caller, Options{})
	bare, command = submitSlash(t, bare, "/copy")
	flatten(command)
	if len(caller.calls) != 0 {
		t.Fatalf("/copy without a thread sent %#v", caller.calls)
	}
	if want := "thread is not ready; wait for startup or use /new to retry"; bare.notice != want {
		t.Fatalf("notice = %q, want %q", bare.notice, want)
	}
}

func TestCopyRefusesTextOverTheLimit(t *testing.T) {
	t.Parallel()
	big := strings.Repeat("x", 1<<20+1)
	turns := []rpc.Turn{{ID: "turn-1", Items: []rpc.Item{{Type: "commandExecution", ID: "c1", Command: big}}}}
	m, command := submitSlash(t, copyModel(t, &treeCaller{turns: turns}), "/copy cmd")
	m, messages := drainCallResults(t, m, command)
	if got := clipboardTexts(messages); len(got) != 0 {
		t.Fatalf("a command over the limit reached the clipboard: %d bytes", len(got[0]))
	}
	if want := "command is just over 1 MiB; clipboard limit: 1 MiB; ask the agent to write it to a file"; m.notice != want || !m.noticeError {
		t.Fatalf("notice = %q, want the error %q", m.notice, want)
	}
	atLimit := []rpc.Turn{{ID: "turn-1", Items: []rpc.Item{{Type: "commandExecution", ID: "c1", Command: big[1:]}}}}
	m, command = submitSlash(t, copyModel(t, &treeCaller{turns: atLimit}), "/copy cmd")
	_, messages = drainCallResults(t, m, command)
	if got := clipboardText(t, messages); len(got) != 1<<20 {
		t.Fatalf("clipboard holds %d bytes, want the 1 MiB command", len(got))
	}
}

func TestCopyDropsReplyForAnotherThread(t *testing.T) {
	t.Parallel()
	m, command := submitSlash(t, copyModel(t, &treeCaller{turns: copyTurns()}), "/copy code")
	reply := command()
	m.thread.id = "t2"
	m, command = drive(t, m, reply)
	if len(clipboardTexts(flatten(command))) != 0 || m.notice != "" {
		t.Fatalf("a copy reply for another thread acted: notice %q", m.notice)
	}
}

type codeCopy struct {
	lang string
	text string
}

func TestCodeBlocks(t *testing.T) {
	t.Parallel()
	fence := "```"
	cases := []struct {
		name string
		text string
		want []codeCopy
	}{
		{"none", "plain\ntext", nil},
		{"one with language", fence + "go\na := 1\n" + fence, []codeCopy{{lang: "go", text: "a := 1"}}},
		{"no language", fence + "\nline one\n\nline three\n" + fence + "\nafter", []codeCopy{{text: "line one\n\nline three"}}},
		{"longer fence holds a shorter one", "`" + fence + "md\n" + fence + "sh\nls\n" + fence + "\n`" + fence, []codeCopy{{lang: "md", text: fence + "sh\nls\n" + fence}}},
		{"tilde fence holds backticks", "~~~\n" + fence + "\n~~~", []codeCopy{{text: fence}}},
		{"backtick fence is not closed by tildes", fence + "\na\n~~~\nb\n" + fence, []codeCopy{{text: "a\n~~~\nb"}}},
		{"unterminated block runs to the end", "intro\n" + fence + "py\nprint(1)\nprint(2)", []codeCopy{{lang: "py", text: "print(1)\nprint(2)"}}},
		{"empty block is no target", fence + "\n" + fence, nil},
		{"indented fence keeps the remaining indent", "   " + fence + "\n    deep\n   " + fence, []codeCopy{{text: " deep"}}},
		{"four spaces open an indented block, not a fence", "    " + fence + "\ncode\n    " + fence, []codeCopy{{text: fence}}},
		{"two blocks in order", fence + "a\n1\n" + fence + "\ntext\n" + fence + "b\n2\n" + fence, []codeCopy{{lang: "a", text: "1"}, {lang: "b", text: "2"}}},
	}
	for _, tc := range cases {
		got := extractCodeCopies(t, tc.text)
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: code blocks in %q = %#v, want %#v", tc.name, tc.text, got, tc.want)
		}
	}
}

func extractCodeCopies(t *testing.T, text string) []codeCopy {
	var got []codeCopy
	for _, block := range docBlocksForText(t, "a1", text) {
		if block.Kind != marksani.CodeBlock {
			continue
		}
		if runsPlainText(block.Runs) == "" {
			continue
		}
		var parts []string
		for _, span := range codeCopySpans(block) {
			parts = append(parts, text[span.Start:span.End])
		}
		copied := strings.Join(parts, "\n")
		if trimmed, ok := strings.CutSuffix(copied, "\r\n"); ok {
			copied = trimmed
		} else if trimmed, ok := strings.CutSuffix(copied, "\n"); ok {
			copied = trimmed
		}
		got = append(got, codeCopy{lang: block.Language, text: copied})
	}
	return got
}
