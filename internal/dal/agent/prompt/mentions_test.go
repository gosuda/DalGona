package prompt_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/prompt"
)

func TestMentionsAttachWorkspaceFile(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	writeTestFile(t, filepath.Join(cwd, "go.mod"), "module example.com/project")
	mentions := prompt.Mentions("explain @go.mod", cwd, nil)
	if len(mentions) != 1 {
		t.Fatalf("mention count = %d, want 1", len(mentions))
	}
	if mentions[0].Path != "go.mod" || mentions[0].Text != "module example.com/project" {
		t.Fatalf("mention = %#v", mentions[0])
	}
	if got := prompt.Mentions("mail@go.mod", cwd, nil); len(got) != 0 {
		t.Fatalf("email-like token produced mentions: %#v", got)
	}
}

func TestMentionsRejectOutsidePath(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	cwd := filepath.Join(base, "cwd")
	writeTestFile(t, filepath.Join(cwd, "inside.txt"), "inside")
	writeTestFile(t, filepath.Join(base, "outside.txt"), "outside")
	if got := prompt.Mentions("explain @inside.txt", cwd, nil); len(got) != 1 || got[0].Text != "inside" {
		t.Fatalf("inside control produced mentions: %#v", got)
	}
	if got := prompt.Mentions("explain @../outside.txt", cwd, nil); len(got) != 0 {
		t.Fatalf("outside path produced mentions: %#v", got)
	}
	absoluteOutside := filepath.Join(base, "outside.txt")
	if got := prompt.Mentions("explain @"+absoluteOutside, cwd, nil); len(got) != 0 {
		t.Fatalf("absolute outside path produced mentions: %#v", got)
	}
}

func TestMentionsRejectEscapingSymlink(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	cwd := filepath.Join(base, "cwd")
	writeTestFile(t, filepath.Join(cwd, "inside.txt"), "inside")
	outside := filepath.Join(base, "outside.txt")
	writeTestFile(t, outside, "outside")
	if err := os.Symlink(filepath.Join(cwd, "inside.txt"), filepath.Join(cwd, "inlink.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(cwd, "link.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if got := prompt.Mentions("explain @inlink.txt", cwd, nil); len(got) != 1 || got[0].Text != "inside" {
		t.Fatalf("in-workspace symlink produced mentions: %#v", got)
	}
	if got := prompt.Mentions("explain @link.txt", cwd, nil); len(got) != 0 {
		t.Fatalf("escaping symlink produced mentions: %#v", got)
	}
}

func TestMentionsProjectLargeText(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	writeTestFile(t, filepath.Join(cwd, "large.txt"), strings.Repeat("x", 70*1024))
	mentions := prompt.Mentions("@large.txt", cwd, nil)
	if len(mentions) != 1 {
		t.Fatalf("mention count = %d, want 1", len(mentions))
	}
	text := mentions[0].Text
	if len(text) >= 70*1024 {
		t.Fatalf("large mention was not projected: %d bytes", len(text))
	}
	if !strings.HasPrefix(text, strings.Repeat("x", 4096)) {
		t.Fatal("projection did not keep the file head")
	}
	if !strings.Contains(text, "[output truncated: 71680 bytes total; full output: ") {
		t.Fatalf("projection lacks total-size notice: %s", text)
	}
}

func TestMentionsReadOnlyProjectionHeadOfHugeFile(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	path := filepath.Join(cwd, "build.log")
	writeTestFile(t, path, strings.Repeat("y", 70*1024))
	const size = 256 << 20
	if err := os.Truncate(path, size); err != nil {
		t.Fatalf("extend sparse file: %v", err)
	}
	mentions := prompt.Mentions("@build.log", cwd, nil)
	if len(mentions) != 1 {
		t.Fatalf("mention count = %d, want 1", len(mentions))
	}
	text := mentions[0].Text
	if !strings.HasPrefix(text, strings.Repeat("y", 64*1024)+"\n[output truncated: 268435456 bytes total; full output: ") {
		t.Fatalf("huge mention was not projected from its head: %.200q", text)
	}
}

func TestMentionsSliceBeyondProjectionHead(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	var body strings.Builder
	for line := 1; line <= 20000; line++ {
		body.WriteString("line\r\n")
	}
	body.WriteString("last\r")
	writeTestFile(t, filepath.Join(cwd, "big.log"), body.String())
	mentions := prompt.Mentions("@big.log:19999-25000", cwd, nil)
	if len(mentions) != 1 || mentions[0].Text != "19999:line\n20000:line\n20001:last\r" {
		t.Fatalf("slice mentions = %#v", mentions)
	}
	missing := prompt.Mentions("@big.log:30000", cwd, nil)
	if len(missing) != 1 || missing[0].Text != "[No lines at or after 30000; file has 20001 lines.]" {
		t.Fatalf("missing slice mentions = %#v", missing)
	}
}

func TestMentionsSliceCarriageReturnAtReadBoundary(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	run := strings.Repeat("x", 4095)
	writeTestFile(t, filepath.Join(cwd, "edge.log"), run+"\r\n"+run+"\ry\n")
	mentions := prompt.Mentions("@edge.log:1-2", cwd, nil)
	want := "1:" + run + "\n2:" + run + "\ry"
	if len(mentions) != 1 || mentions[0].Text != want {
		t.Fatalf("boundary slice mentions = %#v", mentions)
	}
}

func TestMentionsMarkBinaryFile(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		data []byte
	}{
		{name: "nul", data: []byte{'a', 0, 'b'}},
		{name: "invalid UTF-8", data: []byte{0xff, 0x01}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			cwd := t.TempDir()
			path := filepath.Join(cwd, "blob.bin")
			if err := os.WriteFile(path, test.data, 0o644); err != nil {
				t.Fatalf("write binary file: %v", err)
			}
			mentions := prompt.Mentions("@blob.bin", cwd, nil)
			if len(mentions) != 1 || mentions[0].Text != "[binary file skipped]" {
				t.Fatalf("binary mentions = %#v", mentions)
			}
		})
	}
}

