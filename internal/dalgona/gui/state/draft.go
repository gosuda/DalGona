package state

import (
	"cmp"
	"maps"
	"slices"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
)

const (
	followUpLimit = 32
	followUpBytes = 256 << 10
	NoticeLimit   = 5
)

type AttachmentKind uint8

const (
	AttachmentText AttachmentKind = iota
	AttachmentImage
)

type Attachment struct {
	ID   string
	Kind AttachmentKind
	Name string
	Text string
	URL  string
	lost imageRef
}

type imageRef struct {
	blob  string
	media string
	size  int64
}

func (a Attachment) Missing() bool { return a.Kind == AttachmentImage && a.URL == "" }

type Draft struct {
	Text        string
	Attachments []Attachment
	Revision    uint64
}

type FollowUp struct {
	ID          uint64
	Text        string
	Attachments []Attachment
}

type NoticeTone uint8

const (
	NoticeError NoticeTone = iota
	NoticeStatus
)

type Notice struct {
	ID       uint64
	Endpoint client.EndpointID
	Thread   string
	Text     string
	Tone     NoticeTone
}

func (d Draft) empty() bool { return d.Text == "" && len(d.Attachments) == 0 }

func (d Draft) missingImage() string {
	for _, a := range d.Attachments {
		if a.Missing() {
			return a.Name
		}
	}
	return ""
}

func (d Draft) input() []rpc.InputItem {
	items := make([]rpc.InputItem, 0, 1+len(d.Attachments))
	if d.Text != "" {
		items = append(items, rpc.InputItem{Type: "text", Text: d.Text})
	}
	for _, a := range d.Attachments {
		if a.Kind == AttachmentText {
			items = append(items, rpc.InputItem{Type: "text", Text: a.Text})
		}
	}
	for _, a := range d.Attachments {
		if a.Kind == AttachmentImage {
			items = append(items, rpc.InputItem{Type: "image", URL: a.URL, Name: a.Name})
		}
	}
	return items
}

func (d Draft) textBytes() int {
	n := len(d.Text)
	for _, a := range d.Attachments {
		n += len(a.Text)
	}
	return n
}

func (m *machine) fresh(key DraftKey, d Draft) bool {
	if d.Revision >= m.drafts[key].Revision {
		return true
	}
	m.notify(Notice{Endpoint: key.Endpoint, Thread: key.Thread, Text: messages.EndpointDraftChanged})
	return false
}

func (m *machine) consume(key DraftKey, d Draft) {
	m.drafts[key] = Draft{Revision: d.Revision}
	m.dirty = true
}

func (m *machine) keep(key DraftKey, d Draft) {
	if d.Revision >= m.drafts[key].Revision {
		m.drafts[key] = d
		m.dirty = true
	}
}

func (m *machine) place(key DraftKey, d Draft) bool {
	current := m.drafts[key]
	if !current.empty() {
		m.notify(Notice{Endpoint: key.Endpoint, Thread: key.Thread, Text: messages.EndpointComposerOccupied})
		return false
	}
	d.Revision = current.Revision + 1
	m.drafts[key] = d
	m.dirty = true
	return true
}

func (m *machine) submit(key DraftKey, d Draft, mu *mutation) {
	if !m.fresh(key, d) || d.empty() {
		return
	}
	if name := d.missingImage(); name != "" {
		m.keep(key, d)
		m.notify(Notice{Endpoint: key.Endpoint, Thread: key.Thread, Text: messages.EndpointDraftImageBlocked(name)})
		return
	}
	if m.admit(m.endpoint(key.Endpoint), mu) {
		m.consume(key, d)
		return
	}
	m.keep(key, d)
}

func (m *machine) activeTurn(key ThreadKey) string {
	_, ts := m.thread(key)
	if ts == nil || ts.proj == nil {
		return ""
	}
	return ts.proj.activeTurn
}

func (m *machine) enqueue(key DraftKey, d Draft) {
	if !m.fresh(key, d) || d.empty() {
		return
	}
	if name := d.missingImage(); name != "" {
		m.keep(key, d)
		m.notify(Notice{Endpoint: key.Endpoint, Thread: key.Thread, Text: messages.EndpointDraftImageBlocked(name)})
		return
	}
	queue := m.queues[key]
	used := d.textBytes()
	for _, f := range queue {
		used += len(f.Text) + Draft{Attachments: f.Attachments}.textBytes()
	}
	if len(queue) >= followUpLimit || used > followUpBytes {
		m.keep(key, d)
		m.notify(Notice{Endpoint: key.Endpoint, Thread: key.Thread, Text: messages.EndpointQueueFull(followUpLimit, followUpBytes>>10)})
		return
	}
	m.queues[key] = append(queue, FollowUp{ID: m.next(), Text: d.Text, Attachments: d.Attachments})
	m.consume(key, d)
}

