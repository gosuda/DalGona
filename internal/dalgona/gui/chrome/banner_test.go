//go:build gui

package chrome

import (
	"image"
	"image/color"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestBannerKeepsRecoveryWithTheNotice(t *testing.T) {
	r := newRig(t)
	p := theme.Day.Palette()
	var retry widget.Clickable
	b := Banner{Palette: p, Tone: BannerFailure, Text: "Could not load threads on Lab. Connection interrupted."}
	b.Actions = []layout.Widget{func(gtx layout.Context) layout.Dimensions {
		return TextButton{Click: &retry, Label: "Retry", Kind: ButtonSecondary, Palette: p}.Layout(gtx, r.shaper)
	}}
	for _, width := range []int{900, 320, 900} {
		r.size = image.Pt(width, 400)
		for _, scale := range []float32{1, 2} {
			checkBannerFit(t, r, b, scale)
		}
	}
	for _, tc := range []struct {
		tone BannerTone
		text string
	}{
		{BannerWarning, "Lab connection interrupted. Retry to reconnect to Lab."},
		{BannerOtherThread, "Another thread needs your attention on Lab."},
	} {
		b.Text, b.Tone = tc.text, tc.tone
		r.size = image.Pt(320, 400)
		checkBannerFit(t, r, b, 2)
		r.size = image.Pt(900, 400)
		checkBannerFit(t, r, b, 1)
	}
	b.Text, b.Tone, b.Actions = "Connected to Lab.", BannerStatus, nil
	r.size = image.Pt(900, 400)
	checkBannerFit(t, r, b, 2)
	r.size = image.Pt(320, 400)
	checkBannerFit(t, r, b, 2)
}

func TestBannerTwoActionsFlowAndActivateAt320LargeText(t *testing.T) {
	configureHeadlessTestEnv(t)
	r := newRig(t)
	r.size = image.Pt(320, 400)
	p := theme.Day.Palette()
	retry := TextButton{Click: new(widget.Clickable), Label: "Retry connection", Kind: ButtonSecondary, Palette: p}
	settings := TextButton{Click: new(widget.Clickable), Label: "Open Settings", Kind: ButtonSecondary, Palette: p}
	cause := "Could not load threads on Lab. Connection interrupted."
	b := Banner{Palette: p, Tone: BannerWarning, Text: cause, Actions: []layout.Widget{
		func(gtx layout.Context) layout.Dimensions { return retry.Layout(gtx, r.shaper) },
		func(gtx layout.Context) layout.Dimensions { return settings.Layout(gtx, r.shaper) },
	}}
	var retryClicks, settingsClicks int
	draw := func(gtx layout.Context) layout.Dimensions {
		gtx.Metric.PxPerSp = 2
		if retry.Clicked(gtx) {
			retryClicks++
		}
		if settings.Clicked(gtx) {
			settingsClicks++
		}
		return b.Layout(gtx, r.shaper)
	}
	img, dims := renderBanner(t, r, draw, p.Canvas)
	if dims.Size.X != 320 || dims.Size.Y > 400 {
		t.Fatalf("banner %v at 320dp 2x", dims.Size)
	}
	checkNoInkOutsideBanner(t, img, p.Canvas, dims.Size)
	regions := bannerRegions(t, r, []string{cause, retry.Label, settings.Label}, image.Rectangle{Max: dims.Size})
	checkNoOverlap(t, regions)
	at := pressCenter(regionBox(t, regions, settings.Label))
	r.router.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at})
	r.frame(draw)
	r.router.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: at})
	r.frame(draw)
	r.frame(draw)
	if settingsClicks != 1 || retryClicks != 0 {
		t.Fatalf("second action clicks: settings %d retry %d, want 1 and 0", settingsClicks, retryClicks)
	}
	r.router.Source().Execute(key.FocusCmd{Tag: settings.Click})
	r.frame(draw)
	focusedImg, _ := renderBanner(t, r, draw, p.Canvas)
	settingsBox := regionBox(t, regions, settings.Label)
	ringOffset := int(theme.FocusOffset) + int(theme.FocusWidth)/2
	ringPoint := image.Pt((settingsBox.Min.X+settingsBox.Max.X)/2, settingsBox.Min.Y-ringOffset)
	focused := focusedImg.RGBAAt(ringPoint.X, ringPoint.Y)
	unfocused := img.RGBAAt(ringPoint.X, ringPoint.Y)
	if focused == unfocused {
		t.Fatalf("second action focus ring missing at %v: focused %v matches unfocused %v", ringPoint, focused, unfocused)
	}
}

