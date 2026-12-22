package main

import (
	"bufio"
	"bytes"
	"encoding/json/jsontext"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func validInput() []byte {
	return []byte(`{"id":"t-one","turns":[{"role":"user","text":"question one"},{"role":"assistant","text":"answer one"}]}` + "\n" +
		`{"id":"t-two","turns":[{"role":"assistant","text":"answer two"},{"role":"user","text":"question two"},{"role":"assistant","text":"answer three"}]}` + "\n")
}

func TestParseTranscriptsIndexesAssistantTurnsByOriginalPosition(t *testing.T) {
	transcripts, expected, err := parseTranscripts(validInput())
	if err != nil {
		t.Fatalf("parseTranscripts: %v", err)
	}
	if len(transcripts) != 2 {
		t.Fatalf("transcripts = %d, want 2", len(transcripts))
	}
	want := []assistantRef{
		{ID: "t-one", Index: 1, Text: "answer one"},
		{ID: "t-two", Index: 0, Text: "answer two"},
		{ID: "t-two", Index: 2, Text: "answer three"},
	}
	if len(expected) != len(want) {
		t.Fatalf("expected = %d, want %d", len(expected), len(want))
	}
	for i := range want {
		if expected[i] != want[i] {
			t.Errorf("expected[%d] = %+v, want %+v", i, expected[i], want[i])
		}
	}
}

func TestParseTranscriptsRejectsInvalidInput(t *testing.T) {
	cases := []struct {
		name  string
		input string
	}{
		{name: "duplicate id", input: `{"id":"a","turns":[{"role":"assistant","text":"x"}]}` + "\n" + `{"id":"a","turns":[{"role":"assistant","text":"y"}]}` + "\n"},
		{name: "no assistant", input: `{"id":"a","turns":[{"role":"user","text":"x"}]}` + "\n"},
		{name: "unknown field", input: `{"id":"a","turns":[{"role":"assistant","text":"x"}],"extra":1}` + "\n"},
		{name: "missing text", input: `{"id":"a","turns":[{"role":"assistant"}]}` + "\n"},
		{name: "invalid role", input: `{"id":"a","turns":[{"role":"system","text":"x"}]}` + "\n"},
		{name: "empty id", input: `{"id":"","turns":[{"role":"assistant","text":"x"}]}` + "\n"},
		{name: "blank line", input: `{"id":"a","turns":[{"role":"assistant","text":"x"}]}` + "\n\n" + `{"id":"b","turns":[{"role":"assistant","text":"y"}]}` + "\n"},
		{name: "not an object", input: `[1,2]` + "\n"},
		{name: "null id", input: `{"id":null,"turns":[{"role":"assistant","text":"x"}]}` + "\n"},
		{name: "missing id", input: `{"turns":[{"role":"assistant","text":"x"}]}` + "\n"},
		{name: "null turns", input: `{"id":"a","turns":null}` + "\n"},
		{name: "empty turns", input: `{"id":"a","turns":[]}` + "\n"},
		{name: "scalar turns", input: `{"id":"a","turns":"x"}` + "\n"},
		{name: "null turn", input: `{"id":"a","turns":[null]}` + "\n"},
		{name: "scalar turn", input: `{"id":"a","turns":["x"]}` + "\n"},
		{name: "null role", input: `{"id":"a","turns":[{"role":null,"text":"x"}]}` + "\n"},
		{name: "null text", input: `{"id":"a","turns":[{"role":"assistant","text":null}]}` + "\n"},
		{name: "missing role", input: `{"id":"a","turns":[{"text":"x"}]}` + "\n"},
		{name: "duplicate key", input: `{"id":"a","id":"a","turns":[{"role":"assistant","text":"x"}]}` + "\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := parseTranscripts([]byte(tc.input)); err == nil {
				t.Fatalf("parseTranscripts(%q) succeeded, want error", tc.name)
			}
		})
	}
	if _, _, err := parseTranscripts([]byte{0xff, 0xfe}); err == nil {
		t.Fatal("parseTranscripts(non-UTF-8) succeeded, want error")
	}
}

func TestParseTranscriptsRejectsWhitespaceOnlyAssistantTurn(t *testing.T) {
	cases := []struct {
		name string
		text string
	}{
		{name: "space tab space", text: " \t "},
		{name: "tabs only", text: "\t\t"},
		{name: "unicode whitespace", text: "\u00a0\u2000\u2003\u2007\u202f\u2028\u2029\u3000"},
		{name: "mixed whitespace", text: " \t\u2003\n\r\u00a0 "},
	}
	const marker = "private-sentinel-7f3a"
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			input := []byte(
				`{"id":"t-first","turns":[{"role":"user","text":"private-sentinel-7f3a"},{"role":"assistant","text":"private-sentinel-7f3a"}]}` + "\n" +
					`{"id":"t-second","turns":[{"role":"assistant","text":"private-sentinel-7f3a"}]}` + "\n" +
					`{"id":"private-sentinel-7f3a","turns":[{"role":"user","text":"private-sentinel-7f3a"},{"role":"assistant","text":"private-sentinel-7f3a"},{"role":"assistant","text":` + strconv.Quote(tc.text) + `}]}` + "\n",
			)
			_, _, err := parseTranscripts(input)
			assertWhitespaceOnlyAssistantError(t, err, marker, tc.text)
		})
	}
}

func assertWhitespaceOnlyAssistantError(t *testing.T, err error, marker, offending string) {
	t.Helper()
	if err == nil {
		t.Fatalf("parseTranscripts accepted a whitespace-only assistant turn")
	}
	msg := err.Error()
	if !strings.Contains(msg, "line 3") || !strings.Contains(msg, "turn 2") {
		t.Errorf("error %q does not identify line 3 turn 2", msg)
	}
	for _, sentinel := range []string{marker, offending} {
		if strings.Contains(msg, sentinel) {
			t.Errorf("error %q discloses input text %q", msg, sentinel)
		}
	}
}

func TestParseTranscriptsAcceptsEmptyAndPaddedAssistantTextExactly(t *testing.T) {
	userWhitespace := " \t\u2003 "
	padded := "\u2003 padded answer\nsecond line\r\ntrailing \t"
	input := []byte(
		`{"id":"t-user-whitespace","turns":[{"role":"user","text":" \t\u2003 "},{"role":"assistant","text":"answer one"}]}` + "\n" +
			`{"id":"t-empty-assistant","turns":[{"role":"assistant","text":""},{"role":"user","text":"question two"}]}` + "\n" +
			`{"id":"t-padded-assistant","turns":[{"role":"user","text":"question three"},{"role":"user","text":"\t"},{"role":"assistant","text":"\u2003 padded answer\nsecond line\r\ntrailing \t"}]}` + "\n",
	)
	transcripts, expected, err := parseTranscripts(input)
	if err != nil {
		t.Fatalf("parseTranscripts: %v", err)
	}
	if len(transcripts) != 3 {
		t.Fatalf("transcripts = %d, want 3", len(transcripts))
	}
	want := []assistantRef{
		{ID: "t-user-whitespace", Index: 1, Text: "answer one"},
		{ID: "t-empty-assistant", Index: 0, Text: ""},
		{ID: "t-padded-assistant", Index: 2, Text: padded},
	}
	if !slices.Equal(expected, want) {
		t.Errorf("expected = %+v, want %+v", expected, want)
	}
	if got := transcripts[0].Turns[0].Text; got != userWhitespace {
		t.Errorf("user whitespace = %q, want %q", got, userWhitespace)
	}
	if got := transcripts[2].Turns[2].Text; got != padded {
		t.Errorf("padded assistant = %q, want %q", got, padded)
	}
}

