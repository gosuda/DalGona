package patch

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/tool"
)

func TestPatchRefusesRemovalAfterTheModeChanged(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits need a Unix host")
	}
	t.Parallel()
	for name, input := range map[string]string{
		"delete": `{"changes":[{"path":"run.sh","delete":true}]}`,
		"rename": `{"changes":[{"path":"run.sh","rename":"moved.sh"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env, cwd := editTestEnv(t)
			writeFixture(t, cwd, "run.sh", "echo\n")
			plan := planFor(t, env, input)
			path := filepath.Join(cwd, "run.sh")
			if err := os.Chmod(path, 0o400); err != nil {
				t.Fatal(err)
			}
			_, err := plan.Apply(t.Context())
			if err == nil || outcomeOf(err).Reason != tool.ReasonTargetChanged {
				t.Fatalf("apply err = %v, want a changed target refusal", err)
			}
			requireFile(t, path, "echo\n")
			requireMissing(t, filepath.Join(cwd, "moved.sh"))
		})
	}
}
