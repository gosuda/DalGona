//go:build gui

package transcript

import (
	"context"
	"errors"
	"image"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/figure"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
	gmath "github.com/gosuda/marksani/math"
)

const factCacheLimit = 4096

var errResident = errors.New("transcript documents stay resident; nothing to page")

type factKey struct {
	thread   state.ThreadKey
	item     state.ItemKey
	revision string
	kind     string
}

type Transcript struct {
	deps                 Deps
	loader               *loader
	panes                map[state.ThreadKey]*pane
	bound                state.ThreadKey
	restoreReader        state.ThreadKey
	facts                map[factKey]facts
	geometry             *document.Cache[*document.RowLayout]
	level                Level
	focus                struct{ _ byte }
	jump                 form.Control
	review               *reviewer
	notice               string
	feedback             noticeViewport
	env                  shell.Env
	palette              theme.Palette
	ctrl                 control
	waiting              map[document.Identity]bool
	observed             map[document.Identity]callFact
	figures              map[document.Key]*figureState
	formulas             map[formulaKey]*gmath.Layout
	figureFetches        map[string]*figureFetch
	figurePixels         *figure.PixelLedger
	figureRecency        uint64
	figureResults        map[string]figureReply
	exports              exporter
	linkMu               sync.Mutex
	linkGen              uint64
	pendingImageCopy     *pendingImageCopy
	pendingSourceCopy    *pendingSourceCopy
	pendingSelectionCopy *pendingSelectionCopy
	linkPending          *linkResult
	figureClock          uint64
	pendingCopy          *pendingCopy
	find                 finder
	eligiblePrepares     int
}

func New(deps Deps) *Transcript {
	return &Transcript{
		deps:     deps,
		loader:   newLoader(),
		panes:    map[state.ThreadKey]*pane{},
		facts:    map[factKey]facts{},
		geometry: document.NewCache[*document.RowLayout](document.GeometryBudget),
		waiting:  map[document.Identity]bool{},
		observed: map[document.Identity]callFact{},
	}
}

func (t *Transcript) Close() {
	t.cancelImageCopy()
	t.releaseFigures()
	t.cancelSourceCopy()
	t.cancelSelectionCopy()
	t.exports.cancel()
	for _, p := range t.panes {
		for _, r := range p.rows {
			t.releaseImages(r)
			t.cancelHighlights(r)
			r.stopParse()
		}
	}
	clear(t.panes)
	t.linkMu.Lock()
	t.linkGen++
	t.linkPending = nil
	t.linkMu.Unlock()
	t.pendingCopy = nil
	if t.review != nil {
		t.review.cancelJobs()
		t.review.bridge.abort()
	}
	if t.loader != nil {
		t.releaseWindowSources()
	}
}

func (t *Transcript) FocusTag() event.Tag {
	if t.find.open && t.find.field != nil {
		return t.find.field.Tag()
	}
	return &t.focus
}

type rowPart struct {
	row  int
	span document.Span
}

type pane struct {
	key              state.ThreadKey
	scope            *document.Scope
	sel              *document.State
	vp               *document.Viewport
	rows             map[document.Identity]*row
	order            []*row
	expanded         map[document.Identity]bool
	folding          []document.Fold
	frame            uint64
	placed           []placed
	placedOffset     float64
	anchorOffset     float64
	accessible       []accessibleRow
	accessPages      map[accessRange]*accessPage
	accessReads      int
	accessNavigation accessNavigation
	accessGroup      accessRange
	focusLast        bool
	lastTag          struct{ _ byte }
	press            pressState
	goal             float32
	goalSet          bool
	revealCaret      bool
	diffJump         *diffJump
	spoken           turnAnnouncements
	loading          bool
	pxPerDp          float32
	heightPx         int
	scrolled         float64
	show             *rowPart
	pinTop           bool
	scrollbar        chrome.Scrollbar
	rail             turnRail
	wake             func()
}

func newPane(key state.ThreadKey) *pane {
	scope := document.NewScope(string(key.Endpoint), key.Thread)
	return &pane{
		key: key, scope: scope, sel: document.NewState(scope), vp: document.NewViewport(),
		rows: map[document.Identity]*row{}, expanded: map[document.Identity]bool{},
	}
}

func (t *Transcript) paneFor(key state.ThreadKey) *pane {
	p, ok := t.panes[key]
	if !ok {
		p = newPane(key)
		p.wake = t.deps.Wake
		t.panes[key] = p
	}
	return p
}

func (p *pane) followEnd() {
	p.vp.JumpToLatest()
	p.sel.Anchored = false
	p.scrolled, p.pinTop = 0, false
}

func (t *Transcript) factsOf(it state.ItemView) facts {
	key := factKey{thread: t.env.Thread, item: it.Key, revision: it.Header.ItemRevision, kind: it.Header.Type}
	if f, ok := t.facts[key]; ok && key.revision != "" {
		return f
	}
	if len(t.facts) >= factCacheLimit {
		clear(t.facts)
	}
	f := readFacts(it.Header)
	t.facts[key] = f
	return f
}

