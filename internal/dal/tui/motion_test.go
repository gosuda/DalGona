package tui

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
)

func TestRetryWaitShowsCountdownAndEscStops(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m.conn.clock = func() time.Time { return now }
	m.screen.width = 120
	m, _ = drive(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}`)))
	m, _ = drive(t, m, newNotification("dalgona/retry/wait", []byte(`{"threadId":"t1","turnId":"turn-1","remainingMs":125000}`)))
	want := "Esc stops · retry in 2m 05s"
	if !strings.Contains(stripANSI(m.liveRow()), want) {
		t.Fatalf("retry wait row = %q, want %q", m.liveRow(), want)
	}
	dock := stripANSI(dockText(m))
	if strings.Contains(dock, "Esc Esc") || strings.Contains(dock, "rate limited") || strings.Contains(dock, "Verified") {
		t.Fatalf("dock during a retry wait = %q, want no duplicated Esc hint, rate-limited text, or Verified text", dock)
	}
	if strings.Count(dock, "Esc") != 1 {
		t.Fatalf("dock during a retry wait = %q, want exactly one Esc", dock)
	}
	m, command := drive(t, m, press(tea.KeyEscape, 0, ""))
	runCommand(t, m, command, "Esc did not send turn/interrupt")
	if last := caller.calls[len(caller.calls)-1]; last.method != "turn/interrupt" {
		t.Fatalf("Esc sent %q, want turn/interrupt", last.method)
	}
}

func TestRetryWaitCountdownShowsOverRetryNotice(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m.conn.clock = func() time.Time { return now }
	m.screen.width = 120
	m, _ = drive(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}`)))
	m, _ = drive(t, m, newNotification("error", []byte(`{"threadId":"t1","turnId":"turn-1","willRetry":true,"error":{"message":"model request failed (retry, status 429); retry 1 in 120000 ms"}}`)))
	if got := stripANSI(m.liveRow()); !strings.Contains(got, "model request failed (retry, status 429)") {
		t.Fatalf("live row with a retry notice and no wait = %q, want the retry notice", got)
	}
	m, _ = drive(t, m, newNotification("dalgona/retry/wait", []byte(`{"threadId":"t1","turnId":"turn-1","remainingMs":120000}`)))
	want := "Esc stops · retry in 2m 00s"
	if got := stripANSI(m.liveRow()); !strings.Contains(got, want) {
		t.Fatalf("live row during a retry wait = %q, want %q", got, want)
	}
	now = now.Add(126 * time.Second)
	if got := stripANSI(m.liveRow()); !strings.Contains(got, "Esc stops · retry in 0m 00s") {
		t.Fatalf("live row after the estimate passed = %q, want the zero countdown", got)
	}
	m = pressEscExpectInterrupt(t, m, caller)
	m, _ = drive(t, m, newNotification("dalgona/retry/wait", []byte(`{"threadId":"t1","turnId":"turn-1","remainingMs":0}`)))
	requireStoppingAfterZeroRetry(t, m)
	m, _ = drive(t, m, turnCompleted("interrupted"))
	requireStoppedLiveRow(t, m)
}

func pressEscExpectInterrupt(t *testing.T, m model, caller *fakeCaller) model {
	t.Helper()
	m, command := drive(t, m, press(tea.KeyEscape, 0, ""))
	runCommand(t, m, command, "Esc did not send turn/interrupt")
	if last := caller.calls[len(caller.calls)-1]; last.method != "turn/interrupt" {
		t.Fatalf("Esc sent %q, want turn/interrupt", last.method)
	}
	return m
}

func requireStoppingAfterZeroRetry(t *testing.T, m model) {
	t.Helper()
	got := stripANSI(m.liveRow())
	if strings.Contains(got, "rate limited") || strings.Contains(got, "Esc stops") || strings.Contains(got, "retry in") {
		t.Fatalf("live row after the zero report = %q, want no countdown", got)
	}
	if !strings.Contains(got, "Stopping") {
		t.Fatalf("live row after the zero report = %q, want the stopping row (pending interrupt survives the zero report)", got)
	}
	if dock := stripANSI(dockText(m)); strings.Contains(dock, "Esc Esc stops") {
		t.Fatalf("dock while stopping = %q, want no Esc Esc stops suffix", dock)
	}
}

func requireStoppedLiveRow(t *testing.T, m model) {
	t.Helper()
	got := stripANSI(m.liveRow())
	if !strings.Contains(got, "Stopped") || strings.Contains(got, "Stopping") {
		t.Fatalf("live row after the interrupted completion = %q, want Stopped and not Stopping", got)
	}
}

