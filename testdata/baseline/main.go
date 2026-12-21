package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"

	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/fsnotify/fsnotify"
)

const (
	envSource = "DALGONA_REPLAY_SOURCE"
	envOutput = "DALGONA_REPLAY_OUTPUT"

	maxInputBytes = 256 << 20
	probeTimeout  = 12 * time.Minute
)

type turnInput struct {
	Role string
	Text string
}

type transcriptInput struct {
	ID    string
	Turns []turnInput
}

type assistantRef struct {
	ID    string
	Index int
	Text  string
}

type outputRecord struct {
	ID    string
	Index int
	Mode  string
	View  jsontext.Value
	Links []string
	Copy  string
	Notes []string
}

type summary struct {
	Transcripts    int
	AssistantTurns int
	Eligible       int
	Records        map[string]int
}

type probeSpec struct {
	client  string
	probe   string
	overlay string
	pkg     string
	tags    string
}

func main() {
	os.Exit(realMain())
}

func realMain() int {
	flags := flag.NewFlagSet("baseline", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	source := flags.String("source", "", "")
	out := flags.String("out", "", "")
	if err := flags.Parse(os.Args[1:]); err != nil || *source == "" || *out == "" || flags.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: baseline -source ABS.jsonl -out ABSENT_DIRECTORY")
		return 2
	}
	root, err := findRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, "baseline: cannot locate repository root")
		return 1
	}
	got, err := runWithRoot(root, *source, *out)
	if err != nil {
		fmt.Fprintf(os.Stderr, "baseline: %v\n", err)
		return 1
	}
	printSummary(got, os.Stdout)
	return 0
}

func printSummary(got summary, w io.Writer) {
	fmt.Fprintf(w, "transcripts=%d assistant-turns=%d eligible-transcripts=%d\n", got.Transcripts, got.AssistantTurns, got.Eligible)
	for _, client := range []string{"terminal", "native", "web"} {
		fmt.Fprintf(w, "%s records=%d\n", client, got.Records[client])
	}
	fmt.Fprintln(w, "qualification=unqualified-local-input")
}

func findRoot() (string, error) {
	if _, file, _, ok := runtime.Caller(0); ok {
		root := filepath.Dir(filepath.Dir(filepath.Dir(file)))
		if repoRootOK(root) {
			return root, nil
		}
	}
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if repoRootOK(dir) {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("repository root not found")
		}
		dir = parent
	}
}

func repoRootOK(dir string) bool {
	for _, name := range []string{"go.mod", "justfile"} {
		info, err := os.Lstat(filepath.Join(dir, name))
		if err != nil || !info.Mode().IsRegular() {
			return false
		}
	}
	return true
}

func runWithRoot(root, source, out string) (summary, error) {
	paths, err := validatePaths(root, source, out)
	if err != nil {
		return summary{}, err
	}
	data, err := readInputOnce(paths.source)
	if err != nil {
		return summary{}, err
	}
	transcripts, expected, err := parseTranscripts(data)
	if err != nil {
		return summary{}, err
	}
	counts, err := captureRecords(root, transcripts, expected, paths.out)
	if err != nil {
		return summary{}, err
	}
	return summary{
		Transcripts:    len(transcripts),
		AssistantTurns: len(expected),
		Eligible:       len(transcripts),
		Records:        counts,
	}, nil
}

func captureRecords(root string, transcripts []transcriptInput, expected []assistantRef, out string) (map[string]int, error) {
	probes := probeSpecs(root)
	if err := checkProbes(probes); err != nil {
		return nil, err
	}
	workDir, err := makeWorkDir(root)
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(workDir)
	records, err := collectRecords(root, workDir, transcripts, probes, expected)
	if err != nil {
		return nil, err
	}
	payloads, err := marshalAll(probes, records)
	if err != nil {
		return nil, err
	}
	err = writeOutputs(out, probes, payloads)
	if err != nil {
		return nil, err
	}
	return recordCounts(records), nil
}

func checkProbes(probes []probeSpec) error {
	for _, probe := range probes {
		info, err := os.Lstat(probe.probe)
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("missing %s replay probe %s: incomplete capture", probe.client, filepath.Base(filepath.Dir(probe.probe))+"/"+filepath.Base(probe.probe))
		}
	}
	return nil
}

func canonicalDir(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	return filepath.Abs(resolved)
}

func makeWorkDir(root string) (string, error) {
	resolvedTemp, err := canonicalDir(os.TempDir())
	if err != nil {
		return "", fmt.Errorf("resolve temporary directory: %w", err)
	}
	resolvedRoot, err := canonicalDir(root)
	if err != nil {
		return "", fmt.Errorf("resolve checkout root: %w", err)
	}
	if resolvedTemp == resolvedRoot || within(resolvedRoot, resolvedTemp) || insideAnyWorktree(resolvedTemp) {
		return "", fmt.Errorf("temporary directory is inside the checkout")
	}
	return os.MkdirTemp(resolvedTemp, "dalgona-replay-*")
}

type answerRange struct {
	First int
	Last  int
}

type shard struct {
	Thread int
	Client string
	Mode   string
	answerRange
}

type prefixSample struct {
	thread, depth     int
	elapsed, marginal time.Duration
}

func (p *prefixSample) observe(thread, depth int, elapsed time.Duration) {
	var marginal time.Duration
	if p.thread == thread && depth > p.depth && elapsed > p.elapsed {
		span := time.Duration(depth - p.depth)
		marginal = (elapsed - p.elapsed + span - 1) / span
	}
	*p = prefixSample{thread, depth, elapsed, marginal}
}

func (p prefixSample) remaining(s shard, work time.Duration) time.Duration {
	if s.Mode != "live" || p.thread != s.Thread || s.First-1 <= p.depth {
		return work
	}
	delta := time.Duration(s.First - 1 - p.depth)
	if work < p.elapsed || p.marginal > (work-p.elapsed)/delta {
		return -1
	}
	return work - p.elapsed - delta*p.marginal
}

type laneCost struct {
	launch, prefix, capture time.Duration
	webLaunch               time.Duration
	calibrated, prefixKnown bool
	live                    prefixSample
}

func wallCap(client string, launch time.Duration) time.Duration {
	if client == "web" {
		return (probeTimeout - launch) * 4 / 5
	}
	return 480 * time.Second
}

func (c laneCost) budget(client string) time.Duration {
	return wallCap(client, max(c.launch, c.webLaunch))
}

func (c laneCost) window(s shard) answerRange {
	if !c.calibrated {
		return answerRange{s.First, s.First}
	}
	p := c.prefix
	if !c.prefixKnown {
		p = c.capture
	}
	work := c.budget(s.Client) - c.launch
	before := time.Duration(s.First - 1)
	if work < 0 || before > 0 && p > work/before {
		return answerRange{s.First, s.First - 1}
	}
	per := c.capture
	if s.Mode == "resumed" {
		per += p
	}
	return s.fit(work-before*p, c.live.remaining(s, work), per)
}

func (s shard) fit(measured, projected, per time.Duration) answerRange {
	if measured < per {
		return answerRange{s.First, s.First - 1}
	}
	if projected < per {
		return answerRange{s.First, s.First}
	}
	if per == 0 {
		return s.answerRange
	}
	return answerRange{s.First, min(s.Last, s.First-1+int(min(measured, projected)/per))}
}

func (c *laneCost) observe(s shard, stamps []stamp) {
	if len(stamps) == 0 {
		return
	}
	c.calibrated = true
	c.launch = max(c.launch, stamps[0].Launch)
	n := stamps[0].Feeds
	if s.Mode == "live" {
		n--
		if n > 0 {
			c.live.observe(s.Thread, n, stamps[0].Prefix)
		}
	}
	prev := stamps[0].Prefix
	if n > 0 {
		c.prefixKnown = true
		c.prefix = max(c.prefix, (prev+time.Duration(n)-1)/time.Duration(n))
	}
	for _, v := range stamps {
		c.capture = max(c.capture, v.Elapsed-prev)
		prev = v.Elapsed
	}
}

