package exec

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/hosttest"
)

func TestExecBackgroundJobIDReusedAfterRestart(t *testing.T) {
	env, first := setupBackgroundExecTest(t)
	run := func(et *Tool, callID, want string) {
		t.Helper()
		args := fmt.Sprintf(`{"command":%q,"background":true,"job_id":"build"}`, hosttest.Command(t, "print", want))
		started := mustExecCall(t, et, env, callID, args)
		if !started.OK || !strings.Contains(string(started.Output), "job_id=build ") {
			t.Fatalf("start %s: %+v", callID, started)
		}
		var output strings.Builder
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			page := mustExecCall(t, et, env, callID+"-poll", `{"action":"poll","job_id":"build"}`)
			_, data, _ := strings.Cut(string(page.Output), "\n")
			output.WriteString(data)
			if page.ExitCode != nil {
				if !page.OK || strings.TrimSpace(output.String()) != want {
					t.Fatalf("%s exited with %d and output %q, want success and %q", callID, *page.ExitCode, output.String(), want)
				}
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("%s did not exit", callID)
	}
	run(first, "call-one", "old-build")
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second := New()
	t.Cleanup(func() { _ = second.Close() })
	run(second, "call-two", "new-build")
}
