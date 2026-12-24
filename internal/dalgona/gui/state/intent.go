package state

import (
	"encoding/json/jsontext"
	"maps"
	"slices"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
)

type Intent interface{ message }

type (
	Connect  struct{ Endpoint client.EndpointID }
	OpenView struct {
		Window WindowID
		Thread ThreadKey
	}
	CloseView struct {
		Window WindowID
		Thread ThreadKey
	}
	CloseWindow struct{ Window WindowID }
	PlaceWindow struct {
		Window WindowID
		Frame  WindowFrame
	}
	LoadOlder     struct{ Thread ThreadKey }
	FetchDocument struct {
		Thread ThreadKey
		Item   string
	}
	Refresh  struct{ Thread ThreadKey }
	PutDraft struct {
		Key   DraftKey
		Draft Draft
	}
	Send struct {
		Key   DraftKey
		Draft Draft
	}
	Steer struct {
		Key   DraftKey
		Turn  string
		Draft Draft
	}
	SteerNote struct {
		Key  DraftKey
		Turn string
		Text string
	}
	Enqueue struct {
		Key   DraftKey
		Draft Draft
	}
	SteerFollowUp struct {
		Key  DraftKey
		ID   uint64
		Turn string
	}
	SendFollowUp struct {
		Key DraftKey
		ID  uint64
	}
	EditFollowUp struct {
		Key DraftKey
		ID  uint64
	}
	RemoveFollowUp struct {
		Key DraftKey
		ID  uint64
	}
	DiscardFollowUps struct{ Key DraftKey }
	Interrupt        struct {
		Window WindowID
		Thread ThreadKey
		Turn   string
	}
	Answer struct {
		Link    client.Link
		Request RequestKey
		Arrival uint64
		Result  jsontext.Value
	}
	RetryDetails  struct{ Request RequestKey }
	Retry         struct{ OperationID string }
	Check         struct{ OperationID string }
	Dismiss       struct{ OperationID string }
	Restore       struct{ OperationID string }
	DismissNotice struct{ ID uint64 }
	PostNotice    struct {
		Text    string
		Failure bool
	}
	SetThreadSandbox struct {
		Thread ThreadKey
		Mode   string
	}
)

func (i Connect) apply(m *machine) {
	ep := m.endpoint(i.Endpoint)
	if ep.live {
		return
	}
	ep.connecting = true
	m.emit(connectEffect{endpoint: ep.id})
}

func (i OpenView) apply(m *machine) {
	ep := m.endpoint(i.Thread.Endpoint)
	ts := m.watch(ep, i.Window, i.Thread)
	if ts == nil {
		if _, registered := m.windows[i.Window]; !registered {
			m.windows[i.Window] = nil
		}
		m.refusals[i.Window] = OpenRefusal{ID: m.next(), Thread: i.Thread}
		return
	}
	m.use(ep)
	if ep.live && ts.proj == nil && ts.opening == 0 {
		m.open(ep, ts)
	}
}

func (m *machine) watch(ep *endpointState, window WindowID, key ThreadKey) *threadState {
	ts, ok := ep.threads[key.Thread]
	if !ok {
		if len(ep.threads) >= subscriptionLimit(ep) {
			m.notify(Notice{Endpoint: ep.id, Thread: key.Thread, Text: messages.EndpointWatchFull(m.label(ep.id), len(ep.threads))})
			return nil
		}
		ts = &threadState{key: key, interest: map[WindowID]int{}}
		ep.threads[key.Thread] = ts
		m.wantAttach(ep)
	}
	if ts.interest[window] == 0 {
		m.windows[window] = append(m.windows[window], key)
		m.dirty = true
	}
	ts.interest[window]++
	m.touch(ts)
	return ts
}

func subscriptionLimit(ep *endpointState) int {
	if ep.caps.subscriptions > 0 {
		return ep.caps.subscriptions
	}
	return defaultSubscriptions
}

