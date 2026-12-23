package figure

import (
	"bytes"
	"context"
	"encoding/binary"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	gomath "math"
	"slices"

	figmath "github.com/gosuda/dalgona/internal/figuremath"

	"github.com/gosuda/dalgona/internal/dal/diagram"
)

const (
	frameInit  = "init"
	frameReady = "ready"
	frameJob   = "job"
	frameRest  = "result"

	statusOK          = "ok"
	statusLimit       = "limit"
	statusUnsupported = "unsupported"
	statusCrash       = "crash"

	maxInitFrame   = 64 << 20
	maxJobFrame    = 2 << 20
	maxResultFrame = MaxResultBytes + (1 << 20)
	mathBaseSize   = 32.0
)

type frameHeader struct {
	Type     string  `json:"type"`
	Kind     string  `json:"kind,omitempty"`
	Dark     bool    `json:"dark,omitzero"`
	Palette  string  `json:"palette,omitempty"`
	Scale    float32 `json:"scale,omitzero"`
	MaxCols  int     `json:"maxCols,omitzero"`
	MaxRows  int     `json:"maxRows,omitzero"`
	Display  bool    `json:"display,omitzero"`
	MathLen  int     `json:"mathLen,omitzero"`
	TextLens []int   `json:"textLens,omitempty"`
	Status   string  `json:"status,omitempty"`
	Width    int     `json:"width,omitzero"`
	Height   int     `json:"height,omitzero"`
	Baseline int     `json:"baseline,omitzero"`
	Nodes    int     `json:"nodes,omitzero"`
	Edges    int     `json:"edges,omitzero"`
	Message  string  `json:"message,omitempty"`
}

type jobRequest struct {
	kind   Kind
	source []byte
	inputs RenderingInputs
}

type jobResult struct {
	status   string
	width    int
	height   int
	baseline int
	nodes    int
	edges    int
	message  string
	png      []byte
}

type resultHeader = frameHeader

type workerState struct {
	init    frameHeader
	body    []byte
	font    *figmath.Font
	text    figmath.TextFace
	loaded  bool
	loadErr error
}

type jobFunc func(state *workerState, job jobRequest) jobResult

func WorkerMain(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	_ = args
	_ = stderr
	return serveWorker(stdin, stdout, renderProductionJob)
}

func serveWorker(stdin io.Reader, stdout io.Writer, render jobFunc) int {
	state := &workerState{}
	for {
		header, body, err := readFrame(stdin, maxFrameForNext(state))
		if err != nil {
			if errors.Is(err, io.EOF) {
				return 0
			}
			return 1
		}
		if code := serveFrame(state, stdout, render, header, body); code >= 0 {
			return code
		}
	}
}

func maxFrameForNext(state *workerState) int {
	if !state.loaded && state.body == nil {
		return maxInitFrame
	}
	return maxJobFrame
}

func serveFrame(state *workerState, stdout io.Writer, render jobFunc, header frameHeader, body []byte) int {
	switch header.Type {
	case frameInit:
		state.init = header
		state.body = body
		if err := writeFrame(stdout, frameHeader{Type: frameReady}, nil); err != nil {
			return 1
		}
	case frameJob:
		result := renderJobSafely(state, render, jobFromFrame(header, body))
		if err := writeFrame(stdout, resultHeaderFrom(result), result.png); err != nil {
			return 1
		}
	default:
		return 1
	}
	return -1
}

func jobFromFrame(header frameHeader, body []byte) jobRequest {
	return jobRequest{
		kind: Kind(header.Kind), source: slices.Clone(body),
		inputs: RenderingInputs{
			Dark: header.Dark, Palette: header.Palette, Scale: header.Scale,
			MaxCols: header.MaxCols, MaxRows: header.MaxRows, Display: header.Display,
		},
	}
}

func resultHeaderFrom(result jobResult) frameHeader {
	return frameHeader{
		Type: frameRest, Status: result.status, Width: result.width, Height: result.height,
		Baseline: result.baseline, Nodes: result.nodes, Edges: result.edges, Message: result.message,
	}
}

func renderJobSafely(state *workerState, render jobFunc, job jobRequest) (result jobResult) {
	defer func() {
		if recovered := recover(); recovered != nil {
			result = jobResult{status: statusCrash, message: fmt.Sprintf("figure worker panic: %v", recovered)}
		}
	}()
	return render(state, job)
}

