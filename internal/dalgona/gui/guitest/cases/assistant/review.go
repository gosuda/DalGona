//go:build gui

package assistant

import (
	"image"
	"slices"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func reviewCases() []cases.Case {
	const (
		start        = "Start review"
		instructions = "  Check cancellation and retries.\nKeep the public API.  "
		branch       = "release/desktop-2"
		commit       = "D1a0b2c"
		failed       = "Review requires a Git workspace"
	)
	reviewStart := func(target rpc.ReviewTarget, result any) setup {
		return script(call("review/start", rpc.ReviewStartParams{ThreadID: guitest.ThreadID, Target: target}, result))
	}
	var out []cases.Case
	for _, tc := range []struct {
		state, step, option, field, text, detail string
		submit                                   setup
	}{
		{"uncommitted", "open", "Uncommitted changes", "", "", "Review target", nil},
		{"base-branch", "edit", "Base branch", "Base branch name", branch, "Base branch name", nil},
		{"base-branch", "invalid", "Base branch", "Base branch name", "-bad", "cannot start with a hyphen", nil},
		{"commit", "edit", "Commit", "Commit id", commit, "Commit id", nil},
		{"commit", "invalid", "Commit", "Commit id", "abc", "4 to 64 hexadecimal digits", nil},
		{"custom", "edit", "Custom", "Review instructions", instructions, "Review instructions", nil},
		{"custom", "blank", "Custom", "Review instructions", "   ", "Enter review instructions", nil},
		{"busy", "start-branch", "Base branch", "Base branch name", branch, "Starting the review", reviewStart(rpc.ReviewTarget{Type: "baseBranch", Branch: branch}, pending{})},
		{"failed", "start-commit", "Commit", "Commit id", commit, failed, reviewStart(rpc.ReviewTarget{Type: "commit", SHA: commit}, &rpc.RPCError{Code: rpc.CodeInternal, Message: failed})},
		{"failed", "start-custom", "Custom", "Review instructions", instructions, failed, reviewStart(rpc.ReviewTarget{Type: "custom", Instructions: instructions}, &rpc.RPCError{Code: rpc.CodeInternal, Message: failed})},
	} {
		out = append(out, review.screen(tc.state, tc.step, tc.detail, tc.submit, func(t *testing.T, r *guitest.Rig) {
			if tc.field != "" {
				r.Access.Request(t, control(t, r, tc.option, platform.RoleRadioButton), platform.ActionActivate)
				readPanel(t, r, tc.field)
				edit(t, r, tc.field, tc.text)
			}
			button(t, r, start, enabled)
			switch tc.step {
			case "open", "edit":
			case "start-branch":
				click(t, r, start)
				readPanel(t, r, tc.detail)
				must(t, r.WaitBusy(start, "Starting"))
			default:
				click(t, r, start)
				panelError(t, r, tc.detail)
				button(t, r, start, enabled)
			}
			checkReviewSelection(t, r, tc.option)
			if tc.field != "" && control(t, r, tc.field, platform.RoleTextField).Value != tc.text {
				t.Fatalf("lost the original %q value after %s", tc.field, tc.step)
			}
		}))
	}
	return append(out, followReview(start, failed))
}

func followReview(start, failed string) cases.Case {
	const destination = "desktop-review"
	return cases.Case{
		Component: review.component, Route: review.route, State: "started", Step: "follow-thread",
		Scene: guitest.Scene{Panel: review.route, Label: "Close", Setup: func(f *guitest.Fixture) error {
			thread := f.Threads[0]
			thread.ID, thread.Name, thread.SessionID = destination, "Review desktop changes", "review-session"
			f.Threads = append(f.Threads, thread)
			want := rpc.ReviewStartParams{ThreadID: guitest.ThreadID, Target: rpc.ReviewTarget{Type: "uncommittedChanges"}}
			return script(
				call("review/start", want, &rpc.RPCError{Code: rpc.CodeInternal, Message: failed}),
				call("review/start", want, rpc.ReviewStartResponse{ReviewThreadID: destination}),
			)(f)
		}},
		Exercise: func(t *testing.T, r *guitest.Rig) {
			readPanel(t, r, start)
			click(t, r, start)
			panelError(t, r, failed)
			target := state.ThreadKey{Endpoint: guitest.EndpointID, Thread: destination}
			followReviewHistory(t, r, start, target)
			must(t, r.Until("review thread with rendered answer", func() bool {
				return r.Shell.Open() == target && !r.HasLabel(start) && reviewTranscriptReady(r, target)
			}))
			r.Access.Find(t, "Offscreen chrome verification", platform.RoleHeading)
		},
	}
}

func followReviewHistory(t *testing.T, r *guitest.Rig, start string, target state.ThreadKey) {
	t.Helper()
	release := r.HoldLatestReply(target)
	if release == nil {
		t.Fatal("the review needs a prompt and an answer")
	}
	click(t, r, start)
	must(t, release())
}

func reviewTranscriptReady(r *guitest.Rig, target state.ThreadKey) bool {
	tv, ok := r.View.Thread(target)
	if !ok || !tv.Live || !tv.HistoryComplete || !r.ContentReadsSettled(tv) {
		return false
	}
	if r.HasLabel("Loading content") || r.HasLabel("Formatting…") || r.HasLabel("Content could not load:") {
		return false
	}
	return slices.ContainsFunc(r.Access.Nodes, func(n platform.SemanticNode) bool {
		return n.Role == platform.RoleCode && n.Bounds.Overlaps(image.Rectangle{Max: r.Size})
	})
}

func checkReviewSelection(t *testing.T, r *guitest.Rig, option string) {
	t.Helper()
	for _, name := range []string{"Uncommitted changes", "Base branch", "Commit", "Custom"} {
		choice := control(t, r, name, platform.RoleRadioButton)
		if choice.Checked != (option == name) || choice.Bounds.Empty() {
			t.Fatalf("want only %q selected, got %+v", option, choice)
		}
	}
}