func (p threadPlan) itemWindow(r answerRange) answerRange {
	start := p.answers[r.First-1]
	for i := r.First; i < r.Last; i++ {
		if p.answers[i]-start >= 200 {
			r.Last = i
			break
		}
	}
	return r
}

func (p threadPlan) entryWindow(r answerRange, counts [2]map[int]int) answerRange {
	var sums [2]int
	next := p.answers[r.First-1]
	for i := r.First; i <= r.Last; i++ {
		for ; next <= p.answers[i-1]; next++ {
			sums[0] += min(1000, counts[0][next])
			sums[1] += min(1000, counts[1][next])
		}
		if max(sums[0], sums[1]) > 999 {
			r.Last = i - 1
			break
		}
	}
	return r
}

type ledgerEntry struct {
	Shard       shard
	WallSeconds float64
	CPUSeconds  float64
	Record      outputRecord
}

type threadPlan struct {
	id      string
	answers []int
	source  string
	turns   []turnInput
}

func planThreads(dir string, inputs []transcriptInput) ([]threadPlan, error) {
	plans := make([]threadPlan, len(inputs))
	for i, input := range inputs {
		p := &plans[i]
		p.id = input.ID
		p.turns = input.Turns
		input.ID = strconv.Itoa(i + 1)
		p.source = filepath.Join(dir, input.ID+".jsonl")
		for index, turn := range input.Turns {
			if turn.Role == "assistant" {
				p.answers = append(p.answers, index)
			}
		}
		data, err := encodeTranscript(input)
		if err != nil {
			return nil, fmt.Errorf("encode thread %d", i+1)
		}
		if err := writeNewFile(p.source, data); err != nil {
			return nil, fmt.Errorf("stage thread %d: %w", i+1, err)
		}
	}
	return plans, nil
}

func collectRecords(root, workDir string, inputs []transcriptInput, probes []probeSpec, expected []assistantRef) (map[string][]outputRecord, error) {
	plans, err := planThreads(workDir, inputs)
	if err != nil {
		return nil, err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	records := make(map[string][]outputRecord, len(probes))
	for _, probe := range probes {
		path := filepath.Join(workDir, probe.client+".ledger")
		if err := captureClient(ctx, root, path, probe, plans); err != nil {
			return nil, err
		}
		ledger, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		got, err := reconcile(ledger, probe.client, plans, expected)
		_ = ledger.Close()
		if err != nil {
			return nil, err
		}
		records[probe.client] = got
	}
	return records, nil
}

func readLedger(reader *bufio.Reader) (ledgerEntry, error) {
	line, err := reader.ReadBytes('\n')
	if errors.Is(err, io.EOF) && len(line) != 0 {
		return ledgerEntry{}, io.ErrUnexpectedEOF
	}
	if err != nil {
		return ledgerEntry{}, err
	}
	entry, valid := decodeLedger(line)
	if !valid {
		return ledgerEntry{}, fmt.Errorf("invalid ledger entry")
	}
	return entry, nil
}

func reconcile(ledger io.Reader, client string, plans []threadPlan, expected []assistantRef) ([]outputRecord, error) {
	reader := bufio.NewReader(ledger)
	seen := make(map[recordKey]outputRecord, len(expected)*2)
	var data bytes.Buffer
	for {
		entry, err := readLedger(reader)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("invalid %s ledger", client)
		}
		if err := restoreRecord(client, plans, seen, &entry); err != nil {
			return nil, err
		}
		if err := writeRecord(&data, entry.Record); err != nil {
			return nil, fmt.Errorf("encode %s ledger record", client)
		}
	}
	if err := checkCoverage(client, plans, seen); err != nil {
		return nil, err
	}
	return validateClientRecords(client, data.Bytes(), expected)
}

func checkCoverage(client string, plans []threadPlan, seen map[recordKey]outputRecord) error {
	for ordinal, p := range plans {
		if index, mode := p.missing(seen); index != -1 {
			return fmt.Errorf("gap thread %d answer index %d %s %s", ordinal+1, index, client, mode)
		}
	}
	return nil
}

func (p threadPlan) missing(seen map[recordKey]outputRecord) (int, string) {
	for _, index := range p.answers {
		for _, mode := range []string{"live", "resumed"} {
			if _, ok := seen[recordKey{p.id, index, mode}]; !ok {
				return index, mode
			}
		}
	}
	return -1, ""
}

func (s shard) contains(answers []int, index int) bool {
	if s.First < 1 || s.Last > len(answers) || s.Last < s.First {
		return false
	}
	_, found := slices.BinarySearch(answers[s.First-1:s.Last], index)
	return found
}

func (e ledgerEntry) validIdentity(client string, n int) bool {
	s, r := e.Shard, e.Record
	return s.Client == client && s.Thread >= 1 && s.Thread <= n && r.ID == strconv.Itoa(s.Thread) && r.Mode == s.Mode && (s.Mode == "live" || s.Mode == "resumed")
}

func restoreRecord(client string, plans []threadPlan, seen map[recordKey]outputRecord, entry *ledgerEntry) error {
	s, r := entry.Shard, &entry.Record
	if !entry.validIdentity(client, len(plans)) {
		return fmt.Errorf("invalid %s ledger identity", client)
	}
	p := plans[s.Thread-1]
	if !s.contains(p.answers, r.Index) {
		return fmt.Errorf("out-of-range %s ledger record", client)
	}
	if entry.WallSeconds <= 0 || entry.CPUSeconds < 0 || entry.WallSeconds > wallCap(client, 0).Seconds() {
		return fmt.Errorf("invalid %s provenance", client)
	}
	if err := validateObservation(s, p, *r); err != nil {
		return err
	}
	r.ID = p.id
	key := recordKey{r.ID, r.Index, r.Mode}
	if prior, ok := seen[key]; ok {
		return fmt.Errorf("duplicate %s thread %d answer index %d: differences %v", client, s.Thread, r.Index, differentFields(client, prior, *r))
	}
	seen[key] = *r
	return nil
}

var statusClock = regexp.MustCompile(`^▪ Working[ ]+(?:[0-9]+ ms|[0-9]+s|[0-9]+m [0-5][0-9]s|[0-9]+h [0-5][0-9]m)\b`)

func comparisonTail(tail string) string {
	rows := strings.SplitN(tail, "\n", 4)
	if len(rows) < 3 {
		return tail
	}
	rows[2] = statusClock.ReplaceAllString(rows[2], "▪ Working N")
	return strings.Join(rows, "\n")
}

func differentFields(client string, a, b outputRecord) []string {
	var fields []string
	if !slices.Equal(a.Links, b.Links) {
		fields = append(fields, "links")
	}
	if a.Copy != b.Copy {
		fields = append(fields, "copy")
	}
	if !slices.Equal(a.Notes, b.Notes) {
		fields = append(fields, "notes")
	}
	if !bytes.Equal(a.View, b.View) {
		fields = append(fields, viewDifferences(client, a, b)...)
	}
	return fields
}

func viewDifferences(client string, a, b outputRecord) []string {
	l, r := object(a.View), object(b.View)
	if !l.ok || !r.ok {
		return []string{"view"}
	}
	left, right := l.fields, r.fields
	if client == "terminal" && a.Mode == "live" {
		maskTail(left)
		maskTail(right)
	}
	var fields []string
	for name, value := range left {
		if !sameJSON(value, right[name]) {
			fields = append(fields, "view."+name)
		}
	}
	for name := range right {
		if _, ok := left[name]; !ok {
			fields = append(fields, "view."+name)
		}
	}
	slices.Sort(fields)
	return fields
}

func sameJSON(a, b jsontext.Value) bool {
	if bytes.Equal(a, b) {
		return true
	}
	x, y := a.Clone(), b.Clone()
	return x.Canonicalize() == nil && y.Canonicalize() == nil && bytes.Equal(x, y)
}

