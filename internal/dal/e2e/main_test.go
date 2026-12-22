package e2e

import (
	"fmt"
	"os"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/runner"
)

var ptyBuildDir string

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "__shim" {
		os.Exit(runner.ShimMain(os.Args[2:]))
	}
	code := m.Run()
	if ptyBuildDir != "" {
		if err := os.RemoveAll(ptyBuildDir); err != nil {
			fmt.Fprintln(os.Stderr, "remove PTY build directory:", err)
			code = 1
		}
	}
	os.Exit(code)
}
