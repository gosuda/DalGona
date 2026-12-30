package document

import (
	"fmt"
	"hash/maphash"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"
)

type Format uint8

const (
	FormatReplica Format = iota + 1
	FormatCode
	FormatNotice
	FormatPatch
)

type Header struct {
	Identity        Identity
	Format          Format
	Language        string
	Open            bool
	PatchProjection bool
}

type Document struct {
	header       Header
	revision     Revision
	source       string
	sourceBytes  int
	log          *sourceLog
	literal      bool
	blocks       []Block
	regions      []region
	diagnostics  []Diagnostic
	patch        patchScan
	placeholder  bool
	replica      *Replica
	sealedLeaves int
}

type region struct {
	start       int
	first       int
	diagnostics []Diagnostic
}

type sourceLog struct {
	mu      sync.Mutex
	builder strings.Builder
}

func newSourceLog(source string) *sourceLog {
	log := &sourceLog{}
	log.builder.Grow(len(source))
	log.builder.WriteString(source)
	return log
}

func (l *sourceLog) extend(prefix, suffix string) (string, int, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.builder.Len() != len(prefix) {
		return "", 0, false
	}
	l.builder.WriteString(suffix)
	return l.builder.String(), l.builder.Cap(), true
}

var hashSeed = maphash.MakeSeed()

func New(header Header, source string) (*Document, error) {
	d, err := newDocument(header, source)
	if err != nil {
		return nil, err
	}
	d.build()
	return d, nil
}

func newDocument(header Header, source string) (*Document, error) {
	if !header.Identity.valid() {
		return nil, fmt.Errorf("%w: %+v", ErrIdentity, header.Identity)
	}
	if header.Format < FormatReplica || header.Format > FormatPatch {
		return nil, fmt.Errorf("document format %d is not Markdown, code, notice, or patch", header.Format)
	}
	if header.PatchProjection && header.Format != FormatPatch {
		return nil, fmt.Errorf("patch projection requires patch format, got %d", header.Format)
	}
	if err := checkEncoding(source, 0); err != nil {
		return nil, err
	}
	log := newSourceLog(source)
	return &Document{header: header, revision: 1, source: log.builder.String(), sourceBytes: log.builder.Cap(), log: log}, nil
}

func checkEncoding(text string, base int) error {
	if utf8.ValidString(text) {
		return nil
	}
	for i, r := range text {
		if r == utf8.RuneError {
			if _, width := utf8.DecodeRuneInString(text[i:]); width == 1 {
				return fmt.Errorf("%w: invalid byte at offset %d; the source must be decoded text", ErrEncoding, base+i)
			}
		}
	}
	return ErrEncoding
}

func (d *Document) Identity() Identity { return d.header.Identity }
func (d *Document) Format() Format     { return d.header.Format }
func (d *Document) Language() string   { return d.header.Language }
func (d *Document) Revision() Revision { return d.revision }
func (d *Document) Source() string     { return d.source }

func (d *Document) sourceLen() int {
	if d.replica != nil {
		return d.replica.Through
	}
	return len(d.source)
}

func (d *Document) Typed() (Replica, bool) {
	if d.replica == nil {
		return Replica{}, false
	}
	return *d.replica, true
}

func (d *Document) ResidentBytes() int { return d.sourceBytes }
func (d *Document) Open() bool         { return d.header.Open }
func (d *Document) Len() int           { return len(d.blocks) }
func (d *Document) Block(i int) Block  { return d.blocks[i] }

func (d *Document) Diagnostics() []Diagnostic {
	out := make([]Diagnostic, 0, len(d.diagnostics))
	out = append(out, d.diagnostics...)
	for _, r := range d.regions {
		out = append(out, r.diagnostics...)
	}
	return out
}

func (d *Document) build() {
	d.blocks, d.regions, d.diagnostics = nil, nil, nil
	d.literal, d.placeholder = false, false
	d.replica = nil
	if d.header.Format == FormatReplica {
		d.literal = true
	}
	d.blocks = d.literalBlocks(nil, nil, patchScan{})
	d.finish(0)
}

func (d *Document) finish(from int) {
	if d.replica != nil {
		d.finishReplica(from)
		return
	}
	for i := from; i < len(d.blocks); i++ {
		d.blocks[i].Span.End = d.blockLimit(i)
	}
	tail := d.tailBlock()
	for i := from; i < len(d.blocks); i++ {
		b := &d.blocks[i]
		provisional := d.header.Open && i >= tail && (b.Kind != KindFigure || b.Key.Provisional)
		b.Key = d.key(*b, provisional)
	}
}

func (d *Document) blockLimit(i int) int {
	limit := len(d.source)
	if i+1 < len(d.blocks) {
		limit = d.blocks[i+1].Span.Start
	}
	return limit
}

func (d *Document) tailBlock() int {
	if d.replica != nil {
		return d.sealedLeaves
	}
	return len(d.blocks) - 1
}

