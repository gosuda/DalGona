//go:build gui

package decisions

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"image"
	"reflect"
	"slices"
	"strings"
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const (
	fileMethod     = "item/fileChange/requestApproval"
	questionMethod = "item/tool/requestUserInput"
	requestID      = "req-decision-1"
	itemID         = "item-decision-1"
	turnID         = "turn-1"
)

var thread = state.ThreadKey{Endpoint: guitest.EndpointID, Thread: guitest.ThreadID}

type card struct {
	name      string
	method    string
	params    any
	title     string
	actions   []string
	component int
	blocked   []string
	notice    string
}

func Cases() []cases.Case {
	return append(approvals(), questions()...)
}

func (c card) history(f *guitest.Fixture) error {
	turn := rpc.HistoryTurn{
		TurnID: turnID, TurnRevision: "decision-turn", Status: rpc.StatusInProgress,
		StartedAt: guitest.BaseUnix - 30, ItemsComplete: true,
	}
	var kind string
	meta := map[string]any{"status": rpc.StatusInProgress}
	switch c.method {
	case questionMethod:
		kind, meta["tool"] = rpc.KindDynamic, "question"
		if c.component == 16 {
			turn.StartedAt, meta["tool"] = 0, "ask"
		}
	case fileMethod:
		kind = rpc.KindFileChange
	}
	if kind != "" {
		item, err := f.Item(itemID, kind, meta)
		if err != nil {
			return err
		}
		turn.Items, turn.NextItemIndex = []rpc.ItemHeader{item}, 1
	}
	f.Turns = []rpc.HistoryTurn{turn}
	return nil
}

func (c card) scene(step string, interact func(*testing.T, *guitest.Rig)) cases.Case {
	example := cases.Case{Component: c.component, Route: "approval", State: c.name, Step: step}
	if c.component == 16 {
		example.Route = "question"
	}
	example.Scene.Setup = c.history
	example.Exercise = func(t *testing.T, r *guitest.Rig) {
		c.requestReady(t, r)
		target := c.stage(t, r)
		if interact != nil {
			interact(t, r)
		}
		c.finish(t, r, target, step)
	}
	return example
}

func (c card) requestReady(t *testing.T, r *guitest.Rig) {
	t.Helper()
	payload := c.params
	if offer, ok := payload.(rpc.ToolRequestUserInputParams); ok {
		raw, err := rpc.Marshal(offer)
		require(t, err)
		payload = raw
	}
	require(t, r.Fixture.Request(requestID, c.method, payload))
	req := waitFor(t, r, "actionable decision", func(q state.RequestView) bool { return q.Actionable || q.Err != nil })
	if req.Method != c.method || req.Loading || req.Err != nil || req.Warning != nil || !bytes.Equal(req.Params, r.Fixture.Contents[requestID]) {
		t.Fatalf("wrong request for %s: %+v", c.name, req)
	}
	if c.method == questionMethod {
		c.checkOffer(t, r, req)
	}
	unanswered(t, r)
}

func (c card) checkOffer(t *testing.T, r *guitest.Rig, req state.RequestView) {
	t.Helper()
	offer, err := rpc.DecodeInputOffer(req.Params)
	require(t, err)
	if !reflect.DeepEqual(offer, c.params) || req.Turn != turnID || req.Item != itemID || req.QuestionCount != len(offer.Questions) {
		t.Fatalf("%s lost the offer or its verified call identity", c.name)
	}
	c.checkOfferClock(t, r, req, offer.Structured())
}

func (c card) checkOfferClock(t *testing.T, r *guitest.Rig, req state.RequestView, structured bool) {
	t.Helper()
	if structured != (c.component == 16) || structured != !req.ReceivedAt.IsZero() {
		t.Fatalf("%s has the wrong request clock", c.name)
	}
	if !structured {
		return
	}
	if !req.ReceivedAt.Equal(r.Now) || questionSeconds(t, r) != 300 {
		t.Fatalf("%s: expected 5:00 at first paint, received %v, now %v", c.name, req.ReceivedAt, r.Now)
	}
}

