package rpcserver

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/gosuda/marksani"

	"github.com/gosuda/dalgona/internal/dal/rpc"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/document"
)

func documentMethods() map[string]method {
	return map[string]method{
		rpc.MethodDocumentSnapshot: (*server).documentSnapshot,
		rpc.MethodDocumentSource:   (*server).documentSource,
	}
}

type snapshotParamsSeen struct{ threadID, itemID, transaction, index bool }

func decodeSnapshotStringField(name string, d *jsontext.Decoder, seen *bool, dst *string) error {
	if *seen {
		return fmt.Errorf("document: duplicate snapshot params field %q", name)
	}
	*seen = true
	value, err := rpc.ReadString(d)
	if err != nil {
		return err
	}
	*dst = value
	return nil
}

func decodeSnapshotIntField(name string, d *jsontext.Decoder, seen *bool, dst *int) error {
	if *seen {
		return fmt.Errorf("document: duplicate snapshot params field %q", name)
	}
	*seen = true
	value, err := rpc.ReadInt(d)
	if err != nil {
		return err
	}
	*dst = value
	return nil
}

func validateSnapshotIndex(p rpc.DocumentSnapshotParams) error {
	if p.Transaction != "" {
		if p.Index < 1 {
			return fmt.Errorf("document: snapshot params index must be at least 1 when transaction is nonempty")
		}
	} else if p.Index != 0 {
		return fmt.Errorf("document: snapshot params index must be 0 when transaction is empty")
	}
	return nil
}

func validateDocumentSnapshotParams(p rpc.DocumentSnapshotParams, seen snapshotParamsSeen) (rpc.DocumentSnapshotParams, error) {
	if !seen.threadID {
		return rpc.DocumentSnapshotParams{}, fmt.Errorf("document: snapshot params missing threadId")
	}
	if !seen.itemID {
		return rpc.DocumentSnapshotParams{}, fmt.Errorf("document: snapshot params missing itemId")
	}
	if seen.transaction != seen.index {
		return rpc.DocumentSnapshotParams{}, fmt.Errorf("document: snapshot params transaction and index must appear together")
	}
	if p.ThreadID == "" {
		return rpc.DocumentSnapshotParams{}, fmt.Errorf("document: snapshot params threadId must be nonempty")
	}
	if p.ItemID == "" {
		return rpc.DocumentSnapshotParams{}, fmt.Errorf("document: snapshot params itemId must be nonempty")
	}
	if err := validateSnapshotIndex(p); err != nil {
		return rpc.DocumentSnapshotParams{}, err
	}
	return p, nil
}

func decodeDocumentSnapshotParams(params jsontext.Value) (rpc.DocumentSnapshotParams, error) {
	var p rpc.DocumentSnapshotParams
	var seen snapshotParamsSeen
	err := decodeParams(params, func(name string, d *jsontext.Decoder) error {
		switch name {
		case "threadId":
			return decodeSnapshotStringField(name, d, &seen.threadID, &p.ThreadID)
		case "itemId":
			return decodeSnapshotStringField(name, d, &seen.itemID, &p.ItemID)
		case "transaction":
			return decodeSnapshotStringField(name, d, &seen.transaction, &p.Transaction)
		case "index":
			return decodeSnapshotIntField(name, d, &seen.index, &p.Index)
		default:
			return fmt.Errorf("document: unknown snapshot params field %q", name)
		}
	})
	if err != nil {
		return rpc.DocumentSnapshotParams{}, err
	}
	return validateDocumentSnapshotParams(p, seen)
}

func (s *server) documentSnapshot(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	p, err := decodeDocumentSnapshotParams(params)
	if err != nil {
		return nil, invalidParams(err.Error())
	}
	wire, err := s.documentWireSnapshot(ctx, p.ThreadID, p.ItemID)
	if err != nil {
		return nil, err
	}
	raw, err := rpc.Marshal(wire)
	if err != nil {
		return nil, internalError(err)
	}
	if len(raw) > rpc.DocumentTransactionLimit {
		return nil, rpc.NativeKind(rpc.ErrorLimitExceeded)
	}
	template := documentFragmentTemplate(documentFragmentTemplateParams{threadID: wire.ThreadID, itemID: wire.ItemID, generation: wire.Generation, dialectRevision: wire.DialectRevision, method: rpc.MethodDocumentSnapshot, revision: wire.Revision})
	return documentSnapshotResponse(p, template, raw)
}

