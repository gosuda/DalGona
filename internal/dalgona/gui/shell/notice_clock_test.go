//go:build gui

package shell

import (
	"image"
	"testing"
	"time"

	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestHiddenProgressArrivesWhenItsRecoveryBecomesVisible(t *testing.T) {
	h := newHarness(t)
	snap := noticesView()
	snap.Mutations = []state.MutationView{{
		OperationID: "send", Method: "turn/start", State: state.MutationReconciling,
		Key: state.DraftKey{Window: testWindow, Endpoint: local, Thread: "thread-0"},
	}}
	for i, text := range []string{"one", "two", "three", "four", "five"} {
		snap.Notices = append(snap.Notices, state.Notice{ID: uint64(i + 1), Endpoint: local, Text: text, Tone: state.NoticeError})
	}
	h.settle(snap.View())
	const pending = "Checking whether send the message reached local…"
	requireAnnouncements(t, h, platform.AnnounceProgress, pending, 0)
	snap.Notices = snap.Notices[1:]
	h.settle(snap.View())
	requireBanner(t, h, pending, 1)
	requireAnnouncements(t, h, platform.AnnounceProgress, pending, 1)
}

func TestRetiredProgressDoesNotWakeOrSpeakAfterDismiss(t *testing.T) {
	h := newHarness(t)
	v := noticesView(
		state.Notice{ID: 1, Text: "saved", Tone: state.NoticeStatus},
		state.Notice{ID: 2, Text: "saved", Tone: state.NoticeStatus},
	).View()
	h.settle(v)
	requireAnnouncements(t, h, platform.AnnounceProgress, "saved", 1)
	h.click(v, "Dismiss")
	dismiss := submitted[state.DismissNotice](h.take())
	if len(dismiss) != 1 || dismiss[0].ID != 2 {
		t.Fatalf("dismiss targeted %v, want the replacement", dismiss)
	}
	empty := noticesView().View()
	h.settle(empty)
	if due := h.shell.nextWakeup(h.now); !due.IsZero() {
		t.Fatalf("retired progress left a wakeup at %v", due)
	}
	h.now = h.now.Add(time.Second)
	h.frame(empty)
	requireAnnouncements(t, h, platform.AnnounceProgress, "saved", 1)
}

func TestStatusSnapshotAndAnnouncementAdvanceInTheSameFrame(t *testing.T) {
	h := newHarness(t)
	h.ax = accesstest.New()
	v := noticesView(
		state.Notice{ID: 1, Text: "reading", Tone: state.NoticeStatus},
		state.Notice{ID: 2, Text: "ready", Tone: state.NoticeStatus},
	).View()
	h.settle(v)
	requireAnnouncements(t, h, platform.AnnounceProgress, "ready", 0)
	h.now = h.now.Add(time.Second)
	h.frame(v)
	requireAnnouncements(t, h, platform.AnnounceProgress, "ready", 1)
	if n := h.ax.Find(t, statusLabel, platform.RoleStatus); n.Value != "ready" {
		t.Fatalf("reader heard ready, but the live region still reports %q", n.Value)
	}
}

func TestRepeatedTransientKeepsOnlyTheReplacementDeadline(t *testing.T) {
	h := newHarness(t)
	v := connectedView().View()
	h.shell.notices.transient("path copied", h.now)
	h.settle(v)
	h.now = h.now.Add(2 * time.Second)
	latest := h.now
	h.shell.notices.transient("path copied", latest)
	h.settle(v)
	requireBanner(t, h, "path copied", 1)
	if due := h.shell.nextWakeup(h.now); !due.Equal(latest.Add(4 * time.Second)) {
		t.Fatalf("the repeated confirmation expires at %v, want four seconds from the latest copy at %v", due, latest)
	}
}

type resolvedRequest struct{ *requestPart }

func (r resolvedRequest) Layout(gtx layout.Context, env Env) layout.Dimensions {
	env.Announce(platform.Announcement{Kind: platform.AnnounceCompletion, Text: "Decision accepted"})
	return r.requestPart.Layout(gtx, env)
}

func TestResolutionSupersedesWaitingAtTheProgressDeadline(t *testing.T) {
	h := newHarness(t)
	h.ax = accesstest.New()
	v := connectedView().View()
	h.settle(v)
	h.shell.announce(platform.Announcement{Kind: platform.AnnounceProgress, Text: "Checking the decision"})
	h.shell.announce(platform.Announcement{Kind: platform.AnnounceProgress, Text: "Waiting for the decision"})
	requireAnnouncements(t, h, platform.AnnounceProgress, "Waiting for the decision", 0)
	if h.shell.nextWakeup(h.now).IsZero() {
		t.Fatal("the waiting message did not schedule a delivery")
	}
	h.shell.parts.Request = resolvedRequest{h.request}
	h.now = h.now.Add(time.Second)
	h.frame(v)
	requireAnnouncements(t, h, platform.AnnounceCompletion, "Decision accepted", 1)
	requireAnnouncements(t, h, platform.AnnounceProgress, "Waiting for the decision", 0)
	if n := h.ax.Find(t, statusLabel, platform.RoleStatus); n.Value != "Decision accepted" {
		t.Fatalf("retained status %q after the decision resolved", n.Value)
	}
	if !h.has(statusLabel + ": Decision accepted") {
		t.Fatalf("Gio retained a stale status after the decision resolved: %v", h.labels())
	}
}

type statusComposer struct{ *focusPart }

func (c *statusComposer) Layout(gtx layout.Context, env Env) layout.Dimensions {
	return access.Group(gtx, platform.SemanticNode{ID: "composer", Role: platform.RoleTextField, Name: "Composer", Action: "edit"}, access.Actions{}, func(gtx layout.Context) layout.Dimensions {
		return c.focusPart.Layout(gtx, env)
	})
}

func TestStatusThrottledProgressDeliversAtDeadlineWithZeroDockBudget(t *testing.T) {
	h := newHarness(t)
	h.ax = accesstest.New()
	v := noticesView(
		state.Notice{ID: 1, Text: "reading", Tone: state.NoticeStatus},
		state.Notice{ID: 2, Text: "ready", Tone: state.NoticeStatus},
	).View()
	h.settle(v)
	requireAnnouncements(t, h, platform.AnnounceProgress, "ready", 0)
	due := h.shell.nextWakeup(h.now)
	if due.IsZero() {
		t.Fatal("the throttled ready message did not schedule a delivery")
	}
	composerLayouts := len(h.composer.envs)
	h.size = image.Pt(1280, int(theme.IdleDockClearance))
	h.now = due.Add(-16 * time.Millisecond)
	h.frame(v)
	if len(h.composer.envs) != composerLayouts {
		t.Fatalf("dock body ran at zero budget: composer layouts grew from %d to %d", composerLayouts, len(h.composer.envs))
	}
	requireAnnouncements(t, h, platform.AnnounceProgress, "ready", 1)
	if wake := h.shell.nextWakeup(h.now); !wake.IsZero() {
		t.Fatalf("delivered progress left a wakeup at %v", wake)
	}
	h.size = image.Pt(1280, 800)
	h.frame(v)
	requireAnnouncements(t, h, platform.AnnounceProgress, "ready", 1)
	if n := h.ax.Find(t, statusLabel, platform.RoleStatus); n.Value != "ready" {
		t.Fatalf("reader heard ready, but the live region still reports %q", n.Value)
	}
}

func TestStatusNativeSiblingOrderIsErrorsStatusComposer(t *testing.T) {
	h := newHarness(t)
	h.ax = accesstest.New()
	h.shell.parts.Composer = &statusComposer{h.composer}
	h.settle(connectedView().View())
	find := func(name string, role platform.Role) (int, platform.SemanticNode) {
		for i, n := range h.ax.Nodes {
			if n.Name == name && n.Role == role {
				return i, n
			}
		}
		t.Fatalf("no native node %q with role %v among %v", name, role, h.ax.Nodes)
		return -1, platform.SemanticNode{}
	}
	errorsAt, errorsNode := find(errorsLabel, platform.RoleAlert)
	statusAt, statusNode := find(statusLabel, platform.RoleStatus)
	composerAt, composerNode := find("Composer", platform.RoleTextField)
	if errorsNode.Parent != statusNode.Parent || statusNode.Parent != composerNode.Parent {
		t.Fatalf("errors, status, and composer are not siblings: parents %q, %q, %q", errorsNode.Parent, statusNode.Parent, composerNode.Parent)
	}
	if errorsAt >= statusAt || statusAt >= composerAt {
		t.Fatalf("native sibling order errors=%d status=%d composer=%d, want errors, status, composer", errorsAt, statusAt, composerAt)
	}
}