func TestExpiredAskDoesNotKeepAnIdleTerminalTicking(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		m := timedAskModel(t, &now)
		m.thread.id = "foreground"
		first, second := make(chan requestAnswer, 1), make(chan requestAnswer, 1)
		offer := questionRequest(first, askVerdicts)
		offer.receivedAt = now.Add(-298 * time.Second)
		m, start := drive(t, m, offer)
		askScreen(t, m, "0:01", "Remove the old format?")
		offer.requestID, offer.answer = "req-2", second
		offer.receivedAt = now.Add(-297 * time.Second)
		m, _ = drive(t, m, offer)
		now = now.Add(time.Second)
		m, remaining := drive(t, m, askClockTick(t, start))
		assertAskWaiting(t, m)
		now = now.Add(time.Second)
		m, next := drive(t, m, askClockTick(t, remaining))
		assertAskWaiting(t, m)
		assertQuestionUnsent(t, first)
		assertQuestionUnsent(t, second)
		if hasMsg[spinner.TickMsg](commandMsgs(next)) {
			t.Fatal("expired questions scheduled another tick while the foreground thread was idle")
		}
	})
}

func askClockTick(t *testing.T, cmd tea.Cmd) spinner.TickMsg {
	t.Helper()
	for _, msg := range commandMsgs(cmd) {
		if tick, ok := msg.(spinner.TickMsg); ok {
			return tick
		}
	}
	t.Fatal("the unexpired question did not schedule its countdown")
	return spinner.TickMsg{}
}

func TestTickRunsOnlyWhileLive(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	m := liveModel(t, &now)
	if !m.screen.ticking {
		t.Fatal("a running turn did not start the tick chain")
	}
	m, _ = drive(t, m, newNotification("turn/completed", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"completed"}}`)))
	m, command := drive(t, m, m.screen.spin.Tick())
	if command != nil || m.screen.ticking {
		t.Fatalf("tick after the turn ended: command %v, ticking %v", command, m.screen.ticking)
	}
}

func TestTickRunsInAwaitingInput(t *testing.T) {
	t.Parallel()
	for _, state := range []string{stateAwaitingInput, stateAwaitingApproval} {
		checkWaitingClock(t, state)
	}
}

func checkWaitingClock(t *testing.T, state string) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		m := runningModel(nil)
		m.thread.state = state
		m.thread.turnStartedAt = time.Now()
		cmd := m.scheduleTick()
		for _, env := range []tea.EnvMsg{nil, {"NO_MOTION=1"}, {"DAL_NO_MOTION=1"}} {
			m.applyEnvMsg(env)
			if m.scheduleTick() != nil {
				t.Fatalf("%s started a second clock for %v", state, env)
			}
			tick := motionTickAfter(t, cmd, time.Second)
			cmd = m.updateTick(tick)
			if cmd == nil || m.screen.spin.View() != "▪" {
				t.Fatalf("%s stopped the clock or animated its mark: %q", state, m.liveRow())
			}
			assertContains(t, stripANSI(m.liveRow()), "Waiting")
		}
	})
}

func TestNoMotionTicksOncePerSecond(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		env   tea.EnvMsg
		saved bool
	}{{"product", tea.EnvMsg{"DAL_NO_MOTION=0"}, false}, {"generic", tea.EnvMsg{"NO_MOTION=false"}, false}, {"both", tea.EnvMsg{"DAL_NO_MOTION=1", "NO_MOTION=1"}, false}, {"saved", tea.EnvMsg{"DAL_NO_MOTION=", "NO_MOTION="}, true}, {"all", tea.EnvMsg{"NO_MOTION= ", "DAL_NO_MOTION=x"}, true}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				m := runningModel(nil)
				m.screen.width = 120
				m.thread.turnStartedAt = time.Now().Add(-12 * time.Second)
				m.live.retryUntil = time.Now().Add(125 * time.Second)
				m.applyEnvMsg(tc.env)
				m.applySettings(&settingsReply{Settings: []settingValue{{Key: "reduce_motion", Value: tc.saved}}})
				assertContains(t, stripANSI(m.liveRow()), "▪ Working", "12s", "2m 05s", "Esc stops · retry in 2m 05s")
				cmd := m.scheduleTick()
				for _, want := range []string{"retry in 2m 04s", "retry in 2m 03s"} {
					cmd = m.updateTick(motionTickAfter(t, cmd, time.Second))
					assertContains(t, stripANSI(m.liveRow()), "▪ Working", want, "Esc stops")
				}
				assertContains(t, stripANSI(m.liveRow()), "14s")
			})
		})
	}
}

func TestKeywordMarkStartsNoTick(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	for _, r := range "ultrathink" {
		m, _ = drive(t, m, press(r, 0, string(r)))
	}
	if m.screen.ticking {
		t.Fatal("typing a keyword started the tick chain")
	}
	if m.scheduleTick() != nil {
		t.Fatal("an idle model schedules a tick")
	}
}

func TestRetryCountdownRoundsUpToTheWholeSecond(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	m := newTestModel(new(fakeCaller), Options{})
	m.conn.clock = func() time.Time { return now }
	m.screen.width = 120
	m, _ = drive(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}`)))
	m, _ = drive(t, m, newNotification("dalgona/retry/wait", []byte(`{"threadId":"t1","turnId":"turn-1","remainingMs":120000}`)))
	steps := []struct {
		after time.Duration
		want  string
	}{
		{time.Millisecond, "2m 00s"},
		{time.Second, "1m 59s"},
		{118 * time.Second, "0m 01s"},
		{998 * time.Millisecond, "0m 01s"},
		{time.Millisecond - time.Nanosecond, "0m 01s"},
		{time.Nanosecond, "0m 00s"},
	}
	for _, step := range steps {
		now = now.Add(step.after)
		want := "Esc stops · retry in " + step.want
		if got := stripANSI(m.liveRow()); !strings.Contains(got, want) {
			t.Fatalf("live row %v before the retry = %q, want %q", m.live.retryUntil.Sub(now), got, want)
		}
	}
}