func documentSnapshotResponse(p rpc.DocumentSnapshotParams, template rpc.DocumentFragment, raw []byte) (jsontext.Value, error) {
	if p.Transaction == "" {
		if len(raw) <= rpc.DocumentFrameLimit {
			return raw, nil
		}
		return rpc.Marshal(documentFragmentAt(template, raw, 0, rpc.DocumentFragmentBytes))
	}
	if p.Transaction != template.Transaction {
		return nil, rpc.NativeKind(rpc.ErrorStaleRevision)
	}
	count := documentFragmentCount(len(raw), rpc.DocumentFragmentBytes)
	if p.Index < 1 || p.Index >= count {
		return nil, invalidParams("document: fragment index out of range")
	}
	return rpc.Marshal(documentFragmentAt(template, raw, p.Index, rpc.DocumentFragmentBytes))
}

func (s *server) documentSource(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	if documentSourceStale(params) {
		return nil, rpc.NativeKind(rpc.ErrorStaleRevision)
	}
	p, err := rpc.DecodeDocumentSourceParams(params)
	if err != nil {
		return nil, invalidParams(err.Error())
	}
	if p.DialectRevision != marksani.DialectRevision || p.Generation != p.ItemID {
		return nil, rpc.NativeKind(rpc.ErrorStaleRevision)
	}
	data, err := s.documentSourceBytes(ctx, p)
	if err != nil {
		return nil, err
	}
	return rpc.Marshal(rpc.DocumentSourceResult{
		ThreadID:        p.ThreadID,
		ItemID:          p.ItemID,
		Generation:      p.Generation,
		DialectRevision: p.DialectRevision,
		Span:            p.Span,
		Source:          data,
	})
}

type staleSourceScan struct {
	generation  string
	itemID      string
	dialect     int
	seenDialect bool
}

func (scan *staleSourceScan) apply(name string, d *jsontext.Decoder) error {
	var err error
	switch name {
	case "generation":
		scan.generation, err = rpc.ReadString(d)
	case "itemId":
		scan.itemID, err = rpc.ReadString(d)
	case "dialectRevision":
		scan.dialect, err = rpc.ReadInt(d)
		scan.seenDialect = true
	default:
		err = d.SkipValue()
	}
	return err
}

func documentSourceStale(params jsontext.Value) bool {
	var scan staleSourceScan
	err := decodeParams(params, scan.apply)
	if err != nil {
		return false
	}
	if scan.generation != "" && scan.itemID != "" && scan.generation != scan.itemID {
		return true
	}
	return scan.seenDialect && scan.dialect != marksani.DialectRevision
}

func (s *server) documentSourceBytes(ctx context.Context, p rpc.DocumentSourceParams) ([]byte, error) {
	key := document.MessageKey{Thread: p.ThreadID, Item: p.ItemID}
	live := s.liveSourceBytes(key, marksani.Span{Start: p.Span.Start, End: p.Span.End})
	if live.err != nil {
		return nil, live.err
	}
	if live.found {
		return live.data, nil
	}
	return s.completedSourceBytes(ctx, p, live.rangeErr)
}

type liveSourceResult struct {
	data     []byte
	found    bool
	rangeErr error
	err      error
}

func (s *server) liveSourceBytes(key document.MessageKey, span marksani.Span) liveSourceResult {
	if docs := s.host.Documents(); docs != nil {
		data, err := docs.CopySource(key, span)
		switch {
		case err == nil:
			return liveSourceResult{data: data, found: true}
		case errors.Is(err, document.ErrSourceRange):
			return liveSourceResult{rangeErr: err}
		case errors.Is(err, document.ErrNoSession), errors.Is(err, document.ErrClosed):
			return liveSourceResult{}
		default:
			return liveSourceResult{err: internalError(err)}
		}
	}
	return liveSourceResult{}
}

