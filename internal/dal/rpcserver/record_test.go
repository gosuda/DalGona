package rpcserver

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"flag"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/journal"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/tool"
	asktool "github.com/gosuda/dalgona/internal/dal/tool/ask"
	"github.com/gosuda/dalgona/internal/dal/tool/exec"
	"github.com/gosuda/dalgona/internal/dal/tool/patch"
	"github.com/gosuda/dalgona/internal/dal/tool/read"
)

var updateRows = flag.Bool("update-rows", false, "rewrite the shared tool row fixtures from live records")

const (
	rowFixture  = "../tool/ask/testdata/rows/tool-rows.json"
	probeValue  = "fixture-token-value"
	maskedProbe = "{{secret:DAL_FIXTURE_TOKEN}}"
)

const (
	oneQuestion = `{"questions":[{"header":"Storage","question":"Where should drafts live?","options":[{"label":"Disk","description":"Survives a restart."},{"label":"Memory","description":"Clears on exit."}]}]}`
	twoQuestion = `{"questions":[{"header":"Storage","question":"Where should drafts live?","options":[{"label":"Disk","description":"Survives a restart."},{"label":"Memory","description":"Clears on exit."}]},` +
		`{"header":"Theme","question":"Which theme?","options":[{"label":"Dark","description":"Dim."},{"label":"Light","description":"Bright."}]}]}`
)

type recordRun struct {
	t        *testing.T
	r        *rig
	c        *wireClient
	threadID string
	raw      map[string]jsontext.Value
}

type wantRecord struct {
	kind, status, target, diagnostic, resolution string
	questions                                    int
}

var wantRecords = map[string]wantRecord{
	"run-ok":          {kind: rpc.KindCommand, status: rpc.StatusCompleted, target: "echo ready"},
	"run-fail":        {kind: rpc.KindCommand, status: rpc.StatusFailed, target: "stat " + maskedProbe, diagnostic: maskedProbe},
	"read-ok":         {kind: rpc.KindDynamic, status: rpc.StatusCompleted, target: "a.txt"},
	"read-missing":    {kind: rpc.KindDynamic, status: rpc.StatusFailed, target: "missing.txt", diagnostic: "missing.txt"},
	"edit-ok":         {kind: rpc.KindFileChange, status: rpc.StatusCompleted, target: "a.txt"},
	"edit-fail":       {kind: rpc.KindFileChange, status: rpc.StatusDeclined, target: "a.txt", diagnostic: "old is not in a.txt"},
	"ask-answered":    {kind: rpc.KindDynamic, status: rpc.StatusCompleted, questions: 2, resolution: "answered"},
	"ask-skipped":     {kind: rpc.KindDynamic, status: rpc.StatusCompleted, questions: 2, resolution: "skipped"},
	"ask-dismissed":   {kind: rpc.KindDynamic, status: rpc.StatusCompleted, questions: 1, resolution: "dismissed"},
	"ask-declined":    {kind: rpc.KindDynamic, status: rpc.StatusFailed, questions: 1, resolution: "declined"},
	"ask-timed-out":   {kind: rpc.KindDynamic, status: rpc.StatusCompleted, questions: 1, resolution: "timedOut"},
	"ask-interrupted": {kind: rpc.KindDynamic, status: rpc.StatusFailed, questions: 1, resolution: "interrupted"},
}

func newRecordRun(t *testing.T) *recordRun {
	t.Helper()
	t.Setenv("DAL_FIXTURE_TOKEN", probeValue)
	r := newRig(t, config.ApprovalYolo)
	r.cfg.Tools = func(context.Context, string, string) ([]tool.Tool, error) {
		return []tool.Tool{read.New(), exec.New(), patch.New("replace")}, nil
	}
	if err := r.host.Close(); err != nil {
		t.Fatal(err)
	}
	r.openHost()
	writeWorkspaceFile(t, r, "a.txt", "one\ntwo\n")
	run := &recordRun{t: t, r: r, c: r.connect(), raw: map[string]jsontext.Value{}}
	run.threadID = startThread(t, r, run.c, nil)
	return run
}

