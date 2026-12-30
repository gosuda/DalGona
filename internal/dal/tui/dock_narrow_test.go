package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

const (
	narrowRetryPhrase = "Esc stops · retry in 2m 04s"
	narrowStopPhrase  = "Esc Esc stops"
	narrowNotice      = "stream reset by peer: connection closed"
	narrowHint        = "Ctrl+C again to exit"
)

func narrowRunningModel(t *testing.T, width int) model {
	t.Helper()
	now := new(time.Time)
	*now = time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	m := liveModel(t, now)
	m.screen.width = width
	*now = now.Add(8 * time.Second)
	return m
}

func narrowRetryModel(t *testing.T, width int) model {
	t.Helper()
	m := narrowRunningModel(t, width)
	m, _ = drive(t, m, newNotification("dalgona/retry/wait", []byte(`{"threadId":"t1","turnId":"turn-1","remainingMs":124000}`)))
	return m
}

func requireWholeDockPhrases(t *testing.T, m model, phrases ...string) {
	t.Helper()
	assertFrame(t, m.dockLines(), m.screen.width, m.screen.height)
	row := stripANSI(m.liveRow())
	if got := cellCount(m, row); got > m.screen.width-1 {
		t.Fatalf("live row is %d cells at %d columns: %q", got, m.screen.width, row)
	}
	dock := dockText(m)
	for _, phrase := range phrases {
		if !strings.Contains(dock, phrase) {
			t.Fatalf("dock at %d columns lacks the whole phrase %q:\n%s", m.screen.width, phrase, dock)
		}
	}
	if strings.Contains(dock, "Verified") {
		t.Fatalf("dock at %d columns claims verification it cannot prove:\n%s", m.screen.width, dock)
	}
}

func requireAbsentDockPhrases(t *testing.T, m model, phrases ...string) {
	t.Helper()
	dock := dockText(m)
	for _, phrase := range phrases {
		if strings.Contains(dock, phrase) {
			t.Fatalf("dock at %d columns contains %q:\n%s", m.screen.width, phrase, dock)
		}
	}
}

func requireLiveWithinWidth(t *testing.T, m model) {
	t.Helper()
	assertFrame(t, m.dockLines(), m.screen.width, m.screen.height)
	row := stripANSI(m.liveRow())
	if got := cellCount(m, row); got > m.screen.width-1 {
		t.Fatalf("live row is %d cells at %d columns: %q", got, m.screen.width, row)
	}
}

func TestLiveRowCountdownFitsFreeText(t *testing.T) {
	t.Parallel()
	for _, width := range []int{40, 60, 80, 100} {
		t.Run(fmt.Sprintf("%dcols", width), func(t *testing.T) {
			t.Parallel()
			m := narrowRetryModel(t, width)
			requireWholeDockPhrases(t, m, narrowRetryPhrase)
			requireAbsentDockPhrases(t, m, narrowStopPhrase, "rate limited")
			if got := strings.Count(dockText(m), "Esc"); got != 1 {
				t.Fatalf("dock at %d columns has %d Esc keys, want the single retry Esc:\n%s", width, got, dockText(m))
			}
		})
	}
}

func TestLiveRowDoubleEscStopWholeAtNarrowWidths(t *testing.T) {
	t.Parallel()
	for _, width := range []int{40, 60, 80, 100} {
		t.Run(fmt.Sprintf("%dcols", width), func(t *testing.T) {
			t.Parallel()
			m := narrowRunningModel(t, width)
			requireWholeDockPhrases(t, m, narrowStopPhrase)
			if got := strings.Count(dockText(m), narrowStopPhrase); got != 1 {
				t.Fatalf("dock at %d columns duplicates the stop phrase:\n%s", width, dockText(m))
			}
			m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
			requireWholeDockPhrases(t, m, "Esc again to interrupt")
			requireAbsentDockPhrases(t, m, narrowStopPhrase)
		})
	}
}

func TestLiveRowHintFitsFreeText(t *testing.T) {
	t.Parallel()
	for _, width := range []int{40, 60, 80, 100} {
		t.Run(fmt.Sprintf("%dcols", width), func(t *testing.T) {
			t.Parallel()
			m, _ := drive(t, narrowRunningModel(t, width), press('c', tea.ModCtrl, ""))
			requireWholeDockPhrases(t, m, narrowHint)
			requireAbsentDockPhrases(t, m, narrowStopPhrase)
		})
	}
	requireLiveWithinWidth(t, narrowRunningModel(t, 20))
}