func (s *server) completedSourceBytes(ctx context.Context, p rpc.DocumentSourceParams, rangeErr error) ([]byte, error) {
	text, found, err := s.completedMessageTextIfPresent(ctx, p.ThreadID, p.ItemID)
	if err != nil {
		return nil, err
	}
	if !found {
		if rangeErr != nil {
			return nil, invalidParams(rangeErr.Error())
		}
		return nil, invalidParams("document: unknown item " + p.ItemID)
	}
	if p.Span.Start < 0 || p.Span.End < p.Span.Start || p.Span.End > len(text) {
		return nil, invalidParams("document: source span outside retained bytes")
	}
	return text[p.Span.Start:p.Span.End], nil
}

func documentSnapshotFromDocument(snap document.Snapshot, source []byte) (rpc.DocumentSnapshot, error) {
	return rpc.DocumentSnapshotFromMarksani(rpc.DocumentSnapshotSource{ThreadID: snap.Key.Thread, ItemID: snap.Key.Item, Revision: snap.Revision, Through: snap.Through, Final: snap.Final, Sealed: document.ProjectBlocks(snap.Sealed, source), Tail: document.ProjectBlocks(snap.Tail, source)})
}

func (s *server) documentWireSnapshot(ctx context.Context, threadID, itemID string) (rpc.DocumentSnapshot, error) {
	key := document.MessageKey{Thread: threadID, Item: itemID}
	live, hasLive, liveErr := s.liveWireSnapshot(key)
	if liveErr != nil {
		return rpc.DocumentSnapshot{}, liveErr
	}
	text, found, err := s.completedMessageTextIfPresent(ctx, threadID, itemID)
	if err != nil {
		return rpc.DocumentSnapshot{}, err
	}
	if !found {
		if hasLive {
			return live, nil
		}
		return rpc.DocumentSnapshot{}, invalidParams("document: unknown item " + itemID)
	}
	return replayedWireSnapshot(key, itemID, text)
}

func (s *server) liveWireSnapshot(key document.MessageKey) (rpc.DocumentSnapshot, bool, error) {
	docs := s.host.Documents()
	if docs == nil {
		return rpc.DocumentSnapshot{}, false, nil
	}
	snap, err := docs.Snapshot(key)
	switch {
	case err == nil:
		view, viewErr := docs.SourceView(key)
		if viewErr != nil {
			return rpc.DocumentSnapshot{}, false, internalError(viewErr)
		}
		wire, convErr := documentSnapshotFromDocument(snap, view.Bytes())
		if convErr != nil {
			return rpc.DocumentSnapshot{}, false, internalError(convErr)
		}
		return wire, true, nil
	case errors.Is(err, document.ErrNoSession), errors.Is(err, document.ErrClosed):
		return rpc.DocumentSnapshot{}, false, nil
	default:
		return rpc.DocumentSnapshot{}, false, internalError(err)
	}
}

func replayedWireSnapshot(key document.MessageKey, itemID string, text []byte) (rpc.DocumentSnapshot, error) {
	patches, err := document.ReplayFinal(itemID, text, document.ServerOptions)
	if err != nil {
		return rpc.DocumentSnapshot{}, internalError(err)
	}
	view := document.Snapshot{Key: key, Generation: itemID, DialectRevision: marksani.DialectRevision}
	for _, patch := range patches {
		view.Sealed = append(view.Sealed, patch.Sealed...)
		view.Tail = patch.Tail
		view.Revision = patch.Revision
		view.Through = patch.Through
		view.Final = patch.Final
	}
	wire, err := documentSnapshotFromDocument(view, text)
	if err != nil {
		return rpc.DocumentSnapshot{}, internalError(err)
	}
	return wire, nil
}

func (s *server) completedMessageText(ctx context.Context, threadID, itemID string) ([]byte, error) {
	text, found, err := s.completedMessageTextIfPresent(ctx, threadID, itemID)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, invalidParams("document: unknown item " + itemID)
	}
	return text, nil
}

