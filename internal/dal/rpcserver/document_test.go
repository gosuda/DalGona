package rpcserver

import (
	"bufio"
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/document"
	"github.com/gosuda/marksani"
)

type documentMessage struct {
	snapshot *rpc.DocumentSnapshot
	patch    *rpc.DocumentPatch
}

func sseDeltaEvent(text string) string {
	return sseEvent("response.output_text.delta", `{"type":"response.output_text.delta","output_index":0,"delta":`+quoted(text)+`}`)
}

func takeUntilEvent(t *testing.T, c *nativeClient, log *[]rpc.Event, match func(rpc.Event) bool) rpc.Event {
	t.Helper()
	return takeUntilEventWithin(t, c, log, match, waitLimit)
}

func takeUntilEventWithin(t *testing.T, c *nativeClient, log *[]rpc.Event, match func(rpc.Event) bool, wait time.Duration) rpc.Event {
	t.Helper()
	deadline := time.After(wait)
	for {
		select {
		case event := <-c.events:
			*log = append(*log, event)
			if match(event) {
				return event
			}
		case <-deadline:
			if len(*log) > 0 {
				t.Fatalf("no matching event after %d events (last event: %s)", len(*log), (*log)[len(*log)-1].Method)
			}
			t.Fatalf("no matching event after %d events", len(*log))
			return rpc.Event{}
		}
	}
}

func takeThroughCompletion(t *testing.T, c *nativeClient, log *[]rpc.Event) {
	t.Helper()
	takeUntilEvent(t, c, log, func(event rpc.Event) bool { return event.Method == "turn/completed" })
}

func takeThroughCompletionWithin(t *testing.T, c *nativeClient, log *[]rpc.Event, wait time.Duration) {
	t.Helper()
	takeUntilEventWithin(t, c, log, func(event rpc.Event) bool { return event.Method == "turn/completed" }, wait)
}

func agentItemID(t *testing.T, events []rpc.Event) string {
	t.Helper()
	for _, event := range events {
		if event.Method == "item/completed" && eventItem(t, event).Type == rpc.KindAgent {
			return eventItem(t, event).ID
		}
	}
	t.Fatal("no completed agent item")
	return ""
}

func assembleDocumentFragments(t *testing.T, fragments []rpc.DocumentFragment) []byte {
	t.Helper()
	if len(fragments) == 0 {
		t.Fatal("no fragments to assemble")
	}
	ordered := slices.Clone(fragments)
	slices.SortFunc(ordered, func(a, b rpc.DocumentFragment) int { return a.Index - b.Index })
	var out []byte
	for i, frag := range ordered {
		if frag.Index != i {
			t.Fatalf("fragment indexes = %v, want contiguous from 0", ordered)
		}
		out = append(out, frag.Payload...)
	}
	if len(out) != ordered[0].Total {
		t.Fatalf("assembled %d bytes, fragment total %d", len(out), ordered[0].Total)
	}
	return out
}

type documentMessageCollector struct {
	t          *testing.T
	out        []documentMessage
	assemblies map[string][]rpc.DocumentFragment
}

func (c *documentMessageCollector) handle(event rpc.Event) {
	switch event.Method {
	case rpc.MethodDocumentSnapshot:
		snap, err := rpc.DecodeDocumentSnapshot(event.Params)
		if err != nil {
			c.t.Fatalf("decode document snapshot notification: %v", err)
		}
		c.out = append(c.out, documentMessage{snapshot: &snap})
	case rpc.MethodDocumentPatch:
		patch, err := rpc.DecodeDocumentPatch(event.Params)
		if err != nil {
			c.t.Fatalf("decode document patch notification: %v", err)
		}
		c.out = append(c.out, documentMessage{patch: &patch})
	case rpc.MethodDocumentFragment:
		c.handleFragment(event)
	}
}

func (c *documentMessageCollector) handleFragment(event rpc.Event) {
	frag, err := rpc.DecodeDocumentFragment(event.Params)
	if err != nil {
		c.t.Fatalf("decode document fragment notification: %v", err)
	}
	key := frag.Method + "\x00" + frag.Transaction
	c.assemblies[key] = append(c.assemblies[key], frag)
	if len(c.assemblies[key]) != frag.Count {
		return
	}
	raw := assembleDocumentFragments(c.t, c.assemblies[key])
	c.appendReassembled(frag.Method, raw)
	delete(c.assemblies, key)
}

func (c *documentMessageCollector) appendReassembled(method string, raw []byte) {
	switch method {
	case rpc.MethodDocumentSnapshot:
		snap, err := rpc.DecodeDocumentSnapshot(jsontext.Value(raw))
		if err != nil {
			c.t.Fatalf("decode reassembled snapshot: %v", err)
		}
		c.out = append(c.out, documentMessage{snapshot: &snap})
	case rpc.MethodDocumentPatch:
		patch, err := rpc.DecodeDocumentPatch(jsontext.Value(raw))
		if err != nil {
			c.t.Fatalf("decode reassembled patch: %v", err)
		}
		c.out = append(c.out, documentMessage{patch: &patch})
	default:
		c.t.Fatalf("fragment method %q", method)
	}
}

func documentMessages(t *testing.T, events []rpc.Event) []documentMessage {
	t.Helper()
	c := &documentMessageCollector{t: t, assemblies: map[string][]rpc.DocumentFragment{}}
	for _, event := range events {
		c.handle(event)
	}
	if len(c.assemblies) != 0 {
		t.Fatalf("incomplete fragment transactions %v", c.assemblies)
	}
	return c.out
}

