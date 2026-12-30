package state

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
)

func TestStaleSteerAndInterruptDoNotTargetNewTurn(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.handle(methodTurnSteer, func(_ context.Context, call portCall) (any, error) {
			return map[string]string{"turnId": call.params.(rpc.TurnSteerParams).ExpectedTurnID}, nil
		})
		p.handle(methodTurnInterrupt, func(context.Context, portCall) (any, error) {
			return map[string]string{}, nil
		})
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		synctest.Wait()
		link := p.link("local")
		p.event(link, "t1", "turn/started", turnNote{Turn: liveTurn{ID: "turn-a", Status: turnInProgress}})
		staleSteer := Steer{Key: localDraft, Draft: Draft{Text: "for turn a", Revision: 1}, Turn: "turn-a"}
		staleInterrupt := Interrupt{Window: "w1", Thread: localThread, Turn: "turn-a"}
		p.event(link, "t1", "turn/completed", turnNote{Turn: liveTurn{ID: "turn-a", Status: "completed"}})
		p.event(link, "t1", "turn/started", turnNote{Turn: liveTurn{ID: "turn-b", Status: turnInProgress}})
		p.owner.Submit(staleSteer)
		p.owner.Submit(staleInterrupt)
		v := settled(p)
		requireZeroTurnRPCs(t, p, v, "for turn a")
		p.owner.Submit(Steer{Key: localDraft, Draft: Draft{Text: "for turn b", Revision: 2}, Turn: "turn-b"})
		p.owner.Submit(Interrupt{Window: "w1", Thread: localThread, Turn: "turn-b"})
		settled(p)
		requireFreshTurnBRPCs(t, p)
	})
}

func requireZeroTurnRPCs(t *testing.T, p *fakePort, v *View, wantDraft string) {
	t.Helper()
	if len(p.calls(methodTurnSteer)) != 0 || len(p.calls(methodTurnInterrupt)) != 0 {
		t.Fatalf("stale actions sent %d steers and %d interrupts", len(p.calls(methodTurnSteer)), len(p.calls(methodTurnInterrupt)))
	}
	if v.Draft(localDraft).Text != wantDraft || len(v.Notices()) < 2 {
		t.Fatalf("stale actions left draft %q and notices %q", v.Draft(localDraft).Text, noticeTexts(v))
	}
}

func requireFreshTurnBRPCs(t *testing.T, p *fakePort) {
	t.Helper()
	steers := p.calls(methodTurnSteer)
	interrupts := p.calls(methodTurnInterrupt)
	if len(steers) != 1 || steers[0].params.(rpc.TurnSteerParams).ExpectedTurnID != "turn-b" {
		t.Fatalf("fresh steer calls = %+v, want ExpectedTurnID turn-b", steers)
	}
	if len(interrupts) != 1 || interrupts[0].params.(rpc.TurnInterruptParams).TurnID != "turn-b" {
		t.Fatalf("fresh interrupt calls = %+v, want TurnID turn-b", interrupts)
	}
}

func TestSteerFollowUpAdmitsQueuedPromptAndKeepsIndependentDraft(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.handle(methodTurnSteer, func(context.Context, portCall) (any, error) {
			return map[string]string{"turnId": "turn-1"}, nil
		})
		openStreaming(p, localThread, "working")
		chip := Attachment{ID: "c1", Kind: AttachmentText, Name: "log.txt", Text: "trace line"}
		p.owner.Submit(Enqueue{Key: localDraft, Draft: Draft{Text: "queued rev 1", Attachments: []Attachment{chip}, Revision: 1}})
		p.owner.Submit(PutDraft{Key: localDraft, Draft: Draft{Text: "editor rev 2", Revision: 2}})
		v := settled(p)
		id := followUpID(t, v, localDraft, "queued rev 1")
		p.owner.Submit(SteerFollowUp{Key: localDraft, ID: id, Turn: "turn-1"})
		p.owner.Submit(SteerFollowUp{Key: localDraft, ID: id, Turn: "turn-1"})
		v = settled(p)
		requireAdmittedQueuedSteer(t, p, v)
	})
}

func requireAdmittedQueuedSteer(t *testing.T, p *fakePort, v *View) {
	t.Helper()
	steers := p.calls(methodTurnSteer)
	if len(steers) != 1 {
		t.Fatalf("SteerFollowUp + repeat click sent %d steers, want 1", len(steers))
	}
	got := steers[0].params.(rpc.TurnSteerParams)
	if got.ExpectedTurnID != "turn-1" || len(got.Input) != 2 || got.Input[0].Text != "queued rev 1" || got.Input[1].Text != "trace line" {
		t.Fatalf("turn/steer params = %+v", got)
	}
	if len(v.FollowUps(localDraft)) != 0 || v.Draft(localDraft).Text != "editor rev 2" {
		t.Fatalf("queue = %+v, editor draft = %q, want empty queue and editor rev 2 preserved", v.FollowUps(localDraft), v.Draft(localDraft).Text)
	}
}

