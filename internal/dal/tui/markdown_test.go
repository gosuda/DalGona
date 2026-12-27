package tui

import (
	"fmt"
	"image/color"
	"strconv"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func TestAnswerBlockRowsStartAtTheGutter(t *testing.T) {
	t.Parallel()
	answer := "# Title\n\n- one\n- two\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\nthe quick brown fox jumps over the lazy dog again and again until the very end of the line\n\n---\n"
	words := []string{"Title", "one", "a", "quick", "─"}
	for _, colour := range []bool{false, true} {
		for _, width := range []int{40, 100} {
			blocks := answerBlocks(t, answer, colour, width)
			if len(blocks) != len(words) {
				t.Fatalf("colour %v width %d: %d answer blocks, want %d: %q", colour, width, len(blocks), len(words), blocks)
			}
			for i, rows := range blocks {
				assertGutterBlock(t, fmt.Sprintf("colour %v width %d block %d", colour, width, i), rows, words[i], width)
			}
		}
	}
}

func answerBlocks(t *testing.T, answer string, colour bool, width int) [][]string {
	t.Helper()
	m := newTestModel(nil, Options{})
	m.screen.width = width
	m.input.composer.SetWidth(width)
	if colour {
		m, _ = drive(t, m, tea.ColorProfileMsg{Profile: colorprofile.TrueColor})
		m, _ = drive(t, m, tea.BackgroundColorMsg{Color: color.Black})
	}
	text := strconv.Quote(answer)
	m, _ = drive(t, m, newNotification("thread/started", []byte(`{"thread":{"id":"t1","name":"demo","preview":"","status":{"type":"active","activeFlags":[]},"turns":[]}}`)))
	m, _ = drive(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}`)))
	m, _ = drive(t, m, newNotification("item/started", []byte(`{"threadId":"t1","turnId":"turn-1","startedAtMs":1,"item":{"type":"agentMessage","id":"a1","text":""}}`)))
	m, _ = drive(t, m, newNotification("item/agentMessage/delta", []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"a1","delta":`+text+`}`)))
	m, _ = drive(t, m, newNotification("item/completed", []byte(`{"threadId":"t1","turnId":"turn-1","startedAtMs":1,"item":{"type":"agentMessage","id":"a1","text":`+text+`}}`)))
	m, _ = drive(t, m, docSnapshotNotification(t, "t1", "a1", answer))
	var blocks [][]string
	for _, entry := range m.out.entries {
		if strings.HasPrefix(entry.key, "block:t1:a1:") {
			blocks = append(blocks, strings.Split(entry.text, "\n"))
		}
	}
	return blocks
}

func assertGutterBlock(t *testing.T, label string, rows []string, word string, width int) {
	t.Helper()
	assertFrame(t, rows, width, len(rows)+1)
	if got := ansi.Strip(rows[0]); !strings.HasPrefix(got, "  ") || !strings.Contains(got[2:], word) {
		t.Fatalf("%s: first row %q, want %q after a 2-cell gutter", label, got, word)
	}
	if len(rows) < 2 || rows[len(rows)-1] != "" || strings.TrimSpace(ansi.Strip(rows[len(rows)-2])) == "" {
		t.Fatalf("%s: rows %q, want text then one blank spacer", label, rows)
	}
	for _, row := range rows {
		plain := ansi.Strip(row)
		if strings.TrimSpace(plain) != "" && !strings.HasPrefix(plain, "  ") {
			t.Fatalf("%s: row %q leaves the gutter", label, plain)
		}
	}
}

func TestAnswerTableWrapsHeaderAndDataInTheirColumns(t *testing.T) {
	t.Parallel()
	answer := "| HeaderTAIL | Notes |\n|:---|---:|\n| abcdefghijklEND | red green blue |\n| x | ok |\n| | |\n| last | done |\n"
	for _, colour := range []bool{false, true} {
		rows := assertAnswerTable(t, answerBlocks(t, answer, colour, 18), 18, []string{
			"  Header |  Notes",
			"  TAIL   |",
			"  abcdef |    red",
			"  ghijkl |  green",
			"  END    |   blue",
			"  x      |     ok",
			"         |",
			"  last   |   done",
		})
		for _, row := range rows[:2] {
			if !strings.Contains(row, "\x1b[1;") && !strings.Contains(row, "\x1b[1m") {
				t.Fatalf("colour %v: header lost bold styling: %q", colour, row)
			}
		}
	}
}