func applyDocumentPatch(t *testing.T, view *rpc.DocumentSnapshot, patch rpc.DocumentPatch) {
	t.Helper()
	if patch.ThreadID != view.ThreadID || patch.ItemID != view.ItemID || patch.Generation != view.Generation {
		t.Fatalf("patch identity thread=%q item=%q generation=%q, view thread=%q item=%q generation=%q", patch.ThreadID, patch.ItemID, patch.Generation, view.ThreadID, view.ItemID, view.Generation)
	}
	if patch.DialectRevision != marksani.DialectRevision {
		t.Fatalf("patch dialectRevision = %d, want %d", patch.DialectRevision, marksani.DialectRevision)
	}
	if patch.Base != view.Revision {
		t.Fatalf("patch base = %d, view revision = %d", patch.Base, view.Revision)
	}
	view.Sealed = append(view.Sealed, patch.Sealed...)
	view.Tail = patch.Tail
	view.Revision = patch.Revision
	view.Through = patch.Through
	view.Final = patch.Final
}

func applyDocumentMessages(t *testing.T, messages []documentMessage) rpc.DocumentSnapshot {
	t.Helper()
	if len(messages) == 0 || messages[0].snapshot == nil {
		t.Fatalf("first document message is not a snapshot: %+v", messages)
	}
	view := *messages[0].snapshot
	for _, msg := range messages[1:] {
		if msg.patch == nil {
			t.Fatalf("unexpected non-patch document message after snapshot: %+v", msg)
		}
		applyDocumentPatch(t, &view, *msg.patch)
	}
	return view
}

func replayedDocumentSnapshot(t *testing.T, threadID, itemID string, text []byte, final bool) rpc.DocumentSnapshot {
	t.Helper()
	var patches []marksani.Patch
	var err error
	if final {
		patches, err = document.ReplayFinal(itemID, text, document.ServerOptions)
	} else {
		patches, err = document.ReplayLive(itemID, text, document.ServerOptions)
	}
	if err != nil {
		t.Fatal(err)
	}
	view := document.Snapshot{
		Key:             document.MessageKey{Thread: threadID, Item: itemID},
		Generation:      itemID,
		DialectRevision: marksani.DialectRevision,
	}
	for _, patch := range patches {
		view.Sealed = append(view.Sealed, patch.Sealed...)
		view.Tail = patch.Tail
		view.Revision = patch.Revision
		view.Through = patch.Through
		view.Final = patch.Final
	}
	wire, err := documentSnapshotFromDocument(view, text)
	if err != nil {
		t.Fatal(err)
	}
	return wire
}

func expectedFinalDocumentSnapshot(t *testing.T, threadID, itemID string, text []byte) rpc.DocumentSnapshot {
	t.Helper()
	return replayedDocumentSnapshot(t, threadID, itemID, text, true)
}

func expectedLiveDocumentSnapshot(t *testing.T, threadID, itemID string, text []byte) rpc.DocumentSnapshot {
	t.Helper()
	return replayedDocumentSnapshot(t, threadID, itemID, text, false)
}

func sameDocumentModel(t *testing.T, want, got rpc.DocumentSnapshot) {
	t.Helper()
	want.Revision = 0
	got.Revision = 0
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("document model mismatch\nwant %+v\ngot  %+v", want, got)
	}
}

func liveDocumentSource(t *testing.T, a *nativeClient, threadID string, initial rpc.DocumentSnapshot, want string) {
	t.Helper()
	live := a.call(rpc.MethodDocumentSource, map[string]any{
		"threadId": threadID, "itemId": initial.ItemID, "generation": initial.Generation,
		"dialectRevision": marksani.DialectRevision, "span": map[string]any{"start": 0, "end": len(want)},
	})
	if live.Error != nil {
		t.Fatalf("live document source failed: %+v", live.Error)
	}
	sourceResult, err := rpc.DecodeDocumentSourceResult(live.Result)
	if err != nil {
		t.Fatal(err)
	}
	if string(sourceResult.Source) != want {
		t.Fatalf("live source = %q, want %q", sourceResult.Source, want)
	}
}

func requireSameDocumentSequences(t *testing.T, seqA, seqB []documentMessage) {
	t.Helper()
	if len(seqA) != len(seqB) {
		t.Fatalf("document message counts a=%d b=%d", len(seqA), len(seqB))
	}
	for i := range seqA {
		if !reflect.DeepEqual(seqA[i], seqB[i]) {
			t.Fatalf("document message %d differs\na %+v\nb %+v", i, seqA[i], seqB[i])
		}
	}
}

func requireSawAgentDelta(t *testing.T, events []rpc.Event) {
	t.Helper()
	for _, event := range events {
		if event.Method == "item/agentMessage/delta" {
			return
		}
	}
	t.Fatal("legacy agent delta notification missing")
}

