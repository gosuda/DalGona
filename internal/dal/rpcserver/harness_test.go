package rpcserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/rpc"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/claudetest"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/hosttest"
	"github.com/gosuda/dalgona/internal/dal/journal"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dal/tool/exec"
	"github.com/gosuda/dalgona/internal/dal/tool/read"
	model "github.com/gosuda/dalgona/llm"
	"github.com/gosuda/dalgona/llm/openai"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

const waitLimit = 20 * time.Second

func TestMain(m *testing.M) {
	hosttest.Dispatch()
	if len(os.Args) > 1 && os.Args[1] == "__shim" {
		os.Exit(runner.ShimMain(os.Args[2:]))
	}
	if path := os.Getenv("RPC_TEST_RELEASE_FILE"); path != "" {
		os.Exit(waitForExecRelease(path))
	}
	if value, ok := os.LookupEnv("RPC_TEST_PRINT"); ok {
		_, _ = os.Stdout.WriteString(value)
		os.Exit(3)
	}
	if os.Getenv("RPC_TEST_SLEEP") != "" {
		if os.Getenv("RPC_TEST_PRINT_PID") != "" {
			_, _ = os.Stdout.WriteString("ready " + strconv.Itoa(os.Getpid()))
		} else {
			_, _ = os.Stdout.WriteString("ready")
		}
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
	if err := prepareTestEnvironment(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	exitTests(m.Run())
}

func exitTests(code int) {
	if err := checkScratchHomes(scratchHome); err != nil {
		fmt.Fprintln(os.Stderr, err)
		code = 1
	}
	claudetest.Cleanup()
	os.Exit(code)
}

func waitForExecRelease(path string) int {
	deadline, err := time.Parse(time.RFC3339Nano, os.Getenv("RPC_TEST_RELEASE_DEADLINE"))
	if err != nil {
		return 1
	}
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		_, err := os.Stat(path)
		if err == nil {
			return 0
		}
		if !errors.Is(err, os.ErrNotExist) || !time.Now().Before(deadline) {
			return 1
		}
		<-tick.C
	}
}

func prepareTestEnvironment() error {
	for _, provider := range auth.Providers() {
		for _, env := range auth.ProviderEnvNames(provider) {
			if err := os.Setenv(env, ""); err != nil {
				return fmt.Errorf("clear provider variable %s: %w", env, err)
			}
		}
	}
	if err := os.Setenv("GORACE", strings.TrimSpace(os.Getenv("GORACE")+" atexit_sleep_ms=0")); err != nil {
		return fmt.Errorf("configure race detector for child processes: %w", err)
	}
	return prepareScratchHomes()
}

var scratchHome string

func prepareScratchHomes() error {
	root, err := os.MkdirTemp("", "rpcserver-home-")
	if err != nil {
		return fmt.Errorf("create scratch homes: %w", err)
	}
	scratchHome = root
	for name, variable := range map[string]string{"dal": "DAL_HOME", "dalgona": "DALGONA_HOME"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0o500); err != nil {
			return fmt.Errorf("create scratch home %s: %w", name, err)
		}
		if err := os.Setenv(variable, filepath.Join(root, name)); err != nil {
			return fmt.Errorf("point %s at the scratch home: %w", variable, err)
		}
	}
	return nil
}

func checkScratchHomes(root string) error {
	var written []string
	for _, home := range []string{"dal", "dalgona"} {
		dir := filepath.Join(root, home)
		entries, err := os.ReadDir(dir)
		if err != nil {
			return fmt.Errorf("read scratch home %s: %w", home, err)
		}
		for _, entry := range entries {
			written = append(written, filepath.Join(dir, entry.Name()))
		}
	}
	if len(written) > 0 {
		return fmt.Errorf("tests wrote into the shared scratch homes: %s", strings.Join(written, ", "))
	}
	return os.RemoveAll(root)
}

var rigSlots = make(chan struct{}, 8)

func parallelRig(t *testing.T) {
	t.Helper()
	if runtime.GOMAXPROCS(0) == 1 {
		return
	}
	t.Parallel()
	rigSlots <- struct{}{}
	t.Cleanup(func() { <-rigSlots })
}

type llmReply struct {
	body       string
	prefix     string
	gate       <-chan struct{}
	status     int
	retryAfter string
}

type fakeLLM struct {
	server *httptest.Server
	mu     sync.Mutex
	queue  []llmReply
	count  int
	bodies []string
}

