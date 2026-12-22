//go:build gui

package panel

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

type changeKey struct {
	item       state.ItemKey
	path       string
	occurrence int
}

type fileDiffEntry struct {
	key        changeKey
	path       string
	kind       string
	diff       string
	omitted    bool
	additions  int
	deletions  int
	counted    bool
	astSummary *rpc.ASTDiffSummary
}

type wireFileChange struct {
	Path        string              `json:"path"`
	Kind        jsontext.Value      `json:"kind"`
	Diff        string              `json:"diff"`
	DiffOmitted bool                `json:"diffOmitted"`
	Additions   *int                `json:"additions"`
	Deletions   *int                `json:"deletions"`
	ASTSummary  *rpc.ASTDiffSummary `json:"astSummary"`
}

type diffLineKind uint8

const (
	diffContext diffLineKind = iota
	diffAdd
	diffDelete
	diffHunk
	diffMeta
)

type parsedDiffLine struct {
	kind diffLineKind
	old  int
	new  int
	text string
}

type splitDiffPair struct {
	hunk  bool
	meta  bool
	text  string
	left  *parsedDiffLine
	right *parsedDiffLine
}

func (c *changesPanel) collectChanges(tv *state.ThreadView, out *[]state.Intent) (entries []fileDiffEntry, loading bool, readErr error) {
	if tv == nil {
		return nil, false, nil
	}
	for _, turn := range tv.Turns {
		for _, item := range turn.Items {
			more, itemLoading, err := c.itemChanges(tv, item, out)
			assignChangeKeys(item.Key, more)
			entries = append(entries, more...)
			loading = loading || itemLoading
			if readErr == nil && err != nil {
				readErr = err
			}
		}
	}
	return entries, loading, readErr
}

func assignChangeKeys(item state.ItemKey, entries []fileDiffEntry) {
	if len(entries) < 2 {
		for i := range entries {
			entries[i].key = changeKey{item: item, path: entries[i].path}
		}
		return
	}
	seen := map[string]int{}
	for i := range entries {
		path := entries[i].path
		entries[i].key = changeKey{item: item, path: path, occurrence: seen[path]}
		seen[path]++
	}
}

func (c *changesPanel) itemChanges(tv *state.ThreadView, item state.ItemView, out *[]state.Intent) ([]fileDiffEntry, bool, error) {
	if item.Header.Type != rpc.KindFileChange {
		return nil, false, nil
	}
	if len(item.Changes) > 0 {
		return liveFileDiffs(item.Changes), false, nil
	}
	for _, ref := range item.Header.Contents {
		if ref.Field != "changes" {
			continue
		}
		raw, loading, err := c.readAllPages(tv, item, ref, out)
		if loading || err != nil || len(raw) == 0 {
			return nil, loading, err
		}
		parsed, parseErr := decodeWireChanges(raw)
		return parsed, false, parseErr
	}
	return nil, false, nil
}

func (c *changesPanel) readAllPages(tv *state.ThreadView, item state.ItemView, ref rpc.ContentReference, out *[]state.Intent) ([]byte, bool, error) {
	var buf []byte
	var offset uint64
	for {
		key := state.ContentKey{Item: item.Key, ContentID: ref.ContentID, Offset: offset}
		page, ok := tv.Content(key)
		if !ok {
			c.requestPage(key, out)
			return nil, true, nil
		}
		if page.Err != nil {
			return nil, false, page.Err
		}
		if page.Loading {
			return nil, true, nil
		}
		buf = append(buf, page.Data...)
		if page.Next >= page.Total || page.Next <= offset {
			return buf, false, nil
		}
		offset = page.Next
	}
}

func (c *changesPanel) requestPage(key state.ContentKey, out *[]state.Intent) {
	if c.asked == nil {
		c.asked = map[state.ContentKey]bool{}
	}
	if c.asked[key] {
		return
	}
	c.asked[key] = true
	*out = append(*out, state.ReadContent{
		Thread: c.thread, Item: key.Item, ContentID: key.ContentID, Offset: key.Offset,
	})
}

