package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func referenceWorkspace(t *testing.T) (string, string) {
	t.Helper()
	root, err := findRoot()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := makeWorkDir(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return root, dir
}

func TestApprovedReplayReferences(t *testing.T) {
	source := os.Getenv("DALGONA_DEPTH_FIXTURES")
	if source == "" {
		t.Skip("set DALGONA_DEPTH_FIXTURES to the private approved input directory")
	}
	root, dir := referenceWorkspace(t)
	for i, digest := range []string{
		"686cce60935ab590b3fc52f7e5640d49a1ad67e0c0f75c93aa6647ab36a6ba34",
		"a82bb96dc61cc92baa9ef4e9b7ba6f3702711b112ca3d270bbeadd1841ee8149",
		"15b8caf88210f62d1b1853ba9197a5526924c89c94f84adc3b7e37369e98f43b",
	} {
		count := 4 << i
		name := strconv.Itoa(count) + ".jsonl"
		paths, err := validatePaths(root, filepath.Join(source, "in-"+name), filepath.Join(dir, "out"))
		if err != nil {
			t.Fatal(err)
		}
		raw, err := readInputOnce(paths.source)
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(raw)) != digest {
			t.Fatalf("depth %d: missing or mismatched approved input", count)
		}
		inputs, refs, err := parseTranscripts(raw)
		if err != nil || len(inputs) != 1 || len(refs) != count {
			t.Fatalf("depth %d: invalid fixture", count)
		}
		inputs[0].ID = "1"
		wire, err := encodeTranscript(inputs[0])
		if err != nil {
			t.Fatal(err)
		}
		if err := writeNewFile(filepath.Join(dir, name), wire); err != nil {
			t.Fatal(err)
		}
	}
	for _, probe := range probeSpecs(root) {
		if probe.client == "terminal" {
			continue
		}
		t.Run(probe.client, func(t *testing.T) {
			args, cleanup, err := prepareProbe(root, dir, probe)
			if err != nil {
				t.Fatal(err)
			}
			if cleanup != nil {
				defer cleanup()
			}
			if probe.client == "web" {
				args = append(args, "--maxWorkers=1", "-t", "reconstructed MessageRow scope|split live replay streams")
			} else {
				args[slices.Index(args, "-run")+1] = "^TestReplay(SplitAndResumedDepth|ReconstructedTargetOracle)$"
			}
			ctx, cancel := context.WithTimeout(t.Context(), probeTimeout)
			defer cancel()
			cmd := exec.CommandContext(ctx, args[0], args[1:]...)
			cmd.Dir = root
			cmd.Env = append(slices.DeleteFunc(os.Environ(), func(v string) bool {
				return strings.HasPrefix(v, "DALGONA_REPLAY_") || strings.HasPrefix(v, "DALGONA_REFERENCE_INPUTS=")
			}), "DALGONA_REFERENCE_INPUTS="+dir)
			if probe.client == "web" {
				runWebReferences(t, cmd, dir)
				return
			}
			out, err := cmd.CombinedOutput()
			if err != nil || strings.Contains(string(out), "no tests to run") {
				t.Fatalf("reference comparison failed (%v): %s", err, out)
			}
			t.Logf("%s", out)
		})
	}
}

func runWebReferences(t *testing.T, cmd *exec.Cmd, dir string) {
	t.Helper()
	marker := filepath.Join(dir, "web-launch")
	started := time.Now()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	waitWebLaunch(t, marker, done)
	launch := time.Since(started)
	err := <-done
	wall := time.Since(started)
	limit := (720*time.Second - launch) * 4 / 5
	t.Logf("web references L_w=%s wall=%s limit=%s", launch, wall, limit)
	reportWebDifferences(t, dir)
	if err != nil || wall > limit {
		t.Fatalf("web reference comparison failed: %v", err)
	}
}

func waitWebLaunch(t *testing.T, marker string, done <-chan error) {
	t.Helper()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case err := <-done:
			t.Fatalf("web reference launch not witnessed: %v", err)
		case <-ticker.C:
		}
		_, err := os.Stat(marker)
		if err == nil {
			return
		}
		if !errors.Is(err, os.ErrNotExist) {
			<-done
			t.Fatalf("web reference launch marker: %v", err)
		}
	}
}