func TestDocumentLiveTwoConnectionsGetIdenticalSequences(t *testing.T) {
	parallelRig(t)
	r := newRig(t, config.ApprovalYolo)
	a := r.connectNative(ServeOptions{})
	threadID := a.startThread(r)
	b := r.connectNative(ServeOptions{})
	b.ok("thread/resume", map[string]any{"threadId": threadID}, nil)
	gate := make(chan struct{})
	part1 := "# Title\n\nfirst *open"
	part2 := " tail*\n\nsecond paragraph"
	r.llm.push(llmReply{prefix: sseDeltaEvent(part1), gate: gate, body: sseText(part2)})
	a.ok("turn/start", prompt(threadID, "hi"), nil)
	var logA, logB []rpc.Event
	snapEvent := takeUntilEvent(t, a, &logA, func(event rpc.Event) bool { return event.Method == rpc.MethodDocumentSnapshot })
	takeUntilEvent(t, b, &logB, func(event rpc.Event) bool { return event.Method == rpc.MethodDocumentSnapshot })
	initial, err := rpc.DecodeDocumentSnapshot(snapEvent.Params)
	if err != nil {
		t.Fatal(err)
	}
	liveDocumentSource(t, a, threadID, initial, part1)
	close(gate)
	takeThroughCompletion(t, a, &logA)
	takeThroughCompletion(t, b, &logB)
	seqA := documentMessages(t, logA)
	seqB := documentMessages(t, logB)
	requireSameDocumentSequences(t, seqA, seqB)
	view := applyDocumentMessages(t, seqA)
	if !view.Final {
		t.Fatal("applied live view is not final")
	}
	sameDocumentModel(t, expectedFinalDocumentSnapshot(t, threadID, initial.ItemID, []byte(part1+part2)), view)
	requireSawAgentDelta(t, logA)
}

func TestDocumentLiveProjectsControlRunes(t *testing.T) {
	parallelRig(t)
	r := newRig(t, config.ApprovalYolo)
	a := r.connectNative(ServeOptions{})
	threadID := a.startThread(r)
	const text = "LiveWitness\x1b]52;c;UFRZUE9JU09O\aAfterOSC\x1b[987;654HAfterCSI\u202eRTL\u202c界𐐷"
	gate := make(chan struct{})
	r.llm.push(llmReply{prefix: sseDeltaEvent(text), gate: gate, body: sseCompleted()})
	a.ok("turn/start", prompt(threadID, "hi"), nil)
	var log []rpc.Event
	takeUntilEvent(t, a, &log, func(event rpc.Event) bool { return event.Method == rpc.MethodDocumentSnapshot })
	close(gate)
	takeThroughCompletion(t, a, &log)
	view := applyDocumentMessages(t, documentMessages(t, log))
	rendered := documentBlockText(view.Sealed) + documentBlockText(view.Tail)
	for _, want := range []string{"AfterOSC", "<U+202E>", "<U+202C>", "界𐐷"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("projected document lost %q: %q", want, rendered)
		}
	}
	for _, forbidden := range []string{"UFRZUE9JU09O", "\u202e", "\u202c", "\x1b"} {
		if strings.Contains(rendered, forbidden) {
			t.Fatalf("projected document kept %q: %q", forbidden, rendered)
		}
	}
}

func documentBlockText(blocks []rpc.DocumentBlock) string {
	var out strings.Builder
	for _, block := range blocks {
		for _, run := range block.Runs {
			out.WriteString(run.Text)
		}
		for _, child := range block.Children {
			out.WriteString(documentBlockText([]rpc.DocumentBlock{child}))
		}
	}
	return out.String()
}

func TestDocumentLateAttachSnapshotMatchesReplay(t *testing.T) {
	parallelRig(t)
	r := newRig(t, config.ApprovalYolo)
	a := r.connectNative(ServeOptions{})
	threadID := a.startThread(r)
	gate := make(chan struct{})
	part1 := "# Title\n\nfirst *open"
	var rest []string
	full := []byte(part1)
	for i := range 40 {
		chunk := " chunk-" + strconv.Itoa(i)
		rest = append(rest, chunk)
		full = append(full, chunk...)
	}
	r.llm.push(llmReply{prefix: sseDeltaEvent(part1), gate: gate, body: sseText(rest...)})
	a.ok("turn/start", prompt(threadID, "hi"), nil)
	var logA []rpc.Event
	takeUntilEvent(t, a, &logA, func(event rpc.Event) bool { return event.Method == rpc.MethodDocumentSnapshot })
	late := r.connectNative(ServeOptions{})
	late.ok("thread/resume", map[string]any{"threadId": threadID}, nil)
	close(gate)
	var logLate []rpc.Event
	takeThroughCompletion(t, late, &logLate)
	seq := documentMessages(t, logLate)
	if len(seq) == 0 || seq[0].snapshot == nil {
		t.Fatalf("late attach did not start with a snapshot: %+v", seq)
	}
	initial := *seq[0].snapshot
	if initial.Through <= len(part1) || initial.Through > len(full) {
		t.Fatalf("late snapshot through = %d, want within (%d,%d]", initial.Through, len(part1), len(full))
	}
	sameDocumentModel(t, expectedLiveDocumentSnapshot(t, threadID, initial.ItemID, full[:initial.Through]), initial)
	view := applyDocumentMessages(t, seq)
	if !view.Final {
		t.Fatal("late applied view is not final")
	}
	sameDocumentModel(t, expectedFinalDocumentSnapshot(t, threadID, initial.ItemID, full), view)
}

type completedDocumentTurn struct {
	threadID string
	text     string
	wait     time.Duration
}

func runCompletedDocumentTurn(t *testing.T, a *nativeClient, r *rig, turn completedDocumentTurn) ([]rpc.Event, string) {
	t.Helper()
	wait := turn.wait
	if wait == 0 {
		wait = waitLimit
	}
	r.llm.push(llmReply{body: sseText(turn.text)})
	a.ok("turn/start", prompt(turn.threadID, "hi"), nil)
	var log []rpc.Event
	takeThroughCompletionWithin(t, a, &log, wait)
	return log, agentItemID(t, log)
}

