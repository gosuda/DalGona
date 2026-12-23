//go:build gui

package transcript

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const waitingRow = "? Waiting for your reply"

func TestLiveRowWaitsForTheUserUntilTheReply(t *testing.T) {
	withTranscript(t, questionTurn, func(t *testing.T, h *harness) {
		h.expect(waitingRow)
		if h.has(outcomeWorking) {
			t.Fatal("the row promised new output while the question was open")
		}
		h.d.event("t1", "serverRequest/resolved", map[string]any{"threadId": "t1", "requestId": "req-1", "resolution": "answered"})
		h.settle()
		h.expect(outcomeWorking)
		if h.has(waitingRow) {
			t.Fatal("the answered question still holds the row")
		}
	})
}

func TestLiveRowKeepsWorkingWhileAnotherCallRuns(t *testing.T) {
	withTranscript(t, func(d *daemon) []rpc.HistoryTurn {
		turns := questionTurn(d)
		turns[0] = frozenTurn("u1", rpc.StatusInProgress,
			d.header("q1", rpc.KindDynamic, map[string]any{"tool": "ask", "status": rpc.StatusInProgress}),
			d.header("cmd", rpc.KindCommand, map[string]any{"status": rpc.StatusInProgress}))
		return turns
	}, func(t *testing.T, h *harness) {
		h.expect(outcomeWorking)
		if h.has(waitingRow) {
			t.Fatal("a running command was reported as waiting for the user")
		}
	})
}

func TestOnlyAnOpenRequestOfThisTurnHoldsTheRow(t *testing.T) {
	tr := New(Deps{})
	t.Cleanup(tr.Close)
	own := state.ThreadKey{Endpoint: "local", Thread: "t1"}
	const question, permission = "item/tool/requestUserInput", "dalgona/workspace/requestPermission"
	cases := []struct {
		name     string
		thread   string
		turn     string
		method   string
		answered bool
		want     bool
	}{
		{"open", "t1", "u1", question, false, true},
		{"unknown target", "t1", "", question, false, true},
		{"permission without a turn", "t1", "", permission, false, false},
		{"answer sent", "t1", "u1", question, true, false},
		{"subagent thread", "t2", "u1", question, false, false},
		{"unknown target of a subagent", "t2", "", question, false, false},
		{"earlier turn", "t1", "u0", question, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tv := &state.ThreadView{
				Key: own,
				Requests: []state.RequestView{{
					Key: state.RequestKey{
						Thread:  state.ThreadKey{Endpoint: "local", Thread: c.thread},
						Request: "req-1",
					},
					Method:   c.method,
					Turn:     c.turn,
					Item:     "q1",
					Answered: c.answered,
				}},
			}
			if got := tr.awaitsUser(tv, state.TurnView{ID: "u1"}); got != c.want {
				t.Fatalf("awaitsUser() = %v, want %v", got, c.want)
			}
		})
	}
}

func nestedAskTurn(waiting string, running bool) func(*daemon) []rpc.HistoryTurn {
	return func(d *daemon) []rpc.HistoryTurn {
		details := []byte(`{"threadId":"t1","turnId":"u1","itemId":"` + waiting + `"}`)
		d.contents["req-1"] = details
		sum := sha256.Sum256(details)
		d.pending = []rpc.PendingRequest{{RequestID: "req-1", Method: "item/commandExecution/requestApproval", Details: rpc.ContentSummary{Total: rpc.FormatDecimal(uint64(len(details))), Digest: hex.EncodeToString(sum[:])}}}
		items := []rpc.ItemHeader{
			d.header("e1", rpc.KindDynamic, map[string]any{"tool": "eval", "status": rpc.StatusInProgress}),
			d.header("e1/1", rpc.KindCommand, map[string]any{"status": rpc.StatusInProgress}),
		}
		if waiting == "e1/1/2" {
			items = append(items, d.header("e1/1/2", rpc.KindCommand, map[string]any{"status": rpc.StatusInProgress}))
		}
		if running {
			items = append(items, d.header("cmd", rpc.KindCommand, map[string]any{"status": rpc.StatusInProgress}))
		}
		return []rpc.HistoryTurn{frozenTurn("u1", rpc.StatusInProgress, items...)}
	}
}

func TestLiveRowWaitsForANestedCall(t *testing.T) {
	for _, waiting := range []string{"e1/1", "e1/1/2"} {
		t.Run(waiting, func(t *testing.T) {
			withTranscript(t, nestedAskTurn(waiting, false), func(t *testing.T, h *harness) {
				h.expect(waitingRow)
				if h.has(outcomeWorking) {
					t.Fatalf("a waiting call %s left the row promising new output", waiting)
				}
			})
		})
	}
}

func TestLiveRowKeepsWorkingBesideANestedWaitingCall(t *testing.T) {
	withTranscript(t, nestedAskTurn("e1/1", true), func(t *testing.T, h *harness) {
		h.expect(outcomeWorking)
		if h.has(waitingRow) {
			t.Fatal("a running command beside the waiting call was reported as waiting")
		}
	})
}

func TestEndedTurnStopsWaitingWhenTheNextTurnStarts(t *testing.T) {
	withTranscript(t, questionTurn, func(t *testing.T, h *harness) {
		h.expect(waitingRow)
		h.d.event("t1", "serverRequest/resolved", map[string]any{"threadId": "t1", "requestId": "req-1", "resolution": "cancelled"})
		h.d.event("t1", "turn/completed", map[string]any{"turn": map[string]string{"id": "u1", "status": "interrupted"}})
		h.d.event("t1", "turn/started", map[string]any{"turn": map[string]any{"id": "u2", "status": "inProgress"}})
		h.settle()
		h.expect(outcomeStopped, outcomeWorking)
		if h.has(waitingRow) {
			t.Fatal("the ended turn still waits for a reply beside the new turn")
		}
	})
}

func TestLiveRowWaitsWhileTheRequestTargetIsUnknown(t *testing.T) {
	cases := []struct {
		name    string
		loading bool
		prepare func(*daemon)
	}{
		{"details unread", true, func(d *daemon) {
			d.historyGate = map[string]<-chan struct{}{"dalgona/request/details/read": make(chan struct{})}
		}},
		{"details fail to load", false, func(d *daemon) { delete(d.contents, "req-1") }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			withTranscript(t, func(d *daemon) []rpc.HistoryTurn {
				turns := questionTurn(d)
				c.prepare(d)
				return turns
			}, func(t *testing.T, h *harness) {
				tv, _ := h.d.owner.View().Thread(h.key)
				if len(tv.Requests) != 1 {
					t.Fatalf("want one request, got %+v", tv.Requests)
				}
				if rq := tv.Requests[0]; rq.Turn != "" || rq.Item != "" || rq.Loading != c.loading || (rq.Err != nil) == c.loading {
					t.Fatalf("the request is not in the %s state: %+v", c.name, rq)
				}
				h.expect(waitingRow)
				if h.has(outcomeWorking) {
					t.Fatal("the running owning call left the row promising new output")
				}
			})
		})
	}
}
