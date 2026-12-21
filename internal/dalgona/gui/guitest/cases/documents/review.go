//go:build gui

package documents

import (
	"context"
	"errors"
	"fmt"
	"image"
	"strings"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/transcript"
)

const (
	output  = "first record\na\nb\nc\nd\ne\nf\ng\nh\ni\nlast record\n"
	preview = "Showing the last 10 of 11 lines."
)

func missingOutput(full guitest.Scene) guitest.Scene {
	unreadable := full
	unreadable.Setup = func(f *guitest.Fixture) error {
		if err := full.Setup(f); err != nil {
			return err
		}
		delete(f.Contents, f.Turns[0].Items[0].Contents[1].ContentID)
		return nil
	}
	return unreadable
}

func reviews() []cases.Case {
	full := command(guitest.Field{Name: "aggregatedOutput", Data: output})
	empty := command(guitest.Field{Name: "aggregatedOutput"})
	missing := command()
	unreadable := missingOutput(full)
	denied := full
	denied.ConfigureTranscript = func(_ testing.TB, d *transcript.Deps) {
		d.Save = func(_ context.Context, req platform.DialogRequest) (platform.DialogResult, error) {
			if req.Kind != platform.DialogSaveFile || req.SuggestedName != "full-text.txt" {
				return platform.DialogResult{}, fmt.Errorf("unexpected export request: %+v", req)
			}
			return platform.DialogResult{}, errors.New("destination is read-only")
		}
	}
	return []cases.Case{
		{Component: 19, Route: "review-output", State: "full-text", Step: "open-latest", Scene: full, Exercise: func(t *testing.T, r *guitest.Rig) {
			discloseOutput(t, r)
			fullText(t, r)
			checkReview(t, r)
		}},
		{Component: 19, Route: "review-output", State: "full-text", Step: "search", Scene: full, Exercise: search},
		{Component: 19, Route: "review-output", State: "full-text", Step: "dismiss", Scene: full, Exercise: dismiss},
		{Component: 19, Route: "review-output", State: "empty", Step: "open", Scene: empty, Exercise: func(t *testing.T, r *guitest.Rig) {
			discloseOutput(t, r)
			require(t, r.Click("Open full text"))
			waitReview(t, r, "Empty output.")
			if r.HasLabel("No content was recorded") {
				t.Fatal("empty output mistaken for missing content")
			}
			checkReview(t, r)
		}},
		{Component: 19, Route: "review-output", State: "missing", Step: "open", Scene: missing, Exercise: func(t *testing.T, r *guitest.Rig) {
			discloseOutput(t, r)
			require(t, r.Click("Open full text"))
			waitReview(t, r, "No content was recorded for this item.")
			if r.HasLabel("Empty output.") {
				t.Fatal("missing content mistaken for empty output")
			}
			checkReview(t, r)
		}},
		{Component: 19, Route: "review-output", State: "load-failed", Step: "offer-retry", Scene: unreadable, Exercise: func(t *testing.T, r *guitest.Rig) {
			discloseOutput(t, r)
			loadFailed(t, r)
			checkReview(t, r)
		}},
		{Component: 19, Route: "review-output", State: "export-failed", Step: "save", Scene: denied, Exercise: exportFailed},
	}
}

func command(fields ...guitest.Field) guitest.Scene {
	fields = append([]guitest.Field{{Name: "command", Data: "cat results.txt"}}, fields...)
	return guitest.Scene{Setup: func(f *guitest.Fixture) error {
		run, err := f.Item("report", rpc.KindCommand, map[string]any{"status": rpc.StatusCompleted, "exitCode": 0, "durationMs": 250}, fields...)
		if err != nil {
			return err
		}
		f.Turns = []rpc.HistoryTurn{turn("turn-1", run)}
		return nil
	}}
}

