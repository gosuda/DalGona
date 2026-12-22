package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func keyStartReply(t *testing.T, command tea.Cmd, txID string) resultMsg {
	t.Helper()
	if command == nil {
		t.Fatal("Enter on the key field sent no request")
	}
	reply, ok := command().(resultMsg)
	if !ok || reply.op != "loginKeyStart" {
		t.Fatalf("key start reply = %#v, want a loginKeyStart result", reply)
	}
	reply.value = &rpc.AuthStatus{TransactionID: txID, State: rpc.AuthStateAwaitingInput}
	return reply
}

func TestLoginStaleKeyStartNeverTakesTheNextProviderKey(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := openLoginPanel(t, caller, "anthropic")
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	m = typeText(t, m, "sk-key-a")
	m, startA := drive(t, m, press(tea.KeyEnter, 0, ""))
	replyA := keyStartReply(t, startA, "tx-a")
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	m = typeText(t, m, "openai")
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	if m.login == nil || m.login.phase != loginAPIKey || m.login.provider.Target.ID != "openai" {
		t.Fatalf("login panel = %#v, want the openai key field", m.login)
	}
	m = typeText(t, m, "sk-key-b")
	m, startB := drive(t, m, press(tea.KeyEnter, 0, ""))
	replyB := keyStartReply(t, startB, "tx-b")
	caller.calls = nil
	m, command := drive(t, m, replyA)
	m = runPickCommand(t, m, command)
	m, command = drive(t, m, replyB)
	runPickCommand(t, m, command)
	cancelledA, submittedB := keyStartOutcome(t, caller.calls)
	if !cancelledA || !submittedB {
		t.Fatalf("calls = %#v, want tx-a cancelled and sk-key-b submitted into tx-b", caller.calls)
	}
}

func keyStartOutcome(t *testing.T, calls []callRecord) (cancelledA, submittedB bool) {
	t.Helper()
	for _, call := range calls {
		switch params := call.params.(type) {
		case rpc.AuthSubmitParams:
			if params.TransactionID != "tx-b" || params.Response.Value != "sk-key-b" {
				t.Fatalf("submit = %#v, want only sk-key-b into tx-b", params)
			}
			submittedB = true
		case rpc.AuthTransactionParams:
			if call.method == rpc.MethodAuthCancel && params.TransactionID == "tx-a" {
				cancelledA = true
			}
		}
	}
	return cancelledA, submittedB
}
