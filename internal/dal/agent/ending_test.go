package agent

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/tool"
	model "github.com/gosuda/dalgona/llm"
)

type endingProbe struct {
	name    string
	class   tool.Class
	runs    *atomic.Int64
	started chan struct{}
}

func (p endingProbe) Spec() tool.Spec {
	return tool.Spec{Name: p.name, Description: "waits for the end of the turn", Schema: jsontext.Value(`{"type":"object"}`)}
}

func (p endingProbe) Class() tool.Class { return p.class }

func (p endingProbe) Run(ctx context.Context, _ tool.Call, _ tool.Env) (tool.Result, error) {
	p.runs.Add(1)
	p.started <- struct{}{}
	<-ctx.Done()
	return tool.Result{}, context.Cause(ctx)
}

func newEndingProbe(name string, class tool.Class) endingProbe {
	return endingProbe{name: name, class: class, runs: &atomic.Int64{}, started: make(chan struct{}, 4)}
}

func withTools(tools ...tool.Tool) func(*harness) {
	return func(h *harness) { h.extraTools = tools }
}

func withBrokenProvider(h *harness) {
	h.cfg.Providers = func(RetryFunc) (*model.Registry, error) { return nil, errors.New("provider configuration is invalid") }
}

func (h *harness) restartEnding() []event.Seqd {
	h.t.Helper()
	host := h.newHost()
	if err := host.Recover(h.t.Context()); err != nil {
		h.t.Fatal(err)
	}
	thread, err := host.Resume(h.t.Context(), crashSession)
	if err != nil {
		h.t.Fatal(err)
	}
	h.waitIdle(thread)
	if err := host.Close(); err != nil {
		h.t.Fatal(err)
	}
	return h.events(crashSession)
}

func (h *harness) reopenTwice() []event.Seqd {
	h.t.Helper()
	first := h.restartEnding()
	second := h.restartEnding()
	if len(second) != len(first) {
		h.t.Fatalf("second restart appended: %v", h.types(crashSession))
	}
	return second
}

func unwrapped(events []event.Seqd) []event.Event {
	out := make([]event.Event, len(events))
	for i, item := range events {
		out[i] = item.Event
	}
	return out
}

func endingIndex(events []event.Seqd) int {
	return slices.IndexFunc(events, func(item event.Seqd) bool {
		_, ok := item.Event.(event.TurnEnding)
		return ok
	})
}

func settles(item event.Event) bool {
	switch value := item.(type) {
	case event.ApprovalResolved:
		return value.Decision == "cancel"
	case event.ToolCompleted, event.ScriptCompleted, event.TurnCompleted:
		return true
	}
	return false
}

func requireDecisionFirst(t *testing.T, events []event.Seqd) (int, int) {
	t.Helper()
	decision := endingIndex(events)
	if decision < 0 {
		t.Fatalf("no decision journaled: %v", unwrapped(events))
	}
	for _, item := range events[:decision] {
		if settles(item.Event) {
			t.Fatalf("%s %+v was journaled before the decision", item.Event.Type(), item.Event)
		}
	}
	end := slices.IndexFunc(events, func(item event.Seqd) bool {
		_, ok := item.Event.(event.TurnCompleted)
		return ok
	})
	if end < 0 {
		t.Fatalf("turn did not end: %v", unwrapped(events))
	}
	return decision, end
}

func requireOnlySettlement(t *testing.T, all []event.Seqd, from int) {
	t.Helper()
	ran := make(map[string]bool)
	for _, item := range all {
		if started, ok := item.Event.(event.ToolStarted); ok {
			ran[started.CallID] = true
		}
	}
	for _, item := range all[from:] {
		completed, ok := item.Event.(event.ToolCompleted)
		_, ending := item.Event.(event.TurnEnding)
		if !ok && !ending && !settles(item.Event) {
			t.Fatalf("recovery appended %s %+v", item.Event.Type(), item.Event)
		}
		if ok {
			requireSettled(t, completed, ran[completed.CallID])
		}
	}
}

