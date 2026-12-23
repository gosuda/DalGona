package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestTerminalEquivalence(t *testing.T) {
	fixtures, requested := os.LookupEnv("DALGONA_DEPTH_FIXTURES")
	reference, supplied := os.LookupEnv("DALGONA_TERMINAL_REFERENCE")
	if !requested && !supplied {
		t.Skip("set DALGONA_DEPTH_FIXTURES and DALGONA_TERMINAL_REFERENCE for terminal equivalence")
	}
	if !filepath.IsAbs(fixtures) || !filepath.IsAbs(reference) {
		t.Fatal("DALGONA_DEPTH_FIXTURES and DALGONA_TERMINAL_REFERENCE must both be absolute")
	}
	terminalEquivalence(t, fixtures, reference,
		workloadFixture{"in-4.jsonl", 4, "686cce60935ab590b3fc52f7e5640d49a1ad67e0c0f75c93aa6647ab36a6ba34", "approved"},
		workloadFixture{"in-8.jsonl", 8, "a82bb96dc61cc92baa9ef4e9b7ba6f3702711b112ca3d270bbeadd1841ee8149", "approved"},
		workloadFixture{"in-16.jsonl", 16, "15b8caf88210f62d1b1853ba9197a5526924c89c94f84adc3b7e37369e98f43b", "approved"},
	)
}

func generatedReference(t *testing.T) string {
	t.Helper()
	reference, supplied := os.LookupEnv("DALGONA_GENERATED_REFERENCE")
	if !supplied {
		t.Skip("set DALGONA_GENERATED_REFERENCE to the pre-cutover terminal recorder to compare the generated threads")
	}
	if !filepath.IsAbs(reference) {
		t.Fatal("DALGONA_GENERATED_REFERENCE must be absolute")
	}
	return reference
}

func TestGeneratedTerminalEquivalence(t *testing.T) {
	reference := generatedReference(t)
	var fixtures []workloadFixture
	for _, g := range generatedThreads[:3] {
		fixtures = append(fixtures, workloadFixture{g.file, g.answers, g.digest, "generated"})
	}
	terminalEquivalence(t, generatedStage(t), reference, fixtures...)
}

func TestGeneratedContentEquivalence(t *testing.T) {
	reference := generatedReference(t)
	g := generatedContent
	terminalEquivalence(t, generatedStage(t), reference, workloadFixture{g.file, g.answers, g.digest, "generated"})
}

func terminalEquivalence(t *testing.T, dir, reference string, fixtures ...workloadFixture) {
	t.Helper()
	root, work := referenceWorkspace(t)
	current := equivalenceTerminal(t, root)
	original := current
	original.probe = equivalenceReference(t, root, reference)
	legacyDir := filepath.Join(work, "original")
	if os.Mkdir(legacyDir, 0o700) != nil {
		t.Fatal("cannot stage reference overlay")
	}
	legacy := equivalenceRecorder(t, root, legacyDir, original)
	rec := equivalenceRecorder(t, root, work, current)
	for _, fixture := range fixtures {
		depth := fixture.depth
		p := equivalencePlan(t, rec, dir, fixture)
		want := equivalenceOriginal(t, legacy, p)
		d := equivalenceDepth{rec, p, fixture.set}
		assistant := d.equivalenceCapture(t, "live-assistant", 1, depth)
		window := d.equivalenceCapture(t, "resumed", 1, depth)
		for j := range depth {
			d.legacyCompare(t, want[2*j], assistant[j], p.turns[p.answers[j]].Text)
			d.compare(t, "V2", want[2*j+1], window[j])
			single := d.equivalenceCapture(t, "resumed", j+1, j+1)
			d.compare(t, "V2 singleton", single[0], window[j])
		}
		if depth == 16 {
			live := d.equivalenceCapture(t, "live", 1, depth)
			for j := range depth {
				d.compare(t, "V8", assistant[j], live[j])
			}
		}
		t.Logf("terminal equivalence on the %s set, depth %d: compared %d live, resumed and singleton records per lane", fixture.set, depth, depth)
	}
}

