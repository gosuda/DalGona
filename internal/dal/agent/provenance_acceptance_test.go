package agent

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dal/tool/patch"
	"github.com/gosuda/dalgona/internal/dal/tool/snapshot"
)

func intPtr(v int) *int       { return &v }
func strPtr(v string) *string { return &v }

type replaceChange struct {
	Path   string
	Old    string
	New    string
	Create *string
	Delete bool
	Rename *string
}

func replacePayload(changes ...replaceChange) string {
	var buf bytes.Buffer
	enc := jsontext.NewEncoder(&buf)
	_ = enc.WriteToken(jsontext.BeginObject)
	_ = enc.WriteToken(jsontext.String("changes"))
	_ = enc.WriteToken(jsontext.BeginArray)
	for _, c := range changes {
		writeReplaceChange(enc, c)
	}
	_ = enc.WriteToken(jsontext.EndArray)
	_ = enc.WriteToken(jsontext.EndObject)
	return strings.TrimSpace(buf.String())
}

func writeReplaceChange(enc *jsontext.Encoder, c replaceChange) {
	_ = enc.WriteToken(jsontext.BeginObject)
	_ = enc.WriteToken(jsontext.String("path"))
	_ = enc.WriteToken(jsontext.String(c.Path))
	switch {
	case c.Create != nil:
		_ = enc.WriteToken(jsontext.String("create"))
		_ = enc.WriteToken(jsontext.String(*c.Create))
	case c.Delete:
		_ = enc.WriteToken(jsontext.String("delete"))
		_ = enc.WriteToken(jsontext.True)
	case c.Rename != nil:
		_ = enc.WriteToken(jsontext.String("rename"))
		_ = enc.WriteToken(jsontext.String(*c.Rename))
	default:
		_ = enc.WriteToken(jsontext.String("old"))
		_ = enc.WriteToken(jsontext.String(c.Old))
		_ = enc.WriteToken(jsontext.String("new"))
		_ = enc.WriteToken(jsontext.String(c.New))
	}
	_ = enc.WriteToken(jsontext.EndObject)
}

func applyPatchPayload(body string) string {
	var buf bytes.Buffer
	enc := jsontext.NewEncoder(&buf)
	_ = enc.WriteToken(jsontext.BeginObject)
	_ = enc.WriteToken(jsontext.String("input"))
	_ = enc.WriteToken(jsontext.String(body))
	_ = enc.WriteToken(jsontext.EndObject)
	return strings.TrimSpace(buf.String())
}

func newProvenanceHarness(t *testing.T, excludes ...string) *harness {
	t.Helper()
	return newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.cfg.ProvenanceExcludes = excludes
	})
}

func TestProvenanceAcceptance1_ExactOriginAndRepeatedCallIDs(t *testing.T) {
	t.Parallel()
	h := newProvenanceHarness(t)
	h.write("main.go", "package main\n\nfunc a() {}\nfunc b() {}\n")
	p1 := replacePayload(replaceChange{Path: "main.go", Old: "func a() {}\n", New: "func a() { return }\n"})
	p2 := replacePayload(replaceChange{Path: "main.go", Old: "func b() {}\n", New: "func b() { return }\n"})
	h.model.push(
		calls(call{id: "dup-call", name: "patch", args: p1}), text("first done"),
		calls(call{id: "dup-call", name: "patch", args: p2}), text("second done"),
	)
	thread := h.start()
	h.submit(thread, "first turn edit")
	h.waitIdle(thread)
	h.submit(thread, "second turn edit")
	h.waitIdle(thread)

	line3 := mustQueryLine(t, h.host, h.cwd, "main.go", 3)
	line4 := mustQueryLine(t, h.host, h.cwd, "main.go", 4)
	a1 := requireSingleExactOrigin(t, line3.Spans, thread.ID(), "dup-call")
	a2 := requireSingleExactOrigin(t, line4.Spans, thread.ID(), "dup-call")
	if a1.ApplicationID == a2.ApplicationID || a1.Origin.TurnID == a2.Origin.TurnID || a1.Origin.StartSeq == a2.Origin.StartSeq {
		t.Fatalf("repeated CallIDs collapsed: a1=%+v a2=%+v", a1, a2)
	}
	verifyChangeReadByStartSeq(t, h.host, thread.ID(), a1)
	verifyChangeReadByStartSeq(t, h.host, thread.ID(), a2)
}

func mustQueryLine(t *testing.T, host *Host, cwd, rel string, line int) BlameQueryResult {
	t.Helper()
	res, err := host.BlameQuery(t.Context(), BlameQueryParams{
		WorkspaceRoot: cwd, Path: rel, StartLine: intPtr(line), EndLine: intPtr(line),
	})
	if err != nil {
		t.Fatalf("BlameQuery(%s:%d): %v", rel, line, err)
	}
	return res
}

func requireSingleExactOrigin(t *testing.T, spans []BlameSpan, wantThread, wantCall string) BlameAttribution {
	t.Helper()
	if len(spans) != 1 || spans[0].State != AttrExact || len(spans[0].Attributions) != 1 {
		t.Fatalf("want single exact attribution, got %+v", spans)
	}
	attr := spans[0].Attributions[0]
	orig := attr.Origin
	if orig.ThreadID != wantThread || orig.CallID != wantCall || orig.StartSeq == 0 || len(orig.StartHash) != 64 {
		t.Fatalf("unexpected origin %+v", orig)
	}
	return attr
}

func verifyChangeReadByStartSeq(t *testing.T, host *Host, threadID string, want BlameAttribution) {
	t.Helper()
	got, err := host.ChangeRead(t.Context(), ChangeReadParams{
		ThreadID: threadID, CallID: want.Origin.CallID, StartSeq: want.Origin.StartSeq,
	})
	if err != nil || got.ApplicationID != want.ApplicationID {
		t.Fatalf("ChangeRead(%d) = %+v, %v; want %s", want.Origin.StartSeq, got, err, want.ApplicationID)
	}
}

func TestProvenanceAcceptance2_OutcomesAndLegacyEvidence(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalAsk))
	h.write("f.txt", "base\n")
	thread := h.start()

	pDecline := replacePayload(replaceChange{Path: "f.txt", Old: "base", New: "declined"})
	h.model.push(calls(call{id: "c-decline", name: "patch", args: pDecline}), text("stopped"))
	sub := thread.Subscribe()
	defer thread.Unsubscribe(sub)
	h.submit(thread, "propose declined edit")
	req := waitApprovalPrompt(t, sub)
	if aerr := thread.Answer(req.RequestID, ReplyDecline); aerr != nil {
		t.Fatal(aerr)
	}
	h.waitIdle(thread)

	decChange, err := h.host.ChangeRead(t.Context(), ChangeReadParams{ThreadID: thread.ID(), CallID: "c-decline"})
	if err != nil || decChange.Outcome != "declined" || decChange.Installed {
		t.Fatalf("declined ChangeRead = %+v, %v", decChange, err)
	}
	seedLegacyOutcomeRecords(t, h, thread)
	verifyLegacyOutcomeFixtures(t, h.host, thread.ID())
}