func (run *recordRun) script(calls ...[3]string) {
	for _, call := range calls {
		run.r.llm.push(llmReply{body: sseCall(call[0], call[1], call[2])})
	}
}

func (run *recordRun) keep(m message) rpc.Item {
	run.t.Helper()
	var note struct {
		Item jsontext.Value `json:"item"`
	}
	mustUnmarshal(run.t, m.Params, &note)
	item := itemOf(run.t, m)
	run.raw[item.ID] = note.Item
	return item
}

func (run *recordRun) turn(answer func(callID string, request message)) {
	run.t.Helper()
	startTurn(run.t, run.c, run.threadID, "run the tools")
	deadline := time.After(waitLimit)
	for {
		select {
		case request := <-run.c.requests:
			answer(fieldOf(run.t, request.Params, "itemId"), request)
		case m := <-run.c.notes:
			if m.Method == methodItemCompleted {
				run.keep(m)
			}
			if m.Method == methodTurnCompleted {
				return
			}
		case <-deadline:
			run.t.Fatal("turn did not complete")
		}
	}
}

func (run *recordRun) answer(callID string, request message) {
	run.t.Helper()
	switch callID {
	case "ask-answered":
		run.c.respond(request.ID, `{"answers":{"q1":{"answers":["Disk"]},"q2":{"answers":["Dark"]}}}`)
	case "ask-skipped":
		run.c.respond(request.ID, `{"answers":{"q1":{"answers":[]},"q2":{"answers":[]}}}`)
	case "ask-dismissed":
		run.c.respond(request.ID, `{"answers":{}}`)
	case "ask-declined":
		run.c.send(message{ID: request.ID, Error: &rpc.RPCError{Code: rpc.CodeInternal, Message: "cannot show"}})
	case "ask-timed-out":
		run.expire()
	case "ask-interrupted":
		run.c.ok("turn/interrupt", map[string]any{"threadId": run.threadID, "turnId": fieldOf(run.t, request.Params, "turnId")}, nil)
	}
}

func (run *recordRun) expire() {
	run.t.Helper()
	thread, err := run.r.host.Resume(run.t.Context(), run.threadID)
	if err != nil {
		run.t.Fatal(err)
	}
	updates := thread.Subscribe()
	deadline := time.After(waitLimit)
	for {
		select {
		case update := <-updates:
			if update.Kind != agent.UpdateQuestion || update.Question.Resolved {
				continue
			}
			if err := thread.AnswerQuestion(update.Question.RequestID, asktool.Reply{Outcome: asktool.OutcomeTimedOut}); err != nil {
				run.t.Fatal(err)
			}
			return
		case <-deadline:
			run.t.Fatal("question never reached the subscriber")
		}
	}
}

func (run *recordRun) pendingAsk() rpc.Item {
	run.t.Helper()
	run.script([3]string{"ask-restart", asktool.Name, twoQuestion})
	startTurn(run.t, run.c, run.threadID, "ask before the crash")
	started := run.c.await(methodItemStarted, func(m message) bool { return itemOf(run.t, m).ID == "ask-restart" })
	awaitInputRequest(run.t, run.c)
	return run.keep(started)
}

func requireRecord(t *testing.T, id string, item rpc.Item) {
	t.Helper()
	want := wantRecords[id]
	got := wantRecord{kind: item.Type, status: item.Status, target: item.Target, questions: item.Questions, resolution: item.Resolution, diagnostic: want.diagnostic}
	if item.Type == rpc.KindFileChange {
		got.target = filepath.Base(item.Target)
	}
	if got != want || !strings.Contains(item.Diagnostic, want.diagnostic) || want.diagnostic == "" && item.Diagnostic != "" {
		t.Fatalf("%s record = %+v diagnostic %q, want %+v", id, got, item.Diagnostic, want)
	}
}

