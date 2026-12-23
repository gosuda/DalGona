package figure

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"maps"
	"math"
	"os"
	"slices"
	"strconv"
	"sync"
	"time"
)

const WorkerArgument = "--figure-worker"

const (
	SourceLimit         = 16 << 10
	MaxNodes            = 1000
	MaxEdges            = 2000
	MaxPixels           = 4_000_000
	MaxResultBytes      = 16 << 20
	MaxWorkerBytes      = 256 << 20
	DefaultWorkers      = 2
	DefaultWaitingCap   = 8
	DefaultCacheBytes   = 32 << 20
	DefaultMathScale    = 2.0
	DefaultMathTimeout  = 3 * time.Second
	DefaultDiagTimeout  = 2 * time.Second
	memorySamplePeriod  = 50 * time.Millisecond
	workerStartTimeout  = 5 * time.Second
	maxIssuedBytes      = 32 << 20
	maxMathScale        = 64.0
	maxConfigWorkers    = 2
	maxConfigWaiting    = 8
	defaultMathFontSize = 32.0
)

var (
	ErrStaleRef = errors.New("figure reference is stale or does not match its scope")
	ErrClosed   = errors.New("figure service is closed")
)

type Kind string

const (
	KindMath    Kind = "math"
	KindMermaid Kind = "mermaid"
	KindD2      Kind = "d2"
)

type Reason string

const (
	ReasonNone        Reason = ""
	ReasonSaturation  Reason = "saturation"
	ReasonTimeout     Reason = "timeout"
	ReasonCrash       Reason = "crash"
	ReasonLimits      Reason = "limits"
	ReasonUnsupported Reason = "unsupported"
	ReasonClosed      Reason = "closed"
)

type RenderingInputs struct {
	Dark    bool
	Palette string
	Scale   float32
	MaxCols int
	MaxRows int
	Display bool
}

type Ref struct {
	Generation      uint64
	DialectRevision uint64
	Item            string
	Block           string
	Kind            Kind
	Inputs          RenderingInputs
	InputsDigest    [32]byte
	SourceDigest    [32]byte
	Digest          [32]byte
}

type SealRequest struct {
	Generation      uint64
	DialectRevision uint64
	Item            string
	Block           string
	Kind            Kind
	Inputs          RenderingInputs
	Source          []byte
}

type Result struct {
	Ref            Ref
	Kind           Kind
	PNG            []byte
	Width          int
	Height         int
	Baseline       int
	Nodes          int
	Edges          int
	AccessibleText string
	Source         []byte
	Reason         Reason
	Detail         string
}

func (r Result) OK() bool { return r.Reason == ReasonNone && len(r.PNG) > 0 }

type Config struct {
	Executable      string
	Args            []string
	Generation      uint64
	DialectRevision uint64
	Workers         int
	WaitingCap      int
	CacheBytes      int64
	MathTimeout     time.Duration
	DiagramTimeout  time.Duration
	MemoryLimit     int64
	MathFont        []byte
	TextFaces       [][]byte
}

type sealedEntry struct {
	ref    Ref
	source []byte
}

type cacheEntry struct {
	key      [32]byte
	png      []byte
	source   []byte
	access   string
	width    int
	height   int
	baseline int
	nodes    int
	edges    int
}

type Service struct {
	cfg            Config
	executable     string
	args           []string
	workers        int
	waitingCap     int
	cacheBytes     int64
	mathTimeout    time.Duration
	diagramTimeout time.Duration
	memoryLimit    int64
	idle           chan *worker
	ctx            context.Context
	cancelCtx      context.CancelFunc
	done           chan struct{}
	closeOnce      sync.Once

	mu          sync.Mutex
	closed      bool
	generation  uint64
	dialect     uint64
	alive       int
	waiting     int
	running     int
	issued      map[[32]byte]sealedEntry
	cacheItems  map[[32]byte]*list.Element
	cacheLRU    *list.List
	cacheUsed   int64
	inflight    sync.WaitGroup
	spawnWG     sync.WaitGroup
	issuedBytes int64
	issuedOrder *list.List
	issuedElems map[[32]byte]*list.Element
}