func waitApprovalPrompt(t *testing.T, sub <-chan Update) ApprovalPrompt {
	t.Helper()
	for upd := range sub {
		if upd.Kind == UpdateApproval && upd.Approval.RequestID != "" && !upd.Approval.Resolved {
			return upd.Approval
		}
	}
	t.Fatal("subscription closed without approval prompt")
	return ApprovalPrompt{}
}

func seedLegacyOutcomeRecords(t *testing.T, h *harness, thread *Thread) {
	t.Helper()
	preBytes := []byte("base\n")
	postBytes := []byte("legacy-installed\n")
	preRef, err := h.host.maskedBlob(preBytes)
	if err != nil {
		t.Fatal(err)
	}
	postRef, err := h.host.maskedBlob(postBytes)
	if err != nil {
		t.Fatal(err)
	}
	partialMeta := mustOutcomeMeta(t, tool.CommitPartial, tool.ReasonRollbackFailed, []tool.PathState{
		{Path: "f.txt", State: tool.PathAfter},
		{Path: "g.txt", State: tool.PathBefore},
	})
	restoredMeta := mustOutcomeMeta(t, tool.CommitRestored, tool.ReasonWriteFailed, []tool.PathState{
		{Path: "g.txt", State: tool.PathBefore},
	})
	cwerrMeta := mustOutcomeMeta(t, tool.CommitComplete, tool.ReasonSyncFailed, []tool.PathState{
		{Path: "h.txt", State: tool.PathAfter},
	})
	preSHA, postSHA := snapshot.Digest(preBytes), snapshot.Digest(postBytes)
	fcF := event.FileChange{Path: "f.txt", PreSHA: preSHA, PostSHA: postSHA, PreBlob: preRef, PostBlob: postRef}
	fcG := event.FileChange{Path: "g.txt", PreSHA: preSHA, PostSHA: postSHA, PreBlob: preRef, PostBlob: postRef}
	fcH := event.FileChange{Path: "h.txt", PreSHA: preSHA, PostSHA: postSHA, PreBlob: preRef, PostBlob: postRef}
	appendLegacyTurnBatch(t, thread, [3]event.FileChange{fcF, fcG, fcH}, [3]jsontext.Value{partialMeta, restoredMeta, cwerrMeta})
}

func mustOutcomeMeta(t *testing.T, commit tool.CommitState, reason tool.Reason, paths []tool.PathState) jsontext.Value {
	t.Helper()
	meta, err := (tool.Outcome{
		Style: "hashline", Version: 1, Status: tool.StatusWriteError,
		Commit: commit, Reason: reason, Class: tool.ErrClassIO, Paths: paths,
	}).Meta(false)
	if err != nil {
		t.Fatal(err)
	}
	return meta
}

func appendLegacyTurnBatch(t *testing.T, thread *Thread, fcs [3]event.FileChange, metas [3]jsontext.Value) {
	t.Helper()
	_, err := thread.appendEvents(
		t.Context(),
		event.TurnStarted{TurnID: "t-leg"},
		event.AssistantMessage{
			ItemID: "a-leg", TurnID: "t-leg", StopReason: "tool_calls",
			ToolCalls: []event.ToolCall{
				{ID: "c-noop", Name: "patch", Args: jsontext.Value(`{}`)},
				{ID: "c-partial", Name: "patch", Args: jsontext.Value(`{}`)},
				{ID: "c-restored", Name: "patch", Args: jsontext.Value(`{}`)},
				{ID: "c-cwerr", Name: "patch", Args: jsontext.Value(`{}`)},
				{ID: "c-pending", Name: "patch", Args: jsontext.Value(`{}`)},
			},
		},
		event.ToolStarted{CallID: "c-noop", TurnID: "t-leg", Tool: "patch", Args: jsontext.Value(`{}`), Class: "edit"},
		event.ToolCompleted{CallID: "c-noop", OK: true, Output: "no_change", Recovered: "none"},
		event.ToolStarted{CallID: "c-partial", TurnID: "t-leg", Tool: "patch", Args: jsontext.Value(`{}`), Class: "edit", Files: []event.FileChange{fcs[0], fcs[1]}},
		event.ToolCompleted{CallID: "c-partial", OK: false, Output: "partial", Recovered: "none", Meta: metas[0]},
		event.ToolStarted{CallID: "c-restored", TurnID: "t-leg", Tool: "patch", Args: jsontext.Value(`{}`), Class: "edit", Files: []event.FileChange{fcs[1]}},
		event.ToolCompleted{CallID: "c-restored", OK: false, Output: "restored", Recovered: "none", Meta: metas[1]},
		event.ToolStarted{CallID: "c-cwerr", TurnID: "t-leg", Tool: "patch", Args: jsontext.Value(`{}`), Class: "edit", Files: []event.FileChange{fcs[2]}},
		event.ToolCompleted{CallID: "c-cwerr", OK: false, Output: "sync err", Recovered: "none", Meta: metas[2]},
		event.ToolStarted{CallID: "c-pending", TurnID: "t-leg", Tool: "patch", Args: jsontext.Value(`{}`), Class: "edit", Files: []event.FileChange{fcs[1]}},
	)
	if err != nil {
		t.Fatalf("append legacy fixtures: %v", err)
	}
}

func verifyLegacyOutcomeFixtures(t *testing.T, host *Host, threadID string) {
	t.Helper()
	cases := []struct {
		call      string
		outcome   string
		installed bool
	}{
		{"c-noop", "noop", false},
		{"c-partial", "partial", true},
		{"c-restored", "restored", false},
		{"c-cwerr", "complete_with_error", true},
		{"c-pending", "indeterminate", false},
	}
	for _, tc := range cases {
		got, err := host.ChangeRead(t.Context(), ChangeReadParams{ThreadID: threadID, CallID: tc.call})
		if err != nil || got.Outcome != tc.outcome || got.Installed != tc.installed {
			t.Fatalf("ChangeRead(%s) = %+v, %v; want %s/%v", tc.call, got, err, tc.outcome, tc.installed)
		}
	}
}

func TestProvenanceAcceptance3_IdempotenceCollisionsAndDamagedPrefix(t *testing.T) {
	t.Parallel()
	h := newProvenanceHarness(t)
	h.write("a.txt", "hello\n")
	p1 := replacePayload(replaceChange{Path: "a.txt", Old: "hello\n", New: "world\n"})
	h.model.push(calls(call{id: "c1", name: "patch", args: p1}), text("ok"))
	thread := h.start()
	h.submit(thread, "update a")
	h.waitIdle(thread)

	verifyAliasIdempotenceAndCollision(t, h.host, h.cwd)
	tid := thread.ID()
	closeThread(t, thread)
	appendTailCorruption(t, filepath.Join(h.home, "sessions", tid, "journal.jsonl"))
	appendTailCorruption(t, filepath.Join(h.home, "provenance", "aliases.jsonl"))
	verifyDamagedWatermarksAndPrefix(t, h.host, h.cwd)
}

