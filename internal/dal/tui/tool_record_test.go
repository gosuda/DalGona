package tui

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

var toolRecordText = map[string]map[int]string{
	"run-ok":          {60: "$ Done Shell echo ready exit 0 1s", 100: "$ Done Shell echo ready exit 0 1s"},
	"run-fail":        {60: "$ Failed Shell stat {{secret... · stat: cannot ... exit 1", 100: "$ Failed Shell stat {{secret:DAL_FIXTURE_TOKEN}} · stat: cannot statx '{{secret:DAL_FIX... exit 1"},
	"read-ok":         {60: "+ Done Read a.txt 2 lines 1s", 100: "+ Done Read a.txt 2 lines 1s"},
	"read-missing":    {60: "x Failed Read missing.txt · read: cannot inspect missi...", 100: "x Failed Read missing.txt · read: cannot inspect missing.txt: lstat /work/app/missing.txt: no ..."},
	"edit-ok":         {60: "+ Done Edited a.txt +1 −1", 100: "+ Done Edited a.txt +1 −1"},
	"edit-fail":       {60: "- Declined a.txt · patch: changes[0]: old is not in a.tx...", 100: "- Declined a.txt · patch: changes[0]: old is not in a.txt. Copy it again or read the file"},
	"ask-waiting":     {60: "? Waiting Ask 2 questions", 100: "? Waiting Ask 2 questions"},
	"ask-answered":    {60: "+ Done Ask 2 questions · answered", 100: "+ Done Ask 2 questions · answered"},
	"ask-skipped":     {60: "+ Done Ask 2 questions · skipped", 100: "+ Done Ask 2 questions · skipped"},
	"ask-dismissed":   {60: "+ Done Ask 1 question · dismissed", 100: "+ Done Ask 1 question · dismissed"},
	"ask-declined":    {60: "- Declined Ask 1 question", 100: "- Declined Ask 1 question"},
	"ask-timed-out":   {60: "~ Timed out Ask 1 question", 100: "~ Timed out Ask 1 question"},
	"ask-interrupted": {60: "/ Stopped Ask 1 question", 100: "/ Stopped Ask 1 question"},
}

type toolRecordRow struct {
	Case string         `json:"case"`
	Item jsontext.Value `json:"item"`
}

func toolRecords(t *testing.T) []toolRecordRow {
	t.Helper()
	data, err := os.ReadFile("../tool/ask/testdata/rows/tool-rows.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Rows []toolRecordRow `json:"rows"`
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Rows) == 0 {
		t.Fatal("the fixture holds no records")
	}
	return fixture.Rows
}

func rowHolding(t *testing.T, lines []string, label string) string {
	t.Helper()
	for _, text := range slices.Backward(lines) {
		if line := strings.TrimSpace(stripANSI(text)); strings.Contains(line, label) {
			return line
		}
	}
	t.Fatalf("no line holds %q in %q", label, lines)
	panic("unreachable")
}

func printedRow(t *testing.T, m model) string {
	t.Helper()
	text := strings.TrimSpace(stripANSI(strings.Join(pendingText(m.out.pending), "\n")))
	row := text[strings.LastIndex(text, "\n")+1:]
	if row == "" {
		t.Fatal("no row printed")
	}
	return row
}

func waitingRow(t *testing.T, m model) string {
	t.Helper()
	m, _ = drive(t, settleFrames(m), press('o', tea.ModCtrl, ""))
	return rowHolding(t, strings.Split(m.View().Content, "\n"), " Ask")
}

func liveRecordRow(t *testing.T, item jsontext.Value, width int) string {
	t.Helper()
	m := holdPrints(rowModel(t, width))
	m = rawUpdate(t, m, turnStartedMsg())
	m = notifyItem(t, m, "item/started", string(item))
	var head rpc.Item
	if err := json.Unmarshal(item, &head); err != nil {
		t.Fatal(err)
	}
	if head.Status == rpc.StatusInProgress {
		return waitingRow(t, m)
	}
	m = notifyItem(t, m, "item/completed", string(item))
	return printedRow(t, m)
}

