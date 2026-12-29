package agent

import (
	"bytes"
	"cmp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
)

type rawSpan struct {
	start  int
	end    int
	state  string
	ev     string
	reason string
	appIDs []string
	srcVer string
}

type spliceProjectionMeta struct {
	appID      string
	evidence   string
	versionID  string
	totalBytes int
}

func projectVersionSpans(parentSpans []rawSpan, splices []event.AppliedSplice, meta spliceProjectionMeta) []rawSpan {
	if len(splices) == 0 {
		return coalesceRawSpans(slices.Clone(parentSpans))
	}
	var out []rawSpan
	prevBefore := 0
	for _, sp := range splices {
		if sp.BeforeOffset > prevBefore {
			shift := sp.AfterOffset - sp.BeforeOffset
			out = append(out, sliceRawSpans(parentSpans, prevBefore, sp.BeforeOffset, shift)...)
		}
		if sp.AfterLen > 0 {
			out = append(out, rawSpan{
				start:  sp.AfterOffset,
				end:    sp.AfterOffset + sp.AfterLen,
				state:  AttrExact,
				ev:     meta.evidence,
				appIDs: []string{meta.appID},
				srcVer: meta.versionID,
			})
		}
		prevBefore = sp.BeforeOffset + sp.BeforeLen
	}
	last := splices[len(splices)-1]
	tailDelta := (last.AfterOffset + last.AfterLen) - (last.BeforeOffset + last.BeforeLen)
	parentEnd := maxParentSpanEnd(parentSpans)
	if parentEnd > prevBefore {
		out = append(out, sliceRawSpans(parentSpans, prevBefore, parentEnd, tailDelta)...)
	}
	if meta.totalBytes > 0 {
		out = clampRawSpans(out, meta.totalBytes)
	}
	return coalesceRawSpans(out)
}

func maxParentSpanEnd(spans []rawSpan) int {
	maxEnd := 0
	for _, sp := range spans {
		if sp.end > maxEnd {
			maxEnd = sp.end
		}
	}
	return maxEnd
}

func clampRawSpans(spans []rawSpan, limit int) []rawSpan {
	out := make([]rawSpan, 0, len(spans))
	for _, sp := range spans {
		if sp.start >= limit {
			continue
		}
		cp := sp
		if cp.end > limit {
			cp.end = limit
		}
		if cp.end > cp.start {
			out = append(out, cp)
		}
	}
	return out
}

func sliceRawSpans(spans []rawSpan, start, end, shift int) []rawSpan {
	if end <= start || len(spans) == 0 {
		return nil
	}
	var out []rawSpan
	for _, sp := range spans {
		if sp.end <= start || sp.start >= end {
			continue
		}
		cs := max(sp.start, start) + shift
		ce := min(sp.end, end) + shift
		if ce <= cs {
			continue
		}
		cp := sp
		cp.start, cp.end = cs, ce
		cp.appIDs = slices.Clone(sp.appIDs)
		out = append(out, cp)
	}
	return out
}

func coalesceRawSpans(spans []rawSpan) []rawSpan {
	if len(spans) <= 1 {
		return spans
	}
	out := make([]rawSpan, 0, len(spans))
	for _, sp := range spans {
		if sp.end <= sp.start {
			continue
		}
		n := len(out)
		if n > 0 && canMergeRawSpans(out[n-1], sp) {
			out[n-1].end = sp.end
			continue
		}
		out = append(out, sp)
	}
	return out
}

func canMergeRawSpans(a, b rawSpan) bool {
	return a.end == b.start &&
		a.state == b.state &&
		a.ev == b.ev &&
		a.reason == b.reason &&
		a.srcVer == b.srcVer &&
		slices.Equal(a.appIDs, b.appIDs)
}

