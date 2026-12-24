package tui

import (
	"bufio"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type tuiRun struct {
	ctx      context.Context
	cancel   context.CancelFunc
	keyboard *io.PipeWriter
	result   chan error
	served   chan error
}

func startTUI(t *testing.T, output io.Writer, onStatus func(Status), serve func(net.Conn) error) *tuiRun {
	t.Helper()
	client, server := net.Pipe()
	input, keyboard := io.Pipe()
	ctx, cancel := context.WithTimeoutCause(t.Context(), time.Minute, errors.New("transport run timed out"))
	r := &tuiRun{ctx: ctx, cancel: cancel, keyboard: keyboard, result: make(chan error, 1), served: make(chan error, 1)}
	opts := Options{Input: input, Output: output, Width: 80, Height: 24, OnStatus: onStatus}
	go func() { r.result <- Run(ctx, openTestMachine(client), opts) }()
	go func() { r.served <- serve(server) }()
	return r
}

func (r *tuiRun) wait(t *testing.T) {
	t.Helper()
	if err := <-r.result; err != nil {
		t.Fatalf("Run returned %v", err)
	}
	if err := <-r.served; err != nil {
		t.Fatalf("test server returned %v", err)
	}
	r.cancel()
	if err := r.keyboard.Close(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Minute)
	synctest.Wait()
}

type lastStatus struct {
	mu     sync.Mutex
	status Status
}

func (s *lastStatus) record(status Status) {
	s.mu.Lock()
	s.status = status
	s.mu.Unlock()
}

func (s *lastStatus) get() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

func TestServerRequestKeepsItsPlaceBeforeLaterNotifications(t *testing.T) {
	setTestTerminal(t)
	warmSignalPackage()
	for range 100 {
		synctest.Test(t, assertResolvedApprovalCloses)
	}
}

func assertResolvedApprovalCloses(t *testing.T) {
	output, statuses := newOutputBuffer(), new(lastStatus)
	opened := make(chan struct{})
	run := startTUI(t, output, statuses.record, func(conn net.Conn) error { return serveResolvedApproval(conn, opened) })
	output.waitFor(run.ctx, t, "New thread · demo")
	close(opened)
	output.waitFor(run.ctx, t, "after the approval")
	time.Sleep(time.Second)
	if state := statuses.get().State; state != stateRunning {
		t.Errorf("state after a resolved approval and a later item = %q, want %q", state, stateRunning)
	}
	run.cancel()
	run.wait(t)
}

func serveResolvedApproval(conn net.Conn, opened <-chan struct{}) error {
	reader := bufio.NewReader(conn)
	if err := serveThreadStart(conn, reader); err != nil {
		return err
	}
	go func() { _ = answerDocumentSnapshots(conn, reader, map[string]string{"a1": "after the approval"}) }()
	<-opened
	return writeMessages(conn, []string{
		`{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"t1","turn":{"id":"turn1","items":[],"status":"inProgress"}}}`,
		`{"jsonrpc":"2.0","id":"approval","method":"item/commandExecution/requestApproval","params":{"threadId":"t1","turnId":"turn1","itemId":"cmd1","startedAtMs":2,"command":"go test ./..."}}`,
		`{"jsonrpc":"2.0","method":"serverRequest/resolved","params":{"threadId":"t1","requestId":"approval","resolution":"interrupted"}}`,
		`{"jsonrpc":"2.0","method":"item/started","params":{"threadId":"t1","turnId":"turn1","startedAtMs":3,"item":{"type":"agentMessage","id":"a1","text":""}}}`,
		`{"jsonrpc":"2.0","method":"item/completed","params":{"threadId":"t1","turnId":"turn1","completedAtMs":4,"item":{"type":"agentMessage","id":"a1","text":"after the approval"}}}`,
	})
}

func serveThreadStart(conn net.Conn, reader *bufio.Reader) error {
	if err := answerStartup(conn, reader); err != nil {
		return err
	}
	threadStart := `{"approvalPolicy":"on-request","approvalsReviewer":"user","cwd":"/work","model":"gpt-test",` +
		`"modelProvider":"openai","sandbox":{"type":"workspaceWrite"},"thread":` + schemaThread + `}`
	if err := answerRequest(conn, reader, "thread/start", threadStart); err != nil {
		return err
	}
	return writeServerLine(conn, `{"jsonrpc":"2.0","method":"thread/started","params":{"thread":`+schemaThread+`}}`)
}

func TestAnswerStreamedAcrossACatchUpPrintsItsFinalText(t *testing.T) {
	t.Parallel()
	m := newTestModel(new(fakeCaller), Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 100, Height: 24})
	for _, note := range []string{
		`{"method":"thread/started","params":{"thread":{"id":"t1","name":"demo","preview":"","status":{"type":"active","activeFlags":[]},"turns":[]}}}`,
		`{"method":"turn/started","params":{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}}`,
		`{"method":"item/started","params":{"threadId":"t1","turnId":"turn-1","startedAtMs":1,"item":{"type":"agentMessage","id":"a1","text":""}}}`,
		`{"method":"item/agentMessage/delta","params":{"threadId":"t1","turnId":"turn-1","itemId":"a1","delta":"para one\n\npara two"}}`,
	} {
		m, _ = drive(t, m, decodeNote(t, note))
	}
	m.conn.threadOpen = false
	m, _ = drive(t, m, resultMsg{op: "resumed", value: resumedTurn()})
	for _, note := range caughtUpNotes {
		m, _ = drive(t, m, decodeNote(t, note))
	}
	m, _ = drive(t, m, docSnapshotNotification(t, "t1", "a1", "para one\n\npara two continued\n\npara three"))
	assertAnswerRows(t, m)
}

