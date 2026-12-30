package document

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/marksani"
)

var ErrTyped = errors.New("typed document changes only by server patches")

type Replica struct {
	Generation      string
	DialectRevision int
	Revision        uint64
	Through         int
	Final           bool
	Sealed          []marksani.Block
	Tail            []marksani.Block
}

func NewReplica(header Header, prev *Document, rep Replica) (*Document, Change, error) {
	return newReplica(header, prev, rep, "")
}

func NewReplicaSource(header Header, prev *Document, rep Replica, source string) (*Document, Change, error) {
	return newReplica(header, prev, rep, source)
}

func newReplica(header Header, prev *Document, rep Replica, source string) (*Document, Change, error) {
	if err := checkReplicaHeader(header, rep); err != nil {
		return nil, Change{}, err
	}
	if len(source) != rep.Through {
		source = ""
	}
	if err := validateReplicaSpans(rep); err != nil {
		return nil, Change{}, err
	}
	d, err := newDocument(header, "")
	if err != nil {
		return nil, Change{}, err
	}
	if rep.Final {
		d.header.Open = false
	}
	stored := rep
	d.replica = &stored
	builder := newReplicaBuilder(prev, source)
	builder.emitTops(rep.Sealed, true)
	d.sealedLeaves = len(builder.blocks)
	builder.emitTops(rep.Tail, false)
	d.blocks = builder.blocks
	d.regions = builder.regions
	markFirstLeaves(d.blocks)
	d.finishReplica(0)
	if source != "" {
		d.source = source
		d.sourceBytes = len(source)
	}
	return finishNewReplica(d, prev, header)
}

func checkReplicaHeader(header Header, rep Replica) error {
	if header.Format != FormatReplica {
		return fmt.Errorf("typed replica needs replica format, got %d", header.Format)
	}
	if rep.Generation == "" || rep.DialectRevision != marksani.DialectRevision {
		return fmt.Errorf("%w: generation %q dialect %d", ErrStale, rep.Generation, rep.DialectRevision)
	}
	if header.Identity.Item != "" && rep.Generation != header.Identity.Item {
		return fmt.Errorf("%w: generation %q is not item %q", ErrStale, rep.Generation, header.Identity.Item)
	}
	return nil
}

func validateReplicaSpans(rep Replica) error {
	for _, top := range slices.Concat(rep.Sealed, rep.Tail) {
		if top.Span.Start < 0 || top.Span.End < top.Span.Start || top.Span.End > rep.Through {
			return fmt.Errorf("%w: block span %d-%d outside %d source bytes", ErrStale, top.Span.Start, top.Span.End, rep.Through)
		}
	}
	return nil
}

func initialNextID(prev *Document) int {
	nextID := 1
	if prev != nil {
		for _, b := range prev.blocks {
			for _, container := range b.Containers {
				if container.id >= nextID {
					nextID = container.id + 1
				}
			}
		}
	}
	return nextID
}

type replicaBuilder struct {
	conv        *converter
	blocks      []Block
	regions     []region
	reuse       map[string][]Block
	prevTop     marksani.Block
	havePrevTop bool
}

func newReplicaBuilder(prev *Document, source string) *replicaBuilder {
	reuse := sealedGroups(prev)
	if (source != "") != (prev != nil && prev.source != "") {
		reuse = nil
	}
	nextID := initialNextID(prev)
	return &replicaBuilder{conv: &converter{nextID: &nextID, src: source}, reuse: reuse}
}

func (b *replicaBuilder) emitTops(tops []marksani.Block, sealed bool) {
	for _, top := range tops {
		b.emitTop(top, sealed)
	}
}