func TestSteerFollowUpPreservesQueuedItemOnFullBudgetOrTurnChange(t *testing.T) {
	t.Run("turnChangedBeforeClickConsumed", checkSteerFollowUpTurnChanged)
	t.Run("mutationBudgetFull", checkSteerFollowUpBudgetFull)
}

func checkSteerFollowUpTurnChanged(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.handle(methodTurnStart, turnStarted)
		openStreaming(p, localThread, "working")
		p.owner.Submit(Enqueue{Key: localDraft, Draft: Draft{Text: "head starts turn-2", Revision: 1}})
		p.owner.Submit(Enqueue{Key: localDraft, Draft: Draft{Text: "keep queued", Revision: 2}})
		p.owner.Submit(PutDraft{Key: localDraft, Draft: Draft{Text: "independent draft", Revision: 3}})
		id := followUpID(t, settled(p), localDraft, "keep queued")
		link := p.link("local")
		p.event(link, "t1", "turn/completed", turnNote{Turn: liveTurn{ID: "turn-1", Status: "completed"}})
		p.event(link, "t1", "turn/started", turnNote{Turn: liveTurn{ID: "turn-9", Status: turnInProgress}})
		p.owner.Submit(SteerFollowUp{Key: localDraft, ID: id, Turn: "turn-1"})
		v := settled(p)
		if len(p.calls(methodTurnSteer)) != 0 || followUpID(t, v, localDraft, "keep queued") != id || v.Draft(localDraft).Text != "independent draft" {
			t.Fatalf("turn mismatch sent %d steers, queue=%+v, draft=%q", len(p.calls(methodTurnSteer)), v.FollowUps(localDraft), v.Draft(localDraft).Text)
		}
	})
}

func checkSteerFollowUpBudgetFull(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		release := make(chan struct{})
		defer close(release)
		p.handle(methodTurnStart, func(ctx context.Context, _ portCall) (any, error) {
			select {
			case <-release:
				return map[string]string{}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		})
		openStreaming(p, localThread, "working")
		p.owner.Submit(Enqueue{Key: localDraft, Draft: Draft{Text: "keep on full budget", Revision: 1}})
		id := followUpID(t, settled(p), localDraft, "keep on full budget")
		other := DraftKey{Endpoint: "local", Window: "w2", Thread: "t2"}
		for i := 1; i <= pendingMutationLimit; i++ {
			p.owner.Submit(Send{Key: other, Draft: Draft{Text: fmt.Sprintf("fill-%d", i), Revision: uint64(i)}})
		}
		synctest.Wait()
		p.owner.Submit(SteerFollowUp{Key: localDraft, ID: id, Turn: "turn-1"})
		v := settled(p)
		if len(p.calls(methodTurnSteer)) != 0 || followUpID(t, v, localDraft, "keep on full budget") != id {
			t.Fatalf("full budget sent %d steers, queue=%+v", len(p.calls(methodTurnSteer)), v.FollowUps(localDraft))
		}
	})
}

func TestFollowUpsStayHeldAcrossInterruptFailureMissingStatusLateIdleAndReconnect(t *testing.T) {
	for _, status := range []string{"interrupted", "failed", "", "mystery"} {
		t.Run("status_"+status, func(t *testing.T) {
			checkHeldOutcome(t, status)
		})
	}
}

func checkHeldOutcome(t *testing.T, status string) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.handle(methodTurnStart, turnStarted)
		releaseInterrupt := make(chan struct{})
		p.handle(methodTurnInterrupt, func(ctx context.Context, _ portCall) (any, error) {
			if status != "interrupted" {
				return map[string]string{}, nil
			}
			select {
			case <-releaseInterrupt:
				return map[string]string{}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		})
		openStreaming(p, localThread, "working")
		p.owner.Submit(Enqueue{Key: localDraft, Draft: Draft{Text: "q1", Revision: 1}})
		p.owner.Submit(Enqueue{Key: localDraft, Draft: Draft{Text: "q2", Revision: 2}})
		synctest.Wait()
		if status == "interrupted" {
			p.owner.Submit(Interrupt{Window: "w1", Thread: localThread, Turn: "turn-1"})
			synctest.Wait()
		}
		link := p.link("local")
		p.event(link, "t1", "turn/completed", turnNote{Turn: liveTurn{ID: "turn-1", Status: status}})
		if status == "interrupted" {
			close(releaseInterrupt)
		}
		p.event(link, "t1", methodStatus, rpc.ThreadStatusChangedNotification{ThreadID: "t1", Seq: 2, Status: rpc.ThreadStatus{Type: "idle"}})
		v := settled(p)
		requireHeldQueue(t, p, v, "after outcome and late idle")
		p.lose("local", client.PhaseReconnecting)
		if err := p.Connect("local"); err != nil {
			t.Fatal(err)
		}
		v = settled(p)
		requireHeldQueue(t, p, v, "after reconnect")
	})
}

