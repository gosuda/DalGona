package figure

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/png"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/d2lang/d2/d2target"
	"github.com/d2lang/d2/d2themes/d2themescatalog"
	elegantmermaid "github.com/gosuda/elegant-mermaid"
	"github.com/gosuda/marksani/diagram/d2"
	"github.com/gosuda/marksani/diagram/mermaid"

	"github.com/gosuda/dalgona/internal/dal/diagramtheme"
	"github.com/gosuda/dalgona/internal/dal/svgrender"
	"github.com/gosuda/dalgona/internal/figurenomnoml"
)

const (
	diagramCellLogicalWidth  = 10.0
	diagramCellLogicalHeight = 20.0
	diagramCellPixelWidth    = 20.0
	diagramCellPixelHeight   = 40.0
	diagramMaxRasterSide     = 3200.0
	diagramMinRasterScale    = 0.25
	diagramMaxRasterScale    = 2.0
	diagramXHeight           = 0.486
	diagramDefaultMaxCols    = 80
	diagramDefaultMaxRows    = 24
	diagramFitMaxRows        = 200
	diagramRegularWeight     = 400
	diagramEnginePad         = 100.0
	diagramTargetPad         = 16.0
	diagramRasterPixelBudget = 65536
)

var (
	errDiagramLimit       = errors.New("figure diagram exceeds limit")
	errUnsupportedKind    = errors.New("unsupported figure kind")
	errDiagramEmptyBounds = errors.New("diagram has empty bounds")
)

type diagramRaster struct {
	png    []byte
	width  int
	height int
}

func renderDiagramJob(state *workerState, job jobRequest) jobResult {
	if len(job.source) > SourceLimit {
		return jobResult{status: statusLimit, message: "figure source exceeds size limit"}
	}
	if job.kind == KindNomnoml {
		return renderNomnomlJob(state, job)
	}
	nodes, edges := countDiagramGraph(job.kind, job.source)
	if nodes > MaxNodes || edges > MaxEdges {
		return jobResult{status: statusLimit, message: "figure exceeds node or edge limit"}
	}
	svg, err := renderDiagramSVG(job)
	if err != nil {
		return diagramErrorResult(err)
	}
	faces, err := state.diagramTextFaces()
	if err != nil {
		return unsupportedResult(err)
	}
	result, err := rasterizeDiagramSVG(svg, diagramProfile(job.kind), faces, job.inputs)
	if err != nil {
		return diagramErrorResult(err)
	}
	return jobResult{
		status: statusOK, width: result.width, height: result.height, baseline: result.height,
		nodes: nodes, edges: edges, png: result.png,
	}
}

func renderNomnomlJob(state *workerState, job jobRequest) jobResult {
	faces, err := state.diagramTextFaces()
	if err != nil {
		return unsupportedResult(err)
	}
	_, palette := diagramtheme.Resolve(job.inputs.Palette, job.inputs.Dark)
	theme := figurenomnoml.Theme{Stroke: palette.Text, Fill: palette.Surface, Tone: palette.Tone}
	var svg []byte
	var nodes, edges int
	if engine, engineErr := state.nomnomlEngine(); engineErr == nil {
		rendered, renderErr := engine.Render(context.Background(), string(job.source), theme)
		if renderErr != nil {
			return diagramErrorResult(renderErr)
		}
		svg, nodes, edges = rendered.SVG, rendered.Nodes, rendered.Edges
	} else {
		rendered, renderErr := figurenomnoml.Render(context.Background(), faces, string(job.source), theme)
		if renderErr != nil {
			return diagramErrorResult(renderErr)
		}
		svg, nodes, edges = rendered.SVG, rendered.Nodes, rendered.Edges
	}
	if nodes > MaxNodes || edges > MaxEdges {
		return jobResult{status: statusLimit, message: "figure exceeds node or edge limit"}
	}
	result, err := rasterizeDiagramSVG(svg, svgrender.ProfileNomnoml, faces, job.inputs)
	if err != nil {
		return diagramErrorResult(err)
	}
	return jobResult{
		status: statusOK, width: result.width, height: result.height, baseline: result.height,
		nodes: nodes, edges: edges, png: result.png,
	}
}

