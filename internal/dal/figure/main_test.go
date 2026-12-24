package figure

import (
	"os"
	"testing"
)

const testWorkerArgument = "--figure-test-worker"

func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case WorkerArgument:
			os.Exit(WorkerMain(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
		case testWorkerArgument:
			os.Exit(serveWorker(os.Stdin, os.Stdout, testRenderJob))
		}
	}
	os.Exit(m.Run())
}