func TestLiveRowIdleHintFitsFreeText(t *testing.T) {
	t.Parallel()
	for _, width := range []int{40, 60, 80, 100} {
		t.Run(fmt.Sprintf("%dcols", width), func(t *testing.T) {
			t.Parallel()
			m := newTestModel(nil, Options{})
			m.screen.width = width
			m, _ = drive(t, m, press('c', tea.ModCtrl, ""))
			requireWholeDockPhrases(t, m, narrowHint)
		})
	}
}

func TestLiveRowActivityFitsFreeText(t *testing.T) {
	t.Parallel()
	for _, width := range []int{40, 60, 80, 100} {
		t.Run(fmt.Sprintf("%dcols", width), func(t *testing.T) {
			t.Parallel()
			m := narrowRunningModel(t, width)
			m.thread.state = stateAwaitingApproval
			requireWholeDockPhrases(t, m, "Needs approval")
			if got := strings.Count(stripANSI(m.liveRow()), "Waiting"); got != 1 {
				t.Fatalf("live row at %d columns repeats Waiting %d times: %q", width, got, m.liveRow())
			}
		})
	}
}

func TestLiveRowNoticeFitsFreeText(t *testing.T) {
	t.Parallel()
	for _, row := range []struct {
		width     int
		committed bool
	}{
		{40, true},
		{100, false},
	} {
		t.Run(fmt.Sprintf("%dcols", row.width), func(t *testing.T) {
			t.Parallel()
			m := narrowRunningModel(t, row.width)
			m.errorf("%s", narrowNotice)
			m.commitOverflowNotice()
			requireLiveWithinWidth(t, m)
			requireNoticeRows(t, m, row.committed)
		})
	}
	t.Run("60cols", func(t *testing.T) {
		t.Parallel()
		m := narrowRunningModel(t, 60)
		m.errorf("%s", narrowNotice)
		m.commitOverflowNotice()
		requireLiveWithinWidth(t, m)
		if len(m.out.entries) == 0 {
			requireWholeDockPhrases(t, m, narrowNotice)
			return
		}
		requireNoticeRows(t, m, true)
	})
}

func requireNoticeRows(t *testing.T, m model, committed bool) {
	t.Helper()
	want := 0
	if committed {
		want = 1
	}
	if len(m.out.entries) != want {
		t.Fatalf("committed rows at %d columns = %+v, want %d", m.screen.width, m.out.entries, want)
	}
	if committed && strings.Join(strings.Fields(plainRows(m.out.entries[0].text)), " ") != narrowNotice {
		t.Fatalf("committed notice = %q, want the full text %q", m.out.entries[0].text, narrowNotice)
	}
}

func TestLiveRowFailedNoticeTakesBlankElapsedCells(t *testing.T) {
	t.Parallel()
	for _, row := range []struct {
		width   int
		partial string
	}{
		{20, "stream"},
		{40, "stream reset by peer:"},
		{60, narrowNotice},
	} {
		t.Run(fmt.Sprintf("%dcols", row.width), func(t *testing.T) {
			t.Parallel()
			m := newTestModel(nil, Options{})
			m.screen.width = row.width
			m.thread.state = stateFailed
			m.errorf("%s", narrowNotice)
			requireWholeDockPhrases(t, m, row.partial)
		})
	}
}

func TestLiveRowKeepsFieldsThatShowTextBesideActivity(t *testing.T) {
	t.Parallel()
	calls := narrowRunningModel(t, 100)
	calls.live.items = []liveItem{{ID: "c1", Type: "commandExecution", Command: "x", Target: "x", Status: "inProgress"}}
	for i := 2; i <= 3; i++ {
		calls.live.items = append(calls.live.items, liveItem{ID: fmt.Sprintf("c%d", i), Type: "commandExecution", Command: "x", Target: "x", Status: "inProgress"})
	}
	requireWholeDockPhrases(t, calls, "3 run", "Running x", narrowStopPhrase)
	plan := narrowRunningModel(t, 100)
	plan.live.plan = decoderPlan()
	requireWholeDockPhrases(t, plan, "1/3 plan", "Fix the decoder", narrowStopPhrase)
}

func TestLiveRowDropsQueuedThenPlanThenCallsInANarrowWindow(t *testing.T) {
	t.Parallel()
	fields := []string{"3 run", "1/3 plan", "1 queued"}
	for _, width := range []int{100, 80, 60, 40, 30, 24} {
		t.Run(fmt.Sprintf("%dcols", width), func(t *testing.T) {
			t.Parallel()
			m := narrowRunningModel(t, width)
			for i := 1; i <= 3; i++ {
				m.live.items = append(m.live.items, liveItem{ID: fmt.Sprintf("c%d", i), Type: "commandExecution", Command: "x", Target: "x", Status: "inProgress"})
			}
			m.live.plan = decoderPlan()
			m.queue = []followup{{text: "next"}}
			requireLiveWithinWidth(t, m)
			row := stripANSI(m.liveRow())
			shown := shownDockCounts(row, fields)
			requireDockCountDropOrder(t, width, fields, shown, row)
		})
	}
}