func TestBannerWideActionInkStaysInsidePaddedArea(t *testing.T) {
	configureHeadlessTestEnv(t)
	r := newRig(t)
	r.size = image.Pt(320, 400)
	p := theme.Day.Palette()
	ink := color.NRGBA{R: 255, G: 0, B: 255, A: 255}
	var wide widget.Clickable
	clicks, calls := 0, 0
	wideAction := func(gtx layout.Context) layout.Dimensions {
		calls++
		size := image.Pt(3*gtx.Constraints.Max.X, 36)
		return wide.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			area := clip.Rect{Max: image.Pt(min(size.X, gtx.Constraints.Max.X), size.Y)}.Push(gtx.Ops)
			semantic.LabelOp("Recover").Add(gtx.Ops)
			area.Pop()
			FillRect(gtx, ink, image.Rectangle{Max: size})
			return layout.Dimensions{Size: size}
		})
	}
	cause := "Could not load threads on Lab. Connection interrupted."
	b := Banner{Palette: p, Tone: BannerFailure, Text: cause, Actions: []layout.Widget{wideAction}}
	draw := func(gtx layout.Context) layout.Dimensions {
		gtx.Metric.PxPerSp = 2
		if wide.Clicked(gtx) {
			clicks++
		}
		return b.Layout(gtx, r.shaper)
	}
	img, dims := renderBanner(t, r, draw, p.Canvas)
	if calls != 1 {
		t.Fatalf("wide action measured %d times, want 1", calls)
	}
	if dims.Size.X != 320 || dims.Size.Y > 400 {
		t.Fatalf("banner %v at 320dp 2x", dims.Size)
	}
	regions := bannerRegions(t, r, []string{cause, "Recover"}, image.Rectangle{Max: dims.Size})
	checkNoOverlap(t, regions)
	inner := image.Rectangle{
		Min: image.Pt(int(theme.Space3), int(theme.Space2)),
		Max: image.Pt(320-int(theme.Space3), dims.Size.Y-int(theme.Space2)),
	}
	painted, found := inkBounds(img, color.RGBA(ink))
	if !found {
		t.Fatal("wide action paint missing")
	}
	if !painted.In(inner) {
		t.Fatalf("wide action ink %v outside padded area %v", painted, inner)
	}
	if painted.Max.X != inner.Max.X {
		t.Fatalf("wide action ink %v did not reach padded edge %v", painted, inner)
	}
	checkNoInkOutsideBanner(t, img, p.Canvas, dims.Size)
	at := f32.Pt(float32(painted.Min.X+40), float32(painted.Min.Y+painted.Max.Y)/2)
	r.router.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at})
	r.frame(draw)
	r.router.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: at})
	r.frame(draw)
	r.frame(draw)
	if clicks != 1 {
		t.Fatalf("clipped wide action clicks %d, want 1", clicks)
	}
}

type bannerRegion struct {
	label string
	box   image.Rectangle
}

func checkBannerFit(t *testing.T, r *testRig, b Banner, scale float32) {
	t.Helper()
	dims, woke := r.frame(func(gtx layout.Context) layout.Dimensions {
		gtx.Metric.PxPerSp = scale
		return b.Layout(gtx, r.shaper)
	})
	if woke || dims.Size.X != r.size.X || dims.Size.Y > r.size.Y {
		t.Fatalf("banner %v in %v at %gx, woke=%t", dims.Size, r.size, scale, woke)
	}
	labels := []string{b.Text}
	for range b.Actions {
		labels = append(labels, "Retry")
	}
	regions := bannerRegions(t, r, labels, image.Rectangle{Max: dims.Size})
	checkNoOverlap(t, regions)
}