func renderDiagramSVG(job jobRequest) ([]byte, error) {
	name, palette := diagramtheme.Resolve(job.inputs.Palette, job.inputs.Dark)
	switch job.kind {
	case KindMermaid:
		return (mermaid.Engine{}).SVG(context.Background(), job.source, mermaid.Options{Theme: mermaidTheme(name, palette), Background: palette.Canvas})
	case KindD2:
		themeID := d2themescatalog.NeutralDefault.ID
		if palette.Dark {
			themeID = d2themescatalog.DarkFlagshipTerrastruct.ID
		}
		return (d2.Engine{}).SVG(context.Background(), job.source, d2.Options{ThemeID: &themeID, ThemeOverrides: d2ThemeOverrides(palette)})
	case KindSVG:
		return slices.Clone(job.source), nil
	case KindMath, KindNomnoml:
		return nil, errUnsupportedKind
	default:
		return nil, errUnsupportedKind
	}
}

func mermaidTheme(name string, palette diagramtheme.Palette) string {
	switch name {
	case diagramtheme.PaletteNight:
		return "elegant-dark"
	case diagramtheme.PaletteSoftNight:
		return "github-dark"
	case diagramtheme.PaletteDay:
		return "elegant-light"
	case diagramtheme.PaletteSoftDay:
		return "github-light"
	default:
		if palette.Dark {
			return "elegant-dark"
		}
		return "elegant-light"
	}
}

func d2ThemeOverrides(palette diagramtheme.Palette) *d2target.ThemeOverrides {
	text := palette.Text
	dim := palette.Dim
	faint := palette.Faint
	strong := palette.Strong
	line := palette.Line
	surface := palette.Surface
	canvas := palette.Canvas
	tone := palette.Tone
	accentText := palette.AccentText
	return &d2target.ThemeOverrides{
		N1:  &text,
		N2:  &dim,
		N3:  &faint,
		N4:  &strong,
		N5:  &line,
		N6:  &surface,
		N7:  &canvas,
		B1:  &strong,
		B2:  &accentText,
		B3:  &line,
		B4:  &tone,
		B5:  &surface,
		B6:  &surface,
		AA2: &accentText,
		AA4: &tone,
		AA5: &surface,
		AB4: &tone,
		AB5: &surface,
	}
}

func diagramProfile(kind Kind) svgrender.Profile {
	if kind == KindSVG {
		return svgrender.ProfileSVG
	}
	if kind == KindD2 {
		return svgrender.ProfileD2
	}
	if kind == KindNomnoml {
		return svgrender.ProfileNomnoml
	}
	return svgrender.ProfileMermaid
}

func diagramErrorResult(err error) jobResult {
	if isDiagramLimitError(err) {
		return jobResult{status: statusLimit, message: err.Error()}
	}
	return jobResult{status: statusUnsupported, message: err.Error()}
}

func isDiagramLimitError(err error) bool {
	if errors.Is(err, errDiagramLimit) {
		return true
	}
	if errors.Is(err, elegantmermaid.ErrTooLarge) || errors.Is(err, elegantmermaid.ErrOverflow) {
		return true
	}
	failure := svgrender.FailureOf(err)
	return failure != nil && failure.Code == svgrender.FailureLimit
}

func (s *workerState) diagramTextFaces() (*svgrender.TextFaces, error) {
	if s.diagramLoaded {
		return s.svgFaces, s.svgFacesErr
	}
	s.diagramLoaded = true
	s.svgFaces, s.svgFacesErr = buildDiagramTextFaces(s.init, s.body)
	return s.svgFaces, s.svgFacesErr
}

func (s *workerState) nomnomlEngine() (*figurenomnoml.Engine, error) {
	if s.nomnoml != nil {
		return s.nomnoml, nil
	}
	faces, err := s.diagramTextFaces()
	if err != nil {
		return nil, err
	}
	engine, err := figurenomnoml.NewEngine(context.Background(), faces)
	if err != nil {
		return nil, err
	}
	s.nomnoml = engine
	return engine, nil
}

