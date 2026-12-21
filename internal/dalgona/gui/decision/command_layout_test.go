//go:build gui

package decision

import (
	"bytes"
	"errors"
	"image"
	"strings"
	"testing"

	"gioui.org/gpu/headless"
	"gioui.org/io/key"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestApprovalCommandWrapsRegularBodyCodeAtWordsAndSlashes(t *testing.T) {
	t.Setenv("EGL_PLATFORM", "surfaceless")
	h := newHarness(t)
	ps := paints{shaper: h.shaper, palette: theme.Night.Palette()}
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(500, 300)}}
	style := chrome.TextStyle{Face: platform.CodeFace, Weight: 400, Size: theme.SizeBody, Leading: theme.LeadingCode, Color: ps.palette.Text}
	_, line := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
		return chrome.PaintText(gtx, h.shaper, style, "0123456789")
	})
	left := int(theme.Space1 + theme.Space5)
	gtx.Constraints.Max.X = left + line.Size.X + int(theme.Space5)
	size := h.dock.commandBlock(ps, "install folder/filename", "")(gtx).Size
	got := commandPixels(t, gtx, size)
	gtx.Reset()
	chrome.FillRect(gtx, ps.palette.Tone, image.Rectangle{Max: size})
	call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
		return chrome.PaintText(gtx, h.shaper, style, "install\nfolder/\nfilename")
	})
	chrome.Place(gtx, image.Pt(left, (size.Y-dims.Size.Y)/2), call)
	want := commandPixels(t, gtx, size)
	for y := range size.Y {
		start, end := got.PixOffset(int(theme.Space1), y), got.PixOffset(size.X, y)
		if !bytes.Equal(got.Pix[start:end], want.Pix[start:end]) {
			t.Fatalf("command differs from three regular body-size code lines at pixel row %d", y)
		}
	}
}

func commandPixels(t *testing.T, gtx layout.Context, size image.Point) *image.RGBA {
	t.Helper()
	w, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Release()
	if err := w.Frame(gtx.Ops); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rectangle{Max: size})
	if err := w.Screenshot(img); err != nil {
		t.Fatal(err)
	}
	return img
}

func openCompactNote(t *testing.T) (*harness, scene) {
	h := newHarness(t)
	h.size, h.textScale, h.still = image.Pt(296, 264), 2, true
	req := request("r1", methodCommand, 1, commandParams)
	req.Turn = "u1"
	sc := sceneWith(thread(req))
	h.frame(sc)
	h.click("More actions", semantic.Button)
	h.frame(sc)
	h.press(key.NameEnd)
	h.frame(sc)
	h.click(declineToggleLabel, semantic.Button)
	h.frame(sc)
	h.frame(sc)
	return h, sc
}

func TestCompactDeclineNote(t *testing.T) {
	h, sc := openCompactNote(t)
	h.router.Queue(key.EditEvent{Text: "use dry-run instead"}, key.SelectionEvent{Start: 19, End: 19})
	h.frame(sc)
	b := h.must(declineSubmitLabel, semantic.Button).Desc.Bounds
	body := h.must(detailsLabel, semantic.Unknown).Desc.Bounds
	if b.Empty() || !b.In(body) {
		t.Fatalf("note submit %v outside actions %v", b, body)
	}
	h.click(declineSubmitLabel, semantic.Button)
	h.frame(sc)
	if decisionOf(t, h.onlyAnswer().Result) != "decline" {
		t.Fatal("note did not decline")
	}
	requireDeclineSteer(t, h, "u1", "use dry-run instead")
}