func shownDockCounts(row string, fields []string) []bool {
	shown := make([]bool, len(fields))
	for i, field := range fields {
		shown[i] = strings.Contains(row, field)
	}
	return shown
}

func requireDockCountDropOrder(t *testing.T, width int, fields []string, shown []bool, row string) {
	t.Helper()
	for i := 1; i < len(shown); i++ {
		if shown[i] && !shown[i-1] {
			t.Fatalf("live row at %d columns shows %q without %q: %q", width, fields[i], fields[i-1], row)
		}
	}
	if width >= 80 && slices.Contains(shown, false) {
		t.Fatalf("live row at %d columns drops a count field at roomy width: %q", width, row)
	}
	if width <= 24 && slices.Contains(shown, true) {
		t.Fatalf("live row at %d columns keeps a count field over the stop key: %q", width, row)
	}
}

func TestLiveRowMessageCoversCountFieldsToKeepItsCells(t *testing.T) {
	t.Parallel()
	for _, width := range []int{40, 60} {
		t.Run(fmt.Sprintf("%dcols", width), func(t *testing.T) {
			t.Parallel()
			m := narrowRetryModel(t, width)
			m.live.items = []liveItem{{ID: "c1", Type: "commandExecution", Command: "x", Target: "x", Status: "inProgress"}}
			m.live.plan = decoderPlan()
			m.queue = []followup{{text: "next"}}
			requireWholeDockPhrases(t, m, narrowRetryPhrase)
			if width == 40 && strings.Contains(stripANSI(m.liveRow()), "1/3 plan") {
				t.Fatalf("live row at 40 columns keeps the plan over the retry phrase: %q", m.liveRow())
			}
		})
	}
}

func TestLiveRowEveryMessageCoversThePlanAtForty(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		set     func(m *model)
		phrases []string
	}{
		{"countdown", func(m *model) {
			m.live.retryUntil = m.now().Add(124 * time.Second)
		}, []string{narrowRetryPhrase}},
		{"notice", func(m *model) { m.noticef("%s", narrowNotice) }, []string{"stream reset"}},
		{"approval on another window", func(m *model) {
			m.thread.state = stateAwaitingApproval
		}, []string{"Needs approval"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := narrowRunningModel(t, 40)
			m.live.plan = decoderPlan()
			tc.set(&m)
			requireLiveWithinWidth(t, m)
			requireWholeDockPhrases(t, m, tc.phrases...)
			if row := stripANSI(m.liveRow()); strings.Contains(row, "1/3 plan") {
				t.Fatalf("live row keeps the plan under the %s: %q", tc.name, row)
			}
		})
	}
}

func TestLiveRowSettingsErrorCoversThePlanAtForty(t *testing.T) {
	t.Parallel()
	m := openSettingsPanel(t, newTestModel(new(failingSaveCaller), Options{}), "ask")
	m.screen.width = 40
	m.live.plan = decoderPlan()
	m.settings.saveErr = narrowNotice
	requireLiveWithinWidth(t, m)
	requireWholeDockPhrases(t, m, "stream reset by peer:")
	if row := stripANSI(m.liveRow()); strings.Contains(row, "1/3 plan") {
		t.Fatalf("live row keeps the plan under the settings error: %q", row)
	}
}

func TestLiveRowDecisionReservesTwentyTwoCells(t *testing.T) {
	t.Parallel()
	m := narrowRunningModel(t, 40)
	m.thread.state = stateAwaitingApproval
	m.live.items = []liveItem{{ID: "c1", Type: "commandExecution", Command: "x", Target: "x", Status: "inProgress"}}
	m.live.plan = decoderPlan()
	m.queue = []followup{{text: "next"}}
	row := liveRowText(m)
	if !strings.Contains(row, "Needs approval") || strings.Contains(row, "1 run") || strings.Contains(row, "1/3 plan") || strings.Contains(row, "1 queued") {
		t.Fatalf("decision did not displace count fields at 40 columns: %q", row)
	}
}

func TestLiveRowClipsRequiredDecisionAtNarrowWidths(t *testing.T) {
	t.Parallel()
	for _, width := range []int{12, 13, 14} {
		m := narrowRunningModel(t, width)
		m.thread.state = stateAwaitingInput
		row := liveRowText(m)
		if want := strings.Repeat(".", width-11); !strings.HasSuffix(row, want) || strings.Count(row, ".") != len(want) {
			t.Errorf("decision at %d columns = %q, want clipping indicator %q", width, row, want)
		}
	}
}