func maskTail(view map[string]jsontext.Value) {
	if tail := view["live_tail"]; tail.Kind() == '"' {
		text, _ := jsontext.AppendUnquote(nil, tail)
		view["live_tail"], _ = jsontext.AppendQuote(nil, comparisonTail(string(text)))
	}
}

func recordCounts(records map[string][]outputRecord) map[string]int {
	counts := make(map[string]int, len(records))
	for client, got := range records {
		counts[client] = len(got)
	}
	return counts
}

func marshalAll(probes []probeSpec, records map[string][]outputRecord) (map[string][]byte, error) {
	payloads := make(map[string][]byte, len(probes))
	for _, probe := range probes {
		payload, err := marshalRecords(records[probe.client])
		if err != nil {
			return nil, fmt.Errorf("marshal %s records: %w", probe.client, err)
		}
		payloads[probe.client] = payload
	}
	return payloads, nil
}

func writeOutputs(out string, probes []probeSpec, payloads map[string][]byte) error {
	cleanOut := filepath.Clean(out)
	if err := os.Mkdir(cleanOut, 0o700); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}
	for _, probe := range probes {
		target := filepath.Join(cleanOut, probe.client+".jsonl")
		if err := writeNewFile(target, payloads[probe.client]); err != nil {
			_ = os.RemoveAll(cleanOut)
			return fmt.Errorf("write %s records: %w", probe.client, err)
		}
	}
	return nil
}

func probeSpecs(root string) []probeSpec {
	base := filepath.Join(root, "testdata", "baseline")
	return []probeSpec{
		{
			client:  "terminal",
			probe:   filepath.Join(base, "terminal", "record_test.go"),
			overlay: filepath.Join(root, "internal", "dal", "tui", "record_test.go"),
			pkg:     "./internal/dal/tui",
		},
		{
			client:  "native",
			probe:   filepath.Join(base, "native", "record_test.go"),
			overlay: filepath.Join(root, "internal", "dalgona", "gui", "transcript", "record_test.go"),
			pkg:     "./internal/dalgona/gui/transcript",
			tags:    "gui",
		},
		{
			client: "web",
			probe:  filepath.Join(base, "web", "record.dom.test.ts"),
		},
	}
}

type recorder struct {
	root     string
	workDir  string
	args     []string
	ledger   *os.File
	costs    map[string]laneCost
	shutdown time.Duration
}