func (s *server) completedMessageTextIfPresent(ctx context.Context, threadID, itemID string) ([]byte, bool, error) {
	thread, err := s.open(ctx, threadID)
	if err != nil {
		return nil, false, err
	}
	records, _, err := thread.Records()
	if err != nil {
		return nil, false, hostError(err, threadID, "")
	}
	var found *event.AssistantMessage
	for _, rec := range event.ActivePath(records) {
		if msg, ok := rec.Event.(event.AssistantMessage); ok && msg.ItemID == itemID {
			found = &msg
		}
	}
	if found == nil {
		return nil, false, nil
	}
	if found.TextBlob != nil {
		data, err := s.host.Blob(found.TextBlob)
		if err != nil {
			return nil, false, internalError(err)
		}
		return data, true, nil
	}
	return []byte(found.Text), true, nil
}

func documentTransaction(generation string, revision uint64) string {
	return generation + ":" + strconv.FormatUint(revision, 10)
}

type documentFragmentTemplateParams struct {
	threadID        string
	itemID          string
	generation      string
	dialectRevision int
	method          string
	revision        uint64
}

func documentFragmentTemplate(params documentFragmentTemplateParams) rpc.DocumentFragment {
	return rpc.DocumentFragment{
		SchemaVersion:   rpc.DocumentSchemaVersion,
		ThreadID:        params.threadID,
		ItemID:          params.itemID,
		Generation:      params.generation,
		DialectRevision: params.dialectRevision,
		Transaction:     documentTransaction(params.generation, params.revision),
		Method:          params.method,
	}
}

const nativeDocumentFragmentRaw = 128 << 10

func documentFragmentCount(total, chunk int) int {
	if chunk <= 0 {
		chunk = rpc.DocumentFragmentBytes
	}
	return (total + chunk - 1) / chunk
}

func documentFragmentAt(template rpc.DocumentFragment, raw []byte, index, chunk int) rpc.DocumentFragment {
	if chunk <= 0 {
		chunk = rpc.DocumentFragmentBytes
	}
	frag := template
	frag.Index = index
	frag.Count = documentFragmentCount(len(raw), chunk)
	frag.Total = len(raw)
	start := index * chunk
	if start < len(raw) {
		frag.Payload = raw[start:min(start+chunk, len(raw))]
	} else {
		frag.Payload = nil
	}
	return frag
}

func (s *server) documentFrameLimit() int {
	if s.native.Load() != nil {
		return rpc.EventEnvelopeLimit - (16 << 10)
	}
	return rpc.DocumentFrameLimit
}

func (s *server) documentChunkBytes() int {
	if s.native.Load() != nil {
		return nativeDocumentFragmentRaw
	}
	return rpc.DocumentFragmentBytes
}

func (s *server) sendDocumentWire(method string, wire rpc.Encoder, template rpc.DocumentFragment) error {
	raw, err := rpc.Marshal(wire)
	if err != nil {
		return err
	}
	if len(raw) > rpc.DocumentTransactionLimit {
		return rpc.NativeKind(rpc.ErrorLimitExceeded)
	}
	if len(raw) <= s.documentFrameLimit() {
		return s.conn.Notify(method, raw)
	}
	for index := range documentFragmentCount(len(raw), s.documentChunkBytes()) {
		fragRaw, err := rpc.Marshal(documentFragmentAt(template, raw, index, s.documentChunkBytes()))
		if err != nil {
			return err
		}
		if err := s.conn.Notify(rpc.MethodDocumentFragment, fragRaw); err != nil {
			return err
		}
	}
	return nil
}

func (s *server) attachLiveDocuments(w *watch) {
	sink := liveSink{s: s, thread: w.thread.ID(), w: w}
	for id, it := range w.tracker.items {
		if it.Type == rpc.KindAgent {
			sink.seedDocument(id)
		}
	}
}

func (w *watch) ensureDocumentMaps() {
	if w.docs == nil {
		w.docs = map[string]func(){}
	}
	if w.docSeen == nil {
		w.docSeen = map[string]bool{}
	}
	if w.docInitial == nil {
		w.docInitial = map[string]*documentPatchCoalescer{}
	}
}

func (l liveSink) handleDocumentError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, document.ErrNoSession) {
		return true
	}
	l.s.closeStream(err)
	return true
}

