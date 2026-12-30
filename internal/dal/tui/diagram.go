package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/diagram"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/marksani"
)

var diagramBudget = diagram.DefaultTimeout

const diagramRenders = diagram.DefaultWorkers

type drawFunc func(ctx context.Context, kind, source string) (string, error)

type diagramMode uint8

const (
	diagramModeBoxArt diagramMode = iota
	diagramModeImage
	diagramModeSource
)

func (m diagramMode) label() string {
	switch m {
	case diagramModeBoxArt:
		return "box"
	case diagramModeImage:
		return "image"
	case diagramModeSource:
		return "source"
	}
	return "source"
}

type diagramEntry struct {
	kind        string
	source      string
	boxLines    []string
	imageLines  []string
	kittyUpload string
	itermSeq    string
	kittyID     uint32
	kittyGen    uint64
	imageProto  diagram.ImageProto
	sourceLines []string
	mode        diagramMode
}

func (d *diagramEntry) currentLines() []string {
	if d == nil {
		return nil
	}
	switch d.mode {
	case diagramModeImage:
		if len(d.imageLines) > 0 {
			return d.imageLines
		}
	case diagramModeBoxArt:
		if len(d.boxLines) > 0 {
			return d.boxLines
		}
	case diagramModeSource:
	}
	return d.sourceLines
}

func (d *diagramEntry) isImage() bool {
	return d != nil && d.mode == diagramModeImage && len(d.imageLines) > 0
}

func (d *diagramEntry) cycleMode() bool {
	if d == nil {
		return false
	}
	order := d.availableModes()
	if len(order) < 2 {
		return false
	}
	idx := slices.Index(order, d.mode)
	d.mode = order[(idx+1)%len(order)]
	return true
}

func (d *diagramEntry) availableModes() []diagramMode {
	var modes []diagramMode
	if len(d.boxLines) > 0 {
		modes = append(modes, diagramModeBoxArt)
	}
	if len(d.imageLines) > 0 {
		modes = append(modes, diagramModeImage)
	}
	modes = append(modes, diagramModeSource)
	return modes
}

type renderedMsg struct {
	key     string
	lines   []string
	diagram *diagramEntry
}

type heldCommit struct {
	key     string
	lines   []string
	waiting bool
	root    string
	summary *row
}

func (m *model) diagramRenderer() *diagram.Renderer {
	if m.out.diagrams != nil {
		return m.out.diagrams
	}
	opts := diagram.Options{
		Timeout:      diagramBudget,
		MaxWorkers:   diagramRenders,
		CacheEntries: diagram.DefaultCacheEntries,
	}
	if m.out.draw != nil {
		opts.RunFunc = wrapDrawFunc(m.out.draw)
	}
	m.out.diagrams = diagram.NewRenderer(opts)
	return m.out.diagrams
}

func wrapDrawFunc(draw drawFunc) func(context.Context, diagram.Request, uint32) (diagram.Result, error) {
	return func(ctx context.Context, req diagram.Request, _ uint32) (diagram.Result, error) {
		type drawn struct {
			art string
			err error
		}
		done := make(chan drawn, 1)
		go func() {
			defer func() {
				if r := recover(); r != nil {
					done <- drawn{err: fmt.Errorf("render panic: %v", r)}
				}
			}()
			art, err := draw(ctx, string(req.Kind), req.Source)
			done <- drawn{art: art, err: err}
		}()
		select {
		case out := <-done:
			if out.err != nil {
				return diagram.Result{BoxErr: out.err.Error()}, nil
			}
			return diagram.Result{BoxArt: out.art}, nil
		case <-ctx.Done():
			return diagram.Result{}, ctx.Err()
		}
	}
}

func (m *model) diagramRequest(kind, source string) diagram.Request {
	maxCols := max(20, terminalWidth(m.screen.width)-len(rowGutter))
	maxRows := reviewBodyRows(max(12, m.screen.height))
	palette := m.screen.dockTheme().name
	dark := palette == themeNight || palette == themeSoftNight
	proto := diagram.ImageProto(m.screen.imgProto)
	return diagram.Request{
		Kind:      diagram.Kind(kind),
		Source:    source,
		MaxCols:   maxCols,
		MaxRows:   maxRows,
		Dark:      dark,
		Palette:   string(palette),
		Proto:     proto,
		WantImage: proto != diagram.ProtoNone,
	}
}

