//go:build gui

package transcript

import (
	"context"
	"image"
	"slices"
	"sync"

	giofont "gioui.org/font"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/editor"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/panel"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type job struct {
	cancel context.CancelFunc
	name   string
	gen    uint64
}

type reviewer struct {
	t              *Transcript
	opened         bool
	suspended      *reviewer
	returning      bool
	source         state.ItemKey
	revision       string
	feedback       noticeViewport
	opener         event.Tag
	mount          *reviewMount
	thread         state.ThreadKey
	link           any
	fields         []*viewField
	pane           *pane
	focus          struct{ _ byte }
	bridge         bridge
	host           panel.Frame
	close          form.Control
	copyAll        form.Control
	export         form.Control
	search         form.Control
	find           *editor.Editor
	findInput      *platform.EditorInput
	tags           []event.Tag
	lastFocus      event.Tag
	nextRequestTag event.Tag
	awaitFocus     bool
	focusTries     int
	refocus        bool
	mu             sync.Mutex
	jobs           []*job
	gen            uint64
	status         string
	copied         *reviewCopy
	spill          *pane
	copyErr        error
	match          *matchSpot
}

type reviewMount struct {
	target   *row
	revision string
	frame    uint64
}

type matchSpot struct {
	field  int
	offset uint64
	length int
}

func (t *Transcript) newReviewer() *reviewer {
	return &reviewer{t: t, bridge: bridge{wake: t.deps.Wake}}
}

func (r *reviewer) active() bool { return r != nil && r.opened }

func (r *reviewer) hasPendingReads() bool {
	return r.pane.accessReads != 0 || slices.ContainsFunc(r.fields, (*viewField).reading)
}

func (t *Transcript) ReviewBusy() bool {
	r := t.review
	if t.pendingCopy != nil || t.pendingSelectionCopy != nil || r.busy() || (r != nil && r.spill != nil) {
		return true
	}
	return r.active() && (r.mount != nil || r.find.Composing() || r.hasPendingReads())
}

func (r *reviewer) protected() bool {
	return r.suspended != nil || r.t.ReviewBusy()
}

func (t *Transcript) SuspendReview() bool {
	r := t.review
	if !r.active() || r.protected() {
		return false
	}
	l := t.loader
	l.holdMu.Lock()
	for _, f := range r.fields {
		l.suspendedBytes += cap(f.data) + len(f.suffix)
	}
	l.holdMu.Unlock()
	r.opened = false
	r.pane.captureAnchor()
	t.cancelReviewHighlights(r.pane)
	r.pane.press = pressState{}
	t.review = t.newReviewer()
	t.review.suspended = r
	return true
}

func (t *Transcript) cancelReviewHighlights(p *pane) {
	for _, row := range p.rows {
		t.cancelHighlights(row)
	}
}

func (t *Transcript) ForgetReview() {
	if t.review != nil && t.review.suspended != nil {
		t.review.suspended = nil
		t.loader.holdMu.Lock()
		t.loader.suspendedBytes = 0
		t.loader.holdMu.Unlock()
	}
}

func (t *Transcript) ResumeReview(key state.ThreadKey) {
	current := t.review
	if current == nil || current.suspended == nil {
		return
	}
	if current.active() || t.ReviewBusy() {
		return
	}
	r := current.suspended
	t.ForgetReview()
	if key != r.thread {
		t.notice = errRecordedSourceChanged.Error()
		return
	}
	r.opened, r.returning, r.awaitFocus, r.focusTries = true, true, false, 0
	t.review = r
}

func (f *viewField) reading() bool {
	return f.err == nil && !f.complete() && (f.asked != 0 || f.pull)
}

func (f *viewField) matchesSource(item state.ItemView) bool {
	if f.live.size != 0 && !f.live.matches(item) {
		return false
	}
	return f.ref.ContentID == "" || slices.Contains(item.Header.Contents, f.ref)
}

func (r *reviewer) validReturn(tv *state.ThreadView, thread state.ThreadKey) bool {
	if tv == nil || thread != r.thread || tv.Link != r.link {
		return false
	}
	item, ok := sourceItem(tv, r.source)
	if !ok || item.Header.ItemRevision != r.revision {
		return false
	}
	for _, f := range r.fields {
		if !f.matchesSource(item) {
			return false
		}
	}
	return true
}

func (r *reviewer) busy() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.jobs) > 0 || r.copied != nil || r.copyErr != nil || r.bridge.waiting()
}