func (l liveSink) seedDocument(itemID string) {
	l.w.ensureDocumentMaps()
	if _, ok := l.w.docs[itemID]; ok {
		return
	}
	if l.w.docSeen[itemID] {
		return
	}
	docs := l.s.host.Documents()
	if docs == nil {
		return
	}
	key := document.MessageKey{Thread: l.thread, Item: itemID}
	view, err := docs.SourceView(key)
	if l.handleDocumentError(err) {
		return
	}
	coalescer := &documentPatchCoalescer{s: l.s, source: func() ([]byte, error) { return view.Bytes(), nil }, threadID: l.thread, itemID: itemID}
	snap, stopWatch, err := docs.Attach(key, coalescer.accept)
	if l.handleDocumentError(err) {
		return
	}
	coalescer.mu.Lock()
	coalescer.initial = snap
	coalescer.mu.Unlock()
	stop := func() {
		stopWatch()
		coalescer.close()
	}
	l.w.docs[itemID] = stop
	if snap.Final {
		if err := coalescer.sendInitial(); err != nil {
			l.s.closeStream(err)
		}
		l.w.docSeen[itemID] = true
		return
	}
	l.w.docInitial[itemID] = coalescer
}

func (l liveSink) attachDocument(itemID string) {
	l.w.ensureDocumentMaps()
	if pending, ok := l.w.docInitial[itemID]; ok {
		delete(l.w.docInitial, itemID)
		if err := pending.sendInitial(); err != nil {
			l.s.closeStream(err)
		}
		l.w.docSeen[itemID] = true
		return
	}
	if _, ok := l.w.docs[itemID]; ok {
		return
	}
	if l.w.docSeen[itemID] {
		return
	}
	docs := l.s.host.Documents()
	if docs == nil {
		return
	}
	stop, err := l.watchDocument(docs, itemID)
	if l.handleDocumentError(err) {
		return
	}
	l.w.docs[itemID] = stop
	l.w.docSeen[itemID] = true
}

func (l liveSink) watchDocument(docs *document.Service, itemID string) (func(), error) {
	key := document.MessageKey{Thread: l.thread, Item: itemID}
	view, err := docs.SourceView(key)
	if err != nil {
		return nil, err
	}
	coalescer := &documentPatchCoalescer{s: l.s, source: func() ([]byte, error) { return view.Bytes(), nil }, threadID: l.thread, itemID: itemID, initialSent: true}
	stopWatch, err := docs.Watch(key, func(snap document.Snapshot) error {
		wire, convErr := documentSnapshotFromDocument(snap, view.Bytes())
		if convErr != nil {
			return convErr
		}
		coalescer.setRevision(wire.Revision)
		template := documentFragmentTemplate(documentFragmentTemplateParams{threadID: wire.ThreadID, itemID: wire.ItemID, generation: wire.Generation, dialectRevision: wire.DialectRevision, method: rpc.MethodDocumentSnapshot, revision: wire.Revision})
		return l.s.sendDocumentWire(rpc.MethodDocumentSnapshot, wire, template)
	}, coalescer.accept)
	if err != nil {
		return nil, err
	}
	return func() {
		stopWatch()
		coalescer.close()
	}, nil
}

const documentPreviewInterval = 100 * time.Millisecond

type documentPatchCoalescer struct {
	s            *server
	source       func() ([]byte, error)
	threadID     string
	itemID       string
	mu           sync.Mutex
	lastRevision uint64
	lastSent     time.Time
	pending      *marksani.Patch
	timer        *time.Timer
	stopped      bool
	initial      document.Snapshot
	buffered     []marksani.Patch
	initialSent  bool
}

func (c *documentPatchCoalescer) setRevision(revision uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped {
		return
	}
	c.lastRevision = revision
	c.stopPendingLocked()
}