func (i CloseView) apply(m *machine) {
	ep, ts := m.thread(i.Thread)
	if ts == nil || ts.interest[i.Window] == 0 {
		return
	}
	ts.interest[i.Window]--
	if ts.interest[i.Window] == 0 {
		delete(ts.interest, i.Window)
		m.unwatch(i.Window, i.Thread)
	}
	if len(ts.interest) == 0 {
		m.release(ep, ts)
	}
}

func (m *machine) unwatch(window WindowID, key ThreadKey) {
	m.windows[window] = slices.DeleteFunc(m.windows[window], func(k ThreadKey) bool { return k == key })
	if len(m.windows[window]) == 0 {
		delete(m.windows, window)
	}
	m.dirty = true
}

func (i CloseWindow) apply(m *machine) {
	for _, ep := range m.endpoints {
		for _, ts := range m.sortedThreads(ep) {
			if _, ok := ts.interest[i.Window]; !ok {
				continue
			}
			delete(ts.interest, i.Window)
			m.touch(ts)
			if len(ts.interest) == 0 {
				m.release(ep, ts)
			}
		}
	}
	inWindow := func(key DraftKey, _ []FollowUp) bool { return key.Window == i.Window }
	maps.DeleteFunc(m.queues, inWindow)
	maps.DeleteFunc(m.drafts, func(key DraftKey, _ Draft) bool { return key.Window == i.Window })
	m.reapWindowCalls(i.Window)
	delete(m.windows, i.Window)
	delete(m.refusals, i.Window)
	delete(m.started, i.Window)
	delete(m.frames, i.Window)
	m.dirty = true
}

func (i PlaceWindow) apply(m *machine) {
	if !i.Frame.valid() || m.frames[i.Window] == i.Frame {
		return
	}
	m.frames[i.Window] = i.Frame
	m.dirty = true
}

func (m *machine) reapWindowCalls(window WindowID) {
	maps.DeleteFunc(m.searches, func(key DraftKey, s *searchState) bool {
		if key.Window != window {
			return false
		}
		m.cancelCall(s.call)
		return true
	})
	maps.DeleteFunc(m.shells, func(key DraftKey, runs []*shellState) bool {
		if key.Window != window {
			return false
		}
		for _, run := range runs {
			m.cancelCall(run.call)
		}
		return true
	})
	maps.DeleteFunc(m.keywords, func(key DraftKey, state *keywordState) bool {
		if key.Window != window {
			return false
		}
		m.cancelCall(state.ticket)
		return true
	})
}

func (m *machine) cancelCall(ticket uint64) {
	if ticket != 0 {
		m.emit(cancelEffect{ticket: ticket})
	}
}

func (i LoadOlder) apply(m *machine) {
	ep, ts := m.thread(i.Thread)
	if ts == nil {
		return
	}
	m.use(ep)
	m.loadPage(ep, ts)
}

func (i Refresh) apply(m *machine) {
	ep, ts := m.thread(i.Thread)
	if ts == nil {
		return
	}
	ts.err = nil
	m.touch(ts)
	m.use(ep)
	if ep.live {
		m.open(ep, ts)
	}
}

func (i PutDraft) apply(m *machine) { m.keep(i.Key, i.Draft) }

func (i SetThreadSandbox) apply(m *machine) {
	meta := m.meta[i.Thread]
	meta.requestedSandbox = i.Mode
	m.meta[i.Thread] = meta
	if ep := m.endpoints[i.Thread.Endpoint]; ep != nil {
		if ts := ep.threads[i.Thread.Thread]; ts != nil {
			m.touch(ts)
		}
		if i.Thread.Thread == "" {
			ep.version++
			m.dirty = true
		}
	}
}

func (i Send) apply(m *machine) {
	m.submit(i.Key, i.Draft, m.startMutation(i.Key, i.Draft))
}

