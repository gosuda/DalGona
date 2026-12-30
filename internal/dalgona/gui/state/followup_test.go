package state

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
)

func queued(v *View, key DraftKey) []string {
	out := []string{}
	for _, f := range v.FollowUps(key) {
		out = append(out, f.Text)
	}
	return out
}

func followUpID(t *testing.T, v *View, key DraftKey, text string) uint64 {
	t.Helper()
	for _, f := range v.FollowUps(key) {
		if f.Text == text {
			return f.ID
		}
	}
	t.Fatalf("%v queues %q, want %q among them", key, queued(v, key), text)
	return 0
}

const queueFull = "The follow-up queue is full (32 messages or 256 KiB)"

func enqueueRepeated(p *fakePort, key DraftKey, n int) {
	for i := range n {
		p.owner.Submit(Enqueue{Key: key, Draft: Draft{Text: "m", Revision: uint64(i + 1)}})
	}
}

func TestFollowUpQueueHoldsThirtyTwoItemsAnd256KiBAndKeepsTheRefusedDraft(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		enqueueRepeated(p, localDraft, 32)
		p.owner.Submit(Enqueue{Key: localDraft, Draft: Draft{Text: "one too many", Revision: 33}})
		v := settled(p)
		if len(v.FollowUps(localDraft)) != 32 || v.Draft(localDraft).Text != "one too many" || !slices.Equal(noticeTexts(v), []string{queueFull}) {
			t.Fatalf("the 33rd item left %d queued, draft %q, notices %q", len(v.FollowUps(localDraft)), v.Draft(localDraft).Text, noticeTexts(v))
		}
		p.owner.Submit(DismissNotice{ID: v.Notices()[0].ID})
		wide := DraftKey{Endpoint: "local", Window: "w2", Thread: "t1"}
		p.owner.Submit(Enqueue{Key: wide, Draft: Draft{Text: strings.Repeat("a", 200<<10), Revision: 1}})
		p.owner.Submit(Enqueue{Key: wide, Draft: Draft{Attachments: []Attachment{{ID: "p", Kind: AttachmentText, Text: strings.Repeat("b", 56<<10)}}, Revision: 2}})
		v = settled(p)
		if len(v.FollowUps(wide)) != 2 || len(v.Notices()) != 0 {
			t.Fatalf("exactly 256 KiB queued %d items with notices %q, want both accepted", len(v.FollowUps(wide)), noticeTexts(v))
		}
		p.owner.Submit(Enqueue{Key: wide, Draft: Draft{Text: "x", Revision: 3}})
		v = settled(p)
		if len(v.FollowUps(wide)) != 2 || v.Draft(wide).Text != "x" || !slices.Equal(noticeTexts(v), []string{queueFull}) {
			t.Fatalf("one byte over 256 KiB left %d queued, draft %q, notices %q", len(v.FollowUps(wide)), v.Draft(wide).Text, noticeTexts(v))
		}
	})
}

func TestFollowUpEditRemoveAndDiscardTouchOnlyTheirKey(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		other := DraftKey{Endpoint: "local", Window: "w2", Thread: "t1"}
		box := DraftKey{Endpoint: "box", Window: "w1", Thread: "t1"}
		for i, text := range []string{"a1", "a2", "a3"} {
			p.owner.Submit(Enqueue{Key: localDraft, Draft: Draft{Text: text, Revision: uint64(i + 1)}})
		}
		p.owner.Submit(Enqueue{Key: other, Draft: Draft{Text: "b1", Revision: 1}})
		p.owner.Submit(Enqueue{Key: box, Draft: Draft{Text: "c1", Revision: 1}})
		expect := func(step string, mine []string, draft string) *View {
			t.Helper()
			v := settled(p)
			if !slices.Equal(queued(v, localDraft), mine) || !slices.Equal(queued(v, other), []string{"b1"}) || !slices.Equal(queued(v, box), []string{"c1"}) || v.Draft(localDraft).Text != draft {
				t.Fatalf("%s: queues %q %q %q with draft %q, want %q [b1] [c1] with draft %q", step, queued(v, localDraft), queued(v, other), queued(v, box), v.Draft(localDraft).Text, mine, draft)
			}
			return v
		}
		v := expect("enqueue", []string{"a1", "a2", "a3"}, "")
		p.owner.Submit(RemoveFollowUp{Key: other, ID: followUpID(t, v, localDraft, "a1")})
		p.owner.Submit(EditFollowUp{Key: box, ID: followUpID(t, v, localDraft, "a1")})
		expect("an id under another key", []string{"a1", "a2", "a3"}, "")
		p.owner.Submit(RemoveFollowUp{Key: localDraft, ID: followUpID(t, v, localDraft, "a2")})
		expect("remove", []string{"a1", "a3"}, "")
		p.owner.Submit(EditFollowUp{Key: localDraft, ID: followUpID(t, v, localDraft, "a1")})
		expect("edit", []string{"a3"}, "a1")
		p.owner.Submit(EditFollowUp{Key: localDraft, ID: followUpID(t, v, localDraft, "a3")})
		v = expect("edit into a used field", []string{"a3"}, "a1")
		if want := []string{"Clear the composer before restoring a message into it"}; !slices.Equal(noticeTexts(v), want) {
			t.Fatalf("editing into a used field showed %q, want %q", noticeTexts(v), want)
		}
		p.owner.Submit(DiscardFollowUps{Key: localDraft})
		expect("discard", []string{}, "a1")
	})
}