func verifyAliasIdempotenceAndCollision(t *testing.T, host *Host, cwd string) {
	t.Helper()
	baseParams := BlameAliasRecordParams{
		WorkspaceRoot: cwd, AliasID: "alias-fixed", Kind: event.AliasKindCommit,
		TargetCommit: "c001", Files: []BlameAliasFileInput{{Path: "a.txt", Content: "world\n"}},
	}
	res1, err := host.BlameAliasRecord(t.Context(), baseParams)
	if err != nil || res1.Replayed {
		t.Fatalf("first BlameAliasRecord = %+v, %v", res1, err)
	}
	res2, err := host.BlameAliasRecord(t.Context(), baseParams)
	if err != nil || !res2.Replayed {
		t.Fatalf("replay BlameAliasRecord = %+v, %v", res2, err)
	}
	colliding := baseParams
	colliding.TargetCommit = "c999-different"
	if _, err = host.BlameAliasRecord(t.Context(), colliding); !errors.Is(err, ErrProvenanceConflict) {
		t.Fatalf("conflicting alias err = %v, want ErrProvenanceConflict", err)
	}
}

func appendTailCorruption(t *testing.T, target string) {
	t.Helper()
	f, err := os.OpenFile(target, os.O_WRONLY|os.O_APPEND, 0o600) //nolint:gosec // test fixture path under TempDir
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("{corrupted-tail\n")
	_ = f.Close()
}

func verifyDamagedWatermarksAndPrefix(t *testing.T, host *Host, cwd string) {
	t.Helper()
	st, err := host.BlameStatus(t.Context(), BlameStatusParams{WorkspaceRoot: cwd})
	if err != nil {
		t.Fatalf("BlameStatus on damaged logs: %v", err)
	}
	if st.DamagedThreadCount != 1 || st.Threads[0].DamagedSeq == 0 || st.AliasWatermark.Status != "damaged" || st.AliasWatermark.DamagedSeq != 2 {
		t.Fatalf("watermarks on damaged logs = %+v", st)
	}
	q, err := host.BlameQuery(t.Context(), BlameQueryParams{WorkspaceRoot: cwd, Path: "a.txt"})
	if err != nil || len(q.Spans) != 1 || q.Spans[0].State != AttrExact {
		t.Fatalf("verified prefix query after tail corruption = %+v, %v", q, err)
	}
}

func TestProvenanceAcceptance4_SquashRebaseConflictAndIndependentAmbiguity(t *testing.T) {
	t.Parallel()
	h := newProvenanceHarness(t)
	h.write("app.go", "line0\nslotA\nslotB\n")
	p1 := replacePayload(replaceChange{Path: "app.go", Old: "slotA\n", New: "agentA\n"})
	p2 := replacePayload(replaceChange{Path: "app.go", Old: "slotB\n", New: "agentB\n"})
	h.model.push(
		calls(call{id: "ca", name: "patch", args: p1}), text("a"),
		calls(call{id: "cb", name: "patch", args: p2}), text("b"),
	)
	t1 := h.start()
	h.submit(t1, "add agentA")
	h.waitIdle(t1)
	mustRecordCommitAlias(t, h.host, h.cwd, "c1", "line0\nagentA\nslotB\n")
	h.submit(t1, "add agentB")
	h.waitIdle(t1)
	mustRecordCommitAlias(t, h.host, h.cwd, "c2", "line0\nagentA\nagentB\n")

	squashed := "line0\nagentA\nmanual-conflict-resolution\nagentB\n"
	_, err := h.host.BlameAliasRecord(t.Context(), BlameAliasRecordParams{
		WorkspaceRoot: h.cwd, Kind: event.AliasKindSquash, TargetCommit: "c-squash",
		SourceCommits: []string{"c1", "c2"},
		Files: []BlameAliasFileInput{{
			Path: "app.go", Content: squashed,
			Sources: []BlameAliasSourceInput{{Commit: "c2", Content: "line0\nagentA\nagentB\n"}},
		}},
	})
	if err != nil {
		t.Fatalf("squash BlameAliasRecord: %v", err)
	}
	verifySquashSpans(t, h.host, h.cwd)
	verifyIndependentIdenticalAmbiguity(t, h)
}

func mustRecordCommitAlias(t *testing.T, host *Host, cwd, commit, content string) {
	t.Helper()
	_, err := host.BlameAliasRecord(t.Context(), BlameAliasRecordParams{
		WorkspaceRoot: cwd, Kind: event.AliasKindCommit, TargetCommit: commit,
		Files: []BlameAliasFileInput{{Path: "app.go", Content: content}},
	})
	if err != nil {
		t.Fatal(err)
	}
}

func verifySquashSpans(t *testing.T, host *Host, cwd string) {
	t.Helper()
	res, err := host.BlameQuery(t.Context(), BlameQueryParams{
		WorkspaceRoot: cwd, Commit: "c-squash", Path: "app.go",
	})
	if err != nil {
		t.Fatalf("BlameQuery c-squash: %v", err)
	}
	states := mapLineStates(res.Spans)
	if states[1] != AttrUnknown || states[2] != AttrExact || states[3] != AttrUnknown || states[4] != AttrExact {
		t.Fatalf("squash line states = %+v (spans=%+v)", states, res.Spans)
	}
}

func mapLineStates(spans []BlameSpan) map[int]string {
	states := make(map[int]string)
	for _, sp := range spans {
		for line := sp.StartLine; line <= sp.EndLine; line++ {
			states[line] = sp.State
		}
	}
	return states
}

