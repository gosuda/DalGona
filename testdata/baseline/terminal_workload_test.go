package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type workloadFixture struct {
	name   string
	depth  int
	digest string
	set    string
}

type workloadTerminal struct {
	rec  recorder
	plan threadPlan
	refs []assistantRef
}

func TestTerminalWorkload(t *testing.T) {
	dir := os.Getenv("DALGONA_DEPTH_FIXTURES")
	if dir == "" {
		t.Skip("set DALGONA_DEPTH_FIXTURES to the private approved input directory")
	}
	terminalWorkload(t, dir, workloadFixture{"hist-400.jsonl", 201, "4f0e1dbce118f6ad4ca58d522584c88bdeb84fae5e4b3b1d33aa0bacc9399c35", "approved"}, workloadFixture{"hist-100.jsonl", 51, "5ae82892c45b1421e6ad67dce27b6f8f5dc9331b093b32d8090c8c578c6c5b9c", "approved"})
}

func TestGeneratedTerminalWorkload(t *testing.T) {
	if os.Getenv("DALGONA_GENERATED_WORKLOAD") == "" {
		t.Skip("set DALGONA_GENERATED_WORKLOAD=1 to run the terminal workload on the generated threads")
	}
	deep, shallow := generatedThreads[4], generatedThreads[3]
	terminalWorkload(t, generatedStage(t), workloadFixture{deep.file, deep.answers, deep.digest, "generated"}, workloadFixture{shallow.file, shallow.answers, shallow.digest, "generated"})
}

func terminalWorkload(t *testing.T, dir string, deep, shallow workloadFixture) {
	t.Helper()
	t.Run("depth201", func(t *testing.T) {
		w := workloadPrepare(t, dir, deep)
		_, live, _ := w.workloadCoverage(t, []answerRange{{1, 100}, {101, 200}, {201, 201}})
		_, calibration := w.workloadCapture(t, "live", answerRange{201, 201}, nil)
		prefix := (calibration[0].Prefix + 199) / 200
		first := live[49].Elapsed - live[0].Prefix
		last := live[200].Elapsed - live[150].Elapsed
		capture := live[200].Elapsed - live[0].Prefix
		t.Logf("live feeds/width=%d L=%s p=%s c=%.9fs first50_mean=%.9fs last50_mean=%.9fs", live[200].Feeds, live[0].Launch, prefix, capture.Seconds()/201, first.Seconds()/50, last.Seconds()/50)
		if first <= 0 || last*4 > first*5 {
			t.Fatal("live late mean exceeds 1.25 times early mean or early timing is invalid")
		}
	})
	t.Run("depth51", func(t *testing.T) {
		w := workloadPrepare(t, dir, shallow)
		whole, _, wall := w.workloadCoverage(t, []answerRange{{1, 51}})
		if wall >= 157*time.Second {
			t.Error("complete 51-answer workload must finish in less than 157s")
		}
		for _, span := range []answerRange{{1, 25}, {26, 51}} {
			part, _ := w.workloadCapture(t, "live", span, nil)
			workloadCompare(t, whole, part, span.First)
		}
	})
}

func workloadCompare(t *testing.T, whole, part []outputRecord, first int) {
	t.Helper()
	for i, got := range part {
		want := whole[first-1+i]
		if got.ID != want.ID || got.Index != want.Index || got.Mode != want.Mode {
			t.Fatal("split live identity mismatch")
		}
		if fields := differentFields("terminal", want, got); len(fields) != 0 {
			t.Errorf("split live answer %d differs in %v", first+i, fields)
		}
	}
}

func workloadPrepare(t *testing.T, dir string, fixture workloadFixture) workloadTerminal {
	t.Helper()
	root, work := referenceWorkspace(t)
	paths, err := validatePaths(root, filepath.Join(dir, fixture.name), filepath.Join(work, "out"))
	if err != nil {
		t.Fatalf("missing or unsafe %s fixture", fixture.set)
	}
	raw, err := readInputOnce(paths.source)
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(raw)) != fixture.digest {
		t.Fatalf("%s fixture digest mismatch or read failure", fixture.set)
	}
	inputs, refs, err := parseTranscripts(raw)
	if err != nil || len(inputs) != 1 || len(inputs[0].Turns) != 2*fixture.depth || len(refs) != fixture.depth {
		t.Fatalf("invalid %s fixture shape", fixture.set)
	}
	plans, err := planThreads(work, inputs)
	if err != nil {
		t.Fatal("cannot stage ordinal input")
	}
	return workloadTerminal{workloadProbe(t, root, work), plans[0], refs}
}