func retryActiveModel(t *testing.T, width int) model {
	t.Helper()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	m := newTestModel(new(fakeCaller), Options{})
	m.conn.clock = func() time.Time { return now }
	m.screen.width = width
	m, _ = drive(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}`)))
	m, _ = drive(t, m, newNotification("turn/plan/updated", []byte(`{"threadId":"t1","turnId":"turn-1","explanation":"Running checks","plan":[{"step":"Run the test suite","status":"inProgress"},{"step":"Report the result","status":"pending"}]}`)))
	m, _ = drive(t, m, newNotification("item/started", []byte(`{"threadId":"t1","turnId":"turn-1","item":{"id":"item-1","type":"commandExecution","command":"go test ./...","status":"inProgress"}}`)))
	m, _ = drive(t, m, newNotification("dalgona/retry/wait", []byte(`{"threadId":"t1","turnId":"turn-1","remainingMs":108000}`)))
	return m
}

func TestRetryWaitWholeAtNarrowWidths(t *testing.T) {
	t.Parallel()
	for _, width := range []int{40, 60, 100} {
		m := retryActiveModel(t, width)
		dock := stripANSI(dockText(m))
		if !strings.Contains(dock, "Esc stops · retry in 1m 48s") {
			t.Fatalf("width %d: dock = %q, want %q", width, dock, "Esc stops · retry in 1m 48s")
		}
		if strings.Count(dock, "Esc") != 1 {
			t.Fatalf("width %d: dock = %q, want exactly one Esc", width, dock)
		}
		if strings.Contains(dock, "Esc Esc") {
			t.Fatalf("width %d: dock = %q, want no duplicated Esc hint", width, dock)
		}
		if strings.Contains(dock, "Verified") {
			t.Fatalf("width %d: dock = %q, want no Verified text", width, dock)
		}
		if got := cellCount(m, stripANSI(m.liveRow())); got > width-1 {
			t.Fatalf("width %d: live row = %q (%d cells), want at most %d cells", width, m.liveRow(), got, width-1)
		}
	}
}

func TestStopHintHiddenWhilePanelOwnsEsc(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m.screen.width = 120
	m.screen.height = 30
	m, _ = drive(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}`)))
	assertContains(t, stripANSI(dockText(m)), "Esc Esc stops")
	m.openSettings()
	if dock := stripANSI(dockText(m)); strings.Contains(dock, "Esc Esc stops") {
		t.Fatalf("dock with Settings open = %q, want no Esc Esc stops hint", dock)
	}
	caller.calls = nil
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if len(caller.calls) != 0 {
		t.Fatalf("Esc closing Settings sent %v, want no RPC call", caller.calls)
	}
	if got := stripANSI(m.liveRow()); !strings.Contains(got, "Working") || strings.Contains(got, "Stopping") {
		t.Fatalf("live row after Esc closed Settings = %q, want Working with no pending interrupt", got)
	}
	assertContains(t, stripANSI(dockText(m)), "Esc Esc stops")
}