func equivalenceTerminal(t *testing.T, root string) probeSpec {
	t.Helper()
	for _, probe := range probeSpecs(root) {
		if probe.client == "terminal" {
			return probe
		}
	}
	t.Fatal("missing terminal probe")
	return probeSpec{}
}

func equivalenceReference(t *testing.T, root, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	info, statErr := os.Lstat(path)
	if err != nil || statErr != nil || !info.Mode().IsRegular() || within(root, resolved) {
		t.Fatal("invalid external terminal reference")
	}
	raw, err := os.ReadFile(resolved)
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(raw)) != "351317302b6308cfa3f444ef55b1d30f91ca78d694c59b450cc9722e8c44669c" {
		t.Fatal("terminal reference digest mismatch")
	}
	return resolved
}

func equivalenceRecorder(t *testing.T, root, dir string, probe probeSpec) *recorder {
	t.Helper()
	args, cleanup, err := prepareProbe(root, dir, probe)
	if err != nil {
		t.Fatal("cannot prepare terminal overlay")
	}
	if cleanup != nil {
		t.Cleanup(cleanup)
	}
	return &recorder{root: root, workDir: dir, args: args}
}

func equivalencePlan(t *testing.T, rec *recorder, dir string, fixture workloadFixture) threadPlan {
	t.Helper()
	depth := fixture.depth
	stage, err := os.MkdirTemp(rec.workDir, "depth-")
	if err != nil {
		t.Fatal("cannot create staging directory")
	}
	path := filepath.Join(dir, fixture.name)
	paths, err := validatePaths(rec.root, path, filepath.Join(stage, "out"))
	if err != nil {
		t.Fatalf("depth %d: invalid input path or permissions", depth)
	}
	raw, err := readInputOnce(paths.source)
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(raw)) != fixture.digest {
		t.Fatalf("depth %d: %s input digest mismatch", depth, fixture.set)
	}
	inputs, refs, err := parseTranscripts(raw)
	if err != nil || len(inputs) != 1 || len(inputs[0].Turns) != 2*depth || len(refs) != depth {
		t.Fatalf("depth %d: invalid source counts", depth)
	}
	plans, err := planThreads(stage, inputs)
	if err != nil {
		t.Fatalf("depth %d: cannot stage ordinal input", depth)
	}
	return plans[0]
}

func equivalenceOriginal(t *testing.T, legacy *recorder, p threadPlan) []outputRecord {
	t.Helper()
	output := filepath.Join(filepath.Dir(p.source), "original.jsonl")
	ctx, cancel := context.WithTimeout(t.Context(), wallCap("terminal", 0))
	defer cancel()
	cmd := exec.CommandContext(ctx, legacy.args[0], legacy.args[1:]...)
	cmd.Dir = legacy.root
	cmd.Env = append(slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "DALGONA_REPLAY_")
	}), envSource+"="+p.source, envOutput+"="+output)
	if cmd.Run() != nil {
		t.Fatal("terminal reference failed")
	}
	raw, err := readAttemptFile(output)
	if err != nil {
		t.Fatal("invalid reference output")
	}
	var a attempt
	a.Thread, a.Client = 1, "terminal"
	lines, err := a.lines(raw)
	if err != nil || len(lines) != 2*len(p.answers) {
		t.Fatal("invalid reference record count")
	}
	records := make([]outputRecord, len(lines))
	for i, line := range lines {
		a.Mode = [2]string{"live", "resumed"}[i%2]
		index := p.answers[i/2]
		r, err := a.decodeRecord(line, index)
		if err != nil || r.Copy != p.turns[index].Text {
			t.Fatalf("reference index %d: invalid %s record", index, a.Mode)
		}
		if ok, present := terminalEvidence(r); !ok || (present && a.Mode == "resumed") {
			t.Fatalf("reference index %d: invalid %s view", index, a.Mode)
		}
		records[i] = r
	}
	return records
}