func (b *replicaBuilder) emitTop(top marksani.Block, sealed bool) {
	if b.havePrevTop && blankBoundary(b.prevTop, top) {
		b.conv.blank = true
	}
	b.regions = append(b.regions, region{start: top.Span.Start, first: len(b.blocks), diagnostics: diagnosticsOf(top)})
	if sealed && b.reuseGroup(top) {
		b.prevTop, b.havePrevTop = top, true
		return
	}
	b.conv.top = top
	b.conv.walk(top, nil, 0)
	b.fallbackTop(top)
	b.blocks = append(b.blocks, b.conv.out...)
	b.conv.out = nil
	b.prevTop, b.havePrevTop = top, true
}

func (b *replicaBuilder) reuseGroup(top marksani.Block) bool {
	group, ok := b.reuse[top.ID]
	if !ok || top.ID == "" {
		return false
	}
	if b.conv.haveLeaf && len(group) > 0 {
		group[0].blankBefore = b.conv.blank
	}
	b.conv.blank = false
	if len(group) > 0 {
		b.conv.haveLeaf = true
	}
	b.blocks = append(b.blocks, group...)
	return true
}

func (b *replicaBuilder) fallbackTop(top marksani.Block) {
	if len(b.conv.out) == 0 && top.Kind != marksani.Trivia {
		blk := b.conv.leaf(top, nil, KindParagraph)
		b.conv.finishLeaf(&blk)
		b.conv.out = append(b.conv.out, blk)
	}
}

func finishNewReplica(d *Document, prev *Document, header Header) (*Document, Change, error) {
	if prev == nil {
		d.revision = 1
		return d, Change{From: header.Identity, To: header.Identity, Revision: d.revision, Appended: true}, nil
	}
	d.revision = prev.revision + 1
	return d, prev.changeTo(d, nil, prev.blocks), nil
}

func blankBoundary(prev, next marksani.Block) bool {
	if next.Kind == marksani.Trivia && next.Span.End > next.Span.Start {
		return true
	}
	return next.Span.Start > prev.Span.End
}

func sealedGroups(prev *Document) map[string][]Block {
	groups := make(map[string][]Block)
	if prev == nil || prev.replica == nil {
		return groups
	}
	for _, b := range prev.blocks[:prev.sealedLeaves] {
		if b.Key.BlockID != "" {
			groups[b.Key.BlockID] = append(groups[b.Key.BlockID], b)
		}
	}
	return groups
}

func diagnosticsOf(top marksani.Block) []Diagnostic {
	var out []Diagnostic
	var walk func(b marksani.Block)
	walk = func(b marksani.Block) {
		for _, diag := range b.Diagnostics {
			out = append(out, Diagnostic{
				Span:    Span{Start: diag.Span.Start, End: diag.Span.End},
				Message: string(diag.Reason),
			})
		}
		for _, child := range b.Children {
			walk(child)
		}
	}
	walk(top)
	return out
}

func (d *Document) finishReplica(from int) {
	for i := from; i < len(d.blocks); i++ {
		b := &d.blocks[i]
		if i+1 < len(d.blocks) && d.blocks[i+1].Key.BlockID == b.Key.BlockID && b.Key.BlockID != "" {
			b.Span.End = d.blocks[i+1].Span.Start
		} else {
			b.Span.End = b.topEnd
		}
	}
	for i := from; i < len(d.blocks); i++ {
		b := &d.blocks[i]
		if i < d.sealedLeaves {
			b.Key = Key{Document: d.header.Identity, Span: b.Span, Kind: b.Kind, Hash: b.Fingerprint, BlockID: b.Key.BlockID}
		} else {
			b.Key = Key{Document: d.header.Identity, Span: Span{Start: b.Span.Start, End: b.Span.Start}, BlockID: b.Key.BlockID, Provisional: true}
		}
	}
}

func (d *Document) closeReplica() (*Document, Change, error) {
	next := d.successor()
	next.header.Open = false
	next.blocks = append([]Block(nil), d.blocks...)
	rep := *d.replica
	rep.Final = true
	rep.Sealed = append(slices.Clone(rep.Sealed), rep.Tail...)
	rep.Tail = nil
	next.replica = &rep
	next.sealedLeaves = len(next.blocks)
	next.finishReplica(0)
	return next, d.changeTo(next, nil, d.blocks[d.sealedLeaves:]), nil
}

