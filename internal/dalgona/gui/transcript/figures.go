//go:build gui

package transcript

import (
	"context"
	"image"
	"image/color"
	"io"
	"strconv"
	"strings"
	"time"

	"gioui.org/f32"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/clipboardimage"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/figure"
	mathdraw "github.com/gosuda/dalgona/internal/dalgona/gui/figure/math"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
	gmath "github.com/gosuda/marksani/math"
)

const formulaCacheLimit = 1024

const figureStateLimit = 64

const figureTextureLimit = 64 << 20

const zoomLevelLimit = 3

type Deps struct {
	Figures    *figure.Hub
	Math       *gmath.Font
	MathText   gmath.TextFace
	FigureText *figure.TextFaces
	Save       func(context.Context, platform.DialogRequest) (platform.DialogResult, error)
	CopyImage  func() (clipboardimage.Offer, error)
	OpenLink   func(string) error
	Wake       func()
	Call       func(ctx context.Context, link client.Link, method string, params, result any) error
}

type figureState struct {
	key            string
	err            error
	source         bool
	waiting        bool
	seen           uint64
	reservedHeight int
	png            figureCanvas
	baseline       int
	accessible     string
	params         figureReadParams
	toggle         form.Control
	copy           form.Control
	svg            form.Control
	pngSave        form.Control
	save           form.Control
	retry          form.Control
	resume         form.Control
	image          form.Control
	zoom           zoomView
	formula        *gmath.Layout
}

type zoomView struct {
	level int
	pan   int
	over  int
	in    form.Control
	out   form.Control
	fit   form.Control
	left  form.Control
	right form.Control
}

type formulaKey struct {
	tex  string
	size float32
}

func (t *Transcript) special(f *frame, b document.Block) (layout.Dimensions, bool) {
	switch b.Kind {
	case document.KindFigure, document.KindCode:
		return t.figure(f, b)
	case document.KindMath:
		return t.formula(f, b)
	case document.KindParagraph, document.KindHeading, document.KindTable, document.KindRule, document.KindHTML, document.KindNotice, document.KindDiff:
	}
	return layout.Dimensions{}, false
}

func (t *Transcript) figureState(b document.Block) *figureState {
	if t.figures == nil {
		t.figures = map[document.Key]*figureState{}
	}
	s, ok := t.figures[b.Key]
	if !ok {
		s = &figureState{}
		t.figures[b.Key] = s
	}
	return s
}

func (s *figureState) showSource() bool {
	return s.source || s.err != nil || s.waiting
}

func knownFigureBlock(kind figure.Kind, b document.Block) bool {
	return kind != 0 && !b.Key.Provisional && b.Key.BlockID != ""
}

func applyPendingFigureReply(s *figureState) { s.err = nil }

func applySettledFigureReply(s *figureState, reply figureReply) {
	if reply.err == nil && reply.img != nil {
		s.png, s.baseline, s.accessible, s.err = reply.img, reply.baseline, reply.accessible, nil
	} else if reply.err != nil {
		s.drop()
		s.err = reply.err
	}
}

func (t *Transcript) figure(f *frame, b document.Block) (layout.Dimensions, bool) {
	kind, _ := figure.ParseKind(strings.ToLower(b.Language))
	if !knownFigureBlock(kind, b) {
		return layout.Dimensions{}, false
	}
	s := t.figureState(b)
	s.seen = t.figureClock
	source := b.Projection.Text[b.Body.Start:b.Body.End]
	if f.ref.Row > 0 {
		return layout.Dimensions{}, s.png != nil && !s.showSource()
	}
	reply, settled := t.figureAsset(f, b, s, kind.String())
	s.waiting = !settled
	if settled {
		applySettledFigureReply(s, reply)
	} else {
		applyPendingFigureReply(s)
	}
	if dims, drawn := t.settledFigureDims(f, s, kind, source); drawn {
		return dims, true
	}
	if settled && s.showSource() {
		t.figureStatus(f, s, kind, source)
		return layout.Dimensions{}, false
	}
	if s.err != nil {
		t.figureStatus(f, s, kind, source)
		return layout.Dimensions{}, false
	}
	return t.drawFigurePlaceholder(f, s, kind, source), true
}

