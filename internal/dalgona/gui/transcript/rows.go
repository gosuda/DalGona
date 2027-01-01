//go:build gui

package transcript

import (
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"
	"weak"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/uilanguage"
	"github.com/gosuda/marksani"
)

type synth uint8

const (
	synthNone synth = iota
	synthHistory
	synthOutcome
	synthReview
	synthPlan
	synthChildren
	synthField
)

const (
	synthTurn      = "\x00thread"
	itemHistory    = "\x00history"
	itemOutcome    = "\x00outcome"
	itemReview     = "\x00review"
	itemPlanPanel  = "\x00plan"
	itemChildren   = "\x00children"
	outcomeWorking = "Working · new output appears here"
	outcomeStopped = "Turn interrupted. Send a message to continue."
	historyIdle    = "Earlier turns are not loaded."
	historyLoading = "Loading earlier turns"
)

type childLink struct {
	key   state.ThreadKey
	title string
	state string
	open  form.Control
}

type row struct {
	id             document.Identity
	synth          synth
	entry          Entry
	pres           Presentation
	sheet          sheet
	doc            *document.Document
	parse          *document.Job
	replica        *state.DocumentReplica
	docRequested   string
	replicaFor     string
	docFrame       uint64
	sourceEvicted  bool
	patchProjected bool
	turn           state.TurnView
	latest         bool
	blocked        bool
	children       []*childLink
	field          *viewField
	open           form.Control
	openTip        chrome.Tooltip
	retry          form.Control
	toggle         form.Control
	fresh          form.Control
	older          form.Control
	hoverTag       struct{ _ byte }
	hoverFrame     uint64
	hovered        bool
	turnAct        turnActions
	sourceActions  sourceActions
	diffActions    diffActions
	folds          foldCache
	images         []*userImage
	highlights     map[document.Key]*codeHighlight
	tableCols      map[tableColKey][]float32
	used           uint64
	touched        []*body
	prep           prepState
	current        bool
}

type tableColKey struct {
	block       document.Key
	fingerprint uint64
	width       int
	scale       float32
	textScale   float32
}

func (r *row) detachFrameSources() {
	r.turn.Items = nil
	r.entry.Item.Tail, r.entry.Item.Changes = nil, nil
}

func identity(thread state.ThreadKey, turn, item string) document.Identity {
	if turn == "" {
		turn = synthTurn
	}
	return document.Identity{Endpoint: string(thread.Endpoint), Thread: thread.Thread, Turn: turn, Item: item}
}

func (p *pane) row(id document.Identity, kind synth) *row {
	r, ok := p.rows[id]
	if !ok {
		r = &row{id: id}
		p.rows[id] = r
	}
	r.synth, r.used = kind, p.frame
	return r
}

func (t *Transcript) desired(tv *state.ThreadView, p *pane, v *state.View) []*row {
	var out []*row
	key := tv.Key
	if !tv.HistoryComplete && len(tv.Turns) > 0 {
		out = append(out, p.row(identity(key, synthTurn, itemHistory), synthHistory))
	}
	last := len(tv.Turns) - 1
	for ti, turn := range tv.Turns {
		out = t.turnRows(out, p, tv, turn, ti == last)
	}
	if len(tv.Children) > 0 {
		r := p.row(identity(key, synthTurn, itemChildren), synthChildren)
		r.children = childLinks(r.children, tv.Children, v)
		out = append(out, r)
	}
	for id, r := range p.rows {
		if r.used != p.frame {
			t.releaseImages(r)
			t.cancelHighlights(r)
			r.stopParse()
			delete(p.rows, id)
		}
	}
	return out
}

func rowExpanded(p *pane, r *row) bool {
	if expanded, set := p.expanded[r.id]; set {
		return expanded
	}
	return r.entry.Kind == KindThinking && r.pres.Mode == ModeFull && r.entry.Live()
}