func verifyIndependentIdenticalAmbiguity(t *testing.T, h *harness) {
	t.Helper()
	pCreate1 := replacePayload(replaceChange{Path: "twin1.txt", Create: strPtr("identical\n")})
	pCreate2 := replacePayload(replaceChange{Path: "twin2.txt", Create: strPtr("identical\n")})
	h.model.push(
		calls(call{id: "tw1", name: "patch", args: pCreate1}), text("1"),
		calls(call{id: "tw2", name: "patch", args: pCreate2}), text("2"),
	)
	tr := h.start()
	h.submit(tr, "twin 1")
	h.waitIdle(tr)
	h.submit(tr, "twin 2")
	h.waitIdle(tr)
	h.write("untracked_copy.txt", "identical\n")

	q, err := h.host.BlameQuery(t.Context(), BlameQueryParams{WorkspaceRoot: h.cwd, Path: "untracked_copy.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if len(q.Spans) != 1 || q.Spans[0].State != AttrAmbiguous || len(q.Spans[0].Attributions) != 2 {
		t.Fatalf("expected ambiguous 2-candidate attribution, got %+v", q.Spans)
	}
}

func TestProvenanceAcceptance5_RenameCopyRecreateAndDuplicateText(t *testing.T) {
	t.Parallel()
	h := newProvenanceHarness(t)
	pAdd := replacePayload(replaceChange{Path: "orig.txt", Create: strPtr("alpha\ndup\n")})
	pMove := replacePayload(
		replaceChange{Path: "orig.txt", Old: "dup", New: "dup\ndup"},
		replaceChange{Path: "orig.txt", Rename: strPtr("moved.txt")},
	)
	pDel := replacePayload(replaceChange{Path: "moved.txt", Delete: true})
	pRecreate := replacePayload(replaceChange{Path: "moved.txt", Create: strPtr("fresh\n")})
	h.model.push(
		calls(call{id: "c-add", name: "patch", args: pAdd}), text("added"),
		calls(call{id: "c-mv", name: "patch", args: pMove}), text("moved"),
		calls(call{id: "c-del", name: "patch", args: pDel}), text("deleted"),
		calls(call{id: "c-rec", name: "patch", args: pRecreate}), text("recreated"),
	)
	thread := h.start()
	h.submit(thread, "create orig")
	h.waitIdle(thread)
	origFileID := mustFileID(t, h.host, h.cwd, "orig.txt")

	h.submit(thread, "rename orig to moved and add second dup")
	h.waitIdle(thread)
	movedFileID := mustFileID(t, h.host, h.cwd, "moved.txt")
	if origFileID == "" || movedFileID != origFileID {
		t.Fatalf("rename broke FileID: orig=%q moved=%q", origFileID, movedFileID)
	}
	verifyDuplicateAndCopyBehavior(t, h, movedFileID)

	h.submit(thread, "delete moved")
	h.waitIdle(thread)
	h.submit(thread, "recreate moved")
	h.waitIdle(thread)
	recFileID := mustFileID(t, h.host, h.cwd, "moved.txt")
	if recFileID == "" || recFileID == movedFileID {
		t.Fatalf("delete+recreate reused FileID %q", recFileID)
	}
}

func mustFileID(t *testing.T, host *Host, cwd, rel string) string {
	t.Helper()
	q, err := host.BlameQuery(t.Context(), BlameQueryParams{WorkspaceRoot: cwd, Path: rel})
	if err != nil {
		t.Fatal(err)
	}
	return q.FileID
}

func verifyDuplicateAndCopyBehavior(t *testing.T, h *harness, movedFileID string) {
	t.Helper()
	h.write("moved.txt", "dup\n")
	qDup, err := h.host.BlameQuery(t.Context(), BlameQueryParams{WorkspaceRoot: h.cwd, Path: "moved.txt"})
	if err != nil || len(qDup.Spans) != 1 || qDup.Spans[0].State != AttrAmbiguous {
		t.Fatalf("duplicate text alignment = %+v, %v; want ambiguous", qDup, err)
	}
	h.write("moved.txt", "alpha\ndup\ndup\n")
	h.write("copied.txt", "alpha\ndup\ndup\n")
	qCopy, err := h.host.BlameQuery(t.Context(), BlameQueryParams{WorkspaceRoot: h.cwd, Path: "copied.txt"})
	if err != nil || qCopy.FileID == movedFileID || qCopy.Spans[0].State != AttrCandidate {
		t.Fatalf("copy query = %+v, %v; want empty/distinct FileID and candidate state", qCopy, err)
	}
}

func TestProvenanceAcceptance6_ManualEditForkAndRewindInvariants(t *testing.T) {
	t.Parallel()
	h := newProvenanceHarness(t)
	h.write("notes.txt", "header\nslot\n")
	p1 := replacePayload(replaceChange{Path: "notes.txt", Old: "slot\n", New: "agent-line-1\nagent-line-2\n"})
	h.model.push(calls(call{id: "c1", name: "patch", args: p1}), text("edited"))
	thread := h.start()
	h.submit(thread, "add two agent lines")
	h.waitIdle(thread)

	turnID := lastTurnID(t, thread)
	verifyForkDoesNotMintApplications(t, h.host, h.cwd, thread)
	if err := thread.Revert(t.Context(), turnID); err != nil {
		t.Fatalf("Revert: %v", err)
	}
	qAfterRevert, err := h.host.BlameQuery(t.Context(), BlameQueryParams{
		WorkspaceRoot: h.cwd, Path: "notes.txt", StartLine: intPtr(2), EndLine: intPtr(3),
	})
	if err != nil {
		t.Fatal(err)
	}
	requireSingleExactOrigin(t, qAfterRevert.Spans, thread.ID(), "c1")

	h.write("notes.txt", "header\nhuman-replaced\nagent-line-2\n")
	qManual, err := h.host.BlameQuery(t.Context(), BlameQueryParams{WorkspaceRoot: h.cwd, Path: "notes.txt"})
	if err != nil {
		t.Fatal(err)
	}
	states := mapLineStates(qManual.Spans)
	if states[2] != AttrUnknown || states[3] != AttrCandidate {
		t.Fatalf("manual replacement states = %+v (spans=%+v)", states, qManual.Spans)
	}
}

func verifyForkDoesNotMintApplications(t *testing.T, host *Host, cwd string, thread *Thread) {
	t.Helper()
	before, err := host.BlameStatus(t.Context(), BlameStatusParams{WorkspaceRoot: cwd})
	if err != nil {
		t.Fatal(err)
	}
	forked, err := thread.Fork(t.Context(), "")
	if err != nil {
		t.Fatalf("Fork: %v", err)
	}
	defer closeThread(t, forked)
	after, err := host.BlameStatus(t.Context(), BlameStatusParams{WorkspaceRoot: cwd})
	if err != nil {
		t.Fatal(err)
	}
	if after.ApplicationCount != before.ApplicationCount {
		t.Fatalf("fork minted new applications: before=%d after=%d", before.ApplicationCount, after.ApplicationCount)
	}
}

func TestProvenanceAcceptance7_CoordinatedConflictVsExternalInterference(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "race.txt"), []byte("v0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	loc, err := runner.NewLocal(filepath.Join(t.TempDir(), "runs"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = loc.Close() })

	receiptsB := runCoordinatedRace(t, loc, cwd)
	if len(receiptsB) != 1 || receiptsB[0].Interference != tool.InterferenceCoordinated || receiptsB[0].SupersededBy != "app-winner-A" {
		t.Fatalf("loser receipt = %+v, want coordinated_conflict superseded by app-winner-A", receiptsB)
	}
	extReceipts := runExternalInterferenceRace(t, loc, cwd)
	if len(extReceipts) != 1 || extReceipts[0].Interference != tool.InterferenceExternal || extReceipts[0].SupersededBy != "" {
		t.Fatalf("external receipt = %+v, want external_interference", extReceipts)
	}
}

func runCoordinatedRace(t *testing.T, loc *runner.Local, cwd string) []tool.EditReceipt {
	t.Helper()
	var mu sync.Mutex
	var receiptsB []tool.EditReceipt
	envA := tool.Env{
		Runner: loc, Cwd: cwd, Home: t.TempDir(), Snapshots: snapshot.New(),
		RecordReceipt: func(_ context.Context, _ tool.EditReceipt) (string, error) { return "app-winner-A", nil },
	}
	envB := tool.Env{
		Runner: loc, Cwd: cwd, Home: t.TempDir(), Snapshots: snapshot.New(),
		RecordReceipt: func(_ context.Context, r tool.EditReceipt) (string, error) {
			mu.Lock()
			defer mu.Unlock()
			receiptsB = append(receiptsB, r)
			return "app-loser-B", nil
		},
	}
	ed := patch.New(string(patch.ApplyPatch))
	planA := mustPlanApplyPatch(t, ed, envA, "*** Begin Patch\n*** Update File: race.txt\n@@\n-v0\n+vA\n*** End Patch")
	planB := mustPlanApplyPatch(t, ed, envB, "*** Begin Patch\n*** Update File: race.txt\n@@\n-v0\n+vB\n*** End Patch")
	if _, err := planA.Apply(t.Context()); err != nil {
		t.Fatalf("winner apply: %v", err)
	}
	if _, err := planB.Apply(t.Context()); err == nil {
		t.Fatal("expected loser conflict")
	}
	return receiptsB
}

func runExternalInterferenceRace(t *testing.T, loc *runner.Local, cwd string) []tool.EditReceipt {
	t.Helper()
	var extReceipts []tool.EditReceipt
	envExt := tool.Env{
		Runner: loc, Cwd: cwd, Home: t.TempDir(), Snapshots: snapshot.New(),
		RecordReceipt: func(_ context.Context, r tool.EditReceipt) (string, error) {
			extReceipts = append(extReceipts, r)
			return "app-ext", nil
		},
	}
	ed := patch.New(string(patch.ApplyPatch))
	planExt := mustPlanApplyPatch(t, ed, envExt, "*** Begin Patch\n*** Update File: race.txt\n@@\n-vA\n+vAgent\n*** End Patch")
	if err := os.WriteFile(filepath.Join(cwd, "race.txt"), []byte("external-out-of-band\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := planExt.Apply(t.Context()); err == nil {
		t.Fatal("expected external interference conflict")
	}
	return extReceipts
}

func mustPlanApplyPatch(t *testing.T, ed tool.Editor, env tool.Env, patchText string) tool.Plan {
	t.Helper()
	plan, err := ed.Plan(t.Context(), tool.Call{
		ID: "c", Name: "apply_patch", Args: jsontext.Value(applyPatchPayload(patchText)),
	}, env)
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func TestProvenanceAcceptance8_ExclusionsMaskingFramingAndExportHygiene(t *testing.T) {
	t.Parallel()
	secretVal := "sk-super-secret-token-99999"
	h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.cfg.ProvenanceExcludes = []string{"excluded/**"}
		authStore, err := auth.NewWithPatterns(t.Context(), t.TempDir(), []string{secretVal})
		if err != nil {
			t.Fatal(err)
		}
		h.cfg.Auth = authStore
	})
	h.write(".dalgona/provenance-ignore", "ignored.env\n")
	h.write("excluded/existing.key", "UNQUOTED_EXCLUDED_DISK_SECRET\n")
	pExcl := replacePayload(
		replaceChange{Path: "excluded/existing.key", Delete: true},
		replaceChange{Path: "excluded/secret.pem", Create: strPtr("TOP_SECRET_PEM_BODY\n")},
		replaceChange{Path: "ignored.env", Create: strPtr("IGNORED_ENV_BODY\n")},
		replaceChange{Path: "normal.txt", Create: strPtr("PUBLIC_SOURCE_MARKER_XYZ\r\nTAIL_NO_NL")},
	)
	h.model.push(calls(call{id: "c-excl", name: "patch", args: pExcl}), text("done"))
	thread := h.start()
	h.submit(thread, "write excluded and normal files")
	h.waitIdle(thread)

	verifyExcludedZeroBlobAndWithheld(t, h, thread.ID())
	verifyCRLFInvalidUTF8AndExportHygiene(t, h, thread)
	verifyMaskedLegacyBlobMismatch(t, h, thread, secretVal)
}

func verifyExcludedZeroBlobAndWithheld(t *testing.T, h *harness, threadID string) {
	t.Helper()
	assertNoBlobContains(t, filepath.Join(h.home, "blobs"), "TOP_SECRET_PEM_BODY", "IGNORED_ENV_BODY", "UNQUOTED_EXCLUDED_DISK_SECRET")
	assertPathWithheld(t, h.host, h.cwd, "excluded/secret.pem")
	assertPathWithheld(t, h.host, h.cwd, "ignored.env")
	verifyContextZeroLeakAndBounds(t, h.host, threadID)
}

func assertNoBlobContains(t *testing.T, blobsDir string, needles ...string) {
	t.Helper()
	entries, err := os.ReadDir(blobsDir)
	if err != nil {
		return
	}
	for _, ent := range entries {
		raw, _ := os.ReadFile(filepath.Join(blobsDir, ent.Name()))
		for _, needle := range needles {
			if bytes.Contains(raw, []byte(needle)) {
				t.Fatalf("excluded content %q leaked into blob %s", needle, ent.Name())
			}
		}
	}
}

func assertPathWithheld(t *testing.T, host *Host, cwd, rel string) {
	t.Helper()
	q, err := host.BlameQuery(t.Context(), BlameQueryParams{WorkspaceRoot: cwd, Path: rel})
	if err != nil || q.CapturePolicy != event.CaptureExcluded || len(q.Spans) != 1 || q.Spans[0].State != AttrWithheld {
		t.Fatalf("BlameQuery(%s) = %+v, %v; want withheld", rel, q, err)
	}
}

func verifyContextZeroLeakAndBounds(t *testing.T, host *Host, threadID string) {
	t.Helper()
	cr, err := host.ChangeRead(t.Context(), ChangeReadParams{ThreadID: threadID, CallID: "c-excl"})
	if err != nil {
		t.Fatal(err)
	}
	ctxDefault, err := host.BlameContextRead(t.Context(), BlameContextParams{ApplicationID: cr.ApplicationID})
	if err != nil {
		t.Fatal(err)
	}
	if ctxDefault.PromptRef.Text != "" || len(ctxDefault.PlanRef.Items) != 0 || len(ctxDefault.Diffs) != 0 {
		t.Fatalf("default BlameContextRead leaked unrequested bytes: %+v", ctxDefault)
	}
	ctxBounded, err := host.BlameContextRead(t.Context(), BlameContextParams{
		ApplicationID: cr.ApplicationID, IncludePrompt: true, IncludeDiff: true, MaxBytes: 12,
	})
	if err != nil || !ctxBounded.PromptRef.Truncated || len(ctxBounded.PromptRef.Text) > 12 {
		t.Fatalf("bounded BlameContextRead = %+v, %v", ctxBounded, err)
	}
	assertExcludedDiffsWithheld(t, ctxBounded.Diffs)
}

func assertExcludedDiffsWithheld(t *testing.T, diffs []BlameDiffEntry) {
	t.Helper()
	for _, d := range diffs {
		if d.Path != "excluded/secret.pem" && d.Path != "ignored.env" {
			continue
		}
		if !d.Withheld || d.Diff != "" {
			t.Fatalf("excluded diff was not withheld: %+v", d)
		}
	}
}

func verifyCRLFInvalidUTF8AndExportHygiene(t *testing.T, h *harness, thread *Thread) {
	t.Helper()
	qCRLF, err := h.host.BlameQuery(t.Context(), BlameQueryParams{WorkspaceRoot: h.cwd, Path: "normal.txt"})
	if err != nil || qCRLF.LineEnding != "crlf" || qCRLF.HasFinalNewline || qCRLF.Spans[0].State != AttrExact {
		t.Fatalf("CRLF/no-final-newline BlameQuery = %+v, %v", qCRLF, err)
	}
	verifyBinaryFramingQuery(t, h.host, h.cwd)
	exported, _, err := thread.ExportContext(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(exported, []byte("UNQUOTED_EXCLUDED_DISK_SECRET")) || bytes.Contains(exported, []byte("edit.applied")) || bytes.Contains(exported, []byte("blame.alias_recorded")) {
		t.Fatalf("ExportContext leaked provenance or excluded bytes")
	}
}

func verifyBinaryFramingQuery(t *testing.T, host *Host, cwd string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(cwd, "binary.bin"), []byte{0xff, 0xfe, '\n', 'a'}, 0o600); err != nil {
		t.Fatal(err)
	}
	qBin, err := host.BlameQuery(t.Context(), BlameQueryParams{WorkspaceRoot: cwd, Path: "binary.bin"})
	if err != nil || qBin.ValidUTF8 || qBin.TotalLines != 2 {
		t.Fatalf("invalid UTF-8 BlameQuery = %+v, %v", qBin, err)
	}
}

func verifyMaskedLegacyBlobMismatch(t *testing.T, h *harness, thread *Thread, secretVal string) {
	t.Helper()
	rawPost := []byte("key=" + secretVal + "\n")
	postSHA := snapshot.Digest(rawPost)
	maskedRef, err := h.host.maskedBlob(rawPost)
	if err != nil || maskedRef.Blob == postSHA {
		t.Fatalf("maskedBlob = %+v, %v; expected masked digest != %s", maskedRef, err, postSHA)
	}
	appendMaskedLegacyCall(t, thread, postSHA, maskedRef)
	cr, err := h.host.ChangeRead(t.Context(), ChangeReadParams{ThreadID: thread.ID(), CallID: "c-mask"})
	if err != nil || len(cr.Paths) != 1 || cr.Paths[0].CapturePolicy != event.CaptureMasked {
		t.Fatalf("masked legacy ChangeRead = %+v, %v", cr, err)
	}
	q, err := h.host.BlameQuery(t.Context(), BlameQueryParams{VersionID: cr.Paths[0].ResultVersionID})
	if err != nil || len(q.Spans) != 1 || q.Spans[0].State != AttrUnavailable {
		t.Fatalf("masked legacy version BlameQuery = %+v, %v; want unavailable", q, err)
	}
}

func appendMaskedLegacyCall(t *testing.T, thread *Thread, postSHA string, maskedRef *event.BlobRef) {
	t.Helper()
	_, err := thread.appendEvents(
		t.Context(),
		event.TurnStarted{TurnID: "t-mask"},
		event.AssistantMessage{
			ItemID: "a-mask", TurnID: "t-mask", StopReason: "tool_calls",
			ToolCalls: []event.ToolCall{{ID: "c-mask", Name: "patch", Args: jsontext.Value(`{}`)}},
		},
		event.ToolStarted{
			CallID: "c-mask", TurnID: "t-mask", Tool: "patch", Args: jsontext.Value(`{}`), Class: "edit",
			Files: []event.FileChange{{Path: "masked.cfg", PostSHA: postSHA, PostBlob: maskedRef}},
		},
		event.ToolCompleted{CallID: "c-mask", OK: true, Output: "ok", Recovered: "none"},
	)
	if err != nil {
		t.Fatal(err)
	}
}

func TestProvenanceReview1_DeclinedEditsWithRepeatedCallIDsStayDistinct(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalAsk))
	h.write("f.txt", "base\n")
	thread := h.start()
	sub := thread.Subscribe()
	defer thread.Unsubscribe(sub)

	p1 := replacePayload(replaceChange{Path: "f.txt", Old: "base", New: "declined-1"})
	p2 := replacePayload(replaceChange{Path: "f.txt", Old: "base", New: "declined-2"})
	h.model.push(
		calls(call{id: "dup-decline", name: "patch", args: p1}), text("stopped-1"),
		calls(call{id: "dup-decline", name: "patch", args: p2}), text("stopped-2"),
	)
	h.submit(thread, "turn one declined")
	req1 := waitApprovalPrompt(t, sub)
	if err := thread.Answer(req1.RequestID, ReplyDecline); err != nil {
		t.Fatal(err)
	}
	h.waitIdle(thread)

	h.submit(thread, "turn two declined")
	req2 := waitApprovalPrompt(t, sub)
	if err := thread.Answer(req2.RequestID, ReplyDecline); err != nil {
		t.Fatal(err)
	}
	h.waitIdle(thread)

	st, err := h.host.BlameStatus(t.Context(), BlameStatusParams{WorkspaceRoot: h.cwd})
	if err != nil || st.ApplicationCount != 2 {
		t.Fatalf("BlameStatus after repeated declined call IDs = %+v, %v", st, err)
	}
	pAccept := replacePayload(replaceChange{Path: "f.txt", Old: "base\n", New: "accepted\n"})
	h.model.push(calls(call{id: "dup-decline", name: "patch", args: pAccept}), text("done"))
	h.submit(thread, "turn three accepted")
	req3 := waitApprovalPrompt(t, sub)
	if aerr := thread.Answer(req3.RequestID, ReplyAccept); aerr != nil {
		t.Fatal(aerr)
	}
	h.waitIdle(thread)

	q := mustQueryLine(t, h.host, h.cwd, "f.txt", 1)
	requireSingleExactOrigin(t, q.Spans, thread.ID(), "dup-decline")
}

