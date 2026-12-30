package state

import (
	"context"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
)

func callsOn(p *fakePort, method string, endpoint client.EndpointID) []portCall {
	return slices.DeleteFunc(p.calls(method), func(c portCall) bool { return c.link.Endpoint != endpoint })
}

func mutationStates(v *View) map[MutationState]int {
	out := map[MutationState]int{}
	for _, mu := range v.Mutations() {
		out[mu.State]++
	}
	return out
}

func opensOf(p *fakePort, thread string) int {
	n := 0
	for _, call := range p.calls(methodOpen) {
		if call.params.(openParams).ThreadID == thread {
			n++
		}
	}
	return n
}

func expectSteerRefused(t *testing.T, p *fakePort) {
	t.Helper()
	v := settled(p)
	refusal := []string{"No turn is running to steer; send the message instead"}
	if got := noticeTexts(v); len(p.calls(methodTurnSteer)) != 0 || len(v.Mutations()) != 0 || !slices.Equal(got, refusal) || v.Draft(localDraft).Text != "go left" {
		t.Fatalf("a steer without a running turn sent %d calls, showed %q, and left draft %q; want none, %q, and the draft kept", len(p.calls(methodTurnSteer)), got, v.Draft(localDraft).Text, refusal)
	}
}

func expectSteerParams(t *testing.T, steer portCall) {
	t.Helper()
	params := steer.params.(rpc.TurnSteerParams)
	if params.ThreadID != "t1" || params.ExpectedTurnID != "turn-1" || len(params.Input) != 1 || params.Input[0].Type != "text" || params.Input[0].Text != "go left" {
		t.Fatalf("turn/steer carried %+v, want thread t1, expected turn turn-1, and the text go left", params)
	}
}

func queuedSteerEditor() Draft {
	return Draft{Text: "still editing", Revision: 2, Attachments: []Attachment{{ID: "new", Kind: AttachmentText, Text: "editor notes"}}}
}

func requireSteerEditor(t *testing.T, v *View) {
	t.Helper()
	got, want := v.Draft(localDraft), queuedSteerEditor()
	if got.Text != want.Text || got.Revision != want.Revision || !slices.Equal(got.Attachments, want.Attachments) {
		t.Fatalf("queued steer left editor %+v, want %+v", got, want)
	}
}

func queueSteerWithNewerEditor(t *testing.T, p *fakePort) SteerFollowUp {
	t.Helper()
	openStreaming(p, localThread, "busy")
	turn := threadView(t, p, localThread).ActiveTurn
	p.handle(methodTurnSteer, func(context.Context, portCall) (any, error) {
		return map[string]string{"turnId": "turn-1"}, nil
	})
	original := Draft{Text: "go left", Revision: 1, Attachments: []Attachment{{ID: "original", Kind: AttachmentText, Text: "queued notes"}}}
	p.owner.Submit(Enqueue{Key: localDraft, Draft: original})
	id := followUpID(t, settled(p), localDraft, "go left")
	p.owner.Submit(PutDraft{Key: localDraft, Draft: queuedSteerEditor()})
	requireSteerQueued(t, settled(p), id)
	return SteerFollowUp{Key: localDraft, ID: id, Turn: turn}
}

func requireOriginalSteerInputs(t *testing.T, params rpc.TurnSteerParams) {
	t.Helper()
	want := []string{"go left", "queued notes"}
	if params.ThreadID != "t1" || params.ExpectedTurnID != "turn-1" || len(params.Input) != len(want) {
		t.Fatalf("steer = %+v, want two inputs on t1/turn-1", params)
	}
	for i, text := range want {
		if params.Input[i].Type != "text" || params.Input[i].Text != text {
			t.Fatalf("steer inputs = %+v, want text inputs %q", params.Input, want)
		}
	}
}

