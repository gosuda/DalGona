package app

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/rpcserver"
)

type recordedBlameRPC struct {
	mu           sync.Mutex
	methods      []string
	queryParams  rpc.BlameQueryParams
	showParams   rpc.ChangeReadParams
	ctxParams    rpc.BlameContextReadParams
	statusParams rpc.BlameStatusParams
	aliasParams  rpc.BlameAliasRecordParams
}

func (r *recordedBlameRPC) dial(t *testing.T) func(context.Context) (io.ReadWriteCloser, error) {
	t.Helper()
	return func(ctx context.Context) (io.ReadWriteCloser, error) {
		client, server := net.Pipe()
		conn := rpc.NewConn(ctx, server, func(_ context.Context, method string, params jsontext.Value) (jsontext.Value, error) {
			return r.dispatch(method, params)
		})
		t.Cleanup(func() { _ = conn.Close() })
		return client, nil
	}
}

func (r *recordedBlameRPC) dispatch(method string, params jsontext.Value) (jsontext.Value, error) {
	r.mu.Lock()
	r.methods = append(r.methods, method)
	r.mu.Unlock()
	switch method {
	case "initialize":
		return jsontext.Value(`{}`), nil
	case rpc.MethodBlameQuery:
		return r.handleQuery(params)
	case rpc.MethodChangeRead:
		return r.handleChangeRead(params)
	case rpc.MethodBlameContextRead:
		return r.handleContextRead(params)
	case rpc.MethodBlameStatus:
		return r.handleStatus(params)
	case rpc.MethodBlameAliasRecord:
		return r.handleAlias(params)
	default:
		return nil, fmt.Errorf("unexpected method %s", method)
	}
}

func (r *recordedBlameRPC) handleStatus(params jsontext.Value) (jsontext.Value, error) {
	var p rpc.BlameStatusParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	r.mu.Lock()
	r.statusParams = p
	r.mu.Unlock()
	return jsontext.Value(`{"schemaVersion":1,"workspaceId":"ws-1","threadCount":2,"damagedThreadCount":1,"editCount":3,"applicationCount":3,"installedApplicationCount":2,"legacyApplicationCount":0,"versionCount":2,"fileCount":1,"aliasCount":1,"excludedPathCount":0,"threads":[{"threadId":"th-bad","status":"damaged","headSeq":5,"verifiedSeq":4,"damagedSeq":5}],"aliasWatermark":{"status":"ok","verifiedSeq":1,"aliasCount":1}}`), nil
}

func (r *recordedBlameRPC) handleQuery(params jsontext.Value) (jsontext.Value, error) {
	var p rpc.BlameQueryParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	r.mu.Lock()
	r.queryParams = p
	r.mu.Unlock()
	return jsontext.Value(`{"schemaVersion":1,"workspaceId":"ws-1","targetKind":"worktree","path":"main.go","totalBytes":24,"totalLines":2,"validUtf8":true,"lineEnding":"lf","hasFinalNewline":true,"capturePolicy":"full","spans":[{"startByte":0,"endByte":24,"startLine":1,"endLine":2,"state":"exact","evidence":"durable_receipt","attributions":[{"editId":"ed-1","applicationId":"app-1","tool":"patch\u001b[31m","outcome":"complete","origin":{"threadId":"th-1234567890abcdef","turnId":"tu-1","startSeq":7,"callId":"c-1"}}]}]}`), nil
}

func (r *recordedBlameRPC) handleChangeRead(params jsontext.Value) (jsontext.Value, error) {
	var p rpc.ChangeReadParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	r.mu.Lock()
	r.showParams = p
	r.mu.Unlock()
	return jsontext.Value(`{"schemaVersion":1,"editId":"ed-1","applicationId":"app-1","workspaceId":"ws-1","origin":{"threadId":"th-1","turnId":"tu-1","startSeq":7,"callId":"c-1"},"tool":"patch","style":"replace","outcome":"complete","commitState":"complete","installed":true,"paths":[{"path":"main.go","op":"update","pathState":"after","installed":true,"totalBytes":24,"capturePolicy":"full"}]}`), nil
}

func (r *recordedBlameRPC) handleContextRead(params jsontext.Value) (jsontext.Value, error) {
	var p rpc.BlameContextReadParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	r.mu.Lock()
	r.ctxParams = p
	r.mu.Unlock()
	return jsontext.Value(`{"schemaVersion":1,"editId":"ed-1","applicationId":"app-1","workspaceId":"ws-1","origin":{"threadId":"th-1","turnId":"tu-1","startSeq":7,"callId":"c-1"},"promptRef":{"available":true,"bytes":14,"text":"fix the parser"},"planRef":{"available":true,"itemCount":1,"items":[{"text":"patch main.go","status":"completed"}]},"toolCallRef":{"threadId":"th-1","tool":"patch","outcome":"complete"},"diffs":[{"path":"main.go","op":"update","capturePolicy":"full","diff":"@@ -1 +1 @@\n-old\n+new\n"}]}`), nil
}