func requireSettled(t *testing.T, completed event.ToolCompleted, ran bool) {
	t.Helper()
	unknown := completed.Recovered == recoveredStopped
	if !unknown && (ran || completed.Recovered != "skipped") {
		t.Fatalf("call that ran=%v was settled as %+v", ran, completed)
	}
}

type endedTurn struct {
	live    *harness
	session string
	history []event.Event
}

func (e endedTurn) requireStaysEnded(t *testing.T, configure ...func(*harness)) event.TurnCompleted {
	t.Helper()
	events := e.live.events(e.session)
	decision, end := requireDecisionFirst(t, events)
	want, _ := events[end].Event.(event.TurnCompleted)
	for n := decision + 1; n <= end; n++ {
		t.Run("crash before "+events[n].Event.Type(), func(t *testing.T) {
			e.requireRecovery(t, events[1:n], want, configure...)
		})
	}
	return want
}

func (e endedTurn) requireRecovery(t *testing.T, prefix []event.Seqd, want event.TurnCompleted, configure ...func(*harness)) {
	t.Helper()
	h := newHarness(t, configure...)
	if err := os.CopyFS(filepath.Join(h.home, "blobs"), os.DirFS(filepath.Join(e.live.home, "blobs"))); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	seeded := unwrapped(prefix)
	started := slices.IndexFunc(seeded, func(item event.Event) bool {
		_, ok := item.(event.TurnStarted)
		return ok
	})
	seeded = slices.Insert(seeded, started+1, e.history...)
	h.seed(seeded...)
	after := h.reopenTwice()
	turn := lastTurn(after)
	if turn.Status != want.Status || turn.Error != want.Error || turn.Operation != want.Operation || h.model.count() != 0 {
		t.Fatalf("turn = %+v, model requests = %d, want %+v and none", turn, h.model.count(), want)
	}
	requireOnlySettlement(t, after, len(seeded)+1)
}

func requireNoRuns(t *testing.T, probes []endingProbe, before int64) {
	t.Helper()
	var after int64
	for _, probe := range probes {
		after += probe.runs.Load()
	}
	if after != before {
		t.Fatalf("tool runs during recovery = %d, want 0", after-before)
	}
}

func startedProbes(t *testing.T, probes ...endingProbe) (*harness, *Thread) {
	t.Helper()
	tools := make([]tool.Tool, len(probes))
	requested := make([]call, len(probes))
	for i, probe := range probes {
		tools[i] = probe
		requested[i] = call{id: "c" + probe.name, name: probe.name, args: `{}`}
	}
	h := newHarness(t, withApproval(config.ApprovalYolo), withTools(tools...))
	h.model.push(calls(requested...), text("unused"))
	thread := h.start()
	h.submit(thread, "wait")
	for _, probe := range probes {
		<-probe.started
	}
	return h, thread
}

func testEndingDuringCalls(t *testing.T, stop func(*harness, *Thread), history []event.Event, names ...string) {
	t.Helper()
	probes := make([]endingProbe, len(names))
	tools := make([]tool.Tool, len(names))
	for i, name := range names {
		probes[i] = newEndingProbe(name, tool.ClassRead)
		tools[i] = probes[i]
	}
	h, thread := startedProbes(t, probes...)
	stop(h, thread)
	want := endedTurn{h, thread.ID(), history}.requireStaysEnded(t, withApproval(config.ApprovalYolo), withTools(tools...))
	if want.Status != statusInterrupted {
		t.Fatalf("live turn = %+v", want)
	}
	requireNoRuns(t, probes, int64(len(probes)))
}

func interruptAndWait(h *harness, thread *Thread) {
	thread.Interrupt()
	h.waitIdle(thread)
}

func TestInterruptDuringOneCallStaysInterrupted(t *testing.T) {
	testEndingDuringCalls(t, interruptAndWait, nil, "one")
}

func TestInterruptDuringParallelCallsStaysInterrupted(t *testing.T) {
	testEndingDuringCalls(t, interruptAndWait, nil, "left", "right")
}