var caughtUpNotes = []string{
	`{"method":"item/agentMessage/delta","params":{"threadId":"t1","turnId":"turn-1","itemId":"a1","delta":"d\n\npara three"}}`,
	`{"method":"item/completed","params":{"threadId":"t1","turnId":"turn-1","completedAtMs":3,"item":{"type":"agentMessage","id":"a1","text":"para one\n\npara two continued\n\npara three"}}}`,
	`{"method":"turn/completed","params":{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"completed"}}}`,
}

func resumedTurn() *resumedThread {
	turn := rpc.Turn{ID: "turn-1", Status: "inProgress", Items: []rpc.Item{{Type: "userMessage", ID: "u1", Text: "go"}}}
	thread := rpc.Thread{ID: "t1", Name: "demo", Status: rpc.ThreadStatus{Type: "active"}, Turns: []rpc.Turn{turn}}
	return &resumedThread{Thread: thread}
}

func assertAnswerRows(t *testing.T, m model) {
	t.Helper()
	var answer []string
	for _, row := range m.out.entries {
		if strings.HasPrefix(row.key, "block:") {
			answer = append(answer, strings.TrimSpace(stripANSI(row.text)))
		}
	}
	if want := []string{"para one", "para two continued", "para three"}; strings.Join(answer, "|") != strings.Join(want, "|") {
		t.Fatalf("answer rows = %q, want %q", answer, want)
	}
}

func decodeNote(t *testing.T, note string) notificationMsg {
	t.Helper()
	var envelope struct {
		Method string         `json:"method"`
		Params jsontext.Value `json:"params"`
	}
	if err := json.Unmarshal([]byte(note), &envelope); err != nil {
		t.Fatal(err)
	}
	return newNotification(envelope.Method, envelope.Params)
}