func (c card) stage(t *testing.T, r *guitest.Rig) image.Point {
	t.Helper()
	target := r.Size
	c.inspect(t, r)
	unanswered(t, r)
	return target
}

func (c card) inspect(t *testing.T, r *guitest.Rig) {
	t.Helper()
	dialog := r.Access.Find(t, c.title, platform.RoleDialog)
	if !dialog.Bounds.In(image.Rectangle{Max: r.Size}) {
		t.Fatalf("%q outside the window: %v", c.title, dialog.Bounds)
	}
	if c.component == 16 {
		c.inspectAsk(t, r, dialog)
	} else {
		heading := r.Access.Find(t, c.title, platform.RoleHeading)
		checkHeading(t, dialog, heading)
		if !strings.HasSuffix(heading.Description, " · on Local") {
			t.Fatalf("%s: heading lost the endpoint: %q", c.name, heading.Description)
		}
	}
	c.checkThreadGrant(t, r, dialog.ID)
	c.checkActions(t, r, dialog.ID)
	if params, ok := c.params.(rpc.CommandExecutionRequestApprovalParams); ok && len(c.blocked) == 0 {
		inspectCommand(t, r, params)
	}
}

func checkHeading(t *testing.T, dialog, heading platform.SemanticNode) {
	t.Helper()
	if dialog.Bounds.Empty() || heading.Bounds.Empty() || heading.Parent != dialog.ID || !heading.Bounds.In(dialog.Bounds) {
		t.Fatalf("%s: heading %v outside dialog %v", heading.Name, heading.Bounds, dialog.Bounds)
	}
}

func (c card) inspectAsk(t *testing.T, r *guitest.Rig, dialog platform.SemanticNode) {
	t.Helper()
	p := c.params.(rpc.ToolRequestUserInputParams)
	q := p.Questions[0]
	c.checkPage(t, r, dialog, 0)
	if r.Access.Find(t, "Prompt", platform.RoleDocument).Value != q.Question || r.Access.Find(t, "Question", platform.RoleDocument).Value != q.Header {
		t.Fatalf("%s lost the first question or header", c.name)
	}
}

func (c card) checkPage(t *testing.T, r *guitest.Rig, dialog platform.SemanticNode, page int) {
	t.Helper()
	p := c.params.(rpc.ToolRequestUserInputParams)
	heading := askPage(t, r, p.Questions[page].Header, page+1, len(p.Questions))
	checkHeading(t, dialog, heading)
	const suffix = " left. "
	index := strings.LastIndex(heading.Description, suffix)
	if index < 0 || heading.Description[index+len(suffix):] != c.notice {
		t.Fatalf("%s: wrong timeout consequence: %q, want %q", c.name, heading.Description, c.notice)
	}
}

func (c card) checkThreadGrant(t *testing.T, r *guitest.Rig, dialog platform.NodeID) {
	t.Helper()
	for _, n := range r.Access.Nodes {
		if n.Role == platform.RoleButton && n.Name == "Accept for thread" && n.Parent == dialog && !slices.Contains(c.actions, "Accept for thread") {
			t.Fatalf("%s: unexpected action %q: %+v", c.name, n.Name, n)
		}
	}
}

func (c card) checkActions(t *testing.T, r *guitest.Rig, dialog platform.NodeID) {
	t.Helper()
	if slices.Equal(c.actions, c.blocked) && !approvalActionVisible(r, c.actions[0]) {
		c.checkPresentAction(t, r, dialog, c.actions[0])
		c.checkLocked(t, r, dialog)
		if c.component != 16 && c.checkPresentAction(t, r, dialog, "More actions") {
			c.checkMore(t, r, dialog)
		}
		return
	}
	c.checkAction(t, r, dialog, c.actions[0])
	if c.component == 16 {
		c.checkNavigation(t, r, dialog)
		return
	}
	if c.checkPresentAction(t, r, dialog, "More actions") {
		c.checkMore(t, r, dialog)
		return
	}
	for _, name := range c.actions[1:] {
		c.checkAction(t, r, dialog, name)
	}
}