func TestHostCloseDuringCallStaysInterrupted(t *testing.T) {
	testEndingDuringCalls(t, func(h *harness, _ *Thread) {
		if err := h.host.Close(); err != nil {
			h.t.Fatal(err)
		}
	}, nil, "one")
}

func TestEndingOutranksRecoveryAttemptLimit(t *testing.T) {
	probe := newEndingProbe("one", tool.ClassRead)
	h, thread := startedProbes(t, probe)
	interruptAndWait(h, thread)
	turnID := lastTurn(h.events(thread.ID())).TurnID
	history := make([]event.Event, maxRecoveryAttempts)
	for i := range history {
		history[i] = event.TurnRecovery{TurnID: turnID, Attempt: i + 1}
	}
	want := endedTurn{h, thread.ID(), history}.requireStaysEnded(t, withApproval(config.ApprovalYolo), withTools(probe))
	if want.Status != statusInterrupted {
		t.Fatalf("live turn = %+v", want)
	}
}

func testEndingAtApprovalPrompt(t *testing.T, stop func(*testing.T, *Thread, ApprovalPrompt)) {
	t.Helper()
	probe := newEndingProbe("remote", tool.ClassRemote)
	h := newHarness(t, withApproval(config.ApprovalAsk), withTools(probe))
	h.model.push(calls(call{id: "c1", name: "remote", args: `{}`}), text("unused"))
	thread := h.start()
	updates := thread.Subscribe()
	defer thread.Unsubscribe(updates)
	h.submit(thread, "ask me")
	for update := range updates {
		if update.Kind == UpdateApproval {
			stop(t, thread, update.Approval)
			break
		}
	}
	h.waitIdle(thread)
	want := endedTurn{live: h, session: thread.ID()}.requireStaysEnded(t, withApproval(config.ApprovalAsk), withTools(probe))
	if want.Status != statusInterrupted {
		t.Fatalf("live turn = %+v", want)
	}
	requireNoRuns(t, []endingProbe{probe}, 0)
}

func TestInterruptAtApprovalPromptStaysInterrupted(t *testing.T) {
	testEndingAtApprovalPrompt(t, func(_ *testing.T, thread *Thread, _ ApprovalPrompt) { thread.Interrupt() })
}

func TestCancelledApprovalStaysInterrupted(t *testing.T) {
	testEndingAtApprovalPrompt(t, func(t *testing.T, thread *Thread, prompt ApprovalPrompt) {
		if err := thread.Answer(prompt.RequestID, ReplyCancel); err != nil {
			t.Fatal(err)
		}
	})
}

func TestInterruptedExternalTurnIsNotResumed(t *testing.T) {
	var mu sync.Mutex
	var resumed []string
	h := newHarness(t, withResumer(&mu, &resumed))
	thread := h.start()
	sha, err := h.journal.PutBlob([]byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	running := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- thread.RunExternalTurn(t.Context(), externalPrompt+" flow", func(ctx context.Context) error {
			run := event.ScriptStarted{RunID: "run-1", Entry: "flow.star", SourceBlob: event.BlobRef{Blob: sha, Bytes: 1}, Args: jsontext.Value("null")}
			if err := thread.Append(ctx, run); err != nil {
				return err
			}
			close(running)
			<-ctx.Done()
			return context.Cause(ctx)
		})
	}()
	select {
	case <-running:
	case err := <-done:
		t.Fatalf("external turn ended before it ran: %v", err)
	}
	thread.Interrupt()
	if err := <-done; err == nil {
		t.Fatal("interrupted external turn returned no error")
	}
	h.waitIdle(thread)
	want := endedTurn{live: h, session: thread.ID()}.requireStaysEnded(t, withResumer(&mu, &resumed))
	mu.Lock()
	defer mu.Unlock()
	if want.Status != statusInterrupted || len(resumed) != 0 {
		t.Fatalf("live turn = %+v, resumed = %v", want, resumed)
	}
}

