package document

import (
	"bytes"
	"errors"
	"io"
	"slices"
	"sync"

	"github.com/gosuda/marksani"
)

var (
	ErrClosed         = errors.New("document: service closed")
	ErrNoSession      = errors.New("document: no live session")
	ErrInvalidKey     = errors.New("document: empty message key")
	ErrInvalidSink    = errors.New("document: nil subscriber")
	ErrSourceMismatch = errors.New("document: final source does not extend retained bytes")
	ErrSourceRange    = errors.New("document: source range outside retained bytes")
)

const SourceChunkLimit = 256 << 10

const streamFeedChunk = 16 << 10

var ServerOptions = marksani.Options{Images: true, D2: true, Mermaid: true}

type MessageKey struct {
	Thread string
	Item   string
}

type Snapshot struct {
	Key             MessageKey
	Generation      string
	DialectRevision int
	Revision        uint64
	Through         int
	Final           bool
	Sealed          []marksani.Block
	Tail            []marksani.Block
}

type Subscriber func(marksani.Patch) error

type Service struct {
	mu       sync.Mutex
	options  marksani.Options
	sessions map[MessageKey]*session
	closed   bool
}

func New(options marksani.Options) *Service {
	return &Service{options: options, sessions: map[MessageKey]*session{}}
}

func (s *Service) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	clear(s.sessions)
	return nil
}

func (s *Service) feedLocked(sess *session, chunk []byte) error {
	for len(chunk) > 0 {
		part := chunk[:min(len(chunk), streamFeedChunk)]
		sess.source.append(part)
		if err := sess.stream.Feed(part); err != nil {
			return err
		}
		chunk = chunk[len(part):]
	}
	return nil
}

func (s *Service) Feed(key MessageKey, chunk []byte) error {
	if !key.valid() {
		return ErrInvalidKey
	}
	sess, err := s.openSession(key)
	if err != nil {
		return err
	}
	sess.mu.Lock()
	err = s.feedLocked(sess, chunk)
	sess.mu.Unlock()
	if err != nil {
		s.remove(key, sess)
	}
	return err
}

func (s *Service) Preview(key MessageKey) error {
	sess, err := s.session(key)
	if err != nil {
		return err
	}
	sess.mu.Lock()
	err = sess.stream.Preview()
	sess.mu.Unlock()
	if err != nil {
		s.remove(key, sess)
	}
	return err
}

func (s *Service) FeedPreview(key MessageKey, chunk []byte) error {
	if !key.valid() {
		return ErrInvalidKey
	}
	sess, err := s.openSession(key)
	if err != nil {
		return err
	}
	sess.mu.Lock()
	err = s.feedLocked(sess, chunk)
	if err == nil {
		err = sess.stream.Preview()
	}
	sess.mu.Unlock()
	if err != nil {
		s.remove(key, sess)
	}
	return err
}

func (s *Service) Finish(key MessageKey, finalSource []byte) error {
	if !key.valid() {
		return ErrInvalidKey
	}
	sess, err := s.session(key)
	if errors.Is(err, ErrNoSession) {
		return s.finishStandalone(key, finalSource)
	}
	if err != nil {
		return err
	}
	sess.mu.Lock()
	if !sess.source.prefixMatches(finalSource) {
		sess.mu.Unlock()
		return ErrSourceMismatch
	}
	extra := finalSource[sess.source.length():]
	if len(extra) > 0 {
		if feedErr := s.feedLocked(sess, extra); feedErr != nil {
			sess.mu.Unlock()
			s.remove(key, sess)
			return feedErr
		}
	}
	err = sess.stream.Finish()
	sess.mu.Unlock()
	s.remove(key, sess)
	return err
}