func (t *Transcript) verbosity(env shell.Env) Level {
	for _, ep := range env.View.Endpoints() {
		if ep.ID == env.Thread.Endpoint {
			return ParseLevel(ep.Verbosity)
		}
	}
	return LevelMedium
}

func (t *Transcript) RestoreReader(key state.ThreadKey) {
	t.restoreReader = key
}

func (t *Transcript) leaveReaderThread() {
	t.find.open, t.find.status = false, ""
	t.cancelImageCopy()
	t.releaseFigures()
	t.cancelSourceCopy()
	t.cancelSelectionCopy()
	if previous := t.panes[t.env.Thread]; previous != nil {
		if t.copyNeedsCachedRows(previous) {
			t.pendingCopy = nil
			t.notice = messages.ReaderCopyThreadChanged
		}
		previous.accessNavigation = accessNavigation{}
		previous.press = pressState{}
		previous.loading = false
	}
}

func reviewDocked(env shell.Env) bool { return env.Docked && env.InspectionWidth > 0 }

func (t *Transcript) readerCovered(env shell.Env) bool {
	return !reviewDocked(env) && (env.Modal || t.review.active())
}

func (t *Transcript) Layout(gtx layout.Context, env shell.Env) layout.Dimensions {
	if env.Thread != t.env.Thread {
		t.leaveReaderThread()
	}
	defer func() { t.env.View = nil }()
	t.env, t.palette = env, env.Theme.Palette()
	t.ctrl = control{shaper: env.Shaper, palette: t.palette, still: env.Still}
	t.loader.begin(env.View)
	t.level = t.verbosity(env)
	size := gtx.Constraints.Max
	defer clip.Rect{Max: size}.Push(gtx.Ops).Pop()
	tv, ok := env.View.Thread(env.Thread)
	var p *pane
	if ok {
		p = t.paneFor(env.Thread)
		t.trackResolved(tv)
		t.trackRequests(tv)
		if status, done := t.exports.take(); done {
			t.notice = status
		}
		t.drainLinks()
		t.announce(env, tv, p)
	}
	if !ok || (p.loading && len(tv.Turns) == 0) {
		t.layoutLoading(gtx, env, tv, p, size)
		return layout.Dimensions{Size: size}
	}
	t.layoutReader(gtx, env, tv, p, size)
	return layout.Dimensions{Size: size}
}

func inspectionWidth(env shell.Env, size image.Point) int {
	if !reviewDocked(env) {
		return 0
	}
	return min(env.InspectionWidth, size.X)
}

func readerContext(gtx layout.Context, size image.Point, inspW int) layout.Context {
	gtx.Constraints = layout.Exact(image.Pt(size.X-inspW, size.Y))
	return gtx
}

func (t *Transcript) layoutReviewPlaced(gtx layout.Context, env shell.Env, tv *state.ThreadView, size image.Point) {
	inspW := inspectionWidth(env, size)
	if inspW == 0 {
		t.layoutReview(gtx, env, tv)
		return
	}
	placed := gtx
	placed.Constraints = layout.Exact(image.Pt(inspW, size.Y))
	offset := op.Offset(image.Pt(size.X-inspW, 0)).Push(gtx.Ops)
	defer offset.Pop()
	t.layoutReview(placed, env, tv)
}

func (t *Transcript) layoutLoading(gtx layout.Context, env shell.Env, tv *state.ThreadView, p *pane, size image.Point) {
	defer t.drawFocusRing(gtx)
	event.Op(gtx.Ops, &t.focus)
	t.cancelImageCopy()
	t.releaseFigures()
	t.cancelSourceCopy()
	t.cancelSelectionCopy()
	if p != nil {
		if t.restoreReader != p.key {
			t.restoreReader = state.ThreadKey{}
		}
		t.layoutEmpty(readerContext(gtx, size, inspectionWidth(env, size)), tv)
	}
	t.layoutReviewPlaced(gtx, env, tv, size)
	t.trimSources(p)
	t.drainKeys(gtx)
}

func (t *Transcript) layoutReader(gtx layout.Context, env shell.Env, tv *state.ThreadView, p *pane, size image.Point) {
	readerGtx := readerContext(gtx, size, inspectionWidth(env, size))
	t.bindReaderPane(p)
	p.pxPerDp = max(gtx.Metric.PxPerDp, 0.01)
	p.frame++
	t.figureClock++
	rows := t.desired(tv, p, env.View)
	t.layoutInput(readerGtx, env, p)
	t.prepareSheets(p, rows)
	t.layoutTranscript(readerGtx, env, tv, p, rows)
	t.loader.pump(env.View, env.Submit)
	t.sweepFigures()
	t.layoutReviewPlaced(gtx, env, tv, size)
	t.settleCopy(gtx)
	if t.feedback.message != t.notice {
		gtx.Execute(op.InvalidateCmd{})
	}
	t.trimSources(p)
}

func (t *Transcript) bindReaderPane(p *pane) {
	if t.restoreReader != p.key && t.bound != p.key && !p.vp.Following() {
		p.followEnd()
	}
	t.restoreReader = state.ThreadKey{}
	t.bound = p.key
}

