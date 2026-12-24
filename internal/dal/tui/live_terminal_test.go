package tui

import (
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/cvt"
	"github.com/charmbracelet/x/ansi"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func rawNote(method, params string) notificationMsg {
	return newNotification(method, []byte(params))
}

func streamingTurn(t *testing.T, width int) model {
	t.Helper()
	m := newTestModel(nil, Options{})
	m.screen.width = width
	m.input.composer.SetWidth(width)
	m, _ = drive(t, m, rawNote("thread/started", `{"thread":{"id":"t1","name":"demo","preview":"","status":{"type":"active","activeFlags":[]},"turns":[]}}`))
	m, _ = drive(t, m, turnStartedMsg())
	return m
}

func answerDelta(text string) notificationMsg {
	return rawNote("item/agentMessage/delta", `{"threadId":"t1","turnId":"turn-1","itemId":"a1","delta":`+strconv.Quote(text)+`}`)
}

func entryIndex(m model, prefix, holds string) int {
	for i, entry := range m.out.entries {
		if strings.HasPrefix(entry.key, prefix) && strings.Contains(ansi.Strip(entry.text), holds) {
			return i
		}
	}
	return -1
}

func entryCount(m model, holds string) int {
	count := 0
	for _, entry := range m.out.entries {
		count += strings.Count(ansi.Strip(entry.text), holds)
	}
	return count
}

func TestCodeRowsKeepTheAnswerGutterAndWidth(t *testing.T) {
	t.Parallel()
	const width = 40
	m := streamingTurn(t, width)
	long := "\treturn x * 1 // " + strings.Repeat("y", 60)
	m, _ = drive(t, m, answerDelta("```go\nfunc f() {\n"+long+"\n}\n```\nafter the code\n"))
	m, _ = drive(t, m, rawNote("item/completed", `{"threadId":"t1","turnId":"turn-1","item":{"type":"agentMessage","id":"a1","text":""}}`))
	m, _ = drive(t, m, docSnapshotNotification(t, "t1", "a1", "```go\nfunc f() {\n"+long+"\n}\n```\nafter the code\n"))
	code := codeEntries(m)
	if len(code) != 1 {
		t.Fatalf("code entries = %q, want 1", code)
	}
	rows := code[0]
	assertCodeRows(t, rows, width)
	if len(rows) < 7 || !strings.Contains(strings.Join(rows, ""), strings.Repeat("y", 10)) {
		t.Fatalf("code block rows = %q, want long line wrapped inside the width", rows)
	}
	if strings.TrimSpace(ansi.Strip(rows[len(rows)-2])) != "```" || rows[len(rows)-1] != "" {
		t.Fatalf("closing fence tail = %q, want the fence and one blank spacer", rows[len(rows)-2:])
	}
}

func codeEntries(m model) [][]string {
	var code [][]string
	for _, entry := range m.out.entries {
		if strings.HasPrefix(entry.key, "block:t1:a1:") && !strings.Contains(entry.text, "after the code") {
			code = append(code, strings.Split(entry.text, "\n"))
		}
	}
	return code
}

func assertCodeRows(t *testing.T, rows []string, width int) {
	t.Helper()
	assertFrame(t, rows, width, len(rows)+1)
	for _, row := range rows {
		if plain := ansi.Strip(row); plain != "" && !strings.HasPrefix(plain, "  ") {
			t.Fatalf("code row %q leaves the 2-cell gutter", plain)
		}
	}
}

func TestReasoningRowPrintsBeforeTheAnswerThatFollowsIt(t *testing.T) {
	t.Parallel()
	m := streamingTurn(t, 80)
	m, _ = drive(t, m, rawNote("item/reasoning/textDelta", `{"threadId":"t1","turnId":"turn-1","itemId":"a1-reasoning","delta":"Planning the answer."}`))
	m, _ = drive(t, m, answerDelta("First paragraph.\n\nSecond"))
	m, _ = drive(t, m, rawNote("item/completed", `{"threadId":"t1","turnId":"turn-1","item":{"type":"reasoning","id":"a1-reasoning","text":"Planning the answer."}}`))
	m, _ = drive(t, m, rawNote("item/completed", `{"threadId":"t1","turnId":"turn-1","item":{"type":"agentMessage","id":"a1","text":"First paragraph.\n\nSecond"}}`))
	m, _ = drive(t, m, docSnapshotNotification(t, "t1", "a1", "First paragraph.\n\nSecond"))
	thinking := entryIndex(m, "item:t1:turn-1:a1-reasoning", "Thinking")
	first := entryIndex(m, "block:t1:a1:", "First paragraph.")
	second := entryIndex(m, "block:t1:a1:", "Second")
	if thinking < 0 || first < 0 || second < 0 || thinking > first || first > second {
		t.Fatalf("entry order thinking %d, first %d, second %d, want the reasoning row before the answer", thinking, first, second)
	}
	if count := entryCount(m, "Thinking"); count != 1 {
		t.Fatalf("reasoning rows = %d, want 1", count)
	}
}

func TestFailedTurnPrintsThePartialAnswerBeforeTheError(t *testing.T) {
	t.Parallel()
	m := streamingTurn(t, 80)
	m, _ = drive(t, m, answerDelta("Starting the slow part. "))
	m, _ = drive(t, m, rawNote("error", `{"threadId":"t1","turnId":"turn-1","willRetry":false,"error":{"message":"unexpected EOF while the provider stream was open"}}`))
	m, _ = drive(t, m, rawNote("item/completed", `{"threadId":"t1","turnId":"turn-1","item":{"type":"agentMessage","id":"a1","text":"Starting the slow part. "}}`))
	m, _ = drive(t, m, turnCompleted("failed"))
	m, _ = drive(t, m, docSnapshotNotification(t, "t1", "a1", "Starting the slow part. "))
	answer := entryIndex(m, "block:t1:a1:", "Starting the slow part.")
	notice := entryIndex(m, "note:", "unexpected EOF")
	if answer < 0 || notice < 0 || answer > notice {
		t.Fatalf("entry order answer %d, error %d, want the partial answer before the error", answer, notice)
	}
	if got := entryCount(m, "Starting the slow part."); got != 1 {
		t.Fatalf("partial answer printed %d times, want once", got)
	}
}

func TestOneRowWindowHoldsRowsUntilTheWindowGrows(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		em := cvt.NewEmulator(20, 1)
		tmuxMode(em)
		run := startEmulatedProgram(em, em, nil)
		defer run.stop()
		run.send(resultMsg{op: "initialize", value: &rpc.InitializeResult{UserAgent: "dalgona/test", PlatformFamily: "unix"}})
		run.send(startupModels())
		for _, msg := range agentMessageTurn(t, "alpha beta gamma delta epsilon zeta eta theta iota kappa lambda omega\n") {
			run.send(msg)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if history, screen := run.history(), run.screen(); rowCount(history, screen, "alpha") != 0 {
			t.Fatalf("a one-row window printed rows:\nhistory:\n%s\nscreen:\n%s", history, screen)
		}
		run.mu.Lock()
		em.Resize(20, 8)
		run.mu.Unlock()
		run.send(tea.WindowSizeMsg{Width: 20, Height: 8})
		run.waitFor(t, "last word printed", func(history, screen string) bool { return rowCount(history, screen, "omega") == 1 })
		between := rowsBetween(t, transcriptRows(run), "alpha", "omega")
		for _, row := range between {
			if row == "" {
				t.Fatalf("rows between the first and last wrapped row = %q, want no blank row", between)
			}
		}
	})
}

