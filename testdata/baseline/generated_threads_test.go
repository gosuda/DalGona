package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

const (
	generatedSourceURL    = "https://huggingface.co/datasets/OpenAssistant/oasst2/resolve/179dd21fc55192153d94adb0e0ce8f69e222bf75/2023-11-05_oasst2_ready.trees.jsonl.gz"
	generatedSourceDigest = "7a886a16ccfc1173c4f00a6897523e3c95b2785a86ee44a18a98f4f2807ee29b"
)

type generatedThread struct {
	file    string
	answers int
	size    int
	digest  string
}

var generatedThreads = []generatedThread{
	{"gen-4.jsonl", 4, 893, "aed2042865d2a1b8f3841bea3d75e020212f22d556a488b802ce92935d2feef3"},
	{"gen-8.jsonl", 8, 1757, "cbc45530c3c3ce6c572167360d734058c273a4c9d3fc0739212c1625041a680a"},
	{"gen-16.jsonl", 16, 3516, "5cf66a9d6dc507dd9cd1bb4a8fac886d2877a4ba7d19d1225425d8e679f4dbee"},
	{"gen-51.jsonl", 51, 13502, "9330c89371e474913c7bf5ba0163583c3ce919ab97a6312e9f63f86ae4d0bacb"},
	{"gen-201.jsonl", 201, 48152, "92ac0c242ce99a6688c0763dec082c8f6749adff1347ce1dc0f5d27182f8e2b7"},
}

type oasstMessage struct {
	ID      string         `json:"message_id"`
	Text    string         `json:"text"`
	Lang    string         `json:"lang"`
	Deleted bool           `json:"deleted"`
	Passed  bool           `json:"review_result"`
	Replies []oasstMessage `json:"replies"`
}

type wordPool struct {
	words []string
	next  int
}

type wordPools map[string]*wordPool

func (p wordPools) add(m oasstMessage) {
	pool := p[m.Lang]
	if pool != nil && m.Passed && !m.Deleted {
		pool.words = append(pool.words, plainWords(m.Text)...)
	}
	for _, reply := range m.Replies {
		p.add(reply)
	}
}

func (p wordPools) rewind() {
	for _, pool := range p {
		pool.next = 0
	}
}

func plainWords(text string) []string {
	return slices.DeleteFunc(strings.Fields(text), func(word string) bool {
		return strings.ContainsAny(word, "\\\"`*_#|[]()<>{}&@~$=+") || strings.Contains(word, "://") || strings.IndexFunc(word, unprintable) >= 0
	})
}

func unprintable(r rune) bool { return !unicode.IsPrint(r) || r == utf8.RuneError }

func (p wordPools) take(lang string, size int) string {
	pool := p[lang]
	var b strings.Builder
	for b.Len() < size {
		b.WriteString(pool.words[pool.next%len(pool.words)])
		b.WriteByte(' ')
		pool.next++
	}
	text := b.String()[:size]
	for !utf8.ValidString(text) {
		text = text[:len(text)-1]
	}
	text = strings.TrimRight(text, " ")
	return text + strings.Repeat(".", size-len(text))
}

func readPools(path string) (wordPools, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(raw)); got != generatedSourceDigest {
		return nil, fmt.Errorf("source digest %s, want %s", got, generatedSourceDigest)
	}
	stream, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	pools := wordPools{"en": {}, "ko": {}, "zh": {}, "ja": {}}
	return pools, errors.Join(pools.read(bufio.NewReader(stream)), stream.Close())
}

func (p wordPools) read(r io.Reader) error {
	decoder := jsontext.NewDecoder(r)
	for {
		var tree struct {
			Prompt oasstMessage `json:"prompt"`
		}
		switch err := json.UnmarshalDecode(decoder, &tree); err {
		case nil:
			p.add(tree.Prompt)
		case io.EOF:
			return nil
		default:
			return err
		}
	}
}

type draft struct {
	lang   string
	before string
	after  string
	weight int
}

func answerDraft(i int) draft {
	link := fmt.Sprintf("https://example.com/p%d", i)
	switch i % 8 {
	case 0:
		return draft{"en", fmt.Sprintf("## Step %d\n\n", i), "\n\n- 하나\n- 둘", 2}
	case 1:
		return draft{"en", fmt.Sprintf("```go\nfunc f%d() {\n\tfor i := range %d {\n\t\tif i > 1 {\n\t\t\tlog(i)\n\t\t}\n\t}\n\tlog(\"", i, i+3), fmt.Sprintf("\")\n}\n```\n\n```mermaid\nflowchart LR\n  A%d --> B\n```", i), 3}
	case 2:
		return draft{"zh", fmt.Sprintf("| 키 | 값 |\n|---|---|\n| %d | 漢字 |\n\n[a](%s) [b](%s) ", i, link, link), "", 1}
	case 3:
		return draft{before: string(rune('가' + i))}
	case 4:
		return draft{"ko", fmt.Sprintf("```d2\na%d -> b\n```\n\n🚀 ", i), " ✅", 2}
	case 5:
		return draft{"en", fmt.Sprintf("```sh\nset -eu\ncd /srv/%d\nmake build\nmake test\necho ", i), "\n```", 3}
	case 6:
		return draft{"ja", fmt.Sprintf("[문서](%s): ", link), fmt.Sprintf("\n\n> [다시](%s)", link), 2}
	default:
		return draft{"ko", fmt.Sprintf("### 요약 %d 🎉\n\n1. ", i), "\n2. ｗｉｄｅ", 2}
	}
}

