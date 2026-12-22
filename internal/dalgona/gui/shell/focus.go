//go:build gui

package shell

import (
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"

	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

type focusTrack struct {
	seen         map[event.Tag]bool
	focusedNow   event.Tag
	focusedLast  event.Tag
	pending      event.Tag
	opener       event.Tag
	restoring    bool
	retryRestore bool
}

func newFocusTrack() focusTrack {
	return focusTrack{seen: map[event.Tag]bool{}}
}

func (t *focusTrack) begin(gtx layout.Context) {
	clear(t.seen)
	t.focusedNow = nil
	if t.pending != nil {
		gtx.Execute(key.FocusCmd{Tag: t.pending})
		t.pending = nil
	}
}

func (t *focusTrack) drawn(gtx layout.Context, tag event.Tag) {
	t.seen[tag] = true
	if gtx.Focused(tag) {
		t.focusedNow = tag
	}
}

func (t *focusTrack) request(tag event.Tag) {
	t.pending, t.opener, t.restoring = tag, nil, false
}

func (t *focusTrack) restore(opener event.Tag) {
	t.pending, t.opener, t.restoring = nil, opener, true
	t.retryRestore = true
}

func (t *focusTrack) cancelRestore() {
	t.opener, t.restoring = nil, false
}

func (t *focusTrack) usable(tag event.Tag) bool {
	return tag != nil && t.seen[tag]
}

func (t *focusTrack) redirected() bool {
	return t.focusedNow != nil && t.focusedNow != t.focusedLast
}

func (t *focusTrack) lostDrawnFocus(gtx layout.Context) bool {
	return t.focusedLast != nil && !t.seen[t.focusedLast] && gtx.Focused(t.focusedLast)
}

func (t *focusTrack) end(gtx layout.Context, fallback event.Tag, blocked bool) {
	if !blocked {
		if t.lostDrawnFocus(gtx) && fallback != nil {
			gtx.Execute(key.FocusCmd{Tag: fallback})
		}
		t.focusedLast = t.focusedNow
		if t.restoring {
			t.applyRestore(gtx, fallback)
		}
	}
	if t.pending != nil || t.restoring && t.retryRestore {
		t.retryRestore = false
		gtx.Execute(op.InvalidateCmd{})
	}
}

func (t *focusTrack) applyRestore(gtx layout.Context, fallback event.Tag) {
	target := fallback
	if t.usable(t.opener) {
		target = t.opener
	}
	t.restoring, t.opener = false, nil
	if target == nil {
		return
	}
	if t.usable(target) {
		gtx.Execute(key.FocusCmd{Tag: target})
		t.pending = nil
		return
	}
	t.pending = target
}

type channels struct {
	announcer     platform.Announcer
	status        string
	alert         string
	pendingNotice string
}

func (s *Shell) announce(n platform.Announcement) {
	s.channels.pendingNotice = ""
	s.deliver(s.channels.announcer.Announce(s.now, n))
}

func (s *Shell) flushAnnouncements() {
	s.deliver(s.channels.announcer.Flush(s.now))
}

func (s *Shell) deliver(n platform.Announcement, ok bool) {
	if !ok {
		return
	}
	s.channels.pendingNotice = ""
	if n.Kind == platform.AnnounceFailure {
		s.channels.alert = n.Text
	} else {
		s.channels.status = n.Text
	}
	if s.announced != nil {
		s.announced(n)
	}
}