func (d *Document) key(b Block, provisional bool) Key {
	if provisional {
		return Key{Document: d.header.Identity, Span: Span{Start: b.Span.Start, End: b.Span.Start}, Provisional: true}
	}
	hash := maphash.String(hashSeed, d.source[b.Span.Start:b.Span.End])
	return Key{Document: d.header.Identity, Span: b.Span, Kind: b.Kind, Hash: hash}
}

func (d *Document) successor() *Document {
	next := *d
	next.revision++
	return &next
}

func (d *Document) Append(text string) (*Document, Change, error) {
	if !d.header.Open {
		return d, Change{}, fmt.Errorf("%w: %+v accepts no more output", ErrClosed, d.header.Identity)
	}
	if d.replica != nil {
		return d, Change{}, fmt.Errorf("%w: %+v changes only by server patches", ErrTyped, d.header.Identity)
	}
	if err := checkEncoding(text, len(d.source)); err != nil {
		return d, Change{}, err
	}
	if text == "" {
		return d, Change{}, nil
	}
	next := d.successor()
	source, size, ok := d.log.extend(d.source, text)
	if !ok {
		next.log = newSourceLog(d.source + text)
		source, size = next.log.builder.String(), next.log.builder.Cap()
	}
	next.source, next.sourceBytes = source, size
	from := next.appendBlocks(d)
	return next, d.changeTo(next, nil, d.blocks[min(from, len(d.blocks)):]), nil
}

func (d *Document) changeTo(next *Document, edits []Edit, old []Block) Change {
	mapping := func(offset int) int { return offset }
	if edits != nil {
		mapping = func(offset int) int { return mapOffset(edits, offset, After) }
	}
	return Change{
		From:     d.header.Identity,
		To:       next.header.Identity,
		Revision: next.revision,
		Edits:    edits,
		Appended: edits == nil,
		Keys:     keyChanges(old, next, mapping),
	}
}

func (d *Document) appendBlocks(previous *Document) int {
	last := len(previous.blocks) - 1
	d.blocks = d.literalBlocks(previous.blocks[:last], &previous.blocks[last], previous.patch)
	d.finish(last)
	return last
}

func (d *Document) Close() (*Document, Change, error) {
	if !d.header.Open {
		return d, Change{}, fmt.Errorf("%w: %+v is already complete", ErrClosed, d.header.Identity)
	}
	if d.replica != nil {
		return d.closeReplica()
	}
	next := d.successor()
	next.header.Open = false
	next.blocks = append([]Block(nil), d.blocks...)
	tail := max(d.tailBlock(), 0)
	next.finish(tail)
	return next, d.changeTo(next, nil, d.blocks[min(tail, len(d.blocks)):]), nil
}

func (d *Document) Replace(source string) (*Document, Change, error) {
	if d.replica != nil {
		return d, Change{}, fmt.Errorf("%w: %+v is replaced only by a server snapshot", ErrTyped, d.header.Identity)
	}
	return d.replace(source, (*Document).build)
}

func (d *Document) replace(source string, fill func(*Document)) (*Document, Change, error) {
	if err := checkEncoding(source, 0); err != nil {
		return d, Change{}, err
	}
	next := d.successor()
	next.log = newSourceLog(source)
	next.source, next.sourceBytes = next.log.builder.String(), next.log.builder.Cap()
	fill(next)
	edits := diffEdits(d.source, source)
	if edits == nil {
		edits = []Edit{}
	}
	return next, d.changeTo(next, edits, d.blocks), nil
}

func (d *Document) Assign(committed Identity) (*Document, Change, error) {
	if !d.header.Identity.IsDraft() {
		return d, Change{}, fmt.Errorf("%w: %+v is already committed", ErrIdentity, d.header.Identity)
	}
	if committed.IsDraft() || !committed.valid() {
		return d, Change{}, fmt.Errorf("%w: the server identity %+v is not a committed identity", ErrIdentity, committed)
	}
	next := d.successor()
	next.header.Identity = committed
	next.blocks = append([]Block(nil), d.blocks...)
	next.finish(0)
	return next, d.changeTo(next, nil, d.blocks), nil
}

func keyChanges(old []Block, next *Document, mapping func(int) int) []KeyChange {
	var changes []KeyChange
	for _, b := range old {
		i, ok := next.blockAt(mapping(b.Span.Start))
		if !ok {
			continue
		}
		if to := next.blocks[i].Key; to != b.Key {
			changes = append(changes, KeyChange{From: b.Key, To: to})
		}
	}
	return changes
}

func (d *Document) blockAt(offset int) (int, bool) {
	if len(d.blocks) == 0 {
		return 0, false
	}
	i := sort.Search(len(d.blocks), func(i int) bool { return d.blocks[i].Span.Start > offset }) - 1
	return max(i, 0), true
}
