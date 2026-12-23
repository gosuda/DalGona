package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestFollowupNoticeKeepsDockHeight(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, resultMsg{op: "new", value: &rpc.ThreadStartResponse{Thread: rpc.Thread{ID: "t1"}}})
	m.queue = queued("a", "b")
	before := len(m.dockLines())
	m, _ = drive(t, m, resultMsg{op: "new", value: &rpc.ThreadStartResponse{Thread: rpc.Thread{ID: "t2"}}})
	if got := len(m.dockLines()); got != before {
		t.Fatalf("dock height after the follow-up notice = %d, want %d", got, before)
	}
}

func TestQueuedFollowupsShowWholeCountAndKeepDockHeight(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	m := liveModel(t, &now)
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 100, Height: 24})
	before := len(m.dockLines())
	m = requireQueuedFollowup(t, m, before, "next one", "Queued · 1 of 32")
	m = requireQueuedFollowup(t, m, before, "next two", "Queued · 2 of 32")
	dockText := stripANSI(strings.Join(m.dockLines(), "\n"))
	if strings.Contains(dockText, "Queued · 1 of 32") {
		t.Fatalf("dock after the second follow-up still shows %q:\n%s", "Queued · 1 of 32", dockText)
	}
}

func requireQueuedFollowup(t *testing.T, m model, height int, text, want string) model {
	t.Helper()
	prior := len(m.queue)
	for _, r := range text {
		m, _ = drive(t, m, press(r, 0, string(r)))
	}
	m, _ = drive(t, m, press(tea.KeyEnter, tea.ModAlt, ""))
	if got := len(m.queue); got != prior+1 {
		t.Fatalf("queue length after %q = %d, want %d", text, got, prior+1)
	}
	if got := len(m.dockLines()); got != height {
		t.Fatalf("dock height after %q = %d, want %d", text, got, height)
	}
	if dockText := stripANSI(strings.Join(m.dockLines(), "\n")); !strings.Contains(dockText, want) {
		t.Fatalf("dock after %q lacks %q:\n%s", text, want, dockText)
	}
	return m
}

func assertShown(t *testing.T, m model, text string) {
	t.Helper()
	if strings.Contains(strings.Join(strings.Fields(stripANSI(m.View().Content)), " "), text) {
		return
	}
	for _, entry := range m.out.entries {
		if strings.Contains(strings.Join(strings.Fields(stripANSI(entry.text)), " "), text) {
			return
		}
	}
	t.Fatalf("%q is neither in the view nor in a committed row:\n%s", text, m.View().Content)
}