func (t *Transcript) drawFigurePlaceholder(f *frame, s *figureState, kind figure.Kind, source string) layout.Dimensions {
	height := t.figureReserveHeight(f, s, kind, source)
	size := image.Pt(f.column, height)
	box := image.Rectangle{Max: size}
	radius := chrome.Dp(f.gtx, theme.RadiusCard)
	pad := chrome.Dp(f.gtx, theme.Space3)
	stack := op.Offset(image.Pt(0, f.y)).Push(f.gtx.Ops)
	chrome.FillRRect(f.gtx, t.palette.Surface, box, radius)
	chrome.StrokeRRect(f.gtx, t.palette.Line, box, radius, chrome.Dp(f.gtx, theme.BorderWidth))
	textGtx := f.gtx
	textGtx.Constraints = layout.Constraints{Max: image.Pt(max(0, f.column-2*pad), max(0, height-2*pad))}
	textStack := op.Offset(image.Pt(pad, pad)).Push(f.gtx.Ops)
	chrome.DrawText(textGtx, f.env.Shaper, caption(t.palette.Dim), messages.ReaderRendering(kind.String()))
	textStack.Pop()
	stack.Pop()
	return layout.Dimensions{Size: size}
}

func (t *Transcript) figureReserveHeight(f *frame, s *figureState, kind figure.Kind, source string) int {
	if s.reservedHeight > 0 {
		return s.reservedHeight
	}
	minH := chrome.Dp(f.gtx, theme.FigureMinHeight)
	maxH := chrome.Dp(f.gtx, theme.FigureMaxHeight)
	if kind == figure.KindSVG {
		if h, ok := svgReserveHeight(f, source); ok {
			return min(max(h, minH), maxH)
		}
	}
	return chrome.Dp(f.gtx, theme.FigureDefaultHeight)
}

func svgReserveHeight(f *frame, source string) (int, bool) {
	w, h, ok := parseSVGDimensions(source)
	if !ok || h <= 0 {
		return 0, false
	}
	pxPerDp := max(f.gtx.Metric.PxPerDp, 1)
	naturalW := w * pxPerDp
	scale := pxPerDp
	if naturalW > float32(f.column) && naturalW > 0 {
		scale *= float32(f.column) / naturalW
	}
	actions := chrome.Dp(f.gtx, theme.TargetMin) * 2
	return int(h*scale+0.5) + actions, true
}

func parseSVGDimensions(source string) (float32, float32, bool) {
	start := strings.Index(source, "<svg")
	if start < 0 {
		return 0, 0, false
	}
	rest := source[start:]
	tag, _, ok := strings.Cut(rest, ">")
	if !ok {
		return 0, 0, false
	}
	w, okW := parseSVGAttrFloat(tag, "width")
	h, okH := parseSVGAttrFloat(tag, "height")
	if okW && okH {
		return w, h, true
	}
	return parseSVGViewBox(tag)
}

func parseSVGAttrFloat(tag, name string) (float32, bool) {
	for _, quote := range []byte{'"', '\''} {
		prefix := name + "=" + string(quote)
		_, val, ok := strings.Cut(tag, prefix)
		if !ok {
			continue
		}
		stop := strings.IndexByte(val, quote)
		if stop <= 0 {
			continue
		}
		raw := strings.TrimSuffix(strings.TrimSpace(val[:stop]), "px")
		if v, err := strconv.ParseFloat(raw, 32); err == nil && v > 0 {
			return float32(v), true
		}
	}
	return 0, false
}

func parseSVGViewBox(tag string) (float32, float32, bool) {
	raw, ok := parseQuotedAttr(tag, "viewBox")
	if !ok {
		return 0, 0, false
	}
	fields := strings.FieldsFunc(raw, func(r rune) bool { return r == ' ' || r == ',' || r == '\t' })
	if len(fields) != 4 {
		return 0, 0, false
	}
	return parsePositivePair(fields[2], fields[3])
}