func reopenedRecordRow(t *testing.T, item jsontext.Value, width int) string {
	t.Helper()
	var head rpc.Item
	if err := json.Unmarshal(item, &head); err != nil {
		t.Fatal(err)
	}
	status := "completed"
	if head.Status == rpc.StatusInProgress {
		status = head.Status
	}
	var read rpc.ThreadReadResponse
	if err := json.Unmarshal([]byte(`{"thread":{"id":"t1","name":"demo","preview":"","status":{"type":"idle","activeFlags":[]},"turns":[{"id":"turn-1","status":"`+status+`","items":[`+string(item)+`]}]}}`), &read); err != nil {
		t.Fatal(err)
	}
	m := rawUpdate(t, holdPrints(rowModel(t, width)), resultMsg{op: "resumed", value: &resumedThread{ThreadReadResponse: read}})
	if head.Status == rpc.StatusInProgress {
		return waitingRow(t, m)
	}
	return printedRow(t, m)
}

func TestToolRecordRowsMatchLiveAndReopened(t *testing.T) {
	t.Parallel()
	for _, record := range toolRecords(t) {
		for _, width := range []int{60, 100} {
			want := toolRecordText[record.Case][width]
			for name, row := range map[string]string{
				"live":     liveRecordRow(t, record.Item, width),
				"reopened": reopenedRecordRow(t, record.Item, width),
			} {
				if got := strings.Join(strings.Fields(row), " "); got != want {
					t.Errorf("%s %s at %d columns = %q, want %q", name, record.Case, width, got, want)
				}
			}
		}
	}
}

func TestSpilledCommandRowShowsFinalOutputLine(t *testing.T) {
	t.Parallel()
	const notice = "[output truncated: 70000 bytes total; full output: runs/exec/out; page it with read offset/limit]"
	for _, tc := range []struct{ name, output, want string }{
		{"command output", "cut head\nbuild failed\n\n" + notice, "build failed"},
		{"run error", "cut head\n\n" + notice + "\nsignal: killed", "signal: killed"},
	} {
		item := rpc.Item{Type: rpc.KindCommand, ID: "c", Command: "make", Target: "make", Status: rpc.StatusFailed, Output: tc.output, Spill: &rpc.OutputSpill{Path: "blobs/x", Bytes: 70000, SHA256: "x"}}
		m := rowModel(t, 100)
		got := strings.Join(strings.Fields(stripANSI(m.renderItem(item, verbosityMedium)[0])), " ")
		if want := "$ Failed Shell make · " + tc.want; got != want {
			t.Errorf("%s: row = %q, want %q", tc.name, got, want)
		}
	}
}

func TestRowWithoutRecordFieldsShowsLess(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ item, want string }{
		{`{"type":"commandExecution","id":"a","command":"make","status":"failed","aggregatedOutput":"boom","exitCode":2}`, "$ Failed Shell exit 2"},
		{`{"type":"dynamicToolCall","id":"a","tool":"read","arguments":{"path":"a.txt"},"status":"failed","aggregatedOutput":"boom"}`, "x Failed Read"},
		{`{"type":"fileChange","id":"a","changes":[{"path":"a.txt","kind":{"type":"update"},"diff":"","additions":1,"deletions":0},{"path":"b.txt","kind":{"type":"update"},"diff":"","additions":0,"deletions":0}],"status":"completed"}`, "+ Done Changed 2 files +1 −0"},
		{`{"type":"dynamicToolCall","id":"a","tool":"ask","arguments":{"questions":["q"]},"status":"completed"}`, "+ Done Ask"},
	} {
		got := strings.Join(strings.Fields(liveRecordRow(t, jsontext.Value(tc.item), 100)), " ")
		if got != tc.want {
			t.Errorf("row = %q, want %q", got, tc.want)
		}
	}
}

func TestCommandWithoutTargetKeepsCommandInReview(t *testing.T) {
	t.Parallel()
	m := notifyItem(t, rowModel(t, 100), "item/completed", `{"type":"commandExecution","id":"a","command":"make release","status":"completed","exitCode":0}`)
	row, review, _ := strings.Cut(stripANSI(entryText(t, m, fixtureItemKey("a"))), "\n")
	if strings.Contains(row, "make release") {
		t.Errorf("review header guessed a subject: %q", row)
	}
	assertContains(t, review, "make release")
}