func liveFileDiffs(changes []rpc.FileChange) []fileDiffEntry {
	out := make([]fileDiffEntry, 0, len(changes))
	for _, ch := range changes {
		adds, dels := ch.Additions, ch.Deletions
		counted := !ch.DiffOmitted
		if counted && adds == 0 && dels == 0 && ch.Diff != "" {
			adds, dels = countDiffEdits(ch.Diff)
		}
		out = append(out, fileDiffEntry{
			path: ch.Path, kind: ch.Kind, diff: ch.Diff, omitted: ch.DiffOmitted,
			additions: adds, deletions: dels, counted: counted, astSummary: ch.ASTSummary,
		})
	}
	return out
}

func decodeWireChanges(raw []byte) ([]fileDiffEntry, error) {
	var wire []wireFileChange
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, err
	}
	out := make([]fileDiffEntry, 0, len(wire))
	for _, w := range wire {
		entry := fileDiffEntry{
			path: w.Path, kind: parseChangeKind(w.Kind), diff: w.Diff, omitted: w.DiffOmitted, astSummary: w.ASTSummary,
		}
		applyWireCounts(&entry, w)
		out = append(out, entry)
	}
	return out, nil
}

func applyWireCounts(entry *fileDiffEntry, w wireFileChange) {
	if w.Additions != nil || w.Deletions != nil {
		entry.counted = true
		if w.Additions != nil {
			entry.additions = *w.Additions
		}
		if w.Deletions != nil {
			entry.deletions = *w.Deletions
		}
		return
	}
	if !w.DiffOmitted && w.Diff != "" {
		entry.additions, entry.deletions = countDiffEdits(w.Diff)
		entry.counted = true
	}
}

func parseChangeKind(raw jsontext.Value) string {
	if len(raw) == 0 {
		return rpc.KindUpdate
	}
	var str string
	if json.Unmarshal(raw, &str) == nil && str != "" {
		return str
	}
	var obj struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(raw, &obj) == nil && obj.Type != "" {
		return obj.Type
	}
	return rpc.KindUpdate
}

func changeKindLabel(kind string) string {
	switch kind {
	case rpc.KindAdd:
		return "Added"
	case rpc.KindDelete:
		return "Deleted"
	case rpc.KindUpdate, "":
		return "Changed"
	default:
		return kind
	}
}

func fileSummaryText(item fileDiffEntry) string {
	label := changeKindLabel(item.kind)
	if !item.counted {
		return label
	}
	return fmt.Sprintf("%s +%d −%d", label, item.additions, item.deletions)
}

func filterFileDiffs(all []fileDiffEntry, query string) []fileDiffEntry {
	if query == "" {
		return all
	}
	q := strings.ToLower(query)
	out := make([]fileDiffEntry, 0, len(all))
	for _, entry := range all {
		if strings.Contains(strings.ToLower(entry.path), q) || strings.Contains(strings.ToLower(changeKindLabel(entry.kind)), q) {
			out = append(out, entry)
		}
	}
	return out
}

func indexChangeTarget(all []fileDiffEntry, turn, path string) int {
	for i, entry := range all {
		if turn != "" && entry.key.item.Turn != turn {
			continue
		}
		if path != "" && entry.path != path {
			continue
		}
		return i
	}
	return -1
}

func countDiffEdits(diff string) (adds, dels int) {
	for _, ln := range parseUnifiedLines(diff) {
		switch ln.kind {
		case diffAdd:
			adds++
		case diffDelete:
			dels++
		case diffContext, diffHunk, diffMeta:
		}
	}
	return adds, dels
}

type diffRangeCursor struct {
	old, fresh, oldLeft, freshLeft int
}

func parseUnifiedLines(diff string) []parsedDiffLine {
	if strings.TrimSpace(diff) == "" {
		return nil
	}
	var out []parsedDiffLine
	var cursor diffRangeCursor
	for raw := range strings.SplitSeq(strings.TrimSuffix(diff, "\n"), "\n") {
		line := strings.TrimSuffix(raw, "\r")
		inHunk := cursor.oldLeft > 0 || cursor.freshLeft > 0
		item := classifyDiffLine(line, inHunk)
		if item.kind == diffHunk {
			cursor = parseHunkHeader(line)
		} else {
			cursor.step(&item, line)
		}
		out = append(out, item)
	}
	return out
}

