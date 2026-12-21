//go:build gui

package transcript

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"gioui.org/io/key"
	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

type replayTurn struct {
	Role string
	Text string
}

type replayRow struct {
	ID    string
	Turns []replayTurn
}

type replayNode struct {
	Role        int
	Name        string
	Description string
	Value       string
}

type replayView struct {
	Nodes     []replayNode
	Streaming []replayNode
}

type replayRecord struct {
	ID    string
	Index int
	Mode  string
	View  replayView
	Links []string
	Copy  string
	Notes []string
}

type replayStamp struct {
	Kind    string
	Answer  int
	Lane    string
	Width   int
	Elapsed int64
	Prefix  int64
	Launch  int64
	Feeds   int
}

func TestRecordClientBaseline(t *testing.T) {
	entry := time.Now()
	if !slices.ContainsFunc(os.Environ(), func(v string) bool {
		return strings.HasPrefix(v, "DALGONA_REPLAY_")
	}) {
		t.Skip("no replay configuration")
	}
	epoch, err := strconv.ParseInt(os.Getenv("DALGONA_REPLAY_EPOCH_NS"), 10, 64)
	if err != nil || epoch <= 0 || epoch > entry.UnixNano() {
		t.Fatal("invalid replay epoch")
	}
	stats := replayOpenOutput(t, os.Getenv("DALGONA_REPLAY_STATS"))
	launch := entry.UnixNano() - epoch
	stats.launch(launch)
	first, last, _ := strings.Cut(os.Getenv("DALGONA_REPLAY_RANGE"), "-")
	s := replayShard{stamp: replayStamp{Kind: "capture", Lane: os.Getenv("DALGONA_REPLAY_LANE"), Launch: launch, Answer: 1}, reason: "input"}
	defer func() {
		if t.Failed() {
			s.failure(stats)
		}
	}()
	s.stamp.Answer = replayOrdinal(t, first)
	source := os.Getenv("DALGONA_REPLAY_SOURCE")
	replayDirectory(t, source)
	deadline, err := strconv.ParseInt(os.Getenv("DALGONA_REPLAY_DEADLINE_NS"), 10, 64)
	if err != nil || deadline <= epoch {
		t.Fatal("invalid replay deadline")
	}
	s.reason = "output"
	out := replayOpenOutput(t, os.Getenv("DALGONA_REPLAY_OUTPUT"))
	s.reason = "input"
	s.start(t, entry, deadline)
	s.check(t, 0)
	row := replayReadThread(t, source)
	s.bounds(t, row, replayOrdinal(t, last))
	s.run(t, row, func(t *testing.T, rec replayRecord) {
		s.reason = "output"
		out.record(rec)
		s.stamp.Elapsed = s.elapsed()
		s.reason = "stats"
		s.captured(stats, rec.Index)
	})
}

func (s *replayShard) captured(stats replayWriter, index int) {
	stats.capture(s.stamp)
	s.complete = index == s.last
	s.stamp.Answer++
}

func (s *replayShard) failure(stats replayWriter) {
	if s.complete {
		return
	}
	stats.gap(replayGap{"gap", s.stamp.Answer, s.stamp.Lane, 0, s.reason})
}

func TestReplayShutdownFailureAfterFinalStamp(t *testing.T) {
	var buf bytes.Buffer
	stats := replayWriter{t, jsontext.NewEncoder(&buf)}
	s := replayShard{stamp: replayStamp{Kind: "capture", Answer: 2, Lane: "resumed"}, last: 5}
	s.captured(stats, 3)
	s.failure(stats)
	if !strings.Contains(buf.String(), `"kind":"gap","answer":3`) {
		t.Fatalf("missing next answer gap: %s", &buf)
	}
	buf.Reset()
	s.captured(stats, 5)
	s.failure(stats)
	if strings.Contains(buf.String(), `"kind":"gap"`) {
		t.Fatalf("unexpected shutdown gap: %s", &buf)
	}
}

type replayGap struct {
	Kind   string
	Answer int
	Lane   string
	Width  int
	Reason string
}

func (s *replayShard) start(t *testing.T, entry time.Time, deadline int64) {
	s.limit = deadline - entry.UnixNano()
	s.elapsed = replayStopwatch(t, entry)
	timer := time.NewTimer(time.Duration(s.limit) - time.Since(entry))
	s.expired = timer.C
	t.Cleanup(func() { timer.Stop() })
}

func (s *replayShard) check(t *testing.T, reserve int64) int64 {
	now := s.elapsed()
	if s.limit-now <= reserve {
		s.reason = "deadline"
		t.Fatal("native replay deadline")
	}
	return now
}

func replayStopwatch(t *testing.T, entry time.Time) func() int64 {
	request := make(chan struct{})
	stamp := make(chan int64)
	go func() {
		for range request {
			stamp <- time.Since(entry).Nanoseconds()
		}
	}()
	t.Cleanup(func() { close(request) })
	return func() int64 {
		request <- struct{}{}
		return <-stamp
	}
}

func (s *replayShard) bounds(t *testing.T, row replayRow, last int) {
	t.Helper()
	mode := s.stamp.Lane
	if mode != "live" && mode != "resumed" {
		t.Fatal("invalid native replay lane")
	}
	var answers []int
	for i, turn := range row.Turns {
		if turn.Role == "assistant" {
			answers = append(answers, i)
		}
	}
	first := s.stamp.Answer
	if last < first || last > len(answers) {
		t.Fatal("invalid native replay answer range")
	}
	s.first, s.last = answers[first-1], answers[last-1]
}

func replayOrdinal(t *testing.T, raw string) int {
	t.Helper()
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || strconv.Itoa(n) != raw {
		t.Fatal("invalid replay ordinal")
	}
	return n
}

func replayDirectory(t *testing.T, path string) string {
	t.Helper()
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		t.Fatal("expected absolute clean replay path")
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		t.Fatal("resolve replay directory")
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		t.Fatal("expected private replay directory")
	}
	replayRejectWorktree(t, dir)
	return dir
}

func replayRejectWorktree(t *testing.T, dir string) {
	t.Helper()
	for parent := dir; ; parent = filepath.Dir(parent) {
		if _, err := os.Lstat(filepath.Join(parent, ".git")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("replay directory is inside a repository")
		}
		if filepath.Dir(parent) == parent {
			break
		}
	}
}