func requireHeldQueue(t *testing.T, p *fakePort, v *View, step string) {
	t.Helper()
	if len(p.calls(methodTurnStart)) != 0 || !v.FollowUpsHeld(localDraft) || !slices.Equal(queued(v, localDraft), []string{"q1", "q2"}) {
		t.Fatalf("%s: starts=%d held=%t queue=%v, want 0 starts, held=true, [q1 q2]", step, len(p.calls(methodTurnStart)), v.FollowUpsHeld(localDraft), queued(v, localDraft))
	}
}

func TestReleaseFollowUpsSendsHeadOnceAdvancesOnSuccessAndKeepsOtherQueuesIndependent(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		var seq int
		p.handle(methodTurnStart, func(context.Context, portCall) (any, error) {
			seq++
			return map[string]any{"turn": map[string]string{"id": fmt.Sprintf("turn-next-%d", seq), "status": turnInProgress}}, nil
		})
		win2 := DraftKey{Endpoint: "local", Window: "w2", Thread: "t1"}
		boxKey := DraftKey{Endpoint: "box", Window: "w1", Thread: "t1"}
		openStreaming(p, localThread, "working")
		p.owner.Submit(OpenView{Window: "w2", Thread: localThread})
		openStreaming(p, boxKey.thread(), "box working")
		p.owner.Submit(Enqueue{Key: localDraft, Draft: Draft{Text: "a1", Revision: 1}})
		p.owner.Submit(Enqueue{Key: localDraft, Draft: Draft{Text: "a2", Revision: 2}})
		p.owner.Submit(Enqueue{Key: win2, Draft: Draft{Text: "w2-1", Revision: 1}})
		p.owner.Submit(Enqueue{Key: boxKey, Draft: Draft{Text: "b1", Revision: 1}})
		synctest.Wait()
		p.event(p.link("local"), "t1", "turn/completed", turnNote{Turn: liveTurn{ID: "turn-1", Status: "failed"}})
		p.event(p.link("box"), "t1", "turn/completed", turnNote{Turn: liveTurn{ID: "turn-1", Status: "interrupted"}})
		settled(p)
		p.owner.Submit(ReleaseFollowUps{Key: localDraft})
		v := settled(p)
		requireReleasedOnceAndOthersHeld(t, p, v, win2, boxKey)
		p.event(p.link("local"), "t1", "turn/started", turnNote{Turn: liveTurn{ID: "turn-next-1", Status: turnInProgress}})
		p.event(p.link("local"), "t1", "turn/completed", turnNote{Turn: liveTurn{ID: "turn-next-1", Status: "completed"}})
		v = settled(p)
		if !slices.Equal(startTexts(p, "local"), []string{"a1", "a2"}) || len(v.FollowUps(localDraft)) != 0 || !v.FollowUpsHeld(win2) || !v.FollowUpsHeld(boxKey) {
			t.Fatalf("after normal success: local starts=%q localQueue=%v win2Held=%t boxHeld=%t", startTexts(p, "local"), queued(v, localDraft), v.FollowUpsHeld(win2), v.FollowUpsHeld(boxKey))
		}
	})
}

func requireReleasedOnceAndOthersHeld(t *testing.T, p *fakePort, v *View, win2, boxKey DraftKey) {
	t.Helper()
	if !slices.Equal(startTexts(p, "local"), []string{"a1"}) || !slices.Equal(queued(v, localDraft), []string{"a2"}) || v.FollowUpsHeld(localDraft) {
		t.Fatalf("explicit release: starts=%q queue=%q held=%t, want [a1], [a2], false", startTexts(p, "local"), queued(v, localDraft), v.FollowUpsHeld(localDraft))
	}
	if !v.FollowUpsHeld(win2) || !slices.Equal(queued(v, win2), []string{"w2-1"}) || !v.FollowUpsHeld(boxKey) || len(startTexts(p, "box")) != 0 {
		t.Fatalf("independent queues disturbed: win2Held=%t win2=%q boxHeld=%t boxStarts=%q", v.FollowUpsHeld(win2), queued(v, win2), v.FollowUpsHeld(boxKey), startTexts(p, "box"))
	}
}

