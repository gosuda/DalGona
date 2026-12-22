package tui

import (
	json "encoding/json/v2"
	"fmt"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func fileApprovalRequest(answer chan requestAnswer) serverRequestMsg {
	return serverRequestMsg{
		method: "item/fileChange/requestApproval",
		params: []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"fc1","startedAtMs":1,"reason":"edit a.go"}`),
		answer: answer,
	}
}

func commandApprovalRequest(answer chan requestAnswer) serverRequestMsg {
	return serverRequestMsg{
		method: "item/commandExecution/requestApproval",
		params: []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"cmd1","startedAtMs":1,"command":"go test ./..."}`),
		answer: answer,
	}
}

func TestFileApprovalShowsPathsAndDiff(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m, _ = drive(t, m, newNotification(
		"item/fileChange/patchUpdated",
		[]byte(`{"threadId":"t1","turnId":"turn-1","itemId":"fc1","changes":[{"path":"a.go","kind":{"type":"update"},"diff":"--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-old\n+new\n","additions":1,"deletions":1}]}`)))
	m, _ = drive(t, m, fileApprovalRequest(make(chan requestAnswer, 1)))
	assertContains(t, m.View().Content, "Apply file changes", "Edited a.go +1 −1", "-old", "+new")
}

func TestApprovalCtrlOOpensReview(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m, _ = drive(t, m, commandApprovalRequest(make(chan requestAnswer, 1)))
	m, _ = drive(t, m, press('o', tea.ModCtrl, ""))
	assertContains(t, m.View().Content, "Review · ")
}

func TestChildFileApprovalShowsDiff(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m, _ = drive(t, m, newNotification("thread/started", []byte(`{"thread":{"id":"t1","name":"demo","preview":"","status":{"type":"active","activeFlags":[]},"turns":[]}}`)))
	m, _ = drive(t, m, newNotification(
		"item/fileChange/patchUpdated",
		[]byte(`{"threadId":"child","turnId":"turn-2","itemId":"fc1","changes":[{"path":"a.go","kind":{"type":"update"},"diff":"--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-old\n+new\n","additions":1,"deletions":1}]}`)))
	m, _ = drive(t, m, serverRequestMsg{
		method: "item/fileChange/requestApproval",
		params: []byte(`{"threadId":"child","turnId":"turn-2","itemId":"fc1","startedAtMs":1,"reason":"edit a.go"}`),
		answer: make(chan requestAnswer, 1),
	})
	assertContains(t, m.View().Content, "From thread child", "Edited a.go +1 −1", "-old", "+new")
}

func TestApprovalNDeclinesAtOnce(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	answer := make(chan requestAnswer, 1)
	m, _ = drive(t, m, commandApprovalRequest(answer))
	m = armModel(m)
	m, _ = drive(t, m, press('n', 0, "n"))
	response := <-answer
	if response.err != nil {
		t.Fatalf("response error: %v", response.err)
	}
	raw, err := json.Marshal(response.value)
	if err != nil {
		t.Fatal(err)
	}
	var members map[string]any
	if err := json.Unmarshal(raw, &members); err != nil {
		t.Fatal(err)
	}
	if len(members) != 1 || members["decision"] != "decline" {
		t.Fatalf("response = %s; want exactly {\"decision\":\"decline\"}", raw)
	}
	if len(m.approvals) != 0 {
		t.Fatalf("card still open after n: %d approvals", len(m.approvals))
	}
}

func TestApprovalNOpensNoTextMode(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, commandApprovalRequest(make(chan requestAnswer, 1)))
	m = armModel(m)
	m, _ = drive(t, m, press('n', 0, "n"))
	if m.list != nil || m.confirm != nil {
		t.Fatal("n opened a panel")
	}
	if strings.Contains(m.View().Content, "answer:") || strings.Contains(m.View().Content, "filter:") {
		t.Fatal("n opened a text mode")
	}
}

func TestApprovalCardSteady(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	long, err := json.Marshal(strings.Repeat("go test ./... -count=1\n", 60))
	if err != nil {
		t.Fatal(err)
	}
	m, _ = drive(t, m, serverRequestMsg{
		method: "item/commandExecution/requestApproval",
		answer: make(chan requestAnswer, 1),
		params: []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"cmd1","startedAtMs":1,"command":` + string(long) + `}`),
	})
	keys := make([]tea.KeyPressMsg, 50)
	for i := range keys {
		keys[i] = tea.KeyPressMsg{Code: tea.KeyDown}
	}
	assertSteadyDock(t, m, keys)
}

func TestApprovalResolvedByAnotherWindowCloses(t *testing.T) {
	t.Parallel()
	for resolution, notice := range map[string]string{
		"answered":    "Approval answered in another window",
		"cancelled":   "Approval dismissed in another window",
		"interrupted": "Approval closed: the turn was interrupted",
		"timedOut":    "Approval closed: the agent continues without an answer",
	} {
		t.Run(resolution, func(t *testing.T) {
			t.Parallel()
			m := newTestModel(nil, Options{})
			m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
			m, _ = drive(t, m, serverRequestMsg{
				method:    "item/commandExecution/requestApproval",
				requestID: "req-1",
				params:    []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"cmd1","startedAtMs":1,"command":"go test ./..."}`),
				answer:    make(chan requestAnswer, 1),
			})
			m, _ = drive(t, m, newNotification(
				"serverRequest/resolved",
				[]byte(`{"threadId":"t1","requestId":"req-1","resolution":"`+resolution+`"}`)))
			if len(m.approvals) != 0 {
				t.Fatalf("approval still open after resolution %q", resolution)
			}
			if got := countCommittedNotice(m, notice); got != 0 {
				t.Fatalf("notice %q committed %d times at 80 columns, want live only: %+v", notice, got, m.out.entries)
			}
			if live := stripANSI(m.liveRow()); !strings.Contains(live, notice) {
				t.Fatalf("live row %q does not contain notice %q", live, notice)
			}
		})
	}
}

