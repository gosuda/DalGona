package state

import "testing"

func TestNewRefusalCannotBeDismissedByAnOlderOccurrence(t *testing.T) {
	withOwner(t, func(t *testing.T, p *fakePort) {
		p.owner.Submit(OpenView{Window: "w1", Thread: localThread})
		turn := threadView(t, p, localThread).ActiveTurn
		for revision := range uint64(2) {
			p.owner.Submit(Steer{Key: localDraft, Turn: turn, Draft: Draft{Text: "go left", Revision: revision + 1}})
		}
		events := settled(p).Notices()
		if len(events) != 2 || events[0].Text != events[1].Text || events[0].ID >= events[1].ID {
			t.Fatalf("each refused attempt needs a distinct announcement: %+v", events)
		}
		p.owner.Submit(DismissNotice{ID: events[0].ID})
		if got := settled(p).Notices(); len(got) != 1 || got[0].ID != events[1].ID {
			t.Fatalf("dismissing the old refusal removed the new one: %+v", got)
		}
		p.owner.Submit(Steer{Key: localDraft, Turn: turn, Draft: Draft{Text: "go left", Revision: 3}})
		latest := settled(p).Notices()
		p.owner.Submit(DismissNotice{ID: latest[len(latest)-1].ID})
		if got := settled(p).Notices(); len(got) != 0 {
			t.Fatalf("dismissing a repeated refusal revealed a superseded alert: %+v", got)
		}
	})
}
