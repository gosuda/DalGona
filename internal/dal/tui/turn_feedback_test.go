package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type turnFeedbackCaller struct {
	fakeCaller
	steerErr     error
	interruptErr error
	steerTurn    string
	steerTurnSet bool
	starts       int
}

func (c *turnFeedbackCaller) Call(_ context.Context, method string, params, result any) error {
	switch method {
	case "turn/steer":
		return c.callSteer(params, result)
	case "turn/interrupt":
		return c.callInterrupt(params)
	case "turn/start":
		return c.callStart(params, result)
	default:
		return c.fakeCaller.Call(context.Background(), method, params, result)
	}
}

func (c *turnFeedbackCaller) callSteer(params, result any) error {
	c.calls = append(c.calls, callRecord{method: "turn/steer", params: params})
	if c.steerErr != nil {
		return c.steerErr
	}
	c.setSteerTurn(params, result)
	return nil
}

func (c *turnFeedbackCaller) setSteerTurn(params, result any) {
	out, ok := result.(*rpc.TurnSteerResponse)
	if !ok {
		return
	}
	if c.steerTurnSet {
		out.TurnID = c.steerTurn
		return
	}
	if p, ok := params.(rpc.TurnSteerParams); ok {
		out.TurnID = p.ExpectedTurnID
	}
}

func (c *turnFeedbackCaller) callInterrupt(params any) error {
	c.calls = append(c.calls, callRecord{method: "turn/interrupt", params: params})
	return c.interruptErr
}

func (c *turnFeedbackCaller) callStart(params, result any) error {
	c.starts++
	c.calls = append(c.calls, callRecord{method: "turn/start", params: params})
	if out, ok := result.(*rpc.TurnStartResponse); ok {
		out.Turn = rpc.Turn{ID: fmt.Sprintf("turn-%d", c.starts), Status: "inProgress"}
	}
	return nil
}

func methodCallCount(c *turnFeedbackCaller, method string) int {
	n := 0
	for _, call := range c.calls {
		if call.method == method {
			n++
		}
	}
	return n
}

func requireCallCount(t *testing.T, c *turnFeedbackCaller, method string, want int) {
	t.Helper()
	if got := methodCallCount(c, method); got != want {
		t.Fatalf("%s calls = %d, want %d", method, got, want)
	}
}

func steerCallParams(t *testing.T, c *turnFeedbackCaller, index int) rpc.TurnSteerParams {
	t.Helper()
	var steers []rpc.TurnSteerParams
	for _, call := range c.calls {
		if call.method != "turn/steer" {
			continue
		}
		params, ok := call.params.(rpc.TurnSteerParams)
		if !ok {
			t.Fatalf("steer call params = %T, want rpc.TurnSteerParams", call.params)
		}
		steers = append(steers, params)
	}
	if index >= len(steers) {
		t.Fatalf("steer calls = %d, want at least %d", len(steers), index+1)
	}
	return steers[index]
}

func requireSteerParams(t *testing.T, c *turnFeedbackCaller, index int, text string) {
	t.Helper()
	params := steerCallParams(t, c, index)
	if params.ExpectedTurnID != "turn-1" || len(params.Input) != 1 || params.Input[0].Text != text {
		t.Fatalf("steer call %d = %#v, want turn-1 with %q", index, params, text)
	}
}