func requireInvalidParams(t *testing.T, result message, label string) {
	t.Helper()
	if result.Error == nil || result.Error.Code != rpc.CodeInvalidParams {
		t.Fatalf("%s error = %+v, want invalid params", label, result.Error)
	}
}

func requireExactDocumentSnapshot(t *testing.T, want, got rpc.DocumentSnapshot, label string) {
	t.Helper()
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("%s mismatch\nwant %+v\ngot  %+v", label, want, got)
	}
}

func requestContinuationFragment(t *testing.T, c *nativeClient, first rpc.DocumentFragment, index int) rpc.DocumentFragment {
	t.Helper()
	m := c.call(rpc.MethodDocumentSnapshot, map[string]any{"threadId": first.ThreadID, "itemId": first.ItemID, "transaction": first.Transaction, "index": index})
	if m.Error != nil {
		t.Fatalf("fragment %d failed: %+v", index, m.Error)
	}
	cont, decodeErr := rpc.DecodeDocumentFragment(m.Result)
	if decodeErr != nil {
		t.Fatal(decodeErr)
	}
	if cont.Index != index || cont.Count != first.Count || cont.Total != first.Total || cont.Transaction != first.Transaction {
		t.Fatalf("fragment %d = %+v, want continuation of %+v", index, cont, first)
	}
	return cont
}