func revealOutputButton(t *testing.T, r *guitest.Rig, name string) platform.SemanticNode {
	t.Helper()
	doc := r.Access.Find(t, "Transcript", platform.RoleDocument)
	r.Access.Request(t, doc, platform.ActionFocus)
	require(t, r.Until("transcript keyboard focus", func() bool { return r.Access.Tree.Snapshot().Focus() == doc.ID }))
	edge := key.NameHome
	if name == "Open full text" {
		edge = key.NameEnd
	}
	require(t, r.Key(edge, 0))
	for range 12 {
		view := r.Access.Find(t, "Transcript", platform.RoleDocument).Bounds
		b, ok := r.Button(name)
		if !ok {
			require(t, r.Key(edge, 0))
			continue
		}
		bounds := b.Desc.Bounds
		if !bounds.Empty() && bounds.In(view) {
			n := visibleInTranscript(t, r, r.Access.Find(t, name, platform.RoleButton))
			t.Logf("%s %v inside %v", name, n.Bounds, view)
			return n
		}
		at := view.Min.Add(view.Size().Div(2))
		dy := bounds.Min.Y - view.Min.Y - (view.Dy()-bounds.Dy())/2
		require(t, r.Input(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: f32.Pt(float32(at.X), float32(at.Y)), Scroll: f32.Pt(0, float32(dy))}))
	}
	b, _ := r.Button(name)
	t.Fatalf("cannot reveal %s %v inside %v", name, b.Desc.Bounds, r.Access.Find(t, "Transcript", platform.RoleDocument).Bounds)
	return platform.SemanticNode{}
}

func discloseOutput(t *testing.T, r *guitest.Rig) {
	t.Helper()
	require(t, r.Wait("$ cat results.txt", "Details"))
	details := revealOutputButton(t, r, "Details")
	if !details.Expandable || details.Expanded || r.HasLabel("Open full text") {
		t.Fatal("command did not start collapsed")
	}
	if r.HasLabel("first record") || r.HasLabel("last record") || r.HasLabel(strings.TrimSuffix(spillLine, "\n")) {
		t.Fatal("collapsed command exposed its output")
	}
	require(t, r.Click("Details"))
	require(t, r.Wait("Open full text"))
	if !revealOutputButton(t, r, "Details").Expanded {
		t.Fatal("command disclosure did not expand")
	}
	revealOutputButton(t, r, "Open full text")
}

func waitReview(t *testing.T, r *guitest.Rig, want string) {
	t.Helper()
	require(t, r.Wait("Find in full text", "Copy all", "Export"))
	field := r.Access.Find(t, "Find in full text", platform.RoleTextField)
	if field.Bounds.Empty() || !field.Bounds.In(image.Rectangle{Max: r.Size}) {
		t.Fatalf("Find in full text field %v not visible at %v", field.Bounds, r.Size)
	}
	doc := r.Access.Find(t, "Review text", platform.RoleDocument)
	require(t, r.Until("command bytes in the review document", func() bool {
		for _, node := range r.Access.Nodes {
			if node.Parent == doc.ID && node.Role == platform.RoleCode && strings.TrimSpace(node.Value) == "cat results.txt" && !node.Disabled {
				return true
			}
		}
		return false
	}))
	focusReview(t, r, doc)
	revealReview(t, r, want)
}

func focusReview(t *testing.T, r *guitest.Rig, doc platform.SemanticNode) {
	t.Helper()
	if r.Access.Tree.Snapshot().Focus() == doc.ID {
		return
	}
	r.Access.Request(t, doc, platform.ActionFocus)
	require(t, r.Until("review keyboard focus", func() bool { return r.Access.Tree.Snapshot().Focus() == doc.ID }))
}

func revealReview(t *testing.T, r *guitest.Rig, want string) {
	t.Helper()
	covered := make(map[string]reviewCoverage)
	for _, step := range revealReviewSteps() {
		doc := r.Access.Find(t, "Review text", platform.RoleDocument)
		if reviewCovered(r, doc, want, covered) {
			t.Logf("review revealed %q inside %v", want, doc.Bounds)
			return
		}
		require(t, r.Key(step, 0))
	}
	doc := r.Access.Find(t, "Review text", platform.RoleDocument)
	require(t, r.Until(want, func() bool { return reviewCovered(r, doc, want, covered) }))
	t.Logf("review revealed %q inside %v", want, doc.Bounds)
}

func revealReviewSteps() []key.Name {
	steps := []key.Name{key.NameHome}
	for range 24 {
		steps = append(steps, key.NameDownArrow)
	}
	steps = append(steps, key.NameEnd)
	for range 8 {
		steps = append(steps, key.NameUpArrow)
	}
	return steps
}

type reviewRow struct {
	key  string
	rect image.Rectangle
}

type reviewCoverage struct{ height, head, tail int }

func reviewCovered(r *guitest.Rig, doc platform.SemanticNode, want string, covered map[string]reviewCoverage) bool {
	viewport := doc.Bounds
	if viewport.Empty() {
		return false
	}
	rows := reviewSemanticRows(r, doc, want)
	rows = append(rows, reviewPaintRows(r, doc.Bounds, want, rows)...)
	for _, row := range rows {
		if coverReviewRow(row, viewport, covered) {
			return true
		}
	}
	return false
}