func runningFeedbackModel(t *testing.T, caller *turnFeedbackCaller) model {
	t.Helper()
	m := panelPicker(t, caller)
	m.screen.width = 120
	m, _ = drive(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}`)))
	return m
}

func dispatchSteer(t *testing.T, m model, text string) (model, tea.Cmd) {
	t.Helper()
	m, cmd := drive(t, typeText(t, m, text), press(tea.KeyEnter, 0, ""))
	if cmd == nil {
		t.Fatal("Enter while running sent no steer command")
	}
	if got := m.input.composer.Value(); got != "" {
		t.Fatalf("composer after steer dispatch = %q, want empty before the answer", got)
	}
	return m, cmd
}

func printUserInstruction(t *testing.T, m model, turnID, itemID, text string) model {
	t.Helper()
	payload := fmt.Sprintf(`{"threadId":"t1","turnId":%q,"completedAtMs":1,"item":{"type":"userMessage","id":%q,"text":%q}}`, turnID, itemID, text)
	m, _ = drive(t, m, newNotification("item/completed", []byte(payload)))
	return m
}

func steeringEntries(m model) []entry {
	return entriesWithText(m, "Steering")
}

func indexOfEntryKey(m model, key string) int {
	for i, e := range m.out.entries {
		if e.key == key {
			return i
		}
	}
	return -1
}

func liveRowMatches(t *testing.T, m model, phrase string, contains bool) {
	t.Helper()
	row := stripANSI(m.liveRow())
	if strings.Contains(row, phrase) != contains {
		t.Fatalf("live row %q contains %q = %t, want %t", row, phrase, !contains, contains)
	}
}

func requireRowContains(t *testing.T, m model, phrase string) {
	t.Helper()
	liveRowMatches(t, m, phrase, true)
}

func requireRowMissing(t *testing.T, m model, phrase string) {
	t.Helper()
	liveRowMatches(t, m, phrase, false)
}

func liveTagMatches(t *testing.T, m model, phrase string, contains bool) {
	t.Helper()
	tag := stripANSI(m.liveTag())
	if strings.Contains(tag, phrase) != contains {
		t.Fatalf("live tag %q contains %q = %t, want %t", tag, phrase, !contains, contains)
	}
}

func requireTagContains(t *testing.T, m model, phrase string) {
	t.Helper()
	liveTagMatches(t, m, phrase, true)
}

func requireTagMissing(t *testing.T, m model, phrase string) {
	t.Helper()
	liveTagMatches(t, m, phrase, false)
}

func steerAcceptedMatches(t *testing.T, m model, accepted bool) {
	t.Helper()
	if m.thread.steerAccepted != accepted {
		t.Fatalf("steerAccepted = %t, want %t", m.thread.steerAccepted, accepted)
	}
	liveRowMatches(t, m, "New instruction accepted", accepted)
}

func requireSteerAccepted(t *testing.T, m model) {
	t.Helper()
	steerAcceptedMatches(t, m, true)
}

func requireSteerNotAccepted(t *testing.T, m model) {
	t.Helper()
	steerAcceptedMatches(t, m, false)
}

func requireSteerRetained(t *testing.T, m model) {
	t.Helper()
	if !m.thread.steerAccepted {
		t.Fatal("steerAccepted = false, want retained until a correlated instruction or turn end")
	}
}

func singleSteeringReceipt(t *testing.T, m model) entry {
	t.Helper()
	receipts := steeringEntries(m)
	if len(receipts) != 1 {
		t.Fatalf("Steering receipts = %d (%+v), want 1", len(receipts), receipts)
	}
	if receipts[0].key == "" {
		t.Fatal("Steering receipt has an empty key, want a keyed receipt")
	}
	return receipts[0]
}

func requireSteeringReceipt(t *testing.T, m model, forbidden string) entry {
	t.Helper()
	receipt := singleSteeringReceipt(t, m)
	if strings.Contains(stripANSI(receipt.text), forbidden) {
		t.Fatalf("Steering receipt %q repeats the instruction %q", stripANSI(receipt.text), forbidden)
	}
	return receipt
}

func requireNoSteeringReceipts(t *testing.T, m model) {
	t.Helper()
	if got := steeringEntries(m); len(got) != 0 {
		t.Fatalf("Steering receipts = %+v, want none", got)
	}
}

func requireTwoSteeringReceipts(t *testing.T, m model, forbidden string) []entry {
	t.Helper()
	receipts := steeringEntries(m)
	if len(receipts) != 2 {
		t.Fatalf("Steering receipts = %d (%+v), want 2", len(receipts), receipts)
	}
	if receipts[0].key == "" || receipts[1].key == "" || receipts[0].key == receipts[1].key {
		t.Fatalf("Steering receipt keys = %q and %q, want two distinct nonempty keys", receipts[0].key, receipts[1].key)
	}
	for _, receipt := range receipts {
		if strings.Contains(stripANSI(receipt.text), forbidden) {
			t.Fatalf("Steering receipt %q repeats the instruction %q", stripANSI(receipt.text), forbidden)
		}
	}
	return receipts
}

func requireEntriesWithText(t *testing.T, m model, text string, want int) {
	t.Helper()
	if got := entriesWithText(m, text); len(got) != want {
		t.Fatalf("entries containing %q = %d, want %d", text, len(got), want)
	}
}

func requireReceiptBesideInstruction(t *testing.T, m model, instruction string) {
	t.Helper()
	instructions := entriesWithText(m, instruction)
	if len(instructions) != 1 {
		t.Fatalf("entries containing the instruction = %d, want 1", len(instructions))
	}
	receipt := singleSteeringReceipt(t, m)
	delta := indexOfEntryKey(m, receipt.key) - indexOfEntryKey(m, instructions[0].key)
	if delta < 0 {
		delta = -delta
	}
	if delta != 1 {
		t.Fatalf("receipt is %d entries from the instruction, want adjacent", delta)
	}
}

func confirmedSteerModel(t *testing.T, text string) (model, *turnFeedbackCaller) {
	t.Helper()
	caller := new(turnFeedbackCaller)
	m := runningFeedbackModel(t, caller)
	m, cmd := dispatchSteer(t, m, text)
	m = runCommand(t, m, cmd, "missing confirmed steer")
	return m, caller
}

func firstEscHint(t *testing.T, m model, caller *turnFeedbackCaller) model {
	t.Helper()
	calls := methodCallCount(caller, "turn/interrupt")
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if m.hint.text != "Esc again to interrupt" {
		t.Fatalf("first Esc hint = %q, want Esc again to interrupt", m.hint.text)
	}
	requireCallCount(t, caller, "turn/interrupt", calls)
	if m.thread.interruptPending {
		t.Fatal("interruptPending after first Esc = true, want false")
	}
	return m
}

func TestKeysBreaksInterruptGuard(t *testing.T) {
	t.Parallel()
	caller := new(turnFeedbackCaller)
	m := firstEscHint(t, runningFeedbackModel(t, caller), caller)
	m, _ = drive(t, m, press(tea.KeyF1, 0, ""))
	m, _ = drive(t, m, press(tea.KeyF1, 0, ""))
	firstEscHint(t, m, caller)
}

func TestSuspendDrainsConfirmedSteer(t *testing.T) {
	t.Parallel()
	m := runningFeedbackModel(t, new(turnFeedbackCaller))
	m, cmd := dispatchSteer(t, m, "correction")
	m = printUserInstruction(t, m, "turn-1", "u1", "correction")
	m, _ = drive(t, m, press('z', tea.ModCtrl, ""))
	if !m.suspending || len(m.out.held) == 0 {
		t.Fatal("suspend did not wait for the steering reply")
	}
	m = runCommand(t, m, cmd, "missing confirmation")
	if len(m.out.held) != 0 {
		t.Fatal("steering reply left suspension blocked")
	}
	requireReceiptBesideInstruction(t, m, "correction")
}

func TestEarlySteerRequiresTrackedTurn(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"turn-1", "turn-99"} {
		t.Run(id, func(t *testing.T) {
			t.Parallel()
			caller := &turnFeedbackCaller{steerTurn: id, steerTurnSet: true}
			m := panelPicker(t, caller)
			m.screen.width = 120
			m, start := drive(t, typeText(t, m, "opening prompt"), press(tea.KeyEnter, 0, ""))
			m, cmd := dispatchSteer(t, m, "correction")
			m = runCommand(t, m, cmd, "missing confirmation")
			requireSteerNotAccepted(t, m)
			requireNoSteeringReceipts(t, m)
			m = runCommand(t, m, start, "missing start")
			if id != "turn-1" {
				requireSteerNotAccepted(t, m)
				requireNoSteeringReceipts(t, m)
				return
			}
			requireSteerAccepted(t, m)
			m = printUserInstruction(t, m, id, "u1", "opening prompt")
			m = printUserInstruction(t, m, id, "u2", "correction")
			requireReceiptBesideInstruction(t, m, "correction")
		})
	}
}

func TestSteerBeforeOpeningPromptCompletion(t *testing.T) {
	t.Parallel()
	caller := new(turnFeedbackCaller)
	m := panelPicker(t, caller)
	m.screen.width = 120
	m, _ = drive(t, typeText(t, m, "opening prompt"), press(tea.KeyEnter, 0, ""))
	m, _ = drive(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}`)))
	m, cmd := dispatchSteer(t, m, "correction")
	m = printUserInstruction(t, m, "turn-1", "u1", "opening prompt")
	m = runCommand(t, m, cmd, "missing confirmation")
	m.commit("tool", []string{"tool output"})
	m = printUserInstruction(t, m, "turn-1", "u2", "correction")
	requireReceiptBesideInstruction(t, m, "correction")
	requireSteerNotAccepted(t, m)
}