func TestBlockedManifestKeepsDraftUnsavedAndPostCommitCleanupFailureKeepsSaved(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.MkdirAll(filepath.Join(dir, manifestName), 0o700); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
			p.owner.Submit(PutDraft{Key: localDraft, Draft: Draft{Text: "must commit first", Revision: 1}})
			v := settled(p)
			if !v.Unsaved(localDraft) {
				t.Fatal("draft cleared Unsaved although manifest rename failed")
			}
			mustRemove(t, filepath.Join(dir, manifestName))
			orphanDir := filepath.Join(dir, "deadbeef"+draftSuffix)
			if err := os.MkdirAll(filepath.Join(orphanDir, "nested"), 0o700); err != nil {
				t.Fatal(err)
			}
			p.owner.Submit(PutDraft{Key: localDraft, Draft: Draft{Text: "committed content", Revision: 2}})
			v = settled(p)
			requireCommittedWithCleanupDiagnostic(t, v)
			if err := os.RemoveAll(orphanDir); err != nil {
				t.Fatal(err)
			}
		})
	})
	v, _ := restoredView(t, dir)
	if v.Draft(localDraft).Text != "committed content" || v.Unsaved(localDraft) {
		t.Fatalf("restarted draft = %q unsaved=%t, want exact committed content and saved", v.Draft(localDraft).Text, v.Unsaved(localDraft))
	}
}

func requireCommittedWithCleanupDiagnostic(t *testing.T, v *View) {
	t.Helper()
	if v.Unsaved(localDraft) {
		t.Fatal("post-commit orphan cleanup failure marked committed draft Unsaved")
	}
	notices := noticeTexts(v)
	hasCleanup := slices.ContainsFunc(notices, func(s string) bool {
		return strings.Contains(s, "Saved open windows and drafts, but could not remove old restore files")
	})
	if !hasCleanup {
		t.Fatalf("expected post-commit cleanup diagnostic in %q", notices)
	}
}

func TestSettledSteerDoesNotSendFollowUpBeforePagedOutcome(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		openStreaming(p, localThread, "working")
		pageGate := make(chan struct{})
		p.handle(methodPage, func(ctx context.Context, _ portCall) (any, error) {
			select {
			case <-pageGate:
				return rpc.HistoryPage{Turns: []rpc.HistoryTurn{{TurnID: "turn-old", TurnRevision: "rev-old", Status: "failed", ItemsComplete: true}}, PathRevision: "path"}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		})
		p.handle(methodTurnSteer, func(ctx context.Context, call portCall) (any, error) {
			<-ctx.Done()
			return nil, &rpc.UnknownOutcomeError{Method: call.op.Method, OperationID: call.op.OperationID, Cause: ctx.Err()}
		})
		p.handle(methodOperationRead, func(context.Context, portCall) (any, error) {
			return rpc.OperationRecord{State: "succeeded", Method: methodTurnSteer, Result: mustJSON(t, map[string]string{"turnId": "turn-1"})}, nil
		})
		p.owner.Submit(Steer{Key: localDraft, Draft: Draft{Text: "adjust", Revision: 1}, Turn: "turn-1"})
		synctest.Wait()
		p.owner.Submit(Enqueue{Key: localDraft, Draft: Draft{Text: "hold me", Revision: 2}})
		p.lose("local", client.PhaseReconnecting)
		if err := p.Connect("local"); err != nil {
			t.Fatal(err)
		}
		settled(p)
		if len(p.calls(methodTurnStart)) != 0 {
			t.Fatalf("settled steer sent %d follow-up starts before paged outcome recovery", len(p.calls(methodTurnStart)))
		}
		close(pageGate)
		v := settled(p)
		if len(p.calls(methodTurnStart)) != 0 || !v.FollowUpsHeld(localDraft) {
			t.Fatalf("after paged failure: starts=%d held=%t, want none and held", len(p.calls(methodTurnStart)), v.FollowUpsHeld(localDraft))
		}
	})
}

func TestLateReleasedStartPreservesOutcomeHold(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		respond := make(chan struct{})
		p.handle(methodTurnStart, func(ctx context.Context, _ portCall) (any, error) {
			select {
			case <-respond:
				return map[string]any{"turn": map[string]string{"id": "turn-next", "status": turnInProgress}}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		})
		openStreaming(p, localThread, "working")
		p.owner.Submit(Enqueue{Key: localDraft, Draft: Draft{Text: "first", Revision: 1}})
		p.owner.Submit(Enqueue{Key: localDraft, Draft: Draft{Text: "second", Revision: 2}})
		link := p.link("local")
		p.event(link, "t1", "turn/completed", turnNote{Turn: liveTurn{ID: "turn-1", Status: "failed"}})
		settled(p)
		p.owner.Submit(ReleaseFollowUps{Key: localDraft})
		synctest.Wait()
		p.event(link, "t1", "turn/started", turnNote{Turn: liveTurn{ID: "turn-next", Status: turnInProgress}})
		p.event(link, "t1", "turn/completed", turnNote{Turn: liveTurn{ID: "turn-next", Status: "interrupted"}})
		synctest.Wait()
		close(respond)
		v := settled(p)
		if len(p.calls(methodTurnStart)) != 1 || !v.FollowUpsHeld(localDraft) || !slices.Equal(queued(v, localDraft), []string{"second"}) {
			t.Fatalf("late failed start: starts=%d held=%t queue=%q, want one, held, [second]", len(p.calls(methodTurnStart)), v.FollowUpsHeld(localDraft), queued(v, localDraft))
		}
	})
}