func (t *Transcript) turnRows(out []*row, p *pane, tv *state.ThreadView, turn state.TurnView, latest bool) []*row {
	key := tv.Key
	for _, e := range orderTurn(key, turn, t.factsOf) {
		r := p.row(identity(key, turn.ID, e.Item.Key.Item), synthNone)
		r.entry, r.pres, r.turn, r.latest = e, present(e, t.level), turn, latest
		hadReplica := r.replica != nil
		if tv.Documents != nil {
			r.replica = tv.Documents[e.Item.Key.Item]
		} else {
			r.replica = nil
		}
		if hadReplica && r.replica == nil {
			r.replicaFor, r.docRequested = "", ""
		}
		out = append(out, r)
	}
	for _, kind := range []synth{synthOutcome, synthReview, synthPlan} {
		if !turnShows(kind, turn, latest) {
			continue
		}
		r := p.row(identity(key, turn.ID, synthItems[kind]), kind)
		r.turn, r.latest = turn, latest
		r.blocked = kind == synthOutcome && turn.Status == rpc.StatusInProgress && t.awaitsUser(tv, turn)
		out = append(out, r)
	}
	return out
}

var synthItems = map[synth]string{synthOutcome: itemOutcome, synthReview: itemReview, synthPlan: itemPlanPanel}

func turnShows(kind synth, turn state.TurnView, latest bool) bool {
	switch kind {
	case synthOutcome:
		return outcomeText(turn, latest) != ""
	case synthReview:
		return latest && turn.Review != nil
	case synthPlan:
		return latest && len(turn.Plan) > 0
	case synthNone, synthHistory, synthChildren, synthField:
	}
	return false
}

const permissionMethod = "dalgona/workspace/requestPermission"

func openWait(rq state.RequestView, thread state.ThreadKey, turn string) bool {
	unknown := rq.Turn == "" && rq.Method != permissionMethod
	return !rq.Answered && rq.Key.Thread == thread && (rq.Turn == turn || unknown) && state.RequestWait(rq.Method) != state.NoWait
}

func (t *Transcript) awaitsUser(tv *state.ThreadView, turn state.TurnView) bool {
	held := make(map[string]bool)
	asked := false
	for _, rq := range tv.Requests {
		if !openWait(rq, tv.Key, turn.ID) {
			continue
		}
		if rq.Turn == "" {
			return true
		}
		asked = true
		for item := rq.Item; item != "" && !held[item]; {
			held[item] = true
			item, _ = nestedOwner(item)
		}
	}
	if !asked {
		return false
	}
	return !slices.ContainsFunc(turn.Items, func(it state.ItemView) bool {
		return t.factsOf(it).status == rpc.StatusInProgress && !held[it.Key.Item]
	})
}

func outcomeText(turn state.TurnView, latest bool) string {
	switch turn.Status {
	case rpc.StatusInProgress:
		if turn.RetryError != nil {
			return messages.ReaderRetrying(turn.RetryError.Message)
		}
		if latest {
			return outcomeWorking
		}
	case rpc.StatusFailed:
		return failureText(turn, latest)
	case "interrupted":
		return outcomeStopped
	case rpc.StatusCompleted:
	}
	return ""
}

func failureText(turn state.TurnView, latest bool) string {
	var cause *string
	if turn.Error != nil {
		cause = &turn.Error.Message
	}
	if latest {
		return messages.ReaderLatestTurnFailed(cause)
	}
	return messages.ReaderTurnFailed(cause)
}

func childLinks(prev []*childLink, children []state.Child, v *state.View) []*childLink {
	known := make(map[state.ThreadKey]*childLink, len(prev))
	for _, c := range prev {
		known[c.key] = c
	}
	out := make([]*childLink, 0, len(children))
	for _, child := range children {
		link, ok := known[child.Thread]
		if !ok {
			link = &childLink{key: child.Thread}
		}
		title, tag := shell.ChildStatus(v, child.Thread)
		link.title, link.state = title, tag.Label()
		out = append(out, link)
	}
	return out
}

func (t *Transcript) sheetFor(p *pane, r *row) sheet {
	switch r.synth {
	case synthHistory:
		return sheet{format: document.FormatNotice, source: historyIdle}
	case synthOutcome:
		return outcomeSheet(r)
	case synthReview:
		return reviewSheet(r.turn.Review)
	case synthPlan:
		return planSheet(r.turn.Plan)
	case synthChildren:
		return childrenSheet(r.children)
	case synthNone, synthField:
	}
	return t.entrySheet(p, r)
}