func TestCompactDeclineNoteReflow(t *testing.T) {
	for _, name := range []key.Name{"Y", "A", "N"} {
		t.Run(string(name), func(t *testing.T) {
			h, sc := openCompactNote(t)
			h.ime.insert("use ")
			h.frame(sc)
			h.ime.composition("하")
			h.frame(sc)
			if !h.dock.Composing() {
				t.Fatal("note did not start composition")
			}
			h.size = image.Pt(900, 600)
			h.frame(sc)
			h.frame(sc)
			if !h.dock.Composing() || !h.dock.TextInputFocused(layout.Context{Source: h.router.Source()}) {
				t.Error("reflow interrupted note composition or moved focus")
			}
			h.ime.commitHangul()
			h.frame(sc)
			h.press(name)
			h.frame(sc)
			h.ime.insert(string(name))
			h.frame(sc)
			c := h.dock.cards[h.dock.shownID]
			if got := c.declineNote(); got != "use 한"+string(name) || h.dock.Composing() || !h.router.Source().Focused(c.declineEd.Tag()) || len(h.submitted) != 0 {
				t.Fatalf("note %q, intents %v", got, h.submitted)
			}
		})
	}
}

func TestShrinkingDeclineNoteKeepsCompositionAndShortcutText(t *testing.T) {
	h := newHarness(t)
	h.size, h.still = image.Pt(900, 600), true
	req := request("r1", methodCommand, 1, commandParams)
	req.Turn = "u1"
	sc := sceneWith(thread(req))
	h.frame(sc)
	h.frame(sc)
	h.click(declineToggleLabel, semantic.Button)
	h.frame(sc)
	h.frame(sc)
	h.ime.insert("use ")
	h.frame(sc)
	h.ime.composition("하")
	h.frame(sc)
	if !h.dock.Composing() || !h.dock.TextInputFocused(layout.Context{Source: h.router.Source()}) {
		t.Fatal("wide note did not start composition with focus")
	}

	h.size, h.textScale = image.Pt(296, 264), 2
	h.frame(sc)
	h.frame(sc)
	requireVisibleDeclineInput(t, h, true)
	h.ime.commitHangul()
	h.frame(sc)
	requireVisibleDeclineInput(t, h, false)
	for _, name := range []key.Name{"Y", "A", "N"} {
		h.press(name)
		h.frame(sc)
		h.ime.insert(string(name))
		h.frame(sc)
		requireVisibleDeclineInput(t, h, false)
	}

	h.click(declineSubmitLabel, semantic.Button)
	h.frame(sc)
	if got := h.onlyAnswer(); got.Request != req.Key || decisionOf(t, got.Result) != "decline" {
		t.Fatalf("explicit decline sent %+v", got)
	}
	requireDeclineSteer(t, h, req.Turn, "use 한YAN")
}

func requireDeclineSteer(t *testing.T, h *harness, turn, text string) {
	t.Helper()
	for _, intent := range h.submitted {
		if steer, ok := intent.(state.Steer); ok && steer.Turn == turn && steer.Draft.Text == text {
			return
		}
	}
	t.Fatalf("expected retained note %q for turn %q, got %v", text, turn, h.submitted)
}

func requireVisibleDeclineInput(t *testing.T, h *harness, composing bool) {
	t.Helper()
	if len(h.submitted) != 0 {
		t.Fatalf("editing the note submitted %v", h.submitted)
	}
	if !h.dock.TextInputFocused(layout.Context{Source: h.router.Source()}) || h.dock.Composing() != composing {
		t.Fatalf("expected focused decline note with composing=%v", composing)
	}
	body := h.must(detailsLabel, semantic.Unknown).Desc.Bounds.Intersect(image.Rectangle{Max: h.size})
	for _, n := range h.nodes {
		if n.Desc.Label == "Decline note" && n.Desc.Bounds.Overlaps(body) {
			return
		}
	}
	t.Fatalf("decline note not visible in %v; labels %q", body, h.labels())
}

