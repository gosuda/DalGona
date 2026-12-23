package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

func (h *harness) breakJournal(id string) func() {
	h.t.Helper()
	path, err := filepath.EvalSymlinks(filepath.Join(h.home, "sessions", id, "journal.jsonl"))
	if err != nil {
		h.t.Fatal(err)
	}
	writer := writingDescriptor(h.t, path)
	saved, err := unix.Dup(writer)
	if err != nil {
		h.t.Fatal(err)
	}
	readOnly, err := os.Open(path)
	if err != nil {
		h.t.Fatal(err)
	}
	if err := unix.Dup3(int(readOnly.Fd()), writer, unix.O_CLOEXEC); err != nil {
		h.t.Fatal(err)
	}
	return func() {
		h.t.Helper()
		if err := unix.Dup3(saved, writer, unix.O_CLOEXEC); err != nil {
			h.t.Fatal(err)
		}
		if err := unix.Close(saved); err != nil {
			h.t.Fatal(err)
		}
		if err := readOnly.Close(); err != nil {
			h.t.Fatal(err)
		}
	}
}

func writingDescriptor(t *testing.T, path string) int {
	t.Helper()
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		fd, err := strconv.Atoi(entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		if target, err := os.Readlink(filepath.Join("/proc/self/fd", entry.Name())); err != nil || target != path {
			continue
		}
		if flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0); err == nil && flags&unix.O_ACCMODE == unix.O_WRONLY {
			return fd
		}
	}
	t.Fatalf("no writing descriptor for %s", path)
	return 0
}

func warnings(updates <-chan Update) []string {
	var out []string
	for {
		select {
		case update := <-updates:
			if update.Kind == UpdateWarning {
				out = append(out, update.Warning)
			}
		default:
			return out
		}
	}
}

func requireJournalError(t *testing.T, step string, err error) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "journal:") {
		t.Fatalf("%s error = %v, want the journal error", step, err)
	}
}

type unwrittenTurn struct {
	h      *harness
	thread *Thread
	turnID string
	repair func()
}

func interruptOnBrokenJournal(t *testing.T) unwrittenTurn {
	t.Helper()
	h, thread := startedProbes(t, newEndingProbe("one", tool.ClassRead))
	status, err := thread.Status()
	if err != nil {
		t.Fatal(err)
	}
	stuck := unwrittenTurn{h: h, thread: thread, turnID: status.Turn, repair: h.breakJournal(thread.ID())}
	requireJournalError(t, "interrupt", thread.InterruptTurn(t.Context(), status.Turn))
	h.waitIdle(thread)
	return stuck
}

func (u unwrittenTurn) endings() []string {
	var out []string
	for _, item := range u.h.events(u.thread.ID()) {
		if ended, ok := item.Event.(event.TurnCompleted); ok && ended.TurnID == u.turnID {
			out = append(out, ended.Status)
		}
	}
	return out
}

func (u unwrittenTurn) requireEnded(t *testing.T) {
	t.Helper()
	requireDecisionFirst(t, u.h.events(u.thread.ID()))
	if got := u.endings(); len(got) != 1 || got[0] != statusInterrupted {
		t.Fatalf("endings = %v, events = %v", got, u.h.types(u.thread.ID()))
	}
}

func TestUnwrittenDecisionReachesTheUserAndRefusesNewTurns(t *testing.T) {
	h, thread := startedProbes(t, newEndingProbe("one", tool.ClassRead))
	status, err := thread.Status()
	if err != nil {
		t.Fatal(err)
	}
	updates := thread.Subscribe()
	defer thread.Unsubscribe(updates)
	repair := h.breakJournal(thread.ID())
	requireJournalError(t, "interrupt", thread.InterruptTurn(t.Context(), status.Turn))
	h.waitIdle(thread)
	if got := warnings(updates); len(got) != 1 || !strings.Contains(got[0], "journal:") {
		t.Fatalf("warnings = %q, want the journal error once", got)
	}
	requireJournalError(t, "submit", thread.Submit(t.Context(), Input{Kind: InputPrompt, Text: "refused"}))
	requireJournalError(t, "steer", thread.Submit(t.Context(), Input{Kind: InputSteer, Text: "refused"}))
	requireJournalError(t, "external turn", thread.RunExternalTurn(t.Context(), "refused", func(context.Context) error { return nil }))
	repair()
	h.submit(thread, "again")
	h.waitIdle(thread)
	events := h.events(thread.ID())
	requireDecisionFirst(t, events)
	if countType(events, "turn.completed") != 2 || lastTurn(events).Status != statusCompleted {
		t.Fatalf("events = %v, last turn = %+v", h.types(thread.ID()), lastTurn(events))
	}
}

func TestReadsDoNotWriteThePendingEnd(t *testing.T) {
	stuck := interruptOnBrokenJournal(t)
	stuck.repair()
	for range 100 {
		if _, err := stuck.thread.Status(); err != nil {
			t.Fatal(err)
		}
		if _, _, err := stuck.thread.Records(); err != nil {
			t.Fatal(err)
		}
	}
	if got := stuck.endings(); len(got) != 0 {
		t.Fatalf("reads wrote the end: %v", got)
	}
}