func captureClient(ctx context.Context, root, path string, probe probeSpec, plans []threadPlan) error {
	workDir := filepath.Dir(path)
	args, cleanup, err := prepareProbe(root, workDir, probe)
	if err != nil {
		return err
	}
	if cleanup != nil {
		defer cleanup()
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	rec := recorder{root: root, workDir: workDir, args: args, ledger: file, costs: make(map[string]laneCost)}
	err = rec.capture(ctx, probe.client, plans)
	return errors.Join(err, file.Close())
}

func (rec *recorder) capture(ctx context.Context, client string, plans []threadPlan) error {
	for i, p := range plans {
		for _, mode := range []string{"live", "resumed"} {
			s := shard{i + 1, client, mode, answerRange{1, len(p.answers)}}
			if err := rec.captureLane(ctx, p, s); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s shard) gap() error {
	return fmt.Errorf("gap thread %d answer %d %s %s width 0: deadline", s.Thread, s.First, s.Client, s.Mode)
}

func (a attempt) entryGap(p threadPlan) error {
	width := 100
	if a.counts[0][p.answers[a.First-1]] <= 999 {
		width = 60
	}
	return fmt.Errorf("gap thread %d answer %d %s resumed width %d: retention", a.Thread, a.First, a.Client, width)
}

func (s shard) widths() []int {
	if s.Client == "terminal" {
		return []int{100, 60}
	}
	return []int{0}
}

func (c laneCost) nextWindow(s shard) answerRange {
	r := c.window(s)
	if r.Last < r.First && s.Mode == "live" && !c.prefixKnown && s.First > 1 &&
		c.capture <= c.budget(s.Client)-c.launch {
		return answerRange{s.First, s.First}
	}
	return r
}

func (rec *recorder) plannedCost(s shard) laneCost {
	cost := rec.costs[s.Mode]
	if s.Client == "web" {
		cost.webLaunch = max(rec.costs["live"].launch, rec.costs["resumed"].launch)
	}
	return cost
}

func (rec *recorder) captureLane(ctx context.Context, p threadPlan, pending shard) error {
	for pending.First <= pending.Last {
		s := pending
		s.answerRange = rec.plannedCost(s).nextWindow(s)
		if s.Last < s.First {
			return s.gap()
		}
		if s.Client == "terminal" && s.Mode == "resumed" {
			s.answerRange = p.itemWindow(s.answerRange)
		}
		last, err := rec.captureWindow(ctx, p, s)
		if err != nil {
			return err
		}
		pending.First = last + 1
	}
	return nil
}

func (rec *recorder) captureWindow(ctx context.Context, p threadPlan, s shard) (int, error) {
	var counts [2]map[int]int
	if s.Client == "terminal" && s.Mode == "resumed" {
		job := s
		job.Mode = "measure"
		a, err := rec.run(ctx, p, job, wallCap(job.Client, 0))
		if err != nil {
			return 0, err
		}
		window, err := a.measured(p)
		if err != nil {
			return 0, err
		}
		if a.failed {
			a.Mode = s.Mode
			return s.Last, rec.retry(ctx, p, a, 0)
		}
		if window.Last < s.First {
			return 0, a.entryGap(p)
		}
		s.answerRange = window
		counts = a.counts
	}
	return s.Last, rec.captureAttempt(ctx, p, s, counts)
}

func (rec *recorder) observeShutdown(a attempt, stamps []stamp) {
	if !a.failed && len(stamps) > 0 {
		rec.shutdown = max(rec.shutdown, a.wall-a.launch-stamps[len(stamps)-1].Elapsed)
	}
}

func (rec *recorder) captureAttempt(ctx context.Context, p threadPlan, s shard, counts [2]map[int]int) error {
	cost := rec.costs[s.Mode]
	a, err := rec.run(ctx, p, s, rec.plannedCost(s).budget(s.Client))
	if err != nil {
		return err
	}
	a.counts = counts
	records, err := a.completed(p)
	if err != nil {
		return err
	}
	stamps, err := a.captureStamps(len(records), p)
	if err != nil {
		return err
	}
	if len(records)-len(stamps) > 1 {
		return fmt.Errorf("missing %s capture stamps", s.Client)
	}
	cost.observe(s, stamps)
	cost.launch = max(cost.launch, a.launch)
	rec.costs[s.Mode] = cost
	n, err := a.accepted(stamps)
	if err != nil {
		return err
	}
	rec.observeShutdown(a, stamps)
	if err := a.appendRecords(rec.ledger, records[:n]); err != nil {
		return err
	}
	if n == s.Last-s.First+1 {
		return nil
	}
	return rec.retry(ctx, p, a, n)
}

func (a attempt) accepted(stamps []stamp) (int, error) {
	n := len(stamps)
	if a.over || a.gapInfo.Reason == "retention" && a.gapInfo.Kind == "mismatch" {
		return 0, nil
	}
	want := a.Last - a.First + 1
	if a.failed {
		if n == want {
			return 0, nil
		}
		return n, nil
	}
	if n != want {
		return 0, fmt.Errorf("incomplete %s capture", a.Client)
	}
	return n, nil
}

func (rec *recorder) retry(ctx context.Context, p threadPlan, a attempt, completed int) error {
	s := a.shard
	if s.First == s.Last {
		return a.failure()
	}
	s.First += completed
	mid := s.First + (s.Last-s.First)/2
	left := s
	left.Last = mid
	if err := rec.captureLane(ctx, p, left); err != nil {
		return err
	}
	s.First = mid + 1
	return rec.captureLane(ctx, p, s)
}

type stamp struct {
	Kind    string
	Answer  int
	Lane    string
	Width   int
	Feeds   int
	Elapsed time.Duration
	Prefix  time.Duration
	Launch  time.Duration
}

type sizing struct {
	stamp
	Entries map[string]int
	Dropped map[string]int
}

func (v stamp) validTime() bool {
	return v.Launch >= 0 && v.Launch < probeTimeout && v.Prefix >= 0 && v.Prefix <= v.Elapsed && v.Elapsed <= probeTimeout
}

func (a attempt) unexpectedGap(completed int) bool {
	return a.gapInfo.Kind == "gap" && a.gapInfo.Answer != a.First+completed
}

func (a *attempt) captureStamps(records int, p threadPlan) ([]stamp, error) {
	lines, err := a.lines(a.stats)
	widths := a.widths()
	if err != nil || len(lines) > records*len(widths) {
		return nil, fmt.Errorf("invalid %s stats count", a.Client)
	}
	if a.unexpectedGap(len(lines) / len(widths)) {
		return nil, fmt.Errorf("unexpected gap position")
	}
	stamps := make([]stamp, 0, records)
	var prior stamp
	for i, line := range lines {
		pos := i % len(widths)
		v, err := a.parseStamp(line, p, i)
		if err != nil {
			return nil, err
		}
		if i > 0 && !v.follows(prior, pos) {
			return nil, fmt.Errorf("inconsistent %s capture stamps", a.Client)
		}
		prior = v
		if pos == len(widths)-1 {
			stamps = append(stamps, v)
		}
	}
	return stamps, nil
}

func (a *attempt) parseStamp(line []byte, p threadPlan, i int) (stamp, error) {
	widths := a.widths()
	pos := i % len(widths)
	answer := a.First + i/len(widths)
	feeds := answer
	if a.Mode == "resumed" {
		feeds = a.Last
	}
	var v stamp
	var valid bool
	if a.Client == "terminal" && a.Mode == "resumed" {
		m := sizing{stamp: v}
		valid = decodeStamp(line, &m.stamp, &m)
		v = m.stamp
		if valid {
			if err := a.compareCounts(m, p, pos); err != nil {
				return stamp{}, err
			}
		}
	} else {
		valid = decodeStamp(line, &v, nil)
	}
	if !valid || !a.validStamp(v, answer, widths[pos], feeds) {
		return stamp{}, fmt.Errorf("invalid %s capture stats", a.Client)
	}
	return v, nil
}

func (a *attempt) compareCounts(m sizing, p threadPlan, pos int) error {
	counts, err := m.counts(p.answers[a.First-1], p.answers[a.Last-1])
	if err != nil {
		return err
	}
	for j, n := range counts {
		if n != a.counts[pos][j] || m.Dropped[strconv.Itoa(j)] != 0 {
			a.failed = true
			a.gapInfo = rejection{Kind: "mismatch", Answer: a.First, Width: a.widths()[pos], Reason: "retention"}
			break
		}
	}
	return nil
}

func (a attempt) fitsWall(launch, elapsed time.Duration) bool {
	var margin time.Duration
	if a.Client == "web" {
		margin = time.Millisecond
	}
	return a.wall >= 0 && elapsed-margin <= a.wall-launch
}

func (a attempt) validStamp(v stamp, answer, width, feeds int) bool {
	return v.Kind == "capture" && v.Lane == a.Mode && v.Answer == answer && v.Width == width && v.validTime() && v.Launch == a.launch && v.Feeds == feeds && a.fitsWall(v.Launch, v.Elapsed)
}

func (v stamp) follows(prior stamp, pos int) bool {
	return v.Prefix == prior.Prefix && v.Launch == prior.Launch && v.Elapsed >= prior.Elapsed && (pos == 0 || v.Elapsed == prior.Elapsed)
}

func (m sizing) counts(start, end int) (map[int]int, error) {
	n := end - start + 1
	if len(m.Entries) != n || len(m.Dropped) != n {
		return nil, fmt.Errorf("incomplete sizing map")
	}
	counts := make(map[int]int, n)
	for j := start; j <= end; j++ {
		key := strconv.Itoa(j)
		entries, ok := m.Entries[key]
		drops, present := m.Dropped[key]
		if !ok || !present || entries < 0 || drops < 0 {
			return nil, fmt.Errorf("invalid sizing map")
		}
		counts[j] = entries
	}
	return counts, nil
}

func (m sizing) valid(last, width int) bool {
	return m.Kind == "sizing" && m.Answer == last && m.Lane == "measure" && m.Width == width && m.Prefix == 0 && m.validTime()
}

func (a *attempt) measureWidth(p threadPlan, i int, line []byte) error {
	var m sizing
	if !decodeStamp(line, &m.stamp, &m) || !m.valid(a.Last, a.widths()[i]) {
		return fmt.Errorf("invalid sizing stats")
	}
	if m.Launch != a.launch || m.Feeds != a.Last-a.First+1 || !a.fitsWall(m.Launch, m.Elapsed) {
		return fmt.Errorf("invalid sizing counters")
	}
	var err error
	a.counts[i], err = m.counts(p.answers[a.First-1], p.answers[a.Last-1])
	return err
}

func (a attempt) completeMeasurement(lines [][]byte) bool {
	return len(lines) == 2 && a.output != nil
}

func (a *attempt) measured(p threadPlan) (answerRange, error) {
	if a.unexpectedGap(0) {
		return answerRange{}, fmt.Errorf("invalid sizing gap")
	}
	lines, err := a.lines(a.stats)
	if err != nil || len(lines) > 2 || len(a.output) != 0 {
		return answerRange{}, fmt.Errorf("invalid measurement")
	}
	for i, line := range lines {
		if err := a.measureWidth(p, i, line); err != nil {
			return answerRange{}, err
		}
	}
	if a.failed {
		return answerRange{}, nil
	}
	if !a.completeMeasurement(lines) {
		return answerRange{}, fmt.Errorf("incomplete measurement")
	}
	return p.entryWindow(a.answerRange, a.counts), nil
}

type rejection struct {
	Kind   string
	Answer int
	Lane   string
	Width  int
	Reason string
}

func (r rejection) valid(s shard) bool {
	if r.Kind != "gap" || r.Lane != s.Mode || r.Answer < s.First || r.Answer > s.Last {
		return false
	}
	if r.Width != 0 && !slices.Contains(s.widths(), r.Width) {
		return false
	}
	return slices.Contains([]string{"input", "deadline", "delivery", "settle", "retention", "view", "copy", "stats", "output"}, r.Reason)
}

func (a attempt) invalidLaunch(launch time.Duration) bool {
	return launch < 0 || a.launch >= 0 && launch != a.launch || !a.fitsWall(launch, 0)
}

func (a *attempt) parseStats(raw []byte) error {
	launch, err := handshake(raw)
	if err != nil {
		return err
	}
	if launch < 0 && a.failed {
		return nil
	}
	if a.invalidLaunch(launch) {
		return fmt.Errorf("missing or inconsistent launch")
	}
	a.launch = launch
	a.over = a.over || a.wall > wallCap(a.Client, launch)
	a.failed = a.failed || a.over
	_, a.stats, _ = bytes.Cut(raw, []byte("\n"))
	if a.failed {
		a.stats = a.stats[:bytes.LastIndexByte(a.stats, '\n')+1]
	}
	return a.parseGap()
}

func (a *attempt) parseGap() error {
	if len(a.stats) == 0 {
		return nil
	}
	last := bytes.LastIndexByte(a.stats[:len(a.stats)-1], '\n') + 1
	line := a.stats[last:]
	o := object(line)
	if o.text("kind") != "gap" {
		return nil
	}
	g := rejection{Kind: "gap", Answer: o.integer("answer"), Lane: o.text("lane"), Width: o.integer("width"), Reason: o.text("reason")}
	if !a.failed || !o.done() || !g.valid(a.shard) {
		return fmt.Errorf("invalid gap")
	}
	a.stats = a.stats[:last]
	a.gapInfo = g
	return nil
}

func (a attempt) failure() error {
	g := a.gapInfo
	if g.Reason == "" {
		g.Reason = "delivery"
		g.Answer = a.First
	}
	if a.over {
		g.Reason = "deadline"
		g.Width = 0
		g.Answer = a.First
	}
	return fmt.Errorf("gap thread %d answer %d %s %s width %d: %s", a.Thread, g.Answer, a.Client, a.Mode, g.Width, g.Reason)
}

type attempt struct {
	shard
	wall, cpu, launch time.Duration
	failed, over      bool
	output, stats     []byte
	gapInfo           rejection
	counts            [2]map[int]int
}

type launchLine struct {
	Kind   string
	Launch time.Duration
}

func handshake(raw []byte) (time.Duration, error) {
	line, _, ok := bytes.Cut(raw, []byte("\n"))
	if !ok {
		return -1, nil
	}
	v := launchLine{Launch: -1}
	o := object(line)
	v.Kind, v.Launch = o.text("kind"), o.duration("launch_ns")
	if !o.done() || v.Kind != "launch" || v.Launch < 0 || v.Launch >= probeTimeout {
		return -1, fmt.Errorf("invalid replay handshake")
	}
	return v.Launch, nil
}

type watchdog struct {
	path     string
	start    time.Time
	budget   time.Duration
	shutdown time.Duration
	watcher  *fsnotify.Watcher
}

func (w *watchdog) tighten(a *attempt) error {
	raw, err := readAttemptFile(w.path)
	if err != nil {
		return err
	}
	a.launch, err = handshake(raw)
	if err != nil {
		return err
	}
	if a.launch >= 0 {
		w.budget = min(w.budget, wallCap(a.Client, a.launch))
	}
	return nil
}

type completion struct {
	wall   time.Duration
	failed bool
}

func (w *watchdog) finish(result completion, a *attempt) {
	a.wall = result.wall
	a.over = result.wall > w.budget
	a.failed = result.failed || a.over
}

func (w *watchdog) stop(done <-chan completion, cancel func() error, a *attempt) {
	select {
	case result := <-done:
		w.finish(result, a)
	default:
		_ = cancel()
		a.wall = (<-done).wall
		a.failed, a.over = true, true
	}
}

func (w *watchdog) wait(ctx context.Context, cmd *exec.Cmd, a *attempt) error {
	done := make(chan completion, 1)
	go func() {
		err := cmd.Wait()
		done <- completion{wall: time.Since(w.start), failed: err != nil}
	}()
	timer := time.NewTimer(time.Until(w.start.Add(w.budget)))
	defer timer.Stop()
	events := w.watcher.Events
	for {
		select {
		case result := <-done:
			w.finish(result, a)
			return ctx.Err()
		case <-timer.C:
			w.stop(done, cmd.Cancel, a)
			return ctx.Err()
		case err := <-w.watcher.Errors:
			w.stop(done, cmd.Cancel, a)
			return fmt.Errorf("replay handshake watch failed: %w", err)
		case event := <-events:
			if event.Name != w.path {
				continue
			}
			if err := w.tighten(a); err != nil {
				w.stop(done, cmd.Cancel, a)
				return err
			}
			timer.Reset(time.Until(w.start.Add(w.budget)))
			if a.launch >= 0 {
				events = nil
			}
		}
	}
}

func (rec *recorder) run(ctx context.Context, p threadPlan, s shard, budget time.Duration) (attempt, error) {
	dir, err := os.MkdirTemp(rec.workDir, "shard-")
	if err != nil {
		return attempt{}, err
	}
	defer os.RemoveAll(dir)
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return attempt{}, err
	}
	defer watcher.Close()
	if err = watcher.Add(dir); err != nil {
		return attempt{}, err
	}
	output := filepath.Join(dir, "records.jsonl")
	w := watchdog{path: filepath.Join(dir, "stats.jsonl"), budget: budget, shutdown: rec.shutdown, watcher: watcher}
	cmd := exec.CommandContext(ctx, rec.args[0], rec.args[1:]...)
	cmd.Dir = rec.root
	cmd.Env = append(slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "DALGONA_REPLAY_") }), envSource+"="+p.source, envOutput+"="+output,
		"DALGONA_REPLAY_STATS="+w.path, "DALGONA_REPLAY_LANE="+s.Mode,
		fmt.Sprintf("DALGONA_REPLAY_RANGE=%d-%d", s.First, s.Last))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	a := attempt{shard: s, launch: -1}
	if err = w.execute(ctx, cmd, &a); err != nil {
		return attempt{}, err
	}
	if a.output, err = readAttemptFile(output); err != nil {
		return attempt{}, err
	}
	raw, err := readAttemptFile(w.path)
	if err != nil {
		return attempt{}, err
	}
	err = a.parseStats(raw)
	return a, err
}