func TestCompactApprovalDetailsLost(t *testing.T) {
	h := newHarness(t)
	h.size, h.textScale, h.still = image.Pt(296, 264), 2, true
	rv := request("r1", methodCommand, 1, commandParams)
	sc := sceneWith(thread(rv))
	h.frame(sc)
	h.click("More actions", semantic.Button)
	h.frame(sc)
	h.press(key.NameEnd)
	h.frame(sc)
	rv.Params, rv.Actionable = nil, false
	sc = sceneWith(thread(rv))
	h.frame(sc)
	if !h.shows("Decisions stay disabled") {
		t.Errorf("missing loading status: %q", h.labels())
	}
	rv.Err = errors.New("digest mismatch")
	sc = sceneWith(thread(rv))
	h.frame(sc)
	if !h.shows("digest mismatch") {
		t.Errorf("missing failure: %q", h.labels())
	}
	b := h.must("Retry", semantic.Button).Desc.Bounds
	if b.Empty() || !b.In(image.Rectangle{Max: h.size}) {
		t.Fatalf("retry outside card: %v", b)
	}
	h.click("Retry", semantic.Button)
	h.frame(sc)
	h.press("Y")
	h.frame(sc)
	if len(h.submitted) != 1 || h.submitted[0] != (state.RetryDetails{Request: rv.Key}) {
		t.Fatalf("retry submitted %v", h.submitted)
	}
}

func TestCompactApprovalWideRecovery(t *testing.T) {
	h := newHarness(t)
	h.size, h.textScale, h.still = image.Pt(296, 264), 2, true
	sc := sceneWith(thread(request("r1", methodCommand, 1, commandParams)))
	h.frame(sc)
	h.click("More actions", semantic.Button)
	h.frame(sc)
	h.must("Back", semantic.Button)
	h.size = image.Pt(900, 600)
	h.frame(sc)
	h.frame(sc)
	if h.showsExactly("Back") || h.showsExactly("More actions") || len(h.answers()) != 0 {
		t.Fatal("wide layout retained compact navigation or submitted an answer")
	}
	h.must("/work/repo", semantic.Unknown)
	h.click("Accept for thread", semantic.Button)
	h.frame(sc)
	if got := decisionOf(t, h.onlyAnswer().Result); got != "acceptForSession" {
		t.Fatalf("wide grant sent %q", got)
	}
}

func TestCompactApprovalActions(t *testing.T) {
	for label, reply := range map[string]string{"Accept": `{"decision":"accept"}`, "Accept for thread": `{"decision":"acceptForSession"}`, "Decline": `{"decision":"decline"}`, "Cancel and interrupt": `{"decision":"cancel"}`} {
		t.Run(label, func(t *testing.T) { checkCompactAction(t, label, reply) })
	}
}

func checkCompactAction(t *testing.T, label, reply string) {
	h := newHarness(t)
	h.size, h.textScale, h.still = image.Pt(296, 264), 2, true
	sc := sceneWith(thread(request("r1", methodCommand, 1, commandParams)))
	h.frame(sc)
	checkCompactNavigation(t, h, sc)
	h.click("More actions", semantic.Button)
	h.frame(sc)
	viewport := h.must(detailsLabel, semantic.Unknown).Desc.Bounds
	scrollToCompactAction(t, h, sc, label, viewport)
	h.click(label, semantic.Button)
	h.frame(sc)
	if got := string(h.onlyAnswer().Result); got != reply {
		t.Fatalf("sent %s, want %s", got, reply)
	}
	if n, ok := h.node("Decision sent. Waiting for dalgona to resolve the request.", semantic.Unknown); !ok || !n.Desc.Bounds.Overlaps(viewport) {
		t.Errorf("missing sent status: %q", h.labels())
	}
	h.click("Back", semantic.Button)
	h.frame(sc)
	h.click("More actions", semantic.Button)
	h.frame(sc)
	h.press("Y")
	h.frame(sc)
	if got := string(h.onlyAnswer().Result); got != reply {
		t.Fatalf("navigation changed reply to %s", got)
	}
}