func replayOpenOutput(t *testing.T, path string) replayWriter {
	t.Helper()
	dir := replayDirectory(t, path)
	file, err := os.OpenFile(filepath.Join(dir, filepath.Base(path)), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal("open replay output")
	}
	t.Cleanup(func() {
		if file.Close() != nil {
			t.Error("close replay output")
		}
	})
	return replayWriter{t, jsontext.NewEncoder(file)}
}

type replayShard struct {
	stamp          replayStamp
	first, last    int
	elapsed        func() int64
	expired        <-chan time.Time
	limit, longest int64
	reason         string
	complete       bool
	observe        func(replayDispatch)
}

func (s *replayShard) run(t *testing.T, row replayRow, emit func(*testing.T, replayRecord)) {
	t.Helper()
	s.reason = "delivery"
	turns := row.Turns[:s.last+1]
	var history []replayTurn
	if s.stamp.Lane == "resumed" {
		history = turns
	}
	build := s.history(history)
	load := func(d *daemon) []rpc.HistoryTurn {
		supplied := build(d)
		if s.stamp.Lane == "resumed" && !matchesReplayHistory(d, supplied, row.Turns[:s.last+1]) {
			d.t.Fatal("native resumed history differs from source")
		}
		return supplied
	}
	withTranscriptDeps(t, "", Deps{}, load, func(t *testing.T, h *harness) {
		h.size.Y = 900
		for index, turn := range turns {
			if s.stamp.Lane == "resumed" && index < s.first {
				continue
			}
			if index == s.first {
				h.ax = accesstest.New()
			}
			s.step(h, replayAnswer{id: row.ID, target: index, mode: s.stamp.Lane, text: turn.Text, shard: s}, turn.Role, emit)
		}
	})
}

func matchesReplayHistory(d *daemon, supplied []rpc.HistoryTurn, source []replayTurn) bool {
	if len(supplied) != len(source) {
		return false
	}
	for i, turn := range supplied {
		if turn.TurnID != fmt.Sprintf("replay-%d", i) || len(turn.Items) != 1 {
			return false
		}
		item := turn.Items[0]
		kind := rpc.KindUser
		if source[i].Role == "assistant" {
			kind = rpc.KindAgent
		}
		if item.Type != kind || len(item.Contents) != 1 || item.Contents[0].Field != "text" {
			return false
		}
		text, ok := d.contents[item.Contents[0].ContentID]
		if !ok || string(text) != source[i].Text {
			return false
		}
	}
	return true
}

func (s *replayShard) step(h *harness, a replayAnswer, role string, emit func(*testing.T, replayRecord)) {
	s.reason = "delivery"
	if role == "user" {
		if a.mode == "live" {
			s.check(h.t, 0)
			a.stream(h, rpc.KindUser)
		}
		return
	}
	if a.target == s.first && a.mode == "live" {
		h.settle()
	}
	start := s.check(h.t, s.longest)
	if a.target == s.first {
		s.stamp.Prefix = start
	}
	if a.mode == "live" {
		a.stream(h, rpc.KindAgent)
		s.stamp.Feeds++
	}
	if a.target >= s.first {
		s.reason = "view"
		rec := a.capture(h)
		s.check(h.t, 0)
		rec.ID = a.id
		emit(h.t, rec)
	}
	s.longest = max(s.longest, s.elapsed()-start)
}

type replayWriter struct {
	t   *testing.T
	enc *jsontext.Encoder
}

func (w replayWriter) token(tok jsontext.Token) {
	if err := w.enc.WriteToken(tok); err != nil {
		w.t.Fatal("write replay line")
	}
}

func (w replayWriter) str(value string) { w.token(jsontext.String(value)) }

func (w replayWriter) field(key, value string) {
	w.str(key)
	w.str(value)
}

func (w replayWriter) number(key string, value int64) {
	w.str(key)
	w.token(jsontext.Int(value))
}

func (w replayWriter) launch(ns int64) {
	w.token(jsontext.BeginObject)
	w.field("kind", "launch")
	w.number("launch_ns", ns)
	w.token(jsontext.EndObject)
}

func (w replayWriter) header(kind string, answer int, lane string, width int) {
	w.token(jsontext.BeginObject)
	w.field("kind", kind)
	w.number("answer", int64(answer))
	w.field("lane", lane)
	w.number("width", int64(width))
}

func (w replayWriter) gap(g replayGap) {
	w.header(g.Kind, g.Answer, g.Lane, g.Width)
	w.field("reason", g.Reason)
	w.token(jsontext.EndObject)
}

func (w replayWriter) capture(s replayStamp) {
	w.header(s.Kind, s.Answer, s.Lane, s.Width)
	w.number("elapsed_ns", s.Elapsed)
	w.number("prefix_ns", s.Prefix)
	w.number("launch_ns", s.Launch)
	w.number("feeds", int64(s.Feeds))
	w.token(jsontext.EndObject)
}

func (w replayWriter) strings(key string, values []string) {
	w.str(key)
	w.token(jsontext.BeginArray)
	for _, v := range values {
		w.str(v)
	}
	w.token(jsontext.EndArray)
}

func (w replayWriter) nodes(key string, nodes []replayNode) {
	w.str(key)
	w.token(jsontext.BeginArray)
	for _, n := range nodes {
		w.token(jsontext.BeginObject)
		w.number("role", int64(n.Role))
		if n.Name != "" {
			w.field("name", n.Name)
		}
		if n.Description != "" {
			w.field("description", n.Description)
		}
		if n.Value != "" {
			w.field("value", n.Value)
		}
		w.token(jsontext.EndObject)
	}
	w.token(jsontext.EndArray)
}

func (w replayWriter) record(r replayRecord) {
	w.token(jsontext.BeginObject)
	w.field("id", r.ID)
	w.number("index", int64(r.Index))
	w.field("mode", r.Mode)
	w.str("view")
	w.token(jsontext.BeginObject)
	w.nodes("nodes", r.View.Nodes)
	if len(r.View.Streaming) > 0 {
		w.nodes("streaming", r.View.Streaming)
	}
	w.token(jsontext.EndObject)
	w.strings("links", r.Links)
	w.field("copy", r.Copy)
	w.strings("notes", r.Notes)
	w.token(jsontext.EndObject)
}