func startTexts(p *fakePort, endpoint client.EndpointID) []string {
	out := []string{}
	for _, call := range p.calls(methodTurnStart) {
		if call.link.Endpoint == endpoint {
			out = append(out, call.params.(rpc.TurnStartParams).Input[0].Text)
		}
	}
	return out
}

func queueTwoBehindTurn(t *testing.T, p *fakePort) {
	t.Helper()
	p.handle(methodTurnStart, turnStarted)
	openDisplayedTurn(p, "turn-1")
	p.owner.Submit(Enqueue{Key: localDraft, Draft: Draft{Text: "first", Revision: 1}})
	p.owner.Submit(Enqueue{Key: localDraft, Draft: Draft{Text: "second", Revision: 2}})
	expectStarts(t, p, 2)
}

func requireHeldPair(t *testing.T, p *fakePort, step string) {
	t.Helper()
	left := queued(settled(p), localDraft)
	if sent := startTexts(p, "local"); len(sent) != 0 || !slices.Equal(left, []string{"first", "second"}) {
		t.Fatalf("%s: local sent %q and queued %q, want no sends and [first second] queued", step, sent, left)
	}
}

func requireHoldSurvivesLateEvents(t *testing.T, p *fakePort) {
	t.Helper()
	link := p.link("local")
	p.event(link, "t1", methodStatus, rpc.ThreadStatusChangedNotification{ThreadID: "t1", Seq: 1, Status: rpc.ThreadStatus{Type: "idle"}})
	requireHeldPair(t, p, "late idle")
	p.event(link, "t1", "turn/completed", turnNote{Turn: liveTurn{ID: "turn-1", Status: "completed"}})
	requireHeldPair(t, p, "contradictory completion")
	p.event(link, "t1", "turn/completed", turnNote{Turn: liveTurn{ID: "turn-0", Status: "completed"}})
	requireHeldPair(t, p, "unrelated old completion")
	p.lose("local", client.PhaseReconnecting)
	synctest.Wait()
	if err := p.Connect("local"); err != nil {
		t.Fatal(err)
	}
	if tv := threadView(t, p, localThread); !tv.Live || tv.Offline {
		t.Fatalf("reconnect left live=%v offline=%v", tv.Live, tv.Offline)
	}
	requireHeldPair(t, p, "idle reconnect")
}

func delayInterruptReply(p *fakePort) chan struct{} {
	release := make(chan struct{})
	p.handle(methodTurnInterrupt, func(ctx context.Context, _ portCall) (any, error) {
		select {
		case <-release:
			return struct{}{}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	return release
}

func TestFollowUpHoldSurvivesDelayedInterruptReply(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		queueTwoBehindTurn(t, p)
		release := delayInterruptReply(p)
		p.owner.Submit(Interrupt{Window: localDraft.Window, Thread: localThread, Turn: "turn-1"})
		dispatched := settled(p)
		p.event(p.link("local"), "t1", "turn/completed", turnNote{Turn: liveTurn{ID: "turn-1", Status: "interrupted"}})
		interrupted := settled(p)
		early := startTexts(p, "local")
		close(release)
		expectMutation(t, dispatched, MutationDispatched)
		if len(early) != 0 || !slices.Equal(queued(interrupted, localDraft), []string{"first", "second"}) {
			t.Fatalf("before interrupt reply: sent %q, queued %q", early, queued(interrupted, localDraft))
		}
		requireHeldPair(t, p, "interrupt reply")
		if calls, mutations := p.calls(methodTurnInterrupt), settled(p).Mutations(); len(calls) != 1 || len(mutations) != 0 {
			t.Fatalf("interrupt calls %+v, outstanding mutations %+v", calls, mutations)
		}
		requireHoldSurvivesLateEvents(t, p)
	})
}

func TestFollowUpSuccessDuringPendingInterruptAdvancesAfterReply(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		queueTwoBehindTurn(t, p)
		release := delayInterruptReply(p)
		p.owner.Submit(Interrupt{Window: localDraft.Window, Thread: localThread, Turn: "turn-1"})
		synctest.Wait()
		p.event(p.link("local"), "t1", "turn/completed", turnNote{Turn: liveTurn{ID: "turn-1", Status: "completed"}})
		requireHeldPair(t, p, "success before the interrupt reply")
		close(release)
		expectStarts(t, p, 1, "first")
	})
}