func (t *Transcript) drawFocusRing(gtx layout.Context) {
	if t.readerCovered(t.env) || !gtx.Focused(&t.focus) {
		return
	}
	width := chrome.Dp(gtx, theme.FocusWidth)
	inset := chrome.Dp(gtx, theme.FocusOffset)
	bounds := image.Rectangle{Max: gtx.Constraints.Max}.Inset(inset)
	chrome.StrokeRRect(gtx, t.palette.Text, bounds, chrome.OuterRadius(chrome.Dp(gtx, theme.RadiusEdit), width/2), width)
}

func (t *Transcript) layoutInput(gtx layout.Context, env shell.Env, p *pane) {
	if t.readerCovered(env) {
		return
	}
	if env.FindRequested {
		t.OpenFind()
	}
	t.handleKeys(gtx, env, p)
	t.pointerFor(gtx, p, &t.focus)
}

func (t *Transcript) layoutTranscript(gtx layout.Context, env shell.Env, tv *state.ThreadView, p *pane, rows []*row) {
	covered := t.readerCovered(env)
	if covered {
		p.press = pressState{}
		gtx = access.Hide(gtx.Disabled())
	}
	keepMatch := !covered && p.scrolled == 0
	p.prepareRows(rows)
	t.finishSourceCopy(gtx, p)
	t.finishSelectionCopy(gtx)
	viewport, jump := t.layoutJump(gtx, p)
	room, noticeCall := t.layoutNotice(gtx, viewport)
	gtx.Constraints = layout.Exact(room)
	top := 0
	if !covered {
		top = t.layoutFind(gtx, env, p)
	}
	gtx.Constraints = layout.Exact(gtx.Constraints.Max.Sub(image.Pt(0, top)))
	if keepMatch && gtx.Constraints.Max.Y < p.heightPx && t.find.selected(p) {
		p.fitMatch(gtx.Constraints.Max.Y)
	}
	offset := op.Offset(image.Pt(0, top)).Push(gtx.Ops)
	t.reader(gtx, env, tv, p)
	offset.Pop()
	if room.Y != viewport.Y {
		chrome.Place(gtx, image.Pt(0, room.Y), noticeCall)
	}
	jump.Add(gtx.Ops)
	t.finishImageCopy(p)
}

func (t *Transcript) reader(gtx layout.Context, env shell.Env, tv *state.ThreadView, p *pane) {
	defer t.drawFocusRing(gtx)
	defer clip.Rect{Max: gtx.Constraints.Max}.Push(gtx.Ops).Pop()
	event.Op(gtx.Ops, &t.focus)
	t.semanticPane(gtx, env, p)
	if gtx.Enabled() {
		p.pruneSourceRanges()
		t.olderOnTop(env, tv, p)
	}
	if len(p.order) == 0 {
		t.layoutEmpty(gtx, tv)
	}
	if gtx.Enabled() {
		t.layoutTurnRail(gtx, env, p)
		t.layoutScrollbar(gtx, p)
	}
}

func (t *Transcript) layoutScrollbar(gtx layout.Context, p *pane) {
	size := gtx.Constraints.Max
	if size.Y <= 0 || p.pxPerDp <= 0 {
		return
	}
	total := p.vp.Total()
	viewH := float64(size.Y) / float64(p.pxPerDp)
	if total <= viewH || viewH <= 0 {
		return
	}
	start := float32(p.vp.Offset() / total)
	end := float32((p.vp.Offset() + viewH) / total)
	barGtx := gtx
	barGtx.Constraints = layout.Constraints{Max: size}
	var delta float32
	call, dims := chrome.Record(barGtx, func(gtx layout.Context) layout.Dimensions {
		var d layout.Dimensions
		d, delta = p.scrollbar.Layout(gtx, t.palette, start, end)
		return d
	})
	chrome.Place(gtx, image.Pt(max(0, size.X-dims.Size.X), 0), call)
	if delta != 0 {
		p.scrolled += float64(delta) * total
		gtx.Execute(op.InvalidateCmd{})
	}
}

func (t *Transcript) drainKeys(gtx layout.Context) {
	for {
		if _, ok := gtx.Event(key.FocusFilter{Target: &t.focus}); !ok {
			return
		}
	}
}

func (p *pane) reconcile(rows []*row) bool {
	rebuild := len(rows) != len(p.order)
	for i := 0; !rebuild && i < len(rows); i++ {
		rebuild = rows[i] != p.order[i]
	}
	changed := rebuild
	for _, r := range rows {
		if r.current {
			continue
		}
		fresh, updated := r.refresh(p.sel, p.wake)
		rebuild = rebuild || fresh
		changed = changed || updated
		r.settle()
	}
	if rebuild {
		p.rebuild(rows)
	}
	return changed
}

