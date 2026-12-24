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
	"time"

	"github.com/gosuda/marksani"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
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
	img        image.Image
	data       []byte
	width      int
	height     int
	baseline   int
	accessible string
	err        error
}

func (t *Transcript) figureDark() bool {
	c := t.palette.Canvas
	lum := 0.2126*float64(c.R) + 0.7152*float64(c.G) + 0.0722*float64(c.B)
	return lum < 128
}

func (t *Transcript) figureFetchKey(f *frame, b document.Block, kind string, runStart *int, display bool) (string, figureReadParams) {
	item := b.Key.Document.Item
	at := -1
	if runStart != nil {
		at = *runStart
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

func (t *Transcript) figureAsset(f *frame, b document.Block, kind string, runStart *int, display bool) (string, figureReply, bool) {
	key, params := t.figureFetchKey(f, b, kind, runStart, display)
	if t.figureResults != nil {
		if reply, ok := t.figureResults[key]; ok {
			return key, reply, true
		}
	}
	if t.deps.Call == nil {
		return key, figureReply{err: errNoDocumentRPC}, true
	}
	link := t.linkFor(f.row.entry.Thread)
	if link.Endpoint == "" {
		return key, figureReply{}, false
	}
	if t.figureFetches == nil {
		t.figureFetches = map[string]chan figureReply{}
	}
	if _, flying := t.figureFetches[key]; flying {
		return key, figureReply{}, false
	}
	ch := make(chan figureReply, 1)
	t.figureFetches[key] = ch
	call := t.deps.Call
	wake := t.deps.Wake
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		var result figureReadResult
		err := call(ctx, link, rpc.MethodFigureRead, params, &result)
		reply := figureReply{err: err}
		if err == nil {
			reply = decodeFigurePNG(result)
		}
		ch <- reply
		if wake != nil {
			wake()
		}
	}()
	return key, figureReply{}, false
}

func decodeFigurePNG(result figureReadResult) figureReply {
	reply := figureReply{
		data: result.PNG, width: result.Width, height: result.Height,
		baseline: result.Baseline, accessible: result.AccessibleText,
	}
	if len(result.PNG) == 0 {
		reply.err = errors.New("figure service returned no image")
		return reply
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(result.PNG))
	if err != nil {
		reply.err = err
		return reply
	}
	if !validFigureImageSize(cfg) {
		reply.err = fmt.Errorf("figure image size %dx%d is out of range", cfg.Width, cfg.Height)
		return reply
	}
	img, err := png.Decode(bytes.NewReader(result.PNG))
	if err != nil {
		reply.err = err
		return reply
	}
	reply.img = img
	applyFigureImageSize(&reply, cfg)
	return reply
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
	for key, ch := range t.figureFetches {
		select {
		case reply := <-ch:
			if t.figureResults == nil {
				t.figureResults = map[string]figureReply{}
			}
			t.figureResults[key] = reply
			delete(t.figureFetches, key)
			if len(t.figureResults) > 128 {
				for old := range t.figureResults {
					delete(t.figureResults, old)
					break
				}
			}
		default:
		}
	}
}

func (t *Transcript) retryFigure(key string) {
	if key == "" {
		return
	}
	delete(t.figureResults, key)
	delete(t.figureFetches, key)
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
	reply := decodeFigurePNG(result)
	if reply.err != nil {
		return nil, reply.err
	}
	return reply.data, nil
}