func (t *Transcript) openReview(gtx layout.Context, target *row, opener event.Tag) {
	if target.entry.privateAsk() || (t.review.active() && t.review.protected()) {
		return
	}
	source := platform.NewEditorInput()
	find, err := editor.New(textinput.Policy{
		Lines: textinput.SingleLine,
		Limit: textinput.Limit{Unit: textinput.Bytes, Max: document.PageBytes},
	}, textinput.Draft{}, source)
	if err != nil {
		t.notice = messages.ReaderFullTextOpenFailed(err.Error())
		return
	}
	if t.review == nil {
		t.review = t.newReviewer()
	}
	r := t.review
	r.cancelJobs()
	if r.spill != nil {
		t.pendingCopy = nil
	}
	r.mu.Lock()
	r.match, r.status = nil, ""
	r.mu.Unlock()
	if ctl, ok := opener.(*form.Control); ok {
		opener = ctl.Tag()
	}
	r.opened, r.opener, r.thread = true, opener, target.entry.Thread
	r.source, r.revision = target.entry.Item.Key, target.entry.Item.Header.ItemRevision
	r.returning = false
	r.spill = nil
	r.find, r.findInput = find, source
	r.refocus, r.awaitFocus, r.lastFocus, r.focusTries = false, false, nil, 0
	r.pane = newPane(target.entry.Thread)
	r.pane.pinTop = true
	r.fields = t.viewFields(target.entry)
	r.mountReview(gtx, target)
}

func (r *reviewer) mountReview(gtx layout.Context, target *row) {
	r.link = nil
	r.awaitFocus, r.focusTries = true, 0
	if v := r.t.env.View; v != nil {
		if tv, ok := v.Thread(r.thread); ok {
			r.link = tv.Link
		}
	}
	r.mount = nil
	if p := r.t.panes[r.thread]; p != nil && r.opener == target.open.Tag() {
		r.mount = &reviewMount{target: target, revision: target.entry.Item.Header.ItemRevision, frame: p.frame}
		gtx.Execute(op.InvalidateCmd{})
		return
	}
	gtx.Execute(key.FocusCmd{Tag: &r.focus})
}

func (r *reviewer) shut(gtx layout.Context) {
	r.cancelJobs()
	if pending := r.t.pendingCopy; pending != nil && (pending.pane == r.pane || pending.pane == r.spill) {
		r.t.pendingCopy = nil
	}
	if pending := r.t.pendingSelectionCopy; pending != nil && (pending.pane == r.pane || pending.pane == r.spill) {
		r.t.cancelSelectionCopy()
	}
	r.spill = nil
	r.opened, r.refocus, r.awaitFocus, r.lastFocus, r.focusTries = false, true, false, nil, 0
	r.mount = nil
	r.fields, r.pane = nil, nil
	r.find, r.findInput = nil, nil
	r.nextRequestTag = nil
	clear(r.tags)
	r.tags = r.tags[:0]
	gtx.Execute(key.FocusCmd{Tag: r.opener})
	gtx.Execute(op.InvalidateCmd{})
}

func (r *reviewer) cancelJobs() {
	r.mu.Lock()
	r.gen++
	for _, j := range r.jobs {
		j.cancel()
	}
	r.jobs = nil
	r.copyErr = nil
	if r.copied != nil {
		_ = r.copied.Close()
		r.copied = nil
	}
	r.mu.Unlock()
	r.bridge.abort()
}

func (r *reviewer) restoreFocus(gtx layout.Context, p *pane) {
	if r == nil || !r.refocus || !gtx.Enabled() {
		return
	}
	tag := r.t.FocusTag()
	if p != nil && p.key == r.thread {
		for _, placed := range p.placed {
			if placed.last && placed.row.open.Tag() == r.opener {
				tag = r.opener
				break
			}
		}
	}
	r.refocus, r.opener = false, nil
	gtx.Execute(key.FocusCmd{Tag: tag})
}