func TestDismissedFailedReleaseKeepsFollowUpsHeld(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		starts := 0
		p.handle(methodTurnStart, func(ctx context.Context, call portCall) (any, error) {
			starts++
			if starts == 1 {
				return turnStarted(ctx, call)
			}
			return nil, rpc.NativeKind(rpc.ErrorInvalidParams)
		})
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		synctest.Wait()
		p.owner.Submit(Send{Key: localDraft, Draft: Draft{Text: "first", Revision: 1}})
		synctest.Wait()
		p.owner.Submit(Enqueue{Key: localDraft, Draft: Draft{Text: "second", Revision: 2}})
		p.owner.Submit(Enqueue{Key: localDraft, Draft: Draft{Text: "third", Revision: 3}})
		p.event(p.link("local"), "t1", "turn/completed", turnNote{Turn: liveTurn{ID: "turn-9"}})
		p.owner.Submit(ReleaseFollowUps{Key: localDraft})
		v := settled(p)
		mu := expectMutation(t, v, MutationFailed)
		if len(p.calls(methodTurnStart)) != 2 {
			t.Fatalf("release sent %d starts, want initial plus rejected head", len(p.calls(methodTurnStart)))
		}
		p.owner.Submit(Dismiss{OperationID: mu.OperationID})
		v = settled(p)
		if len(p.calls(methodTurnStart)) != 2 || !v.FollowUpsHeld(localDraft) || !slices.Equal(queued(v, localDraft), []string{"third"}) {
			t.Fatalf("dismissed release: starts=%d held=%t queue=%q, want two, held, [third]", len(p.calls(methodTurnStart)), v.FollowUpsHeld(localDraft), queued(v, localDraft))
		}
	})
}

func TestFailedReleaseOfLastFollowUpDoesNotHoldLaterQueue(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		starts := 0
		p.handle(methodTurnStart, func(ctx context.Context, call portCall) (any, error) {
			starts++
			if starts == 2 {
				return nil, rpc.NativeKind(rpc.ErrorInvalidParams)
			}
			return turnStarted(ctx, call)
		})
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		synctest.Wait()
		p.owner.Submit(Send{Key: localDraft, Draft: Draft{Text: "first", Revision: 1}})
		synctest.Wait()
		p.owner.Submit(Enqueue{Key: localDraft, Draft: Draft{Text: "second", Revision: 2}})
		p.event(p.link("local"), "t1", "turn/completed", turnNote{Turn: liveTurn{ID: "turn-9"}})
		p.owner.Submit(ReleaseFollowUps{Key: localDraft})
		v := settled(p)
		mu := expectMutation(t, v, MutationFailed)
		p.owner.Submit(Dismiss{OperationID: mu.OperationID})
		settled(p)
		p.owner.Submit(Send{Key: localDraft, Draft: Draft{Text: "third", Revision: 3}})
		synctest.Wait()
		p.owner.Submit(Enqueue{Key: localDraft, Draft: Draft{Text: "fourth", Revision: 4}})
		p.event(p.link("local"), "t1", "turn/completed", turnNote{Turn: liveTurn{ID: "turn-9", Status: "completed"}})
		settled(p)
		if starts != 4 {
			t.Fatalf("turn starts = %d, want fourth queued prompt to start after the successful turn", starts)
		}
	})
}

func TestLateSaveAcknowledgmentClearsOnlyItsCommittedRevision(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		p := newFakePort(t)
		p.owner = New(func() {}, dir)
		release1 := make(chan struct{})
		release2 := make(chan struct{})
		entered1 := make(chan struct{})
		var calls int
		p.owner.persistGate = func(restoreImage) {
			calls++
			if calls == 1 {
				close(entered1)
				<-release1
				return
			}
			if calls == 2 {
				<-release2
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- p.owner.Run(ctx, p) }()
		p.owner.Submit(PutDraft{Key: localDraft, Draft: Draft{Text: "rev one", Revision: 1}})
		<-entered1
		p.owner.Submit(PutDraft{Key: localDraft, Draft: Draft{Text: "rev two", Revision: 2}})
		synctest.Wait()
		close(release1)
		synctest.Wait()
		if v := p.owner.View(); !v.Unsaved(localDraft) || v.Draft(localDraft).Text != "rev two" {
			t.Fatalf("after rev 1 committed while rev 2 pending: unsaved=%t draft=%q", v.Unsaved(localDraft), v.Draft(localDraft).Text)
		}
		close(release2)
		v := settled(p)
		if v.Unsaved(localDraft) {
			t.Fatal("after rev 2 committed, draft remained Unsaved")
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}

func sampleImageDataURL(size int, seed byte) (string, []byte) {
	raw := bytes.Repeat([]byte{seed, seed ^ 0x5a, 0x11, 0x80}, size/4+1)[:size]
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(raw), raw
}

func countFilesWithSuffix(t *testing.T, dir, suffix string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), suffix) {
			out = append(out, entry.Name())
		}
	}
	return out
}