func TestLiveRowQuestionWaitCoversThePlanAtForty(t *testing.T) {
	t.Parallel()
	m, _ := openQuestion(t, questionParamsJSON)
	m.screen.width = 40
	m.live.plan = decoderPlan()
	requireLiveWithinWidth(t, m)
	requireWholeDockPhrases(t, m, "Needs an answer")
	row := stripANSI(m.liveRow())
	if got := strings.Count(row, "Waiting"); got != 1 {
		t.Fatalf("live row repeats Waiting %d times: %q", got, row)
	}
	if strings.Contains(row, "1/3 plan") {
		t.Fatalf("live row keeps the plan under the question wait: %q", row)
	}
}

func TestLiveRowKeyHintCoversTheHeadBelowFortyColumns(t *testing.T) {
	t.Parallel()
	const hint = "Esc again to interrupt"
	for _, width := range []int{39, 40, 41} {
		t.Run(fmt.Sprintf("%dcols", width), func(t *testing.T) {
			t.Parallel()
			m := narrowRunningModel(t, width)
			m.setHint(hint, "interrupt")
			requireWholeDockPhrases(t, m, hint)
		})
	}
	m := narrowRunningModel(t, 20)
	m.setHint(hint, "interrupt")
	requireLiveWithinWidth(t, m)
}

func TestLiveRowClipsActivityBeforeRunningTag(t *testing.T) {
	t.Parallel()
	m := narrowRunningModel(t, 40)
	m.live.items = []liveItem{{ID: "c1", Type: "commandExecution", Command: "go test ./...", Target: "go test ./...", Status: "inProgress"}}
	row := liveRowText(m)
	if !strings.Contains(row, "Working Running go t... Esc Esc stops") {
		t.Fatalf("clipped activity lost the state or stop cue: %q", row)
	}
}

func TestLiveRowDiagnosticPriorityAtRoomyWidth(t *testing.T) {
	t.Parallel()
	m := narrowRunningModel(t, 120)
	m.thread.candyFails = 3
	requireWholeDockPhrases(t, m, "Stuck · 3 fails", narrowStopPhrase)
	requireAbsentDockPhrases(t, m, "High context")
	m, _ = drive(t, m, newNotification("thread/tokenUsage/updated", []byte(`{"threadId":"t1","turnId":"turn-1","tokenUsage":{"last":{"inputTokens":170000,"totalTokens":170000},"total":{"totalTokens":170000},"modelContextWindow":200000}}`)))
	requireWholeDockPhrases(t, m, "High context · 85%+")
	requireAbsentDockPhrases(t, m, "Stuck · 3 fails")
	m.screen.width = 80
	m.noticef("%s", narrowNotice)
	requireWholeDockPhrases(t, m, "High context · 85%+", "stream reset", narrowStopPhrase)
	narrow := narrowRunningModel(t, 40)
	narrow.thread.candyFails = 3
	requireWholeDockPhrases(t, narrow, narrowStopPhrase)
}

func TestNoticeCommitFollowsTheLiveRowLayout(t *testing.T) {
	t.Parallel()
	long := narrowRunningModel(t, 40)
	long.live.plan = decoderPlan()
	long.errorf("%s", narrowNotice)
	long.commitOverflowNotice()
	requireNoticeRows(t, long, true)
	short := narrowRunningModel(t, 100)
	short.errorf("brief note")
	short.commitOverflowNotice()
	requireNoticeRowsFor(t, short, false)
}

func requireNoticeRowsFor(t *testing.T, m model, committed bool) {
	t.Helper()
	if got := len(m.out.entries) == 1; got != committed {
		t.Fatalf("committed rows = %+v, want committed = %v", m.out.entries, committed)
	}
}

func TestCutTextBelowThreeCellsOmitsFragment(t *testing.T) {
	t.Parallel()
	screen := screenState{method: ansi.GraphemeWidth}
	for _, tc := range []struct {
		text string
		n    int
		want string
	}{
		{"ab", 2, "ab"},
		{"a", 1, "a"},
		{"한", 2, "한"},
		{"a.", 2, "a."},
		{"abc", 2, ""},
		{"ab", 1, ""},
		{"한글", 2, ""},
		{"abc", 0, ""},
		{"", 2, ""},
		{"abcdef", 5, "ab..."},
		{"abc", 3, "abc"},
	} {
		if got := screen.cutText(tc.text, tc.n, false); got != tc.want {
			t.Errorf("cutText(%q, %d) = %q, want %q", tc.text, tc.n, got, tc.want)
		}
	}
}