func TestProvenanceReview2_LegacyCreatePrecedingDurableEditsPreservesLineage(t *testing.T) {
	t.Parallel()
	h := newProvenanceHarness(t)
	thread := h.start()

	initial := []byte("legacy-head\nline-a\nline-b\n")
	postSHA := snapshot.Digest(initial)
	postRef, err := h.host.maskedBlob(initial)
	if err != nil {
		t.Fatal(err)
	}
	h.write("chron.txt", string(initial))
	_, err = thread.appendEvents(
		t.Context(),
		event.TurnStarted{TurnID: "t-legacy-create"},
		event.AssistantMessage{
			ItemID: "a-lc", TurnID: "t-legacy-create", StopReason: "tool_calls",
			ToolCalls: []event.ToolCall{{ID: "c-lc", Name: "patch", Args: jsontext.Value(`{}`)}},
		},
		event.ToolStarted{
			CallID: "c-lc", TurnID: "t-legacy-create", Tool: "patch", Args: jsontext.Value(`{}`), Class: "edit",
			Files: []event.FileChange{{Path: "chron.txt", PostSHA: postSHA, PostBlob: postRef}},
		},
		event.ToolCompleted{CallID: "c-lc", OK: true, Output: "ok", Recovered: "none"},
		event.TurnCompleted{TurnID: "t-legacy-create", Status: "completed"},
	)
	if err != nil {
		t.Fatal(err)
	}

	e1 := replacePayload(replaceChange{Path: "chron.txt", Old: "line-a\n", New: "line-a-edited\n"})
	e2 := replacePayload(replaceChange{Path: "chron.txt", Old: "line-b\n", New: "line-b-edited\n"})
	h.model.push(
		calls(call{id: "c-dur-1", name: "patch", args: e1}), text("edit 1"),
		calls(call{id: "c-dur-2", name: "patch", args: e2}), text("edit 2"),
	)
	h.submit(thread, "durable edit one")
	h.waitIdle(thread)
	h.submit(thread, "durable edit two")
	h.waitIdle(thread)

	q1 := mustQueryLine(t, h.host, h.cwd, "chron.txt", 1)
	if len(q1.Spans) != 1 || q1.Spans[0].State != AttrExact || q1.Spans[0].Attributions[0].Origin.CallID != "c-lc" {
		t.Fatalf("line 1 lost legacy create attribution: %+v", q1.Spans)
	}
	q2 := mustQueryLine(t, h.host, h.cwd, "chron.txt", 2)
	requireSingleExactOrigin(t, q2.Spans, thread.ID(), "c-dur-1")
	q3 := mustQueryLine(t, h.host, h.cwd, "chron.txt", 3)
	requireSingleExactOrigin(t, q3.Spans, thread.ID(), "c-dur-2")
}