func observationTag(id string, index int, mode string) string {
	tag := id + "-" + strconv.Itoa(index) + "-" + mode
	if len(tag) < 18 {
		tag += strings.Repeat("x", 18-len(tag))
	}
	return tag
}

func recordLine(id string, index int, mode, copy string) string {
	tag := observationTag(id, index, mode)
	return `{"id":"` + id + `","index":` + strconv.Itoa(index) + `,"mode":"` + mode + `","view":{"rows":["view-` + tag + `"]},"links":["https://example.test/` + tag + `"],"copy":"` + copy + `","notes":["note-` + tag + `"]}`
}

func completeRecords() []byte {
	lines := []string{
		recordLine("t-one", 1, "resumed", "answer one"),
		recordLine("t-two", 2, "live", "answer three"),
		recordLine("t-one", 1, "live", "answer one"),
		recordLine("t-two", 0, "resumed", "answer two"),
		recordLine("t-two", 2, "resumed", "answer three"),
		recordLine("t-two", 0, "live", "answer two"),
	}
	return []byte(strings.Join(lines, "\n") + "\n")
}

func expectedAssistantRefs(t *testing.T) []assistantRef {
	t.Helper()
	_, expected, err := parseTranscripts(validInput())
	if err != nil {
		t.Fatalf("parseTranscripts: %v", err)
	}
	return expected
}

func assertRecordIdentity(t *testing.T, got outputRecord, ref assistantRef, mode string) {
	t.Helper()
	if got.ID != ref.ID || got.Index != ref.Index || got.Mode != mode || got.Copy != ref.Text {
		t.Errorf("record = %+v, want %s/%d %s copy %q", got, ref.ID, ref.Index, mode, ref.Text)
	}
	tag := observationTag(ref.ID, ref.Index, mode)
	if string(got.View) != `{"rows":["view-`+tag+`"]}` {
		t.Errorf(`record %s/%d %s view = %s, want {"rows":["view-%s"]}`, ref.ID, ref.Index, mode, string(got.View), tag)
	}
	if !slices.Equal(got.Links, []string{"https://example.test/" + tag}) {
		t.Errorf("record %s/%d %s links = %v, want [https://example.test/%s]", ref.ID, ref.Index, mode, got.Links, tag)
	}
	if !slices.Equal(got.Notes, []string{"note-" + tag}) {
		t.Errorf("record %s/%d %s notes = %v, want [note-%s]", ref.ID, ref.Index, mode, got.Notes, tag)
	}
}

func TestValidateClientRecordsAcceptsCompleteShuffledSet(t *testing.T) {
	expected := expectedAssistantRefs(t)
	got, err := validateClientRecords("terminal", completeRecords(), expected)
	if err != nil {
		t.Fatalf("validateClientRecords: %v", err)
	}
	if len(got) != 2*len(expected) {
		t.Fatalf("records = %d, want %d", len(got), 2*len(expected))
	}
	for mi, mode := range []string{"live", "resumed"} {
		t.Run(mode, func(t *testing.T) {
			for i, ref := range expected {
				assertRecordIdentity(t, got[2*i+mi], ref, mode)
			}
		})
	}
}

func TestValidateClientRecordsRejectsMutations(t *testing.T) {
	expected := expectedAssistantRefs(t)
	complete := string(completeRecords())
	cases := []struct {
		name   string
		mutate func(string) string
	}{
		{name: "copy one byte changed", mutate: func(s string) string { return strings.Replace(s, "answer one", "answer onf", 1) }},
		{name: "fallback text instead of copy", mutate: func(s string) string {
			return strings.Replace(s, `"copy":"answer two"`, `"copy":"rendered fallback"`, 1)
		}},
		{name: "missing resumed", mutate: func(s string) string {
			lines := strings.Split(strings.TrimSuffix(s, "\n"), "\n")
			return strings.Join(lines[:len(lines)-1], "\n") + "\n"
		}},
		{name: "duplicated observation", mutate: func(s string) string { return s + completeRecordsLine(t, s) }},
		{name: "null view", mutate: func(s string) string {
			return strings.Replace(s, `"view":{"rows":["view-t-one-1-resumedxxx"]}`, `"view":null`, 1)
		}},
		{name: "null links", mutate: func(s string) string {
			return strings.Replace(s, `"links":["https://example.test/t-one-1-resumedxxx"]`, `"links":null`, 1)
		}},
		{name: "wrong index", mutate: func(s string) string {
			return strings.Replace(s, `"id":"t-one","index":1`, `"id":"t-one","index":0`, 1)
		}},
		{name: "null id", mutate: func(s string) string { return strings.Replace(s, `"id":"t-one"`, `"id":null`, 1) }},
		{name: "null index", mutate: func(s string) string {
			return strings.Replace(s, `"id":"t-two","index":0,"mode":"resumed"`, `"id":"t-two","index":null,"mode":"resumed"`, 1)
		}},
		{name: "null mode", mutate: func(s string) string { return strings.Replace(s, `"mode":"resumed"`, `"mode":null`, 1) }},
		{name: "null copy", mutate: func(s string) string { return strings.Replace(s, `"copy":"answer one"`, `"copy":null`, 1) }},
		{name: "null links element", mutate: func(s string) string {
			return strings.Replace(s, `"links":["https://example.test/t-one-1-resumedxxx"]`, `"links":[null]`, 1)
		}},
		{name: "null notes element", mutate: func(s string) string {
			return strings.Replace(s, `"notes":["note-t-one-1-resumedxxx"]`, `"notes":[null]`, 1)
		}},
		{name: "null notes", mutate: func(s string) string {
			return strings.Replace(s, `"notes":["note-t-one-1-resumedxxx"]`, `"notes":null`, 1)
		}},
		{name: "scalar view", mutate: func(s string) string {
			return strings.Replace(s, `"view":{"rows":["view-t-one-1-resumedxxx"]}`, `"view":"rows"`, 1)
		}},
		{name: "empty view", mutate: func(s string) string {
			return strings.Replace(s, `"view":{"rows":["view-t-one-1-resumedxxx"]}`, `"view":{}`, 1)
		}},
		{name: "array view", mutate: func(s string) string {
			return strings.Replace(s, `"view":{"rows":["view-t-one-1-resumedxxx"]}`, `"view":[]`, 1)
		}},
		{name: "scalar links", mutate: func(s string) string {
			return strings.Replace(s, `"links":["https://example.test/t-one-1-resumedxxx"]`, `"links":"x"`, 1)
		}},
		{name: "unknown field", mutate: func(s string) string {
			return strings.Replace(s, `"notes":["note-t-one-1-resumedxxx"]}`, `"notes":["note-t-one-1-resumedxxx"],"extra":1}`, 1)
		}},
		{name: "missing notes", mutate: func(s string) string { return strings.Replace(s, `,"notes":["note-t-one-1-resumedxxx"]`, "", 1) }},
		{name: "unknown mode", mutate: func(s string) string { return strings.Replace(s, `"mode":"live"`, `"mode":"paused"`, 1) }},
		{name: "duplicate key", mutate: func(s string) string { return strings.Replace(s, `{"id":"t-one"`, `{"id":"t-one","id":"t-one"`, 1) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mutated := tc.mutate(complete)
			if mutated == complete {
				t.Fatalf("mutation %q did not change the records", tc.name)
			}
			if _, err := validateClientRecords("web", []byte(mutated), expected); err == nil {
				t.Fatalf("validateClientRecords(%s) succeeded, want error", tc.name)
			}
		})
	}
}

func completeRecordsLine(t *testing.T, s string) string {
	t.Helper()
	lines := strings.Split(strings.TrimSuffix(s, "\n"), "\n")
	return lines[0] + "\n"
}

func writeTestFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func makeTestDir(t *testing.T, path string, perm os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(path, perm); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
}

func makeSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("symlink %s -> %s: %v", link, target, err)
	}
}

func resolveSymlinks(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatalf("eval symlinks %s: %v", path, err)
	}
	return resolved
}

func writeProbes(t *testing.T, root string) {
	t.Helper()
	probePaths := []string{
		filepath.Join(root, "testdata", "baseline", "terminal", "record_test.go"),
		filepath.Join(root, "testdata", "baseline", "native", "record_test.go"),
		filepath.Join(root, "testdata", "baseline", "web", "record.dom.test.ts"),
	}
	for _, probe := range probePaths {
		makeTestDir(t, filepath.Dir(probe), 0o755)
		writeTestFile(t, probe, []byte("probe\n"))
	}
}

func assertPathAbsent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("path %s exists after failed run: %v", path, err)
	}
}

func assertEmptyDir(t *testing.T, path string) {
	t.Helper()
	entries, err := os.ReadDir(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if len(entries) != 0 {
		t.Fatalf("%s has %d entries, want 0", path, len(entries))
	}
}

func TestRunWithRootMissingProbeCreatesNoOutput(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	source := filepath.Join(outside, "input.jsonl")
	writeTestFile(t, source, validInput())
	out := filepath.Join(outside, "absent-output")
	if _, err := runWithRoot(root, source, out); err == nil {
		t.Fatal("runWithRoot with missing probes succeeded, want incomplete-capture error")
	}
	assertPathAbsent(t, out)
}

func TestMarshalRecordsRejectsInvalidViewInsteadOfDroppingRecord(t *testing.T) {
	records := []outputRecord{{
		ID:    "t-one",
		Index: 1,
		Mode:  "live",
		View:  jsontext.Value("{"),
		Links: []string{},
		Copy:  "answer one",
		Notes: []string{},
	}}
	if _, err := marshalRecords(records); err == nil {
		t.Fatal("marshalRecords with invalid view succeeded, want error")
	}
}

func TestRelativeTempInOtherWorktree(t *testing.T) {
	other := t.TempDir()
	writeTestFile(t, filepath.Join(other, ".git"), []byte("gitdir: elsewhere\n"))
	child := filepath.Join(other, "child")
	makeTestDir(t, child, 0o700)
	root := t.TempDir()
	t.Chdir(child)
	t.Setenv("TMPDIR", ".")
	if path, err := makeWorkDir(root); err == nil {
		t.Fatalf("staged inside another worktree: %s", path)
	}
}

func TestReplayClientEvidence(t *testing.T) {
	p := threadPlan{turns: []turnInput{{Role: "user"}, {Role: "assistant", Text: "ab"}}}
	for _, tc := range []struct {
		client, view, invalid string
		notes                 []string
	}{
		{"native", `{"nodes":[{"role":1}],"streaming":[{"role":2}]}`, `{"nodes":[{"role":1}],"streaming":[{"role":2}]}`, []string{"target turn streamed live; earlier turns streamed live"}},
		{"web", `{"text":"ab","html":"ab","elements":[],"roles":[],"intermediate":{"text":"a","html":"a","elements":[],"roles":[]}}`, `{"text":"","html":"","elements":[],"roles":[],"intermediate":{"text":"a","html":"a","elements":[],"roles":[]}}`, nil},
	} {
		s := shard{1, tc.client, "live", answerRange{1, 1}}
		r := outputRecord{Index: 1, Mode: "live", Copy: "ab", View: jsontext.Value(tc.view), Notes: tc.notes}
		if err := validateObservation(s, p, r); err != nil {
			t.Fatal(err)
		}
		r.View = jsontext.Value(tc.invalid)
		r.Notes = nil
		if err := validateObservation(s, p, r); err == nil {
			t.Errorf("accepted %s without required evidence", tc.client)
		}
	}
}

func TestWebEmptyMidpointNeedsObservationNote(t *testing.T) {
	p := threadPlan{turns: []turnInput{{Role: "assistant", Text: "\nA"}}}
	s := shard{1, "web", "live", answerRange{1, 1}}
	r := outputRecord{Mode: "live", Copy: "\nA", View: jsontext.Value(`{"text":"A","html":"<p>A</p>","elements":["p"],"roles":[],"intermediate":{"text":"","html":"","elements":[],"roles":[]}}`)}
	if err := validateObservation(s, p, r); err == nil {
		t.Fatal("accepted an unexplained empty web midpoint")
	}
	r.Notes = []string{"no intermediate streaming text observed"}
	if err := validateObservation(s, p, r); err != nil {
		t.Fatal(err)
	}
}

func TestNativeLiveRequiresBothObservations(t *testing.T) {
	r := outputRecord{Copy: "ab", Mode: "live"}
	for _, view := range []string{
		`{"nodes":[],"streaming":[]}`,
		`{"nodes":[{"role":1}],"streaming":[]}`,
		`{"nodes":[],"streaming":[{"role":1}]}`,
	} {
		r.View = jsontext.Value(view)
		if ok, present := nativeEvidence(r); ok && validIntermediate("native", r, present) {
			t.Errorf("accepted vacuous native evidence %s", view)
		}
	}
}

func TestRunWithRootRejectsTemporaryDirectoryInsideCheckout(t *testing.T) {
	root := t.TempDir()
	writeProbes(t, root)
	outside := t.TempDir()
	source := filepath.Join(outside, "input.jsonl")
	writeTestFile(t, source, validInput())
	tmpDir := filepath.Join(root, "tmp")
	makeTestDir(t, tmpDir, 0o755)
	t.Setenv("TMPDIR", tmpDir)
	out := filepath.Join(outside, "absent-output")
	_, err := runWithRoot(root, source, out)
	if err == nil {
		t.Fatal("runWithRoot with temporary directory inside checkout succeeded, want error")
	}
	if !strings.Contains(err.Error(), "temporary directory") {
		t.Fatalf("runWithRoot error = %v, want temporary directory error", err)
	}
	assertEmptyDir(t, tmpDir)
	assertPathAbsent(t, out)
}

type unsafePathFixture struct {
	root          string
	inside        string
	target        string
	link          string
	existing      string
	siblingSource string
	siblingOut    string
	outside       string
}

func newUnsafePathFixture(t *testing.T) unsafePathFixture {
	t.Helper()
	root := t.TempDir()
	outside := t.TempDir()
	sibling := t.TempDir()
	inside := filepath.Join(root, "input.jsonl")
	writeTestFile(t, inside, validInput())
	target := filepath.Join(outside, "real.jsonl")
	writeTestFile(t, target, validInput())
	link := filepath.Join(outside, "link.jsonl")
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("symlink source: %v", err)
	}
	existing := filepath.Join(outside, "exists")
	makeTestDir(t, existing, 0o700)
	makeTestDir(t, filepath.Join(sibling, ".git"), 0o755)
	siblingSource := filepath.Join(sibling, "input.jsonl")
	writeTestFile(t, siblingSource, validInput())
	return unsafePathFixture{
		root:          root,
		inside:        inside,
		target:        target,
		link:          link,
		existing:      existing,
		siblingSource: siblingSource,
		siblingOut:    filepath.Join(sibling, "out"),
		outside:       outside,
	}
}