func reviewSemanticRows(r *guitest.Rig, doc platform.SemanticNode, want string) []reviewRow {
	snapshot := r.Access.Tree.Snapshot()
	var rows []reviewRow
	for _, node := range r.Access.Nodes {
		if !inReviewDocument(snapshot, node.ID, doc.ID) {
			continue
		}
		if node.Disabled {
			continue
		}
		if !strings.Contains(node.Value, want) && !strings.Contains(node.Name, want) {
			continue
		}
		rect := semanticRowRect(node)
		if rect.Empty() {
			continue
		}
		rows = append(rows, reviewRow{key: "access\x00" + string(node.ID), rect: rect})
	}
	return rows
}

func semanticRowRect(node platform.SemanticNode) image.Rectangle {
	var rect image.Rectangle
	for _, line := range node.Lines {
		rect = rect.Union(line.Bounds)
	}
	return rect
}

func reviewPaintRows(r *guitest.Rig, viewport image.Rectangle, want string, owned []reviewRow) []reviewRow {
	var rows []reviewRow
	for _, node := range r.Nodes {
		label := node.Desc.Label
		if !strings.Contains(label, want) {
			continue
		}
		if node.Desc.Disabled {
			continue
		}
		rect := node.Desc.Bounds
		if rect.Intersect(viewport).Empty() {
			continue
		}
		if len(owned) > 0 && !paintOwned(rect, owned) {
			continue
		}
		if !paintInReview(r, node, viewport) {
			continue
		}
		key := fmt.Sprintf("paint\x00%v\x00%v", node.ID, node.ParentID)
		rows = append(rows, reviewRow{key: key, rect: rect})
	}
	return rows
}

func paintInReview(r *guitest.Rig, node input.SemanticNode, viewport image.Rectangle) bool {
	cur := node
	for range len(r.Nodes) {
		var parent input.SemanticNode
		found := false
		for _, cand := range r.Nodes {
			if cand.ID == cur.ParentID {
				parent, found = cand, true
				break
			}
		}
		if !found {
			return false
		}
		if parent.ID != r.Nodes[0].ID && parent.Desc.Bounds == viewport {
			return true
		}
		cur = parent
	}
	return false
}

func paintOwned(rect image.Rectangle, owned []reviewRow) bool {
	for _, row := range owned {
		if rect.Overlaps(row.rect) {
			return true
		}
	}
	return false
}

func coverReviewRow(row reviewRow, viewport image.Rectangle, covered map[string]reviewCoverage) bool {
	part := row.rect.Intersect(viewport)
	if part.Dx() != row.rect.Dx() {
		return false
	}
	top := part.Min.Y - row.rect.Min.Y
	bottom := part.Max.Y - row.rect.Min.Y
	if row.rect.Dy() <= viewport.Dy() {
		return top == 0 && bottom == row.rect.Dy()
	}
	cov := covered[row.key]
	if cov.height != row.rect.Dy() {
		cov = reviewCoverage{height: row.rect.Dy(), tail: row.rect.Dy()}
	}
	if top <= cov.head {
		cov.head = max(cov.head, bottom)
	}
	if bottom >= cov.tail {
		cov.tail = min(cov.tail, top)
	}
	covered[row.key] = cov
	return cov.head >= cov.tail
}

func checkReview(t *testing.T, r *guitest.Rig) {
	t.Helper()
	doc := cases.RequireFullText(t, r)
	if !r.Transcript.ModalActive() || !doc.TextSelectable {
		t.Fatal("full output is not a selectable document")
	}
	t.Logf("Review text %v", doc.Bounds)
	if doc.Bounds.Empty() || !doc.Bounds.In(image.Rectangle{Max: r.Size}) {
		t.Fatalf("Review text %v not visible at %v", doc.Bounds, r.Size)
	}
	checkReviewFeedback(t, r, doc.Bounds)
}

func checkReviewFeedback(t *testing.T, r *guitest.Rig, viewport image.Rectangle) {
	t.Helper()
	for _, node := range r.Access.Nodes {
		if node.Role == platform.RoleStatus && node.ID == "review-status" && (node.Bounds.Empty() || node.Bounds.Overlaps(viewport)) {
			t.Fatalf("review feedback %v must leave the text viewport %v visible", node.Bounds, viewport)
		}
	}
}

