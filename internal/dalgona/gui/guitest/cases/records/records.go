//go:build gui

package records

import (
	"image"
	"strconv"
	"strings"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const turnID = "turn-1"

type route struct {
	component int
	name      string
}

type item struct {
	kind   string
	meta   map[string]any
	fields []guitest.Field
}

type screen struct {
	items  []item
	active bool
	setup  func(*guitest.Fixture)
	drive  func(*testing.T, *guitest.Rig)
	absent []string
}

func (s screen) history(f *guitest.Fixture) error {
	f.Threads = f.Threads[:1]
	f.Threads[0].Name = "Check the index"
	f.Threads[0].Preview = "Check the index before publishing the catalog."
	turn := rpc.HistoryTurn{
		TurnID: turnID, TurnRevision: "index-revision", ItemsComplete: true, NextItemIndex: len(s.items),
		Status: rpc.StatusCompleted, StartedAt: guitest.BaseUnix - 8, CompletedAt: guitest.BaseUnix - 1, DurationMs: 7000,
	}
	if s.active {
		turn.Status, turn.CompletedAt, turn.DurationMs = rpc.StatusInProgress, 0, 0
		f.Threads[0].Status.Type = "active"
	}
	for i, it := range s.items {
		h, err := f.Item("row-"+strconv.Itoa(i), it.kind, it.meta, it.fields...)
		if err != nil {
			return err
		}
		turn.Items = append(turn.Items, h)
	}
	f.Turns = []rpc.HistoryTurn{turn}
	if s.setup != nil {
		s.setup(f)
	}
	return nil
}

func require(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func thread(t *testing.T, r *guitest.Rig) *state.ThreadView {
	t.Helper()
	v, ok := r.View.Thread(state.ThreadKey{Endpoint: guitest.EndpointID, Thread: guitest.ThreadID})
	if !ok || !v.Live {
		t.Fatalf("missing live parent thread %q", guitest.ThreadID)
	}
	return v
}

func visible(r *guitest.Rig, label string) bool {
	area := image.Rectangle{Max: r.Size}
	switch label {
	case "Working", "Waiting", "Done", "Failed", "Declined", "Timed out", "Ask", "1 question":
		area = image.Rectangle{}
		for _, n := range r.Access.Nodes {
			if n.Role == platform.RoleDocument && n.Name == "Transcript" {
				area = n.Bounds
				break
			}
		}
	}
	for _, n := range r.Nodes {
		if n.Desc.Label == label && n.Desc.Bounds.Overlaps(area) {
			return true
		}
	}
	return false
}

func expect(t *testing.T, r *guitest.Rig, labels ...string) {
	t.Helper()
	err := r.Until("visible facts: "+strings.Join(labels, ", "), func() bool {
		if r.HasLabel("Loading content") || r.HasLabel("Formatting…") {
			return false
		}
		for _, label := range labels {
			if !visible(r, label) {
				return false
			}
		}
		return true
	})
	if err == nil {
		return
	}
	var got []string
	for _, label := range labels {
		if !visible(r, label) {
			got = append(got, label)
		}
	}
	t.Fatalf("%v; missing or clipped: %q", err, got)
}

func click(t *testing.T, r *guitest.Rig, label string) {
	t.Helper()
	n := r.Access.Find(t, label, platform.RoleButton)
	if n.Disabled || n.Bounds.Empty() || !n.Bounds.In(image.Rectangle{Max: r.Size}) {
		t.Fatalf("unusable %q action: %+v", label, n)
	}
	require(t, r.Click(label))
}

func transcriptBounds(r *guitest.Rig) image.Rectangle {
	for _, n := range r.Access.Nodes {
		if n.Role == platform.RoleDocument && n.Name == "Transcript" {
			return n.Bounds
		}
	}
	return image.Rectangle{}
}

func enabledClose(n platform.SemanticNode, window image.Rectangle) bool {
	return n.Role == platform.RoleButton && n.Name == "Close" && !n.Disabled && !n.Bounds.Empty() && n.Bounds.In(window)
}

func rightOf(bounds, reader image.Rectangle) bool {
	return bounds.Min.X > reader.Min.X && !bounds.Overlaps(reader)
}

func clickReviewClose(t *testing.T, r *guitest.Rig) {
	t.Helper()
	reader := transcriptBounds(r)
	if reader.Empty() {
		t.Fatalf("docked Full text has no visible %q reader at %v", "Transcript", r.Size)
	}
	window := image.Rectangle{Max: r.Size}
	var close platform.SemanticNode
	count := 0
	for _, n := range r.Access.Nodes {
		if !enabledClose(n, window) {
			continue
		}
		if !rightOf(n.Bounds, reader) {
			continue
		}
		close = n
		count++
	}
	if count != 1 {
		t.Fatalf("docked Full text must expose one enabled %q right of %q, got %d at %v", "Close", "Transcript", count, r.Size)
	}
	at := close.Bounds.Min.Add(close.Bounds.Size().Div(2))
	tap(t, r, f32.Pt(float32(at.X), float32(at.Y)))
}

func rejectLabels(t *testing.T, r *guitest.Rig, labels ...string) {
	t.Helper()
	for _, label := range labels {
		if r.HasLabel(label) {
			t.Fatalf("unexpected %q at %v", label, r.Size)
		}
	}
}

func recordViewport(r *guitest.Rig) image.Point {
	reference := image.Pt(1280, 800)
	return image.Pt(r.Metric.Dp(unit.Dp(reference.X)), r.Metric.Sp(unit.Sp(reference.Y)))
}

func (u route) scene(name, step string, s screen, labels ...string) cases.Case {
	return cases.Case{
		Component: u.component, Route: u.name, State: name, Step: step,
		Scene: guitest.Scene{Setup: s.history},
		Exercise: func(t *testing.T, r *guitest.Rig) {
			target := r.Size
			s.checkRecords(t, r)
			if target != recordViewport(r) {
				resize(t, r, target)
			}
			r.Size = recordViewport(r)
			if s.active {
				require(t, r.Fixture.Notify("turn/started", rpc.TurnStartedNotification{
					ThreadID: guitest.ThreadID, Turn: rpc.Turn{ID: turnID, Status: rpc.StatusInProgress, StartedAt: guitest.BaseUnix - 8},
				}))
				require(t, r.Until("active catalog turn", func() bool { return thread(t, r).ActiveTurn == turnID }))
			}
			if s.drive != nil {
				s.drive(t, r)
			}
			expect(t, r, labels...)
			rejectLabels(t, r, s.absent...)
			resize(t, r, target)
			s.checkRecords(t, r)
			if u.component == 38 || u.component == 39 {
				checkOperationView(t, r, labels, s.absent)
			}
		},
	}
}

func (s screen) checkRecords(t *testing.T, r *guitest.Rig) {
	t.Helper()
	v := thread(t, r)
	if r.Shell.Open() != v.Key || !v.HistoryComplete || len(v.Turns) != 1 || v.Turns[0].ID != turnID || len(v.Turns[0].Items) != len(s.items) {
		t.Fatalf("wrong transcript on %v: %+v", r.Shell.Open(), v.Turns)
	}
	for i, want := range s.items {
		want.checkHeader(t, i, v.Turns[0].Items[i].Header)
	}
}

func (want item) checkHeader(t *testing.T, i int, got rpc.ItemHeader) {
	t.Helper()
	if got.Type != want.kind || got.ID != "row-"+strconv.Itoa(i) {
		t.Fatalf("record %d: got %s %q, want %s", i, got.Type, got.ID, want.kind)
	}
	if status, ok := want.meta["status"].(string); ok && string(got.Metadata["status"]) != strconv.Quote(status) {
		t.Fatalf("record %d: status %s, want %q", i, got.Metadata["status"], status)
	}
}

type projection struct {
	surface    platform.NodeID
	rows       []platform.NodeID
	toggles    []platform.SemanticNode
	lines      map[platform.NodeID][]lineCoverage
	openers    []platform.SemanticNode
	seen       map[platform.NodeID]bool
	parents    map[platform.NodeID]platform.NodeID
	transcript platform.NodeID
	reviewDoc  platform.NodeID
	mapped     map[platform.NodeID]platform.NodeID
}

func (p *projection) observe(n platform.SemanticNode) {
	if p.parents == nil {
		p.parents = make(map[platform.NodeID]platform.NodeID)
	}
	p.parents[n.ID] = n.Parent
	switch n.Role {
	case platform.RoleButton:
		switch n.Name {
		case "Open full text":
			p.openers = append(p.openers, n)
		case "Details", "Thinking":
			p.toggles = append(p.toggles, n)
		}
	case platform.RoleDocument, platform.RoleCode, platform.RoleHeading:
		p.observeText(n)
	case platform.RoleCheckBox, platform.RoleRadioButton, platform.RoleSwitch, platform.RoleTextField, platform.RoleSecureField, platform.RoleLink, platform.RoleMenuItem, platform.RoleList, platform.RoleListItem, platform.RoleTable, platform.RoleRow, platform.RoleColumnHeader, platform.RoleRowHeader, platform.RoleCell, platform.RoleMath, platform.RoleFigure, platform.RoleImage, platform.RoleTerminal, platform.RoleDialog, platform.RoleMenu, platform.RoleStatus, platform.RoleSeparator, platform.RoleAlert, platform.RoleError:
	}
}

func (p *projection) observeText(n platform.SemanticNode) {
	if n.Role == platform.RoleDocument {
		switch n.Name {
		case "Transcript":
			p.transcript = n.ID
		case "Review text":
			p.reviewDoc = n.ID
		}
	}
	if n.Value != "" {
		p.rows = append(p.rows, n.ID)
	}
}

func (p projection) active() platform.NodeID {
	if p.reviewDoc != "" {
		return p.reviewDoc
	}
	if p.transcript != "" {
		return p.transcript
	}
	return p.surface
}

func (p projection) scoped() projection {
	active := p.active()
	if active == "" {
		return p
	}
	p.surface = active
	var rows []platform.NodeID
	for _, id := range p.rows {
		if p.inSurface(id, active) {
			rows = append(rows, id)
		}
	}
	p.rows = rows
	var toggles []platform.SemanticNode
	for _, n := range p.toggles {
		if p.inSurface(n.ID, active) {
			toggles = append(toggles, n)
		}
	}
	p.toggles = toggles
	var openers []platform.SemanticNode
	for _, n := range p.openers {
		if p.inSurface(n.ID, active) {
			openers = append(openers, n)
		}
	}
	p.openers = openers
	return p
}

func (p projection) inSurface(id, active platform.NodeID) bool {
	if active == "" {
		return false
	}
	for step := 0; step < len(p.parents)+1; step++ {
		if id == active {
			return true
		}
		parent, ok := p.parents[id]
		if !ok || parent == "" {
			return false
		}
		id = parent
	}
	return false
}

func (p projection) current(id platform.NodeID) platform.NodeID {
	if mapped, ok := p.mapped[id]; ok {
		return mapped
	}
	return id
}

func (p projection) sameParent(old, now platform.SemanticNode) bool {
	return now.Parent == p.current(old.Parent)
}

func observeTree(r *guitest.Rig) projection {
	var projected projection
	for _, n := range r.Access.Nodes {
		projected.observe(n)
	}
	return projected
}

func settledContent(r *guitest.Rig) bool {
	return !r.HasLabel("Loading content") && !r.HasLabel("Formatting…")
}

func (p projection) ready(r *guitest.Rig, open state.ThreadKey, target image.Point, oldWide bool) bool {
	wide := target.X >= r.Metric.Dp(unit.Dp(theme.DrawerDockWidth))
	if r.Shell.Open() != open || !settledContent(r) {
		return false
	}
	if p.reviewDoc == "" {
		return true
	}
	id := p.reviewDoc
	if oldWide != wide {
		id = ""
	}
	return scanReview(r, id, target, !wide)
}

func relativeID(id, root platform.NodeID) (string, bool) {
	if id == root {
		return "", true
	}
	prefix := string(root) + "/"
	if !strings.HasPrefix(string(id), prefix) {
		return "", false
	}
	return string(id)[len(prefix):], true
}

func collectSubtree(snap *platform.SemanticSnapshot, root, id platform.NodeID, out map[string]platform.SemanticNode) bool {
	n, ok := snap.Node(id)
	if !ok {
		return false
	}
	rel, ok := relativeID(id, root)
	if !ok {
		return false
	}
	if _, duplicate := out[rel]; duplicate {
		return false
	}
	out[rel] = n
	for _, child := range snap.Children(id) {
		if !collectSubtree(snap, root, child, out) {
			return false
		}
	}
	return true
}

func subtreeNodes(snap *platform.SemanticSnapshot, root platform.NodeID) (map[string]platform.SemanticNode, bool) {
	nodes := make(map[string]platform.SemanticNode)
	if !collectSubtree(snap, root, root, nodes) {
		return nil, false
	}
	return nodes, true
}

func sameTransferState(old, now platform.SemanticNode) bool {
	return old.Disabled == now.Disabled && old.Expandable == now.Expandable &&
		old.Expanded == now.Expanded && old.Selected == now.Selected &&
		old.Checked == now.Checked && old.TextSelectable == now.TextSelectable &&
		old.TextContainer == now.TextContainer
}

func sameTransferContent(old, now platform.SemanticNode) bool {
	return old.Role == now.Role && old.Name == now.Name && old.Description == now.Description &&
		old.Value == now.Value && old.Action == now.Action && sameTransferState(old, now)
}

func sameTransferRoot(old, now platform.SemanticNode) bool {
	oldSuffix, oldOK := relativeID(old.ID, old.Parent)
	newSuffix, newOK := relativeID(now.ID, now.Parent)
	return oldSuffix != "" && oldOK && newOK && oldSuffix == newSuffix && sameTransferContent(old, now)
}

func sameTransferNode(old, now platform.SemanticNode, oldRoot, newRoot platform.NodeID) bool {
	if old.ID == oldRoot || now.ID == newRoot {
		return old.ID == oldRoot && now.ID == newRoot && sameTransferContent(old, now)
	}
	oldParent, oldOK := relativeID(old.Parent, oldRoot)
	newParent, newOK := relativeID(now.Parent, newRoot)
	return sameTransferContent(old, now) && oldOK && newOK && oldParent == newParent
}

func checkTransferRoot(t *testing.T, before, after *platform.SemanticSnapshot, oldRoot, newRoot platform.NodeID) {
	t.Helper()
	oldDoc, oldOK := before.Node(oldRoot)
	newDoc, newOK := after.Node(newRoot)
	if !oldOK || !newOK || oldRoot == newRoot || !sameTransferRoot(oldDoc, newDoc) {
		t.Fatalf("resize lost review document %q at %q", oldRoot, newRoot)
	}
	if _, stale := after.Node(oldRoot); stale {
		t.Fatalf("resize kept stale review document %q beside %q", oldRoot, newRoot)
	}
}

func transferReview(t *testing.T, before, after *platform.SemanticSnapshot, oldRoot, newRoot platform.NodeID) map[platform.NodeID]platform.NodeID {
	t.Helper()
	checkTransferRoot(t, before, after, oldRoot, newRoot)
	oldTree, oldOK := subtreeNodes(before, oldRoot)
	newTree, newOK := subtreeNodes(after, newRoot)
	if !oldOK || !newOK || len(oldTree) != len(newTree) {
		t.Fatalf("resize changed review subtree %q at %q", oldRoot, newRoot)
	}
	mapped := make(map[platform.NodeID]platform.NodeID, len(oldTree))
	for rel, oldNode := range oldTree {
		now, ok := newTree[rel]
		if !ok || !sameTransferNode(oldNode, now, oldRoot, newRoot) {
			t.Fatalf("resize changed review node %q relative to %q", rel, oldRoot)
		}
		mapped[oldNode.ID] = now.ID
	}
	return mapped
}

func resize(t *testing.T, r *guitest.Rig, target image.Point) {
	t.Helper()
	require(t, r.Until("settled reader", func() bool { return settledContent(r) }))
	before := r.Access.Tree.Snapshot()
	projected := observeTree(r).scoped()
	threshold := r.Metric.Dp(unit.Dp(theme.DrawerDockWidth))
	oldWide := r.Size.X >= threshold
	crossed := oldWide != (target.X >= threshold)
	reviewOpen := projected.reviewDoc != ""
	open := r.Shell.Open()
	r.Size = target
	require(t, r.Until("resized transcript", func() bool { return projected.ready(r, open, target, oldWide) }))
	after := r.Access.Tree.Snapshot()
	if reviewOpen {
		got := cases.RequireFullText(t, r)
		if crossed {
			projected.mapped = transferReview(t, before, after, projected.reviewDoc, got.ID)
		} else if got.ID != projected.reviewDoc {
			t.Fatalf("full text %q differs from review %q at %v", got.ID, projected.reviewDoc, target)
		}
	}
	current := projected.checkSurface(t, before, after, target)
	projected.seen = make(map[platform.NodeID]bool)
	projected.checkPage(t, r, before)
	projected.requireRows(t, target, current)
	projected.checkViewport(t, r, before, current)
	projected.exercise(t, r, current)
	projected.checkPage(t, r, before)
}

func reviewNode(n platform.SemanticNode, id platform.NodeID) bool {
	return n.Role == platform.RoleDocument && n.Name == "Review text" && (id == "" || n.ID == id)
}

func reviewVisible(n platform.SemanticNode, target image.Point) bool {
	return !n.Bounds.Empty() && n.Bounds.In(image.Rectangle{Max: target})
}

func reviewDialog(n platform.SemanticNode) bool {
	return n.Role == platform.RoleDialog && n.Name == "Full text"
}

func scanReview(r *guitest.Rig, id platform.NodeID, target image.Point, wantDialog bool) bool {
	found := false
	haveDialog := false
	for _, n := range r.Access.Nodes {
		if reviewNode(n, id) {
			if !reviewVisible(n, target) {
				return false
			}
			found = true
		}
		if reviewDialog(n) {
			haveDialog = true
		}
	}
	return found && haveDialog == wantDialog
}

func (p projection) anyRow() bool {
	for _, id := range p.rows {
		if _, seen := p.seen[id]; seen {
			return true
		}
	}
	return false
}

func (p projection) checkPage(t *testing.T, r *guitest.Rig, before *platform.SemanticSnapshot) {
	t.Helper()
	after := r.Access.Tree.Snapshot()
	viewport := p.checkSurface(t, before, after, r.Size).Bounds
	bottom := viewport.Min.Y
	for _, id := range p.rows {
		now := p.recordAt(t, before, after, id)
		b := now.Bounds.Intersect(viewport)
		if b.Empty() {
			continue
		}
		if b.Min.Y < bottom {
			t.Fatalf("row %q (%s) starts at %v before preceding bottom %d", now.Value, id, b, bottom)
		}
		bottom = b.Max.Y
		p.seen[id] = p.seen[id] || p.cover(now, viewport)
	}
	for _, old := range p.toggles {
		p.checkToggle(t, r, old, viewport)
	}
}

func (p projection) recordAt(t *testing.T, before, after *platform.SemanticSnapshot, id platform.NodeID) platform.SemanticNode {
	t.Helper()
	old, _ := before.Node(id)
	now, ok := after.Node(p.current(id))
	if !ok || now.Value != old.Value || now.Role != old.Role || !p.sameParent(old, now) {
		t.Fatalf("resize lost %q (%s)", old.Value, id)
	}
	return now
}

func (p projection) requireRows(t *testing.T, target image.Point, current platform.SemanticNode) {
	t.Helper()
	if target.X >= 900 && len(p.rows) > 0 && !p.anyRow() {
		t.Fatalf("every row offscreen in %v", current.Bounds)
	}
}

type lineCoverage struct{ top, bottom int }

func (c *lineCoverage) add(line, frame image.Rectangle) bool {
	if line.Empty() {
		return false
	}
	if c.top+c.bottom >= line.Dy() {
		return true
	}
	part := line.Intersect(frame)
	if part.Empty() || part.Dx() != line.Dx() {
		return false
	}
	if part.Min.Y-line.Min.Y <= c.top {
		c.top = max(c.top, part.Max.Y-line.Min.Y)
	}
	if line.Max.Y-part.Max.Y <= c.bottom {
		c.bottom = max(c.bottom, line.Max.Y-part.Min.Y)
	}
	return c.top+c.bottom >= line.Dy()
}

func (p projection) cover(n platform.SemanticNode, viewport image.Rectangle) bool {
	if len(n.Lines) == 0 || n.Bounds.Empty() || !n.Bounds.In(viewport) {
		return false
	}
	if p.lines == nil || n.Lines[len(n.Lines)-1].Bounds.Max.Y-n.Lines[0].Bounds.Min.Y <= viewport.Dy() {
		for _, line := range n.Lines {
			if line.Bounds.Empty() || !line.Bounds.In(viewport) {
				return false
			}
		}
		return true
	}
	return p.coverTall(n, viewport)
}

func (p projection) coverTall(n platform.SemanticNode, viewport image.Rectangle) bool {
	covered := p.lines[n.ID]
	if len(covered) != len(n.Lines) {
		covered = make([]lineCoverage, len(n.Lines))
		p.lines[n.ID] = covered
	}
	complete := true
	for i, line := range n.Lines {
		if !covered[i].add(line.Bounds, viewport) {
			complete = false
		}
	}
	return complete
}

func (p projection) checkSurface(t *testing.T, before, after *platform.SemanticSnapshot, target image.Point) platform.SemanticNode {
	t.Helper()
	previous, known := before.Node(p.surface)
	current, found := after.Node(p.current(p.surface))
	if !known || !found || previous.Role != current.Role || previous.Name != current.Name || current.Bounds.Empty() || !current.Bounds.In(image.Rectangle{Max: target}) {
		t.Fatalf("resize lost the %q viewport at %v: %v", previous.Name, target, current.Bounds)
	}
	return current
}

func (p projection) sameDisclosure(old, n platform.SemanticNode) bool {
	return p.sameParent(old, n) && !n.Disabled && n.Expandable && n.Selected == old.Selected && n.Expanded == old.Expanded
}

func (p projection) checkToggle(t *testing.T, r *guitest.Rig, old platform.SemanticNode, viewport image.Rectangle) {
	t.Helper()
	for _, n := range r.Access.Nodes {
		if n.ID != p.current(old.ID) {
			continue
		}
		if !p.sameDisclosure(old, n) || n.Name != old.Name || n.Description != old.Description || n.Role != old.Role {
			t.Fatalf("changed disclosure %q for %q: %+v", old.Name, old.Description, n)
		}
		if n.Bounds.Overlaps(viewport) {
			p.seen[old.ID] = p.seen[old.ID] || completeDisclosure(r, n, viewport)
		}
		return
	}
}

func completeDisclosure(r *guitest.Rig, n platform.SemanticNode, viewport image.Rectangle) bool {
	if n.Bounds.Empty() || !n.Bounds.In(viewport) || n.Disabled || n.Selected != n.Expanded {
		return false
	}
	label := disclosureLabel(n)
	if label == "" {
		return false
	}
	for _, raw := range r.Nodes {
		if matchesButton(raw, n) && paintedDisclosure(raw, n, label) {
			return true
		}
	}
	return false
}

func disclosureLabel(n platform.SemanticNode) string {
	if n.Name == "Open full text" {
		if n.Action == "activate" {
			return n.Name
		}
		return ""
	}
	if n.Action != "toggle" || !n.Expandable {
		return ""
	}
	if n.Expanded {
		return "▾ " + n.Name
	}
	return "▸ " + n.Name
}

func matchesButton(raw input.SemanticNode, n platform.SemanticNode) bool {
	d := raw.Desc
	return d.Class == semantic.Button && d.Label == n.Name && d.Bounds == n.Bounds && !d.Disabled && d.Selected == n.Expanded && d.Gestures&input.ClickGesture != 0
}

func paintedDisclosure(raw input.SemanticNode, n platform.SemanticNode, label string) bool {
	for _, child := range raw.Children {
		d := child.Desc
		if (d.Label == label || n.Name == "Open full text" && d.Label == "Full text") && !d.Bounds.Empty() && d.Bounds.In(n.Bounds) {
			return true
		}
	}
	return false
}

func (p projection) checkViewport(t *testing.T, r *guitest.Rig, before *platform.SemanticSnapshot, current platform.SemanticNode) {
	t.Helper()
	r.Access.Request(t, current, platform.ActionFocus)
	require(t, r.Until("reader keyboard focus", func() bool { return r.Access.Tree.Snapshot().Focus() == current.ID }))
	total := len(p.rows) + len(p.toggles)
	var full int
	for _, complete := range p.seen {
		if complete {
			full++
		}
	}
	t.Logf("initial reader %v: %d full, %d partial, %d offscreen", current.Bounds, full, len(p.seen)-full, total-len(p.seen))
	clear(p.seen)
	p.lines = make(map[platform.NodeID][]lineCoverage)
	p.walk(t, r, before, key.NamePageDown, key.NameHome)
	if !p.reachedAll() {
		p.walk(t, r, before, key.NameDownArrow, key.NameHome)
	}
	if !p.reachedAll() {
		p.walk(t, r, before, key.NameUpArrow, key.NameEnd)
	}
	if !p.reachedAll() {
		p.walk(t, r, before, key.NamePageUp, key.NameEnd)
	}
	if !p.reachedAll() {
		p.walk(t, r, before, key.NameDownArrow, key.NameHome, key.NamePageDown)
	}
	p.checkReachable(t, before)
}

func (p projection) walk(t *testing.T, r *guitest.Rig, before *platform.SemanticSnapshot, step key.Name, start ...key.Name) {
	t.Helper()
	for _, k := range start {
		require(t, r.Key(k, 0))
		p.checkPage(t, r, before)
	}
	previous := r.Access.Tree.Snapshot()
	for range 16 * (len(p.rows) + len(p.toggles)) {
		if p.reachedAll() {
			return
		}
		require(t, r.Key(step, 0))
		p.checkPage(t, r, before)
		next := r.Access.Tree.Snapshot()
		if p.stationary(previous, next) {
			return
		}
		previous = next
	}
}

func sameRecordGeometry(a, b platform.SemanticNode) bool {
	if a.Bounds != b.Bounds || len(a.Lines) != len(b.Lines) {
		return false
	}
	for i, line := range a.Lines {
		if line.Bounds != b.Lines[i].Bounds {
			return false
		}
	}
	return true
}

func (p projection) stationary(previous, next *platform.SemanticSnapshot) bool {
	visible := false
	for _, id := range p.rows {
		a, _ := previous.Node(p.current(id))
		b, _ := next.Node(p.current(id))
		visible = visible || !b.Bounds.Empty()
		if !sameRecordGeometry(a, b) {
			return false
		}
	}
	for _, toggle := range p.toggles {
		a, _ := previous.Node(p.current(toggle.ID))
		b, _ := next.Node(p.current(toggle.ID))
		visible = visible || !b.Bounds.Empty()
		if a.Bounds != b.Bounds {
			return false
		}
	}
	return visible
}

func (p projection) reachedAll() bool {
	if len(p.seen) != len(p.rows)+len(p.toggles) {
		return false
	}
	for _, complete := range p.seen {
		if !complete {
			return false
		}
	}
	return true
}

func (p projection) checkReachable(t *testing.T, before *platform.SemanticSnapshot) {
	t.Helper()
	for _, id := range p.rows {
		if !p.seen[id] {
			old, _ := before.Node(id)
			t.Fatalf("keyboard never revealed %q (%s)", old.Value, id)
		}
	}
	for _, old := range p.toggles {
		if !p.seen[old.ID] {
			if _, partial := p.seen[old.ID]; partial {
				t.Fatalf("keyboard only partially revealed %q for %q", old.Name, old.Description)
			}
			t.Fatalf("keyboard never revealed %q for %q", old.Name, old.Description)
		}
	}
	t.Logf("keyboard reached %d projected rows and disclosures", len(p.seen))
}

func (p projection) exercise(t *testing.T, r *guitest.Rig, surface platform.SemanticNode) {
	t.Helper()
	for _, old := range p.openers {
		p.review(t, r, surface, old)
	}
	for _, old := range p.toggles {
		n := old
		point := p.locate(t, r, surface, n)
		for range 2 {
			tap(t, r, point)
			n.Expanded = !n.Expanded
			n.Selected = n.Expanded
			point = p.locate(t, r, surface, n)
		}
		t.Logf("activated and restored %s %q at %v", old.Name, old.Description, r.Size)
	}
}

func (p projection) review(t *testing.T, r *guitest.Rig, surface, old platform.SemanticNode) {
	t.Helper()
	tap(t, r, p.locate(t, r, surface, old))
	expect(t, r, "Full text", "Close")
	cases.RequireFullText(t, r)
	if r.Size.X >= r.Metric.Dp(unit.Dp(theme.DrawerDockWidth)) {
		clickReviewClose(t, r)
	} else {
		require(t, r.Key(key.NameEscape, 0))
	}
	require(t, r.Until("restored full text opener", func() bool {
		got, ok := r.Access.Tree.Snapshot().Node(p.current(old.ID))
		return ok && got.Name == old.Name && p.sameParent(old, got) && !got.Disabled && !r.HasLabel("Close")
	}))
	t.Logf("opened and closed full text at %v", r.Size)
}

func tap(t *testing.T, r *guitest.Rig, point f32.Point) {
	t.Helper()
	require(t, r.Input(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: point}, pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: point}))
}