func (c *documentPatchCoalescer) sendInitial() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped || c.initialSent {
		return nil
	}
	snap := c.initial
	var heldFinal *marksani.Patch
	for _, patch := range c.buffered {
		if patch.Final {
			finalPatch := patch
			heldFinal = &finalPatch
			break
		}
		snap.Sealed = append(snap.Sealed, patch.Sealed...)
		snap.Tail = patch.Tail
		snap.Revision = patch.Revision
		snap.Through = patch.Through
	}
	c.buffered = nil
	c.initialSent = true
	c.lastRevision = snap.Revision
	c.stopPendingLocked()
	source, err := c.source()
	if err != nil {
		return err
	}
	wire, err := documentSnapshotFromDocument(snap, source)
	if err != nil {
		return err
	}
	template := documentFragmentTemplate(documentFragmentTemplateParams{threadID: wire.ThreadID, itemID: wire.ItemID, generation: wire.Generation, dialectRevision: wire.DialectRevision, method: rpc.MethodDocumentSnapshot, revision: wire.Revision})
	if err := c.s.sendDocumentWire(rpc.MethodDocumentSnapshot, wire, template); err != nil {
		return err
	}
	c.lastSent = time.Now()
	if heldFinal != nil {
		return c.emitLocked(*heldFinal)
	}
	return nil
}

func (c *documentPatchCoalescer) accept(patch marksani.Patch) error {
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return nil
	}
	if !c.initialSent {
		c.buffered = append(c.buffered, patch)
		c.mu.Unlock()
		return nil
	}
	if c.shouldEmitLocked(patch) {
		return c.emitAndUnlockLocked(patch)
	}
	c.storePendingLocked(patch)
	c.ensureTimerLocked()
	c.mu.Unlock()
	return nil
}

func (c *documentPatchCoalescer) shouldEmitLocked(patch marksani.Patch) bool {
	return len(patch.Sealed) > 0 || patch.Final || c.lastSent.IsZero() || time.Since(c.lastSent) >= documentPreviewInterval
}

func (c *documentPatchCoalescer) emitAndUnlockLocked(patch marksani.Patch) error {
	c.stopPendingLocked()
	err := c.emitLocked(patch)
	c.mu.Unlock()
	if err != nil {
		c.s.closeStream(err)
	}
	return err
}

func (c *documentPatchCoalescer) storePendingLocked(patch marksani.Patch) {
	if c.pending == nil {
		pending := patch
		c.pending = &pending
	} else {
		*c.pending = patch
	}
}

func (c *documentPatchCoalescer) ensureTimerLocked() {
	if c.timer != nil {
		return
	}
	remaining := documentPreviewInterval - time.Since(c.lastSent)
	if remaining < 0 {
		remaining = 0
	}
	c.timer = time.AfterFunc(remaining, c.flush)
}

func (c *documentPatchCoalescer) emitLocked(patch marksani.Patch) error {
	patch.Base = c.lastRevision
	patch.Revision = c.lastRevision + 1
	if source, err := c.source(); err == nil {
		patch = document.ProjectPatch(patch, source)
	}
	wire, err := rpc.DocumentPatchFromMarksani(c.threadID, c.itemID, patch)
	if err != nil {
		return err
	}
	template := documentFragmentTemplate(documentFragmentTemplateParams{threadID: wire.ThreadID, itemID: wire.ItemID, generation: wire.Generation, dialectRevision: wire.DialectRevision, method: rpc.MethodDocumentPatch, revision: wire.Revision})
	if err := c.s.sendDocumentWire(rpc.MethodDocumentPatch, wire, template); err != nil {
		return err
	}
	c.lastRevision = patch.Revision
	c.lastSent = time.Now()
	return nil
}

func (c *documentPatchCoalescer) flush() {
	c.mu.Lock()
	if c.stopped || c.pending == nil {
		c.mu.Unlock()
		return
	}
	patch := *c.pending
	c.stopPendingLocked()
	err := c.emitLocked(patch)
	c.mu.Unlock()
	if err != nil {
		c.s.closeStream(err)
	}
}

func (c *documentPatchCoalescer) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped {
		return
	}
	c.stopped = true
	c.stopPendingLocked()
}

func (c *documentPatchCoalescer) stopPendingLocked() {
	c.pending = nil
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
}

func (w *watch) releaseDocuments() {
	if w == nil {
		return
	}
	stops := make([]func(), 0, len(w.docs))
	for _, stop := range w.docs {
		stops = append(stops, stop)
	}
	clear(w.docs)
	clear(w.docInitial)
	for _, stop := range stops {
		stop()
	}
}
