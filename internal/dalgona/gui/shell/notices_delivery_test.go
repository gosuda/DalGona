//go:build gui

package shell

import (
	"errors"
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func announcementCount(h *harness, kind platform.AnnouncementKind, text string) int {
	count := 0
	for _, a := range h.announced {
		if a.Kind == kind && a.Text == text {
			count++
		}
	}
	return count
}

func requireAnnouncements(t *testing.T, h *harness, kind platform.AnnouncementKind, text string, want int) {
	t.Helper()
	if got := announcementCount(h, kind, text); got != want {
		t.Fatalf("announcements kind=%v text=%q got %d want %d: %v", kind, text, got, want, h.announced)
	}
}

func bannerCount(h *harness, text string) int {
	count := 0
	for _, n := range h.nodes {
		if n.Desc.Label == text {
			count++
		}
	}
	return count
}

func requireBanner(t *testing.T, h *harness, text string, want int) {
	t.Helper()
	if got := bannerCount(h, text); got != want {
		t.Fatalf("banner %q drawn %d times want %d: %v", text, got, want, h.labels())
	}
}

func TestNoticeDeliverySimultaneousIdenticalFailuresAnnounceBothOneBanner(t *testing.T) {
	h := newHarness(t)
	v := noticesView(
		state.Notice{ID: 1, Endpoint: local, Text: "queue full", Tone: state.NoticeError},
		state.Notice{ID: 2, Endpoint: local, Text: "queue full", Tone: state.NoticeError},
	).View()
	h.settle(v)
	h.frame(v)
	requireAnnouncements(t, h, platform.AnnounceFailure, "queue full", 2)
	requireBanner(t, h, "queue full", 1)
	if !h.has(errorsLabel + ": queue full") {
		t.Fatalf("alert channel lost the failure text: %v", h.labels())
	}
}

func TestNoticeDeliveryRemovalDoesNotRepeatSurvivingNotice(t *testing.T) {
	h := newHarness(t)
	both := noticesView(
		state.Notice{ID: 1, Endpoint: local, Text: "queue full", Tone: state.NoticeError},
		state.Notice{ID: 2, Endpoint: local, Text: "queue full", Tone: state.NoticeError},
	).View()
	h.settle(both)
	requireAnnouncements(t, h, platform.AnnounceFailure, "queue full", 2)
	requireBanner(t, h, "queue full", 1)

	survivor := noticesView(state.Notice{ID: 1, Endpoint: local, Text: "queue full", Tone: state.NoticeError}).View()
	h.settle(survivor)
	h.frame(survivor)
	requireAnnouncements(t, h, platform.AnnounceFailure, "queue full", 2)
	requireBanner(t, h, "queue full", 1)

	h.settle(noticesView().View())
	requireAnnouncements(t, h, platform.AnnounceFailure, "queue full", 2)
	requireBanner(t, h, "queue full", 0)

	again := noticesView(state.Notice{ID: 3, Endpoint: local, Text: "queue full", Tone: state.NoticeError}).View()
	h.settle(again)
	requireAnnouncements(t, h, platform.AnnounceFailure, "queue full", 3)
	requireBanner(t, h, "queue full", 1)
}

func TestNoticeDeliveryIdenticalMutationFailuresAnnounceBoth(t *testing.T) {
	h := newHarness(t)
	snap := connectedView()
	snap.Endpoints = []state.EndpointView{endpoint(local, "local", client.PhaseConnected)}
	for _, op := range []string{"op-a", "op-b"} {
		snap.Mutations = append(snap.Mutations, state.MutationView{
			OperationID: op,
			Key:         state.DraftKey{Endpoint: local, Window: testWindow, Thread: "thread-0"},
			Method:      "turn/start",
			State:       state.MutationFailed,
			Err:         errors.New("boom"),
			Payload:     state.Draft{Text: "hello"},
		})
	}
	v := snap.View()
	h.settle(v)
	h.frame(v)
	requireAnnouncements(t, h, platform.AnnounceFailure, "Could not send the message on local: boom", 2)
	requireBanner(t, h, "Could not send the message on local: boom", 1)
}

func TestNoticeDeliveryCorrectionAnnouncesNewTextOnce(t *testing.T) {
	h := newHarness(t)
	mu := state.MutationView{
		OperationID: "op-correct",
		Key:         state.DraftKey{Endpoint: local, Window: testWindow, Thread: "thread-0"},
		Method:      "turn/start",
		State:       state.MutationReconciling,
		Payload:     state.Draft{Text: "hello"},
	}
	checking := mutationView(mu, client.PhaseConnected)
	h.settle(checking)
	h.frame(checking)
	requireAnnouncements(t, h, platform.AnnounceProgress, "Checking whether send the message reached local…", 1)

	mu.State = state.MutationFailed
	mu.Err = errors.New("boom")
	failed := mutationView(mu, client.PhaseConnected)
	h.settle(failed)
	h.frame(failed)
	requireAnnouncements(t, h, platform.AnnounceProgress, "Checking whether send the message reached local…", 1)
	requireAnnouncements(t, h, platform.AnnounceFailure, "Could not send the message on local: boom", 1)
	requireBanner(t, h, "Could not send the message on local: boom", 1)
}

func TestNoticeDeliveryIdenticalTextKeepsFailureAndProgressOutcomes(t *testing.T) {
	h := newHarness(t)
	h.ax = accesstest.New()
	h.shell.notices.transient("queue full", h.now)
	v := noticesView(state.Notice{ID: 1, Endpoint: local, Text: "queue full", Tone: state.NoticeError}).View()
	h.settle(v)
	h.frame(v)
	requireAnnouncements(t, h, platform.AnnounceFailure, "queue full", 1)
	requireAnnouncements(t, h, platform.AnnounceProgress, "queue full", 1)
	requireBanner(t, h, "queue full", 1)
	if !h.has(errorsLabel+": queue full") || !h.has(statusLabel+": queue full") {
		t.Fatalf("separate channels lost an outcome: %v", h.labels())
	}
	if gotAlert, gotStatus := h.ax.Find(t, errorsLabel, platform.RoleAlert).Value, h.ax.Find(t, statusLabel, platform.RoleStatus).Value; gotAlert != "queue full" || gotStatus != "queue full" {
		t.Fatalf("access values alert=%q status=%q want queue full", gotAlert, gotStatus)
	}
}

func TestNoticeDeliveryIdenticalProgressFlushesSecondAfterInterval(t *testing.T) {
	h := newHarness(t)
	v := noticesView(
		state.Notice{ID: 1, Endpoint: local, Text: "saved", Tone: state.NoticeStatus},
		state.Notice{ID: 2, Endpoint: local, Text: "saved", Tone: state.NoticeStatus},
	).View()
	h.settle(v)
	requireAnnouncements(t, h, platform.AnnounceProgress, "saved", 1)
	requireBanner(t, h, "saved", 1)
	for range 70 {
		h.frame(v)
	}
	requireAnnouncements(t, h, platform.AnnounceProgress, "saved", 2)
	h.settle(v)
	requireAnnouncements(t, h, platform.AnnounceProgress, "saved", 2)
}

func TestNoticeDeliveryIdenticalLocalErrorsAnnounceBoth(t *testing.T) {
	h := newHarness(t)
	h.shell.notices.localError("clone failed")
	h.shell.notices.localError("clone failed")
	v := connectedView().View()
	h.settle(v)
	h.frame(v)
	requireAnnouncements(t, h, platform.AnnounceFailure, "clone failed", 2)
	requireBanner(t, h, "clone failed", 1)
}

func TestDuplicateDoesNotEvictAnUnrelatedRecovery(t *testing.T) {
	h := newHarness(t)
	for _, text := range []string{"restore", "failed", "failed", "copy", "export", "retry"} {
		h.shell.notices.localError(text)
	}
	h.settle(connectedView().View())
	for _, text := range []string{"restore", "failed", "copy", "export", "retry"} {
		requireBanner(t, h, text, 1)
	}
}