func buildDiagramTextFaces(header frameHeader, body []byte) (*svgrender.TextFaces, error) {
	faces := textFaceBytes(header, body)
	if len(faces) == 0 {
		if header.MathLen <= 0 || header.MathLen > len(body) {
			return nil, errors.New("diagram text faces are not configured")
		}
		faces = [][]byte{body[:header.MathLen]}
	}
	face := faces[0]
	return svgrender.NewTextFaces(svgrender.Fonts{
		Sans: map[int][]byte{diagramRegularWeight: face},
		Mono: map[int][]byte{diagramRegularWeight: face},
	})
}

func rasterizeDiagramSVG(svg []byte, profile svgrender.Profile, faces *svgrender.TextFaces, inputs RenderingInputs) (diagramRaster, error) {
	maxCols := inputs.MaxCols
	maxRows := inputs.MaxRows
	list, err := svgrender.DecodeSVG(svg, svgrender.DecodeOptions{Profile: profile, Scale: 1, XHeight: diagramXHeight})
	if err != nil {
		return diagramRaster{}, err
	}
	if list.Width <= 0 || list.Height <= 0 {
		return diagramRaster{}, errDiagramEmptyBounds
	}
	cropDiagramPadding(list, profile, faces)
	if maxCols <= 0 {
		maxCols = diagramDefaultMaxCols
	}
	if maxRows <= 0 {
		maxRows = diagramDefaultMaxRows
	}
	scale := diagramRasterScale(float64(list.Width), float64(list.Height), maxCols, maxRows)
	if diagramPixelsOver(float64(list.Width), float64(list.Height), scale) {
		return diagramRaster{}, fmt.Errorf("%w: PNG exceeds pixel limit", errDiagramLimit)
	}
	var buf bytes.Buffer
	if err := svgrender.WritePNG(&buf, list, faces, scale); err != nil {
		return diagramRaster{}, err
	}
	return diagramPNGResult(buf.Bytes())
}

func cropDiagramPadding(list *svgrender.List, profile svgrender.Profile, faces *svgrender.TextFaces) {
	if list == nil || profile != svgrender.ProfileD2 || faces == nil {
		return
	}
	crop := float32(diagramEnginePad - diagramTargetPad)
	if lim := diagramContentMinInset(list, faces) - diagramTargetPad; lim < crop {
		crop = lim
	}
	if crop <= 0 {
		return
	}
	ops := make([]svgrender.Op, 0, len(list.Ops)+2)
	ops = append(ops, svgrender.Op{Kind: svgrender.OpTransform, Transform: svgrender.Affine{A: 1, D: 1, E: -crop, F: -crop}})
	ops = append(ops, list.Ops...)
	ops = append(ops, svgrender.Op{Kind: svgrender.OpPop})
	list.Ops = ops
	list.Width -= 2 * crop
	list.Height -= 2 * crop
}

type diagramBounds struct {
	minX, minY, maxX, maxY float32
	found                  bool
}

func newDiagramBounds() diagramBounds {
	m := float32(math.MaxFloat32)
	return diagramBounds{minX: m, minY: m, maxX: -m, maxY: -m}
}

func (b *diagramBounds) include(v svgrender.Point) {
	b.found = true
	b.minX, b.minY = min(b.minX, v.X), min(b.minY, v.Y)
	b.maxX, b.maxY = max(b.maxX, v.X), max(b.maxY, v.Y)
}

func (b *diagramBounds) inset(list *svgrender.List) float32 {
	if !b.found {
		return 0
	}
	return min(b.minX, b.minY, list.Width-b.maxX, list.Height-b.maxY)
}

func diagramContentMinInset(list *svgrender.List, faces *svgrender.TextFaces) float32 {
	bounds := newDiagramBounds()
	stack := []svgrender.Affine{svgrender.Identity()}
	for _, op := range list.Ops {
		stack = applyDiagramOp(list, faces, stack, op, &bounds)
	}
	return bounds.inset(list)
}

func diagramStackTop(stack []svgrender.Affine) svgrender.Affine {
	return stack[len(stack)-1]
}