func replaySourceLine(t *testing.T, path string) []byte {
	t.Helper()
	info, err := os.Lstat(path)
	if !filepath.IsAbs(path) || err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		t.Fatal("expected private replay source")
	}
	raw, err := os.ReadFile(path)
	if err != nil || !bytes.HasSuffix(raw, []byte{'\n'}) || bytes.Count(raw, []byte{'\n'}) != 1 {
		t.Fatal("expected one replay thread line")
	}
	return raw
}

type replayReader struct {
	t   *testing.T
	dec *jsontext.Decoder
}

func (r replayReader) take(kind jsontext.Kind) jsontext.Token {
	tok, err := r.dec.ReadToken()
	if err != nil || tok.Kind() != kind {
		r.t.Fatal("invalid replay source")
	}
	return tok
}

func (r replayReader) turn() replayTurn {
	var turn replayTurn
	r.take('{')
	for range 2 {
		switch r.take('"').String() {
		case "role":
			turn.Role = r.take('"').String()
		case "text":
			turn.Text = r.take('"').String()
		default:
			r.t.Fatal("invalid replay turn field")
		}
	}
	r.take('}')
	if turn.Role != "user" && turn.Role != "assistant" {
		r.t.Fatal("invalid replay role")
	}
	return turn
}

func replayReadThread(t *testing.T, path string) replayRow {
	t.Helper()
	r := replayReader{t, jsontext.NewDecoder(bytes.NewReader(replaySourceLine(t, path)))}
	var row replayRow
	r.take('{')
	for range 2 {
		switch r.take('"').String() {
		case "id":
			row.ID = r.take('"').String()
		case "turns":
			r.take('[')
			for r.dec.PeekKind() != ']' {
				row.Turns = append(row.Turns, r.turn())
			}
			r.take(']')
		default:
			t.Fatal("invalid replay thread field")
		}
	}
	r.take('}')
	if _, err := r.dec.ReadToken(); !errors.Is(err, io.EOF) {
		t.Fatal("unexpected trailing replay data")
	}
	replayOrdinal(t, row.ID)
	return row
}

func replayTurnID(index int) string { return fmt.Sprintf("replay-%d", index) }

func replayItemID(index int) string { return fmt.Sprintf("replay-item-%d", index) }

func (s *replayShard) history(turns []replayTurn) func(d *daemon) []rpc.HistoryTurn {
	return func(d *daemon) []rpc.HistoryTurn {
		out := make([]rpc.HistoryTurn, 0, len(turns))
		for i := range turns {
			kind := rpc.KindUser
			if turns[i].Role == "assistant" {
				s.check(d.t, s.longest)
				s.stamp.Feeds++
				kind = rpc.KindAgent
			}
			out = append(out, frozenTurn(replayTurnID(i), rpc.StatusCompleted,
				d.header(replayItemID(i), kind, nil, fieldData{name: "text", data: turns[i].Text})))
		}
		return out
	}
}

func replaySnapshotNodes(h *harness) []platform.SemanticNode {
	h.t.Helper()
	out := make([]platform.SemanticNode, len(h.ax.Nodes))
	copy(out, h.ax.Nodes)
	return out
}

func replayRowPrefix(h *harness, turnID, itemID string) (string, bool) {
	pane := h.tr.panes[h.key]
	if pane == nil {
		return "", false
	}
	r := pane.rows[identity(h.key, turnID, itemID)]
	if r == nil {
		return "", false
	}
	return access.Path(r.id.Turn, r.id.Item, r.id.Draft), true
}

func replayTargetNodes(nodes []platform.SemanticNode, prefix string) []platform.SemanticNode {
	base := strings.TrimSuffix(prefix, "/")
	if base == "" {
		return nil
	}
	segment := "/" + base + "/"
	children := make(map[platform.NodeID][]int, len(nodes))
	included := make([]bool, len(nodes))
	stack := make([]int, 0, len(nodes))
	for i, n := range nodes {
		if n.Parent != "" {
			children[n.Parent] = append(children[n.Parent], i)
		}
		if strings.Contains("/"+string(n.ID)+"/", segment) {
			included[i] = true
			stack = append(stack, i)
		}
	}
	replayIncludeDescendants(nodes, children, stack, included)
	out := make([]platform.SemanticNode, 0, len(nodes))
	for i, n := range nodes {
		if included[i] {
			out = append(out, n)
		}
	}
	return out
}

func replayIncludeDescendants(nodes []platform.SemanticNode, children map[platform.NodeID][]int, stack []int, included []bool) {
	for len(stack) > 0 {
		i := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, child := range children[nodes[i].ID] {
			if !included[child] {
				included[child] = true
				stack = append(stack, child)
			}
		}
	}
}

func replayNodes(nodes []platform.SemanticNode) []replayNode {
	out := make([]replayNode, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, replayNode{Role: int(n.Role), Name: n.Name, Description: n.Description, Value: n.Value})
	}
	return out
}

func replayLinks(nodes []platform.SemanticNode) []string {
	links := []string{}
	for _, n := range nodes {
		if n.Role != platform.RoleLink || n.Description == "" {
			continue
		}
		links = append(links, n.Description)
	}
	return links
}

func replayWholeCopy(h *harness, turnID, itemID string) (string, bool) {
	h.t.Helper()
	pane := h.tr.panes[h.key]
	if pane == nil {
		return "", false
	}
	r := pane.rows[identity(h.key, turnID, itemID)]
	if r == nil {
		return "", false
	}
	h.router.Source().Execute(key.FocusCmd{Tag: r.turnAct.copy.Tag()})
	h.frame()
	if !h.router.Source().Focused(r.turnAct.copy.Tag()) {
		return "", false
	}
	h.router.Queue(key.Event{Name: key.NameReturn, State: key.Press}, key.Event{Name: key.NameReturn, State: key.Release})
	h.frame()
	h.frame()
	if mime, text, ok := h.router.WriteClipboard(); ok && mime == "application/text" {
		return string(text), true
	}
	return "", false
}

func replayRevealTarget(t *testing.T, h *harness, prefix string) {
	t.Helper()
	if h.ax == nil {
		return
	}
	target := replayTargetNodes(h.ax.Nodes, prefix)
	if len(target) == 0 {
		return
	}
	h.ax.Request(t, target[0], platform.ActionScrollIntoView)
	h.frame()
}