func TestApprovalResolvedNoticeCommitsOnceOnResize(t *testing.T) {
	t.Parallel()
	const notice = "Approval answered in another window"
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m, _ = drive(t, m, serverRequestMsg{
		method:    "item/commandExecution/requestApproval",
		requestID: "req-1",
		params:    []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"cmd1","startedAtMs":1,"command":"go test ./..."}`),
		answer:    make(chan requestAnswer, 1),
	})
	m, _ = drive(t, m, newNotification(
		"serverRequest/resolved",
		[]byte(`{"threadId":"t1","requestId":"req-1","resolution":"answered"}`)))
	if len(m.approvals) != 0 {
		t.Fatalf("approval still open after resolution %q", "answered")
	}
	if got := countCommittedNotice(m, notice); got != 0 {
		t.Fatalf("notice %q committed %d times at 80 columns, want live only: %+v", notice, got, m.out.entries)
	}
	if live := stripANSI(m.liveRow()); !strings.Contains(live, notice) {
		t.Fatalf("live row %q does not contain notice %q", live, notice)
	}
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 30, Height: 24})
	if got := countCommittedNotice(m, notice); got != 1 {
		t.Fatalf("notice %q committed %d times after resize to 30 columns, want once: %+v", notice, got, m.out.entries)
	}
	m, _ = drive(t, m, noopMsg{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 30, Height: 24})
	if got := countCommittedNotice(m, notice); got != 1 {
		t.Fatalf("notice %q committed %d times after noopMsg and resizes, want once: %+v", notice, got, m.out.entries)
	}
}

func countCommittedNotice(m model, notice string) int {
	want := strings.Join(strings.Fields(notice), " ")
	var count int
	for _, entry := range m.out.entries {
		if strings.Join(strings.Fields(plainRows(entry.text)), " ") == want {
			count++
		}
	}
	return count
}

func TestErrorNoticeHiddenByHintPrintsOnceWhenShown(t *testing.T) {
	t.Parallel()
	m := newTestModel(new(fakeCaller), Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 120, Height: 24})
	const notice = "Signed in to provider-example. Run /model to choose a model"
	m.errorf("%s", notice)
	m.setHint("press Esc again to interrupt", "")
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: 24})
	if len(m.out.entries) != 0 {
		t.Fatalf("notice hidden by hint committed on resize to 40 columns: %+v", m.out.entries)
	}
	m, _ = drive(t, m, hintExpiredMsg{id: m.hint.id})
	if got := countCommittedNotice(m, notice); got != 1 {
		t.Fatalf("notice %q committed %d times when hint expired, want once: %+v", notice, got, m.out.entries)
	}
	m, _ = drive(t, m, noopMsg{})
	if got := countCommittedNotice(m, notice); got != 1 {
		t.Fatalf("notice %q committed %d times after noopMsg, want once: %+v", notice, got, m.out.entries)
	}
}

func TestSettingsErrorHiddenByHintPrintsOnceWhenShown(t *testing.T) {
	t.Parallel()
	caller := new(failingSaveCaller)
	m := openSettingsPanel(t, newTestModel(caller, Options{}), "ask")
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 120, Height: 24})
	m.setHint("press Esc again to interrupt", "")
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: 24})
	m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeyRight})
	m, command := drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runPickCommand(t, m, command)
	if len(m.out.entries) != 0 {
		t.Fatalf("settings save error hidden by hint committed while hint was showing: %+v", m.out.entries)
	}
	const notice = "Could not save settings: disk full; press Enter to try again"
	m, _ = drive(t, m, hintExpiredMsg{id: m.hint.id})
	if got := countCommittedNotice(m, notice); got != 1 {
		t.Fatalf("notice %q committed %d times when hint expired, want once: %+v", notice, got, m.out.entries)
	}
	m, _ = drive(t, m, noopMsg{})
	if got := countCommittedNotice(m, notice); got != 1 {
		t.Fatalf("notice %q committed %d times after noopMsg, want once: %+v", notice, got, m.out.entries)
	}
}

func tenLineApproval() serverRequestMsg {
	var command []string
	for i := range 10 {
		command = append(command, fmt.Sprintf("row%d", i))
	}
	encoded, err := json.Marshal(strings.Join(command, "\n"))
	if err != nil {
		panic(err)
	}
	return serverRequestMsg{
		method: "item/commandExecution/requestApproval",
		answer: make(chan requestAnswer, 1),
		params: []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"cmd1","startedAtMs":1,"command":` + string(encoded) + `}`),
	}
}