type converter struct {
	top         marksani.Block
	nextID      *int
	pendingTask Task
	out         []Block
	haveLeaf    bool
	blank       bool
	src         string
}

func (c *converter) walk(b marksani.Block, containers []Container, depth int) {
	switch b.Kind {
	case marksani.Quote:
		c.walkChildren(b, c.nest(containers, Container{Kind: ContainerQuotation, Start: b.Span.Start}, depth), depth)
	case marksani.UnorderedList, marksani.OrderedList:
		c.walkList(b, containers, depth)
	case marksani.ListItem:
		c.walkListItem(b, containers, depth)
	case marksani.Trivia:
	case marksani.Paragraph, marksani.Heading, marksani.Rule, marksani.CodeBlock, marksani.Formula, marksani.Diagram, marksani.Table, marksani.TableHeader, marksani.TableRow, marksani.TableCell, marksani.Literal:
		c.emit(b, containers)
	default:
		c.emit(b, containers)
	}
}

func (c *converter) walkList(b marksani.Block, containers []Container, depth int) {
	ordered := b.Kind == marksani.OrderedList
	for i, item := range b.Children {
		if i > 0 && blankBoundary(b.Children[i-1], item) {
			c.blank = true
		}
		c.walk(item, c.nest(containers, listItemContainer(b, ordered, i), depth), depth)
	}
}

func listItemContainer(list marksani.Block, ordered bool, index int) Container {
	number := list.StartNumber + index
	marker := byte('-')
	if ordered {
		marker = '.'
	} else {
		number = 0
	}
	return Container{
		Kind: ContainerListItem, Ordered: ordered, Tight: list.Tight,
		Marker: marker, Start: list.StartNumber, Number: number,
	}
}

func (c *converter) walkListItem(b marksani.Block, containers []Container, depth int) {
	previous := c.pendingTask
	c.pendingTask = taskOf(b.Task)
	c.walkChildren(b, containers, depth)
	c.pendingTask = previous
}

func (c *converter) walkChildren(b marksani.Block, containers []Container, depth int) {
	for i, child := range b.Children {
		if i > 0 && blankBoundary(b.Children[i-1], child) {
			c.blank = true
		}
		c.walk(child, containers, depth+1)
	}
}

func (c *converter) nest(containers []Container, next Container, depth int) []Container {
	if depth >= MaxNesting {
		return containers
	}
	next.id = *c.nextID
	*c.nextID = next.id + 1
	out := make([]Container, len(containers), len(containers)+1)
	copy(out, containers)
	return append(out, next)
}

func taskOf(task marksani.Task) Task {
	if task == marksani.TaskDone {
		return TaskDone
	}
	if task == marksani.TaskOpen {
		return TaskOpen
	}
	return TaskNone
}

func cloneContainers(containers []Container) []Container {
	if len(containers) == 0 {
		return nil
	}
	out := make([]Container, len(containers))
	copy(out, containers)
	return out
}

func (c *converter) leaf(b marksani.Block, containers []Container, kind Kind) Block {
	task := c.pendingTask
	c.pendingTask = TaskNone
	return Block{
		Kind:       kind,
		Span:       Span{Start: b.Span.Start, End: b.Span.End},
		Level:      b.Level,
		Language:   b.Language,
		Containers: cloneContainers(containers),
		Task:       task,
		Body:       Span{Start: 0, End: 0},
		topEnd:     c.top.Span.End,
	}
}