func (r *recordedBlameRPC) handleAlias(params jsontext.Value) (jsontext.Value, error) {
	var p rpc.BlameAliasRecordParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	r.mu.Lock()
	r.aliasParams = p
	r.mu.Unlock()
	return jsontext.Value(`{"schemaVersion":1,"aliasId":"al-1","workspaceId":"ws-1","kind":"commit","targetCommit":"c100","replayed":false,"files":[{"path":"main.go","op":"update","capturePolicy":"full","survivingCount":1}]}`), nil
}

func (r *recordedBlameRPC) resetMethods() {
	r.mu.Lock()
	r.methods = nil
	r.mu.Unlock()
}

func (r *recordedBlameRPC) calledMethods() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.methods)
}

func TestBlameCLIQueryAndLazyShowContract(t *testing.T) {
	t.Parallel()
	workDir := t.TempDir()
	rec := &recordedBlameRPC{}
	var stdout, stderr bytes.Buffer
	env := CLIEnv{
		Product: config.ProductDal,
		Dial:    rec.dial(t),
		Stdout:  &stdout,
		Stderr:  &stderr,
	}

	code := RunCLI(t.Context(), env, []string{"blame", "main.go", "-L", "1,2", "-C", workDir})
	if code != 0 || stderr.Len() != 0 {
		t.Fatalf("blame query code=%d stderr=%q", code, stderr.String())
	}
	assertQuerySanitizedAndLazy(t, rec, stdout.String(), workDir)
	verifyBlameShowDefaultLazy(t, env, rec, &stdout, &stderr)
	verifyBlameShowOptInContext(t, env, rec, &stdout, &stderr)
}

func TestBlameCLIThreadWorkspaceResolution(t *testing.T) {
	t.Parallel()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	rec := &recordedBlameRPC{}
	var stdout, stderr bytes.Buffer
	env := CLIEnv{
		Product: config.ProductDal,
		Dial:    rec.dial(t),
		Stdout:  &stdout,
		Stderr:  &stderr,
	}

	assertThreadOmitsImplicitWorkspace(t, env, rec)
	assertExplicitDirAndDefaultCwd(t, env, rec, cwd)
	assertRelativeDirOnStatusAndAlias(t, env, rec, cwd)
}

func runBlameOK(t *testing.T, env CLIEnv, args ...string) {
	t.Helper()
	if code := RunCLI(t.Context(), env, args); code != 0 {
		t.Fatalf("args %v failed with code %d", args, code)
	}
}

func assertThreadOmitsImplicitWorkspace(t *testing.T, env CLIEnv, rec *recordedBlameRPC) {
	t.Helper()
	runBlameOK(t, env, "blame", "main.go", "--thread", "th-project-b")
	if rec.queryParams.WorkspaceRoot != "" || rec.queryParams.ThreadID != "th-project-b" {
		t.Fatalf("query params with --thread = %+v", rec.queryParams)
	}
	runBlameOK(t, env, "blame", "status", "--thread", "th-project-b")
	if rec.statusParams.WorkspaceRoot != "" || rec.statusParams.ThreadID != "th-project-b" {
		t.Fatalf("status params with --thread = %+v", rec.statusParams)
	}
	runBlameOK(t, env, "blame", "alias", "--kind", "commit", "--target", "c100", "--file", "main.go", "--thread", "th-project-b")
	if rec.aliasParams.WorkspaceRoot != "" || rec.aliasParams.ThreadID != "th-project-b" {
		t.Fatalf("alias params with --thread = %+v", rec.aliasParams)
	}
}

func assertExplicitDirAndDefaultCwd(t *testing.T, env CLIEnv, rec *recordedBlameRPC, cwd string) {
	t.Helper()
	explicitDir := t.TempDir()
	runBlameOK(t, env, "blame", "main.go", "--thread", "th-project-b", "-C", explicitDir)
	if rec.queryParams.WorkspaceRoot != explicitDir || rec.queryParams.ThreadID != "th-project-b" {
		t.Fatalf("query params with --thread and -C = %+v", rec.queryParams)
	}
	runBlameOK(t, env, "blame", "main.go", "-C", "./relsub")
	if want := filepath.Join(cwd, "relsub"); rec.queryParams.WorkspaceRoot != want {
		t.Fatalf("relative -C workspaceRoot = %q, want %q", rec.queryParams.WorkspaceRoot, want)
	}
	runBlameOK(t, env, "blame", "main.go")
	if rec.queryParams.WorkspaceRoot != cwd || rec.queryParams.ThreadID != "" {
		t.Fatalf("default query params = %+v, want cwd %q", rec.queryParams, cwd)
	}
	remoteEnv := env
	remoteEnv.Remote = "box"
	runBlameOK(t, remoteEnv, "blame", "main.go", "-C", "./remote-rel")
	if rec.queryParams.WorkspaceRoot != "./remote-rel" {
		t.Fatalf("remote relative -C workspaceRoot = %q, want ./remote-rel", rec.queryParams.WorkspaceRoot)
	}
}