func splitDiagramImage(proto diagram.ImageProto, lines []string) ([]string, string) {
	if proto != diagram.ProtoIterm || len(lines) == 0 || lines[0] == "" {
		return lines, ""
	}
	return make([]string, len(lines)), lines[0]
}

func diagramSourceCard(head string, source string) []string {
	return gutterCard(append([]string{head}, strings.Split(source, "\n")...))
}

func gutterCard(lines []string) []string {
	out := make([]string, 0, len(lines)+1)
	for _, line := range lines {
		if line != "" {
			line = rowGutter + line
		}
		out = append(out, line)
	}
	return append(out, "")
}

type figureSpec struct {
	threadID   string
	itemID     string
	generation string
	blockID    string
	runStart   *int
	kind       string
	lang       string
	source     string
	display    bool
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

func (m *model) figureHead(spec figureSpec) string {
	if spec.kind == "math" {
		return "formula"
	}
	return "diagram " + spec.lang
}

func (m *model) figurePlaceholderLines(spec figureSpec) []string {
	head := m.figureHead(spec) + m.iconSet().separator + "drawing"
	return diagramSourceCard(head, spec.source)
}

func (m *model) figureFallbackLines(spec figureSpec) []string {
	head := m.figureHead(spec) + m.iconSet().separator + "source"
	body := spec.source
	if spec.kind == "math" {
		body = formulaText(spec.source)
	}
	lines := append([]string{head}, m.wrapPlainLines(body, m.contentWidth())...)
	return gutterCard(lines)
}

func (m *model) allocateKittyID() uint32 {
	m.out.kittySeq++
	id := diagram.MinKittyImageID + m.out.kittySeq
	if id > (1<<24)-1 {
		m.out.kittySeq = 0
		id = diagram.MinKittyImageID
	}
	return id
}

func (m *model) commitFigureBlock(doc *docState, spec figureSpec, key string, reserved, insertAt int) int {
	placeholder := m.figurePlaceholderLines(spec)
	if !m.keepEntry(key, placeholder) {
		return insertAt
	}
	entries := m.out.entries
	if j := slices.IndexFunc(entries, func(e entry) bool { return e.key == key }); j >= 0 {
		entries[j].diagram = &diagramEntry{
			kind:        spec.kind,
			source:      spec.source,
			sourceLines: placeholder,
			mode:        diagramModeSource,
		}
	}
	held := heldCommit{key: key, waiting: true, root: m.linkRoot()}
	if reserved >= 0 {
		m.out.held = slices.Insert(m.out.held, insertAt, held)
		insertAt++
	} else {
		m.out.held = append(m.out.held, held)
	}
	var kittyID uint32
	if diagram.ImageProto(m.screen.imgProto) == diagram.ProtoKitty {
		kittyID = m.allocateKittyID()
	}
	m.out.launch = append(m.out.launch, m.fetchFigureCmd(spec, key, kittyID))
	return insertAt
}

func (m *model) fetchFigureCmd(spec figureSpec, key string, kittyID uint32) tea.Cmd {
	fallbackLines := m.figureFallbackLines(spec)
	proto := diagram.ImageProto(m.screen.imgProto)
	maxCols := m.contentWidth()
	maxRows := reviewBodyRows(max(12, m.screen.height))
	palette := m.screen.dockTheme().name
	dark := palette == themeNight || palette == themeSoftNight
	params := figureReadParams{
		ThreadID: spec.threadID, ItemID: spec.itemID, Generation: spec.generation,
		DialectRevision: marksani.DialectRevision, Block: spec.blockID, RunStart: spec.runStart, Kind: spec.kind,
		Inputs: figureInputs{
			Dark: dark, Palette: string(palette), Scale: 1,
			MaxCols: maxCols, MaxRows: maxRows, Display: spec.display,
		},
	}
	client, done := m.conn.client, m.conn.done
	return m.conn.link.scope(func() tea.Msg {
		diag := &diagramEntry{kind: spec.kind, source: spec.source, sourceLines: fallbackLines, mode: diagramModeSource}
		if client == nil {
			return renderedMsg{key: key, lines: fallbackLines, diagram: diag}
		}
		ctx, cancel := requestContext(done)
		defer cancel()
		var result rpc.FigureReadResult
		err := client.Call(ctx, rpc.MethodFigureRead, params, &result)
		lines, entry := figureResultLines(figureResultInput{
			spec: spec, result: result, err: err, proto: proto, kittyID: kittyID,
			maxCols: maxCols, maxRows: maxRows, fallbackLines: fallbackLines,
		})
		return renderedMsg{key: key, lines: lines, diagram: entry}
	})
}

type figureResultInput struct {
	spec          figureSpec
	result        rpc.FigureReadResult
	err           error
	proto         diagram.ImageProto
	kittyID       uint32
	maxCols       int
	maxRows       int
	fallbackLines []string
}

func figureResultLines(input figureResultInput) ([]string, *diagramEntry) {
	spec, result, err, proto, kittyID, maxCols, maxRows, fallbackLines := input.spec, input.result, input.err, input.proto, input.kittyID, input.maxCols, input.maxRows, input.fallbackLines
	diag := &diagramEntry{kind: spec.kind, source: spec.source, sourceLines: fallbackLines, mode: diagramModeSource}
	if err != nil || len(result.PNG) == 0 || result.Reason != "" {
		return fallbackLines, diag
	}
	cols := figureCells(result.Width, 10, maxCols)
	rows := figureCells(result.Height, 20, maxRows)
	switch proto {
	case diagram.ProtoKitty:
		upload, lines, encErr := diagram.EncodeKitty(result.PNG, kittyID, cols, rows)
		if encErr != nil {
			return fallbackLines, diag
		}
		diag.imageLines = lines
		diag.kittyUpload = upload
		diag.kittyID = kittyID
		diag.imageProto = proto
		diag.mode = diagramModeImage
	case diagram.ProtoIterm:
		lines, encErr := diagram.EncodeIterm(spec.kind+".png", result.PNG, cols, rows)
		if encErr != nil {
			return fallbackLines, diag
		}
		imageLines, seq := splitDiagramImage(proto, lines)
		diag.imageLines = imageLines
		diag.itermSeq = seq
		diag.imageProto = proto
		diag.mode = diagramModeImage
	case diagram.ProtoNone:
		return fallbackLines, diag
	}
	return fallbackLines, diag
}

func figureCells(pixels, perCell, limit int) int {
	cells := max(1, pixels/perCell)
	if limit > 0 {
		cells = min(cells, limit)
	}
	return max(1, cells)
}

func (m *model) takeRenderCommands() tea.Cmd {
	if len(m.out.launch) == 0 {
		return nil
	}
	command := tea.Batch(m.out.launch...)
	m.out.launch = nil
	return command
}

func (m *model) applyRendered(msg renderedMsg) {
	i := slices.IndexFunc(m.out.held, func(h heldCommit) bool { return h.waiting && h.key == msg.key })
	if i < 0 {
		return
	}
	m.out.held[i] = heldCommit{lines: msg.lines, root: m.out.held[i].root}
	entries := m.out.entries
	if j := slices.IndexFunc(entries, func(e entry) bool { return e.key == msg.key }); j >= 0 {
		if msg.diagram != nil && msg.diagram.kittyUpload != "" {
			m.out.kittyGen++
			msg.diagram.kittyGen = m.out.kittyGen
		}
		updated := newEntry(msg.key, msg.lines)
		updated.diagram = msg.diagram
		entries[j] = updated
		if m.review != nil {
			m.fitReview()
		}
	}
	m.flushHeld()
}

func (m *model) heldLines() int {
	n := 0
	for _, held := range m.out.held {
		n += len(held.lines)
	}
	return n
}

func (m *model) trackKittyID(id uint32) {
	if id < diagram.MinKittyImageID || slices.Contains(m.out.kittyIDs, id) {
		return
	}
	m.out.kittyIDs = append(m.out.kittyIDs, id)
}

func (m *model) hasKittyUpload(key kittyUploadKey) bool {
	_, ok := m.out.kittyUploaded[key]
	return ok
}

func (m *model) recordKittyUpload(key kittyUploadKey) {
	if m.out.kittyUploaded == nil {
		m.out.kittyUploaded = make(map[kittyUploadKey]struct{})
	}
	m.out.kittyUploaded[key] = struct{}{}
}

func (m *model) kittyCleanupSequence() string {
	clear(m.out.kittyUploaded)
	if len(m.out.kittyIDs) == 0 {
		return ""
	}
	seq := diagram.KittyDeleteAll(m.out.kittyIDs)
	m.out.kittyIDs = nil
	return seq
}
