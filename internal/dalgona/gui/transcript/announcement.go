//go:build gui

package transcript

import (
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

type turnAnnouncements struct {
	id      string
	status  string
	retry   *rpc.TurnError
	reviews map[string]string
}

func (t *Transcript) announce(env shell.Env, tv *state.ThreadView, p *pane) {
	loading := tv.Opening || (len(tv.Turns) == 0 && !tv.HistoryComplete)
	if loading && !p.loading {
		env.Announce(platform.Announcement{Kind: platform.AnnounceProgress, Text: "Loading transcript"})
	}
	p.loading = loading
	if len(tv.Turns) == 0 {
		return
	}
	p.announceTurn(env, tv.Turns[len(tv.Turns)-1])
}

func (p *pane) announceTurn(env shell.Env, turn state.TurnView) {
	if p.spoken.id != turn.ID {
		p.spoken = turnAnnouncements{id: turn.ID, status: turn.Status}
	}
	if p.spoken.status != turn.Status {
		p.spoken.status = turn.Status
		if n, ok := turnAnnouncement(turn); ok {
			env.Announce(n)
		}
	}
	if turn.RetryError != nil && turn.Status == rpc.StatusInProgress && turn.RetryError != p.spoken.retry {
		p.spoken.retry = turn.RetryError
		env.Announce(platform.Announcement{Kind: platform.AnnounceProgress, Text: messages.ReaderRetrying(turn.RetryError.Message)})
	}
	p.announceReviews(env, turn)
}

func (p *pane) announceReviews(env shell.Env, turn state.TurnView) {
	if turn.Review != nil && turn.Review.Summary != "" {
		p.announceReview(env, "", turn.Review.Summary)
	}
	for _, it := range turn.Items {
		if it.Review != nil && it.Review.Summary != "" && !readFacts(it.Header).privateAsk {
			p.announceReview(env, it.Key.Item, it.Review.Summary)
		}
	}
}

func (p *pane) announceReview(env shell.Env, item, summary string) {
	if p.spoken.reviews[item] == summary {
		return
	}
	if p.spoken.reviews == nil {
		p.spoken.reviews = make(map[string]string)
	}
	p.spoken.reviews[item] = summary
	env.Announce(platform.Announcement{Kind: platform.AnnounceCompletion, Text: summary})
}

func turnAnnouncement(turn state.TurnView) (platform.Announcement, bool) {
	switch turn.Status {
	case rpc.StatusCompleted:
		return platform.Announcement{Kind: platform.AnnounceCompletion, Text: "Done"}, true
	case rpc.StatusFailed:
		var cause *string
		if turn.Error != nil {
			cause = &turn.Error.Message
		}
		return platform.Announcement{Kind: platform.AnnounceFailure, Text: messages.ReaderTurnAnnouncementFailed(cause)}, true
	case "interrupted":
		return platform.Announcement{Kind: platform.AnnounceCompletion, Text: "Stopped"}, true
	}
	return platform.Announcement{}, false
}
