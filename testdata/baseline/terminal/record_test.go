package tui

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"fmt"
	"image/color"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/gosuda/dalgona/internal/dal/diagram"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
)

type replayTurn struct {
	Role string
	Text string
}

type replayInput struct {
	ID    string
	Turns []replayTurn
}

type replayView struct {
	Rows100  []string
	Rows60   []string
	LiveTail string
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

const replayMaxInputBytes = 256 << 20

func replayInWorktree(path string) bool {
	dir := path
	for {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); !os.IsNotExist(err) {
			return true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

func replaySourceLine(t *testing.T, source string) []byte {
	t.Helper()
	info, err := os.Lstat(source)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || info.Size() > replayMaxInputBytes {
		t.Fatal("invalid replay source file")
	}
	line, err := os.ReadFile(source)
	if err != nil || !utf8.Valid(line) || !bytes.HasSuffix(line, []byte{'\n'}) || bytes.Count(line, []byte{'\n'}) != 1 {
		t.Fatal("expected one replay source line")
	}
	return line
}

func replayToken(t *testing.T, d *jsontext.Decoder, kind jsontext.Kind) string {
	token, err := d.ReadToken()
	if err != nil || token.Kind() != kind {
		t.Fatal("invalid replay source")
	}
	if kind == '"' {
		return token.String()
	}
	return ""
}

func replayReadTurn(t *testing.T, d *jsontext.Decoder) replayTurn {
	var turn replayTurn
	replayToken(t, d, '{')
	for range 2 {
		switch replayToken(t, d, '"') {
		case "role":
			turn.Role = replayToken(t, d, '"')
		case "text":
			turn.Text = replayToken(t, d, '"')
		default:
			t.Fatal("invalid replay turn")
		}
	}
	replayToken(t, d, '}')
	if turn.Role != "user" && turn.Role != "assistant" {
		t.Fatal("invalid replay turn role")
	}
	return turn
}

func replayReadInput(t *testing.T, source string) replayInput {
	d := jsontext.NewDecoder(bytes.NewReader(replaySourceLine(t, source)))
	var input replayInput
	replayToken(t, d, '{')
	for range 2 {
		switch replayToken(t, d, '"') {
		case "id":
			input.ID = replayToken(t, d, '"')
		case "turns":
			replayToken(t, d, '[')
			for d.PeekKind() != ']' {
				input.Turns = append(input.Turns, replayReadTurn(t, d))
			}
			replayToken(t, d, ']')
		default:
			t.Fatal("invalid replay source field")
		}
	}
	replayToken(t, d, '}')
	if _, err := d.ReadToken(); err != io.EOF || !replayDecimal(input.ID) {
		t.Fatal("invalid replay source")
	}
	return input
}

func replayDecimal(value string) bool {
	n, err := strconv.ParseInt(value, 10, 64)
	return err == nil && n > 0 && strconv.FormatInt(n, 10) == value
}
func replayOpenOutput(t *testing.T, output string) *os.File {
	t.Helper()
	file, err := os.OpenFile(output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal("replay output could not be created")
	}
	return file
}

func replayDestination(t *testing.T, path string) *os.File {
	t.Helper()
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		t.Fatal("replay destination must be an absolute path")
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil || replayInWorktree(parent) {
		t.Fatal("replay destination must be outside every worktree")
	}
	file := replayOpenOutput(t, filepath.Join(parent, filepath.Base(path)))
	t.Cleanup(func() {
		if err := file.Close(); err != nil {
			t.Error("close replay destination")
		}
	})
	return file
}

type replayWriter struct {
	t   *testing.T
	enc *jsontext.Encoder
}

func replayObject(t *testing.T, file *os.File) replayWriter {
	w := replayWriter{t, jsontext.NewEncoder(file)}
	w.token(jsontext.BeginObject)
	return w
}

func (w replayWriter) token(v jsontext.Token) {
	if err := w.enc.WriteToken(v); err != nil {
		w.t.Fatal("write replay record")
	}
}

func (w replayWriter) text(name, value string) {
	w.token(jsontext.String(name))
	w.token(jsontext.String(value))
}

func (w replayWriter) number(name string, value int64) {
	w.token(jsontext.String(name))
	w.token(jsontext.Int(value))
}

func (w replayWriter) list(name string, values []string) {
	w.token(jsontext.String(name))
	w.token(jsontext.BeginArray)
	for _, value := range values {
		w.token(jsontext.String(value))
	}
	w.token(jsontext.EndArray)
}

func (w replayWriter) counts(name string, counts map[int]int) {
	w.token(jsontext.String(name))
	w.token(jsontext.BeginObject)
	for key, value := range counts {
		w.number(strconv.Itoa(key), int64(value))
	}
	w.token(jsontext.EndObject)
}

func (v replayRecord) write(t *testing.T, file *os.File) {
	w := replayObject(t, file)
	w.text("id", v.ID)
	w.number("index", int64(v.Index))
	w.text("mode", v.Mode)
	w.token(jsontext.String("view"))
	w.token(jsontext.BeginObject)
	w.list("rows100", v.View.Rows100)
	w.list("rows60", v.View.Rows60)
	if v.View.LiveTail != "" {
		w.text("live_tail", v.View.LiveTail)
	}
	w.token(jsontext.EndObject)
	w.list("links", v.Links)
	w.text("copy", v.Copy)
	w.list("notes", v.Notes)
	w.token(jsontext.EndObject)
}

func (v replayStat) write(t *testing.T, file *os.File) {
	w := replayObject(t, file)
	w.text("kind", v.Kind)
	w.number("answer", int64(v.Answer))
	w.text("lane", v.Lane)
	w.number("width", int64(v.Width))
	w.number("elapsed_ns", v.Elapsed)
	w.number("prefix_ns", v.Prefix)
	w.number("launch_ns", v.Launch)
	w.number("feeds", int64(v.Feeds))
	if v.Entries != nil {
		w.counts("entries", v.Entries)
		w.counts("dropped", v.Dropped)
	}
	w.token(jsontext.EndObject)
}

type replayShard struct {
	answer    int
	reason    string
	width     int
	longest   time.Duration
	first     int
	start     time.Time
	wallClock func() time.Time
	launch    int64
	prefix    int64
	deadline  time.Time
	lane      string
	input     replayInput
	turns     []rpc.Turn
	answers   []int
	screens   replayScreens
	output    *os.File
	stats     *os.File
	mode      string
	render    func(int, diagram.Request) (diagram.Result, error)
	complete  bool
}

func replayRange(t *testing.T, count int) (int, int) {
	t.Helper()
	raw := os.Getenv("DALGONA_REPLAY_RANGE")
	left, right, _ := strings.Cut(raw, "-")
	if !replayDecimal(left) || !replayDecimal(right) {
		t.Fatal("invalid replay range syntax")
	}
	a, errA := strconv.Atoi(left)
	b, errB := strconv.Atoi(right)
	if errA != nil || errB != nil || a < 1 || b < a || b > count {
		t.Fatal("invalid replay answer range")
	}
	return a - 1, b
}

func replayWindow(t *testing.T, input replayInput) ([]rpc.Turn, []int, int) {
	var answers []int
	for i, turn := range input.Turns {
		if turn.Role == "assistant" {
			answers = append(answers, i)
		}
	}
	a, b := replayRange(t, len(answers))
	turns := make([]rpc.Turn, answers[b-1]+1)
	for i, turn := range input.Turns[:len(turns)] {
		item := rpc.Item{Type: "userMessage", ID: "u1", Text: turn.Text}
		if turn.Role == "assistant" {
			item.Type, item.ID = rpc.KindAgent, "a1"
		}
		turns[i] = rpc.Turn{ID: fmt.Sprintf("turn-%d", i+1), Status: "completed", Items: []rpc.Item{item}}
	}
	return turns, answers[a:b], a + 1
}

func (r *replayShard) capture(t *testing.T, index, position int, tail string) replayRecord {
	wide, narrow := r.screens[0], r.screens[1]
	text := r.input.Turns[index].Text
	id := r.turns[index].ID
	r.reason, r.width = "copy", 100
	copyText, copyNote := wide.copyAnswer(t, text, position)
	r.reason = "view"
	a := replayEmit(t, &wide.m, id)
	replayRequireRows(t, text, a.rows)
	r.width = 60
	b := replayEmit(t, &narrow.m, id)
	replayRequireRows(t, text, b.rows)
	notes := replayNotes(replayObservation{
		Text: text, Tail: tail, Streamed: r.mode == "live", Rows100: a.rows, Rows60: b.rows, CopyNote: copyNote,
		LinkNotes: replayLinkNotes(a.visible, a.links, b.links, wide.m.linkRoot()),
	})
	if wide.m.out.dropped != 0 || narrow.m.out.dropped != 0 {
		notes = append(notes, fmt.Sprintf("review entries dropped: 100 columns %d, 60 columns %d", wide.m.out.dropped, narrow.m.out.dropped))
	}
	return replayRecord{ID: r.input.ID, Index: index, Mode: r.mode, View: replayView{Rows100: a.rows, Rows60: b.rows, LiveTail: tail}, Links: a.links, Copy: copyText, Notes: notes}
}

type replayStat struct {
	Feeds   int
	Kind    string
	Answer  int
	Lane    string
	Width   int
	Elapsed int64
	Prefix  int64
	Launch  int64
	Entries map[int]int
	Dropped map[int]int
}

func TestRecordClientBaseline(t *testing.T) {
	start := time.Now()
	source := os.Getenv("DALGONA_REPLAY_SOURCE")
	output := os.Getenv("DALGONA_REPLAY_OUTPUT")
	stats := os.Getenv("DALGONA_REPLAY_STATS")
	mode := os.Getenv("DALGONA_REPLAY_LANE")
	raw := os.Getenv("DALGONA_REPLAY_EPOCH_NS")

	if !slices.ContainsFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "DALGONA_REPLAY_") }) {
		t.Skip("no replay configured")
	}
	r := replayShard{start: start, lane: mode, mode: mode, reason: "input", answer: 1}
	r.stats = replayDestination(t, stats)
	defer func() {
		if t.Failed() {
			r.reportGap(t)
		}
	}()
	left, _, _ := strings.Cut(os.Getenv("DALGONA_REPLAY_RANGE"), "-")
	if n, err := strconv.Atoi(left); err == nil && n > 0 {
		r.answer = n
	}
	r.handshake(t, raw)
	if mode == "live-assistant" {
		r.mode = "live"
	}
	r.input = replaySource(t, source)
	r.turns, r.answers, r.first = replayWindow(t, r.input)
	r.reason = "output"
	r.output = replayDestination(t, output)
	r.reason = "input"
	r.withTimers(t, func(t *testing.T) {
		r.screens = replayScreens{r.screenAt(t, 100), r.screenAt(t, 60)}
		r.run(t)
	})
}