func replaySelectionCopy(t *testing.T, h *harness, prefix string) (string, bool) {
	t.Helper()
	var first, last *platform.SemanticNode
	target := replayTargetNodes(h.ax.Nodes, prefix)
	for i := range target {
		n := &target[i]
		if !n.TextSelectable || strings.TrimSpace(n.Value) == "" {
			continue
		}
		if first == nil {
			first = n
		}
		last = n
	}
	if first == nil {
		return "", false
	}
	span := nativeRange(*first, 0, *last, len(last.Value))
	if err := h.ax.Tree.SelectTextRange(h.ax.Tree.Snapshot(), span); err != nil {
		return "", false
	}
	h.frame()
	h.keyPress("C", key.ModShortcut)
	_, text, ok := h.router.WriteClipboard()
	if !ok {
		return "", false
	}
	return string(text), true
}

type replayCaptureEvidence struct {
	want      string
	copied    string
	copyOK    bool
	proper    bool
	final     []platform.SemanticNode
	streaming []platform.SemanticNode
}

func replayCaptureRejected(e replayCaptureEvidence) bool {
	if strings.TrimSpace(e.want) != "" && len(e.final) == 0 {
		return true
	}
	if e.proper && len(e.streaming) == 0 {
		return true
	}
	if e.copyOK {
		return e.copied != e.want
	}
	return e.want != ""
}

func replayReadCount(d *daemon) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.reads)
}

func (s *replayShard) awaitDocument(h *harness, target int, source string) {
	h.t.Helper()
	id := identity(h.key, replayTurnID(target), replayItemID(target))
	s.reason = "settle"
	reads := replayReadCount(h.d)
	requireProgress := false
	for {
		s.check(h.t, 0)
		h.frame()
		time.Sleep(60 * time.Millisecond)
		p := h.tr.panes[h.key]
		if p == nil {
			h.t.Fatalf("no transcript pane for turn %d", target)
		}
		s.finishParse(h, p.rows[id], target)
		if replayDocumentReady(p.rows[id], source) {
			return
		}
		next := replayReadCount(h.d)
		if requireProgress && next <= reads {
			h.t.Fatalf("document for turn %d stopped loading before capture", target)
		}
		requireProgress = next <= reads
		reads = next
	}
}

func (s *replayShard) finishParse(h *harness, r *row, target int) {
	h.t.Helper()
	if r == nil {
		return
	}
	if r.sheet.failed != nil || r.sheet.projectionErr != nil {
		h.t.Fatalf("document for turn %d could not load", target)
	}
	if r.parse == nil {
		return
	}
	select {
	case <-r.parse.Done():
		h.frame()
	case <-s.expired:
		s.reason = "deadline"
		h.t.Fatal("native parse deadline")
	}
}

func replayDocumentReady(r *row, source string) bool {
	return r != nil && !r.sheet.incomplete() && r.parse == nil &&
		r.doc != nil && !r.doc.Placeholder() && r.doc.Source() == source
}

type replayAnswer struct {
	shard     *replayShard
	id        string
	target    int
	mode      string
	text      string
	streaming []platform.SemanticNode
	proper    bool
}

func (a replayAnswer) revealResumed(h *harness) {
	p := h.tr.panes[h.key]
	id := identity(h.key, replayTurnID(a.target), replayItemID(a.target))
	if !p.rows[id].sourceEvicted {
		return
	}
	entry, ok := p.scope.Index(id)
	if !ok {
		h.t.Fatalf("missing replay entry for turn %d", a.target)
	}
	for i := range p.vp.Rows() {
		if p.vp.Row(i).Entry == entry {
			p.vp.ScrollBy(p.vp.RowTop(i) - p.vp.Offset())
			h.frame()
			return
		}
	}
	h.t.Fatalf("missing viewport row for turn %d", a.target)
}

func (a replayAnswer) capture(h *harness) replayRecord {
	t, target, mode := h.t, a.target, a.mode
	t.Helper()
	turnID, itemID := replayTurnID(target), replayItemID(target)
	prefix, ok := replayRowPrefix(h, turnID, itemID)
	if !ok {
		a.shard.reason = "retention"
		t.Fatalf("replay capture for turn %d mode %s has no observed target row", target, mode)
	}
	defer replayRestore(h)()
	if mode == "resumed" {
		a.revealResumed(h)
		a.shard.awaitDocument(h, target, a.text)
		a.shard.reason = "view"
	}
	streaming, streamingProper := replayTargetNodes(a.streaming, prefix), a.proper
	replayRevealTarget(t, h, prefix)
	final := replayTargetNodes(h.ax.Nodes, prefix)
	nodes := replayNodes(final)
	h.frame()
	h.frame()
	if !slices.Equal(nodes, replayNodes(replayTargetNodes(h.ax.Nodes, prefix))) {
		a.shard.reason = "settle"
		t.Fatalf("native semantic view changed after settle at turn %d", target)
	}
	copied, copyOK := replayWholeCopy(h, turnID, itemID)
	selected, selectionOK := replaySelectionCopy(t, h, prefix)
	want := a.text
	evidence := replayCaptureEvidence{
		want: want, copied: copied, copyOK: copyOK, proper: streamingProper, final: final, streaming: streaming,
	}
	if replayCaptureRejected(evidence) {
		if copied != want {
			a.shard.reason = "copy"
		}
		t.Fatalf("replay capture for turn %d mode %s rejected: final nodes %d, streaming nodes %d, proper streaming %v, copy available %v, want %d bytes, got %d bytes",
			target, mode, len(final), len(streaming), streamingProper, copyOK, len(want), len(copied))
	}
	notes := evidence.copyNotes(a.viewNotes(), selected, selectionOK)
	view := replayView{Nodes: nodes}
	if len(streaming) > 0 {
		view.Streaming = replayNodes(streaming)
	}
	return replayRecord{
		Index: target,
		Mode:  mode,
		View:  view,
		Links: replayLinks(final),
		Copy:  copied,
		Notes: notes,
	}
}