func emptyAnswer(answers int) int {
	if answers < 8 {
		return answers - 1
	}
	return 8*(answers/16) + 7
}

func threadDrafts(answers int) []draft {
	drafts := make([]draft, 0, 2*answers)
	for i := range answers {
		drafts = append(drafts, draft{lang: []string{"en", "ko"}[i%2], before: fmt.Sprintf("%d. ", i+1), weight: 1}, answerDraft(i))
	}
	drafts[2*emptyAnswer(answers)+1] = draft{}
	return drafts
}

type generatedTurn struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

func encodeThread(answers int, drafts []draft, fills []string) ([]byte, error) {
	turns := make([]generatedTurn, len(drafts))
	for i, d := range drafts {
		turns[i] = generatedTurn{[]string{"user", "assistant"}[i%2], d.before + fills[i] + d.after}
	}
	return encodeTurns(fmt.Sprintf("generated-%d", answers), turns)
}

func encodeTurns(id string, turns []generatedTurn) ([]byte, error) {
	raw, err := json.Marshal(struct {
		ID    string          `json:"id"`
		Turns []generatedTurn `json:"turns"`
	}{id, turns})
	return append(raw, '\n'), err
}

func (p wordPools) build(g generatedThread) ([]byte, error) {
	p.rewind()
	if g.file == generatedContent.file {
		return p.content()
	}
	return p.thread(g)
}

func generatedFiles() []generatedThread {
	return append(slices.Clone(generatedThreads), generatedContent)
}

func (p wordPools) fill(drafts []draft, spare int) []string {
	weights := 0
	for _, d := range drafts {
		weights += d.weight
	}
	fills := make([]string, len(drafts))
	used := 0
	for i, d := range drafts {
		if d.weight == 0 {
			continue
		}
		size := spare*(used+d.weight)/weights - spare*used/weights
		used += d.weight
		fills[i] = p.take(d.lang, size)
	}
	return fills
}

func (p wordPools) thread(g generatedThread) ([]byte, error) {
	drafts := threadDrafts(g.answers)
	skeleton, err := encodeThread(g.answers, drafts, make([]string, len(drafts)))
	if err != nil {
		return nil, err
	}
	if len(skeleton) > g.size {
		return nil, fmt.Errorf("%s skeleton needs %d of %d bytes", g.file, len(skeleton), g.size)
	}
	return encodeThread(g.answers, drafts, p.fill(drafts, g.size-len(skeleton)))
}

func generatedRaw(t *testing.T, g generatedThread) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("generated", g.file))
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(raw)); got != g.digest || len(raw) != g.size {
		t.Fatalf("%s is %d bytes with digest %s, want %d and %s", g.file, len(raw), got, g.size, g.digest)
	}
	return raw
}

func generatedStage(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, g := range generatedFiles() {
		if err := os.WriteFile(filepath.Join(dir, g.file), generatedRaw(t, g), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func generatedAnswers(t *testing.T, g generatedThread) []assistantRef {
	t.Helper()
	inputs, refs, err := parseTranscripts(generatedRaw(t, g))
	if err != nil || len(inputs) != 1 || len(inputs[0].Turns) != 2*g.answers || len(refs) != g.answers {
		t.Fatalf("%s: invalid shape: %v", g.file, err)
	}
	return refs
}

func TestGeneratedThreadShape(t *testing.T) {
	var all strings.Builder
	single := false
	for _, g := range generatedThreads {
		seen := map[string]bool{}
		for _, ref := range generatedAnswers(t, g) {
			if seen[ref.Text] {
				t.Errorf("%s: answer at %d repeats", g.file, ref.Index)
			}
			seen[ref.Text] = true
			single = single || utf8.RuneCountInString(ref.Text) == 1
			all.WriteString(ref.Text + "\n")
		}
		if !seen[""] {
			t.Errorf("%s: no empty answer", g.file)
		}
	}
	if !single {
		t.Error("generated set lacks a one-character answer")
	}
	for _, want := range []string{"## ", "\n- ", "|---|", "```go", "```d2", "```mermaid", "](https://", "漢字", "🚀", "ｗｉｄｅ", "\n\n"} {
		if !strings.Contains(all.String(), want) {
			t.Errorf("generated set lacks %q", want)
		}
	}
}

func TestGenerateReplayThreads(t *testing.T) {
	source := os.Getenv("DALGONA_GENERATE_SOURCE")
	if source == "" {
		t.Skipf("offline by default: download %s and set DALGONA_GENERATE_SOURCE to it", generatedSourceURL)
	}
	out := os.Getenv("DALGONA_GENERATE_OUTPUT")
	pools, err := readPools(source)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range generatedFiles() {
		raw, err := pools.build(g)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s bytes=%d sha256=%x", g.file, len(raw), sha256.Sum256(raw))
		if out == "" {
			if !bytes.Equal(raw, generatedRaw(t, g)) {
				t.Errorf("%s differs from the stored file", g.file)
			}
		} else if err := os.WriteFile(filepath.Join(out, g.file), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