func requestDocumentSnapshot(t *testing.T, c *nativeClient, threadID, itemID string) rpc.DocumentSnapshot {
	t.Helper()
	first := c.call(rpc.MethodDocumentSnapshot, map[string]any{"threadId": threadID, "itemId": itemID})
	if first.Error != nil {
		t.Fatalf("document snapshot failed: %+v", first.Error)
	}
	snap, frag, err := rpc.DecodeDocumentSnapshotOrFragment(first.Result)
	if err != nil {
		t.Fatal(err)
	}
	if frag == nil {
		return snap
	}
	fragments := []rpc.DocumentFragment{*frag}
	for index := 1; index < frag.Count; index++ {
		fragments = append(fragments, requestContinuationFragment(t, c, *frag, index))
	}
	raw := assembleDocumentFragments(t, fragments)
	snap, err = rpc.DecodeDocumentSnapshot(jsontext.Value(raw))
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

func requireCompletedSnapshot(t *testing.T, a *nativeClient, r *rig, threadID, text string) string {
	t.Helper()
	_, itemID := runCompletedDocumentTurn(t, a, r, completedDocumentTurn{threadID: threadID, text: text})
	got := requestDocumentSnapshot(t, a, threadID, itemID)
	want := expectedFinalDocumentSnapshot(t, threadID, itemID, []byte(text))
	requireExactDocumentSnapshot(t, want, got, "completed snapshot")
	return itemID
}

func TestDocumentCompletedSnapshotInlineAndBlob(t *testing.T) {
	parallelRig(t)
	r := newRig(t, config.ApprovalYolo)
	a := r.connectNative(ServeOptions{})
	threadID := a.startThread(r)
	inline := "# Inline\n\nalpha\r\nbeta **bold**\n"
	itemID := requireCompletedSnapshot(t, a, r, threadID, inline)
	source := a.call(rpc.MethodDocumentSource, map[string]any{
		"threadId": threadID, "itemId": itemID, "generation": itemID,
		"dialectRevision": marksani.DialectRevision, "span": map[string]any{"start": 0, "end": len(inline) + 1},
	})
	requireInvalidParams(t, source, "out of range source")
	var b strings.Builder
	for i := range 6000 {
		fmt.Fprintf(&b, "blob **line** %d %d\n\n", i, i*31%997)
	}
	blob := b.String()
	requireCompletedSnapshot(t, a, r, threadID, blob)
	missing := a.call(rpc.MethodDocumentSnapshot, map[string]any{"threadId": threadID, "itemId": "missing-item"})
	requireInvalidParams(t, missing, "missing item snapshot")
	unknown := a.call(rpc.MethodDocumentSnapshot, map[string]any{"threadId": "missing-thread", "itemId": "missing-item"})
	requireInvalidParams(t, unknown, "missing thread snapshot")
}

func requireSourceBytes(t *testing.T, result message, want []byte, label string) {
	t.Helper()
	if result.Error != nil {
		t.Fatalf("%s source failed: %+v", label, result.Error)
	}
	decoded, err := rpc.DecodeDocumentSourceResult(result.Result)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(decoded.Source, want) {
		t.Fatalf("%s source bytes = %q, want %q", label, decoded.Source, want)
	}
}

func TestDocumentSourceBytesChunksAndRejection(t *testing.T) {
	parallelRig(t)
	r := newRig(t, config.ApprovalYolo)
	a := r.connectNative(ServeOptions{})
	threadID := a.startThread(r)
	var b strings.Builder
	for i := range 12000 {
		fmt.Fprintf(&b, "alpha%d\r\nbeta **bold** %d\n\n", i, i*13%997)
	}
	text := b.String()
	_, itemID := runCompletedDocumentTurn(t, a, r, completedDocumentTurn{threadID: threadID, text: text, wait: 4 * waitLimit})
	read := func(start, end int) message {
		return a.call(rpc.MethodDocumentSource, map[string]any{
			"threadId": threadID, "itemId": itemID, "generation": itemID,
			"dialectRevision": marksani.DialectRevision, "span": map[string]any{"start": start, "end": end},
		})
	}
	requireSourceBytes(t, read(0, rpc.DocumentSourceChunkLimit), []byte(text)[:rpc.DocumentSourceChunkLimit], "chunk")
	requireSourceBytes(t, read(3, 40), []byte(text)[3:40], "subspan")
	requireInvalidParams(t, read(0, rpc.DocumentSourceChunkLimit+1), "over-limit source")
	requireInvalidParams(t, read(len(text)-1, len(text)+1), "beyond-end source")
	requireInvalidParams(t, a.call(rpc.MethodDocumentSource, map[string]any{
		"threadId": threadID, "itemId": itemID, "generation": itemID,
		"dialectRevision": marksani.DialectRevision, "span": map[string]any{"start": -1, "end": 1},
	}), "negative span")
	requireInvalidParams(t, a.call(rpc.MethodDocumentSource, map[string]any{
		"threadId": threadID, "itemId": itemID, "generation": itemID,
		"dialectRevision": marksani.DialectRevision,
	}), "missing span")
	_ = a.failsWith(rpc.MethodDocumentSource, map[string]any{
		"threadId": threadID, "itemId": itemID, "generation": "stale-item",
		"dialectRevision": marksani.DialectRevision, "span": map[string]any{"start": 0, "end": 1},
	}, rpc.ErrorStaleRevision)
	_ = a.failsWith(rpc.MethodDocumentSource, map[string]any{
		"threadId": threadID, "itemId": itemID, "generation": itemID,
		"dialectRevision": marksani.DialectRevision + 1, "span": map[string]any{"start": 0, "end": 1},
	}, rpc.ErrorStaleRevision)
}

func firstSnapshotFragment(t *testing.T, a *nativeClient, threadID, itemID string) rpc.DocumentFragment {
	t.Helper()
	first := a.call(rpc.MethodDocumentSnapshot, map[string]any{"threadId": threadID, "itemId": itemID})
	if first.Error != nil {
		t.Fatalf("snapshot fragment request failed: %+v", first.Error)
	}
	frag, err := rpc.DecodeDocumentFragment(first.Result)
	if err != nil {
		t.Fatal(err)
	}
	if frag.Index != 0 || frag.Count < 2 || frag.Total <= rpc.DocumentFrameLimit {
		t.Fatalf("first fragment = %+v, want oversized snapshot fragment 0", frag)
	}
	if frag.Method != rpc.MethodDocumentSnapshot || !strings.HasPrefix(frag.Transaction, itemID+":") {
		t.Fatalf("first fragment method=%q transaction=%q", frag.Method, frag.Transaction)
	}
	return frag
}

func collectSnapshotFragments(t *testing.T, a *nativeClient, first rpc.DocumentFragment) []rpc.DocumentFragment {
	t.Helper()
	fragments := []rpc.DocumentFragment{first}
	for index := 1; index < first.Count; index++ {
		fragments = append(fragments, requestContinuationFragment(t, a, first, index))
	}
	return fragments
}

func TestDocumentSnapshotFragmentContinuation(t *testing.T) {
	parallelRig(t)
	r := newRig(t, config.ApprovalYolo)
	a := r.connectNative(ServeOptions{})
	threadID := a.startThread(r)
	var b strings.Builder
	for i := range 12000 {
		fmt.Fprintf(&b, "fragment **bold** line %d with some varied words alpha%d beta%d gamma%d delta%d epsilon%d zeta%d\n\n", i, i%97, i%89, i%83, i%79, i%73, i%71)
	}
	text := b.String()
	_, itemID := runCompletedDocumentTurn(t, a, r, completedDocumentTurn{threadID: threadID, text: text, wait: 4 * waitLimit})
	frag0 := firstSnapshotFragment(t, a, threadID, itemID)
	fragments := collectSnapshotFragments(t, a, frag0)
	raw := assembleDocumentFragments(t, fragments)
	snap, err := rpc.DecodeDocumentSnapshot(jsontext.Value(raw))
	if err != nil {
		t.Fatal(err)
	}
	requireExactDocumentSnapshot(t, expectedFinalDocumentSnapshot(t, threadID, itemID, []byte(text)), snap, "reassembled snapshot")
	_ = a.failsWith(rpc.MethodDocumentSnapshot, map[string]any{
		"threadId": threadID, "itemId": itemID, "transaction": itemID + ":0", "index": 1,
	}, rpc.ErrorStaleRevision)
	beyond := a.call(rpc.MethodDocumentSnapshot, map[string]any{
		"threadId": threadID, "itemId": itemID, "transaction": frag0.Transaction, "index": frag0.Count,
	})
	requireInvalidParams(t, beyond, "beyond-range fragment")
}

func TestDocumentLiveOversizedPatchFragments(t *testing.T) {
	parallelRig(t)
	r := newRig(t, config.ApprovalYolo)
	a := r.connectNative(ServeOptions{})
	threadID := a.startThread(r)
	gate := make(chan struct{})
	part1 := "start\n\n"
	var b strings.Builder
	for i := range 1200 {
		fmt.Fprintf(&b, "**alpha%d** `code%d` [link%d](https://example.org/%d) ", i, i, i, i)
	}
	huge := b.String()
	r.llm.push(llmReply{prefix: sseDeltaEvent(part1), gate: gate, body: sseText(huge)})
	a.ok("turn/start", prompt(threadID, "hi"), nil)
	var log []rpc.Event
	takeUntilEvent(t, a, &log, func(event rpc.Event) bool { return event.Method == rpc.MethodDocumentSnapshot })
	close(gate)
	takeThroughCompletion(t, a, &log)
	sawPatchFragment := false
	for _, event := range log {
		if event.Method != rpc.MethodDocumentFragment {
			continue
		}
		frag, err := rpc.DecodeDocumentFragment(event.Params)
		if err != nil {
			t.Fatal(err)
		}
		if frag.Method == rpc.MethodDocumentPatch {
			sawPatchFragment = true
		}
	}
	if !sawPatchFragment {
		t.Fatal("no live patch fragment notifications")
	}
	seq := documentMessages(t, log)
	view := applyDocumentMessages(t, seq)
	if !view.Final {
		t.Fatal("fragmented live view is not final")
	}
	sameDocumentModel(t, expectedFinalDocumentSnapshot(t, threadID, view.ItemID, []byte(part1+huge)), view)
}

func TestDocumentSnapshotAfterCoalescedPreviewSharesPatchRevision(t *testing.T) {
	parallelRig(t)
	r := newRig(t, config.ApprovalYolo)
	a := r.connectNative(ServeOptions{})
	threadID := a.startThread(r)
	gate := make(chan struct{})
	var prefix, prefixText string
	for i := range 300 {
		word := fmt.Sprintf("word%d ", i)
		prefixText += word
		prefix += sseDeltaEvent(word)
	}
	r.llm.push(llmReply{prefix: prefix, gate: gate, body: sseText("final words here.")})
	a.ok("turn/start", prompt(threadID, "hi"), nil)
	var log []rpc.Event
	snapEvent := takeUntilEvent(t, a, &log, func(event rpc.Event) bool { return event.Method == rpc.MethodDocumentSnapshot })
	initial, err := rpc.DecodeDocumentSnapshot(snapEvent.Params)
	if err != nil {
		t.Fatal(err)
	}
	itemID := initial.ItemID
	takeUntilEvent(t, a, &log, func(event rpc.Event) bool { return event.Method == rpc.MethodDocumentPatch })
	before := documentMessages(t, log)
	viewBefore := applyDocumentMessages(t, before)
	if viewBefore.Final {
		t.Fatal("coalesced preview view is final before gate release")
	}
	snap := requestDocumentSnapshot(t, a, threadID, itemID)
	if snap.Revision != viewBefore.Revision {
		t.Fatalf("snapshot revision = %d, want coalesced patch revision %d", snap.Revision, viewBefore.Revision)
	}
	sameDocumentModel(t, viewBefore, snap)
	close(gate)
	takeThroughCompletion(t, a, &log)
	after := documentMessages(t, log)[len(before):]
	view := snap
	for _, msg := range after {
		if msg.patch == nil {
			t.Fatalf("unexpected non-patch document message after snapshot: %+v", msg)
		}
		applyDocumentPatch(t, &view, *msg.patch)
	}
	if !view.Final {
		t.Fatal("applied post-snapshot view is not final")
	}
	sameDocumentModel(t, expectedFinalDocumentSnapshot(t, threadID, itemID, []byte(prefixText+"final words here.")), view)
}

func parserDocumentView(t *testing.T, threadID, itemID string, text []byte) document.Snapshot {
	t.Helper()
	patches, err := document.ReplayFinal(itemID, text, document.ServerOptions)
	if err != nil {
		t.Fatal(err)
	}
	view := document.Snapshot{
		Key:             document.MessageKey{Thread: threadID, Item: itemID},
		Generation:      itemID,
		DialectRevision: marksani.DialectRevision,
	}
	for _, patch := range patches {
		view.Sealed = append(view.Sealed, patch.Sealed...)
		view.Tail = patch.Tail
		view.Revision = patch.Revision
		view.Through = patch.Through
		view.Final = patch.Final
	}
	return view
}

func invokeDocumentSnapshot(t *testing.T, s *server, p rpc.DocumentSnapshotParams) (jsontext.Value, error) {
	t.Helper()
	params, err := rpc.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	return s.documentSnapshot(t.Context(), params)
}

func TestDocumentWireSnapshotPrefersLiveCoalescerAfterJournalCompletion(t *testing.T) {
	parallelRig(t)
	r := newRig(t, config.ApprovalYolo)
	a := r.connectNative(ServeOptions{})
	threadID := a.startThread(r)
	text := []byte(strings.Repeat("word ", 300) + "final words here.")
	log, itemID := runCompletedDocumentTurn(t, a, r, completedDocumentTurn{threadID: threadID, text: string(text)})
	liveView := applyDocumentMessages(t, documentMessages(t, log))
	view := parserDocumentView(t, threadID, itemID, text)
	parserRevision := view.Revision
	liveRevision := liveView.Revision
	if liveRevision == parserRevision {
		liveRevision++
	}
	view.Revision = liveRevision
	s := &server{host: r.host}
	key := document.MessageKey{Thread: threadID, Item: itemID}
	coalescer := &documentPatchCoalescer{s: s, source: func() ([]byte, error) { return text, nil }, threadID: threadID, itemID: itemID, initialSent: true}
	coalescer.syncSnapshot(view)
	registerLiveDocumentCoalescer(s, key, coalescer)
	defer coalescer.close()
	got, err := s.documentWireSnapshot(t.Context(), threadID, itemID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Revision != liveRevision {
		t.Fatalf("snapshot revision after journal completion = %d, want live coalesced revision %d (parser revision %d)", got.Revision, liveRevision, parserRevision)
	}
	sameDocumentModel(t, expectedFinalDocumentSnapshot(t, threadID, itemID, text), got)
}

func fetchDocumentSnapshotFragment(t *testing.T, s *server, p rpc.DocumentSnapshotParams) rpc.DocumentFragment {
	t.Helper()
	raw, err := invokeDocumentSnapshot(t, s, p)
	if err != nil {
		t.Fatalf("fetch fragment %d: %v", p.Index, err)
	}
	frag, err := rpc.DecodeDocumentFragment(raw)
	if err != nil {
		t.Fatal(err)
	}
	return frag
}

func readPinnedDocumentSnapshot(t *testing.T, s *server, p rpc.DocumentSnapshotParams, first rpc.DocumentFragment) rpc.DocumentSnapshot {
	t.Helper()
	fragments := []rpc.DocumentFragment{first}
	for index := 1; index < first.Count; index++ {
		p.Index = index
		frag := fetchDocumentSnapshotFragment(t, s, p)
		if frag.Index != index || frag.Transaction != first.Transaction || frag.Count != first.Count || frag.Total != first.Total {
			t.Fatalf("fragment %d = %+v, want continuation of %+v", index, frag, first)
		}
		fragments = append(fragments, frag)
	}
	snap, err := rpc.DecodeDocumentSnapshot(jsontext.Value(assembleDocumentFragments(t, fragments)))
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

func TestDocumentSnapshotFragmentContinuationBoundToPinnedLiveSnapshot(t *testing.T) {
	parallelRig(t)
	r := newRig(t, config.ApprovalYolo)
	a := r.connectNative(ServeOptions{})
	threadID := a.startThread(r)
	var b strings.Builder
	for i := range 12000 {
		fmt.Fprintf(&b, "fragment **bold** line %d with some varied words alpha%d beta%d gamma%d delta%d epsilon%d zeta%d\n\n", i, i%97, i%89, i%83, i%79, i%73, i%71)
	}
	text := []byte(b.String())
	_, itemID := runCompletedDocumentTurn(t, a, r, completedDocumentTurn{threadID: threadID, text: string(text), wait: 4 * waitLimit})
	view := parserDocumentView(t, threadID, itemID, text)
	view.Revision += 1000
	s := &server{host: r.host}
	key := document.MessageKey{Thread: threadID, Item: itemID}
	coalescer := &documentPatchCoalescer{s: s, source: func() ([]byte, error) { return text, nil }, threadID: threadID, itemID: itemID, initialSent: true}
	coalescer.syncSnapshot(view)
	registerLiveDocumentCoalescer(s, key, coalescer)
	defer coalescer.close()
	params := rpc.DocumentSnapshotParams{ThreadID: threadID, ItemID: itemID}
	frag0 := fetchDocumentSnapshotFragment(t, s, params)
	if frag0.Index != 0 || frag0.Count < 2 {
		t.Fatalf("first fragment = %+v, want oversized fragment 0", frag0)
	}
	advanced := view
	advanced.Revision++
	coalescer.syncSnapshot(advanced)
	params.Transaction = frag0.Transaction
	snap := readPinnedDocumentSnapshot(t, s, params, frag0)
	if snap.Revision != view.Revision {
		t.Fatalf("pinned snapshot revision = %d, want %d", snap.Revision, view.Revision)
	}
	sameDocumentModel(t, expectedFinalDocumentSnapshot(t, threadID, itemID, text), snap)
	params.Index = 1
	_, err := invokeDocumentSnapshot(t, s, params)
	if err == nil {
		t.Fatal("continuation after final fragment succeeded, want stale revision")
	}
	data, ok := rpc.ErrorDataOf(err)
	if !ok || data.Kind != rpc.ErrorStaleRevision {
		t.Fatalf("continuation after final fragment error = %v, want stale_revision", err)
	}
}

func TestDocumentSnapshotPinStoreReplacementIsScopedToThreadAndItem(t *testing.T) {
	now := time.Now()
	var store documentSnapshotPinStore
	first := documentSnapshotPinKey{threadID: "thread-a", itemID: "item", transaction: "thread-a:item:1"}
	other := documentSnapshotPinKey{threadID: "thread-b", itemID: "item", transaction: "thread-b:item:1"}
	second := documentSnapshotPinKey{threadID: "thread-a", itemID: "item", transaction: "thread-a:item:2"}
	store.put(first.threadID, first.itemID, rpc.DocumentFragment{Transaction: first.transaction}, []byte("first"), now)
	store.put(other.threadID, other.itemID, rpc.DocumentFragment{Transaction: other.transaction}, []byte("other-thread"), now)
	if _, ok := store.get(first, now); !ok {
		t.Fatal("thread-a pin missing")
	}
	store.put(second.threadID, second.itemID, rpc.DocumentFragment{Transaction: second.transaction}, []byte("second"), now)
	if _, ok := store.get(first, now); ok {
		t.Fatal("replaced thread-a pin still served")
	}
	pin, ok := store.get(second, now)
	if !ok || string(pin.raw) != "second" {
		t.Fatalf("replacement pin = %q, %v; want second, true", pin.raw, ok)
	}
	if _, found := store.get(other, now); !found {
		t.Fatal("replacement evicted other thread pin")
	}
	store.done(other)
	if _, found := store.get(other, now); found {
		t.Fatal("done pin still served")
	}
}

func TestDocumentSnapshotPinStoreExpiresReplacement(t *testing.T) {
	now := time.Now()
	var store documentSnapshotPinStore
	key := documentSnapshotPinKey{threadID: "thread-a", itemID: "item", transaction: "thread-a:item:2"}
	store.put(key.threadID, key.itemID, rpc.DocumentFragment{Transaction: "thread-a:item:1"}, []byte("first"), now)
	store.put(key.threadID, key.itemID, rpc.DocumentFragment{Transaction: key.transaction}, []byte("second"), now)
	if _, ok := store.get(key, now); !ok {
		t.Fatal("replacement pin missing before expiry")
	}
	if _, ok := store.get(key, now.Add(documentSnapshotPinTTL+time.Second)); ok {
		t.Fatal("expired pin still served")
	}
}

func TestDocumentSnapshotPinStoreRejectsOversizedPin(t *testing.T) {
	now := time.Now()
	var store documentSnapshotPinStore
	key := documentSnapshotPinKey{threadID: "thread-a", itemID: "huge", transaction: "thread-a:huge:1"}
	store.put(key.threadID, key.itemID, rpc.DocumentFragment{Transaction: key.transaction}, make([]byte, documentSnapshotPinMaxBytes+1), now)
	if _, ok := store.get(key, now); ok {
		t.Fatal("oversized pin retained")
	}
}

func TestDocumentSnapshotPinStoreEvictsOldestAtEntryBoundAndClears(t *testing.T) {
	now := time.Now()
	var bounded documentSnapshotPinStore
	for i := range documentSnapshotPinMaxEntries + 1 {
		itemID := "item-" + strconv.Itoa(i)
		bounded.put("thread", itemID, rpc.DocumentFragment{Transaction: "thread:" + itemID + ":1"}, []byte{byte(i)}, now)
	}
	if _, ok := bounded.get(documentSnapshotPinKey{threadID: "thread", itemID: "item-0", transaction: "thread:item-0:1"}, now); ok {
		t.Fatal("oldest pin not evicted at entry bound")
	}
	lastItem := "item-" + strconv.Itoa(documentSnapshotPinMaxEntries)
	lastKey := documentSnapshotPinKey{threadID: "thread", itemID: lastItem, transaction: "thread:" + lastItem + ":1"}
	if _, ok := bounded.get(lastKey, now); !ok {
		t.Fatal("newest pin missing at entry bound")
	}
	bounded.clear()
	if _, ok := bounded.get(lastKey, now); ok {
		t.Fatal("pin retained after clear")
	}
}

func isClosedConnError(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) || errors.Is(err, io.ErrClosedPipe)
}

func awaitResumeResponse(t *testing.T, reader *bufio.Reader) {
	t.Helper()
	for {
		resp, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read resume response: %v", err)
		}
		if strings.Contains(resp, `"id":"1"`) {
			break
		}
	}
}

func writeSlowResume(t *testing.T, conn net.Conn, threadID string) *bufio.Reader {
	t.Helper()
	line, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": "1", "method": "thread/resume",
		"params": map[string]any{"threadId": threadID},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.SetWriteDeadline(time.Now().Add(waitLimit)); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write(append(line, '\n')); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetWriteDeadline(time.Time{})
	reader := bufio.NewReader(conn)
	if err := conn.SetReadDeadline(time.Now().Add(waitLimit)); err != nil {
		t.Fatal(err)
	}
	awaitResumeResponse(t, reader)
	_ = conn.SetReadDeadline(time.Time{})
	return reader
}

func drainUntilClosed(t *testing.T, reader *bufio.Reader, conn net.Conn) {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(waitLimit)); err != nil && !errors.Is(err, io.ErrClosedPipe) && !errors.Is(err, net.ErrClosed) {
		t.Fatal(err)
	}
	for {
		if _, err := reader.ReadString('\n'); err != nil {
			if !isClosedConnError(err) {
				t.Fatalf("slow connection read error = %v, want closed pipe", err)
			}
			break
		}
	}
}

