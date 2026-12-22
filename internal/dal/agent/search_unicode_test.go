package agent

import (
	"strings"
	"testing"
)

func TestSnippetPreservesLeadAcrossCaseMappings(t *testing.T) {
	t.Parallel()
	for _, prefix := range []string{"İ", "Ⱥ", "A"} {
		body := strings.Repeat(prefix, 80) + " Word"
		want := "…" + strings.Repeat(prefix, 39) + " Word"
		if got := snippetOf(body, []string{"word"}); got != want {
			t.Errorf("prefix %q: got %q, want %q", prefix, got, want)
		}
	}
}

func TestSnippetShortUnicodePrefix(t *testing.T) {
	t.Parallel()
	for _, body := range []string{"İİİİİİİİİİ word", "ȺȺȺȺȺȺȺȺȺȺ word"} {
		if got := snippetOf(body, []string{"word"}); got != body {
			t.Errorf("got %q, want %q", got, body)
		}
	}
}