func (r *replayShard) handshake(t *testing.T, raw string) {
	epoch, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || epoch <= 0 || epoch > r.start.UnixNano() {
		t.Fatal("invalid replay epoch")
	}
	r.launch = r.start.UnixNano() - epoch
	w := replayObject(t, r.stats)
	w.text("kind", "launch")
	w.number("launch_ns", r.launch)
	w.token(jsontext.EndObject)
	end, err := strconv.ParseInt(os.Getenv("DALGONA_REPLAY_DEADLINE_NS"), 10, 64)
	if err != nil || end <= epoch {
		t.Fatal("invalid replay deadline")
	}
	r.deadline = r.start.Add(time.Duration(end - r.start.UnixNano()))
	r.before(t, 0)
}

func (r *replayShard) reportGap(t *testing.T) {
	if !r.complete {
		w := replayObject(t, r.stats)
		w.text("kind", "gap")
		w.number("answer", int64(r.answer))
		w.text("lane", r.lane)
		w.text("reason", r.reason)
		w.number("width", int64(r.width))
		w.token(jsontext.EndObject)
	}
}

func (r *replayShard) before(t *testing.T, reserve time.Duration) time.Time {
	start := r.now()
	if r.deadline.Sub(start) <= reserve {
		r.reason = "deadline"
		t.Fatal("terminal replay deadline")
	}
	return start
}

func replaySource(t *testing.T, source string) replayInput {
	parent, err := filepath.EvalSymlinks(filepath.Dir(source))
	if !filepath.IsAbs(source) || filepath.Clean(source) != source || err != nil || replayInWorktree(parent) {
		t.Fatal("invalid replay source path")
	}
	return replayReadInput(t, filepath.Join(parent, filepath.Base(source)))
}

func (r *replayShard) run(t *testing.T) {
	switch r.mode {
	case "measure":
		r.measure(t)
	case "live":
		r.live(t)
	case "resumed":
		r.resume(t)
	default:
		t.Fatal("invalid terminal lane")
	}
}

func (r *replayShard) beginTurn(t *testing.T, turn rpc.Turn) time.Time {
	if turn.Items[0].Type == rpc.KindAgent {
		return r.before(t, r.longest)
	}
	return r.before(t, 0)
}

func (r *replayShard) advance(index int) {
	for _, s := range r.screens {
		s.client.turns = r.turns[:index+1]
	}
}

func (r *replayShard) live(t *testing.T) {
	r.reason = "delivery"
	r.screens.send(t, "thread/started", replayThreadStarted)
	number := r.first
	for i, turn := range r.turns {
		agent := turn.Items[0].Type == rpc.KindAgent
		if !agent && r.lane == "live-assistant" {
			continue
		}
		r.width = 0
		start := r.beginTurn(t, turn)
		if i == r.answers[0] {
			r.prefix = r.now().Sub(r.start).Nanoseconds()
		}
		target := i >= r.answers[0] && agent
		r.advance(i)
		r.reason = "delivery"
		tail := r.screens.feed(t, turn, target)
		for _, s := range r.screens {
			if s.nextTurn != i+1 {
				r.reason, r.width = "delivery", s.m.screen.width
				t.Fatal("missing terminal replay completion")
			}
		}
		if target {
			r.record(t, number, 0, tail)
			number++
		} else {
			r.screens.drain(t)
		}
		if agent {
			r.longest = max(r.longest, r.now().Sub(start))
		}
	}
}