func TestSteerTargetsTheRunningTurnAndIsRefusedWithoutOne(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.handle(methodTurnSteer, func(context.Context, portCall) (any, error) { return map[string]string{"turnId": "turn-1"}, nil })
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		synctest.Wait()
		p.owner.Submit(Steer{Key: localDraft, Draft: Draft{Text: "go left", Revision: 1}})
		expectSteerRefused(t, p)
		p.event(p.link("local"), "t1", "turn/started", turnNote{Turn: liveTurn{ID: "turn-1", Status: turnInProgress}})
		p.owner.Submit(Steer{Key: localDraft, Draft: Draft{Text: "go left", Revision: 1}, Turn: "turn-1"})
		v := settled(p)
		steers := p.calls(methodTurnSteer)
		if !oneReceipted(steers) || len(p.calls(methodTurnStart)) != 0 {
			t.Fatalf("a steer sent turn/steer %+v and %d turn/start calls, want one receipted steer", steers, len(p.calls(methodTurnStart)))
		}
		expectSteerParams(t, steers[0])
		if !v.Draft(localDraft).empty() || len(v.Mutations()) != 0 {
			t.Fatalf("an accepted steer left draft %+v and mutations %+v", v.Draft(localDraft), v.Mutations())
		}
	})
}

func TestSteerNoteUsesItsCapturedTurnAndRestoresTheNoteWhenStale(t *testing.T) {
	t.Run("captured turn", func(t *testing.T) {
		withOwner(t, func(t *testing.T, p *fakePort) {
			p.handle(methodTurnSteer, func(context.Context, portCall) (any, error) { return map[string]string{"turnId": "turn-1"}, nil })
			p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
			synctest.Wait()
			p.event(p.link("local"), "t1", "turn/started", turnNote{Turn: liveTurn{ID: "turn-1", Status: turnInProgress}})
			p.owner.Submit(SteerNote{Key: localDraft, Turn: "turn-1", Text: "use dry-run instead"})
			v := settled(p)
			steers := p.calls(methodTurnSteer)
			if len(steers) != 1 {
				t.Fatalf("SteerNote sent %+v, want one steer", steers)
			}
			params := steers[0].params.(rpc.TurnSteerParams)
			if params.ExpectedTurnID != "turn-1" || len(params.Input) != 1 || params.Input[0].Text != "use dry-run instead" {
				t.Fatalf("SteerNote params = %+v", params)
			}
			if !v.Draft(localDraft).empty() {
				t.Fatalf("accepted SteerNote left draft %+v", v.Draft(localDraft))
			}
		})
	})
	t.Run("stale turn", func(t *testing.T) {
		withOwner(t, func(t *testing.T, p *fakePort) {
			p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
			synctest.Wait()
			link := p.link("local")
			p.event(link, "t1", "turn/started", turnNote{Turn: liveTurn{ID: "turn-a", Status: turnInProgress}})
			p.event(link, "t1", "turn/completed", turnNote{Turn: liveTurn{ID: "turn-a", Status: "completed"}})
			p.event(link, "t1", "turn/started", turnNote{Turn: liveTurn{ID: "turn-b", Status: turnInProgress}})
			p.owner.Submit(SteerNote{Key: localDraft, Turn: "turn-a", Text: "use dry-run instead"})
			v := settled(p)
			if len(p.calls(methodTurnSteer)) != 0 || v.Draft(localDraft).Text != "use dry-run instead" {
				t.Fatalf("stale SteerNote sent %d calls and left draft %q", len(p.calls(methodTurnSteer)), v.Draft(localDraft).Text)
			}
		})
	})
}