func TestInterruptAfterTheJournalRecoversWritesThePendingEnd(t *testing.T) {
	stuck := interruptOnBrokenJournal(t)
	stuck.repair()
	if err := stuck.thread.InterruptTurn(t.Context(), stuck.turnID); err != nil {
		t.Fatal(err)
	}
	stuck.requireEnded(t)
}

func TestCloseWritesThePendingEnd(t *testing.T) {
	stuck := interruptOnBrokenJournal(t)
	stuck.repair()
	if err := stuck.h.host.Close(); err != nil {
		t.Fatal(err)
	}
	stuck.requireEnded(t)
}

func spawnedChild(t *testing.T, events []event.Seqd) string {
	t.Helper()
	for _, item := range events {
		if spawned, ok := item.Event.(event.ChildSpawned); ok {
			return spawned.ChildID
		}
	}
	t.Fatalf("no child was spawned: %v", unwrapped(events))
	return ""
}

func TestParentTakesAChildEndThatCannotBeWrittenAsItsResult(t *testing.T) {
	h := newHarness(t, withApproval(config.ApprovalYolo))
	gate := make(chan struct{})
	script := newChildScript(map[string][]response{"child a": {{gate: gate, body: sseText("child text")}}})
	h.model.route = script.route
	h.model.push(calls(call{id: "ta", name: "task", args: `{"prompt":"child a"}`}), text("parent done"))
	parent := h.start()
	h.submit(parent, "spawn")
	h.waitRequests(2)
	repair := h.breakJournal(spawnedChild(t, h.events(parent.ID())))
	defer repair()
	close(gate)
	h.waitIdle(parent)
	got := completedOutputs(h.events(parent.ID()))["ta"]
	tries := strings.Count(h.logs.String(), "the end of the turn")
	if got.OK || !strings.Contains(got.Output, "journal:") || tries > 3 {
		t.Fatalf("task result = %+v, attempts to write the child end = %d, want at most 3", got, tries)
	}
}

func (h *harness) requireLogged(text, thread string) {
	h.t.Helper()
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if strings.Contains(h.logs.String(), text) {
			return
		}
	}
	h.t.Fatalf("log has no %q; events: %v", text, h.types(thread))
}

func TestParentReportHealsAChildEndAfterTheDiskRecovers(t *testing.T) {
	h := newHarness(t, withApproval(config.ApprovalYolo))
	gate := make(chan struct{})
	script := newChildScript(map[string][]response{"child a": {{gate: gate, body: sseText("child text")}}})
	h.model.route = script.route
	h.model.push(calls(call{id: "ta", name: "task", args: `{"prompt":"child a"}`}), text("parent done"))
	parent := h.start()
	h.submit(parent, "spawn")
	h.waitRequests(2)
	child := spawnedChild(t, h.events(parent.ID()))
	atEnd, releaseEnd := pauseBeforeChildEnd(t, h, child)
	close(gate)
	<-atEnd
	repair := h.breakJournal(child)
	releaseEnd()
	h.requireLogged("the end of the turn", child)
	repair()
	thread, err := h.host.Resume(t.Context(), child)
	if err != nil {
		t.Fatal(err)
	}
	h.waitIdle(thread)
	text, _, err := parent.ChildOutput(t.Context(), child)
	if err != nil || lastTurn(h.events(child)).Status != statusCompleted || text != "child text" {
		t.Fatalf("child output = %q, error = %v, child turn = %+v", text, err, lastTurn(h.events(child)))
	}
}

func pauseBeforeChildEnd(t *testing.T, h *harness, child string) (chan struct{}, func()) {
	t.Helper()
	childThread, err := h.host.Resume(t.Context(), child)
	if err != nil {
		t.Fatal(err)
	}
	atEnd := make(chan struct{}, 1)
	release := make(chan struct{})
	err = childThread.SetBoundaryHook(func(b Boundary) Wait {
		if b.Kind != BoundaryAgentEnd {
			return nil
		}
		atEnd <- struct{}{}
		return func(ctx context.Context) error {
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	return atEnd, func() { close(release) }
}

func TestChildOutputAndStopDoNotWaitForAnEndThatCannotBeWritten(t *testing.T) {
	stuck := interruptOnBrokenJournal(t)
	parent := stuck.h.start()
	ctx, cancel := context.WithTimeoutCause(t.Context(), 5*time.Second, errors.New("child output waited for the turn"))
	defer cancel()
	_, err := parent.ChildText(ctx, stuck.thread.ID())
	requireJournalError(t, "child output", err)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		parent.StopChild(stuck.thread.ID())
	}()
	select {
	case <-stopped:
	case <-time.After(8 * time.Second):
		t.Error("stopping the child waited for a turn that cannot end")
		<-stopped
	}
}