func (m *machine) holdFollowUps(thread ThreadKey) {
	for key, queue := range m.queues {
		if key.thread() != thread || len(queue) == 0 {
			continue
		}
		m.heldQueues[key] = true
		for _, mu := range m.mutations {
			if mu.key == key && mu.method == methodTurnStart && mu.holdOnFailure {
				mu.holdRearmed = true
			}
		}
	}
}

func (m *machine) busy(key ThreadKey) bool {
	return slices.ContainsFunc(m.mutations, func(mu *mutation) bool { return mu.key.thread() == key })
}

func (m *machine) hasFollowUps(thread ThreadKey) bool {
	for key, queue := range m.queues {
		if key.thread() == thread && len(queue) > 0 {
			return true
		}
	}
	return false
}

func (m *machine) progressRecorded(ep *endpointState, ts *threadState) bool {
	if !ts.turns.seen || ts.turns.active != "" || ts.awaitingInitialPage || !ep.seq.passed(ts.cut.cut) || !m.ready(ep, ts) {
		return false
	}
	advance := ts.turns.advance
	ts.turns = turnLedger{}
	if advance == 0 {
		m.holdFollowUps(ts.key)
		return true
	}
	m.progress(ep, ts)
	return true
}

func (m *machine) progress(ep *endpointState, ts *threadState) {
	if ts.awaitingInitialPage || !m.ready(ep, ts) {
		return
	}
	keys := slices.SortedFunc(maps.Keys(m.queues), func(a, b DraftKey) int { return cmp.Compare(a.Window, b.Window) })
	at := slices.IndexFunc(keys, func(k DraftKey) bool { return k.thread() == ts.key && len(m.queues[k]) > 0 })
	if at < 0 {
		return
	}
	delete(m.heldQueues, keys[at])
	m.sendFollowUpFrom(ep, keys[at])
}

func (m *machine) sendFollowUpFrom(ep *endpointState, key DraftKey) bool {
	queue := m.queues[key]
	if len(queue) == 0 {
		return false
	}
	head := queue[0]
	payload := Draft{Text: head.Text, Attachments: head.Attachments}
	params := rpc.TurnStartParams{ThreadID: key.Thread, Input: payload.input(), SandboxPolicy: m.sandboxPolicyFor(key.thread())}
	mu := &mutation{key: key, method: methodTurnStart, params: params, payload: payload, holdOnFailure: m.heldQueues[key]}
	if !m.admit(ep, mu) {
		return false
	}
	m.dropFollowUp(key, head.ID)
	return true
}

func (m *machine) ready(ep *endpointState, ts *threadState) bool {
	if ts.proj != nil && ts.proj.finished(ts.starting) {
		ts.starting = ""
	}
	return ep.live && ts.proj != nil && ts.proj.activeTurn == "" && ts.starting == "" && ts.current() && !m.busy(ts.key)
}

func (m *machine) dropFollowUp(key DraftKey, id uint64) {
	queue := m.queues[key]
	at := slices.IndexFunc(queue, func(f FollowUp) bool { return f.ID == id })
	if at < 0 {
		return
	}

	queue = slices.Delete(slices.Clone(queue), at, at+1)
	if len(queue) == 0 {
		delete(m.queues, key)
		delete(m.heldQueues, key)
	} else {
		m.queues[key] = queue
	}
}

func (m *machine) notify(n Notice) {
	n.ID = m.next()
	m.notices = AppendNotice(m.notices, n, func(n Notice) string { return n.Text })
}

func AppendNotice[T any](events []T, next T, text func(T) string) []T {
	events = append(events, next)
	if len(events) <= NoticeLimit {
		return events
	}
	seen := make(map[string]bool, NoticeLimit)
	discard := 0
	for i, e := range slices.Backward(events) {
		key := text(e)
		if seen[key] {
			discard = i
		}
		seen[key] = true
	}
	return slices.Delete(events, discard, discard+1)
}