func liveModel(t *testing.T, now *time.Time) model {
	t.Helper()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m.conn.clock = func() time.Time { return *now }
	m, _ = drive(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}`)))
	return m
}

func cellCount(m model, text string) int {
	return m.screen.cells(text)
}

type elapsedPair struct {
	name          string
	before, after time.Duration
}

func elapsedPairs() []elapsedPair {
	return []elapsedPair{
		{"9s to 10s", 9 * time.Second, 10 * time.Second},
		{"12s to 2m 05s", 12 * time.Second, 125 * time.Second},
		{"59s to 1m 00s", 59 * time.Second, time.Minute},
		{"999 ms to 1s", 999 * time.Millisecond, time.Second},
		{"59m 59s to 1h 00m", 59*time.Minute + 59*time.Second, time.Hour},
		{"99h 59m to 100h", 99*time.Hour + 59*time.Minute, 100 * time.Hour},
	}
}

func requireElapsedKeepsCells(t *testing.T, width int, pair elapsedPair) {
	t.Helper()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	m := liveModel(t, &now)
	m.screen.width = width
	m.noticef("%s", "notice")
	start := now
	now = start.Add(pair.before)
	before := stripANSI(m.liveRow())
	now = start.Add(pair.after)
	after := stripANSI(m.liveRow())
	if strings.Index(before, "Working") != strings.Index(after, "Working") {
		t.Fatalf("Working moved: %q then %q", before, after)
	}
	if cellCount(m, before) != cellCount(m, after) {
		t.Fatalf("live row width changed: %q then %q", before, after)
	}
	if liveColumn(t, m, before, "notice") != liveColumn(t, m, after, "notice") {
		t.Fatalf("the free text moved: %q then %q", before, after)
	}
}

func TestStatusRowFieldsKeepCells(t *testing.T) {
	t.Parallel()
	for _, width := range []int{40, 100} {
		for _, pair := range elapsedPairs() {
			t.Run(fmt.Sprintf("%dcols/%s", width, pair.name), func(t *testing.T) {
				t.Parallel()
				requireElapsedKeepsCells(t, width, pair)
			})
		}
	}
}

func planOf(done, total int) []rpc.TurnPlanStep {
	steps := make([]rpc.TurnPlanStep, total)
	for i := range steps {
		steps[i] = rpc.TurnPlanStep{Step: "s", Status: "pending"}
		if i < done {
			steps[i].Status = "completed"
		}
	}
	return steps
}

func TestStatusRowFieldsKeepCellsWhenThePlanAdvances(t *testing.T) {
	t.Parallel()
	for _, width := range []int{60, 100} {
		for _, pair := range [][4]int{{0, 3, 1, 3}, {9, 12, 10, 12}, {99, 100, 100, 120}} {
			t.Run(fmt.Sprintf("%dcols/%dof%d to %dof%d", width, pair[0], pair[1], pair[2], pair[3]), func(t *testing.T) {
				t.Parallel()
				now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
				m := liveModel(t, &now)
				m.screen.width = width
				m.queue = []followup{{text: "next"}}
				m.live.plan = planOf(pair[0], pair[1])
				before := stripANSI(m.liveRow())
				m.live.plan = planOf(pair[2], pair[3])
				after := stripANSI(m.liveRow())
				if cellCount(m, before) != cellCount(m, after) {
					t.Fatalf("live row width changed: %q then %q", before, after)
				}
				requirePlanAdvanceColumns(t, m, width, before, after)
			})
		}
	}
}

func requirePlanAdvanceColumns(t *testing.T, m model, width int, before, after string) {
	t.Helper()
	if width == 60 {
		if got := dockText(m); !strings.Contains(got, "Esc Esc stops") {
			t.Fatalf("dock = %q, want it to contain %q", got, "Esc Esc stops")
		}
	} else if liveColumn(t, m, before, "1 queued") != liveColumn(t, m, after, "1 queued") {
		t.Fatalf("the queued field moved: %q then %q", before, after)
	}
}

func liveColumn(t *testing.T, m model, row, field string) int {
	t.Helper()
	index := strings.Index(row, field)
	if index < 0 {
		t.Fatalf("live row %q lacks %q", row, field)
	}
	return cellCount(m, row[:index])
}

func TestStatusRowFieldWidths(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	m := liveModel(t, &now)
	m.screen.width = 100
	saturateLiveRow(&m)
	m.thread.turnStartedAt = now.Add(-100 * time.Hour)
	for _, field := range []struct {
		name  string
		text  string
		cells int
		want  string
	}{
		{"calls", m.liveCalls(), liveCallsCells, "99+ run"},
		{"queued", m.liveQueued(), liveQueueCells, "32 queued"},
		{"plan", m.livePlan(), livePlanCells, "99+/99+ plan"},
		{"elapsed", m.liveElapsed(), elapsedCells, "99h 59m"},
	} {
		if got := strings.TrimSpace(stripANSI(field.text)); got != field.want {
			t.Fatalf("%s field = %q, want %q", field.name, got, field.want)
		}
		if got := cellCount(m, field.text); got != field.cells {
			t.Fatalf("%s field is %d cells, want %d", field.name, got, field.cells)
		}
	}
	requireWideLiveRowColumns(t, m)
	requireNarrowLiveRowColumns(t, m)
}

func requireWideLiveRowColumns(t *testing.T, m model) {
	t.Helper()
	row := stripANSI(m.liveRow())
	requireLiveColumn(t, m, row, "99+ run", 18)
	requireLiveColumn(t, m, row, "99+/99+ plan", 26)
	requireLiveColumn(t, m, row, "32 queued", 39)
}

func requireNarrowLiveRowColumns(t *testing.T, m model) {
	t.Helper()
	m.screen.width = 40
	row := stripANSI(m.liveRow())
	if strings.Contains(row, "queued") {
		t.Fatalf("queued field must drop at 40 columns: %q", row)
	}
	if got := cellCount(m, row); got > 39 {
		t.Fatalf("live row is %d cells at 40 columns: %q", got, row)
	}
	if got := dockText(m); !strings.Contains(got, "Esc Esc stops") {
		t.Fatalf("dock = %q, want it to contain %q", got, "Esc Esc stops")
	}
}

func requireLiveColumn(t *testing.T, m model, row, field string, want int) {
	t.Helper()
	if got := liveColumn(t, m, row, field); got != want {
		t.Fatalf("%s field starts at cell %d, want %d: %q", field, got, want, row)
	}
}

func TestStatusRowSeparatesOrdinaryFields(t *testing.T) {
	t.Parallel()
	for _, width := range []int{40, 100} {
		t.Run(fmt.Sprintf("width%d", width), func(t *testing.T) {
			t.Parallel()
			now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
			m := liveModel(t, &now)
			m.screen.width = width
			now = now.Add(time.Second)
			m.live.items = []liveItem{{ID: "c1", Type: "commandExecution", Command: "x", Target: "x", Status: "inProgress"}}
			row := stripANSI(m.liveRow())
			requireOrdinaryFieldSeparation(t, m, width, row)
			if got := cellCount(m, row); got > width-1 {
				t.Fatalf("live row is %d cells at %d columns: %q", got, width, row)
			}
		})
	}
}

func requireOrdinaryFieldSeparation(t *testing.T, m model, width int, row string) {
	t.Helper()
	if width == 40 {
		if got := dockText(m); !strings.Contains(got, "Esc Esc stops") {
			t.Fatalf("dock = %q, want it to contain %q", got, "Esc Esc stops")
		}
		return
	}
	prefix, _, found := strings.Cut(row, "1s")
	if !found || cellCount(m, prefix) != 15 {
		t.Fatalf("elapsed field moved within the live row: %q", row)
	}
	if !strings.Contains(row, "1s 1 run") {
		t.Fatalf("live row lacks one space between elapsed and calls: %q", row)
	}
}

func TestStatusRowSaturatedFieldsSeparate(t *testing.T) {
	t.Parallel()
	for _, width := range []int{40, 100} {
		t.Run(fmt.Sprintf("width%d", width), func(t *testing.T) {
			t.Parallel()
			assertSaturatedLiveRow(t, width)
		})
	}
}

func assertSaturatedLiveRow(t *testing.T, width int) {
	t.Helper()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	m := liveModel(t, &now)
	m.screen.width = width
	saturateLiveRow(&m)
	m.thread.turnStartedAt = now.Add(-100 * time.Hour)
	row := stripANSI(m.liveRow())
	if width == 100 {
		assertElapsedField(t, m, row)
		assertContains(t, row, "59m 99+ run", "run 99+/99+ plan")
		assertQueuedField(t, width, row)
	} else {
		requireNarrowSaturatedRow(t, m, row)
	}
	if got := cellCount(m, row); got > width-1 {
		t.Fatalf("live row is %d cells at %d columns: %q", got, width, row)
	}
}

func requireNarrowSaturatedRow(t *testing.T, m model, row string) {
	t.Helper()
	if got := dockText(m); !strings.Contains(got, "Esc Esc stops") {
		t.Fatalf("dock = %q, want it to contain %q", got, "Esc Esc stops")
	}
	if !strings.Contains(row, "Running x") {
		t.Fatalf("live row = %q, want it to contain %q", row, "Running x")
	}
	for _, dropped := range []string{"99h 59m", "99+ run", "99+/99+ plan", "32 queued"} {
		if strings.Contains(row, dropped) {
			t.Fatalf("live row = %q, want %q to drop at narrow width", row, dropped)
		}
	}
}

func saturateLiveRow(m *model) {
	for i := range 100 {
		m.live.items = append(m.live.items, liveItem{ID: fmt.Sprintf("c%d", i), Type: "commandExecution", Command: "x", Target: "x", Status: "inProgress"})
	}
	m.queue = queued(strings.Fields(strings.Repeat("next ", 32))...)
	for range 120 {
		m.live.plan = append(m.live.plan, rpc.TurnPlanStep{Step: "s", Status: "pending"})
	}
	for i := range 100 {
		m.live.plan[i].Status = "completed"
	}
}

func assertElapsedField(t *testing.T, m model, row string) {
	t.Helper()
	prefix, _, found := strings.Cut(row, "99h 59m")
	if !found || cellCount(m, prefix) != 10 {
		t.Fatalf("elapsed field moved within the live row: %q", row)
	}
}

func assertQueuedField(t *testing.T, width int, row string) {
	t.Helper()
	if width == 100 {
		assertContains(t, row, "plan 32 queued")
		return
	}
	if strings.Contains(row, "queued") {
		t.Fatalf("queued field must drop at %d columns: %q", width, row)
	}
}

func TestStatusRowTinyFreeTextKeepsFixedFields(t *testing.T) {
	t.Parallel()
	for _, free := range []int{0, 1, 2, 3} {
		t.Run(fmt.Sprintf("free%d", free), func(t *testing.T) {
			t.Parallel()
			now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
			m := liveModel(t, &now)
			m.screen.width = liveTagCells + elapsedCells + free + 1
			now = now.Add(time.Second)
			m.notice = "한글 ▪ \U000f0873 long notice"
			row := stripANSI(m.liveRow())
			prefix := requireWholeStopSuffix(t, m, row)
			if free >= 2 && !strings.Contains(prefix, "한") {
				t.Fatalf("live row at width %d drops the usable notice prefix: %q", m.screen.width, row)
			}
		})
	}
}

func TestStatusRowTinyFreeTextShowsPrefixAtFourToSixCells(t *testing.T) {
	t.Parallel()
	for _, width := range []int{19, 20, 21} {
		t.Run(fmt.Sprintf("%dcols", width), func(t *testing.T) {
			t.Parallel()
			now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
			m := liveModel(t, &now)
			m.screen.width = width
			now = now.Add(time.Second)
			m.notice = "abcdef long notice"
			prefix := requireWholeStopSuffix(t, m, stripANSI(m.liveRow()))
			if !strings.HasPrefix(prefix, "a") {
				t.Fatalf("live row at width %d drops the usable notice prefix: %q", width, prefix)
			}
		})
	}
}

func TestStatusRowPaintedTinyNoticeOmitsLoneDots(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	m := liveModel(t, &now)
	m.screen.width = 18
	now = now.Add(time.Second)
	m.notice = "abcdef long notice"
	m.noticeError = true
	prefix := requireWholeStopSuffix(t, m, stripANSI(m.liveRow()))
	if prefix != "" {
		t.Fatalf("live row at width %d keeps a lone-dots notice prefix: %q", m.screen.width, prefix)
	}
}

func requireWholeStopSuffix(t *testing.T, m model, row string) string {
	t.Helper()
	const stop = "Esc Esc stops"
	trimmed := strings.TrimSpace(row)
	if !strings.HasSuffix(trimmed, stop) {
		t.Fatalf("live row %q lacks the whole stop suffix %q", row, stop)
	}
	if strings.Count(row, stop) != 1 {
		t.Fatalf("live row %q contains %q %d times, want once", row, stop, strings.Count(row, stop))
	}
	prefix := strings.TrimSpace(strings.TrimSuffix(trimmed, stop))
	if strings.Contains(prefix, "Esc") {
		t.Fatalf("live row %q has %q before the stop suffix: %q", row, stop, prefix)
	}
	for _, token := range strings.Fields(prefix) {
		if strings.Trim(token, ".") == "" {
			t.Fatalf("live row %q has a dots-only token %q before the stop suffix", row, token)
		}
	}
	if cellCount(m, row) > m.screen.width-1 {
		t.Fatalf("live row is %d cells at %d columns: %q", cellCount(m, row), m.screen.width, row)
	}
	return prefix
}

func TestStatusRowBelowFortyColumns(t *testing.T) {
	t.Parallel()
	hints := []string{"", "Esc again to interrupt", "Ctrl+C again to exit"}
	for _, width := range []int{10, 17, 18, 30, 39} {
		for _, hint := range hints {
			t.Run(fmt.Sprintf("%dcols/%q", width, hint), func(t *testing.T) {
				t.Parallel()
				now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
				m := liveModel(t, &now)
				m.screen.width = width
				m.live.items = []liveItem{{ID: "a1", Type: "agentMessage", Text: strings.Repeat("tail ", 20)}}
				if hint != "" {
					m.setHint(hint, "interrupt")
				}
				now = now.Add(5 * time.Second)
				assertFrame(t, m.dockLines(), width, m.screen.height)
				if got := cellCount(m, m.liveRow()); got > width-1 {
					t.Fatalf("live row is %d cells at %d columns: %q", got, width, m.liveRow())
				}
			})
		}
	}
}

func TestNoticeShowsDuringTurn(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	m := liveModel(t, &now)
	for _, r := range "/new" {
		m, _ = drive(t, m, press(r, 0, string(r)))
	}
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	if !strings.Contains(stripANSI(m.liveRow()), "/new is unavailable") {
		t.Fatalf("refusal is not in the live row: %q", m.liveRow())
	}
	m, _ = drive(t, m, press('x', 0, "x"))
	if strings.Contains(stripANSI(m.liveRow()), "/new is unavailable") {
		t.Fatalf("the next key press left the refusal in the live row: %q", m.liveRow())
	}
}

func TestIdleLiveRowNamesState(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	if got := strings.TrimSpace(stripANSI(m.liveRow())); got != ": Ready" {
		t.Fatalf("idle live row = %q, want : Ready", got)
	}
	m.thread.state = stateInterrupted
	if !strings.Contains(stripANSI(m.liveRow()), "/ Stopped") {
		t.Fatalf("interrupted live row lacks / Stopped: %q", m.liveRow())
	}
}

func TestAwaitingInputShowsWaiting(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m.thread.state = "awaiting input"
	if !strings.Contains(stripANSI(m.liveRow()), "Waiting") {
		t.Fatalf("awaiting input live row lacks Waiting: %q", m.liveRow())
	}
}

func TestHintExpiresWithItsWindow(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	_ = m.setHint("Esc again to interrupt", "interrupt")
	stale := m.hint.id
	_ = m.setHint("Esc again to rewind", "rewind")
	m.expireHint(hintExpiredMsg{id: stale})
	if m.hint.text != "Esc again to rewind" {
		t.Fatalf("a stale expiry cleared the hint: %q", m.hint.text)
	}
	m.expireHint(hintExpiredMsg{id: m.hint.id})
	if m.hint.text != "" || m.hint.pending != "" {
		t.Fatalf("the current expiry kept the hint: %#v", m.hint)
	}
}

func TestMultiLineNoticeCutInLiveRowIsCommitted(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m.screen.width = 40
	notice := "first line of the notice\nsecond line of the notice"
	m.noticef("%s", notice)
	if cells := cellCount(m, notice); cells <= m.screen.width-10 {
		t.Fatalf("precondition: the notice takes %d cells, exceeding the 10-cell tag bound (%d cells)", cells, m.screen.width-10)
	}
	m.commitOverflowNotice()
	if len(m.out.entries) != 1 || m.out.entries[0].key != "note:0" {
		t.Fatalf("the cut notice was not committed as a row: %+v", m.out.entries)
	}
	if got := plainRows(m.out.entries[0].text); got != notice {
		t.Fatalf("committed notice text = %q, want %q", got, notice)
	}
}

func TestNoticePrintsWholeRightAfterANarrowingCutsIt(t *testing.T) {
	t.Parallel()
	const want = "Signed in to provider-example. Run /model to choose a model"
	m := newTestModel(new(fakeCaller), Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 120, Height: 24})
	m.noticef("%s", want)
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 120, Height: 24})
	if len(m.out.entries) != 0 {
		t.Fatalf("a notice that fits the live row printed rows: %+v", m.out.entries)
	}
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: 24})
	if cells := cellCount(m, m.noticeLine()); cells <= m.screen.width-10 {
		t.Fatalf("precondition: the notice takes %d cells, exceeding the 10-cell tag bound (%d cells)", cells, m.screen.width-10)
	}
	requireWholeErrorRow(t, m, 40, want)
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 120, Height: 24})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: 24})
	if len(m.out.entries) != 1 {
		t.Fatalf("widening and narrowing again printed the notice again: %+v", m.out.entries)
	}
}

func TestNoticeHiddenByRetryWaitPrintsOnlyOnceTheWaitEnds(t *testing.T) {
	t.Parallel()
	const want = "Signed in to provider-example. Run /model to choose a model"
	m := planStepModel(t, 120, nil, nil)
	m.noticef("%s", want)
	m, _ = drive(t, m, newNotification("dalgona/retry/wait", []byte(`{"threadId":"t1","turnId":"turn-1","remainingMs":125000}`)))
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: 24})
	if len(m.out.entries) != 0 {
		t.Fatalf("a notice hidden behind the retry wait printed rows: %+v", m.out.entries)
	}
	m, _ = drive(t, m, newNotification("dalgona/retry/wait", []byte(`{"threadId":"t1","turnId":"turn-1","remainingMs":0}`)))
	requireWholeErrorRow(t, m, 40, want)
	m, _ = drive(t, m, noopMsg{})
	if len(m.out.entries) != 1 {
		t.Fatalf("the shown notice printed again: %+v", m.out.entries)
	}
}

func TestNoticeHiddenByHintPrintsOnlyOnceTheHintExpires(t *testing.T) {
	t.Parallel()
	const want = "Signed in to provider-example. Run /model to choose a model"
	m := newTestModel(new(fakeCaller), Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 120, Height: 24})
	m.noticef("%s", want)
	m.setHint("press Esc again to interrupt", "")
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: 24})
	if len(m.out.entries) != 0 {
		t.Fatalf("a notice hidden behind a hint printed rows: %+v", m.out.entries)
	}
	m, _ = drive(t, m, hintExpiredMsg{id: m.hint.id})
	requireWholeErrorRow(t, m, 40, want)
}

func TestNoticeCutWhenSetPrintsOnceAcrossResizes(t *testing.T) {
	t.Parallel()
	const want = "Signed in to provider-example. Run /model to choose a model"
	m := newTestModel(new(fakeCaller), Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: 24})
	m.noticef("%s", want)
	m.commitOverflowNotice()
	requireWholeErrorRow(t, m, 40, want)
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 120, Height: 24})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: 24})
	if len(m.out.entries) != 1 {
		t.Fatalf("a resize printed the notice a second time: %+v", m.out.entries)
	}
}

func TestActivityNamesCommandAndFileChange(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	m := liveModel(t, &now)
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 120, Height: 24})
	m.live.items = []liveItem{{ID: "c1", Type: "commandExecution", Command: "go test ./...\nexit", Target: "go test ./..."}}
	if got := stripANSI(m.liveRow()); !strings.Contains(got, "Running go test ./...") || strings.Contains(got, "exit") {
		t.Fatalf("command live row = %q, want it to contain %q and not %q", got, "Running go test ./...", "exit")
	}
	m.live.items = []liveItem{{ID: "c1", Type: "commandExecution", Command: "go test ./...", Target: "go test ./...", output: []byte("ok\nPASS\n")}}
	if got := stripANSI(m.liveRow()); !strings.Contains(got, "Running go test ./...") || !strings.Contains(got, "PASS") {
		t.Fatalf("command with output live row = %q, want it to contain %q and %q", got, "Running go test ./...", "PASS")
	}
	m.live.items = []liveItem{{ID: "f1", Type: "fileChange", Target: "notes.md", Changes: []rpc.FileChange{{Path: "notes.md"}}}}
	if got := stripANSI(m.liveRow()); !strings.Contains(got, "Editing notes.md") {
		t.Fatalf("file change live row = %q, want it to contain %q", got, "Editing notes.md")
	}
}

func TestHintUsesLiveRowAndAddsNoRow(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m = rawUpdate(t, m, tea.WindowSizeMsg{Width: 40, Height: 8})
	before := len(m.dockLines())
	m.setHint("Esc again to interrupt", "interrupt")
	if got := len(m.dockLines()); got != before {
		t.Fatalf("dock height with a hint = %d, want %d", got, before)
	}
	m = rawUpdate(t, m, tea.WindowSizeMsg{Width: 100, Height: 8})
	assertShown(t, m, "Esc again to interrupt")
}

func TestHintCoversCountFieldsAtForty(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	m := hintCoverModel(t, &now)
	now = now.Add(5 * time.Second)
	before := stripANSI(m.liveRow())
	activityAt := liveColumn(t, m, before, "Running x")
	if strings.Contains(before, "3 run") || strings.Contains(before, "2/5 plan") {
		t.Fatalf("count fields must drop at 40 columns before the hint: %q", before)
	}
	if got := dockText(m); !strings.Contains(got, "Esc Esc stops") {
		t.Fatalf("dock = %q, want it to contain %q", got, "Esc Esc stops")
	}
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	hintRow := stripANSI(m.liveRow())
	if !strings.Contains(hintRow, "Esc again to interrupt") {
		t.Fatalf("hint row %q lacks the whole hint text", hintRow)
	}
	if got := cellCount(m, hintRow); got > 39 {
		t.Fatalf("hint row is %d cells, want at most 39: %q", got, hintRow)
	}
	if strings.Contains(hintRow, "3 run") || strings.Contains(hintRow, "2/5 plan") {
		t.Fatalf("count fields show under the hint: %q", hintRow)
	}
	m, _ = drive(t, m, hintExpiredMsg{id: m.hint.id})
	after := stripANSI(m.liveRow())
	requireLiveColumn(t, m, after, "Running x", activityAt)
	m, _ = drive(t, m, m.screen.spin.Tick())
	tickRow := stripANSI(m.liveRow())
	requireLiveColumn(t, m, tickRow, "Running x", activityAt)
}

func hintCoverModel(t *testing.T, now *time.Time) model {
	t.Helper()
	m := newTestModel(new(fakeCaller), Options{})
	m.conn.clock = func() time.Time { return *now }
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: 8})
	m, _ = drive(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}`)))
	for i := range 3 {
		m.live.items = append(m.live.items, liveItem{ID: fmt.Sprintf("c%d", i), Type: "commandExecution", Command: "x", Target: "x", Status: "inProgress"})
	}
	for range 5 {
		m.live.plan = append(m.live.plan, rpc.TurnPlanStep{Step: "s", Status: "pending"})
	}
	for i := range 2 {
		m.live.plan[i].Status = "completed"
	}
	return m
}