func holdLocalTurns(release <-chan struct{}, running *atomic.Int32) func(context.Context, portCall) (any, error) {
	return func(ctx context.Context, call portCall) (any, error) {
		if call.link.Endpoint != "local" {
			return turnStarted(ctx, call)
		}
		running.Add(1)
		defer running.Add(-1)
		select {
		case <-release:
			return turnStarted(ctx, call)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func sendSixtyFour(t *testing.T, p *fakePort, running *atomic.Int32, key DraftKey) {
	t.Helper()
	for i := 1; i <= 64; i++ {
		p.owner.Submit(Send{Key: key, Draft: Draft{Text: fmt.Sprintf("m%d", i), Revision: uint64(i)}})
		synctest.Wait()
	}
	v := settled(p)
	if got := mutationStates(v); got[MutationDispatched] != 16 || got[MutationWaiting] != 48 || len(v.Mutations()) != 64 || running.Load() != 16 || len(v.Notices()) != 0 {
		t.Fatalf("64 sends left states %v with %d calls running and notices %q, want 16 dispatched, 48 waiting, 16 running, none", got, running.Load(), noticeTexts(v))
	}
}

func expectLocalBusy(t *testing.T, p *fakePort) {
	t.Helper()
	v := settled(p)
	busy := []string{"local has 64 unfinished actions; wait for them or resolve them first"}
	if got := noticeTexts(v); !slices.Equal(got, busy) || v.Notices()[0].Endpoint != "local" || len(v.Mutations()) != 64 || v.Draft(localDraft).Text != "m65" {
		t.Fatalf("the 65th send showed %+v with %d pending and draft %q, want %q on local, 64, and the draft kept", v.Notices(), len(v.Mutations()), v.Draft(localDraft).Text, busy)
	}
}

func expectOnlyBoxFlows(t *testing.T, p *fakePort) {
	t.Helper()
	v := settled(p)
	if sent, held := len(callsOn(p, methodTurnStart, "box")), len(callsOn(p, methodTurnStart, "local")); sent != 1 || held != 16 || opensOf(p, "t2") != 0 || len(v.Notices()) != 1 {
		t.Fatalf("with local full: box sent %d, local sent %d, t2 opened %d times, notices %q; want 1, 16, 0, and no new notice", sent, held, opensOf(p, "t2"), noticeTexts(v))
	}
}

func TestSixtyFourActionsPendPerEndpointAndSixteenCallsRunAtOnce(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		release := make(chan struct{})
		var running atomic.Int32
		p.handle(methodTurnStart, holdLocalTurns(release, &running))
		box := DraftKey{Endpoint: "box", Window: "w1", Thread: "t1"}
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		p.owner.Submit(OpenView{Window: "w1", Thread: box.thread()})
		synctest.Wait()
		sendSixtyFour(t, p, &running, localDraft)
		last := Send{Key: localDraft, Draft: Draft{Text: "m65", Revision: 65}}
		p.owner.Submit(last)
		expectLocalBusy(t, p)
		p.owner.Submit(Send{Key: box, Draft: Draft{Text: "other endpoint", Revision: 1}})
		p.owner.Submit(OpenView{Window: "w1", Thread: ThreadKey{Endpoint: "local", Thread: "t2"}})
		expectOnlyBoxFlows(t, p)
		release <- struct{}{}
		v := settled(p)
		if sent := len(callsOn(p, methodTurnStart, "local")); sent != 17 || running.Load() != 16 || opensOf(p, "t2") != 1 || len(v.Mutations()) != 63 {
			t.Fatalf("after one call finished: %d sends, %d running, t2 opened %d times, %d pending; want 17, 16, 1, 63", sent, running.Load(), opensOf(p, "t2"), len(v.Mutations()))
		}
		p.owner.Submit(last)
		v = settled(p)
		if len(v.Mutations()) != 64 || !v.Draft(localDraft).empty() || running.Load() != 16 {
			t.Fatalf("a send into the freed place left %d pending, draft %q, %d running", len(v.Mutations()), v.Draft(localDraft).Text, running.Load())
		}
	})
}

func expectReceiptReads(t *testing.T, p *fakePort, operation map[client.EndpointID]string, step string, want ...client.EndpointID) {
	t.Helper()
	synctest.Wait()
	reads := p.calls(methodOperationRead)
	got := make([]client.EndpointID, 0, len(reads))
	for _, read := range reads {
		got = append(got, read.link.Endpoint)
		if id := read.params.(operationParams).OperationID; id != operation[read.link.Endpoint] {
			t.Fatalf("%s: %s was asked for receipt %s, want only its own %s", step, read.link.Endpoint, id, operation[read.link.Endpoint])
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("%s: receipts were read through %v, want %v", step, got, want)
	}
}

func sentOperations(t *testing.T, p *fakePort) map[client.EndpointID]string {
	t.Helper()
	operation := map[client.EndpointID]string{}
	for _, call := range p.calls(methodTurnStart) {
		operation[call.link.Endpoint] = call.op.OperationID
	}
	if len(operation) != 2 || operation["local"] == "" || operation["box"] == "" || operation["local"] == operation["box"] {
		t.Fatalf("the two sends carried operations %v, want one distinct operation on each endpoint", operation)
	}
	return operation
}

func TestReconciliationReadsEachReceiptOnlyThroughItsOwningEndpoint(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		box := DraftKey{Endpoint: "box", Window: "w1", Thread: "t1"}
		p.handle(methodTurnStart, untilLost)
		p.handle(methodOperationRead, func(context.Context, portCall) (any, error) {
			return rpc.OperationRecord{State: "running", Method: methodTurnStart}, nil
		})
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		p.owner.Submit(OpenView{Window: "w1", Thread: box.thread()})
		synctest.Wait()
		p.owner.Submit(Send{Key: localDraft, Draft: Draft{Text: "to local", Revision: 1}})
		p.owner.Submit(Send{Key: box, Draft: Draft{Text: "to box", Revision: 1}})
		synctest.Wait()
		operation := sentOperations(t, p)
		p.lose("local", client.PhaseReconnecting)
		p.lose("box", client.PhaseReconnecting)
		if got := mutationStates(settled(p)); got[MutationUnknown] != 2 {
			t.Fatalf("after both losses the mutations are %v, want two unknown", got)
		}
		if err := p.Connect("local"); err != nil {
			t.Fatal(err)
		}
		expectReceiptReads(t, p, operation, "local reconnected", "local")
		p.owner.Submit(Check{OperationID: operation["box"]})
		expectReceiptReads(t, p, operation, "box checked while it is away", "local")
		if err := p.Connect("box"); err != nil {
			t.Fatal(err)
		}
		expectReceiptReads(t, p, operation, "box reconnected", "local", "box")
		p.owner.Submit(Check{OperationID: operation["local"]})
		expectReceiptReads(t, p, operation, "local checked", "local", "box", "local")
		if len(p.calls(methodTurnStart)) != 2 {
			t.Fatalf("reconciliation sent %d turn/start calls, want the first two only", len(p.calls(methodTurnStart)))
		}
	})
}