func TestResizeAcrossAReconnectKeepsTheFrameAndCatchesUp(t *testing.T) {
	t.Parallel()
	m := labeledModel(t, new(labeledCatalog), "proof")
	first, second := Link{Endpoint: "proof", Generation: 1}, Link{Endpoint: "proof", Generation: 2}
	m.Update(MachinePhase{Link: first, Phase: "connected", Initialized: rpc.InitializeResult{UserAgent: "dalgona/test"}})
	for _, note := range []string{
		`{"method":"thread/started","params":{"thread":{"id":"t1","name":"demo","preview":"","status":{"type":"active","activeFlags":[]},"turns":[]}}}`,
		`{"method":"turn/started","params":{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}}`,
		`{"method":"item/started","params":{"threadId":"t1","turnId":"turn-1","startedAtMs":1,"item":{"type":"agentMessage","id":"a1","text":""}}}`,
		`{"method":"item/agentMessage/delta","params":{"threadId":"t1","turnId":"turn-1","itemId":"a1","delta":"para one\n\npara two"}}`,
	} {
		m.Update(machineMsg{link: first, body: decodeNote(t, note)})
	}
	m.Update(MachinePhase{Link: first, Phase: "offline", Err: errors.New("EOF")})
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 20})
	m.Update(MachinePhase{Link: second, Phase: "connected", Initialized: rpc.InitializeResult{UserAgent: "dalgona/test"}})
	m.Update(tea.WindowSizeMsg{Width: 90, Height: 26})
	m.Update(machineMsg{link: second, body: resultMsg{op: "resumed", value: resumedTurn()}})
	m.Update(machineMsg{link: first, body: decodeNote(t, `{"method":"item/agentMessage/delta","params":{"threadId":"t1","turnId":"turn-1","itemId":"a1","delta":"stale"}}`)})
	for _, note := range caughtUpNotes {
		m.Update(machineMsg{link: second, body: decodeNote(t, note)})
	}
	m.Update(machineMsg{link: second, body: docSnapshotNotification(t, "t1", "a1", "para one\n\npara two continued\n\npara three")})
	view := settleFrames(m.active.model)
	if view.thread.state != stateIdle || view.conn.link != second {
		t.Fatalf("state %q on link %+v, want idle on %+v", view.thread.state, view.conn.link, second)
	}
	assertAnswerRows(t, view)
	assertStormFrame(t, view, 90, 26)
}

type interruptRecorder struct {
	Machines
	links []Link
	err   error
}

func (r *interruptRecorder) Call(_ context.Context, link Link, method string, params, _ any) error {
	if method != "turn/interrupt" {
		return nil
	}
	if params != (rpc.TurnInterruptParams{ThreadID: "t1", TurnID: "turn-1"}) {
		return fmt.Errorf("unexpected interrupt target: %+v", params)
	}
	r.links = append(r.links, link)
	return r.err
}

func (r *interruptRecorder) requireInterrupt(t *testing.T, replies []tea.Msg, want ...Link) {
	t.Helper()
	if !slices.Equal(r.links, want) || !hasMsg[machineMsg](replies) {
		t.Fatalf("interrupt links = %v, want %v and a reply", r.links, want)
	}
}

func (r *interruptRecorder) requireNoStop(t *testing.T, phase, row string) {
	t.Helper()
	if len(r.links) != 1 || strings.Contains(stripANSI(row), "Stopping") {
		t.Fatalf("%s turn inherited a stop: links %v, row %q", phase, r.links, row)
	}
}

func (r *interruptRecorder) requirePendingRetry(t *testing.T, state string) {
	t.Helper()
	if len(r.links) != 2 || state != stateRunning {
		t.Fatalf("pending retry disturbed: links %v, state %q", r.links, state)
	}
}

type interruptReplyTiming string

const (
	interruptBeforeDisconnect interruptReplyTiming = "acknowledged before disconnect"
	interruptWhileOffline     interruptReplyTiming = "success while offline"
	interruptAfterReconnect   interruptReplyTiming = "late success"
	interruptAfterRetry       interruptReplyTiming = "late failure"
)