func TestShared800KiBImageStoresOneBlobAndRoundTripsExactOrderAndBytes(t *testing.T) {
	dir := t.TempDir()
	imgURL, rawBytes := sampleImageDataURL(800<<10, 0x3c)
	first := Draft{
		Text: "inspect screenshot",
		Attachments: []Attachment{
			{ID: "txt-1", Kind: AttachmentText, Name: "note.txt", Text: "first note"},
			{ID: "img-1", Kind: AttachmentImage, Name: "shot-a.png", URL: imgURL},
		},
		Revision: 1,
	}
	second := Draft{
		Text: "compare layout",
		Attachments: []Attachment{
			{ID: "img-2", Kind: AttachmentImage, Name: "shot-b.png", URL: imgURL},
		},
		Revision: 1,
	}
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			p.owner.Submit(PutDraft{Key: localDraft, Draft: first})
			p.owner.Submit(PutDraft{Key: boxDraft, Draft: second})
			v := settled(p)
			if v.Unsaved(localDraft) || v.Unsaved(boxDraft) {
				t.Fatalf("800 KiB image drafts marked unsaved: local=%t box=%t", v.Unsaved(localDraft), v.Unsaved(boxDraft))
			}
		})
	})
	blobs := countFilesWithSuffix(t, dir, blobSuffix)
	wantImageBlob := blobFile(rawBytes)
	if !slices.Contains(blobs, wantImageBlob) || len(blobs) != 2 {
		t.Fatalf("stored blobs = %v, want shared image blob %s and one text blob only", blobs, wantImageBlob)
	}
	v, _ := restoredView(t, dir)
	if !slices.Equal(v.Draft(localDraft).Attachments, first.Attachments) || !slices.Equal(v.Draft(boxDraft).Attachments, second.Attachments) {
		t.Fatal("restored shared-image attachments did not preserve exact order or bytes")
	}
}

func TestInlineAttachmentDraftMigratesToBlobAndRemovesUnreferencedBlobAfterCommit(t *testing.T) {
	dir := t.TempDir()
	imgURL, rawBytes := sampleImageDataURL(256<<10, 0x71)
	inlineDraft := fmt.Sprintf(
		`{"endpoint":"local","window":"w1","thread":"t1","text":"legacy inline","attachments":[{"id":"i1","kind":1,"name":"old.png","url":%q}]}`,
		imgURL,
	)
	manifestJSON := fmt.Sprintf(
		`{"version":1,"endpoints":["local"],"windows":[{"id":"w1","threads":[{"endpoint":"local","thread":"t1"}]}],"drafts":[{"endpoint":"local","window":"w1","thread":"t1","file":%q}]}`,
		draftFile(localDraft),
	)
	mustWrite(t, filepath.Join(dir, draftFile(localDraft)), inlineDraft)
	mustWrite(t, filepath.Join(dir, manifestName), manifestJSON)
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			v := settled(p)
			if got := v.Draft(localDraft); got.Text != "legacy inline" || len(got.Attachments) != 1 || got.Attachments[0].URL != imgURL {
				t.Fatalf("legacy inline draft restored as %+v", got)
			}
			p.owner.Submit(PutDraft{Key: localDraft, Draft: Draft{Text: "migrated prompt", Attachments: v.Draft(localDraft).Attachments, Revision: 1}})
			settled(p)
		})
	})
	if blobs := countFilesWithSuffix(t, dir, blobSuffix); !slices.Equal(blobs, []string{blobFile(rawBytes)}) {
		t.Fatalf("after migration blobs = %v, want [%s]", blobs, blobFile(rawBytes))
	}
	v, _ := restoredView(t, dir)
	if got := v.Draft(localDraft); got.Text != "migrated prompt" || len(got.Attachments) != 1 || got.Attachments[0].URL != imgURL {
		t.Fatalf("restarted migrated draft = %+v", got)
	}
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			p.owner.Submit(PutDraft{Key: localDraft, Draft: Draft{Revision: 2}})
			settled(p)
		})
	})
	if blobs := countFilesWithSuffix(t, dir, blobSuffix); len(blobs) != 0 {
		t.Fatalf("unreferenced blobs remained after manifest commit: %v", blobs)
	}
}

