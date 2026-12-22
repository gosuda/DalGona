package patch

import (
	"strings"
	"testing"
)

func TestAnchorTagDoesNotCarryAcrossNewPath(t *testing.T) {
	input := "*** File: a.txt #ABCDEF01\n*** Find\nx\n*** Replace\ny\n" +
		"*** File: b.txt\n*** Find\nz\n*** Replace\nw\n" +
		"*** File:\n*** Find\nq\n*** Replace\nr\n" +
		"*** File: c.txt #0123ABCD\n*** Find\nm\n*** Replace\nn\n" +
		"*** File: c.txt\n*** Find\no\n*** Replace\np\n"
	edits, err := parseAnchor(input)
	if err != nil {
		t.Fatalf("parseAnchor: %v", err)
	}
	if len(edits) != 5 {
		t.Fatalf("got %d edits, want 5", len(edits))
	}
	assertWholeTag(t, edits, "ABCDEF01", 0)
	assertNoCarriedTag(t, edits, 1, 2)
	assertWholeTag(t, edits, "0123ABCD", 3, 4)
}

func assertWholeTag(t *testing.T, edits []edit, tag string, indexes ...int) {
	t.Helper()
	for _, i := range indexes {
		if edits[i].guard.kind != guardWholeTag || edits[i].guard.text != tag {
			t.Fatalf("edit %d on %q guard = %+v, want whole tag %s", i, edits[i].path, edits[i].guard, tag)
		}
	}
}

func assertNoCarriedTag(t *testing.T, edits []edit, indexes ...int) {
	t.Helper()
	for _, i := range indexes {
		if edits[i].path != "b.txt" || edits[i].guard.kind == guardWholeTag {
			t.Fatalf("edit %d on %q guarded by %+v, want no tag from a.txt", i, edits[i].path, edits[i].guard)
		}
	}
}

func TestSpliceRawBytesReplaceAllMatchesDraftOnSelfOverlap(t *testing.T) {
	cases := []struct{ raw, old, replacement string }{
		{"a // x\n/// doc\n", "//", "#"},
		{"aaaa\n", "aa", "b"},
		{"aaa", "aa", "X"},
	}
	for _, tc := range cases {
		got, ok := spliceRawBytes("a.txt", []byte(tc.raw), false, appliedReplace{old: tc.old, replacement: tc.replacement, all: true})
		want := strings.ReplaceAll(tc.raw, tc.old, tc.replacement)
		if !ok || string(got) != want {
			t.Fatalf("splice %q %q->%q = %q, %v; want %q", tc.raw, tc.old, tc.replacement, got, ok, want)
		}
	}
	if _, ok := spliceRawBytes("a.txt", []byte("aaa"), false, appliedReplace{old: "aa", replacement: "X"}); !ok {
		t.Fatal("single replace on one non-overlapping match was rejected")
	}
}