func completeDuringInterrupt(t *testing.T, p *fakePort) chan struct{} {
	t.Helper()
	release := delayInterruptReply(p)
	p.owner.Submit(Interrupt{Window: localDraft.Window, Thread: localThread, Turn: "turn-1"})
	synctest.Wait()
	p.event(p.link("local"), "t1", "turn/completed", turnNote{Turn: liveTurn{ID: "turn-1", Status: "completed"}})
	if tv := threadView(t, p, localThread); tv.Idle {
		t.Fatal("a pending interrupt left the thread marked idle")
	}
	return release
}

func TestFollowUpQueuedAfterDeferredSuccessWaits(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.handle(methodTurnStart, turnStarted)
		openDisplayedTurn(p, "turn-1")
		release := completeDuringInterrupt(t, p)
		p.owner.Submit(Enqueue{Key: localDraft, Draft: Draft{Text: "late", Revision: 1}})
		synctest.Wait()
		close(release)
		expectStarts(t, p, 1)
		if tv := threadView(t, p, localThread); !tv.Idle {
			t.Fatal("a settled idle thread must be marked idle")
		}
	})
}

func TestFollowUpDeferredSuccessSurvivesRefreshUnlessATurnStarted(t *testing.T) {
	for _, tc := range []struct {
		name    string
		restart bool
		queued  int
		texts   []string
	}{
		{"refresh alone", false, 1, []string{"first"}},
		{"newer turn failed before refresh", true, 2, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withOwner(t, func(t *testing.T, p *fakePort) {
				queueTwoBehindTurn(t, p)
				release := completeDuringInterrupt(t, p)
				if tc.restart {
					link := p.link("local")
					p.event(link, "t1", methodTurnStarted, turnNote{Turn: liveTurn{ID: "turn-2", Status: turnInProgress}})
					p.event(link, "t1", "turn/completed", turnNote{Turn: liveTurn{ID: "turn-2", Status: "failed"}})
				}
				p.owner.Submit(Refresh{Thread: localThread})
				synctest.Wait()
				close(release)
				expectStarts(t, p, tc.queued, tc.texts...)
			})
		})
	}
}

func refreshReply(p *fakePort, cut uint64, active string) answer {
	return answer{result: rpc.HistorySnapshot{
		HistoryID: "refreshed", Thread: rpc.Thread{ID: localThread.Thread}, PathRevision: "path", ActiveTurnID: active,
		StreamID: streamOf(p.link("local")), CutOrdinal: rpc.FormatDecimal(cut), PendingRequests: []rpc.PendingRequest{},
	}}
}

func TestFollowUpSuccessReplayedAfterRefreshAdvancesOnce(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		queueTwoBehindTurn(t, p)
		p.handle(methodTurnStart, func(context.Context, portCall) (any, error) {
			return nil, &rpc.RPCError{Code: -32602, Message: "invalid input"}
		})
		cut := threadView(t, p, localThread).Applied
		open := holdSandboxReply(p, methodOpen)
		p.owner.Submit(Refresh{Thread: localThread})
		synctest.Wait()
		p.event(p.link("local"), "t1", "turn/completed", turnNote{Turn: liveTurn{ID: "turn-1", Status: "completed"}})
		expectStarts(t, p, 1, "first")
		open <- refreshReply(p, cut, "turn-1")
		failed := expectMutation(t, settled(p), MutationFailed)
		p.owner.Submit(Dismiss{OperationID: failed.OperationID})
		expectStarts(t, p, 1, "first")
	})
}

func TestFollowUpRefreshAfterAnUnobservedTurnEndAllowsSendNext(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		queueTwoBehindTurn(t, p)
		open := holdSandboxReply(p, methodOpen)
		p.owner.Submit(Refresh{Thread: localThread})
		synctest.Wait()
		open <- refreshReply(p, p.next(p.link("local")), "")
		requireHeldPair(t, p, "idle snapshot without a completion")
		if tv := threadView(t, p, localThread); !tv.Idle {
			t.Fatal("an idle snapshot must leave the thread idle")
		}
		p.owner.Submit(SendFollowUp{Key: localDraft, ID: followUpID(t, settled(p), localDraft, "first")})
		expectStarts(t, p, 1, "first")
	})
}

func TestFollowUpSuccessAfterTheSnapshotThatCoversItAdvances(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		queueTwoBehindTurn(t, p)
		open := holdSandboxReply(p, methodOpen)
		p.owner.Submit(Refresh{Thread: localThread})
		synctest.Wait()
		link := p.link("local")
		finished := p.next(link)
		open <- refreshReply(p, finished, "")
		requireHeldPair(t, p, "snapshot before its completion event")
		p.deliverEvent(link, finished, "t1", methodTurnCompleted, turnNote{Turn: liveTurn{ID: "turn-1", Status: "completed"}})
		expectStarts(t, p, 1, "first")
	})
}