func parseQuotedAttr(tag, name string) (string, bool) {
	for _, quote := range []byte{'"', '\''} {
		prefix := name + "=" + string(quote)
		_, val, ok := strings.Cut(tag, prefix)
		if !ok {
			continue
		}
		if stop := strings.IndexByte(val, quote); stop > 0 {
			return val[:stop], true
		}
	}
	return "", false
}

func parsePositivePair(ws, hs string) (float32, float32, bool) {
	w, errW := strconv.ParseFloat(ws, 32)
	h, errH := strconv.ParseFloat(hs, 32)
	if errW != nil || errH != nil || w <= 0 || h <= 0 {
		return 0, 0, false
	}
	return float32(w), float32(h), true
}

func (t *Transcript) sweepFigures() {
	t.pollFigures()
	t.releaseUnheldFigures()
	if p := t.panes[t.bound]; p != nil {
		t.sweepHighlights(p)
	}
	t.trimTextures(figureTextureLimit)
	for len(t.figures) > figureStateLimit {
		oldest, s := t.oldestFigure()
		s.drop()
		delete(t.figures, oldest)
	}
}

func (t *Transcript) releaseUnheldFigures() {
	for key, reply := range t.figureResults {
		if reply.err == nil && rasterOf(reply.img).img == nil {
			t.forgetFigure(key)
		}
	}
	for _, s := range t.figures {
		if s.seen != t.figureClock && s.png != nil {
			if _, held := t.figureResults[s.key]; !held {
				s.drop()
			}
		}
	}
}

func (s *figureState) textureBytes() int {
	if _, shared := s.png.(*figureTexture); shared || s.png == nil {
		return 0
	}
	b := s.png.Bounds()
	return b.Dx() * b.Dy() * 4
}

func (s *figureState) drop() { s.png, s.accessible, s.baseline = nil, "", 0 }

func (t *Transcript) trimTextures(limit int) {
	total := 0
	for _, s := range t.figures {
		total += s.textureBytes()
	}
	for total > limit {
		var oldest *figureState
		for _, s := range t.figures {
			if s.textureBytes() > 0 && (oldest == nil || s.seen < oldest.seen) {
				oldest = s
			}
		}
		total -= oldest.textureBytes()
		oldest.drop()
	}
}

func (t *Transcript) oldestFigure() (document.Key, *figureState) {
	var key document.Key
	var oldest *figureState
	for k, s := range t.figures {
		if oldest == nil || s.seen < oldest.seen {
			key, oldest = k, s
		}
	}
	return key, oldest
}

func (t *Transcript) figureStatus(f *frame, s *figureState, kind figure.Kind, source string) layout.Dimensions {
	text := messages.ReaderRendering(kind.String())
	failed := s.err != nil
	switch {
	case failed:
		text = messages.ReaderFigureFailed(kind.String(), s.err.Error())
	case s.waiting && s.png == nil:
		text = "Waiting to render"
	}
	t.figureStatusClicks(f, s, kind, source)
	return f.stack(func(gtx layout.Context) layout.Dimensions {
		children := []layout.FlexChild{layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			c := t.palette.Dim
			if failed {
				c = t.palette.FailedText
			}
			return chrome.DrawText(gtx, f.env.Shaper, caption(c), text)
		})}
		if s.png != nil {
			children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return t.figureToggle(gtx, s, "Show figure", func() { s.source = false })
			}))
		}
		if failed {
			children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return t.ctrl.formButton(gtx, &s.retry, "Retry", false)
			}))
		}
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx, children...)
	})
}

func (t *Transcript) figureStatusClicks(f *frame, s *figureState, kind figure.Kind, source string) {
	if s.retry.Clicked(f.gtx) {
		s.err, s.waiting = nil, false
		s.drop()
		t.retryFigure(s.key)
	}
}

func (t *Transcript) figureButton(gtx layout.Context, click *form.Control, name string, act func()) layout.Dimensions {
	if click.Clicked(gtx) {
		act()
	}
	return layout.Inset{Left: unit.Dp(theme.Space2)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return t.ctrl.formButton(gtx, click, name, false)
	})
}

