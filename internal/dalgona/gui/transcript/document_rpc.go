//go:build gui

package transcript

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/gosuda/marksani"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/figure"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const documentSourceChunk = 256 << 10

var errNoDocumentRPC = errors.New("document RPC is not available")

type sourcePager struct {
	call   func(ctx context.Context, link client.Link, method string, params, result any) error
	link   client.Link
	thread string
}

func (p sourcePager) Page(ctx context.Context, ref document.Ref, offset, limit int) (string, error) {
	item := ref.Header.Identity.Item
	if p.call == nil || item == "" {
		return "", errNoDocumentRPC
	}
	chunk := min(limit, documentSourceChunk, ref.Length-offset)
	if chunk <= 0 {
		return "", nil
	}
	params := rpc.DocumentSourceParams{
		ThreadID: p.thread, ItemID: item, Generation: item,
		DialectRevision: marksani.DialectRevision,
		Span:            rpc.DocumentSpan{Start: offset, End: offset + chunk},
	}
	var result rpc.DocumentSourceResult
	if err := p.call(ctx, p.link, rpc.MethodDocumentSource, params, &result); err != nil {
		return "", err
	}
	if result.Span.Start != offset || result.Span.End != offset+chunk || len(result.Source) > chunk {
		return "", fmt.Errorf("document source span %d-%d returned %d bytes", offset, offset+chunk, len(result.Source))
	}
	return string(result.Source), nil
}

func (t *Transcript) linkFor(key state.ThreadKey) client.Link {
	if t.env.View == nil {
		return client.Link{}
	}
	if tv, ok := t.env.View.Thread(key); ok && tv.Link.Endpoint != "" {
		return tv.Link
	}
	for _, ep := range t.env.View.Endpoints() {
		if ep.ID == key.Endpoint {
			return ep.Link
		}
	}
	return client.Link{}
}

func (t *Transcript) pagerFor(key state.ThreadKey) document.Pager {
	if t.deps.Call == nil {
		return residentPager{}
	}
	link := t.linkFor(key)
	if link.Endpoint == "" {
		return residentPager{}
	}
	return sourcePager{call: t.deps.Call, link: link, thread: key.Thread}
}

func (t *Transcript) writeBlockSource(ctx context.Context, row *row, block int, w io.Writer) error {
	doc := row.doc
	if _, typed := doc.Typed(); typed {
		return doc.WriteSourcePaged(ctx, t.pagerFor(row.entry.Thread), block, w)
	}
	return doc.WriteSource(block, w)
}

type figureInputs struct {
	Dark    bool    `json:"dark"`
	Palette string  `json:"palette"`
	Scale   float32 `json:"scale"`
	MaxCols int     `json:"maxCols"`
	MaxRows int     `json:"maxRows"`
	Display bool    `json:"display"`
}

type figureReadParams struct {
	ThreadID        string       `json:"threadId"`
	ItemID          string       `json:"itemId"`
	Generation      string       `json:"generation"`
	DialectRevision int          `json:"dialectRevision"`
	Block           string       `json:"block"`
	RunStart        *int         `json:"runStart,omitzero"`
	Kind            string       `json:"kind"`
	Inputs          figureInputs `json:"inputs"`
}

type figureReadResult struct {
	Kind           string `json:"kind"`
	PNG            []byte `json:"png"`
	Width          int    `json:"width"`
	Height         int    `json:"height"`
	Baseline       int    `json:"baseline"`
	Nodes          int    `json:"nodes"`
	Edges          int    `json:"edges"`
	AccessibleText string `json:"accessibleText"`
	Source         []byte `json:"source"`
	Reason         string `json:"reason"`
	Detail         string `json:"detail"`
}

type figureReply struct {
	img        figureCanvas
	seen       uint64
	width      int
	height     int
	baseline   int
	accessible string
	err        error
}

const figureResultLimit = 128

type figureCanvas interface {
	Bounds() image.Rectangle
}

type figureRaster struct {
	img  image.Image
	data []byte
}

type figureTexture struct {
	raster atomic.Pointer[figureRaster]
}

func (p *figureTexture) Bounds() image.Rectangle {
	if r := p.raster.Load(); r != nil {
		return r.img.Bounds()
	}
	return image.Rectangle{}
}

func rasterOf(canvas figureCanvas) figureRaster {
	switch p := canvas.(type) {
	case *figureTexture:
		if r := p.raster.Load(); r != nil {
			return *r
		}
	case image.Image:
		return figureRaster{img: p}
	}
	return figureRaster{}
}

func (p *figureTexture) forget() { p.raster.Store(nil) }