func TestConfirmedSteerReceiptBesidePrintedInstruction(t *testing.T) {
	t.Parallel()
	caller := new(turnFeedbackCaller)
	m := runningFeedbackModel(t, caller)
	m, cmd := dispatchSteer(t, m, "use the blue file")
	requireSteerNotAccepted(t, m)
	requireCallCount(t, caller, "turn/steer", 0)
	m = printUserInstruction(t, m, "turn-1", "u1", "use the blue file")
	m = runCommand(t, m, cmd, "missing confirmed steer")
	requireSteerAccepted(t, m)
	requireSteerParams(t, caller, 0, "use the blue file")
	requireSteeringReceipt(t, m, "use the blue file")
	requireReceiptBesideInstruction(t, m, "use the blue file")
	m = completeTurn(t, m, "turn-1")
	requireSteerNotAccepted(t, m)
	requireCallCount(t, caller, "turn/steer", 1)
}

func TestConfirmedSteerReceiptBesideDifferentlyWordedInstruction(t *testing.T) {
	t.Parallel()
	caller := new(turnFeedbackCaller)
	m := runningFeedbackModel(t, caller)
	m, cmd := dispatchSteer(t, m, "secret typed words")
	m = printUserInstruction(t, m, "turn-1", "u1", "server kept wording")
	m = runCommand(t, m, cmd, "missing confirmed steer")
	requireSteerAccepted(t, m)
	requireSteeringReceipt(t, m, "secret typed words")
	requireReceiptBesideInstruction(t, m, "server kept wording")
}