func (t *Transcript) figureToggle(gtx layout.Context, s *figureState, name string, act func()) layout.Dimensions {
	if s.toggle.Clicked(gtx) {
		act()
	}
	return layout.Inset{Left: unit.Dp(theme.Space2)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		dims := t.ctrl.formButton(access.Hide(gtx), &s.toggle, name, false)
		access.Place(gtx, image.Rectangle{Max: dims.Size}, s.toggle.Tag())
		return dims
	})
}

func (s *figureState) scaledRasterSize(bounds image.Rectangle, column int) (image.Point, float32) {
	wPx, hPx := float32(bounds.Dx()), float32(bounds.Dy())
	fit := float32(1)
	if wPx > float32(column) && wPx > 0 {
		fit = float32(column) / wPx
	}
	scale := fit * float32(s.zoom.factor())
	size := image.Pt(int(wPx*scale+0.5), int(hPx*scale+0.5))
	return size, scale
}

func (t *Transcript) settledFigureDims(f *frame, s *figureState, kind figure.Kind, source string) (layout.Dimensions, bool) {
	raster := rasterOf(s.png)
	if raster.img == nil || s.source {
		return layout.Dimensions{}, false
	}
	gtx := f.gtx
	size, scale := s.scaledRasterSize(raster.img.Bounds(), f.column)
	stack := op.Offset(image.Pt(0, f.y)).Push(gtx.Ops)
	description := s.accessible
	if description == "" {
		description = firstLine(source)
	}
	dims := s.zoom.clipped(gtx, f.column, func(gtx layout.Context) layout.Dimensions {
		semantic.LabelOp(messages.ReaderFigure(kind.String())).Add(gtx.Ops)
		semantic.DescriptionOp(description).Add(gtx.Ops)
		defer clip.Rect{Max: size}.Push(gtx.Ops).Pop()
		tr := op.Affine(f32.AffineId().Scale(f32.Point{}, f32.Pt(scale, scale))).Push(gtx.Ops)
		paint.NewImageOp(raster.img).Add(gtx.Ops)
		paint.PaintOp{}.Add(gtx.Ops)
		tr.Pop()
		return layout.Dimensions{Size: size}
	})
	stack.Pop()
	actions := f.stackAt(dims.Size.Y, func(gtx layout.Context) layout.Dimensions {
		children := []layout.FlexChild{
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return chrome.DrawText(gtx, f.env.Shaper, caption(t.palette.Dim), kind.String())
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return t.figureToggle(gtx, s, "Show source", func() { s.source = true })
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return t.figureButton(gtx, &s.copy, "Copy source", func() { t.copySource(gtx, f, messages.ReaderFigureSource(kind.String())) })
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return t.figureButton(gtx, &s.save, "Save source", func() {
					t.saveSource(f, messages.ReaderFigureSource(kind.String()), messages.ReaderFigureFilename(kind.String()))
				})
			}),
		}
		if t.deps.CopyImage != nil && raster.data != nil {
			children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if s.image.Clicked(gtx) && t.pendingImageCopy == nil {
					t.startFigureCopy(s)
				}
				return layout.Inset{Left: unit.Dp(theme.Space2)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return t.ctrl.formButton(gtx, &s.image, "Copy image", t.pendingImageCopy != nil)
				})
			}))
		}
		children = append(children,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return t.figureButton(gtx, &s.pngSave, "Save PNG", func() {
					link := t.linkFor(f.row.entry.Thread)
					t.startPNGSave(messages.ReaderFigureExport("png"), "figure.png", gtx.Metric.PxPerDp, figureRasterAt(t.deps.Call, link, s.params))
				})
			}),
		)
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx, children...)
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return t.zoomControls(gtx, &s.zoom, "", true) }),
		)
	})
	s.reservedHeight = dims.Size.Y + actions
	return layout.Dimensions{Size: image.Pt(f.column, s.reservedHeight)}, true
}

func (z *zoomView) factor() int { return 1 << z.level }