func (p *pane) rebuild(rows []*row) {
	scope := document.NewScope(string(p.key.Endpoint), p.key.Thread)
	kept := make([]*row, 0, len(rows))
	for _, r := range rows {
		if r.doc == nil {
			continue
		}
		if _, err := scope.Put(r.doc); err == nil {
			kept = append(kept, r)
		}
	}
	next := document.NewState(scope)
	carryFolds(p.scope, next, p.vp, kept)
	p.carrySelection(next)
	p.scope, p.sel, p.order = scope, next, kept
}

func (p *pane) carrySelection(next *document.State) {
	scope := next.Scope
	next.Pending = p.sel.Pending
	anchor := p.sel.Selection.Anchor.Document
	focus := p.sel.Selection.Focus.Document
	_, anchorPresent := scope.Index(anchor)
	_, focusPresent := scope.Index(focus)
	if p.sel.Selected && anchorPresent && focusPresent {
		next.Selection, next.Selected = p.sel.Selection, true
	}
	if _, present := scope.Index(p.sel.Anchor.Position.Document); p.sel.Anchored && present {
		next.Anchor, next.Anchored = p.sel.Anchor, true
	}
}

func (p *pane) estimate(ref document.RowRef, scope *document.Scope) float32 {
	perLine := float32(theme.SizeBody) * theme.LeadingBody
	lines := float32(1)
	spacing := float32(0)
	if b, ok := estimateBlock(ref, scope); ok {
		if b.Kind == document.KindTable {
			perLine += 2 * float32(theme.TableCellPadY)
		}
		lines = estimateLines(ref, b)
		spacing = estimateSpacing(ref, b)
	}
	h := perLine*lines + spacing
	if ref.Block <= 0 && ref.Row == 0 {
		h += float32(theme.Space6 + theme.MetaHeight)
	}
	return h
}

func estimateBlock(ref document.RowRef, scope *document.Scope) (document.Block, bool) {
	if scope == nil || ref.Entry < 0 || ref.Entry >= scope.Len() || ref.Block < 0 {
		return document.Block{}, false
	}
	doc, ok := scope.Loaded(ref.Entry)
	if !ok || ref.Block >= doc.Len() {
		return document.Block{}, false
	}
	return doc.Block(ref.Block), true
}

func estimateLines(ref document.RowRef, b document.Block) float32 {
	if ref.Row < 0 || ref.Row >= len(b.Rows) {
		return 1
	}
	span := b.Rows[ref.Row]
	if span.Start < 0 || span.End < span.Start || span.End > len(b.Projection.Text) {
		return 1
	}
	if n := strings.Count(b.Projection.Text[span.Start:span.End], "\n"); n > 0 {
		return float32(n)
	}
	return 1
}

func estimateSpacing(ref document.RowRef, b document.Block) float32 {
	if ref.Row != 0 || ref.Block <= 0 {
		return 0
	}
	switch {
	case b.Kind == document.KindHeading && b.Level <= 2:
		return float32(theme.Space4)
	case b.Kind == document.KindHeading, b.Kind == document.KindCode, b.Kind == document.KindTable:
		return float32(theme.Space3)
	default:
		return float32(theme.Space2)
	}
}

func zeroTop(int, document.Position) float32 { return 0 }

func (p *pane) captureAnchor() {
	if p.vp.Following() || p.vp.Rows() == 0 {
		return
	}
	if p.sel.Anchored && p.anchorOffset == p.vp.Offset() {
		return
	}
	if anchor, ok := p.topAnchor(); ok {
		p.sel.Anchor, p.sel.Anchored = anchor, true
		p.anchorOffset = p.vp.Offset()
		return
	}
	p.captureFallbackAnchor()
}

func (p *pane) captureFallbackAnchor() {
	i := p.vp.RowAt(p.vp.Offset())
	ref := p.vp.Row(i)
	pos := p.scope.Edge(ref.Entry, false)
	if doc, ok := p.scope.Loaded(ref.Entry); ok && ref.Block >= 0 && ref.Block < doc.Len() {
		if at, err := doc.At(ref.Block, doc.Block(ref.Block).Rows[ref.Row].Start, document.After); err == nil {
			pos = at
		}
	}
	p.sel.Anchor, p.sel.Anchored = p.vp.Capture(i, pos, 0), true
	p.anchorOffset = p.vp.Offset()
}

func (p *pane) topAnchor() (document.Anchor, bool) {
	if p.pxPerDp <= 0 || len(p.placed) == 0 {
		return document.Anchor{}, false
	}
	y := float32((p.vp.Offset() - p.placedOffset) * float64(p.pxPerDp))
	pl, into, ok := p.placedCovering(y)
	if !ok {
		return document.Anchor{}, false
	}
	return p.anchorAtTopEdge(pl, into)
}

func (p *pane) placedCovering(y float32) (placed, float32, bool) {
	for _, pl := range p.placed {
		if into, ok := pl.textOffsetAt(y); ok {
			return pl, into, true
		}
	}
	return placed{}, 0, false
}