func TestSteerAnswersWithoutMatchingTurnAreNotAccepted(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name   string
		turnID string
	}{
		{name: "other turn", turnID: "turn-99"},
		{name: "empty turn", turnID: ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			caller := &turnFeedbackCaller{steerTurn: test.turnID, steerTurnSet: true}
			m := runningFeedbackModel(t, caller)
			m, cmd := dispatchSteer(t, m, "change course")
			m = printUserInstruction(t, m, "turn-1", "u1", "change course")
			m = runCommand(t, m, cmd, "missing steer answer")
			requireSteerNotAccepted(t, m)
			requireNoSteeringReceipts(t, m)
			requireCallCount(t, caller, "turn/steer", 1)
		})
	}
}

func TestStaleSteerSuccessAfterTurnEndIsIgnored(t *testing.T) {
	t.Parallel()
	caller := new(turnFeedbackCaller)
	m := runningFeedbackModel(t, caller)
	m, cmd := dispatchSteer(t, m, "too late")
	m = completeTurn(t, m, "turn-1")
	m, _ = drive(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"turn-2","items":[],"status":"inProgress"}}`)))
	m = runCommand(t, m, cmd, "missing stale steer answer")
	if m.thread.turnID != "turn-2" {
		t.Fatalf("current turn after stale answer = %q, want turn-2", m.thread.turnID)
	}
	requireRowContains(t, m, "Working")
	requireSteerNotAccepted(t, m)
	requireNoSteeringReceipts(t, m)
	requireCallCount(t, caller, "turn/steer", 1)
}

func TestTwoSameTextSteersAnsweredInOppositeOrderKeepSeparateReceipts(t *testing.T) {
	t.Parallel()
	caller := new(turnFeedbackCaller)
	m := runningFeedbackModel(t, caller)
	m, first := dispatchSteer(t, m, "change course")
	m, second := dispatchSteer(t, m, "change course")
	m = printUserInstruction(t, m, "turn-1", "u1", "change course")
	m = printUserInstruction(t, m, "turn-1", "u2", "change course")
	m = runCommand(t, m, second, "missing second steer answer")
	secondReceipt := requireSteeringReceipt(t, m, "change course")
	m = runCommand(t, m, first, "missing first steer answer")
	receipts := requireTwoSteeringReceipts(t, m, "change course")
	if receipts[1].key != secondReceipt.key {
		t.Fatalf("second instruction receipt = %q, want %q", receipts[1].key, secondReceipt.key)
	}
	for i, instruction := range entriesWithText(m, "change course") {
		if indexOfEntryKey(m, receipts[i].key) != indexOfEntryKey(m, instruction.key)+1 {
			t.Fatalf("instruction %d not followed by its receipt: %+v", i, m.out.entries)
		}
	}
	requireEntriesWithText(t, m, "change course", 2)
	requireCallCount(t, caller, "turn/steer", 2)
	requireSteerParams(t, caller, 0, "change course")
	requireSteerParams(t, caller, 1, "change course")
}

func TestStructuredAskConfirmedSteerKeepsReceipt(t *testing.T) {
	t.Parallel()
	m, cmd, answer := beginAskSteer(t, readyModel(t, new(turnFeedbackCaller)), askVerdicts)
	m = runCommand(t, m, cmd, "missing Ask steer")
	assertQuestionUnsent(t, answer)
	requireSteeringReceipt(t, m, "public")
	requireSteerRetained(t, m)
	liveRowMatches(t, m, "Needs an answer", true)
	m = printUserInstruction(t, m, "turn-1", "u1", "host wording")
	requireReceiptBesideInstruction(t, m, "host wording")
}

func TestConfirmedSteerAfterAskResolution(t *testing.T) {
	t.Parallel()
	m, cmd, _ := beginAskSteer(t, readyModel(t, new(turnFeedbackCaller)), askVerdicts)
	m, _ = drive(t, m, requestResolved("t1", "req-1", "answered"))
	m = runCommand(t, m, cmd, "missing Ask steer")
	requireSteeringReceipt(t, m, "public")
}

func TestRejectedSteerTransfersHeldInstruction(t *testing.T) {
	t.Parallel()
	for _, order := range []string{"reject first", "confirm first", "confirm before item"} {
		t.Run(order, func(t *testing.T) {
			t.Parallel()
			caller := new(turnFeedbackCaller)
			m := runningFeedbackModel(t, caller)
			m, first := dispatchSteer(t, m, "first")
			m, second := dispatchSteer(t, m, "second")
			if order == "confirm before item" {
				m = runCommand(t, m, second, "missing confirmation")
			}
			m = printUserInstruction(t, m, "turn-1", "u1", "host wording")
			m.commit("tool", []string{"tool output"})
			if order == "confirm first" {
				m = runCommand(t, m, second, "missing confirmation")
			}
			caller.steerErr = errors.New("rejected")
			m = runCommand(t, m, first, "missing rejection")
			if order == "reject first" {
				caller.steerErr = nil
				m = runCommand(t, m, second, "missing confirmation")
			}
			requireReceiptBesideInstruction(t, m, "host wording")
			if order == "confirm before item" {
				requireSteerNotAccepted(t, m)
			}
		})
	}
}

func TestSteerReceiptStaysWithInstructionAcrossToolOutput(t *testing.T) {
	t.Parallel()
	m := runningFeedbackModel(t, new(turnFeedbackCaller))
	m, cmd := dispatchSteer(t, m, "change course")
	m = printUserInstruction(t, m, "turn-1", "u1", "host wording")
	m.commit("tool", []string{"tool output"})
	m = runCommand(t, m, cmd, "missing steer answer")
	requireReceiptBesideInstruction(t, m, "host wording")
}

func TestEarlierInstructionDoesNotClearLaterSteerAcceptance(t *testing.T) {
	t.Parallel()
	m := runningFeedbackModel(t, new(turnFeedbackCaller))
	m, first := dispatchSteer(t, m, "first")
	m, second := dispatchSteer(t, m, "second")
	m = runCommand(t, m, second, "missing second steer answer")
	m = printUserInstruction(t, m, "turn-1", "u1", "first")
	requireSteerAccepted(t, m)
	m = runCommand(t, m, first, "missing first steer answer")
	m = printUserInstruction(t, m, "turn-1", "u2", "second")
	requireSteerNotAccepted(t, m)
}

func TestMatchedSteerClearsAcceptanceBeforeEarlierReply(t *testing.T) {
	t.Parallel()
	m := runningFeedbackModel(t, new(turnFeedbackCaller))
	m, _ = dispatchSteer(t, m, "first")
	m, second := dispatchSteer(t, m, "second")
	m = runCommand(t, m, second, "missing second steer answer")
	m = printUserInstruction(t, m, "turn-1", "u1", "first")
	requireSteerAccepted(t, m)
	m = printUserInstruction(t, m, "turn-1", "u2", "second")
	requireSteerNotAccepted(t, m)
}

func TestSteerAcceptedClearsWhenHostInstructionArrives(t *testing.T) {
	t.Parallel()
	caller := new(turnFeedbackCaller)
	m := runningFeedbackModel(t, caller)
	m, cmd := dispatchSteer(t, m, "later wording")
	m = runCommand(t, m, cmd, "missing confirmed steer")
	requireSteerAccepted(t, m)
	requireSteeringReceipt(t, m, "later wording")
	m = printUserInstruction(t, m, "turn-1", "u1", "later wording")
	requireSteerNotAccepted(t, m)
	requireReceiptBesideInstruction(t, m, "later wording")
}

func TestSteerAcceptedYieldsToHintAndComposeThenReturns(t *testing.T) {
	t.Parallel()
	m, caller := confirmedSteerModel(t, "accepted correction")
	requireSteerAccepted(t, m)
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if m.hint.text != "Esc again to interrupt" {
		t.Fatalf("first Esc hint = %q, want Esc again to interrupt", m.hint.text)
	}
	requireCallCount(t, caller, "turn/interrupt", 0)
	requireRowContains(t, m, "Esc again to interrupt")
	requireRowMissing(t, m, "New instruction accepted")
	requireSteerRetained(t, m)
	m, _ = drive(t, m, hintExpiredMsg{id: m.hint.id})
	requireSteerAccepted(t, m)
	m = typeText(t, m, "next draft")
	requireRowContains(t, m, "Enter steer · Alt+Enter queue")
	requireRowMissing(t, m, "New instruction accepted")
	requireSteerRetained(t, m)
	m, _ = drive(t, m, press('u', tea.ModCtrl, ""))
	requireSteerAccepted(t, m)
}

func TestEscEscStopsHintYieldsToFirstEscHint(t *testing.T) {
	t.Parallel()
	caller := new(turnFeedbackCaller)
	m := runningFeedbackModel(t, caller)
	requireTagContains(t, m, "Working")
	requireRowContains(t, m, "Esc Esc stops")
	m = firstEscHint(t, m, caller)
	requireRowContains(t, m, "Esc again to interrupt")
	requireRowMissing(t, m, "Esc Esc stops")
}

func TestFailedInterruptClearsStoppingAndAllowsRetry(t *testing.T) {
	t.Parallel()
	caller := &turnFeedbackCaller{interruptErr: errors.New("interrupt exploded")}
	m := runningFeedbackModel(t, caller)
	m = firstEscHint(t, m, caller)
	m, cmd := drive(t, m, press(tea.KeyEscape, 0, ""))
	m = runCommand(t, m, cmd, "missing interrupt")
	assertNotStopping(t, m)
	requireTagContains(t, m, "Working")
	if !m.noticeError || !strings.Contains(m.notice, "Interrupt failed") {
		t.Fatalf("notice after failed interrupt = %q, error %t, want an Interrupt failed error", m.notice, m.noticeError)
	}
	requireCallCount(t, caller, "turn/interrupt", 1)
	caller.interruptErr = nil
	m = firstEscHint(t, m, caller)
	m, cmd = drive(t, m, press(tea.KeyEscape, 0, ""))
	m = runCommand(t, m, cmd, "missing retried interrupt")
	requireCallCount(t, caller, "turn/interrupt", 2)
	assertStopping(t, m)
}

func TestInterruptDeferredUntilTurnIDKnown(t *testing.T) {
	t.Parallel()
	caller := new(turnFeedbackCaller)
	m := panelPicker(t, caller)
	m.screen.width = 120
	m, start := drive(t, typeText(t, m, "first"), press(tea.KeyEnter, 0, ""))
	if start == nil {
		t.Fatal("Enter sent no turn/start command")
	}
	if !m.thread.turnSent || m.thread.turnID != "" {
		t.Fatalf("after dispatch turnSent=%t turnID=%q, want sent with unknown turn", m.thread.turnSent, m.thread.turnID)
	}
	reply := startReply(t, start)
	m = firstEscHint(t, m, caller)
	m, cmd := drive(t, m, press(tea.KeyEscape, 0, ""))
	if cmd != nil {
		t.Fatalf("second Esc before the turn ID returned a command, want deferred dispatch")
	}
	requireCallCount(t, caller, "turn/interrupt", 0)
	assertStopping(t, m)
	m, cmd = drive(t, m, press(tea.KeyEscape, 0, ""))
	m = runResults(t, m, cmd)
	requireCallCount(t, caller, "turn/interrupt", 0)
	assertStopping(t, m)
	m, interruptCmd := drive(t, m, reply)
	if interruptCmd == nil {
		t.Fatal("accepted start with a pending interrupt returned no interrupt command")
	}
	requireCallCount(t, caller, "turn/interrupt", 0)
	m = runCommand(t, m, interruptCmd, "missing deferred interrupt")
	calls := interruptCalls(&caller.fakeCaller)
	want := rpc.TurnInterruptParams{ThreadID: "t1", TurnID: "turn-1"}
	if len(calls) != 1 || calls[0] != want {
		t.Fatalf("interrupt calls = %+v, want one for %+v", calls, want)
	}
	assertStopping(t, m)
	m, _ = drive(t, m, newNotification("turn/completed", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"interrupted"}}`)))
	assertNotStopping(t, m)
	requireTagContains(t, m, "Stopped")
	requireTagMissing(t, m, "Stopping")
}

