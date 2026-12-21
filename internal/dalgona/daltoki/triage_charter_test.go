package daltoki

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTriageWithoutCharterFailsWithoutDraft(t *testing.T) {
	cases := []struct {
		name   string
		files  map[string]string
		reason string
	}{
		{name: "missing charter", reason: "SOUL.md"},
		{
			name: "empty taste",
			files: map[string]string{
				"SOUL.md":       "# Soul\nNo option sprawl.\n",
				"INVARIANTS.md": "# Invariants\nPre-delta fallback only.\n",
				"TASTE.md":      " \n\t\n",
			},
			reason: "TASTE.md",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeCharterFiles(t, dir, tc.files)
			deps := fakeDeps(t, t.TempDir())
			graphs := &fakeGraphs{output: "The nil map in parse.go causes the crash."}
			deps.Graphs, deps.Worktrees = graphs, &fakeWorktrees{dir: dir}
			svc := newService(t, enabledConfig(), deps)
			stop := startService(t, svc)
			defer stop()

			admitIssues(t, svc, 15)
			waitFor(t, "triage job failed", func() bool { return jobsIn(svc, JobFailed) == 1 })
			requireCharterFailure(t, svc, graphs, tc.reason)
		})
	}
}

func writeCharterFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
}

func requireCharterFailure(t *testing.T, svc *Service, graphs *fakeGraphs, reason string) {
	t.Helper()
	if drafts := svc.Drafts(); len(drafts) != 0 {
		t.Fatalf("drafts = %+v, want none without a charter", drafts)
	}
	if _, _, runs := graphs.counts(); runs != 0 {
		t.Fatalf("graph runs = %d, want 0 without a charter", runs)
	}
	jobs := svc.Jobs()
	if len(jobs) != 1 || !strings.Contains(jobs[0].Reason, reason) {
		t.Fatalf("jobs = %+v, want failure naming %s", jobs, reason)
	}
}