func (w *watchdog) execute(ctx context.Context, cmd *exec.Cmd, a *attempt) error {
	if w.shutdown >= w.budget {
		return a.shard.gap()
	}
	w.start = time.Now()
	cmd.Env = append(cmd.Env, "DALGONA_REPLAY_EPOCH_NS="+strconv.FormatInt(w.start.UnixNano(), 10),
		"DALGONA_REPLAY_DEADLINE_NS="+strconv.FormatInt(w.start.Add(w.budget-w.shutdown).UnixNano(), 10))
	if err := cmd.Start(); err != nil {
		return a.failure()
	}
	if err := w.wait(ctx, cmd, a); err != nil {
		return err
	}
	a.cpu = cmd.ProcessState.UserTime() + cmd.ProcessState.SystemTime()
	return nil
}

func readAttemptFile(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		return nil, fmt.Errorf("invalid replay file")
	}
	return os.ReadFile(path)
}

func (a attempt) lines(raw []byte) ([][]byte, error) {
	if a.failed {
		raw = raw[:bytes.LastIndexByte(raw, '\n')+1]
	}
	if len(raw) == 0 {
		return nil, nil
	}
	if raw[len(raw)-1] != '\n' {
		return nil, fmt.Errorf("unterminated replay line")
	}
	return splitLines(raw)
}

