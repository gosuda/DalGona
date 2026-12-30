package rpcserver

import (
	json "encoding/json/v2"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func (f *fakeLLM) requests() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.count
}

func operationPrompt(threadID, text, operationID string) map[string]any {
	params := prompt(threadID, text)
	params[rpc.OperationMember] = operationID
	return params
}

func TestReceiptAnswersRepeatAfterReconnectWithoutSecondEffect(t *testing.T) {
	parallelRig(t)
	r := newRig(t, config.ApprovalYolo)
	first := r.connectNative(ServeOptions{})
	threadID := first.startThread(r)
	operationID := rpc.NewOperationID()
	var started rpc.TurnStartResponse
	first.ok("turn/start", operationPrompt(threadID, "once", operationID), &started)
	first.awaitEvent("turn/completed", nil)
	_ = first.conn.Close()
	second := r.connectNative(ServeOptions{})
	var record rpc.OperationRecord
	second.ok("dalgona/operation/read", map[string]string{"operationId": operationID}, &record)
	var recorded rpc.TurnStartResponse
	if err := json.Unmarshal(record.Result, &recorded); err != nil || record.State != "succeeded" || record.Method != "turn/start" || recorded.Turn.ID != started.Turn.ID {
		t.Fatalf("operation record = %+v (%v)", record, err)
	}
	var repeated rpc.TurnStartResponse
	second.ok("turn/start", operationPrompt(threadID, "once", operationID), &repeated)
	if repeated.Turn.ID != started.Turn.ID || r.llm.requests() != 1 {
		t.Fatalf("repeat returned turn %s after %d model requests, want recorded %s and 1 request", repeated.Turn.ID, r.llm.requests(), started.Turn.ID)
	}
	requireOperationError(t, second.failsWith("turn/start", operationPrompt(threadID, "different", operationID), rpc.ErrorOperationConflict), operationID)
}

func requireOperationError(t *testing.T, failure *rpc.RPCError, operationID string) {
	t.Helper()
	if data, _ := rpc.ErrorDataOf(failure); data.OperationID != operationID {
		t.Fatalf("%s error names operation %q, want %q", failure.Message, data.OperationID, operationID)
	}
}

func TestUnknownOutcomeIsNeverDispatchedAgain(t *testing.T) {
	parallelRig(t)
	r := newRig(t, config.ApprovalYolo)
	seed := r.connectNative(ServeOptions{})
	threadID := seed.startThread(r)
	operationID := rpc.NewOperationID()
	raw, err := json.Marshal(operationPrompt(threadID, "crashed", operationID))
	if err != nil {
		t.Fatal(err)
	}
	digest, err := paramDigest(raw)
	if err != nil {
		t.Fatal(err)
	}
	writeInterruptedReceipt(t, r.home, receipt{OperationID: operationID, Method: "turn/start", Digest: digest, State: stateRunning})
	c := r.connectNative(ServeOptions{})
	var record rpc.OperationRecord
	c.ok("dalgona/operation/read", map[string]string{"operationId": operationID}, &record)
	if record.State != stateUnknown {
		t.Fatalf("crashed operation state = %s, want unknown", record.State)
	}
	failure := c.failsWith("turn/start", operationPrompt(threadID, "crashed", operationID), rpc.ErrorUnknownOutcome)
	if data, _ := rpc.ErrorDataOf(failure); data.OperationID != operationID || failure.Code != -32017 {
		t.Fatalf("unknown outcome error = %d %+v", failure.Code, data)
	}
	if r.llm.requests() != 0 {
		t.Fatalf("an unknown operation dispatched %d model requests", r.llm.requests())
	}
}

func TestOperationIDNeedsNativeNegotiationAndFreshTimestamp(t *testing.T) {
	parallelRig(t)
	r := newRig(t, config.ApprovalYolo)
	gate := make(chan struct{})
	r.llm.push(llmReply{body: sseText("slow"), gate: gate})
	legacy := r.connect()
	threadID := startThread(t, r, legacy, nil)
	operationID := rpc.NewOperationID()
	var started rpc.TurnStartResponse
	legacy.ok("turn/start", operationPrompt(threadID, "x", operationID), &started)
	var record rpc.OperationRecord
	legacy.ok("dalgona/operation/read", map[string]string{"operationId": operationID}, &record)
	var recorded rpc.TurnStartResponse
	if err := json.Unmarshal(record.Result, &recorded); err != nil || record.State != "succeeded" || record.Method != "turn/start" || recorded.Turn.ID != started.Turn.ID {
		t.Fatalf("legacy operation record = %+v (%v)", record, err)
	}
	steerOperationID := rpc.NewOperationID()
	steerParams := map[string]any{"threadId": threadID, "expectedTurnId": started.Turn.ID, "input": []textInput{{Type: "text", Text: "also"}}, rpc.OperationMember: steerOperationID}
	var steered rpc.TurnSteerResponse
	legacy.ok("turn/steer", steerParams, &steered)
	if steered.TurnID != started.Turn.ID {
		t.Fatalf("legacy turn/steer turn = %s, want %s", steered.TurnID, started.Turn.ID)
	}
	var steerRecord rpc.OperationRecord
	legacy.ok("dalgona/operation/read", map[string]string{"operationId": steerOperationID}, &steerRecord)
	if steerRecord.State != "succeeded" || steerRecord.Method != "turn/steer" {
		t.Fatalf("legacy steer operation record = %+v", steerRecord)
	}
	legacy.fails("thread/start", map[string]any{"cwd": r.cwd, rpc.OperationMember: rpc.NewOperationID()}, rpc.CodeInvalidParams, rpc.OperationMember+" requires the dalgonaNative capability")
	legacy.fails("turn/interrupt", map[string]any{"threadId": threadID, "turnId": started.Turn.ID, rpc.OperationMember: rpc.NewOperationID()}, rpc.CodeInvalidParams, rpc.OperationMember+" requires the dalgonaNative capability")
	legacy.fails("thread/revert", map[string]any{"threadId": threadID, "turnId": started.Turn.ID, rpc.OperationMember: rpc.NewOperationID()}, rpc.CodeInvalidParams, rpc.OperationMember+" requires the dalgonaNative capability")
	close(gate)
	_ = legacy.collect()
	before := r.llm.requests()
	native := r.connectNative(ServeOptions{})
	stale := "01800000-0000-7000-8000-000000000000"
	requireOperationError(t, native.failsWith("turn/start", operationPrompt(threadID, "x", stale), rpc.ErrorInvalidParams), stale)
	if r.llm.requests() != before {
		t.Fatalf("rejected operations reached the model %d times, want %d", r.llm.requests(), before)
	}
}

func TestDamagedReceiptGuardsItsOperationWithoutBlockingOthers(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	damaged := rpc.NewOperationID()
	dir := filepath.Join(home, receiptDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, damaged+receiptSuffix), []byte(`{"operationId":`), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := receiptsFor(home, func(rec receipt) (receipt, bool) { return rec, false })
	if err != nil {
		t.Fatalf("one damaged receipt blocked the store: %v", err)
	}
	now := time.Now()
	_, _, err = store.reserve(operation{method: "turn/start", id: damaged, digest: "d"}, now)
	if data, ok := rpc.ErrorDataOf(err); !ok || data.Kind != rpc.ErrorUnknownOutcome {
		t.Fatalf("damaged operation repeat error = %v", err)
	}
	if _, replay, err := store.reserve(operation{method: "turn/start", id: rpc.NewOperationID(), digest: "d"}, now); err != nil || replay {
		t.Fatalf("fresh operation after damage: replay=%v err=%v", replay, err)
	}
}