func TestProvenanceReview3_MultiEditTurnUndoRestoresPreTurnAncestry(t *testing.T) {
	t.Parallel()
	h := newProvenanceHarness(t)
	thread := h.start()

	initBody := "alpha\nbeta\n"
	pCreate := replacePayload(replaceChange{Path: "multi.txt", Create: strPtr(initBody)})
	pEdit1 := replacePayload(replaceChange{Path: "multi.txt", Old: "alpha\n", New: "alpha-1\n"})
	pEdit2 := replacePayload(replaceChange{Path: "multi.txt", Old: "beta\n", New: "beta-2\n"})
	h.model.push(
		calls(call{id: "c-init", name: "patch", args: pCreate}), text("created"),
		calls(call{id: "c-m1", name: "patch", args: pEdit1}),
		calls(call{id: "c-m2", name: "patch", args: pEdit2}), text("twice edited"),
	)
	h.submit(thread, "create file")
	h.waitIdle(thread)
	h.submit(thread, "edit file twice in one turn")
	h.waitIdle(thread)

	preview, err := thread.UndoFiles(t.Context(), "", true)
	if err != nil {
		t.Fatalf("UndoFiles dryRun: %v", err)
	}
	if _, uerr := thread.UndoFiles(t.Context(), preview.TurnID, false); uerr != nil {
		t.Fatalf("UndoFiles apply: %v", uerr)
	}
	q1 := mustQueryLine(t, h.host, h.cwd, "multi.txt", 1)
	q2 := mustQueryLine(t, h.host, h.cwd, "multi.txt", 2)
	a1 := requireSingleExactOrigin(t, q1.Spans, thread.ID(), "c-init")
	a2 := requireSingleExactOrigin(t, q2.Spans, thread.ID(), "c-init")
	if a1.Tool == "undo" || a2.Tool == "undo" {
		t.Fatalf("undo stole original author attribution: a1=%+v a2=%+v", a1, a2)
	}
}