func (z *zoomView) clipped(gtx layout.Context, column int, w layout.Widget) layout.Dimensions {
	macro := op.Record(gtx.Ops)
	dims := w(gtx)
	call := macro.Stop()
	z.over = max(dims.Size.X-column, 0)
	z.pan = min(max(z.pan, 0), z.over)
	dims.Size.X = min(dims.Size.X, column)
	defer clip.Rect{Max: dims.Size}.Push(gtx.Ops).Pop()
	defer op.Offset(image.Pt(-z.pan, 0)).Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
	return dims
}

func (t *Transcript) zoomControls(gtx layout.Context, z *zoomView, what string, more bool) layout.Dimensions {
	children := []layout.FlexChild{
		t.zoomButton(&z.in, messages.ReaderZoomIn(what), !more || z.level >= zoomLevelLimit, func() { z.level++ }),
		t.zoomButton(&z.out, messages.ReaderZoomOut(what), z.level == 0, func() { z.level-- }),
		t.zoomButton(&z.fit, messages.ReaderFit(what), z.level == 0, func() { z.level, z.pan = 0, 0 }),
	}
	return layout.Flex{}.Layout(gtx, append(children, t.panButtons(gtx, z, what)...)...)
}

func (t *Transcript) panButtons(gtx layout.Context, z *zoomView, what string) []layout.FlexChild {
	if z.over == 0 {
		return nil
	}
	step := max(gtx.Constraints.Max.X*3/4, 1)
	return []layout.FlexChild{
		t.zoomButton(&z.left, messages.ReaderPanLeft(what), z.pan <= 0, func() { z.pan = max(z.pan-step, 0) }),
		t.zoomButton(&z.right, messages.ReaderPanRight(what), z.pan >= z.over, func() { z.pan = min(z.pan+step, z.over) }),
	}
}

func (t *Transcript) zoomButton(click *form.Control, name string, disabled bool, act func()) layout.FlexChild {
	return layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		click.Disabled = disabled
		click.Reason = ""
		if disabled {
			click.Reason = "View limit reached"
		}
		if click.Clicked(gtx) {
			act()
			gtx.Execute(op.InvalidateCmd{})
		}
		return layout.Inset{Left: unit.Dp(theme.Space2)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return t.ctrl.actionFace(gtx, click, name)
		})
	})
}

const loadingFigureSource = "Loading source for copy."

type pendingSourceCopy struct {
	doc      *document.Document
	revision string
	link     client.Link
	what     string
	markdown bool
	cancel   context.CancelFunc
	done     <-chan sourceCopyResult
}

type sourceCopyResult struct {
	text string
	err  error
}

type sourceCopyBuffer struct {
	text strings.Builder
}

func (b *sourceCopyBuffer) Write(data []byte) (int, error) {
	return b.WriteString(string(data))
}

func (b *sourceCopyBuffer) WriteString(text string) (int, error) {
	if len(text) > document.MaxCopyBytes-b.text.Len() {
		return 0, platform.ErrTransferTooLarge
	}
	return b.text.WriteString(text)
}