func (c card) checkLocked(t *testing.T, r *guitest.Rig, dialog platform.NodeID) {
	t.Helper()
	v, ok := r.View.Thread(thread)
	if !ok || len(v.Requests) != 1 || v.Requests[0].Actionable {
		t.Fatal("expected a single locked decision")
	}
	if v.Requests[0].Err != nil {
		c.checkAction(t, r, dialog, "Retry")
	}
	checkLockedButtons(t, r, dialog, v.Requests[0].Err)
}

func checkLockedButtons(t *testing.T, r *guitest.Rig, dialog platform.NodeID, failure error) {
	t.Helper()
	for _, n := range r.Access.Nodes {
		if n.Parent != dialog || n.Role != platform.RoleButton || n.Disabled {
			continue
		}
		if n.Name == "Back" || n.Name == "More actions" {
			continue
		}
		if failure == nil || n.Name != "Retry" {
			t.Fatalf("locked decision exposes %q", n.Name)
		}
	}
}

func (c card) checkAction(t *testing.T, r *guitest.Rig, parent platform.NodeID, name string) {
	t.Helper()
	n := r.Access.Find(t, name, platform.RoleButton)
	if n.Parent != parent || n.Disabled != slices.Contains(c.blocked, name) || (!n.Disabled && n.Action == "") {
		t.Fatalf("%s: wrong action %+v", c.name, n)
	}
	if !visibleAction(r, n) {
		t.Fatalf("%q clipped to %v in %v", name, n.Bounds, r.Size)
	}
}

func presentAction(r *guitest.Rig, name string) bool {
	for _, n := range r.Access.Nodes {
		if n.Role == platform.RoleButton && n.Name == name {
			return true
		}
	}
	return false
}

func (c card) checkPresentAction(t *testing.T, r *guitest.Rig, parent platform.NodeID, name string) bool {
	t.Helper()
	if !presentAction(r, name) {
		return false
	}
	c.checkAction(t, r, parent, name)
	return true
}

func visibleAction(r *guitest.Rig, n platform.SemanticNode) bool {
	return !n.Bounds.Empty() && n.Bounds.Dy() >= 24 && n.Bounds.In(image.Rectangle{Max: r.Size})
}

func pendingDecision(t *testing.T, r *guitest.Rig) *state.ThreadView {
	t.Helper()
	v, ok := r.View.Thread(thread)
	if !ok || len(v.Requests) != 1 || len(v.Resolved) != 0 {
		t.Fatal("expected one pending request")
	}
	return v
}

func (c card) navigationReceipt(t *testing.T, r *guitest.Rig) (state.RequestView, func()) {
	t.Helper()
	v := pendingDecision(t, r)
	req := v.Requests[0]
	reply, replied := r.Fixture.Response(requestID)
	if replied != req.Answered || req.Actionable == slices.Equal(c.actions, c.blocked) {
		t.Fatal("decision disposition disagrees with available actions")
	}
	return req, func() {
		t.Helper()
		after := pendingDecision(t, r)
		if after.Link != v.Link || !sameRequest(req, after.Requests[0]) {
			t.Fatal("navigation changed the pending decision")
		}
		if got, sent := r.Fixture.Response(requestID); sent != replied || !reflect.DeepEqual(got, reply) {
			t.Fatalf("navigation changed the reply from %s to %s", reply, got)
		}
	}
}