func readRecords(t *testing.T, c *wireClient, threadID string) map[string]rpc.Item {
	t.Helper()
	var response rpc.ThreadReadResponse
	c.ok("thread/read", map[string]any{"threadId": threadID, "includeTurns": true}, &response)
	items := map[string]rpc.Item{}
	for _, turn := range response.Thread.Turns {
		for _, item := range turn.Items {
			items[item.ID] = item
		}
	}
	return items
}

func requireSameFacts(t *testing.T, id string, got, want rpc.Item) {
	t.Helper()
	if got.Target != want.Target || got.Diagnostic != want.Diagnostic || got.Questions != want.Questions || got.Resolution != want.Resolution || got.Status != want.Status {
		t.Fatalf("%s reread as %+v, want %+v", id, got, want)
	}
}

func (run *recordRun) crash() *wireClient {
	run.t.Helper()
	home := run.t.TempDir()
	copyHome(run.t, run.r.home, home)
	store, err := journal.Open(home)
	if err != nil {
		run.t.Fatal(err)
	}
	run.t.Cleanup(func() { _ = store.Close() })
	credentials, err := auth.Load(run.t.Context(), home)
	if err != nil {
		run.t.Fatal(err)
	}
	run.r.cfg.Journal, run.r.cfg.Auth, run.r.cfg.Config.Home = store, credentials, home
	run.r.openHost()
	c := run.r.connect()
	var resumed rpc.ThreadResumeResponse
	c.ok("thread/resume", map[string]any{"threadId": run.threadID}, &resumed)
	return c
}

func skipCrashCopy(name, rel string) bool {
	return strings.HasPrefix(rel, "state.db") || name == "lock" || strings.HasSuffix(name, ".lock") || strings.Contains(rel, "runs")
}

