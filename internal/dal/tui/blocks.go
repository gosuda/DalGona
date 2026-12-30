package tui

import (
	"bytes"
	"cmp"
	"encoding/json/jsontext"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/gosuda/marksani"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const streamTailBytes = 64 << 10

const maxStreamPending = 4 << 10

const (
	controlNone   = 0
	controlCSI    = 1
	controlString = 2
	controlShort  = 3
)

type docState struct {
	threadID      string
	itemID        string
	dialect       int
	revision      uint64
	through       int
	final         bool
	finalHandled  bool
	started       bool
	fetching      bool
	fetchCopyOnly bool
	fetchFailed   bool
	retryReset    bool
	printed       map[string]struct{}
	blocks        []marksani.Block
	tail          []marksani.Block
	snapshotFrag  *fragState
	fetchAttempts int
	turnID        string
	fallback      string
	source        string
}

type docJob struct {
	threadID string
	itemID   string
}

type fragState struct {
	threadID    string
	itemID      string
	generation  string
	transaction string
	method      string
	dialect     int
	count       int
	total       int
	next        int
	payload     []byte
	viaRequest  bool
}

type fragOutcome struct {
	done        bool
	discard     bool
	viaRequest  bool
	method      string
	payload     []byte
	threadID    string
	itemID      string
	next        int
	transaction string
}

func docKey(threadID, itemID string) string {
	return threadID + "\x00" + itemID
}

func (m *model) appendDocumentSource(threadID, itemID, text string) {
	if text == "" {
		return
	}
	doc := m.docFor(threadID, itemID)
	doc.source += text
}

func (m *model) docFor(threadID, itemID string) *docState {
	if m.live.docs == nil {
		m.live.docs = make(map[string]*docState)
	}
	key := docKey(threadID, itemID)
	if doc, ok := m.live.docs[key]; ok {
		return doc
	}
	doc := &docState{threadID: threadID, itemID: itemID, printed: make(map[string]struct{})}
	m.live.docs[key] = doc
	return doc
}

func (m *model) docByItem(itemID string) *docState {
	if doc := m.live.docs[docKey(m.thread.id, itemID)]; doc != nil {
		return doc
	}
	for _, doc := range m.live.docs {
		if doc.itemID == itemID {
			return doc
		}
	}
	return nil
}

func convertDocumentBlocks(blocks []rpc.DocumentBlock) []marksani.Block {
	out := make([]marksani.Block, 0, len(blocks))
	for _, block := range blocks {
		out = append(out, block.Marksani())
	}
	return out
}

func (m *model) applyDocumentPatchNotification(params jsontext.Value) (tea.Cmd, error) {
	patch, err := rpc.DecodeDocumentPatch(params)
	if err != nil {
		return nil, err
	}
	return m.applyDocumentPatch(patch), nil
}

func (m *model) applyDocumentSnapshotNotification(params jsontext.Value) (tea.Cmd, error) {
	snapshot, err := rpc.DecodeDocumentSnapshot(params)
	if err != nil {
		return nil, err
	}
	return m.applyDocumentSnapshot(snapshot), nil
}

func (m *model) applyDocumentFragmentNotification(params jsontext.Value) (tea.Cmd, error) {
	fragment, err := rpc.DecodeDocumentFragment(params)
	if err != nil {
		return nil, err
	}
	if m.thread.id != "" && fragment.ThreadID != m.thread.id {
		return nil, nil
	}
	outcome := m.receiveFragmentNotification(fragment)
	return m.applyFragmentOutcome(outcome), nil
}

func (m *model) applyFragmentOutcome(outcome fragOutcome) tea.Cmd {
	if outcome.discard {
		doc := m.docFor(outcome.threadID, outcome.itemID)
		return m.reserveAndFetch(doc)
	}
	if !outcome.done {
		return nil
	}
	payload := jsontext.Value(outcome.payload)
	switch outcome.method {
	case rpc.MethodDocumentPatch:
		patch, err := rpc.DecodeDocumentPatch(payload)
		if err != nil {
			return nil
		}
		return m.applyDocumentPatch(patch)
	case rpc.MethodDocumentSnapshot:
		snapshot, err := rpc.DecodeDocumentSnapshot(payload)
		if err != nil {
			if outcome.viaRequest {
				return m.docFetchFailed(m.docFor(outcome.threadID, outcome.itemID))
			}
			return nil
		}
		if outcome.viaRequest {
			return m.applyFetchedSnapshot(snapshot)
		}
		return m.applyDocumentSnapshot(snapshot)
	}
	return nil
}

func (d *docState) appendSealed(blocks []marksani.Block) {
	seen := make(map[string]struct{}, len(d.blocks))
	for _, block := range d.blocks {
		seen[block.ID] = struct{}{}
	}
	for _, block := range blocks {
		if block.ID != "" {
			if _, dup := seen[block.ID]; dup {
				continue
			}
			seen[block.ID] = struct{}{}
		}
		d.blocks = append(d.blocks, block)
	}
}

func (m *model) applyDocumentPatch(patch rpc.DocumentPatch) tea.Cmd {
	if patch.Generation != patch.ItemID || patch.DialectRevision != marksani.DialectRevision {
		return nil
	}
	if !m.acceptThread(patch.ThreadID) {
		return nil
	}
	doc := m.docFor(patch.ThreadID, patch.ItemID)
	if doc.retryReset {
		return m.reserveAndFetch(doc)
	}
	if !m.patchInSequence(doc, patch) {
		return m.reserveAndFetch(doc)
	}
	sealed := convertDocumentBlocks(patch.Sealed)
	m.printSealed(doc, sealed)
	doc.appendSealed(sealed)
	doc.tail = convertDocumentBlocks(patch.Tail)
	doc.dialect = patch.DialectRevision
	doc.revision = patch.Revision
	doc.through = patch.Through
	doc.final = patch.Final
	doc.started = true
	doc.fetchFailed = false
	if patch.Final {
		doc.finalHandled = true
	}
	m.syncDocTail(doc)
	return nil
}

func (m *model) patchInSequence(doc *docState, patch rpc.DocumentPatch) bool {
	if !doc.started {
		return patch.Base == 0 && patch.Revision == 1
	}
	return patch.Base == doc.revision && patch.Revision == patch.Base+1
}

func (m *model) applyDocumentSnapshot(snapshot rpc.DocumentSnapshot) tea.Cmd {
	return m.applyDocumentSnapshotMode(snapshot, false)
}

func (m *model) applyFetchedSnapshot(snapshot rpc.DocumentSnapshot) tea.Cmd {
	return m.applyDocumentSnapshotMode(snapshot, true)
}

func (m *model) applyDocumentSnapshotMode(snapshot rpc.DocumentSnapshot, fromFetch bool) tea.Cmd {
	if !m.acceptThread(snapshot.ThreadID) {
		if fromFetch {
			m.clearStaleDocFetch(snapshot.ThreadID, snapshot.ItemID)
		}
		return nil
	}
	doc := m.docFor(snapshot.ThreadID, snapshot.ItemID)
	if cmd, rejected := m.rejectedSnapshot(doc, snapshot, fromFetch); rejected {
		return cmd
	}
	sealed := m.replaceSnapshotBlocks(doc, snapshot)
	visible := !fromFetch || !doc.fetchCopyOnly
	if visible {
		m.printSealed(doc, sealed)
	}
	doc.tail = convertDocumentBlocks(snapshot.Tail)
	doc.dialect = snapshot.DialectRevision
	doc.revision = snapshot.Revision
	doc.through = snapshot.Through
	doc.final = snapshot.Final
	doc.started = true
	doc.fetchFailed = false
	if visible {
		if snapshot.Final {
			doc.finalHandled = true
		}
		m.syncDocTail(doc)
	}
	if fromFetch {
		return m.docFetchSucceeded(doc)
	}
	return m.advanceCopyWait(doc)
}

func (m *model) replaceSnapshotBlocks(doc *docState, snapshot rpc.DocumentSnapshot) []marksani.Block {
	if doc.retryReset {
		doc.retryReset = false
		m.consumeRetryForItem(snapshot.ItemID)
	}
	if len(doc.source) < snapshot.Through && len(doc.fallback) >= snapshot.Through {
		doc.source = doc.fallback
	}
	sealed := convertDocumentBlocks(snapshot.Sealed)
	doc.blocks = nil
	doc.appendSealed(sealed)
	return sealed
}

func (m *model) rejectedSnapshot(doc *docState, snapshot rpc.DocumentSnapshot, fromFetch bool) (tea.Cmd, bool) {
	if snapshot.Generation != snapshot.ItemID || snapshot.DialectRevision != marksani.DialectRevision {
		if fromFetch {
			return m.docFetchFailed(doc), true
		}
		return nil, true
	}
	if doc.started && snapshot.Revision < doc.revision && !doc.retryReset {
		if fromFetch {
			return m.docFetchSucceeded(doc), true
		}
		return nil, true
	}
	return nil, false
}

func (m *model) syncDocTail(doc *docState) {
	if m.live.byID == nil {
		return
	}
	index, ok := m.live.byID[doc.itemID]
	if !ok {
		return
	}
	m.live.items[index].streamTail = lastPlainLine(doc.tail)
}

func lastPlainLine(blocks []marksani.Block) string {
	text := strings.TrimSpace(blocksPlainText(blocks))
	if text == "" {
		return ""
	}
	_, line, _ := strings.CutLast(text, "\n")
	return strings.TrimSpace(line)
}

func blocksPlainText(blocks []marksani.Block) string {
	parts := make([]string, 0, len(blocks))
	for _, block := range blocks {
		if text := blockPlainText(block); strings.TrimSpace(text) != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n")
}

func blockPlainText(block marksani.Block) string {
	var out strings.Builder
	for _, run := range block.Runs {
		switch run.Kind {
		case marksani.SoftBreak:
			out.WriteString(" ")
		case marksani.HardBreak:
			out.WriteString("\n")
		case marksani.InlineFormula:
			out.WriteString(runFormulaText(run))
		case marksani.Text, marksani.InlineCode, marksani.Image:
			out.WriteString(run.Text)
		default:
			out.WriteString(run.Text)
		}
	}
	for _, child := range block.Children {
		appendBlockChildText(&out, child)
	}
	return out.String()
}

func appendBlockChildText(out *strings.Builder, child marksani.Block) {
	if text := blockPlainText(child); text != "" {
		if out.Len() > 0 {
			out.WriteString("\n")
		}
		out.WriteString(text)
	}
}

func (d *docState) plainText() string {
	parts := make([]string, 0, 2)
	if text := blocksPlainText(d.blocks); text != "" {
		parts = append(parts, text)
	}
	if text := blocksPlainText(d.tail); text != "" {
		parts = append(parts, text)
	}
	return strings.Join(parts, "\n")
}

func docWaitKey(doc *docState) string {
	return "docwait:" + doc.threadID + ":" + doc.itemID
}

func (m *model) reservationIndex(doc *docState) int {
	key := docWaitKey(doc)
	return slices.IndexFunc(m.out.held, func(held heldCommit) bool { return held.key == key })
}

func (m *model) reserveDocumentPrint(doc *docState) {
	doc.fetchCopyOnly = false
	if m.reservationIndex(doc) >= 0 {
		return
	}
	m.out.held = append(m.out.held, heldCommit{key: docWaitKey(doc), waiting: true, root: m.linkRoot()})
}

func docFallbackKey(doc *docState) string {
	return "block:" + doc.threadID + ":" + doc.itemID + ":fallback"
}

func docFallbackDone(doc *docState) bool {
	_, done := doc.printed[docFallbackKey(doc)]
	return done
}

func seedDocumentFallback(doc *docState, text string) {
	if doc.fallback != "" || strings.TrimSpace(text) == "" {
		return
	}
	doc.fallback = text
	if doc.source == "" {
		doc.source = text
	}
}

func (m *model) resetDocForTurn(doc *docState, turnID string) {
	if turnID == "" || doc.turnID == "" || doc.turnID == turnID {
		if doc.turnID == "" {
			doc.turnID = turnID
		}
		return
	}
	prefix := "block:" + doc.threadID + ":" + doc.itemID + ":"
	for key := range m.out.printed {
		if strings.HasPrefix(key, prefix) {
			delete(m.out.printed, key)
		}
	}
	doc.turnID = turnID
	doc.revision = 0
	doc.through = 0
	doc.final = false
	doc.finalHandled = false
	doc.started = false
	doc.snapshotFrag = nil
	doc.fetchFailed = false
	doc.fetchAttempts = 0
	doc.fallback = ""
	doc.source = ""
	doc.blocks = nil
	doc.tail = nil
	doc.printed = make(map[string]struct{})
}

func (m *model) resolveDocumentReservation(doc *docState) {
	index := m.reservationIndex(doc)
	if index < 0 {
		return
	}
	m.out.held = slices.Delete(m.out.held, index, index+1)
	m.flushHeld()
}

func sealedBlockKey(doc *docState, block marksani.Block) string {
	id := block.ID
	if id == "" {
		id = doc.itemID + "#" + strconv.Itoa(block.Span.Start)
	}
	return "block:" + doc.threadID + ":" + doc.itemID + ":" + id
}

func figureBlockSpec(doc *docState, block marksani.Block) (figureSpec, bool) {
	switch block.Kind {
	case marksani.Formula:
		if block.Fence == marksani.OpenFence {
			return figureSpec{}, false
		}
		return figureSpec{
			threadID: doc.threadID, itemID: doc.itemID, generation: doc.itemID,
			blockID: block.ID, kind: "math", lang: "math", display: true,
			source: runsPlainText(block.Runs),
		}, block.ID != ""
	case marksani.Diagram:
		kind := strings.ToLower(block.Language)
		if kind != "mermaid" && kind != "d2" {
			return figureSpec{}, false
		}
		return figureSpec{
			threadID: doc.threadID, itemID: doc.itemID, generation: doc.itemID,
			blockID: block.ID, kind: kind, lang: kind,
			source: runsPlainText(block.Runs),
		}, block.ID != ""
	case marksani.Paragraph, marksani.Heading, marksani.Rule, marksani.Quote, marksani.UnorderedList, marksani.OrderedList, marksani.ListItem, marksani.CodeBlock, marksani.Table, marksani.TableHeader, marksani.TableRow, marksani.TableCell, marksani.Literal, marksani.Trivia:
		return figureSpec{}, false
	}
	return figureSpec{}, false
}

func nestedFigureSpec(doc *docState, parent, block marksani.Block) (figureSpec, bool) {
	if parent.ID == "" {
		return figureSpec{}, false
	}
	start := block.Span.Start
	switch block.Kind {
	case marksani.Formula:
		if block.Fence == marksani.OpenFence {
			return figureSpec{}, false
		}
		return figureSpec{
			threadID: doc.threadID, itemID: doc.itemID, generation: doc.itemID,
			blockID: parent.ID, runStart: &start, kind: "math", lang: "math", display: true,
			source: runsPlainText(block.Runs),
		}, true
	case marksani.Diagram, marksani.CodeBlock:
		kind := strings.ToLower(block.Language)
		if kind != "mermaid" && kind != "d2" {
			return figureSpec{}, false
		}
		return figureSpec{
			threadID: doc.threadID, itemID: doc.itemID, generation: doc.itemID,
			blockID: parent.ID, runStart: &start, kind: kind, lang: kind,
			source: runsPlainText(block.Runs),
		}, true
	case marksani.Paragraph, marksani.Heading, marksani.Rule, marksani.Quote, marksani.UnorderedList, marksani.OrderedList, marksani.ListItem, marksani.Table, marksani.TableHeader, marksani.TableRow, marksani.TableCell, marksani.Literal, marksani.Trivia:
	}
	return figureSpec{}, false
}

func nestedFigureSpecs(doc *docState, parent marksani.Block) []figureSpec {
	var specs []figureSpec
	var walk func(block marksani.Block, inTable bool)
	walk = func(block marksani.Block, inTable bool) {
		for _, child := range block.Children {
			childTable := inTable || child.Kind == marksani.Table || child.Kind == marksani.TableHeader || child.Kind == marksani.TableRow || child.Kind == marksani.TableCell
			if !childTable {
				if spec, ok := nestedFigureSpec(doc, parent, child); ok {
					specs = append(specs, spec)
					continue
				}
			}
			walk(child, childTable)
		}
	}
	walk(parent, parent.Kind == marksani.Table)
	slices.SortFunc(specs, func(a, b figureSpec) int {
		return cmp.Compare(*a.runStart, *b.runStart)
	})
	return specs
}

func nestedFigureMarker(block marksani.Block, used map[rune]struct{}) string {
	text := blockPlainText(block)
	for r := rune(0xe000); r <= 0x10fffd; r++ {
		private := r <= 0xf8ff || r >= 0xf0000 && r <= 0xffffd || r >= 0x100000
		if !private {
			continue
		}
		if _, taken := used[r]; taken || strings.ContainsRune(text, r) {
			continue
		}
		used[r] = struct{}{}
		return string(r)
	}
	return "\ue000"
}

func markNestedFigures(block marksani.Block, markers map[int]string) marksani.Block {
	out := block
	out.Runs = slices.Clone(block.Runs)
	if len(block.Children) == 0 {
		return out
	}
	out.Children = make([]marksani.Block, len(block.Children))
	for i, child := range block.Children {
		if marker, ok := markers[child.Span.Start]; ok {
			out.Children[i] = marksani.Block{
				Kind: marksani.Literal, Span: child.Span,
				Runs: []marksani.Run{{Kind: marksani.Text, Span: child.Span, Text: marker}},
			}
			continue
		}
		out.Children[i] = markNestedFigures(child, markers)
	}
	return out
}

func nestedMarkerIndex(row string, markers map[int]string) int {
	for start, marker := range markers {
		if strings.Contains(row, marker) {
			return start
		}
	}
	return -1
}

func (m *model) commitSealedTextRows(key string, rows []string, reserved, insertAt int) int {
	if len(rows) == 0 {
		return insertAt
	}
	rows = append(slices.Clone(rows), "")
	if reserved >= 0 {
		if m.keepEntry(key, rows) {
			m.out.held = slices.Insert(m.out.held, insertAt, heldCommit{key: key, lines: rows, root: m.linkRoot()})
			insertAt++
		}
		return insertAt
	}
	m.commit(key, rows)
	return insertAt
}

type nestedFigureCommit struct {
	doc      *docState
	block    marksani.Block
	specs    []figureSpec
	key      string
	reserved int
	insertAt int
}

func (m *model) commitNestedFigureBlock(commit nestedFigureCommit) int {
	doc, block, specs, key, reserved, insertAt := commit.doc, commit.block, commit.specs, commit.key, commit.reserved, commit.insertAt
	markers := make(map[int]string, len(specs))
	byStart := make(map[int]figureSpec, len(specs))
	used := make(map[rune]struct{}, len(specs))
	for _, spec := range specs {
		markers[*spec.runStart] = nestedFigureMarker(block, used)
		byStart[*spec.runStart] = spec
	}
	rows := m.documentBlockRowsSource(markNestedFigures(block, markers), doc.source)
	var pending []string
	segment := 0
	flush := func() {
		if len(pending) == 0 {
			return
		}
		insertAt = m.commitSealedTextRows(key+":text:"+strconv.Itoa(segment), pending, reserved, insertAt)
		segment++
		pending = nil
	}
	for _, row := range rows {
		start := nestedMarkerIndex(row, markers)
		if start < 0 {
			pending = append(pending, row)
			continue
		}
		flush()
		figureKey := key + ":figure:" + strconv.Itoa(start)
		insertAt = m.commitFigureBlock(doc, byStart[start], figureKey, reserved, insertAt)
	}
	flush()
	return insertAt
}

func (m *model) commitSealedBlockRows(doc *docState, block marksani.Block, key string, reserved, insertAt int) int {
	rows := append(m.documentBlockRowsSource(block, doc.source), "")
	if reserved < 0 {
		m.commit(key, rows)
		return insertAt
	}
	if m.keepEntry(key, rows) {
		m.out.held = slices.Insert(m.out.held, insertAt, heldCommit{key: key, lines: rows, root: m.linkRoot()})
		insertAt++
	}
	return insertAt
}

func (m *model) printSealed(doc *docState, blocks []marksani.Block) {
	reserved := m.reservationIndex(doc)
	insertAt := reserved
	for _, block := range blocks {
		key := sealedBlockKey(doc, block)
		if _, done := doc.printed[key]; done {
			continue
		}
		doc.printed[key] = struct{}{}
		if block.Kind == marksani.Trivia {
			continue
		}
		if spec, ok := figureBlockSpec(doc, block); ok {
			insertAt = m.commitFigureBlock(doc, spec, key, reserved, insertAt)
			continue
		}
		if specs := nestedFigureSpecs(doc, block); len(specs) > 0 {
			insertAt = m.commitNestedFigureBlock(nestedFigureCommit{doc: doc, block: block, specs: specs, key: key, reserved: reserved, insertAt: insertAt})
			continue
		}
		insertAt = m.commitSealedBlockRows(doc, block, key, reserved, insertAt)
	}
	if reserved >= 0 {
		m.resolveDocumentReservation(doc)
	}
}

func (m *model) reserveAndFetch(doc *docState) tea.Cmd {
	m.reserveDocumentPrint(doc)
	return m.fetchDocument(doc)
}

func (m *model) fetchDocument(doc *docState) tea.Cmd {
	return m.fetchDocumentMode(doc, false)
}

func (m *model) fetchDocumentForCopy(doc *docState) tea.Cmd {
	return m.fetchDocumentMode(doc, true)
}

func (m *model) fetchDocumentMode(doc *docState, forCopy bool) tea.Cmd {
	if doc.fetching {
		if !forCopy {
			doc.fetchCopyOnly = false
		}
		return nil
	}
	doc.fetchCopyOnly = forCopy && m.reservationIndex(doc) < 0
	doc.fetching = true
	return m.snapshotCall(doc, rpc.DocumentSnapshotParams{ThreadID: doc.threadID, ItemID: doc.itemID})
}

func (m *model) snapshotCall(doc *docState, params rpc.DocumentSnapshotParams) tea.Cmd {
	reply := &docSnapshotReply{threadID: doc.threadID, itemID: doc.itemID}
	return m.call("docSnapshot", rpc.MethodDocumentSnapshot, params, reply, doc.itemID)
}

func (m *model) enqueueDocumentJob(job docJob) tea.Cmd {
	for _, queued := range m.live.docJobs {
		if queued.threadID == job.threadID && queued.itemID == job.itemID {
			return m.pumpDocJobs()
		}
	}
	m.live.docJobs = append(m.live.docJobs, job)
	return m.pumpDocJobs()
}

func (m *model) pumpDocJobs() tea.Cmd {
	if m.live.docActive || len(m.live.docJobs) == 0 {
		return nil
	}
	job := m.live.docJobs[0]
	doc := m.docFor(job.threadID, job.itemID)
	if doc.finalHandled {
		m.live.docJobs = m.live.docJobs[1:]
		m.resolveDocumentReservation(doc)
		return m.pumpDocJobs()
	}
	m.live.docActive = true
	return m.fetchDocument(doc)
}

func (m *model) docFetchSucceeded(doc *docState) tea.Cmd {
	return m.finishDocFetch(doc, true)
}

func (m *model) docFetchFailed(doc *docState) tea.Cmd {
	return m.finishDocFetch(doc, false)
}

func (m *model) finishDocFetch(doc *docState, success bool) tea.Cmd {
	doc.fetching = false
	doc.snapshotFrag = nil
	if len(m.live.docJobs) > 0 {
		head := m.live.docJobs[0]
		if head.threadID == doc.threadID && head.itemID == doc.itemID {
			m.live.docJobs = m.live.docJobs[1:]
			m.live.docActive = false
		}
	}
	var retry tea.Cmd
	advanced := false
	switch {
	case success:
		doc.fetchAttempts = 0
		doc.fetchFailed = false
		advanced = true
	case doc.fetchAttempts < 3:
		doc.fetchAttempts++
		doc.fetching = true
		retry = m.snapshotCall(doc, rpc.DocumentSnapshotParams{ThreadID: doc.threadID, ItemID: doc.itemID})
	default:
		if doc.fetchCopyOnly {
			doc.fetchAttempts = 0
		} else {
			doc.fetchFailed = true
			m.failDocumentPrint(doc)
		}
		advanced = true
	}
	var advance tea.Cmd
	if advanced {
		doc.fetchCopyOnly = false
		advance = m.advanceCopyWait(doc)
	}
	return tea.Batch(advance, m.pumpDocJobs(), retry)
}

func (m *model) clearStaleDocFetch(threadID, itemID string) {
	doc := m.live.docs[docKey(threadID, itemID)]
	if doc == nil {
		return
	}
	doc.fetching = false
	doc.snapshotFrag = nil
	doc.fetchCopyOnly = false
	doc.fetchAttempts = 0
}

func (m *model) failDocumentPrint(doc *docState) {
	index := m.reservationIndex(doc)
	if index < 0 {
		return
	}
	rows, key := m.documentFallbackRows(doc)
	if rows == nil {
		rows = append(m.gutterRows("answer unavailable: document snapshot request failed", m.dimText), "")
		key = "block:" + doc.threadID + ":" + doc.itemID + ":error"
	}
	if m.keepEntry(key, rows) {
		doc.printed[docFallbackKey(doc)] = struct{}{}
		m.out.held = slices.Insert(m.out.held, index, heldCommit{key: key, lines: rows, root: m.linkRoot()})
		m.out.held = slices.Delete(m.out.held, index+1, index+2)
	} else {
		m.out.held = slices.Delete(m.out.held, index, index+1)
	}
	m.flushHeld()
}

func (m *model) documentFallbackRows(doc *docState) ([]string, string) {
	if doc.printed == nil {
		doc.printed = make(map[string]struct{})
	}
	rows := m.unprintedDocRows(doc)
	if len(rows) == 0 {
		rows = m.fallbackTextRows(doc)
	}
	if len(rows) == 0 {
		return nil, ""
	}
	doc.printed[docFallbackKey(doc)] = struct{}{}
	return rows, docFallbackKey(doc)
}

func (m *model) unprintedDocRows(doc *docState) []string {
	var rows []string
	for _, blocks := range [][]marksani.Block{doc.blocks, doc.tail} {
		for _, block := range blocks {
			blockKey := sealedBlockKey(doc, block)
			if _, done := doc.printed[blockKey]; done {
				continue
			}
			doc.printed[blockKey] = struct{}{}
			if block.Kind == marksani.Trivia {
				continue
			}
			rows = append(rows, append(m.documentBlockRowsSource(block, doc.source), "")...)
		}
	}
	return rows
}

func (m *model) fallbackTextRows(doc *docState) []string {
	if strings.TrimSpace(doc.fallback) == "" || docFallbackDone(doc) {
		return nil
	}
	var rows []string
	width := m.contentWidth()
	for _, line := range strings.Split(strings.TrimRight(doc.fallback, "\n"), "\n") {
		if strings.TrimSpace(sanitizeText(line)) == "" {
			rows = append(rows, "")
			continue
		}
		for _, row := range m.screen.wrap(sanitizeText(line), width) {
			rows = append(rows, rowGutter+trimRowEnd(row))
		}
	}
	if len(rows) > 0 {
		rows = append(rows, "")
	}
	return rows
}

func (m *model) finishDocumentItem(threadID string, item *liveItem) tea.Cmd {
	doc := m.docFor(threadID, item.ID)
	m.resetDocForTurn(doc, cmp.Or(item.turnID, m.thread.turnID))
	seedDocumentFallback(doc, item.snapshot().Text)
	if docFallbackDone(doc) {
		return nil
	}
	if doc.finalHandled {
		return nil
	}
	if doc.started && doc.final {
		m.printSealed(doc, doc.blocks)
		doc.finalHandled = true
		return nil
	}
	m.reserveDocumentPrint(doc)
	if doc.fetching || doc.fetchFailed {
		return nil
	}
	return m.enqueueDocumentJob(docJob{threadID: threadID, itemID: item.ID})
}

func (m *model) settleAnswer(item rpc.Item) tea.Cmd {
	key := itemKey(m.thread.id, m.thread.turnID, item.ID)
	if _, seen := m.out.printed[key]; seen {
		return nil
	}
	doc := m.docFor(m.thread.id, item.ID)
	m.resetDocForTurn(doc, m.thread.turnID)
	seedDocumentFallback(doc, item.Text)
	if docFallbackDone(doc) {
		m.out.printed[key] = struct{}{}
		return nil
	}
	if doc.finalHandled {
		m.out.printed[key] = struct{}{}
		return nil
	}
	m.reserveDocumentPrint(doc)
	return m.enqueueDocumentJob(docJob{threadID: m.thread.id, itemID: item.ID})
}

func (m *model) applyDocumentResult(msg resultMsg) tea.Cmd {
	switch msg.op {
	case "docSnapshot":
		return m.applySnapshotResult(msg)
	case "docSource":
		return m.applySourceResult(msg)
	}
	return nil
}

func (m *model) applySnapshotResult(msg resultMsg) tea.Cmd {
	reply, ok := msg.value.(*docSnapshotReply)
	if !ok || reply.threadID != m.thread.id {
		if ok {
			m.clearStaleDocFetch(reply.threadID, reply.itemID)
		}
		return nil
	}
	doc := m.docFor(reply.threadID, reply.itemID)
	if msg.err != nil {
		return m.docFetchFailed(doc)
	}
	if reply.snapshot != nil {
		return m.applyFetchedSnapshot(*reply.snapshot)
	}
	if reply.fragment != nil {
		return m.applyFragmentResult(doc, *reply.fragment)
	}
	return m.docFetchFailed(doc)
}

func (m *model) applyFragmentResult(doc *docState, fragment rpc.DocumentFragment) tea.Cmd {
	outcome := m.receiveFragmentResult(doc, fragment)
	if outcome.discard {
		doc.snapshotFrag = nil
		return m.docFetchFailed(doc)
	}
	if outcome.done {
		doc.snapshotFrag = nil
		return m.applyFragmentOutcome(outcome)
	}
	return m.snapshotCall(doc, rpc.DocumentSnapshotParams{
		ThreadID: doc.threadID, ItemID: doc.itemID,
		Transaction: outcome.transaction, Index: outcome.next,
	})
}

func (m *model) receiveFragmentNotification(fragment rpc.DocumentFragment) fragOutcome {
	return m.receiveFragment(&m.live.frag, fragment, false)
}

func (m *model) receiveFragmentResult(doc *docState, fragment rpc.DocumentFragment) fragOutcome {
	return m.receiveFragment(&doc.snapshotFrag, fragment, true)
}

func (m *model) receiveFragment(slot **fragState, fragment rpc.DocumentFragment, viaRequest bool) fragOutcome {
	if fragment.DialectRevision != marksani.DialectRevision || fragment.Generation != fragment.ItemID {
		*slot = nil
		return discardFragOutcome(fragment.ThreadID, fragment.ItemID)
	}
	state, outcome, ok := fragStateFor(slot, fragment, viaRequest)
	if !ok {
		return outcome
	}
	if !fragmentMatches(state, fragment) {
		*slot = nil
		return discardFragOutcome(fragment.ThreadID, fragment.ItemID)
	}
	state.payload = append(state.payload, fragment.Payload...)
	state.next++
	if len(state.payload) > state.total {
		*slot = nil
		return discardFragOutcome(fragment.ThreadID, fragment.ItemID)
	}
	if state.next < state.count {
		return fragOutcome{viaRequest: state.viaRequest, next: state.next, transaction: state.transaction, threadID: state.threadID, itemID: state.itemID}
	}
	if len(state.payload) != state.total {
		*slot = nil
		return discardFragOutcome(fragment.ThreadID, fragment.ItemID)
	}
	*slot = nil
	payload := state.payload
	return fragOutcome{done: true, viaRequest: state.viaRequest, method: state.method, payload: payload, threadID: state.threadID, itemID: state.itemID}
}

func fragStateFor(slot **fragState, fragment rpc.DocumentFragment, viaRequest bool) (*fragState, fragOutcome, bool) {
	state := *slot
	if state != nil && state.transaction != fragment.Transaction {
		oldThread, oldItem := state.threadID, state.itemID
		*slot = nil
		return nil, discardFragOutcome(oldThread, oldItem), false
	}
	if state == nil {
		if fragment.Index != 0 {
			return nil, discardFragOutcome(fragment.ThreadID, fragment.ItemID), false
		}
		state = &fragState{
			threadID: fragment.ThreadID, itemID: fragment.ItemID, generation: fragment.Generation,
			transaction: fragment.Transaction, method: fragment.Method, dialect: fragment.DialectRevision,
			count: fragment.Count, total: fragment.Total, viaRequest: viaRequest,
		}
		*slot = state
	}
	return state, fragOutcome{}, true
}

func discardFragOutcome(threadID, itemID string) fragOutcome {
	return fragOutcome{discard: true, threadID: threadID, itemID: itemID}
}

func fragmentMatches(state *fragState, fragment rpc.DocumentFragment) bool {
	return fragment.ThreadID == state.threadID &&
		fragment.ItemID == state.itemID &&
		fragment.Generation == state.generation &&
		fragment.Method == state.method &&
		fragment.DialectRevision == state.dialect &&
		fragment.Count == state.count &&
		fragment.Total == state.total &&
		fragment.Index == state.next
}

func (m *model) separateRetryAttempt(threadID, turnID, message string) {
	turnID = cmp.Or(turnID, m.thread.turnID)
	if m.live.retry.isDuplicate(turnID, message) {
		return
	}
	for i := range m.live.items {
		item := &m.live.items[i]
		if !m.separatesRetry(threadID, item, turnID) {
			continue
		}
		m.markRetryBoundary(threadID, item)
		doc := m.docFor(threadID, item.ID)
		doc.retryReset = true
		item.streamTail = ""
		item.text = item.text[:0]
	}
	m.live.retry.remember(turnID, message)
}

func (m *model) separatesRetry(threadID string, item *liveItem, turnID string) bool {
	if item.Type != "agentMessage" || item.turnID != turnID {
		return false
	}
	_, settled := m.out.printed[itemKey(threadID, item.turnID, item.ID)]
	return !settled
}

func (m *model) markRetryBoundary(threadID string, item *liveItem) {
	if m.live.retryBoundary == nil {
		m.live.retryBoundary = map[string]struct{}{}
	}
	m.live.retryBoundary[itemKey(threadID, item.turnID, item.ID)] = struct{}{}
}

func (m *model) hasRetryBoundary(threadID string, item *liveItem) bool {
	_, ok := m.live.retryBoundary[itemKey(threadID, item.turnID, item.ID)]
	return ok
}

func (m *model) consumeRetryForItem(itemID string) {
	suffix := ":" + itemID
	maps.DeleteFunc(m.live.retryBoundary, func(key string, _ struct{}) bool { return strings.HasSuffix(key, suffix) })
}

func capTailString(text string) string {
	if len(text) <= streamTailBytes {
		return text
	}
	start := len(text) - streamTailBytes
	for start < len(text) && !utf8.RuneStart(text[start]) {
		start++
	}
	return text[start:]
}

func (l *liveItem) appendStream(dst, raw []byte) []byte {
	if l.pendingCtl != controlNone {
		raw = l.discardControl(raw)
		if len(raw) == 0 {
			return dst
		}
	}
	if len(l.pending) != 0 {
		raw = append(l.pending, raw...)
		l.pending = raw
	}
	safe := streamSafeLen(raw)
	dst = appendSanitized(dst, raw[:safe])
	l.setPending(raw[safe:])
	return dst
}

func (l *liveItem) setPending(rest []byte) {
	if len(rest) > maxStreamPending {
		if len(rest) >= 2 && rest[0] == 0x1b {
			l.startControlDiscard(rest)
		} else {
			owned := make([]byte, maxStreamPending)
			copy(owned, rest[len(rest)-maxStreamPending:])
			l.pending = owned
		}
		return
	}
	if len(rest) == 0 {
		if cap(l.pending) > maxStreamPending {
			l.pending = nil
		} else {
			l.pending = l.pending[:0]
		}
		return
	}
	if cap(l.pending) > maxStreamPending {
		owned := make([]byte, len(rest))
		copy(owned, rest)
		l.pending = owned
		return
	}
	l.pending = append(l.pending[:0], rest...)
}

func (l *liveItem) startControlDiscard(rest []byte) {
	l.pendingCtl = controlKindOf(rest)
	l.pending = nil
	if l.pendingCtl == controlString {
		l.holdStringPrefix(rest)
	}
}

func controlKindOf(rest []byte) byte {
	switch rest[1] {
	case '[':
		return controlCSI
	case ']', 'P', 'X', '^', '_':
		return controlString
	default:
		return controlShort
	}
}

func (l *liveItem) discardControl(raw []byte) []byte {
	switch l.pendingCtl {
	case controlCSI:
		return l.discardCSI(raw)
	case controlShort:
		return l.discardShort(raw)
	case controlString:
		return l.discardString(raw)
	default:
		return raw
	}
}

func (l *liveItem) discardCSI(raw []byte) []byte {
	for i, b := range raw {
		if b >= 0x40 && b <= 0x7e {
			l.pendingCtl = controlNone
			return raw[i+1:]
		}
	}
	return nil
}

func (l *liveItem) discardShort(raw []byte) []byte {
	i := 0
	for i < len(raw) && raw[i] >= 0x20 && raw[i] <= 0x2f {
		i++
	}
	if i < len(raw) {
		l.pendingCtl = controlNone
		return raw[i+1:]
	}
	return nil
}

func (l *liveItem) discardString(raw []byte) []byte {
	if len(raw) == 0 {
		return nil
	}
	if len(l.pending) != 0 {
		first := l.pending[0]
		l.pending = l.pending[:0]
		if stringTerminator(first, raw[0]) {
			l.pendingCtl = controlNone
			return raw[1:]
		}
	}
	if end, ok := stringEnd(raw, 0); ok {
		l.pendingCtl = controlNone
		return raw[end:]
	}
	l.holdStringPrefix(raw)
	return nil
}

func (l *liveItem) holdStringPrefix(raw []byte) {
	last := raw[len(raw)-1]
	if last == 0x1b || last == 0xc2 {
		l.pending = append(l.pending[:0], last)
	}
}

func streamSafeLen(buf []byte) int {
	safe := len(buf) - utf8Holdback(buf)
	if safe > 0 && buf[safe-1] == '\r' {
		safe--
	}
	for i := 0; i < safe; {
		if buf[i] != 0x1b {
			_, size := utf8.DecodeRune(buf[i:safe])
			i += size
			continue
		}
		end, ok := escapeEnd(buf, i)
		if !ok {
			return i
		}
		i = end
	}
	return safe
}

func utf8Holdback(buf []byte) int {
	i := len(buf)
	start := i
	for start > 0 && i-start < utf8.UTFMax-1 && buf[start-1]&0xc0 == 0x80 {
		start--
	}
	if start == i {
		return utf8TailByte(buf)
	}
	if start == 0 {
		return 0
	}
	size := utf8LeadSize(buf[start-1])
	if size == 0 || i-start+1 >= size {
		return 0
	}
	return i - start + 1
}

func utf8TailByte(buf []byte) int {
	if len(buf) == 0 {
		return 0
	}
	b := buf[len(buf)-1]
	if b < 0x80 || b >= 0xf8 || b&0xc0 == 0x80 {
		return 0
	}
	return 1
}

func utf8LeadSize(b byte) int {
	switch {
	case b < 0x80:
		return 1
	case b < 0xc0:
		return 0
	case b < 0xe0:
		return 2
	case b < 0xf0:
		return 3
	case b < 0xf8:
		return 4
	}
	return 0
}

func escapeEnd(buf []byte, i int) (int, bool) {
	j := i + 1
	if j >= len(buf) {
		return 0, false
	}
	switch buf[j] {
	case '[':
		return csiEnd(buf, j+1)
	case ']', 'P', 'X', '^', '_':
		return stringEnd(buf, j+1)
	default:
		return paramEnd(buf, j)
	}
}

func csiEnd(buf []byte, j int) (int, bool) {
	for j < len(buf) && (buf[j] < 0x40 || buf[j] > 0x7e) {
		j++
	}
	if j >= len(buf) {
		return 0, false
	}
	return j + 1, true
}

func (l *liveItem) accumulateAgentDelta(raw []byte) {
	l.text = l.appendStream(l.text, raw)
	if len(l.text) > streamTailBytes {
		l.text = capTailLine(l.text)
		if cap(l.text) > 2*streamTailBytes {
			l.text = bytes.Clone(l.text)
		}
	}
	end := len(l.text)
	for end > 0 && l.text[end-1] == '\n' {
		end--
	}
	start := bytes.LastIndexByte(l.text[:end], '\n') + 1
	line := l.text[start:end]
	if len(line) > 8192 {
		line = alignHeadToRune(line[len(line)-8192:])
	}
	l.streamTail = string(bytes.TrimSpace(line))
}

func paramEnd(buf []byte, j int) (int, bool) {
	for ; j < len(buf) && buf[j] >= 0x20 && buf[j] <= 0x2f; j++ {
	}
	if j >= len(buf) {
		return 0, false
	}
	return j + 1, true
}