func (t *Transcript) layoutReview(gtx layout.Context, env shell.Env, tv *state.ThreadView) {
	r := t.review
	if r == nil {
		return
	}
	if !r.active() {
		r.settleSpill(gtx, env, tv)
		r.bridge.serve(env.View, t.loader.epoch, env.Submit)
		if !env.Modal || reviewDocked(env) {
			r.restoreFocus(gtx, t.panes[env.Thread])
		}
		return
	}
	if !r.prepare(gtx, env, tv) {
		return
	}
	r.nextRequestTag = nil
	docked := reviewDocked(env)
	if r.dismissRequested(gtx, env, docked) {
		r.shut(gtx)
		return
	}
	frameEnv := env
	frameEnv.Docked = docked
	frameEnv.Modal = !docked
	gtx = r.sheetContext(gtx, env, docked)
	r.host.Viewport(gtx, frameEnv, r.sheetContent(gtx, docked), func(gtx layout.Context) layout.Dimensions {
		return r.viewBody(gtx, env)
	})
	if r.active() {
		r.focusOrder(gtx)
	}
}

func (r *reviewer) sheetContext(gtx layout.Context, env shell.Env, docked bool) layout.Context {
	if env.Modal && !docked {
		return access.Hide(gtx.Disabled())
	}
	return gtx
}

func (r *reviewer) dismissRequested(gtx layout.Context, env shell.Env, docked bool) bool {
	if env.Modal && !docked {
		return false
	}
	if !docked && (r.find == nil || !r.find.Composing()) && r.escPressed(gtx) {
		return true
	}
	return r.close.Clicked(gtx)
}

func (r *reviewer) sheetContent(gtx layout.Context, docked bool) panel.Content {
	return panel.Content{
		Title: "Full text",
		Wide:  true,
		OnDismiss: func() {
			if docked && !r.focusInside(gtx) {
				return
			}
			r.shut(gtx)
		},
		Actions: []layout.Widget{
			r.commandWidget(&r.copyAll, "Copy all", "copy"),
			r.commandWidget(&r.export, "Export", "export"),
			r.commandWidget(&r.close, "Close", ""),
		},
	}
}

func (r *reviewer) commandWidget(ctl *form.Control, label, job string) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		if job != "" && ctl.Clicked(gtx) && !r.running(job) {
			r.startJob(job)
		}
		dims := r.t.ctrl.formButton(gtx, ctl, label, r.running(job))
		if !ctl.Disabled {
			r.host.Focusable(ctl.Tag())
		}
		return dims
	}
}

func (r *reviewer) startJob(job string) {
	switch job {
	case "copy":
		r.startCopy()
	case "export":
		r.startExport()
	}
}

func (r *reviewer) escPressed(gtx layout.Context) bool {
	for {
		ev, ok := gtx.Event(key.Filter{Name: key.NameEscape})
		if !ok {
			return false
		}
		if e, ok := ev.(key.Event); ok && e.State == key.Press {
			return true
		}
	}
}

func (r *reviewer) focusInside(gtx layout.Context) bool {
	if gtx.Focused(&r.focus) {
		return true
	}
	if r.find != nil && gtx.Focused(r.find.Tag()) {
		return true
	}
	return slices.ContainsFunc(r.tags, gtx.Focused)
}

func (r *reviewer) viewBody(gtx layout.Context, env shell.Env) layout.Dimensions {
	docked := reviewDocked(env)
	covered := env.Modal && !docked
	if !r.active() {
		return layout.Dimensions{}
	}
	if !covered {
		r.handleKeys(gtx)
		if !r.active() {
			return layout.Dimensions{}
		}
		r.flushCopy(gtx)
	}
	r.bridge.serve(env.View, r.t.loader.epoch, env.Submit)
	r.step(env.View, r.t.loader.epoch, env.Submit)
	children := []layout.FlexChild{}
	if !docked && env.NextRequest != nil {
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			dims, tag := env.NextRequest(gtx)
			if !covered {
				r.nextRequestTag = tag
			}
			return dims
		}))
	}
	if docked {
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return r.titleRow(gtx, env)
		}))
	}
	children = append(children,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return r.findBar(gtx)
		}),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return r.body(gtx, env)
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return r.statusRow(gtx, env)
		}),
	)
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

func (r *reviewer) waitingForHistory(tv *state.ThreadView, thread state.ThreadKey) bool {
	if !r.returning || r.thread != thread || tv == nil || tv.Link != r.link {
		return false
	}
	if tv.Opening {
		return true
	}
	return !tv.HistoryComplete && !slices.ContainsFunc(tv.Turns, func(turn state.TurnView) bool {
		return turn.ID == r.source.Turn
	})
}

