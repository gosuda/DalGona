//go:build gui

package chrome

import (
	"context"
	"encoding/json/jsontext"
	"image"
	"slices"
	"strings"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func tag(t *testing.T, r *guitest.Rig, word string) {
	t.Helper()
	want := []string{"dalgona", title, word}
	if got := r.Shell.WindowTitle(shell.Frame{View: r.View, Still: true}); !slices.Equal(strings.Split(got, " · "), want) || !r.HasLabel(word) {
		t.Fatalf("window title %q, want %q with corresponding state tag", got, want)
	}
}

func ready(t *testing.T, r *guitest.Rig) {
	connected(t, r)
	v, ok := r.View.Thread(thread)
	if !ok || !v.Live || len(v.Turns) != 0 || v.Thread.Status.Type != "idle" {
		t.Fatal("expected an idle thread with no recorded outcome")
	}
	tag(t, r, "Ready")
}

func working(t *testing.T, r *guitest.Rig) {
	connected(t, r)
	require(t, r.Fixture.Notify("turn/started", rpc.TurnStartedNotification{
		ThreadID: guitest.ThreadID, Turn: rpc.Turn{ID: turn, Status: rpc.StatusInProgress, StartedAt: guitest.BaseUnix - 15},
	}))
	require(t, r.Until("active build", func() bool {
		v, ok := r.View.Thread(thread)
		return ok && v.Live && v.ActiveTurn == turn
	}))
	tag(t, r, "Working")
}

func waiting(t *testing.T, r *guitest.Rig) {
	working(t, r)
	require(t, r.Fixture.Notify("thread/status/changed", rpc.ThreadStatusChangedNotification{
		ThreadID: guitest.ThreadID, Seq: 1, Status: rpc.ThreadStatus{Type: "active", ActiveFlags: []string{"waitingOnApproval"}},
	}))
	require(t, r.Wait("Waiting · needs approval"))
	tag(t, r, "Waiting")
}

func finishTurn(t *testing.T, r *guitest.Rig, status string) {
	t.Helper()
	final := rpc.Turn{ID: turn, Status: status, StartedAt: guitest.BaseUnix - 15, CompletedAt: guitest.BaseUnix, DurationMs: 15_000}
	if status == rpc.StatusFailed {
		final.Error = &rpc.TurnError{Message: "Build directory is read-only"}
	}
	require(t, r.Fixture.Notify("turn/completed", rpc.TurnCompletedNotification{ThreadID: guitest.ThreadID, Turn: final}))
	require(t, r.Until("recorded outcome", func() bool {
		v, ok := r.View.Thread(thread)
		return ok && v.ActiveTurn == "" && len(v.Turns) == 1 && v.Turns[0].Status == status
	}))
}

func loseConnection(t *testing.T, r *guitest.Rig, phase client.Phase, connection string) {
	t.Helper()
	require(t, r.Fixture.Phase(guitest.EndpointID, phase))
	require(t, r.Until(connection, func() bool {
		v, ok := r.View.Thread(thread)
		return ok && v.Phase == phase && !v.Live && v.Offline && r.HasLabel(connection)
	}))
}

func outcomes() []cases.Case {
	var out []cases.Case
	for _, tc := range []struct {
		state, step, status, word string
		phase                     client.Phase
		connection                string
	}{
		{"completed", "done", rpc.StatusCompleted, "Done", client.PhaseConnected, ""},
		{"interrupted", "stopped", "interrupted", "Stopped", client.PhaseConnected, ""},
		{"failed", "turn-error", rpc.StatusFailed, "Failed", client.PhaseConnected, ""},
		{"offline", "unfinished", rpc.StatusInProgress, "Offline", client.PhaseOffline, "Local · Offline"},
		{"offline", "retain-done", rpc.StatusCompleted, "Done", client.PhaseOffline, "Local · Offline"},
		{"reconnecting", "retain-failure", rpc.StatusFailed, "Failed", client.PhaseReconnecting, "Local · Reconnecting"},
	} {
		out = append(out, cases.Case{
			Component: 4, Route: "status", State: tc.state, Step: tc.step, Scene: guitest.Scene{Setup: emptyHistory},
			Exercise: func(t *testing.T, r *guitest.Rig) {
				working(t, r)
				if tc.status != rpc.StatusInProgress {
					finishTurn(t, r, tc.status)
				}
				if tc.phase != client.PhaseConnected {
					loseConnection(t, r, tc.phase, tc.connection)
				}
				v, ok := r.View.Thread(thread)
				if !ok || len(v.Turns) != 1 || v.Turns[0].ID != turn || v.Turns[0].Status != tc.status {
					t.Fatalf("connection phase %v lost the recorded %s turn", tc.phase, tc.status)
				}
				tag(t, r, tc.word)
			},
		})
	}
	return out
}

func queued(t *testing.T, r *guitest.Rig) {
	working(t, r)
	r.Owner.Submit(state.Enqueue{Key: keyForDraft, Draft: state.Draft{Text: followUp, Revision: 1}})
	require(t, r.Until("one queued follow-up", func() bool {
		q := r.View.FollowUps(keyForDraft)
		return len(q) == 1 && q[0].Text == followUp
	}))
	r.Access.Find(t, model, platform.RoleButton)
	r.Access.Find(t, "Status Ready", platform.RoleButton)
	if r.Size.X <= 320 && r.HasLabel("1 follow-up queued") {
		t.Fatal("narrow status band no longer hides the queue count")
	}
	if r.Size.X > 320 && r.Metric.PxPerSp == 1 {
		for _, name := range []string{"Approval Ask", "Sandbox Off", "Context 34% used", "1 follow-up queued"} {
			r.Access.Find(t, name, platform.RoleButton)
		}
	}
}

func details(t *testing.T, r *guitest.Rig) {
	queued(t, r)
	r.Access.Request(t, r.Access.Find(t, "Status Ready", platform.RoleButton), platform.ActionActivate)
	require(t, r.Wait("Close", messages.BandModelDetail(model)))
	if r.Size.X > 320 && r.Metric.PxPerSp == 1 {
		require(t, r.Wait("effort high", "approval Ask", "sandbox Off", "folder /workspace/dalgona", "1 follow-up queued", "context 34% used", "mark dalgona · intact · Ready"))
	}
	checkSheetLines(t, r, messages.BandModelDetail(model), nil, "effort high", "approval Ask", "sandbox Off", "folder /workspace/dalgona", "1 follow-up queued", "context 34% used", "mark dalgona · intact · Ready", messages.StatusMark{Variant: "intact", Word: "Ready"}.StatusDetail())
}

func sheetBody(t *testing.T, r *guitest.Rig, first string) input.SemanticNode {
	t.Helper()
	for _, n := range r.Nodes {
		if n.Desc.Label != first {
			continue
		}
		for _, parent := range r.Nodes {
			if parent.ID == n.ParentID && !parent.Desc.Bounds.Empty() && parent.Desc.Bounds.In(image.Rectangle{Max: r.Size}) {
				return parent
			}
		}
	}
	t.Fatal("missing sheet body")
	return input.SemanticNode{}
}

func matchesSheetLine(t *testing.T, body, n input.SemanticNode, hidden []string, next string) bool {
	t.Helper()
	if n.ParentID != body.ID {
		return false
	}
	if slices.Contains(hidden, n.Desc.Label) {
		t.Fatalf("hidden sheet line remains: %q", n.Desc.Label)
	}
	return n.Desc.Label == next && !n.Desc.Bounds.Empty()
}

func checkSheetLines(t *testing.T, r *guitest.Rig, first string, hidden []string, details ...string) {
	t.Helper()
	next := first
	body := sheetBody(t, r, next)
	viewport := body.Desc.Bounds
	center := viewport.Min.Add(viewport.Size().Div(2))
	for range 64 {
		step := 40
		for _, n := range r.Nodes {
			if !matchesSheetLine(t, body, n, hidden, next) {
				continue
			}
			if !n.Desc.Bounds.In(viewport) {
				step = min(step, max(1, n.Desc.Bounds.Max.Y-viewport.Max.Y))
				continue
			}
			if len(details) == 0 {
				return
			}
			next, details = details[0], details[1:]
		}
		require(t, r.Input(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: f32.Pt(float32(center.X), float32(center.Y)), Scroll: f32.Pt(0, float32(step))}))
	}
	t.Fatalf("sheet did not fully expose %q in %v", next, viewport)
}