func (t *Transcript) entrySheet(p *pane, r *row) sheet {
	read := reader{loader: t.loader, thread: r.entry.Thread, item: r.entry.Item, touched: &r.touched}
	return buildSheet(sheetInput{
		entry: r.entry, pres: r.pres, read: read, expanded: rowExpanded(p, r), replica: r.replica,
		diffSplit: r.diffActions.split, diffFull: r.diffActions.full,
	})
}

func outcomeSheet(r *row) sheet {
	text := outcomeText(r.turn, r.latest)
	if r.blocked {
		text = uilanguage.WaitingReply()
	}
	role := roleDim
	if r.turn.Status == rpc.StatusFailed {
		role = roleFailed
	}
	return sheet{format: document.FormatNotice, source: text, roles: []lineRole{role}}
}

var verdictRoles = map[string]lineRole{"flagged": roleWarning, "error": roleFailed}

func reviewSheet(review *state.Review) sheet {
	role, ok := verdictRoles[review.Verdict]
	if !ok {
		role = roleDim
	}
	return sheet{format: document.FormatNotice, source: review.Summary, roles: repeatRole(review.Summary, role)}
}

func planSheet(steps []rpc.TurnPlanStep) sheet {
	lines := make([]string, 0, len(steps))
	roles := make([]lineRole, 0, len(steps))
	for _, step := range steps {
		lines = append(lines, planWord(step.Status)+" · "+singleLine(step.Step))
		switch step.Status {
		case "inProgress":
			roles = append(roles, roleCurrent)
		case "completed":
			roles = append(roles, roleDim)
		default:
			roles = append(roles, roleText)
		}
	}
	return sheet{format: document.FormatNotice, source: strings.Join(lines, "\n"), roles: roles}
}

func childrenSheet(children []*childLink) sheet {
	lines := make([]string, 0, len(children))
	for _, c := range children {
		lines = append(lines, singleLine(c.title)+" · "+c.state)
	}
	return sheet{format: document.FormatNotice, source: strings.Join(lines, "\n")}
}

func clean(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	return strings.ToValidUTF8(s, "\uFFFD")
}

func (r *row) holdsShownOutput(s sheet) bool {
	return s.wait && s.source == "" && s.format == document.FormatCode && r.doc != nil && r.doc.Format() == s.format && r.doc.Source() != ""
}

func (r *row) refresh(st *document.State, wake func()) (fresh bool, changed bool) {
	s := r.sheet
	s.source = clean(s.source)
	if r.holdsShownOutput(s) {
		return false, false
	}
	if s.format == document.FormatReplica {
		return r.refreshReplica(st, s)
	}
	if r.doc == nil || r.doc.Format() != s.format || r.patchProjected != s.patchProjection || (!r.doc.Open() && s.open) {
		r.stopParse()
		doc, job, err := document.Build(document.Header{Identity: r.id, Format: s.format, Open: s.open, PatchProjection: s.patchProjection}, s.source, wake)
		if err != nil {
			return false, false
		}
		r.doc, r.parse = doc, job
		r.patchProjected = s.patchProjection
		return true, true
	}
	return r.refreshSheet(st, s, wake)
}

func (r *row) refreshReplica(st *document.State, s sheet) (fresh bool, changed bool) {
	if s.replica == nil {
		return false, false
	}
	base := r.replicaBase(replicaOf(s.replica), s.source != "")
	if base.unchanged {
		return false, false
	}
	doc, change, err := document.NewReplicaSource(document.Header{Identity: r.id, Format: document.FormatReplica, Open: !base.rep.Final}, base.prev, base.rep, s.source)
	if err != nil {
		return false, false
	}
	r.stopParse()
	if base.wholesale || base.prev == nil {
		r.doc = doc
		return true, true
	}
	if r.install(st, document.Parsed{Doc: doc, Change: change}) {
		return true, true
	}
	return false, true
}

type replicaBase struct {
	prev      *document.Document
	rep       document.Replica
	wholesale bool
	unchanged bool
}

func replicaOf(rep *state.DocumentReplica) document.Replica {
	return document.Replica{
		Generation: rep.Generation, DialectRevision: rep.DialectRevision,
		Revision: rep.Revision, Through: rep.Through, Final: rep.Final,
		Sealed: rep.Sealed, Tail: rep.Tail,
	}
}