func TestFollowUpWaitsForEveryEventTheSnapshotCovers(t *testing.T) {
	for _, tc := range []struct {
		name   string
		later  func(p *fakePort, link client.Link, ordinal uint64)
		queued int
		texts  []string
	}{
		{"newer turn failed", func(p *fakePort, link client.Link, ordinal uint64) {
			p.deliverEvent(link, ordinal, "t1", methodTurnStarted, turnNote{Turn: liveTurn{ID: "turn-2", Status: turnInProgress}})
			p.deliverEvent(link, ordinal+1, "t1", methodTurnCompleted, turnNote{Turn: liveTurn{ID: "turn-2", Status: "failed"}})
		}, 2, nil},
		{"other thread changed", func(p *fakePort, link client.Link, ordinal uint64) {
			for i := range uint64(2) {
				p.deliverEvent(link, ordinal+i, "t9", methodStatus, rpc.ThreadStatusChangedNotification{ThreadID: "t9", Seq: i + 1, Status: rpc.ThreadStatus{Type: "idle"}})
			}
		}, 1, []string{"first"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withOwner(t, func(t *testing.T, p *fakePort) {
				queueTwoBehindTurn(t, p)
				open := holdSandboxReply(p, methodOpen)
				p.owner.Submit(Refresh{Thread: localThread})
				synctest.Wait()
				link := p.link("local")
				finished := p.next(link)
				p.next(link)
				last := p.next(link)
				open <- refreshReply(p, last, "")
				synctest.Wait()
				p.deliverEvent(link, finished, "t1", methodTurnCompleted, turnNote{Turn: liveTurn{ID: "turn-1", Status: "completed"}})
				requireHeldPair(t, p, "before the remaining covered events")
				tc.later(p, link, finished+1)
				expectStarts(t, p, tc.queued, tc.texts...)
			})
		})
	}
}

func TestFollowUpAfterReconnectWaitsForEveryEventTheSnapshotCovers(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		queueTwoBehindTurn(t, p)
		p.lose("local", client.PhaseReconnecting)
		synctest.Wait()
		open := holdSandboxReply(p, methodOpen)
		if err := p.Connect("local"); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		link := p.link("local")
		p.event(link, "t1", methodTurnCompleted, turnNote{Turn: liveTurn{ID: "turn-1", Status: "completed"}})
		started := p.next(link)
		failed := p.next(link)
		open <- refreshReply(p, failed, "")
		requireHeldPair(t, p, "before the remaining covered events")
		p.deliverEvent(link, started, "t1", methodTurnStarted, turnNote{Turn: liveTurn{ID: "turn-2", Status: turnInProgress}})
		p.deliverEvent(link, failed, "t1", methodTurnCompleted, turnNote{Turn: liveTurn{ID: "turn-2", Status: "failed"}})
		requireHeldPair(t, p, "after the remaining covered events")
	})
}

func TestFollowUpNewerTurnWithAnUnobservedEndCancelsTheOlderSuccess(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		queueTwoBehindTurn(t, p)
		release := completeDuringInterrupt(t, p)
		p.event(p.link("local"), "t1", methodTurnStarted, turnNote{Turn: liveTurn{ID: "turn-2", Status: turnInProgress}})
		open := holdSandboxReply(p, methodOpen)
		p.owner.Submit(Refresh{Thread: localThread})
		synctest.Wait()
		open <- refreshReply(p, threadView(t, p, localThread).Applied, "")
		synctest.Wait()
		close(release)
		requireHeldPair(t, p, "idle snapshot after a newer turn")
		if tv := threadView(t, p, localThread); !tv.Idle {
			t.Fatal("an idle snapshot must leave the thread idle")
		}
	})
}

func TestFollowUpBehindATurnFirstSeenInASnapshot(t *testing.T) {
	for _, tc := range []struct {
		status string
		queued int
		texts  []string
	}{
		{"completed", 1, []string{"first"}},
		{"failed", 2, nil},
	} {
		t.Run(tc.status, func(t *testing.T) {
			withOwner(t, func(t *testing.T, p *fakePort) {
				queueTwoBehindTurn(t, p)
				open := holdSandboxReply(p, methodOpen)
				p.owner.Submit(Refresh{Thread: localThread})
				synctest.Wait()
				open <- refreshReply(p, threadView(t, p, localThread).Applied, "turn-5")
				requireHeldPair(t, p, "a turn first seen in the snapshot")
				p.event(p.link("local"), "t1", methodTurnCompleted, turnNote{Turn: liveTurn{ID: "turn-5", Status: tc.status}})
				if tv := threadView(t, p, localThread); tv.ActiveTurn != "" {
					t.Fatalf("turn-5 still shows as running: %q", tv.ActiveTurn)
				}
				expectStarts(t, p, tc.queued, tc.texts...)
			})
		})
	}
}