func classifyDiffLine(line string, inHunk bool) parsedDiffLine {
	if strings.HasPrefix(line, "@@ ") {
		return parsedDiffLine{kind: diffHunk, text: line}
	}
	if inHunk {
		switch {
		case strings.HasPrefix(line, "+"):
			return parsedDiffLine{kind: diffAdd, text: line[1:]}
		case strings.HasPrefix(line, "-"):
			return parsedDiffLine{kind: diffDelete, text: line[1:]}
		case strings.HasPrefix(line, " "):
			return parsedDiffLine{kind: diffContext, text: line[1:]}
		}
		return parsedDiffLine{kind: diffContext, text: line}
	}
	for _, prefix := range [...]string{"--- ", "+++ ", "Binary files ", "rename ", "diff --git "} {
		if strings.HasPrefix(line, prefix) {
			return parsedDiffLine{kind: diffMeta, text: line}
		}
	}
	return parsedDiffLine{kind: diffContext, text: line}
}

func (c *diffRangeCursor) step(item *parsedDiffLine, raw string) {
	switch {
	case item.kind == diffAdd && c.freshLeft > 0:
		item.new = c.fresh
		c.fresh++
		c.freshLeft--
	case item.kind == diffDelete && c.oldLeft > 0:
		item.old = c.old
		c.old++
		c.oldLeft--
	case item.kind == diffContext && strings.HasPrefix(raw, " ") && c.oldLeft > 0 && c.freshLeft > 0:
		item.old, item.new = c.old, c.fresh
		c.old++
		c.fresh++
		c.oldLeft--
		c.freshLeft--
	}
}

func parseHunkHeader(line string) diffRangeCursor {
	fields, _, ok := strings.Cut(strings.TrimPrefix(line, "@@ -"), " @@")
	if !ok {
		return diffRangeCursor{}
	}
	oldPart, newPart, ok := strings.Cut(fields, " +")
	if !ok {
		return diffRangeCursor{}
	}
	oldStart, oldCount := parseSpan(oldPart)
	newStart, newCount := parseSpan(newPart)
	return diffRangeCursor{old: oldStart, oldLeft: oldCount, fresh: newStart, freshLeft: newCount}
}

func parseSpan(text string) (start, count int) {
	first, length, explicit := strings.Cut(text, ",")
	start, err := strconv.Atoi(first)
	if err != nil || start < 0 {
		return 0, 0
	}
	if !explicit && start != math.MaxInt {
		return start, 1
	}
	count, err = strconv.Atoi(length)
	if err != nil || count < 0 || count > math.MaxInt-start {
		return 0, 0
	}
	return start, count
}

func buildSplitPairs(lines []parsedDiffLine) []splitDiffPair {
	var out []splitDiffPair
	for i := 0; i < len(lines); {
		ln := lines[i]
		if ln.kind == diffHunk || ln.kind == diffMeta {
			out = append(out, splitDiffPair{hunk: ln.kind == diffHunk, meta: ln.kind == diffMeta, text: ln.text})
			i++
			continue
		}
		if ln.kind == diffContext {
			copyLine := ln
			out = append(out, splitDiffPair{left: &copyLine, right: &copyLine})
			i++
			continue
		}
		dels, adds, next := collectEditRun(lines, i)
		for k := range max(len(dels), len(adds)) {
			var pair splitDiffPair
			if k < len(dels) {
				d := dels[k]
				pair.left = &d
			}
			if k < len(adds) {
				a := adds[k]
				pair.right = &a
			}
			out = append(out, pair)
		}
		i = next
	}
	return out
}

func collectEditRun(lines []parsedDiffLine, start int) (dels, adds []parsedDiffLine, next int) {
	i := start
	for i < len(lines) && (lines[i].kind == diffDelete || lines[i].kind == diffAdd) {
		if lines[i].kind == diffDelete {
			dels = append(dels, lines[i])
		} else {
			adds = append(adds, lines[i])
		}
		i++
	}
	return dels, adds, i
}
