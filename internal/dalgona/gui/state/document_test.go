package state

import (
	"encoding/json/jsontext"
	"strconv"
	"testing"

	"github.com/gosuda/marksani"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
)

const (
	docParentThread = "parent-thread"
	docForkThread   = "fork-thread"
	docItem         = "item-1"
)

func docBlock(text string, start int) rpc.DocumentBlock {
	end := start + len(text)
	return rpc.DocumentBlock{
		ID: docItem + "#" + strconv.Itoa(start), Kind: "paragraph", Span: rpc.DocumentSpan{Start: start, End: end},
		Runs: []rpc.DocumentRun{{Kind: "text", Span: rpc.DocumentSpan{Start: start, End: end}, Text: text, Grade: "exact"}},
	}
}

func docSnapshot(thread string, revision uint64, through int, text string) rpc.DocumentSnapshot {
	return rpc.DocumentSnapshot{
		SchemaVersion: rpc.DocumentSchemaVersion, ThreadID: thread, ItemID: docItem, Generation: docItem,
		DialectRevision: marksani.DialectRevision, Revision: revision, Through: through,
		Sealed: []rpc.DocumentBlock{docBlock(text, 0)},
	}
}

func docPatch(thread string, base uint64, through int, text string, start int) rpc.DocumentPatch {
	return rpc.DocumentPatch{
		SchemaVersion: rpc.DocumentSchemaVersion, ThreadID: thread, ItemID: docItem, Generation: docItem,
		DialectRevision: marksani.DialectRevision, Base: base, Revision: base + 1, Through: through,
		Sealed: []rpc.DocumentBlock{docBlock(text, start)},
	}
}

func docMachine(t *testing.T) (*machine, *endpointState) {
	t.Helper()
	m := newMachine()
	ep := m.endpoint(client.EndpointID("ep1"))
	ep.live = true
	ep.phase = client.PhaseConnected
	ep.link = client.Link{Endpoint: ep.id}
	for _, thread := range []string{docParentThread, docForkThread} {
		key := ThreadKey{Endpoint: ep.id, Thread: thread}
		ep.threads[thread] = &threadState{key: key}
	}
	return m, ep
}

func docView(t *testing.T, ep *endpointState, thread string) *DocumentReplica {
	t.Helper()
	view := ep.documentViews(thread)[docItem]
	if view == nil {
		t.Fatalf("no document view for thread %q item %q", thread, docItem)
	}
	return view
}

func sealedTexts(view *DocumentReplica) []string {
	out := make([]string, 0, len(view.Sealed))
	for _, block := range view.Sealed {
		text := ""
		for _, run := range block.Runs {
			text += run.Text
		}
		out = append(out, text)
	}
	return out
}

func expectSealed(t *testing.T, ep *endpointState, thread string, revision uint64, want []string) {
	t.Helper()
	view := docView(t, ep, thread)
	if view.ThreadID != thread || view.Revision != revision {
		t.Fatalf("thread %q view = thread %q revision %d, want revision %d", thread, view.ThreadID, view.Revision, revision)
	}
	got := sealedTexts(view)
	if len(got) != len(want) {
		t.Fatalf("thread %q sealed = %q, want %q", thread, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("thread %q sealed = %q, want %q", thread, got, want)
		}
	}
}

func TestDocumentReplicasKeepEqualRevisionAndThroughPerThread(t *testing.T) {
	m, ep := docMachine(t)
	m.applyDocumentSnapshot(ep, docSnapshot(docParentThread, 3, 6, "parent"))
	expectSealed(t, ep, docParentThread, 3, []string{"parent"})

	m.applyDocumentSnapshot(ep, docSnapshot(docForkThread, 3, 6, "forkxx"))
	expectSealed(t, ep, docForkThread, 3, []string{"forkxx"})
	expectSealed(t, ep, docParentThread, 3, []string{"parent"})

	m.applyDocumentPatch(ep, docPatch(docForkThread, 3, 12, "fork2!", 6))
	expectSealed(t, ep, docForkThread, 4, []string{"forkxx", "fork2!"})
	expectSealed(t, ep, docParentThread, 3, []string{"parent"})
}