func (r *replayShard) resume(t *testing.T) {
	r.reason = "retention"
	if len(r.turns)-r.answers[0] > maxSettledItems {
		t.Fatal("resumed item span exceeds retention")
	}
	for _, s := range r.screens {
		s.client.turns = r.turns
		r.width = s.m.screen.width
		r.reason = "delivery"
		s.deliver(t, resultMsg{op: "resumed", value: &resumedThread{Thread: rpc.Thread{ID: "t1", Name: "Plan", Turns: r.turns}}})
		s.settle(t)
		s.verifySpan(t, r.answers[0], r.turns[r.answers[0]:])
	}
	r.prefix = r.now().Sub(r.start).Nanoseconds()
	position := 0
	for _, i := range r.answers {
		if !textinput.Blank(r.input.Turns[i].Text) {
			position++
		}
	}
	for offset, i := range r.answers {
		if !textinput.Blank(r.input.Turns[i].Text) {
			position--
		}
		r.width = 0
		start := r.before(t, r.longest)
		r.record(t, r.first+offset, position, "")
		r.longest = max(r.longest, r.now().Sub(start))
	}
}

func (r *replayShard) record(t *testing.T, number, position int, tail string) {
	index := r.answers[number-r.first]
	if r.mode == "live" {
		for _, s := range r.screens {
			s.verifySpan(t, index, r.turns[index:index+1])
		}
	}
	record := r.capture(t, index, position, tail)
	r.screens.drain(t)
	again := r.capture(t, index, position, tail)
	if !reflect.DeepEqual(record, again) {
		r.reason, r.width = "settle", 0
		t.Fatal("terminal capture changed after idle")
	}
	r.before(t, 0)
	r.reason = "output"
	r.width = 0
	record.write(t, r.output)
	r.reason = "stats"
	elapsed := r.now().Sub(r.start).Nanoseconds()
	for _, s := range r.screens {
		replayStat{Kind: "capture", Answer: number, Lane: r.lane, Feeds: s.feeds, Entries: s.entries, Dropped: s.dropped, Width: s.m.screen.width, Elapsed: elapsed, Prefix: r.prefix, Launch: r.launch}.write(t, r.stats)
	}
	r.complete = number == r.first+len(r.answers)-1
	if !r.complete {
		r.answer++
	}
}

func (s *replayScreen) inserted() int {
	n := len(s.m.out.entries) + s.m.out.dropped
	if len(s.m.out.entries) > 0 && s.m.out.entries[0].key == droppedEntryKey {
		n--
	}
	return n
}

func (r *replayShard) measure(t *testing.T) {
	for _, s := range r.screens {
		r.width = s.m.screen.width
		started := r.now()
		s.m.thread.id = "t1"
		stat := replayStat{Kind: "sizing", Lane: r.mode, Answer: r.first + len(r.answers) - 1, Width: s.m.screen.width, Launch: r.launch, Entries: map[int]int{}, Dropped: map[int]int{}}
		for i := r.answers[0]; i < len(r.turns); i++ {
			before, dropped := s.inserted(), s.m.out.dropped
			turn := r.turns[i]
			start := r.beginTurn(t, turn)
			if turn.Items[0].Type == rpc.KindAgent {
				stat.Feeds++
			}
			r.reason = "delivery"
			s.m.settleResumedItems([]turnItem{{turn: turn.ID, item: turn.Items[0]}})
			s.deliver(t, flushMsg{})
			s.settle(t)
			s.drain(t)
			stat.Entries[i] = s.inserted() - before
			stat.Dropped[i] = s.m.out.dropped - dropped
			if turn.Items[0].Type == rpc.KindAgent {
				r.longest = max(r.longest, r.now().Sub(start))
			}
		}
		stat.Elapsed = r.now().Sub(started).Nanoseconds()
		r.reason = "stats"
		stat.write(t, r.stats)
	}
}

func (s *replayScreen) issued(turn rpc.Turn) []string {
	item := turn.Items[0]
	if item.Type == rpc.KindUser {
		key := itemKey("t1", turn.ID, item.ID)
		if _, ok := s.m.out.printed[key]; ok {
			return []string{key}
		}
		return nil
	}
	prefix := "block:t1:" + turn.ID + ":a1:"
	var keys []string
	for n := 0; ; n++ {
		key := prefix + strconv.Itoa(n)
		if _, ok := s.m.out.printed[key]; !ok {
			return keys
		}
		keys = append(keys, key)
	}
}

func (s *replayScreen) verifySpan(t *testing.T, first int, turns []rpc.Turn) {
	r := s.shard
	r.reason, r.width = "retention", s.m.screen.width
	if r.mode == "resumed" {
		s.entries = make(map[int]int, len(turns))
		s.dropped = make(map[int]int, len(turns))
	}
	cursor := 0
	total := 0
	for i, turn := range turns {
		keys := s.issued(turn)
		total += len(keys)
		if r.mode == "resumed" && total >= maxReviewEntries {
			t.Fatal("terminal target exceeds retention")
		}
		cursor = s.retained(cursor, keys)
		if cursor < 0 {
			t.Fatal("terminal target missing")
		}
		if s.entries != nil {
			s.entries[first+i] = len(keys)
			s.dropped[first+i] = 0
		}
	}
}

func replayQuote(t *testing.T, text string) string {
	t.Helper()
	quoted, err := jsontext.AppendQuote(nil, text)
	if err != nil {
		t.Fatal("quote replay text")
	}
	return string(quoted)
}

func replayChunks(text string) []string {
	runes := []rune(text)
	if len(runes) == 0 {
		return nil
	}
	size := (len(runes) + 63) / 64
	var chunks []string
	for i := 0; i < len(runes); i += size {
		chunks = append(chunks, string(runes[i:min(i+size, len(runes))]))
	}
	return chunks
}

type replayScreen struct {
	shard            *replayShard
	entries, dropped map[int]int
	feeds            int
	nextTurn         int
	done             <-chan struct{}
	m                model
	client           *treeCaller
	events           chan tea.Msg
	commands         chan tea.Cmd
	charged          atomic.Int64
	workers          sync.WaitGroup
	pending          atomic.Int64
	steps            int
	prints           int
}