func (pl placed) textOffsetAt(y float32) (float32, bool) {
	if pl.split != nil || pl.row == nil || pl.row.doc == nil {
		return 0, false
	}
	f := pl.flow()
	if f == nil || len(f.Lines) == 0 {
		return 0, false
	}
	top := float32(pl.y + pl.text.Y)
	if y < top || y >= top+float32(pl.size().Y) {
		return 0, false
	}
	return y - top, true
}

func (p *pane) anchorAtTopEdge(pl placed, into float32) (document.Anchor, bool) {
	f := pl.flow()
	line := f.Lines[len(f.Lines)-1]
	for _, l := range f.Lines {
		if into < l.Bottom {
			line = l
			break
		}
	}
	pos, err := pl.row.doc.At(pl.block, line.Text.Start, document.After)
	if err != nil {
		return document.Anchor{}, false
	}
	row, ok := p.vp.Locate(p.scope, pos)
	if !ok || p.vp.Row(row).Hidden > 0 {
		return document.Anchor{}, false
	}
	_, top, _ := caretPixels(f, line.Text.Start, document.After)
	return p.vp.Capture(row, pos, p.caretTop(float32(top))), true
}

func (p *pane) caretTop(top float32) float32 {
	if p.pxPerDp <= 0 {
		return 0
	}
	return top / p.pxPerDp
}

type laid struct {
	call op.CallOp
	info placed
}

type placed struct {
	index     int
	ref       document.RowRef
	row       *row
	y         int
	last      bool
	height    int
	text      image.Point
	layout    *document.RowLayout
	split     *splitLayout
	scroll    *hscroll
	scrollX   int
	clipLeft  int
	clipWidth int
	block     int
	focusTags []event.Tag
}

func (pl placed) size() image.Point {
	if pl.split != nil {
		return image.Pt(pl.split.width, pl.split.height)
	}
	if pl.layout == nil {
		return image.Point{}
	}
	size := pl.layout.Size()
	if pl.clipWidth > 0 {
		size.X = pl.clipWidth
	}
	return size
}

func (pl placed) flow() *document.Flow {
	if pl.split != nil {
		return pl.split.flow()
	}
	if pl.layout == nil {
		return nil
	}
	return &pl.layout.Flow
}

func (pl placed) content(local f32.Point) f32.Point {
	if pl.clipWidth > 0 {
		local.X = min(max(local.X, float32(pl.clipLeft)), float32(pl.clipWidth)) + float32(pl.scrollX)
	}
	return local
}

func (pl placed) visible(r image.Rectangle) image.Rectangle {
	if pl.clipWidth > 0 {
		r = r.Sub(image.Pt(pl.scrollX, 0))
		r.Min.X = min(max(r.Min.X, pl.clipLeft), pl.clipWidth)
		r.Max.X = min(max(r.Max.X, pl.clipLeft), pl.clipWidth)
	}
	return r
}

func (pl placed) hit(local f32.Point) (document.Position, bool) {
	var offset int
	var affinity document.Affinity
	if pl.split != nil {
		offset, affinity = pl.split.hit(local)
	} else {
		offset, affinity = pl.layout.Hit(pl.content(local))
	}
	pos, err := pl.row.doc.At(pl.block, offset, affinity)
	return pos, err == nil
}

func (p *pane) prepareRows(rows []*row) {
	if p.scrolled != 0 {
		p.vp.ScrollBy(p.scrolled)
		p.scrolled, p.pinTop = 0, false
	}
	p.captureAnchor()
	folded := p.applyFolds()
	if p.reconcile(rows) || folded || p.vp.Rows() == 0 {
		p.vp.Sync(p.scope, p.estimate)
		clear(p.accessible)
		p.accessible = p.accessible[:0]
	}
}

func (t *Transcript) layoutRows(gtx layout.Context, env shell.Env, p *pane) {
	p.heightPx = gtx.Constraints.Max.Y
	p.vp.Resize(float64(p.heightPx) / float64(p.pxPerDp))
	target := p.diffTarget()
	p.restore(target, p.placedTops())
	t.scrollDrag(gtx, p)
	if p.revealCaret {
		t.scrollCaret(gtx, env, p, nil)
	}
	if len(p.order) == 0 {
		p.placed = p.placed[:0]
		return
	}
	done := t.measure(gtx, env, p, target)
	if p.show != nil {
		t.showPart(gtx, env, p, done, *p.show)
		p.show = nil
	}
	t.paint(gtx, p, done)
	t.selectDragEdge(gtx, p)
	p.revealCaret = false
	t.registerRows(gtx, p)
}

func (t *Transcript) measure(gtx layout.Context, env shell.Env, p *pane, target int) map[int]laid {
	done := map[int]laid{}
	exact := false
	for range 3 {
		top := p.vp.Offset()
		remeasured := t.measureRows(gtx, env, p, done, target)
		if remeasured || !exact {
			p.restore(target, func(row int, pos document.Position) float32 { return p.lineTopIn(done, row, pos) })
			exact = true
		}
		if p.revealCaret {
			if s := t.scrollCaret(gtx, env, p, done); s != nil && t.recordScrolled(gtx, env, p, done, s) {
				remeasured = true
			}
		}
		if !remeasured && top == p.vp.Offset() {
			break
		}
	}
	return done
}