func TestDocumentFragmentsAssemblePerThread(t *testing.T) {
	m, ep := docMachine(t)
	parentPayload, err := rpc.Marshal(docPatch(docParentThread, 0, 6, "parent", 0))
	if err != nil {
		t.Fatal(err)
	}
	forkPayload, err := rpc.Marshal(docPatch(docForkThread, 0, 6, "forkxx", 0))
	if err != nil {
		t.Fatal(err)
	}
	frag := func(thread string, index int, payload []byte) rpc.DocumentFragment {
		mid := len(payload) / 2
		var chunk []byte
		switch index {
		case 0:
			chunk = payload[:mid]
		default:
			chunk = payload[mid:]
		}
		return rpc.DocumentFragment{
			SchemaVersion: rpc.DocumentSchemaVersion, ThreadID: thread, ItemID: docItem, Generation: docItem,
			DialectRevision: marksani.DialectRevision, Transaction: docItem + ":1", Method: rpc.MethodDocumentPatch,
			Index: index, Count: 2, Total: len(payload), Payload: chunk,
		}
	}
	m.applyDocumentFragment(ep, frag(docParentThread, 0, parentPayload))
	m.applyDocumentFragment(ep, frag(docForkThread, 0, forkPayload))
	m.applyDocumentFragment(ep, frag(docParentThread, 1, parentPayload))
	expectSealed(t, ep, docParentThread, 1, []string{"parent"})
	if view := ep.documentViews(docForkThread)[docItem]; view != nil {
		t.Fatalf("fork view appeared before its final fragment: %+v", view)
	}
	m.applyDocumentFragment(ep, frag(docForkThread, 1, forkPayload))
	expectSealed(t, ep, docForkThread, 1, []string{"forkxx"})
	expectSealed(t, ep, docParentThread, 1, []string{"parent"})
}

func TestDocumentFetchInFlightForParentDoesNotSuppressFork(t *testing.T) {
	m, ep := docMachine(t)
	key := func(thread string) ThreadKey { return ThreadKey{Endpoint: ep.id, Thread: thread} }
	FetchDocument{Thread: key(docParentThread), Item: docItem}.apply(m)
	FetchDocument{Thread: key(docForkThread), Item: docItem}.apply(m)
	FetchDocument{Thread: key(docParentThread), Item: docItem}.apply(m)

	var threads []string
	for _, effect := range m.takeEffects() {
		call, ok := effect.(callEffect)
		if !ok {
			t.Fatalf("effect = %T, want callEffect", effect)
		}
		if call.method != rpc.MethodDocumentSnapshot {
			t.Fatalf("call method = %q, want %q", call.method, rpc.MethodDocumentSnapshot)
		}
		params, ok := call.params.(rpc.DocumentSnapshotParams)
		if !ok {
			t.Fatalf("call params = %T, want DocumentSnapshotParams", call.params)
		}
		threads = append(threads, params.ThreadID)
	}
	if len(threads) != 2 || threads[0] != docParentThread || threads[1] != docForkThread {
		t.Fatalf("snapshot fetch threads = %q, want [%q %q]", threads, docParentThread, docForkThread)
	}
}

func TestLateSnapshotForParentDoesNotEnterFork(t *testing.T) {
	m, ep := docMachine(t)
	m.applyDocumentSnapshot(ep, docSnapshot(docParentThread, 3, 6, "parent"))
	m.applyDocumentSnapshot(ep, docSnapshot(docForkThread, 3, 6, "forkxx"))
	m.applyDocumentPatch(ep, docPatch(docForkThread, 3, 12, "fork2!", 6))

	late, err := rpc.Marshal(docSnapshot(docParentThread, 5, 6, "latep!"))
	if err != nil {
		t.Fatal(err)
	}
	call := documentCall{link: ep.link, thread: docParentThread, item: docItem, state: ep.threads[docParentThread]}
	call.resume(m, resultMsg{endpoint: ep.id, raw: jsontext.Value(late)})

	expectSealed(t, ep, docParentThread, 5, []string{"latep!"})
	expectSealed(t, ep, docForkThread, 4, []string{"forkxx", "fork2!"})
}

func TestDocumentSnapshotPagingDoesNotDisturbLiveFragments(t *testing.T) {
	m, ep := docMachine(t)
	snapshotPayload, err := rpc.Marshal(docSnapshot(docParentThread, 2, 8, "snaped"))
	if err != nil {
		t.Fatal(err)
	}
	patchPayload, err := rpc.Marshal(docPatch(docParentThread, 0, 6, "live!!", 0))
	if err != nil {
		t.Fatal(err)
	}
	fragment := func(method, transaction string, index int, payload []byte) rpc.DocumentFragment {
		mid := len(payload) / 2
		chunk := payload[mid:]
		if index == 0 {
			chunk = payload[:mid]
		}
		return rpc.DocumentFragment{
			SchemaVersion: rpc.DocumentSchemaVersion, ThreadID: docParentThread, ItemID: docItem, Generation: docItem,
			DialectRevision: marksani.DialectRevision, Transaction: transaction, Method: method,
			Index: index, Count: 2, Total: len(payload), Payload: chunk,
		}
	}
	st := ep.replica(docParentThread, docItem)
	call := documentCall{link: ep.link, thread: docParentThread, item: docItem, state: ep.threads[docParentThread]}
	snapshotFirst := fragment(rpc.MethodDocumentSnapshot, "snapshot:1", 0, snapshotPayload)
	call.resumeFragment(m, ep, st, &snapshotFirst)
	m.applyDocumentFragment(ep, fragment(rpc.MethodDocumentPatch, "item-1:1", 0, patchPayload))
	m.applyDocumentFragment(ep, fragment(rpc.MethodDocumentPatch, "item-1:1", 1, patchPayload))
	expectSealed(t, ep, docParentThread, 1, []string{"live!!"})
	snapshotSecond := fragment(rpc.MethodDocumentSnapshot, "snapshot:1", 1, snapshotPayload)
	call.resumeFragment(m, ep, st, &snapshotSecond)
	expectSealed(t, ep, docParentThread, 2, []string{"snaped"})
}