func requireSteerQueued(t *testing.T, v *View, id uint64) {
	t.Helper()
	requireSteerEditor(t, v)
	items := v.FollowUps(localDraft)
	want := []Attachment{{ID: "original", Kind: AttachmentText, Text: "queued notes"}}
	if len(items) != 1 || items[0].ID != id || items[0].Text != "go left" || !slices.Equal(items[0].Attachments, want) {
		t.Fatalf("queue = %+v, want item %d with go left and %+v", items, id, want)
	}
}

func requireQueuedSteerSent(t *testing.T, p *fakePort, starts int) {
	t.Helper()
	v := settled(p)
	requireSteerEditor(t, v)
	if items := v.FollowUps(localDraft); len(items) != 0 || len(v.Mutations()) != 0 {
		t.Fatalf("accepted steer left queue %+v and mutations %+v", items, v.Mutations())
	}
	calls := p.calls(methodTurnSteer)
	if !oneReceipted(calls) || calls[0].link != p.link("local") || len(p.calls(methodTurnStart)) != starts || len(p.calls(methodTurnInterrupt)) != 0 {
		t.Fatalf("want one local steer and no other new turn actions, got steers %+v, %d starts and %d interrupts", calls, len(p.calls(methodTurnStart)), len(p.calls(methodTurnInterrupt)))
	}
	requireOriginalSteerInputs(t, calls[0].params.(rpc.TurnSteerParams))
}

func TestQueuedSteerAdmissionUsesOriginalPayloadOnlyOnce(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		click := queueSteerWithNewerEditor(t, p)
		release := make(chan struct{})
		p.handle(methodTurnSteer, func(ctx context.Context, _ portCall) (any, error) {
			select {
			case <-release:
				return map[string]string{"turnId": "turn-1"}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		})
		p.owner.Submit(click)
		admitted := settled(p)
		close(release)
		expectMutation(t, admitted, MutationDispatched)
		requireSteerEditor(t, admitted)
		if items := admitted.FollowUps(localDraft); len(items) != 0 {
			t.Fatalf("admitted steer remained queued while awaiting its reply: %+v", items)
		}
		requireQueuedSteerSent(t, p, 0)
		p.owner.Submit(click)
		requireQueuedSteerSent(t, p, 0)
	})
}

func TestQueuedSteerAdmissionRefusesAnotherWindowOrEndpoint(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		click := queueSteerWithNewerEditor(t, p)
		other := DraftKey{Endpoint: "local", Window: "w2", Thread: "t1"}
		box := DraftKey{Endpoint: "box", Window: "w1", Thread: "t1"}
		p.owner.Submit(OpenView{Window: other.Window, Thread: localThread})
		openStreaming(p, box.thread(), "also busy")
		for _, key := range []DraftKey{other, box} {
			p.owner.Submit(Enqueue{Key: key, Draft: Draft{Text: "not selected", Revision: 1}})
			id := followUpID(t, settled(p), key, "not selected")
			p.owner.Submit(SteerFollowUp{Key: key, ID: click.ID, Turn: click.Turn})
			v := settled(p)
			requireSteerQueued(t, v, click.ID)
			if followUpID(t, v, key, "not selected") != id || len(v.Mutations()) != 0 || len(p.calls(methodTurnSteer)) != 0 || len(p.calls(methodTurnStart)) != 0 {
				t.Fatalf("wrong-key click on %v changed its queue or sent a turn: %+v, steers %+v, starts %+v", key, v.FollowUps(key), p.calls(methodTurnSteer), p.calls(methodTurnStart))
			}
		}
		p.owner.Submit(click)
		requireQueuedSteerSent(t, p, 0)
		v := settled(p)
		for _, key := range []DraftKey{other, box} {
			if got := queued(v, key); !slices.Equal(got, []string{"not selected"}) {
				t.Fatalf("local steer changed %v queue to %q", key, got)
			}
		}
	})
}