func TestInterruptPendingClearsOnThreadSwitch(t *testing.T) {
	t.Parallel()
	caller := new(turnFeedbackCaller)
	m := runningFeedbackModel(t, caller)
	m = firstEscHint(t, m, caller)
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	assertStopping(t, m)
	m, _ = drive(t, m, resultMsg{op: "new", value: &rpc.ThreadStartResponse{Thread: rpc.Thread{ID: "t9", Name: "Fresh"}}})
	if m.thread.id != "t9" {
		t.Fatalf("thread after switch = %q, want t9", m.thread.id)
	}
	assertNotStopping(t, m)
}

func TestPanelEscClosesPanelWithoutInterrupting(t *testing.T) {
	t.Parallel()
	caller := new(turnFeedbackCaller)
	m := runningFeedbackModel(t, caller)
	m, _ = drive(t, typeText(t, m, "later"), press(tea.KeyEnter, tea.ModAlt, ""))
	m, _ = drive(t, m, press('q', tea.ModAlt, ""))
	if m.list == nil || m.list.kind != queueKind {
		t.Fatalf("Alt+Q opened %#v, want the queue panel", m.list)
	}
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if m.list != nil {
		t.Fatalf("panel after Esc = %#v, want closed", m.list)
	}
	requireCallCount(t, caller, "turn/interrupt", 0)
	assertNotStopping(t, m)
	requireTagContains(t, m, "Working")
}