func TestProvenanceReview4_AliasRejectsStaleInlineSourceBytes(t *testing.T) {
	t.Parallel()
	h := newProvenanceHarness(t)
	thread := h.start()

	pCreate := replacePayload(replaceChange{Path: "inline.txt", Create: strPtr("one\n")})
	h.model.push(calls(call{id: "c-orig", name: "patch", args: pCreate}), text("created"))
	h.submit(thread, "create inline.txt")
	h.waitIdle(thread)

	cr, err := h.host.ChangeRead(t.Context(), ChangeReadParams{ThreadID: thread.ID(), CallID: "c-orig"})
	if err != nil || len(cr.Paths) != 1 {
		t.Fatalf("ChangeRead = %+v, %v", cr, err)
	}
	verID := cr.Paths[0].ResultVersionID

	_, err = h.host.BlameAliasRecord(t.Context(), BlameAliasRecordParams{
		WorkspaceRoot: h.cwd,
		Kind:          event.AliasKindSquash,
		TargetCommit:  "1111111111111111111111111111111111111111",
		Files: []BlameAliasFileInput{{
			Path:            "inline.txt",
			Op:              "update",
			SourceVersionID: verID,
			Content:         "xxx\n",
			Sources: []BlameAliasSourceInput{{
				VersionID: verID,
				Content:   "xxx\n",
			}},
		}},
	})
	if err != nil {
		t.Fatalf("BlameAliasRecord: %v", err)
	}
	q, err := h.host.BlameQuery(t.Context(), BlameQueryParams{
		WorkspaceRoot: h.cwd,
		Path:          "inline.txt",
		Commit:        "1111111111111111111111111111111111111111",
	})
	if err != nil {
		t.Fatalf("BlameQuery commit: %v", err)
	}
	if len(q.Spans) != 1 || q.Spans[0].State != AttrUnknown {
		t.Fatalf("stale inline source produced false attribution: %+v", q.Spans)
	}
}

