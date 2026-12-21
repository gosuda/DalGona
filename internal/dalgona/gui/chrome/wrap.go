//go:build gui

package chrome

import (
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"gioui.org/layout"
	"gioui.org/text"
	"gioui.org/unit"
	"github.com/go-text/typesetting/segmenter"
	"golang.org/x/image/math/fixed"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

const (
	proseMeasureEm = 40
	proseClusters  = 75
)

type labelMeasure struct {
	shaper *text.Shaper
	params text.Parameters
	step   fixed.Int26_6
	width  int
	limit  int
}

func (m labelMeasure) fits(s string) bool {
	m.shaper.LayoutString(m.params, s)
	var advance fixed.Int26_6
	for g, ok := m.shaper.NextGlyph(); ok; g, ok = m.shaper.NextGlyph() {
		advance += g.Advance
		if g.Flags&text.FlagClusterBreak != 0 && g.Flags&text.FlagLineBreak == 0 {
			advance += m.step
		}
		if advance.Ceil() > m.width {
			return false
		}
	}
	return true
}

func (p trackedParams) display(gtx layout.Context, shaper *text.Shaper, params text.Parameters) string {
	m := labelMeasure{shaper: shaper, params: params, step: p.step, width: gtx.Constraints.Max.X}
	if p.style.MaxLines != 1 && p.style.Face != platform.CodeFace {
		m.limit = proseClusters
		m.width = min(m.width, gtx.Sp(unit.Sp(p.style.Size)*proseMeasureEm))
	}
	if (m.limit == 0 || len(p.text) <= m.limit) && !strings.ContainsRune(p.text, '\n') && m.fits(p.text) {
		return p.text
	}
	return m.wrap(p.text, p.style.MaxLines)
}

func (m labelMeasure) wrap(src string, lines int) string {
	var out strings.Builder
	for {
		para, rest, more := strings.Cut(src, "\n")
		lines = m.paragraph(&out, para, lines, more)
		if !more || lines == 0 {
			return out.String()
		}
		out.WriteByte('\n')
		src = rest
	}
}

func (m labelMeasure) paragraph(out *strings.Builder, para string, lines int, more bool) int {
	bounds := textinput.Boundaries(para)
	for {
		end := m.fitting(para, bounds, "")
		if lines == 1 && (more || end+1 < len(bounds)) {
			out.WriteString(m.truncated(para, bounds[:end+1]))
			return 0
		}
		if len(bounds) <= max(1, end)+1 {
			out.WriteString(para[bounds[0]:])
			return lines - 1
		}
		end = m.breakAt(para, bounds, max(1, end))
		line := para[bounds[0]:bounds[end]]
		bounds = bounds[end:]
		if m.params.Font.Typeface != platform.CodeFace {
			line = strings.TrimRight(line, " \t")
			bounds = skipWrapSpace(para, bounds)
		}
		out.WriteString(line)
		if len(bounds) == 1 {
			return lines - 1
		}
		out.WriteByte('\n')
		lines--
	}
}

func skipWrapSpace(para string, bounds []int) []int {
	for len(bounds) > 1 {
		g := para[bounds[0]:bounds[1]]
		if g != " " && g != "\t" {
			break
		}
		bounds = bounds[1:]
	}
	return bounds
}

func (m labelMeasure) fitting(para string, bounds []int, suffix string) int {
	count := len(bounds) - 1
	if m.limit > 0 {
		count = min(count, m.limit-utf8.RuneCountInString(suffix))
	}
	fits := func(n int) bool { return m.fits(para[bounds[0]:bounds[n]] + suffix) }
	tooWide := func(i int) bool { return !fits(i + 1) }
	for n := 8; n < count; n *= 2 {
		if !fits(n) {
			return sort.Search(n, tooWide)
		}
	}
	if fits(count) {
		return count
	}
	return sort.Search(count, tooWide)
}

func (m labelMeasure) truncated(para string, bounds []int) string {
	end := m.fitting(para, bounds, "…")
	s := para[bounds[0]:bounds[end]]
	if m.params.Font.Typeface != platform.CodeFace {
		s = strings.TrimRight(s, " \t")
	}
	return s + "…"
}

func (m labelMeasure) breakAt(para string, bounds []int, end int) int {
	if m.params.WrapPolicy == text.WrapGraphemes || para[bounds[end]] == ' ' || para[bounds[end]] == '\t' {
		return end
	}
	var seg segmenter.Segmenter
	seg.Init([]rune(para[bounds[0]:bounds[end+1]]))
	best := 0
	for it := seg.LineIterator(); it.Next(); {
		l := it.Line()
		at := bounds[0] + l.OffsetInBytes + l.LengthInBytes
		if at > bounds[end] {
			break
		}
		if i, ok := slices.BinarySearch(bounds[:end+1], at); ok && !inHangulWord(para, at) {
			best = i
		}
	}
	if best != 0 {
		return best
	}
	return end
}

func inHangulWord(para string, at int) bool {
	left, _ := utf8.DecodeLastRuneInString(para[:at])
	right, _ := utf8.DecodeRuneInString(para[at:])
	return unicode.Is(unicode.Hangul, left) && unicode.Is(unicode.Hangul, right)
}
