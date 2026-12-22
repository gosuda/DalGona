package tui

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func planUpdate(t *testing.T, m model, plan string) model {
	t.Helper()
	return planUpdateTurn(t, m, "turn-1", plan)
}

func planUpdateTurn(t *testing.T, m model, turnID, plan string) model {
	t.Helper()
	params := []byte(`{"threadId":"t1","turnId":"` + turnID + `","plan":` + plan + `}`)
	return rawUpdate(t, m, newNotification("turn/plan/updated", params))
}

func activateTurn(t *testing.T, m model, turnID string) model {
	t.Helper()
	params := []byte(`{"threadId":"t1","turn":{"id":"` + turnID + `","items":[],"status":"inProgress"}}`)
	return rawUpdate(t, m, newNotification("turn/started", params))
}

func planKeys(m model) []string {
	var keys []string
	for _, key := range entryKeys(m) {
		if strings.HasPrefix(key, "plan:") {
			keys = append(keys, key)
		}
	}
	return keys
}

func planLabels(m model) []string {
	var labels []string
	for _, entry := range m.out.entries {
		for _, line := range textLines(stripANSI(entry.text)) {
			if label := strings.TrimSpace(line); strings.HasPrefix(label, "Plan at update ") {
				labels = append(labels, label)
			}
		}
	}
	return labels
}

func planEntryText(m model, label string) string {
	for _, entry := range m.out.entries {
		text := stripANSI(entry.text)
		if strings.Contains(text, label) {
			return text
		}
	}
	return ""
}

func requirePlanLabels(t *testing.T, m model, want []string) {
	t.Helper()
	if got := planLabels(m); !slices.Equal(got, want) {
		t.Fatalf("plan labels = %v, want %v", got, want)
	}
}

func subagentItem(id, status, result string) string {
	return `{"type":"dynamicToolCall","id":"` + id + `","tool":"task","arguments":{"prompt":"count the files"},"status":"` + status + `","contentItems":[{"type":"inputText","text":` + strconv.Quote(result) + `}]}`
}

func childSpawned(t *testing.T, m model, child string) model {
	t.Helper()
	params := []byte(`{"threadId":"t1","childId":"` + child + `","cwd":"/work"}`)
	return rawUpdate(t, m, newNotification("dalgona/thread/childSpawned", params))
}

func dockText(m model) string {
	return stripANSI(strings.Join(m.dockLines(), "\n"))
}

