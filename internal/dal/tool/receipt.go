package tool

import (
	"bytes"
	"slices"
)

type EditOp string

const (
	EditOpCreate EditOp = "create"
	EditOpUpdate EditOp = "update"
	EditOpDelete EditOp = "delete"
	EditOpRename EditOp = "rename"
	EditOpNoop   EditOp = "noop"
)

type ReceiptOutcome string

const (
	ReceiptNoop              ReceiptOutcome = "noop"
	ReceiptComplete          ReceiptOutcome = "complete"
	ReceiptCompleteWithError ReceiptOutcome = "complete_with_error"
	ReceiptPartial           ReceiptOutcome = "partial"
	ReceiptRestored          ReceiptOutcome = "restored"
	ReceiptNone              ReceiptOutcome = "none"
	ReceiptIndeterminate     ReceiptOutcome = "indeterminate"
	ReceiptConflict          ReceiptOutcome = "conflict"
)

type InterferenceKind string

const (
	InterferenceNone        InterferenceKind = ""
	InterferenceCoordinated InterferenceKind = "coordinated_conflict"
	InterferenceExternal    InterferenceKind = "external_interference"
)

type ByteSplice struct {
	Offset   int
	Deleted  int
	Inserted int
}

type PathReceipt struct {
	Path        string
	FromPath    string
	Op          EditOp
	PreSHA      string
	PostSHA     string
	ObservedSHA string
	BeforeBytes int
	AfterBytes  int
	PathState   string
	Outcome     ReceiptOutcome
	Splices     []ByteSplice
}

type EditReceipt struct {
	Style        string
	Outcome      ReceiptOutcome
	Commit       CommitState
	Interference InterferenceKind
	SupersededBy string
	Paths        []PathReceipt
}

func VerifyByteSplices(before, after []byte, splices []ByteSplice) bool {
	if len(splices) == 0 {
		return bytes.Equal(before, after)
	}
	var out bytes.Buffer
	out.Grow(len(after))
	cursor := 0
	for _, sp := range splices {
		if sp.Offset < cursor || sp.Deleted < 0 || sp.Inserted < 0 || sp.Offset+sp.Deleted > len(before) {
			return false
		}
		out.Write(before[cursor:sp.Offset])
		afterPos := out.Len()
		if afterPos+sp.Inserted > len(after) {
			return false
		}
		out.Write(after[afterPos : afterPos+sp.Inserted])
		cursor = sp.Offset + sp.Deleted
	}
	out.Write(before[cursor:])
	return bytes.Equal(out.Bytes(), after)
}

func DiffByteSplices(before, after []byte) []ByteSplice {
	if bytes.Equal(before, after) {
		return nil
	}
	if len(before) == 0 {
		return []ByteSplice{{Offset: 0, Deleted: 0, Inserted: len(after)}}
	}
	if len(after) == 0 {
		return []ByteSplice{{Offset: 0, Deleted: len(before), Inserted: 0}}
	}
	bLines := splitRawLines(before)
	aLines := splitRawLines(after)
	var out []ByteSplice
	appendAnchoredSplices(&out, anchoredSpliceInput{before: before, after: after, bLines: bLines, aLines: aLines, bEmptyAt: len(before), aEmptyAt: len(after)})
	if !VerifyByteSplices(before, after, out) {
		return []ByteSplice{singleTrimmedSplice(before, after, 0, len(before), 0, len(after))}
	}
	return out
}

type rawLineSlice struct {
	start int
	end   int
	text  string
}

func splitRawLines(data []byte) []rawLineSlice {
	if len(data) == 0 {
		return nil
	}
	var lines []rawLineSlice
	start := 0
	for start < len(data) {
		idx := bytes.IndexByte(data[start:], '\n')
		end := len(data)
		if idx >= 0 {
			end = start + idx + 1
		}
		lines = append(lines, rawLineSlice{start: start, end: end, text: string(data[start:end])})
		start = end
	}
	return lines
}

type anchoredSpliceInput struct {
	before   []byte
	after    []byte
	bLines   []rawLineSlice
	aLines   []rawLineSlice
	bEmptyAt int
	aEmptyAt int
}