func TestReconnectAllowsInterruptOfTheSameRunningTurn(t *testing.T) {
	t.Parallel()
	for _, timing := range []interruptReplyTiming{
		interruptBeforeDisconnect, interruptWhileOffline, interruptAfterReconnect, interruptAfterRetry,
	} {
		t.Run(string(timing), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, timing.checkReconnect)
		})
	}
}

func (timing interruptReplyTiming) checkReconnect(t *testing.T) {
	calls := new(interruptRecorder)
	if timing == interruptAfterRetry {
		calls.err = errors.New("old link closed")
	}
	m := labeledModel(t, &labeledCatalog{Machines: calls}, "proof")
	connect := func(link Link) {
		m.Update(MachinePhase{Link: link, Phase: "connected", Initialized: rpc.InitializeResult{UserAgent: "dalgona/test"}})
		_, cmd := m.Update(machineMsg{link: link, body: resultMsg{op: "resumed", value: resumedTurn()}})
		commandMsgs(cmd)
	}
	stop := func() []tea.Msg {
		m.Update(press(tea.KeyEscape, 0, ""))
		_, cmd := m.Update(press(tea.KeyEscape, 0, ""))
		return commandMsgs(cmd)
	}
	deliver := func(msgs []tea.Msg) {
		for _, msg := range msgs {
			m.Update(msg)
		}
	}
	first, second := Link{Endpoint: "proof", Generation: 1}, Link{Endpoint: "proof", Generation: 2}
	connect(first)
	old := stop()
	calls.requireInterrupt(t, old, first)
	if timing == interruptBeforeDisconnect {
		deliver(old)
		assertContains(t, stripANSI(m.active.model.liveRow()), "Stopping")
	}
	m.Update(MachinePhase{Link: first, Phase: "offline", Err: io.EOF})
	if timing == interruptWhileOffline {
		deliver(old)
		row := m.active.model.liveRow()
		assertContains(t, stripANSI(row), "Offline")
		calls.requireNoStop(t, "offline", row)
	}
	calls.err = nil
	connect(second)
	if timing == interruptAfterReconnect {
		deliver(old)
	}
	calls.requireNoStop(t, "restored", m.active.model.liveRow())
	fresh := stop()
	calls.requireInterrupt(t, fresh, first, second)
	if timing == interruptAfterRetry {
		deliver(old)
	}
	assertContains(t, stripANSI(m.active.model.liveRow()), "Stopping")
	stop()
	calls.requirePendingRetry(t, m.active.model.thread.state)
	deliver(fresh)
	assertContains(t, stripANSI(m.active.model.liveRow()), "Stopping")
	m.Update(machineMsg{link: second, body: turnCompletedMsg()})
	if m.active.model.thread.state != stateIdle {
		t.Fatalf("completed turn left state %q, want idle", m.active.model.thread.state)
	}
}

type frameClock struct {
	*outputBuffer
	mu     sync.Mutex
	writes []time.Time
}

func (f *frameClock) Write(p []byte) (int, error) {
	f.mu.Lock()
	f.writes = append(f.writes, time.Now())
	f.mu.Unlock()
	return f.outputBuffer.Write(p)
}

func (f *frameClock) busiestSecond() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	busiest := 0
	for i, start := range f.writes {
		end := i
		for end < len(f.writes) && f.writes[end].Sub(start) < time.Second {
			end++
		}
		busiest = max(busiest, end-i)
	}
	return busiest
}

func TestStreamPaceKeepsFramesAndGoroutinesBounded(t *testing.T) {
	setTestTerminal(t)
	warmSignalPackage()
	for _, pace := range []struct {
		deltas int
		gap    time.Duration
	}{{1024, 0}, {1100, time.Millisecond}, {10, 2 * time.Second}} {
		t.Run(fmt.Sprintf("%d deltas %v apart", pace.deltas, pace.gap), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { assertPacedStream(t, pace.deltas, pace.gap) })
		})
	}
}

