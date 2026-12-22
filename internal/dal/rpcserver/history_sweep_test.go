package rpcserver

import (
	"fmt"
	"testing"
	"time"
)

func TestHistoryDaemonCapRetiresIdleHandlesOfOtherConnections(t *testing.T) {
	base := daemonHistories.Load()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	free := daemonSnapshots - int(base)
	tables := make([]*historyTable, (free+connectionSnapshots-1)/connectionSnapshots)
	for i := range tables {
		tables[i] = newHistoryTable()
		t.Cleanup(tables[i].closeAll)
	}
	acc := &accumulator{threadID: "thread"}
	for i := range free {
		pinned, freezeErr := acc.freeze()
		if freezeErr != nil {
			t.Fatal(freezeErr)
		}
		snap := &historySnapshot{id: fmt.Sprint("h", i), threadID: "thread", expires: start.Add(historyLifetime), active: []frozenItem{{id: "c1", content: pinned}}}
		if pubErr := tables[i/connectionSnapshots].publish(snap, "", start); pubErr != nil {
			t.Fatalf("publish h%d: %v", i, pubErr)
		}
	}
	fresh := newHistoryTable()
	t.Cleanup(fresh.closeAll)
	later := start.Add(historyLifetime + time.Second)
	next := &historySnapshot{id: "next", threadID: "thread", expires: later.Add(historyLifetime)}
	if err := fresh.publish(next, "", later); err != nil {
		t.Fatalf("open after every other handle idled past its lifetime: %v", err)
	}
	if got := daemonHistories.Load(); got != base+1 {
		t.Fatalf("the daemon holds %d snapshots, want %d", got, base+1)
	}
	if tables[0].held != 0 {
		t.Fatalf("the idle connection still holds %d snapshots", tables[0].held)
	}
	acc.mu.Lock()
	pins := acc.pins
	acc.mu.Unlock()
	if pins != 0 {
		t.Fatalf("the expired snapshots still pin their active content %d times", pins)
	}
}