func (c *converter) emit(b marksani.Block, containers []Container) {
	switch b.Kind {
	case marksani.Heading:
		c.out = append(c.out, c.textLeaf(b, containers, KindHeading))
	case marksani.CodeBlock:
		c.out = append(c.out, c.textLeaf(b, containers, KindCode))
	case marksani.Formula:
		blk := c.textLeaf(b, containers, KindMath)
		blk.Math = contentSpan(b.Runs)
		blk.Content = blk.Math
		c.out = append(c.out, blk)
	case marksani.Diagram:
		blk := c.textLeaf(b, containers, KindFigure)
		blk.Content = contentSpan(b.Runs)
		c.out = append(c.out, blk)
	case marksani.Table:
		c.out = append(c.out, c.tableLeaf(b, containers))
	case marksani.Rule:
		blk := c.leaf(b, containers, KindRule)
		c.finishLeaf(&blk)
		c.out = append(c.out, blk)
	case marksani.Paragraph, marksani.Quote, marksani.UnorderedList, marksani.OrderedList, marksani.ListItem, marksani.TableHeader, marksani.TableRow, marksani.TableCell, marksani.Literal, marksani.Trivia:
		c.out = append(c.out, c.textLeaf(b, containers, KindParagraph))
	default:
		c.out = append(c.out, c.textLeaf(b, containers, KindParagraph))
	}
}

func (c *converter) textLeaf(b marksani.Block, containers []Container, kind Kind) Block {
	blk := c.leaf(b, containers, kind)
	var links []Link
	p := &projector{source: c.src}
	var groups []linkGroup
	addRuns(p, b.Runs, &links, &groups, kind == KindCode || kind == KindFigure || kind == KindMath)
	blk.Projection = p.projection()
	expandFormulaRuns(&blk)
	blk.Links = links
	c.finishLeaf(&blk)
	if kind == KindCode {
		blk.Content = contentSpan(b.Runs)
	}
	return blk
}

func expandFormulaRuns(blk *Block) {
	fallbackStart := blk.Span.Start
	if blk.Kind == KindHeading {
		fallbackStart += blk.Level + 1
	}
	blk.Projection.Runs = expandFormulaRunList(blk.Projection.Runs, fallbackStart)
}

func expandFormulaRunList(runs []Run, fallbackStart int) []Run {
	for i := range runs {
		if runs[i].Kind != Formula {
			continue
		}
		var start int
		if i > 0 {
			start = runs[i-1].Source.End
		} else {
			start = fallbackStart
		}
		opening := runs[i].Source.Start - start
		if opening < 0 || opening > 2 {
			continue
		}
		end := runs[i].Source.End + opening
		if i+1 < len(runs) {
			end = runs[i+1].Source.Start
		}
		runs[i].Source = Span{Start: start, End: end}
		if runs[i].Source.End < runs[i].Source.Start {
			runs[i].Source.End = runs[i].Source.Start
		}
	}
	return runs
}

func (c *converter) finishLeaf(blk *Block) {
	blk.blankBefore = c.blank && c.haveLeaf
	c.blank = false
	c.haveLeaf = true
	if blk.Body.End == 0 && blk.Body.Start == 0 {
		blk.Body.End = len(blk.Projection.Text)
	}
	if blk.Rows == nil {
		blk.Rows, _ = rowsOf(blk.Kind, blk.Projection.Text)
	}
	blk.Fingerprint = projectionFingerprint(blk.Projection)
	blk.Key.BlockID = c.top.ID
}

func contentSpan(runs []marksani.Run) Span {
	span := Span{}
	for _, run := range runs {
		if run.Span.End <= run.Span.Start {
			continue
		}
		if span.Start == 0 && span.End == 0 {
			span.Start = run.Span.Start
		}
		span.End = run.Span.End
	}
	return span
}

type linkGroup struct {
	start int
	link  string
	index int
}

func runStyle(style marksani.Style) Style {
	var out Style
	if style&marksani.Strong != 0 {
		out |= Strong
	}
	if style&marksani.Emphasis != 0 {
		out |= Emphasis
	}
	if style&marksani.Strike != 0 {
		out |= Strikethrough
	}
	if style&marksani.Linked != 0 {
		out |= LinkText
	}
	return out
}

