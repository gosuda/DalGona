package state

import (
	"encoding/json/jsontext"

	"github.com/gosuda/marksani"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
)

type DocumentReplica struct {
	ThreadID        string
	ItemID          string
	Generation      string
	DialectRevision int
	Revision        uint64
	Through         int
	Final           bool
	Sealed          []marksani.Block
	Tail            []marksani.Block
}

type documentKey struct{ thread, item string }

type replicaState struct {
	threadID      string
	dialect       int
	revision      uint64
	through       int
	final         bool
	sealed        []marksani.Block
	tail          []marksani.Block
	frags         fragments
	snapshotFrags fragments
	fetching      bool
}

func (s *replicaState) view(item string) *DocumentReplica {
	if s == nil || s.revision == 0 {
		return nil
	}
	return &DocumentReplica{
		ThreadID: s.threadID, ItemID: item, Generation: item,
		DialectRevision: s.dialect, Revision: s.revision, Through: s.through,
		Final: s.final, Sealed: s.sealed, Tail: s.tail,
	}
}

func (ep *endpointState) hasThread(thread string) bool {
	if ep == nil || thread == "" {
		return false
	}
	_, ok := ep.threads[thread]
	return ok
}

func (ep *endpointState) releaseDocuments(thread string) {
	for key := range ep.documents {
		if key.thread == thread {
			delete(ep.documents, key)
		}
	}
}

func (ep *endpointState) replica(thread, item string) *replicaState {
	if ep.documents == nil {
		ep.documents = map[documentKey]*replicaState{}
	}
	st := ep.documents[documentKey{thread: thread, item: item}]
	if st == nil {
		st = &replicaState{}
		ep.documents[documentKey{thread: thread, item: item}] = st
	}
	return st
}

func (ep *endpointState) documentViews(thread string) map[string]*DocumentReplica {
	var out map[string]*DocumentReplica
	for key, st := range ep.documents {
		if key.thread != thread {
			continue
		}
		if view := st.view(key.item); view != nil {
			if out == nil {
				out = map[string]*DocumentReplica{}
			}
			out[key.item] = view
		}
	}
	return out
}

func validDocumentHeader(schema, dialect int, generation, item string) bool {
	return schema == rpc.DocumentSchemaVersion && dialect == marksani.DialectRevision &&
		generation != "" && generation == item
}

func validOpenDocumentPatch(ep *endpointState, patch rpc.DocumentPatch) bool {
	return validDocumentHeader(patch.SchemaVersion, patch.DialectRevision, patch.Generation, patch.ItemID) && ep.hasThread(patch.ThreadID)
}

func validOpenDocumentSnapshot(ep *endpointState, snap rpc.DocumentSnapshot) bool {
	return validDocumentHeader(snap.SchemaVersion, snap.DialectRevision, snap.Generation, snap.ItemID) && ep.hasThread(snap.ThreadID)
}

func marksaniBlocks(blocks []rpc.DocumentBlock) []marksani.Block {
	if len(blocks) == 0 {
		return nil
	}
	out := make([]marksani.Block, 0, len(blocks))
	for _, block := range blocks {
		out = append(out, block.Marksani())
	}
	return out
}

func (m *machine) touchDocument(ep *endpointState, thread string) {
	if ts, ok := ep.threads[thread]; ok && ts != nil {
		m.touch(ts)
	}
}

func (m *machine) applyDocumentPatch(ep *endpointState, patch rpc.DocumentPatch) {
	if !validOpenDocumentPatch(ep, patch) {
		return
	}
	st := ep.replica(patch.ThreadID, patch.ItemID)
	if st.revision == 0 {
		if patch.Base != 0 || patch.Revision != 1 {
			m.requestDocument(ep, patch.ThreadID, patch.ItemID)
			return
		}
	} else if st.threadID != patch.ThreadID || st.dialect != patch.DialectRevision ||
		patch.Base != st.revision || patch.Revision != patch.Base+1 {
		m.requestDocument(ep, patch.ThreadID, patch.ItemID)
		return
	}
	st.threadID, st.dialect = patch.ThreadID, patch.DialectRevision
	st.sealed = append(st.sealed, marksaniBlocks(patch.Sealed)...)
	st.tail = marksaniBlocks(patch.Tail)
	st.revision, st.through, st.final = patch.Revision, patch.Through, patch.Final
	m.touchDocument(ep, patch.ThreadID)
}

func (m *machine) applyDocumentSnapshot(ep *endpointState, snap rpc.DocumentSnapshot) {
	if !validOpenDocumentSnapshot(ep, snap) {
		return
	}
	st := ep.replica(snap.ThreadID, snap.ItemID)
	if st.revision > 0 && (snap.Revision < st.revision || snap.Revision == st.revision && snap.Through == st.through) {
		return
	}
	st.threadID, st.dialect = snap.ThreadID, snap.DialectRevision
	st.sealed = marksaniBlocks(snap.Sealed)
	st.tail = marksaniBlocks(snap.Tail)
	st.revision, st.through, st.final = snap.Revision, snap.Through, snap.Final
	m.touchDocument(ep, snap.ThreadID)
}