func TestQueuedSteerAdmissionKeepsItemOnWrongTurn(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		click := queueSteerWithNewerEditor(t, p)
		p.owner.Submit(SteerFollowUp{Key: localDraft, ID: click.ID, Turn: "previous-turn"})
		requireEndedTurnRefusal(t, p, queuedSteerEditor())
		requireSteerQueued(t, settled(p), click.ID)
		p.owner.Submit(click)
		requireQueuedSteerSent(t, p, 0)
	})
}

func TestQueuedSteerAdmissionKeepsItemAtPendingLimit(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		click := queueSteerWithNewerEditor(t, p)
		release := make(chan struct{})
		var running atomic.Int32
		p.handle(methodTurnStart, holdLocalTurns(release, &running))
		filler := DraftKey{Endpoint: "local", Window: "w1", Thread: "t2"}
		p.owner.Submit(OpenView{Window: filler.Window, Thread: filler.thread()})
		synctest.Wait()
		sendSixtyFour(t, p, &running, filler)

		p.owner.Submit(click)
		v := settled(p)
		requireSteerQueued(t, v, click.ID)
		if len(v.Mutations()) != 64 || len(p.calls(methodTurnSteer)) != 0 || !slices.Contains(noticeTexts(v), messages.EndpointActionsFull("local", 64)) {
			t.Fatalf("full endpoint left %d actions, steers %+v, notices %q", len(v.Mutations()), p.calls(methodTurnSteer), noticeTexts(v))
		}
		close(release)
		v = settled(p)
		requireSteerQueued(t, v, click.ID)
		if len(v.Mutations()) != 0 || len(p.calls(methodTurnSteer)) != 0 || len(callsOn(p, methodTurnStart, "local")) != 64 {
			t.Fatalf("after draining the 64 sends: pending %+v, steers %+v", v.Mutations(), p.calls(methodTurnSteer))
		}
		p.owner.Submit(click)
		requireQueuedSteerSent(t, p, 64)
	})
}

func openDisplayedTurn(p *fakePort, turn string) {
	p.owner.Submit(OpenView{Window: localDraft.Window, Thread: localThread})
	synctest.Wait()
	p.event(p.link("local"), "t1", "turn/started", turnNote{Turn: liveTurn{ID: turn, Status: turnInProgress}})
	synctest.Wait()
}

func replaceDisplayedTurn(p *fakePort, previous, next string) {
	link := p.link("local")
	p.event(link, "t1", "turn/completed", turnNote{Turn: liveTurn{ID: previous, Status: "completed"}})
	synctest.Wait()
	p.event(link, "t1", "turn/started", turnNote{Turn: liveTurn{ID: next, Status: turnInProgress}})
	synctest.Wait()
}

func requireEndedTurnRefusal(t *testing.T, p *fakePort, want Draft) {
	t.Helper()
	v := settled(p)
	for _, method := range []string{methodTurnStart, methodTurnSteer, methodTurnInterrupt} {
		if calls := p.calls(method); len(calls) != 0 {
			t.Fatalf("held turn-A action sent %s after turn-B started: %+v", method, calls)
		}
	}
	if pending := v.Mutations(); len(pending) != 0 {
		t.Fatalf("held turn-A action left mutations %+v", pending)
	}
	if got := v.Draft(localDraft); got.Text != want.Text || got.Revision != want.Revision || !slices.Equal(got.Attachments, want.Attachments) {
		t.Fatalf("held turn-A action left draft %+v, want %+v", got, want)
	}
	if got := noticeTexts(v); !slices.Contains(got, messages.EndpointTurnEnded) && !slices.Contains(got, messages.EndpointSteerTurnEnded) {
		t.Fatalf("held turn-A action showed %q, want an ended-turn notice", got)
	}
}