func linkIndex(run marksani.Run, links *[]Link, groups *[]linkGroup) int {
	for _, group := range *groups {
		if group.start == run.LinkStart && group.link == run.Link {
			return group.index
		}
	}
	*links = append(*links, Link{Destination: run.Link, Title: run.Title})
	index := len(*links)
	*groups = append(*groups, linkGroup{start: run.LinkStart, link: run.Link, index: index})
	return index
}

func verbatimSource(p *projector, source Span, text string) bool {
	if p.source == "" {
		return len(text) == source.Len()
	}
	if source.Start < 0 || source.End < source.Start || source.End > len(p.source) {
		return false
	}
	return p.source[source.Start:source.End] == text
}

func addRuns(p *projector, runs []marksani.Run, links *[]Link, groups *[]linkGroup, literal bool) {
	for _, run := range runs {
		addRun(p, run, links, groups, literal)
	}
}

type runPlan struct {
	source Span
	text   string
	kind   RunKind
	style  Style
	link   int
}

func addRun(p *projector, run marksani.Run, links *[]Link, groups *[]linkGroup, literal bool) {
	plan := planRun(p, run, links, groups)
	if (run.Kind == marksani.Text || run.Kind == marksani.InlineCode) && len(run.Body) == 0 && addSplitRuns(p, plan.source, plan.text, plan.style, plan.link) {
		return
	}
	if literal && run.Kind == marksani.Text && len(run.Body) == 0 && addLiteralLineRuns(p, plan.source, plan.text, plan.style, plan.link) {
		return
	}
	p.add(plan.source, plan.text, plan.kind, plan.style, plan.link)
}

func planRun(p *projector, run marksani.Run, links *[]Link, groups *[]linkGroup) runPlan {
	style := runStyle(run.Style)
	link := 0
	if run.Link != "" {
		style |= LinkText
		link = linkIndex(run, links, groups)
	}
	plan := runPlan{source: Span{Start: run.Span.Start, End: run.Span.End}, text: run.Text, kind: Decoded, style: style, link: link}
	switch run.Kind {
	case marksani.Text:
		plan.kind = verbatimRunKind(p, run, plan)
	case marksani.InlineCode:
		plan.style |= InlineCode
		plan.kind = verbatimRunKind(p, run, plan)
	case marksani.SoftBreak, marksani.HardBreak:
		plan.kind = Break
		if plan.text == "" {
			plan.text = "\n"
		}
	case marksani.Image:
		plan.style |= ImageText
		p.add(Span{Start: run.Span.Start, End: run.Span.Start}, "image: ", Generated, ImageText, 0)
	case marksani.InlineFormula:
		plan.style |= InlineMath
		plan.kind = Formula
	}
	return plan
}

func verbatimRunKind(p *projector, run marksani.Run, plan runPlan) RunKind {
	if len(run.Body) == 0 && verbatimSource(p, plan.source, plan.text) {
		return Verbatim
	}
	return Decoded
}

func addSplitRuns(p *projector, source Span, text string, style Style, link int) bool {
	if p.source == "" || !strings.Contains(text, "\uFFFD") {
		return false
	}
	widths := alignedWidths(p, source, text)
	if widths == nil {
		return false
	}
	pos := source.Start
	segment := 0
	replacement := 0
	for i, r := range text {
		if r != '\uFFFD' {
			continue
		}
		if i > segment {
			part := text[segment:i]
			p.add(Span{Start: pos, End: pos + len(part)}, part, Verbatim, style, link)
			pos += len(part)
		}
		width := widths[replacement]
		replacement++
		runText, kind := replacementRun(p.source[pos : pos+width])
		p.add(Span{Start: pos, End: pos + width}, runText, kind, style, link)
		pos += width
		segment = i + len("\uFFFD")
	}
	if segment < len(text) {
		part := text[segment:]
		p.add(Span{Start: pos, End: pos + len(part)}, part, Verbatim, style, link)
	}
	return true
}

func replacementRun(source string) (string, RunKind) {
	if source == "\uFFFD" {
		return source, Verbatim
	}
	if r, ok := numericControl(source); ok {
		return textinput.Visible(r), Escaped
	}
	r, size := utf8.DecodeRuneInString(source)
	if r == utf8.RuneError && size == 1 {
		return source, Verbatim
	}
	return classifyReplacement(source, r)
}

