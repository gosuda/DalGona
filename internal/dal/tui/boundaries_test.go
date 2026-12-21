package tui

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type boundaryCaller struct{ err error }

func (c boundaryCaller) Call(_ context.Context, method string, params, result any) error {
	if method != "thread/resume" {
		return nil
	}
	if c.err != nil {
		return c.err
	}
	req, _ := params.(rpc.ThreadResumeParams)
	out := result.(*rpc.ThreadResumeResponse)
	out.Thread = rpc.Thread{ID: req.ThreadID, Name: "Branch"}
	out.Model = "local/qwen-test"
	return nil
}

func threadBoundaryEntries(m model, threadID string) []entry {
	prefix := "thread:" + threadID + ":"
	var out []entry
	for _, e := range m.out.entries {
		if strings.HasPrefix(e.key, prefix) {
			out = append(out, e)
		}
	}
	return out
}

func threadBoundaryTexts(m model, threadID string) []string {
	entries := threadBoundaryEntries(m, threadID)
	texts := make([]string, 0, len(entries))
	for _, e := range entries {
		texts = append(texts, stripANSI(e.text))
	}
	return texts
}

func requireThreadBoundary(t *testing.T, m model, threadID, want string) {
	t.Helper()
	texts := threadBoundaryTexts(m, threadID)
	if len(texts) != 1 || texts[0] != want {
		t.Fatalf("thread %s boundaries = %q, want exactly one %q", threadID, texts, want)
	}
}

func requireNoThreadBoundary(t *testing.T, m model, threadID string) {
	t.Helper()
	if texts := threadBoundaryTexts(m, threadID); len(texts) != 0 {
		t.Fatalf("thread %s boundaries = %q, want none", threadID, texts)
	}
}

func entriesWithText(m model, substr string) []entry {
	var out []entry
	for _, e := range m.out.entries {
		if strings.Contains(stripANSI(e.text), substr) {
			out = append(out, e)
		}
	}
	return out
}

func TestNewThreadPrintsBoundaryOnceAndKeepsQueue(t *testing.T) {
	t.Parallel()
	m := playTerminal(newModel(nil, Options{}, nil))
	m.screen.width = 80
	m.queue = queued("next task", "later task")
	m, _ = drive(t, m, resultMsg{op: "new", value: &rpc.ThreadStartResponse{Thread: rpc.Thread{ID: "t9", Name: "Fresh"}}})
	requireThreadBoundary(t, m, "t9", "── New thread · Fresh ──")
	rows := entriesWithText(m, "2 follow-ups moved")
	if len(rows) != 1 {
		t.Fatalf("warning rows = %+v, want exactly one %q row", rows, "2 follow-ups moved")
	}
	if strings.HasPrefix(rows[0].key, "thread:t9:") {
		t.Fatalf("warning row key %q has thread boundary prefix, want a separate row from the separator", rows[0].key)
	}
	if m.thread.id != "t9" || len(m.queue) != 2 || m.queue[0].text != "next task" || m.queue[1].text != "later task" {
		t.Fatalf("new lost thread or queue: thread %q queue %q", m.thread.id, queuedTexts(m.queue))
	}
	if !strings.Contains(m.notice, "2 follow-ups moved") {
		t.Fatalf("queue warning after /new = %q, want the follow-up move notice", m.notice)
	}
}

func TestNewThreadStaleOrFailedPrintsNoBoundary(t *testing.T) {
	t.Parallel()
	m := playTerminal(newModel(nil, Options{}, nil))
	m.screen.width = 80
	m.thread.id = "t1"
	m.thread.title = "Plan"
	seq := m.resetPendingResume("t1")
	before := len(m.out.entries)
	m, _ = drive(t, m, resultMsg{op: "new", seq: seq + 9, value: &rpc.ThreadStartResponse{Thread: rpc.Thread{ID: "t9", Name: "Fresh"}}})
	if len(m.out.entries) != before || m.thread.id != "t1" {
		t.Fatalf("stale /new committed a boundary or switched thread: entries %d thread %q", len(m.out.entries), m.thread.id)
	}
	m, _ = drive(t, m, resultMsg{op: "new", err: errors.New("start unavailable")})
	if m.thread.id != "t1" {
		t.Fatalf("failed /new switched thread to %q, want t1", m.thread.id)
	}
	requireNoThreadBoundary(t, m, "t9")
	if rows := entriesWithText(m, "New thread · Fresh"); len(rows) != 0 {
		t.Fatalf("failed /new committed separator rows = %+v, want none", rows)
	}
	if !strings.Contains(m.notice, "start unavailable") || !m.noticeError {
		t.Fatalf("failed /new notice = %q (noticeError=%v), want a visible %q error", m.notice, m.noticeError, "start unavailable")
	}
}