func (r *replayShard) screenAt(t *testing.T, width int) *replayScreen {
	client := &treeCaller{}
	s := &replayScreen{shard: r, done: t.Context().Done(), m: newTestModel(client, Options{}), client: client, events: make(chan tea.Msg, replayMaxRenderSteps)}
	t.Cleanup(func() { s.waitWorkers(t) })
	s.commands = make(chan tea.Cmd, replayMaxRenderSteps)
	for range replayCommandWorkers {
		s.workers.Go(s.work)
	}
	if r.render != nil {
		s.m.out.diagrams = diagram.NewRenderer(diagram.Options{
			MaxWorkers:   replayCommandWorkers,
			CacheEntries: diagram.DefaultCacheEntries,
			RunFunc: func(_ context.Context, req diagram.Request, _ uint32) (diagram.Result, error) {
				return r.render(width, req)
			},
		})
	}
	s.m.screen.width = width
	s.deliver(t, tea.ColorProfileMsg{Profile: colorprofile.TrueColor})
	s.deliver(t, tea.BackgroundColorMsg{Color: color.Black})
	return s
}

const replayCommandWorkers = 8

type replayOverflow struct{}

func (s *replayScreen) reserve(n int) bool {
	select {
	case <-s.done:
		return false
	default:
	}
	total := s.charged.Add(int64(n))
	if total <= replayMaxRenderSteps {
		return true
	}
	if total-int64(n) <= replayMaxRenderSteps {
		select {
		case s.events <- replayOverflow{}:
		case <-s.done:
		}
	}
	return false
}

func (s *replayScreen) launch(command tea.Cmd) {
	if command != nil && s.reserve(1) {
		s.enqueue(command)
	}
}

func (s *replayScreen) enqueue(command tea.Cmd) {
	s.pending.Add(1)
	select {
	case s.commands <- command:
	case <-s.done:
	}
}

func (s *replayScreen) work() {
	for {
		select {
		case <-s.done:
			return
		case command := <-s.commands:
			s.execute(command)
			select {
			case s.events <- nil:
			case <-s.done:
				return
			}
		}
	}
}

func (s *replayScreen) execute(command tea.Cmd) {
	select {
	case <-s.done:
		return
	default:
	}
	if s.charged.Load() > replayMaxRenderSteps {
		return
	}
	msg := command()
	switch x := msg.(type) {
	case tea.BatchMsg:
		if !s.reserve(len(x)) {
			return
		}
		for _, next := range x {
			if next != nil {
				s.enqueue(next)
			}
		}
	case renderedMsg, settledMsg, printedMsg, dockLandedMsg, dockQueryTimeoutMsg, dockMoveTimeoutMsg, dockHoldMsg, dockWrittenMsg:
		select {
		case s.events <- msg:
		case <-s.done:
		}
	default:
		s.sequence(msg)
	}
}

func (s *replayScreen) sequence(msg tea.Msg) {
	v := reflect.ValueOf(msg)
	if v.Kind() == reflect.Slice && v.Type().Elem() == reflect.TypeFor[tea.Cmd]() {
		if !s.reserve(v.Len()) {
			return
		}
		for i := 0; i < v.Len(); i++ {
			if next := v.Index(i).Interface().(tea.Cmd); next != nil {
				s.execute(next)
			}
		}
	}
}

func (r *replayShard) matchesHistory(history []rpc.Turn) bool {
	if len(history) != r.answers[len(r.answers)-1]+1 {
		return false
	}
	for i, turn := range history {
		source := r.input.Turns[i]
		kind := rpc.KindUser
		if source.Role == "assistant" {
			kind = rpc.KindAgent
		}
		if turn.ID != fmt.Sprintf("turn-%d", i+1) || len(turn.Items) != 1 || turn.Items[0].Type != kind || turn.Items[0].Text != source.Text {
			return false
		}
	}
	return true
}

func (s *replayScreen) observeCompletion(event rpc.ItemCompletedNotification) bool {
	turns := s.shard.turns
	for s.nextTurn < len(turns) && s.shard.lane == "live-assistant" && turns[s.nextTurn].Items[0].Type == rpc.KindUser {
		s.nextTurn++
	}
	if s.nextTurn >= len(turns) {
		return false
	}
	want := turns[s.nextTurn]
	item := want.Items[0]
	if event.TurnID != want.ID || event.Item.ID != item.ID || event.Item.Type != item.Type || event.Item.Text != item.Text {
		return false
	}
	s.nextTurn++
	return true
}

func (s *replayScreen) countFeeds(t *testing.T, msg tea.Msg) {
	switch x := msg.(type) {
	case notificationMsg:
		if x.completed == nil || x.completed.err != nil {
			return
		}
		event := x.completed.event
		if s.shard.mode == "live" && !s.observeCompletion(event) {
			s.shard.reason, s.shard.width = "delivery", s.m.screen.width
			t.Fatal("out-of-order terminal replay completion")
		}
		if event.Item.Type == rpc.KindAgent {
			s.feeds++
		}
	case resultMsg:
		resumed, ok := x.value.(*resumedThread)
		if !ok || x.op != "resumed" {
			return
		}
		if !s.shard.matchesHistory(resumed.Thread.Turns) {
			s.shard.reason, s.shard.width = "delivery", s.m.screen.width
			t.Fatal("terminal resumed history differs from source")
		}
		for _, turn := range resumed.Thread.Turns {
			if turn.Items[0].Type == rpc.KindAgent {
				s.shard.before(t, s.shard.longest)
				s.feeds++
			}
		}
	}
}

func (s *replayScreen) deliver(t *testing.T, msg tea.Msg) {
	s.steps++
	if s.steps > replayMaxRenderSteps {
		t.Fatal("terminal replay step bound exceeded")
	}
	if _, ok := msg.(printedMsg); ok {
		s.prints++
	}
	s.countFeeds(t, msg)
	next, command := s.m.Update(msg)
	s.m = next.(model)
	s.launch(command)
}

func (s *replayScreen) receive(t *testing.T) {
	s.shard.before(t, 0)
	select {
	case msg := <-s.events:
		if _, overflow := msg.(replayOverflow); overflow {
			t.Fatal("terminal replay command bound exceeded")
		}
		if msg == nil {
			s.pending.Add(-1)
			return
		}
		s.deliver(t, msg)
	case <-time.After(5 * time.Second):
		s.shard.before(t, 0)
		t.Fatalf("terminal command stalled at width %d", s.m.screen.width)
	}
}

func (s *replayScreen) settle(t *testing.T) {
	s.shard.reason, s.shard.width = "settle", s.m.screen.width
	for replayWaiting(s.m) || len(s.m.out.launch) > 0 {
		s.receive(t)
	}
}

func (s *replayScreen) waitWorkers(t *testing.T) {
	done := make(chan struct{})
	go func() {
		s.workers.Wait()
		close(done)
	}()
	select {
	case <-done:
		s.shard.before(t, 0)
	case <-time.After(5 * time.Second):
		s.shard.before(t, 0)
		t.Fatal("terminal worker stalled")
	}
}