func downgradeSpansToCandidate(spans []rawSpan, evKind string) []rawSpan {
	if len(spans) == 0 {
		return nil
	}
	out := make([]rawSpan, 0, len(spans))
	for _, sp := range spans {
		cp := sp
		cp.appIDs = slices.Clone(sp.appIDs)
		switch cp.state {
		case AttrExact:
			cp.state = AttrCandidate
			cp.ev = evKind
		case AttrAmbiguous, AttrCandidate:
			cp.ev = evKind
		}
		out = append(out, cp)
	}
	return out
}

func fillUnknownGaps(spans []rawSpan, boundStart, boundEnd int) []rawSpan {
	if boundEnd <= boundStart {
		return nil
	}
	clipped := sliceRawSpans(spans, boundStart, boundEnd, 0)
	slices.SortFunc(clipped, func(a, b rawSpan) int {
		return cmp.Compare(a.start, b.start)
	})
	var out []rawSpan
	cursor := boundStart
	for _, sp := range clipped {
		if sp.start > cursor {
			out = append(out, rawSpan{
				start: cursor,
				end:   sp.start,
				state: AttrUnknown,
				ev:    EvidenceUnattributed,
			})
		}
		if sp.end > cursor {
			cp := sp
			if cp.start < cursor {
				cp.start = cursor
			}
			out = append(out, cp)
			cursor = cp.end
		}
	}
	if cursor < boundEnd {
		out = append(out, rawSpan{
			start: cursor,
			end:   boundEnd,
			state: AttrUnknown,
			ev:    EvidenceUnattributed,
		})
	}
	return coalesceRawSpans(out)
}

type indexedTextLine struct {
	start int
	end   int
	text  string
}

func splitIndexedLines(data []byte) []indexedTextLine {
	if len(data) == 0 {
		return nil
	}
	var out []indexedTextLine
	start := 0
	for start < len(data) {
		nl := bytes.IndexByte(data[start:], '\n')
		end := len(data)
		if nl >= 0 {
			end = start + nl + 1
		}
		out = append(out, indexedTextLine{start: start, end: end, text: string(data[start:end])})
		start = end
	}
	return out
}

func alignSurvivingSpans(sourceVersionID string, srcBytes, tgtBytes []byte) []event.AliasSurvivingSpan {
	if len(srcBytes) == 0 || len(tgtBytes) == 0 {
		return nil
	}
	if bytes.Equal(srcBytes, tgtBytes) {
		return []event.AliasSurvivingSpan{{
			TargetStart:     0,
			TargetEnd:       len(tgtBytes),
			SourceVersionID: sourceVersionID,
			SourceStart:     0,
			SourceEnd:       len(srcBytes),
		}}
	}
	sLines := splitIndexedLines(srcBytes)
	tLines := splitIndexedLines(tgtBytes)
	var out []event.AliasSurvivingSpan
	alignLineRegion(&out, sourceVersionID, srcBytes, tgtBytes, sLines, tLines)
	return coalesceSurvivingSpans(out)
}

func alignLineRegion( //nolint:revive // internal recursive alignment passes source and target byte/line slices
	out *[]event.AliasSurvivingSpan,
	sourceVersionID string,
	srcBytes, tgtBytes []byte,
	sLines, tLines []indexedTextLine,
) {
	if len(sLines) == 0 || len(tLines) == 0 {
		return
	}
	sStart, sEnd := sLines[0].start, sLines[len(sLines)-1].end
	tStart, tEnd := tLines[0].start, tLines[len(tLines)-1].end
	if bytes.Equal(srcBytes[sStart:sEnd], tgtBytes[tStart:tEnd]) {
		*out = append(*out, event.AliasSurvivingSpan{
			TargetStart:     tStart,
			TargetEnd:       tEnd,
			SourceVersionID: sourceVersionID,
			SourceStart:     sStart,
			SourceEnd:       sEnd,
		})
		return
	}
	anchors := uniqueIndexedLineAnchors(sLines, tLines)
	if len(anchors) == 0 {
		appendUnanchoredRegion(out, sourceVersionID, sLines, tLines)
		return
	}
	sCur, tCur := 0, 0
	for _, anc := range anchors {
		alignLineRegion(out, sourceVersionID, srcBytes, tgtBytes, sLines[sCur:anc.sIdx], tLines[tCur:anc.tIdx])
		sLine := sLines[anc.sIdx]
		tLine := tLines[anc.tIdx]
		*out = append(*out, event.AliasSurvivingSpan{
			TargetStart:     tLine.start,
			TargetEnd:       tLine.end,
			SourceVersionID: sourceVersionID,
			SourceStart:     sLine.start,
			SourceEnd:       sLine.end,
		})
		sCur = anc.sIdx + 1
		tCur = anc.tIdx + 1
	}
	alignLineRegion(out, sourceVersionID, srcBytes, tgtBytes, sLines[sCur:], tLines[tCur:])
}