func TestResumedBoundaryTitles(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		thread rpc.Thread
		want   string
	}{
		{"named", rpc.Thread{ID: "t1", Name: "Plan"}, "── Resumed · Plan ──"},
		{"preview collapsed", rpc.Thread{ID: "t1", Preview: "  hello   brave\n new world "}, "── Resumed · hello brave new world ──"},
		{"untitled", rpc.Thread{ID: "t1"}, "── Resumed · Untitled thread ──"},
	}
	for _, c := range cases {
		m := playTerminal(newModel(nil, Options{}, nil))
		m.screen.width = 80
		m, _ = drive(t, m, resultMsg{op: "resumed", value: &resumedThread{Thread: c.thread}})
		texts := threadBoundaryTexts(m, "t1")
		if len(texts) != 1 || texts[0] != c.want {
			t.Errorf("%s: boundaries = %q, want exactly one %q", c.name, texts, c.want)
		}
		if m.thread.id != "t1" {
			t.Errorf("%s: thread id = %q, want t1", c.name, m.thread.id)
		}
	}
}

func forkModel(t *testing.T, caller boundaryCaller) model {
	t.Helper()
	m := playTerminal(newModel(caller, Options{}, nil))
	m.screen.width = 80
	m, _ = drive(t, m, resultMsg{op: "resumed", value: &resumedThread{Thread: rpc.Thread{ID: "t1", Name: "Plan"}}})
	return m
}

func TestForkBoundaryPrintsForkedOnce(t *testing.T) {
	t.Parallel()
	m := forkModel(t, boundaryCaller{})
	m, cmd := drive(t, m, resultMsg{op: "fork", value: &rpc.ThreadForkResponse{Thread: rpc.Thread{ID: "t2", Name: "Branch"}}})
	if cmd == nil {
		t.Fatal("fork sent no follow-up resume")
	}
	reply := cmd()
	m, _ = drive(t, m, reply)
	requireThreadBoundary(t, m, "t2", "── Forked · Branch ──")
	assertNoEntry(t, m, "Resumed · Branch")
	m, _ = drive(t, m, reply)
	requireThreadBoundary(t, m, "t2", "── Forked · Branch ──")
	assertNoEntry(t, m, "Resumed · Branch")
	if m.thread.id != "t2" {
		t.Fatalf("thread id after redelivered fork reply = %q, want t2", m.thread.id)
	}
}

func TestForkSupersededResumePrintsNoBoundary(t *testing.T) {
	t.Parallel()
	m := forkModel(t, boundaryCaller{})
	m, cmd := drive(t, m, resultMsg{op: "fork", value: &rpc.ThreadForkResponse{Thread: rpc.Thread{ID: "t2", Name: "Branch"}}})
	if cmd == nil {
		t.Fatal("fork sent no follow-up resume")
	}
	reply := cmd()
	newer := m.resumeThread("t3")
	m, _ = drive(t, m, reply)
	if m.thread.id != "t1" {
		t.Fatalf("stale fork resume switched thread to %q", m.thread.id)
	}
	assertNoEntry(t, m, "Forked")
	if m.pending == nil || m.pending.target != "t3" {
		t.Fatalf("stale fork resume cleared the newer pending target: %+v", m.pending)
	}
	m, _ = drive(t, m, newer())
	requireNoThreadBoundary(t, m, "t2")
	requireThreadBoundary(t, m, "t3", "── Resumed · Branch ──")
}

func TestForkFailedResumePrintsNoBoundary(t *testing.T) {
	t.Parallel()
	m := forkModel(t, boundaryCaller{err: errors.New("resume unavailable")})
	m, cmd := drive(t, m, resultMsg{op: "fork", value: &rpc.ThreadForkResponse{Thread: rpc.Thread{ID: "t2", Name: "Branch"}}})
	if cmd == nil {
		t.Fatal("fork sent no follow-up resume")
	}
	m, _ = drive(t, m, cmd())
	if m.thread.id != "t1" {
		t.Fatalf("failed fork resume switched thread to %q, want t1", m.thread.id)
	}
	requireNoThreadBoundary(t, m, "t2")
	if rows := entriesWithText(m, "Forked · Branch"); len(rows) != 0 {
		t.Fatalf("failed fork resume committed Forked separator rows = %+v, want none", rows)
	}
	if !strings.Contains(m.notice, "resume unavailable") || !m.noticeError {
		t.Fatalf("failed fork resume notice = %q (noticeError=%v), want a visible %q error", m.notice, m.noticeError, "resume unavailable")
	}
	assertNoEntry(t, m, "Forked")
}