func reportWebDifferences(t *testing.T, dir string) {
	t.Helper()
	differences, err := os.ReadFile(filepath.Join(dir, "web-differences"))
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	valid := regexp.MustCompile(`^(live|resumed|split|prefix) depth (2|4|8|16) index [0-9]+: (view(\.(text|html|elements|roles|intermediate))?|links|copy|id|index|mode|notes)$`)
	for line := range strings.Lines(string(differences)) {
		field := strings.TrimSuffix(line, "\n")
		if !valid.MatchString(field) {
			t.Fatal("invalid web comparison diagnostic")
		}
		t.Error(field)
	}
}

func TestTerminalRetentionGroups(t *testing.T) {
	if os.Getenv("DALGONA_RETENTION_CHECK") != "1" {
		t.Skip("explicit terminal overlay control")
	}
	root, dir := referenceWorkspace(t)
	probe := probeSpecs(root)[0]
	overlay := filepath.Join(dir, "terminal.json")
	if err := writeOverlay(overlay, probe.overlay, probe.probe); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(dir, "terminal.test")
	build := exec.CommandContext(t.Context(), "go", "test", "-c", "-o", binary, "-overlay", overlay, probe.pkg)
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("compile terminal control: %v: %s", err, out)
	}
	for _, name := range []string{"live", "resumed", "loss"} {
		t.Run(name, func(t *testing.T) {
			runRetentionGroup(t, root, binary, name)
		})
	}
}

func runRetentionGroup(t *testing.T, root, binary, name string) {
	dir := t.TempDir()
	trace := filepath.Join(dir, "trace")
	if err := os.Mkdir(trace, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DALGONA_RETENTION_TRACE", trace)
	mode := name
	turns := []turnInput{
		{Role: "assistant", Text: strings.Repeat("old\n\n", 1000)},
		{Role: "assistant", Text: "target"},
	}
	if name == "loss" {
		mode = "live"
		turns = []turnInput{
			{Role: "assistant", Text: strings.Repeat("lost\n\n", 1000) + "suffix"},
		}
	}
	plans, err := planThreads(dir, []transcriptInput{{ID: "private", Turns: turns}})
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := os.CreateTemp(dir, "ledger")
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	rec := recorder{
		root:    root,
		workDir: dir,
		args:    []string{binary, "-test.run=^TestReplayRetentionAttempt$"},
		ledger:  ledger,
		costs:   make(map[string]laneCost),
	}
	s := shard{1, "terminal", mode, answerRange{len(turns), len(turns)}}
	captureErr := rec.captureLane(t.Context(), plans[0], s)
	paths, err := filepath.Glob(filepath.Join(trace, mode+"-*"))
	if err != nil || len(paths) != 1 {
		t.Fatalf("capture attempts %d, want one: %v", len(paths), err)
	}
	evidence, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ledger.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(ledger)
	entry, readErr := readLedger(reader)
	if name == "loss" {
		if captureErr == nil ||
			captureErr.Error() != "gap thread 1 answer 1 terminal live width 100: retention" ||
			!errors.Is(readErr, io.EOF) ||
			!bytes.HasPrefix(evidence, []byte("0\n")) ||
			bytes.Count(evidence, []byte(`"kind":"gap"`)) != 1 {
			t.Fatalf(
				"partial target: capture %v, ledger %v, trace %s", captureErr, readErr, evidence,
			)
		}
		return
	}
	if captureErr != nil ||
		readErr != nil ||
		entry.Record.Copy != "target" ||
		entry.Record.Index != 1 ||
		!slices.ContainsFunc(entry.Record.Notes, droppedBothWidths) ||
		bytes.Count(evidence, []byte(`"kind":"capture"`)) != 2 {
		t.Fatalf(
			"intact target: capture %v, ledger %v, notes %v, trace %s", captureErr, readErr, entry.Record.Notes, evidence,
		)
	}
	if _, err := readLedger(reader); !errors.Is(err, io.EOF) {
		t.Fatal("unexpected additional ledger record")
	}
}

func droppedBothWidths(note string) bool {
	var wide, narrow int
	_, err := fmt.Sscanf(note, "review entries dropped: 100 columns %d, 60 columns %d", &wide, &narrow)
	return err == nil && wide > 0 && narrow > 0
}