func (a replayAnswer) viewNotes() []string {
	notes := []string{}
	if a.mode == "live" && !a.proper {
		if a.text == "" {
			notes = append(notes, "empty answer: no live increment")
		} else {
			notes = append(notes, "single code point: no intermediate split")
		}
	}
	if a.mode == "live" && a.target > 0 {
		notes = append(notes, "target turn streamed live; earlier turns streamed live")
	}
	notes = append(notes, "view covers the rendered window only; virtualized or offscreen rows are absent")
	return notes
}

func (e replayCaptureEvidence) copyNotes(notes []string, selected string, selectionOK bool) []string {
	if !e.copyOK {
		notes = slices.Insert(notes, 0, "no whole-answer copy target for this answer")
	}
	switch {
	case selectionOK && e.copyOK && selected == e.copied:
	case selectionOK && e.copyOK:
		notes = append(notes, "native semantic selection copies the rendered range only; its copy differs from the whole-answer copy")
	case selectionOK:
		notes = append(notes, "native semantic selection produced a copy where the whole-answer copy did not")
	default:
		notes = append(notes, "native semantic selection unavailable in the rendered view")
	}
	return notes
}

func replayStreamSplit(text string) (string, string, bool) {
	runes := []rune(text)
	if len(runes) < 2 {
		return "", text, false
	}
	half := len(runes) / 2
	return string(runes[:half]), string(runes[half:]), true
}

type replayDispatch struct {
	method, turn, item, kind, text string
}

func (a *replayAnswer) dispatch(h *harness, method string, params map[string]any) {
	h.d.event(h.key.Thread, method, params)
	if a.shard.observe == nil {
		return
	}
	e := replayDispatch{method: method}
	switch method {
	case "turn/started", "turn/completed":
		turn := params["turn"].(map[string]any)
		e.turn = turn["id"].(string)
		e.kind = turn["status"].(string)
	case "item/agentMessage/delta":
		e.turn = params["turnId"].(string)
		e.item = params["itemId"].(string)
		e.text = params["delta"].(string)
	case "item/started", "item/completed":
		e.turn = params["turnId"].(string)
		header := params["item"].(rpc.ItemHeader)
		e.item, e.kind = header.ID, header.Type
		if method == "item/completed" {
			h.d.mu.Lock()
			e.text = string(h.d.contents[header.Contents[0].ContentID])
			h.d.mu.Unlock()
		}
	}
	a.shard.observe(e)
}

func (a *replayAnswer) stream(h *harness, kind string) {
	h.t.Helper()
	turnID, itemID := replayTurnID(a.target), replayItemID(a.target)
	a.dispatch(h, "turn/started", map[string]any{
		"turn": map[string]any{"id": turnID, "status": rpc.StatusInProgress},
	})
	a.dispatch(h, "item/started", map[string]any{
		"turnId": turnID,
		"item":   rpc.ItemHeader{ID: itemID, Type: kind, ItemRevision: "draft"},
	})
	if kind == rpc.KindAgent {
		a.deltas(h)
	}
	completed := h.d.header(itemID, kind, nil, fieldData{name: "text", data: a.text})
	a.dispatch(h, "item/completed", map[string]any{"turnId": turnID, "item": completed})
	a.dispatch(h, "turn/completed", map[string]any{
		"turn": map[string]any{"id": turnID, "status": rpc.StatusCompleted, "completedAt": h.now.Unix()},
	})
	if kind == rpc.KindUser && a.target < a.shard.first {
		h.wait()
		return
	}
	if kind == rpc.KindUser {
		h.settle()
	} else {
		a.shard.awaitDocument(h, a.target, a.text)
	}
}

func (a *replayAnswer) deltas(h *harness) {
	send := func(text string) {
		a.dispatch(h, "item/agentMessage/delta", map[string]any{
			"turnId": replayTurnID(a.target), "itemId": replayItemID(a.target), "delta": text,
		})
	}
	first, rest, proper := replayStreamSplit(a.text)
	a.proper = proper
	if proper {
		send(first)
		a.shard.awaitDocument(h, a.target, first)
		if a.target >= a.shard.first {
			a.streaming = replaySnapshotNodes(h)
		}
	}
	if rest != "" {
		send(rest)
	}
}

func replayRestore(h *harness) func() {
	p := h.tr.panes[h.key]
	offset, following := p.vp.Offset(), p.vp.Following()
	selection, notice := *p.sel, h.tr.notice
	return func() {
		h.router.Source().Execute(key.FocusCmd{})
		p.sel.Selection, p.sel.Selected = selection.Selection, selection.Selected
		p.sel.Focus, p.sel.Focused = selection.Focus, selection.Focused
		p.sel.Anchor, p.sel.Anchored = selection.Anchor, selection.Anchored
		h.tr.notice = notice
		if following {
			p.vp.JumpToLatest()
		} else {
			p.vp.ScrollBy(offset - p.vp.Offset())
		}
		h.frame()
	}
}

func TestReplayLivePrefixLaysOutPartialAndCompletedAnswer(t *testing.T) {
	const answer = "Water the seedlings."
	shard := replayShard{stamp: replayStamp{Lane: "live"}, first: 2}
	shard.start(t, time.Now(), time.Now().Add(time.Minute).UnixNano())
	withTranscript(t, shard.history(nil), func(t *testing.T, h *harness) {
		id := identity(h.key, replayTurnID(0), replayItemID(0))
		var sources []string
		h.after = func(layout.Context) {
			r := h.tr.panes[h.key].rows[id]
			if r != nil && r.doc != nil && !r.doc.Placeholder() && r.doc.Source() != "" {
				sources = append(sources, r.doc.Source())
			}
		}
		a := replayAnswer{target: 0, mode: "live", text: answer, shard: &shard}
		a.stream(h, rpc.KindAgent)
		sources = slices.Compact(sources)
		if !slices.Equal(sources, []string{"Water the ", answer}) {
			t.Fatalf("prefix displayed %q, want partial then completed answer", sources)
		}
	})
}

func TestReplayPreTrimHistory(t *testing.T) {
	input := replayOracleInput(2)
	s := replayShard{}
	s.start(t, time.Now(), time.Now().Add(time.Minute).UnixNano())
	d := &daemon{t: t, contents: map[string][]byte{}}
	d.turns = s.history(input.Turns)(d)
	if !matchesReplayHistory(d, d.turns, input.Turns) {
		t.Fatal("rejected complete history")
	}
	d.turns = d.turns[1:]
	if matchesReplayHistory(d, d.turns, input.Turns) {
		t.Fatal("accepted a missing early user")
	}
}