type startedElsewhere string

func (turn startedElsewhere) apply(m *machine) {
	_, ts := m.thread(localThread)
	ts.starting = string(turn)
}

func TestFollowUpAdvancesWhenAPageShowsTheStartedTurnEnded(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		queueTwoBehindTurn(t, p)
		release := completeDuringInterrupt(t, p)
		page := holdSandboxReply(p, methodPage)
		p.owner.Submit(Refresh{Thread: localThread})
		synctest.Wait()
		p.owner.post(startedElsewhere("turn-1"))
		close(release)
		requireHeldPair(t, p, "before the page")
		page <- answer{result: rpc.HistoryPage{PathRevision: "path", Turns: []rpc.HistoryTurn{{TurnID: "turn-1", TurnRevision: "rev-1", Status: "completed", ItemsComplete: true}}}}
		expectStarts(t, p, 1, "first")
	})
}

func TestFollowUpTurnThatRanDuringRefreshKeepsItsSuccess(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.handle(methodTurnStart, turnStarted)
		openDisplayedTurn(p, "turn-1")
		link := p.link("local")
		p.event(link, "t1", "turn/completed", turnNote{Turn: liveTurn{ID: "turn-1", Status: "failed"}})
		open := holdSandboxReply(p, methodOpen)
		p.owner.Submit(Refresh{Thread: localThread})
		synctest.Wait()
		p.event(link, "t1", methodTurnStarted, turnNote{Turn: liveTurn{ID: "turn-2", Status: turnInProgress}})
		p.owner.Submit(Enqueue{Key: localDraft, Draft: Draft{Text: "first", Revision: 1}})
		release := delayInterruptReply(p)
		p.owner.Submit(Interrupt{Window: localDraft.Window, Thread: localThread, Turn: "turn-2"})
		synctest.Wait()
		p.event(link, "t1", "turn/completed", turnNote{Turn: liveTurn{ID: "turn-2", Status: "completed"}})
		open <- refreshReply(p, threadView(t, p, localThread).Applied, "")
		expectStarts(t, p, 1)
		close(release)
		expectStarts(t, p, 0, "first")
	})
}

func TestFollowUpSuccessQueuedBehindContentSurvivesRefresh(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		queueTwoBehindTurn(t, p)
		queueSandboxChoiceBehindContent(t, p)
		link := p.link("local")
		p.event(link, "t1", "turn/completed", turnNote{Turn: liveTurn{ID: "turn-1", Status: "completed"}})
		requireHeldPair(t, p, "completion behind the content fetch")
		open := holdSandboxReply(p, methodOpen)
		p.owner.Submit(Refresh{Thread: localThread})
		synctest.Wait()
		open <- refreshReply(p, p.next(link)-1, "")
		expectStarts(t, p, 1, "first")
	})
}

func TestFollowUpOutcomeBehindExpiredContent(t *testing.T) {
	completed := func(p *fakePort, turn, status string) {
		p.event(p.link("local"), "t1", methodTurnCompleted, turnNote{Turn: liveTurn{ID: turn, Status: status}})
	}
	for _, tc := range []struct {
		name   string
		early  bool
		events func(p *fakePort)
		queued int
		texts  []string
	}{
		{"success sends the waiting item", true, func(p *fakePort) { completed(p, "turn-1", "completed") }, 0, []string{"item"}},
		{"item added after the success waits", false, func(p *fakePort) { completed(p, "turn-1", "completed") }, 1, nil},
		{"newer failed turn cancels the success", true, func(p *fakePort) {
			completed(p, "turn-1", "completed")
			p.event(p.link("local"), "t1", methodTurnStarted, turnNote{Turn: liveTurn{ID: "turn-2", Status: turnInProgress}})
			completed(p, "turn-2", "failed")
		}, 1, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withOwner(t, func(t *testing.T, p *fakePort) {
				p.handle(methodTurnStart, turnStarted)
				openDisplayedTurn(p, "turn-1")
				item := Enqueue{Key: localDraft, Draft: Draft{Text: "item", Revision: 1}}
				if tc.early {
					p.owner.Submit(item)
				}
				content := queueSandboxChoiceBehindContent(t, p)
				tc.events(p)
				if !tc.early {
					p.owner.Submit(item)
				}
				expectStarts(t, p, 1)
				content <- answer{err: rpc.NativeKind(rpc.ErrorExpired)}
				expectStarts(t, p, tc.queued, tc.texts...)
			})
		})
	}
}

