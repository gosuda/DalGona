//go:build gui

package cases

import (
	"fmt"
	"image"
	"testing"

	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type Case struct {
	Component    int
	Route        string
	State        string
	Step         string
	Scene        guitest.Scene
	HighContrast bool
	Exercise     func(*testing.T, *guitest.Rig)
}

type Viewport struct {
	Size      image.Point
	TextScale float32
	Theme     theme.Name
}

func (c Case) Name() string {
	return fmt.Sprintf("%s/%s/%s", c.Route, c.State, c.Step)
}

type fullTextScan struct {
	docs          []platform.SemanticNode
	dialogs       []platform.SemanticNode
	closes        []platform.SemanticNode
	transcript    platform.SemanticNode
	paintedTitles paintedTitle
}

type paintedTitle struct {
	bounds []image.Rectangle
}

func splitTextScan(r *guitest.Rig, s *fullTextScan) {
	scanReviewDocs(r, s)
	scanFullTextDialogs(r, s)
	scanCloseButtons(r, s)
	scanTextTitles(r, s)
}

func scanReviewDocs(r *guitest.Rig, s *fullTextScan) {
	for _, n := range r.Access.Nodes {
		if n.Name == "Review text" && n.Role == platform.RoleDocument {
			s.docs = append(s.docs, n)
		}
		if n.Name == "Transcript" && n.Role == platform.RoleDocument && s.transcript.ID == "" {
			s.transcript = n
		}
	}
}

func scanFullTextDialogs(r *guitest.Rig, s *fullTextScan) {
	for _, n := range r.Access.Nodes {
		if n.Name == "Full text" && n.Role == platform.RoleDialog {
			s.dialogs = append(s.dialogs, n)
		}
	}
}

func scanCloseButtons(r *guitest.Rig, s *fullTextScan) {
	for _, n := range r.Access.Nodes {
		if n.Name == "Close" && n.Role == platform.RoleButton {
			s.closes = append(s.closes, n)
		}
	}
}

func scanTextTitles(r *guitest.Rig, s *fullTextScan) {
	for _, raw := range r.Nodes {
		if raw.Desc.Label == "Full text" && !raw.Desc.Disabled {
			s.paintedTitles.bounds = append(s.paintedTitles.bounds, raw.Desc.Bounds)
		}
	}
}

func (p paintedTitle) painted(window, avoid image.Rectangle) bool {
	for _, bounds := range p.bounds {
		if !bounds.Empty() && bounds.In(window) && bounds.Max.Y <= avoid.Min.Y && bounds.Min.X < avoid.Max.X && avoid.Min.X < bounds.Max.X {
			return true
		}
	}
	return false
}

func RequireFullText(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	t.Helper()
	var s fullTextScan
	splitTextScan(r, &s)
	if r.Size.X >= r.Metric.Dp(unit.Dp(theme.DrawerDockWidth)) {
		return requireDockedText(t, r, image.Rectangle{Max: r.Size}, s)
	}
	return requireModalText(t, r, image.Rectangle{Max: r.Size}, s)
}

func requireDockedText(t *testing.T, r *guitest.Rig, window image.Rectangle, s fullTextScan) platform.SemanticNode {
	t.Helper()
	if len(s.dialogs) != 0 {
		t.Fatalf("docked Full text published %d %q dialogs, want none", len(s.dialogs), "Full text")
	}
	doc := requireSoleDocument(t, window, s.docs)
	if s.transcript.ID == "" || s.transcript.Bounds.Empty() {
		t.Fatalf("docked Full text hid the %q document", "Transcript")
	}
	tr := s.transcript.Bounds
	if doc.Bounds.Min.X < tr.Max.X {
		t.Fatalf("docked %q document %v must occupy a distinct rectangle right of %q %v", "Review text", doc.Bounds, "Transcript", tr)
	}
	if !fullTextTitle(s, window, doc.Bounds) {
		t.Fatalf("docked Full text has no visible %q title", "Full text")
	}
	requireClose(t, r, s.closes, "", s.transcript.Bounds)
	return doc
}

func requireModalText(t *testing.T, r *guitest.Rig, window image.Rectangle, s fullTextScan) platform.SemanticNode {
	t.Helper()
	if len(s.dialogs) != 1 {
		t.Fatalf("narrow Full text must publish exactly one %q dialog, got %d", "Full text", len(s.dialogs))
	}
	dialog := s.dialogs[0]
	if dialog.Bounds.Empty() || !dialog.Bounds.In(window) {
		t.Fatalf("%q dialog %v is not visible inside %v", "Full text", dialog.Bounds, window)
	}
	doc := requireSoleDocument(t, window, s.docs)
	if !doc.Bounds.In(dialog.Bounds) {
		t.Fatalf("modal %q document %v is not inside dialog %v", "Review text", doc.Bounds, dialog.Bounds)
	}
	snap := r.Access.Tree.Snapshot()
	if !insideNode(snap, doc.ID, dialog.ID) {
		t.Fatalf("%q document is not owned by the %q dialog %v", "Review text", "Full text", dialog.Bounds)
	}
	if s.transcript.ID != "" && !s.transcript.Bounds.Empty() {
		t.Fatalf("modal Full text must cover the background %q document %v", "Transcript", s.transcript.Bounds)
	}
	if !fullTextTitle(s, window, doc.Bounds) {
		t.Fatalf("modal Full text has no visible %q title", "Full text")
	}
	requireClose(t, r, s.closes, dialog.ID, image.Rectangle{})
	return doc
}

func requireSoleDocument(t *testing.T, window image.Rectangle, docs []platform.SemanticNode) platform.SemanticNode {
	t.Helper()
	if len(docs) != 1 {
		t.Fatalf("got %d %q documents, want exactly one", len(docs), "Review text")
	}
	doc := docs[0]
	if !doc.TextSelectable {
		t.Fatalf("%q document is not text-selectable", "Review text")
	}
	if doc.Bounds.Empty() || !doc.Bounds.In(window) {
		t.Fatalf("%q document %v is not visible inside %v", "Review text", doc.Bounds, window)
	}
	return doc
}

func fullTextTitle(s fullTextScan, window image.Rectangle, avoid image.Rectangle) bool {
	return s.paintedTitles.painted(window, avoid)
}

func requireClose(t *testing.T, r *guitest.Rig, closes []platform.SemanticNode, ancestor platform.NodeID, rightOf image.Rectangle) {
	t.Helper()
	window := image.Rectangle{Max: r.Size}
	snap := r.Access.Tree.Snapshot()
	for _, c := range closes {
		if closeOK(c, window, snap, ancestor, rightOf) {
			return
		}
	}
	t.Fatalf("Full text must expose an enabled %q control visible in %v", "Close", window)
}

func closeOK(c platform.SemanticNode, window image.Rectangle, snap *platform.SemanticSnapshot, ancestor platform.NodeID, rightOf image.Rectangle) bool {
	if c.Disabled || c.Bounds.Empty() || !c.Bounds.In(window) {
		return false
	}
	if ancestor != "" && !insideNode(snap, c.ID, ancestor) {
		return false
	}
	if !rightOf.Empty() && c.Bounds.Min.X < rightOf.Max.X {
		return false
	}
	return true
}

func insideNode(snap *platform.SemanticSnapshot, id, ancestor platform.NodeID) bool {
	for depth := 0; id != "" && depth < 64; depth++ {
		if id == ancestor {
			return true
		}
		n, ok := snap.Node(id)
		if !ok {
			return false
		}
		id = n.Parent
	}
	return false
}

func (c Case) Render(t *testing.T, assets guitest.Assets, v Viewport) *image.RGBA {
	t.Helper()
	scene := c.Scene
	scene.Size, scene.TextScale, scene.Theme = v.Size, v.TextScale, v.Theme
	if c.HighContrast {
		scene.Theme = scene.Theme.WithHighContrast()
	}
	rig, err := guitest.New(t, assets, scene)
	if err != nil {
		t.Fatal(err)
	}
	if c.Exercise != nil {
		c.Exercise(t, rig)
	} else if scene.Label == "" {
		t.Fatalf("%s has no observable target", c.Name())
	}
	img, err := rig.Capture()
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Size() != rig.Size || len(rig.Nodes) == 0 {
		t.Fatalf("%s: got %v with %d semantic nodes, want %v with a visible interface", c.Name(), img.Bounds(), len(rig.Nodes), rig.Size)
	}
	return img
}