func readRecord(t *testing.T, r *guitest.Rig, want string) {
	t.Helper()
	covered := make(map[string]reviewCoverage)
	for step := range 25 {
		doc := r.Access.Find(t, "Review text", platform.RoleDocument)
		if rect, ok := recordRevealed(r, doc, want, covered); ok {
			t.Logf("keyboard reached %q %v inside %v", want, rect, doc.Bounds)
			return
		}
		if step < 24 {
			require(t, r.Key(key.NameDownArrow, 0))
		}
	}
	t.Fatalf("keyboard did not reveal %q", want)
}

func recordRevealed(r *guitest.Rig, doc platform.SemanticNode, want string, covered map[string]reviewCoverage) (image.Rectangle, bool) {
	for _, n := range r.Access.Nodes {
		if n.Parent != doc.ID || n.Role != platform.RoleCode || strings.TrimSpace(n.Value) != want || n.Disabled {
			continue
		}
		rect := semanticRowRect(n)
		if rect.Empty() {
			continue
		}
		row := reviewRow{key: "access\x00" + string(n.ID), rect: rect}
		if coverReviewRow(row, doc.Bounds, covered) {
			return rect, true
		}
	}
	return image.Rectangle{}, false
}

func fullText(t *testing.T, r *guitest.Rig) {
	t.Helper()
	require(t, r.Wait(preview, "last record"))
	if r.HasLabel("first record") {
		t.Fatal("command preview did not truncate to its last ten lines")
	}
	require(t, r.Key("O", key.ModShortcut))
	waitReview(t, r, "first record")
	readRecord(t, r, "first record")
	readRecord(t, r, "last record")
	require(t, r.Key(key.NameHome, 0))
	readRecord(t, r, "first record")
}

func search(t *testing.T, r *guitest.Rig) {
	discloseOutput(t, r)
	fullText(t, r)
	findRecord(t, r, "2 matches in 2 sections of the full text")
}

func findRecord(t *testing.T, r *guitest.Rig, status string) {
	t.Helper()
	field := r.Access.Find(t, "Find in full text", platform.RoleTextField)
	require(t, r.Key("F", key.ModShortcut))
	require(t, r.Until("full-text search focus", func() bool { return r.Access.Tree.Snapshot().Focus() == field.ID }))
	require(t, r.Input(key.EditEvent{Text: "record"}))
	require(t, r.Key(key.NameReturn, 0))
	require(t, r.Wait(status))
	checkSearch(t, r)
}

func checkSearch(t *testing.T, r *guitest.Rig) {
	t.Helper()
	checkReview(t, r)
	current := r.Access.Find(t, "Find in full text", platform.RoleTextField)
	if current.Bounds.Empty() || !current.Bounds.In(image.Rectangle{Max: r.Size}) {
		t.Fatalf("search field %v not visible at %v", current.Bounds, r.Size)
	}
	if current.Value != "record" || r.Access.Tree.Snapshot().Focus() != current.ID {
		t.Fatal("search lost the query or focus")
	}
}

func dismiss(t *testing.T, r *guitest.Rig) {
	discloseOutput(t, r)
	fullText(t, r)
	require(t, r.Key(key.NameEscape, 0))
	require(t, r.Until("review dismissed and transcript focus restored", func() bool {
		return !r.Transcript.ModalActive() && r.Router.Source().Focused(r.Transcript.FocusTag()) && !r.HasLabel("Find in full text")
	}))
}

func openFailed(t *testing.T, r *guitest.Rig) {
	t.Helper()
	require(t, r.Wait("Content could not load:"))
	require(t, r.Click("Open full text"))
	waitReview(t, r, "Loading stopped at byte 0:")
	doc := r.Access.Find(t, "Review text", platform.RoleDocument)
	focusReview(t, r, doc)
}

func loadFailed(t *testing.T, r *guitest.Rig) {
	t.Helper()
	openFailed(t, r)
	doc := cases.RequireFullText(t, r)
	retry := revealReviewRetry(t, r, doc)
	if retry.Disabled || retry.Bounds.Empty() || !retry.Bounds.In(doc.Bounds) || r.HasLabel("Empty output.") {
		b, _ := r.Button("Retry")
		t.Fatalf("failed read did not offer Retry at interrupted cursor: bounds %v pointer %v viewport %v disabled %v", retry.Bounds, b.Desc.Bounds, doc.Bounds, retry.Disabled)
	}
	tabToReviewRetry(t, r, retry, doc)
}