func checkCompactNavigation(t *testing.T, h *harness, sc scene) {
	t.Helper()
	body := h.must(detailsLabel, semantic.Unknown).Desc.Bounds
	accept := h.must("Accept", semantic.Button).Desc.Bounds
	more := h.must("More actions", semantic.Button).Desc.Bounds
	t.Logf("details=%v Accept=%v More actions=%v", body, accept, more)
	if body.Dy() < 64 || accept.Min.Y < body.Max.Y || more.Min.Y < accept.Max.Y || more.Max.Y > h.size.Y-4 {
		t.Fatalf("actions do not fit %v", h.size)
	}
	if _, ok := h.node("Accept for thread", semantic.Button); ok {
		t.Fatal("secondary grant exposed behind evidence")
	}
	h.click("More actions", semantic.Button)
	h.frame(sc)
	h.click("Back", semantic.Button)
	h.frame(sc)
	if len(h.answers()) != 0 || h.must("Accept", semantic.Button).Desc.Bounds != accept {
		t.Fatal("navigation changed decision or displaced primary")
	}
}

func scrollToCompactAction(t *testing.T, h *harness, sc scene, label string, viewport image.Rectangle) {
	t.Helper()
	for range 8 {
		if n, ok := h.node(label, semantic.Button); ok && !n.Desc.Bounds.Empty() && n.Desc.Bounds.In(viewport) {
			t.Logf("%s=%v", label, n.Desc.Bounds)
			return
		}
		h.press(key.NameDownArrow)
		h.frame(sc)
	}
	t.Fatalf("%s unreachable in %v", label, viewport)
}

func TestLongCommandKeepsActionsVisibleAndScrollsToWorkspace(t *testing.T) {
	for name, command := range map[string]string{
		"300 characters": strings.Repeat("make test ", 30),
		"40 lines":       strings.Repeat(`make test\n`, 39) + "make build",
	} {
		t.Run(name, func(t *testing.T) { checkCommandLayout(t, command) })
	}
}

func checkCommandLayout(t *testing.T, command string) {
	h := newHarness(t)
	h.still = true
	window := image.Rect(0, 0, 900, 600)
	origin := image.Pt(384, 240)
	h.size = window.Max.Sub(origin).Sub(image.Pt(24, 0))
	params := `{"threadId":"t1","turnId":"u1","itemId":"c1","startedAtMs":1,"command":"` + command + `","cwd":"/work/repo"}`
	sc := sceneWith(thread(request("r1", methodCommand, 1, params)))
	dims := h.frame(sc)
	body := h.must(detailsLabel, semantic.Unknown).Desc.Bounds
	for _, label := range []string{"Accept", "Accept for thread", "Decline", "Cancel and interrupt"} {
		b := h.must(label, semantic.Button).Desc.Bounds
		if b.Empty() || !b.In(image.Rectangle{Max: dims.Size}) || !b.Add(origin).In(window) || b.Min.Y < body.Max.Y {
			t.Fatalf("%s bounds %v outside dock %v or overlapping details %v", label, b, dims.Size, body)
		}
	}
	full := strings.ReplaceAll(command, `\n`, "\n")
	text := h.must(full, semantic.Unknown).Desc.Bounds
	workspace := h.must("/work/repo", semantic.Unknown).Desc.Bounds
	if height := workspace.Min.Y - text.Min.Y; height > 40*int(theme.SizeBody)*2 {
		t.Errorf("command height %d exceeds 40 body rows with double spacing", height)
	}
	h.scrollToWorkspace(sc, body)
}

func (h *harness) scrollToWorkspace(sc scene, body image.Rectangle) {
	h.press(key.NamePageDown)
	h.frame(sc)
	if h.dock.details.Position.Offset <= 0 && h.dock.details.Position.First == 0 {
		h.t.Fatal("Page Down did not advance the details")
	}
	for range 40 {
		y := h.must("/work/repo", semantic.Unknown).Desc.Bounds.Min.Y
		if y >= body.Min.Y && y+int(theme.TargetMin) <= body.Max.Y {
			return
		}
		h.press(key.NameDownArrow)
		h.frame(sc)
	}
	h.t.Fatalf("keyboard scrolling never revealed workspace after command in %v", body)
}