func planStepModel(t *testing.T, width int, plan []rpc.TurnPlanStep, items []liveItem) model {
	t.Helper()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	m := liveModel(t, &now)
	m.screen.width = width
	m.live.plan = plan
	m.live.items = items
	return m
}

func liveFreeText(m model) string {
	row := stripANSI(m.liveRow())
	layout := m.layoutLive(terminalWidth(m.screen.width))
	skip := fieldsWidth(layout.fields) + layout.gap
	cells := 0
	for index, r := range row {
		if cells >= skip {
			text := strings.TrimSpace(row[index:])
			if cut := strings.Index(text, "Esc Esc stops"); cut >= 0 {
				text = strings.TrimSpace(strings.TrimRight(text[:cut], " ·"))
			}
			return text
		}
		cells += cellCount(m, string(r))
	}
	return ""
}

func decoderPlan() []rpc.TurnPlanStep {
	return []rpc.TurnPlanStep{
		{Step: "Inspect the decoder", Status: "completed"},
		{Step: "Fix the decoder", Status: "inProgress"},
		{Step: "Check the decoder", Status: "pending"},
	}
}

func TestStatusRowShowsCurrentPlanStep(t *testing.T) {
	t.Parallel()
	writing := liveItem{ID: "a1", Type: "agentMessage", streamTail: "streamed answer"}
	m := planStepModel(t, 100, decoderPlan(), []liveItem{writing})
	row := stripANSI(m.liveRow())
	requireLiveColumn(t, m, row, "1/3 plan", 26)
	if got := liveFreeText(m); got != "Fix the decoder" {
		t.Fatalf("free text = %q, want the in-progress plan step", got)
	}
	if strings.Contains(row, "streamed answer") {
		t.Fatalf("the streaming item hides the plan step: %q", row)
	}
}