func TestPrivateReplayInput(t *testing.T) {
	f := newUnsafePathFixture(t)
	out := filepath.Join(f.outside, "out")
	if _, err := validatePaths(f.root, f.target, out); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(f.target, 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := validatePaths(f.root, f.target, out); err == nil {
		t.Fatal("accepted a group-readable transcript")
	}
}

func TestValidatePathsRejectsUnsafePaths(t *testing.T) {
	f := newUnsafePathFixture(t)
	cases := []struct {
		name   string
		source string
		out    string
	}{
		{name: "source inside checkout", source: f.inside, out: filepath.Join(f.outside, "out-inside-source")},
		{name: "relative source", source: "relative.jsonl", out: filepath.Join(f.outside, "out-relative-source")},
		{name: "symlink source", source: f.link, out: filepath.Join(f.outside, "out-symlink-source")},
		{name: "output inside checkout", source: f.target, out: filepath.Join(f.root, "out")},
		{name: "existing output", source: f.target, out: f.existing},
		{name: "output inside sibling worktree", source: f.target, out: f.siblingOut},
		{name: "source inside sibling worktree", source: f.siblingSource, out: filepath.Join(f.outside, "out-sibling-source")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := validatePaths(f.root, tc.source, tc.out); err == nil {
				t.Errorf("validatePaths(%s) succeeded, want error", tc.name)
			}
		})
	}
}

func TestValidatePathsResolvesSymlinkedOutputParentBeforeReplacement(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	realParent := filepath.Join(outside, "real-parent")
	makeTestDir(t, realParent, 0o755)
	source := filepath.Join(realParent, "input.jsonl")
	writeTestFile(t, source, validInput())
	linkParent := filepath.Join(outside, "link-parent")
	makeSymlink(t, realParent, linkParent)
	redirectedParent := filepath.Join(outside, "redirected-parent")
	makeTestDir(t, redirectedParent, 0o755)

	paths, err := validatePaths(root, source, filepath.Join(linkParent, "output"))
	if err != nil {
		t.Fatalf("validatePaths: %v", err)
	}
	if paths.source != resolveSymlinks(t, source) {
		t.Fatalf("paths.source = %s, want %s", paths.source, resolveSymlinks(t, source))
	}
	wantOut := filepath.Join(resolveSymlinks(t, realParent), "output")
	if paths.out != wantOut {
		t.Fatalf("paths.out = %s, want %s", paths.out, wantOut)
	}
	assertPathAbsent(t, paths.out)
	if err := os.Remove(linkParent); err != nil {
		t.Fatalf("remove %s: %v", linkParent, err)
	}
	makeSymlink(t, redirectedParent, linkParent)
	if resolveSymlinks(t, linkParent) != resolveSymlinks(t, redirectedParent) {
		t.Fatalf("resolveSymlinks(linkParent) = %s, want %s", resolveSymlinks(t, linkParent), resolveSymlinks(t, redirectedParent))
	}
	if filepath.Dir(paths.out) != resolveSymlinks(t, realParent) {
		t.Errorf("filepath.Dir(paths.out) = %s, want %s", filepath.Dir(paths.out), resolveSymlinks(t, realParent))
	}
	if filepath.Join(resolveSymlinks(t, linkParent), "output") == paths.out {
		t.Errorf("paths.out = %s, want it to differ from output under redirected linkParent %s", paths.out, resolveSymlinks(t, linkParent))
	}
}