func normalizedConfig(cfg Config) Config {
	if cfg.Workers <= 0 {
		cfg.Workers = DefaultWorkers
	}
	cfg.Workers = min(cfg.Workers, maxConfigWorkers)
	if cfg.WaitingCap < 0 {
		cfg.WaitingCap = 0
	}
	if cfg.WaitingCap == 0 {
		cfg.WaitingCap = DefaultWaitingCap
	}
	cfg.WaitingCap = min(cfg.WaitingCap, maxConfigWaiting)
	if cfg.CacheBytes <= 0 {
		cfg.CacheBytes = DefaultCacheBytes
	}
	cfg.CacheBytes = min(cfg.CacheBytes, DefaultCacheBytes)
	if cfg.MathTimeout <= 0 {
		cfg.MathTimeout = DefaultMathTimeout
	}
	cfg.MathTimeout = min(cfg.MathTimeout, DefaultMathTimeout)
	if cfg.DiagramTimeout <= 0 {
		cfg.DiagramTimeout = DefaultDiagTimeout
	}
	cfg.DiagramTimeout = min(cfg.DiagramTimeout, DefaultDiagTimeout)
	if cfg.MemoryLimit <= 0 {
		cfg.MemoryLimit = MaxWorkerBytes
	}
	cfg.MemoryLimit = min(cfg.MemoryLimit, MaxWorkerBytes)
	if len(cfg.Args) == 0 {
		cfg.Args = []string{WorkerArgument}
	}
	return cfg
}

func New(cfg Config) (*Service, error) {
	cfg = normalizedConfig(cfg)
	exe := cfg.Executable
	if exe == "" {
		var err error
		if exe, err = os.Executable(); err != nil {
			return nil, err
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{
		cfg: cfg, executable: exe, args: slices.Clone(cfg.Args),
		workers: cfg.Workers, waitingCap: cfg.WaitingCap, cacheBytes: cfg.CacheBytes,
		mathTimeout: cfg.MathTimeout, diagramTimeout: cfg.DiagramTimeout, memoryLimit: cfg.MemoryLimit,
		idle: make(chan *worker, cfg.Workers), ctx: ctx, cancelCtx: cancel, done: make(chan struct{}),
		generation: cfg.Generation, dialect: cfg.DialectRevision,
		issued: make(map[[32]byte]sealedEntry), issuedOrder: list.New(), issuedElems: make(map[[32]byte]*list.Element), cacheItems: make(map[[32]byte]*list.Element), cacheLRU: list.New(),
	}
	if err := s.startWorkers(); err != nil {
		cancel()
		return nil, err
	}
	return s, nil
}

func (s *Service) startWorkers() error {
	type spawnResult struct {
		w   *worker
		err error
	}
	results := make(chan spawnResult, s.workers)
	var wg sync.WaitGroup
	for range s.workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w, err := s.spawnWorker(time.Time{})
			results <- spawnResult{w: w, err: err}
		}()
	}
	wg.Wait()
	close(results)
	var spawned []*worker
	var firstErr error
	for result := range results {
		if result.err != nil {
			if firstErr == nil {
				firstErr = result.err
			}
			continue
		}
		if result.w != nil {
			spawned = append(spawned, result.w)
		}
	}
	if firstErr != nil {
		for _, w := range spawned {
			s.idle <- w
		}
		s.killIdleWorkers()
		return firstErr
	}
	for _, w := range spawned {
		s.idle <- w
	}
	return nil
}

func (s *Service) Seal(req SealRequest) Ref {
	inputsDigest := DigestInputs(req.Inputs)
	sourceDigest := sha256.Sum256(req.Source)
	ref := Ref{
		Generation: req.Generation, DialectRevision: req.DialectRevision,
		Item: req.Item, Block: req.Block, Kind: req.Kind, Inputs: req.Inputs,
		InputsDigest: inputsDigest, SourceDigest: sourceDigest,
	}
	ref.Digest = digestRef(ref)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ref
	}
	if int64(len(req.Source)) > maxIssuedBytes {
		s.mu.Unlock()
		return ref
	}
	if _, ok := s.issued[ref.Digest]; ok {
		s.removeIssuedKeyLocked(ref.Digest)
	}
	s.evictIssuedLocked(int64(len(req.Source)))
	s.storeIssuedLocked(ref, req.Source)
	s.mu.Unlock()
	return ref
}