func listedCatalog(listed ...string) func(string) (string, bool) {
	return func(token string) (string, bool) {
		for _, id := range listed {
			if id == token {
				return id, true
			}
		}
		return "", false
	}
}

func TestMentionsWorkspaceFileNamedLikeModelWins(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	writeTestFile(t, filepath.Join(cwd, "openai", "gpt-5"), "notes")
	got := prompt.Mentions("read @openai/gpt-5", cwd, listedCatalog("openai/gpt-5"))
	if len(got) != 1 || got[0].Path != "openai/gpt-5" || got[0].Text != "notes" || got[0].Model != "" {
		t.Fatalf("mentions = %#v, want the workspace file", got)
	}
}

func TestMentionsModelOnlyWhenCatalogListsIt(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	catalog := listedCatalog("openai/gpt-5:high")
	got := prompt.Mentions("ask @openai/gpt-5:high then @openai/gpt-5:high and @a/b", cwd, catalog)
	if len(got) != 1 || got[0].Model != "openai/gpt-5:high" || got[0].Path != "" {
		t.Fatalf("mentions = %#v, want one model mention and @a/b as text", got)
	}
}

func TestMentionIncompleteRuneAtHeadEOF(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	partial := strings.Repeat("x", 65535) + "\xe2\x82"
	writeTestFile(t, filepath.Join(cwd, "partial.log"), partial)
	mentions := prompt.Mentions("@partial.log", cwd, nil)
	if len(mentions) != 1 || mentions[0].Text != "[binary file skipped]" {
		t.Fatal("expected an incomplete UTF-8 rune at EOF to mark the file as binary")
	}
	writeTestFile(t, filepath.Join(cwd, "complete.log"), partial+"\xacmore")
	mentions = prompt.Mentions("@complete.log", cwd, nil)
	if len(mentions) != 1 || !strings.HasPrefix(mentions[0].Text, "xxxx") {
		t.Fatal("expected a rune spanning the head boundary to preserve the text projection")
	}
}

func TestMentionFourByteRuneAtProjectionBoundary(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	for _, slice := range []bool{false, true} {
		before, selector, prefix := "", "", ""
		if slice {
			before = strings.Repeat("a", 70<<10) + "\n"
			selector = ":2"
			prefix = "2:"
		}
		partial := before + strings.Repeat("x", 65535-len(prefix)) + "\xf0\x9f\x98"
		writeTestFile(t, filepath.Join(cwd, "bad.log"), partial)
		writeTestFile(t, filepath.Join(cwd, "good.log"), partial+"\x80")
		bad := prompt.Mentions("@bad.log"+selector, cwd, nil)
		if len(bad) != 1 || bad[0].Text != "[binary file skipped]" {
			t.Errorf("incomplete four-byte rune accepted for selector %q", selector)
		}
		good := prompt.Mentions("@good.log"+selector, cwd, nil)
		if len(good) != 1 {
			t.Errorf("complete four-byte rune mentions for selector %q = %#v, want exactly one", selector, good)
		} else if text := good[0].Text; !strings.HasPrefix(text, prefix+"xxxx") {
			t.Errorf("complete four-byte rune not preserved for selector %q: %q", selector, text)
		}
	}
}

func TestMentionSliceRejectsBinaryAfterHead(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		suffix string
	}{
		{name: "NUL", suffix: "\x00"},
		{name: "0xff", suffix: "\xff"},
		{name: "incomplete UTF-8 0xe2 at EOF", suffix: "\xe2"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			cwd := t.TempDir()
			suffix := test.suffix
			writeTestFile(t, filepath.Join(cwd, "late.log"), strings.Repeat("x", 70<<10)+"\nlate"+suffix)
			mentions := prompt.Mentions("@late.log:2", cwd, nil)
			if len(mentions) != 1 || mentions[0].Text != "[binary file skipped]" {
				t.Fatalf("binary-after-head slice mentions = %#v", mentions)
			}
		})
	}
}