func (r *reviewer) awaitHistory(gtx layout.Context, env shell.Env, tv *state.ThreadView) {
	if tv.OlderErr != nil || tv.Err != nil || tv.Missing || tv.Offline {
		r.returning = false
		r.shut(gtx)
		return
	}
	if !tv.Opening && !tv.LoadingOlder {
		env.Submit(state.LoadOlder{Thread: env.Thread})
	}
}

func (r *reviewer) prepare(gtx layout.Context, env shell.Env, tv *state.ThreadView) bool {
	if r.waitingForHistory(tv, env.Thread) {
		r.awaitHistory(gtx, env, tv)
		return false
	}
	if r.returning && !r.validReturn(tv, env.Thread) {
		r.t.notice = errRecordedSourceChanged.Error()
		r.returning = false
		r.shut(gtx)
		return false
	}
	if tv == nil || r.thread != env.Thread {
		r.shut(gtx)
		return false
	}
	return r.prepareSource(gtx, env, tv)
}

func (r *reviewer) prepareSource(gtx layout.Context, env shell.Env, tv *state.ThreadView) bool {
	if r.mount != nil && !r.activateMount(gtx, r.t.panes[env.Thread], tv) {
		return false
	}
	if tv.Link != r.link {
		r.cancelJobs()
		if r.spill != nil {
			r.spill, r.t.pendingCopy = nil, nil
			r.t.notice = messages.ReaderCopyThreadChanged
		}
		r.link = tv.Link
		for _, f := range r.fields {
			f.reset()
		}
	}
	return true
}

func (r *reviewer) activateMount(gtx layout.Context, p *pane, tv *state.ThreadView) bool {
	m := r.mount
	if p != nil && m.frame == p.frame {
		return false
	}
	if p == nil || p.rows[m.target.id] != m.target || m.target.entry.Item.Header.ItemRevision != m.revision || tv.Link != r.link {
		r.shut(gtx)
		return false
	}
	r.mount = nil
	gtx.Execute(key.FocusCmd{Tag: &r.focus})
	return true
}

func (r *reviewer) titleRow(gtx layout.Context, env shell.Env) layout.Dimensions {
	st := caption(r.t.palette.Text)
	if gtx.Constraints.Max.X >= chrome.Dp(gtx, theme.FindBarWidth) {
		st.Size = theme.SizeHeading
	}
	st.Tracking = theme.TrackingTitle
	return layout.Inset{Top: unit.Dp(theme.Space1), Bottom: unit.Dp(theme.Space1)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return chrome.DrawText(gtx, env.Shaper, st, "Full text") }),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return chrome.Keycap(gtx, env.Shaper, r.t.palette, "Esc") }),
		)
	})
}

func (r *reviewer) findBar(gtx layout.Context) layout.Dimensions {
	if r.search.Clicked(gtx) && !r.running("find") {
		r.startFind()
	}
	return layout.Inset{Top: unit.Dp(theme.Space2), Bottom: unit.Dp(theme.Space2)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				dims := r.t.ctrl.findEditor(gtx, r.find, "query", "Find in full text")
				r.host.Focusable(r.find.Tag())
				return dims
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Inset{Left: unit.Dp(theme.Space2)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					dims := r.t.ctrl.formButton(gtx, &r.search, "Find", r.running("find"))
					if !r.search.Disabled {
						r.host.Focusable(r.search.Tag())
					}
					return dims
				})
			}),
		)
	})
}

func (c control) findEditor(gtx layout.Context, ed *editor.Editor, id platform.NodeID, name string) layout.Dimensions {
	p := c.palette
	sel := p.AccentText
	sel.A = 0x48
	textMaterial := chrome.Material(gtx, p.Text)
	selectMaterial := chrome.Material(gtx, sel)
	gtx.Constraints.Min.Y = 0
	call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.UniformInset(unit.Dp(theme.Space2)).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			semantic.LabelOp(name).Add(gtx.Ops)
			return ed.Layout(gtx, editor.Style{
				Shaper: c.shaper, Font: giofont.Font{Typeface: platform.ProseFace}, Size: unit.Sp(theme.SizeSmall),
				Text: textMaterial, Selection: selectMaterial,
			})
		})
	})
	radius := chrome.Dp(gtx, chrome.InnerRadiusDp(theme.RadiusCard, theme.Space2))
	bounds := image.Rectangle{Max: dims.Size}
	chrome.FillRRect(gtx, p.Canvas, bounds, radius)
	chrome.StrokeRRect(gtx, p.Strong, bounds, radius, chrome.Dp(gtx, theme.BorderWidth))
	call.Add(gtx.Ops)
	access.Add(gtx, bounds, platform.SemanticNode{
		ID: id, Role: platform.RoleTextField, Name: name, Action: "edit",
	}, access.Actions{Editor: ed})
	if gtx.Focused(ed.Tag()) {
		chrome.FocusRing(gtx, p.Text, dims.Size, radius)
	}
	return dims
}