func (r *row) replicaBase(rep document.Replica, hasSource bool) replicaBase {
	prev := r.replicaPrev()
	if prev == nil {
		return replicaBase{rep: rep}
	}
	typed, ok := prev.Typed()
	if !ok {
		return replicaBase{prev: prev, rep: rep}
	}
	if replicaUnchanged(typed, prev, rep, hasSource) {
		return replicaBase{prev: prev, rep: rep, unchanged: true}
	}
	if replicaWholesale(typed, rep) {
		return replicaBase{rep: rep, wholesale: true}
	}
	rep.Sealed = unchangedSealed(typed.Sealed, rep.Sealed)
	return replicaBase{prev: prev, rep: rep}
}

func (r *row) replicaPrev() *document.Document {
	if r.doc == nil || r.doc.Format() != document.FormatReplica || r.doc.Identity() != r.id {
		return nil
	}
	return r.doc
}

func replicaUnchanged(typed document.Replica, prev *document.Document, rep document.Replica, hasSource bool) bool {
	return typed.Revision == rep.Revision && typed.Through == rep.Through && hasSource == (prev.Source() != "")
}

func replicaWholesale(typed, rep document.Replica) bool {
	return typed.Final && typed.Revision != rep.Revision
}

func unchangedSealed(previous, sealed []marksani.Block) []marksani.Block {
	out := slices.Clone(sealed)
	for i, top := range out {
		for _, prior := range previous {
			if prior.ID == top.ID && !reflect.DeepEqual(prior, top) {
				out[i].ID = ""
				break
			}
		}
	}
	return out
}

func (r *row) refreshSheet(st *document.State, s sheet, wake func()) (fresh bool, changed bool) {
	for {
		res, pending := r.next(s, wake)
		if pending || res.Err != nil || res.Doc == nil {
			return false, changed
		}
		if r.install(st, res) {
			return true, true
		}
		changed = true
	}
}

func (r *row) next(s sheet, wake func()) (document.Parsed, bool) {
	if r.parse == nil {
		now, job := r.doc.Advance(s.source, s.open, wake)
		r.parse = job
		return now, false
	}
	res, done := r.parse.Result()
	if !done && !r.doc.InFrame(s.source, s.open) {
		return document.Parsed{}, true
	}
	current := r.parse.Base() == r.doc
	r.stopParse()
	if !done || !current {
		return r.next(s, wake)
	}
	return res, false
}

func (r *row) install(st *document.State, res document.Parsed) bool {
	if res.Change.Appended {
		last := r.doc.Len() - 1
		if buttons := r.sourceActions.code[last]; buttons != nil && last < res.Doc.Len() {
			buttons.extend(r.doc.Block(last), res.Doc.Block(last))
		}
	}
	r.doc = res.Doc
	return st.Publish(res.Change, res.Doc) != nil
}

func (r *row) stopParse() {
	if r.parse != nil {
		r.parse.Stop()
		r.parse = nil
	}
}

type bodyState struct {
	body   *body
	gen    uint64
	next   uint64
	total  uint64
	start  uint64
	full   bool
	failed bool
}

func (b *body) state() bodyState {
	return bodyState{body: b, gen: b.generation, next: b.next, total: b.total, start: b.start, full: b.full, failed: b.err != nil}
}

type prepInputs struct {
	revision    string
	field       string
	kind        Kind
	live        bool
	provisional bool
	pres        Presentation
	level       Level
	expanded    bool
	split       bool
	full        bool
	tail        weak.Pointer[byte]
	tailLen     int
	changes     weak.Pointer[rpc.FileChange]
	changesLen  int
	replicaRev  uint64
}

type prepState struct {
	inputs    prepInputs
	contents  []rpc.ContentReference
	bodies    []bodyState
	skippable bool
}

func replicaRevisionOf(rep *state.DocumentReplica) uint64 {
	if rep == nil {
		return 0
	}
	return rep.Revision
}

func (r *row) inputsFor(t *Transcript, p *pane) prepInputs {
	e := r.entry
	in := prepInputs{
		revision: e.Item.Header.ItemRevision, field: e.Item.Field, kind: e.Kind,
		live: e.Live(), provisional: e.Item.Provisional, pres: r.pres, level: t.level,
		expanded: rowExpanded(p, r), split: r.diffActions.split, full: r.diffActions.full,
		tailLen: len(e.Item.Tail), changesLen: len(e.Item.Changes), replicaRev: replicaRevisionOf(r.replica),
	}
	if len(e.Item.Tail) > 0 {
		in.tail = weak.Make(&e.Item.Tail[0])
	}
	if len(e.Item.Changes) > 0 {
		in.changes = weak.Make(&e.Item.Changes[0])
	}
	return in
}