func (r figureReply) release(ledger *figure.PixelLedger) {
	if p, ok := r.img.(*figureTexture); ok {
		p.forget()
		ledger.Discharge(p)
	}
}

func (t *Transcript) figureLedger() *figure.PixelLedger {
	if t.figurePixels != nil {
		return t.figurePixels
	}
	return figure.SharedPixels
}

type figureFetch struct {
	cancel context.CancelFunc
	seen   uint64
	reply  atomic.Pointer[figureReply]
}

func (f *figureFetch) publish(ledger *figure.PixelLedger, result figureReadResult, err error) {
	reply := figureReply{err: err}
	if err == nil && f.reply.Load() == nil {
		reply = decodeFigurePNG(result, ledger)
	}
	if !f.reply.CompareAndSwap(nil, &reply) {
		reply.release(ledger)
	}
}

func (t *Transcript) cancelFigureFetch(key string) {
	if f := t.figureFetches[key]; f != nil {
		delete(t.figureFetches, key)
		f.cancel()
		if reply := f.reply.Swap(&figureReply{err: context.Canceled}); reply != nil {
			reply.release(t.figureLedger())
		}
	}
}

func (t *Transcript) figureDark() bool {
	c := t.palette.Canvas
	lum := 0.2126*float64(c.R) + 0.7152*float64(c.G) + 0.0722*float64(c.B)
	return lum < 128
}

func (t *Transcript) figureFetchKey(f *frame, b document.Block, kind string) (string, figureReadParams) {
	display := b.Kind == document.KindMath
	item := b.Key.Document.Item
	at := -1
	var runStart *int
	if len(b.Containers) != 0 {
		at = b.Key.Span.Start
		runStart = new(at)
	}
	scale := f.gtx.Metric.PxPerDp
	if scale <= 0 {
		scale = 1
	}
	dark := t.figureDark()
	key := item + "|" + b.Key.BlockID + "|" + strconv.Itoa(at) + "|" + kind + "|" +
		strconv.FormatBool(dark) + "|" + strconv.Itoa(int(scale*2)) + "|" + strconv.FormatBool(display)
	params := figureReadParams{
		ThreadID: f.row.entry.Thread.Thread, ItemID: item, Generation: item,
		DialectRevision: marksani.DialectRevision, Block: b.Key.BlockID, RunStart: runStart,
		Kind:   kind,
		Inputs: figureInputs{Dark: dark, Palette: "dalgona", Scale: scale, Display: display},
	}
	return key, params
}

func (t *Transcript) cachedFigure(key string) (figureReply, bool) {
	reply, ok := t.figureResults[key]
	if !ok {
		return figureReply{}, false
	}
	if p, charged := reply.img.(*figureTexture); charged {
		t.figureLedger().Touch(p)
	}
	if reply.err != nil || rasterOf(reply.img).img != nil {
		t.figureRecency++
		reply.seen = t.figureRecency
		t.figureResults[key] = reply
		return reply, true
	}
	t.forgetFigure(key)
	return figureReply{}, false
}