func TestStatusRowRunningToolOutranksPlanStep(t *testing.T) {
	t.Parallel()
	writing := liveItem{ID: "a1", Type: "agentMessage", streamTail: "streamed answer"}
	running := liveItem{ID: "c1", Type: "commandExecution", Command: "go test ./...", Target: "go test ./...", Status: "inProgress"}
	for _, tc := range []struct {
		name  string
		items []liveItem
	}{
		{"tool then text", []liveItem{running, writing}},
		{"text then tool", []liveItem{writing, running}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := planStepModel(t, 100, decoderPlan(), tc.items)
			row := stripANSI(m.liveRow())
			requireLiveColumn(t, m, row, "1 run", 18)
			requireLiveColumn(t, m, row, "1/3 plan", 26)
			if got := liveFreeText(m); got != "Running go test ./..." {
				t.Fatalf("free text = %q, want the running tool", got)
			}
		})
	}
}

func TestStatusRowPlanStepSelection(t *testing.T) {
	t.Parallel()
	advisor := liveItem{ID: "v1", Type: "dynamicToolCall", Tool: "advisor", Status: "inProgress"}
	silentTool := liveItem{ID: "d1", Type: "dynamicToolCall", Status: "inProgress"}
	thought := liveItem{ID: "r1", Type: "reasoning", Text: "thought"}
	for _, tc := range []struct {
		name  string
		plan  []rpc.TurnPlanStep
		items []liveItem
		want  string
	}{
		{"first in progress beats an earlier pending step", []rpc.TurnPlanStep{{Step: "A", Status: "pending"}, {Step: "B", Status: "inProgress"}, {Step: "C", Status: "inProgress"}}, nil, "B"},
		{"first pending step when none is in progress", []rpc.TurnPlanStep{{Step: "X", Status: "completed"}, {Step: "Y", Status: "pending"}, {Step: "Z", Status: "pending"}}, nil, "Y"},
		{"completed plan shows the stream", []rpc.TurnPlanStep{{Step: "X", Status: "completed"}}, []liveItem{thought}, "thought"},
		{"empty plan shows the stream", nil, []liveItem{thought}, "thought"},
		{"empty plan and no item show nothing", nil, nil, ""},
		{"advisor call is no tool", []rpc.TurnPlanStep{{Step: "B", Status: "inProgress"}}, []liveItem{advisor}, "B"},
		{"tool without activity text keeps the plan step", []rpc.TurnPlanStep{{Step: "B", Status: "inProgress"}}, []liveItem{silentTool}, "B"},
		{"leading numbering stays", []rpc.TurnPlanStep{{Step: "2. Fix the decoder", Status: "inProgress"}}, nil, "2. Fix the decoder"},
		{"first line only", []rpc.TurnPlanStep{{Step: "Fix the decoder\nthen run the tests", Status: "inProgress"}}, nil, "Fix the decoder"},
		{"escape sequences suppressed and a directional control shown", []rpc.TurnPlanStep{{Step: "\x1b[31mFix\x1b[0m the \u202edecoder\x1b]0;pwn\x07", Status: "inProgress"}}, nil, "Fix the <U+202E>decoder"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := planStepModel(t, 100, tc.plan, tc.items)
			if got := liveFreeText(m); got != tc.want {
				t.Fatalf("free text = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestStatusRowPlanStepStaysOneRow(t *testing.T) {
	t.Parallel()
	plan := []rpc.TurnPlanStep{{Step: "Fix the decoder carefully\nthen run the tests", Status: "inProgress"}}
	m := planStepModel(t, 60, plan, nil)
	row := m.liveRow()
	if strings.Contains(row, "\n") {
		t.Fatalf("live row spans several rows: %q", row)
	}
	if got := cellCount(m, stripANSI(row)); got > 59 {
		t.Fatalf("live row is %d cells at 60 columns: %q", got, row)
	}
	got := liveFreeText(m)
	if !strings.Contains(got, "Fix the decoder") {
		t.Fatalf("free text = %q, want it to contain %q", got, "Fix the decoder")
	}
	if strings.Contains(got, "then run the tests") {
		t.Fatalf("free text = %q, want it not to contain %q", got, "then run the tests")
	}
	if got := dockText(m); !strings.Contains(got, "Esc Esc stops") {
		t.Fatalf("dock = %q, want it to contain %q", got, "Esc Esc stops")
	}
}

func TestStatusRowWaitsOutrankToolAndPlanStep(t *testing.T) {
	t.Parallel()
	running := liveItem{ID: "c1", Type: "commandExecution", Command: "go test ./...", Target: "go test ./...", Status: "inProgress"}
	plan := []rpc.TurnPlanStep{{Step: "Fix the decoder", Status: "inProgress"}}
	m := planStepModel(t, 120, plan, []liveItem{running})
	if got := liveFreeText(m); got != "Running go test ./..." {
		t.Fatalf("precondition: free text = %q, want the running tool", got)
	}
	retrying, _ := drive(t, m, newNotification("dalgona/retry/wait", []byte(`{"threadId":"t1","turnId":"turn-1","remainingMs":125000}`)))
	if got := dockText(retrying); !strings.Contains(got, "Esc stops · retry in 2m 05s") || strings.Contains(got, "rate limited") {
		t.Fatalf("dock during a retry wait = %q", got)
	}
	answer := make(chan requestAnswer, 1)
	params := []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"c2","command":"echo hi","reason":"why"}`)
	waiting, _ := drive(t, m, serverRequestMsg{method: "item/commandExecution/requestApproval", params: params, answer: answer})
	for _, width := range []int{120, 40} {
		waiting.screen.width = width
		assertFrame(t, waiting.dockLines(), width, waiting.screen.height)
		row := liveRowText(waiting)
		requireApprovalWaitRow(t, row, width)
	}
}

func requireApprovalWaitRow(t *testing.T, row string, width int) {
	t.Helper()
	if !strings.HasPrefix(row, "? Waiting ") || strings.Count(row, "Waiting") != 1 || !strings.Contains(row, "Needs approval") {
		t.Fatalf("approval live row = %q at %d columns, want one Waiting tag and the approval reason", row, width)
	}
	if strings.Contains(row, "Running go test") || strings.Contains(row, "Fix the decoder") {
		t.Fatalf("competing activity appeared during approval: %q", row)
	}
}

func TestStatusRowPlanStepFollowsPlanNotifications(t *testing.T) {
	t.Parallel()
	m := notifyTurn(t, rowModel(t, 100), "turn/started", "inProgress")
	m = planUpdate(t, m, `[{"step":"Inspect the decoder","status":"completed"},{"step":"Fix the decoder","status":"inProgress"},{"step":"Check the decoder","status":"pending"}]`)
	if got := liveFreeText(m); got != "Fix the decoder" {
		t.Fatalf("free text after the first plan = %q, want Fix the decoder", got)
	}
	m = planUpdate(t, m, `[{"step":"Inspect the decoder","status":"completed"},{"step":"Fix the decoder","status":"completed"},{"step":"Check the decoder","status":"inProgress"}]`)
	if got := liveFreeText(m); got != "Check the decoder" {
		t.Fatalf("free text after the second plan = %q, want Check the decoder", got)
	}
	m = notifyTurn(t, m, "turn/completed", "completed")
	if got := liveFreeText(m); got != "" {
		t.Fatalf("free text after the turn ended = %q, want none", got)
	}
}

func TestShortDockDropsBandBeforeLiveRowForEveryProduct(t *testing.T) {
	t.Parallel()
	for _, machine := range []string{"", "Proof machine"} {
		m := newTestModel(nil, Options{})
		m.conn.machine, m.conn.machinePhase = machine, "connected"
		m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 3})
		lines := m.dockLines()
		if len(lines) != 2 {
			t.Fatalf("machine %q: height 3 dock has %d rows, want 2: %q", machine, len(lines), lines)
		}
		if got, want := stripANSI(lines[1]), stripANSI(m.liveRow()); got != want {
			t.Fatalf("machine %q: height 3 dock ends with %q, want the live row %q", machine, got, want)
		}
		m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 4})
		lines = m.dockLines()
		if len(lines) != 3 || stripANSI(lines[1]) != stripANSI(m.liveRow()) || stripANSI(lines[2]) != stripANSI(m.screen.fit(m.bandRow(), 80)) {
			t.Fatalf("machine %q: height 4 dock = %q, want composer, live row and band", machine, lines)
		}
	}
}

func assertDockHairlineAtSize(t *testing.T, width, height int) {
	t.Helper()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: width, Height: height})
	lines := m.dockLines()
	assertFrame(t, lines, width, height)
	wantPlain := strings.Repeat("─", width-1)
	if len(lines) != 4 || stripANSI(lines[0]) != wantPlain {
		t.Fatalf("%dx%d: dock = %q, want 4 rows starting with %d dashes", width, height, lines, width-1)
	}
	if lines[0] != m.screen.dockTheme().paint(roleFaint, wantPlain) {
		t.Fatalf("%dx%d: hairline %q is not painted faint", width, height, lines[0])
	}
	assertNoBackgroundSGR(t, "dock", strings.Join(lines, "\n"))
	assertSteadyDock(t, m, []tea.KeyPressMsg{press('a', 0, "a"), press('b', 0, "b")})

	mNoColor := newTestModel(nil, Options{})
	mNoColor, _ = drive(t, mNoColor, tea.EnvMsg([]string{"NO_COLOR=1", "TERM=xterm-256color"}))
	mNoColor, _ = drive(t, mNoColor, tea.WindowSizeMsg{Width: width, Height: height})
	ncLines := mNoColor.dockLines()
	wantNoColor := wantPlain
	if colourSGR(t, strings.Join(ncLines, "\n")) || ncLines[0] != wantNoColor {
		t.Fatalf("%dx%d NO_COLOR dock hairline = %q, want plain %q", width, height, ncLines[0], wantNoColor)
	}
}

func assertShortDockDropsHairline(t *testing.T, width int) {
	t.Helper()
	short := newTestModel(nil, Options{})
	short, _ = drive(t, short, tea.WindowSizeMsg{Width: width, Height: 4})
	if lines := short.dockLines(); len(lines) != 3 || strings.HasPrefix(stripANSI(lines[0]), "─") {
		t.Fatalf("%dx4: hairline did not drop first: %q", width, lines)
	}
	card := shortApprovalModel(t, width, 8, commandApprovalRequest)
	if lines := card.dockLines(); len(lines) != 7 || strings.HasPrefix(stripANSI(lines[0]), "─") {
		t.Fatalf("%dx8 approval: hairline did not drop first: %q", width, lines)
	}
}

func TestDockHairlineAcrossViewportsAndShortHeights(t *testing.T) {
	t.Parallel()
	for _, size := range [][2]int{{120, 36}, {80, 24}, {60, 24}} {
		assertDockHairlineAtSize(t, size[0], size[1])
	}
	for _, width := range []int{80, 60} {
		assertShortDockDropsHairline(t, width)
	}
}