func (s *Service) evictIssuedLocked(incoming int64) {
	for s.issuedBytes+incoming > maxIssuedBytes && s.issuedOrder.Len() > 0 {
		back := s.issuedOrder.Back()
		if back == nil {
			break
		}
		key, ok := back.Value.([32]byte)
		if !ok {
			break
		}
		s.removeIssuedKeyLocked(key)
	}
}

func (s *Service) storeIssuedLocked(ref Ref, source []byte) {
	if _, ok := s.issued[ref.Digest]; ok {
		s.removeIssuedKeyLocked(ref.Digest)
	}
	if int64(len(source)) <= maxIssuedBytes {
		s.issued[ref.Digest] = sealedEntry{ref: ref, source: slices.Clone(source)}
		s.issuedBytes += int64(len(source))
		elem := s.issuedOrder.PushFront(ref.Digest)
		s.issuedElems[ref.Digest] = elem
	}
}

func (s *Service) removeIssuedKeyLocked(key [32]byte) {
	if entry, ok := s.issued[key]; ok {
		s.issuedBytes -= int64(len(entry.source))
		delete(s.issued, key)
	}
	if elem, ok := s.issuedElems[key]; ok {
		s.issuedOrder.Remove(elem)
		delete(s.issuedElems, key)
	}
}

func (s *Service) isCurrent(ref Ref) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.currentLocked(ref)
}

func (s *Service) currentLocked(ref Ref) bool {
	if ref.Generation != s.generation || ref.DialectRevision != s.dialect {
		return false
	}
	entry, ok := s.issued[ref.Digest]
	if !ok || !sameRef(entry.ref, ref) {
		return false
	}
	if ref.InputsDigest != DigestInputs(ref.Inputs) {
		return false
	}
	return true
}

func sameRef(a, b Ref) bool {
	return sameRefIdentity(a, b) && sameRefInputs(a.Inputs, b.Inputs)
}

func sameRefIdentity(a, b Ref) bool {
	return a.Generation == b.Generation &&
		a.DialectRevision == b.DialectRevision &&
		a.Item == b.Item &&
		a.Block == b.Block &&
		a.Kind == b.Kind &&
		a.InputsDigest == b.InputsDigest &&
		a.SourceDigest == b.SourceDigest &&
		a.Digest == b.Digest
}

func sameRefInputs(a, b RenderingInputs) bool {
	return a.Dark == b.Dark &&
		a.Palette == b.Palette &&
		math.Float32bits(a.Scale) == math.Float32bits(b.Scale) &&
		a.MaxCols == b.MaxCols &&
		a.MaxRows == b.MaxRows &&
		a.Display == b.Display
}

func DigestInputs(in RenderingInputs) [32]byte {
	h := sha256.New()
	writeBool(h, in.Dark)
	writeString(h, in.Palette)
	writeUint64(h, uint64(math.Float32bits(in.Scale)))
	writeInt(h, int64(in.MaxCols))
	writeInt(h, int64(in.MaxRows))
	writeBool(h, in.Display)
	return sumHash(h)
}

func digestRef(ref Ref) [32]byte {
	h := sha256.New()
	writeUint64(h, ref.Generation)
	writeUint64(h, ref.DialectRevision)
	writeString(h, ref.Item)
	writeString(h, ref.Block)
	writeString(h, string(ref.Kind))
	for _, digest := range [][32]byte{ref.InputsDigest, ref.SourceDigest} {
		h.Write(digest[:])
	}
	return sumHash(h)
}

func sumHash(h hash.Hash) [32]byte {
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

func writeString(h hash.Hash, s string) {
	writeUint64(h, uint64(len(s)))
	h.Write([]byte(s))
}

func writeBool(h hash.Hash, v bool) {
	if v {
		h.Write([]byte{1})
		return
	}
	h.Write([]byte{0})
}

func writeUint64(h hash.Hash, v uint64) {
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], v)
	h.Write(buf[:])
}

func writeInt(h hash.Hash, v int64) { h.Write([]byte(strconv.FormatInt(v, 10))) }