func (s *Service) Attach(key MessageKey, callback Subscriber) (Snapshot, func(), error) {
	if callback == nil {
		return Snapshot{}, nil, ErrInvalidSink
	}
	sess, err := s.session(key)
	if err != nil {
		return Snapshot{}, nil, err
	}
	sess.mu.Lock()
	snapshot := sess.snapshotLocked()
	if snapshot.Final {
		sess.mu.Unlock()
		return snapshot, func() {}, nil
	}
	id := sess.nextSubscriber
	sess.nextSubscriber++
	sess.subscribers[id] = callback
	sess.mu.Unlock()
	stop := func() {
		sess.mu.Lock()
		delete(sess.subscribers, id)
		sess.mu.Unlock()
	}
	return snapshot, stop, nil
}

func (s *Service) Watch(key MessageKey, onSnapshot func(Snapshot) error, onPatch Subscriber) (func(), error) {
	if onSnapshot == nil || onPatch == nil {
		return nil, ErrInvalidSink
	}
	sess, err := s.session(key)
	if err != nil {
		return nil, err
	}
	sess.mu.Lock()
	snapshot := sess.snapshotLocked()
	var id uint64
	if !snapshot.Final {
		id = sess.nextSubscriber
		sess.nextSubscriber++
		sess.subscribers[id] = onPatch
	}
	err = onSnapshot(snapshot)
	if err != nil && !snapshot.Final {
		delete(sess.subscribers, id)
	}
	sess.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if snapshot.Final {
		return func() {}, nil
	}
	stop := func() {
		sess.mu.Lock()
		delete(sess.subscribers, id)
		sess.mu.Unlock()
	}
	return stop, nil
}

type SourceView struct {
	store *sourceStore
}

func (v SourceView) Bytes() []byte { return v.store.bytes() }

func (v SourceView) ReadAt(p []byte, off int64) (int, error) { return v.store.ReadAt(p, off) }

func (s *Service) SourceView(key MessageKey) (SourceView, error) {
	sess, err := s.session(key)
	if err != nil {
		return SourceView{}, err
	}
	return SourceView{store: sess.source}, nil
}