func TestProvenanceReview5_ContextReadSharesMaxBytesBudget(t *testing.T) {
	t.Parallel()
	h := newProvenanceHarness(t)
	thread := h.start()

	pCreate := replacePayload(replaceChange{Path: "budget.txt", Create: strPtr("hello budget world\n")})
	todoPayload := `{"todos":[{"content":"first todo plan item","status":"in_progress"}]}`
	h.model.push(
		calls(
			call{id: "c-todo", name: "todo", args: todoPayload},
			call{id: "c-bud", name: "patch", args: pCreate},
		),
		text("done"),
	)
	h.submit(thread, "long user prompt exceeding twelve bytes")
	h.waitIdle(thread)

	cr, err := h.host.ChangeRead(t.Context(), ChangeReadParams{ThreadID: thread.ID(), CallID: "c-bud"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := h.host.BlameContextRead(t.Context(), BlameContextParams{
		ApplicationID: cr.ApplicationID,
		IncludePrompt: true,
		IncludePlan:   true,
		IncludeDiff:   true,
		MaxBytes:      20,
	})
	if err != nil {
		t.Fatalf("BlameContextRead: %v", err)
	}
	total := len(res.PromptRef.Text)
	for _, item := range res.PlanRef.Items {
		total += len(item.Text)
	}
	for _, d := range res.Diffs {
		total += len(d.Diff)
	}
	if total > 20 {
		t.Fatalf("combined context payload = %d bytes, want <= 20 (prompt=%d plan=%d diffs=%d)", total, len(res.PromptRef.Text), len(res.PlanRef.Items), len(res.Diffs))
	}
}

func TestProvenanceReview6_DisjointDuplicateLineCandidatesExcludeMiddleEdits(t *testing.T) {
	t.Parallel()
	h := newProvenanceHarness(t)
	thread := h.start()

	pCreate := replacePayload(replaceChange{Path: "dup.txt", Create: strPtr("dup\norig-mid\ndup\n")})
	pMid := replacePayload(replaceChange{Path: "dup.txt", Old: "orig-mid\n", New: "edited-mid\n"})
	h.model.push(
		calls(call{id: "c-dup-init", name: "patch", args: pCreate}), text("created"),
		calls(call{id: "c-mid-only", name: "patch", args: pMid}), text("edited middle"),
	)
	h.submit(thread, "create surrounding duplicates")
	h.waitIdle(thread)
	h.submit(thread, "edit middle line only")
	h.waitIdle(thread)

	midChange, err := h.host.ChangeRead(t.Context(), ChangeReadParams{ThreadID: thread.ID(), CallID: "c-mid-only"})
	if err != nil {
		t.Fatal(err)
	}
	h.write("dup.txt", "dup\n")
	q := mustQueryLine(t, h.host, h.cwd, "dup.txt", 1)
	if len(q.Spans) != 1 || q.Spans[0].State != AttrAmbiguous {
		t.Fatalf("expected ambiguous duplicate attribution, got %+v", q.Spans)
	}
	for _, attr := range q.Spans[0].Attributions {
		if attr.ApplicationID == midChange.ApplicationID {
			t.Fatalf("unrelated middle-line edit %s leaked into duplicate-line candidates: %+v", midChange.ApplicationID, q.Spans[0].Attributions)
		}
	}
}

func TestProvenanceReview6_AliasRetryUsesRecordedSourceAfterLaterEdits(t *testing.T) {
	t.Parallel()
	h := newProvenanceHarness(t)
	h.write("retry.txt", "base\n")
	first := replacePayload(replaceChange{Path: "retry.txt", Old: "base\n", New: "one\n"})
	second := replacePayload(replaceChange{Path: "retry.txt", Old: "one\n", New: "two\n"})
	h.model.push(
		calls(call{id: "c-first", name: "patch", args: first}), text("first"),
		calls(call{id: "c-second", name: "patch", args: second}), text("second"),
	)
	thread := h.start()
	h.submit(thread, "first edit")
	h.waitIdle(thread)

	params := BlameAliasRecordParams{
		WorkspaceRoot: h.cwd, AliasID: "alias-retry", Kind: event.AliasKindCommit,
		TargetCommit: "c-retry", Files: []BlameAliasFileInput{{Path: "retry.txt", Content: "one\n"}},
	}
	initial, err := h.host.BlameAliasRecord(t.Context(), params)
	if err != nil || initial.Replayed {
		t.Fatalf("initial BlameAliasRecord = %+v, %v", initial, err)
	}
	h.submit(thread, "second edit")
	h.waitIdle(thread)
	retry, err := h.host.BlameAliasRecord(t.Context(), params)
	if err != nil || !retry.Replayed {
		t.Fatalf("retry BlameAliasRecord = %+v, %v", retry, err)
	}
}

func TestProvenanceReview6_DeclinedCompletionRefsStayWithinTheirTurn(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalAsk))
	h.write("f.txt", "base\n")
	thread := h.start()
	sub := thread.Subscribe()
	defer thread.Unsubscribe(sub)

	runRepeatedDeclinedCalls(t, h, thread, sub)

	proj, err := h.host.buildProvenanceProjection()
	if err != nil {
		t.Fatal(err)
	}
	var declined []*projectedApp
	for _, app := range proj.appOrder {
		if app.event.Outcome == "declined" {
			declined = append(declined, app)
		}
	}
	if len(declined) != 2 {
		t.Fatalf("declined applications = %d, want 2", len(declined))
	}
	res, err := proj.buildBlameContext(declined[1], BlameContextParams{ApplicationID: declined[1].event.ApplicationID}, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if res.ToolCallRef.CompletedSeq <= declined[1].receiptSeq {
		t.Fatalf("second declined completion = %+v, receipt seq %d", res.ToolCallRef, declined[1].receiptSeq)
	}
	first, err := proj.buildBlameContext(declined[0], BlameContextParams{ApplicationID: declined[0].event.ApplicationID}, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if res.ToolCallRef.CompletedSeq == first.ToolCallRef.CompletedSeq {
		t.Fatalf("repeated declined calls share completion %d: first %+v second %+v", res.ToolCallRef.CompletedSeq, first.ToolCallRef, res.ToolCallRef)
	}
}

func runRepeatedDeclinedCalls(t *testing.T, h *harness, thread *Thread, sub <-chan Update) {
	t.Helper()
	payload1 := replacePayload(replaceChange{Path: "f.txt", Old: "base", New: "declined-1"})
	payload2 := replacePayload(replaceChange{Path: "f.txt", Old: "base", New: "declined-2"})
	h.model.push(
		calls(call{id: "dup-scope", name: "patch", args: payload1}), text("stopped-1"),
		calls(call{id: "dup-scope", name: "patch", args: payload2}), text("stopped-2"),
	)
	for _, prompt := range []string{"decline first", "decline second"} {
		h.submit(thread, prompt)
		req := waitApprovalPrompt(t, sub)
		if err := thread.Answer(req.RequestID, ReplyDecline); err != nil {
			t.Fatal(err)
		}
		h.waitIdle(thread)
	}
}

func TestProvenanceReview6_ForkedThreadEditsStayOwnedAfterSecondFork(t *testing.T) {
	t.Parallel()
	h := newProvenanceHarness(t)
	h.write("forked.txt", "base\n")
	root := h.start()
	forked, err := root.Fork(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer closeThread(t, forked)
	payload := replacePayload(replaceChange{Path: "forked.txt", Old: "base\n", New: "fork edit\n"})
	h.model.push(calls(call{id: "fork-edit-call", name: "patch", args: payload}), text("edited"))
	h.submit(forked, "edit in fork")
	h.waitIdle(forked)

	before, err := h.host.BlameStatus(t.Context(), BlameStatusParams{WorkspaceRoot: h.cwd})
	if err != nil {
		t.Fatal(err)
	}
	grandchild, err := forked.Fork(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer closeThread(t, grandchild)
	after, err := h.host.BlameStatus(t.Context(), BlameStatusParams{WorkspaceRoot: h.cwd})
	if err != nil {
		t.Fatal(err)
	}
	if after.ApplicationCount != before.ApplicationCount {
		t.Fatalf("second fork minted applications: before=%d after=%d", before.ApplicationCount, after.ApplicationCount)
	}
	q := mustQueryLine(t, h.host, h.cwd, "forked.txt", 1)
	requireSingleExactOrigin(t, q.Spans, forked.ID(), "fork-edit-call")
}

func TestProvenanceReview6_MaskedRecoverySpansAreUnavailable(t *testing.T) {
	t.Parallel()
	store, err := auth.Load(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const secretVal = "sk-live-secret-value-123456" //nolint:gosec // synthetic test-only secret
	if err = store.SetAPIKey("openai", secretVal); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, func(h *harness) { h.cfg.Auth = store })
	pre := []byte("public\n")
	post := []byte("key=" + secretVal + "\n")
	preRef, err := h.host.maskedBlob(pre)
	if err != nil {
		t.Fatal(err)
	}
	postRef, err := h.host.maskedBlob(post)
	if err != nil {
		t.Fatal(err)
	}
	publicRef, err := h.host.maskedBlob([]byte("public\n"))
	if err != nil {
		t.Fatal(err)
	}
	h.write("secret.env", string(post))

	create := event.FileChange{
		Path: "secret.env", PostSHA: snapshot.Digest([]byte("public\n")), PostBlob: publicRef,
	}
	edit := event.FileChange{
		Path: "secret.env", PreSHA: snapshot.Digest(pre), PreBlob: preRef,
		PostSHA: snapshot.Digest(post), PostBlob: postRef,
	}
	h.seed(prefix(openTurn("go"), []event.Event{
		assistantCall("c-create", "patch", `{"changes":[{"path":"secret.env","create":"public\\n"}]}`),
		startedCall("c-create", "patch", "edit", `{}`, create),
		event.ToolCompleted{CallID: "c-create", OK: true, Recovered: "none"},
		assistantCall("c-edit", "patch", `{"changes":[{"path":"secret.env","old":"public\\n","new":"secret"}]}`),
	}, approved("c-edit", "edit"), []event.Event{
		startedCall("c-edit", "patch", "edit", `{}`, edit),
	})...)
	h.recoverSession()

	q := mustQueryLine(t, h.host, h.cwd, "secret.env", 1)
	for _, sp := range q.Spans {
		if sp.State == AttrExact {
			t.Fatalf("masked recovery copied exact attribution: %+v", q.Spans)
		}
	}
	if len(q.Spans) == 0 {
		t.Fatal("masked recovery query returned no spans")
	}
}