func TestResumedBoundaryPrecedesHeldReplay(t *testing.T) {
	t.Parallel()
	m := playTerminal(newModel(nil, Options{}, nil))
	m.screen.width = 80
	m.thread.id = "t1"
	m.pending = &pendingResume{target: "t2", seq: 3, held: []notificationMsg{
		newNotification("thread/name/updated", []byte(`{"threadId":"t2","threadName":"Renamed"}`)),
	}}
	m, _ = drive(t, m, resultMsg{op: "resumed", value: &resumedThread{Thread: rpc.Thread{ID: "t2", Name: "Plan"}, resumeSeq: 3}})
	requireThreadBoundary(t, m, "t2", "── Resumed · Plan ──")
	if m.thread.title != "Renamed" {
		t.Fatalf("held rename after resume = %q, want Renamed", m.thread.title)
	}
}

func clearModel() model {
	m := playTerminal(newModel(boundaryCaller{}, Options{}, nil))
	m.screen.width = 80
	m.thread.id = "t1"
	m.thread.title = "Plan"
	m.thread.turnRevision = 7
	m.thread.usage = rpc.ThreadTokenUsage{ModelContextWindow: 100, EstimatedContextTokens: new(91), CostUsdMicros: new(int64(250000))}
	m.queue = queued("next task")
	m.input.history.add("earlier prompt", "turn-1")
	m.commit("earlier", []string{"earlier answer"})
	return m
}

func requireClearKeepsThreadAndQueue(t *testing.T, m model, threadID, queuedText string) {
	t.Helper()
	if m.thread.id != threadID || len(m.queue) != 1 || m.queue[0].text != queuedText {
		t.Fatalf("clear lost thread or queue: thread %q queue %q, want thread %q queued %q", m.thread.id, queuedTexts(m.queue), threadID, queuedText)
	}
}

func requireClearContextTokens(t *testing.T, m model, want int) {
	t.Helper()
	if m.thread.usage.EstimatedContextTokens == nil || *m.thread.usage.EstimatedContextTokens != want {
		t.Fatalf("clear context tokens = %v, want %d", m.thread.usage.EstimatedContextTokens, want)
	}
}

func requireClearCostUsdMicros(t *testing.T, m model, want int64) {
	t.Helper()
	if m.thread.usage.CostUsdMicros == nil || *m.thread.usage.CostUsdMicros != want {
		t.Fatalf("clear cost micros = %v, want %d", m.thread.usage.CostUsdMicros, want)
	}
}

func requireClearNotice(t *testing.T, m model, want string, wantError bool) {
	t.Helper()
	if m.noticeError != wantError || !strings.Contains(m.notice, want) {
		t.Fatalf("clear notice = %q (noticeError=%v), want %q (noticeError=%v)", m.notice, m.noticeError, want, wantError)
	}
}

func TestClearBoundaryKeepsThreadQueueHistoryAndCost(t *testing.T) {
	t.Parallel()
	m := clearModel()
	reply := resultMsg{op: confirmClear, text: "t1", value: uint64(7)}
	m, _ = drive(t, m, reply)
	want := "── Context cleared · earlier messages stay visible but leave model context ──"
	requireThreadBoundary(t, m, "t1", want)
	requireClearKeepsThreadAndQueue(t, m, "t1", "next task")
	requireClearContextTokens(t, m, 0)
	requireClearCostUsdMicros(t, m, 250000)
	assertContains(t, bandRowOf(m), "$0.25", "0%")
	if rows := entriesWithText(m, "earlier answer"); len(rows) != 1 {
		t.Fatalf("clear rewrote earlier history rows: %+v", rows)
	}
	m, _ = drive(t, m, reply)
	requireThreadBoundary(t, m, "t1", want)
	cmd := m.confirmed(confirmation{kind: confirmClear, id: "t1"})
	if cmd == nil {
		t.Fatal("second clear sent no command")
	}
	m, _ = drive(t, m, cmd())
	texts := threadBoundaryTexts(m, "t1")
	if len(texts) != 2 || texts[0] != want || texts[1] != want {
		t.Fatalf("boundaries after second clear = %q, want exactly two %q entries", texts, want)
	}
	requireClearKeepsThreadAndQueue(t, m, "t1", "next task")
	requireClearContextTokens(t, m, 0)
	requireClearCostUsdMicros(t, m, 250000)
	if rows := entriesWithText(m, "earlier answer"); len(rows) != 1 {
		t.Fatalf("second clear rewrote earlier history rows: %+v", rows)
	}
	m, _ = drive(t, m, press(tea.KeyUp, 0, ""))
	if got := m.input.composer.Value(); got != "earlier prompt" {
		t.Fatalf("history recall after clear = %q, want the earlier prompt", got)
	}
}