func TestInterruptedExecAfterApprovalFillsTheFreedRows(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const height = 24
		em := cvt.NewEmulator(140, height)
		tmuxMode(em)
		run := startEmulatedProgram(em, em, nil)
		defer run.stop()
		run.send(resultMsg{op: "initialize", value: &rpc.InitializeResult{UserAgent: "dalgona/test", PlatformFamily: "unix"}})
		bandAtBottom(t, run, em, height, "startup")
		run.send(startupModels())
		run.send(turnStartedMsg())
		run.send(promptEcho("run the sleeper"))
		run.waitFor(t, "prompt echo printed", func(h, s string) bool { return rowCount(h, s, "run the sleeper") == 1 })
		run.send(approvalRequest("sleep 6"))
		run.waitFor(t, "approval card open", func(_, s string) bool { return strings.Contains(s, "Approval · Run command") })
		time.Sleep(decisionArmWindow)
		synctest.Wait()
		run.send(press('y', 0, "y"))
		run.waitFor(t, "approval card closed", func(_, s string) bool { return !strings.Contains(s, "Approval · Run command") })
		time.Sleep(1500 * time.Millisecond)
		synctest.Wait()
		run.send(press(tea.KeyEscape, 0, ""))
		time.Sleep(150 * time.Millisecond)
		synctest.Wait()
		run.send(press(tea.KeyEscape, 0, ""))
		run.waitFor(t, "interrupt pending", func(_, s string) bool {
			return strings.Contains(s, "Stopping") && !strings.Contains(s, "Stopped")
		})
		time.Sleep(500 * time.Millisecond)
		synctest.Wait()
		run.send(newNotification("item/completed", []byte(`{"threadId":"t1","turnId":"turn-1","completedAtMs":4,"item":{"type":"commandExecution","id":"c-sleep","command":"sleep 6","target":"sleep 6","diagnostic":"interrupted: the turn was interrupted","commandActions":[],"cwd":"/work","status":"failed","aggregatedOutput":"interrupted: the turn was interrupted","exitCode":null}}`)))
		run.send(turnCompleted("interrupted"))
		run.waitFor(t, "interrupted turn stopped", func(_, s string) bool { return strings.Contains(s, "Stopped") })
		run.waitFor(t, "exec row printed", func(h, s string) bool { return rowCount(h, s, "the turn was interrupted") == 1 })
		if history, screen := run.history(), run.screen(); strings.Contains(history+screen, "interrupt requested") {
			t.Fatalf("history plus screen contains %q:\nhistory:\n%s\nscreen:\n%s", "interrupt requested", history, screen)
		}
		bandAtBottom(t, run, em, height, "turn end")
		between := rowsBetween(t, transcriptRows(run), "run the sleeper", "sleep 6")
		if len(between) != 1 || between[0] != "" {
			t.Fatalf("rows between the prompt echo and the exec row = %q, want one blank separator row", between)
		}
		time.Sleep(hintWindow)
		synctest.Wait()
	})
}

