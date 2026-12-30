//go:build gui

package decision

import (
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

func TestAskTimeoutNoticeFollowsOpenRecommendations(t *testing.T) {
	const apply, none = "Recommendations apply at timeout", "No choice is made at timeout"
	for _, c := range []struct {
		name, want, not string
		later           rpc.QuestionDefault
		at              int
	}{
		{name: "none recommended", want: none, not: apply, at: 1},
		{name: "text on a later question", want: apply, not: none, at: 1, later: rpc.QuestionDefault{Text: "8"}},
		{name: "pick on a later question", want: apply, not: none, at: 2, later: rpc.QuestionDefault{Picks: []string{"o1"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			offer := clientBatch(t)
			for i := range offer.Questions {
				offer.Questions[i].Default = &rpc.QuestionDefault{}
			}
			offer.Questions[c.at].Default = &c.later
			h := newHarness(t)
			h.offer(offer)
			h.frame(h.last)
			h.frame(h.last)
			if !h.showsExactly(c.want) || h.showsExactly(c.not) {
				t.Fatalf("card does not say %q alone", c.want)
			}
			heading := h.ax.Find(t, offer.Questions[0].Header, platform.RoleHeading)
			if !strings.Contains(heading.Description, c.want+".") {
				t.Fatalf("heading announces %q, want %q", heading.Description, c.want)
			}
		})
	}
}