func TestStaleOrFailedClearPrintsNoBoundary(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		msg        resultMsg
		wantNotice string
		wantError  bool
	}{
		{"stale revision", resultMsg{op: confirmClear, text: "t1", value: uint64(8)}, "", false},
		{"other thread", resultMsg{op: confirmClear, text: "t2", value: uint64(7)}, "", false},
		{"failed reply", resultMsg{op: confirmClear, text: "t1", value: uint64(7), err: errors.New("clear unavailable")}, "clear unavailable", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			m := clearModel()
			m, _ = drive(t, m, c.msg)
			requireNoThreadBoundary(t, m, "t1")
			assertNoEntry(t, m, "Context cleared")
			requireClearContextTokens(t, m, 91)
			requireClearNotice(t, m, c.wantNotice, c.wantError)
		})
	}
}

func TestBoundaryFitsWidthAndHonoursASCIIProfile(t *testing.T) {
	t.Parallel()
	m := playTerminal(newModel(nil, Options{}, nil))
	m.screen.width = 24
	m, _ = drive(t, m, resultMsg{op: "resumed", value: &resumedThread{Thread: rpc.Thread{ID: "t1", Name: "A very long planning thread title"}}})
	texts := threadBoundaryTexts(m, "t1")
	if len(texts) != 1 {
		t.Fatalf("narrow boundaries = %q, want exactly one", texts)
	}
	row := texts[0]
	if cells := m.screen.cells(row); cells > 24 {
		t.Fatalf("narrow boundary = %q at %d cells, want at most 24", row, cells)
	}
	if !strings.HasPrefix(row, "── Resumed · ") {
		t.Fatalf("narrow boundary = %q, want the verb and separator kept at the head", row)
	}

	ascii := playTerminal(newModel(nil, Options{}, nil))
	ascii.screen.width = 80
	ascii.screen.asciiOnly = true
	ascii, _ = drive(t, ascii, resultMsg{op: "resumed", value: &resumedThread{Thread: rpc.Thread{ID: "t1", Name: "Plan"}}})
	requireThreadBoundary(t, ascii, "t1", "-- Resumed : Plan --")
	got := threadBoundaryTexts(ascii, "t1")[0]
	if strings.ContainsAny(got, "·─") {
		t.Fatalf("ascii boundary carries unicode glyphs: %q", got)
	}

	dim := playTerminal(newModel(nil, Options{}, nil))
	dim.screen.width = 80
	dim.screen.theme = theme{name: themeNight, known: true, profile: colorprofile.TrueColor}
	dim, _ = drive(t, dim, resultMsg{op: "resumed", value: &resumedThread{Thread: rpc.Thread{ID: "t1", Name: "Plan"}}})
	rows := threadBoundaryEntries(dim, "t1")
	if len(rows) != 1 || !strings.HasPrefix(rows[0].text, "\x1b[") {
		t.Fatalf("colour boundary rows = %+v, want one dim-painted row", rows)
	}
	if got := stripANSI(rows[0].text); got != "── Resumed · Plan ──" {
		t.Fatalf("dim boundary text = %q, want %q", got, "── Resumed · Plan ──")
	}
}

func TestMachineForkBoundary(t *testing.T) {
	t.Parallel()
	m := forkModel(t, boundaryCaller{})
	m.conn.link.Endpoint = "remote"
	m, cmd := drive(t, m, resultMsg{op: "fork", value: &rpc.ThreadForkResponse{Thread: rpc.Thread{ID: "t2", Name: "Branch"}}})
	reply, ok := cmd().(machineMsg)
	if !ok || reply.link != m.conn.link {
		t.Fatal("fork resume lost machine scope")
	}
	m, _ = drive(t, m, reply.body)
	requireThreadBoundary(t, m, "t2", "── Forked · Branch ──")
	assertNoEntry(t, m, "Resumed · Branch")
}