func appendUnanchoredRegion(
	out *[]event.AliasSurvivingSpan,
	sourceVersionID string,
	sLines, tLines []indexedTextLine,
) {
	srcRangesByText := indexDuplicateSourceRanges(sLines)
	for _, tl := range tLines {
		if strings.TrimSpace(tl.text) == "" {
			continue
		}
		ranges, exists := srcRangesByText[tl.text]
		if !exists {
			continue
		}
		var candRanges []event.AliasSourceRange
		if len(ranges) > 1 {
			candRanges = slices.Clone(ranges)
		}
		*out = append(*out, event.AliasSurvivingSpan{
			TargetStart:           tl.start,
			TargetEnd:             tl.end,
			SourceVersionID:       sourceVersionID,
			SourceStart:           ranges[0].Start,
			SourceEnd:             ranges[len(ranges)-1].End,
			Ambiguous:             true,
			CandidateSourceRanges: candRanges,
		})
	}
}

func indexDuplicateSourceRanges(sLines []indexedTextLine) map[string][]event.AliasSourceRange {
	ranges := make(map[string][]event.AliasSourceRange, len(sLines))
	for _, sl := range sLines {
		ranges[sl.text] = append(ranges[sl.text], event.AliasSourceRange{Start: sl.start, End: sl.end})
	}
	return ranges
}

type indexedAnchor struct {
	sIdx int
	tIdx int
}

func uniqueIndexedLineAnchors(sLines, tLines []indexedTextLine) []indexedAnchor {
	sUnique := uniqueIndexedPositions(sLines)
	tUnique := uniqueIndexedPositions(tLines)
	var pairs []indexedAnchor
	for i, line := range sLines {
		si, okS := sUnique[line.text]
		ti, okT := tUnique[line.text]
		if okS && okT && si == i {
			pairs = append(pairs, indexedAnchor{sIdx: si, tIdx: ti})
		}
	}
	return longestIncreasingIndexedAnchors(pairs)
}

func uniqueIndexedPositions(lines []indexedTextLine) map[string]int {
	counts := make(map[string]int, len(lines))
	pos := make(map[string]int, len(lines))
	for i, l := range lines {
		if strings.TrimSpace(l.text) == "" {
			continue
		}
		counts[l.text]++
		pos[l.text] = i
	}
	for k, c := range counts {
		if c != 1 {
			delete(pos, k)
		}
	}
	return pos
}

func longestIncreasingIndexedAnchors(pairs []indexedAnchor) []indexedAnchor {
	if len(pairs) == 0 {
		return nil
	}
	tails := make([]int, 0, len(pairs))
	prev := make([]int, len(pairs))
	for i := range prev {
		prev[i] = -1
	}
	for i, p := range pairs {
		pos, _ := slices.BinarySearchFunc(tails, p.tIdx, func(idx int, target int) int {
			return pairs[idx].tIdx - target
		})
		if pos > 0 {
			prev[i] = tails[pos-1]
		}
		if pos == len(tails) {
			tails = append(tails, i)
		} else {
			tails[pos] = i
		}
	}
	out := make([]indexedAnchor, len(tails))
	cur := tails[len(tails)-1]
	for k := len(tails) - 1; k >= 0; k-- {
		out[k] = pairs[cur]
		cur = prev[cur]
	}
	return out
}

