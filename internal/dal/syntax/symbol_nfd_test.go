package syntax

import "testing"

func TestSearchSymbolsMatchesAccentedNameThroughEitherNormalForm(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeWorkspaceFiles(t, root, map[string]string{
		"x.go": "package p\n\nfunc \u00c9lan() {}\n",
	})
	for _, query := range []string{"el", "e\u0301l", "\u00e9l"} {
		matches, err := SearchSymbols(t.Context(), SymbolQuery{Root: root, Query: query, Limit: 10})
		if err != nil {
			t.Fatalf("SearchSymbols(%q): %v", query, err)
		}
		if len(matches) != 1 || matches[0].Name != "\u00c9lan" || matches[0].Path != "x.go" {
			t.Fatalf("SearchSymbols(%q) = %+v, want only \u00c9lan in x.go", query, matches)
		}
	}
}