func (s *replayScreen) framePending() bool {
	out := &s.m.out
	anchor := s.m.anchorState()
	return out.printing || out.settling || anchor.landing || anchor.querying || anchor.moving || len(out.pending) > 0 || len(out.launch) > 0 || replayWaiting(s.m)
}

func (s *replayScreen) drain(t *testing.T) {
	s.shard.reason, s.shard.width = "settle", s.m.screen.width
	for s.framePending() || len(s.events) > 0 || s.pending.Load() != 0 {
		s.receive(t)
	}
	s.steps = 0
	s.charged.Store(0)
}

func (screens replayScreens) drain(t *testing.T) {
	for _, s := range screens {
		s.drain(t)
	}
}

type replayScreens [2]*replayScreen

func (screens replayScreens) send(t *testing.T, method, params string) {
	for _, screen := range screens {
		screen.deliver(t, newNotification(method, jsontext.Value(params)))
	}
}

const replayThreadStarted = `{"thread":{"id":"t1","name":"demo","preview":"","status":{"type":"active","activeFlags":[]},"turns":[]}}`

func (screens replayScreens) feed(t *testing.T, turn rpc.Turn, capture bool) string {
	id := replayQuote(t, turn.ID)
	item := turn.Items[0]
	text := replayQuote(t, item.Text)
	screens.send(t, "turn/started", fmt.Sprintf(`{"threadId":"t1","turn":{"id":%s,"items":[],"status":"inProgress"}}`, id))
	first := text
	if item.Type == rpc.KindAgent {
		first = `""`
	}
	screens.send(t, "item/started", fmt.Sprintf(`{"threadId":"t1","turnId":%s,"startedAtMs":1,"item":{"type":"%s","id":"%s","text":%s}}`, id, item.Type, item.ID, first))
	var tail string
	if item.Type == rpc.KindAgent {
		for _, chunk := range replayChunks(item.Text) {
			screens.send(t, "item/agentMessage/delta", fmt.Sprintf(`{"threadId":"t1","turnId":%s,"itemId":"a1","delta":%s}`, id, replayQuote(t, chunk)))
		}
		if capture && item.Text != "" {
			screens.drain(t)
			tail = strings.TrimSpace(ansi.Strip(screens[0].m.View().Content))
		}
	}
	screens.send(t, "item/completed", fmt.Sprintf(`{"threadId":"t1","turnId":%s,"completedAtMs":2,"item":{"type":"%s","id":"%s","text":%s}}`, id, item.Type, item.ID, text))
	screens.send(t, "turn/completed", fmt.Sprintf(`{"threadId":"t1","turn":{"id":%s,"items":[],"status":"completed"}}`, id))
	for _, screen := range screens {
		screen.settle(t)
	}
	return tail
}

func replayWaiting(m model) bool {
	for _, entry := range m.out.held {
		if entry.waiting {
			return true
		}
	}
	return false
}

const replayMaxRenderSteps = 4096

func replayWaitingKeys(m model) map[string]struct{} {
	keys := make(map[string]struct{})
	for _, entry := range m.out.held {
		if entry.waiting {
			keys[entry.key] = struct{}{}
		}
	}
	return keys
}

func replayEntryLines(m model, turnID string, skip map[string]struct{}) []string {
	lines := make([]string, 0)
	prefix := "block:t1:" + turnID + ":a1:"
	for _, entry := range m.out.entries {
		if _, skipped := skip[entry.key]; skipped {
			continue
		}
		if !strings.HasPrefix(entry.key, prefix) {
			continue
		}
		lines = append(lines, strings.Split(entry.text, "\n")...)
	}
	return lines
}

type replayEmission struct {
	rows    []string
	links   []string
	visible []string
}

func replayEmit(t *testing.T, m *model, turnID string) replayEmission {
	t.Helper()
	emission := replayEmission{
		rows:    []string{},
		links:   []string{},
		visible: []string{},
	}
	lines := replayEntryLines(*m, turnID, replayWaitingKeys(*m))
	for _, line := range lines {
		emission.visible = append(emission.visible, ansi.Strip(line))
	}
	saved := m.out.pending
	defer func() { m.out.pending = saved }()
	m.out.pending = make([]pendingRow, 0, len(lines))
	root := m.linkRoot()
	for _, line := range lines {
		m.out.pending = append(m.out.pending, pendingRow{text: line, root: root})
	}
	seen := make(map[string]struct{})
	for len(m.out.pending) > 0 {
		before := len(m.out.pending)
		chunk := m.takeChunk(2)
		if len(chunk) == 0 {
			if len(m.out.pending) == before {
				t.Fatal("replay emission made no progress")
			}
			continue
		}
		for _, row := range chunk {
			replayRowTargets(row, seen, &emission.links)
			emission.rows = append(emission.rows, ansi.Strip(row))
		}
	}
	return emission
}

func replayRequireRows(t *testing.T, text string, views ...[]string) {
	t.Helper()
	if textinput.Blank(text) {
		return
	}
	for _, view := range views {
		found := false
		for _, line := range view {
			if strings.TrimSpace(line) != "" {
				found = true
				break
			}
		}
		if !found {
			t.Fatal("replay view has no non-blank rows for a non-blank answer")
		}
	}
}

func (s *replayScreen) copyAnswer(t *testing.T, want string, position int) (string, string) {
	if want == "" {
		return "", "no whole-answer copy target for this answer"
	}
	if textinput.Blank(want) {
		t.Fatal("no whole-answer copy target available")
	}
	picker := idleRewindModel(s.client)
	picker.screen.width = s.m.screen.width
	picker.input.composer.SetValue("/copy")
	var texts []string
	step := func(msg tea.Msg) {
		cmd := picker.reduce(msg)
		replayCopyCommands(t, &picker, cmd, &texts)
	}
	step(press(tea.KeyEnter, 0, ""))
	if picker.list == nil {
		t.Fatal("copy picker did not open")
	}
	for range replayCopyIndex(t, picker.list.copies, position) {
		s.shard.before(t, 0)
		step(press(tea.KeyDown, 0, ""))
	}
	step(press(tea.KeyEnter, 0, ""))
	if len(texts) != 1 || texts[0] != want {
		t.Fatal("whole-answer copy does not match the selected answer")
	}
	return texts[0], ""
}

func replayCopyIndex(t *testing.T, targets []copyTarget, position int) int {
	for i, target := range targets {
		if target.what != copiedAnswer {
			continue
		}
		if position == 0 {
			return i
		}
		position--
	}
	t.Fatal("no whole-answer copy target available")
	return -1
}

func replayCopyCommands(t *testing.T, picker *model, cmd tea.Cmd, texts *[]string) {
	if cmd == nil {
		return
	}
	msg := cmd()
	switch x := msg.(type) {
	case tea.BatchMsg:
		for _, next := range x {
			replayCopyCommands(t, picker, next, texts)
		}
	case resultMsg:
		follow := picker.reduce(x)
		replayCopyCommands(t, picker, follow, texts)
	default:
		if fmt.Sprintf("%T", msg) == "tea.setClipboardMsg" {
			*texts = append(*texts, reflect.ValueOf(msg).String())
		}
	}
}