func TestMissingReferencedBlobSurfacesAffectedDraftAndRestoresOthersIntact(t *testing.T) {
	dir := t.TempDir()
	urlA, rawA := sampleImageDataURL(64<<10, 0x12)
	urlB, _ := sampleImageDataURL(64<<10, 0x34)
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			p.owner.Submit(PutDraft{Key: localDraft, Draft: Draft{Text: "affected", Attachments: []Attachment{{ID: "a", Kind: AttachmentImage, Name: "a.png", URL: urlA}}, Revision: 1}})
			p.owner.Submit(PutDraft{Key: boxDraft, Draft: Draft{Text: "intact", Attachments: []Attachment{{ID: "b", Kind: AttachmentImage, Name: "b.png", URL: urlB}}, Revision: 1}})
			settled(p)
		})
	})
	mustRemove(t, filepath.Join(dir, blobFile(rawA)))
	v, _ := restoredView(t, dir)
	local := v.Draft(localDraft)
	if local.Text != "affected" || len(local.Attachments) != 1 || !local.Attachments[0].Missing() || v.Draft(boxDraft).Text != "intact" || len(v.Draft(boxDraft).Attachments) != 1 || v.Draft(boxDraft).Attachments[0].URL != urlB {
		t.Fatalf("after removing one blob: local=%+v box=%+v", local, v.Draft(boxDraft))
	}
	notices := noticeTexts(v)
	if len(notices) != 1 || !strings.Contains(notices[0], "thread t1 on local") {
		t.Fatalf("missing blob notices = %q, want one notice for thread t1 on local", notices)
	}
}

func TestDraftTextAndAttachmentBlobBudgetsAtLimitAndOneByteOver(t *testing.T) {
	t.Run("draftTextBudget", func(t *testing.T) {
		dir := t.TempDir()
		emptyJSON := draftBody(localDraft, "")
		maxTextLen := draftFileLimit - len(emptyJSON)
		fits := Draft{Text: strings.Repeat("d", maxTextLen), Revision: 1}
		over := Draft{Text: strings.Repeat("d", maxTextLen+1), Revision: 2}
		checkLimitAndOver(t, dir, fits, over)
	})
	t.Run("attachmentBlobBudget", checkAttachmentBlobBudgetLimitAndOver)
}

func buildFullAttachmentBudgetImage() (restoreImage, []DraftKey) {
	const chunkSize = 8 << 20
	const chunks = attachmentBudget / chunkSize
	var keys []DraftKey
	img := restoreImage{
		windows: map[WindowID][]ThreadKey{},
		frames:  map[WindowID]WindowFrame{},
		drafts:  map[DraftKey]Draft{},
	}
	for i := range chunks {
		buf := make([]byte, chunkSize)
		binary.BigEndian.PutUint32(buf, uint32(i+1))
		key := DraftKey{Endpoint: "local", Window: "w1", Thread: fmt.Sprintf("b-%02d", i)}
		keys = append(keys, key)
		img.drafts[key] = Draft{
			Text:        "chunk",
			Attachments: []Attachment{{ID: "c", Kind: AttachmentText, Name: "chunk.bin", Text: string(buf)}},
			Revision:    1,
		}
	}
	return img, keys
}

func checkAttachmentBlobBudgetLimitAndOver(t *testing.T) {
	dir := t.TempDir()
	const chunks = attachmentBudget / (8 << 20)
	img, keys := buildFullAttachmentBudgetImage()
	written := map[string]draftDigest{}
	res := writeRestore(dir, img, &draftStore{known: written, held: map[DraftKey]draftCost{}})
	if !res.manifestCommitted || len(res.committed) != chunks {
		t.Fatalf("exact 64 MiB attachment budget committed %d/%d drafts (err=%v)", len(res.committed), chunks, res.saveErr)
	}
	restored, _ := loadRestore(dir)
	if len(restored.drafts) != chunks || len(restored.problems) != 0 {
		t.Fatalf("exact 64 MiB restore loaded %d drafts with problems %q", len(restored.drafts), restored.problems)
	}
	overKey := DraftKey{Endpoint: "local", Window: "w1", Thread: "z-over"}
	img.drafts[overKey] = Draft{
		Text:        "one byte over",
		Attachments: []Attachment{{ID: "o", Kind: AttachmentText, Name: "over.txt", Text: "x"}},
		Revision:    1,
	}
	m := newMachine()
	for k, d := range img.drafts {
		m.drafts[k] = d
	}
	writeRestore(dir, img, &draftStore{known: written, held: map[DraftKey]draftCost{}}).apply(m)
	v := m.view()
	if !v.Unsaved(overKey) || v.Draft(overKey).Text != "one byte over" || v.Unsaved(keys[0]) {
		t.Fatalf("64 MiB + 1 byte: overUnsaved=%t firstUnsaved=%t", v.Unsaved(overKey), v.Unsaved(keys[0]))
	}
}

func checkLimitAndOver(t *testing.T, dir string, fits, over Draft) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			p.owner.Submit(PutDraft{Key: localDraft, Draft: fits})
			if v := settled(p); v.Unsaved(localDraft) {
				t.Fatal("draft at exact 1 MiB limit was marked Unsaved")
			}
			p.owner.Submit(PutDraft{Key: localDraft, Draft: over})
			if v := settled(p); !v.Unsaved(localDraft) || len(v.Draft(localDraft).Text) != len(over.Text) {
				t.Fatalf("draft 1 byte over limit: unsaved=%t len=%d", v.Unsaved(localDraft), len(v.Draft(localDraft).Text))
			}
		})
	})
}