func TestInterruptedTurnSurvivesInvalidProvider(t *testing.T) {
	h := newHarness(t)
	gate := make(chan struct{})
	h.model.push(response{gate: gate, body: sseText("late")})
	thread := h.start()
	h.submit(thread, "wait for the model")
	h.waitRequests(1)
	interruptAndWait(h, thread)
	want := endedTurn{live: h, session: thread.ID()}.requireStaysEnded(t, withBrokenProvider)
	if want.Status != statusInterrupted {
		t.Fatalf("live turn = %+v", want)
	}
}

func TestFailedTurnSurvivesInvalidProvider(t *testing.T) {
	h := newHarness(t)
	h.model.push(response{status: 400, body: `{"error":{"message":"rejected request"}}`})
	thread := h.start()
	h.submit(thread, "fail")
	h.waitIdle(thread)
	want := endedTurn{live: h, session: thread.ID()}.requireStaysEnded(t, withBrokenProvider)
	if want.Status != statusFailed || !strings.Contains(want.Error, "rejected request") {
		t.Fatalf("live turn = %+v", want)
	}
}

func TestAbandonedTurnStaysAbandoned(t *testing.T) {
	probe := newEndingProbe("one", tool.ClassRead)
	h := newHarness(t, withTools(probe))
	h.seed(prefix(openTurn("read"), recoveryRecords(maxRecoveryAttempts), []event.Event{assistantCall("c1", "one", `{}`)})...)
	h.restartEnding()
	want := endedTurn{live: h, session: crashSession}.requireStaysEnded(t, withTools(probe))
	if want.Status != statusFailed || want.Error != recoveryGaveUp {
		t.Fatalf("live turn = %+v", want)
	}
	requireNoRuns(t, []endingProbe{probe}, 0)
}

func TestRefusedNestedEditStaysFailed(t *testing.T) {
	cell := newEndingProbe("cell", tool.ClassScript)
	h := newHarness(t, withTools(cell))
	h.write("b.txt", "b-new\n")
	h.write("c.txt", "c-foreign\n")
	damaged := h.fileChange("b.txt", "b-old\n", "b-new\n")
	deletePreImage(h, &damaged)
	edit := startedCall("c1/1", "patch", "edit", `{"changes":[]}`, damaged, h.fileChange("c.txt", "c-old\n", "c-new\n"))
	h.seed(prefix(openTurn("cell"), []event.Event{assistantCall("c1", "cell", `{}`)}, approved("c1", "script"),
		[]event.Event{startedCall("c1", "cell", "script", `{}`), edit})...)
	live := h.restartEnding()
	if turn := lastTurn(live); turn.Status != statusFailed || !strings.Contains(turn.Error, "pre-image of b.txt") {
		t.Fatalf("live turn = %+v", turn)
	}
	endedTurn{live: h, session: crashSession}.requireStaysEnded(t, withTools(cell))
	h.requireFiles(map[string]string{"b.txt": "b-new\n", "c.txt": "c-foreign\n"})
	requireNoRuns(t, []endingProbe{cell}, 0)
}

func committedJournal(t *testing.T, name string) []event.Event {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "ending", name+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var events []event.Event
	for line := range strings.Lines(string(data)) {
		var raw jsontext.Value
		if err := json.Unmarshal([]byte(line), &raw); err != nil {
			t.Fatal(err)
		}
		decoded, err := event.Decode(raw)
		if err != nil {
			t.Fatal(err)
		}
		events = append(events, decoded)
	}
	return events
}

func TestRecoverCommittedJournalThatWasEnding(t *testing.T) {
	t.Parallel()
	cases := map[string]event.TurnCompleted{
		"interrupted_in_flight":       {Status: statusInterrupted},
		"interrupted_at_prompt":       {Status: statusInterrupted},
		"interrupted_at_prompt_first": {Status: statusInterrupted},
		"cancelled_at_prompt_first":   {Status: statusInterrupted},
		"failed_refused_edit":         {Status: statusFailed, Error: failedBeforeRestart},
		"interrupted_call_recorded":   {Status: statusInterrupted},
		"interrupted_skipped_only":    {Status: statusInterrupted},
	}
	for name, want := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			seeded := committedJournal(t, name)
			h.seed(seeded...)
			after := h.reopenTwice()
			turn := lastTurn(after)
			if turn.Status != want.Status || turn.Error != want.Error || h.model.count() != 0 {
				t.Fatalf("turn = %+v, model requests = %d", turn, h.model.count())
			}
			requireDecisionFirst(t, after[len(seeded)+1:])
			requireOnlySettlement(t, after, len(seeded)+1)
		})
	}
}

