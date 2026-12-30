//go:build gui

package decisions

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	answerField = "Long text for Release"
	draft       = "  Winter\npreview  "
)

func prompt(questions ...rpc.ToolRequestUserInputQuestion) rpc.ToolRequestUserInputParams {
	return rpc.ToolRequestUserInputParams{
		ThreadID: guitest.ThreadID, TurnID: turnID, ItemID: itemID, IsBlocking: true, Questions: questions,
		ServerTime: guitest.BaseUnix * 1000, ExpiresAt: (guitest.BaseUnix + 300) * 1000,
	}
}

func questions() []cases.Case {
	choice := rpc.ToolRequestUserInputQuestion{
		ID: "q1", Header: "Target", Question: "Which platform should we build?", IsOther: true, Default: &rpc.QuestionDefault{},
		Options: []rpc.ToolRequestUserInputOption{
			{ID: "o1", Label: "Linux", Description: "Build the desktop package.", Preview: "GOOS=linux"},
			{ID: "o2", Label: "Windows", Description: "Build the installer.", Preview: "GOOS=windows"},
		},
	}
	single := card{
		component: 16, name: "choice", method: questionMethod, title: "Answer this question",
		params: prompt(choice), actions: []string{"Review", "Skip", "Dismiss"},
		notice: "No choice is made at timeout.",
	}
	recommended := single
	choice.Default = &rpc.QuestionDefault{Picks: []string{"o1"}}
	recommended.params = prompt(choice)
	recommended.notice = "Recommendations apply at timeout."
	choice.Default, choice.MultiSelect = &rpc.QuestionDefault{}, true
	multi := single
	multi.name, multi.params = "multiple", prompt(choice)
	text := single
	text.name, text.params = "text", prompt(rpc.ToolRequestUserInputQuestion{
		ID: "q1", Header: "Release", Question: "What should the release be called?", Input: "textarea", Default: &rpc.QuestionDefault{},
	})
	long := single
	long.name, long.title, long.params = "long-form", "Answer these questions", longForm()
	long.actions = []string{"Next", "Skip", "Dismiss"}
	return []cases.Case{
		single.scene("arrival", nil), single.scene("focused", focusChoice),
		recommended.scene("supplied-default", suppliedDefault),
		single.scene("preselected", selectLinux), single.scene("changed", changeTarget),
		multi.scene("dirty", chooseSeveral), multi.scene("sent", submitSeveral),
		text.scene("arrival", nil), text.scene("typed", typeAnswer), text.scene("rejected", rejectLongEdit),
		long.scene("arrival", nil), long.scene("scrolled", scrollToEnd),
		text.scene("sent", submitText), text.scene("correction", correction), text.scene("corrected", correctAnswer),
		text.scene("skipped", skipAnswer), text.scene("dismissed", shortcut(key.NameEscape, `{"answers":{}}`)),
		text.scene("confirmed", confirmAnswer),
		text.scene("another-window", resolved("answered", "Question resolved as answered")),
		text.scene("timeout", timeout),
		text.scene("closed", resolved("interrupted", "Question closed: the turn was interrupted")),
	}
}

func askWheel(t *testing.T, r *guitest.Rig, steps float32) {
	t.Helper()
	for _, n := range r.Access.Nodes {
		if n.Role != platform.RoleDocument || !strings.Contains(string(n.ID), "/page/") {
			continue
		}
		b := n.Bounds
		require(t, r.Input(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: f32.Pt(float32(b.Min.X+1), float32(b.Min.Y+1)), Scroll: f32.Pt(0, steps*float32(b.Dy()))}))
		require(t, r.Advance(0))
		return
	}
	t.Fatal("missing question viewport")
}

func revealAsk(t *testing.T, r *guitest.Rig, name string, role platform.Role) platform.SemanticNode {
	t.Helper()
	for attempt := range 64 {
		for _, n := range r.Access.Nodes {
			if n.Name == name && n.Role == role && n.Bounds.Dy() >= 24 {
				return n
			}
		}
		if attempt == 0 {
			askWheel(t, r, -64)
		} else {
			askWheel(t, r, 0.4)
		}
	}
	t.Fatalf("could not scroll to %q with role %v", name, role)
	return platform.SemanticNode{}
}

