package rpcserver

import (
	json "encoding/json/v2"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestBlameRPCEndpointsRoundTripAndRefusals(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	editStyleTools(t, r)
	writeWorkspaceFile(t, r, "hello.go", "package hello\n\nfunc greet() {}\n")
	r.llm.push(llmReply{body: sseCall("call-blame-1", "patch", `{"changes":[{"path":"hello.go","old":"func greet() {}\n","new":"func greet() string { return \"hi\" }\n"}]}`)})
	r.llm.push(llmReply{body: sseText("updated greet")})

	c := r.connect()
	threadID := startThread(t, r, c, nil)
	startTurn(t, c, threadID, "make greet return hi")
	c.await("turn/completed", nil)

	appID := verifyBlameQueryRPC(t, c, r.cwd, threadID)
	verifyChangeReadRPC(t, c, appID)
	verifyBlameContextRPC(t, c, appID)
	verifyStatusAndAliasRPC(t, c, r.cwd)
	verifyBlameRPCRefusals(t, c, r.cwd)
}

func verifyBlameQueryRPC(t *testing.T, c *wireClient, cwd, threadID string) string {
	t.Helper()
	raw := c.call(rpc.MethodBlameQuery, map[string]any{
		"workspaceRoot": cwd, "path": "hello.go", "startLine": 3, "endLine": 3,
	})
	var res rpc.BlameQueryResult
	if err := json.Unmarshal(raw.Result, &res); err != nil {
		t.Fatalf("decode BlameQueryResult: %v", err)
	}
	if len(res.Spans) != 1 || res.Spans[0].State != "exact" || len(res.Spans[0].Attributions) != 1 {
		t.Fatalf("unexpected BlameQueryResult: %+v", res)
	}
	attr := res.Spans[0].Attributions[0]
	if attr.Origin.ThreadID != threadID || attr.Origin.CallID != "call-blame-1" {
		t.Fatalf("unexpected attribution origin: %+v", attr.Origin)
	}
	return attr.ApplicationID
}

func verifyChangeReadRPC(t *testing.T, c *wireClient, appID string) {
	t.Helper()
	changeRaw := c.call(rpc.MethodChangeRead, map[string]any{"applicationId": appID})
	var cr rpc.ChangeReadResult
	if err := json.Unmarshal(changeRaw.Result, &cr); err != nil {
		t.Fatalf("decode ChangeReadResult: %v", err)
	}
	if !cr.Installed || cr.Outcome != "complete" || len(cr.Paths) != 1 || len(cr.Paths[0].Splices) == 0 {
		t.Fatalf("unexpected ChangeReadResult: %+v", cr)
	}
}

func verifyBlameContextRPC(t *testing.T, c *wireClient, appID string) {
	t.Helper()
	ctxDefaultRaw := c.call(rpc.MethodBlameContextRead, map[string]any{"applicationId": appID})
	var ctxDef rpc.BlameContextReadResult
	if err := json.Unmarshal(ctxDefaultRaw.Result, &ctxDef); err != nil {
		t.Fatalf("decode default BlameContextReadResult: %v", err)
	}
	if ctxDef.PromptRef.Text != "" || len(ctxDef.Diffs) != 0 {
		t.Fatalf("default BlameContextRead leaked bytes: %+v", ctxDef)
	}
	ctxIncRaw := c.call(rpc.MethodBlameContextRead, map[string]any{
		"applicationId": appID, "includePrompt": true, "includeDiff": true, "maxBytes": 128,
	})
	var ctxInc rpc.BlameContextReadResult
	if err := json.Unmarshal(ctxIncRaw.Result, &ctxInc); err != nil {
		t.Fatalf("decode opted-in BlameContextReadResult: %v", err)
	}
	if ctxInc.PromptRef.Text == "" || len(ctxInc.Diffs) != 1 || ctxInc.Diffs[0].Diff == "" {
		t.Fatalf("expected bounded prompt and diff: %+v", ctxInc)
	}
}

func verifyStatusAndAliasRPC(t *testing.T, c *wireClient, cwd string) {
	t.Helper()
	aliasParams := map[string]any{
		"workspaceRoot": cwd,
		"aliasId":       "alias-rpc-1",
		"kind":          "commit",
		"targetCommit":  "c100",
		"files": []map[string]any{{
			"path":    "hello.go",
			"content": "package hello\n\nfunc greet() string { return \"hi\" }\n",
		}},
	}
	a1Raw := c.call(rpc.MethodBlameAliasRecord, aliasParams)
	var a1 rpc.BlameAliasRecordResult
	if err := json.Unmarshal(a1Raw.Result, &a1); err != nil || a1.Replayed {
		t.Fatalf("first BlameAliasRecord: %+v, %v", a1, err)
	}
	a2Raw := c.call(rpc.MethodBlameAliasRecord, aliasParams)
	var a2 rpc.BlameAliasRecordResult
	if err := json.Unmarshal(a2Raw.Result, &a2); err != nil || !a2.Replayed {
		t.Fatalf("replayed BlameAliasRecord: %+v, %v", a2, err)
	}

	statusRaw := c.call(rpc.MethodBlameStatus, map[string]any{"workspaceRoot": cwd})
	var st rpc.BlameStatusResult
	if err := json.Unmarshal(statusRaw.Result, &st); err != nil {
		t.Fatalf("decode BlameStatusResult: %v", err)
	}
	if st.ApplicationCount != 1 || st.AliasCount != 1 || st.AliasWatermark.VerifiedSeq != 1 {
		t.Fatalf("unexpected BlameStatusResult: %+v", st)
	}
}

func verifyBlameRPCRefusals(t *testing.T, c *wireClient, cwd string) {
	t.Helper()
	c.fails(rpc.MethodBlameQuery, map[string]any{"workspaceRoot": cwd, "path": "bad\x00.go"}, rpc.CodeInvalidParams, "invalid text: path: disallowed_control")
	c.fails(rpc.MethodBlameStatus, map[string]any{"workspaceRoot": cwd + "\x00"}, rpc.CodeInvalidParams, "invalid text: workspaceRoot: disallowed_control")
	c.fails(rpc.MethodBlameAliasRecord, map[string]any{
		"workspaceRoot": cwd, "kind": "commit", "targetCommit": "c1",
		"files": []map[string]any{{"path": "a\x00.go", "content": "x"}},
	}, rpc.CodeInvalidParams, "invalid text: files[0].path: disallowed_control")
	c.fails(rpc.MethodBlameQuery, map[string]any{}, rpc.CodeInvalidParams, "path, versionId, or commit is required")
	c.fails(rpc.MethodBlameQuery, map[string]any{
		"workspaceRoot": cwd, "path": "hello.go", "startByte": 0, "endByte": 5, "startLine": 1, "endLine": 1,
	}, rpc.CodeInvalidParams, "provenance: invalid range: specify either byte range or line range, not both")
	c.fails(rpc.MethodChangeRead, map[string]any{"applicationId": "app-missing"}, rpc.CodeInvalidRequest, "provenance: target not found: application app-missing")
	c.fails(rpc.MethodBlameAliasRecord, map[string]any{
		"workspaceRoot": cwd, "aliasId": "alias-rpc-1", "kind": "commit", "targetCommit": "c999-collide",
		"files": []map[string]any{{"path": "hello.go", "content": "other\n"}},
	}, rpc.CodeInvalidRequest, "provenance: identity collision: alias alias-rpc-1 collision")
}
