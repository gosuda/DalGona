//go:build gui

package guitest_test

import (
	"context"
	"crypto/sha256"
	"encoding/json/jsontext"
	"image"
	"image/color"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/op/clip"
	"gioui.org/op/paint"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases/compose"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/record"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestMinimumWindowShowsDistinctComposerStates(t *testing.T) {
	assets, err := guitest.LoadAssets()
	require(t, err)
	all := slices.Concat(compose.Cases(), chrome.Cases())
	for _, palette := range []struct {
		name string
		mode theme.Name
	}{{"day", theme.Day}, {"night", theme.Night}} {
		colors := palette.mode.Palette()
		completionInk := renderedCompletionInk(t, colors)
		seen := make(map[[sha256.Size]byte]string)
		for _, name := range []string{"composer/empty/first-paint", "composer/draft/typed", "composer/completion/opened", "completion/files/opened", "notices/failed/interrupt"} {
			t.Run(palette.name+"/"+name, func(t *testing.T) {
				c := sceneCase(t, all, name)
				if name == "composer/draft/typed" {
					c.Scene.Setup = sceneCase(t, all, "composer/busy/send").Scene.Setup
				}
				c.Scene.Size, c.Scene.TextScale, c.Scene.Theme = image.Pt(320, 320), 2, palette.mode
				r, err := guitest.New(t, assets, c.Scene)
				require(t, err)
				exerciseMinimumComposer(t, r, c)
				img, err := r.Capture()
				require(t, err)
				digest := sha256.Sum256(img.Pix)
				if prior, ok := seen[digest]; ok {
					t.Fatalf("%s painted the same window as %s", name, prior)
				}
				seen[digest] = name
				paintedComposer{img, colors, completionInk}.check(t, r, name)
			})
		}
	}
}

func exerciseMinimumComposer(t *testing.T, r *guitest.Rig, c cases.Case) {
	t.Helper()
	if c.Name() == "composer/completion/opened" || c.Name() == "completion/files/opened" {
		sceneCase(t, compose.Cases(), "composer/empty/first-paint").Exercise(t, r)
		r.Router.Source().Execute(key.FocusCmd{Tag: r.Composer.FocusTag()})
		require(t, r.Advance(0))
		before := r.Access.Find(t, "Message", platform.RoleTextField).Bounds
		c.Exercise(t, r)
		checkPopupPlacement(t, r, before)
		return
	}
	c.Exercise(t, r)
	if c.Name() == "composer/draft/typed" {
		require(t, r.Key(key.NameRightArrow, 0))
		require(t, r.Advance(100*time.Millisecond))
	}
}

func renderedCompletionInk(t *testing.T, palette theme.Palette) color.NRGBA {
	t.Helper()
	if palette.Text.A != 0xff {
		t.Fatalf("completion text alpha = %d, want 255", palette.Text.A)
	}
	r := record.New(t, image.Pt(8, 4), 1, 2)
	gtx := r.Begin()
	paint.Fill(gtx.Ops, palette.Tone)
	paint.FillShape(gtx.Ops, palette.Text, clip.Rect(image.Rect(0, 0, 4, 4)).Op())
	r.End()
	img, err := r.Capture()
	require(t, err)
	ink, tone := img.RGBAAt(2, 2), img.RGBAAt(6, 2)
	if ink.A != 0xff || tone.A != 0xff || record.BorderColorMatches(tone, color.NRGBA(ink)) {
		t.Fatalf("invalid completion reference: text %v on tone %v", ink, tone)
	}
	return color.NRGBA(ink)
}

type paintedComposer struct {
	img           *image.RGBA
	palette       theme.Palette
	completionInk color.NRGBA
}

func (p paintedComposer) check(t *testing.T, r *guitest.Rig, name string) {
	t.Helper()
	if name == "notices/failed/interrupt" {
		checkNoticeCausePainted(t, r, p.img, p.palette)
		visibleComposerAction(t, r, "Dismiss")
		require(t, r.Click("Dismiss"))
		require(t, r.Until("dismissed notice and restored draft focus", func() bool {
			return !r.HasLabel("Dismiss") && r.Router.Source().Focused(r.Composer.FocusTag())
		}))
		return
	}
	visibleComposerAction(t, r, "Send")
	field := r.Access.Find(t, "Message", platform.RoleTextField)
	switch name {
	case "composer/empty/first-paint":
		requireComposerInk(t, p.img, field.Bounds, p.palette.Dim)
	case "composer/draft/typed":
		p.send(t, r, field)
	case "composer/completion/opened":
		p.checkSelectedCompletion(t, r, "/model")
		require(t, r.Click("/model"))
		require(t, r.Wait("Models"))
		r.Access.Find(t, "Choose a model", platform.RoleDialog)
	case "completion/files/opened":
		checkFilePopupRows(t, r)
		p.checkSelectedCompletion(t, r, "chrome.go")
		require(t, r.Click("chrome.go"))
		key := state.DraftKey{Endpoint: guitest.EndpointID, Window: guitest.WindowID, Thread: guitest.ThreadID}
		require(t, r.Until("pointer-selected file inserted", func() bool {
			return r.View.Draft(key).Text == "Check @ui/chrome.go "
		}))
		if _, open := r.Button("chrome.go"); open || len(r.View.Mutations()) != 0 {
			t.Fatalf("pointer-selected file left popup open=%v or mutations %+v: draft %q", open, r.View.Mutations(), r.View.Draft(key).Text)
		}
	}
}

func checkNoticeCausePainted(t *testing.T, r *guitest.Rig, img *image.RGBA, palette theme.Palette) {
	t.Helper()
	ops := r.View.Mutations()
	if len(ops) != 1 || ops[0].Err == nil {
		t.Fatalf("expected one failed interrupt, got %+v", ops)
	}
	cause := "Interrupt failed: " + ops[0].Err.Error()
	text := labeledArea(t, r, cause)
	if !text.In(labeledArea(t, r, "Composer dock")) || !text.In(img.Bounds()) {
		t.Fatalf("failure cause %q is clipped at %v", cause, text)
	}
	if ink := inkCount(img, text.Inset(int(theme.Space2)), palette.FailedText); ink < text.Dy() {
		t.Fatalf("failure cause %q painted only %d failure pixels inside %v", cause, ink, text)
	}
}

func labeledArea(t *testing.T, r *guitest.Rig, text string) image.Rectangle {
	t.Helper()
	for _, node := range r.Nodes {
		if node.Desc.Label == text && !node.Desc.Bounds.Empty() {
			return node.Desc.Bounds
		}
	}
	t.Fatalf("no visible area for %q", text)
	return image.Rectangle{}
}

func (p paintedComposer) send(t *testing.T, r *guitest.Rig, field platform.SemanticNode) {
	t.Helper()
	selection := r.Router.EditorState().Selection
	caret := selection.Transform.Transform(selection.Pos).Round()
	if !caret.In(field.Bounds) || field.ID != r.Access.Tree.Snapshot().Focus() {
		t.Fatalf("typed caret %v outside focused Message field %v", caret, field.Bounds)
	}
	stroke := image.Rect(caret.X, field.Bounds.Min.Y, caret.X+1, field.Bounds.Max.Y)
	if rows := inkCount(p.img, stroke, p.palette.Text); rows < field.Bounds.Dy()/2 {
		t.Fatalf("painted caret column %d has only %d text rows in %v", caret.X, rows, field.Bounds)
	}
	glyphs := field.Bounds
	glyphs.Max.X = caret.X - int(theme.FocusWidth)
	if count := inkCount(p.img, glyphs, p.palette.Text); count < field.Bounds.Dy() {
		t.Fatalf("glyph ink outside the caret strip is only %d pixels in %v", count, glyphs)
	}
	require(t, r.Click("Send"))
	require(t, r.Until("sent text and running turn", func() bool {
		v, ok := r.View.Thread(state.ThreadKey{Endpoint: guitest.EndpointID, Thread: guitest.ThreadID})
		return ok && v.ActiveTurn != "" && r.HasLabel("Interrupt") && len(r.View.Mutations()) == 0
	}))
	if sent := r.Access.Find(t, "Message", platform.RoleTextField); sent.Value != "" {
		t.Fatalf("Send left %q in the editor", sent.Value)
	}
}

func checkPopupPlacement(t *testing.T, r *guitest.Rig, before image.Rectangle) {
	t.Helper()
	field := r.Access.Find(t, "Message", platform.RoleTextField)
	if field.Bounds != before {
		t.Fatalf("popup moved the editor from %v to %v", before, field.Bounds)
	}
	card := r.Access.Find(t, "Composer", platform.RoleDocument)
	for _, n := range r.Access.Nodes {
		if n.Role == platform.RoleButton && strings.HasPrefix(n.Name, "/") && n.Bounds.Max.Y > card.Bounds.Min.Y {
			t.Fatalf("popup row %q %v overlaps the Composer card %v", n.Name, n.Bounds, card.Bounds)
		}
	}
}

func checkFilePopupRows(t *testing.T, r *guitest.Rig) {
	t.Helper()
	field := r.Access.Find(t, "Message", platform.RoleTextField)
	card := r.Access.Find(t, "Composer", platform.RoleDocument)
	for _, name := range []string{"chrome.go", "chrome_test.go"} {
		row := r.Access.Find(t, name, platform.RoleButton)
		hit, ok := r.Button(name)
		if row.Bounds.Empty() || row.Disabled || !ok || !row.Bounds.In(hit.Desc.Bounds) || row.Bounds.Max.Y > card.Bounds.Min.Y || row.Bounds.Max.Y > field.Bounds.Min.Y {
			t.Fatalf("file row %q not actionable above Message %v and Composer card %v: accessible %v, Gio hit %v (ok=%v, disabled=%v)", name, field.Bounds, card.Bounds, row.Bounds, hit.Desc.Bounds, ok, row.Disabled)
		}
	}
}

func (p paintedComposer) checkSelectedCompletion(t *testing.T, r *guitest.Rig, name string) {
	t.Helper()
	choice := r.Access.Find(t, name, platform.RoleButton)
	field := r.Access.Find(t, "Message", platform.RoleTextField)
	card := r.Access.Find(t, "Composer", platform.RoleDocument)
	hit, ok := r.Button(choice.Name)
	area := hit.Desc.Bounds
	if !ok || !area.In(p.img.Bounds()) || area.Max.Y > field.Bounds.Min.Y || area.Max.Y > card.Bounds.Min.Y || !choice.Selected || choice.Disabled {
		t.Fatalf("selected completion %v not actionable above Message %v and Composer card %v", area, field.Bounds, card.Bounds)
	}
	p.checkCompletionFace(t, area, choice.Bounds)
}

func (p paintedComposer) checkCompletionFace(t *testing.T, hit, face image.Rectangle) {
	t.Helper()
	if !face.In(hit) || face.Min.Y != hit.Min.Y || face.Max.Y != hit.Max.Y || min(face.Dx(), face.Dy()) < int(theme.TargetMin) || face.Dy() <= 2*int(theme.RadiusCard) {
		t.Fatalf("completion face %v is clipped inside pointer target %v", face, hit)
	}
	barX := face.Min.X + int(theme.SelectionBarWidth)/2
	for y := face.Min.Y + int(theme.RadiusCard); y < face.Max.Y-int(theme.RadiusCard); y++ {
		if got := p.img.RGBAAt(barX, y); !record.BorderColorMatches(got, p.completionInk) {
			t.Fatalf("selection bar missing at (%d,%d) in the accessible row %v: got %v, want %v", barX, y, face, got, p.completionInk)
		}
	}
	requireComposerInk(t, p.img, face.Inset(int(theme.Space1)), p.completionInk)
}

func visibleComposerAction(t *testing.T, r *guitest.Rig, name string) platform.SemanticNode {
	t.Helper()
	n := r.Access.Find(t, name, platform.RoleButton)
	button, ok := r.Button(name)
	if !ok || n.Disabled || n.Bounds != button.Desc.Bounds || !n.Bounds.In(image.Rectangle{Max: r.Size}) || min(n.Bounds.Dx(), n.Bounds.Dy()) < int(theme.TargetMin) {
		t.Fatalf("%q is not fully actionable: native %v, Gio %v, window %v", name, n.Bounds, button.Desc.Bounds, r.Size)
	}
	return n
}

func requireComposerInk(t *testing.T, img *image.RGBA, bounds image.Rectangle, ink color.NRGBA) {
	t.Helper()
	if inkCount(img, bounds, ink) == 0 {
		t.Fatalf("no text ink %v in %v", ink, bounds)
	}
}

func inkCount(img *image.RGBA, bounds image.Rectangle, ink color.NRGBA) int {
	count := 0
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			if record.BorderColorMatches(img.RGBAAt(x, y), ink) {
				count++
			}
		}
	}
	return count
}