func bannerRegions(t *testing.T, r *testRig, labels []string, bounds image.Rectangle) []bannerRegion {
	t.Helper()
	want := make(map[string]int, len(labels))
	for _, label := range labels {
		want[label]++
	}
	var visible []bannerRegion
	for _, node := range r.router.AppendSemantics(nil) {
		if node.Desc.Label == "" {
			continue
		}
		if want[node.Desc.Label] == 0 {
			t.Fatalf("stale or modified notice: %q", node.Desc.Label)
		}
		want[node.Desc.Label]--
		box := node.Desc.Bounds
		if box.Empty() || !box.In(bounds) {
			t.Fatalf("%q outside banner: %v in %v", node.Desc.Label, box, bounds)
		}
		visible = append(visible, bannerRegion{label: node.Desc.Label, box: box})
	}
	for label, missing := range want {
		if missing != 0 {
			t.Fatalf("notice %q missing %d times: %v", label, missing, visible)
		}
	}
	return visible
}

func checkNoOverlap(t *testing.T, regions []bannerRegion) {
	t.Helper()
	for i := range regions {
		for j := i + 1; j < len(regions); j++ {
			if regions[i].box.Overlaps(regions[j].box) {
				t.Fatalf("notice regions overlap: %v and %v", regions[i], regions[j])
			}
		}
	}
}

func regionBox(t *testing.T, regions []bannerRegion, label string) image.Rectangle {
	t.Helper()
	for _, region := range regions {
		if region.label == label {
			return region.box
		}
	}
	t.Fatalf("label %q missing from %v", label, regions)
	return image.Rectangle{}
}

func pressCenter(box image.Rectangle) f32.Point {
	return f32.Pt(float32(box.Min.X+box.Max.X)/2, float32(box.Min.Y+box.Max.Y)/2)
}

func renderBanner(t *testing.T, r *testRig, draw layout.Widget, canvas color.NRGBA) (*image.RGBA, layout.Dimensions) {
	t.Helper()
	win := image.Pt(r.size.X+16, r.size.Y)
	ops := new(op.Ops)
	gtx := layout.Context{
		Ops:         ops,
		Now:         r.now,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Constraints{Max: win},
		Source:      r.router.Source(),
	}
	FillRect(gtx, canvas, image.Rectangle{Max: win})
	child := gtx
	child.Constraints = layout.Constraints{Max: r.size}
	dims := draw(child)
	r.router.Frame(ops)
	return renderHeadless(t, win, ops), dims
}

func checkNoInkOutsideBanner(t *testing.T, img *image.RGBA, canvas color.NRGBA, size image.Point) {
	t.Helper()
	want := color.RGBAModel.Convert(canvas).(color.RGBA)
	for y := range img.Bounds().Dy() {
		for x := range img.Bounds().Dx() {
			if x < size.X && y < size.Y {
				continue
			}
			if got := img.RGBAAt(x, y); got != want {
				t.Fatalf("ink outside banner at %v: %v, want canvas %v, banner %v", image.Pt(x, y), got, want, size)
			}
		}
	}
}

func inkBounds(img *image.RGBA, ink color.RGBA) (image.Rectangle, bool) {
	bounds := image.Rectangle{}
	found := false
	for y := range img.Bounds().Dy() {
		for x := range img.Bounds().Dx() {
			if img.RGBAAt(x, y) != ink {
				continue
			}
			pt := image.Pt(x, y)
			rect := image.Rectangle{Min: pt, Max: pt.Add(image.Pt(1, 1))}
			if found {
				bounds = bounds.Union(rect)
			} else {
				bounds, found = rect, true
			}
		}
	}
	return bounds, found
}