func (t *Transcript) measureRows(gtx layout.Context, env shell.Env, p *pane, done map[int]laid, target int) bool {
	anchorMeasured := t.measureAnchor(gtx, env, p, done, target)
	windowMeasured := t.measureWindow(gtx, env, p, done)
	return windowMeasured || anchorMeasured
}

func (t *Transcript) measureAnchor(gtx layout.Context, env shell.Env, p *pane, done map[int]laid, target int) bool {
	if target >= 0 || !p.sel.Anchored {
		return false
	}
	row, ok := p.vp.Locate(p.scope, p.sel.Anchor.Position)
	if !ok {
		return false
	}
	if _, measured := done[row]; measured {
		return false
	}
	return t.recordRow(gtx, env, p, done, row)
}

func (t *Transcript) measureWindow(gtx layout.Context, env shell.Env, p *pane, done map[int]laid) bool {
	first, last := p.vp.Window()
	remeasured := false
	for i := first; i < last; i++ {
		if _, ok := done[i]; ok {
			continue
		}
		if t.recordRow(gtx, env, p, done, i) {
			remeasured = true
		}
	}
	return remeasured
}

func (t *Transcript) recordRow(gtx layout.Context, env shell.Env, p *pane, done map[int]laid, i int) bool {
	macro := op.Record(gtx.Ops)
	info := t.layoutRow(gtx, env, p, i)
	done[i] = laid{call: macro.Stop(), info: info}
	height := float32(info.height) / p.pxPerDp
	if height == p.vp.Height(i) {
		return false
	}
	p.vp.Measure(i, height)
	return true
}

func (t *Transcript) recordScrolled(gtx layout.Context, env shell.Env, p *pane, done map[int]laid, s *hscroll) bool {
	remeasured := false
	for _, i := range slices.Sorted(maps.Keys(done)) {
		if done[i].info.scroll == s && t.recordRow(gtx, env, p, done, i) {
			remeasured = true
		}
	}
	return remeasured
}

func (t *Transcript) showPart(gtx layout.Context, env shell.Env, p *pane, done map[int]laid, part rowPart) {
	l, ok := done[part.row]
	if !ok || l.info.scroll == nil || l.info.flow() == nil {
		return
	}
	flow, s := l.info.flow(), l.info.scroll
	before := s.scrollX
	end, _, _ := flow.Caret(part.span.End, document.Before)
	p.revealX(part.row, end+flow.Inset, flow)
	start, _, _ := flow.Caret(part.span.Start, document.After)
	p.revealX(part.row, start+flow.Inset, flow)
	if s.scrollX != before {
		t.recordScrolled(gtx, env, p, done, s)
	}
}

func (p *pane) restore(target int, tops func(int, document.Position) float32) {
	if target >= 0 {
		p.vp.ScrollBy(p.vp.RowTop(target) - p.vp.Offset())
		p.pinTop = target == 0
		p.captureAnchor()
		return
	}
	if tops == nil {
		tops = zeroTop
	}
	p.vp.Restore(p.scope, p.sel.Anchor, tops)
	if p.pinTop {
		p.vp.ScrollBy(-p.vp.Total())
	}
	if p.sel.Anchored {
		p.anchorOffset = p.vp.Offset()
	}
}

func (p *pane) lineTopIn(done map[int]laid, row int, pos document.Position) float32 {
	l, ok := done[row]
	if !ok {
		return 0
	}
	s, ok := p.resolve(pos)
	if !ok {
		return 0
	}
	f := l.info.flow()
	if f == nil {
		return 0
	}
	_, top, _ := caretPixels(f, s.text, pos.Affinity)
	return p.caretTop(float32(top))
}

func (p *pane) placedTops() func(int, document.Position) float32 {
	return p.placedTop
}

func (p *pane) placedTop(row int, pos document.Position) float32 {
	if row < 0 || row >= p.vp.Rows() || p.pxPerDp <= 0 {
		return 0
	}
	s, ok := p.resolve(pos)
	if !ok {
		return 0
	}
	doc, ok := p.scope.Loaded(s.entry)
	if !ok {
		return 0
	}
	ref := p.vp.Row(row)
	for _, pl := range p.placed {
		if !pl.matchesRow(doc, ref) {
			continue
		}
		if f := pl.flow(); f != nil {
			_, top, _ := caretPixels(f, s.text, pos.Affinity)
			return p.caretTop(float32(top))
		}
		return 0
	}
	return 0
}

func (pl placed) matchesRow(doc *document.Document, ref document.RowRef) bool {
	return pl.split == nil && pl.row != nil && pl.row.doc == doc && ref.Block == pl.ref.Block && ref.Row == pl.ref.Row
}