func TestAnswerTableWrapsWideGraphemesBesideShortCells(t *testing.T) {
	t.Parallel()
	answer := "| ID | View |\n|---|:---:|\n| A | 山川森e\u0301河海空Z |\n| B | tail |\n"
	assertAnswerTable(t, answerBlocks(t, answer, true, 15), 15, []string{
		"  ID |  View",
		"  A  | 山川森e\u0301",
		"     | 河海空Z",
		"  B  |  tail",
	})
}

func TestAnswerTableStacksCellsWhenColumnsCannotFit(t *testing.T) {
	t.Parallel()
	answer := "| ID | Key |\n|---|---|\n| 山川森 | abcdefEND |\n| y | `<U+0001>` |\n| x | last |\n"
	assertAnswerTable(t, answerBlocks(t, answer, false, 8), 8, []string{
		"  ID", "  |", "  Key",
		"  山川", "  森", "  |", "  abcde", "  fEND",
		"  y", "  |", "  <U+00", "  01>",
		"  x", "  |", "  last",
	})
}

func TestAnswerTableKeepsLongPathInOrder(t *testing.T) {
	t.Parallel()
	const width = 17
	path := strings.Repeat("a1b2c3d4", 512) + "/end"
	answer := "| Key | Path |\n|---|---|\n| src | " + path + " |\n| dst | next |\n"
	blocks := answerBlocks(t, answer, false, width)
	if len(blocks) != 1 {
		t.Fatalf("expected one table, got %d blocks", len(blocks))
	}
	rows := blocks[0]
	assertGutterBlock(t, "long path", rows, "Key", width)
	var got strings.Builder
	for _, row := range rows[1 : len(rows)-1] {
		left, right, ok := strings.Cut(ansi.Strip(row), "|")
		if !ok {
			t.Fatalf("missing path column in %q", row)
		}
		if strings.TrimSpace(left) == "dst" {
			if got.String() != path || strings.TrimSpace(right) != "next" {
				t.Fatalf("path or next row changed: %q, %q", got.String(), row)
			}
			return
		}
		got.WriteString(strings.TrimSpace(right))
	}
	t.Fatal("missing destination row after wrapped path")
}

func assertAnswerTable(t *testing.T, blocks [][]string, width int, want []string) []string {
	t.Helper()
	if len(blocks) != 1 {
		t.Fatalf("width %d: expected one table, got %q", width, blocks)
	}
	rows := blocks[0]
	assertGutterBlock(t, "table", rows, "", width)
	if len(rows) != len(want)+1 {
		t.Fatalf("width %d: got rows %q, want %q and a spacer", width, rows, want)
	}
	for i, line := range want {
		if got := ansi.Strip(rows[i]); got != line {
			t.Fatalf("width %d row %d: got %q, want %q", width, i, got, line)
		}
	}
	return rows
}

func TestCodeBlockKeepsCodeAfterClosedBlockComment(t *testing.T) {
	t.Parallel()
	lines := []string{
		`int x = 1 /* units */ + 2;`,
		`int y = f("/* in string */") /* one */ + g("// in string") /* two */ + 3;`,
		`int z = 3; // trailing line comment`,
		`int w = 4; /* unclosed comment`,
	}
	answer := "```\n" + strings.Join(lines, "\n") + "\n```\n"
	blocks := answerBlocks(t, answer, true, 120)
	var rendered strings.Builder
	for _, rows := range blocks {
		for _, row := range rows {
			rendered.WriteString(ansi.Strip(row))
			rendered.WriteString("\n")
		}
	}
	renderedText := rendered.String()
	for _, line := range lines {
		if !strings.Contains(renderedText, line) {
			t.Fatalf("rendered code block drops %q:\n%s", line, renderedText)
		}
	}
}
