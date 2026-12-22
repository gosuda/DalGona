package search

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
	"testing/synctest"
)

func TestMatchCollectorBoundsClaimsBehindUnfinishedFile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const files = grepClaimWindow + 1
		c := &matchCollector{results: make([]fileMatches, files), limit: files, cutoff: files}
		c.ready.L = &c.mu
		first := c.claim()
		for range grepClaimWindow - 1 {
			c.record(c.claim(), grepFile{}, []int{1})
		}

		claimed := make(chan int, 1)
		go func() { claimed <- c.claim() }()
		synctest.Wait()
		select {
		case i := <-claimed:
			t.Fatalf("claimed file %d while file %d was unfinished (window %d)", i, first, grepClaimWindow)
		default:
		}

		c.record(first, grepFile{}, nil)
		if i := <-claimed; i != grepClaimWindow {
			t.Fatalf("first claim after file %d finished = %d, want %d", first, i, grepClaimWindow)
		}
	})
}

func TestCollectMatchesRetainsOnlyContributingFiles(t *testing.T) {
	entries := writeNeedleFiles(t, t.TempDir(), 96)
	matcher := regexp.MustCompile("needle")
	cases := []struct {
		limit int
		files []string
		kept  []hit
	}{
		{limit: 1, files: []string{"f000.txt"}, kept: []hit{{file: 0, line: 1}}},
		{limit: 2, files: []string{"f000.txt"}, kept: []hit{{file: 0, line: 1}, {file: 0, line: 3}}},
		{limit: 3, files: []string{"f000.txt", "f002.txt"}, kept: []hit{{file: 0, line: 1}, {file: 0, line: 3}, {file: 1, line: 1}}},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprint("limit", tc.limit), func(t *testing.T) {
			scanned, kept, total := collectMatches(entries, matcher, tc.limit)
			names := retainedNames(t, scanned)
			if !slices.Equal(names, tc.files) {
				t.Fatalf("retained files = %v, want %v", names, tc.files)
			}
			if !slices.Equal(kept, tc.kept) {
				t.Fatalf("kept = %v, want %v", kept, tc.kept)
			}
			if total != 128 {
				t.Fatalf("total = %d, want 128", total)
			}
			out := renderGrep(scanned, kept, total, "needle")
			if len(out.Captures) != len(tc.files) {
				t.Fatalf("captures = %d, want %d", len(out.Captures), len(tc.files))
			}
		})
	}
}

func writeNeedleFiles(t *testing.T, root string, count int) []fileEntry {
	t.Helper()
	entries := make([]fileEntry, 0, count)
	for i := range count {
		name := fmt.Sprintf("f%03d.txt", i)
		body := "needle one\nplain\nneedle two\n"
		if i%3 == 1 {
			body = "plain only\n"
		}
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		entries = append(entries, fileEntry{absolute: path, display: name, searchRel: name})
	}
	return entries
}

func retainedNames(t *testing.T, scanned []grepFile) []string {
	t.Helper()
	names := make([]string, 0, len(scanned))
	for _, file := range scanned {
		if len(file.data) == 0 {
			t.Fatalf("retained file %s has no data", file.entry.display)
		}
		names = append(names, file.entry.display)
	}
	return names
}