func coalesceSurvivingSpans(spans []event.AliasSurvivingSpan) []event.AliasSurvivingSpan {
	if len(spans) <= 1 {
		return spans
	}
	out := make([]event.AliasSurvivingSpan, 0, len(spans))
	for _, sp := range spans {
		if sp.TargetEnd <= sp.TargetStart {
			continue
		}
		n := len(out)
		if n > 0 && canMergeSurviving(out[n-1], sp) {
			out[n-1].TargetEnd = sp.TargetEnd
			out[n-1].SourceEnd = sp.SourceEnd
			continue
		}
		out = append(out, sp)
	}
	return out
}

func canMergeSurviving(a, b event.AliasSurvivingSpan) bool {
	if a.Ambiguous || b.Ambiguous {
		return false
	}
	return a.SourceVersionID == b.SourceVersionID &&
		a.TargetEnd == b.TargetStart &&
		a.SourceEnd == b.SourceStart
}

type lineByteBounds struct {
	start int
	end   int
}

type fileLineTable struct {
	totalBytes      int
	validUTF8       bool
	lineEnding      string
	hasFinalNewline bool
	lines           []lineByteBounds
}

func indexFileLines(raw []byte) fileLineTable {
	t := fileLineTable{
		totalBytes:      len(raw),
		validUTF8:       utf8.Valid(raw),
		lineEnding:      "none",
		hasFinalNewline: len(raw) > 0 && raw[len(raw)-1] == '\n',
	}
	if len(raw) == 0 {
		return t
	}
	lfCount, crlfCount := 0, 0
	start := 0
	for start < len(raw) {
		nl := bytes.IndexByte(raw[start:], '\n')
		if nl < 0 {
			t.lines = append(t.lines, lineByteBounds{start: start, end: len(raw)})
			break
		}
		absNL := start + nl
		if absNL > start && raw[absNL-1] == '\r' {
			crlfCount++
		} else {
			lfCount++
		}
		t.lines = append(t.lines, lineByteBounds{start: start, end: absNL + 1})
		start = absNL + 1
	}
	t.lineEnding = classifyLineEnding(lfCount, crlfCount)
	return t
}

func classifyLineEnding(lfCount, crlfCount int) string {
	switch {
	case lfCount > 0 && crlfCount > 0:
		return "mixed"
	case crlfCount > 0:
		return "crlf"
	case lfCount > 0:
		return "lf"
	default:
		return "none"
	}
}

func (t fileLineTable) lineRangeToBytes(startLine, endLine int) (int, int, error) {
	if startLine < 1 || endLine < startLine || endLine > len(t.lines) {
		return 0, 0, ErrProvenanceInvalidRange
	}
	return t.lines[startLine-1].start, t.lines[endLine-1].end, nil
}

func (t fileLineTable) bytesToLineRange(startByte, endByte int) (int, int) {
	if len(t.lines) == 0 || endByte <= startByte {
		return 0, 0
	}
	sIdx, _ := slices.BinarySearchFunc(t.lines, startByte, func(lb lineByteBounds, pos int) int {
		if lb.end <= pos {
			return -1
		}
		if lb.start > pos {
			return 1
		}
		return 0
	})
	lastByte := endByte - 1
	eIdx, _ := slices.BinarySearchFunc(t.lines, lastByte, func(lb lineByteBounds, pos int) int {
		if lb.end <= pos {
			return -1
		}
		if lb.start > pos {
			return 1
		}
		return 0
	})
	sIdx = min(max(sIdx, 0), len(t.lines)-1)
	eIdx = min(max(eIdx, sIdx), len(t.lines)-1)
	return sIdx + 1, eIdx + 1
}