func TestDisplayedTurnSteerRefusesReplacedTurnAndKeepsDraft(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.handle(methodTurnSteer, func(context.Context, portCall) (any, error) {
			return map[string]string{"turnId": "turn-B"}, nil
		})
		openDisplayedTurn(p, "turn-A")
		held := Steer{Key: localDraft, Turn: "turn-A", Draft: Draft{Text: "go left", Revision: 7}}
		replaceDisplayedTurn(p, "turn-A", "turn-B")
		p.owner.Submit(held)
		requireEndedTurnRefusal(t, p, held.Draft)

		p.owner.Submit(Steer{Key: localDraft, Turn: "turn-B", Draft: held.Draft})
		v := settled(p)
		calls := p.calls(methodTurnSteer)
		if !oneReceipted(calls) || !v.Draft(localDraft).empty() {
			t.Fatalf("fresh steer sent %+v and left draft %+v, want one accepted steer", calls, v.Draft(localDraft))
		}
		params := calls[0].params.(rpc.TurnSteerParams)
		if params.ThreadID != "t1" || params.ExpectedTurnID != "turn-B" || len(params.Input) != 1 || params.Input[0].Text != "go left" {
			t.Fatalf("fresh steer = %+v, want go left on t1/turn-B", params)
		}
	})
}

func TestDisplayedTurnSteerCannotOverwriteNewerDraft(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		openDisplayedTurn(p, "turn-A")
		held := Steer{Key: localDraft, Turn: "turn-A", Draft: Draft{Text: "go left", Revision: 7}}
		replaceDisplayedTurn(p, "turn-A", "turn-B")
		newer := Draft{Text: "new instructions", Revision: 8, Attachments: []Attachment{{ID: "notes", Text: "keep this"}}}
		p.owner.Submit(PutDraft{Key: localDraft, Draft: newer})
		p.owner.Submit(held)
		requireEndedTurnRefusal(t, p, newer)
	})
}

func TestDisplayedTurnInterruptRefusesReplacedTurnAndTargetsFreshTurn(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.handle(methodTurnInterrupt, func(context.Context, portCall) (any, error) { return struct{}{}, nil })
		openDisplayedTurn(p, "turn-A")
		held := Interrupt{Window: localDraft.Window, Thread: localThread, Turn: "turn-A"}
		replaceDisplayedTurn(p, "turn-A", "turn-B")
		draft := Draft{Text: "still editing", Revision: 9}
		p.owner.Submit(PutDraft{Key: localDraft, Draft: draft})
		p.owner.Submit(held)
		requireEndedTurnRefusal(t, p, draft)

		p.owner.Submit(Interrupt{Window: localDraft.Window, Thread: localThread, Turn: "turn-B"})
		v := settled(p)
		calls := p.calls(methodTurnInterrupt)
		if len(calls) != 1 || v.Draft(localDraft).Text != draft.Text {
			t.Fatalf("fresh interrupt sent %+v and left draft %+v, want one interrupt and an intact draft", calls, v.Draft(localDraft))
		}
		params := calls[0].params.(rpc.TurnInterruptParams)
		if params.ThreadID != "t1" || params.TurnID != "turn-B" {
			t.Fatalf("fresh interrupt = %+v, want t1/turn-B", params)
		}
	})
}

func TestADeclineNoteNeverReplacesTheDraftInTheComposer(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.handle(methodTurnSteer, func(context.Context, portCall) (any, error) { return map[string]string{"turnId": "turn-1"}, nil })
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		settled(p)
		p.event(p.link("local"), "t1", "turn/started", turnNote{Turn: liveTurn{ID: "turn-1", Status: turnInProgress}})
		turn := threadView(t, p, localThread).ActiveTurn
		p.owner.Submit(PutDraft{Key: localDraft, Draft: Draft{Text: "restored draft"}})
		p.owner.Submit(SteerNote{Key: localDraft, Turn: turn, Text: "use dry-run instead"})
		v := settled(p)
		if got := v.Draft(localDraft); got.Text != "restored draft" || !oneReceipted(p.calls(methodTurnSteer)) {
			t.Fatalf("after a decline note the composer holds %+v with steers %+v, want the draft kept and one steer", got, p.calls(methodTurnSteer))
		}
	})
}