func TestNarrowRowKeepsFileNameAndCommandStart(t *testing.T) {
	t.Parallel()
	const long = "internal/dal/very/deeply/nested/directory/tree/of/packages/important_file.go"
	const wide = "문서/아주/깊게/중첩된/디렉터리/경로를/가진/패키지/모음/중요한_파일.go"
	const command = "go test ./internal/dal/very/deeply/nested/directory/tree/of/packages/..."
	for _, tc := range []struct{ name, item, keeps string }{
		{"done", `{"type":"dynamicToolCall","id":"a","tool":"read","target":"` + long + `","status":"completed"}`, "Read internal/dal/very/deep.../important_file.go"},
		{"failed", `{"type":"dynamicToolCall","id":"a","tool":"read","target":"` + long + `","diagnostic":"read: cannot inspect the file that was named","status":"failed"}`, "Read .../important_file.go · read: cannot"},
		{"edited", `{"type":"fileChange","id":"a","target":"` + long + `","status":"completed","changes":[{"path":"` + long + `","kind":{"type":"update"},"diff":"","additions":1,"deletions":1}]}`, "/important_file.go"},
		{"wide", `{"type":"dynamicToolCall","id":"a","tool":"read","target":"` + wide + `","status":"completed"}`, ".../중요한_파일.go"},
		{"command", `{"type":"commandExecution","id":"a","command":"` + command + `","target":"` + command + `","status":"completed","exitCode":0}`, "Shell go test ./internal/dal/very"},
	} {
		row := strings.Join(strings.Fields(liveRecordRow(t, jsontext.Value(tc.item), 60)), " ")
		if !strings.Contains(row, tc.keeps) {
			t.Errorf("%s: row = %q, want it to hold %q", tc.name, row, tc.keeps)
		}
	}
}

func TestReviewHeaderMatchesPrintedRow(t *testing.T) {
	t.Parallel()
	declinedTwo := toolRecordRow{Case: "edit-fail-two", Item: jsontext.Value(`{"type":"fileChange","id":"edit-fail-two","changes":[],"status":"declined","arguments":{"paths":["a.txt","b.txt"]},"aggregatedOutput":"not requested","target":"a.txt","diagnostic":"not requested"}`)}
	for _, record := range append(toolRecords(t), declinedTwo) {
		if record.Case == "ask-waiting" {
			continue
		}
		for _, width := range []int{60, 100} {
			m := notifyItem(t, holdPrints(rowModel(t, width)), "item/completed", string(record.Item))
			var item rpc.Item
			if err := json.Unmarshal(record.Item, &item); err != nil {
				t.Fatal(err)
			}
			header, _, _ := strings.Cut(stripANSI(entryText(t, m, fixtureItemKey(item.ID))), "\n")
			if printed := printedRow(t, m); strings.TrimSpace(header) != printed {
				t.Errorf("%s at %d columns: review header %q, printed row %q", record.Case, width, header, printed)
			}
		}
	}
}

func TestCompletedRowStripsHostileDiagnostic(t *testing.T) {
	t.Parallel()
	m := notifyItem(t, holdPrints(rowModel(t, 100)), "item/completed", `{"type":"commandExecution","id":"a","command":"make","target":"make","diagnostic":"a\u001b]0;pwn\u0007\u001b[2Jb","status":"failed","exitCode":2}`)
	printed := strings.Join(pendingText(m.out.pending), "\n")
	if strings.Contains(printed, "pwn") || strings.Contains(printed, "\x1b[2J") {
		t.Errorf("row carries terminal controls: %q", printed)
	}
	assertContains(t, stripANSI(printed), "make · ab")
}

func TestShellRowMarksHiddenCharacters(t *testing.T) {
	t.Parallel()
	const command = "echo a\u200bb\u202e <U+202E>"
	const marked = "echo a<U+200B>b<U+202E> <U+003C>U+202E>"
	for _, msg := range []shellResultMsg{
		{n: 1, command: command, result: rpc.CommandExecResponse{ExitCode: 3, Stdout: "boom\n"}},
		{n: 1, command: command, err: errors.New("rpc failed")},
	} {
		m := rawUpdate(t, holdPrints(rowModel(t, 100)), msg)
		printed := stripANSI(strings.Join(pendingText(m.out.pending), "\n"))
		review := stripANSI(entryText(t, m, "shell:1"))
		header, _, _ := strings.Cut(review, "\n")
		assertContains(t, printed, marked)
		assertContains(t, header, marked)
		if strings.ContainsAny(printed+review, "\u200b\u202e") {
			t.Errorf("a hidden character reached the screen unmarked: %q / %q", printed, review)
		}
	}
}