func hideStatus(f *guitest.Fixture) error {
	f.Handlers["dalgona/settings/read"] = func(context.Context, jsontext.Value) (any, error) {
		return jsontext.Value(`{"settings":[{"key":"statusHide","value":["model","approval","context","mark"]}]}`), nil
	}
	return emptyHistory(f)
}

func bandPresent(t *testing.T, r *guitest.Rig, description string) bool {
	t.Helper()
	for _, n := range r.Access.Nodes {
		if n.Role == platform.RoleButton && n.Description == description && !n.Bounds.Empty() && n.Bounds.In(image.Rectangle{Max: r.Size}) {
			return true
		}
	}
	return false
}

func checkCompactHiddenBand(t *testing.T, r *guitest.Rig) {
	t.Helper()
	if r.Size.X > 320 {
		return
	}
	if bandPresent(t, r, "effort") || bandPresent(t, r, "folder") {
		t.Fatal("compact hidden band exposes effort or folder")
	}
	if r.Metric.PxPerSp > r.Metric.PxPerDp && bandPresent(t, r, "sandbox") {
		t.Fatal("compact hidden band exposes sandbox at larger text scale")
	}
	if r.Metric.PxPerSp == r.Metric.PxPerDp && !bandPresent(t, r, "sandbox") {
		t.Fatal("compact hidden band hides sandbox at default text scale")
	}
}