func focusChoice(t *testing.T, r *guitest.Rig) {
	linux := revealAsk(t, r, "Linux", platform.RoleRadioButton)
	windows := revealAsk(t, r, "Windows", platform.RoleRadioButton)
	if linux.Checked || windows.Checked || strings.Contains(linux.Description, "Recommended") || strings.Contains(windows.Description, "Recommended") {
		t.Fatal("option order supplied a selection or recommendation")
	}
	linux = revealAsk(t, r, "Linux", platform.RoleRadioButton)
	r.Access.Request(t, linux, platform.ActionFocus)
	require(t, r.Until("Linux radio focus", func() bool { return r.Access.Tree.Snapshot().Focus() == linux.ID }))
	if revealAsk(t, r, "Linux", platform.RoleRadioButton).Checked || revealAsk(t, r, "Windows", platform.RoleRadioButton).Checked {
		t.Fatal("focusing the question selected an answer")
	}
	checkPreview(t, r, "Preview · Linux", "GOOS=linux")
	linux = revealAsk(t, r, "Linux", platform.RoleRadioButton)
	r.Access.Request(t, linux, platform.ActionFocus)
	require(t, r.Until("Linux radio focus after preview", func() bool { return r.Access.Tree.Snapshot().Focus() == linux.ID }))
	unanswered(t, r)
}

func scrollChoicePreview(t *testing.T, r *guitest.Rig, name string, page platform.SemanticNode, caption int) {
	t.Helper()
	askWheel(t, r, -64)
	for range 64 {
		if slices.ContainsFunc(r.Access.Nodes, func(n platform.SemanticNode) bool {
			return n.Role == platform.RoleCode && n.Name == name && n.Bounds.Min.Y > page.Bounds.Min.Y && n.Bounds.Max.Y < page.Bounds.Max.Y && n.Bounds.Dy() >= caption
		}) {
			break
		}
		askWheel(t, r, 0.2)
	}
}

func checkPreview(t *testing.T, r *guitest.Rig, name, source string) {
	t.Helper()
	page := r.Access.Find(t, "Target", platform.RoleDocument)
	caption := r.Metric.Sp(unit.Sp(theme.SizeCaption))
	scrollChoicePreview(t, r, name, page, caption)
	code := r.Access.Find(t, name, platform.RoleCode)
	skip := r.Access.Find(t, "Skip", platform.RoleButton)
	dismiss := r.Access.Find(t, "Dismiss", platform.RoleButton)
	if !visibleAction(r, skip) || !visibleAction(r, dismiss) || skip.Disabled || dismiss.Disabled {
		t.Fatalf("preview lost question navigation: %+v, %+v", skip, dismiss)
	}
	if code.Value != source || code.Bounds.Min.Y <= page.Bounds.Min.Y || code.Bounds.Max.Y >= skip.Bounds.Min.Y || code.Bounds.Dy() < caption {
		t.Fatalf("want fully visible %s with %q above %v, got %+v", name, source, skip.Bounds, code)
	}
}

func suppliedDefault(t *testing.T, r *guitest.Rig) {
	linux := revealAsk(t, r, "Linux", platform.RoleRadioButton)
	windows := revealAsk(t, r, "Windows", platform.RoleRadioButton)
	if linux.Disabled || !linux.Checked || !strings.HasPrefix(linux.Description, "Recommended.") || windows.Checked || strings.Contains(windows.Description, "Recommended") {
		t.Fatal("the supplied default did not recommend and select only Linux")
	}
	unanswered(t, r)
}

func selectLinux(t *testing.T, r *guitest.Rig) {
	focusChoice(t, r)
	require(t, r.Key(key.NameReturn, 0))
	if !revealAsk(t, r, "Linux", platform.RoleRadioButton).Checked || revealAsk(t, r, "Windows", platform.RoleRadioButton).Checked {
		t.Fatal("Enter did not select Linux alone")
	}
	unanswered(t, r)
}