func (a attempt) completed(p threadPlan) ([]outputRecord, error) {
	lines, err := a.lines(a.output)
	if err != nil || len(lines) > a.Last-a.First+1 {
		return nil, fmt.Errorf("invalid %s shard output", a.Client)
	}
	records := make([]outputRecord, 0, len(lines))
	for i, line := range lines {
		index := p.answers[a.First-1+i]
		record, err := a.decodeRecord(line, index)
		if err != nil {
			return nil, err
		}
		if err := validateObservation(a.shard, p, record); err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, nil
}

func (a attempt) decodeRecord(line []byte, index int) (outputRecord, error) {
	r, ok := decodeOutput(line)
	if !ok || r.ID != strconv.Itoa(a.Thread) || r.Index != index || r.Mode != a.Mode {
		return outputRecord{}, fmt.Errorf("unexpected %s thread %d answer index %d %s", a.Client, a.Thread, index, a.Mode)
	}
	return r, nil
}

func (a attempt) appendRecords(file *os.File, records []outputRecord) error {
	entry := ledgerEntry{Shard: a.shard, WallSeconds: a.wall.Seconds(), CPUSeconds: a.cpu.Seconds()}
	for _, record := range records {
		entry.Record = record
		if err := writeLedger(file, entry); err != nil {
			return fmt.Errorf("append %s ledger entry: %w", a.Client, err)
		}
	}
	return nil
}

func prepareProbe(root, workDir string, probe probeSpec) ([]string, func(), error) {
	if probe.client == "web" {
		cleanup, rel, err := stageWebProbe(root, probe.probe)
		if err != nil {
			return nil, nil, err
		}
		configRel := filepath.Join(filepath.Dir(rel), "vitest.config.ts")
		return []string{"pnpm", "-C", "web", "--ignore-workspace", "exec", "vitest", "run", "--config", configRel}, cleanup, nil
	}
	overlayPath := filepath.Join(workDir, "overlay-"+probe.client+".json")
	if err := writeOverlay(overlayPath, probe.overlay, probe.probe); err != nil {
		return nil, nil, fmt.Errorf("write %s overlay: %w", probe.client, err)
	}
	args := []string{"go", "test", "-count=1", "-run", "^TestRecordClientBaseline$"}
	if probe.tags != "" {
		args = append(args, "-tags="+probe.tags)
	}
	return append(args, "-overlay", overlayPath, probe.pkg), nil, nil
}

func stageWebProbe(root, probePath string) (func(), string, error) {
	raw, err := os.ReadFile(probePath)
	if err != nil {
		return nil, "", fmt.Errorf("read web replay probe: %w", err)
	}
	checksDir := filepath.Join(root, "web", "checks")
	dir, err := os.MkdirTemp(checksDir, "replay-baseline-*")
	if err != nil {
		return nil, "", fmt.Errorf("create temporary web probe: %w", err)
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	probeDest := filepath.Join(dir, "record.dom.test.ts")
	if err = writeNewFile(probeDest, raw); err != nil {
		cleanup()
		return nil, "", fmt.Errorf("write temporary web probe: %w", err)
	}
	rel, err := filepath.Rel(filepath.Join(root, "web"), probeDest)
	if err != nil {
		cleanup()
		return nil, "", fmt.Errorf("locate temporary web probe: %w", err)
	}
	rel = filepath.ToSlash(rel)
	config := fmt.Sprintf(`import { resolve } from "node:path";
import base from "../../vite.config.ts";

export default {
	...base,
	root: resolve(import.meta.dirname, "../.."),
	test: {
		environment: "happy-dom",
		setupFiles: ["src/dom-setup.ts"],
		css: {
			include: [/DiffCard\.svelte/, /StatusBand\.svelte/],
		},
		include: [%q],
	},
};
`, rel)
	if err = writeNewFile(filepath.Join(dir, "vitest.config.ts"), []byte(config)); err != nil {
		cleanup()
		return nil, "", fmt.Errorf("write temporary web probe config: %w", err)
	}
	return cleanup, rel, nil
}

func writeOverlay(path, target, replacement string) error {
	var data bytes.Buffer
	w := newWireWriter(&data)
	w.tokens(jsontext.BeginObject, jsontext.String("Replace"), jsontext.BeginObject, jsontext.String(target), jsontext.String(replacement), jsontext.EndObject, jsontext.EndObject)
	if w.err != nil {
		return w.err
	}
	return writeNewFile(path, data.Bytes())
}

type cleanedPaths struct {
	root   string
	source string
	out    string
}

func validatePaths(root, source, out string) (cleanedPaths, error) {
	paths, err := cleanPaths(root, source, out)
	if err != nil {
		return cleanedPaths{}, err
	}
	err = inspectSource(paths.source)
	if err != nil {
		return cleanedPaths{}, err
	}
	resolvedRoot, resolvedSource, err := resolveSourcePath(paths.root, paths.source)
	if err != nil {
		return cleanedPaths{}, err
	}
	resolvedOut, err := resolveOutputPath(resolvedRoot, resolvedSource, paths.out)
	if err != nil {
		return cleanedPaths{}, err
	}
	return cleanedPaths{root: resolvedRoot, source: resolvedSource, out: resolvedOut}, nil
}

func cleanPaths(root, source, out string) (cleanedPaths, error) {
	if root == "" || !filepath.IsAbs(root) {
		return cleanedPaths{}, fmt.Errorf("invalid repository root")
	}
	if !filepath.IsAbs(source) {
		return cleanedPaths{}, fmt.Errorf("source path must be absolute")
	}
	if !filepath.IsAbs(out) {
		return cleanedPaths{}, fmt.Errorf("output path must be absolute")
	}
	paths := cleanedPaths{root: filepath.Clean(root), source: filepath.Clean(source), out: filepath.Clean(out)}
	if paths.out == paths.root || within(paths.root, paths.out) {
		return cleanedPaths{}, fmt.Errorf("output path must be outside the checkout")
	}
	if paths.source == paths.out {
		return cleanedPaths{}, fmt.Errorf("source and output paths must differ")
	}
	return paths, nil
}

func inspectSource(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("source is not readable: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("source path must not be a symlink")
	}
	return checkRegularSize(info)
}

func checkRegularSize(info os.FileInfo) error {
	if !info.Mode().IsRegular() {
		return fmt.Errorf("source path must be a regular file")
	}
	if info.Mode().Perm() != 0o600 {
		return fmt.Errorf("source permissions must be 0600")
	}
	if info.Size() <= 0 {
		return fmt.Errorf("source is empty")
	}
	if info.Size() > maxInputBytes {
		return fmt.Errorf("source exceeds size limit")
	}
	return nil
}

func resolveSourcePath(root, source string) (string, string, error) {
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", "", fmt.Errorf("resolve checkout root: %w", err)
	}
	resolvedSource, err := filepath.EvalSymlinks(source)
	if err != nil {
		return "", "", fmt.Errorf("resolve source path: %w", err)
	}
	if resolvedSource == resolvedRoot || within(resolvedRoot, resolvedSource) {
		return "", "", fmt.Errorf("source path must be outside the checkout")
	}
	if insideAnyWorktree(resolvedSource) {
		return "", "", fmt.Errorf("source path must be outside every git worktree")
	}
	return resolvedRoot, resolvedSource, nil
}

func resolveOutputPath(resolvedRoot, resolvedSource, out string) (string, error) {
	if _, err := os.Lstat(out); err == nil {
		return "", fmt.Errorf("output path already exists")
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("inspect output path: %w", err)
	}
	resolvedParent, err := filepath.EvalSymlinks(filepath.Dir(out))
	if err != nil {
		return "", fmt.Errorf("output parent does not exist")
	}
	resolvedOut := filepath.Join(resolvedParent, filepath.Base(out))
	if resolvedOut == resolvedRoot || within(resolvedRoot, resolvedOut) {
		return "", fmt.Errorf("output path must be outside the checkout")
	}
	if insideAnyWorktree(resolvedOut) {
		return "", fmt.Errorf("output path must be outside every git worktree")
	}
	if resolvedOut == resolvedSource || within(resolvedOut, resolvedSource) {
		return "", fmt.Errorf("source and output paths must differ")
	}
	return resolvedOut, nil
}

func within(parent, path string) bool {
	return strings.HasPrefix(path, parent+string(os.PathSeparator))
}

func insideAnyWorktree(path string) bool {
	dir := filepath.Clean(path)
	for {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

func readInputOnce(path string) ([]byte, error) {
	handle, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open source: %w", err)
	}
	defer handle.Close()
	info, err := handle.Stat()
	if err != nil {
		return nil, fmt.Errorf("inspect source: %w", err)
	}
	err = checkRegularSize(info)
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(handle, maxInputBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read source: %w", err)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("source is empty")
	}
	if len(data) > maxInputBytes {
		return nil, fmt.Errorf("source exceeds size limit")
	}
	return data, nil
}

func writeNewFile(path string, data []byte) error {
	handle, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err = handle.Write(data); err != nil {
		_ = handle.Close()
		return err
	}
	return handle.Close()
}

func splitLines(data []byte) ([][]byte, error) {
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("input is not valid UTF-8")
	}
	parts := bytes.Split(data, []byte("\n"))
	if len(parts) > 0 && len(bytes.TrimSpace(parts[len(parts)-1])) == 0 {
		parts = parts[:len(parts)-1]
	}
	lines := make([][]byte, 0, len(parts))
	for i, part := range parts {
		line := bytes.TrimSuffix(part, []byte("\r"))
		if len(bytes.TrimSpace(line)) == 0 {
			return nil, fmt.Errorf("input line %d is blank", i+1)
		}
		lines = append(lines, line)
	}
	return lines, nil
}

func parseTranscripts(data []byte) ([]transcriptInput, []assistantRef, error) {
	lines, err := splitLines(data)
	if err != nil {
		return nil, nil, err
	}
	if len(lines) == 0 {
		return nil, nil, fmt.Errorf("input has no records")
	}
	seen := make(map[string]struct{}, len(lines))
	transcripts := make([]transcriptInput, 0, len(lines))
	expected := []assistantRef{}
	var transcript transcriptInput
	var refs []assistantRef
	for i, line := range lines {
		transcript, refs, err = parseTranscriptLine(line, i+1)
		if err != nil {
			return nil, nil, err
		}
		if _, dup := seen[transcript.ID]; dup {
			return nil, nil, fmt.Errorf("input line %d duplicates a transcript id", i+1)
		}
		seen[transcript.ID] = struct{}{}
		transcripts = append(transcripts, transcript)
		expected = append(expected, refs...)
	}
	return transcripts, expected, nil
}

func parseTranscriptLine(line []byte, lineNum int) (transcriptInput, []assistantRef, error) {
	o := object(line)
	transcript := transcriptInput{ID: o.text("id")}
	transcript.Turns = readArray(o, "turns", decodeTurn)
	if !o.done() {
		return transcriptInput{}, nil, fmt.Errorf("input line %d is not a transcript record", lineNum)
	}
	if transcript.ID == "" || len(transcript.Turns) == 0 {
		return transcriptInput{}, nil, fmt.Errorf("input line %d has an invalid id or turns", lineNum)
	}
	refs := []assistantRef{}
	for j, turn := range transcript.Turns {
		if turn.Role == "user" {
			continue
		}
		if turn.whitespaceOnly() {
			return transcriptInput{}, nil, fmt.Errorf("input line %d turn %d is a whitespace-only assistant response with no exact whole-answer copy target", lineNum, j)
		}
		refs = append(refs, assistantRef{ID: transcript.ID, Index: j, Text: turn.Text})
	}
	if len(refs) == 0 {
		return transcriptInput{}, nil, fmt.Errorf("input line %d has no assistant responses", lineNum)
	}
	return transcript, refs, nil
}

func (t turnInput) whitespaceOnly() bool { return t.Text != "" && strings.TrimSpace(t.Text) == "" }

func decodeTurn(raw jsontext.Value) (turnInput, bool) {
	o := object(raw)
	t := turnInput{Role: o.text("role"), Text: o.text("text")}
	return t, o.done() && (t.Role == "assistant" || t.Role == "user")
}

type recordKey struct {
	id    string
	index int
	mode  string
}

func decodeNode(raw jsontext.Value) (struct{}, bool) {
	o := object(raw)
	o.integer("role")
	for _, key := range []string{"name", "description", "value"} {
		if o.fields[key] != nil && o.text(key) == "" {
			return struct{}{}, false
		}
	}
	return struct{}{}, o.done()
}

func validProse(o *wireObject, allowEmpty bool) bool {
	text, html := o.text("text"), o.text("html")
	o.strings("elements")
	o.strings("roles")
	return o.done() && (allowEmpty || text != "" || html != "")
}

func hasRows(rows []string, text string) bool {
	if rows == nil {
		return false
	}
	if text == "" {
		return true
	}
	for _, row := range rows {
		if strings.TrimSpace(row) != "" {
			return true
		}
	}
	return false
}

func terminalEvidence(r outputRecord) (bool, bool) {
	o := object(r.View)
	wide, narrow := o.strings("rows100"), o.strings("rows60")
	present := o.fields["live_tail"] != nil
	if present && o.text("live_tail") == "" {
		return false, true
	}
	return o.done() && hasRows(wide, r.Copy) && hasRows(narrow, r.Copy), present
}

func nativeEvidence(r outputRecord) (bool, bool) {
	if r.Mode == "live" && r.Index > 0 && !slices.Contains(r.Notes, "target turn streamed live; earlier turns streamed live") {
		return false, false
	}
	o := object(r.View)
	nodes := readArray(o, "nodes", decodeNode)
	present := o.fields["streaming"] != nil
	if present && len(readArray(o, "streaming", decodeNode)) == 0 {
		return false, true
	}
	return o.done() && (r.Copy == "" || len(nodes) > 0), present
}

func viewEvidence(client string, r outputRecord) (bool, bool) {
	switch client {
	case "terminal":
		return terminalEvidence(r)
	case "native":
		return nativeEvidence(r)
	case "web":
		o := object(r.View)
		present := o.fields["intermediate"] != nil
		if present && !validProse(object(o.take("intermediate")), slices.Contains(r.Notes, "no intermediate streaming text observed")) {
			return false, true
		}
		return validProse(o, r.Copy == ""), present
	}
	return false, false
}

const (
	noCopy      = "no whole-answer copy target for this answer"
	noIncrement = "empty answer: no live increment"
	noSplit     = "single code point: no intermediate split"
	noTail      = "no nonempty intermediate live tail observed during streaming"
)

func intermediateNote(client string, r outputRecord, present bool) (string, bool) {
	if r.Mode == "resumed" {
		return "", !present
	}
	if r.Copy == "" {
		return noIncrement, !present
	}
	if present {
		return "", true
	}
	if client == "terminal" {
		return noTail, true
	}
	return noSplit, utf8.RuneCountInString(r.Copy) == 1
}

func copyNotes(client string, r outputRecord) ([]string, bool) {
	if r.Copy != "" {
		return r.Notes, true
	}
	if len(r.Notes) > 0 && r.Notes[0] == noCopy {
		return r.Notes[1:], true
	}
	return r.Notes, client != "terminal"
}

func validIntermediate(client string, r outputRecord, present bool) bool {
	note, ok := intermediateNote(client, r, present)
	if !ok {
		return false
	}
	notes, ok := copyNotes(client, r)
	if !ok {
		return false
	}
	if note != "" {
		if len(notes) == 0 || notes[0] != note {
			return false
		}
		notes = notes[1:]
	}
	return !slices.ContainsFunc(notes, shortAnswerNote)
}

func shortAnswerNote(note string) bool {
	switch note {
	case noCopy, noIncrement, noSplit, noTail:
		return true
	}
	return false
}

func validateObservation(s shard, p threadPlan, r outputRecord) error {
	ok, present := viewEvidence(s.Client, r)
	if !ok || !validIntermediate(s.Client, r, present) || r.Copy != p.turns[r.Index].Text {
		return fmt.Errorf("invalid %s thread %d %s evidence at index %d", s.Client, s.Thread, s.Mode, r.Index)
	}
	return nil
}

func validateClientRecords(client string, data []byte, expected []assistantRef) ([]outputRecord, error) {
	lines, err := splitLines(data)
	if err != nil {
		return nil, fmt.Errorf("%s records: %w", client, err)
	}
	want := make(map[recordKey]string, len(expected)*2)
	for _, ref := range expected {
		want[recordKey{ref.ID, ref.Index, "live"}] = ref.Text
		want[recordKey{ref.ID, ref.Index, "resumed"}] = ref.Text
	}
	wantCount := len(expected) * 2
	if len(lines) != wantCount {
		return nil, fmt.Errorf("%s records are incomplete: got %d lines, want %d", client, len(lines), wantCount)
	}
	got := make(map[recordKey]outputRecord, wantCount)
	var record outputRecord
	var key recordKey
	for i, line := range lines {
		record, key, err = parseClientRecord(line, want)
		if err != nil {
			return nil, fmt.Errorf("%s record line %d: %w", client, i+1, err)
		}
		if _, dup := got[key]; dup {
			return nil, fmt.Errorf("%s record line %d is duplicated", client, i+1)
		}
		got[key] = record
	}
	ordered := make([]outputRecord, 0, wantCount)
	for _, ref := range expected {
		ordered = append(ordered, got[recordKey{ref.ID, ref.Index, "live"}])
		ordered = append(ordered, got[recordKey{ref.ID, ref.Index, "resumed"}])
	}
	return ordered, nil
}

func parseClientRecord(line []byte, want map[recordKey]string) (outputRecord, recordKey, error) {
	r, ok := decodeOutput(line)
	if !ok {
		return outputRecord{}, recordKey{}, fmt.Errorf("invalid record shape")
	}
	key := recordKey{r.ID, r.Index, r.Mode}
	sourceText, known := want[key]
	if !known {
		return outputRecord{}, recordKey{}, fmt.Errorf("record is not an expected observation")
	}
	if r.Copy != sourceText {
		return outputRecord{}, recordKey{}, fmt.Errorf("record copy does not match the input text exactly")
	}
	return r, key, nil
}

func marshalRecords(records []outputRecord) ([]byte, error) {
	var out bytes.Buffer
	for _, record := range records {
		if err := writeRecord(&out, record); err != nil {
			return nil, fmt.Errorf("marshal output record")
		}
	}
	return out.Bytes(), nil
}

type wireObject struct {
	fields map[string]jsontext.Value
	ok     bool
}

func readRaw(d *jsontext.Decoder, src []byte) jsontext.Value {
	v, err := d.ReadValue()
	if err != nil || v.Kind() == 'n' {
		return nil
	}
	end := int(d.InputOffset())
	return src[end-len(v) : end]
}

func object(src []byte) *wireObject {
	o := &wireObject{fields: make(map[string]jsontext.Value)}
	d := jsontext.NewDecoder(bytes.NewReader(src))
	start, err := d.ReadToken()
	if err != nil || start.Kind() != '{' {
		return o
	}
	for d.PeekKind() != '}' {
		k, err := d.ReadToken()
		if err != nil {
			return o
		}
		key := k.String()
		v := readRaw(d, src)
		if v == nil {
			return o
		}
		o.fields[key] = v
	}
	if _, err = d.ReadToken(); err != nil {
		return o
	}
	_, err = d.ReadToken()
	o.ok = errors.Is(err, io.EOF)
	return o
}

func (o *wireObject) done() bool { return o.ok && len(o.fields) == 0 }

func (o *wireObject) take(key string) jsontext.Value {
	v := o.fields[key]
	delete(o.fields, key)
	if v == nil {
		o.ok = false
	}
	return v
}

func decodeString(v jsontext.Value) (string, bool) {
	s, err := jsontext.AppendUnquote(nil, v)
	return string(s), err == nil
}

func (o *wireObject) text(key string) string {
	s, ok := decodeString(o.take(key))
	o.ok = o.ok && ok
	return s
}

func (o *wireObject) integer(key string) int {
	n, err := strconv.Atoi(string(o.take(key)))
	o.ok = o.ok && err == nil
	return n
}

func (o *wireObject) duration(key string) time.Duration {
	n, err := strconv.ParseInt(string(o.take(key)), 10, 64)
	o.ok = o.ok && err == nil
	return time.Duration(n)
}

func (o *wireObject) seconds(key string) float64 {
	n, err := strconv.ParseFloat(string(o.take(key)), 64)
	o.ok = o.ok && err == nil
	return n
}

func readArray[T any](o *wireObject, key string, decode func(jsontext.Value) (T, bool)) []T {
	raw := o.take(key)
	d := jsontext.NewDecoder(bytes.NewReader(raw))
	start, err := d.ReadToken()
	if err != nil || start.Kind() != '[' {
		o.ok = false
		return nil
	}
	items := []T{}
	for d.PeekKind() != ']' {
		v := readRaw(d, raw)
		item, ok := decode(v)
		if v == nil || !ok {
			o.ok = false
			return nil
		}
		items = append(items, item)
	}
	return items
}

func (o *wireObject) strings(key string) []string { return readArray(o, key, decodeString) }

func (o *wireObject) counts(key string) map[string]int {
	m := object(o.take(key))
	result := make(map[string]int, len(m.fields))
	for k, v := range m.fields {
		n, err := strconv.Atoi(string(v))
		if err != nil {
			o.ok = false
			return nil
		}
		result[k] = n
	}
	o.ok = o.ok && m.ok
	return result
}

func decodeStamp(line []byte, v *stamp, m *sizing) bool {
	o := object(line)
	v.Kind, v.Answer, v.Lane = o.text("kind"), o.integer("answer"), o.text("lane")
	v.Width, v.Feeds = o.integer("width"), o.integer("feeds")
	v.Elapsed, v.Prefix, v.Launch = o.duration("elapsed_ns"), o.duration("prefix_ns"), o.duration("launch_ns")
	if m != nil {
		m.Entries, m.Dropped = o.counts("entries"), o.counts("dropped")
	}
	return o.done()
}

func decodeOutput(line []byte) (outputRecord, bool) {
	o := object(line)
	r := outputRecord{ID: o.text("id"), Index: o.integer("index"), Mode: o.text("mode"), View: o.take("view"), Links: o.strings("links"), Copy: o.text("copy"), Notes: o.strings("notes")}
	view := object(r.View)
	return r, o.done() && view.ok && len(view.fields) > 0
}

func decodeLedger(line []byte) (ledgerEntry, bool) {
	o := object(line)
	s := object(o.take("Shard"))
	e := ledgerEntry{Shard: shard{Thread: s.integer("Thread"), Client: s.text("Client"), Mode: s.text("Mode"), answerRange: answerRange{s.integer("First"), s.integer("Last")}}, WallSeconds: o.seconds("WallSeconds"), CPUSeconds: o.seconds("CPUSeconds")}
	r, ok := decodeOutput(o.take("Record"))
	e.Record = r
	return e, ok && o.done() && s.done()
}

type wireWriter struct {
	e   *jsontext.Encoder
	err error
}

func newWireWriter(dst io.Writer) *wireWriter { return &wireWriter{e: jsontext.NewEncoder(dst)} }

func (w *wireWriter) tokens(values ...jsontext.Token) {
	for _, v := range values {
		if w.err != nil {
			return
		}
		w.err = w.e.WriteToken(v)
	}
}

func (w *wireWriter) text(name, value string) {
	w.tokens(jsontext.String(name), jsontext.String(value))
}
func (w *wireWriter) integer(name string, value int) {
	w.tokens(jsontext.String(name), jsontext.Int(int64(value)))
}
func (w *wireWriter) strings(name string, values []string) {
	w.tokens(jsontext.String(name), jsontext.BeginArray)
	for _, v := range values {
		w.tokens(jsontext.String(v))
	}
	w.tokens(jsontext.EndArray)
}

func encodeTranscript(t transcriptInput) ([]byte, error) {
	var data bytes.Buffer
	w := newWireWriter(&data)
	w.tokens(jsontext.BeginObject)
	w.text("id", t.ID)
	w.tokens(jsontext.String("turns"), jsontext.BeginArray)
	for _, turn := range t.Turns {
		w.tokens(jsontext.BeginObject)
		w.text("role", turn.Role)
		w.text("text", turn.Text)
		w.tokens(jsontext.EndObject)
	}
	w.tokens(jsontext.EndArray, jsontext.EndObject)
	return data.Bytes(), w.err
}

func (w *wireWriter) record(r outputRecord) {
	w.tokens(jsontext.BeginObject)
	w.text("id", r.ID)
	w.integer("index", r.Index)
	w.text("mode", r.Mode)
	w.tokens(jsontext.String("view"))
	if w.err == nil {
		w.err = w.e.WriteValue(r.View)
	}
	w.strings("links", r.Links)
	w.text("copy", r.Copy)
	w.strings("notes", r.Notes)
	w.tokens(jsontext.EndObject)
}

func writeRecord(dst io.Writer, r outputRecord) error {
	w := newWireWriter(dst)
	w.record(r)
	return w.err
}

func writeLedger(dst io.Writer, entry ledgerEntry) error {
	w := newWireWriter(dst)
	s := entry.Shard
	w.tokens(jsontext.BeginObject, jsontext.String("Shard"), jsontext.BeginObject)
	w.integer("Thread", s.Thread)
	w.text("Client", s.Client)
	w.text("Mode", s.Mode)
	w.integer("First", s.First)
	w.integer("Last", s.Last)
	w.tokens(jsontext.EndObject, jsontext.String("WallSeconds"), jsontext.Float(entry.WallSeconds), jsontext.String("CPUSeconds"), jsontext.Float(entry.CPUSeconds), jsontext.String("Record"))
	w.record(entry.Record)
	w.tokens(jsontext.EndObject)
	return w.err
}