func appendAnchoredSplices(out *[]ByteSplice, in anchoredSpliceInput) {
	pre := commonLinePrefix(in.bLines, in.aLines)
	bRem := in.bLines[pre:]
	aRem := in.aLines[pre:]
	suf := commonLineSuffix(bRem, aRem)
	bMid := bRem[:len(bRem)-suf]
	aMid := aRem[:len(aRem)-suf]
	if len(bMid) == 0 && len(aMid) == 0 {
		return
	}
	bEnd := regionEnd(in.bLines, in.bEmptyAt)
	aEnd := regionEnd(in.aLines, in.aEmptyAt)
	bMidEnd := middleEnd(in.bLines, suf, bEnd)
	aMidEnd := middleEnd(in.aLines, suf, aEnd)
	anchors := uniqueLineAnchors(bMid, aMid)
	if len(anchors) == 0 {
		bStart, bEnd := sliceByteBounds(bMid, emptyPosition(in.bLines, pre, bMidEnd))
		aStart, aEnd := sliceByteBounds(aMid, emptyPosition(in.aLines, pre, aMidEnd))
		sp := singleTrimmedSplice(in.before, in.after, bStart, bEnd, aStart, aEnd)
		if sp.Deleted > 0 || sp.Inserted > 0 {
			*out = append(*out, sp)
		}
		return
	}
	bCur, aCur := 0, 0
	for _, anc := range anchors {
		appendAnchoredSplices(out, anchoredSpliceInput{before: in.before, after: in.after, bLines: bMid[bCur:anc.bIdx], aLines: aMid[aCur:anc.aIdx], bEmptyAt: bMid[anc.bIdx].start, aEmptyAt: aMid[anc.aIdx].start})
		bCur = anc.bIdx + 1
		aCur = anc.aIdx + 1
	}
	appendAnchoredSplices(out, anchoredSpliceInput{before: in.before, after: in.after, bLines: bMid[bCur:], aLines: aMid[aCur:], bEmptyAt: bMidEnd, aEmptyAt: aMidEnd})
}

func regionEnd(lines []rawLineSlice, emptyAt int) int {
	if len(lines) > 0 {
		return lines[len(lines)-1].end
	}
	return emptyAt
}

func middleEnd(lines []rawLineSlice, suffix, end int) int {
	if suffix > 0 {
		return lines[len(lines)-suffix].start
	}
	return end
}

func emptyPosition(lines []rawLineSlice, index, end int) int {
	if index < len(lines) {
		return lines[index].start
	}
	return end
}

func sliceByteBounds(sub []rawLineSlice, emptyAt int) (int, int) {
	if len(sub) > 0 {
		return sub[0].start, sub[len(sub)-1].end
	}
	return emptyAt, emptyAt
}

func commonLinePrefix(b, a []rawLineSlice) int {
	limit := min(len(b), len(a))
	i := 0
	for i < limit && b[i].text == a[i].text {
		i++
	}
	return i
}

func commonLineSuffix(b, a []rawLineSlice) int {
	limit := min(len(b), len(a))
	i := 0
	for i < limit && b[len(b)-1-i].text == a[len(a)-1-i].text {
		i++
	}
	return i
}

type lineAnchorPair struct {
	bIdx int
	aIdx int
}

func uniqueLineAnchors(b, a []rawLineSlice) []lineAnchorPair {
	bPos := uniqueLinePositions(b)
	aPos := uniqueLinePositions(a)
	var pairs []lineAnchorPair
	for i, line := range b {
		bi, okB := bPos[line.text]
		ai, okA := aPos[line.text]
		if okB && okA && bi == i {
			pairs = append(pairs, lineAnchorPair{bIdx: bi, aIdx: ai})
		}
	}
	return longestIncreasingAnchors(pairs)
}

func uniqueLinePositions(lines []rawLineSlice) map[string]int {
	counts := make(map[string]int, len(lines))
	pos := make(map[string]int, len(lines))
	for i, line := range lines {
		counts[line.text]++
		pos[line.text] = i
	}
	for k, c := range counts {
		if c != 1 {
			delete(pos, k)
		}
	}
	return pos
}

func longestIncreasingAnchors(pairs []lineAnchorPair) []lineAnchorPair {
	if len(pairs) == 0 {
		return nil
	}
	tails := make([]int, 0, len(pairs))
	prev := make([]int, len(pairs))
	for i := range prev {
		prev[i] = -1
	}
	for i, p := range pairs {
		pos, _ := slices.BinarySearchFunc(tails, p.aIdx, func(idx int, target int) int {
			return pairs[idx].aIdx - target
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
	out := make([]lineAnchorPair, len(tails))
	cur := tails[len(tails)-1]
	for k := len(tails) - 1; k >= 0; k-- {
		out[k] = pairs[cur]
		cur = prev[cur]
	}
	return out
}

func singleTrimmedSplice(before, after []byte, bStart, bEnd, aStart, aEnd int) ByteSplice { //nolint:revive // internal slice bounds helper takes before and after ranges
	for bStart < bEnd && aStart < aEnd && before[bStart] == after[aStart] {
		bStart++
		aStart++
	}
	for bEnd > bStart && aEnd > aStart && before[bEnd-1] == after[aEnd-1] {
		bEnd--
		aEnd--
	}
	return ByteSplice{
		Offset:   bStart,
		Deleted:  bEnd - bStart,
		Inserted: aEnd - aStart,
	}
}