func requireServeReturned(t *testing.T, served chan error) {
	t.Helper()
	select {
	case err := <-served:
		if err != nil {
			t.Fatalf("slow Serve returned %v", err)
		}
	case <-time.After(waitLimit):
		t.Fatal("slow Serve did not return after overflow close")
	}
}

func TestDocumentQueueOverflowClosesSlowConnection(t *testing.T) {
	parallelRig(t)
	r := newRig(t, config.ApprovalYolo)
	a := r.connectNative(ServeOptions{})
	threadID := a.startThread(r)
	slowLeft, slowRight := net.Pipe()
	served := make(chan error, 1)
	go func() { served <- ServeWith(t.Context(), slowLeft, r.host, ServeOptions{}) }()
	t.Cleanup(func() { _ = slowRight.Close() })
	reader := writeSlowResume(t, slowRight, threadID)
	parts := make([]string, 0, 5000)
	for i := range 5000 {
		parts = append(parts, fmt.Sprintf("chunk%d\n\n", i))
	}
	r.llm.push(llmReply{body: sseText(parts...)})
	a.ok("turn/start", prompt(threadID, "hi"), nil)
	var log []rpc.Event
	takeThroughCompletionWithin(t, a, &log, 90*time.Second)
	seq := documentMessages(t, log)
	view := applyDocumentMessages(t, seq)
	if !view.Final {
		t.Fatal("fast connection view is not final after slow connection overflow")
	}
	drainUntilClosed(t, reader, slowRight)
	requireServeReturned(t, served)
}