func (s *Service) AdvanceGeneration(generation, dialect uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.generation = generation
	s.dialect = dialect
	maps.DeleteFunc(s.issued, func(_ [32]byte, entry sealedEntry) bool {
		return entry.ref.Generation != generation || entry.ref.DialectRevision != dialect
	})
	if s.issuedOrder != nil {
		var stale [][32]byte
		for elem := s.issuedOrder.Front(); elem != nil; elem = elem.Next() {
			key, ok := elem.Value.([32]byte)
			if !ok {
				continue
			}
			if _, ok := s.issued[key]; !ok {
				stale = append(stale, key)
			}
		}
		for _, key := range stale {
			s.removeIssuedKeyLocked(key)
		}
	}
	s.issuedBytes = 0
	for _, entry := range s.issued {
		s.issuedBytes += int64(len(entry.source))
	}
	s.clearCacheLocked()
}

func (s *Service) lookup(ref Ref) (sealedEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return sealedEntry{}, fmt.Errorf("%w: lookup", ErrClosed)
	}
	entry, ok := s.issued[ref.Digest]
	if !ok || !sameRef(entry.ref, ref) {
		return sealedEntry{}, ErrStaleRef
	}
	if ref.Generation != s.generation || ref.DialectRevision != s.dialect {
		return sealedEntry{}, ErrStaleRef
	}
	if ref.InputsDigest != DigestInputs(ref.Inputs) {
		return sealedEntry{}, ErrStaleRef
	}
	return entry, nil
}

func fallbackResult(ref Ref, source []byte, reason Reason, detail string) Result {
	return Result{
		Ref: ref, Kind: ref.Kind, Source: slices.Clone(source),
		AccessibleText: string(source), Reason: reason, Detail: detail,
	}
}

func (s *Service) cacheGet(key [32]byte) (cacheEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	elem, ok := s.cacheItems[key]
	if !ok {
		return cacheEntry{}, false
	}
	s.cacheLRU.MoveToFront(elem)
	entry := elem.Value.(*cacheEntry)
	return cloneCacheEntry(*entry), true
}

func cloneCacheEntry(entry cacheEntry) cacheEntry {
	entry.png = slices.Clone(entry.png)
	entry.source = slices.Clone(entry.source)
	return entry
}

func (s *Service) cachePutLocked(entry cacheEntry, size int64) {
	s.cacheRemoveKeyLocked(entry.key)
	stored := cloneCacheEntry(entry)
	s.cacheItems[entry.key] = s.cacheLRU.PushFront(&stored)
	s.cacheUsed += size
	s.evictCacheLocked()
}

func (s *Service) cachePutIfCurrent(ref Ref, entry cacheEntry) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.currentLocked(ref) {
		return false
	}
	size := int64(len(entry.png) + len(entry.source))
	if size > s.cacheBytes {
		return true
	}
	s.cachePutLocked(entry, size)
	return true
}

func (s *Service) cacheRemoveKeyLocked(key [32]byte) {
	elem, ok := s.cacheItems[key]
	if !ok {
		return
	}
	entry := elem.Value.(*cacheEntry)
	s.cacheUsed -= int64(len(entry.png) + len(entry.source))
	s.cacheLRU.Remove(elem)
	delete(s.cacheItems, key)
}

func (s *Service) evictCacheLocked() {
	for s.cacheUsed > s.cacheBytes {
		back := s.cacheLRU.Back()
		if back == nil {
			return
		}
		entry := back.Value.(*cacheEntry)
		s.cacheUsed -= int64(len(entry.png) + len(entry.source))
		delete(s.cacheItems, entry.key)
		s.cacheLRU.Remove(back)
	}
}

func (s *Service) clearCacheLocked() {
	s.cacheItems = make(map[[32]byte]*list.Element)
	s.cacheLRU.Init()
	s.cacheUsed = 0
}

func (s *Service) Counts() (waiting, running, alive int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.waiting, s.running, s.alive
}

func (s *Service) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *Service) timeoutFor(kind Kind) time.Duration {
	if kind == KindMath {
		return s.mathTimeout
	}
	return s.diagramTimeout
}

func isDiagramKind(kind Kind) bool { return kind == KindMermaid || kind == KindD2 }

func validKind(kind Kind) bool { return kind == KindMath || isDiagramKind(kind) }