func TestThreadStopsBeingIdleWhenATurnStartWaitsBehindContent(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		queueTwoBehindTurn(t, p)
		link := p.link("local")
		p.event(link, "t1", methodTurnCompleted, turnNote{Turn: liveTurn{ID: "turn-1", Status: "failed"}})
		queueSandboxChoiceBehindContent(t, p)
		if tv := threadView(t, p, localThread); !tv.Idle {
			t.Fatal("a failed turn must leave the thread idle")
		}
		p.event(link, "t1", methodTurnStarted, turnNote{Turn: liveTurn{ID: "turn-2", Status: turnInProgress}})
		if tv := threadView(t, p, localThread); tv.Idle {
			t.Fatal("a turn that started behind blocked content left the thread idle")
		}
		p.owner.Submit(SendFollowUp{Key: localDraft, ID: followUpID(t, settled(p), localDraft, "first")})
		requireHeldPair(t, p, "release while a newer turn runs")
	})
}

func TestFollowUpOutcomeWhileReopeningAfterReconnect(t *testing.T) {
	for _, tc := range []struct {
		name    string
		turn    string
		status  string
		covered bool
		queued  int
		texts   []string
	}{
		{"success after the snapshot", "turn-1", "completed", false, 1, []string{"first"}},
		{"success covered by the snapshot", "turn-1", "completed", true, 1, []string{"first"}},
		{"failure after the snapshot", "turn-1", "failed", false, 2, nil},
		{"failure covered by the snapshot", "turn-1", "failed", true, 2, nil},
		{"success of a turn started while disconnected", "turn-7", "completed", true, 1, []string{"first"}},
		{"failure of a turn started while disconnected", "turn-7", "failed", true, 2, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withOwner(t, func(t *testing.T, p *fakePort) {
				queueTwoBehindTurn(t, p)
				p.lose("local", client.PhaseReconnecting)
				synctest.Wait()
				open := holdSandboxReply(p, methodOpen)
				if err := p.Connect("local"); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				link := p.link("local")
				ordinal := p.next(link)
				p.deliverEvent(link, ordinal, "t1", methodTurnCompleted, turnNote{Turn: liveTurn{ID: tc.turn, Status: tc.status}})
				requireHeldPair(t, p, "before the new snapshot")
				if tc.covered {
					open <- refreshReply(p, ordinal, "")
				} else {
					open <- refreshReply(p, ordinal-1, "turn-1")
				}
				expectStarts(t, p, tc.queued, tc.texts...)
			})
		})
	}
}

func TestFollowUpSuccessSurvivesAFailedReopen(t *testing.T) {
	for _, early := range []bool{true, false} {
		t.Run(fmt.Sprintf("completed before the failure %v", early), func(t *testing.T) {
			withOwner(t, func(t *testing.T, p *fakePort) {
				queueTwoBehindTurn(t, p)
				p.lose("local", client.PhaseReconnecting)
				synctest.Wait()
				open := holdSandboxReply(p, methodOpen)
				if err := p.Connect("local"); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				link := p.link("local")
				ordinal := p.next(link)
				finish := func() {
					p.deliverEvent(link, ordinal, "t1", methodTurnCompleted, turnNote{Turn: liveTurn{ID: "turn-1", Status: "completed"}})
				}
				if early {
					finish()
				}
				open <- answer{err: &rpc.RPCError{Code: -32000, Message: "snapshot limit"}}
				synctest.Wait()
				if !early {
					finish()
				}
				requireHeldPair(t, p, "after the failed reopen")
				p.owner.Submit(Refresh{Thread: localThread})
				synctest.Wait()
				open <- refreshReply(p, ordinal, "")
				expectStarts(t, p, 1, "first")
			})
		})
	}
}

func TestFollowUpReconnectCancelsAnUnusedAdvance(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		queueTwoBehindTurn(t, p)
		completeDuringInterrupt(t, p)
		first := followUpID(t, settled(p), localDraft, "first")
		p.lose("local", client.PhaseReconnecting)
		synctest.Wait()
		open := holdSandboxReply(p, methodOpen)
		if err := p.Connect("local"); err != nil {
			t.Fatal(err)
		}
		for _, mu := range settled(p).Mutations() {
			p.owner.Submit(Dismiss{OperationID: mu.OperationID})
		}
		if left := settled(p).Mutations(); len(left) != 0 {
			t.Fatalf("outstanding operations after dismissal: %+v", left)
		}
		p.owner.Submit(SendFollowUp{Key: localDraft, ID: first})
		requireHeldPair(t, p, "before the new snapshot")
		open <- refreshReply(p, 0, "")
		requireHeldPair(t, p, "after the new snapshot")
		p.owner.Submit(SendFollowUp{Key: localDraft, ID: first})
		expectStarts(t, p, 1, "first")
	})
}