func (r *reviewer) fieldRow(f *viewField) *row {
	rw := r.pane.row(f.id, synthField)
	rw.field = f
	if f.format == document.FormatPatch && f.complete() && f.base == 0 && len(f.data) != 0 {
		rw.sheet = r.t.reviewDiffSheet(rw, f)
	} else {
		text, err := f.displayText(r.t.loader)
		rw.sheet = sheet{format: f.format, source: text, projectionErr: err}
	}
	if f.format == document.FormatReplica && rw.sheet.source == "" {
		rw.sheet.format = document.FormatNotice
	}
	return rw
}

func (r *reviewer) body(gtx layout.Context, env shell.Env) layout.Dimensions {
	p := r.pane
	p.frame++
	p.pxPerDp = max(gtx.Metric.PxPerDp, 0.01)
	size := gtx.Constraints.Max
	defer clip.Rect{Max: size}.Push(gtx.Ops).Pop()
	event.Op(gtx.Ops, &r.focus)
	r.t.pointerFor(gtx, p, &r.focus)
	rows := make([]*row, 0, len(r.fields))
	for _, f := range r.fields {
		rows = append(rows, r.fieldRow(f))
	}
	n := platform.SemanticNode{ID: "review-text", Role: platform.RoleDocument, Name: "Review text", TextContainer: true, TextSelectable: true}
	access.Group(gtx, n, access.Actions{Tag: &r.focus}, func(gtx layout.Context) layout.Dimensions {
		p.prepareRows(rows)
		r.t.layoutRows(gtx, env, p)
		r.t.layoutScrollbar(gtx, p)
		return layout.Dimensions{Size: size}
	})
	r.host.Focusable(&r.focus)
	for _, placed := range p.placed {
		for _, tag := range placed.focusTags {
			r.host.Focusable(tag)
		}
	}
	for _, f := range r.fields {
		f.shown = f.next
	}
	r.revealMatch(p)
	return layout.Dimensions{Size: size}
}

func (r *reviewer) statusRow(gtx layout.Context, env shell.Env) layout.Dimensions {
	r.mu.Lock()
	status := r.status
	r.mu.Unlock()
	inset := layout.Inset{Top: unit.Dp(theme.Space2), Bottom: unit.Dp(theme.Space1), Left: unit.Dp(theme.Space2), Right: unit.Dp(theme.Space2)}
	return inset.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Max.Y = min(gtx.Constraints.Max.Y, gtx.Sp(unit.Sp(2*float32(theme.SizeSmall)*theme.LeadingLabel)))
		dims := r.feedback.layout(gtx, r.t.palette, status, func(gtx layout.Context) layout.Dimensions {
			return chrome.DrawText(gtx, env.Shaper, caption(r.t.palette.Dim), status)
		})
		if status != "" {
			access.Add(gtx, image.Rectangle{Max: dims.Size}, platform.SemanticNode{ID: "review-status", Role: platform.RoleStatus, Name: status}, access.Actions{})
		}
		return dims
	})
}

func (r *reviewer) collectFocusTags() {
	r.tags = r.tags[:0]
	for _, tag := range r.candidates() {
		if r.focusDisabled(tag) {
			continue
		}
		r.tags = append(r.tags, tag)
	}
}

func (r *reviewer) focusDisabled(tag event.Tag) bool {
	switch tag {
	case r.search.Tag():
		return r.search.Disabled
	case r.copyAll.Tag():
		return r.copyAll.Disabled
	case r.export.Tag():
		return r.export.Disabled
	}
	return false
}

func (r *reviewer) candidates() []event.Tag {
	tags := []event.Tag{r.close.Tag()}
	if r.nextRequestTag != nil {
		tags = append(tags, r.nextRequestTag)
	}
	tags = append(tags, r.find.Tag(), r.search.Tag(), &r.focus)
	if r.pane != nil {
		for _, placed := range r.pane.placed {
			tags = append(tags, placed.focusTags...)
		}
	}
	tags = append(tags, r.copyAll.Tag(), r.export.Tag())
	return tags
}