func applyDiagramOp(list *svgrender.List, faces *svgrender.TextFaces, stack []svgrender.Affine, op svgrender.Op, bounds *diagramBounds) []svgrender.Affine {
	top := diagramStackTop(stack)
	switch op.Kind {
	case svgrender.OpTransform:
		return append(stack, composeDiagramAffine(top, op.Transform))
	case svgrender.OpClip, svgrender.OpOpacity:
		return append(stack, top)
	case svgrender.OpPop:
		if len(stack) > 1 {
			return stack[:len(stack)-1]
		}
	case svgrender.OpFill:
		includeDiagramFill(list, op, top, bounds)
	case svgrender.OpText:
		includeDiagramText(list, op, top, bounds, faces)
	case svgrender.OpImage:
		includeDiagramImage(list, op, top, bounds)
	}
	return stack
}

func includeDiagramFill(list *svgrender.List, op svgrender.Op, transform svgrender.Affine, bounds *diagramBounds) {
	if int(op.Index) < 0 || int(op.Index) >= len(list.Paths) {
		return
	}
	p := list.Paths[op.Index]
	lo, hi := diagramPointsBounds(p.Points, transform)
	if len(p.Points) > 0 && diagramCoversList(list, lo, hi) {
		return
	}
	for _, pt := range p.Points {
		bounds.include(transform.Apply(pt))
	}
}

func diagramPointsBounds(points []svgrender.Point, transform svgrender.Affine) (svgrender.Point, svgrender.Point) {
	lo, hi := svgrender.Point{X: math.MaxFloat32, Y: math.MaxFloat32}, svgrender.Point{X: -math.MaxFloat32, Y: -math.MaxFloat32}
	for _, pt := range points {
		v := transform.Apply(pt)
		lo = svgrender.Point{X: min(lo.X, v.X), Y: min(lo.Y, v.Y)}
		hi = svgrender.Point{X: max(hi.X, v.X), Y: max(hi.Y, v.Y)}
	}
	return lo, hi
}

func diagramCoversList(list *svgrender.List, lo, hi svgrender.Point) bool {
	return lo.X <= 1 && lo.Y <= 1 && hi.X >= list.Width-1 && hi.Y >= list.Height-1
}

func includeDiagramText(list *svgrender.List, op svgrender.Op, transform svgrender.Affine, bounds *diagramBounds, faces *svgrender.TextFaces) {
	if int(op.Index) < 0 || int(op.Index) >= len(list.Chunks) {
		return
	}
	box := diagramTextBox(list.Chunks[op.Index], faces)
	includeDiagramRect(transform, bounds, box.Min, box.Max)
}

func includeDiagramImage(list *svgrender.List, op svgrender.Op, transform svgrender.Affine, bounds *diagramBounds) {
	if int(op.Index) < 0 || int(op.Index) >= len(list.Tiles) {
		return
	}
	b := list.Tiles[op.Index].Bounds
	includeDiagramRect(transform, bounds, b.Min, b.Max)
}

func includeDiagramRect(transform svgrender.Affine, bounds *diagramBounds, minPt, maxPt svgrender.Point) {
	corners := []svgrender.Point{minPt, maxPt, {X: minPt.X, Y: maxPt.Y}, {X: maxPt.X, Y: minPt.Y}}
	for _, c := range corners {
		bounds.include(transform.Apply(c))
	}
}

func diagramTextBox(chunk svgrender.TextChunk, faces *svgrender.TextFaces) svgrender.Rect {
	width := float32(0)
	ascent, descent := float32(0), float32(0)
	shiftX, shiftY := float32(0), float32(0)
	for _, run := range chunk.Runs {
		m := faces.Face(int(run.Weight), run.Face == svgrender.FaceMono).MeasureText(run.Text, run.Size)
		width += run.Shift.X + m.Width
		ascent = max(ascent, m.Ascent)
		descent = max(descent, m.Descent)
		shiftX = max(shiftX, absDiagramFloat(run.Shift.X))
		shiftY = max(shiftY, absDiagramFloat(run.Shift.Y))
	}
	start := chunk.Origin.X
	switch chunk.Anchor {
	case svgrender.AnchorStart:
	case svgrender.AnchorMiddle:
		start -= width / 2
	case svgrender.AnchorEnd:
		start -= width
	}
	height := ascent + descent
	return svgrender.Rect{
		Min: svgrender.Point{X: start - shiftX, Y: chunk.Origin.Y - height - shiftY},
		Max: svgrender.Point{X: start + width + shiftX, Y: chunk.Origin.Y + height + shiftY},
	}
}