func hidden(t *testing.T, r *guitest.Rig) {
	connected(t, r)
	if got := r.View.Endpoints()[0].StatusHide; !slices.Equal(got, []string{"model", "approval", "context", "mark"}) {
		t.Fatalf("hidden status items: %q", got)
	}
	if r.Access.Find(t, model, platform.RoleButton).Description != "Model" {
		t.Fatal("statusHide removed the model from the header")
	}
	for _, n := range r.Access.Nodes {
		if n.Name == "Approval Ask" || n.Name == "Context 34% used" || n.Name == markLabel {
			t.Fatalf("hidden status control remains: %+v", n)
		}
	}
	checkCompactHiddenBand(t, r)
	r.Access.Request(t, r.Access.Find(t, "Status Ready", platform.RoleButton), platform.ActionActivate)
	require(t, r.Wait("Close", messages.BandModelDetail(model)))
	checkSheetLines(t, r, messages.BandModelDetail(model), []string{"approval Ask", "context 34% used", "mark dalgona · intact · Ready"}, "effort high", "sandbox Off", "folder /workspace/dalgona", messages.StatusMark{Variant: "intact", Word: "Ready"}.StatusDetail())
	require(t, r.Click("Close"))
	require(t, r.Wait("Status Ready", model))
}

func fallback(t *testing.T, r *guitest.Rig) {
	connected(t, r)
	r.Owner.Submit(state.SetThreadSandbox{Thread: thread, Mode: "read-only"})
	require(t, r.Until("requested read-only, effective off", func() bool {
		v, ok := r.View.Thread(thread)
		return ok && v.Sandbox == "read-only" && v.EffectiveSandbox == "off"
	}))
	require(t, r.Wait("sandbox mode: off"))
	checkSheetLines(t, r, "sandbox mode: off", nil, "requested mode: read-only", "backend: unknown", "outer sandbox: no")
}

func unavailableSandbox(f *guitest.Fixture) error {
	f.Capabilities.Sandbox = &rpc.SandboxCapabilities{Backend: "local", UnavailableCause: "not installed", OuterSandbox: true}
	return nil
}