func changeTarget(t *testing.T, r *guitest.Rig) {
	selectLinux(t, r)
	windows := revealAsk(t, r, "Windows", platform.RoleRadioButton)
	r.Access.Request(t, windows, platform.ActionFocus)
	require(t, r.Until("Windows radio focus", func() bool { return r.Access.Tree.Snapshot().Focus() == windows.ID }))
	r.Access.Request(t, windows, platform.ActionActivate)
	require(t, r.Advance(0))
	if revealAsk(t, r, "Linux", platform.RoleRadioButton).Checked || !revealAsk(t, r, "Windows", platform.RoleRadioButton).Checked {
		t.Fatal("changing the answer did not replace the previous choice")
	}
	checkPreview(t, r, "Preview · Windows", "GOOS=windows")
	windows = revealAsk(t, r, "Windows", platform.RoleRadioButton)
	r.Access.Request(t, windows, platform.ActionFocus)
	require(t, r.Until("Windows radio focus after preview", func() bool { return r.Access.Tree.Snapshot().Focus() == windows.ID }))
	unanswered(t, r)
}

func chooseSeveral(t *testing.T, r *guitest.Rig) {
	for _, name := range []string{"Windows", "Linux"} {
		r.Access.Request(t, revealAsk(t, r, name, platform.RoleCheckBox), platform.ActionActivate)
		require(t, r.Advance(0))
	}
	enter(t, r, "Other answer for Target", "  BSD  ")
	if !revealAsk(t, r, "Linux", platform.RoleCheckBox).Checked || !revealAsk(t, r, "Windows", platform.RoleCheckBox).Checked {
		t.Fatal("the other answer displaced a multiple choice")
	}
	unanswered(t, r)
}

func submitSeveral(t *testing.T, r *guitest.Rig) {
	chooseSeveral(t, r)
	submitReview(t, r, review{action: "Review", header: "Target", summary: "Edited\nLinux\nWindows\nOther:   BSD  ", reply: `{"answers":{"q1":{"picks":["o1","o2"],"other":"  BSD  "}}}`})
}

func enter(t *testing.T, r *guitest.Rig, name, text string) {
	t.Helper()
	field := revealAsk(t, r, name, platform.RoleTextField)
	r.Access.Request(t, field, platform.ActionFocus)
	require(t, r.Until("answer field focus", func() bool { return r.Access.Tree.Snapshot().Focus() == field.ID }))
	require(t, r.Input(key.EditEvent{Range: key.Range{End: len(field.Value)}, Text: text}))
	if got := r.Access.Find(t, name, platform.RoleTextField); got.Disabled || got.Value != text {
		t.Fatalf("%s has %q, disabled=%t; want %q", name, got.Value, got.Disabled, text)
	}
}

func typeAnswer(t *testing.T, r *guitest.Rig) {
	enter(t, r, answerField, draft)
	unanswered(t, r)
}

func rejectLongEdit(t *testing.T, r *guitest.Rig) {
	typeAnswer(t, r)
	require(t, r.Input(key.EditEvent{Range: key.Range{End: len(draft)}, Text: strings.Repeat("界", 2001)}))
	field := r.Access.Find(t, answerField, platform.RoleTextField)
	if field.Value != draft || !strings.Contains(field.Description, "2001") {
		t.Fatalf("rejected candidate lost the old answer or the recovery action: %+v", field)
	}
	require(t, r.Key(key.NameTab, 0))
	require(t, r.Advance(0))
	copyButton := r.Access.Find(t, "Copy rejected text", platform.RoleButton)
	if copyButton.Disabled || copyButton.ID != r.Access.Tree.Snapshot().Focus() || copyButton.Bounds.Dy() < 24 {
		t.Fatalf("rejected text recovery is not keyboard reachable: %+v", copyButton)
	}
	unanswered(t, r)
}

func longForm() rpc.ToolRequestUserInputParams {
	var items []rpc.ToolRequestUserInputQuestion
	for i, header := range []string{"Release", "Platform", "Version", "Notes"} {
		items = append(items, rpc.ToolRequestUserInputQuestion{
			ID: fmt.Sprintf("q%d", i+1), Header: header, Input: "textarea", Default: &rpc.QuestionDefault{},
			Question: strings.Replace("What should the release plan say about {section}?", "{section}", strings.ToLower(header), 1),
		})
	}
	var checks strings.Builder
	for i := range 38 {
		checks.WriteString(strings.Replace("Build {number}: verify release notes and install steps.\n", "{number}", fmt.Sprintf("%02d", i+1), 1))
	}
	items[3].Context = checks.String()
	return prompt(items...)
}