func wrappedText(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

func TestPlanRowPerChange(t *testing.T) {
	t.Parallel()
	m := notifyTurn(t, rowModel(t, 40), "turn/started", "inProgress")
	inProgress := `[{"step":"read the test","status":"inProgress"}]`
	m = planUpdate(t, m, inProgress)
	m = planUpdate(t, m, inProgress)
	requirePlanLabels(t, m, []string{"Plan at update 1"})
	m = planUpdate(t, m, `[{"step":"read the test","status":"completed"}]`)
	requirePlanLabels(t, m, []string{"Plan at update 1", "Plan at update 2"})
	entry := planEntryText(m, "Plan at update 2")
	assertContains(t, entry, "+ Done     read the test")
	if !strings.HasSuffix(entry, "\n") || strings.HasSuffix(entry, "\n\n") {
		t.Fatalf("plan entry = %q, want exactly one trailing newline", entry)
	}
	assertFrame(t, m.dockLines(), 40, 24)
}

func TestPlanRowShowsFiveStepsThenMore(t *testing.T) {
	t.Parallel()
	m := holdPrints(notifyTurn(t, rowModel(t, 80), "turn/started", "inProgress"))
	m = planUpdate(t, m, `[{"step":"one","status":"completed"},{"step":"two","status":"completed"},{"step":"three","status":"inProgress"},{"step":"four","status":"pending"},{"step":"five","status":"pending"},{"step":"six","status":"pending"},{"step":"seven","status":"pending"}]`)
	rows := pendingRows(m)
	start := slices.Index(rows, "  Plan at update 1")
	if start < 0 {
		t.Fatalf("printed plan has no %q header: %q", "  Plan at update 1", rows)
	}
	visible := rows[start+1:]
	wantVisible := []string{"+ Done     one", "+ Done     two", "▪ Working  three", "  Pending  four", "  Pending  five"}
	for i, want := range wantVisible {
		if i >= len(visible) || visible[i] != want {
			t.Fatalf("printed plan steps = %q, want %q", visible, wantVisible)
		}
	}
	if len(visible) != len(wantVisible)+2 || !slices.Equal(visible[len(wantVisible):], []string{"           +2 more", ""}) {
		t.Fatalf("printed plan = %q, want %q plus suffix %q", visible, wantVisible, []string{"           +2 more", ""})
	}
	entry := planEntryText(m, "Plan at update 1")
	assertContains(t, entry, "  Pending  six", "  Pending  seven")
	if strings.Contains(entry, "more") {
		t.Fatalf("the plan review entry is capped: %q", entry)
	}
}

func TestPlanFieldClearsOnTurnCompleted(t *testing.T) {
	t.Parallel()
	m := notifyTurn(t, rowModel(t, 100), "turn/started", "inProgress")
	m = planUpdate(t, m, `[{"step":"read the test","status":"completed"},{"step":"fix it","status":"pending"}]`)
	assertContains(t, stripANSI(m.liveRow()), "1/2 plan")
	m = notifyTurn(t, m, "turn/completed", "completed")
	if strings.Contains(stripANSI(m.liveRow()), "plan") {
		t.Fatalf("live row keeps the plan field: %q", m.liveRow())
	}
}

func TestSubagentRowAtEnd(t *testing.T) {
	t.Parallel()
	m := notifyTurn(t, rowModel(t, 100), "turn/started", "inProgress")
	before := len(m.out.entries)
	m = notifyItem(t, m, "item/started", subagentItem("task-1", "inProgress", ""))
	assertContains(t, dockText(m), "1 run")
	if len(m.out.entries) != before {
		t.Fatalf("a running subagent committed %d rows", len(m.out.entries)-before)
	}
	m = childSpawned(t, m, "child-1")
	m = notifyItem(t, m, "item/completed", subagentItem("task-1", "completed", `{"data":"5 files"}`))
	text := wrappedText(entryText(t, m, fixtureItemKey("task-1")))
	assertContains(t, text, "Subagent", "child child-1 · /resume child-1", "5 files")
	assertFrame(t, m.dockLines(), 100, 24)
}

func TestResumedSubagentRowListsNoChild(t *testing.T) {
	t.Parallel()
	m := rowModel(t, 80)
	task := rpc.Item{ID: "task-1", Type: "dynamicToolCall", Tool: "task", Status: "completed", Arguments: []byte(`{"prompt":"count the files"}`), Output: `{"data":"5 files"}`}
	thread := rpc.Thread{ID: "t1", Turns: []rpc.Turn{{ID: "turn-1", Status: "completed", Items: []rpc.Item{{ID: "u1", Type: "userMessage", Text: "count"}, task}}}}
	m, _ = drive(t, m, resultMsg{op: "resumed", value: &resumedThread{Thread: thread}})
	text := wrappedText(entryText(t, m, fixtureItemKey("task-1")))
	assertContains(t, text, "Subagent", "5 files")
	if strings.Contains(text, "child ") {
		t.Fatalf("resumed subagent row lists a child: %q", text)
	}
}

func TestSubagentErrorRowShowsError(t *testing.T) {
	t.Parallel()
	m := notifyTurn(t, rowModel(t, 80), "turn/started", "inProgress")
	m = notifyItem(t, m, "item/started", subagentItem("task-2", "inProgress", ""))
	m = notifyItem(t, m, "item/completed", subagentItem("task-2", "completed", `{"error":"no model"}`))
	assertContains(t, entryText(t, m, fixtureItemKey("task-2")), "error: no model")
}

func TestSubagentDiagnosticDependsOnResultFieldAndStatus(t *testing.T) {
	t.Parallel()
	for _, level := range []string{verbosityLow, verbosityMedium, verbosityHigh} {
		m := verbosityModel(t, level)
		m = notifyItem(t, m, "item/completed", subagentItem("log", "completed", `{"data":"error: example from a log\nlog tail"}`))
		m = notifyItem(t, m, "item/completed", subagentItem("error", "completed", `{"error":"bad input\nerror tail"}`))
		m = notifyItem(t, m, "item/completed", subagentItem("failed", "failed", `{"data":"failed diagnostic\nfailure tail"}`))
		printed := stripANSI(strings.Join(pendingText(m.out.pending), "\n"))
		assertContains(t, printed, "error: bad input", "Failed", "failed diagnostic")
		if strings.Contains(printed, "example from a log") || strings.Contains(printed, "tail") {
			t.Fatalf("%s: task data expanded as a diagnostic: %q", level, printed)
		}
		assertContains(t, entryText(t, m, fixtureItemKey("log")), "error: example from a log", "log tail")
		assertContains(t, entryText(t, m, fixtureItemKey("error")), "error: bad input", "error tail")
		assertContains(t, entryText(t, m, fixtureItemKey("failed")), "failed diagnostic", "failure tail")
	}
}

func TestChildAttachesToRunningTaskCall(t *testing.T) {
	t.Parallel()
	m := notifyTurn(t, rowModel(t, 80), "turn/started", "inProgress")
	m = notifyItem(t, m, "item/started", subagentItem("task-1", "inProgress", ""))
	m = notifyItem(t, m, "item/started", subagentItem("task-2", "inProgress", ""))
	m = notifyItem(t, m, "item/completed", subagentItem("task-1", "completed", `{"data":"first"}`))
	m = childSpawned(t, m, "child-2")
	m = notifyItem(t, m, "item/completed", subagentItem("task-2", "completed", `{"data":"second"}`))
	assertContains(t, wrappedText(entryText(t, m, fixtureItemKey("task-2"))), "child child-2 · /resume child-2")
	if text := wrappedText(entryText(t, m, fixtureItemKey("task-1"))); strings.Contains(text, "child-2") {
		t.Fatalf("finished task-1 row lists child-2: %q", text)
	}
}

func TestChildSkipsFinishedTaskItem(t *testing.T) {
	t.Parallel()
	m := notifyTurn(t, rowModel(t, 80), "turn/started", "inProgress")
	m = notifyItem(t, m, "item/started", subagentItem("task-1", "inProgress", ""))
	m = notifyItem(t, m, "item/started", subagentItem("task-2", "completed", ""))
	m = childSpawned(t, m, "child-1")
	for _, item := range m.live.items {
		if item.ID == "task-2" && len(item.children) != 0 {
			t.Fatalf("finished task-2 received children %v", item.children)
		}
	}
	if children := m.live.items[0].children; !slices.Equal(children, []string{"child-1"}) {
		t.Fatalf("running task-1 children = %v, want [child-1]", children)
	}
}

func TestPlanIgnoresInactiveAndEndedTurns(t *testing.T) {
	t.Parallel()
	m := notifyTurn(t, rowModel(t, 80), "turn/started", "inProgress")
	assertNoCommittedStep := func(step string) {
		t.Helper()
		for _, entry := range m.out.entries {
			if strings.Contains(stripANSI(entry.text), step) {
				t.Fatalf("committed entries contain %q: %q", step, stripANSI(entry.text))
			}
		}
	}

	m = planUpdate(t, m, `[{"step":"first turn plan","status":"inProgress"}]`)
	requirePlanLabels(t, m, []string{"Plan at update 1"})

	m = planUpdateTurn(t, m, "turn-2", `[{"step":"second turn early","status":"inProgress"}]`)
	requirePlanLabels(t, m, []string{"Plan at update 1"})
	assertNoCommittedStep("second turn early")

	secondTurnPlan := `[{"step":"second turn plan","status":"inProgress"}]`
	m = activateTurn(t, m, "turn-2")
	m = planUpdateTurn(t, m, "turn-2", secondTurnPlan)
	requirePlanLabels(t, m, []string{"Plan at update 1", "Plan at update 1"})

	m = planUpdateTurn(t, m, "turn-2", secondTurnPlan)
	requirePlanLabels(t, m, []string{"Plan at update 1", "Plan at update 1"})

	m = planUpdateTurn(t, m, "turn-2", `[{"step":"second turn plan","status":"completed"}]`)
	requirePlanLabels(t, m, []string{"Plan at update 1", "Plan at update 1", "Plan at update 2"})

	m = planUpdateTurn(t, m, "turn-1", `[{"step":"stale first turn","status":"inProgress"}]`)
	requirePlanLabels(t, m, []string{"Plan at update 1", "Plan at update 1", "Plan at update 2"})
	assertNoCommittedStep("stale first turn")

	m = completeTurn(t, m, "turn-2")
	m = planUpdateTurn(t, m, "turn-2", `[{"step":"stale second turn","status":"inProgress"}]`)
	requirePlanLabels(t, m, []string{"Plan at update 1", "Plan at update 1", "Plan at update 2"})
	assertNoCommittedStep("stale second turn")
}