func TestFollowUpFailedSteerHoldsUntilRestoredOrDismissed(t *testing.T) {
	for _, tc := range []struct {
		name   string
		settle func(id string) Intent
	}{
		{"restore", func(id string) Intent { return Restore{OperationID: id} }},
		{"dismiss", func(id string) Intent { return Dismiss{OperationID: id} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withOwner(t, func(t *testing.T, p *fakePort) {
				queueTwoBehindTurn(t, p)
				reply := holdSandboxReply(p, methodTurnSteer)
				p.owner.Submit(Steer{Key: localDraft, Turn: "turn-1", Draft: Draft{Text: "go left", Revision: 3}})
				synctest.Wait()
				p.event(p.link("local"), "t1", "turn/completed", turnNote{Turn: liveTurn{ID: "turn-1", Status: "completed"}})
				reply <- answer{err: &rpc.RPCError{Code: -32602, Message: "no active turn"}}
				failed := expectMutation(t, settled(p), MutationFailed)
				requireHeldPair(t, p, "failed steer")
				p.owner.Submit(tc.settle(failed.OperationID))
				expectStarts(t, p, 1, "first")
			})
		})
	}
}

func TestStatuslessCompletionOfALocalTurnLeavesSendNextUsable(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		queueTwoBehindTurn(t, p)
		link := p.link("local")
		p.event(link, "t1", "turn/completed", turnNote{Turn: liveTurn{ID: "turn-1", Status: "completed"}})
		expectStarts(t, p, 1, "first")
		p.event(link, "t1", methodTurnStarted, turnNote{Turn: liveTurn{ID: "turn-9", Status: turnInProgress}})
		p.event(link, "t1", "turn/completed", map[string]any{"turn": map[string]string{"id": "turn-9"}})
		expectStarts(t, p, 1, "first")
		p.event(link, "t1", "turn/completed", map[string]any{"turn": map[string]string{"status": "completed"}})
		expectStarts(t, p, 1, "first")
		if tv := threadView(t, p, localThread); !tv.Idle {
			t.Fatal("a turn that ended without a status must leave the thread idle")
		}
		p.owner.Submit(SendFollowUp{Key: localDraft, ID: followUpID(t, settled(p), localDraft, "second")})
		expectStarts(t, p, 0, "first", "second")
	})
}

func TestDisconnectedThreadIsNotIdle(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		queueTwoBehindTurn(t, p)
		p.event(p.link("local"), "t1", "turn/completed", turnNote{Turn: liveTurn{ID: "turn-1", Status: "failed"}})
		if tv := threadView(t, p, localThread); !tv.Idle {
			t.Fatal("a connected thread with a failed turn must be idle")
		}
		p.lose("local", client.PhaseReconnecting)
		synctest.Wait()
		if tv := threadView(t, p, localThread); tv.Idle {
			t.Fatal("a disconnected thread must not be idle")
		}
	})
}

func TestSendFollowUpReleasesOnlyTheSelectedIdleHeadOnce(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		queueTwoBehindTurn(t, p)
		v := settled(p)
		first, second := followUpID(t, v, localDraft, "first"), followUpID(t, v, localDraft, "second")
		p.owner.Submit(SendFollowUp{Key: localDraft, ID: first})
		requireHeldPair(t, p, "release during the running turn")
		link := p.link("local")
		p.event(link, "t1", "turn/completed", turnNote{Turn: liveTurn{ID: "turn-1", Status: "failed"}})
		p.owner.Submit(SendFollowUp{Key: localDraft, ID: second})
		requireHeldPair(t, p, "release of an item behind the head")
		p.owner.Submit(SendFollowUp{Key: DraftKey{Endpoint: "local", Window: "w2", Thread: "t1"}, ID: first})
		requireHeldPair(t, p, "release from another window")
		p.owner.Submit(SendFollowUp{Key: localDraft, ID: first})
		p.owner.Submit(SendFollowUp{Key: localDraft, ID: first})
		p.owner.Submit(SendFollowUp{Key: localDraft, ID: second})
		expectStarts(t, p, 1, "first")
	})
}

func TestFollowUpAddedToIdleThreadWaitsForRelease(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.handle(methodTurnStart, turnStarted)
		openDisplayedTurn(p, "turn-1")
		p.event(p.link("local"), "t1", "turn/completed", turnNote{Turn: liveTurn{ID: "turn-1", Status: "completed"}})
		p.owner.Submit(Enqueue{Key: localDraft, Draft: Draft{Text: "first", Revision: 1}})
		expectStarts(t, p, 1)
		p.owner.Submit(SendFollowUp{Key: localDraft, ID: followUpID(t, settled(p), localDraft, "first")})
		expectStarts(t, p, 0, "first")
	})
}

func TestFollowUpHoldRequiresKnownSuccess(t *testing.T) {
	for _, tc := range []struct {
		name string
		turn map[string]string
	}{
		{"failed", map[string]string{"id": "turn-1", "status": "failed"}},
		{"missing status", map[string]string{"id": "turn-1"}},
		{"unknown status", map[string]string{"id": "turn-1", "status": "unexpected"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withOwner(t, func(t *testing.T, p *fakePort) {
				queueTwoBehindTurn(t, p)
				p.event(p.link("local"), "t1", "turn/completed", map[string]any{"turn": tc.turn})
				requireHeldPair(t, p, tc.name)
				requireHoldSurvivesLateEvents(t, p)
			})
		})
	}
}