func TestRecoverContinuesCommittedJournalWhenUnclear(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"continued_after_settlement", "rebooted_after_settlement", "interrupted_result_recorded"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, withApproval(config.ApprovalYolo))
			h.seed(committedJournal(t, name)...)
			turn := lastTurn(h.reopenTwice())
			if turn.Status != statusCompleted || h.model.count() != 1 {
				t.Fatalf("turn = %+v, model requests = %d", turn, h.model.count())
			}
		})
	}
}

func TestInterruptDuringRecoveryOutranksAttemptLimit(t *testing.T) {
	h := newHarness(t)
	gate := make(chan struct{})
	h.model.push(response{gate: gate, body: sseText("late")})
	h.seed(prefix(openTurn("go"), recoveryRecords(maxRecoveryAttempts-1))...)
	thread, err := h.host.Resume(t.Context(), crashSession)
	if err != nil {
		t.Fatal(err)
	}
	h.waitRequests(1)
	interruptAndWait(h, thread)
	want := endedTurn{live: h, session: crashSession}.requireStaysEnded(t)
	attempts := recoveryAttempts(h.events(crashSession), "t")
	if want.Status != statusInterrupted || !slices.Equal(attempts, []int{1, 2, 3}) {
		t.Fatalf("live turn = %+v, attempts = %v", want, attempts)
	}
}

type interruptingTurnEnd struct {
	baseExtension
	thread *Thread
}

func (e interruptingTurnEnd) TurnEnd(context.Context, string, string) error {
	e.thread.Interrupt()
	return nil
}

func TestInterruptAfterCompletionWasDecidedKeepsTheDecision(t *testing.T) {
	h := newHarness(t, func(h *harness) {
		h.cfg.Extension = func(thread *Thread) Extension { return interruptingTurnEnd{thread: thread} }
	})
	h.model.push(text("done"))
	thread := h.start()
	h.submit(thread, "finish")
	h.waitIdle(thread)
	events := h.events(thread.ID())
	if turn := lastTurn(events); turn.Status != statusCompleted || endingIndex(events) >= 0 {
		t.Fatalf("turn = %+v, events = %v", turn, h.types(thread.ID()))
	}
}

func TestInterruptReceiptSurvivesACrash(t *testing.T) {
	probe := newEndingProbe("one", tool.ClassRead)
	h, thread := startedProbes(t, probe)
	status, err := thread.Status()
	if err != nil {
		t.Fatal(err)
	}
	if err := thread.InterruptTurn(WithOperation(t.Context(), "op-interrupt"), status.Turn); err != nil {
		t.Fatal(err)
	}
	h.waitIdle(thread)
	want := endedTurn{live: h, session: thread.ID()}.requireStaysEnded(t, withApproval(config.ApprovalYolo), withTools(probe))
	if want.Operation != "op-interrupt" {
		t.Fatalf("live turn = %+v", want)
	}
}

func TestRecordedInterruptOutranksExternalSuccess(t *testing.T) {
	h := newHarness(t)
	thread := h.start()
	running := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- thread.RunExternalTurn(t.Context(), "external", func(ctx context.Context) error {
			close(running)
			<-ctx.Done()
			return nil
		})
	}()
	select {
	case <-running:
	case err := <-done:
		t.Fatalf("external turn ended before it ran: %v", err)
	}
	thread.Interrupt()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	h.waitIdle(thread)
	if turn := lastTurn(h.events(thread.ID())); turn.Status != statusInterrupted {
		t.Fatalf("turn = %+v", turn)
	}
}