func replayOSC8Targets(rows []string) []string {
	links := make([]string, 0)
	seen := make(map[string]struct{})
	for _, row := range rows {
		replayRowTargets(row, seen, &links)
	}
	return links
}

func replayRowTargets(row string, seen map[string]struct{}, links *[]string) {
	from := 0
	for {
		target, next := replayOSC8At(row, from)
		if next < 0 {
			return
		}
		if target != "" {
			if _, dup := seen[target]; !dup {
				seen[target] = struct{}{}
				*links = append(*links, target)
			}
		}
		from = next
	}
}

func replayOSC8At(row string, from int) (string, int) {
	start := strings.Index(row[from:], "\x1b]8;")
	if start < 0 {
		return "", -1
	}
	start += from + len("\x1b]8;")
	semi := strings.Index(row[start:], ";")
	if semi < 0 {
		return "", start
	}
	semi += start
	if ctrl := replayFirstControl(row, start); ctrl >= 0 && ctrl < semi {
		return "", start
	}
	end, next := replayOSC8End(row, semi+1)
	if end < 0 {
		return "", next
	}
	uri := row[semi+1 : end]
	if !replayLinkURI(uri) {
		return "", next
	}
	return uri, next
}

func replayFirstControl(row string, from int) int {
	i := strings.IndexAny(row[from:], "\x1b\x07")
	if i < 0 {
		return -1
	}
	return from + i
}

func replayOSC8End(row string, from int) (int, int) {
	i := replayFirstControl(row, from)
	if i < 0 {
		return -1, -1
	}
	if row[i] == '\x07' {
		return i, i + 1
	}
	if i+1 < len(row) && row[i+1] == '\\' {
		return i, i + 2
	}
	return -1, i
}

func replayLinkURI(uri string) bool {
	if uri == "" {
		return false
	}
	for i := 0; i < len(uri); i++ {
		if uri[i] <= ' ' || uri[i] == 0x7f {
			return false
		}
	}
	return true
}

func replayLinkNotes(visible, emitted100, emitted60 []string, root string) []string {
	notes := make([]string, 0)
	if replayTextOnlyWeb(visible, replayTargetSet(emitted100)) {
		notes = append(notes, "a visible web address is printed as plain text without a hyperlink target")
	}
	if root == "" && replayVisiblePath(visible) {
		notes = append(notes, "file link targets unavailable in this capture (no absolute link root); only web links recorded")
	}
	if !replaySameTargets(emitted100, emitted60) {
		notes = append(notes, "hyperlink targets differ between 60 and 100 columns")
	}
	return notes
}

func replayTargetSet(targets []string) map[string]struct{} {
	set := make(map[string]struct{}, len(targets))
	for _, target := range targets {
		set[target] = struct{}{}
	}
	return set
}

func replaySameTargets(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	set := replayTargetSet(a)
	for _, target := range b {
		if _, ok := set[target]; !ok {
			return false
		}
	}
	return true
}

func replayTextOnlyWeb(lines []string, emitted map[string]struct{}) bool {
	for _, line := range lines {
		if replayLineTextOnly(line, emitted) {
			return true
		}
	}
	return false
}

func replayLineTextOnly(line string, emitted map[string]struct{}) bool {
	for _, c := range linkCandidates(line) {
		if !c.web {
			continue
		}
		if _, ok := emitted[line[c.start:c.end]]; !ok {
			return true
		}
	}
	return false
}

func replayVisiblePath(lines []string) bool {
	for _, line := range lines {
		if replayLineHasPath(line) {
			return true
		}
	}
	return false
}

func replayLineHasPath(line string) bool {
	for _, c := range linkCandidates(line) {
		if !c.web {
			return true
		}
	}
	return false
}

type replayObservation struct {
	Text      string
	Tail      string
	Streamed  bool
	Rows100   []string
	Rows60    []string
	CopyNote  string
	LinkNotes []string
}

func replayNotes(obs replayObservation) []string {
	notes := make([]string, 0)
	if obs.CopyNote != "" {
		notes = append(notes, obs.CopyNote)
	}

	notes = obs.liveNotes(notes)
	notes = append(notes, obs.LinkNotes...)
	if !slices.Equal(obs.Rows60, obs.Rows100) {
		notes = append(notes, "printed rows differ between 60 and 100 columns")
	}
	if strings.Contains(obs.Text, "\r") {
		notes = append(notes, "source contains carriage returns")
	}
	if sanitizeText(obs.Text) != obs.Text {
		notes = append(notes, "renderer drops or rewrites control content; copy keeps the original bytes")
	}
	if strings.Contains(obs.Text, "```mermaid") || strings.Contains(obs.Text, "```d2") || strings.Contains(obs.Text, "$$") {
		notes = append(notes, "answer contains diagram or math markup; capture holds its terminal text rows")
	}
	return notes
}

func TestReplayOSC8TargetsParseEmittedForms(t *testing.T) {
	rows := []string{
		"\x1b]8;;https://example.org/a\x07link a\x1b]8;;\x07",
		"\x1b]8;id=link1;https://example.org/b?q=1;z=2\x1b\\link b\x1b]8;;\x1b\\",
		"\x1b]8;;https://example.org/a\x07duplicate\x1b]8;;\x07",
		"\x1b]8;;https://example.org/unterminated",
		"\x1b]8;;https://example.org/has space\x07spaced\x1b]8;;\x07",
	}
	want := []string{"https://example.org/a", "https://example.org/b?q=1;z=2"}
	if got := replayOSC8Targets(rows); !slices.Equal(got, want) {
		t.Fatalf("replayOSC8Targets = %q, want %q", got, want)
	}
}

func TestReplayLinkNotesMarkTextOnlyWebAddress(t *testing.T) {
	visible := []string{"see https://example.org/text-only and https://example.org/linked for details"}
	linkedOnly := []string{"https://example.org/linked"}
	notes := replayLinkNotes(visible, linkedOnly, linkedOnly, "/root")
	if len(notes) != 1 {
		t.Fatalf("replayLinkNotes with text-only web address = %q, want exactly one note", notes)
	}
	both := []string{"https://example.org/text-only", "https://example.org/linked"}
	if notes := replayLinkNotes(visible, both, both, "/root"); len(notes) != 0 {
		t.Fatalf("replayLinkNotes with both web addresses linked = %q, want no notes", notes)
	}
}

func TestReplayLinkNotesWidthDifferenceAndRootlessPath(t *testing.T) {
	visible := []string{"open ./local/file"}
	notes := replayLinkNotes(visible, nil, []string{"https://example.org/extra"}, "")
	if len(notes) != 2 {
		t.Fatalf("replayLinkNotes = %q, want exactly two notes", notes)
	}
}