func TestShortenedPathStaysPlain(t *testing.T) {
	t.Parallel()
	files := linkFixture(t, "unused")
	dir := filepath.Join(files.thread.cwd, strings.Repeat("nested/", 8))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	existing := filepath.Join(dir, "important_file.go")
	if err := os.WriteFile(existing, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		width int
		want  string
		links int
	}{
		{400, filepath.ToSlash(existing), 1},
		{60, ".../important_file.go", 0},
	} {
		m := holdPrints(rowModel(t, tc.width))
		m.thread.cwd, m.screen.env = files.thread.cwd, files.screen.env
		m = notifyItem(t, m, "item/completed", `{"type":"dynamicToolCall","id":"a","tool":"read","target":"`+filepath.ToSlash(existing)+`","status":"completed"}`)
		chunk, _ := m.nextChunk(24)
		if got := strings.Count(chunk, "\x1b]8;;file:"); got != tc.links {
			t.Errorf("%d columns: %d file links, want %d: %q", tc.width, got, tc.links, chunk)
		}
		if cells := toolCells(t, chunk, tc.width, 24); !strings.Contains(cells, tc.want) {
			t.Errorf("%d columns: row = %q, want it to hold %q", tc.width, cells, tc.want)
		}
	}
}

func TestNarrowRowKeepsFileCount(t *testing.T) {
	t.Parallel()
	const name = "a_generated_result_file_with_a_name_that_is_far_too_long_to_fit.go"
	for _, tc := range []struct{ target, want string }{
		{name, "2 files · ..."},
		{"internal/dal/very/deeply/nested/" + name, "2 files · ..."},
		{"internal/dal/very/deeply/nested/directory/tree/short.go", "2 files · internal/d"},
	} {
		for _, item := range []string{
			`{"type":"fileChange","id":"a","target":"` + tc.target + `","status":"completed","changes":[{"path":"` + tc.target + `","kind":{"type":"update"},"diff":"","additions":1,"deletions":1},{"path":"b.go","kind":{"type":"update"},"diff":"","additions":0,"deletions":0}]}`,
			`{"type":"fileChange","id":"a","target":"` + tc.target + `","diagnostic":"not requested","status":"declined","changes":[],"arguments":{"paths":["` + tc.target + `","b.go"]}}`,
		} {
			row := strings.Join(strings.Fields(liveRecordRow(t, jsontext.Value(item), 60)), " ")
			if !strings.Contains(row, tc.want) || !strings.Contains(row, tc.target[len(tc.target)-6:]) {
				t.Errorf("row = %q, want the count %q and the end of %q", row, tc.want, tc.target)
			}
		}
	}
}

func TestDeclinedReviewPrintsCutPathInFull(t *testing.T) {
	t.Parallel()
	const path = "internal/dal/very/deeply/nested/directory/tree/of/packages/important_file.go"
	m := holdPrints(rowModel(t, 60))
	m = notifyItem(t, m, "item/completed", `{"type":"fileChange","id":"a","target":"`+path+`","diagnostic":"patch: old is not in the file","aggregatedOutput":"patch: old is not in the file","status":"declined","changes":[],"arguments":{"paths":["`+path+`"]}}`)
	lines := strings.Split(stripANSI(entryText(t, m, fixtureItemKey("a"))), "\n")
	if header := strings.TrimSpace(lines[0]); header != printedRow(t, m) {
		t.Errorf("review header %q, printed row %q", header, printedRow(t, m))
	}
	body, _, found := strings.Cut(strings.Join(lines[1:], ""), " patch: old is not in the file")
	if !found || strings.Join(strings.Fields(body), "") != path {
		t.Errorf("review body = %q, want the full path above the reason", lines)
	}
	if strings.Contains(lines[0], path) {
		t.Errorf("header was not cut: %q", lines[0])
	}
}
