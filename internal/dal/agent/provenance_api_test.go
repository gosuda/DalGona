package agent

import (
	"encoding/json/jsontext"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
)

func TestExtractTodoItemsUsesCompletedTodoState(t *testing.T) {
	p := &provenanceProjection{host: &Host{}}
	items, ok := p.extractTodoItems(event.ToolStarted{
		CallID: "call-todo",
		TurnID: "turn-1",
		Tool:   "todo",
		Class:  "read",
		Args:   jsontext.Value(`{"items":[{"text":"write tests","status":"in_progress"}]}`),
	})
	if !ok || len(items) != 1 || items[0].Text != "write tests" || items[0].Status != "in_progress" {
		t.Fatalf("extractTodoItems = %+v, %v", items, ok)
	}
}

func TestCommitQueryFallsBackWhenBoundDigestDiffers(t *testing.T) {
	root := t.TempDir()
	runGitForProvenanceTest(t, root, "init", "-q")
	if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte("actual\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitForProvenanceTest(t, root, "add", "f.txt")
	runGitForProvenanceTest(t, root, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "initial")
	commit := string(runGitForProvenanceTest(t, root, "rev-parse", "HEAD"))

	p := &provenanceProjection{host: &Host{}}
	node := &versionNode{
		versionID:     "ver-bound",
		workspaceID:   "ws",
		repoID:        "repo",
		path:          "f.txt",
		contentSHA:    "0000000000000000000000000000000000000000000000000000000000000000",
		totalBytes:    len("bound\n"),
		capturePolicy: event.CaptureCaptured,
		spans:         []rawSpan{{start: 0, end: len("bound\n"), state: AttrExact, ev: EvidenceAliasLineage}},
	}
	res, err := p.queryBoundCommitNode(t.Context(), root, commit, "f.txt", node, BlameQueryParams{WorkspaceRoot: root})
	if err != nil {
		t.Fatal(err)
	}
	for _, sp := range res.Spans {
		if sp.State == AttrExact {
			t.Fatalf("mismatched commit bytes kept exact attribution: %+v", res.Spans)
		}
	}
	if len(res.Spans) == 0 {
		t.Fatal("fallback produced no spans")
	}
}

func runGitForProvenanceTest(t *testing.T, dir string, args ...string) []byte {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return []byte(strings.TrimSpace(string(out)))
}