func approvalBodyRows(m model) []string {
	var rows []string
	for line := range strings.SplitSeq(stripANSI(m.View().Content), "\n") {
		if body, ok := strings.CutPrefix(line, "│   "); ok {
			rows = append(rows, strings.TrimRight(body, " "))
		}
	}
	return rows
}

func pressTimes(t *testing.T, m model, code rune, times int) model {
	t.Helper()
	for range times {
		m, _ = drive(t, m, tea.KeyPressMsg{Code: code})
	}
	return m
}

func TestApprovalScrollClampsAtEnd(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ height, bodyRows int }{{24, 6}, {12, 5}} {
		t.Run(fmt.Sprintf("height%d", tc.height), func(t *testing.T) {
			t.Parallel()
			m := newTestModel(nil, Options{})
			m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: tc.height})
			m, _ = drive(t, m, tenLineApproval())
			m = pressTimes(t, m, tea.KeyDown, 50)
			end := approvalBodyRows(m)
			if len(end) != tc.bodyRows || end[len(end)-1] != "Timeout never grants approval." {
				t.Fatalf("scroll did not reach final evidence: %q", end)
			}
			m = pressTimes(t, m, tea.KeyUp, 1)
			up := approvalBodyRows(m)
			if len(up) != tc.bodyRows || up[1] != end[0] || !strings.HasPrefix(up[len(up)-1], "↓ 2 more lines") {
				t.Fatalf("one row up lost its anchor or hidden count: %q, end %q", up, end)
			}
			m = pressTimes(t, m, tea.KeyDown, 1)
			if rows := approvalBodyRows(m); !slices.Equal(rows, end) {
				t.Fatalf("down after up shows %q, want %q", rows, end)
			}
		})
	}
}

func TestApprovalScrollStopsAtStart(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m, _ = drive(t, m, tenLineApproval())
	m = pressTimes(t, m, tea.KeyUp, 50)
	if rows := approvalBodyRows(m); rows[0] != "$ row0" {
		t.Fatalf("after 50 ups the body starts at %q, want $ row0", rows[0])
	}
	m = pressTimes(t, m, tea.KeyDown, 1)
	if rows := approvalBodyRows(m); rows[0] != "row1" {
		t.Fatalf("after one down the body starts at %q, want row1", rows[0])
	}
}

func TestApprovalScrollClampsAfterResize(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 12})
	m, _ = drive(t, m, tenLineApproval())
	m = pressTimes(t, m, tea.KeyDown, 50)
	before := approvalBodyRows(m)
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	grown := approvalBodyRows(m)
	if len(grown) != len(before)+1 || !slices.Equal(grown[1:], before) {
		t.Fatalf("larger window lost the evidence tail: %q to %q", before, grown)
	}
	m = pressTimes(t, m, tea.KeyUp, 1)
	if rows := approvalBodyRows(m); rows[1] != grown[0] {
		t.Fatalf("up after resize skipped the previous row: %q to %q", grown, rows)
	}
}

func requireUnusableRequestRefused(t *testing.T, method, params, wantCause string) {
	t.Helper()
	answer := make(chan requestAnswer, 1)
	m := newTestModel(nil, Options{})
	m.thread.id = "t1"
	m.thread.state = stateRunning
	m, _ = drive(t, m, serverRequestMsg{method: method, requestID: "r1", params: []byte(params), answer: answer})
	var got requestAnswer
	select {
	case got = <-answer:
	default:
	}
	if got.err == nil {
		t.Fatalf("answer = %#v, want an error answer", got)
	}
	if len(m.approvals) != 0 || m.thread.state != stateRunning {
		t.Fatalf("approvals = %d and state = %q, want no card and the running state", len(m.approvals), m.thread.state)
	}
	requireRequestFailedNotice(t, m, wantCause)
}

func requireRequestFailedNotice(t *testing.T, m model, wantCause string) {
	t.Helper()
	const head, tail = "Approval request failed: ", ". Reconnect and retry the turn."
	cause, found := strings.CutPrefix(m.notice, head)
	cause, ended := strings.CutSuffix(cause, tail)
	if !found || !ended || cause == "" || !m.noticeError || (wantCause != "" && cause != wantCause) {
		t.Fatalf("notice = %q (error %t), want %q, the cause %q, then %q", m.notice, m.noticeError, head, wantCause, tail)
	}
}

func TestUnusableServerRequestGetsErrorAnswerAndNotice(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, method, params, cause string
	}{
		{"parameters do not decode", "item/commandExecution/requestApproval", `{"threadId":7}`, ""},
		{"unsupported method", "item/unknown/request", `{}`, "unsupported server request item/unknown/request"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			requireUnusableRequestRefused(t, tt.method, tt.params, tt.cause)
		})
	}
}