func renderProductionJob(state *workerState, job jobRequest) jobResult {
	switch job.kind {
	case KindMath:
		return renderMathJob(state, job)
	case KindMermaid, KindD2:
		return renderDiagramJob(job)
	default:
		return jobResult{status: statusUnsupported, message: "unsupported figure kind"}
	}
}

func (s *workerState) loadFonts() error {
	if s.loaded {
		return s.loadErr
	}
	s.loaded = true
	s.font, s.text, s.loadErr = parseWorkerFonts(s.init, s.body)
	return s.loadErr
}

func parseWorkerFonts(header frameHeader, body []byte) (*figmath.Font, figmath.TextFace, error) {
	if header.MathLen <= 0 || header.MathLen > len(body) {
		return nil, nil, errors.New("math font is not configured")
	}
	font, err := figmath.ParseFont(body[:header.MathLen])
	if err != nil {
		return nil, nil, err
	}
	text, err := workerTextFace(header, body)
	if err != nil {
		return nil, nil, err
	}
	return font, text, nil
}

func workerTextFace(header frameHeader, body []byte) (figmath.TextFace, error) {
	faces := textFaceBytes(header, body)
	if len(faces) == 0 {
		faces = [][]byte{body[:header.MathLen]}
	}
	return figmath.NewTextFont(faces...)
}

func textFaceBytes(header frameHeader, body []byte) [][]byte {
	faces := make([][]byte, 0, len(header.TextLens))
	at := header.MathLen
	for _, size := range header.TextLens {
		if size < 0 || at+size > len(body) {
			return nil
		}
		faces = append(faces, body[at:at+size])
		at += size
	}
	return faces
}

func renderMathJob(state *workerState, job jobRequest) jobResult {
	if err := state.loadFonts(); err != nil {
		return unsupportedResult(err)
	}
	formula, err := figmath.Parse(string(job.source))
	if err != nil {
		return mathErrorResult(err)
	}
	layout, err := state.font.Layout(formula, figmath.Options{
		Size: mathBaseSize, Display: job.inputs.Display, Text: state.text,
	})
	if err != nil {
		return mathErrorResult(err)
	}
	return mathPNGLayout(layout, job.inputs)
}

func mathErrorResult(err error) jobResult {
	if mathErr, ok := errors.AsType[*figmath.Error](err); ok && mathErr.Code == figmath.CodeLimit {
		return jobResult{status: statusLimit, message: err.Error()}
	}
	return jobResult{status: statusUnsupported, message: err.Error()}
}

func unsupportedResult(err error) jobResult {
	return jobResult{status: statusUnsupported, message: err.Error()}
}

func mathScale(inputs RenderingInputs) float32 {
	if inputs.Scale <= 0 {
		return DefaultMathScale
	}
	return inputs.Scale
}

func mathPNGLayout(layout *figmath.Layout, inputs RenderingInputs) jobResult {
	scale := mathScale(inputs)
	width, height, over := mathPixelSize(layout, scale)
	if over || width <= 0 || height <= 0 {
		return jobResult{status: statusLimit, message: "formula PNG exceeds pixel limit"}
	}
	var buf bytes.Buffer
	if err := layout.WritePNG(&buf, scale); err != nil {
		return jobResult{status: statusLimit, message: err.Error()}
	}
	baseline := int(gomath.Round(float64(layout.Ascent * scale)))
	return jobResult{
		status: statusOK, width: width, height: height, baseline: baseline, png: buf.Bytes(),
	}
}

func mathPixelSize(layout *figmath.Layout, scale float32) (int, int, bool) {
	if invalidScale(scale) {
		return 0, 0, true
	}
	wf := gomath.Ceil(float64(layout.Width * scale))
	hf := gomath.Ceil(float64((layout.Ascent + layout.Descent) * scale))
	if floatDimensionOver(wf) || floatDimensionOver(hf) {
		return 0, 0, true
	}
	width := int(wf)
	height := int(hf)
	over := width > MaxPixels/height
	return width, height, over
}

func floatDimensionOver(v float64) bool {
	return gomath.IsNaN(v) || gomath.IsInf(v, 0) || v <= 0 || v > MaxPixels
}