func (c card) checkMore(t *testing.T, r *guitest.Rig, dialog platform.NodeID) {
	t.Helper()
	req, unchanged := c.navigationReceipt(t, r)
	if !c.checkPresentAction(t, r, dialog, "Back") {
		c.checkAction(t, r, dialog, "More actions")
		clickDecision(t, r, "More actions")
	}
	if got := r.Access.Find(t, c.title, platform.RoleDialog); got.ID != dialog {
		t.Fatal("More actions replaced the pending decision")
	}
	c.checkDetailActions(t, r, dialog, req)
	c.checkAction(t, r, dialog, "Back")
	unchanged()
	clickDecision(t, r, "Back")
	c.checkFoldedLanding(t, r, dialog, req)
	unchanged()
	c.reenterMore(t, r, dialog, req, unchanged)
}

func (c card) checkDetailActions(t *testing.T, r *guitest.Rig, dialog platform.NodeID, req state.RequestView) {
	t.Helper()
	for _, name := range c.actions {
		revealApprovalAction(t, r, name)
		c.checkThreadGrant(t, r, dialog)
		c.checkAction(t, r, dialog, name)
		if !req.Actionable {
			checkLockedButtons(t, r, dialog, req.Err)
		}
	}
	if req.Actionable && c.method != questionMethod {
		revealApprovalAction(t, r, "Decline with note…")
		c.checkAction(t, r, dialog, "Decline with note…")
	}
}

func (c card) checkFoldedLanding(t *testing.T, r *guitest.Rig, dialog platform.NodeID, req state.RequestView) {
	t.Helper()
	heading := r.Access.Find(t, c.title, platform.RoleHeading)
	checkHeading(t, r.Access.Find(t, c.title, platform.RoleDialog), heading)
	if r.Access.Tree.Snapshot().Focus() != heading.ID {
		t.Fatal("Back did not restore decision heading focus")
	}
	if presentAction(r, "Back") {
		t.Fatal("Back remained on the folded decision page")
	}
	if req.Err != nil {
		c.checkAction(t, r, dialog, "Retry")
	} else {
		c.checkAction(t, r, dialog, c.actions[0])
	}
	c.checkAction(t, r, dialog, "More actions")
}

func (c card) reenterMore(t *testing.T, r *guitest.Rig, dialog platform.NodeID, req state.RequestView, unchanged func()) {
	t.Helper()
	c.checkAction(t, r, dialog, "More actions")
	clickDecision(t, r, "More actions")
	if got := r.Access.Find(t, c.title, platform.RoleDialog); got.ID != dialog {
		t.Fatal("reentering More actions replaced the pending decision")
	}
	heading := r.Access.Find(t, c.title, platform.RoleHeading)
	checkHeading(t, r.Access.Find(t, c.title, platform.RoleDialog), heading)
	if r.Access.Tree.Snapshot().Focus() != heading.ID {
		t.Fatal("More actions reentry did not restore decision heading focus")
	}
	if !presentAction(r, "Back") {
		t.Fatal("More actions reentry did not land on the detail page")
	}
	if presentAction(r, "More actions") {
		t.Fatal("More actions remained on the detail decision page")
	}
	c.checkAction(t, r, dialog, "Back")
	unchanged()
	c.checkDetailActions(t, r, dialog, req)
	unchanged()
	clickDecision(t, r, "Back")
	c.checkFoldedLanding(t, r, dialog, req)
	unchanged()
}

func clickDecision(t *testing.T, r *guitest.Rig, name string) {
	t.Helper()
	require(t, r.Click(name))
	require(t, r.Advance(0))
}

func revealAction(t *testing.T, r *guitest.Rig, name string) {
	t.Helper()
	for range len(r.Access.Nodes) {
		if slices.ContainsFunc(r.Access.Nodes, func(n platform.SemanticNode) bool {
			return n.Name == name && n.Role == platform.RoleButton && visibleAction(r, n)
		}) {
			return
		}
		require(t, r.Key(key.NameTab, 0))
	}
	t.Fatalf("cannot reach %q with Tab", name)
}