func (r *row) snapshotBodies() []bodyState {
	out := make([]bodyState, 0, len(r.touched))
	for _, b := range r.touched {
		out = append(out, b.state())
	}
	return out
}

func (r *row) bodiesUnchanged() bool {
	if len(r.touched) != len(r.prep.bodies) {
		return false
	}
	for i, b := range r.touched {
		if b.state() != r.prep.bodies[i] {
			return false
		}
	}
	return true
}

func (r *row) eligible(expanded bool) bool {
	return r.synth == synthNone && r.entry.Item.Header.ItemRevision != "" && (!r.sheet.args || !expanded)
}

func (r *row) replicaFingerprint() string {
	fp := r.entry.Item.Header.ItemRevision
	for _, ref := range r.entry.Item.Header.Contents {
		if ref.Field == "text" {
			fp += "|" + ref.ContentID + "|" + ref.Digest + "|" + ref.Total
		}
	}
	if fp == "" {
		return r.entry.Item.Key.Item
	}
	return fp
}

func (t *Transcript) requestReplica(p *pane, r *row) {
	if !r.replicaRequestEligible() || t.env.Submit == nil {
		return
	}
	fp := r.replicaFingerprint()
	if r.replica != nil {
		t.refreshReplicaRequest(p, r, fp)
		return
	}
	t.fetchReplicaIfStale(p, r, fp)
}

func (r *row) replicaRequestEligible() bool {
	return r.synth == synthNone && r.entry.Kind == KindAssistant && r.entry.Item.Key.Item != ""
}

func (t *Transcript) refreshReplicaRequest(p *pane, r *row, fp string) {
	if r.replicaFor == "" {
		if !r.entry.Live() && !r.entry.Item.Provisional && !r.replica.Final {
			t.fetchReplicaIfStale(p, r, fp)
			return
		}
		r.replicaFor = fp
		return
	}
	if fp == "" || fp == r.replicaFor {
		return
	}
	r.replicaFor, r.docRequested, r.docFrame = fp, fp, p.frame
	t.env.Submit(state.FetchDocument{Thread: r.entry.Thread, Item: r.entry.Item.Key.Item})
}

func (t *Transcript) fetchReplicaIfStale(p *pane, r *row, fp string) {
	if r.docRequested == fp && p.frame <= r.docFrame+300 {
		return
	}
	r.docRequested, r.docFrame = fp, p.frame
	r.replicaFor = fp
	t.env.Submit(state.FetchDocument{Thread: r.entry.Thread, Item: r.entry.Item.Key.Item})
}

func (t *Transcript) prepareRow(p *pane, r *row) {
	t.requestReplica(p, r)
	in := r.inputsFor(t, p)
	contents := r.entry.Item.Header.Contents
	if r.current && r.prep.skippable && r.prep.inputs == in && slices.Equal(r.prep.contents, contents) && r.bodiesUnchanged() {
		for _, b := range r.touched {
			t.loader.touch(b)
		}
		return
	}
	r.current = false
	clear(r.touched)
	r.touched = r.touched[:0]
	r.sheet = t.sheetFor(p, r)
	r.prep = prepState{inputs: in, contents: slices.Clone(contents), bodies: r.snapshotBodies(), skippable: r.eligible(in.expanded)}
	if r.prep.skippable {
		t.eligiblePrepares++
	}
}

func (r *row) docShowsSheet() bool {
	if r.sheet.replica != nil {
		if r.doc == nil {
			return false
		}
		typed, ok := r.doc.Typed()
		return ok && typed.Revision == r.sheet.replica.Revision && typed.Through == r.sheet.replica.Through
	}
	return r.doc.Format() == r.sheet.format && r.doc.Open() == r.sheet.open &&
		r.patchProjected == r.sheet.patchProjection && (r.doc.Source() == clean(r.sheet.source) || r.holdsShownOutput(r.sheet))
}

func (r *row) settle() {
	r.current = r.prep.skippable && !r.sourceEvicted && r.parse == nil && r.doc != nil && !r.doc.Placeholder() &&
		r.docShowsSheet()
}