func copyHome(t *testing.T, from, to string) {
	t.Helper()
	source, err := os.OpenRoot(from)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	err = fs.WalkDir(source.FS(), ".", func(rel string, entry fs.DirEntry, err error) error {
		return copyHomeEntry(source, to, rel, entry, err)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func copyHomeEntry(source *os.Root, to, rel string, entry fs.DirEntry, walkErr error) error {
	if walkErr != nil {
		return walkErr
	}
	if rel == "." {
		return nil
	}
	name := entry.Name()
	if skipCrashCopy(name, rel) && entry.IsDir() {
		return fs.SkipDir
	}
	if skipCrashCopy(name, rel) {
		return nil
	}
	target := filepath.Join(to, rel)
	if entry.IsDir() {
		return os.MkdirAll(target, 0o700)
	}
	data, err := source.ReadFile(rel)
	if err != nil {
		return err
	}
	return os.WriteFile(target, data, 0o600)
}

func awaitRecovered(t *testing.T, c *wireClient, threadID, itemID string) map[string]rpc.Item {
	t.Helper()
	deadline := time.Now().Add(waitLimit)
	for {
		items := readRecords(t, c, threadID)
		if status := items[itemID].Status; status != rpc.StatusInProgress || time.Now().After(deadline) {
			return items
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestServeToolRecordsStayInspectableAfterRestart(t *testing.T) {
	run := newRecordRun(t)
	run.script(
		[3]string{"run-ok", "exec", `{"command":"echo ready"}`},
		[3]string{"run-fail", "exec", `{"command":"stat ` + probeValue + `"}`},
		[3]string{"read-ok", "read", `{"path":"a.txt"}`},
		[3]string{"read-missing", "read", `{"path":"missing.txt"}`},
		[3]string{"edit-ok", "patch", `{"changes":[{"path":"a.txt","old":"one","new":"uno"}]}`},
		[3]string{"edit-fail", "patch", `{"changes":[{"path":"a.txt","old":"absent","new":"x"}]}`},
		[3]string{"ask-answered", asktool.Name, twoQuestion},
		[3]string{"ask-skipped", asktool.Name, twoQuestion},
		[3]string{"ask-dismissed", asktool.Name, oneQuestion},
		[3]string{"ask-declined", asktool.Name, oneQuestion},
		[3]string{"ask-timed-out", asktool.Name, oneQuestion},
	)
	run.r.llm.push(llmReply{body: sseText("done")})
	run.turn(run.answer)
	run.script([3]string{"ask-interrupted", asktool.Name, oneQuestion})
	run.turn(run.answer)
	for id := range wantRecords {
		if strings.Contains(string(run.raw[id]), probeValue) {
			t.Fatalf("%s leaks the token: %s", id, run.raw[id])
		}
		var item rpc.Item
		mustUnmarshal(t, run.raw[id], &item)
		requireRecord(t, id, item)
	}
	pending := run.pendingAsk()
	requireSameFacts(t, "ask-restart", pending, rpc.Item{Status: rpc.StatusInProgress, Questions: 2})
	reopened := run.r.connect()
	var resumed rpc.ThreadResumeResponse
	reopened.ok("thread/resume", map[string]any{"threadId": run.threadID}, &resumed)
	requireSameFacts(t, "ask-restart", readRecords(t, reopened, run.threadID)["ask-restart"], pending)
	restarted := awaitRecovered(t, run.crash(), run.threadID, "ask-restart")
	for id := range wantRecords {
		var live rpc.Item
		mustUnmarshal(t, run.raw[id], &live)
		requireSameFacts(t, id, restarted[id], live)
	}
	requireSameFacts(t, "ask-restart", restarted["ask-restart"], rpc.Item{Status: rpc.StatusFailed, Questions: 2, Resolution: "interrupted", Diagnostic: asktool.TextRestarted})
	if *updateRows {
		run.writeRows()
	}
}

func TestToolRecordDiagnosticNamesTheFirstReadableFailureLine(t *testing.T) {
	t.Parallel()
	key := "AKIA" + strings.Repeat("Q", 16)
	hidden, _ := redactScannedSecrets(key)
	spill := &event.Spill{Path: "/work/app/runs/out", Bytes: 70000, SHA256: strings.Repeat("a", 64)}
	head := strings.Repeat("a", diagnosticLimit-13)
	for _, tc := range []struct {
		name, tool, class, output, want string
		spill                           *event.Spill
	}{
		{name: "tagged snapshot header", tool: "read", output: "[a.txt#0B3E8897]\nread failed", want: "read failed"},
		{name: "escape-only first line", tool: "read", output: "\x1b[0m\nerror: boom", want: "error: boom"},
		{name: "escape across the cut", tool: "read", output: head + "\x1b[31m" + strings.Repeat("b", 40), want: head + "bb[truncated]"},
		{name: "credential split by colour", tool: "read", output: "key AKIA\x1b[1m" + strings.Repeat("Q", 16), want: "key " + hidden},
		{name: "spilled eval preview", tool: "eval", output: `{"status":"failed","error":{"message":"bo`, spill: spill},
		{name: "spilled task preview", tool: "task", output: `{"data":"xx`, spill: spill},
		{name: "eval refused before it ran", tool: "eval", output: "eval: code is required", want: "eval: code is required"},
		{name: "spilled MCP tool named eval", tool: "srv__eval", class: "remote", output: "upstream refused", want: "upstream refused", spill: spill},
		{name: "spilled MCP tool named task", tool: "srv__task", class: "remote", output: "upstream refused", want: "upstream refused", spill: spill},
	} {
		tr := newTracker("thread", nil, nil, nil, slog.New(slog.DiscardHandler))
		turns, _ := tr.collectSourced([]event.Seqd{
			{Seq: 1, Event: event.TurnStarted{TurnID: "turn"}},
			{Seq: 2, Event: event.ToolStarted{TurnID: "turn", CallID: "c", Tool: tc.tool, Class: cmp.Or(tc.class, "read"), Args: jsontext.Value(`{}`)}},
			{Seq: 3, Event: event.ToolCompleted{CallID: "c", Output: tc.output, Spill: tc.spill}},
		})
		if got := turns[0].Items[0].Diagnostic; got != tc.want {
			t.Errorf("%s: diagnostic %q, want %q", tc.name, got, tc.want)
		}
	}
}

type storedCall struct {
	name, tool, class, decision, target string
	args                                jsontext.Value
	files                               []event.FileChange
	editLoads                           int
}

func (call storedCall) replay(deferred bool) (string, int) {
	loads := 0
	load := func(ref *event.BlobRef) ([]byte, error) {
		if ref.Blob != "args" {
			return []byte("uno\n"), nil
		}
		loads++
		return call.args, nil
	}
	stored := &event.BlobRef{Blob: "args", Bytes: int64(len(call.args))}
	records := []event.Seqd{
		{Seq: 1, Event: event.TurnStarted{TurnID: "turn"}},
		{Seq: 2, Event: event.AssistantMessage{TurnID: "turn", ToolCalls: []event.ToolCall{{ID: "c", Name: call.tool, ArgsBlob: stored}}}},
		{Seq: 3, Event: event.ApprovalRequested{RequestID: "req", CallID: "c", Class: call.class}},
		{Seq: 4, Event: event.ApprovalResolved{RequestID: "req", Decision: call.decision}},
	}
	if call.decision == "accept" {
		records = append(records, event.Seqd{Seq: 5, Event: event.ToolStarted{TurnID: "turn", CallID: "c", Tool: call.tool, Class: call.class, ArgsBlob: stored, Files: call.files}})
	}
	records = append(records, event.Seqd{Seq: 6, Event: event.ToolCompleted{CallID: "c", OK: call.decision == "accept"}})
	tr := newTracker("thread", load, nil, nil, slog.New(slog.DiscardHandler))
	tr.deferred = deferred
	turns, _ := tr.collectSourced(records)
	return turns[0].Items[0].Target, loads
}

func TestToolRecordTargetNeverAddsAStoredArgumentLoad(t *testing.T) {
	t.Parallel()
	edit := jsontext.Value(`{"changes":[{"path":"big.txt","old":"one","new":"uno"}]}`)
	read := jsontext.Value(`{"path":"big.txt"}`)
	changed := []event.FileChange{{Path: "big.txt", PostSHA: "post", PostBlob: &event.BlobRef{Blob: "post", Bytes: 4}}}
	for _, tc := range []storedCall{
		{name: "accepted edit", tool: "patch", class: "edit", decision: "accept", args: edit, files: changed, target: "big.txt"},
		{name: "declined edit", tool: "patch", class: "edit", decision: "decline", args: edit, target: "big.txt", editLoads: 1},
		{name: "stored read", tool: "read", class: "read", decision: "accept", args: read},
	} {
		for _, deferred := range []bool{false, true} {
			target, loads := tc.replay(deferred)
			if target != tc.target {
				t.Errorf("%s deferred=%v: target %q, want %q", tc.name, deferred, target, tc.target)
			}
			if tc.class == "edit" && loads != tc.editLoads {
				t.Errorf("%s deferred=%v: %d argument loads, want %d", tc.name, deferred, loads, tc.editLoads)
			}
		}
	}
}

var durationMember = regexp.MustCompile(`"durationMs":\d+`)

func (run *recordRun) writeRows() {
	run.t.Helper()
	ids := []string{
		"run-ok", "run-fail", "read-ok", "read-missing", "edit-ok", "edit-fail", "ask-restart",
		"ask-answered", "ask-skipped", "ask-dismissed", "ask-declined", "ask-timed-out", "ask-interrupted",
	}
	rows := make([]string, 0, len(ids))
	for _, id := range ids {
		item := strings.ReplaceAll(string(run.raw[id]), run.r.cwd, "/work/app")
		item = durationMember.ReplaceAllString(item, `"durationMs":1200`)
		name := id
		if id == "ask-restart" {
			name = "ask-waiting"
		}
		rows = append(rows, `{"case":`+quoted(name)+`,"item":`+item+`}`)
	}
	document := jsontext.Value(`{"rows":[` + strings.Join(rows, ",") + `]}`)
	if err := document.Indent(jsontext.WithIndent("  ")); err != nil {
		run.t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(rowFixture), 0o755); err != nil {
		run.t.Fatal(err)
	}
	if err := os.WriteFile(rowFixture, append(document, '\n'), 0o644); err != nil {
		run.t.Fatal(err)
	}
}