func TestMinimumWindowEditsTheChosenFollowUp(t *testing.T) {
	assets, err := guitest.LoadAssets()
	require(t, err)
	for _, trial := range []struct {
		scene string
		index int
	}{
		{"queue/queued/alt-enter", 0},
		{"queue/queued/alt-enter", 1},
		{"queue/correction/remove-first", 0},
	} {
		c := sceneCase(t, compose.Cases(), trial.scene)
		c.Scene.Size, c.Scene.TextScale = image.Pt(320, 320), 2
		for _, mode := range []theme.Name{theme.Day, theme.Night} {
			c.Scene.Theme = mode
			r, err := guitest.New(t, assets, c.Scene)
			require(t, err)
			c.Exercise(t, r)
			editQueuedDraft(t, r, trial.index)
		}
	}
}

func editQueuedDraft(t *testing.T, r *guitest.Rig, at int) {
	t.Helper()
	k := state.DraftKey{Endpoint: guitest.EndpointID, Window: guitest.WindowID, Thread: guitest.ThreadID}
	thread := state.ThreadKey{Endpoint: k.Endpoint, Thread: k.Thread}
	before, ok := r.View.Thread(thread)
	if !ok || before.ActiveTurn == "" {
		t.Fatal("expected a running turn before editing")
	}
	items := r.View.FollowUps(k)
	chosen := items[at]
	line, _, _ := strings.Cut(chosen.Text, "\n")
	clickQueueEdit(t, r, line)
	require(t, r.Until("chosen follow-up restored", func() bool {
		return r.View.Draft(k).Text == chosen.Text && len(r.View.FollowUps(k)) == len(items)-1
	}))
	rest := r.View.FollowUps(k)
	if !slices.EqualFunc(rest[:at], items[:at], sameFollowUp) || !slices.EqualFunc(rest[at:], items[at+1:], sameFollowUp) {
		t.Fatal("editing one follow-up changed the remaining queue")
	}
	if after, ok := r.View.Thread(thread); !ok || after.ActiveTurn != before.ActiveTurn || len(r.View.Mutations()) != 0 {
		t.Fatal("editing a follow-up changed or submitted to the running turn")
	}
	requireRestoredDraft(t, r, chosen.Text)
}