func dockWordRow(dockText, word string) string {
	for _, line := range strings.Split(dockText, "\n") {
		if strings.Contains(line, word) {
			return line
		}
	}
	return ""
}

func assertDockWord(t *testing.T, m model, want, other string) {
	t.Helper()
	dockText := ansi.Strip(m.View().Content)
	row := dockWordRow(dockText, want)
	if !strings.Contains(row, want) || strings.Contains(dockText, other) {
		t.Fatalf("live row = %q, dock = %q, want %s, not %s", row, dockText, want, other)
	}
}

func TestDockStaysWhileAnInterruptedTurnAwaitsItsEnd(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 100, Height: 24})
	m, _ = drive(t, m, turnStartedMsg())
	m, _ = drive(t, m, approvalRequest("make all"))
	m.anchorState().needed = false
	m = armModel(m)
	m, _ = drive(t, m, press('y', 0, "y"))
	if !m.anchorState().yielded {
		t.Fatal("the dock did not stay after the card closed")
	}
	m, command := acceptedStop(t, m, caller)
	entries := len(m.out.entries)
	m = runCommand(t, m, command, "the double-Esc stop sent no request")
	if len(m.out.entries) != entries {
		t.Fatalf("the interrupt acknowledgement journaled %d rows, want no growth from Stopping", len(m.out.entries)-entries)
	}
	assertStopping(t, m)
	assertDockWord(t, m, "Stopping", "Stopped")
	if count := entryCount(m, "interrupt requested"); count != 0 {
		t.Fatalf("entries contain %q %d times, want none", "interrupt requested", count)
	}
	if anchor := m.anchorState(); anchor.needed || !anchor.yielded {
		t.Fatalf("after the interrupt reply: needed %t, yielded %t, want the dock to stay until the turn ends", anchor.needed, anchor.yielded)
	}
	m, _ = drive(t, m, turnCompleted("interrupted"))
	assertDockWord(t, m, "Stopped", "Stopping")
	if anchor := m.anchorState(); !anchor.needed || anchor.yielded {
		t.Fatalf("after the turn ended: needed %t, yielded %t, want the dock to move to the bottom", anchor.needed, anchor.yielded)
	}
}