func TestReplayPartialTarget(t *testing.T) {
	input := replayRow{ID: "1", Turns: []replayTurn{{"assistant", "AlphaOmega"}, {"assistant", "BravoDelta"}}}
	s := replayShard{stamp: replayStamp{Lane: "live"}, last: 1}
	s.start(t, time.Now(), time.Now().Add(time.Minute).UnixNano())
	var got []replayRecord
	s.run(t, input, func(_ *testing.T, r replayRecord) { got = append(got, r) })
	if len(got) != 2 {
		t.Fatalf("captured %d answers", len(got))
	}
	for i, part := range []string{"Alpha", "Bravo"} {
		if !slices.ContainsFunc(got[i].View.Streaming, func(n replayNode) bool {
			return n.Value == part || n.Name == part
		}) {
			t.Errorf("index %d: missing target partial text", i)
		}
	}
}

func expectedDispatch(turns []replayTurn) []replayDispatch {
	var events []replayDispatch
	for i, source := range turns {
		turn, item := fmt.Sprintf("replay-%d", i), fmt.Sprintf("replay-item-%d", i)
		kind := rpc.KindUser
		if source.Role == "assistant" {
			kind = rpc.KindAgent
		}
		events = append(events, replayDispatch{method: "turn/started", turn: turn, kind: rpc.StatusInProgress}, replayDispatch{method: "item/started", turn: turn, item: item, kind: kind})
		if kind == rpc.KindAgent {
			points := []rune(source.Text)
			for _, part := range [][]rune{points[:len(points)/2], points[len(points)/2:]} {
				if len(part) > 0 {
					events = append(events, replayDispatch{method: "item/agentMessage/delta", turn: turn, item: item, text: string(part)})
				}
			}
		}
		events = append(events, replayDispatch{"item/completed", turn, item, kind, source.Text}, replayDispatch{method: "turn/completed", turn: turn, kind: rpc.StatusCompleted})
	}
	return events
}

func TestReplayWrongPrefixPayload(t *testing.T) {
	input := replayOracleInput(2)
	want := expectedDispatch(input.Turns)
	input.Turns[0].Text = input.Turns[2].Text
	var events []replayDispatch
	s := replayShard{stamp: replayStamp{Lane: "live"}, first: 3, last: 3, observe: func(e replayDispatch) { events = append(events, e) }}
	s.start(t, time.Now(), time.Now().Add(time.Minute).UnixNano())
	s.run(t, input, func(_ *testing.T, r replayRecord) {
		if r.Copy != input.Turns[3].Text {
			t.Error("target changed")
		}
	})
	if len(events) != len(want) || slices.Equal(events, want) {
		t.Fatal("dispatch witness missed an equal-length user substitution")
	}
}

func TestReplaySplitAndResumedDepth(t *testing.T) {
	for _, count := range []int{4, 8, 16} {
		t.Run(strconv.Itoa(count), func(t *testing.T) {
			input := replayReferenceInput(t, count)
			run := func(mode string, first, last int) []replayRecord {
				s := replayShard{stamp: replayStamp{Lane: mode}, first: first, last: last}
				s.start(t, time.Now(), time.Now().Add(time.Minute).UnixNano())
				var events []replayDispatch
				if mode == "live" {
					s.observe = func(e replayDispatch) { events = append(events, e) }
				}
				var got []replayRecord
				s.run(t, input, func(_ *testing.T, record replayRecord) { got = append(got, record) })
				if mode == "live" && !slices.Equal(events, expectedDispatch(input.Turns[:last+1])) {
					t.Fatalf("live range %d..%d: dispatch differs from source", first, last)
				}
				if len(got) != (last-first)/2+1 {
					t.Fatalf("%s range %d..%d returned %d records", mode, first, last, len(got))
				}
				return got
			}
			last := len(input.Turns) - 1
			whole := run("live", 1, last)
			for i, got := range run("live", 5, last) {
				compareReplayDepth(t, whole[i+2], got)
			}
			for i, got := range run("resumed", 1, last) {
				index := 2*i + 1
				compareReplayDepth(t, run("resumed", index, index)[0], got)
			}
		})
	}
}

func compareReplayDepth(t *testing.T, want, got replayRecord) {
	t.Helper()
	if got.Index != want.Index {
		t.Errorf("%s index %d: received index %d", want.Mode, want.Index, got.Index)
	}
	if !slices.Equal(want.View.Nodes, got.View.Nodes) {
		t.Errorf("%s index %d: nodes differ", want.Mode, want.Index)
	}
	if !slices.Equal(want.View.Streaming, got.View.Streaming) {
		t.Errorf("%s index %d: streaming differs", want.Mode, want.Index)
	}
	if !slices.Equal(want.Links, got.Links) {
		t.Errorf("%s index %d: links differ", want.Mode, want.Index)
	}
	if want.Copy != got.Copy {
		t.Errorf("%s index %d: copy differs", want.Mode, want.Index)
	}
}

func replayReferenceInput(t *testing.T, count int) replayRow {
	dir := os.Getenv("DALGONA_REFERENCE_INPUTS")
	if dir == "" {
		return replayOracleInput(count)
	}
	row := replayReadThread(t, filepath.Join(dir, strconv.Itoa(count)+".jsonl"))
	if len(row.Turns) != 2*count {
		t.Fatal("invalid reference depth")
	}
	return row
}

func replayOracleInput(count int) replayRow {
	input := replayRow{ID: "1"}
	for i := range count {
		input.Turns = append(input.Turns,
			replayTurn{"user", fmt.Sprintf("Question %d", i)},
			replayTurn{"assistant", fmt.Sprintf("[Answer %d](https://example.org/%d)", i, i)})
	}
	return input
}