func (m *machine) applyDocumentFragment(ep *endpointState, frag rpc.DocumentFragment) {
	if !ep.hasThread(frag.ThreadID) {
		return
	}
	st := ep.replica(frag.ThreadID, frag.ItemID)
	if st.threadID == "" {
		st.threadID = frag.ThreadID
	}
	result, err := st.frags.Add(frag)
	if err != nil {
		m.requestDocument(ep, frag.ThreadID, frag.ItemID)
		return
	}
	if !result.Done {
		return
	}
	m.applyDocumentRecord(ep, result.Method, result.Payload)
}

func (m *machine) applyDocumentRecord(ep *endpointState, method string, payload []byte) {
	switch method {
	case rpc.MethodDocumentPatch:
		patch, err := rpc.DecodeDocumentPatch(jsontext.Value(payload))
		if err == nil {
			m.applyDocumentPatch(ep, patch)
		}
	case rpc.MethodDocumentSnapshot:
		snap, err := rpc.DecodeDocumentSnapshot(jsontext.Value(payload))
		if err == nil {
			m.applyDocumentSnapshot(ep, snap)
		}
	}
}

func (m *machine) requestDocument(ep *endpointState, thread, item string) {
	if !ep.live || !ep.hasThread(thread) || item == "" {
		return
	}
	st := ep.replica(thread, item)
	if st.fetching {
		return
	}
	st.fetching = true
	if st.threadID == "" {
		st.threadID = thread
	}
	m.call(ep, documentCall{link: ep.link, thread: thread, item: item, state: ep.threads[thread]},
		rpc.MethodDocumentSnapshot, rpc.DocumentSnapshotParams{ThreadID: thread, ItemID: item})
}

type documentCall struct {
	link        client.Link
	thread      string
	item        string
	state       *threadState
	transaction string
	index       int
}

func (c documentCall) endpoint(m *machine) *endpointState {
	ep, ok := m.endpoints[c.link.Endpoint]
	if !ok || !ep.live || !ep.connectedOn(c.link) {
		if ok {
			c.stopStale(ep)
		}
		return nil
	}
	if c.state == nil || ep.threads[c.thread] != c.state {
		return nil
	}
	return ep
}

func (c documentCall) resume(m *machine, r resultMsg) {
	ep := c.endpoint(m)
	if ep == nil {
		return
	}
	st := ep.replica(c.thread, c.item)
	if r.err != nil {
		resetReplicaFetch(st)
		return
	}
	snap, frag, err := rpc.DecodeDocumentSnapshotOrFragment(r.raw)
	if err != nil {
		resetReplicaFetch(st)
		return
	}
	if frag == nil {
		st.fetching = false
		m.applyDocumentSnapshot(ep, snap)
		return
	}
	c.resumeFragment(m, ep, st, frag)
}

func resetReplicaFetch(st *replicaState) {
	if st == nil {
		return
	}
	st.fetching = false
	st.snapshotFrags.Reset()
}

func (c documentCall) stopStale(ep *endpointState) {
	if ep.documents == nil {
		return
	}
	resetReplicaFetch(ep.documents[documentKey{thread: c.thread, item: c.item}])
}

func (c documentCall) resumeFragment(m *machine, ep *endpointState, st *replicaState, frag *rpc.DocumentFragment) {
	result, ferr := st.snapshotFrags.Add(*frag)
	if ferr != nil {
		st.fetching = false
		st.snapshotFrags.Reset()
		m.requestDocument(ep, c.thread, c.item)
		return
	}
	if !result.Done {
		m.call(ep, documentCall{link: c.link, thread: c.thread, item: c.item, state: c.state, transaction: frag.Transaction, index: frag.Index + 1},
			rpc.MethodDocumentSnapshot, rpc.DocumentSnapshotParams{
				ThreadID: c.thread, ItemID: c.item, Transaction: frag.Transaction, Index: frag.Index + 1,
			})
		return
	}
	st.fetching = false
	if result.Method == rpc.MethodDocumentSnapshot {
		if decoded, derr := rpc.DecodeDocumentSnapshot(jsontext.Value(result.Payload)); derr == nil {
			m.applyDocumentSnapshot(ep, decoded)
		}
		return
	}
	m.applyDocumentRecord(ep, result.Method, result.Payload)
}

func (i FetchDocument) apply(m *machine) {
	ep, ts := m.thread(i.Thread)
	if ts == nil || ep == nil {
		return
	}
	m.use(ep)
	m.requestDocument(ep, i.Thread.Thread, i.Item)
}

func (m *machine) documentNotified(ep *endpointState, msg notifyMsg) {
	switch msg.method {
	case rpc.MethodDocumentPatch:
		patch, err := rpc.DecodeDocumentPatch(msg.params)
		if err == nil {
			m.applyDocumentPatch(ep, patch)
		}
	case rpc.MethodDocumentSnapshot:
		snap, err := rpc.DecodeDocumentSnapshot(msg.params)
		if err == nil {
			m.applyDocumentSnapshot(ep, snap)
		}
	case rpc.MethodDocumentFragment:
		frag, err := rpc.DecodeDocumentFragment(msg.params)
		if err == nil {
			m.applyDocumentFragment(ep, frag)
		}
	}
}
