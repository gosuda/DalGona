//go:build gui

package chrome

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"image"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/pointer"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const interruptFailure = "The runner is busy"

type noticeEvidence struct {
	snapshot *platform.SemanticSnapshot
	failures []string
}

func (e *noticeEvidence) SnapshotChanged(_, next *platform.SemanticSnapshot) {
	e.snapshot = next
}

func (e *noticeEvidence) Announced(n platform.Announcement) {
	if n.Kind == platform.AnnounceFailure {
		e.failures = append(e.failures, n.Text)
	}
}

func notices() []cases.Case {
	sc := guitest.Scene{Setup: interruptFailureOnce}
	return []cases.Case{
		{Component: 7, Route: "notices", State: "failed", Step: "interrupt", Scene: sc, Exercise: failedInterrupt},
		{Component: 7, Route: "notices", State: "retry", Step: "acknowledged", Scene: sc, Exercise: bothInputs(retryInterrupt)},
		{Component: 7, Route: "notices", State: "dismissed", Step: "composer-focus", Scene: sc, Exercise: bothInputs(dismissInterrupt)},
	}
}

type noticeActivation func(*testing.T, *guitest.Rig, string)

func bothInputs(exercise func(*testing.T, *guitest.Rig, noticeActivation)) func(*testing.T, *guitest.Rig) {
	return func(t *testing.T, r *guitest.Rig) {
		assets, err := guitest.LoadAssets()
		require(t, err)
		native, err := r.Remount(assets)
		require(t, err)
		exercise(t, native, requestDockAction)
		exercise(t, r, clickDockAction)
	}
}

func requestDockAction(t *testing.T, r *guitest.Rig, name string) {
	t.Helper()
	r.Access.Request(t, dockAction(t, r, name), platform.ActionActivate)
}

func clickDockAction(t *testing.T, r *guitest.Rig, name string) {
	t.Helper()
	n := dockAction(t, r, name)
	button, ok := r.Button(name)
	if !ok || button.Desc.Bounds != n.Bounds {
		t.Fatalf("%s pointer bounds %v do not match visible action %v", name, button.Desc.Bounds, n.Bounds)
	}
	require(t, r.Click(name))
}

func interruptFailureOnce(f *guitest.Fixture) error {
	attempts := 0
	f.Handlers["turn/interrupt"] = func(_ context.Context, raw jsontext.Value) (any, error) {
		var params rpc.TurnInterruptParams
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, err
		}
		attempts++
		if params.ThreadID != guitest.ThreadID || params.TurnID != turn || attempts > 2 {
			return nil, &rpc.RPCError{Code: rpc.CodeInvalidRequest, Message: "Unexpected interrupt target or count"}
		}
		if attempts == 1 {
			return nil, &rpc.RPCError{Code: rpc.CodeInvalidRequest, Message: interruptFailure}
		}
		return struct{}{}, f.Notify("turn/completed", rpc.TurnCompletedNotification{
			ThreadID: params.ThreadID, Turn: rpc.Turn{ID: params.TurnID, Status: "interrupted", CompletedAt: guitest.BaseUnix},
		})
	}
	return emptyHistory(f)
}

func failActiveInterrupt(t *testing.T, r *guitest.Rig, activate noticeActivation) {
	t.Helper()
	activate(t, r, "Interrupt")
	require(t, r.Until("failed interrupt", func() bool {
		ops := r.View.Mutations()
		return len(ops) == 1 && ops[0].State == state.MutationFailed
	}))
	op := r.View.Mutations()[0]
	if op.Method != "turn/interrupt" || op.Key != keyForDraft || op.Err == nil || op.Err.Error() != interruptFailure {
		t.Fatalf("wrong failure: %+v", op)
	}
	if v, ok := r.View.Thread(thread); !ok || v.ActiveTurn != turn {
		t.Fatal("failed interrupt did not preserve the active turn")
	}
}

func failedInterrupt(t *testing.T, r *guitest.Rig) { interruptWith(t, r, requestDockAction) }
func interruptWith(t *testing.T, r *guitest.Rig, activate noticeActivation) image.Rectangle {
	working(t, r)
	before := r.Access.Find(t, "Message", platform.RoleTextField).Bounds
	var evidence noticeEvidence
	defer r.Access.Tree.Observe(&evidence)()
	failActiveInterrupt(t, r, activate)
	const message = "Interrupt failed: " + interruptFailure
	if len(evidence.failures) != 1 || evidence.failures[0] != message {
		t.Fatalf("interrupt failure announcements: %q", evidence.failures)
	}
	evidence.checkVisibleRecovery(t, r, message)
	return before
}

func (e *noticeEvidence) checkVisibleRecovery(t *testing.T, r *guitest.Rig, message string) {
	t.Helper()
	if !r.HasLabel(message) || e.snapshot != r.Access.Tree.Snapshot() {
		t.Fatal("missing interrupt cause or accessibility update for recovery actions")
	}
	for _, action := range []string{"Retry", "Dismiss"} {
		dockAction(t, r, action)
	}
}

func dockAction(t *testing.T, r *guitest.Rig, name string) platform.SemanticNode {
	t.Helper()
	dock := dockBounds(t, r)
	at := dock.Min.Add(dock.Size().Div(2))
	height := r.Metric.Dp(unit.Dp(theme.ControlHeight))
	for i := range 32 {
		n := r.Access.Find(t, name, platform.RoleButton)
		if !n.Disabled && n.Bounds.In(dock) && n.Bounds.Dx() >= height && n.Bounds.Dy() >= height {
			return n
		}
		delta := height / 2
		if i == 0 {
			delta = -r.Size.Y * 2
		}
		require(t, r.Input(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: f32.Pt(float32(at.X), float32(at.Y)), Scroll: f32.Pt(0, float32(delta))}))
		require(t, r.Advance(0))
	}
	t.Fatalf("could not reveal enabled %s in dock %v: %+v", name, dock, r.Access.Find(t, name, platform.RoleButton))
	return platform.SemanticNode{}
}

func retryInterrupt(t *testing.T, r *guitest.Rig, activate noticeActivation) {
	interruptWith(t, r, activate)
	activate(t, r, "Retry")
	require(t, r.Until("retry interrupted the original turn", func() bool {
		v, ok := r.View.Thread(thread)
		return ok && v.ActiveTurn == "" && len(v.Turns) == 1 && v.Turns[0].ID == turn && v.Turns[0].Status == "interrupted" && len(r.View.Mutations()) == 0
	}))
	tag(t, r, "Stopped")
}

func dismissInterrupt(t *testing.T, r *guitest.Rig, activate noticeActivation) {
	before := interruptWith(t, r, activate)
	activate(t, r, "Dismiss")
	require(t, r.Until("dismissed failure", func() bool { return len(r.View.Mutations()) == 0 && !r.HasLabel("Dismiss") }))
	v, ok := r.View.Thread(thread)
	if !ok || v.ActiveTurn != turn || !r.Router.Source().Focused(r.Composer.FocusTag()) {
		t.Fatal("Dismiss must leave the turn running and restore composer focus")
	}
	require(t, r.Advance(0))
	field := r.Access.Find(t, "Message", platform.RoleTextField)
	dock := dockBounds(t, r)
	if field.Bounds.Empty() || !field.Bounds.In(dock) || field.Bounds.Dy() < r.Metric.Sp(unit.Sp(theme.InputTextSize)) {
		t.Fatalf("dismissed failure left Message %v outside dock %v", field.Bounds, dock)
	}
	if field.Bounds != before {
		t.Fatalf("dismissal moved the message field from %v to %v", before, field.Bounds)
	}
}