func (r *reviewer) tabTarget(gtx layout.Context) (event.Tag, bool) {
	var env shell.Env
	if r.t != nil {
		env = r.t.env
	}
	docked := reviewDocked(env)
	if docked || env.Modal {
		return nil, false
	}
	step, pressed := r.tabPressed(gtx)
	if !pressed {
		return nil, false
	}
	return r.steppedTag(gtx, step), true
}

func (r *reviewer) tabPressed(gtx layout.Context) (int, bool) {
	step := 1
	pressed := false
	for {
		ev, ok := gtx.Event(key.Filter{Name: key.NameTab, Optional: key.ModShift})
		if !ok {
			break
		}
		e, ok := ev.(key.Event)
		if !ok || e.State != key.Press {
			continue
		}
		pressed = true
		step = 1
		if e.Modifiers.Contain(key.ModShift) {
			step = -1
		}
	}
	return step, pressed
}

func (r *reviewer) pendingFocusTag() event.Tag {
	if r.returning {
		return r.lastFocus
	}
	if r.awaitFocus {
		return &r.focus
	}
	return nil
}

func (r *reviewer) steppedTag(gtx layout.Context, step int) event.Tag {
	cands := r.candidates()
	at := slices.IndexFunc(cands, gtx.Focused)
	if at < 0 {
		if pending := r.pendingFocusTag(); pending != nil {
			at = slices.IndexFunc(cands, func(tag event.Tag) bool { return tag == pending })
		}
	}
	if at < 0 {
		at = -1
		if step < 0 {
			at = 0
		}
	}
	for i := 1; i <= len(cands); i++ {
		idx := (at + step*i) % len(cands)
		if idx < 0 {
			idx += len(cands)
		}
		if slices.Contains(r.tags, cands[idx]) {
			return cands[idx]
		}
	}
	return nil
}

func (r *reviewer) restoreReturn(gtx layout.Context) bool {
	if !r.returning {
		return false
	}
	if !gtx.Enabled() {
		return true
	}
	target := r.lastFocus
	if !slices.Contains(r.tags, target) {
		target = &r.focus
	}
	r.lastFocus = target
	if gtx.Focused(target) {
		r.returning, r.focusTries = false, 0
		return true
	}
	if r.focusTries >= 2 {
		r.returning, r.focusTries = false, 0
		return true
	}
	r.focusTries++
	gtx.Execute(key.FocusCmd{Tag: target})
	gtx.Execute(op.InvalidateCmd{})
	return true
}

func (r *reviewer) awaitInitialFocus(gtx layout.Context) bool {
	if !r.awaitFocus {
		return false
	}
	if !gtx.Enabled() {
		return true
	}
	if gtx.Focused(&r.focus) {
		r.awaitFocus, r.focusTries = false, 0
		return true
	}
	if r.focusTries >= 2 {
		r.awaitFocus, r.focusTries = false, 0
		return true
	}
	r.focusTries++
	gtx.Execute(key.FocusCmd{Tag: &r.focus})
	gtx.Execute(op.InvalidateCmd{})
	return true
}

func (r *reviewer) focusOrder(gtx layout.Context) {
	r.collectFocusTags()
	if target, pressed := r.tabTarget(gtx); pressed {
		r.awaitFocus, r.returning, r.focusTries = false, false, 0
		if target != nil {
			r.lastFocus = target
			gtx.Execute(key.FocusCmd{Tag: target})
		}
		return
	}
	if r.restoreReturn(gtx) {
		return
	}
	if r.awaitInitialFocus(gtx) {
		return
	}
	r.trackFocus(gtx)
}

func (r *reviewer) trackFocus(gtx layout.Context) {
	if at := slices.IndexFunc(r.tags, gtx.Focused); at >= 0 {
		r.lastFocus = r.tags[at]
		return
	}
	if gtx.Enabled() && (r.busyFocus(gtx) || r.lastFocus != nil && gtx.Focused(r.lastFocus)) {
		r.lastFocus = &r.focus
		gtx.Execute(key.FocusCmd{Tag: &r.focus})
	}
}

func (r *reviewer) busyFocus(gtx layout.Context) bool {
	return gtx.Focused(r.search.Tag()) || gtx.Focused(r.copyAll.Tag()) || gtx.Focused(r.export.Tag())
}

