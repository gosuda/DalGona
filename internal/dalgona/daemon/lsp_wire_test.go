package daemon

import (
	"path/filepath"
	"testing"
)

func TestWindowsFileURIPathDropsSlashBeforeDriveLetter(t *testing.T) {
	cases := map[string]string{
		"/C:/repo/x.go":      `C:\repo\x.go`,
		"/d:/work/a/b.go":    `d:\work\a\b.go`,
		"/server/share/x.go": `\server\share\x.go`,
	}
	for uriPath, want := range cases {
		if got := windowsFileURIPath(uriPath); got != want {
			t.Errorf("windowsFileURIPath(%q) = %q, want %q", uriPath, got, want)
		}
	}
}

func TestFileURIToPathReturnsRootRelativePathOnHost(t *testing.T) {
	root := t.TempDir()
	uri := pathToFileURI(filepath.Join(root, "pkg", "x.go"))
	if got := fileURIToPath(root, uri); got != "pkg/x.go" {
		t.Fatalf("fileURIToPath(%q, %q) = %q, want pkg/x.go", root, uri, got)
	}
}