func assertRelativeDirOnStatusAndAlias(t *testing.T, env CLIEnv, rec *recordedBlameRPC, cwd string) {
	t.Helper()
	want := filepath.Join(cwd, "relsub")
	runBlameOK(t, env, "blame", "status", "-C", "./relsub")
	if rec.statusParams.WorkspaceRoot != want {
		t.Fatalf("status relative -C workspaceRoot = %q, want %q", rec.statusParams.WorkspaceRoot, want)
	}
	runBlameOK(t, env, "blame", "alias", "--kind", "commit", "--target", "c100", "--file", "main.go", "-C", "./relsub")
	if rec.aliasParams.WorkspaceRoot != want {
		t.Fatalf("alias relative -C workspaceRoot = %q, want %q", rec.aliasParams.WorkspaceRoot, want)
	}
}

func assertQuerySanitizedAndLazy(t *testing.T, rec *recordedBlameRPC, output, wantRoot string) {
	t.Helper()
	if strings.Contains(output, "\x1b") || !strings.Contains(output, "app-1 (patch · thread th-123456789 · seq 7)") {
		t.Fatalf("unexpected human query output: %q", output)
	}
	p := rec.queryParams
	if p.Path != "main.go" || p.WorkspaceRoot != wantRoot || *p.StartLine != 1 || *p.EndLine != 2 {
		t.Fatalf("unexpected query params: %+v", p)
	}
	if slices.Contains(rec.calledMethods(), rpc.MethodBlameContextRead) {
		t.Fatalf("query unexpectedly called context/read: %v", rec.calledMethods())
	}
}

func verifyBlameShowDefaultLazy(t *testing.T, env CLIEnv, rec *recordedBlameRPC, stdout, stderr *bytes.Buffer) {
	t.Helper()
	rec.resetMethods()
	stdout.Reset()
	stderr.Reset()
	if code := RunCLI(t.Context(), env, []string{"blame", "show", "app-1"}); code != 0 {
		t.Fatalf("blame show default code=%d stderr=%q", code, stderr.String())
	}
	if slices.Contains(rec.calledMethods(), rpc.MethodBlameContextRead) {
		t.Fatalf("blame show without flags leaked context/read call: %v", rec.calledMethods())
	}
	if !strings.Contains(stdout.String(), "Application: app-1") || strings.Contains(stdout.String(), "fix the parser") {
		t.Fatalf("unexpected default show output: %q", stdout.String())
	}
}

func verifyBlameShowOptInContext(t *testing.T, env CLIEnv, rec *recordedBlameRPC, stdout, stderr *bytes.Buffer) {
	t.Helper()
	rec.resetMethods()
	stdout.Reset()
	args := []string{"blame", "show", "app-1", "--prompt", "--plan", "--diff", "--max-bytes", "4096"}
	if code := RunCLI(t.Context(), env, args); code != 0 {
		t.Fatalf("blame show with context flags code=%d stderr=%q", code, stderr.String())
	}
	if !slices.Contains(rec.calledMethods(), rpc.MethodBlameContextRead) {
		t.Fatalf("expected context/read call, got %v", rec.calledMethods())
	}
	assertContextParamsAndOutput(t, rec.ctxParams, stdout.String())
}

func assertContextParamsAndOutput(t *testing.T, p rpc.BlameContextReadParams, output string) {
	t.Helper()
	if !p.IncludePrompt || !p.IncludePlan || !p.IncludeDiff || p.MaxBytes != 4096 {
		t.Fatalf("unexpected context params: %+v", p)
	}
	for _, needle := range []string{"fix the parser", "[completed] patch main.go", "@@ -1 +1 @@"} {
		if !strings.Contains(output, needle) {
			t.Fatalf("missing %q in show output %q", needle, output)
		}
	}
}