func TestReplayEntryLinesSkipWaitingSource(t *testing.T) {
	var m model
	m.out.entries = slices.Grow(m.out.entries, 2)[:2]
	m.out.entries[0].key = "block:t1:turn-1:a1:0"
	m.out.entries[0].text = "source text"
	m.out.entries[1].key = "block:t1:turn-1:a1:1"
	m.out.entries[1].text = "rendered text"
	m.out.held = slices.Grow(m.out.held, 1)[:1]
	m.out.held[0].key = "block:t1:turn-1:a1:0"
	m.out.held[0].waiting = true
	if got, want := replayEntryLines(m, "turn-1", replayWaitingKeys(m)), []string{"rendered text"}; !slices.Equal(got, want) {
		t.Fatalf("replayEntryLines with waiting keys skipped = %q, want %q", got, want)
	}
}

func TestReplayEmitSkipsWaitingRowsAndLinks(t *testing.T) {
	m := newTestModel(&treeCaller{}, Options{})
	m.screen.width = 100
	m.out.entries = slices.Grow(m.out.entries, 2)[:2]
	m.out.entries[0].key = "block:t1:turn-1:a1:0"
	m.out.entries[0].text = "pending https://example.org/pending"
	m.out.entries[1].key = "block:t1:turn-1:a1:1"
	m.out.entries[1].text = "shown https://example.org/shown"
	m.out.held = slices.Grow(m.out.held, 1)[:1]
	m.out.held[0].key = "block:t1:turn-1:a1:0"
	m.out.held[0].waiting = true
	emission := replayEmit(t, &m, "turn-1")
	wantRows := []string{"shown https://example.org/shown"}
	if !slices.Equal(emission.rows, wantRows) {
		t.Fatalf("replayEmit rows = %q, want %q", emission.rows, wantRows)
	}
	if !slices.Equal(emission.visible, wantRows) {
		t.Fatalf("replayEmit visible = %q, want %q", emission.visible, wantRows)
	}
	wantLinks := []string{"https://example.org/shown"}
	if !slices.Equal(emission.links, wantLinks) {
		t.Fatalf("replayEmit links = %q, want %q", emission.links, wantLinks)
	}
}

type replayRenderJob struct {
	width  int
	req    diagram.Request
	result diagram.Result
	err    error
}

func (r *replayShard) startRenderers(t *testing.T) func() {
	ctx, cancel := context.WithDeadline(t.Context(), r.deadline)
	renderers := make(map[int]*diagram.Renderer, 2)
	for _, width := range []int{60, 100} {
		renderers[width] = diagram.NewRenderer(diagram.Options{
			Timeout:      defaultDiagramBudget,
			MaxWorkers:   diagramRenders,
			CacheEntries: diagram.DefaultCacheEntries,
		})
	}
	const count = 2 * replayCommandWorkers
	free := make(chan chan replayRenderJob, count)
	var workers sync.WaitGroup
	for range count {
		jobs := make(chan replayRenderJob)
		free <- jobs
		workers.Go(func() {
			for job := range jobs {
				job.result, job.err = renderers[job.width].Render(ctx, job.req)
				jobs <- job
			}
		})
	}
	r.render = func(width int, req diagram.Request) (diagram.Result, error) {
		jobs := <-free
		jobs <- replayRenderJob{width: width, req: req}
		job := <-jobs
		free <- jobs
		return job.result, job.err
	}
	return func() {
		cancel()
		for range count {
			close(<-free)
		}
		workers.Wait()
		r.render = nil
	}
}

func (r *replayShard) withTimers(t *testing.T, run func(*testing.T)) {
	stop := r.startRenderers(t)
	defer stop()
	requests := make(chan struct{})
	samples := make(chan time.Time)
	var clock sync.WaitGroup
	clock.Go(func() {
		for range requests {
			samples <- time.Now()
		}
	})
	defer clock.Wait()
	defer close(requests)
	defer func() { r.wallClock = nil }()
	r.wallClock = func() time.Time {
		requests <- struct{}{}
		return <-samples
	}
	synctest.Test(t, run)
}

func (r *replayShard) now() time.Time {
	if r.wallClock != nil {
		return r.wallClock()
	}
	return time.Now()
}

func TestReplayShutdownAfterFinalCaptureHasNoGap(t *testing.T) {
	t.Setenv("DALGONA_REPLAY_RANGE", "1-1")
	dir := t.TempDir()
	r := replayShard{
		answer:   1,
		lane:     "live",
		mode:     "live",
		start:    time.Now(),
		deadline: time.Now().Add(time.Minute),
		input:    replayInput{ID: "1", Turns: []replayTurn{{Role: "assistant", Text: "answer"}}},
		output:   replayOpenOutput(t, filepath.Join(dir, "records")),
		stats:    replayOpenOutput(t, filepath.Join(dir, "stats")),
	}
	defer r.stats.Close()
	defer r.output.Close()
	r.turns, r.answers, r.first = replayWindow(t, r.input)
	r.withTimers(t, func(t *testing.T) {
		r.screens = replayScreens{r.screenAt(t, 100), r.screenAt(t, 60)}
		r.run(t)
	})
	r.reportGap(t)
	data, err := os.ReadFile(r.stats.Name())
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(data, []byte("capture")) != 2 || bytes.Contains(data, []byte("gap")) {
		t.Fatal("shutdown must preserve only the final pair of capture stamps")
	}
}

func TestReplayDiagramHonorsShardDeadline(t *testing.T) {
	r := replayShard{deadline: time.Now().Add(-time.Second)}
	r.withTimers(t, func(t *testing.T) {
		s := r.screenAt(t, 100)
		_, err := s.m.diagramRenderer().Render(t.Context(), diagram.Request{Kind: "d2", Source: "a -> b"})
		r.deadline = r.now().Add(time.Minute)
		if err != context.DeadlineExceeded {
			t.Fatalf("expired shard diagram: %v, want deadline exceeded", err)
		}
	})
}

func TestReplayRejectsOversizedBatchBeforeDispatch(t *testing.T) {
	s := &replayScreen{events: make(chan tea.Msg, replayMaxRenderSteps+1)}
	var ran atomic.Int64
	batch := make(tea.BatchMsg, replayMaxRenderSteps+1)
	for i := range batch {
		batch[i] = func() tea.Msg {
			ran.Add(1)
			return nil
		}
	}
	s.execute(func() tea.Msg { return batch })
	s.workers.Wait()
	if len(s.events) != 1 {
		t.Fatal("expected one overflow event")
	}
	if _, ok := (<-s.events).(replayOverflow); !ok {
		t.Fatal("missing command overflow")
	}
	if n := ran.Load(); n != 0 {
		t.Fatalf("oversized batch ran %d commands", n)
	}
}

func TestReplayTimerDrainKeepsWallBudget(t *testing.T) {
	r := replayShard{deadline: time.Now().Add(time.Minute)}
	r.withTimers(t, func(t *testing.T) {
		s := r.screenAt(t, 100)
		s.drain(t)
		start := r.before(t, 0)
		s.launch(tea.Tick(time.Second, func(time.Time) tea.Msg {
			return printedMsg{}
		}))
		s.drain(t)
		if elapsed := r.before(t, 0).Sub(start); elapsed >= time.Second {
			t.Fatalf("one-second timer charged %v to wall budget", elapsed)
		}
	})
}

func TestReplayDrainDelayedBatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := replayShard{deadline: time.Now().Add(time.Minute)}
		s := r.screenAt(t, 100)
		s.drain(t)
		before := s.prints
		s.launch(func() tea.Msg {
			return tea.BatchMsg{
				tea.Tick(time.Second, func(time.Time) tea.Msg {
					return printedMsg{}
				}),
			}
		})
		synctest.Wait()
		s.drain(t)
		if s.prints != before+1 {
			t.Fatalf("drain consumed %d delayed prints, want 1", s.prints-before)
		}
	})
}

func TestReplayRetentionAttempt(t *testing.T) {
	dir := os.Getenv("DALGONA_RETENTION_TRACE")
	if dir == "" {
		t.Skip("only run by the retention driver")
	}
	trace, err := os.CreateTemp(dir, os.Getenv("DALGONA_REPLAY_LANE")+"-*")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		defer trace.Close()
		output, err := os.ReadFile(os.Getenv("DALGONA_REPLAY_OUTPUT"))
		if err != nil {
			t.Error("missing retention output")
			return
		}
		stats, err := os.ReadFile(os.Getenv("DALGONA_REPLAY_STATS"))
		if err != nil {
			t.Error("missing retention stats")
			return
		}
		if _, err := fmt.Fprintf(trace, "%d\n%s", len(output), stats); err != nil {
			t.Error("write retention evidence")
		}
	}()
	TestRecordClientBaseline(t)
}

func TestReplayPreTrimHistory(t *testing.T) {
	input := replayInput{Turns: make([]replayTurn, 202)}
	for i := range input.Turns {
		input.Turns[i] = replayTurn{"user", strconv.Itoa(i)}
	}
	input.Turns[201] = replayTurn{"assistant", "target"}
	t.Setenv("DALGONA_REPLAY_RANGE", "1-1")
	turns, answers, _ := replayWindow(t, input)
	r := replayShard{input: input, answers: answers}
	if !r.matchesHistory(turns) || r.matchesHistory(turns[1:]) {
		t.Fatal("pre-trim history did not distinguish a missing early user")
	}
	turns[0].Items[0].Text = "changed"
	if r.matchesHistory(turns) {
		t.Fatal("accepted changed prefix text")
	}
}

func TestReplayUserCompletionWitness(t *testing.T) {
	turns := []rpc.Turn{
		{ID: "turn-1", Items: []rpc.Item{{ID: "u1", Type: rpc.KindUser, Text: "question"}}},
		{ID: "turn-2", Items: []rpc.Item{{ID: "a1", Type: rpc.KindAgent, Text: "reply"}}},
	}
	var user, answer rpc.ItemCompletedNotification
	user.TurnID, answer.TurnID = turns[0].ID, turns[1].ID
	user.Item.ID, user.Item.Type, user.Item.Text = "u1", rpc.KindUser, "question"
	answer.Item.ID, answer.Item.Type, answer.Item.Text = "a1", rpc.KindAgent, "reply"
	s := replayScreen{shard: &replayShard{turns: turns, lane: "live"}}
	if s.observeCompletion(answer) || !s.observeCompletion(user) || !s.observeCompletion(answer) {
		t.Fatal("live witness did not require the ordered user completion")
	}
	s.nextTurn, s.shard.lane = 0, "live-assistant"
	if s.observeCompletion(user) || !s.observeCompletion(answer) {
		t.Fatal("assistant-only witness accepted a user or lost source position")
	}
}

func TestReplayFeedsOmittedPrefix(t *testing.T) {
	r := replayShard{
		deadline: time.Now().Add(time.Minute),
		turns: []rpc.Turn{{
			ID: "turn-1",
			Items: []rpc.Item{{
				Type: rpc.KindAgent,
				ID:   "a1",
				Text: "prefix",
			}},
		}},
	}
	r.screens = replayScreens{r.screenAt(t, 100), r.screenAt(t, 60)}
	r.screens.send(t, "thread/started", replayThreadStarted)
	r.advance(0)
	r.screens[0].deliver(t, newNotification("item/completed", jsontext.Value(`{"threadId":"t1","turnId":"turn-1","completedAtMs":2,"item":{"type":"agentMessage","id":"a1","text":"prefix"}}`)))
	if wide, narrow := r.screens[0].feeds, r.screens[1].feeds; wide != 1 || narrow != 0 {
		t.Fatalf("prefix feeds = (%d, %d), want (1, 0)", wide, narrow)
	}
}

func TestReplayLandRendersFollowsLaunchedRender(t *testing.T) {
	r := replayShard{deadline: time.Now().Add(time.Minute)}
	s := r.screenAt(t, 100)
	m := s.m
	first := "block:t1:turn-1:a1:0"
	second := "block:t1:turn-1:a1:1"
	m.out.entries = slices.Grow(m.out.entries, 2)[:2]
	m.out.entries[0].key = first
	m.out.entries[1].key = second
	m.out.held = slices.Grow(m.out.held, 2)[:2]
	m.out.held[0].key = first
	m.out.held[0].waiting = true
	m.out.held[1].key = second
	m.out.held[1].waiting = true
	m.out.launch = append(m.out.launch, func() tea.Msg {
		return renderedMsg{key: second, lines: []string{"done two"}}
	})
	s.m = m
	s.deliver(t, renderedMsg{key: first, lines: []string{"done one"}})
	s.settle(t)
	s.drain(t)
	m = s.m
	if s.prints == 0 || m.out.printing || len(m.out.pending) > 0 {
		t.Fatal("expected completed terminal print acknowledgement")
	}
	if got := replayWaitingKeys(m); len(got) != 0 {
		t.Fatalf("replayWaitingKeys after landing renders = %q, want none waiting", got)
	}
	if got, want := replayEntryLines(m, "turn-1", replayWaitingKeys(m)), []string{"done one", "done two"}; !slices.Equal(got, want) {
		t.Fatalf("replayEntryLines after landing renders = %q, want %q", got, want)
	}
}

func (s *replayScreen) retained(cursor int, keys []string) int {
	for _, key := range keys {
		for cursor < len(s.m.out.entries) && s.m.out.entries[cursor].key != key {
			cursor++
		}
		if cursor == len(s.m.out.entries) {
			return -1
		}
		cursor++
	}

	return cursor
}

func (obs replayObservation) liveNotes(notes []string) []string {
	if obs.Streamed && obs.Text == "" {
		notes = append(notes, "empty answer: no live increment")
	}
	if obs.Streamed && obs.Text != "" && obs.Tail == "" {
		notes = append(notes, "no nonempty intermediate live tail observed during streaming")
	}

	return notes
}