func TestFollowUpHoldOnlyCurrentSuccessAdvancesOnce(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		queueTwoBehindTurn(t, p)
		link := p.link("local")
		completed := turnNote{Turn: liveTurn{ID: "turn-1", Status: "completed"}}
		p.event(link, "t1", "turn/completed", completed)
		expectStarts(t, p, 1, "first")
		p.event(link, "t1", "turn/completed", completed)
		expectStarts(t, p, 1, "first")
		p.event(link, "t1", "turn/started", turnNote{Turn: liveTurn{ID: "turn-9", Status: turnInProgress}})
		p.event(link, "t1", "turn/completed", turnNote{Turn: liveTurn{ID: "turn-9", Status: "failed"}})
		expectStarts(t, p, 1, "first")
		p.event(link, "t1", "turn/completed", completed)
		expectStarts(t, p, 1, "first")
		if left := queued(settled(p), localDraft); !slices.Equal(left, []string{"second"}) {
			t.Fatalf("replayed success left %q queued, want [second]", left)
		}
	})
}

func TestFollowUpHoldKeepsWindowsSeparateAndOtherEndpointRunning(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		queueTwoBehindTurn(t, p)
		other := DraftKey{Endpoint: "local", Window: "w2", Thread: "t1"}
		box := DraftKey{Endpoint: "box", Window: "w1", Thread: "t1"}
		p.owner.Submit(OpenView{Window: other.Window, Thread: localThread})
		openStreaming(p, box.thread(), "busy")
		synctest.Wait()
		p.owner.Submit(Enqueue{Key: other, Draft: Draft{Text: "another window", Revision: 1}})
		p.owner.Submit(Enqueue{Key: box, Draft: Draft{Text: "remote", Revision: 1}})
		synctest.Wait()
		p.event(p.link("local"), "t1", "turn/completed", turnNote{Turn: liveTurn{ID: "turn-1", Status: "failed"}})
		requireHeldPair(t, p, "local failure")
		if sent := startTexts(p, "box"); len(sent) != 0 {
			t.Fatalf("before remote completion box sent %q", sent)
		}
		p.event(p.link("box"), "t1", "turn/completed", turnNote{Turn: liveTurn{ID: "turn-1", Status: "completed"}})
		requireHeldPair(t, p, "remote success")
		v := settled(p)
		if left := queued(v, other); !slices.Equal(left, []string{"another window"}) {
			t.Fatalf("other window queued %q, want [another window]", left)
		}
		if sent := startTexts(p, "box"); !slices.Equal(sent, []string{"remote"}) || len(v.FollowUps(box)) != 0 {
			t.Fatalf("box sent %q and queued %q, want only remote sent", sent, queued(v, box))
		}
	})
}

func TestFollowUpHoldReconnectWithoutOutcomeKeepsBothEndpointQueues(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.handle(methodTurnStart, turnStarted)
		boxThread := ThreadKey{Endpoint: "box", Thread: "t1"}
		remoteDraft := DraftKey{Endpoint: "box", Window: "w1", Thread: "t1"}
		openStreaming(p, localThread, "busy")
		openStreaming(p, boxThread, "busy")
		p.owner.Submit(Enqueue{Key: localDraft, Draft: Draft{Text: "a1", Revision: 1}})
		p.owner.Submit(Enqueue{Key: localDraft, Draft: Draft{Text: "a2", Revision: 2}})
		p.owner.Submit(Enqueue{Key: remoteDraft, Draft: Draft{Text: "b1", Revision: 1}})
		p.lose("local", client.PhaseReconnecting)
		v := settled(p)
		if !slices.Equal(queued(v, localDraft), []string{"a1", "a2"}) || !slices.Equal(queued(v, remoteDraft), []string{"b1"}) || len(p.calls(methodTurnStart)) != 0 {
			t.Fatalf("after the loss: queues %q %q with %d sends", queued(v, localDraft), queued(v, remoteDraft), len(p.calls(methodTurnStart)))
		}
		if err := p.Connect("local"); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		v = settled(p)
		if len(startTexts(p, "local")) != 0 || !slices.Equal(queued(v, localDraft), []string{"a1", "a2"}) {
			t.Fatalf("after the reconnect local sent %q and queues %q, want no sends and [a1 a2] queued", startTexts(p, "local"), queued(v, localDraft))
		}
		if len(startTexts(p, "box")) != 0 || !slices.Equal(queued(v, remoteDraft), []string{"b1"}) {
			t.Fatalf("the reconnect of local made box send %q and queue %q", startTexts(p, "box"), queued(v, remoteDraft))
		}
	})
}