func TestTurnEndedAtOpenStartsNoMailTurn(t *testing.T) {
	h := newHarness(t)
	h.seed(prefix(openTurn("go"), []event.Event{
		event.MailRunSet{Enabled: true},
		event.MailReceived{Message: peerMail(event.MailAddress{SessionID: crashSession, AgentID: "main"}, "5", 1000, 1, "after the stop")},
		event.TurnEnding{Pick: event.TurnEffort{TurnID: "t"}, Status: statusInterrupted},
	})...)
	thread, err := h.host.Resume(t.Context(), crashSession)
	if err != nil {
		t.Fatal(err)
	}
	mustRunMailTurn(t, thread)
	h.waitIdle(thread)
	if started := countType(h.events(crashSession), "turn.started"); started != 1 || h.model.count() != 0 {
		t.Fatalf("turn.started = %d, model requests = %d", started, h.model.count())
	}
}

func TestSettlementBeforeLaterProgressKeepsTheTurn(t *testing.T) {
	args := `{"path":"a.txt"}`
	skipped := event.ToolCompleted{CallID: "c1", Output: "skipped: the turn was interrupted", Recovered: "skipped"}
	two := assistantCall("c1", "read", args)
	two.ToolCalls = append(two.ToolCalls, event.ToolCall{ID: "c2", Name: "read", Args: jsontext.Value(args)})
	cases := map[string][]event.Event{
		"a later reply":        {assistantCall("c1", "read", args), skipped, assistantCall("c2", "read", args)},
		"a later started call": {two, skipped, startedCall("c2", "read", "read", args)},
	}
	for name, progress := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.model.push(text("done"))
			h.seed(prefix(openTurn("read"), progress)...)
			turn := lastTurn(h.restartEnding())
			if turn.Status != statusCompleted || h.model.count() != 1 {
				t.Fatalf("turn = %+v, model requests = %d", turn, h.model.count())
			}
		})
	}
}

func (h *harness) seedSession(id string, created event.SessionCreated, events ...event.Event) {
	h.t.Helper()
	created.ID, created.Cwd, created.Model = id, h.cwd, h.cfg.Config.Model
	created.Approval, created.Sandbox, created.Runner = string(h.cfg.Config.Approval), "off", "local"
	raws := make([][]byte, 0, len(events)+1)
	for _, item := range append([]event.Event{created}, events...) {
		raw, err := event.Encode(item)
		if err != nil {
			h.t.Fatal(err)
		}
		raws = append(raws, raw)
	}
	if _, err := h.journal.Append(h.t.Context(), id, raws...); err != nil {
		h.t.Fatal(err)
	}
}

func TestChildOfAnEndedParentTurnDoesNotContinue(t *testing.T) {
	h := newHarness(t)
	h.seed(prefix(openTurn("delegate"), []event.Event{
		assistantCall("c1", "task", `{}`), startedCall("c1", "task", "agent", `{}`),
		event.ChildSpawned{CallID: "c1", ChildID: "child", Runner: "local", Tools: []string{"read"}},
		event.TurnEnding{Pick: event.TurnEffort{TurnID: "t"}, Status: statusInterrupted},
	})...)
	h.seedSession("child", event.SessionCreated{Parent: crashSession}, openTurn("work")...)
	host := h.newHost()
	thread, err := host.Resume(t.Context(), "child")
	if err != nil {
		t.Fatal(err)
	}
	h.waitIdle(thread)
	if turn := lastTurn(h.events("child")); turn.Status != statusInterrupted || h.model.count() != 0 {
		t.Fatalf("child turn = %+v, model requests = %d", turn, h.model.count())
	}
}

func TestEndingWithoutAnEffortPickOmitsEffort(t *testing.T) {
	h := newHarness(t, withBrokenProvider)
	thread := h.start()
	h.submit(thread, "fail early")
	h.waitIdle(thread)
	var record string
	for line := range strings.Lines(h.journalBytes(thread.ID())) {
		if strings.Contains(line, `"ending_status"`) {
			record = line
		}
	}
	if record == "" || strings.Contains(record, `"effort":`) {
		t.Fatalf("ending record = %q", record)
	}
}