func TestReplayReconstructedTargetOracle(t *testing.T) {
	for _, count := range []int{4, 8, 16} {
		t.Run(strconv.Itoa(count), func(t *testing.T) {
			input := replayReferenceInput(t, count)
			shard := replayShard{stamp: replayStamp{Lane: "live"}, first: 1, last: len(input.Turns) - 1}
			shard.start(t, time.Now(), time.Now().Add(time.Minute).UnixNano())
			var records []replayRecord
			shard.run(t, input, func(_ *testing.T, r replayRecord) { records = append(records, r) })
			if len(records) != count || shard.stamp.Feeds != count {
				t.Fatalf("records %d, feeds %d, want %d", len(records), shard.stamp.Feeds, count)
			}
			for i, got := range records {
				index := 2*i + 1
				if got.Index != index || !slices.Contains(got.Notes, "target turn streamed live; earlier turns streamed live") {
					t.Errorf("index %d: incorrect identity or prefix note", index)
				}
				oracle := replayShard{first: index, last: index}
				oracle.start(t, time.Now(), time.Now().Add(time.Minute).UnixNano())
				withTranscriptDeps(t, "", Deps{}, oracle.history(input.Turns[:index]), func(t *testing.T, h *harness) {
					h.size.Y = 900
					h.ax = accesstest.New()
					h.settle()
					a := replayAnswer{shard: &oracle, target: index, text: input.Turns[index].Text, mode: "live"}
					a.stream(h, rpc.KindAgent)
					want := a.capture(h)
					if !slices.Equal(got.View.Nodes, want.View.Nodes) {
						t.Errorf("index %d: reconstructed view differs", index)
					}
					if !slices.Equal(got.Links, want.Links) {
						t.Errorf("index %d: reconstructed links differ", index)
					}
					if got.Copy != want.Copy || got.Copy != a.text {
						t.Errorf("index %d: reconstructed copy differs", index)
					}
				})
			}
		})
	}
}

func TestReplayCapturesTheRequestedAnswerAfterLongHistory(t *testing.T) {
	const destination = "https://example.org/garden"
	const answer = "Water the [seedlings](" + destination + ") after sunrise."
	turns := make([]replayTurn, 60, 61)
	for i := range turns {
		turns[i] = replayTurn{Role: "user", Text: fmt.Sprintf("Previous message %d", i)}
	}
	input := replayRow{ID: "garden", Turns: append(turns, replayTurn{Role: "assistant", Text: answer})}
	for _, mode := range []string{"resumed", "live"} {
		t.Run(mode, func(t *testing.T) {
			var got replayRecord
			shard := replayShard{stamp: replayStamp{Lane: mode}, first: len(turns), last: len(turns)}
			shard.start(t, time.Now(), time.Now().Add(time.Minute).UnixNano())
			shard.run(t, input, func(_ *testing.T, rec replayRecord) { got = rec })
			if got.Copy != answer || !slices.Equal(got.Links, []string{destination}) {
				t.Fatalf("captured %d bytes and links %v, want the final answer and its link", len(got.Copy), got.Links)
			}
			if mode == "live" && len(got.View.Streaming) == 0 {
				t.Fatal("the live capture missed the partial answer")
			}
		})
	}
}

func evictReplayHistory(h *harness, p *pane, older, middle *row, before int) {
	h.after = func(layout.Context) {
		if middle.sheet.incomplete() {
			return
		}
		p.discardSource(older, h.tr.loader)
		for i := 1; i < before; i++ {
			entry := p.rows[identity(h.key, replayTurnID(i), replayItemID(i))]
			h.tr.loader.discard(entry.sheet.sources[0])
		}
		h.after = nil
	}
}

func TestReplayResumedCaptureReloadsEvictedTarget(t *testing.T) {
	const answer = "Water the seedlings."
	turns := make([]replayTurn, 60)
	for i := range turns {
		turns[i] = replayTurn{Role: "user", Text: "Earlier"}
	}
	turns[0] = replayTurn{Role: "assistant", Text: answer}
	turns[59] = replayTurn{Role: "assistant", Text: "Another answer."}
	shard := replayShard{stamp: replayStamp{Lane: "resumed"}, first: 0, last: 59}
	shard.start(t, time.Now(), time.Now().Add(time.Minute).UnixNano())
	withTranscript(t, shard.history(turns), func(t *testing.T, h *harness) {
		h.ax = accesstest.New()
		p := h.tr.panes[h.key]
		target := p.rows[identity(h.key, replayTurnID(0), replayItemID(0))]
		p.discardSource(target, h.tr.loader)
		if !target.sourceEvicted {
			t.Fatal("the target source was never evicted")
		}
		if h.tr.sourceWanted(p, target) {
			t.Fatal("the target source is still wanted")
		}
		var got replayRecord
		shard.step(h, replayAnswer{target: 0, mode: "resumed", text: turns[0].Text, shard: &shard}, "assistant", func(_ *testing.T, rec replayRecord) { got = rec })
		if got.Copy != answer {
			t.Fatalf("captured %q, want %q", got.Copy, answer)
		}
		shard.step(h, replayAnswer{target: 59, mode: "resumed", text: turns[59].Text, shard: &shard}, "assistant", func(_ *testing.T, rec replayRecord) { got = rec })
		if got.Copy != turns[59].Text || p.sel.Scope != p.scope {
			t.Fatalf("next capture copied %q, current scope: %t", got.Copy, p.sel.Scope == p.scope)
		}
	})
}

func TestReplayContinuesWhenOlderContentIsEvicted(t *testing.T) {
	const target = 168
	const evictAfter = 71
	const answer = "These seedlings need water."
	turns := make([]replayTurn, target+1)
	for i := range target {
		turns[i] = replayTurn{Role: "user", Text: "Earlier"}
	}
	turns[0].Text = strings.Repeat("history ", 1024)
	turns[target] = replayTurn{Role: "assistant", Text: answer}
	var shard replayShard
	shard.start(t, time.Now(), time.Now().Add(time.Minute).UnixNano())
	withTranscript(t, shard.history(turns), func(t *testing.T, h *harness) {
		h.ax = accesstest.New()
		p := h.tr.panes[h.key]
		older := p.rows[identity(h.key, replayTurnID(0), replayItemID(0))]
		middle := p.rows[identity(h.key, replayTurnID(evictAfter), replayItemID(evictAfter))]
		first := p.rows[identity(h.key, replayTurnID(1), replayItemID(1))].sheet.sources[0]
		evictReplayHistory(h, p, older, middle, evictAfter)
		shard.awaitDocument(h, target, answer)
		if !older.sourceEvicted {
			t.Fatal("the earlier source was never evicted")
		}
		if offsets := h.d.readsOf(first.key.content); len(offsets) < 2 || offsets[0] != 0 || offsets[1] != 0 {
			t.Fatalf("expected the discarded content to be reread from offset zero, got %v", offsets)
		}
		turn, item := replayTurnID(target), replayItemID(target)
		prefix, ok := replayRowPrefix(h, turn, item)
		if !ok {
			t.Fatal("the target row disappeared after eviction")
		}
		replayRevealTarget(t, h, prefix)
		if copied, copiedOK := replayWholeCopy(h, turn, item); !copiedOK || copied != answer {
			t.Fatalf("after eviction copied %q, want %q", copied, answer)
		}
	})
}