func requireRestoredDraft(t *testing.T, r *guitest.Rig, text string) {
	t.Helper()
	field := r.Access.Find(t, "Message", platform.RoleTextField)
	if field.Value != text || field.Bounds.Empty() || r.Access.Tree.Snapshot().Focus() != field.ID {
		t.Fatal("Edit did not restore the complete draft to the focused editor")
	}
}

func clickQueueEdit(t *testing.T, r *guitest.Rig, line string) {
	t.Helper()
	node := queuedEdit(t, r, line)
	r.Access.Request(t, node, platform.ActionFocus)
	require(t, r.Advance(0))
	require(t, r.Advance(0))
	snapshot := r.Access.Tree.Snapshot()
	focused, ok := snapshot.Node(node.ID)
	if !ok || snapshot.Focus() != node.ID || focused.Disabled || focused.Description != line {
		t.Fatalf("Edit did not focus the requested follow-up %q", line)
	}
	if !wholeEdit(r, focused.Bounds, queuedViewport(t, r)) {
		t.Fatalf("Edit %q is clipped or does not match the pointer target: %v", line, focused.Bounds)
	}
	at := f32.Pt(float32(focused.Bounds.Min.X+focused.Bounds.Max.X)/2, float32(focused.Bounds.Min.Y+focused.Bounds.Max.Y)/2)
	require(t, r.Input(
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: at},
	))
}