type equivalenceDepth struct {
	rec  *recorder
	plan threadPlan
	set  string
}

func (d equivalenceDepth) equivalenceMeasure(t *testing.T, s shard) [2]map[int]int {
	t.Helper()
	rec, p, first := d.rec, d.plan, s.First
	job := s
	job.Mode = "measure"
	m, err := rec.run(t.Context(), p, job, wallCap(s.Client, 0))
	if err != nil || m.failed {
		t.Fatalf("index %d: resumed measurement failed", p.answers[first-1])
	}
	window, err := m.measured(p)
	if err != nil || window != s.answerRange {
		t.Fatalf("index %d: invalid resumed window", p.answers[first-1])
	}
	return m.counts
}

func (d equivalenceDepth) equivalenceCapture(t *testing.T, lane string, first, last int) []outputRecord {
	t.Helper()
	rec, p := d.rec, d.plan
	s := shard{Thread: 1, Client: "terminal", Mode: lane, answerRange: answerRange{first, last}}
	var counts [2]map[int]int
	if lane == "resumed" {
		counts = d.equivalenceMeasure(t, s)
	}
	a, err := rec.run(t.Context(), p, s, wallCap(s.Client, 0))
	if err != nil || a.failed {
		t.Fatalf("index %d: %s capture failed", p.answers[first-1], lane)
	}
	a.counts = counts
	wire := a
	if lane == "live-assistant" {
		wire.Mode = "live"
	}
	records, err := wire.completed(p)
	if err != nil || len(records) != last-first+1 {
		t.Fatalf("index %d: invalid %s records", p.answers[first-1], lane)
	}
	stamps, err := a.captureStamps(len(records), p)
	if err != nil || a.failed || len(stamps) != len(records) {
		t.Fatalf("index %d: invalid %s width stamps", p.answers[first-1], lane)
	}
	rec.observeShutdown(a, stamps)
	return records
}

func (d equivalenceDepth) compare(t *testing.T, control string, want, got outputRecord) {
	t.Helper()
	for _, field := range differentFields("terminal", want, got) {
		if control == "V8" {
			t.Logf("V8 observed on the %s set: index %d field %s", d.set, want.Index, field)
		} else {
			t.Errorf("%s on the %s set: index %d field %s", control, d.set, want.Index, field)
		}
	}
}

func (d equivalenceDepth) legacyCompare(t *testing.T, legacy, current outputRecord, source string) {
	t.Helper()
	for _, field := range legacyDifferences(legacy, current, source) {
		t.Errorf("V1 on the %s set: index %d field %s", d.set, legacy.Index, field)
	}
}

func legacyDifferences(legacy, current outputRecord, source string) []string {
	if at := slices.Index(current.Notes, noIncrement); source == "" && at >= 0 && !slices.Contains(legacy.Notes, noIncrement) {
		current.Notes = slices.Delete(slices.Clone(current.Notes), at, at+1)
	}
	return differentFields("terminal", legacy, current)
}

func TestLegacyNoteAllowance(t *testing.T) {
	legacy := outputRecord{Notes: []string{noCopy}}
	for name, c := range map[string]struct {
		source string
		notes  []string
		want   []string
	}{
		"empty answer gains the note":    {"", []string{noCopy, noIncrement}, nil},
		"empty answer other note":        {"", []string{noCopy, noIncrement, noTail}, []string{"notes"}},
		"nonempty answer gains the note": {"a", []string{noCopy, noIncrement}, []string{"notes"}},
	} {
		if got := legacyDifferences(legacy, outputRecord{Notes: c.notes}, c.source); !slices.Equal(got, c.want) {
			t.Errorf("%s: differences %v, want %v", name, got, c.want)
		}
	}
}