func (c card) checkNavigation(t *testing.T, r *guitest.Rig, dialog platform.NodeID) {
	t.Helper()
	header := c.params.(rpc.ToolRequestUserInputParams).Questions[0].Header
	parent := r.Access.Find(t, header, platform.RoleDocument).ID
	for _, name := range c.actions[1:] {
		revealAction(t, r, name)
		c.checkAction(t, r, parent, name)
		c.checkAction(t, r, dialog, c.actions[0])
		checkHeading(t, r.Access.Find(t, c.title, platform.RoleDialog), r.Access.Find(t, header, platform.RoleHeading))
	}
	heading := r.Access.Find(t, header, platform.RoleHeading)
	for range len(r.Access.Nodes) {
		if r.Access.Tree.Snapshot().Focus() == heading.ID {
			require(t, r.Key(key.NameHome, 0))
			c.inspectAsk(t, r, r.Access.Find(t, c.title, platform.RoleDialog))
			return
		}
		require(t, r.Key(key.NameTab, 0))
	}
	t.Fatalf("cannot return to %q after checking question actions", header)
}

func inspectCommand(t *testing.T, r *guitest.Rig, params rpc.CommandExecutionRequestApprovalParams) {
	t.Helper()
	revealApprovalEvidence(t, r, params.Command)
	if got := r.Access.Find(t, "Command", platform.RoleCode).Value; got != params.Command {
		t.Fatalf("command %q, want %q", got, params.Command)
	}
	if params.Escalated {
		revealApprovalEvidence(t, r, "outside the harness sandbox")
	}
	require(t, r.Key(key.NameHome, 0))
}

func (c card) finish(t *testing.T, r *guitest.Rig, target image.Point, step string) {
	t.Helper()
	before, ok := r.View.Thread(thread)
	if !ok {
		t.Fatal("decision lost the live thread before redraw")
	}
	reply, replied := r.Fixture.Response(requestID)
	controls := r.Access.Tree.Snapshot()
	redraw(t, r, target)
	after, ok := r.View.Thread(thread)
	if !ok || !slices.EqualFunc(before.Requests, after.Requests, sameRequest) || !slices.Equal(before.Resolved, after.Resolved) {
		t.Fatal("redrawing changed pending or resolved decisions")
	}
	if got, sent := r.Fixture.Response(requestID); sent != replied || !reflect.DeepEqual(got, reply) {
		t.Fatalf("redrawing changed the decision from %s to %s", reply, got)
	}
	if len(after.Resolved) != 0 {
		checkClosure(t, r, after.Resolved[0].Resolution)
		return
	}
	if len(after.Requests) != 1 {
		t.Fatalf("expected one live decision after redraw, got %d", len(after.Requests))
	}
	c.checkRetained(t, r, controls)
	c.checkTarget(t, r, step, after.Requests[0])
}

func (c card) checkRetained(t *testing.T, r *guitest.Rig, before *platform.SemanticSnapshot) {
	t.Helper()
	var prefix string
	for _, n := range r.Access.Nodes {
		if n.Role == platform.RoleDialog && n.Name == c.title {
			prefix = string(n.ID) + "/"
			continue
		}
		if prefix == "" || !strings.HasPrefix(string(n.ID), prefix) {
			continue
		}
		if prior, ok := before.Node(n.ID); ok {
			checkControl(t, prior, n)
		}
	}
}

func checkControl(t *testing.T, prior, n platform.SemanticNode) {
	t.Helper()
	if n.Name != prior.Name || n.Role != prior.Role || n.Description != prior.Description || n.Value != prior.Value || n.Checked != prior.Checked || n.Disabled != prior.Disabled {
		t.Fatalf("redraw changed %q in the decision card: %+v", prior.Name, n)
	}
}