func (t *Transcript) copySource(gtx layout.Context, f *frame, what string) {
	t.cancelSourceCopy()
	doc, block := f.row.doc, f.ref.Block
	if _, typed := doc.Typed(); !typed {
		if err := doc.CopySource(gtx.Source, block); err != nil {
			t.notice = messages.ReaderCopyFailed(err.Error())
			return
		}
		t.notice = messages.ReaderCopiedSource(what)
		return
	}
	pager, ok := t.pagerFor(f.row.entry.Thread).(sourcePager)
	if !ok {
		t.notice = messages.ReaderCopyFailed(errResident.Error())
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	done := make(chan sourceCopyResult, 1)
	t.pendingSourceCopy = &pendingSourceCopy{
		doc: doc, revision: f.row.entry.Item.Header.ItemRevision, link: pager.link,
		what: what, cancel: cancel, done: done,
	}
	t.notice = loadingFigureSource
	wake := t.deps.Wake
	go func() {
		defer cancel()
		var source sourceCopyBuffer
		err := doc.WriteSourcePaged(ctx, pager, block, &source)
		if ctx.Err() == context.Canceled {
			return
		}
		if err == nil {
			err = ctx.Err()
		}
		done <- sourceCopyResult{text: source.text.String(), err: err}
		if wake != nil {
			wake()
		}
	}()
}

func (t *Transcript) cancelSourceCopy() {
	if pending := t.pendingSourceCopy; pending != nil {
		t.pendingSourceCopy = nil
		pending.cancel()
		if t.notice == loadingFigureSource {
			t.notice = ""
		}
	}
}

func (t *Transcript) finishSourceCopy(gtx layout.Context, p *pane) {
	pending := t.pendingSourceCopy
	if pending == nil {
		return
	}
	r := p.rows[pending.doc.Identity()]
	if t.sourceCopyStale(p, pending, r) {
		t.cancelSourceCopy()
		return
	}
	select {
	case result := <-pending.done:
		t.completeSourceCopy(gtx, r, pending, result)
	default:
	}
}

func (t *Transcript) sourceCopyStale(p *pane, pending *pendingSourceCopy, r *row) bool {
	return r == nil || r.doc != pending.doc || r.entry.Item.Header.ItemRevision != pending.revision || t.linkFor(p.key) != pending.link
}

func (t *Transcript) completeSourceCopy(gtx layout.Context, r *row, pending *pendingSourceCopy, result sourceCopyResult) {
	markdown := pending.markdown
	t.cancelSourceCopy()
	if result.err != nil {
		t.notice = messages.ReaderCopyFailed(result.err.Error())
		return
	}
	if t.copyExact(gtx, result.text, pending.what) && markdown {
		r.turnAct.copiedUntil = gtx.Now.Add(copiedConfirmDuration)
		gtx.Execute(op.InvalidateCmd{At: r.turnAct.copiedUntil})
	}
}

func (t *Transcript) saveSource(f *frame, what, name string) {
	doc, block := f.row.doc, f.ref.Block
	_, typed := doc.Typed()
	pager := t.pagerFor(f.row.entry.Thread)
	t.beginSave(saveRequest{title: what, filename: name, write: func(ctx context.Context, w io.Writer, _ int) error {
		if typed {
			return doc.WriteSourcePaged(ctx, pager, block, w)
		}
		return doc.WriteSource(block, w)
	}})
}

func (f *frame) visible() bool {
	if f.pane == nil {
		return true
	}
	vp := f.pane.vp
	top := vp.Offset()
	bottom := top + float64(f.gtx.Constraints.Max.Y)/float64(f.pane.pxPerDp)
	for i := vp.RowAt(top); i < vp.Rows() && vp.RowTop(i) < bottom; i++ {
		if vp.Row(i) == f.ref {
			return true
		}
	}
	return false
}

func (f *frame) stackAt(top int, w layout.Widget) int {
	gtx := f.gtx
	gtx.Constraints = layout.Constraints{Max: image.Pt(f.column, infinite)}
	stack := op.Offset(image.Pt(0, f.y+top)).Push(gtx.Ops)
	dims := w(gtx)
	stack.Pop()
	return dims.Size.Y
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
}

func (t *Transcript) formula(f *frame, b document.Block) (layout.Dimensions, bool) {
	if b.Key.Provisional {
		return layout.Dimensions{}, false
	}
	s := t.figureState(b)
	s.seen = t.figureClock
	if f.ref.Row > 0 {
		return layout.Dimensions{}, s.png != nil || s.formula != nil
	}
	source := b.Projection.Text
	if dims, handled := t.formulaFigureAsset(f, b, s, source); handled {
		return dims, true
	}
	if !t.mathReady() || !t.formulaLayout(f, s, source) {
		return layout.Dimensions{}, false
	}
	return t.drawFormulaVector(f, s, source), true
}

func (t *Transcript) formulaFigureAsset(f *frame, b document.Block, s *figureState, source string) (layout.Dimensions, bool) {
	if b.Key.BlockID == "" {
		return layout.Dimensions{}, false
	}
	reply, settled := t.figureAsset(f, b, s, "math")
	s.waiting = !settled
	if raster := rasterOf(reply.img); settled && raster.img != nil {
		applySettledFigureReply(s, reply)
		return t.drawFormulaPNG(f, s, source, raster.img), true
	}
	if !settled {
		dims := f.stack(func(gtx layout.Context) layout.Dimensions {
			return chrome.DrawText(gtx, f.env.Shaper, caption(t.palette.Dim), messages.ReaderRendering("math"))
		})
		return layout.Dimensions{Size: image.Pt(f.column, dims.Size.Y)}, true
	}
	s.err = nil
	return layout.Dimensions{}, false
}

func (t *Transcript) formulaLayout(f *frame, s *figureState, source string) bool {
	if s.formula == nil {
		lay, err := t.mathLayout(source, displaySize(f.gtx), true)
		if err != nil {
			return false
		}
		s.formula = lay
	}
	return true
}

func (t *Transcript) drawFormulaVector(f *frame, s *figureState, source string) layout.Dimensions {
	gtx := f.gtx
	size := image.Pt(int(s.formula.Width+0.5), int(s.formula.Ascent+s.formula.Descent+0.5))
	stack := op.Offset(image.Pt(0, f.y)).Push(gtx.Ops)
	s.zoom.clipped(gtx, f.column, func(gtx layout.Context) layout.Dimensions {
		semantic.LabelOp(messages.ReaderFormula(source)).Add(gtx.Ops)
		mathdraw.Draw(gtx.Ops, s.formula, t.palette.Text)
		return layout.Dimensions{Size: size}
	})
	stack.Pop()
	actions := f.stackAt(size.Y, func(gtx layout.Context) layout.Dimensions {
		children := []layout.FlexChild{
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return t.figureButton(gtx, &s.copy, "Copy TeX", func() { t.copySource(gtx, f, "TeX source") })
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return t.figureButton(gtx, &s.save, "Save source", func() { t.saveSource(f, "TeX source", "formula.tex") })
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return t.figureButton(gtx, &s.svg, "Save SVG", func() { t.saveFormula(source, ".svg", 0) })
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return t.figureButton(gtx, &s.pngSave, "Save PNG", func() { t.saveFormula(source, ".png", gtx.Metric.PxPerDp) })
			}),
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return layout.Flex{}.Layout(gtx, children...) }),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{}.Layout(gtx, t.panButtons(gtx, &s.zoom, " formula")...)
			}),
		)
	})
	return layout.Dimensions{Size: image.Pt(f.column, size.Y+actions)}
}