func (s *Service) Snapshot(key MessageKey) (Snapshot, error) {
	sess, err := s.session(key)
	if err != nil {
		return Snapshot{}, err
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.snapshotLocked(), nil
}

func (s *Service) Discard(key MessageKey) error {
	if !key.valid() {
		return ErrInvalidKey
	}
	sess, err := s.session(key)
	if errors.Is(err, ErrNoSession) {
		return nil
	}
	if err != nil {
		return err
	}
	s.remove(key, sess)
	return nil
}

func (s *Service) SourceSize(key MessageKey) (int, error) {
	sess, err := s.session(key)
	if err != nil {
		return 0, err
	}
	return sess.source.length(), nil
}

func (s *Service) ReadSource(key MessageKey, p []byte, off int64) (int, error) {
	sess, err := s.session(key)
	if err != nil {
		return 0, err
	}
	return sess.source.ReadAt(p, off)
}

func (s *Service) CopySource(key MessageKey, span marksani.Span) ([]byte, error) {
	sess, err := s.session(key)
	if err != nil {
		return nil, err
	}
	return sess.source.copyRange(span)
}

func (s *Service) session(key MessageKey) (*session, error) {
	if !key.valid() {
		return nil, ErrInvalidKey
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, ErrClosed
	}
	if sess := s.sessions[key]; sess != nil {
		return sess, nil
	}
	return nil, ErrNoSession
}

func (s *Service) openSession(key MessageKey) (*session, error) {
	if !key.valid() {
		return nil, ErrInvalidKey
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, ErrClosed
	}
	if sess := s.sessions[key]; sess != nil {
		return sess, nil
	}
	src := newSourceStore()
	sess := &session{key: key, source: src, subscribers: map[uint64]Subscriber{}}
	sess.stream = marksani.NewStream(key.Item, src, sess.publish, s.options)
	s.sessions[key] = sess
	return sess, nil
}

func (s *Service) finishStandalone(key MessageKey, finalSource []byte) error {
	src := newSourceStore()
	src.append(finalSource)
	stream := marksani.NewStream(key.Item, src, func(marksani.Patch) error { return nil }, s.options)
	if err := stream.Feed(finalSource); err != nil {
		return err
	}
	return stream.Finish()
}

func (s *Service) remove(key MessageKey, target *session) {
	s.mu.Lock()
	if s.sessions[key] == target {
		delete(s.sessions, key)
	}
	s.mu.Unlock()
}

func (k MessageKey) valid() bool {
	return k.Thread != "" && k.Item != ""
}

type session struct {
	key            MessageKey
	mu             sync.Mutex
	source         *sourceStore
	stream         marksani.Stream
	sealed         []marksani.Block
	tail           []marksani.Block
	revision       uint64
	through        int
	final          bool
	subscribers    map[uint64]Subscriber
	nextSubscriber uint64
}

func (s *session) publish(patch marksani.Patch) error {
	s.sealed = append(s.sealed, patch.Sealed...)
	s.tail = patch.Tail
	s.revision = patch.Revision
	s.through = patch.Through
	s.final = patch.Final
	for id, callback := range s.subscribers {
		if err := callback(patch); err != nil {
			delete(s.subscribers, id)
		}
	}
	return nil
}

func (s *session) snapshotLocked() Snapshot {
	return Snapshot{
		Key:             s.key,
		Generation:      s.key.Item,
		DialectRevision: marksani.DialectRevision,
		Revision:        s.revision,
		Through:         s.through,
		Final:           s.final,
		Sealed:          slices.Clone(s.sealed),
		Tail:            slices.Clone(s.tail),
	}
}

type sourceStore struct {
	mu     sync.RWMutex
	chunks [][]byte
	ends   []int
	size   int
}

func newSourceStore() *sourceStore {
	return &sourceStore{}
}

func (s *sourceStore) append(p []byte) {
	if len(p) == 0 {
		return
	}
	chunk := slices.Clone(p)
	s.mu.Lock()
	s.chunks = append(s.chunks, chunk)
	s.size += len(chunk)
	s.ends = append(s.ends, s.size)
	s.mu.Unlock()
}

func (s *sourceStore) bytes() []byte {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]byte, 0, s.size)
	for _, chunk := range s.chunks {
		out = append(out, chunk...)
	}
	return out
}

func (s *sourceStore) length() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.size
}

func (s *sourceStore) ReadAt(p []byte, off int64) (int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.readAtLocked(p, off)
}

func (s *sourceStore) readAtLocked(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, ErrSourceRange
	}
	if len(p) == 0 {
		return 0, nil
	}
	if off >= int64(s.size) {
		return 0, io.EOF
	}
	idx, _ := slices.BinarySearch(s.ends, int(off)+1)
	chunkStart := 0
	if idx > 0 {
		chunkStart = s.ends[idx-1]
	}
	position := int(off)
	n := 0
	for n < len(p) && idx < len(s.chunks) {
		chunk := s.chunks[idx]
		copied := copy(p[n:], chunk[position-chunkStart:])
		n += copied
		position += copied
		chunkStart = s.ends[idx]
		idx++
	}
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (s *sourceStore) copyRange(span marksani.Span) ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if span.Start < 0 || span.End < span.Start || span.End > s.size {
		return nil, ErrSourceRange
	}
	out := make([]byte, span.End-span.Start)
	n, err := s.readAtLocked(out, int64(span.Start))
	if err != nil || n != len(out) {
		return nil, ErrSourceRange
	}
	return out, nil
}

func (s *sourceStore) prefixMatches(p []byte) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(p) < s.size {
		return false
	}
	offset := 0
	for _, chunk := range s.chunks {
		if !bytes.Equal(chunk, p[offset:offset+len(chunk)]) {
			return false
		}
		offset += len(chunk)
	}
	return offset == s.size
}
