package diagram

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"math"
	"strconv"
	"strings"

	"github.com/d2lang/d2/d2target"
	"github.com/gosuda/dalgona/internal/dal/svgrender"
)

const (
	MaxNodes       = 1000
	MaxEdges       = 2000
	MaxPixels      = 4_000_000
	MaxResultBytes = 16 << 20
)

var (
	ErrTooManyNodes   = errors.New("diagram exceeds node limit")
	ErrTooManyEdges   = errors.New("diagram exceeds edge limit")
	ErrTooManyPixels  = errors.New("diagram PNG exceeds pixel limit")
	ErrResultTooLarge = errors.New("diagram PNG exceeds result size limit")
)

type PNGRequest struct {
	Kind    Kind
	Source  string
	Dark    bool
	Palette string
	MaxCols int
	MaxRows int
}

type PNGResult struct {
	PNG    []byte
	Width  int
	Height int
	Nodes  int
	Edges  int
}

func RenderPNG(ctx context.Context, req PNGRequest) (PNGResult, error) {
	kind, ok := ParseKind(string(req.Kind))
	if !ok || kind == KindSVG {
		return PNGResult{}, ErrUnsupported
	}
	if len(req.Source) > SourceLimit {
		return PNGResult{}, ErrTooLarge
	}
	normalized := pngDiagramRequest(req, kind)
	graph, err := pngGraph(ctx, normalized)
	if err != nil {
		return PNGResult{}, err
	}
	if limitErr := checkGraphLimits(graph.nodes, graph.edges); limitErr != nil {
		return PNGResult{}, limitErr
	}
	svg, profile, err := renderDiagramSVG(ctx, normalized, graph.diagram)
	if err != nil {
		return PNGResult{}, err
	}
	if pixelErr := checkRasterPixels(svg, profile, normalized); pixelErr != nil {
		return PNGResult{}, pixelErr
	}
	img, err := rasterizeSVG(svg, profile, normalized.MaxCols, normalized.MaxRows)
	if err != nil {
		return PNGResult{}, err
	}
	return pngResult(img, graph.nodes, graph.edges)
}

func pngDiagramRequest(req PNGRequest, kind Kind) Request {
	return Request{
		Kind: kind, Source: req.Source, Dark: req.Dark, Palette: req.Palette,
		MaxCols: req.MaxCols, MaxRows: req.MaxRows,
	}.normalized()
}

func checkRasterPixels(svg []byte, profile svgrender.Profile, req Request) error {
	list, err := svgrender.DecodeSVG(svg, svgrender.DecodeOptions{Profile: profile, Scale: 1, XHeight: d2XHeight})
	if err != nil {
		return err
	}
	if list.Width <= 0 || list.Height <= 0 {
		return errors.New("diagram has empty bounds")
	}
	_, _, scale := fitImageGrid(float64(list.Width), float64(list.Height), req.MaxCols, req.MaxRows)
	wf := math.Ceil(float64(list.Width) * float64(scale))
	hf := math.Ceil(float64(list.Height) * float64(scale))
	if dimensionOver(wf) || dimensionOver(hf) || wf > float64(MaxPixels)/hf {
		return ErrTooManyPixels
	}
	return nil
}

func dimensionOver(v float64) bool {
	return math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 || v > MaxPixels
}

type pngGraphData struct {
	diagram *d2target.Diagram
	nodes   int
	edges   int
}

func pngGraph(ctx context.Context, req Request) (pngGraphData, error) {
	if req.Kind != KindD2 {
		nodes, edges := countMermaidGraph(req.Source)
		return pngGraphData{nodes: nodes, edges: edges}, nil
	}
	compiled, err := compileD2(ctx, req.Source)
	if err != nil {
		return pngGraphData{}, err
	}
	return pngGraphData{diagram: compiled, nodes: len(compiled.Shapes), edges: len(compiled.Connections)}, nil
}

func checkGraphLimits(nodes, edges int) error {
	if nodes > MaxNodes {
		return ErrTooManyNodes
	}
	if edges > MaxEdges {
		return ErrTooManyEdges
	}
	return nil
}

func pngResult(img rasterized, nodes, edges int) (PNGResult, error) {
	if len(img.png) > MaxResultBytes {
		return PNGResult{}, ErrResultTooLarge
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(img.png))
	if err != nil {
		return PNGResult{}, err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return PNGResult{}, ErrTooManyPixels
	}
	if cfg.Width > MaxPixels || cfg.Height > MaxPixels || cfg.Width > MaxPixels/cfg.Height {
		return PNGResult{}, ErrTooManyPixels
	}
	return PNGResult{PNG: img.png, Width: cfg.Width, Height: cfg.Height, Nodes: nodes, Edges: edges}, nil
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
