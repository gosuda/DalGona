//go:build gui

package transcript

import (
	"image"
	"strings"
	"testing"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type proseMeasureCase struct {
	name        string
	marker      string
	minWidestEm float32
}

func userAgentTurn(userText, agentText string) func(d *daemon) []rpc.HistoryTurn {
	return func(d *daemon) []rpc.HistoryTurn {
		return []rpc.HistoryTurn{frozenTurn("u1", rpc.StatusCompleted,
			d.header("i1", rpc.KindUser, nil, fieldData{name: "text", data: userText}),
			d.header("i2", rpc.KindAgent, nil, fieldData{name: "text", data: agentText}),
		)}
	}
}

func settleAtDoubleSize(h *harness) {
	h.metric = unit.Metric{PxPerDp: 2, PxPerSp: 2}
	h.size = image.Pt(2560, 1600)
	h.settle()
}

func laidCodeRow(t *testing.T, h *harness, marker string) placed {
	t.Helper()
	pl := h.placedText(marker)
	if pl.scroll == nil {
		t.Fatalf("row containing %q is not a code row", marker)
	}
	return pl
}

func laidTableRow(t *testing.T, h *harness) placed {
	t.Helper()
	p := h.tr.panes[h.key]
	for _, cand := range p.placed {
		if cand.layout == nil || cand.row.doc == nil {
			continue
		}
		if cand.ref.Block < 0 {
			continue
		}
		if cand.row.doc.Block(cand.ref.Block).Kind == document.KindTable {
			return cand
		}
	}
	t.Fatalf("no laid table row among %d placed rows", len(p.placed))
	return placed{}
}

func naturalLineMeasure(t *testing.T, h *harness, pl placed) (float32, int) {
	t.Helper()
	gtx := layout.Context{
		Ops:         new(op.Ops),
		Metric:      h.metric,
		Constraints: layout.Exact(image.Pt(1<<20, 4096)),
	}
	rl := document.ShapeRow(gtx, h.shaper, pl.row.doc.Block(pl.ref.Block), pl.ref.Row, typography())
	widest, clusters := float32(0), 0
	for _, ln := range rl.Lines {
		widest = max(widest, ln.Width)
		clusters = max(clusters, ln.Clusters.Len())
	}
	return widest, clusters
}

func rowEmPx(h *harness, pl placed) float32 {
	block := pl.row.doc.Block(pl.ref.Block)
	headings := [6]unit.Sp{unit.Sp(theme.SizeHeading), unit.Sp((theme.SizeHeading + theme.InputTextSize) / 2), unit.Sp(theme.InputTextSize), unit.Sp(theme.SizeBody), unit.Sp(theme.SizeBody), unit.Sp(theme.SizeBody)}
	size := unit.Sp(theme.SizeBody)
	if block.Kind == document.KindHeading && block.Level >= 1 && block.Level <= len(headings) {
		size = headings[block.Level-1]
	}
	return float32(size) * h.metric.PxPerSp
}

func sameWidth(h *harness, a, b float32) bool {
	return absf(a-b) <= max(4*h.metric.PxPerSp, 1)
}

func widestCappedLine(t *testing.T, tc proseMeasureCase, pl placed, em float32) float32 {
	t.Helper()
	widest := float32(0)
	for i, ln := range pl.layout.Lines {
		if got := ln.Clusters.Len(); got > 75 {
			t.Fatalf("%s line %d has %d clusters, want at most 75", tc.name, i, got)
		}
		if ln.Width > 40*em {
			t.Fatalf("%s line %d is %.0fpx wide, want within 40em (%.0fpx)", tc.name, i, ln.Width, 40*em)
		}
		widest = max(widest, ln.Width)
	}
	return widest
}

func requireCappedProse(t *testing.T, h *harness, tc proseMeasureCase) {
	t.Helper()
	pl := h.placedText(tc.marker)
	em := rowEmPx(h, pl)
	naturalWidth, naturalClusters := naturalLineMeasure(t, h, pl)
	if naturalClusters <= 75 || naturalWidth <= 40*em {
		t.Fatalf("%s premise: unwrapped line is %d clusters / %.0fpx, want over both caps", tc.name, naturalClusters, naturalWidth)
	}
	if len(pl.layout.Lines) < 2 {
		t.Fatalf("%s laid out on one line, want capped wrapping", tc.name)
	}
	if widest := widestCappedLine(t, tc, pl, em); widest+1 < tc.minWidestEm*em {
		t.Fatalf("%s widest laid line is %.0fpx, want at least %.0fem (%.0fpx)", tc.name, widest, tc.minWidestEm, tc.minWidestEm*em)
	}
}

func requirePreservedWrappedCopy(t *testing.T, h *harness, tc proseMeasureCase, endMarker string) {
	t.Helper()
	pl := h.placedText(tc.marker)
	_, naturalClusters := naturalLineMeasure(t, h, pl)
	laidClusters := 0
	for _, ln := range pl.layout.Lines {
		laidClusters += ln.Clusters.Len()
	}
	if laidClusters != naturalClusters {
		t.Fatalf("%s laid cluster total is %d, want natural %d so wrapped copy is preserved", tc.name, laidClusters, naturalClusters)
	}
	if h.placedText(endMarker).ref != pl.ref {
		t.Fatalf("%s end marker %q is not on the same row ref as %q", tc.name, endMarker, tc.marker)
	}
}

func requireFittingLinePreserved(t *testing.T, h *harness, pl placed) {
	t.Helper()
	em := rowEmPx(h, pl)
	naturalWidth, naturalClusters := naturalLineMeasure(t, h, pl)
	if naturalClusters > 75 || naturalWidth > 40*em {
		t.Fatalf("premise: unwrapped line is %d clusters / %.0fpx, want within both caps", naturalClusters, naturalWidth)
	}
	if len(pl.layout.Lines) != 1 {
		t.Fatalf("fitting prose wrapped into %d lines at 900, want the single preserved line", len(pl.layout.Lines))
	}
	if got := pl.layout.Lines[0].Width; !sameWidth(h, got, naturalWidth) {
		t.Fatalf("fitting line width is %.0fpx, want natural %.0fpx", got, naturalWidth)
	}
}

func requireWideTable(t *testing.T, h *harness, pl placed) {
	t.Helper()
	em := rowEmPx(h, pl)
	naturalWidth, _ := naturalLineMeasure(t, h, pl)
	if naturalWidth <= 41*em {
		t.Fatalf("premise: unwrapped table is %.0fpx wide, want wider than the prose cap %.0fpx", naturalWidth, 41*em)
	}
	if pl.layout.Width <= 41*em || !sameWidth(h, pl.layout.Width, naturalWidth) {
		t.Fatalf("laid table width is %.0fpx, want natural wide %.0fpx", pl.layout.Width, naturalWidth)
	}
}

func requireUnwrappedCode(t *testing.T, h *harness, pl placed) {
	t.Helper()
	em := rowEmPx(h, pl)
	naturalWidth, _ := naturalLineMeasure(t, h, pl)
	if len(pl.layout.Lines) != 1 {
		t.Fatalf("code line wrapped into %d lines, want one unwrapped line", len(pl.layout.Lines))
	}
	if pl.layout.Width <= 41*em || !sameWidth(h, pl.layout.Width, naturalWidth) {
		t.Fatalf("code line extent is %.0fpx, want the unwrapped natural %.0fpx wider than the prose cap", pl.layout.Width, naturalWidth)
	}
	if pl.scroll.maxWidth <= float32(pl.scroll.viewWidth) {
		t.Fatalf("code did not record horizontal overflow: max %.0fpx within view %dpx", pl.scroll.maxWidth, pl.scroll.viewWidth)
	}
	if float32(pl.clipWidth) <= 41*em || pl.clipWidth >= h.size.X {
		t.Fatalf("code usable width is %dpx, want wider than the prose cap %.0fpx and narrower than the %dpx window", pl.clipWidth, 41*em, h.size.X)
	}
	if pl.clipWidth != pl.scroll.viewWidth {
		t.Fatalf("code clip width is %dpx, want the measured usable view width %dpx", pl.clipWidth, pl.scroll.viewWidth)
	}
}

func TestProseReadingMeasureCapsLinesAt1280(t *testing.T) {
	latin := strings.Repeat("The reading measure keeps long prose lines comfortably within the approved cap while the transcript scrolls. ", 3)
	cjk := strings.Repeat("世", 180)
	cases := []proseMeasureCase{
		{"latin prose", "reading measure keeps", 28},
		{"wide glyph prose", "世世", 28},
	}
	withTranscript(t, userAgentTurn("build it", latin+"\n\n"+cjk), func(t *testing.T, h *harness) {
		h.size = image.Pt(1280, 800)
		h.settle()
		for _, tc := range cases {
			requireCappedProse(t, h, tc)
		}
		settleAtDoubleSize(h)
		for _, tc := range cases {
			requireCappedProse(t, h, tc)
		}
	})
}

func TestProseReadingMeasurePreservesFittingLineAt900(t *testing.T) {
	text := strings.Repeat("measured prose stays put ", 2) + "measured prose stays put."
	withTranscript(t, userAgentTurn("build it", text), func(t *testing.T, h *harness) {
		h.size = image.Pt(900, 600)
		h.settle()
		requireFittingLinePreserved(t, h, h.placedText("measured prose stays put"))
	})
}

func TestProseReadingMeasureCapsHeadingListAndNoticeAt1280(t *testing.T) {
	tail := strings.Repeat("mmmm wwww ", 10) + strings.Repeat("i ", 70)
	cases := []proseMeasureCase{
		{"notice prose", "noticehead", 18},
		{"heading prose", "headinghead", 18},
		{"list prose", "listitem", 18},
	}
	agent := "# headinghead " + tail + "\n\n- listitem " + tail
	withTranscript(t, userAgentTurn("noticehead "+tail, agent), func(t *testing.T, h *harness) {
		h.size = image.Pt(1280, 800)
		h.settle()
		for _, tc := range cases {
			requireCappedProse(t, h, tc)
		}
		settleAtDoubleSize(h)
		for _, tc := range cases {
			requireCappedProse(t, h, tc)
		}
	})
}

func TestProseReadingMeasureCapsLowerHeadingsAtTheirOwnMeasureAt1280(t *testing.T) {
	tail := strings.Repeat("mmmm wwww ", 16)
	cases := []proseMeasureCase{
		{"level two heading", "leveltwohead", 32},
		{"level three heading", "levelthreehead", 18},
	}
	ends := []string{"leveltwoend", "levelthreeend"}
	agent := "## leveltwohead " + tail + "leveltwoend\n\n### levelthreehead " + tail + "levelthreeend"
	withTranscript(t, userAgentTurn("build it", agent), func(t *testing.T, h *harness) {
		h.size = image.Pt(1280, 800)
		h.settle()
		for i, tc := range cases {
			requireCappedProse(t, h, tc)
			requirePreservedWrappedCopy(t, h, tc, ends[i])
		}
		settleAtDoubleSize(h)
		for i, tc := range cases {
			requireCappedProse(t, h, tc)
			requirePreservedWrappedCopy(t, h, tc, ends[i])
		}
	})
}

func TestWideTableKeepsFullMeasureAt1280(t *testing.T) {
	text := "| Alpha beta gamma delta epsilon zeta eta | Theta iota kappa lambda mu nu xi omicron pi rho sigma |\n" +
		"| --- | --- |\n" +
		"| one two three four five six seven eight nine | ten eleven twelve thirteen fourteen fifteen sixteen seventeen |"
	withTranscript(t, userAgentTurn("build it", text), func(t *testing.T, h *harness) {
		h.size = image.Pt(1280, 800)
		h.settle()
		requireWideTable(t, h, laidTableRow(t, h))
		settleAtDoubleSize(h)
		requireWideTable(t, h, laidTableRow(t, h))
	})
}

func TestCodeRowKeepsIndependentScrollWidthAt1280(t *testing.T) {
	source := "```go\ncodetoken " + strings.Repeat("x", 220) + "\n```\n"
	withTranscript(t, userAgentTurn("build it", source), func(t *testing.T, h *harness) {
		h.size = image.Pt(1280, 800)
		h.settle()
		requireUnwrappedCode(t, h, laidCodeRow(t, h, "codetoken"))
		settleAtDoubleSize(h)
		requireUnwrappedCode(t, h, laidCodeRow(t, h, "codetoken"))
	})
}

func TestProseReadingMeasureCapsMixedAndNarrowLinesAt1280(t *testing.T) {
	uniformCJK := strings.Repeat("世", 180)
	wideHead := "widehead " + strings.Repeat("mmmm wwww ", 8) + strings.Repeat("i ", 60)
	cjkHead := "cjkhead " + strings.Repeat("世", 45) + " " + strings.Repeat("i ", 60)
	narrowHead := "narrowhead " + strings.Repeat("i ", 55) + strings.Repeat("世", 55)
	text := uniformCJK + "\n\n" + wideHead + "\n\n" + cjkHead + "\n\n" + narrowHead
	mixed := []proseMeasureCase{
		{"wide-head/narrow-tail", "widehead", 18},
		{"CJK-head/narrow-tail", "cjkhead", 18},
		{"narrow-head/wide-tail", "narrowhead", 18},
	}
	withTranscript(t, userAgentTurn("build it", text), func(t *testing.T, h *harness) {
		h.size = image.Pt(1280, 800)
		h.settle()
		for _, tc := range mixed {
			requireCappedProse(t, h, tc)
		}
		settleAtDoubleSize(h)
		for _, tc := range mixed {
			requireCappedProse(t, h, tc)
		}
		requireCappedProse(t, h, proseMeasureCase{name: "uniform wide-glyph prose", marker: "世世世", minWidestEm: 28})
	})
}

func absf(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}
