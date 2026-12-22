//go:build gui

package shell

import (
	"testing"
	"time"

	"gioui.org/io/key"
	"gioui.org/io/pointer"

	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestRequestBackRebindsFilesAfterInspectingDestination(t *testing.T) {
	h := newHarness(t)
	s := mirroredRequests()
	from := addRequestThread(&s, s.Endpoints[0].Link, "draft", "Local draft")
	target := state.ThreadKey{Endpoint: remote, Thread: "build"}
	v := s.View()
	h.shell.Adopt(from.Key)
	h.settle(v)
	files := openFilesDrawer(t, h, v, from.Key, false)
	h.focus(v, h.transcript.FocusTag())
	h.click(v, "Next request")
	h.settle(v)
	requireOnlyOpen(t, h, target)
	admitSwitch(t, h, s, from.Key, target)
	s.Windows = []state.WindowView{{ID: testWindow, Threads: []state.ThreadKey{target}}}
	v = s.View()
	h.shell.OpenDrawer(filesRoute)
	h.settle(v)
	if files.opened[len(files.opened)-1].Thread != target {
		t.Fatal("Files did not inspect the request thread")
	}
	h.shell.requestCloseDrawer()
	h.settle(v)
	h.click(v, "Back to Local draft")
	h.settle(v)
	requireOnlyOpen(t, h, from.Key)
	admitSwitch(t, h, s, target, from.Key)
	if !h.shell.DrawerOpen() || files.opened[len(files.opened)-1].Thread != from.Key {
		t.Fatalf("Back left Files on the wrong thread: %v", files.opened)
	}
}

func TestRequestRefusalSurvivesNoticeEviction(t *testing.T) {
	h := newHarness(t)
	s := mirroredRequests()
	from := addRequestThread(&s, s.Endpoints[0].Link, "draft", "Local draft")
	target := state.ThreadKey{Endpoint: remote, Thread: "build"}
	h.shell.Adopt(from.Key)
	h.settle(s.View())
	h.press(s.View(), "A", key.ModShortcut|key.ModShift)
	requireOnlyOpen(t, h, target)
	s.Windows = []state.WindowView{{ID: testWindow, Threads: []state.ThreadKey{from.Key}, Refusal: state.OpenRefusal{ID: 1, Thread: target}}}
	for i, text := range []string{"one", "two", "three", "four", "five"} {
		s.Notices = append(s.Notices, state.Notice{ID: uint64(i + 2), Text: text})
	}
	h.settle(s.View())
	if h.shell.Open() != from.Key {
		t.Fatalf("refusal left %v open", h.shell.Open())
	}
	h.press(s.View(), "A", key.ModShortcut|key.ModShift)
	h.settle(s.View())
	requireOnlyOpen(t, h, target)
}

func TestDismissStopsProgressBeforeOwnerPublishes(t *testing.T) {
	h := newHarness(t)
	v := noticesView(state.Notice{ID: 1, Text: "ready", Tone: state.NoticeStatus}).View()
	h.settle(noticesView().View())
	h.shell.announce(platform.Announcement{Kind: platform.AnnounceProgress, Text: "reading"})
	h.settle(v)
	requireAnnouncements(t, h, platform.AnnounceProgress, "ready", 0)
	h.click(v, "Dismiss")
	h.now = h.now.Add(time.Second)
	h.frame(v)
	requireAnnouncements(t, h, platform.AnnounceProgress, "ready", 0)
}

func TestDividerPointerEscapeRestoresPostKeyboardWidth(t *testing.T) {
	var drag dividerDrag
	drag.capture(240, true)
	drag.update(pointer.Event{Kind: pointer.Press}, 1, 260, 1, 260)
	ev := pointer.Event{Kind: pointer.Drag}
	ev.Position.X = 45
	if width, moved := drag.update(ev, 1, 260, 1, 260); !moved || width != 305 {
		t.Fatalf("pointer width %d, moved %v", width, moved)
	}
	if got := drag.escape(); got != 260 {
		t.Fatalf("Escape restored %d, want 260", got)
	}
}