func (t *Transcript) drawFormulaPNG(f *frame, s *figureState, source string, img image.Image) layout.Dimensions {
	gtx := f.gtx
	bounds := img.Bounds()
	wPx, hPx := float32(bounds.Dx()), float32(bounds.Dy())
	fit := float32(1)
	if wPx > float32(f.column) && wPx > 0 {
		fit = float32(f.column) / wPx
	}
	scale := fit * float32(s.zoom.factor())
	size := image.Pt(int(wPx*scale+0.5), int(hPx*scale+0.5))
	stack := op.Offset(image.Pt(0, f.y)).Push(gtx.Ops)
	s.zoom.clipped(gtx, f.column, func(gtx layout.Context) layout.Dimensions {
		semantic.LabelOp(messages.ReaderFormula(source)).Add(gtx.Ops)
		if s.accessible != "" {
			semantic.DescriptionOp(s.accessible).Add(gtx.Ops)
		}
		defer clip.Rect{Max: size}.Push(gtx.Ops).Pop()
		tr := op.Affine(f32.AffineId().Scale(f32.Point{}, f32.Pt(scale, scale))).Push(gtx.Ops)
		paint.NewImageOp(img).Add(gtx.Ops)
		paint.PaintOp{}.Add(gtx.Ops)
		tr.Pop()
		return layout.Dimensions{Size: size}
	})
	stack.Pop()
	actions := f.stackAt(size.Y, func(gtx layout.Context) layout.Dimensions {
		children := []layout.FlexChild{
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return t.figureButton(gtx, &s.copy, "Copy TeX", func() { t.copySource(gtx, f, "TeX source") })
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return t.figureButton(gtx, &s.save, "Save source", func() { t.saveSource(f, "TeX source", "formula.tex") })
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return t.figureButton(gtx, &s.pngSave, "Save PNG", func() {
					link := t.linkFor(f.row.entry.Thread)
					t.startPNGSave(messages.ReaderFormulaExport("png"), "formula.png", gtx.Metric.PxPerDp, figureRasterAt(t.deps.Call, link, s.params))
				})
			}),
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return layout.Flex{}.Layout(gtx, children...) }),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{}.Layout(gtx, t.panButtons(gtx, &s.zoom, " formula")...)
			}),
		)
	})
	return layout.Dimensions{Size: image.Pt(f.column, size.Y+actions)}
}