func wholeEdit(r *guitest.Rig, bounds, viewport image.Rectangle) bool {
	if !bounds.In(viewport) || min(bounds.Dx(), bounds.Dy()) < int(theme.TargetMin) {
		return false
	}
	for _, n := range r.Nodes {
		if n.Desc.Label == "Edit" && n.Desc.Bounds == bounds && !n.Desc.Disabled {
			return true
		}
	}
	return false
}

func queuedViewport(t *testing.T, r *guitest.Rig) image.Rectangle {
	t.Helper()
	return labeledArea(t, r, "Queued follow-ups").Intersect(labeledArea(t, r, "Composer dock")).Intersect(image.Rectangle{Max: r.Size})
}

func queuedEdit(t *testing.T, r *guitest.Rig, description string) platform.SemanticNode {
	t.Helper()
	for _, node := range r.Access.Nodes {
		if node.Role == platform.RoleButton && node.Name == "Edit" && node.Description == description {
			return node
		}
	}
	t.Fatalf("no Edit action for %q", description)
	return platform.SemanticNode{}
}

func sameFollowUp(a, b state.FollowUp) bool {
	return a.ID == b.ID && a.Text == b.Text
}

func TestMinimumWindowShowsModelVersionDuringCompletion(t *testing.T) {
	assets, err := guitest.LoadAssets()
	require(t, err)
	for _, mode := range []theme.Name{theme.Day, theme.Night} {
		a, left := captureModel(t, assets, mode, "claude-sonnet-4")
		b, right := captureModel(t, assets, mode, "claude-sonnet-7")
		other, otherBounds := captureModel(t, assets, mode, "claude-opus-4")
		if !distinctModelInk(a, other, modelBand(left, otherBounds, 0.30, 0.62)) {
			t.Fatalf("model families sonnet and opus look identical in the family band during completion")
		}
		if !distinctModelInk(a, b, modelBand(left, right, 0.78, 0.98)) {
			t.Fatalf("model versions 4 and 7 look identical in the version band during completion")
		}
	}
}