func renderDiagramJob(job jobRequest) jobResult {
	result, err := diagram.RenderPNG(context.Background(), diagram.PNGRequest{
		Kind: diagram.Kind(job.kind), Source: string(job.source),
		Dark: job.inputs.Dark, Palette: job.inputs.Palette,
		MaxCols: job.inputs.MaxCols, MaxRows: job.inputs.MaxRows,
	})
	if err != nil {
		return diagramErrorResult(err)
	}
	return jobResult{
		status: statusOK, width: result.Width, height: result.Height, baseline: result.Height,
		nodes: result.Nodes, edges: result.Edges, png: result.PNG,
	}
}

func diagramErrorResult(err error) jobResult {
	if isDiagramLimit(err) {
		return jobResult{status: statusLimit, message: err.Error()}
	}
	return jobResult{status: statusUnsupported, message: err.Error()}
}

func isDiagramLimit(err error) bool {
	return errors.Is(err, diagram.ErrTooLarge) ||
		errors.Is(err, diagram.ErrTooManyNodes) ||
		errors.Is(err, diagram.ErrTooManyEdges) ||
		errors.Is(err, diagram.ErrTooManyPixels) ||
		errors.Is(err, diagram.ErrResultTooLarge)
}

func decodePNGConfig(r io.Reader) (image.Config, error) {
	return png.DecodeConfig(r)
}

func writeInitFrame(w io.Writer, mathFont []byte, textFaces [][]byte) error {
	body := slices.Concat(mathFont, slices.Concat(textFaces...))
	header := frameHeader{Type: frameInit, MathLen: len(mathFont)}
	for _, face := range textFaces {
		header.TextLens = append(header.TextLens, len(face))
	}
	return writeFrame(w, header, body)
}

func writeJobFrame(w io.Writer, ref Ref, source []byte) error {
	header := frameHeader{
		Type: frameJob, Kind: string(ref.Kind),
		Dark: ref.Inputs.Dark, Palette: ref.Inputs.Palette, Scale: ref.Inputs.Scale,
		MaxCols: ref.Inputs.MaxCols, MaxRows: ref.Inputs.MaxRows, Display: ref.Inputs.Display,
	}
	return writeFrame(w, header, source)
}

func readResultFrame(r io.Reader) (resultHeader, []byte, error) {
	header, body, err := readFrame(r, maxResultFrame)
	if err != nil {
		return resultHeader{}, nil, err
	}
	if header.Type != frameRest {
		return header, body, fmt.Errorf("unexpected worker frame %q", header.Type)
	}
	return header, body, nil
}

func writeFrame(w io.Writer, header frameHeader, body []byte) error {
	payload, err := framePayload(header, body)
	if err != nil {
		return err
	}
	length := len(payload)
	if length < 0 || length > maxInitFrame {
		return errors.New("worker frame payload too large")
	}
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(length))
	if _, writeErr := w.Write(lenBuf[:]); writeErr != nil {
		return writeErr
	}
	if _, writeErr := w.Write(payload); writeErr != nil {
		return writeErr
	}
	return nil
}

func framePayload(header frameHeader, body []byte) ([]byte, error) {
	head, err := json.Marshal(header)
	if err != nil {
		return nil, err
	}
	headLen := len(head)
	if headLen < 0 || headLen > maxJobFrame {
		return nil, errors.New("worker frame header too large")
	}
	payload := make([]byte, 4+len(head)+len(body))
	binary.BigEndian.PutUint32(payload[:4], uint32(headLen))
	copy(payload[4:], head)
	copy(payload[4+len(head):], body)
	return payload, nil
}

func readFrame(r io.Reader, limit int) (frameHeader, []byte, error) {
	var lenBuf [4]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return frameHeader{}, nil, err
	}
	size := int(binary.BigEndian.Uint32(lenBuf[:]))
	if size < 4 || size > limit {
		return frameHeader{}, nil, fmt.Errorf("worker frame size %d out of range", size)
	}
	payload := make([]byte, size)
	if _, err := io.ReadFull(r, payload); err != nil {
		return frameHeader{}, nil, err
	}
	return decodeFramePayload(payload)
}

func decodeFramePayload(payload []byte) (frameHeader, []byte, error) {
	headLen := int(binary.BigEndian.Uint32(payload[:4]))
	if headLen < 0 || 4+headLen > len(payload) {
		return frameHeader{}, nil, errors.New("worker frame header out of range")
	}
	var header frameHeader
	if err := json.Unmarshal(payload[4:4+headLen], &header); err != nil {
		return frameHeader{}, nil, err
	}
	return header, payload[4+headLen:], nil
}