func (t *Transcript) mathReady() bool {
	return t.deps.Math != nil && t.deps.MathText != nil
}

func displaySize(gtx layout.Context) float32 {
	return float32(gtx.Sp(unit.Sp(theme.SizeBody))) * 1.2
}

func (t *Transcript) mathLayout(source string, size float32, display bool) (*gmath.Layout, error) {
	parsed, err := gmath.Parse(source)
	if err != nil {
		return nil, err
	}
	return t.deps.Math.Layout(parsed, gmath.Options{Size: size, Display: display, Text: t.deps.MathText})
}

func inlineSize(gtx layout.Context, b document.Block) float32 {
	typo := typography()
	size := typo.Size
	if b.Kind == document.KindHeading && b.Level >= 1 && b.Level <= len(typo.Headings) {
		size = typo.Headings[b.Level-1]
	}
	return float32(gtx.Sp(size))
}

func (t *Transcript) inlineFormula(gtx layout.Context, b document.Block, run document.Run) (*gmath.Layout, bool) {
	key := formulaKey{tex: b.Projection.Text[run.Text.Start:run.Text.End], size: inlineSize(gtx, b)}
	if l, ok := t.formulas[key]; ok {
		return l, l != nil
	}
	if t.formulas == nil || len(t.formulas) >= formulaCacheLimit {
		t.formulas = map[formulaKey]*gmath.Layout{}
	}
	key.tex = strings.Clone(key.tex)
	l, err := t.mathLayout(key.tex, key.size, false)
	if err != nil {
		l = nil
	}
	t.formulas[key] = l
	return l, l != nil
}

func (t *Transcript) inlineBox(gtx layout.Context) func(document.Block, document.Run) (document.InlineBox, bool) {
	return func(b document.Block, run document.Run) (document.InlineBox, bool) {
		l, ok := t.inlineFormula(gtx, b, run)
		if !ok {
			return document.InlineBox{}, false
		}
		return document.InlineBox{Width: l.Width, Ascent: l.Ascent, Descent: l.Descent}, true
	}
}

func formulaBoxes(inline func(document.Block, document.Run) (document.InlineBox, bool), b document.Block, span document.Span) string {
	var out []byte
	for _, run := range b.Projection.Runs {
		if run.Style&document.InlineMath == 0 || run.Text.End <= span.Start || run.Text.Start >= span.End {
			continue
		}
		box, ok := inline(b, run)
		if !ok {
			out = append(out, "-;"...)
			continue
		}
		for _, v := range [...]float32{box.Width, box.Ascent, box.Descent} {
			out = append(strconv.AppendFloat(out, float64(v), 'g', -1, 32), ',')
		}
		out = append(out, ';')
	}
	return string(out)
}

func (t *Transcript) paintFormulas(gtx layout.Context, b document.Block, rl *document.RowLayout, ink color.NRGBA) {
	for _, object := range rl.Objects() {
		run, ok := runAt(b.Projection, object.Text.Start)
		if !ok {
			continue
		}
		l, ok := t.inlineFormula(gtx, b, run)
		if !ok {
			continue
		}
		stack := op.Affine(f32.AffineId().Offset(f32.Pt(object.Rect.X0, object.Rect.Y0))).Push(gtx.Ops)
		mathdraw.Draw(gtx.Ops, l, ink)
		stack.Pop()
	}
}
