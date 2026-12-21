package tui

import (
	"slices"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

func TestStalePrintedAckAfterRecoveredStallKeepsNewerPrintInFlight(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	m := newTestModel(nil, Options{})
	m.conn.clock = func() time.Time { return now }
	m = rawUpdate(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m = rawUpdate(t, m, settledMsg{n: m.out.settleN})

	m.queueRows([]string{"row a"})
	m = rawUpdate(t, m, flushMsg{})
	if !m.out.printing || !m.watchdog.printArmed {
		t.Fatalf("print A did not start: printing=%v armed=%v", m.out.printing, m.watchdog.printArmed)
	}
	staleAck := printedMsg{prints: m.anchorState().prints}

	m.queueRows([]string{"row b"})
	now = now.Add(uiStallTimeout)
	m, inFlight := recoverStalledPrint(t, m, staleAck)
	gen := m.watchdog.printGen

	m.queueRows([]string{"row c"})
	m = rawUpdate(t, m, staleAck)
	checkStaleAckKeptPrintInFlight(t, m, gen, inFlight)

	m = rawUpdate(t, m, printedMsg{prints: inFlight})
	if got := m.anchorState().prints; got == inFlight && m.out.printing {
		t.Fatalf("ack for print B did not release it: printing=%v prints=%d", m.out.printing, got)
	}
}

func recoverStalledPrint(t *testing.T, m model, staleAck printedMsg) (model, uint64) {
	t.Helper()
	m = rawUpdate(t, m, uiStallCheckMsg{kind: stallPrint, gen: m.watchdog.printGen})
	if m.watchdog.stalls != 1 || !m.out.printing || !m.watchdog.printArmed {
		t.Fatalf("recovery did not start print B: stalls=%d printing=%v armed=%v", m.watchdog.stalls, m.out.printing, m.watchdog.printArmed)
	}
	inFlight := m.anchorState().prints
	if inFlight != staleAck.prints+1 {
		t.Fatalf("prints = %d after recovery, want %d", inFlight, staleAck.prints+1)
	}
	return m, inFlight
}

func checkStaleAckKeptPrintInFlight(t *testing.T, m model, gen, inFlight uint64) {
	t.Helper()
	if !m.out.printing || !m.watchdog.printArmed || m.watchdog.printGen != gen {
		t.Fatalf("stale ack for print A disarmed print B: printing=%v armed=%v gen=%d want %d", m.out.printing, m.watchdog.printArmed, m.watchdog.printGen, gen)
	}
	if got := m.anchorState().prints; got != inFlight {
		t.Fatalf("stale ack started print C while B was in flight: prints=%d want %d", got, inFlight)
	}
	if !slices.Contains(pendingText(m.out.pending), "row c") {
		t.Fatalf("row c left the queue while print B was in flight: pending=%q", pendingText(m.out.pending))
	}
}
