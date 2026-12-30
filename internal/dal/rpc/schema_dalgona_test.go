package rpc

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/marksani"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

func validateDalgona(t *testing.T, path string, raw []byte) error {
	t.Helper()
	sch, err := jsonschema.NewCompiler().Compile(filepath.Join("testdata", "dalgona-schema", path))
	if err != nil {
		t.Fatalf("compile %s: %v", path, err)
	}
	value, err := jsonschema.UnmarshalJSON(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return sch.Validate(value)
}

func TestExtensionSchemasHoldTheSpecShapes(t *testing.T) {
	cases := []struct {
		schema  string
		valid   string
		rejects []string
	}{
		{"dalgona.daemon.identity.params.json", `{}`, []string{`[]`}},
		{
			"dalgona.daemon.identity.result.json",
			`{"build":"0123456789abcdef","pid":4242,"version":"1.2.3","startedAt":"2026-12-06T09:30:00.123456789Z"}`,
			[]string{
				`{"pid":4242,"version":"1.2.3","startedAt":"2026-12-06T09:30:00Z"}`,
				`{"build":"0123456789abcdef","version":"1.2.3","startedAt":"2026-12-06T09:30:00Z"}`,
				`{"build":"0123456789abcdef","pid":4242,"startedAt":"2026-12-06T09:30:00Z"}`,
				`{"build":"0123456789abcdef","pid":4242,"version":"1.2.3"}`,
				`{"build":"0123456789ABCDEF","pid":4242,"version":"1.2.3","startedAt":"2026-12-06T09:30:00Z"}`,
				`{"build":"0123456789abcde","pid":4242,"version":"1.2.3","startedAt":"2026-12-06T09:30:00Z"}`,
				`{"build":"0123456789abcdef","pid":"4242","version":"1.2.3","startedAt":"2026-12-06T09:30:00Z"}`,
				`{"build":"0123456789abcdef","pid":0,"version":"1.2.3","startedAt":"2026-12-06T09:30:00Z"}`,
				`{"build":"0123456789abcdef","pid":4242,"version":"1.2.3","startedAt":"yesterday"}`,
			},
		},
		{"dalgona.daemon.retire.params.json", `{}`, []string{`null`}},
		{"dalgona.daemon.retire.result.json", `{}`, []string{`"retired"`}},
		{
			"dalgona.script.run.params.json",
			`{"entry":"flows/ship.star","source":"print(1)\n","args":{"k":"v","n":3},"cwd":"/work"}`,
			[]string{
				`{"source":"print(1)\n","cwd":"/work"}`,
				`{"entry":"flows/ship.star","cwd":"/work"}`,
				`{"entry":"flows/ship.star","source":"print(1)\n"}`,
				`{"entry":"","source":"print(1)\n","cwd":"/work"}`,
				`{"entry":"flows/ship.star","source":"print(1)\n","args":["k=v"],"cwd":"/work"}`,
				`{"entry":"flows/ship.star","source":7,"cwd":"/work"}`,
			},
		},
		{
			"dalgona.script.run.result.json",
			`{"exitCode":1,"output":"step one\nworkflow failed: boom (invalid_args at args)\n"}`,
			[]string{
				`{"output":"3\n"}`,
				`{"exitCode":0}`,
				`{"exitCode":2,"output":"3\n"}`,
				`{"exitCode":"0","output":"3\n"}`,
				`{"exitCode":0,"output":["3"]}`,
			},
		},
		{
			"dalgona.daltoki.draft.edit.params.json",
			`{"draftId":"d1","expectedRevision":"r1","title":"Fix the parser","body":"line one\nline two","operationId":"op-1"}`,
			[]string{
				`{"expectedRevision":"r1","body":"text","operationId":"op-1"}`,
				`{"draftId":"d1","body":"text","operationId":"op-1"}`,
				`{"draftId":"d1","expectedRevision":"r1","operationId":"op-1"}`,
				`{"draftId":"d1","expectedRevision":"r1","body":"text"}`,
				`{"draftId":"d1","expectedRevision":"r1","body":"","operationId":"op-1"}`,
				`{"draftId":"d1","expectedRevision":"r1","title":7,"body":"text","operationId":"op-1"}`,
			},
		},
		{
			"dalgona.daltoki.draft.edit.result.json",
			`{"id":"d1","jobId":"j1","kind":"comment","repository":"gosuda/dalgona","issue":17,"title":"","body":"text","state":"pending","revision":"9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"}`,
			[]string{
				`{"jobId":"j1","kind":"comment","repository":"gosuda/dalgona","issue":17,"title":"","body":"text","state":"pending","revision":"9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"}`,
				`{"id":"d1","jobId":"j1","kind":"comment","repository":"gosuda/dalgona","issue":17,"title":"","body":"text","state":"pending"}`,
				`{"id":"d1","jobId":"j1","kind":"comment","repository":"gosuda/dalgona","issue":17,"title":"","body":"text","state":"open","revision":"9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"}`,
				`{"id":"d1","jobId":"j1","kind":"comment","repository":"gosuda/dalgona","issue":"17","title":"","body":"text","state":"pending","revision":"9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"}`,
				`{"id":"d1","jobId":"j1","kind":"comment","repository":"gosuda/dalgona","issue":17,"title":"","body":"text","state":"pending","revision":"r1"}`,
				`{"id":"d1","jobId":"j1","kind":"comment","repository":"gosuda/dalgona","issue":17,"title":"","body":"text","state":"pending","url":7,"revision":"9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"}`,
			},
		},
		{
			"dalgona.auth.providers.params.json",
			`{"threadId":"t1"}`,
			[]string{`{"threadId":7}`, `[]`},
		},
		{
			"dalgona.auth.providers.result.json",
			`{"targets":[{"target":{"kind":"provider","id":"openai"},"displayName":"OpenAI","signedIn":false,"flows":["apiKey"],"group":"providers","order":2,"aliases":["gpt"],"slots":[{"index":0,"label":"api-key-1","kind":"api_key","source":"stored","status":"available","active":true}]}]}`,
			[]string{
				`{}`,
				`{"targets":[{"target":{"kind":"provider"},"displayName":"OpenAI","signedIn":false,"flows":["apiKey"]}]}`,
				`{"targets":[{"target":{"kind":"provider","id":"openai"},"displayName":"OpenAI","signedIn":false,"flows":["magicLink"]}]}`,
				`{"targets":[{"target":{"kind":"reporter","id":"other"},"displayName":"Reporter","signedIn":false,"flows":[]}]}`,
				`{"targets":[{"target":{"kind":"provider","id":"openai"},"displayName":"OpenAI","signedIn":false,"flows":["apiKey"],"group":"unknown"}]}`,
				`{"targets":[{"target":{"kind":"provider","id":"openai"},"displayName":"OpenAI","signedIn":false,"flows":["apiKey"],"order":-1}]}`,
				`{"targets":[{"target":{"kind":"provider","id":"openai"},"displayName":"OpenAI","signedIn":false,"flows":["apiKey"],"aliases":[""]}]}`,
				`{"targets":[{"target":{"kind":"provider","id":"openai"},"displayName":"OpenAI","signedIn":false,"flows":["apiKey"],"slots":[{"index":0}]}]}`,
			},
		},
		{
			"dalgona.auth.start.params.json",
			`{"target":{"kind":"provider","id":"chatgpt"},"flow":"deviceCode","callbackMode":"device","operationId":"op-1"}`,
			[]string{
				`{"target":{"kind":"provider","id":"openai"},"flow":"apiKey","callbackMode":"manualPaste","operationId":"op-1"}`,
				`{"target":{"kind":"provider","id":"chatgpt"},"flow":"deviceCode","operationId":"op-1"}`,
				`{"target":{"kind":"provider","id":"chatgpt"},"flow":"deviceCode","callbackMode":"backendLoopback","operationId":"op-1"}`,
				`{"target":{"kind":"provider","id":"chatgpt"},"flow":"deviceCode","callbackMode":"device"}`,
				`{"target":{"kind":"mcp"},"flow":"manualCode","callbackMode":"manualPaste","operationId":"op-1"}`,
			},
		},
		{
			"dalgona.auth.start.result.json",
			`{"transactionId":"auth-1","target":{"kind":"provider","id":"openai"},"state":"awaitingInput","challenge":{"kind":"apiKey","prompt":"Paste the OpenAI API key","expiresAt":"2026-12-06T09:32:00.000Z"},"expiresAt":"2026-12-06T09:32:00.000Z"}`,
			[]string{
				`{"target":{"kind":"provider","id":"openai"},"state":"awaitingInput","expiresAt":"2026-12-06T09:32:00.000Z"}`,
				`{"transactionId":"auth-1","target":{"kind":"provider","id":"openai"},"state":"running","expiresAt":"2026-12-06T09:32:00.000Z"}`,
				`{"transactionId":"auth-1","target":{"kind":"provider","id":"openai"},"state":"awaitingInput","expiresAt":"soon"}`,
			},
		},
		{
			"dalgona.auth.submit.params.json",
			`{"transactionId":"auth-1","response":{"kind":"apiKey","value":"sk-test"},"operationId":"op-1"}`,
			[]string{
				`{"transactionId":"auth-1","response":{"kind":"apiKey","value":""},"operationId":"op-1"}`,
				`{"transactionId":"auth-1","response":{"kind":"other","value":"sk-test"},"operationId":"op-1"}`,
				`{"transactionId":"auth-1","response":{"kind":"apiKey","value":"sk-test"}}`,
			},
		},
		{
			"dalgona.auth.submit.result.json",
			`{"transactionId":"auth-1","target":{"kind":"provider","id":"openai"},"state":"succeeded","expiresAt":"2026-12-06T09:32:00.000Z"}`,
			[]string{
				`{"transactionId":"","target":{"kind":"provider","id":"openai"},"state":"succeeded","expiresAt":"2026-12-06T09:32:00.000Z"}`,
				`{"transactionId":"auth-1","target":{"kind":"provider","id":"openai"},"state":"succeeded","error":7,"expiresAt":"2026-12-06T09:32:00.000Z"}`,
			},
		},
		{
			"dalgona.auth.status.params.json",
			`{"transactionId":"auth-1"}`,
			[]string{`{}`, `{"transactionId":""}`},
		},
		{
			"dalgona.auth.status.result.json",
			`{"transactionId":"auth-1","target":{"kind":"provider","id":"chatgpt"},"state":"waiting","challenge":{"kind":"deviceCode","verificationUrl":"https://auth.example/verify","userCode":"WXYZ-1234","expiresAt":"2026-12-06T09:45:00.000Z"},"expiresAt":"2026-12-06T09:46:00.000Z"}`,
			[]string{
				`{"transactionId":"auth-1","target":{"kind":"provider","id":"chatgpt"},"state":"waiting"}`,
				`{"transactionId":"auth-1","target":{"kind":"provider","id":"chatgpt"},"state":"waiting","challenge":{"kind":"deviceCode"},"expiresAt":"2026-12-06T09:46:00.000Z"}`,
			},
		},
		{
			"dalgona.auth.cancel.params.json",
			`{"transactionId":"auth-1"}`,
			[]string{`{}`, `{"transactionId":""}`},
		},
		{
			"dalgona.auth.cancel.result.json",
			`{"status":"cancelled"}`,
			[]string{`{}`, `{"status":"canceled"}`, `{"status":1}`},
		},
		{
			"dalgona.auth.logout.params.json",
			`{"target":{"kind":"provider","id":"openai"},"operationId":"op-1"}`,
			[]string{
				`{"target":{"kind":"provider","id":"openai"}}`,
				`{"target":{"kind":"provider"},"operationId":"op-1"}`,
			},
		},
		{
			"dalgona.auth.logout.result.json",
			`{"signedIn":false}`,
			[]string{`{}`, `{"signedIn":"false"}`},
		},
		{
			"dalgona.auth.logout.result.json",
			`{"signedIn":true}`,
			[]string{`{}`, `{"signedIn":"false"}`},
		},
		{
			"dalgona.auth.completed.json",
			`{"transactionId":"auth-1","target":{"kind":"provider","id":"openai"},"provider":"openai","state":"succeeded","success":true}`,
			[]string{
				`{"target":{"kind":"provider","id":"openai"},"provider":"openai","state":"succeeded","success":true}`,
				`{"transactionId":"auth-1","target":{"kind":"provider","id":"openai"},"provider":"openai","state":"waiting","success":false}`,
				`{"transactionId":"auth-1","target":{"kind":"provider","id":"openai"},"provider":"","state":"failed","success":false,"error":"bad key"}`,
				`{"transactionId":"auth-1","target":{"kind":"provider","id":"openai"},"provider":"openai","state":"failed","success":"no"}`,
			},
		},
	}
	for _, c := range cases {
		assertSchemaSpecCase(t, c.schema, c.valid, c.rejects)
	}
}

func assertSchemaSpecCase(t *testing.T, schema, valid string, rejects []string) {
	t.Helper()
	if err := validateDalgona(t, schema, []byte(valid)); err != nil {
		t.Errorf("%s rejects the spec shape %s: %v", schema, valid, err)
	}
	extended := strings.Replace(valid, "{", `{"xExtension":7,`, 1)
	if valid == "{}" {
		extended = `{"xExtension":7}`
	}
	if err := validateDalgona(t, schema, []byte(extended)); err != nil {
		t.Errorf("%s rejects an unknown member in %s: %v", schema, extended, err)
	}
	for _, raw := range rejects {
		if err := validateDalgona(t, schema, []byte(raw)); err == nil {
			t.Errorf("%s accepts %s, want schema rejection", schema, raw)
		}
	}
}

func TestWave2ContractSchemasHoldTheSpecShapes(t *testing.T) {
	cases := []struct {
		schema  string
		valid   string
		rejects []string
	}{
		{
			"dalgona.usage.read.result.json",
			`{"reservePct":10,"totalCostUsd":"1.0000","threadCostUsd":"0.2500","models":[],"quotas":[{"provider":"chatgpt","kind":"windows","status":"ok","usedPct":25,"windows":[{"label":"5h","usedPct":25,"hasUsedPct":true}]},{"provider":"openrouter","kind":"balance","status":"ok","usedPct":0,"balance":{"amount":12.5,"currency":"USD"}},{"provider":"qwen","kind":"localOnly","status":"localOnly","usedPct":0},{"provider":"deepseek","kind":"unavailable","status":"unavailable","usedPct":0}]}`,
			[]string{
				`{"reservePct":10,"totalCostUsd":"1.0000","threadCostUsd":"0.2500","models":[],"quotas":[{"provider":"chatgpt","kind":"bogus","status":"ok","usedPct":0}]}`,
				`{"reservePct":10,"totalCostUsd":"1.0000","threadCostUsd":"0.2500","models":[],"quotas":[{"provider":"chatgpt","kind":"windows","status":"ok","usedPct":0,"windows":[{"usedPct":10}]}]}`,
				`{"reservePct":10,"totalCostUsd":"1.0000","threadCostUsd":"0.2500","models":[],"quotas":[{"provider":"openrouter","kind":"balance","status":"ok","usedPct":0,"balance":{"currency":"USD"}}]}`,
			},
		},
		{
			"dalgona.preset.set.params.json",
			`{"threadId":"t1","name":"Deep","scope":"thread"}`,
			[]string{
				`{}`,
				`{"name":""}`,
				`{"threadId":"t1","name":"Deep","scope":"workspace"}`,
				`{"threadId":"t1","name":"Deep","reset":true}`,
				`{"threadId":"t1","reset":false}`,
			},
		},
		{
			"dalgona.preset.list.result.json",
			`{"active":"Balanced","presets":[{"name":"Balanced","default":"a/m1","slow":"a/m2","smol":"a/m3","advisor":"a/m2","active":true,"builtin":true}],"scope":"thread","globalActive":"Balanced","presetInherited":true,"advisor":"a/m2","roles":{"advisor":{"role":"advisor","model":"a/m2","effort":"medium","inherited":true,"scope":"global"}}}`,
			[]string{
				`{"active":"Balanced","presets":[],"scope":"workspace"}`,
				`{"active":"Balanced","presets":[],"roles":{"bogus":{"role":"bogus","inherited":true}}}`,
				`{"active":"Balanced","presets":[],"roles":{"advisor":{"role":"advisor"}}}`,
			},
		},
		{
			"dalgona.role.set.params.json",
			`{"threadId":"t1","scope":"thread","role":"advisor","model":"anthropic/claude-fable-5-1","effort":"high"}`,
			[]string{
				`{}`,
				`{"role":"advisor"}`,
				`{"role":"unknown","model":"anthropic/claude-fable-5-1"}`,
				`{"role":"advisor","effort":"ultra"}`,
				`{"role":"advisor","model":"anthropic/claude-fable-5-1","reset":true}`,
				`{"role":"advisor","effort":"low","reset":true}`,
				`{"role":"advisor","model":"anthropic/claude-fable-5-1","scope":"workspace"}`,
			},
		},
		{
			"dalgona.role.set.result.json",
			`{"scope":"thread","threadId":"t1","role":"advisor","model":"anthropic/claude-fable-5-1","effort":"medium","inherited":true,"active":"Balanced"}`,
			[]string{
				`{}`,
				`{"scope":"workspace","role":"advisor","inherited":true}`,
				`{"scope":"thread","role":"unknown","inherited":true}`,
				`{"scope":"thread","role":"advisor","effort":"ultra","inherited":false}`,
			},
		},
		{
			"dalgona.topology.updated.json",
			`{"threadId":"t1","recipe":"swarm","activeCount":1,"doneCount":0,"failedCount":0,"d2Source":"a -> b","nodes":[{"id":"w1","label":"worker","state":"running"}],"edges":[{"from":"root","to":"w1","kind":"spawn"}]}`,
			[]string{
				`{"threadId":"t1","topology":{"activeCount":1,"doneCount":0,"failedCount":0,"d2Source":"","nodes":[],"edges":[]}}`,
				`{"activeCount":0,"doneCount":0,"failedCount":0,"d2Source":"","nodes":[],"edges":[]}`,
				`{"threadId":"","activeCount":0,"doneCount":0,"failedCount":0,"d2Source":"","nodes":[],"edges":[]}`,
			},
		},
		{
			"dalgona.recipe.run.params.json",
			`{"threadId":"t1","target":"boost","prompt":"check contracts","args":{"workers":2},"cwd":"/work","operationId":"op-1"}`,
			[]string{
				`{}`,
				`{"target":""}`,
				`{"target":"boost","args":["workers=2"]}`,
				`{"target":"boost","operationId":""}`,
			},
		},
		{
			"dalgona.recipe.run.result.json",
			`{"runId":"run-1","threadId":"t1","target":"boost","status":"started"}`,
			[]string{
				`{}`,
				`{"runId":"","threadId":"t1","target":"boost","status":"started"}`,
				`{"runId":"run-1","threadId":"t1","target":"boost","status":"queued"}`,
			},
		},
	}
	for _, c := range cases {
		assertSchemaSpecCase(t, c.schema, c.valid, c.rejects)
	}
}

func omitSchemaField(raw []byte, field string) string {
	var fields map[string]jsontext.Value
	if err := json.Unmarshal(raw, &fields); err != nil {
		panic(err)
	}
	delete(fields, field)
	out, err := json.Marshal(fields)
	if err != nil {
		panic(err)
	}
	return string(out)
}

func TestFigureReadSchemasHoldGoValues(t *testing.T) {
	runStart := 0
	params := FigureReadParams{
		ThreadID: "t1", ItemID: "item-1", Generation: "item-1", DialectRevision: marksani.DialectRevision, Block: "block-1", RunStart: &runStart, Kind: "math",
		Inputs: FigureRenderingInputs{Scale: 2, Display: true},
	}
	rawParams, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"math", "svg", "nomnoml"} {
		rawKindParams := []byte(strings.Replace(string(rawParams), `"kind":"math"`, `"kind":"`+kind+`"`, 1))
		if verr := validateDalgona(t, "dalgona.figure.read.params.json", rawKindParams); verr != nil {
			t.Fatalf("params schema rejected %q kind Go value %s: %v", kind, rawKindParams, verr)
		}
	}
	rawResult, err := Marshal(FigureReadResult{
		Kind: "math", PNG: []byte{0x89, 'P', 'N', 'G'}, Width: 10, Height: 5, Baseline: 4,
		Nodes: 2, Edges: 1, AccessibleText: "x+1", Source: []byte("x+1"),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"math", "svg", "nomnoml"} {
		rawKindResult := []byte(strings.Replace(string(rawResult), `"kind":"math"`, `"kind":"`+kind+`"`, 1))
		if verr := validateDalgona(t, "dalgona.figure.read.result.json", rawKindResult); verr != nil {
			t.Fatalf("result schema rejected %q kind Go value %s: %v", kind, rawKindResult, verr)
		}
	}
	assertSchemaSpecCase(t, "dalgona.figure.read.params.json", string(rawParams), []string{
		omitSchemaField(rawParams, "threadId"),
		omitSchemaField(rawParams, "generation"),
		omitSchemaField(rawParams, "inputs"),
		strings.Replace(string(rawParams), `,"display":true`, "", 1),
		strings.Replace(string(rawParams), `"scale":2`, `"scale":-1`, 1),
		strings.Replace(string(rawParams), `"maxCols":0`, `"maxCols":-1`, 1),
		strings.Replace(string(rawParams), `"maxRows":0`, `"maxRows":-1`, 1),
		strings.Replace(string(rawParams), `"kind":"math"`, `"kind":"bogus"`, 1),
		strings.Replace(string(rawParams), `"generation":"item-1"`, `"generation":7`, 1),
		strings.Replace(string(rawParams), `"dialectRevision":1`, `"dialectRevision":"1"`, 1),
		strings.Replace(string(rawParams), `"runStart":0`, `"runStart":-1`, 1),
		strings.Replace(string(rawParams), `"scale":2`, `"scale":"2"`, 1),
		strings.Replace(string(rawParams), `"dark":false`, `"dark":"false"`, 1),
	})
	assertSchemaSpecCase(t, "dalgona.figure.read.result.json", string(rawResult), []string{
		omitSchemaField(rawResult, "detail"),
		omitSchemaField(rawResult, "png"),
		strings.Replace(string(rawResult), `"width":10`, `"width":-1`, 1),
		`{"kind":"math","png":"","width":0,"height":0,"baseline":0,"nodes":0,"edges":0,"accessibleText":"","source":"","reason":"bogus","detail":""}`,
	})
}

func marshalDocumentWire(t *testing.T, value Encoder) []byte {
	t.Helper()
	raw, err := Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func documentTestPatch() DocumentPatch {
	return DocumentPatch{
		SchemaVersion: DocumentSchemaVersion, ThreadID: "t1", ItemID: "item-1", Generation: "item-1",
		DialectRevision: 1, Base: 0, Revision: 1, Through: 42,
		Sealed: []DocumentBlock{
			{
				ID: "item-1#0", Kind: "heading", Span: DocumentSpan{Start: 0, End: 10}, Level: 2,
				Runs: []DocumentRun{
					{Kind: "text", Span: DocumentSpan{Start: 0, End: 5}, Text: "Hello", Style: 3, Grade: "high", Reason: "unclosed emphasis"},
					{Kind: "text", Span: DocumentSpan{Start: 6, End: 10}, Text: "site", Style: 8, Link: "https://example.com/path", Title: "Example", LinkStart: 5, Grade: "exact"},
				},
				Diagnostics: []DocumentDiagnostic{{Span: DocumentSpan{Start: 0, End: 10}, Reason: "unclosed fence"}},
			},
			{
				ID: "item-1#10", Kind: "quote", Span: DocumentSpan{Start: 10, End: 30},
				Children: []DocumentBlock{{
					Kind: "paragraph", Span: DocumentSpan{Start: 12, End: 29},
					Runs: []DocumentRun{{Kind: "image", Span: DocumentSpan{Start: 12, End: 17}, Text: "alt", Title: "pic", ImageURL: "https://example.com/i.png"}},
				}},
			},
		},
		Tail: []DocumentBlock{{
			ID: "item-1#30", Kind: "unordered_list", Span: DocumentSpan{Start: 30, End: 42}, Tight: true,
			Children: []DocumentBlock{{
				Kind: "list_item", Span: DocumentSpan{Start: 32, End: 42}, Task: "open",
				Runs: []DocumentRun{{Kind: "text", Span: DocumentSpan{Start: 34, End: 42}, Text: "task one"}},
			}},
		}},
	}
}

func documentTestSnapshot() DocumentSnapshot {
	patch := documentTestPatch()
	return DocumentSnapshot{
		SchemaVersion:   DocumentSchemaVersion,
		ThreadID:        patch.ThreadID,
		ItemID:          patch.ItemID,
		Generation:      patch.Generation,
		DialectRevision: 1,
		Revision:        7,
		Through:         patch.Through,
		Final:           true,
		Sealed:          patch.Sealed,
	}
}

func documentTestFragment() DocumentFragment {
	return DocumentFragment{
		SchemaVersion: DocumentSchemaVersion, ThreadID: "t1", ItemID: "item-1", Generation: "item-1",
		DialectRevision: 1, Transaction: "item-1:7", Method: MethodDocumentSnapshot,
		Index: 0, Count: 1, Total: 5, Payload: []byte("hello"),
	}
}

func TestDocumentSchemasHoldGoValues(t *testing.T) {
	patchRaw := marshalDocumentWire(t, documentTestPatch())
	if err := validateDalgona(t, "dalgona.document.patch.json", patchRaw); err != nil {
		t.Fatalf("patch schema rejected Go value %s: %v", patchRaw, err)
	}
	assertSchemaSpecCase(t, "dalgona.document.patch.json", string(patchRaw), []string{
		strings.Replace(string(patchRaw), `"schemaVersion":1`, `"schemaVersion":2`, 1),
		strings.Replace(string(patchRaw), `"base":"0"`, `"base":"01"`, 1),
		strings.Replace(string(patchRaw), `"base":"0"`, `"base":"-1"`, 1),
		strings.Replace(string(patchRaw), `"base":"0"`, `"base":"0.5"`, 1),
		strings.Replace(string(patchRaw), `"dialectRevision":1`, `"dialectRevision":0`, 1),
		strings.Replace(string(patchRaw), `"level":2`, `"level":7`, 1),
		strings.Replace(string(patchRaw), `"style":3`, `"style":16`, 1),
		strings.Replace(string(patchRaw), `"https://example.com/path"`, `"javascript:alert(1)"`, 1),
		strings.Replace(string(patchRaw), `"grade":"high"`, `"grade":"bogus"`, 1),
		strings.Replace(string(patchRaw), `"task":"open"`, `"task":"closed"`, 1),
		omitSchemaField(patchRaw, "sealed"),
		omitSchemaField(patchRaw, "tail"),
	})
	snapshotRaw := marshalDocumentWire(t, documentTestSnapshot())
	if err := validateDalgona(t, "dalgona.document.snapshot.result.json", snapshotRaw); err != nil {
		t.Fatalf("snapshot schema rejected Go value %s: %v", snapshotRaw, err)
	}
	assertSchemaSpecCase(t, "dalgona.document.snapshot.result.json", string(snapshotRaw), []string{
		strings.Replace(string(snapshotRaw), `"schemaVersion":1`, `"schemaVersion":2`, 1),
		strings.Replace(string(snapshotRaw), `"revision":"7"`, `"revision":7`, 1),
		omitSchemaField(snapshotRaw, "final"),
		omitSchemaField(snapshotRaw, "through"),
	})
	paramsRaw := marshalDocumentWire(t, DocumentSnapshotParams{ThreadID: "t1", ItemID: "item-1", Transaction: "item-1:7", Index: 2})
	assertSchemaSpecCase(t, "dalgona.document.snapshot.params.json", string(paramsRaw), []string{
		`{}`,
		`{"threadId":"t1","itemId":"item-1","transaction":"item-1:7"}`,
		`{"threadId":"t1","itemId":"item-1","index":2}`,
		`{"threadId":"t1","itemId":"item-1","transaction":"item-1:7","index":0}`,
		`{"threadId":"","itemId":"item-1"}`,
	})
	assertSchemaSpecCase(t, "dalgona.document.snapshot.params.json", `{"threadId":"t1","itemId":"item-1"}`, nil)
	sourceParamsRaw := marshalDocumentWire(t, DocumentSourceParams{
		ThreadID: "t1", ItemID: "item-1", Generation: "item-1", DialectRevision: 1,
		Span: DocumentSpan{Start: 0, End: 4},
	})
	assertSchemaSpecCase(t, "dalgona.document.source.params.json", string(sourceParamsRaw), []string{
		omitSchemaField(sourceParamsRaw, "span"),
		omitSchemaField(sourceParamsRaw, "generation"),
		strings.Replace(string(sourceParamsRaw), `"dialectRevision":1`, `"dialectRevision":0`, 1),
		strings.Replace(string(sourceParamsRaw), `"start":0`, `"start":-1`, 1),
	})
	sourceResultRaw := marshalDocumentWire(t, DocumentSourceResult{
		ThreadID: "t1", ItemID: "item-1", Generation: "item-1", DialectRevision: 1,
		Span: DocumentSpan{Start: 0, End: 4}, Source: []byte{0xff, 0x00, 'a', ' '},
	})
	assertSchemaSpecCase(t, "dalgona.document.source.result.json", string(sourceResultRaw), []string{
		omitSchemaField(sourceResultRaw, "source"),
		strings.Replace(string(sourceResultRaw), `"dialectRevision":1`, `"dialectRevision":"1"`, 1),
	})
	fragmentRaw := marshalDocumentWire(t, documentTestFragment())
	assertSchemaSpecCase(t, "dalgona.document.fragment.json", string(fragmentRaw), []string{
		strings.Replace(string(fragmentRaw), `"method":"dalgona/document/snapshot"`, `"method":"dalgona/document/source"`, 1),
		strings.Replace(string(fragmentRaw), `"total":5`, `"total":0`, 1),
		strings.Replace(string(fragmentRaw), `"index":0`, `"index":-1`, 1),
		strings.Replace(string(fragmentRaw), `"transaction":"item-1:7"`, `"transaction":"item-1:07"`, 1),
		omitSchemaField(fragmentRaw, "payload"),
		omitSchemaField(fragmentRaw, "transaction"),
	})
}

func TestDocumentWireRoundTrip(t *testing.T) {
	assertDocumentPatchRoundTrip(t)
	fragmentRaw := assertDocumentSnapshotOrFragmentRoundTrip(t)
	assertDocumentSourceRoundTrip(t)
	assertDocumentFragmentParamsRoundTrip(t, fragmentRaw)
}

func assertDocumentPatchRoundTrip(t *testing.T) {
	t.Helper()
	patchRaw := marshalDocumentWire(t, documentTestPatch())
	decodedPatch, err := DecodeDocumentPatch(patchRaw)
	if err != nil {
		t.Fatal(err)
	}
	if got := marshalDocumentWire(t, decodedPatch); string(got) != string(patchRaw) {
		t.Errorf("patch round trip mismatch:\n%s\n%s", got, patchRaw)
	}
	assertDecodedDocumentPatch(t, decodedPatch)
}

func assertDecodedDocumentPatch(t *testing.T, decodedPatch DocumentPatch) {
	t.Helper()
	if decodedPatch.Sealed[0].Runs[0].Grade != "high" || decodedPatch.Sealed[0].Runs[1].Grade != "exact" {
		t.Errorf("grades decoded as %q and %q", decodedPatch.Sealed[0].Runs[0].Grade, decodedPatch.Sealed[0].Runs[1].Grade)
	}
	if decodedPatch.Sealed[0].Runs[1].LinkStart != 5 || decodedPatch.Base != 0 || decodedPatch.Revision != 1 || decodedPatch.Through != 42 {
		t.Errorf("decoded patch scalars = %+v", decodedPatch)
	}
}

func assertDocumentSnapshotOrFragmentRoundTrip(t *testing.T) []byte {
	t.Helper()
	snapshotRaw := marshalDocumentWire(t, documentTestSnapshot())
	snapshot, fragment, err := DecodeDocumentSnapshotOrFragment(snapshotRaw)
	if err != nil {
		t.Fatal(err)
	}
	assertDecodedDocumentSnapshot(t, snapshot, fragment)
	fragmentRaw := marshalDocumentWire(t, documentTestFragment())
	zeroSnapshot, decodedFragment, err := DecodeDocumentSnapshotOrFragment(fragmentRaw)
	if err != nil {
		t.Fatal(err)
	}
	assertDecodedDocumentFragment(t, zeroSnapshot, decodedFragment)
	return fragmentRaw
}

func assertDecodedDocumentSnapshot(t *testing.T, snapshot DocumentSnapshot, fragment *DocumentFragment) {
	t.Helper()
	if fragment != nil || snapshot.Revision != 7 || !snapshot.Final {
		t.Errorf("snapshot discrimination = %v, %+v", fragment, snapshot)
	}
}

func assertDecodedDocumentFragment(t *testing.T, zeroSnapshot DocumentSnapshot, decodedFragment *DocumentFragment) {
	t.Helper()
	if decodedFragment == nil || zeroSnapshot.ItemID != "" || string(decodedFragment.Payload) != "hello" {
		t.Errorf("fragment discrimination = %+v, %v", zeroSnapshot, decodedFragment)
	}
}

func assertDocumentSourceRoundTrip(t *testing.T) {
	t.Helper()
	sourceParamsRaw := marshalDocumentWire(t, DocumentSourceParams{
		ThreadID: "t1", ItemID: "item-1", Generation: "item-1", DialectRevision: 1,
		Span: DocumentSpan{Start: 2, End: 6},
	})
	decodedSourceParams, err := DecodeDocumentSourceParams(sourceParamsRaw)
	if err != nil {
		t.Fatal(err)
	}
	if got := marshalDocumentWire(t, decodedSourceParams); string(got) != string(sourceParamsRaw) {
		t.Errorf("source params round trip mismatch: %s != %s", got, sourceParamsRaw)
	}
	rawSource := []byte{0xff, 0xfe, '\r', '\n'}
	sourceResultRaw := marshalDocumentWire(t, DocumentSourceResult{
		ThreadID: "t1", ItemID: "item-1", Generation: "item-1", DialectRevision: 1,
		Span: DocumentSpan{Start: 0, End: 4}, Source: rawSource,
	})
	decodedSourceResult, err := DecodeDocumentSourceResult(sourceResultRaw)
	if err != nil {
		t.Fatal(err)
	}
	if string(decodedSourceResult.Source) != string(rawSource) {
		t.Errorf("source bytes = %q, want %q", decodedSourceResult.Source, rawSource)
	}
}

func assertDocumentFragmentParamsRoundTrip(t *testing.T, fragmentRaw []byte) {
	t.Helper()
	decodedFragmentDirect, err := DecodeDocumentFragment(fragmentRaw)
	if err != nil {
		t.Fatal(err)
	}
	if got := marshalDocumentWire(t, decodedFragmentDirect); string(got) != string(fragmentRaw) {
		t.Errorf("fragment round trip mismatch: %s != %s", got, fragmentRaw)
	}
	plainParams, err := decodeDocumentSnapshotParams(marshalDocumentWire(t, DocumentSnapshotParams{ThreadID: "t1", ItemID: "item-1"}))
	if err != nil {
		t.Fatal(err)
	}
	if plainParams.Transaction != "" || plainParams.Index != 0 {
		t.Errorf("plain snapshot params = %+v", plainParams)
	}
	continuationParams, err := decodeDocumentSnapshotParams(marshalDocumentWire(t, DocumentSnapshotParams{ThreadID: "t1", ItemID: "item-1", Transaction: "item-1:7", Index: 3}))
	if err != nil {
		t.Fatal(err)
	}
	if continuationParams.Transaction != "item-1:7" || continuationParams.Index != 3 {
		t.Errorf("continuation snapshot params = %+v", continuationParams)
	}
}

func TestDocumentWireOmitsZeroFields(t *testing.T) {
	minimal := DocumentPatch{
		SchemaVersion: 1, ThreadID: "t1", ItemID: "i1", Generation: "i1", DialectRevision: 1,
		Base: 0, Revision: 1, Through: 4,
		Sealed: []DocumentBlock{{
			ID: "i1#0", Kind: "paragraph", Span: DocumentSpan{Start: 0, End: 4},
			Runs: []DocumentRun{{Kind: "text", Span: DocumentSpan{Start: 0, End: 4}, Text: "hey!", Grade: "exact"}},
		}},
	}
	raw := string(marshalDocumentWire(t, minimal))
	for _, absent := range []string{`"level"`, `"tight"`, `"style"`, `"grade"`, `"linkStart"`, `"task"`, `"diagnostics"`, `"children"`, `"startNumber"`, `"language"`, `"fence"`, `"align"`, `"display"`, `"body"`, `"imageUrl"`, `"reason"`} {
		if strings.Contains(raw, absent) {
			t.Errorf("encoded patch contains omitted field %s: %s", absent, raw)
		}
	}
	if !strings.Contains(raw, `"tail":[]`) {
		t.Errorf("encoded patch missing empty tail array: %s", raw)
	}
	minimal.Sealed[0].Runs[0].Link = "https://example.com"
	linkedRaw := string(marshalDocumentWire(t, minimal))
	if !strings.Contains(linkedRaw, `"linkStart":0`) {
		t.Errorf("encoded linked patch missing linkStart 0: %s", linkedRaw)
	}
	if _, err := DecodeDocumentPatch(jsontext.Value(linkedRaw)); err != nil {
		t.Errorf("linked patch rejected: %v", err)
	}
}

func TestDocumentWireUnknownKindsFallBack(t *testing.T) {
	patch := DocumentPatch{
		SchemaVersion: 1, ThreadID: "t1", ItemID: "i1", Generation: "i1", DialectRevision: 1,
		Base: 4, Revision: 5, Through: 4,
		Sealed: []DocumentBlock{{
			ID: "i1#0", Kind: "future_block", Span: DocumentSpan{Start: 0, End: 4},
			Runs: []DocumentRun{{Kind: "future_run", Span: DocumentSpan{Start: 0, End: 4}, Text: "raw", Grade: "unsure"}},
		}},
	}
	decoded, err := DecodeDocumentPatch(marshalDocumentWire(t, patch))
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Sealed[0].Kind != "future_block" || decoded.Sealed[0].Runs[0].Kind != "future_run" {
		t.Errorf("unknown kinds decoded as %+v", decoded.Sealed[0])
	}
}

func nestedDocumentBlock(levels int) DocumentBlock {
	block := DocumentBlock{
		Kind: "paragraph", Span: DocumentSpan{Start: 0, End: 4},
		Runs: []DocumentRun{{Kind: "text", Span: DocumentSpan{Start: 0, End: 4}, Text: "hey!"}},
	}
	for range levels {
		block = DocumentBlock{Kind: "quote", Span: DocumentSpan{Start: 0, End: 4}, Children: []DocumentBlock{block}}
	}
	block.ID = "i1#0"
	return block
}

func TestDocumentWireRejectsMalformedPayloads(t *testing.T) {
	valid := `{"schemaVersion":1,"threadId":"t1","itemId":"i1","generation":"i1","dialectRevision":1,"base":"0","revision":"1","through":"4","final":false,"sealed":[{"id":"i1#0","kind":"paragraph","span":{"start":0,"end":4},"runs":[{"kind":"text","span":{"start":0,"end":4},"text":"hey!"}]}],"tail":[]}`
	if _, err := DecodeDocumentPatch(jsontext.Value(valid)); err != nil {
		t.Fatalf("valid patch rejected: %v", err)
	}
	cases := map[string]string{
		"schema version":         strings.Replace(valid, `"schemaVersion":1`, `"schemaVersion":2`, 1),
		"leading zero base":      strings.Replace(valid, `"base":"0"`, `"base":"00"`, 1),
		"float base":             strings.Replace(valid, `"base":"0"`, `"base":"0.0"`, 1),
		"negative revision":      strings.Replace(valid, `"revision":"1"`, `"revision":"-1"`, 1),
		"decimal too long":       strings.Replace(valid, `"through":"4"`, `"through":"123456789012345678901"`, 1),
		"revision gap":           strings.Replace(valid, `"revision":"1"`, `"revision":"3"`, 1),
		"missing final":          omitSchemaField([]byte(valid), "final"),
		"missing sealed":         omitSchemaField([]byte(valid), "sealed"),
		"null tail":              strings.Replace(valid, `"tail":[]`, `"tail":null`, 1),
		"unknown field":          strings.Replace(valid, `{"schemaVersion"`, `{"bogus":1,"schemaVersion"`, 1),
		"duplicate final":        strings.Replace(valid, `"final":false`, `"final":false,"final":true`, 1),
		"trailing data":          valid + ` {}`,
		"generation mismatch":    strings.Replace(valid, `"generation":"i1"`, `"generation":"i2"`, 1),
		"top id mismatch":        strings.Replace(valid, `"id":"i1#0"`, `"id":"i1#1"`, 1),
		"beyond through":         strings.Replace(valid, `"through":"4"`, `"through":"2"`, 1),
		"run outside block":      strings.Replace(valid, `"span":{"start":0,"end":4},"runs"`, `"span":{"start":0,"end":3},"runs"`, 1),
		"span end before start":  strings.Replace(valid, `"span":{"start":0,"end":4},"runs"`, `"span":{"start":3,"end":2},"runs"`, 1),
		"unsafe link":            strings.Replace(valid, `"text":"hey!"`, `"text":"hey!","link":"javascript:alert(1)","linkStart":0`, 1),
		"relative link":          strings.Replace(valid, `"text":"hey!"`, `"text":"hey!","link":"/path","linkStart":0`, 1),
		"link without linkStart": strings.Replace(valid, `"text":"hey!"`, `"text":"hey!","link":"https://example.com"`, 1),
		"linkStart without link": strings.Replace(valid, `"text":"hey!"`, `"text":"hey!","linkStart":0`, 1),
		"negative linkStart":     strings.Replace(valid, `"text":"hey!"}`, `"text":"hey!","link":"https://example.com","linkStart":-1}`, 1),
		"unsafe image":           strings.Replace(valid, `"text":"hey!"`, `"text":"hey!","imageUrl":"data:text/plain;base64,AA=="`, 1),
		"level out of range":     strings.Replace(valid, `"kind":"paragraph"`, `"kind":"paragraph","level":7`, 1),
		"style out of range":     strings.Replace(valid, `"text":"hey!"}`, `"text":"hey!","style":16}`, 1),
		"bad grade":              strings.Replace(valid, `"text":"hey!"}`, `"text":"hey!","grade":"bogus"}`, 1),
		"bad task":               strings.Replace(valid, `"kind":"paragraph"`, `"kind":"paragraph","task":"maybe"`, 1),
		"missing text":           strings.Replace(valid, `,"text":"hey!"`, ``, 1),
		"dialect zero":           strings.Replace(valid, `"dialectRevision":1`, `"dialectRevision":0`, 1),
		"malformed json":         `{`,
		"array top level":        `[]`,
		"null top level":         `null`,
		"child id":               `{"schemaVersion":1,"threadId":"t1","itemId":"i1","generation":"i1","dialectRevision":1,"base":"0","revision":"1","through":"4","final":false,"sealed":[{"id":"i1#0","kind":"quote","span":{"start":0,"end":4},"children":[{"id":"i1#0","kind":"paragraph","span":{"start":0,"end":4}}]}],"tail":[]}`,
	}
	for name, raw := range cases {
		if _, err := DecodeDocumentPatch(jsontext.Value(raw)); err == nil {
			t.Errorf("%s accepted, want rejection: %s", name, raw)
		}
	}
	assertDocumentPatchLimitsRejected(t)
}

func assertDocumentPatchLimitsRejected(t *testing.T) {
	t.Helper()
	deepPatch := DocumentPatch{
		SchemaVersion: 1, ThreadID: "t1", ItemID: "i1", Generation: "i1", DialectRevision: 1,
		Base: 0, Revision: 1, Through: 4, Sealed: []DocumentBlock{nestedDocumentBlock(32)},
	}
	if _, err := DecodeDocumentPatch(marshalDocumentWire(t, deepPatch)); err == nil {
		t.Error("depth 33 accepted, want rejection")
	}
	deepPatch.Sealed = []DocumentBlock{nestedDocumentBlock(31)}
	if _, err := DecodeDocumentPatch(marshalDocumentWire(t, deepPatch)); err != nil {
		t.Errorf("depth 32 rejected: %v", err)
	}
	diagnostics := make([]DocumentDiagnostic, 257)
	for i := range diagnostics {
		diagnostics[i] = DocumentDiagnostic{Span: DocumentSpan{Start: 0, End: 4}, Reason: "x"}
	}
	wordyPatch := deepPatch
	wordyPatch.Sealed = []DocumentBlock{{
		ID: "i1#0", Kind: "paragraph", Span: DocumentSpan{Start: 0, End: 4}, Diagnostics: diagnostics,
	}}
	if _, err := DecodeDocumentPatch(marshalDocumentWire(t, wordyPatch)); err == nil {
		t.Error("257 diagnostics accepted, want rejection")
	}
	plainBlock := DocumentBlock{
		ID: "i1#0", Kind: "paragraph", Span: DocumentSpan{Start: 0, End: 4},
		Runs: []DocumentRun{{Kind: "text", Span: DocumentSpan{Start: 0, End: 4}, Text: "hey!"}},
	}
	sealedMany := make([]DocumentBlock, 8192)
	for i := range sealedMany {
		sealedMany[i] = plainBlock
	}
	tailMany := make([]DocumentBlock, 8193)
	for i := range tailMany {
		tailMany[i] = plainBlock
	}
	crowdedPatch := deepPatch
	crowdedPatch.Sealed = sealedMany
	crowdedPatch.Tail = tailMany
	if _, err := DecodeDocumentPatch(marshalDocumentWire(t, crowdedPatch)); err == nil {
		t.Error("16385 blocks accepted, want rejection")
	}
}

func TestDocumentWireRejectsBadSourceFragmentAndParams(t *testing.T) {
	sourceParams := []string{
		`{"threadId":"t1","itemId":"i1","generation":"i1","dialectRevision":1,"span":{"start":0,"end":262145}}`,
		`{"threadId":"t1","itemId":"i1","generation":"i2","dialectRevision":1,"span":{"start":0,"end":4}}`,
		`{"threadId":"t1","itemId":"i1","generation":"i1","dialectRevision":1,"span":{"start":4,"end":2}}`,
		`{"threadId":"t1","itemId":"i1","dialectRevision":1,"span":{"start":0,"end":4}}`,
	}
	for _, raw := range sourceParams {
		if _, err := DecodeDocumentSourceParams(jsontext.Value(raw)); err == nil {
			t.Errorf("source params accepted, want rejection: %s", raw)
		}
	}
	sourceResults := []string{
		`{"threadId":"t1","itemId":"i1","generation":"i1","dialectRevision":1,"span":{"start":0,"end":2},"source":"YQ=="}`,
		`{"threadId":"t1","itemId":"i1","generation":"i1","dialectRevision":1,"span":{"start":0,"end":1},"source":"!!!"}`,
	}
	for _, raw := range sourceResults {
		if _, err := DecodeDocumentSourceResult(jsontext.Value(raw)); err == nil {
			t.Errorf("source result accepted, want rejection: %s", raw)
		}
	}
	fragments := []string{
		`{"schemaVersion":1,"threadId":"t1","itemId":"i1","generation":"i1","dialectRevision":1,"transaction":"i1:07","method":"dalgona/document/snapshot","index":0,"count":1,"total":5,"payload":"aGVsbG8="}`,
		`{"schemaVersion":1,"threadId":"t1","itemId":"i1","generation":"i1","dialectRevision":1,"transaction":"other:7","method":"dalgona/document/snapshot","index":0,"count":1,"total":5,"payload":"aGVsbG8="}`,
		`{"schemaVersion":1,"threadId":"t1","itemId":"i1","generation":"i1","dialectRevision":1,"transaction":"i1:7","method":"dalgona/document/snapshot","index":1,"count":1,"total":5,"payload":"aGVsbG8="}`,
		`{"schemaVersion":1,"threadId":"t1","itemId":"i1","generation":"i1","dialectRevision":1,"transaction":"i1:7","method":"dalgona/document/snapshot","index":0,"count":1,"total":0,"payload":"aGVsbG8="}`,
		`{"schemaVersion":1,"threadId":"t1","itemId":"i1","generation":"i1","dialectRevision":1,"transaction":"i1:7","method":"dalgona/document/snapshot","index":0,"count":1,"total":6,"payload":"aGVsbG8="}`,
		`{"schemaVersion":1,"threadId":"t1","itemId":"i1","generation":"i1","dialectRevision":1,"transaction":"i1:7","method":"dalgona/document/source","index":0,"count":1,"total":5,"payload":"aGVsbG8="}`,
		`{"schemaVersion":2,"threadId":"t1","itemId":"i1","generation":"i1","dialectRevision":1,"transaction":"i1:7","method":"dalgona/document/snapshot","index":0,"count":1,"total":5,"payload":"aGVsbG8="}`,
	}
	for _, raw := range fragments {
		if _, err := DecodeDocumentFragment(jsontext.Value(raw)); err == nil {
			t.Errorf("fragment accepted, want rejection: %s", raw)
		}
	}
	assertOversizedDocumentFragmentsRejected(t)
	params := []string{
		`{"threadId":"t1","itemId":"i1","transaction":"i1:7"}`,
		`{"threadId":"t1","itemId":"i1","index":2}`,
		`{"threadId":"t1","itemId":"i1","transaction":"i1:7","index":0}`,
		`{"threadId":"","itemId":"i1"}`,
		`{"threadId":"t1","itemId":"i1","bogus":1}`,
	}
	for _, raw := range params {
		if _, err := decodeDocumentSnapshotParams(jsontext.Value(raw)); err == nil {
			t.Errorf("snapshot params accepted, want rejection: %s", raw)
		}
	}
}

func assertOversizedDocumentFragmentsRejected(t *testing.T) {
	t.Helper()
	bigFragment := DocumentFragment{
		SchemaVersion: 1, ThreadID: "t1", ItemID: "i1", Generation: "i1", DialectRevision: 1,
		Transaction: "i1:7", Method: MethodDocumentSnapshot, Index: 0, Count: 2,
		Total: DocumentFragmentBytes + 2, Payload: []byte(strings.Repeat("a", DocumentFragmentBytes+1)),
	}
	if _, err := DecodeDocumentFragment(marshalDocumentWire(t, bigFragment)); err == nil {
		t.Error("oversized fragment payload accepted, want rejection")
	}
	bigFragment.Total = 2*DocumentFragmentBytes + 1
	bigFragment.Payload = []byte("x")
	if _, err := DecodeDocumentFragment(marshalDocumentWire(t, bigFragment)); err == nil {
		t.Error("fragment total beyond capacity accepted, want rejection")
	}
}

func TestDocumentConvertersRoundTripMarksani(t *testing.T) {
	patch := marksani.Patch{
		Generation: "item-1", Base: 0, Revision: 1, Through: 12,
		Sealed: []marksani.Block{{
			ID: "item-1#0", Kind: marksani.Heading, Span: marksani.Span{Start: 0, End: 12}, Level: 1,
			Runs: []marksani.Run{{
				Kind: marksani.Text, Span: marksani.Span{Start: 0, End: 12}, Text: "Hi",
				Style: marksani.Strong | marksani.Emphasis, Grade: marksani.High, Reason: marksani.ReasonUnclosedEmphasis,
			}},
			Diagnostics: []marksani.Diagnostic{{Span: marksani.Span{Start: 0, End: 12}, Reason: marksani.ReasonUnclosedFence}},
		}},
	}
	converted, err := DocumentPatchFromMarksani("t1", "item-1", patch)
	if err != nil {
		t.Fatal(err)
	}
	raw := marshalDocumentWire(t, converted)
	if schemaErr := validateDalgona(t, "dalgona.document.patch.json", raw); schemaErr != nil {
		t.Fatalf("converted patch rejected by schema: %v", schemaErr)
	}
	var decoded DocumentPatch
	decoded, err = DecodeDocumentPatch(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got := marshalDocumentWire(t, decoded); string(got) != string(raw) {
		t.Errorf("converted patch round trip mismatch:\n%s\n%s", got, raw)
	}
	assertDocumentPatchMarksaniBack(t, decoded)
	if _, err := DocumentPatchFromMarksani("t1", "other", patch); err == nil {
		t.Error("generation mismatch patch accepted, want rejection")
	}
}

func assertDocumentPatchMarksaniBack(t *testing.T, decoded DocumentPatch) {
	t.Helper()
	back := decoded.Sealed[0].Marksani()
	if back.Kind != marksani.Heading || back.Level != 1 || len(back.Runs) != 1 || back.Runs[0].Grade != marksani.High || back.Runs[0].Style != marksani.Strong|marksani.Emphasis || back.Runs[0].Reason != marksani.ReasonUnclosedEmphasis {
		t.Errorf("Marksani() conversion = %+v", back)
	}
}