func TestBlameCLIStatusAliasJSONAndUsageErrors(t *testing.T) {
	t.Parallel()
	rec := &recordedBlameRPC{}
	var stdout, stderr bytes.Buffer
	env := CLIEnv{Product: config.ProductDalgona, Remote: "box", Dial: rec.dial(t), Stdout: &stdout, Stderr: &stderr}

	if code := RunCLI(t.Context(), env, []string{"blame", "status"}); code != 0 {
		t.Fatalf("blame status code=%d stderr=%q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Threads:      2 (damaged: 1)") || !strings.Contains(stdout.String(), "thread th-bad: damaged") {
		t.Fatalf("unexpected status output: %q", stdout.String())
	}

	verifyBlameAliasJSON(t, env, rec, &stdout, &stderr)
	verifyBlameUsageFailures(t, env, &stdout, &stderr)
}

func verifyBlameAliasJSON(t *testing.T, env CLIEnv, rec *recordedBlameRPC, stdout, stderr *bytes.Buffer) {
	t.Helper()
	stdout.Reset()
	args := []string{"blame", "alias", "--kind", "commit", "--target", "c100", "--source", "c099", "--file", "main.go@ver-1", "--json"}
	if code := RunCLI(t.Context(), env, args); code != 0 {
		t.Fatalf("blame alias --json code=%d stderr=%q", code, stderr.String())
	}
	if len(rec.aliasParams.Files) != 1 || rec.aliasParams.Files[0].Path != "main.go" || rec.aliasParams.Files[0].SourceVersionID != "ver-1" {
		t.Fatalf("unexpected alias params: %+v", rec.aliasParams)
	}
	var aliasRes rpc.BlameAliasRecordResult
	if err := json.Unmarshal(stdout.Bytes(), &aliasRes); err != nil || aliasRes.AliasID != "al-1" {
		t.Fatalf("decode alias json: %+v, %v", aliasRes, err)
	}
}

func verifyBlameUsageFailures(t *testing.T, env CLIEnv, stdout, stderr *bytes.Buffer) {
	t.Helper()
	badCases := [][]string{
		{"blame"},
		{"blame", "main.go", "-L", "1,2", "--bytes", "0:5"},
		{"blame", "main.go", "--commit", "c1", "--version", "v1"},
		{"blame", "main.go", "-L", "5,2"},
		{"blame", "main.go", "--bytes", "10:4"},
		{"blame", "show"},
		{"blame", "show", "app-1", "--edit", "ed-1"},
		{"blame", "show", "--thread", "th-1"},
		{"blame", "status", "extra"},
		{"blame", "alias", "--kind", "commit"},
	}
	for _, args := range badCases {
		stdout.Reset()
		stderr.Reset()
		if code := RunCLI(t.Context(), env, args); code != 2 || stdout.Len() != 0 {
			t.Fatalf("args %v: code=%d stdout=%q stderr=%q; want code 2", args, code, stdout.String(), stderr.String())
		}
	}
}

func TestBlameCLIAgainstLiveServedHost(t *testing.T) {
	cwd := t.TempDir()
	file := filepath.Join(cwd, "note.txt")
	if err := os.WriteFile(file, []byte("untracked human line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	box := newServedBoxWithCwd(t, cwd)
	var stdout, stderr bytes.Buffer
	env := CLIEnv{Product: config.ProductDal, Home: box.home, Dial: box.dial, Stdout: &stdout, Stderr: &stderr}

	if code := RunCLI(t.Context(), env, []string{"blame", "note.txt", "--bytes", "0:9", "-C", cwd, "--json"}); code != 0 {
		t.Fatalf("live blame query code=%d stderr=%q", code, stderr.String())
	}
	var qr rpc.BlameQueryResult
	if err := json.Unmarshal(stdout.Bytes(), &qr); err != nil || len(qr.Spans) != 1 || qr.Spans[0].State != "unknown" {
		t.Fatalf("live query json = %+v, err=%v", qr, err)
	}

	stdout.Reset()
	stderr.Reset()
	if code := RunCLI(t.Context(), env, []string{"blame", "show", "app-does-not-exist"}); code != 1 {
		t.Fatalf("missing application code=%d stderr=%q, want 1", code, stderr.String())
	}
}

func newServedBoxWithCwd(t *testing.T, cwd string) *servedBox {
	t.Helper()
	box := &servedBox{home: t.TempDir()}
	t.Setenv("DALGONA_HOME", box.home)
	host, closeHost, err := NewHost(t.Context(), Options{Product: config.ProductDal, Cwd: cwd})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeHost() })
	var served sync.WaitGroup
	t.Cleanup(served.Wait)
	box.dial = func(ctx context.Context) (io.ReadWriteCloser, error) {
		client, server := net.Pipe()
		served.Go(func() { _ = rpcserver.ServeWith(context.WithoutCancel(ctx), server, host, rpcserver.ServeOptions{}) })
		return client, nil
	}
	return box
}