func (p projection) matchingControl(n, old platform.SemanticNode) bool {
	return p.sameParent(old, n) && n.Role == old.Role && n.Name == old.Name && n.Description == old.Description && n.Expanded == old.Expanded
}

func (p projection) locate(t *testing.T, r *guitest.Rig, surface, old platform.SemanticNode) f32.Point {
	t.Helper()
	r.Access.Request(t, surface, platform.ActionFocus)
	require(t, r.Until("reader control navigation", func() bool { return r.Access.Tree.Snapshot().Focus() == surface.ID }))
	for _, start := range [...]key.Name{key.NameEnd, key.NameHome} {
		require(t, r.Key(start, 0))
		for range 24 * (1 + len(p.rows) + len(p.toggles)) {
			require(t, r.Until("reader content settled", func() bool { return settledContent(r) && r.ContentReadsSettled(thread(t, r)) }))
			snapshot := r.Access.Tree.Snapshot()
			view, _ := snapshot.Node(surface.ID)
			n, ok := snapshot.Node(p.current(old.ID))
			if ok && p.matchingControl(n, old) && completeDisclosure(r, n, view.Bounds) {
				at := n.Bounds.Min.Add(n.Bounds.Size().Div(2))
				return f32.Pt(float32(at.X), float32(at.Y))
			}
			if !r.HasLabel("Jump to latest") {
				break
			}
			require(t, r.Key(key.NameDownArrow, 0))
		}
	}
	t.Fatalf("no complete %q for %q expanded=%t at %v", old.Name, old.Description, old.Expanded, r.Size)
	return f32.Point{}
}

func stream(method, field, first, last string) func(*testing.T, *guitest.Rig) {
	return func(t *testing.T, r *guitest.Rig) {
		for _, part := range []string{first, last} {
			require(t, r.Fixture.Notify(method, rpc.AgentMessageDeltaNotification{
				ThreadID: guitest.ThreadID, TurnID: turnID, ItemID: "row-0", Delta: part,
			}))
		}
		require(t, r.Until("both deltas on the original row", func() bool {
			i := thread(t, r).Turns[0].Items[0]
			return i.Provisional && i.Field == field && string(i.Tail) == first+last
		}))
	}
}
