package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestWebFullDepth(t *testing.T) {
	source, supplied := os.LookupEnv("DALGONA_FULL_DEPTH_SOURCE")
	if !supplied {
		t.Skip("set DALGONA_FULL_DEPTH_SOURCE to the approved full corpus")
	}
	root, err := findRoot()
	if err != nil {
		t.Fatal("web depth: checkout unavailable")
	}
	dir, err := makeWorkDir(root)
	if err != nil {
		t.Fatal("web depth: private workspace unavailable")
	}
	defer func() {
		if os.RemoveAll(dir) != nil {
			t.Error("web depth: private workspace cleanup failed")
		}
	}()
	plan := stageWebDepth(t, root, dir, source)
	runWebDepth(t, root, dir, plan)
}

func runWebDepth(t *testing.T, root, dir string, plan threadPlan) {
	t.Helper()
	probes := probeSpecs(root)
	index := slices.IndexFunc(probes, func(p probeSpec) bool { return p.client == "web" })
	if index < 0 {
		t.Fatal("web depth: missing web probe")
	}
	args, cleanup, err := prepareProbe(root, dir, probes[index])
	if err != nil {
		t.Fatal("web depth: probe staging failed")
	}
	defer cleanup()
	args = append(args, "--maxWorkers=1", "-t", "approved full-depth resumed mount")
	t.Setenv("DALGONA_FULL_DEPTH_SOURCE", plan.source)
	rec := recorder{root: root, workDir: dir, args: args}
	s := shard{Thread: 1, Client: "web", Mode: "resumed", answerRange: answerRange{First: 1, Last: 1065}}
	ctx, cancel := context.WithTimeout(t.Context(), probeTimeout)
	defer cancel()
	a, err := rec.run(ctx, plan, s, wallCap("web", 0))
	if err != nil || a.launch < 0 {
		t.Fatal("web depth: missing or invalid launch")
	}
	budget := wallCap("web", a.launch)
	t.Logf("launch=%s wall=%s budget=%s", a.launch, a.wall, budget)
	if a.failed || a.wall >= budget {
		t.Fatal("web depth: resumed mount failed or exceeded budget")
	}
	want := fmt.Sprintf("{\"turns\":%d,\"articles\":1065,\"copies\":1}\n", len(plan.turns))
	if len(a.stats) != 0 || string(a.output) != want {
		t.Fatal("web depth: missing or invalid retention and copy counts")
	}
	t.Logf("turns=%d articles=1065 answer=1 copy differences=0", len(plan.turns))
}

func stageWebDepth(t *testing.T, root, dir, source string) threadPlan {
	t.Helper()
	paths, err := validatePaths(root, source, filepath.Join(dir, "out"))
	if err != nil {
		t.Fatal("web depth: invalid private source")
	}
	raw, err := readInputOnce(paths.source)
	if err != nil {
		t.Fatal("web depth: unreadable source")
	}
	switch fmt.Sprintf("%x", sha256.Sum256(raw)) {
	case "0569c2973d54973dbed341229f9d2bc15b2de4cb128926b1df57cab49b786104",
		"042b17f5172ddb9a77dd0f2b3221903013ffbc8f6db82ac8e9c73c68ffec47db":
	default:
		t.Fatal("web depth: unapproved corpus digest")
	}
	inputs, refs, err := parseTranscripts(raw)
	if err != nil || len(inputs) != 32 || len(refs) != 3013 {
		t.Fatal("web depth: invalid corpus shape")
	}
	selected := fullDepthThread(t, inputs)
	plans, err := planThreads(dir, selected)
	if err != nil {
		t.Fatal("web depth: private staging failed")
	}
	return plans[0]
}

func fullDepthThread(t *testing.T, inputs []transcriptInput) []transcriptInput {
	t.Helper()
	var selected []transcriptInput
	turns := 0
	for _, input := range inputs {
		turns += len(input.Turns)
		answers := 0
		for _, turn := range input.Turns {
			if turn.Role == "assistant" {
				answers++
			}
		}
		if answers == 1065 {
			selected = append(selected, input)
		}
	}
	if turns != 3954 || len(selected) != 1 {
		t.Fatalf("web depth: turns=%d matching threads=%d", turns, len(selected))
	}
	return selected
}
