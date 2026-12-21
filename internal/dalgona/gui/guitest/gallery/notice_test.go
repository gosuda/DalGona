//go:build gui

package gallery

import (
	"image"
	"strings"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases/documents"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestLinkFeedbackStaysOutsideReader(t *testing.T) {
	assets, err := guitest.LoadAssets()
	requireInteraction(t, err)
	for _, c := range documents.Cases() {
		if c.Name() != "document/markdown/activate-link" {
			continue
		}
		c.Scene.TextScale = 2
		c.Scene.Size = image.Pt(1280, 800)
		wide, err := guitest.New(t, assets, c.Scene)
		requireInteraction(t, err)
		c.Exercise(t, wide)
		checkLinkFeedback(t, wide)

		c.Scene.Size = image.Pt(320, 320)
		narrow, err := guitest.New(t, assets, c.Scene)
		requireInteraction(t, err)
		openDetachedGuide(t, narrow)
		reader, status := checkLinkFeedback(t, narrow)
		checkDetachedControls(t, narrow, reader, status)
		return
	}
	t.Fatal("missing document link exercise")
}

func requireInteraction(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func openDetachedGuide(t *testing.T, r *guitest.Rig) {
	t.Helper()
	requireInteraction(t, r.Wait("image: workspace"))
	r.Router.Source().Execute(key.FocusCmd{Tag: r.Transcript.FocusTag()})
	requireInteraction(t, r.Advance(0))
	requireInteraction(t, r.Key(key.NameHome, 0))
	requireInteraction(t, r.Wait("Jump to latest"))
	guide := revealGuide(t, r)
	r.Access.Request(t, guide, platform.ActionActivate)
	requireInteraction(t, r.Wait("Opened "+guide.Description))
}

func revealGuide(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	t.Helper()
	reader := r.Access.Find(t, "Transcript", platform.RoleDocument).Bounds
	at := reader.Min.Add(reader.Size().Div(2))
	step := r.Metric.Dp(unit.Dp(theme.Space2))
	for range 40 {
		guide := r.Access.Find(t, "guide", platform.RoleLink)
		if guide.Bounds.In(reader) && guide.Bounds.Dy() >= r.Metric.Sp(unit.Sp(theme.SizeSmall)) {
			return guide
		}
		requireInteraction(t, r.Input(pointer.Event{
			Kind:     pointer.Scroll,
			Source:   pointer.Mouse,
			Position: f32.Pt(float32(at.X), float32(at.Y)),
			Scroll:   f32.Pt(0, float32(step)),
		}))
		requireInteraction(t, r.Advance(0))
	}
	t.Fatal("could not reveal guide in the detached reader")
	return platform.SemanticNode{}
}

func checkLinkFeedback(t *testing.T, r *guitest.Rig) (image.Rectangle, image.Rectangle) {
	t.Helper()
	reader := r.Access.Find(t, "Transcript", platform.RoleDocument).Bounds
	message, ink := visibleFeedback(t, r)
	if reader.Empty() || ink.Empty() || ink.Overlaps(reader) {
		t.Fatalf("link feedback %v must leave the reader %v clear", ink, reader)
	}
	status := r.Access.Find(t, message, platform.RoleStatus).Bounds
	if status.Empty() || status.Overlaps(reader) || !ink.Overlaps(status) {
		t.Fatalf("status %v does not identify the visible feedback %v outside %v", status, ink, reader)
	}
	return reader, status
}

func visibleFeedback(t *testing.T, r *guitest.Rig) (string, image.Rectangle) {
	t.Helper()
	for _, node := range r.Nodes {
		if strings.HasPrefix(node.Desc.Label, "Opened ") {
			return node.Desc.Label, node.Desc.Bounds.Intersect(image.Rectangle{Max: r.Size})
		}
	}
	t.Fatal("no visible confirmation of the link activation")
	return "", image.Rectangle{}
}

func detachedRegions(t *testing.T, r *guitest.Rig, reader, status image.Rectangle) {
	t.Helper()
	jump := r.Access.Find(t, "Jump to latest", platform.RoleButton).Bounds
	if jump.Empty() || !jump.In(image.Rectangle{Max: r.Size}) || jump.Overlaps(reader) || jump.Overlaps(status) {
		t.Fatalf("Jump %v must be visible and clear of reader %v and status %v", jump, reader, status)
	}
}

func checkDetachedControls(t *testing.T, r *guitest.Rig, reader, status image.Rectangle) {
	t.Helper()
	detachedRegions(t, r, reader, status)
	guide := r.Access.Find(t, "guide", platform.RoleLink)
	if guide.Bounds.Empty() || !guide.Bounds.Overlaps(reader) {
		t.Fatalf("guide %v must overlap the reader %v", guide.Bounds, reader)
	}
	checkFeedbackScroll(t, r, reader, status)
	navigateWithFeedback(t, r)
	requireInteraction(t, r.Click("Jump to latest"))
	requireInteraction(t, r.Until("following the latest message", func() bool {
		return !r.HasLabel("Jump to latest") && r.HasLabel("image: workspace") && r.HasLabel("Find in transcript")
	}))
	requireInteraction(t, r.Key(key.NameEscape, 0))
	requireInteraction(t, r.Advance(0))
	if r.HasLabel("Find in transcript") || !r.Router.Source().Focused(r.Transcript.FocusTag()) {
		t.Fatal("Escape after Jump must close Find and restore the reader's keyboard focus")
	}
}

func navigateWithFeedback(t *testing.T, r *guitest.Rig) {
	t.Helper()
	requireInteraction(t, r.Key("F", key.ModShortcut))
	requireInteraction(t, r.Wait("Find in transcript"))
	requireInteraction(t, r.Input(key.EditEvent{Text: "a"}))
	requireInteraction(t, r.Wait("1/8"))
	checkFindTargets(t, r)
	requireSelectedMatch(t, r, "Layout · 간격", 1)
	requireInteraction(t, r.Click("Next match"))
	requireInteraction(t, r.Wait("2/8"))
	requireSelectedMatch(t, r, "Read the guide and local notes.", 2)
	requireInteraction(t, r.Click("Previous match"))
	requireInteraction(t, r.Wait("1/8"))
	requireSelectedMatch(t, r, "Layout · 간격", 1)
}

func checkFindTargets(t *testing.T, r *guitest.Rig) {
	t.Helper()
	reader := r.Access.Find(t, "Transcript", platform.RoleDocument).Bounds
	bar := image.Rect(0, 0, r.Size.X, reader.Min.Y)
	field := r.Access.Find(t, "Find in transcript", platform.RoleTextField)
	if field.Value != "a" || r.Access.Tree.Snapshot().Focus() != field.ID || field.Bounds.Empty() || !field.Bounds.In(bar) {
		t.Fatalf("Find lost its query, focus or bounds: %q at %v in %v", field.Value, field.Bounds, bar)
	}
	for _, label := range []string{"Previous match", "Next match", "Close find"} {
		bounds := r.Access.Find(t, label, platform.RoleButton).Bounds
		if bounds.Empty() || !bounds.In(bar) || bounds.Overlaps(field.Bounds) {
			t.Fatalf("%s at %v must fit in %v clear of the query %v", label, bounds, bar, field.Bounds)
		}
	}
}

func requireSelectedMatch(t *testing.T, r *guitest.Rig, source string, start int) {
	t.Helper()
	reader := r.Access.Find(t, "Transcript", platform.RoleDocument).Bounds
	message, label := visibleFeedback(t, r)
	status := r.Access.Find(t, message, platform.RoleStatus).Bounds
	if !label.Overlaps(status) || status.Overlaps(reader) {
		t.Fatalf("scrolled feedback %v is not visible in its own region %v beside %v", label, status, reader)
	}
	detachedRegions(t, r, reader, status)
	for _, n := range r.Access.Nodes {
		if n.Value == source && n.Selection.Start == start && n.Selection.End == start+1 && n.Bounds.Overlaps(reader) {
			return
		}
	}
	t.Fatalf("expected visible selection at byte %d of %q", start, source)
}

func checkFeedbackScroll(t *testing.T, r *guitest.Rig, reader, status image.Rectangle) {
	t.Helper()
	type regions struct{ document, feedback string }
	middle := status.Min.Add(status.Size().Div(2))
	text := image.Rect(status.Min.X+status.Dx()/10, status.Min.Y, status.Max.X-status.Dx()/10, status.Max.Y)
	capture := func() regions {
		img, err := r.Capture()
		requireInteraction(t, err)
		return regions{
			document: frameDigest(img.SubImage(reader).(*image.RGBA)),
			feedback: frameDigest(img.SubImage(text).(*image.RGBA)),
		}
	}
	scroll := func(distance int) regions {
		requireInteraction(t, r.Input(pointer.Event{
			Kind:     pointer.Scroll,
			Source:   pointer.Mouse,
			Position: f32.Pt(float32(middle.X), float32(middle.Y)),
			Scroll:   f32.Pt(0, float32(distance)),
		}))
		requireInteraction(t, r.Advance(0))
		return capture()
	}
	before := capture()
	after := scroll(r.Size.Y)
	if before.document != after.document || before.feedback == after.feedback {
		t.Fatal("wheeling over the long confirmation must move only the feedback text")
	}
	if scroll(-r.Size.Y) != before {
		t.Fatal("scrolling back did not restore the original feedback and reader pixels")
	}
	if scroll(r.Size.Y) != after {
		t.Fatal("scrolling the confirmation again moved the reader or changed the visible message")
	}
}
