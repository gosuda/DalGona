package rewrite

import (
	"encoding/json/jsontext"
	"reflect"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/tool"
)

func TestRewriteRejectsMissingNullAndUnknownReplacementArgs(t *testing.T) {
	t.Parallel()
	const initial = "package a\n\n// drop me\nfunc Keep() int { return 1 }\n"
	badPayloads := []string{
		`{"lang":"go","pattern":"(comment) @c","target":"c"}`,
		`{"lang":"go","pattern":"(comment) @c","target":"c","replace":null}`,
		`{"lang":"go","pattern":"(comment) @c","target":"c","replacement":"// stay"}`,
		`{"lang":"go","pattern":"(comment) @c","target":"c","replace":"// stay","extra":true}`,
	}
	for _, payload := range badPayloads {
		env := setup(t, map[string]string{"a.go": initial})
		before := workspaceBytes(t, env)
		call := tool.Call{ID: "call-1", Name: "rewrite", Args: jsontext.Value(payload)}
		plan, err := New().Plan(t.Context(), call, env)
		if err == nil {
			t.Fatalf("Plan accepted invalid payload %s", payload)
		}
		if plan.Apply != nil || plan.Discard != nil || len(plan.Files) != 0 {
			t.Fatalf("Plan returned non-empty plan for %s: %+v", payload, plan)
		}
		if _, runErr := New().Run(t.Context(), call, env); runErr == nil {
			t.Fatalf("Run accepted invalid payload %s", payload)
		}
		if !reflect.DeepEqual(workspaceBytes(t, env), before) {
			t.Fatalf("workspace changed after rejected payload %s", payload)
		}
	}
}

func TestRewriteExplicitEmptyAndNonEmptyReplacement(t *testing.T) {
	t.Parallel()
	const initial = "package a\n\n// drop me\nfunc Keep() int { return 1 }\n"

	delEnv := setup(t, map[string]string{"a.go": initial})
	delCall := tool.Call{
		ID:   "call-del",
		Name: "rewrite",
		Args: jsontext.Value(`{"lang":"go","pattern":"(comment) @c","target":"c","replace":""}`),
	}
	if _, err := New().Run(t.Context(), delCall, delEnv); err != nil {
		t.Fatalf("explicit empty replace failed: %v", err)
	}
	if got, want := readFile(t, delEnv, "a.go"), "package a\n\n\nfunc Keep() int { return 1 }\n"; got != want {
		t.Fatalf("after empty replace = %q, want %q", got, want)
	}

	repEnv := setup(t, map[string]string{"a.go": initial})
	repCall := tool.Call{
		ID:   "call-rep",
		Name: "rewrite",
		Args: jsontext.Value(`{"lang":"go","pattern":"(comment) @c","target":"c","replace":"// kept"}`),
	}
	if _, err := New().Run(t.Context(), repCall, repEnv); err != nil {
		t.Fatalf("nonempty replace failed: %v", err)
	}
	if got, want := readFile(t, repEnv, "a.go"), "package a\n\n// kept\nfunc Keep() int { return 1 }\n"; got != want {
		t.Fatalf("after nonempty replace = %q, want %q", got, want)
	}
}