func (t *Transcript) figureAsset(f *frame, b document.Block, s *figureState, kind string) (figureReply, bool) {
	key, params := t.figureFetchKey(f, b, kind)
	if s.key != key {
		s.drop()
	}
	s.key, s.params = key, params
	if reply, ok := t.cachedFigure(key); ok {
		return reply, true
	}
	if t.deps.Call == nil {
		return figureReply{err: errNoDocumentRPC}, true
	}
	link := t.linkFor(f.row.entry.Thread)
	if link.Endpoint == "" {
		return figureReply{}, false
	}
	if fetch := t.figureFetches[key]; fetch != nil {
		fetch.seen = t.figureClock
		return figureReply{}, false
	}
	if t.figureFetches == nil {
		t.figureFetches = make(map[string]*figureFetch)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	fetch := &figureFetch{cancel: cancel, seen: t.figureClock}
	t.figureFetches[key] = fetch
	call, wake, ledger := t.deps.Call, t.deps.Wake, t.figureLedger()
	go func() {
		defer cancel()
		var result figureReadResult
		err := call(ctx, link, rpc.MethodFigureRead, params, &result)
		if err == nil {
			err = ctx.Err()
		}
		fetch.publish(ledger, result, err)
		if wake != nil {
			wake()
		}
	}()
	return figureReply{}, false
}

func decodeFigurePNG(result figureReadResult, ledger *figure.PixelLedger) figureReply {
	if len(result.PNG) == 0 {
		return figureReply{err: errors.New("figure service returned no image")}
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(result.PNG))
	if err != nil {
		return figureReply{err: err}
	}
	if !validFigureImageSize(cfg) {
		return figureReply{err: fmt.Errorf("figure image size %dx%d is out of range", cfg.Width, cfg.Height)}
	}
	if ledger != nil && cfg.Width*cfg.Height > ledger.Limit()-cap(result.PNG) {
		return figureReply{err: errors.New("figure exceeds the shared pixel budget")}
	}
	img, err := png.Decode(bytes.NewReader(result.PNG))
	if err != nil {
		return figureReply{err: err}
	}
	reply := figureReply{
		img: img, width: result.Width, height: result.Height,
		baseline: result.Baseline, accessible: result.AccessibleText,
	}
	applyFigureImageSize(&reply, cfg)
	if ledger != nil {
		p := new(figureTexture)
		p.raster.Store(&figureRaster{img: img, data: result.PNG})
		if err := ledger.Charge(p, pngPixelBytes(img)+cap(result.PNG), p.forget); err != nil {
			return figureReply{err: err}
		}
		reply.img = p
	}
	return reply
}

func pngPixelBytes(img image.Image) int {
	switch p := img.(type) {
	case *image.Gray:
		return cap(p.Pix)
	case *image.Gray16:
		return cap(p.Pix)
	case *image.RGBA:
		return cap(p.Pix)
	case *image.RGBA64:
		return cap(p.Pix)
	case *image.NRGBA:
		return cap(p.Pix)
	case *image.NRGBA64:
		return cap(p.Pix)
	case *image.Paletted:
		return cap(p.Pix) + cap(p.Palette)*2*(strconv.IntSize/8)
	default:
		return img.Bounds().Dx() * img.Bounds().Dy() * 8
	}
}

func validFigureImageSize(cfg image.Config) bool {
	return cfg.Width > 0 && cfg.Height > 0 && cfg.Width <= 16384 && cfg.Height <= 16384 && cfg.Width*cfg.Height <= 64<<20
}

func applyFigureImageSize(reply *figureReply, cfg image.Config) {
	if reply.width == 0 {
		reply.width = cfg.Width
	}
	if reply.height == 0 {
		reply.height = cfg.Height
	}
}

func (t *Transcript) pollFigures() {
	for key, fetch := range t.figureFetches {
		if fetch.seen != t.figureClock {
			t.cancelFigureFetch(key)
			continue
		}
		reply := fetch.reply.Load()
		if reply == nil {
			continue
		}
		delete(t.figureFetches, key)
		fetch.cancel()
		t.retainFigure(key, *reply)
	}
}

func (t *Transcript) retainFigure(key string, entry figureReply) {
	t.forgetFigure(key)
	if entry.err == nil && rasterOf(entry.img).img == nil {
		return
	}
	if t.figureResults == nil {
		t.figureResults = make(map[string]figureReply)
	}
	if len(t.figureResults) >= figureResultLimit {
		var oldest string
		for k, r := range t.figureResults {
			if oldest == "" || r.seen < t.figureResults[oldest].seen {
				oldest = k
			}
		}
		t.forgetFigure(oldest)
	}
	t.figureRecency++
	entry.seen = t.figureRecency
	t.figureResults[key] = entry
}

func (t *Transcript) forgetFigure(key string) {
	reply, ok := t.figureResults[key]
	if !ok {
		return
	}
	delete(t.figureResults, key)
	reply.release(t.figureLedger())
	for _, s := range t.figures {
		if s.key == key {
			s.drop()
		}
	}
}

func (t *Transcript) retryFigure(key string) {
	t.cancelFigureFetch(key)
	t.forgetFigure(key)
}

func (t *Transcript) releaseFigures() {
	for key := range t.figureFetches {
		t.cancelFigureFetch(key)
	}
	for _, reply := range t.figureResults {
		reply.release(t.figureLedger())
	}
	clear(t.figureResults)
	for _, s := range t.figures {
		s.drop()
	}
	clear(t.figures)
}

func figureRasterAt(call func(ctx context.Context, link client.Link, method string, params, result any) error, link client.Link, params figureReadParams) func(io.Writer, float32) error {
	return func(w io.Writer, requested float32) error {
		data, err := fetchFigurePNG(call, link, params, requested)
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	}
}

func fetchFigurePNG(call func(ctx context.Context, link client.Link, method string, params, result any) error, link client.Link, params figureReadParams, scale float32) ([]byte, error) {
	if call == nil {
		return nil, errNoDocumentRPC
	}
	params.Inputs.Scale = scale
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var result figureReadResult
	if err := call(ctx, link, rpc.MethodFigureRead, params, &result); err != nil {
		return nil, err
	}
	reply := decodeFigurePNG(result, nil)
	if reply.err != nil {
		return nil, reply.err
	}
	return result.PNG, nil
}
