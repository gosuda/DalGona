package tui

import (
	"encoding/json/jsontext"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func agentStarted() notificationMsg {
	return newNotification("item/started", []byte(`{"threadId":"t1","turnId":"turn-1","startedAtMs":1,"item":{"type":"agentMessage","id":"a1","text":""}}`))
}

func agentDelta(delta string) notificationMsg {
	quoted, err := jsontext.AppendQuote(nil, delta)
	if err != nil {
		panic(err)
	}
	return newNotification("item/agentMessage/delta", []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"a1","delta":`+string(quoted)+`}`))
}

func agentCompleted(id, text string) notificationMsg {
	quoted, err := jsontext.AppendQuote(nil, text)
	if err != nil {
		panic(err)
	}
	return newNotification("item/completed", []byte(`{"threadId":"t1","turnId":"turn-1","completedAtMs":2,"item":{"type":"agentMessage","id":"`+id+`","text":`+string(quoted)+`}}`))
}

func TestRecoveredAnswerNeverPrintsOnlyTheObservedSuffix(t *testing.T) {
	t.Parallel()
	const answer = "Starting.\n\nMiddle.\n\nFinished."
	for cut := 0; cut <= len(answer); cut++ {
		m := playTerminal(newModel(nil, Options{}, nil))
		m.screen.width = 100
		m = loadThread(t, m)
		m, _ = drive(t, m, agentStarted())
		m, _ = drive(t, m, agentDelta(answer[:cut]))
		m, _ = drive(t, m, resultMsg{op: "resumed", value: resumedTurn()})
		m, _ = drive(t, m, agentStarted())
		m, _ = drive(t, m, agentDelta(answer[cut:]))
		m, _ = drive(t, m, agentCompleted("a1", answer))
		m, _ = drive(t, m, docSnapshotNotification(t, "t1", "a1", answer))
		var rows []string
		for _, row := range m.out.entries {
			if strings.HasPrefix(row.key, "block:") {
				rows = append(rows, strings.TrimSpace(stripANSI(row.text)))
			}
		}
		if got := strings.Join(rows, "\n\n"); got != answer {
			t.Fatalf("cut %d: printed %q, want %q", cut, got, answer)
		}
	}
}

func TestReconnectClearsLinkWarningAndRestoresLastTurnFailure(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"interrupted", "failed"} {
		root, err := newMachineModel(machineViewCatalog{}, Options{InitialMachine: "proof"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		m := &root.active.model
		m.screen.width, m.screen.height = 100, 30
		m.setThread("t1")
		root.Update(MachinePhase{Link: Link{Endpoint: "proof", Generation: 1}, Phase: "reconnecting"})
		root.Update(MachinePhase{Link: Link{Endpoint: "proof", Generation: 2}, Phase: "connected"})
		if strings.Contains(m.notice, "reconnecting") {
			t.Errorf("connected with stale warning %q", m.notice)
		}
		m.applyResumed(&resumedThread{Thread: rpc.Thread{ID: "t1", Status: rpc.ThreadStatus{Type: "idle"}, Turns: []rpc.Turn{{ID: "a", Status: "completed"}, {ID: "b", Status: status}}}})
		if m.thread.state != status {
			t.Errorf("after %s: got %q", status, m.thread.state)
		}
	}
}