func absDiagramFloat(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

func composeDiagramAffine(outer, inner svgrender.Affine) svgrender.Affine {
	return svgrender.Affine{
		A: outer.A*inner.A + outer.C*inner.B,
		B: outer.B*inner.A + outer.D*inner.B,
		C: outer.A*inner.C + outer.C*inner.D,
		D: outer.B*inner.C + outer.D*inner.D,
		E: outer.A*inner.E + outer.C*inner.F + outer.E,
		F: outer.B*inner.E + outer.D*inner.F + outer.F,
	}
}

func diagramPNGResult(pngBytes []byte) (diagramRaster, error) {
	if len(pngBytes) > MaxResultBytes {
		return diagramRaster{}, fmt.Errorf("%w: PNG exceeds result size limit", errDiagramLimit)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(pngBytes))
	if err != nil {
		return diagramRaster{}, err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > MaxPixels || cfg.Height > MaxPixels || cfg.Width > MaxPixels/cfg.Height {
		return diagramRaster{}, fmt.Errorf("%w: PNG exceeds pixel limit", errDiagramLimit)
	}
	return diagramRaster{png: pngBytes, width: cfg.Width, height: cfg.Height}, nil
}

func diagramPixelsOver(w, h float64, scale float32) bool {
	wf := math.Ceil(w * float64(scale))
	hf := math.Ceil(h * float64(scale))
	return floatDimensionOver(wf) || floatDimensionOver(hf) || wf > float64(MaxPixels)/hf
}

func diagramRasterScale(w, h float64, maxCols, maxRows int) float32 {
	maxRows = min(max(maxRows, 1), diagramFitMaxRows)
	maxCols = max(maxCols, 1)
	natCols := math.Ceil(w / diagramCellLogicalWidth)
	natRows := math.Ceil(h / diagramCellLogicalHeight)
	ratio := math.Min(1, math.Min(float64(maxCols)/natCols, float64(maxRows)/natRows))
	cols := clampDiagramInt(int(math.Round(natCols*ratio)), 1, maxCols)
	rows := clampDiagramInt(int(math.Round(natRows*ratio)), 1, maxRows)
	pxScale := math.Min((float64(cols)*diagramCellPixelWidth)/w, (float64(rows)*diagramCellPixelHeight)/h)
	pxScale = math.Min(pxScale, math.Min(diagramMaxRasterSide/w, diagramMaxRasterSide/h))
	pxScale = math.Max(diagramMinRasterScale, math.Min(diagramMaxRasterScale, pxScale))
	if budgetScale := math.Sqrt(diagramRasterPixelBudget / (w * h)); budgetScale >= diagramMinRasterScale && budgetScale < pxScale {
		pxScale = budgetScale
	}
	return float32(pxScale)
}

func clampDiagramInt(v, lo, hi int) int {
	return min(max(v, lo), hi)
}

func countDiagramGraph(kind Kind, source []byte) (int, int) {
	if kind == KindSVG {
		return 0, 0
	}
	if kind == KindD2 {
		return countD2Graph(string(source))
	}
	return countMermaidGraph(string(source))
}

var mermaidKeywords = map[string]bool{
	"graph": true, "flowchart": true, "sequencediagram": true, "classdiagram": true,
	"statediagram": true, "statediagram-v2": true, "erdiagram": true, "pie": true,
	"gitgraph": true, "mindmap": true, "timeline": true, "quadrantdchart": true,
	"requirementdiagram": true, "c4context": true, "c4container": true, "c4component": true,
	"td": true, "tb": true, "bt": true, "lr": true, "rl": true, "title": true,
}

var mermaidArrows = []string{
	"<|--|", "<|..", "..|>", "<|--", "--|>", "..>", "<-->", "<--", "-->", "-.->", "==>", "<==>", "---", "===", "--x", "--o", "--)", "<->", "->>", "-->>", "->", "-x", "-)", "..", "--", "==",
}

func countMermaidGraph(source string) (int, int) {
	nodes := map[string]bool{}
	edges := 0
	inGitGraph := false
	commitSeq := 0
	for line := range strings.Lines(source) {
		clean := stripMermaidLabels(line)
		if fields := strings.Fields(clean); len(fields) > 0 && strings.ToLower(fields[0]) == "gitgraph" {
			inGitGraph = true
		}
		if inGitGraph {
			if isGitGraphMerge(clean) {
				edges++
				continue
			}
			if id, ok := gitGraphNodeID(clean, &commitSeq); ok {
				nodes[id] = true
				continue
			}
		}
		edges += countMermaidArrows(clean)
		collectMermaidNodes(clean, nodes)
	}
	return len(nodes), edges
}

func isGitGraphMerge(clean string) bool {
	fields := strings.Fields(clean)
	return len(fields) > 0 && strings.ToLower(fields[0]) == "merge"
}

func gitGraphNodeID(clean string, commits *int) (string, bool) {
	fields := strings.Fields(clean)
	if len(fields) == 0 {
		return "", false
	}
	switch strings.ToLower(fields[0]) {
	case "commit":
		*commits++
		return "commit#" + strconv.Itoa(*commits), true
	case "branch":
		if len(fields) > 1 {
			return "branch:" + strings.Trim(fields[1], "\"'"), true
		}
		return "branch#" + strconv.Itoa(*commits+1), true
	default:
		return "", false
	}
}

func collectMermaidNodes(line string, nodes map[string]bool) {
	for _, field := range strings.FieldsFunc(line, isMermaidSeparator) {
		for _, part := range splitMermaidField(field) {
			if id := mermaidNodeID(part); id != "" {
				nodes[id] = true
			}
		}
	}
}

func isMermaidSeparator(r rune) bool {
	return r == ' ' || r == '\t' || r == '\r' || r == ';' || r == ','
}

func splitMermaidField(field string) []string {
	parts := []string{field}
	for _, arrow := range mermaidArrows {
		next := make([]string, 0, len(parts))
		for _, part := range parts {
			next = append(next, strings.Split(part, arrow)...)
		}
		parts = next
	}
	return parts
}

func mermaidNodeID(part string) string {
	part = strings.Trim(part, " \t\r:\"'()[]{}<>|")
	end := 0
	for end < len(part) && isMermaidIDByte(part[end]) {
		end++
	}
	id := part[:end]
	if id == "" || mermaidKeywords[strings.ToLower(id)] {
		return ""
	}
	return id
}

func isMermaidIDByte(b byte) bool {
	return b == '_' || b == '-' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= 0x80
}

func countMermaidArrows(line string) int {
	count := 0
	for i := 0; i < len(line); {
		if arrow, ok := mermaidArrowAt(line, i); ok {
			count++
			i += len(arrow)
			continue
		}
		i++
	}
	return count
}

func mermaidArrowAt(line string, at int) (string, bool) {
	for _, arrow := range mermaidArrows {
		if strings.HasPrefix(line[at:], arrow) {
			return arrow, true
		}
	}
	return "", false
}

func stripMermaidLabels(line string) string {
	stripper := &labelStripper{}
	for _, r := range stripMermaidComment(line) {
		stripper.add(r)
	}
	return stripper.out.String()
}

type labelStripper struct {
	out    strings.Builder
	depth  int
	quoted bool
}

func (s *labelStripper) add(r rune) {
	if r == '"' {
		s.quoted = !s.quoted
		s.out.WriteRune(' ')
		return
	}
	if !s.quoted && s.opens(r) {
		s.depth++
		s.out.WriteRune(' ')
		return
	}
	if !s.quoted && s.depth > 0 && s.closes(r) {
		s.depth--
		s.out.WriteRune(' ')
		return
	}
	if s.depth == 0 && !s.quoted {
		s.out.WriteRune(r)
	}
}

func (labelStripper) opens(r rune) bool {
	return r == '[' || r == '(' || r == '{'
}

func (labelStripper) closes(r rune) bool {
	return r == ']' || r == ')' || r == '}'
}

func stripMermaidComment(line string) string {
	if before, _, ok := strings.Cut(line, "%%"); ok {
		return before
	}
	return line
}

var d2Connectors = []string{"<->", "->", "<-", "--"}

func countD2Graph(source string) (int, int) {
	nodes := map[string]bool{}
	edges := 0
	for _, stmt := range strings.FieldsFunc(stripD2Noise(source), isD2StatementBreak) {
		segments, ops := d2ConnectorSegments(stmt)
		edges += ops
		if ops > 0 {
			for _, segment := range segments {
				addD2Path(nodes, d2LeadingID(segment))
			}
			continue
		}
		addD2Declaration(nodes, stmt)
	}
	return len(nodes), edges
}

func isD2StatementBreak(r rune) bool {
	return r == '\n' || r == ';'
}

type d2NoiseStripper struct {
	quoted, comment bool
}

func stripD2Noise(source string) string {
	var out strings.Builder
	out.Grow(len(source))
	stripper := d2NoiseStripper{}
	for _, r := range source {
		stripper.step(&out, r)
	}
	return out.String()
}

func (s *d2NoiseStripper) step(out *strings.Builder, r rune) {
	if s.comment {
		s.stepComment(out, r)
		return
	}
	if s.quoted {
		s.stepQuoted(out, r)
		return
	}
	s.stepPlain(out, r)
}

func (s *d2NoiseStripper) stepComment(out *strings.Builder, r rune) {
	if r == '\n' {
		s.comment = false
		out.WriteRune(r)
	}
}

func (s *d2NoiseStripper) stepQuoted(out *strings.Builder, r rune) {
	out.WriteRune(' ')
	switch r {
	case '"':
		s.quoted = false
	case '\n':
		out.WriteRune(r)
	}
}

func (s *d2NoiseStripper) stepPlain(out *strings.Builder, r rune) {
	switch r {
	case '#':
		s.comment = true
		out.WriteRune(' ')
	case '"':
		s.quoted = true
		out.WriteRune(' ')
	default:
		out.WriteRune(r)
	}
}

func d2ConnectorSegments(stmt string) ([]string, int) {
	segments := []string{}
	rest := stmt
	count := 0
	for {
		at, op := d2ConnectorAt(rest)
		if at < 0 {
			break
		}
		segments = append(segments, rest[:at])
		rest = rest[at+len(op):]
		count++
	}
	return append(segments, rest), count
}

func d2ConnectorAt(s string) (int, string) {
	for i := range len(s) {
		for _, op := range d2Connectors {
			if strings.HasPrefix(s[i:], op) {
				return i, op
			}
		}
	}
	return -1, ""
}

func addD2Declaration(nodes map[string]bool, stmt string) {
	id := d2LeadingID(stmt)
	if id == "" || d2SectionKeyword(id) {
		return
	}
	addD2Path(nodes, id)
}

func d2SectionKeyword(id string) bool {
	switch id {
	case "vars", "classes", "layers", "scenarios", "steps", "tween", "direction":
		return true
	default:
		return false
	}
}

func d2LeadingID(segment string) string {
	segment = strings.TrimSpace(segment)
	end := 0
	for end < len(segment) && isD2IDByte(segment[end]) {
		end++
	}
	return segment[:end]
}

func isD2IDByte(b byte) bool {
	return isD2IDPunct(b) || isD2IDDigit(b) || isD2IDLetter(b) || b >= 0x80
}

func isD2IDPunct(b byte) bool {
	return b == '_' || b == '-' || b == '.'
}

func isD2IDDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func isD2IDLetter(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

func addD2Path(nodes map[string]bool, id string) {
	current := ""
	for _, part := range strings.Split(id, ".") {
		if part == "" {
			continue
		}
		if current != "" {
			current += "."
		}
		current += part
		nodes[current] = true
	}
}