func TestClosingThreadSubscriptionDiscardsReplicasAndBlocksLateUpdates(t *testing.T) {
	m, ep := docMachine(t)
	parentKey := ThreadKey{Endpoint: ep.id, Thread: docParentThread}
	window := WindowID("w1")
	ep.threads[docParentThread].interest = map[WindowID]int{window: 1}
	m.windows[window] = []ThreadKey{parentKey}

	m.applyDocumentSnapshot(ep, docSnapshot(docParentThread, 2, 6, "part!!"))
	m.applyDocumentSnapshot(ep, docSnapshot(docForkThread, 1, 6, "fork!!"))
	oldState := ep.threads[docParentThread]

	snapshotPayload, err := rpc.Marshal(docSnapshot(docParentThread, 3, 6, "paged!"))
	if err != nil {
		t.Fatal(err)
	}
	mid := len(snapshotPayload) / 2
	st := ep.replica(docParentThread, docItem)
	st.fetching = true
	_, err = st.snapshotFrags.Add(rpc.DocumentFragment{
		SchemaVersion: rpc.DocumentSchemaVersion, ThreadID: docParentThread, ItemID: docItem, Generation: docItem,
		DialectRevision: marksani.DialectRevision, Transaction: "item-1:3", Method: rpc.MethodDocumentSnapshot,
		Index: 0, Count: 2, Total: len(snapshotPayload), Payload: snapshotPayload[:mid],
	})
	if err != nil {
		t.Fatal(err)
	}

	CloseView{Window: window, Thread: parentKey}.apply(m)
	_ = m.takeEffects()

	requireNoDocumentView(t, ep, "closed thread retained replica view")
	requireNoDocumentState(t, ep, "closed thread retained document state entry")

	lateRaw, err := rpc.Marshal(docSnapshot(docParentThread, 4, 6, "stale!"))
	if err != nil {
		t.Fatal(err)
	}
	documentCall{link: ep.link, thread: docParentThread, item: docItem, state: oldState}.resume(m, resultMsg{endpoint: ep.id, raw: jsontext.Value(lateRaw)})
	m.applyDocumentPatch(ep, docPatch(docParentThread, 0, 6, "latep!", 0))
	m.applyDocumentSnapshot(ep, docSnapshot(docParentThread, 5, 6, "lates!"))
	m.applyDocumentFragment(ep, rpc.DocumentFragment{
		SchemaVersion: rpc.DocumentSchemaVersion, ThreadID: docParentThread, ItemID: docItem, Generation: docItem,
		DialectRevision: marksani.DialectRevision, Transaction: "item-1:1", Method: rpc.MethodDocumentPatch,
		Index: 0, Count: 2, Total: len(snapshotPayload), Payload: snapshotPayload[:mid],
	})
	requireNoDocumentState(t, ep, "unsubscribed thread accepted late document state")

	ep.threads[docParentThread] = &threadState{key: parentKey, interest: map[WindowID]int{window: 1}}
	FetchDocument{Thread: parentKey, Item: docItem}.apply(m)
	effects := m.takeEffects()
	if len(effects) != 1 {
		t.Fatalf("reopened thread effects = %d, want 1 snapshot fetch", len(effects))
	}
	documentCall{link: ep.link, thread: docParentThread, item: docItem, state: oldState}.resume(m, resultMsg{endpoint: ep.id, raw: jsontext.Value(lateRaw)})
	requireNoDocumentView(t, ep, "stale subscription reply after reopen became visible")

	finalSnap := docSnapshot(docParentThread, 6, 6, "full!!")
	finalSnap.Final = true
	finalRaw, err := rpc.Marshal(finalSnap)
	if err != nil {
		t.Fatal(err)
	}
	documentCall{link: ep.link, thread: docParentThread, item: docItem, state: ep.threads[docParentThread]}.resume(m, resultMsg{endpoint: ep.id, raw: jsontext.Value(finalRaw)})
	expectSealed(t, ep, docParentThread, 6, []string{"full!!"})
	expectSealed(t, ep, docForkThread, 1, []string{"fork!!"})
}

func requireNoDocumentView(t *testing.T, ep *endpointState, message string) {
	t.Helper()
	if view := ep.documentViews(docParentThread)[docItem]; view != nil {
		t.Fatalf("%s: %+v", message, view)
	}
}

func requireNoDocumentState(t *testing.T, ep *endpointState, message string) {
	t.Helper()
	if _, exists := ep.documents[documentKey{thread: docParentThread, item: docItem}]; exists {
		t.Fatal(message)
	}
}