func classifyReplacement(source string, r rune) (string, RunKind) {
	if isEscapedControl(r) {
		return textinput.Visible(r), Escaped
	}
	if isPlainControl(r) {
		return source, Verbatim
	}
	return source, Decoded
}

func isEscapedControl(r rune) bool {
	return r != '\t' && r != '\n' && bidiControl(r)
}

func isPlainControl(r rune) bool {
	return r != '\t' && r != '\n' && unicode.IsControl(r)
}

func alignedWidths(p *projector, source Span, text string) []int {
	if !validAlignedSource(p, source) {
		return nil
	}
	covered := p.source[source.Start:source.End]
	widths := make([]int, 0, strings.Count(text, "�"))
	offset := 0
	segment := 0
	for i, r := range text {
		if r != '�' {
			continue
		}
		next, ok := advanceAligned(covered, offset, text[segment:i])
		if !ok {
			return nil
		}
		offset = next
		width := replacementWidth(covered[offset:])
		if width == 0 {
			return nil
		}
		widths = append(widths, width)
		offset += width
		segment = i + len("�")
	}
	if offset > len(covered) || covered[offset:] != text[segment:] {
		return nil
	}
	return widths
}

func validAlignedSource(p *projector, source Span) bool {
	return p != nil && source.Start >= 0 && source.End >= source.Start && source.End <= len(p.source)
}

func advanceAligned(covered string, offset int, part string) (int, bool) {
	if offset+len(part) > len(covered) || covered[offset:offset+len(part)] != part {
		return 0, false
	}
	return offset + len(part), true
}

var bidiReplacementRunes = [...]rune{'\u061c', '\u200e', '\u200f', '\u202a', '\u202b', '\u202c', '\u202d', '\u202e', '\u2066', '\u2067', '\u2068', '\u2069'}

func replacementWidth(s string) int {
	if s == "" {
		return 0
	}
	if width, ok := numericControlWidth(s); ok {
		return width
	}
	return runeWidth(s)
}

func runeWidth(s string) int {
	r, size := utf8.DecodeRuneInString(s)
	if r == utf8.RuneError && size == 1 {
		return invalidRuneWidth(s)
	}
	if r == utf8.RuneError {
		return size
	}
	if r == '\t' || r == '\n' {
		return 0
	}
	if unicode.IsControl(r) || isBidiReplacement(r) {
		return size
	}
	return 0
}

func numericControlWidth(s string) (int, bool) {
	r, width, ok := numericControlSpan(s)
	if !ok || !isControlRune(r) {
		return 0, false
	}
	return width, true
}

func numericControl(s string) (rune, bool) {
	r, _, ok := numericControlSpan(s)
	if !ok || !isControlRune(r) {
		return 0, false
	}
	return r, true
}

func numericBase(s string) (int, int, bool) {
	if !strings.HasPrefix(s, "&#") {
		return 0, 0, false
	}
	if len(s) > 2 && (s[2] == 'x' || s[2] == 'X') {
		return 16, 3, true
	}
	return 10, 2, true
}

func numericControlSpan(s string) (rune, int, bool) {
	base, start, ok := numericBase(s)
	if !ok {
		return 0, 0, false
	}
	value, end, ok := scanNumericDigits(s, start, base)
	if !ok || end >= len(s) || s[end] != ';' {
		return 0, 0, false
	}
	if value < 0 || value > utf8.MaxRune {
		return 0, 0, false
	}
	return rune(value), end + 1, true
}

func scanNumericDigits(s string, start, base int) (int, int, bool) {
	i := start
	value := 0
	for i < len(s) && i-start < 8 {
		digit := numericDigit(s[i], base)
		if digit < 0 {
			break
		}
		value = value*base + digit
		i++
	}
	return value, i, i > start
}

