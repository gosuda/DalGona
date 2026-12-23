package rpcserver

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dal/tool/patch"
	model "github.com/gosuda/dalgona/llm"
)

func TestPresetListAndSetRoundTrip(t *testing.T) {
	parallelRig(t)
	r := newRig(t, config.ApprovalYolo)
	if err := os.WriteFile(filepath.Join(r.home, "config.toml"), []byte("[presets.Focus]\ndefault = \"openai/gpt-test\"\nslow = \"openai/gpt-test\"\nsmol = \"openai/gpt-test\"\neffort = \"low\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.cfg.Config.Presets = map[string]config.PresetSpec{
		"Focus": {Name: "Focus", Default: "openai/gpt-test", Slow: "openai/gpt-test", Smol: "openai/gpt-test", Effort: "low"},
	}
	reopen(t, r)
	c := r.connect()

	var listed rpc.PresetListResult
	c.ok(rpc.MethodPresetList, map[string]any{}, &listed)
	if listed.Active != config.PresetBalanced || len(listed.Presets) < 4 {
		t.Fatalf("preset/list = %+v, want Balanced active and at least 4 presets", listed)
	}

	var updated rpc.PresetListResult
	c.ok(rpc.MethodPresetSet, map[string]any{"name": "Focus"}, &updated)
	if updated.Active != "Focus" {
		t.Fatalf("preset/set active = %q, want Focus", updated.Active)
	}
	if r.host.Config().Preset != "Focus" || r.host.Config().Model != "openai/gpt-test" {
		t.Fatalf("host config after preset/set = preset:%q model:%q", r.host.Config().Preset, r.host.Config().Model)
	}

	c.fails(rpc.MethodPresetSet, map[string]any{"name": ""}, rpc.CodeInvalidParams, "name is required")
	c.fails(rpc.MethodPresetSet, map[string]any{"name": "DoesNotExist"}, rpc.CodeInvalidParams, "unknown preset DoesNotExist")
}

func TestUsageReadAggregatesSpendAndQuotas(t *testing.T) {
	r, quotas := newPricedQuotaRig(t)
	c := r.connectWith(ServeOptions{Quotas: quotas})
	r.llm.push(llmReply{body: sseText("priced reply")})
	threadID := startThread(t, r, c, nil)
	startTurn(t, c, threadID, "hello")
	c.await("turn/completed", nil)

	var usage rpc.UsageReadResult
	c.ok(rpc.MethodUsageRead, map[string]any{"threadId": threadID}, &usage)
	assertUsageReadSummary(t, usage)
}

func newPricedQuotaRig(t *testing.T) (*rig, *auth.QuotaFetcher) {
	t.Helper()
	clearUsageProviderKeys(t, auth.QuotaProviders())
	quotaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"balance_infos":[{"currency":"CNY","total_balance":"42.00"}]}`))
	}))
	t.Cleanup(quotaServer.Close)

	r := newRig(t, config.ApprovalYolo)
	r.cfg.Config.Models = map[string]config.ModelSpec{
		"openai/gpt-test": {Price: &model.Price{InputMicros: 100_000_000, OutputMicros: 200_000_000}},
	}
	r.cfg.Config.UsageReservePct = 15
	reopen(t, r)

	store, err := auth.Load(t.Context(), r.home)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetAPIKey("deepseek", "sk-deepseek-test-12345678"); err != nil {
		t.Fatal(err)
	}
	quotas := auth.NewQuotaFetcher(auth.QuotaOptions{
		Store:     store,
		Client:    quotaServer.Client(),
		Endpoints: map[string]string{"deepseek": quotaServer.URL},
	})
	return r, quotas
}

func assertUsageReadSummary(t *testing.T, usage rpc.UsageReadResult) {
	t.Helper()
	if usage.ReservePct != 15 {
		t.Fatalf("reservePct = %d, want 15", usage.ReservePct)
	}
	if len(usage.Models) != 1 || usage.Models[0].InputTokens == 0 || usage.Models[0].OutputTokens == 0 {
		t.Fatalf("models = %+v, want 1 priced model row", usage.Models)
	}
	assertUsageCostsAndQuotas(t, usage)
}

func assertUsageCostsAndQuotas(t *testing.T, usage rpc.UsageReadResult) {
	t.Helper()
	if usage.TotalCostUSD == "0.0000" || usage.ThreadCostUSD != usage.TotalCostUSD {
		t.Fatalf("spend = total:%s thread:%s, want equal non-zero costs", usage.TotalCostUSD, usage.ThreadCostUSD)
	}
	if len(usage.Quotas) != 1 || usage.Quotas[0].Provider != "deepseek" || usage.Quotas[0].Status != auth.QuotaStatusOK {
		t.Fatalf("quotas = %+v, want ok deepseek quota", usage.Quotas)
	}
	want := rpc.QuotaBalance{Amount: 42, Currency: "CNY", Formatted: "42.00 CNY"}
	if bal := usage.Quotas[0].Balance; bal == nil || *bal != want {
		t.Fatalf("deepseek balance = %+v, want %+v", bal, want)
	}
}

func TestFlowQueryAndSymbolSearch(t *testing.T) {
	parallelRig(t)
	r := newRig(t, config.ApprovalYolo)
	writeTestFile(t, r.cwd, "lib.go", "package sample\n\nfunc ComputeScore(x int) int {\n\treturn x + 1\n}\n")
	writeTestFile(t, r.cwd, "caller.go", "package sample\n\nfunc RunScore() int {\n\treturn ComputeScore(4)\n}\n")
	c := r.connect()
	threadID := startThread(t, r, c, nil)

	var searched rpc.SymbolSearchResult
	c.ok(rpc.MethodSymbolSearch, map[string]any{"cwd": r.cwd, "query": "ComputeScore", "limit": 5}, &searched)
	if len(searched.Symbols) == 0 || searched.Symbols[0].Name != "ComputeScore" || searched.Symbols[0].Path != "lib.go" {
		t.Fatalf("symbol/search = %+v, want ComputeScore in lib.go", searched.Symbols)
	}

	var flow rpc.FlowQueryResult
	c.ok(rpc.MethodFlowQuery, map[string]any{"threadId": threadID, "symbol": "ComputeScore"}, &flow)
	if len(flow.Symbols) != 1 || flow.Symbols[0] != "ComputeScore" {
		t.Fatalf("flow symbols = %v, want [ComputeScore]", flow.Symbols)
	}
	if len(flow.Untouched) != 1 || flow.Untouched[0].Path != "caller.go" || flow.Untouched[0].Symbol != "RunScore" {
		t.Fatalf("flow untouched = %+v, want caller.go RunScore", flow.Untouched)
	}
}

func TestBtwAskIsZeroJournalAndHandoffCreatesChild(t *testing.T) {
	parallelRig(t)
	r := newRig(t, config.ApprovalYolo)
	c := r.connect()
	r.llm.push(llmReply{body: sseText("main turn answer")}, llmReply{body: sseText("side answer only")})
	threadID := startThread(t, r, c, nil)
	startTurn(t, c, threadID, "initial prompt")
	c.await("turn/completed", nil)

	before := readJournalState(t, r)
	var btw rpc.BtwAskResult
	c.ok(rpc.MethodBtwAsk, map[string]any{"threadId": threadID, "question": "quick check"}, &btw)
	if btw.Answer != "side answer only" || btw.Model != "openai/gpt-test" {
		t.Fatalf("btw/ask = %+v, want side answer only on openai/gpt-test", btw)
	}
	if !before.equal(readJournalState(t, r)) {
		t.Fatal("dalgona/btw/ask modified the journal")
	}

	var handed rpc.HandoffResult
	c.ok(rpc.MethodHandoff, map[string]any{"threadId": threadID, "goal": "continue refactoring"}, &handed)
	if handed.NewThreadID == "" || handed.NewThreadID == threadID {
		t.Fatalf("handoff newThreadId = %q, want distinct thread id", handed.NewThreadID)
	}
	if !strings.Contains(handed.Brief, "continue refactoring") {
		t.Fatalf("handoff brief = %q, want goal text", handed.Brief)
	}
}

func TestUndoFilesReportsAnUnprovenEditAsAnInvalidRequest(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	thread, err := r.host.Start(t.Context(), agent.ThreadSpec{})
	if err != nil {
		t.Fatal(err)
	}
	sha, err := r.cfg.Journal.PutBlob([]byte("new\n"))
	if err != nil {
		t.Fatal(err)
	}
	files := []event.FileChange{{Path: "a.txt", PostSHA: sha}}
	err = thread.Append(t.Context(),
		event.TurnStarted{TurnID: "u"},
		event.ToolStarted{TurnID: "u", CallID: "p", Tool: "patch", Class: "edit", Args: []byte(`{}`), Files: files},
		event.ToolCompleted{CallID: "p", Recovered: "none"},
		event.TurnCompleted{TurnID: "u", Status: "completed"},
	)
	if err != nil {
		t.Fatal(err)
	}
	reply := r.connect().call("dalgona/thread/undoFiles", map[string]any{"threadId": thread.ID(), "dryRun": true})
	if reply.Error == nil || reply.Error.Code != rpc.CodeInvalidRequest || !strings.Contains(reply.Error.Message, "no proven outcome") || len(reply.Error.Data) != 0 {
		t.Fatalf("unproven edit refusal: %+v", reply.Error)
	}
}

func undoFilesRig(t *testing.T) *rig {
	t.Helper()
	r := newRig(t, config.ApprovalYolo)
	r.cfg.Tools = func(context.Context, string, string) ([]tool.Tool, error) {
		return []tool.Tool{patch.New("replace")}, nil
	}
	reopen(t, r)
	return r
}

func TestUndoFilesRestoresLastTurnEdits(t *testing.T) {
	parallelRig(t)
	r := undoFilesRig(t)
	target := writeTestFile(t, r.cwd, "note.txt", "before line\n")
	args := `{"changes":[{"path":"note.txt","old":"before line","new":"after line"}]}`
	r.llm.push(llmReply{body: sseCall("call-edit-1", "patch", args)}, llmReply{body: sseText("edited")})

	c := r.connect()
	threadID := startThread(t, r, c, nil)
	startTurn(t, c, threadID, "edit note.txt")
	c.await("turn/completed", nil)
	if got := readFileText(t, target); got != "after line\n" {
		t.Fatalf("post-turn content = %q, want after line", got)
	}

	var dry rpc.UndoFilesResult
	c.ok(rpc.MethodUndoFiles, map[string]any{"threadId": threadID, "dryRun": true}, &dry)
	if dry.TurnID == "" || len(dry.Files) != 1 || dry.Files[0].Path != "note.txt" {
		t.Fatalf("dry-run undoFiles = %+v", dry)
	}
	if got := readFileText(t, target); got != "after line\n" {
		t.Fatalf("dry-run modified file to %q", got)
	}

	var applied rpc.UndoFilesResult
	c.ok(rpc.MethodUndoFiles, map[string]any{"threadId": threadID, "dryRun": false, "turnId": dry.TurnID}, &applied)
	if len(applied.Files) != 1 || applied.Files[0].RestoredSHA == "" {
		t.Fatalf("undoFiles = %+v", applied)
	}
	if got := readFileText(t, target); got != "before line\n" {
		t.Fatalf("restored content = %q, want before line", got)
	}
}

func TestUndoFilesResultCarriesTheFileMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits need a Unix host")
	}
	parallelRig(t)
	r := undoFilesRig(t)
	target := writeTestFile(t, r.cwd, "run.sh", "before line\n")
	if err := os.Chmod(target, 0o755); err != nil { //nolint:gosec // G302: executable fixture tests preserved file bits
		t.Fatal(err)
	}
	args := `{"changes":[{"path":"run.sh","old":"before line","new":"after line"}]}`
	r.llm.push(llmReply{body: sseCall("call-edit-1", "patch", args)}, llmReply{body: sseText("edited")})

	c := r.connect()
	threadID := startThread(t, r, c, nil)
	startTurn(t, c, threadID, "edit run.sh")
	c.await("turn/completed", nil)

	var dry rpc.UndoFilesResult
	c.ok(rpc.MethodUndoFiles, map[string]any{"threadId": threadID, "dryRun": true}, &dry)
	if dry.TurnID == "" || len(dry.Files) != 1 || dry.Files[0].Mode != "0755" {
		t.Fatalf("dry-run undoFiles = %+v, want one file with mode 0755", dry)
	}

	var applied rpc.UndoFilesResult
	c.ok(rpc.MethodUndoFiles, map[string]any{"threadId": threadID, "dryRun": false, "turnId": dry.TurnID}, &applied)
	if len(applied.Files) != 1 || applied.Files[0].Mode != "0755" {
		t.Fatalf("undoFiles = %+v, want one file with mode 0755", applied)
	}
}

type undoWindows struct {
	r        *rig
	first    *wireClient
	second   *wireClient
	threadID string
	note     string
	other    string
	created  string
	preview  rpc.UndoFilesResult
}

func openUndoWindows(t *testing.T) *undoWindows {
	t.Helper()
	r := undoFilesRig(t)
	w := &undoWindows{
		r:       r,
		note:    writeTestFile(t, r.cwd, "note.txt", "before line\n"),
		other:   writeTestFile(t, r.cwd, "other.txt", "other before\n"),
		created: filepath.Join(r.cwd, "created.txt"),
	}
	w.first = r.connect()
	w.second = r.connect()
	w.threadID = startThread(t, r, w.first, nil)
	var resumed rpc.ThreadResumeResponse
	w.second.ok("thread/resume", map[string]any{"threadId": w.threadID}, &resumed)
	w.completeTurn(t, w.first, "edit note.txt",
		llmReply{body: sseCall("edit-note", "patch", `{"changes":[{"path":"note.txt","old":"before line","new":"after line"}]}`)},
		llmReply{body: sseCall("create-file", "patch", `{"changes":[{"path":"created.txt","create":"created\n"}]}`)},
		llmReply{body: sseText("edited")})
	w.preview = w.readPreview(t, w.first)
	peer := w.readPreview(t, w.second)
	if peer.TurnID != w.preview.TurnID || len(w.preview.Files) != 2 {
		t.Fatalf("previews = %+v and %+v, want one turn with note.txt and created.txt", w.preview, peer)
	}
	return w
}

func (w *undoWindows) readPreview(t *testing.T, c *wireClient) rpc.UndoFilesResult {
	t.Helper()
	var preview rpc.UndoFilesResult
	c.ok(rpc.MethodUndoFiles, map[string]any{"threadId": w.threadID, "dryRun": true}, &preview)
	return preview
}

func (w *undoWindows) completeTurn(t *testing.T, c *wireClient, prompt string, replies ...llmReply) {
	t.Helper()
	w.r.llm.push(replies...)
	turnID := startTurn(t, c, w.threadID, prompt)
	c.await("turn/completed", func(m message) bool { return fieldOf(t, m.Params, "turn", "id") == turnID })
}

func (w *undoWindows) editOther(t *testing.T) rpc.UndoFilesResult {
	t.Helper()
	w.completeTurn(t, w.second, "edit other.txt",
		llmReply{body: sseCall("edit-other", "patch", `{"changes":[{"path":"other.txt","old":"other before","new":"other after"}]}`)},
		llmReply{body: sseText("edited other")})
	return w.readPreview(t, w.first)
}

func (w *undoWindows) confirm(c *wireClient, turnID string) message {
	return c.call(rpc.MethodUndoFiles, map[string]any{"threadId": w.threadID, "dryRun": false, "turnId": turnID})
}

func (w *undoWindows) requireFiles(t *testing.T, step, wantNote, wantOther string) {
	t.Helper()
	if got := readFileText(t, w.note); got != wantNote {
		t.Fatalf("%s: note.txt = %q, want %q", step, got, wantNote)
	}
	if got := readFileText(t, w.other); got != wantOther {
		t.Fatalf("%s: other.txt = %q, want %q", step, got, wantOther)
	}
	if got := readFileText(t, w.created); got != "created\n" {
		t.Fatalf("%s: created.txt = %q, want it kept", step, got)
	}
}

func (w *undoWindows) snapshotIdentities(t *testing.T) map[string]snapshotIdentity {
	t.Helper()
	return map[string]snapshotIdentity{
		w.note:    snapshotFileIdentity(t, w.note),
		w.other:   snapshotFileIdentity(t, w.other),
		w.created: snapshotFileIdentity(t, w.created),
	}
}

func (w *undoWindows) requireIdentitiesUnchanged(t *testing.T, step string, before map[string]snapshotIdentity) {
	t.Helper()
	after := w.snapshotIdentities(t)
	if len(after) != len(before) {
		t.Fatalf("%s: identity snapshot = %d files, want %d", step, len(after), len(before))
	}
	for path, want := range before {
		got, ok := after[path]
		if !ok {
			t.Fatalf("%s: %s missing from identity snapshot", step, path)
		}
		if !os.SameFile(want.info, got.info) || got.size != want.size || got.mode != want.mode || !got.modTime.Equal(want.modTime) {
			t.Fatalf("%s: %s identity changed: before size=%d mode=%v modTime=%v, after size=%d mode=%v modTime=%v", step, path, want.size, want.mode, want.modTime, got.size, got.mode, got.modTime)
		}
	}
}

func TestUndoFilesStalePreviewRefusesFromEveryWindow(t *testing.T) {
	w := openUndoWindows(t)
	w.editOther(t)
	w.requireFiles(t, "second turn", "after line\n", "other after\n")
	for _, c := range []*wireClient{w.first, w.second} {
		before := w.snapshotIdentities(t)
		requireStaleUndo(t, w.confirm(c, w.preview.TurnID))
		w.requireIdentitiesUnchanged(t, "stale confirm", before)
	}
	w.requireFiles(t, "stale confirm", "after line\n", "other after\n")
}

func TestUndoFilesApplyWithoutIdentitySelectsNoTurn(t *testing.T) {
	w := openUndoWindows(t)
	w.editOther(t)
	for _, c := range []*wireClient{w.first, w.second} {
		for _, params := range []map[string]any{
			{"threadId": w.threadID},
			{"threadId": w.threadID, "dryRun": false},
			{"threadId": w.threadID, "dryRun": false, "turnId": ""},
		} {
			c.fails(rpc.MethodUndoFiles, params, rpc.CodeInvalidParams, "turnId is required")
		}
	}
	w.requireFiles(t, "missing identity", "after line\n", "other after\n")
}

func TestUndoFilesRefreshedPreviewBindsTheLatestTurn(t *testing.T) {
	w := openUndoWindows(t)
	fresh := w.editOther(t)
	requireLaterUndoPreview(t, fresh, w.preview.TurnID, "other.txt")
	w.requireFiles(t, "second turn", "after line\n", "other after\n")
	requireUndoResult(t, w.confirm(w.first, fresh.TurnID), fresh.TurnID)
	w.requireFiles(t, "fresh confirm", "after line\n", "other before\n")
}

func TestUndoFilesFreshPreviewStillRefusesExternalEdits(t *testing.T) {
	w := openUndoWindows(t)
	w.completeTurn(t, w.second, "edit note.txt again",
		llmReply{body: sseCall("edit-note-again", "patch", `{"changes":[{"path":"note.txt","old":"after line","new":"third line"}]}`)},
		llmReply{body: sseText("edited again")})
	fresh := w.readPreview(t, w.first)
	requireLaterUndoPreview(t, fresh, w.preview.TurnID, "note.txt")
	writeTestFile(t, w.r.cwd, "note.txt", "external edit\n")
	requireUndoDriftRefusal(t, w.confirm(w.first, fresh.TurnID))
	w.requireFiles(t, "drift refusal", "external edit\n", "other before\n")
}

func requireLaterUndoPreview(t *testing.T, got rpc.UndoFilesResult, staleTurn, path string) {
	t.Helper()
	if got.TurnID == "" || got.TurnID == staleTurn || len(got.Files) != 1 || got.Files[0].Path != path {
		t.Fatalf("preview = %+v, want only %s from a turn later than %s", got, path, staleTurn)
	}
}

func requireUndoResult(t *testing.T, m message, turnID string) {
	t.Helper()
	if m.Error != nil {
		t.Fatalf("undoFiles failed: %+v", m.Error)
	}
	var restored rpc.UndoFilesResult
	if err := json.Unmarshal(m.Result, &restored); err != nil || restored.TurnID != turnID || len(restored.Files) != 1 {
		t.Fatalf("undoFiles = %s, err = %v, want one file from turn %s", m.Result, err, turnID)
	}
}

func requireUndoDriftRefusal(t *testing.T, m message) {
	t.Helper()
	if m.Error == nil || m.Error.Code != rpc.CodeInvalidRequest || !strings.Contains(m.Error.Message, "drifted") {
		t.Fatalf("external edit after a fresh preview: %+v, want a drift refusal", m.Error)
	}
}

func requireStaleUndo(t *testing.T, m message) {
	t.Helper()
	if m.Error == nil {
		t.Fatalf("undoFiles succeeded with %s, want stale_revision", m.Result)
	}
	refusedWith(t, m.Error, rpc.ErrorStaleRevision)
}

func (w *undoWindows) dryRun(c *wireClient) message {
	return c.call(rpc.MethodUndoFiles, map[string]any{"threadId": w.threadID, "dryRun": true})
}

func requireDriftData(t *testing.T, step string, m message, want string) {
	t.Helper()
	requireUndoDriftRefusal(t, m)
	if got := string(m.Error.Data); got != want {
		t.Fatalf("%s: drift data = %q, want %q", step, got, want)
	}
}

func TestUndoFilesDriftRefusalSaysWhetherTheTurnIsAlreadyUndone(t *testing.T) {
	w := openUndoWindows(t)
	if m := w.confirm(w.first, w.preview.TurnID); m.Error != nil {
		t.Fatalf("first undo refused: %+v", m.Error)
	}
	requireDriftData(t, "repeated apply", w.confirm(w.second, w.preview.TurnID), `{"restored":true}`)
	requireDriftData(t, "preview after the undo", w.dryRun(w.second), `{"restored":true}`)
	writeTestFile(t, w.r.cwd, "note.txt", "after line\n")
	requireDriftData(t, "one file back at the turn content", w.dryRun(w.first), `{"restored":false}`)
	writeTestFile(t, w.r.cwd, "note.txt", "external edit\n")
	requireDriftData(t, "external edit", w.dryRun(w.first), `{"restored":false}`)
	requireStaleUndo(t, w.confirm(w.first, "no-such-turn"))
}

type writeHookRunner struct {
	runner.Runner
	wrote func()
}

func (h writeHookRunner) WriteFile(ctx context.Context, path string, data []byte, perm fs.FileMode) error {
	err := h.Runner.WriteFile(ctx, path, data, perm)
	h.wrote()
	return err
}

func TestUndoFilesReportsAnIncompleteRollbackAsAnUnknownOutcome(t *testing.T) {
	parallelRig(t)
	r := undoFilesRig(t)
	writeTestFile(t, r.cwd, "note.txt", "before line\n")
	writeTestFile(t, r.cwd, "other.txt", "other before\n")
	var armed atomic.Bool
	replace := func() {
		if !armed.CompareAndSwap(true, false) {
			return
		}
		for _, name := range []string{"note.txt", "other.txt"} {
			if err := os.WriteFile(filepath.Join(r.cwd, name), []byte("replaced\n"), 0o600); err != nil {
				t.Error(err)
			}
		}
	}
	base := r.cfg.Runner
	r.cfg.Runner = func(ctx context.Context, id, name string) (runner.Runner, error) {
		local, err := base(ctx, id, name)
		if err != nil {
			return nil, err
		}
		return writeHookRunner{Runner: local, wrote: replace}, nil
	}
	reopen(t, r)
	c := r.connect()
	threadID := startThread(t, r, c, nil)
	r.llm.push(
		llmReply{body: sseCall("edit-note", "patch", `{"changes":[{"path":"note.txt","old":"before line","new":"after line"}]}`)},
		llmReply{body: sseCall("edit-other", "patch", `{"changes":[{"path":"other.txt","old":"other before","new":"other after"}]}`)},
		llmReply{body: sseText("edited")})
	startTurn(t, c, threadID, "edit both")
	c.await("turn/completed", nil)
	var preview rpc.UndoFilesResult
	c.ok(rpc.MethodUndoFiles, map[string]any{"threadId": threadID, "dryRun": true}, &preview)
	armed.Store(true)
	m := c.call(rpc.MethodUndoFiles, map[string]any{"threadId": threadID, "dryRun": false, "turnId": preview.TurnID})
	if m.Error == nil || m.Error.Code != rpc.CodeInternal || !strings.Contains(m.Error.Message, "rollback skipped a file: note.txt") {
		t.Fatalf("undo with a skipped rollback: %+v, want an internal error that names note.txt", m.Error)
	}
}

func TestTopologyReadMergesDaemonOrchestration(t *testing.T) {
	parallelRig(t)
	r := newRig(t, config.ApprovalYolo)
	c := r.connectWith(ServeOptions{
		TopologyHook: func(_ context.Context, threadID string) (rpc.TopologyReadResult, bool, error) {
			return rpc.TopologyReadResult{
				Recipe: "teamwork",
				Nodes: []rpc.TopologyNode{
					{ID: "worker-a", Label: "worker-a", Role: "builder", State: "running", Needs: []string{threadID}},
					{ID: "worker-b", Label: "worker-b", Role: "reviewer", State: "done", Needs: []string{"worker-a"}},
				},
				Edges: []rpc.TopologyEdge{
					{From: threadID, To: "worker-a", Kind: "needs"},
					{From: "worker-a", To: "worker-b", Kind: "needs"},
				},
			}, true, nil
		},
	})
	threadID := startThread(t, r, c, nil)

	var topo rpc.TopologyReadResult
	c.ok(rpc.MethodTopologyRead, map[string]any{"threadId": threadID}, &topo)
	if topo.Recipe != "teamwork" || topo.ActiveCount != 1 || topo.DoneCount != 1 || topo.FailedCount != 0 {
		t.Fatalf("topology = %+v, want teamwork active:1 done:1 failed:0", topo)
	}
	if len(topo.Nodes) != 3 || len(topo.Edges) != 2 || !strings.Contains(topo.D2Source, "worker-a") {
		t.Fatalf("merged topology nodes=%d edges=%d d2=%q", len(topo.Nodes), len(topo.Edges), topo.D2Source)
	}
}

func TestThreadExportMarkdownAndJSON(t *testing.T) {
	parallelRig(t)
	r := newRig(t, config.ApprovalYolo)
	c := r.connect()
	r.llm.push(llmReply{body: sseText("exported response")})
	threadID := startThread(t, r, c, nil)
	startTurn(t, c, threadID, "export question")
	c.await("turn/completed", nil)

	var md rpc.ThreadExportResult
	c.ok(rpc.MethodThreadExport, map[string]any{"threadId": threadID, "format": "markdown"}, &md)
	if !strings.HasSuffix(md.Filename, ".md") || !strings.Contains(md.Content, "export question") || !strings.Contains(md.Content, "exported response") {
		t.Fatalf("markdown export = filename:%q content:%q", md.Filename, md.Content)
	}

	var js rpc.ThreadExportResult
	c.ok(rpc.MethodThreadExport, map[string]any{"threadId": threadID, "format": "json"}, &js)
	if !strings.HasSuffix(js.Filename, ".json") {
		t.Fatalf("json export filename = %q", js.Filename)
	}
	var decoded rpc.Thread
	if err := json.Unmarshal([]byte(js.Content), &decoded); err != nil || decoded.ID != threadID {
		t.Fatalf("json export decode = %+v, err=%v", decoded, err)
	}
	c.fails(rpc.MethodThreadExport, map[string]any{"threadId": threadID, "format": "yaml"}, rpc.CodeInvalidParams, "format must be markdown, json or context")
}

func TestBugBundleRedactsAndRespectsSubmitConsent(t *testing.T) {
	parallelRig(t)
	r := newRig(t, config.ApprovalYolo)
	var submitCalls atomic.Int32
	var submittedBody string
	c := r.connectWith(ServeOptions{
		BugSubmit: func(_ context.Context, req BugSubmitRequest) (string, error) {
			submitCalls.Add(1)
			submittedBody = req.Body
			return "https://github.com/gosuda/dalgona/issues/999", nil
		},
	})
	fakeOpenAI := "sk-proj-" + "abc1234567890XYZ987654321"
	fakeGitHub := "ghp_" + "0123456789abcdef0123456789abcdef0123"
	fakeEmail := "alice.dev@example.com"
	fakeBearer := "Bearer supersecrettoken987654"
	note := "failed with " + fakeOpenAI + " and " + fakeGitHub + " by " + fakeEmail + " header " + fakeBearer + " in " + r.cwd

	var local rpc.BugBundleResult
	c.ok(rpc.MethodBugBundle, map[string]any{"note": note, "submit": false}, &local)
	if submitCalls.Load() != 0 {
		t.Fatalf("submit=false invoked BugSubmit %d times, want 0", submitCalls.Load())
	}
	if local.IssueURL != "" || local.BundlePath == "" || local.RedactedCount < 4 {
		t.Fatalf("local bug/bundle = %+v, want bundlePath, empty issueUrl, redactedCount>=4", local)
	}
	assertNoSensitiveLeak(t, "bundle", readFileText(t, local.BundlePath), fakeOpenAI, fakeGitHub, fakeEmail, "supersecrettoken987654", r.cwd)
	assertNoSensitiveLeak(t, "preview reply", local.Title+local.Body, fakeOpenAI, fakeGitHub, fakeEmail, "supersecrettoken987654", r.cwd)

	var remote rpc.BugBundleResult
	c.ok(rpc.MethodBugBundle, map[string]any{"submit": true, "bundlePath": local.BundlePath, "digest": local.Digest}, &remote)
	if submitCalls.Load() != 1 || remote.IssueURL != "https://github.com/gosuda/dalgona/issues/999" {
		t.Fatalf("submit=true calls=%d result=%+v", submitCalls.Load(), remote)
	}
	assertNoSensitiveLeak(t, "submitted issue body", submittedBody, fakeOpenAI, fakeGitHub, fakeEmail, "supersecrettoken987654")
}

func assertNoSensitiveLeak(t *testing.T, label, content string, secrets ...string) {
	t.Helper()
	for _, secret := range secrets {
		if strings.Contains(content, secret) {
			t.Fatalf("%s leaked sensitive text %q in:\n%s", label, secret, content)
		}
	}
}

func TestLSPQueryDefaultAndHookAndOnThreadStarted(t *testing.T) {
	parallelRig(t)
	r := newRig(t, config.ApprovalYolo)
	var startedCount atomic.Int32
	c := r.connectWith(ServeOptions{
		OnThreadStarted: func(_ context.Context, thread *agent.Thread) {
			if thread != nil && thread.ID() != "" {
				startedCount.Add(1)
			}
		},
	})
	_ = startThread(t, r, c, nil)
	if startedCount.Load() != 1 {
		t.Fatalf("OnThreadStarted calls = %d, want 1", startedCount.Load())
	}

	var unavailable rpc.LSPQueryResult
	c.ok(rpc.MethodLSPQuery, map[string]any{"op": "hover", "path": "main.go", "line": 1, "col": 1}, &unavailable)
	if unavailable.Available {
		t.Fatalf("standalone lsp/query = %+v, want available=false", unavailable)
	}
	c.fails(rpc.MethodLSPQuery, map[string]any{"op": "rename", "path": "main.go"}, rpc.CodeInvalidParams, "op must be hover, definition, references, or diagnostics")

	withLSP := r.connectWith(ServeOptions{
		LSPQuery: func(_ context.Context, p rpc.LSPQueryParams) (rpc.LSPQueryResult, error) {
			return rpc.LSPQueryResult{Available: true, Hover: "func " + p.Path}, nil
		},
	})
	var hovered rpc.LSPQueryResult
	withLSP.ok(rpc.MethodLSPQuery, map[string]any{"op": "hover", "path": "main.go", "line": 2, "col": 3}, &hovered)
	if !hovered.Available || hovered.Hover != "func main.go" {
		t.Fatalf("hooked lsp/query = %+v", hovered)
	}
}

func TestFileChangeEmitsASTSummaryOnItemCompleted(t *testing.T) {
	parallelRig(t)
	r := newRig(t, config.ApprovalYolo)
	editStyleTools(t, r)
	writeWorkspaceFile(t, r, "calc.go", "package calc\n\nfunc InRange(n, limit int) bool {\n\treturn n <= limit\n}\n")
	r.llm.push(
		llmReply{body: sseCall("sig1", "patch", `{"changes":[{"path":"calc.go","old":"func InRange(n, limit int) bool","new":"func InRange(n, limit int64) bool"}]}`)},
		llmReply{body: sseText("updated signature")},
		llmReply{body: sseCall("body1", "patch", `{"changes":[{"path":"calc.go","old":"return n <= limit","new":"return n < limit"}]}`)},
		llmReply{body: sseText("updated bound")},
	)
	c := r.connect()
	threadID := startThread(t, r, c, nil)

	startTurn(t, c, threadID, "change signature")
	sigSummary := mustCompletedASTSummary(t, c.collect(), "sig1")
	assertSignatureASTSummary(t, sigSummary)

	startTurn(t, c, threadID, "change operator")
	bodySummary := mustCompletedASTSummary(t, c.collect(), "body1")
	assertOperatorBodyASTSummary(t, bodySummary)
}

func mustCompletedASTSummary(t *testing.T, msgs []message, itemID string) *rpc.ASTDiffSummary {
	t.Helper()
	for _, m := range msgs {
		if m.Method != "item/completed" {
			continue
		}
		var note struct {
			Item struct {
				ID      string `json:"id"`
				Type    string `json:"type"`
				Changes []struct {
					Path       string              `json:"path"`
					ASTSummary *rpc.ASTDiffSummary `json:"astSummary"`
				} `json:"changes"`
			} `json:"item"`
		}
		mustUnmarshal(t, m.Params, &note)
		if note.Item.ID != itemID {
			continue
		}
		if note.Item.Type != rpc.KindFileChange || len(note.Item.Changes) != 1 || note.Item.Changes[0].ASTSummary == nil {
			t.Fatalf("item %s = %+v, want fileChange with non-nil astSummary", itemID, note.Item)
		}
		return note.Item.Changes[0].ASTSummary
	}
	t.Fatalf("no item/completed for %s", itemID)
	return nil
}

func assertSignatureASTSummary(t *testing.T, sum *rpc.ASTDiffSummary) {
	t.Helper()
	if sum.Language != "go" || len(sum.Symbols) != 1 {
		t.Fatalf("signature astSummary = %+v, want go with 1 symbol delta", sum)
	}
	sym := sum.Symbols[0]
	if sym.Name != "InRange" || sym.Change != "signature" {
		t.Fatalf("symbol delta = %+v, want InRange with change=signature", sym)
	}
	if sum.ImportsAdded == nil || sum.ImportsRemoved == nil || sum.CallsChanged == nil {
		t.Fatalf("astSummary slices must be non-nil: %+v", sum)
	}
}

func assertOperatorBodyASTSummary(t *testing.T, sum *rpc.ASTDiffSummary) {
	t.Helper()
	if sum.Language != "go" || sum.CollapseBody {
		t.Fatalf("body astSummary = %+v, want go with collapseBody=false", sum)
	}
	if len(sum.Symbols) != 0 {
		t.Fatalf("body astSummary symbols = %+v, want none", sum.Symbols)
	}
}

func TestBugBundleTitleFailsClosedAndTruncatesUTF8ByRune(t *testing.T) {
	t.Parallel()
	cfg := config.Config{Product: config.ProductDalgona}
	secretNote := "raw-secret-token-should-not-appear"
	failedTitle := bugBundleTitleWith(cfg, secretNote, 2, func(string) (string, int, error) {
		return "", 0, errors.New("masker failed")
	})
	if strings.Contains(failedTitle, secretNote) || !strings.Contains(failedTitle, "(redacted bundle)") {
		t.Fatalf("failed redaction title = %q, want generic redacted title without raw note", failedTitle)
	}

	for _, multibyte := range []string{strings.Repeat("가", 220), "a" + strings.Repeat("가", 220)} {
		truncated := bugBundleTitleWith(cfg, multibyte, 0, func(raw string) (string, int, error) {
			return raw, 0, nil
		})
		if !utf8.ValidString(truncated) || len(truncated) > rpc.BugBundleMaxTitleBytes || len(truncated) <= rpc.BugBundleMaxTitleBytes-utf8.UTFMax {
			t.Fatalf("truncated title is %d bytes, valid=%v: %q", len(truncated), utf8.ValidString(truncated), truncated)
		}
	}
}

func writeTestFile(t *testing.T, root, rel, content string) string {
	t.Helper()
	path := filepath.Join(root, rel)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func readFileText(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

type snapshotIdentity struct {
	info    os.FileInfo
	size    int64
	mode    os.FileMode
	modTime time.Time
}

func snapshotFileIdentity(t *testing.T, path string) snapshotIdentity {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return snapshotIdentity{
		info:    info,
		size:    info.Size(),
		mode:    info.Mode(),
		modTime: info.ModTime(),
	}
}

type authorizedWorkspaceFixture struct {
	client   *wireClient
	rootCwd  string
	outside  string
	thread   string
	lspCalls *atomic.Int32
}

func setupAuthorizedWorkspaceTest(t *testing.T) authorizedWorkspaceFixture {
	t.Helper()
	r := newRig(t, config.ApprovalYolo)
	outside := t.TempDir()
	writeTestFile(t, outside, "secret.go", "package secret\n\nfunc SecretOutside() {}\n")
	writeTestFile(t, r.cwd, "inside.go", "package inside\n\nfunc InsideSym() {}\n")
	if err := os.Symlink(outside, filepath.Join(r.cwd, "escape")); err != nil {
		t.Fatal(err)
	}
	threadDir := filepath.Join(r.cwd, "sub")
	if err := os.MkdirAll(threadDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, threadDir, "sub.go", "package sub\n\nfunc SubSym() {}\n")
	var lspCalls atomic.Int32
	c := r.connectWith(ServeOptions{
		LSPQuery: func(_ context.Context, p rpc.LSPQueryParams) (rpc.LSPQueryResult, error) {
			lspCalls.Add(1)
			return rpc.LSPQueryResult{Available: true, Hover: p.Cwd}, nil
		},
	})
	_ = startThread(t, r, c, map[string]any{"cwd": threadDir})
	return authorizedWorkspaceFixture{client: c, rootCwd: r.cwd, outside: outside, thread: threadDir, lspCalls: &lspCalls}
}

func TestSymbolSearchAndLSPQueryConfineCwdToAuthorizedRoots(t *testing.T) {
	parallelRig(t)
	fx := setupAuthorizedWorkspaceTest(t)

	for _, bad := range []string{fx.outside, filepath.Join(fx.rootCwd, "escape")} {
		symErr := fx.client.call(rpc.MethodSymbolSearch, map[string]any{"cwd": bad, "query": "Secret"})
		if symErr.Error == nil || symErr.Error.Code != rpc.CodeInvalidParams {
			t.Fatalf("symbolSearch(%q) = %+v, want -32602", bad, symErr)
		}
		lspErr := fx.client.call(rpc.MethodLSPQuery, map[string]any{"cwd": bad, "op": "hover", "path": "secret.go", "line": 1, "col": 1})
		if lspErr.Error == nil || lspErr.Error.Code != rpc.CodeInvalidParams {
			t.Fatalf("lspQuery(%q) = %+v, want -32602", bad, lspErr)
		}
	}
	if fx.lspCalls.Load() != 0 {
		t.Fatalf("LSPQuery hook ran %d times on unauthorized cwd, want 0", fx.lspCalls.Load())
	}

	var okSearch rpc.SymbolSearchResult
	fx.client.ok(rpc.MethodSymbolSearch, map[string]any{"cwd": fx.thread, "query": "SubSym"}, &okSearch)
	if len(okSearch.Symbols) != 1 || okSearch.Symbols[0].Name != "SubSym" {
		t.Fatalf("authorized subdir symbolSearch = %+v, want SubSym", okSearch.Symbols)
	}
}

func TestDeadlinesEnforcedOnBtwUndoHandoffAndPresetSet(t *testing.T) {
	parallelRig(t)
	r := newRig(t, config.ApprovalYolo)
	s := &server{host: r.host, ctx: t.Context(), log: slog.New(slog.DiscardHandler)}
	cancelledCtx, cancel := context.WithCancel(t.Context())
	cancel()

	cases := []struct {
		name   string
		params string
	}{
		{rpc.MethodBtwAsk, `{"threadId":"missing","question":"hi"}`},
		{rpc.MethodUndoFiles, `{"threadId":"missing"}`},
		{rpc.MethodHandoff, `{"threadId":"missing"}`},
		{rpc.MethodPresetSet, `{"name":"DoesNotExist"}`},
	}
	for _, tc := range cases {
		h, ok := methods[tc.name]
		if !ok {
			t.Fatalf("method %s not registered", tc.name)
		}
		_, err := h(s, cancelledCtx, jsontext.Value(tc.params))
		data, native := rpc.ErrorDataOf(err)
		if !native || data.Kind != rpc.ErrorCancelled {
			t.Fatalf("%s with cancelled ctx returned (%#v, native=%v data=%+v), want deadline wrapper native cancelled", tc.name, err, native, data)
		}
	}
}

func TestBtwAskCancelRequestStopsSlowStream(t *testing.T) {
	gate := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-gate:
		default:
			close(gate)
		}
	})
	r := newRig(t, config.ApprovalYolo)
	r.llm.push(llmReply{body: sseText("main")}, llmReply{gate: gate, body: sseText("late")})
	c := r.connect()
	threadID := startThread(t, r, c, nil)
	startTurn(t, c, threadID, "hello")
	c.await("turn/completed", nil)

	s := &server{host: r.host, ctx: t.Context(), log: slog.New(slog.DiscardHandler)}
	cancelCtx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err := methods[rpc.MethodBtwAsk](s, cancelCtx, jsontext.Value(`{"threadId":"`+threadID+`","question":"slow"}`))
	data, native := rpc.ErrorDataOf(err)
	if !native || data.Kind != rpc.ErrorCancelled {
		t.Fatalf("btw/ask timed-out/cancelled error = %#v native=%v data=%+v, want native cancelled", err, native, data)
	}
}