func workloadProbe(t *testing.T, root, work string) recorder {
	t.Helper()
	for _, probe := range probeSpecs(root) {
		if probe.client != "terminal" {
			continue
		}
		args, cleanup, err := prepareProbe(root, work, probe)
		if err != nil {
			t.Fatal("cannot prepare terminal probe")
		}
		if cleanup != nil {
			t.Cleanup(cleanup)
		}
		ledger, err := os.OpenFile(filepath.Join(work, "terminal.ledger"), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
		if err != nil {
			t.Fatal("cannot create terminal ledger")
		}
		t.Cleanup(func() { _ = ledger.Close() })
		return recorder{root: root, workDir: work, args: args, ledger: ledger}
	}
	t.Fatal("terminal probe missing")
	return recorder{}
}

func (w *workloadTerminal) workloadCoverage(t *testing.T, windows []answerRange) ([]outputRecord, []stamp, time.Duration) {
	t.Helper()
	depth := len(w.refs)
	start := time.Now()
	live, stamps := w.workloadCapture(t, "live", answerRange{1, depth}, w.rec.ledger)
	for _, span := range windows {
		w.workloadCapture(t, "resumed", span, w.rec.ledger)
	}
	if _, err := w.rec.ledger.Seek(0, 0); err != nil {
		t.Fatal("cannot rewind terminal ledger")
	}
	records, err := reconcile(w.rec.ledger, "terminal", []threadPlan{w.plan}, w.refs)
	wall := time.Since(start)
	if err != nil || len(records) != 2*depth {
		t.Fatal("terminal coverage reconciliation failed")
	}
	t.Logf("coverage records=%d resumed_windows=%d wall=%s", len(records), len(windows), wall)
	return live, stamps, wall
}

func (w *workloadTerminal) workloadRun(t *testing.T, mode string, span answerRange) attempt {
	t.Helper()
	s := shard{1, "terminal", mode, span}
	a, err := w.rec.run(t.Context(), w.plan, s, wallCap(s.Client, 0))
	if err != nil {
		t.Fatalf("terminal %s %d..%d launch or protocol failure", mode, span.First, span.Last)
	}
	t.Logf("%s %d..%d wall=%s L=%s", mode, span.First, span.Last, a.wall, a.launch)
	if a.failed || a.over || a.wall > 480*time.Second {
		t.Fatal(a.failure())
	}
	return a
}

func (w *workloadTerminal) workloadMeasure(t *testing.T, span answerRange) [2]map[int]int {
	t.Helper()
	start, end := w.plan.answers[span.First-1], w.plan.answers[span.Last-1]
	if end-start+1 > 200 {
		t.Fatal("resumed item span exceeds 200")
	}
	a := w.workloadRun(t, "measure", span)
	window, err := a.measured(w.plan)
	if err != nil || window != span {
		t.Fatal("invalid sizing or resumed entry limit exceeded")
	}
	for i, counts := range a.counts {
		total := 0
		exceptions := make(map[int]int)
		for pos, entries := range counts {
			total += entries
			if entries != 1 {
				exceptions[pos] = entries
			}
		}
		if total > 999 {
			t.Fatal("resumed target span exceeds 999 entries")
		}
		t.Logf("width=%d positions=%d..%d items=%d entries=%d one_per_position_except=%v", a.widths()[i], start, end, len(counts), total, exceptions)
	}
	return a.counts
}

func (w *workloadTerminal) workloadCapture(t *testing.T, mode string, span answerRange, ledger *os.File) ([]outputRecord, []stamp) {
	t.Helper()
	var counts [2]map[int]int
	if mode == "resumed" {
		counts = w.workloadMeasure(t, span)
	}
	a := w.workloadRun(t, mode, span)
	a.counts = counts
	records, err := a.completed(w.plan)
	if err != nil || len(records) != span.Last-span.First+1 {
		t.Fatalf("invalid terminal %s records for %d..%d", mode, span.First, span.Last)
	}
	stamps, err := a.captureStamps(len(records), w.plan)
	if err != nil {
		t.Fatal("invalid terminal capture stats")
	}
	if a.failed {
		t.Fatal(a.failure())
	}
	n, err := a.accepted(stamps)
	if err != nil || n != len(records) {
		t.Fatal("incomplete terminal capture groups")
	}
	w.rec.observeShutdown(a, stamps)
	if ledger != nil && a.appendRecords(ledger, records) != nil {
		t.Fatal("cannot append terminal records")
	}
	return records, stamps
}