func scrollToEnd(t *testing.T, r *guitest.Rig) {
	typeAnswer(t, r)
	activate(t, r, "Next")
	askPage(t, r, "Platform", 2, 4)
	unanswered(t, r)
	for i, name := range []string{"Version", "Notes"} {
		activate(t, r, "Skip")
		askPage(t, r, name, i+3, 4)
		unanswered(t, r)
	}
	before := r.Access.Find(t, "Review", platform.RoleButton)
	require(t, r.Key(key.NameEnd, 0))
	if r.Access.Find(t, "Review", platform.RoleButton).Bounds != before.Bounds {
		t.Fatal("End did not keep the footer fixed")
	}
	if r.Access.Find(t, "Back", platform.RoleButton).Bounds.Empty() {
		t.Fatal("End did not reveal the last page navigation")
	}
	require(t, r.Key(key.NameHome, 0))
	require(t, r.Key(key.NameTab, 0))
	require(t, r.Advance(0))
	last := r.Access.Find(t, "Long text for Notes", platform.RoleTextField)
	if last.Bounds.Empty() || last.Disabled || r.Access.Find(t, "Review", platform.RoleButton).Bounds != before.Bounds || last.ID != r.Access.Tree.Snapshot().Focus() {
		t.Fatalf("Keyboard navigation did not expose Notes with a fixed footer: %+v", last)
	}
	r.Access.Request(t, last, platform.ActionFocus)
	require(t, r.Until("Notes focus", func() bool { return r.Access.Tree.Snapshot().Focus() == last.ID }))
	unanswered(t, r)
}

func activate(t *testing.T, r *guitest.Rig, name string) {
	t.Helper()
	r.Access.Request(t, revealAsk(t, r, name, platform.RoleButton), platform.ActionActivate)
	require(t, r.Advance(0))
}

func questionDeadline(t *testing.T, r *guitest.Rig) time.Time {
	t.Helper()
	v, ok := r.View.Thread(thread)
	if !ok || len(v.Requests) != 1 {
		t.Fatal("expected one question receipt")
	}
	req := v.Requests[0]
	offer, err := rpc.DecodeInputOffer(req.Params)
	require(t, err)
	return req.ReceivedAt.Add(time.Duration(offer.ExpiresAt-offer.ServerTime) * time.Millisecond)
}

func questionSeconds(t *testing.T, r *guitest.Rig) int64 {
	t.Helper()
	remaining := questionDeadline(t, r).Sub(r.Now)
	return int64((max(remaining, 0) + time.Second - 1) / time.Second)
}

func questionHeading(t *testing.T, r *guitest.Rig, title string) (platform.SemanticNode, string) {
	t.Helper()
	n := r.Access.Find(t, title, platform.RoleHeading)
	body, endpoint := strings.CutPrefix(n.Description, "Question required · on Local. ")
	body, _, notice := strings.Cut(body, " left. ")
	status, clock, separated := strings.Cut(body, " · ")
	seconds := questionSeconds(t, r)
	if !endpoint || !notice || !separated || clock != fmt.Sprintf("%d:%02d", seconds/60, seconds%60) || n.Bounds.Empty() {
		t.Fatalf("incorrect question context or countdown for %q: %+v, want %d seconds", title, n, seconds)
	}
	return n, status
}

func askPage(t *testing.T, r *guitest.Rig, title string, page, total int) platform.SemanticNode {
	t.Helper()
	n, status := questionHeading(t, r, title)
	current, count, ok := strings.Cut(status, " of ")
	if !ok || current != strconv.Itoa(page) || count != strconv.Itoa(total) {
		t.Fatalf("question %q progress %q, want %d of %d", title, status, page, total)
	}
	return n
}

func askHeading(t *testing.T, r *guitest.Rig, title, status string) platform.SemanticNode {
	t.Helper()
	n, got := questionHeading(t, r, title)
	if got != status || !strings.HasSuffix(n.Description, " left. No choice is made at timeout.") {
		t.Fatalf("question %q state %q, want %q", title, got, status)
	}
	return n
}