func (i Steer) apply(m *machine) {
	if !m.requireTurn(i.Key.thread(), i.Turn, messages.EndpointNoTurnToSteer) {
		m.keep(i.Key, i.Draft)
		return
	}
	m.submit(i.Key, i.Draft, steerMutation(i.Key, i.Turn, i.Draft))
}

func (i SteerNote) apply(m *machine) {
	note := Draft{Text: i.Text}
	if m.requireTurn(i.Key.thread(), i.Turn, messages.EndpointNoTurnToSteer) && m.admit(m.endpoint(i.Key.Endpoint), steerMutation(i.Key, i.Turn, note)) {
		return
	}
	m.place(i.Key, note)
}

func steerMutation(key DraftKey, turn string, payload Draft) *mutation {
	params := rpc.TurnSteerParams{ThreadID: key.Thread, ExpectedTurnID: turn, Input: payload.input()}
	return &mutation{key: key, method: methodTurnSteer, params: params, payload: payload}
}

func (i Enqueue) apply(m *machine) { m.enqueue(i.Key, i.Draft) }

func (i SteerFollowUp) apply(m *machine) {
	at := m.followUpIndex(i.Key, i.ID)
	if at < 0 || !m.requireTurn(i.Key.thread(), i.Turn, messages.EndpointNoTurnToSteer) {
		return
	}
	payload := m.queues[i.Key][at].draft()
	if m.admit(m.endpoint(i.Key.Endpoint), steerMutation(i.Key, i.Turn, payload)) {
		m.dropFollowUpAt(i.Key, at)
	}
}

func (i SendFollowUp) apply(m *machine) {
	ep, ts := m.thread(i.Key.thread())
	if ts != nil && m.followUpIndex(i.Key, i.ID) == 0 && m.ready(ep, ts) {
		m.sendHead(ep, ts, i.Key)
	}
}

func (i EditFollowUp) apply(m *machine) {
	at := m.followUpIndex(i.Key, i.ID)
	if at >= 0 && m.place(i.Key, m.queues[i.Key][at].draft()) {
		m.dropFollowUpAt(i.Key, at)
	}
}

func (i RemoveFollowUp) apply(m *machine) {
	if at := m.followUpIndex(i.Key, i.ID); at >= 0 {
		m.dropFollowUpAt(i.Key, at)
	}
}

func (i DiscardFollowUps) apply(m *machine) { delete(m.queues, i.Key) }

func (i Interrupt) apply(m *machine) {
	if !m.requireTurn(i.Thread, i.Turn, "") {
		return
	}
	key := DraftKey{Endpoint: i.Thread.Endpoint, Window: i.Window, Thread: i.Thread.Thread}
	params := rpc.TurnInterruptParams{ThreadID: i.Thread.Thread, TurnID: i.Turn}
	m.admit(m.endpoint(i.Thread.Endpoint), &mutation{key: key, method: methodTurnInterrupt, params: params})
}

func (m *machine) pendingRequest(key RequestKey) (*endpointState, *threadState, *request) {
	ep, ok := m.endpoints[key.Thread.Endpoint]
	if !ok {
		return nil, nil, nil
	}
	for _, ts := range m.sortedThreads(ep) {
		if ts.proj == nil {
			continue
		}
		if rq := ts.proj.request(key.Request); rq != nil && rq.owner(ts.key.Thread) == key.Thread.Thread {
			return ep, ts, rq
		}
	}
	return ep, nil, nil
}