func newFakeLLM(t *testing.T) *fakeLLM {
	t.Helper()
	f := &fakeLLM{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /responses", f.respond)
	mux.HandleFunc("GET /models", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer rejected-key" {
			http.Error(w, `{"error":{"message":"invalid api key"}}`, http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"gpt-test"}]}`)
	})
	f.server = httptest.NewServer(mux)
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeLLM) push(replies ...llmReply) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queue = append(f.queue, replies...)
}

func (f *fakeLLM) next() llmReply {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.count++
	if len(f.queue) == 0 {
		return llmReply{body: sseText("done")}
	}
	reply := f.queue[0]
	f.queue = f.queue[1:]
	return reply
}

func (f *fakeLLM) respond(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	f.bodies = append(f.bodies, string(raw))
	f.mu.Unlock()
	reply := f.next()
	if reply.prefix == "" && !waitReplyGate(r, reply.gate) {
		return
	}
	if reply.retryAfter != "" {
		w.Header().Set("Retry-After", reply.retryAfter)
	}
	if reply.status != 0 {
		w.WriteHeader(reply.status)
	} else {
		w.Header().Set("Content-Type", "text/event-stream")
	}
	if reply.prefix != "" && !writeReplyPrefix(w, r, reply) {
		return
	}
	_, _ = io.WriteString(w, reply.body)
}

func waitReplyGate(r *http.Request, gate <-chan struct{}) bool {
	if gate == nil {
		return true
	}
	select {
	case <-gate:
		return true
	case <-r.Context().Done():
		return false
	}
}

func writeReplyPrefix(w http.ResponseWriter, r *http.Request, reply llmReply) bool {
	if _, err := io.WriteString(w, reply.prefix); err != nil {
		return false
	}
	return http.NewResponseController(w).Flush() == nil && waitReplyGate(r, reply.gate)
}

func sseEvent(kind, data string) string { return "event: " + kind + "\ndata: " + data + "\n\n" }

func sseCompleted() string {
	return sseEvent("response.completed", `{"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":20,"output_tokens":7}}}`)
}

func quoted(s string) string {
	out, err := jsontext.AppendQuote(nil, s)
	if err != nil {
		panic(err)
	}
	return string(out)
}

func sseText(parts ...string) string {
	var b strings.Builder
	for _, part := range parts {
		writeSSETextPart(&b, part)
	}
	b.WriteString(sseCompleted())
	return b.String()
}

func writeSSETextPart(b *strings.Builder, part string) {
	for {
		chunk, rest := splitSSETextPart(part)
		b.WriteString(sseEvent("response.output_text.delta", `{"type":"response.output_text.delta","output_index":0,"delta":`+quoted(chunk)+`}`))
		if rest == "" {
			return
		}
		part = rest
	}
}

func splitSSETextPart(part string) (string, string) {
	const maxChunkBytes = 256 << 10
	if len(part) <= maxChunkBytes {
		return part, ""
	}
	end := maxChunkBytes
	for end > 0 && !utf8.RuneStart(part[end]) {
		end--
	}
	if end == 0 {
		end = maxChunkBytes
	}
	return part[:end], part[end:]
}

func sseCall(id, name, args string) string {
	head := `{"type":"function_call","call_id":"` + id + `","name":"` + name + `","arguments":`
	return sseEvent("response.output_item.added", `{"type":"response.output_item.added","output_index":1,"item":`+head+`""}}`) +
		sseEvent("response.output_item.done", `{"type":"response.output_item.done","output_index":1,"item":`+head+quoted(args)+`}}`) +
		sseCompleted()
}

type rig struct {
	t    *testing.T
	home string
	cwd  string
	llm  *fakeLLM
	host *agent.Host
	cfg  agent.HostConfig
}

func newRig(t *testing.T, approval config.Approval) *rig {
	t.Helper()
	r := &rig{t: t, home: t.TempDir(), cwd: t.TempDir(), llm: newFakeLLM(t)}
	if resolved, err := filepath.EvalSymlinks(r.cwd); err == nil {
		r.cwd = resolved
	}
	store, err := journal.Open(r.home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	credentials, err := auth.Load(t.Context(), r.home)
	if err != nil {
		t.Fatal(err)
	}
	r.cfg = agent.HostConfig{
		Journal: store, Auth: credentials, ProviderIDs: []string{"openai"},
		Config: config.Config{
			Home: r.home, Cwd: r.cwd, Model: "openai/gpt-test", Approval: approval, Sandbox: config.SandboxConfig{Mode: config.SandboxOff},
			Product: config.ProductDal, Reasoning: config.ReasoningDefault,
		},
		Providers:        r.providers,
		ProvidersWithKey: r.providersWithKey,
		Tools: func(context.Context, string, string) ([]tool.Tool, error) {
			return []tool.Tool{read.New(), exec.New()}, nil
		},
		Runner: func(_ context.Context, id, _ string) (runner.Runner, error) {
			return runner.NewLocal(filepath.Join(r.home, "sessions", id, "runs"))
		},
		Logger: slog.New(slog.DiscardHandler),
	}
	r.openHost()
	return r
}

func (r *rig) openHost() {
	r.t.Helper()
	host, err := agent.NewHost(r.cfg)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { _ = host.Close() })
	r.host = host
}

func (r *rig) providers(onRetry agent.RetryFunc) (*model.Registry, error) {
	registry := model.NewRegistry()
	retry := model.DefaultRetryOptions()
	retry.Sleep = func(context.Context, time.Duration) error { return nil }
	retry.OnRetry = onRetry
	provider := openai.New(openai.Config{
		BaseURL: r.llm.server.URL, Client: r.llm.server.Client(), Retry: retry,
		APIKey: func(context.Context) (string, error) { return "test-key", nil },
	})
	return registry, registry.Register("openai", provider)
}

func (r *rig) providersWithKey(provider, key string) (*model.Registry, error) {
	registry := model.NewRegistry()
	if provider != "openai" {
		return registry, nil
	}
	retry := model.DefaultRetryOptions()
	retry.Sleep = func(context.Context, time.Duration) error { return nil }
	adapter := openai.New(openai.Config{
		BaseURL: r.llm.server.URL, Client: r.llm.server.Client(), Retry: retry,
		APIKey: func(context.Context) (string, error) { return key, nil },
	})
	return registry, registry.Register("openai", adapter)
}

type message struct {
	ID     jsontext.Value `json:"id,omitzero"`
	Method string         `json:"method,omitzero"`
	Params jsontext.Value `json:"params,omitzero"`
	Result jsontext.Value `json:"result,omitzero"`
	Error  *rpc.RPCError  `json:"error,omitzero"`
}

type wireClient struct {
	t        *testing.T
	conn     net.Conn
	writeMu  sync.Mutex
	mu       sync.Mutex
	next     int
	waiting  map[string]chan message
	methods  map[string]string
	seqs     map[string]uint64
	order    []string
	notes    chan message
	requests chan message
	served   chan error
	arrivals []message
}

func (r *rig) connect() *wireClient { return r.connectWith(ServeOptions{}) }

func (r *rig) connectWith(opts ServeOptions) *wireClient {
	r.t.Helper()
	left, right := net.Pipe()
	c := &wireClient{
		t: r.t, conn: right, waiting: map[string]chan message{}, methods: map[string]string{},
		seqs:  map[string]uint64{},
		notes: make(chan message, 100000), requests: make(chan message, 64), served: make(chan error, 1),
	}
	host := r.host
	go func() { c.served <- ServeWith(r.t.Context(), left, host, opts) }()
	go c.read()
	r.t.Cleanup(c.close)
	return c
}

func (c *wireClient) close() {
	_ = c.conn.Close()
	select {
	case err := <-c.served:
		if err != nil {
			c.t.Errorf("Serve returned %v", err)
		}
	case <-time.After(waitLimit):
		c.t.Error("Serve did not return after the client closed")
	}
}

func (c *wireClient) read() {
	scanner := bufio.NewScanner(c.conn)
	scanner.Buffer(make([]byte, 64<<10), 16<<20)
	for scanner.Scan() {
		line := bytes.Clone(scanner.Bytes())
		var m message
		if err := json.Unmarshal(line, &m); err != nil {
			c.t.Errorf("undecodable line %s: %v", line, err)
			continue
		}
		c.route(line, m)
	}
	if err := scanner.Err(); err != nil && !errors.Is(err, io.ErrClosedPipe) && !errors.Is(err, net.ErrClosed) {
		c.t.Errorf("wireClient read error: %v", err)
	}
}

func (c *wireClient) route(line []byte, m message) {
	c.mu.Lock()
	c.arrivals = append(c.arrivals, m)
	c.mu.Unlock()
	switch {
	case m.Method != "" && len(m.ID) > 0:
		validateLine(c.t, "ServerRequest.json", line)
		c.arrived(m.Method)
		c.requests <- m
	case m.Method != "":
		c.checkNotification(line, m)
		c.arrived(m.Method)
		c.notes <- m
	default:
		c.mu.Lock()
		ch := c.waiting[string(m.ID)]
		method := c.methods[string(m.ID)]
		c.mu.Unlock()
		c.arrived(method)
		c.checkResponse(method, m)
		if ch != nil {
			ch <- m
		}
	}
}

func (c *wireClient) arrived(method string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.order = append(c.order, method)
}

func (c *wireClient) checkNotification(line []byte, m message) {
	if strings.HasPrefix(m.Method, "dalgona/") {
		validateSchema(c.t, "dalgona-schema", dalgonaSchemaName(m.Method, ".json"), m.Params)
		return
	}
	validateLine(c.t, "ServerNotification.json", line)
	if m.Method == "thread/status/changed" {
		c.checkStatusSeq(m.Params)
	}
}

func (c *wireClient) checkStatusSeq(params jsontext.Value) {
	var status struct {
		ThreadID string `json:"threadId"`
		Seq      uint64 `json:"seq"`
	}
	if err := json.Unmarshal(params, &status); err != nil {
		c.t.Errorf("decode thread/status/changed %s: %v", params, err)
		return
	}
	c.mu.Lock()
	last := c.seqs[status.ThreadID]
	if status.Seq > last {
		c.seqs[status.ThreadID] = status.Seq
	}
	c.mu.Unlock()
	if status.Seq <= last {
		c.t.Errorf("status seq %d after %d for %s", status.Seq, last, status.ThreadID)
	}
}

var responseSchemas = map[string]string{
	"initialize":             "v1/InitializeResponse.json",
	"thread/start":           "v2/ThreadStartResponse.json",
	"thread/resume":          "v2/ThreadResumeResponse.json",
	"thread/fork":            "v2/ThreadForkResponse.json",
	"thread/list":            "v2/ThreadListResponse.json",
	"thread/read":            "v2/ThreadReadResponse.json",
	"thread/turns/list":      "v2/ThreadTurnsListResponse.json",
	"thread/name/set":        "v2/ThreadSetNameResponse.json",
	"thread/archive":         "v2/ThreadArchiveResponse.json",
	"thread/unarchive":       "v2/ThreadUnarchiveResponse.json",
	"thread/compact/start":   "v2/ThreadCompactStartResponse.json",
	rpc.MethodThreadClear:    "v2/ThreadCompactStartResponse.json",
	"thread/revert":          "v2/ThreadRevertResponse.json",
	"thread/unsubscribe":     "v2/ThreadUnsubscribeResponse.json",
	"turn/start":             "v2/TurnStartResponse.json",
	"turn/steer":             "v2/TurnSteerResponse.json",
	"turn/interrupt":         "v2/TurnInterruptResponse.json",
	"review/start":           "v2/ReviewStartResponse.json",
	"model/list":             "v2/ModelListResponse.json",
	"config/read":            "v2/ConfigReadResponse.json",
	"config/value/write":     "v2/ConfigWriteResponse.json",
	"config/batchWrite":      "v2/ConfigWriteResponse.json",
	"skills/list":            "v2/SkillsListResponse.json",
	"mcpServerStatus/list":   "v2/ListMcpServerStatusResponse.json",
	"command/exec":           "v2/CommandExecResponse.json",
	"command/exec/terminate": "v2/CommandExecTerminateResponse.json",
	"fuzzyFileSearch":        "FuzzyFileSearchResponse.json",
}

var (
	schemaMu    sync.Mutex
	schemaCache = map[string]*jsonschema.Schema{}
)

func validateLine(t *testing.T, path string, raw []byte) {
	t.Helper()
	validateSchema(t, "codex-schema", path, raw)
}

func validateSchema(t *testing.T, dir, path string, raw []byte) {
	t.Helper()
	key := filepath.Join(dir, path)
	schemaMu.Lock()
	sch, ok := schemaCache[key]
	if !ok {
		var err error
		sch, err = jsonschema.NewCompiler().Compile(schemaFilePath(dir, path))
		if err != nil {
			schemaMu.Unlock()
			t.Errorf("compile %s: %v", key, err)
			return
		}
		schemaCache[key] = sch
	}
	schemaMu.Unlock()
	value, err := jsonschema.UnmarshalJSON(strings.NewReader(string(raw)))
	if err != nil {
		t.Errorf("decode %s: %v", raw, err)
		return
	}
	if err := sch.Validate(value); err != nil {
		t.Errorf("%s does not validate against %s: %v", raw, key, err)
	}
}

func (c *wireClient) send(v any) {
	line, err := json.Marshal(v)
	if err != nil {
		c.t.Fatal(err)
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if _, err := c.conn.Write(append(line, '\n')); err != nil {
		c.t.Fatal(err)
	}
}

func (c *wireClient) sendCall(method string, params any, ch chan message) {
	c.t.Helper()
	c.mu.Lock()
	c.next++
	id := strconv.Itoa(c.next)
	c.waiting[id] = ch
	c.methods[id] = method
	c.mu.Unlock()
	raw, err := json.Marshal(params)
	if err != nil {
		c.t.Fatal(err)
	}
	c.send(message{ID: jsontext.Value(id), Method: method, Params: raw})
}

func (c *wireClient) call(method string, params any) message {
	c.t.Helper()
	ch := make(chan message, 1)
	c.sendCall(method, params, ch)
	select {
	case m := <-ch:
		return m
	case <-time.After(waitLimit):
		c.t.Fatalf("no response to %s", method)
		return message{}
	}
}

func (c *wireClient) ok(method string, params any, out any) {
	c.t.Helper()
	m := c.call(method, params)
	if m.Error != nil {
		c.t.Fatalf("%s failed: %d %s", method, m.Error.Code, m.Error.Message)
	}
	if out != nil {
		if err := json.Unmarshal(m.Result, out); err != nil {
			c.t.Fatalf("decode %s result %s: %v", method, m.Result, err)
		}
	}
}

func (c *wireClient) fails(method string, params any, code int, text string) {
	c.t.Helper()
	m := c.call(method, params)
	if m.Error == nil || m.Error.Code != code || m.Error.Message != text {
		c.t.Fatalf("%s: got error %+v result %s, want %d %q", method, m.Error, m.Result, code, text)
	}
}

func (c *wireClient) await(method string, match func(message) bool) message {
	c.t.Helper()
	deadline := time.After(waitLimit)
	for {
		select {
		case m := <-c.notes:
			if m.Method == method && (match == nil || match(m)) {
				return m
			}
		case <-deadline:
			c.t.Fatalf("no %s notification", method)
			return message{}
		}
	}
}

func (c *wireClient) collect() []message {
	c.t.Helper()
	var seen []message
	deadline := time.After(waitLimit)
	for {
		select {
		case m := <-c.notes:
			seen = append(seen, m)
			if m.Method == "turn/completed" {
				return seen
			}
		case <-deadline:
			c.t.Fatalf("no turn/completed notification after %d notifications", len(seen))
			return nil
		}
	}
}

func (c *wireClient) respond(id jsontext.Value, result string) {
	c.send(message{ID: id, Result: jsontext.Value(result)})
}

func itemOf(t *testing.T, m message) rpc.Item {
	t.Helper()
	var envelope struct {
		Item rpc.Item `json:"item"`
	}
	if err := json.Unmarshal(m.Params, &envelope); err != nil {
		t.Fatalf("decode item %s: %v", m.Params, err)
	}
	return envelope.Item
}

func fieldOf(t *testing.T, raw jsontext.Value, path ...string) string {
	t.Helper()
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatal(err)
	}
	for _, key := range path {
		object, ok := value.(map[string]any)
		if !ok {
			return ""
		}
		value = object[key]
	}
	return fmt.Sprint(value)
}

func (c *wireClient) checkResponse(method string, m message) {
	if m.Error != nil {
		return
	}
	if strings.HasPrefix(method, "dalgona/") {
		validateSchema(c.t, "dalgona-schema", dalgonaSchemaName(method, ".result.json"), m.Result)
		return
	}
	schema, ok := responseSchemas[method]
	if !ok {
		c.t.Errorf("no vendored schema mapped for %s response", method)
		return
	}
	validateLine(c.t, schema, m.Result)
}

func effectiveWorkspaceWriteType() string {
	if runner.HostCapabilities().Available {
		return "workspaceWrite"
	}
	return "dangerFullAccess"
}