func TestResolveOutputPathTrimsOnlyTrailingSeparators(t *testing.T) {
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	source := filepath.Join(parent, "input")
	out := filepath.Join(parent, "output")
	for _, suffix := range []string{"/", string(os.PathSeparator), "/" + string(os.PathSeparator)} {
		got, resolveErr := resolveOutputPath(root, source, out+suffix)
		if resolveErr != nil || got != out {
			t.Errorf("output %q resolved to %q, want %q: %v", out+suffix, got, out, resolveErr)
		}
	}
	if os.PathSeparator == '/' {
		literal := out + `\`
		got, resolveErr := resolveOutputPath(root, source, literal)
		if resolveErr != nil || got != literal {
			t.Errorf("output %q resolved to %q: %v", literal, got, resolveErr)
		}
	}
}

func TestValidatePathsTraversesSymlinkBeforeParent(t *testing.T) {
	decoy, intended := t.TempDir(), t.TempDir()
	batch := filepath.Join(intended, "batch")
	makeTestDir(t, batch, 0o700)
	link := filepath.Join(decoy, "link")
	makeSymlink(t, batch, link)
	writeTestFile(t, filepath.Join(decoy, "input"), []byte("decoy"))
	writeTestFile(t, filepath.Join(intended, "input"), validInput())
	parent := link + "/.."
	paths, err := validatePaths(t.TempDir(), parent+"/input", parent+"/output")
	if err != nil {
		t.Fatal(err)
	}
	data, err := readInputOnce(paths.source)
	if err != nil || !bytes.Equal(data, validInput()) {
		t.Errorf("read wrong transcript from %s: %v", paths.source, err)
	}
	writeTestFile(t, paths.out, []byte("baseline"))
	assertPathAbsent(t, filepath.Join(decoy, "output"))
	got, err := os.ReadFile(filepath.Join(intended, "output"))
	if err != nil || string(got) != "baseline" {
		t.Errorf("missing baseline in intended directory: %v", err)
	}
	if _, err := validatePaths(parent, filepath.Join(intended, "input"), filepath.Join(t.TempDir(), "out")); err == nil {
		t.Error("accepted input inside resolved checkout")
	}
}

func TestMeasuredShardPlan(t *testing.T) {
	p := threadPlan{}
	for i := range 201 {
		p.answers = append(p.answers, 2*i+1)
	}
	cost := laneCost{launch: 10355200 * time.Microsecond, prefix: 42110 * time.Microsecond, capture: 1070347 * time.Microsecond, calibrated: true, prefixKnown: true}
	if live := cost.window(shard{Mode: "live", answerRange: answerRange{1, len(p.answers)}}); live != (answerRange{1, 201}) {
		t.Fatalf("live range %v", live)
	}
	counts := [2]map[int]int{{}, {}}
	for i := range 402 {
		counts[0][i], counts[1][i] = 1, 1
	}
	counts[1][401] = 2
	var windows []answerRange
	for first := 1; first <= len(p.answers); {
		r := p.entryWindow(p.itemWindow(cost.window(shard{Mode: "resumed", answerRange: answerRange{first, len(p.answers)}})), counts)
		if r.Last < first {
			t.Fatal("unexpected gap")
		}
		windows = append(windows, r)
		first = r.Last + 1
	}
	if !slices.Equal(windows, []answerRange{{1, 100}, {101, 200}, {201, 201}}) {
		t.Fatalf("resumed ranges %v", windows)
	}
	counts[1][2] = 998
	if r := p.entryWindow(answerRange{1, 2}, counts); r.Last != 1 {
		t.Fatalf("ignored intervening user entries at second width: %v", r)
	}
}

func TestDeadlineRecorder(t *testing.T) {
	if os.Getenv("BASELINE_DEADLINE_TEST") != "yes" {
		return
	}
	postStamp := os.Getenv(envSource) == "post-stamp"
	if postStamp {
		recordChildEvent(t, "started")
	}
	if os.Getenv(envSource) == "reserve" {
		epoch, err := strconv.ParseInt(os.Getenv("DALGONA_REPLAY_EPOCH_NS"), 10, 64)
		if err != nil || os.Getenv("DALGONA_REPLAY_DEADLINE_NS") != strconv.FormatInt(epoch+int64(479200*time.Millisecond), 10) {
			t.Fatal("missing shutdown reserve")
		}
	}
	var first, last int
	if _, err := fmt.Sscanf(os.Getenv("DALGONA_REPLAY_RANGE"), "%d-%d", &first, &last); err != nil {
		t.Fatal(err)
	}
	records, stats := deadlineOutput(t, first, last)
	if err := os.WriteFile(os.Getenv(envOutput), records, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(os.Getenv("DALGONA_REPLAY_STATS"), stats, 0o600); err != nil {
		t.Fatal(err)
	}
	if postStamp {
		recordChildEvent(t, "stamped")
		t.Fail()
	}
}

func recordChildEvent(t *testing.T, event string) {
	t.Helper()
	f, err := os.OpenFile("child-events", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = fmt.Fprintln(f, event)
	if closeErr := f.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func deadlineOutput(t *testing.T, first, last int) ([]byte, []byte) {
	t.Helper()
	var stats, records bytes.Buffer
	epoch, err := strconv.ParseInt(os.Getenv("DALGONA_REPLAY_EPOCH_NS"), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	launch := start.UnixNano() - epoch
	fmt.Fprintf(&stats, `{"kind":"launch","launch_ns":%d}`+"\n", launch)
	prefix := time.Since(start)
	if lane := os.Getenv("DALGONA_REPLAY_LANE"); lane != "live" {
		return terminalSingletonOutput(t, &stats, answerRange{first, last}, stamp{Lane: lane, Launch: time.Duration(launch), Elapsed: prefix})
	}
	for i := first; i <= last; i++ {
		if first == 1 && i == 324 || os.Getenv(envSource) == "blocked" {
			fmt.Fprintf(&stats, `{"kind":"gap","answer":%d,"lane":"live","width":0,"reason":"deadline"}`+"\n", i)
			t.Fail()
			break
		}
		elapsed := time.Since(start)
		fmt.Fprintf(&stats, `{"kind":"capture","answer":%d,"lane":"live","width":0,"elapsed_ns":%d,"prefix_ns":%d,"launch_ns":%d,"feeds":%d}`+"\n", i, elapsed, prefix, launch, i)
		r := outputRecord{ID: "2", Mode: "live", Index: i - 1, Notes: []string{noIncrement}, View: jsontext.Value(`{"nodes":[]}`)}
		if i > 1 {
			r.Notes = append(r.Notes, "target turn streamed live; earlier turns streamed live")
		}
		if err := writeRecord(&records, r); err != nil {
			t.Fatal(err)
		}
	}
	return records.Bytes(), stats.Bytes()
}

func TestWatchdogExpiryUsesReadyCompletionWall(t *testing.T) {
	w := watchdog{start: time.Now().Add(-time.Minute), budget: time.Second}
	stamps := []stamp{{Elapsed: 700 * time.Millisecond}}
	for _, tc := range []struct {
		wall    time.Duration
		failed  bool
		over    bool
		want    int
		reserve time.Duration
	}{
		{time.Second, false, false, 1, 200 * time.Millisecond},
		{time.Second + 1, false, true, 0, 0},
		{900 * time.Millisecond, true, false, 0, 0},
	} {
		a := attempt{shard: shard{2, "native", "live", answerRange{7, 7}}, launch: 100 * time.Millisecond}
		done := make(chan completion, 1)
		done <- completion{wall: tc.wall, failed: tc.failed}
		w.stop(done, func() error {
			t.Fatal("cancelled a reaped child")
			return nil
		}, &a)
		n, err := a.accepted(stamps)
		var rec recorder
		rec.observeShutdown(a, stamps)
		if err != nil || n != tc.want || rec.shutdown != tc.reserve || a.wall != tc.wall || a.over != tc.over || a.failed != (tc.failed || tc.over) {
			t.Errorf("completion %+v: wall %v failed %t over %t accepted %d reserve %v: %v", tc, a.wall, a.failed, a.over, n, rec.shutdown, err)
		}
	}
}

func TestMeasuredShutdownReserve(t *testing.T) {
	t.Setenv("BASELINE_DEADLINE_TEST", "yes")
	dir := t.TempDir()
	rec := recorder{root: dir, workDir: dir, args: []string{os.Args[0], "-test.run=^TestDeadlineRecorder$"}}
	rec.observeShutdown(attempt{wall: 12800 * time.Millisecond, launch: 2 * time.Second}, []stamp{{Elapsed: time.Second}, {Elapsed: 10 * time.Second}})
	rec.observeShutdown(attempt{wall: 4 * time.Second, launch: time.Second, failed: true}, []stamp{{Elapsed: time.Second}})
	rec.observeShutdown(attempt{wall: 2100 * time.Millisecond, launch: time.Second}, []stamp{{Elapsed: time.Second}})
	s := shard{2, "native", "live", answerRange{1, 1}}
	a, err := rec.run(t.Context(), threadPlan{source: "reserve"}, s, wallCap(s.Client, 0))
	if err != nil || a.failed {
		t.Fatalf("reserved capture failed: %v, %v", a.failed, err)
	}
}

func terminalSingletonOutput(t *testing.T, stats *bytes.Buffer, window answerRange, timing stamp) ([]byte, []byte) {
	t.Helper()
	first, last, lane := window.First, window.Last, timing.Lane
	if first != last {
		t.Fatalf("expected one answer, got %d-%d", first, last)
	}
	var records bytes.Buffer
	kind, feeds := "sizing", 1
	if lane == "resumed" {
		kind, feeds = "capture", last
		r := outputRecord{ID: "2", Mode: lane, Index: last - 1, Copy: "answer", View: jsontext.Value(`{"rows100":["answer"],"rows60":["answer"]}`)}
		if err := writeRecord(&records, r); err != nil {
			t.Fatal(err)
		}
	}
	for _, width := range []int{100, 60} {
		fmt.Fprintf(stats, `{"kind":"%s","answer":%d,"lane":"%s","width":%d,"elapsed_ns":%d,"prefix_ns":0,"launch_ns":%d,"feeds":%d,"entries":{"%d":1},"dropped":{"%d":0}}`+"\n",
			kind, last, lane, width, timing.Elapsed, timing.Launch, feeds, last-1, last-1)
	}
	return records.Bytes(), stats.Bytes()
}

func TestCaptureLaneMeasuresPessimisticTerminalResume(t *testing.T) {
	t.Setenv("BASELINE_DEADLINE_TEST", "yes")
	dir := t.TempDir()
	file, err := os.CreateTemp(dir, "ledger")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	cost := laneCost{launch: 10 * time.Second, prefix: 3 * time.Second, capture: time.Second, calibrated: true, prefixKnown: true}
	rec := recorder{root: dir, workDir: dir, args: []string{os.Args[0], "-test.run=^TestDeadlineRecorder$"}, ledger: file, costs: map[string]laneCost{"resumed": cost}}
	p := threadPlan{answers: make([]int, 158), turns: make([]turnInput, 158)}
	for i := range p.answers {
		p.answers[i] = i
		p.turns[i] = turnInput{Role: "assistant", Text: "answer"}
	}
	s := shard{2, "terminal", "resumed", answerRange{158, 158}}
	if err = rec.captureLane(t.Context(), p, s); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := decodeLedger(bytes.TrimSpace(raw))
	if !ok || entry.Shard != s || entry.Record.Index != 157 || entry.Record.Copy != "answer" {
		t.Fatalf("missing resumed answer 158: %s", raw)
	}
}

func TestDeadlineReplansNativeLive(t *testing.T) {
	t.Setenv("BASELINE_DEADLINE_TEST", "yes")
	dir := t.TempDir()
	file, err := os.CreateTemp(dir, "ledger")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var cost laneCost
	cost.observe(shard{Thread: 1, Mode: "live"}, []stamp{{Feeds: 1, Elapsed: 500 * time.Millisecond}})
	rec := recorder{root: dir, workDir: dir, args: []string{os.Args[0], "-test.run=^TestDeadlineRecorder$"}, ledger: file, costs: map[string]laneCost{"live": cost}}
	p := threadPlan{answers: make([]int, 643), turns: make([]turnInput, 643)}
	for i := range p.answers {
		p.answers[i] = i
	}
	s := shard{2, "native", "live", answerRange{1, 643}}
	if err := rec.captureLane(t.Context(), p, s); err != nil {
		t.Fatal(err)
	}
	checkDeadlineLedger(t, file)
	if !rec.costs["live"].prefixKnown {
		t.Fatalf("live cost: %+v", rec.costs["live"])
	}
	p.source = "blocked"
	s.answerRange = answerRange{324, 324}
	if err := rec.captureLane(t.Context(), p, s); err == nil || !strings.Contains(err.Error(), "answer 324 native live width 0: deadline") {
		t.Fatalf("singleton deadline: %v", err)
	}
}

func TestCaptureLaneRejectsFailedSingletonAfterFinalStamp(t *testing.T) {
	t.Setenv("BASELINE_DEADLINE_TEST", "yes")
	dir := t.TempDir()
	file, err := os.CreateTemp(dir, "ledger")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	rec := recorder{root: dir, workDir: dir, args: []string{os.Args[0], "-test.run=^TestDeadlineRecorder$"}, ledger: file, costs: make(map[string]laneCost)}
	p := threadPlan{source: "post-stamp", answers: []int{0, 1, 2, 3, 4, 5, 6}, turns: make([]turnInput, 7)}
	s := shard{2, "native", "live", answerRange{7, 7}}
	err = rec.captureLane(t.Context(), p, s)
	if err == nil || err.Error() != "gap thread 2 answer 7 native live width 0: delivery" {
		t.Fatalf("post-stamp failure: %v", err)
	}
	events, err := os.ReadFile(filepath.Join(dir, "child-events"))
	if err != nil || string(events) != "started\nstamped\n" {
		t.Fatalf("want one completed child, got %q: %v", events, err)
	}
	if !rec.costs["live"].calibrated {
		t.Fatal("missing completed capture stamp")
	}
	info, err := file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != 0 {
		t.Fatalf("failed singleton committed %d ledger bytes", info.Size())
	}
}

func TestNativeDeadlineCostReplanning(t *testing.T) {
	s := shard{2, "native", "live", answerRange{1, 643}}
	var cost laneCost
	cost.observe(s, []stamp{{Feeds: 1, Launch: time.Second, Elapsed: 1480 * time.Millisecond}})
	if got := cost.nextWindow(s); got != (answerRange{1, 323}) {
		t.Fatalf("capture window %v, want 1..323", got)
	}
	s.First = 324
	if got := cost.nextWindow(s); got != (answerRange{324, 324}) {
		t.Fatalf("prefix calibration %v, want 324..324", got)
	}
	cost.observe(s, []stamp{{Feeds: 324, Launch: time.Second, Prefix: 3230 * time.Millisecond, Elapsed: 4710 * time.Millisecond}})
	s.First++
	if got := cost.nextWindow(s); got != (answerRange{325, 643}) || cost.prefix != 10*time.Millisecond {
		t.Fatalf("measured window %v with prefix %v", got, cost.prefix)
	}
}

func TestWebLaunchBoundsBothLanes(t *testing.T) {
	dir := t.TempDir()
	rec := recorder{root: dir, workDir: dir, args: []string{os.Args[0], "-test.run=^TestDeadlineRecorder$"}, shutdown: 480 * time.Second}
	rec.costs = map[string]laneCost{"live": {launch: 120 * time.Second, capture: time.Second, calibrated: true, prefixKnown: true}}
	s := shard{2, "web", "resumed", answerRange{3, 12}}
	if err := rec.captureLane(t.Context(), threadPlan{}, s); err == nil || err.Error() != s.gap().Error() {
		t.Fatalf("first resumed process exceeded 480s cap: %v", err)
	}
	rec.costs["resumed"] = laneCost{launch: time.Second, capture: 40 * time.Second, prefix: 10 * time.Second, calibrated: true, prefixKnown: true}
	if got := rec.plannedCost(s).nextWindow(s); got != (answerRange{3, 11}) {
		t.Fatalf("resumed window %v, want 3..11", got)
	}
	rec.costs["resumed"] = laneCost{launch: 220 * time.Second}
	s = shard{3, "web", "live", answerRange{1, 500}}
	if got := rec.plannedCost(s).nextWindow(s); got != (answerRange{1, 280}) {
		t.Fatalf("live window %v, want 1..280", got)
	}
}

func checkDeadlineLedger(t *testing.T, file *os.File) {
	t.Helper()
	if _, err := file.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(file)
	for i := 1; i <= 643; i++ {
		entry, err := readLedger(reader)
		if err != nil || entry.Record.Index != i-1 {
			t.Fatalf("answer %d: shard %v index %d: %v", i, entry.Shard, entry.Record.Index, err)
		}
		if i == 1 && entry.Shard.Last != 643 || i == 324 && entry.Shard.First != 324 {
			t.Fatalf("answer %d: shard %v index %d: %v", i, entry.Shard, entry.Record.Index, err)
		}
	}
}

func TestWebLivePrefixCalibrationAfterFastWindow(t *testing.T) {
	first := shard{11, "web", "live", answerRange{1, 330}}
	stamps := make([]stamp, first.Last)
	for i := range stamps {
		stamps[i] = stamp{Feeds: i + 1, Launch: 330 * time.Millisecond, Elapsed: 2*time.Second + time.Duration(i)*45*time.Second/329}
	}
	var cost laneCost
	cost.observe(first, stamps)
	next := shard{11, "web", "live", answerRange{331, 1065}}
	if got := cost.nextWindow(next); got != (answerRange{331, 331}) {
		t.Fatalf("prefix calibration window %v, want 331..331", got)
	}
	cost.observe(next, []stamp{{Feeds: 331, Launch: 330 * time.Millisecond, Prefix: 3300 * time.Millisecond, Elapsed: 3500 * time.Millisecond}})
	next.First++
	if got := cost.nextWindow(next); got != (answerRange{332, 617}) {
		t.Fatalf("measured window %v, want 332..617", got)
	}
}

func TestLiveWindowAfter372Captures(t *testing.T) {
	first := shard{11, "web", "live", answerRange{1, 372}}
	stamps := make([]stamp, first.Last)
	for i := range stamps {
		stamps[i] = stamp{Feeds: i + 1, Launch: 10 * time.Second, Elapsed: 1500*time.Millisecond + time.Duration(i)*193*time.Millisecond}
	}
	stamps[len(stamps)-1].Elapsed = 73250 * time.Millisecond
	var cost laneCost
	cost.observe(first, stamps)
	next := shard{11, "web", "live", answerRange{373, 1065}}
	if got := cost.window(next); got != (answerRange{373, 372}) {
		t.Errorf("unmeasured prefix left window %v, want no fit", got)
	}
	cost.observe(shard{11, "web", "live", answerRange{373, 373}}, []stamp{{Feeds: 373, Launch: 10 * time.Second, Prefix: 3720 * time.Millisecond, Elapsed: 4 * time.Second}})
	if got := cost.window(next); got != (answerRange{373, 741}) {
		t.Errorf("measured prefix left window %v, want 373..741", got)
	}
}

func TestLivePrefixGrowthWithinThread(t *testing.T) {
	var cost laneCost
	for _, sample := range []struct {
		feeds  int
		prefix time.Duration
	}{{101, 5 * time.Second}, {401, 80 * time.Second}} {
		s := shard{2, "native", "live", answerRange{sample.feeds, sample.feeds}}
		cost.observe(s, []stamp{{Feeds: sample.feeds, Prefix: sample.prefix, Elapsed: sample.prefix + 5*time.Second}})
	}
	next := shard{2, "native", "live", answerRange{501, 643}}
	if got := cost.window(next); got != (answerRange{501, 575}) {
		t.Errorf("growing prefix window %v, want 501..575", got)
	}
	next.Thread++
	if got := cost.window(next); got != (answerRange{501, 576}) {
		t.Errorf("cross-thread prefix window %v, want 501..576", got)
	}
}

func TestLivePrefixSpikeAllowsMeasuredSingleton(t *testing.T) {
	var cost laneCost
	for i, prefix := range []time.Duration{time.Second, 10 * time.Second} {
		first := 120 + i
		s := shard{2, "native", "live", answerRange{first, first}}
		cost.observe(s, []stamp{{Feeds: first, Launch: 100 * time.Millisecond, Prefix: prefix, Elapsed: prefix + 4*time.Second}})
	}
	next := shard{2, "native", "live", answerRange{240, 643}}
	if got := cost.nextWindow(next); got != (answerRange{240, 240}) {
		t.Fatalf("prefix spike window %v, want calibration at answer 240", got)
	}
}

func TestNativeDeadlineAt419(t *testing.T) {
	a := attempt{
		shard:  shard{2, "native", "live", answerRange{1, 643}},
		failed: true,
	}
	raw := []byte("{\"kind\":\"launch\",\"launch_ns\":100000000}\n{\"kind\":\"gap\",\"answer\":419,\"lane\":\"live\",\"width\":0,\"reason\":\"deadline\"}\n")
	stamps := make([]stamp, 418)
	for _, tc := range []struct {
		wall time.Duration
		want int
	}{{479200 * time.Millisecond, 418}, {481 * time.Second, 0}} {
		a.wall = tc.wall
		a.launch = -1
		if err := a.parseStats(raw); err != nil {
			t.Fatal(err)
		}
		if n, err := a.accepted(stamps); err != nil || n != tc.want {
			t.Fatalf("wall %v: accepted %d, want %d: %v", tc.wall, n, tc.want, err)
		}
	}
}

func TestShardTimeIncludesLivePrefix(t *testing.T) {
	cost := laneCost{launch: 450 * time.Second, prefix: 2 * time.Second, capture: 5 * time.Second, calibrated: true, prefixKnown: true}
	for _, want := range []answerRange{{1, 6}, {7, 9}, {10, 11}, {12, 12}, {13, 13}, {14, 13}} {
		if got := cost.window(shard{Mode: "live", answerRange: answerRange{want.First, 15}}); got != want {
			t.Fatalf("range %v, want %v", got, want)
		}
	}
}

func TestCorpusShardFloor(t *testing.T) {
	sizes := []int{37, 71, 125, 142, 152, 547, 643, 1065}
	for i := range 24 {
		sizes = append(sizes, 9+min(1, 15/(i+1)))
	}
	total, windows := 0, 0
	for _, n := range sizes {
		p := threadPlan{answers: make([]int, n)}
		for i := range n {
			p.answers[i] = i
		}
		for first := 1; first <= n; {
			r := p.itemWindow(answerRange{first, n})
			if r.First != first || r.Last != min(n, first+199) {
				t.Fatalf("incorrect item window %v", r)
			}
			total += r.Last - r.First + 1
			windows++
			first = r.Last + 1
		}
	}
	if windows != 42 || total*6 != 18078 {
		t.Fatalf("windows %d, records %d", windows, total*6)
	}
}

func syntheticEntries(p threadPlan) []ledgerEntry {
	var entries []ledgerEntry
	for _, mode := range []string{"live", "resumed"} {
		notes := []string{noCopy}
		if mode == "live" {
			notes = append(notes, noIncrement)
		}
		for _, index := range p.answers {
			entries = append(entries, ledgerEntry{
				WallSeconds: 1, Shard: shard{1, "terminal", mode, answerRange{1, 2}},
				Record: outputRecord{ID: "1", Mode: mode, Index: index, Notes: notes, View: jsontext.Value(`{"rows100":[],"rows60":[]}`)},
			})
		}
	}
	return entries
}

func TestRawLedgerShape(t *testing.T) {
	p := []threadPlan{{id: "private", answers: []int{0, 1}, turns: make([]turnInput, 2)}}
	expected := []assistantRef{{ID: "private"}, {ID: "private", Index: 1}}
	var ledger bytes.Buffer
	for _, e := range syntheticEntries(p[0]) {
		if err := writeLedger(&ledger, e); err != nil {
			t.Fatal(err)
		}

	}
	raw := ledger.String()
	if _, err := reconcile(strings.NewReader(raw), "terminal", p, expected); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]string{
		"missing links": strings.Replace(raw, `"links":[],`, "", 1),
		"missing index": strings.Replace(raw, `"index":0,`, "", 1),
		"unknown":       strings.Replace(raw, `"links":`, `"extra":1,"links":`, 1),
		"null":          strings.Replace(raw, `"links":[]`, `"links":null`, 1),
		"blank":         "\n" + raw,
		"truncated":     strings.TrimSuffix(raw, "\n"),
	} {
		if _, err := reconcile(strings.NewReader(bad), "terminal", p, expected); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestStatsGapSalvagesOnlyCompleteGroups(t *testing.T) {
	a := attempt{shard: shard{1, "terminal", "live", answerRange{1, 2}}, wall: 32, failed: true, launch: 2}
	a.stats = []byte(`{"kind":"capture","answer":1,"lane":"live","width":100,"elapsed_ns":20,"prefix_ns":5,"launch_ns":2,"feeds":1}
{"kind":"capture","answer":1,"lane":"live","width":60,"elapsed_ns":20,"prefix_ns":5,"launch_ns":2,"feeds":1}
{"kind":"capture","answer":2,"lane":"live","width":100,"elapsed_ns":30,"prefix_ns":5,"launch_ns":2,"feeds":2}
{"kind":"gap","answer":2,"lane":"live","width":60,"reason":"stats"}
`)
	if err := a.parseGap(); err != nil {
		t.Fatal(err)
	}
	stamps, err := a.captureStamps(2, threadPlan{})
	if err != nil || len(stamps) != 1 || stamps[0].Answer != 1 {
		t.Fatalf("salvaged %v: %v", stamps, err)
	}
	a.gapInfo.Answer = 1
	if _, err := a.captureStamps(2, threadPlan{}); err == nil {
		t.Fatal("accepted gap for completed answer")
	}
}

func TestReconcileLedger(t *testing.T) {
	p := []threadPlan{{id: "private", answers: []int{1, 3}, turns: make([]turnInput, 4)}}
	expected := []assistantRef{{ID: "private", Index: 1}, {ID: "private", Index: 3}}
	entries := syntheticEntries(p[0])
	got, err := reconcileSynthetic(t, entries, p, expected)
	if err != nil || len(got) != 4 || got[0].ID != "private" || got[3].Index != 3 {
		t.Fatalf("valid ledger %v: %v", got, err)
	}
	for _, i := range []int{0, 2} {
		bad := slices.Clone(entries)
		bad[i].Record.Notes = bad[i].Record.Notes[1:]
		if _, err := reconcileSynthetic(t, bad, p, expected); err == nil {
			t.Errorf("accepted empty %s answer without copy note", bad[i].Record.Mode)
		}
	}
	badRange := slices.Clone(entries)
	badRange[0].Shard.First = 2
	for name, bad := range map[string][]ledgerEntry{
		"missing":      entries[1:],
		"duplicate":    append(slices.Clone(entries), entries[0]),
		"out-of-range": badRange,
	} {
		if _, err := reconcileSynthetic(t, bad, p, expected); err == nil || strings.Contains(err.Error(), "private") {
			t.Errorf("%s: expected safe rejection, got %v", name, err)
		}
	}
}

func reconcileSynthetic(t *testing.T, entries []ledgerEntry, p []threadPlan, expected []assistantRef) ([]outputRecord, error) {
	t.Helper()
	var ledger bytes.Buffer
	for _, e := range entries {
		if err := writeLedger(&ledger, e); err != nil {
			t.Fatal(err)
		}

	}
	return reconcile(&ledger, "terminal", p, expected)
}

func TestWebDistinctRowComparisons(t *testing.T) {
	first := jsontext.Value(`{"text":"one","html":"<a>one</a>","elements":["a"],"roles":["link"]}`)
	second := jsontext.Value(`{"text":"two","html":"<a>two</a>","elements":["a"],"roles":["link"]}`)
	for _, mode := range []string{"live", "resumed"} {
		want := outputRecord{Index: 1, Mode: mode, Copy: "[two](https://two.test)", View: second, Links: []string{"https://two.test"}}
		for _, tc := range []struct {
			view          jsontext.Value
			links, fields []string
		}{
			{first, want.Links, []string{"view.html", "view.text"}},
			{second, []string{"https://one.test"}, []string{"links"}},
			{second, []string{"https://one.test", "https://two.test"}, []string{"links"}},
		} {
			got := want
			got.View, got.Links = tc.view, tc.links
			if fields := differentFields("web", want, got); !slices.Equal(fields, tc.fields) {
				t.Errorf("%s wrong-row differences %v, want %v", mode, fields, tc.fields)
			}
		}
	}
}

func TestComparisonClockScope(t *testing.T) {
	a := outputRecord{Mode: "live", View: jsontext.Value(`{"live_tail":"▪ Working 2s\n\n▪ Working   37 ms  \n"}`)}
	b := outputRecord{Mode: "live", View: jsontext.Value(`{"live_tail":"▪ Working 2s\n\n▪ Working 1h 09m  \n"}`)}
	if fields := differentFields("terminal", a, b); len(fields) != 0 {
		t.Fatalf("elapsed time differed: %v", fields)
	}
	if !bytes.Contains(a.View, []byte("37 ms")) || len(differentFields("web", a, b)) == 0 {
		t.Fatal("mask escaped terminal live comparison")
	}
	b.View = jsontext.Value(`{"live_tail":"▪ Working 3s\n\n▪ Working   37 ms  \n"}`)
	if !slices.Equal(differentFields("terminal", a, b), []string{"view.live_tail"}) {
		t.Fatal("masked text outside status row")
	}
}

func TestCaptureWallBounds(t *testing.T) {
	a := attempt{shard: shard{1, "native", "live", answerRange{1, 2}}, failed: true, launch: 2}
	a.stats = []byte(`{"kind":"capture","answer":1,"lane":"live","width":0,"elapsed_ns":1000020,"prefix_ns":5,"launch_ns":2,"feeds":1}` + "\n")
	for _, tc := range []struct {
		client string
		wall   time.Duration
		valid  bool
	}{
		{"native", 1000022, true},
		{"native", 1000021, false},
		{"web", 22, true},
		{"web", 21, false},
		{"web", 0, false},
		{"web", 1<<63 - 1, true},
	} {
		a.Client, a.wall = tc.client, tc.wall
		stamps, err := a.captureStamps(1, threadPlan{})
		if (err == nil) != tc.valid || tc.valid && len(stamps) != 1 {
			t.Errorf("%s wall %v: stamps %v, error %v", tc.client, tc.wall, stamps, err)
		}
	}
}

func TestSizingWallBounds(t *testing.T) {
	p := threadPlan{answers: []int{0}}
	a := attempt{shard: shard{1, "terminal", "measure", answerRange{1, 1}}, launch: 2, wall: 22, output: []byte{}}
	a.stats = []byte(`{"kind":"sizing","answer":1,"lane":"measure","width":100,"elapsed_ns":19,"prefix_ns":0,"launch_ns":2,"feeds":1,"entries":{"0":1},"dropped":{"0":0}}
{"kind":"sizing","answer":1,"lane":"measure","width":60,"elapsed_ns":20,"prefix_ns":0,"launch_ns":2,"feeds":1,"entries":{"0":1},"dropped":{"0":0}}
`)
	if got, err := a.measured(p); err != nil || got != a.answerRange {
		t.Fatalf("valid sizing %v: %v", got, err)
	}
	a.wall--
	if _, err := a.measured(p); err == nil {
		t.Fatal("accepted second width beyond process wall")
	}
}

func TestLiveStats(t *testing.T) {
	a := attempt{shard: shard{1, "terminal", "live", answerRange{2, 3}}, wall: 3*time.Second + 20, launch: -1}
	raw := []byte(`{"kind":"launch","launch_ns":3000000000}
{"kind":"capture","answer":2,"lane":"live","width":100,"elapsed_ns":20,"prefix_ns":5,"launch_ns":3000000000,"feeds":2}
{"kind":"capture","answer":2,"lane":"live","width":60,"elapsed_ns":20,"prefix_ns":5,"launch_ns":3000000000,"feeds":2}
`)
	if err := a.parseStats(raw); err != nil {
		t.Fatal(err)
	}
	stamps, err := a.captureStamps(1, threadPlan{})
	if err != nil || len(stamps) != 1 || stamps[0].Elapsed != 20 || a.launch != 3*time.Second {
		t.Fatalf("capture stamps %v: %v", stamps, err)
	}
	a.stats = bytes.Replace(a.stats, []byte(`"feeds":2`), []byte(`"feeds":1`), 1)
	if _, err := a.captureStamps(1, threadPlan{}); err == nil {
		t.Fatal("accepted missing live prefix")
	}
}

func TestResumedCountsAndSalvage(t *testing.T) {
	p := threadPlan{answers: []int{1, 3}}
	a := attempt{shard: shard{1, "terminal", "resumed", answerRange{1, 2}}, wall: 22, failed: true, launch: 2}
	a.counts = [2]map[int]int{{1: 1, 2: 1, 3: 2, 4: 1}, {1: 1, 2: 1, 3: 2, 4: 1}}
	a.stats = []byte(`{"kind":"capture","answer":1,"lane":"resumed","width":100,"elapsed_ns":20,"prefix_ns":5,"launch_ns":2,"feeds":2,"entries":{"1":1,"2":1,"3":2},"dropped":{"1":0,"2":0,"3":0}}
{"kind":"capture","answer":1,"lane":"resumed","width":60,"elapsed_ns":20,"prefix_ns":5,"launch_ns":2,"feeds":2,"entries":{"1":1,"2":1,"3":2},"dropped":{"1":0,"2":0,"3":0}}
`)
	stamps, err := a.captureStamps(1, p)
	if err != nil {
		t.Fatal(err)
	}
	if n, acceptErr := a.accepted(stamps); acceptErr != nil || n != 1 {
		t.Fatalf("complete prefix %d: %v", n, acceptErr)
	}
	a.counts[1][2] = 3
	stamps, err = a.captureStamps(1, p)
	if err != nil {
		t.Fatal(err)
	}
	if n, acceptErr := a.accepted(stamps); acceptErr != nil || n != 0 || a.gapInfo.Width != 60 {
		t.Fatalf("retention mismatch accepted %d: %v", n, acceptErr)
	}
}

func TestLaneCalibration(t *testing.T) {
	s := shard{1, "web", "resumed", answerRange{3, 10}}
	var cost laneCost
	if got := cost.window(s); got != (answerRange{3, 3}) {
		t.Fatalf("uncalibrated %v", got)
	}
	cost.observe(s, []stamp{{Feeds: 10, Launch: 120 * time.Second, Prefix: 100*time.Second + 1, Elapsed: 130*time.Second + 1}, {Feeds: 10, Elapsed: 170*time.Second + 1}})
	if cost.prefix != 10*time.Second+1 || cost.capture != 40*time.Second {
		t.Fatalf("calibration %v", cost)
	}
	if got := cost.window(s); got != (answerRange{3, 8}) {
		t.Fatalf("web range %v", got)
	}
}