func (t *Transcript) paint(gtx layout.Context, p *pane, done map[int]laid) {
	p.placed = p.placed[:0]
	p.placedOffset = p.vp.Offset()
	first, last := p.vp.Window()
	next, y := -1, 0
	for i := first; i < last; i++ {
		l, ok := done[i]
		if !ok {
			continue
		}
		if i != next {
			y = int(math.Floor((p.vp.RowTop(i)-p.vp.Offset())*float64(p.pxPerDp) + 0.5))
		}
		stack := op.Offset(image.Pt(0, y)).Push(gtx.Ops)
		l.call.Add(gtx.Ops)
		stack.Pop()
		l.info.y = y
		p.placed = append(p.placed, l.info)
		next = i + 1
		y += l.info.height
	}
	if p.focusLast {
		if _, ok := done[p.vp.Rows()-1]; ok {
			gtx.Execute(key.FocusCmd{Tag: &p.lastTag})
			p.focusLast = false
		}
	}
}

func (t *Transcript) olderOnTop(env shell.Env, tv *state.ThreadView, p *pane) {
	if tv.HistoryComplete || tv.LoadingOlder || p.vp.Offset() > 0 || len(tv.Turns) == 0 {
		return
	}
	env.Submit(state.LoadOlder{Thread: tv.Key})
}

func (t *Transcript) layoutEmpty(gtx layout.Context, tv *state.ThreadView) {
	text := "Start with the outcome: describe the task, the constraints, and what the agent should verify."
	if tv.Opening || !tv.HistoryComplete {
		text = "Loading transcript"
	}
	x, width := readingColumn(gtx)
	inner := chrome.Dp(gtx, theme.Space3)
	defer op.Offset(image.Pt(x+inner, chrome.Dp(gtx, theme.Space4))).Push(gtx.Ops).Pop()
	gtx.Constraints = layout.Constraints{Max: image.Pt(max(1, min(width-2*inner, gtx.Sp(unit.Sp(proseLineEm*theme.SizeBody)))), gtx.Constraints.Max.Y)}
	chrome.DrawText(gtx, t.env.Shaper, prose(t.palette.Dim), text)
}

func (t *Transcript) layoutJump(gtx layout.Context, p *pane) (image.Point, op.CallOp) {
	size := gtx.Constraints.Max
	if p.vp.Following() {
		return size, op.CallOp{}
	}
	if t.jump.Clicked(gtx) {
		p.followEnd()
		p.focusLast = true
		return size, op.CallOp{}
	}
	name := messages.ReaderJumpLatest(p.vp.Unseen())
	gap := chrome.FocusOutset(gtx)
	gtx.Constraints = layout.Constraints{Max: image.Pt(max(0, size.X-2*gap), size.Y)}
	call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
		return t.ctrl.button(gtx, &t.jump, name, false)
	})
	top := max(0, size.Y-dims.Size.Y-chrome.Dp(gtx, theme.Space2))
	placement := op.Record(gtx.Ops)
	chrome.Place(gtx, image.Pt((size.X-dims.Size.X)/2, top), call)
	return image.Pt(size.X, max(0, top-gap)), placement.Stop()
}

func (t *Transcript) copySelection(gtx layout.Context, p *pane) {
	if !p.sel.Selected || p.sel.Selection.Collapsed() {
		return
	}
	if t.review.active() && t.review.running("copy") {
		return
	}
	t.cancelSourceCopy()
	t.cancelSelectionCopy()
	if t.copySpilledSelection(gtx, p) {
		return
	}
	if t.copyComplete(p, p.sel.Selection) {
		t.writeCopy(p, p.sel.Selection)
		return
	}
	if !t.armCopy(p, p.sel.Selection) {
		t.pendingCopy = nil
		t.notice = "Copy failed: the selection is not fully loaded; open Full text to copy it all."
		return
	}
	t.pendingCopy = &pendingCopy{pane: p, all: coversAll(p, p.sel.Selection)}
	t.notice = "Loading the full selection for copy."
}

func coversAll(p *pane, sel document.Selection) bool {
	n := p.scope.Len()
	if n == 0 {
		return false
	}
	head := p.scope.Edge(0, false)
	tail := p.scope.Edge(n-1, true)
	return covers(head, tail, sel) || covers(tail, head, sel)
}

func covers(a, b document.Position, sel document.Selection) bool {
	return a.Document == sel.Anchor.Document && a.Offset == sel.Anchor.Offset &&
		b.Document == sel.Focus.Document && b.Offset == sel.Focus.Offset
}

type pendingCopy struct {
	pane *pane
	all  bool
}

func (t *Transcript) copyBacking(p *pane, sel document.Selection) ([]*body, []*viewField, bool) {
	a, ok := p.scope.Index(sel.Anchor.Document)
	if !ok {
		return nil, nil, false
	}
	b, ok := p.scope.Index(sel.Focus.Document)
	if !ok {
		return nil, nil, false
	}
	var bodies []*body
	var fields []*viewField
	for i := min(a, b); i <= max(a, b); i++ {
		id := p.scope.Ref(i).Header.Identity
		r, ok := p.rows[id]
		if !ok {
			return nil, nil, false
		}
		if r.field != nil {
			fields = append(fields, r.field)
			continue
		}
		bodies = append(bodies, r.sheet.sources...)
	}
	return bodies, fields, true
}

