package rpcserver

import (
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	asktool "github.com/gosuda/dalgona/internal/dal/tool/ask"
)

func awaitApprovalWithin(t *testing.T, c *wireClient, within time.Duration) message {
	t.Helper()
	select {
	case request := <-c.requests:
		return request
	case <-time.After(within):
		t.Fatalf("no approval request within %v", within)
		return message{}
	}
}

func awaitInputWithin(t *testing.T, c *wireClient, within time.Duration) message {
	t.Helper()
	select {
	case m := <-c.requests:
		if m.Method != methodRequestUserInput {
			t.Fatalf("server request %s, want %s", m.Method, methodRequestUserInput)
		}
		return m
	case <-time.After(within):
		t.Fatalf("no %s request within %v", methodRequestUserInput, within)
		return message{}
	}
}

func countRequestArrivals(c *wireClient, method string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	count := 0
	for _, m := range c.arrivals {
		if m.Method == method {
			count++
		}
	}
	return count
}

func requireRequestCountStable(t *testing.T, c *wireClient, method string, want int) {
	t.Helper()
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if got := countRequestArrivals(c, method); got != want {
			t.Fatalf("%s arrived %d times, want %d", method, got, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func awaitResolved(t *testing.T, c *wireClient, requestID, resolution string) {
	t.Helper()
	c.await("serverRequest/resolved", func(m message) bool {
		return fieldOf(t, m.Params, "requestId") == requestID && fieldOf(t, m.Params, "resolution") == resolution
	})
}

func TestLateAttachApprovalReachesSecondWindow(t *testing.T) {
	r := newRig(t, config.ApprovalAsk)
	r.llm.push(
		llmReply{body: sseCall("call-exec", "exec", `{"command":"echo hi"}`)},
		llmReply{body: sseText("done")},
	)
	first := r.connect()
	threadID := startThread(t, r, first, nil)
	startTurn(t, first, threadID, "run it")
	request := awaitApprovalWithin(t, first, 10*time.Second)
	requestID := approvalRequestID(t, request)
	second := r.connect()
	var resumed rpc.ThreadResumeResponse
	second.ok("thread/resume", map[string]any{"threadId": threadID}, &resumed)
	late := awaitApprovalWithin(t, second, 10*time.Second)
	if got := approvalRequestID(t, late); got != requestID {
		t.Fatalf("late window request %q, want the open request %q", got, requestID)
	}
	second.respond(late.ID, `{"decision":"accept"}`)
	awaitResolved(t, first, requestID, "answered")
	log := readTurn(t, first.collect())
	expect(t, log.status == rpc.StatusCompleted, "turn status", log.status)
}

func TestLateAttachApprovalAfterLostConnection(t *testing.T) {
	r := newRig(t, config.ApprovalAsk)
	r.llm.push(
		llmReply{body: sseCall("call-exec", "exec", `{"command":"echo hi"}`)},
		llmReply{body: sseText("done")},
	)
	holder := r.connect()
	threadID := startThread(t, r, holder, nil)
	lost := r.connect()
	var resumed rpc.ThreadResumeResponse
	lost.ok("thread/resume", map[string]any{"threadId": threadID}, &resumed)
	startTurn(t, holder, threadID, "run it")
	request := awaitApprovalWithin(t, holder, 10*time.Second)
	requestID := approvalRequestID(t, request)
	_ = awaitApprovalWithin(t, lost, 10*time.Second)
	_ = lost.conn.Close()
	third := r.connect()
	third.ok("thread/resume", map[string]any{"threadId": threadID}, &resumed)
	late := awaitApprovalWithin(t, third, 10*time.Second)
	if got := approvalRequestID(t, late); got != requestID {
		t.Fatalf("resumed window request %q, want the open request %q", got, requestID)
	}
	third.respond(late.ID, `{"decision":"decline"}`)
	awaitResolved(t, holder, requestID, "declined")
	log := readTurn(t, holder.collect())
	expect(t, log.status == rpc.StatusCompleted, "turn status", log.status)
}

func TestSwitchBackApprovalExactlyOnceAndAnswerable(t *testing.T) {
	r := newRig(t, config.ApprovalAsk)
	r.llm.push(
		llmReply{body: sseCall("call-exec", "exec", `{"command":"echo hi"}`)},
		llmReply{body: sseText("done")},
	)
	c := r.connect()
	threadID := startThread(t, r, c, nil)
	startTurn(t, c, threadID, "run it")
	request := awaitApprovalWithin(t, c, 10*time.Second)
	requestID := approvalRequestID(t, request)
	startThread(t, r, c, nil)
	var resumed rpc.ThreadResumeResponse
	c.ok("thread/resume", map[string]any{"threadId": threadID}, &resumed)
	requireRequestCountStable(t, c, methodCommandApproval, 1)
	c.respond(request.ID, `{"decision":"accept"}`)
	awaitResolved(t, c, requestID, "answered")
	log := readTurn(t, c.collect())
	expect(t, log.status == rpc.StatusCompleted, "turn status", log.status)
}

func TestAttachAfterApprovalResolvedShowsNothing(t *testing.T) {
	r := newRig(t, config.ApprovalAsk)
	r.llm.push(
		llmReply{body: sseCall("call-exec", "exec", `{"command":"echo hi"}`)},
		llmReply{body: sseText("done")},
	)
	first := r.connect()
	threadID := startThread(t, r, first, nil)
	startTurn(t, first, threadID, "run it")
	request := awaitApprovalWithin(t, first, 10*time.Second)
	first.respond(request.ID, `{"decision":"decline"}`)
	log := readTurn(t, first.collect())
	expect(t, log.status == rpc.StatusCompleted, "turn status", log.status)
	second := r.connect()
	var resumed rpc.ThreadResumeResponse
	second.ok("thread/resume", map[string]any{"threadId": threadID}, &resumed)
	requireRequestCountStable(t, second, methodCommandApproval, 0)
}

func TestLateAttachApprovalThenInterruptClosesEverywhere(t *testing.T) {
	r := newRig(t, config.ApprovalAsk)
	r.llm.push(llmReply{body: sseCall("call-exec", "exec", `{"command":"echo hi"}`)})
	first := r.connect()
	threadID := startThread(t, r, first, nil)
	turnID := startTurn(t, first, threadID, "run it")
	request := awaitApprovalWithin(t, first, 10*time.Second)
	requestID := approvalRequestID(t, request)
	second := r.connect()
	var resumed rpc.ThreadResumeResponse
	second.ok("thread/resume", map[string]any{"threadId": threadID}, &resumed)
	late := awaitApprovalWithin(t, second, 10*time.Second)
	if got := approvalRequestID(t, late); got != requestID {
		t.Fatalf("late window request %q, want the open request %q", got, requestID)
	}
	first.ok("turn/interrupt", map[string]any{"threadId": threadID, "turnId": turnID}, &struct{}{})
	awaitResolved(t, second, requestID, "interrupted")
	awaitResolved(t, first, requestID, "interrupted")
}

func TestLateAttachQuestionReachesSecondWindow(t *testing.T) {
	r := newDalgonaRig(t)
	first := r.connect()
	thread := startQuestionThread(t, r, first)
	results := askInBackground(t.Context(), thread)
	reqFirst := awaitInputWithin(t, first, 10*time.Second)
	second := r.connect()
	var resumed rpc.ThreadResumeResponse
	second.ok("thread/resume", map[string]any{"threadId": thread.ID()}, &resumed)
	late := awaitInputWithin(t, second, 10*time.Second)
	if got, want := approvalRequestID(t, late), approvalRequestID(t, reqFirst); got != want {
		t.Fatalf("late window request %q, want the open request %q", got, want)
	}
	second.respond(late.ID, `{"answers":{"q1":{"answers":["SQLite"]}}}`)
	first.await("serverRequest/resolved", func(m message) bool {
		return fieldOf(t, m.Params, "resolution") == "answered"
	})
	if reply := awaitAsk(t, results); reply.Outcome != asktool.OutcomeAnswered || reply.Answers[0][0] != "SQLite" {
		t.Fatalf("reply = %+v, want SQLite from the late window", reply)
	}
}

func TestLateAttachQuestionAfterLostConnection(t *testing.T) {
	r := newDalgonaRig(t)
	holder := r.connect()
	thread := startQuestionThread(t, r, holder)
	lost := r.connect()
	var resumed rpc.ThreadResumeResponse
	lost.ok("thread/resume", map[string]any{"threadId": thread.ID()}, &resumed)
	results := askInBackground(t.Context(), thread)
	reqHolder := awaitInputWithin(t, holder, 10*time.Second)
	_ = awaitInputWithin(t, lost, 10*time.Second)
	_ = lost.conn.Close()
	third := r.connect()
	third.ok("thread/resume", map[string]any{"threadId": thread.ID()}, &resumed)
	late := awaitInputWithin(t, third, 10*time.Second)
	if got, want := approvalRequestID(t, late), approvalRequestID(t, reqHolder); got != want {
		t.Fatalf("resumed window request %q, want the open request %q", got, want)
	}
	third.respond(late.ID, `{"answers":{"q1":{"answers":["Postgres"]}}}`)
	holder.await("serverRequest/resolved", func(m message) bool {
		return fieldOf(t, m.Params, "resolution") == "answered"
	})
	if reply := awaitAsk(t, results); reply.Outcome != asktool.OutcomeAnswered || reply.Answers[0][0] != "Postgres" {
		t.Fatalf("reply = %+v, want Postgres from the resumed window", reply)
	}
}

func TestAttachAfterQuestionAnsweredShowsNothing(t *testing.T) {
	r := newDalgonaRig(t)
	first := r.connect()
	thread := startQuestionThread(t, r, first)
	results := askInBackground(t.Context(), thread)
	req := awaitInputWithin(t, first, 10*time.Second)
	first.respond(req.ID, `{"answers":{"q1":{"answers":["SQLite"]}}}`)
	if reply := awaitAsk(t, results); reply.Outcome != asktool.OutcomeAnswered {
		t.Fatalf("reply = %+v, want answered", reply)
	}
	second := r.connect()
	var resumed rpc.ThreadResumeResponse
	second.ok("thread/resume", map[string]any{"threadId": thread.ID()}, &resumed)
	requireRequestCountStable(t, second, methodRequestUserInput, 0)
}

func TestLateAttachQuestionThenTurnInterruptClosesEverywhere(t *testing.T) {
	r := newDalgonaRig(t)
	args := `{"questions":[{"header":"Database","question":"Which database?","options":[{"label":"SQLite","description":"One file."},{"label":"Postgres","description":"A server."}]}]}`
	r.llm.push(llmReply{body: sseCall("call-q", "ask", args)})
	first := r.connect()
	threadID := startThread(t, r, first, nil)
	turnID := startTurn(t, first, threadID, "ask me")
	reqFirst := awaitInputWithin(t, first, 10*time.Second)
	requestID := approvalRequestID(t, reqFirst)
	second := r.connect()
	var resumed rpc.ThreadResumeResponse
	second.ok("thread/resume", map[string]any{"threadId": threadID}, &resumed)
	late := awaitInputWithin(t, second, 10*time.Second)
	if got := approvalRequestID(t, late); got != requestID {
		t.Fatalf("late window request %q, want the open request %q", got, requestID)
	}
	first.ok("turn/interrupt", map[string]any{"threadId": threadID, "turnId": turnID}, &struct{}{})
	awaitResolved(t, second, requestID, "interrupted")
	awaitResolved(t, first, requestID, "interrupted")
}

func awaitNativeApproval(t *testing.T, c *nativeClient) message {
	t.Helper()
	select {
	case request := <-c.requests:
		return request
	case <-time.After(waitLimit):
		t.Fatalf("no native approval request within %v", waitLimit)
		return message{}
	}
}

func TestLateAttachNativeApprovalReachesSecondWindow(t *testing.T) {
	r := newRig(t, config.ApprovalAsk)
	r.llm.push(
		llmReply{body: sseCall("call-exec", "exec", `{"command":"echo hi"}`)},
		llmReply{body: sseText("done")},
	)
	first := r.connectNative(ServeOptions{})
	threadID := first.startThread(r)
	first.ok("turn/start", prompt(threadID, "run it"), nil)
	request := awaitNativeApproval(t, first)
	requestID := fieldOf(t, request.Params, "details", "requestId")
	second := r.connectNative(ServeOptions{})
	var resumed rpc.ThreadResumeResponse
	second.ok("thread/resume", map[string]any{"threadId": threadID}, &resumed)
	late := awaitNativeApproval(t, second)
	if got := fieldOf(t, late.Params, "details", "requestId"); got != requestID {
		t.Fatalf("late window request %q, want the open request %q", got, requestID)
	}
	second.send(message{ID: late.ID, Result: []byte(`{"decision":"accept"}`)})
	first.awaitEvent("serverRequest/resolved", func(ev rpc.Event) bool {
		return fieldOf(t, ev.Params, "requestId") == requestID && fieldOf(t, ev.Params, "resolution") == "answered"
	})
	first.awaitEvent("turn/completed", func(ev rpc.Event) bool {
		return true
	})
}

func TestLateAttachNativeQuestionReachesSecondWindow(t *testing.T) {
	r := newDalgonaRig(t)
	first := r.connectNative(ServeOptions{})
	thread, err := r.host.Start(t.Context(), agent.ThreadSpec{Cwd: r.cwd})
	if err != nil {
		t.Fatalf("start thread: %v", err)
	}
	var resumed rpc.ThreadResumeResponse
	first.ok("thread/resume", map[string]any{"threadId": thread.ID()}, &resumed)
	results := askInBackground(t.Context(), thread)
	_ = awaitQuestionRequest(t, first)
	second := r.connectNative(ServeOptions{})
	second.ok("thread/resume", map[string]any{"threadId": thread.ID()}, &resumed)
	late := awaitQuestionRequest(t, second)
	second.send(message{ID: late.ID, Result: []byte(`{"answers":{"q1":{"answers":["SQLite"]}}}`)})
	first.awaitEvent("serverRequest/resolved", func(ev rpc.Event) bool {
		return fieldOf(t, ev.Params, "resolution") == "answered"
	})
	if reply := awaitAsk(t, results); reply.Outcome != asktool.OutcomeAnswered || reply.Answers[0][0] != "SQLite" {
		t.Fatalf("reply = %+v, want SQLite from the late window", reply)
	}
}

func TestLateAttachWorkspaceApprovalReachesSecondWindow(t *testing.T) {
	r := newRig(t, config.ApprovalAsk)
	holder := r.connect()
	thread := startQuestionThread(t, r, holder)
	done := trustInBackground(t.Context(), thread)
	reqHolder := awaitApprovalWithin(t, holder, 10*time.Second)
	requestID := approvalRequestID(t, reqHolder)
	second := r.connect()
	var resumed rpc.ThreadResumeResponse
	second.ok("thread/resume", map[string]any{"threadId": thread.ID()}, &resumed)
	late := awaitApprovalWithin(t, second, 10*time.Second)
	if got := approvalRequestID(t, late); got != requestID {
		t.Fatalf("late window request %q, want the open request %q", got, requestID)
	}
	second.respond(late.ID, `{"decision":"accept"}`)
	awaitResolved(t, holder, requestID, "answered")
	awaitResolved(t, second, requestID, "answered")
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("trust workspace: %v", err)
		}
	case <-time.After(waitLimit):
		t.Fatalf("trust workspace not completed within %v", waitLimit)
	}
}