func TestReplayTargetNodesKeepsDescendantsRegardlessOfTraversalOrder(t *testing.T) {
	prefix := access.Path("replay-0", "replay-item-0", "")
	base := strings.TrimSuffix(prefix, "/")
	matched := platform.NodeID("window/transcript/" + base + "/7")
	child := platform.NodeID("window/transcript/" + base + "/7/row")
	branch := platform.NodeID("branch-node")
	leaf := platform.NodeID("leaf-node")
	other := platform.NodeID("window/transcript/" + strings.TrimSuffix(access.Path("replay-1", "replay-item-1", ""), "/") + "/7")
	nodes := []platform.SemanticNode{
		{ID: leaf, Parent: branch, Role: platform.RoleDocument, Value: "leaf"},
		{ID: branch, Parent: child, Role: platform.RoleList},
		{ID: other, Parent: platform.NodeID("window/transcript"), Role: platform.RoleDocument, Value: "other"},
		{ID: child, Parent: matched, Role: platform.RoleDocument, Value: "child"},
		{ID: matched, Parent: platform.NodeID("window/transcript"), Role: platform.RoleDocument, Value: "block"},
	}
	var got []platform.NodeID
	for _, n := range replayTargetNodes(nodes, prefix) {
		got = append(got, n.ID)
	}
	want := []platform.NodeID{leaf, branch, child, matched}
	if !slices.Equal(got, want) {
		t.Fatalf("target node ids = %q, want %q", got, want)
	}
}

func TestReplayLinksPreservesRepeatedOccurrences(t *testing.T) {
	nodes := []platform.SemanticNode{
		{Role: platform.RoleLink, Description: "https://example.test/a"},
		{Role: platform.RoleDocument, Description: "https://example.test/a", Value: "x"},
		{Role: platform.RoleLink, Description: "https://example.test/a"},
		{Role: platform.RoleLink},
		{Role: platform.RoleLink, Description: "https://example.test/b"},
	}
	want := []string{"https://example.test/a", "https://example.test/a", "https://example.test/b"}
	if got := replayLinks(nodes); !slices.Equal(got, want) {
		t.Fatalf("links = %q, want %q", got, want)
	}
}

func TestReplayRowPrefixUsesObservedRowOnly(t *testing.T) {
	absent := &harness{tr: &Transcript{}}
	if prefix, ok := replayRowPrefix(absent, "replay-0", "replay-item-0"); ok || prefix != "" {
		t.Fatalf("absent row prefix = %q, %v, want empty and false", prefix, ok)
	}
	id := identity(state.ThreadKey{}, "replay-0", "replay-item-0")
	observed := &pane{rows: map[document.Identity]*row{id: {id: id}}}
	present := &harness{tr: &Transcript{panes: map[state.ThreadKey]*pane{state.ThreadKey{}: observed}}}
	prefix, ok := replayRowPrefix(present, "replay-0", "replay-item-0")
	want := access.Path("replay-0", "replay-item-0", "")
	if !ok || prefix != want {
		t.Fatalf("observed row prefix = %q, %v, want %q and true", prefix, ok, want)
	}
}

func TestReplayStreamSplitRequiresProperIntermediate(t *testing.T) {
	cases := []struct {
		text   string
		first  string
		rest   string
		proper bool
	}{
		{text: "", first: "", rest: "", proper: false},
		{text: "x", first: "", rest: "x", proper: false},
		{text: "é", first: "", rest: "é", proper: false},
		{text: "xy", first: "x", rest: "y", proper: true},
		{text: "éx", first: "é", rest: "x", proper: true},
	}
	for _, tc := range cases {
		first, rest, proper := replayStreamSplit(tc.text)
		if first != tc.first || rest != tc.rest || proper != tc.proper {
			t.Fatalf("split %q = (%q, %q, %v), want (%q, %q, %v)", tc.text, first, rest, proper, tc.first, tc.rest, tc.proper)
		}
	}
}

func TestReplayCaptureRejectedCoversEmptyViewStreamingAndCopy(t *testing.T) {
	node := platform.SemanticNode{ID: "node", Role: platform.RoleDocument, Value: "answer"}
	full := replayCaptureEvidence{
		want: "answer", copied: "answer", copyOK: true, proper: true,
		final: []platform.SemanticNode{node}, streaming: []platform.SemanticNode{node},
	}
	cases := []struct {
		name     string
		evidence replayCaptureEvidence
		rejected bool
	}{
		{name: "complete", evidence: full, rejected: false},
		{name: "empty final", evidence: replayCaptureEvidence{want: full.want, copied: full.copied, copyOK: true, proper: true, streaming: full.streaming}, rejected: true},
		{name: "empty streaming", evidence: replayCaptureEvidence{want: full.want, copied: full.copied, copyOK: true, proper: true, final: full.final}, rejected: true},
		{name: "copy unavailable", evidence: replayCaptureEvidence{want: full.want, proper: true, final: full.final, streaming: full.streaming}, rejected: true},
		{name: "copy mismatch", evidence: replayCaptureEvidence{want: full.want, copied: "other answer", copyOK: true, proper: true, final: full.final, streaming: full.streaming}, rejected: true},
		{name: "blank copy unavailable", evidence: replayCaptureEvidence{}, rejected: false},
		{name: "whitespace copy unavailable", evidence: replayCaptureEvidence{want: " "}, rejected: true},
		{name: "blank stale copy", evidence: replayCaptureEvidence{copied: "stale", copyOK: true}, rejected: true},
	}
	for _, tc := range cases {
		if got := replayCaptureRejected(tc.evidence); got != tc.rejected {
			t.Fatalf("%s: rejected = %v, want %v", tc.name, got, tc.rejected)
		}
	}
}