func (t *Transcript) copyComplete(p *pane, sel document.Selection) bool {
	bodies, fields, ok := t.copyBacking(p, sel)
	if !ok {
		return false
	}
	for _, b := range bodies {
		if !b.complete() || b.start != 0 {
			return false
		}
	}
	for _, f := range fields {
		if !f.complete() || f.base != 0 {
			return false
		}
	}
	return true
}

func (t *Transcript) armCopy(p *pane, sel document.Selection) bool {
	bodies, fields, ok := t.copyBacking(p, sel)
	if !ok {
		return false
	}
	for _, b := range bodies {
		switch {
		case b.err != nil:
			t.loader.retry(b, t.env.Submit)
		case !b.complete() || b.start != 0:
			t.loader.promote(b)
		}
	}
	for _, f := range fields {
		if f.base != 0 {
			f.reset()
		}
		f.pull = !f.complete()
	}
	return true
}

func (t *Transcript) copyFailed(p *pane, sel document.Selection) bool {
	bodies, fields, ok := t.copyBacking(p, sel)
	if !ok {
		return true
	}
	for _, b := range bodies {
		if b.err != nil {
			return true
		}
	}
	for _, f := range fields {
		if f.err != nil {
			return true
		}
	}
	return false
}

func (t *Transcript) settleCopy(gtx layout.Context) {
	pc := t.pendingCopy
	if pc == nil {
		return
	}
	if t.review != nil && t.review.spill == pc.pane {
		return
	}
	p := pc.pane
	sel, ok := t.parkedSelection(p, pc)
	if !ok {
		t.pendingCopy = nil
		return
	}
	if !t.copyComplete(p, sel) {
		if t.copyFailed(p, sel) {
			t.pendingCopy = nil
			t.notice = "Copy failed: the selection is not fully loaded; open Full text to copy it all."
		}
		return
	}
	if t.sheetWaiting(p, sel) {
		return
	}
	t.pendingCopy = nil
	t.writeCopy(p, sel)
}

func (t *Transcript) sheetWaiting(p *pane, sel document.Selection) bool {
	a, ok := p.scope.Index(sel.Anchor.Document)
	if !ok {
		return false
	}
	b, ok := p.scope.Index(sel.Focus.Document)
	if !ok {
		return false
	}
	for i := min(a, b); i <= max(a, b); i++ {
		if r, ok := p.rows[p.scope.Ref(i).Header.Identity]; ok && r.sheet.wait {
			return true
		}
	}
	return false
}

func (t *Transcript) parkedSelection(p *pane, pc *pendingCopy) (document.Selection, bool) {
	if !p.sel.Selected {
		return document.Selection{}, false
	}
	if !pc.all {
		if p.sel.Selection.Collapsed() {
			return document.Selection{}, false
		}
		return p.sel.Selection, true
	}
	if all, err := p.scope.All(); err == nil {
		return all, true
	}
	if p.sel.Selection.Collapsed() {
		return document.Selection{}, false
	}
	return p.sel.Selection, true
}

type residentPager struct{}

func (residentPager) Page(context.Context, document.Ref, int, int) (string, error) {
	return "", errResident
}

func (t *Transcript) openLatest(gtx layout.Context, p *pane) {
	if t.review.active() {
		return
	}
	for _, r := range slices.Backward(p.order) {
		if r.synth == synthNone && !r.entry.Live() && !r.entry.privateAsk() {
			t.openReview(gtx, r, &t.focus)
			return
		}
	}
}

func (p *pane) diffTarget() int {
	jump := p.diffJump
	p.diffJump = nil
	if jump == nil || jump.row.doc == nil {
		return -1
	}
	r := jump.row
	point := jump.point
	at := r.diffOffset(point)
	if at < 0 {
		return -1
	}
	pos, err := r.doc.Position(at, document.After)
	if err != nil {
		return -1
	}
	if point.hunk != 0 {
		p.unfold(r, pos)
	}
	if row, ok := p.vp.Locate(p.scope, pos); ok {
		return row
	}
	return -1
}

func (r *row) diffOffset(point diffPoint) int {
	if point.hunk == 0 && point.file >= 0 && point.file < len(r.sheet.diffFiles) {
		return r.sheet.diffLines[r.sheet.diffFiles[point.file]].start
	}
	for _, line := range r.sheet.diffHunks {
		d := r.sheet.diffLines[line]
		if d.file == point.file && d.hunk == point.hunk {
			return d.start
		}
	}
	return -1
}

func (p *pane) unfold(r *row, pos document.Position) {
	s, ok := p.resolve(pos)
	if !ok {
		return
	}
	changed := false
	for _, fold := range r.doc.Folds() {
		if fold.Blocks.Start <= s.block && s.block < fold.Blocks.End && p.scope.Folded(fold.Key) {
			p.sel.ToggleFold(p.vp, fold)
			changed = true
		}
	}
	if changed {
		p.vp.Sync(p.scope, p.estimate)
		clear(p.accessible)
		p.accessible = p.accessible[:0]
	}
}