func (i Answer) apply(m *machine) {
	ep, ts, rq := m.pendingRequest(i.Request)
	if rq == nil || !ep.connectedOn(i.Link) || rq.arrival != i.Arrival {
		m.notify(Notice{Endpoint: i.Request.Thread.Endpoint, Thread: i.Request.Thread.Thread, Text: messages.EndpointAnswerUnavailable})
		return
	}
	to := ep.recipient(i.Request.Thread.Thread, rq)
	switch {
	case rq.params == nil || to == nil || rq.answeredBy(to):
		m.notify(Notice{Endpoint: ep.id, Thread: i.Request.Thread.Thread, Text: messages.EndpointRequestEnded})
		return
	case to.answered:
		m.emit(respondEffect{link: ep.link, thread: i.Request.Thread, request: rq.id, arrival: i.Arrival, result: i.Result})
	default:
		m.answer(to, reply{result: i.Result})
	}
	rq.answered, rq.warning = true, nil
	m.touch(ts)
	m.touchEndpoint(ep)
}

func (m *machine) responded(msg respondedMsg) {
	ep, ts, rq := m.pendingRequest(RequestKey{Thread: msg.thread, Request: msg.request})
	if rq == nil || !ep.connectedOn(msg.link) || rq.arrival != msg.arrival {
		return
	}
	if !rq.answered || rq.warning != nil || ep.recipient(msg.thread.Thread, rq) == nil {
		return
	}
	text := messages.EndpointCorrectionFailed
	if !rq.structured {
		rq.answered, rq.warning = false, &AnswerWarning{Message: msg.err.Error()}
		m.touch(ts)
		text = messages.EndpointCorrectionFailure(rq.warning.Message)
	}
	m.notify(Notice{Endpoint: msg.thread.Endpoint, Thread: msg.thread.Thread, Text: text})
}

func (i RetryDetails) apply(m *machine) {
	ep, ts, rq := m.pendingRequest(i.Request)
	if rq != nil && rq.read == 0 {
		rq.err = nil
		m.loadDetails(ep, ts)
	}
}

func (i Retry) apply(m *machine) {
	mu := m.mutation(i.OperationID)
	if mu == nil || mu.state != MutationFailed {
		return
	}
	m.mutations = slices.DeleteFunc(m.mutations, func(x *mutation) bool { return x == mu })
	retried := &mutation{key: mu.key, method: mu.method, params: mu.params, payload: mu.payload}
	if !m.admit(m.endpoint(mu.endpoint()), retried) {
		m.mutations = append(m.mutations, mu)
	}
}

func (i Check) apply(m *machine) {
	mu := m.mutation(i.OperationID)
	if mu == nil && m.checkShell(i.OperationID) || mu == nil || mu.state != MutationUnknown || !mu.receipt {
		return
	}
	if ep := m.endpoint(mu.endpoint()); ep.live {
		m.readReceipt(ep, mu)
		return
	}
	m.use(m.endpoint(mu.endpoint()))
}

func (i Dismiss) apply(m *machine) {
	mu := m.mutation(i.OperationID)
	if mu == nil || mu.state == MutationDispatched || mu.state == MutationReconciling {
		return
	}
	m.settle(mu)
}

func (m *machine) settle(mu *mutation) {
	m.mutations = slices.DeleteFunc(m.mutations, func(x *mutation) bool { return x == mu })
	if ep, ts := m.thread(mu.key.thread()); ts != nil {
		m.touch(ts)
		m.progress(ep, ts)
	}
}

func (i Restore) apply(m *machine) {
	mu := m.mutation(i.OperationID)
	if mu == nil || mu.payload.empty() || mu.state != MutationFailed && mu.state != MutationWaiting {
		return
	}
	if m.place(mu.key, mu.payload) {
		m.settle(mu)
	}
}

func (i PostNotice) apply(m *machine) {
	tone := NoticeStatus
	if i.Failure {
		tone = NoticeError
	}
	m.notify(Notice{Text: i.Text, Tone: tone})
}

func (i DismissNotice) apply(m *machine) {
	at := slices.IndexFunc(m.notices, func(n Notice) bool { return n.ID == i.ID })
	if at < 0 {
		return
	}
	text := m.notices[at].Text
	m.notices = slices.DeleteFunc(m.notices, func(n Notice) bool {
		return n.ID <= i.ID && n.Text == text
	})
}