func numericDigit(c byte, base int) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case base == 16 && c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case base == 16 && c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}

func isControlRune(r rune) bool {
	return r != '\t' && r != '\n' && (unicode.IsControl(r) || isBidiReplacement(r))
}

func invalidRuneWidth(s string) int {
	if s[0] < 0x80 {
		return 0
	}
	width := 0
	for width < len(s) {
		next, nextSize := utf8.DecodeRuneInString(s[width:])
		if next != utf8.RuneError || nextSize != 1 {
			break
		}
		width++
	}
	return width
}

func isBidiReplacement(r rune) bool {
	return slices.Contains(bidiReplacementRunes[:], r)
}

func addLiteralLineRuns(p *projector, source Span, text string, style Style, link int) bool {
	count := strings.Count(text, "\n")
	if count == 0 || source.Len()-len(text) != count {
		return false
	}
	pos := source.Start
	segment := 0
	for i, r := range text {
		if r != '\n' {
			continue
		}
		part := text[segment : i+1]
		p.add(Span{Start: pos, End: pos + len(part) + 1}, part, Verbatim, style, link)
		pos += len(part) + 1
		segment = i + 1
	}
	if segment < len(text) {
		part := text[segment:]
		p.add(Span{Start: pos, End: pos + len(part)}, part, Verbatim, style, link)
	}
	return true
}

func mapAlign(align marksani.Alignment) Alignment {
	switch align {
	case marksani.AlignLeft:
		return AlignLeft
	case marksani.AlignCenter:
		return AlignCenter
	case marksani.AlignRight:
		return AlignRight
	}
	return AlignNone
}

type tableWriter struct {
	p          *projector
	links      *[]Link
	groups     *[]linkGroup
	alignments []Alignment
	previous   int
}

func (c *converter) tableLeaf(b marksani.Block, containers []Container) Block {
	blk := c.leaf(b, containers, KindTable)
	var links []Link
	var groups []linkGroup
	writer := tableWriter{p: &projector{source: c.src}, links: &links, groups: &groups, previous: b.Span.Start}
	var rows []Span
	for ri, row := range b.Children {
		if ri > 0 {
			writer.boundary(row, rows)
		}
		rowStart := writer.p.text.Len()
		for ci, cell := range row.Children {
			writer.cell(cell, ci, ri)
		}
		rows = append(rows, Span{Start: rowStart, End: writer.p.text.Len()})
	}
	blk.Projection = writer.p.projection()
	blk.Links = links
	blk.Alignments = writer.alignments
	blk.Rows = rows
	c.finishLeaf(&blk)
	return blk
}

func (w *tableWriter) boundary(row marksani.Block, rows []Span) {
	end := row.Span.Start
	if len(row.Children) > 0 {
		end = row.Children[0].Span.Start
	}
	w.p.add(Span{Start: w.previous, End: end}, "\n", Break, 0, 0)
	rows[len(rows)-1].End = w.p.text.Len()
}

func (w *tableWriter) cell(cell marksani.Block, ci int, ri int) {
	if ci > 0 {
		gap := Span{Start: w.previous, End: cell.Span.Start}
		kind := Generated
		if gap.Len() > 0 {
			kind = Break
		}
		w.p.add(gap, "\t", kind, 0, 0)
	}
	before := len(w.p.runs)
	addRuns(w.p, cell.Runs, w.links, w.groups, false)
	expandFormulaRunList(w.p.runs[before:], cell.Span.Start)
	w.previous = cell.Span.End
	if ri == 0 {
		w.alignments = append(w.alignments, mapAlign(cell.Align))
	}
}

func markFirstLeaves(blocks []Block) {
	var previous []Container
	for i := range blocks {
		current := blocks[i].Containers
		if len(current) == 0 {
			previous = current
			continue
		}
		marked := make([]Container, len(current))
		for k, container := range current {
			container.First = k >= len(previous) || previous[k].id != container.id
			marked[k] = container
		}
		blocks[i].Containers = marked
		previous = current
	}
}
