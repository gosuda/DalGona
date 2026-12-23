package figure

import (
	"context"
	"errors"
	"math"
	"time"
)

func (s *Service) Fetch(ctx context.Context, ref Ref) (Result, error) {
	entry, err := s.lookup(ref)
	if err != nil {
		return Result{}, err
	}
	if len(entry.source) > SourceLimit {
		return fallbackResult(ref, entry.source, ReasonLimits, "figure source exceeds size limit"), nil
	}
	if !validKind(ref.Kind) {
		return fallbackResult(ref, entry.source, ReasonUnsupported, "unsupported figure kind"), nil
	}
	if ref.Kind == KindMath && invalidScale(ref.Inputs.Scale) {
		return fallbackResult(ref, entry.source, ReasonLimits, "figure scale is invalid"), nil
	}
	cached, ok, err := s.cachedResultIfCurrent(ref)
	if err != nil {
		return Result{}, err
	}
	if ok {
		return cached, nil
	}
	return s.fetchUncached(ctx, ref, entry)
}

func (s *Service) cachedResultIfCurrent(ref Ref) (Result, bool, error) {
	entry, ok := s.cacheGet(ref.Digest)
	if !ok {
		return Result{}, false, nil
	}
	if !s.isCurrent(ref) {
		return Result{}, false, ErrStaleRef
	}
	return resultFromCache(ref, entry), true, nil
}

func resultFromCache(ref Ref, entry cacheEntry) Result {
	return Result{
		Ref: ref, Kind: ref.Kind, PNG: entry.png,
		Width: entry.width, Height: entry.height, Baseline: entry.baseline,
		Nodes: entry.nodes, Edges: entry.edges,
		AccessibleText: entry.access, Source: entry.source,
	}
}

func (s *Service) fetchUncached(ctx context.Context, ref Ref, entry sealedEntry) (Result, error) {
	if !s.admit() {
		if s.isClosed() {
			return s.fallbackIfCurrent(ref, entry, ReasonClosed, "figure service is closed")
		}
		return s.fallbackIfCurrent(ref, entry, ReasonSaturation, "figure queue is full")
	}
	defer s.inflight.Done()
	deadline := time.Now().Add(s.timeoutFor(ref.Kind))
	w, err := s.acquireWorker(ctx, deadline)
	if err != nil {
		return s.fallbackIfCurrent(ref, entry, acquireReason(ctx, err), err.Error())
	}
	defer s.finishRunning()
	outcome := s.runJob(ctx, deadline, w, ref, entry.source)
	s.releaseWorker(w, outcome.reusable)
	if !s.isCurrent(ref) {
		return Result{}, ErrStaleRef
	}
	return s.resultFromOutcome(ref, entry, outcome)
}

func (s *Service) fallbackIfCurrent(ref Ref, entry sealedEntry, reason Reason, detail string) (Result, error) {
	if !s.isCurrent(ref) {
		return Result{}, ErrStaleRef
	}
	return fallbackResult(ref, entry.source, reason, detail), nil
}

func acquireReason(ctx context.Context, err error) Reason {
	switch {
	case errors.Is(err, errAcquireClosed), errors.Is(err, ErrClosed):
		return ReasonClosed
	case errors.Is(err, errAcquireTimeout), errors.Is(err, context.DeadlineExceeded):
		return ReasonTimeout
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return ReasonTimeout
	default:
		if errors.Is(ctx.Err(), context.Canceled) {
			return ReasonCrash
		}
		return ReasonTimeout
	}
}

func (s *Service) resultFromOutcome(ref Ref, entry sealedEntry, outcome jobOutcome) (Result, error) {
	if outcome.reason != ReasonNone {
		return fallbackResult(ref, entry.source, outcome.reason, outcome.detail), nil
	}
	return s.successResult(ref, entry.source, outcome)
}

func (s *Service) successResult(ref Ref, source []byte, outcome jobOutcome) (Result, error) {
	if reason, detail := validatePNG(outcome); reason != ReasonNone {
		return fallbackResult(ref, source, reason, detail), nil
	}
	width, height, _ := pngDims(outcome.png)
	result := Result{
		Ref: ref, Kind: ref.Kind, PNG: outcome.png,
		Width: width, Height: height, Baseline: outcome.header.Baseline,
		Nodes: outcome.header.Nodes, Edges: outcome.header.Edges,
		AccessibleText: string(source), Source: cloneBytes(source),
	}
	if !s.cachePutIfCurrent(ref, cacheEntry{
		key: ref.Digest, png: result.PNG, source: result.Source, access: result.AccessibleText,
		width: result.Width, height: result.Height, baseline: result.Baseline,
		nodes: result.Nodes, edges: result.Edges,
	}) {
		return Result{}, ErrStaleRef
	}
	return result, nil
}

func validatePNG(outcome jobOutcome) (Reason, string) {
	if len(outcome.png) == 0 {
		return ReasonCrash, "worker returned no PNG"
	}
	if len(outcome.png) > MaxResultBytes {
		return ReasonLimits, "figure PNG exceeds result size limit"
	}
	if outcome.header.Nodes > MaxNodes || outcome.header.Edges > MaxEdges {
		return ReasonLimits, "figure exceeds node or edge limit"
	}
	width, height, err := pngDims(outcome.png)
	if err != nil {
		return ReasonCrash, err.Error()
	}
	if pixelOver(width, height) {
		return ReasonLimits, "figure PNG exceeds pixel limit"
	}
	return ReasonNone, ""
}

func pixelOver(width, height int) bool {
	return width > MaxPixels || height > MaxPixels || height > 0 && width > MaxPixels/height
}

func invalidScale(scale float32) bool {
	return math.IsNaN(float64(scale)) || math.IsInf(float64(scale), 0) || scale > maxMathScale
}

func cloneBytes(src []byte) []byte {
	out := make([]byte, len(src))
	copy(out, src)
	return out
}