func assertPacedStream(t *testing.T, deltas int, gap time.Duration) {
	output := &frameClock{outputBuffer: newOutputBuffer()}
	opened := make(chan struct{})
	run := startTUI(t, output, nil, func(conn net.Conn) error { return servePacedAnswer(conn, opened, deltas, gap) })
	output.waitFor(run.ctx, t, "New thread · demo")
	synctest.Wait()
	before, streamed := runtime.NumGoroutine(), make(chan struct{})
	peak := goroutinePeak(streamed)
	started := time.Now()
	close(opened)
	if gap > 0 {
		output.waitFor(run.ctx, t, "w0")
		if elapsed := time.Since(started); elapsed >= time.Duration(deltas)*gap {
			t.Errorf("first answer words visible only after %v, want before completion", elapsed)
		}
	}
	output.waitFor(run.ctx, t, "final marker", connectionLostRow)
	close(streamed)
	if grown := <-peak - before; grown > 16 {
		t.Errorf("goroutines grew by %d while the stream ran, want at most 16", grown)
	}
	if busiest := output.busiestSecond(); busiest > 2*framesPerSecond {
		t.Errorf("the busiest second wrote %d frames, want at most %d", busiest, 2*framesPerSecond)
	}
	if text := output.String(); strings.Index(text, "final marker") > strings.Index(text, connectionLostRow) {
		t.Errorf("the last item printed after the connection loss:\n%s", text)
	}
	run.cancel()
	run.wait(t)
}

func goroutinePeak(stop <-chan struct{}) <-chan int {
	peak := make(chan int, 1)
	go func() {
		tick := time.NewTicker(time.Millisecond)
		defer tick.Stop()
		most := 0
		for {
			most = max(most, runtime.NumGoroutine())
			select {
			case <-stop:
				peak <- most
				return
			case <-tick.C:
			}
		}
	}()
	return peak
}

func servePacedAnswer(conn net.Conn, opened <-chan struct{}, deltas int, gap time.Duration) error {
	defer conn.Close()
	reader := bufio.NewReader(conn)
	if err := serveThreadStart(conn, reader); err != nil {
		return err
	}
	<-opened
	if err := writeMessages(conn, []string{
		`{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"t1","turn":{"id":"turn1","items":[],"status":"inProgress"}}}`,
		`{"jsonrpc":"2.0","method":"item/started","params":{"threadId":"t1","turnId":"turn1","startedAtMs":3,"item":{"type":"agentMessage","id":"a1","text":""}}}`,
	}); err != nil {
		return err
	}
	var answer strings.Builder
	for i := range deltas {
		word := fmt.Sprintf("w%d ", i)
		answer.WriteString(word)
		if err := writeServerLine(conn, fmt.Sprintf(`{"jsonrpc":"2.0","method":"item/agentMessage/delta","params":{"threadId":"t1","turnId":"turn1","itemId":"a1","delta":%q}}`, word)); err != nil {
			return err
		}
		time.Sleep(gap)
	}
	answer.WriteString("\n\nfinal marker")
	if err := writeServerLine(conn, fmt.Sprintf(`{"jsonrpc":"2.0","method":"item/completed","params":{"threadId":"t1","turnId":"turn1","completedAtMs":4,"item":{"type":"agentMessage","id":"a1","text":%q}}}`, answer.String())); err != nil {
		return err
	}
	if err := answerOneDocumentSnapshot(conn, reader, map[string]string{"a1": answer.String()}); err != nil {
		return err
	}
	time.Sleep(50 * time.Millisecond)
	return nil
}

func TestShutdownWithRequestsInFlightLeavesNoGoroutine(t *testing.T) {
	setTestTerminal(t)
	warmSignalPackage()
	for _, quit := range []string{"context", "keys"} {
		t.Run(quit, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				output := newOutputBuffer()
				run := startTUI(t, output, nil, serveUnansweredTurn)
				output.waitFor(run.ctx, t, "New thread · demo")
				writeKeyboard(t, run.keyboard, "hello\r")
				output.waitFor(run.ctx, t, "Approval · Run command")
				if quit == "context" {
					run.cancel()
				} else {
					writeKeyboard(t, run.keyboard, "\x03\x03")
				}
				run.wait(t)
			})
		})
	}
}