func TestBlankStatusCompletionHoldsFollowUpsAndAllowsExplicitRelease(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		var starts int
		p.handle(methodTurnStart, func(context.Context, portCall) (any, error) {
			starts++
			return map[string]any{"turn": map[string]string{"id": fmt.Sprintf("gui-turn-%d", starts), "status": turnInProgress}}, nil
		})
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		settled(p)
		p.owner.Submit(Send{Key: localDraft, Draft: Draft{Text: "initial", Revision: 1}})
		synctest.Wait()
		p.event(p.link("local"), "t1", "turn/started", turnNote{Turn: liveTurn{ID: "gui-turn-1", Status: turnInProgress}})
		p.owner.Submit(Enqueue{Key: localDraft, Draft: Draft{Text: "after-blank", Revision: 2}})
		synctest.Wait()
		p.event(p.link("local"), "t1", "turn/completed", turnNote{Turn: liveTurn{ID: "gui-turn-1", Status: ""}})
		v := settled(p)
		if !v.FollowUpsHeld(localDraft) || starts != 1 {
			t.Fatalf("after blank-status completion: held=%t starts=%d, want true and 1", v.FollowUpsHeld(localDraft), starts)
		}
		p.owner.Submit(ReleaseFollowUps{Key: localDraft})
		v = settled(p)
		if starts != 2 || v.FollowUpsHeld(localDraft) || len(v.FollowUps(localDraft)) != 0 {
			t.Fatalf("release after blank-status completion: starts=%d held=%t queue=%v, want 2, false, empty", starts, v.FollowUpsHeld(localDraft), queued(v, localDraft))
		}
	})
}

func TestReconnectHoldsFollowUpsFromPagedFailedTurn(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		var starts int
		p.handle(methodTurnStart, func(context.Context, portCall) (any, error) {
			starts++
			return map[string]any{"turn": map[string]string{"id": fmt.Sprintf("gui-turn-%d", starts), "status": turnInProgress}}, nil
		})
		openStreaming(p, localThread, "working")
		p.owner.Submit(Enqueue{Key: localDraft, Draft: Draft{Text: "after-drop", Revision: 1}})
		synctest.Wait()
		p.handle(methodPage, func(context.Context, portCall) (any, error) {
			return rpc.HistoryPage{
				PathRevision: "path",
				Turns: []rpc.HistoryTurn{{
					TurnID: "turn-1", TurnRevision: "r1", Status: "failed",
					FirstItemIndex: 0, NextItemIndex: 0, ItemsComplete: true,
				}},
			}, nil
		})
		p.lose("local", client.PhaseReconnecting)
		if err := p.Connect("local"); err != nil {
			t.Fatal(err)
		}
		v := settled(p)
		if starts != 0 || !v.FollowUpsHeld(localDraft) || !slices.Equal(queued(v, localDraft), []string{"after-drop"}) {
			t.Fatalf("after reconnect with paged failed turn: starts=%d held=%t queue=%v, want 0, true, [after-drop]", starts, v.FollowUpsHeld(localDraft), queued(v, localDraft))
		}
	})
}

func TestSaveRewritesSameSizeCorruptedBlobBeforeAcknowledgingDraft(t *testing.T) {
	dir := t.TempDir()
	imgURL, _ := sampleImageDataURL(64, 0x3c)
	att := Attachment{ID: "img1", Kind: AttachmentImage, Name: "a.png", URL: imgURL}
	synctest.Test(t, func(t *testing.T) {
		runOwner(t, dir, func(t *testing.T, p *fakePort) {
			p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
			p.owner.Submit(PutDraft{Key: localDraft, Draft: Draft{Text: "v1", Attachments: []Attachment{att}, Revision: 1}})
			if v := settled(p); v.Unsaved(localDraft) {
				t.Fatal("initial draft unexpectedly unsaved")
			}
			_, payload := attachmentPayload(att)
			bpath := filepath.Join(dir, blobFile(payload))
			corrupt := bytes.Repeat([]byte{'X'}, len(payload))
			if err := os.WriteFile(bpath, corrupt, 0o600); err != nil {
				t.Fatal(err)
			}
			p.owner.Submit(PutDraft{Key: localDraft, Draft: Draft{Text: "v2", Attachments: []Attachment{att}, Revision: 2}})
			if v := settled(p); v.Unsaved(localDraft) {
				t.Fatal("updated draft unexpectedly unsaved")
			}
		})
	})
	v, _ := restoredView(t, dir)
	if v.Draft(localDraft).Text != "v2" || len(v.Draft(localDraft).Attachments) != 1 || v.Draft(localDraft).Attachments[0].URL != imgURL {
		t.Fatalf("restored draft after same-size blob corruption = %+v, want v2 with attachment intact", v.Draft(localDraft))
	}
}