func (r *reviewer) updateFind(gtx layout.Context) bool {
	r.findInput.Clipboard, r.findInput.Wake = r.t.env.Clipboard, r.t.env.Wake
	for {
		ev, ok := r.find.Update(gtx)
		if !ok {
			return true
		}
		switch ev.Kind {
		case editor.Cancel:
			r.shut(gtx)
			return false
		case editor.Submit:
			if !r.running("find") {
				r.startFind()
			}
		case editor.Rejected:
			r.find.TakeRejected()
			r.setStatus(ev.Err.Error())
		case editor.Change, editor.Key:
		}
	}
}

func (r *reviewer) handleKeys(gtx layout.Context) {
	if !r.updateFind(gtx) {
		return
	}
	filters := []event.Filter{
		key.FocusFilter{Target: &r.focus},
		key.Filter{Focus: &r.focus, Name: "C", Required: key.ModShortcut},
		key.Filter{Focus: &r.focus, Name: "A", Required: key.ModShortcut},
		key.Filter{Focus: &r.focus, Name: "F", Required: key.ModShortcut},
		key.Filter{Focus: &r.focus, Name: key.NamePageUp},
		key.Filter{Focus: &r.focus, Name: key.NamePageDown},
		key.Filter{Focus: &r.focus, Name: key.NameUpArrow, Optional: key.ModShift},
		key.Filter{Focus: &r.focus, Name: key.NameDownArrow, Optional: key.ModShift},
		key.Filter{Focus: &r.focus, Name: key.NameHome, Optional: key.ModShift | key.ModShortcut},
		key.Filter{Focus: &r.focus, Name: key.NameEnd, Optional: key.ModShift | key.ModShortcut},
		key.Filter{Focus: &r.focus, Name: key.NameLeftArrow, Optional: key.ModShift | key.ModShortcut},
		key.Filter{Focus: &r.focus, Name: key.NameRightArrow, Optional: key.ModShift | key.ModShortcut},
	}
	for {
		ev, ok := gtx.Event(filters...)
		if !ok {
			return
		}
		e, ok := ev.(key.Event)
		if !ok || e.State != key.Press {
			continue
		}
		if !r.press(gtx, e) {
			return
		}
	}
}

func (r *reviewer) press(gtx layout.Context, e key.Event) bool {
	switch e.Name { //nolint:exhaustive // Gio also accepts arbitrary printable key names.
	case "C":
		r.copyKeys(gtx)
	case "A":
		r.pane.selectAll()
	case "F":
		gtx.Execute(key.FocusCmd{Tag: r.find.Tag()})
	default:
		r.t.key(gtx, r.t.env, r.pane, e)
	}
	return true
}

func (r *reviewer) copyKeys(gtx layout.Context) {
	if !r.pane.sel.Selected || !coversAll(r.pane, r.pane.sel.Selection) {
		r.t.copySelection(gtx, r.pane)
		return
	}
	if !r.running("copy") {
		r.startCopy()
	}
}

func (r *reviewer) running(name string) bool {
	if name == "copy" && (r.t.pendingCopy != nil || r.t.pendingSelectionCopy != nil) {
		return true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if name == "copy" && (r.copied != nil || r.copyErr != nil) {
		return true
	}
	for _, j := range r.jobs {
		if j.name == name {
			return true
		}
	}
	return false
}

func (r *reviewer) wake() {
	if r != nil && r.t != nil && r.t.deps.Wake != nil {
		r.t.deps.Wake()
	}
}

func (r *reviewer) commit(gen uint64, apply func()) bool {
	r.mu.Lock()
	if gen != r.gen {
		r.mu.Unlock()
		return false
	}
	apply()
	r.mu.Unlock()
	r.wake()
	return true
}

func (r *reviewer) setStatus(text string) {
	r.mu.Lock()
	r.status = text
	r.mu.Unlock()
}

func (r *reviewer) start(name string, work func(ctx context.Context, gen uint64)) {
	ctx, cancel := context.WithCancel(context.Background())
	r.mu.Lock()
	j := &job{cancel: cancel, name: name, gen: r.gen}
	r.jobs = append(r.jobs, j)
	r.mu.Unlock()
	go func() {
		defer cancel()
		work(ctx, j.gen)
		r.mu.Lock()
		for i, other := range r.jobs {
			if other == j {
				r.jobs = append(r.jobs[:i], r.jobs[i+1:]...)
				break
			}
		}
		active := j.gen == r.gen
		r.mu.Unlock()
		if active {
			r.wake()
		}
	}()
}