func serveUnansweredTurn(conn net.Conn) error {
	defer conn.Close()
	reader := bufio.NewReader(conn)
	if err := serveThreadStart(conn, reader); err != nil {
		return err
	}
	if _, err := readRequest(reader, "turn/start"); err != nil {
		return err
	}
	approval := `{"jsonrpc":"2.0","id":"approval","method":"item/commandExecution/requestApproval","params":{"threadId":"t1","turnId":"turn1","itemId":"cmd1","startedAtMs":2,"command":"go test ./..."}}`
	if err := writeServerLine(conn, approval); err != nil {
		return err
	}
	_, err := io.Copy(io.Discard, reader)
	return err
}

func TestServerRequestOverAnOpenPanelTakesTheKeysAndKeepsThePanel(t *testing.T) {
	t.Parallel()
	for _, panel := range []struct {
		name string
		open func(t *testing.T, m model) model
		kept func(m model) bool
	}{
		{"list", func(t *testing.T, m model) model {
			m, _ = drive(t, m, resultMsg{op: "threads", value: &rpc.ThreadListResponse{Data: []rpc.Thread{{ID: "x1", Name: "yak"}}}})
			return typeText(t, m, "ya")
		}, func(m model) bool { return m.list != nil }},
		{"help", func(t *testing.T, m model) model {
			m, _ = drive(t, m, press('?', 0, "?"))
			return m
		}, func(m model) bool { return m.help != nil }},
		{"confirm", func(t *testing.T, m model) model {
			m = typeText(t, m, "/new")
			m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
			return m
		}, func(m model) bool { return m.confirm != nil }},
	} {
		t.Run(panel.name, func(t *testing.T) {
			t.Parallel()
			m := newTestModel(new(fakeCaller), Options{})
			m, _ = drive(t, m, tea.WindowSizeMsg{Width: 100, Height: 30})
			m, _ = drive(t, m, decodeNote(t, `{"method":"thread/started","params":{"thread":{"id":"t1","name":"demo","preview":"","status":{"type":"idle","activeFlags":[]},"turns":[]}}}`))
			m = panel.open(t, m)
			answer := make(chan requestAnswer, 1)
			m, _ = drive(t, m, commandApprovalRequest(answer))
			assertContains(t, stripANSI(m.View().Content), "Approval · Run command")
			m = armModel(m)
			m, _ = drive(t, m, press('y', 0, "y"))
			assertAccepted(t, answer)
			if !panel.kept(m) || len(m.approvals) != 0 {
				t.Fatalf("panel kept %v with %d open cards, want the panel back and no card", panel.kept(m), len(m.approvals))
			}
		})
	}
}

func assertAccepted(t *testing.T, answer <-chan requestAnswer) {
	t.Helper()
	select {
	case got := <-answer:
		if response, ok := got.value.(rpc.CommandExecutionRequestApprovalResponse); !ok || response.Decision != "accept" {
			t.Fatalf("answer = %#v, want accept", got)
		}
	default:
		t.Fatal("y did not answer the approval over the open panel")
	}
}