func captureModel(t *testing.T, assets guitest.Assets, mode theme.Name, id string) (*image.RGBA, image.Rectangle) {
	t.Helper()
	c := sceneCase(t, compose.Cases(), "composer/completion/opened")
	c.Scene.Size, c.Scene.TextScale, c.Scene.Theme = image.Pt(320, 320), 2, mode
	setup := c.Scene.Setup
	c.Scene.Setup = func(f *guitest.Fixture) error {
		f.Threads[0].Model = id
		f.Handlers["model/list"] = func(context.Context, jsontext.Value) (any, error) {
			return rpc.ModelListResponse{Data: []rpc.Model{{ID: id, Model: id, DisplayName: id, InputModalities: []string{"text"}}}}, nil
		}
		return setup(f)
	}
	r, err := guitest.New(t, assets, c.Scene)
	require(t, err)
	c.Exercise(t, r)
	pill := visibleComposerAction(t, r, "Model: "+id)
	img, err := r.Capture()
	require(t, err)
	return img, pill.Bounds
}

func distinctModelInk(a, b *image.RGBA, area image.Rectangle) bool {
	for y := area.Min.Y; y < area.Max.Y; y++ {
		for x := area.Min.X; x < area.Max.X; x++ {
			if a.RGBAAt(x, y) != b.RGBAAt(x, y) {
				return true
			}
		}
	}
	return false
}

func modelBand(a, b image.Rectangle, lo, hi float64) image.Rectangle {
	area := a.Intersect(b)
	x0 := area.Min.X + int(float64(area.Dx())*lo)
	x1 := area.Min.X + int(float64(area.Dx())*hi)
	y0 := area.Min.Y + int(theme.Space1)
	y1 := area.Max.Y - int(theme.Space1)
	return image.Rect(x0, y0, x1, y1)
}

func TestMinimumWindowKeepsCompletionToolsReachable(t *testing.T) {
	assets, err := guitest.LoadAssets()
	require(t, err)
	c := sceneCase(t, compose.Cases(), "composer/completion/opened")
	c.Scene.Size, c.Scene.TextScale = image.Pt(320, 320), 2
	for _, mode := range []theme.Name{theme.Day, theme.Night} {
		c.Scene.Theme = mode
		r, err := guitest.New(t, assets, c.Scene)
		require(t, err)
		c.Exercise(t, r)
		send := visibleComposerAction(t, r, "Send")
		for _, name := range []string{"Approval: Ask", "Model: claude-sonnet-4"} {
			r.Access.Request(t, r.Access.Find(t, name, platform.RoleButton), platform.ActionFocus)
			require(t, r.Advance(0))
			require(t, r.Advance(0))
			pill := visibleComposerAction(t, r, name)
			if pill.ID != r.Access.Tree.Snapshot().Focus() || pill.Bounds.Overlaps(send.Bounds) {
				t.Fatalf("%s not reachable beside Send: %v, %v", name, pill.Bounds, send.Bounds)
			}
			if next := visibleComposerAction(t, r, "Send"); next.Bounds != send.Bounds {
				t.Fatalf("focusing %s moved Send from %v to %v", name, send.Bounds, next.Bounds)
			}
			if !r.Access.Find(t, "/model", platform.RoleButton).Selected {
				t.Fatalf("focusing %s lost the selected completion", name)
			}
		}
	}
}
