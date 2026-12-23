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
	folded       standIn
	lent         standIn
}

type standIn struct{ home, stand event.Tag }

func newFocusTrack() focusTrack {
	return focusTrack{seen: map[event.Tag]bool{}}
}

func (t *focusTrack) begin(gtx layout.Context) {
	clear(t.seen)
	t.focusedNow, t.folded = nil, standIn{}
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

func (t *focusTrack) fold(home, stand event.Tag) { t.folded = standIn{home: home, stand: stand} }

func (t *focusTrack) heir(tag, otherwise event.Tag) event.Tag {
	if tag == nil || tag != t.folded.home {
		return otherwise
	}
	t.lent = t.folded
	return t.folded.stand
}

func (t *focusTrack) handBack(gtx layout.Context) {
	held := t.lent.stand != nil && gtx.Focused(t.lent.stand)
	if held && t.folded.home != nil {
		return
	}
	if held && t.usable(t.lent.home) {
		gtx.Execute(key.FocusCmd{Tag: t.lent.home})
	}
	t.lent = standIn{}
}

func (t *focusTrack) end(gtx layout.Context, fallback event.Tag, blocked bool) {
	if !blocked {
		t.handBack(gtx)
		if t.lostDrawnFocus(gtx) {
			if target := t.heir(t.focusedLast, fallback); target != nil {
				gtx.Execute(key.FocusCmd{Tag: target})
			}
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
	if opener := t.heir(t.opener, t.opener); t.usable(opener) {
		target = opener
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