func unavailable(t *testing.T, r *guitest.Rig) {
	connected(t, r)
	if r.Shell.Open() != (state.ThreadKey{}) || r.View.Endpoints()[0].Capabilities.Sandbox.Available {
		t.Fatal("expected no thread and an unavailable sandbox backend")
	}
	require(t, r.Wait("sandbox mode: off"))
	checkSheetLines(t, r, "sandbox mode: off", nil, "requested mode: workspace-write", "backend: local (unavailable: not installed)", "outer sandbox: yes")
}

func emptyMark(t *testing.T, r *guitest.Rig) {
	emptyWindow(t, r)
	for _, n := range r.Nodes {
		if n.Desc.Label == markLabel && n.Desc.Description == "Ready" && n.Desc.Bounds.Dx() == 48 && n.Desc.Bounds.Dy() == 48 {
			return
		}
	}
	t.Fatal("missing 48 dp Ready mark in the empty workspace")
}

type markEvidence struct {
	name, description, mark string
	details                 []string
}

func checkBandMark(t *testing.T, r *guitest.Rig, description string) bool {
	t.Helper()
	for _, n := range r.Access.Nodes {
		if n.Role != platform.RoleButton || n.Name != markLabel {
			continue
		}
		if n.Description != description || n.Bounds.Dx() < 24 || n.Bounds.Dy() < 24 {
			t.Fatalf("mark disagrees with the status or is too small: %+v", n)
		}
		return true
	}
	return false
}

func checkMark(t *testing.T, r *guitest.Rig, expected markEvidence) {
	t.Helper()
	name := expected.name
	status := r.Access.Find(t, name, platform.RoleButton)
	if status.Description != expected.description || status.Bounds.Empty() {
		t.Fatalf("missing visible status for %q: %+v", name, status)
	}
	found := checkBandMark(t, r, expected.mark)
	if r.Size.X > 320 && r.Metric.PxPerSp == 1 {
		if found {
			return
		}
		t.Fatal("the wide band lost its mark")
	}
	r.Access.Request(t, status, platform.ActionActivate)
	require(t, r.Wait("Status", "Close"))
	checkSheetLines(t, r, messages.BandModelDetail(model), nil, expected.details...)
	require(t, r.Click("Close"))
	require(t, r.Wait(name))
}

func highContext(t *testing.T, r *guitest.Rig) {
	connected(t, r)
	require(t, r.Fixture.Notify("thread/tokenUsage/updated", rpc.ThreadTokenUsageUpdatedNotification{
		ThreadID: guitest.ThreadID, TurnID: "turn-1", TokenUsage: rpc.ThreadTokenUsage{ModelContextWindow: 200_000, EstimatedContextTokens: new(170_000)},
	}))
	require(t, r.Wait("Status High context · 85%+"))
	if r.Size.X > 320 && r.Metric.PxPerSp == 1 {
		require(t, r.Wait("Context 85% used"))
	}
	checkMark(t, r, markEvidence{"Status High context · 85%+", "status · hairline-crack · High context · 85%+", "mark · hairline-crack · High context · 85%+", []string{"context 85% used", "mark dalgona · hairline-crack · High context · 85%+", messages.StatusMark{Variant: "hairline-crack", Word: "High context · 85%+"}.StatusDetail()}})
}

func verified(t *testing.T, r *guitest.Rig) {
	working(t, r)
	finishTurn(t, r, rpc.StatusCompleted)
	require(t, r.Fixture.Notify("dalgona/turn/judged", rpc.TurnJudgedNotification{
		ThreadID: guitest.ThreadID, TurnID: turn, Verdict: "clean", Summary: "All build checks passed",
	}))
	require(t, r.Until("clean review of completed build", func() bool {
		v, ok := r.View.Thread(thread)
		return ok && len(v.Turns) == 1 && v.Turns[0].Review != nil && v.Turns[0].Review.Verdict == "clean"
	}))
	tag(t, r, "Done")
	checkMark(t, r, markEvidence{"Status Verified", "status · stamped-clean · Verified", "mark · stamped-clean · Verified", []string{"mark dalgona · stamped-clean · Verified", messages.StatusMark{Variant: "stamped-clean", Word: "Verified"}.StatusDetail()}})
}