func TestFirstRequestOverKeysAnswersOnceAndRestoresKeysAfterQueue(t *testing.T) {
	t.Parallel()
	m := newTestModel(new(fakeCaller), Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 100, Height: 30})
	m, _ = drive(t, m, decodeNote(t, `{"method":"thread/started","params":{"thread":{"id":"t1","name":"demo","preview":"","status":{"type":"idle","activeFlags":[]},"turns":[]}}}`))
	m = typeText(t, m, "draft")
	m, _ = drive(t, m, press(tea.KeyF1, 0, ""))
	m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyPgDown})
	keysTag := keysScrollTag(stripANSI(m.View().Content))
	if keysTag == "" {
		t.Fatal("F1 over a draft did not open a scrollable Keys panel")
	}
	assertContains(t, stripANSI(m.View().Content), "draft")
	first := make(chan requestAnswer, 1)
	second := make(chan requestAnswer, 1)
	m, _ = drive(t, m, queuedCommandApproval("req-1", "cmd-1", "alpha-cmd-unique", first))
	m, _ = drive(t, m, queuedCommandApproval("req-2", "cmd-2", "beta-cmd-unique", second))
	view := stripANSI(m.View().Content)
	assertContains(t, view, "Approval · Run command", "alpha-cmd-unique")
	if strings.Contains(view, "beta-cmd-unique") || keysScrollTag(view) != "" {
		t.Fatalf("queued request or Keys covered the first approval:\n%s", view)
	}
	view = stripANSI(m.View().Content)
	assertContains(t, view, "Enter steer", "Tab card")
	m, _ = drive(t, m, press(tea.KeyTab, 0, ""))
	view = stripANSI(m.View().Content)
	assertContains(t, view, "Please wait")
	m, _ = drive(t, m, press('y', 0, "y"))
	assertNoAnswer(t, first, "unarmed first approval")
	m = armModel(m)
	m, _ = drive(t, m, press('y', 0, "y"))
	assertAccepted(t, first)
	assertNoAnswer(t, first, "first approval answered twice")
	view = stripANSI(m.View().Content)
	assertContains(t, view, "Approval · Run command", "beta-cmd-unique")
	if strings.Contains(view, "alpha-cmd-unique") || keysScrollTag(view) != "" {
		t.Fatalf("Keys returned or the first approval lingered after promotion:\n%s", view)
	}
	view = stripANSI(m.View().Content)
	assertContains(t, view, "Enter steer", "Tab card")
	m, _ = drive(t, m, press(tea.KeyTab, 0, ""))
	view = stripANSI(m.View().Content)
	assertContains(t, view, "Please wait")
	m, _ = drive(t, m, press('n', 0, "n"))
	assertNoAnswer(t, second, "unarmed second approval")
	m = armModel(m)
	m, _ = drive(t, m, press('n', 0, "n"))
	assertDeclined(t, second)
	assertNoAnswer(t, second, "second approval answered twice")
	view = stripANSI(m.View().Content)
	if got := keysScrollTag(view); got != keysTag {
		t.Fatalf("Keys scroll tag = %q after the queue, want %q restored:\n%s", got, keysTag, view)
	}
	assertContains(t, view, "Keys", "draft")
}

func queuedCommandApproval(requestID, itemID, command string, answer chan requestAnswer) serverRequestMsg {
	return serverRequestMsg{
		method:    "item/commandExecution/requestApproval",
		requestID: requestID,
		params:    []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"` + itemID + `","startedAtMs":1,"command":"` + command + `"}`),
		answer:    answer,
	}
}

func assertNoAnswer(t *testing.T, answer <-chan requestAnswer, when string) {
	t.Helper()
	select {
	case got := <-answer:
		t.Fatalf("%s produced an answer while covered: %+v", when, got)
	default:
	}
}

func assertDeclined(t *testing.T, answer <-chan requestAnswer) {
	t.Helper()
	select {
	case got := <-answer:
		if response, ok := got.value.(rpc.CommandExecutionRequestApprovalResponse); !ok || response.Decision != "decline" {
			t.Fatalf("answer = %#v, want decline", got)
		}
	default:
		t.Fatal("n did not decline the queued approval over the open panel")
	}
}

func keysScrollTag(view string) string {
	for line := range strings.SplitSeq(view, "\n") {
		plain := stripANSI(line)
		if !strings.Contains(plain, "Keys") {
			continue
		}
		var last string
		for field := range strings.FieldsSeq(plain) {
			last = field
		}
		if before, after, ok := strings.Cut(last, "/"); ok && allDigits(before) && allDigits(after) {
			return last
		}
	}
	return ""
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