func revealReviewRetry(t *testing.T, r *guitest.Rig, doc platform.SemanticNode) platform.SemanticNode {
	t.Helper()
	for range 12 {
		if retry, ok := scopedReviewRetry(r, doc); ok && retry.Bounds.In(doc.Bounds) {
			return retry
		}
		require(t, r.Key(key.NameEnd, 0))
	}
	if retry, ok := scopedReviewRetry(r, doc); ok {
		return retry
	}
	return platform.SemanticNode{}
}

func scopedReviewRetry(r *guitest.Rig, doc platform.SemanticNode) (platform.SemanticNode, bool) {
	var retry platform.SemanticNode
	foundRetry := false
	snapshot := r.Access.Tree.Snapshot()
	for _, node := range r.Access.Nodes {
		if node.Role != platform.RoleButton || node.Name != "Retry" || !inReviewDocument(snapshot, node.ID, doc.ID) || node.Bounds.Intersect(doc.Bounds).Empty() {
			continue
		}
		if !foundRetry {
			retry = node
			foundRetry = true
		}
		if node.Bounds.In(doc.Bounds) {
			return node, true
		}
	}
	return retry, foundRetry
}

func tabToReviewRetry(t *testing.T, r *guitest.Rig, retry, doc platform.SemanticNode) {
	t.Helper()
	for range 12 {
		require(t, r.Key(key.NameTab, 0))
		if r.Access.Tree.Snapshot().Focus() == retry.ID {
			t.Logf("Tab reached Retry %v inside %v", retry.Bounds, doc.Bounds)
			return
		}
	}
	t.Fatal("Retry not reachable by keyboard")
}

func inReviewDocument(s *platform.SemanticSnapshot, id, doc platform.NodeID) bool {
	cur := id
	for range 64 {
		if cur == doc {
			return true
		}
		node, ok := s.Node(cur)
		if !ok {
			return false
		}
		cur = node.Parent
	}
	return cur == doc
}

func exportFailed(t *testing.T, r *guitest.Rig) {
	discloseOutput(t, r)
	fullText(t, r)
	require(t, r.Click("Export"))
	review := r.Access.Find(t, "Review text", platform.RoleDocument)
	center := review.Bounds.Min.Add(review.Bounds.Size().Div(2))
	require(t, r.Input(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(float32(center.X), float32(center.Y))}))
	require(t, r.Until("restored Export after failed save", func() bool {
		export, ok := r.Button("Export")
		return ok && !export.Desc.Disabled && r.HasLabel("Export failed: destination is read-only") && r.HasLabel("first record")
	}))
	if !r.Transcript.ModalActive() {
		t.Fatal("failed export closed the viewer")
	}
	checkReview(t, r)
	if r.Access.Find(t, "Export", platform.RoleButton).Disabled {
		t.Fatal("export unavailable after failure")
	}
}

const spillLine = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcde\n"

const offsetLine = "Page two starts here; this marker is not present in other pages.\n"

func spill(f *guitest.Fixture) error {
	data := strings.Repeat(spillLine, 256) + offsetLine + strings.Repeat(spillLine, 4800-257)
	return command(guitest.Field{Name: "aggregatedOutput", Data: "Output truncated"}, guitest.Field{Name: "outputSpill", Data: data}).Setup(f)
}

func sourceBytes(t *testing.T, r *guitest.Rig) {
	discloseOutput(t, r)
	require(t, r.Wait("Showing the last 10 of 4800 lines.", strings.TrimSuffix(spillLine, "\n")))
	if r.HasLabel("Output truncated") || r.HasLabel(strings.TrimSuffix(offsetLine, "\n")) {
		t.Fatal("spill preview showed the truncated placeholder or an earlier page")
	}
	n := r.Access.Find(t, "Source bytes 16385 to 32768", platform.RoleDocument)
	tree := r.Access.Tree
	if _, err := tree.QueryText(n.ID, tree.Snapshot().Revision()); !errors.Is(err, platform.ErrAccessibilityBusy) {
		t.Fatalf("uncached byte range should request loading, got %v", err)
	}
	require(t, r.Until("requested source bytes", func() bool {
		current, ok := tree.Snapshot().Node(n.ID)
		return ok && current.TextState == platform.TextReady
	}))
	text, err := tree.QueryText(n.ID, tree.Snapshot().Revision())
	require(t, err)
	if text != (offsetLine + strings.Repeat(spillLine, 256))[:16384] {
		t.Fatalf("source range returned incorrect content (%d bytes)", len(text))
	}
}