func (c card) checkTarget(t *testing.T, r *guitest.Rig, step string, req state.RequestView) {
	t.Helper()
	if c.component == 16 {
		c.checkAskTarget(t, r, step, req)
		return
	}
	dialog := r.Access.Find(t, c.title, platform.RoleDialog)
	checkHeading(t, dialog, r.Access.Find(t, c.title, platform.RoleHeading))
	c.checkThreadGrant(t, r, dialog.ID)
	if req.Answered {
		c.blocked = c.actions
	} else if step == "patch-arrived" || step == "retried" {
		c.blocked = nil
	}
	if presentAction(r, "Back") {
		c.checkMore(t, r, dialog.ID)
		return
	}
	c.checkActions(t, r, dialog.ID)
}

func (c card) checkAskTarget(t *testing.T, r *guitest.Rig, step string, req state.RequestView) {
	t.Helper()
	if req.Answered {
		checkSent(t, r)
		return
	}
	dialog := r.Access.Find(t, c.title, platform.RoleDialog)
	p := c.params.(rpc.ToolRequestUserInputParams)
	page, forward := 0, c.actions[0]
	if step == "scrolled" {
		page, forward = len(p.Questions)-1, "Review"
	}
	c.checkPage(t, r, dialog, page)
	n := r.Access.Find(t, forward, platform.RoleButton)
	if n.Parent != dialog.ID || n.Disabled || !visibleAction(r, n) {
		t.Fatalf("%s unavailable on the final question page: %+v", forward, n)
	}
}

func checkClosure(t *testing.T, r *guitest.Rig, outcome string) {
	t.Helper()
	for _, n := range r.Access.Nodes {
		if n.Role == platform.RoleDialog && n.Name == "Answer this question" {
			t.Fatal("redrawing restored a resolved question")
		}
	}
	checkTranscript(t, r, outcome)
}

func sameRequest(a, b state.RequestView) bool {
	return a.Key == b.Key && a.Method == b.Method && a.Arrival == b.Arrival && a.ReceivedAt.Equal(b.ReceivedAt) &&
		a.Details == b.Details && reflect.DeepEqual(a.Params, b.Params) && sameDisposition(a, b)
}

func sameDisposition(a, b state.RequestView) bool {
	return a.Loading == b.Loading && a.Actionable == b.Actionable && a.Answered == b.Answered &&
		reflect.DeepEqual(a.Warning, b.Warning) && errors.Is(a.Err, b.Err) && errors.Is(b.Err, a.Err)
}

func redraw(t *testing.T, r *guitest.Rig, size image.Point) {
	t.Helper()
	if r.Size != size {
		t.Fatalf("decision moved from %v to %v", size, r.Size)
	}
	require(t, r.Advance(0))
	require(t, r.Advance(0))
}

func require(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func waitFor(t *testing.T, r *guitest.Rig, phase string, ready func(state.RequestView) bool) state.RequestView {
	t.Helper()
	var req state.RequestView
	err := r.Until(phase, func() bool {
		v, ok := r.View.Thread(thread)
		if !ok || len(v.Requests) != 1 {
			return false
		}
		req = v.Requests[0]
		return req.Key == (state.RequestKey{Thread: thread, Request: requestID}) && ready(req)
	})
	if err != nil {
		t.Fatalf("%v; request: %+v", err, req)
	}
	return req
}

func unanswered(t *testing.T, r *guitest.Rig) {
	t.Helper()
	v, ok := r.View.Thread(thread)
	if !ok || len(v.Requests) != 1 || v.Requests[0].Answered || len(v.Resolved) != 0 {
		t.Fatal("expected a single unanswered request")
	}
	if reply, sent := r.Fixture.Response(requestID); sent {
		t.Fatalf("unexpected reply: %s", reply)
	}
}

func sent(t *testing.T, r *guitest.Rig, want string) {
	t.Helper()
	waitFor(t, r, "pending confirmation", func(q state.RequestView) bool {
		reply, ok := r.Fixture.Response(requestID)
		raw, valid := reply.(jsontext.Value)
		return q.Answered && !q.Actionable && q.Warning == nil && ok && valid && string(raw) == want
	})
}
