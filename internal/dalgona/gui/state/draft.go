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

func (f FollowUp) draft() Draft {
	return Draft{Text: f.Text, Attachments: f.Attachments}
}

func (d Draft) empty() bool { return d.Text == "" && len(d.Attachments) == 0 }

func (a Attachment) Missing() bool { return a.Kind == AttachmentImage && a.URL == "" }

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
	if !m.fresh(key, d) || d.empty() || m.refuseImage(key, d) {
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

func (d Draft) missingImage() string {
	for _, a := range d.Attachments {
		if a.Missing() {
			return cmp.Or(a.Name, "image")
		}
	}
	return ""
}

func (m *machine) refuseImage(key DraftKey, d Draft) bool {
	name := d.missingImage()
	if name != "" {
		m.notify(Notice{Endpoint: key.Endpoint, Thread: key.Thread, Text: messages.EndpointDraftImageBlocked(name)})
	}
	return name != ""
}

func (m *machine) unsavedDrafts() {
	clear(m.unsaved)
	for key, d := range m.drafts {
		if !d.empty() {
			m.unsaved[key] = true
		}
	}
}

func (m *machine) requireTurn(key ThreadKey, turn, refusal string) bool {
	if turn != m.activeTurn(key) {
		refusal = messages.EndpointTurnEnded
	} else if turn != "" {
		return true
	}
	if refusal != "" {
		m.notify(Notice{Endpoint: key.Endpoint, Thread: key.Thread, Text: refusal})
	}
	return false
}

func (m *machine) enqueue(key DraftKey, d Draft) {
	if !m.fresh(key, d) || d.empty() || m.refuseImage(key, d) {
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

func (m *machine) busy(key ThreadKey) bool {
	return slices.ContainsFunc(m.mutations, func(mu *mutation) bool { return mu.key.thread() == key })
}

func (m *machine) progress(ep *endpointState, ts *threadState) {
	earned := ts.turns.advance
	if earned == 0 || !ep.seq.passed(ts.cut.cut) || !m.ready(ep, ts) {
		return
	}
	keys := slices.SortedFunc(maps.Keys(m.queues), func(a, b DraftKey) int { return cmp.Compare(a.Window, b.Window) })
	at := slices.IndexFunc(keys, func(k DraftKey) bool {
		return k.thread() == ts.key && len(m.queues[k]) > 0 && m.queues[k][0].ID < earned
	})
	if at < 0 {
		ts.turns.advance = 0
		return
	}
	m.sendHead(ep, ts, keys[at])
}

func (m *machine) progressCovered(ep *endpointState, e envelope) {
	for _, ts := range ep.threads {
		if e.first <= ts.cut.cut && ts.cut.cut <= e.last {
			m.progress(ep, ts)
		}
	}
}

func (m *machine) sendHead(ep *endpointState, ts *threadState, key DraftKey) {
	if m.admit(ep, m.startMutation(key, m.queues[key][0].draft())) {
		ts.turns.advance = 0
		m.dropFollowUpAt(key, 0)
	}
}

func (m *machine) startMutation(key DraftKey, payload Draft) *mutation {
	params := rpc.TurnStartParams{ThreadID: key.Thread, Input: payload.input(), SandboxPolicy: m.sandboxPolicyFor(key.thread())}
	return &mutation{key: key, method: methodTurnStart, params: params, payload: payload}
}

func (m *machine) ready(ep *endpointState, ts *threadState) bool {
	if ts.proj != nil && ts.proj.finished(ts.starting) {
		ts.starting = ""
	}
	idle := ts.current() && ts.proj.activeTurn == "" && ts.starting == ""
	return ep.live && idle && !m.busy(ts.key)
}

func (m *machine) followUpIndex(key DraftKey, id uint64) int {
	return slices.IndexFunc(m.queues[key], func(f FollowUp) bool { return f.ID == id })
}

func (m *machine) dropFollowUpAt(key DraftKey, at int) {
	queue := m.queues[key]
	if len(queue) == 1 {
		delete(m.queues, key)
	} else {
		m.queues[key] = slices.Concat(queue[:at], queue[at+1:])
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
