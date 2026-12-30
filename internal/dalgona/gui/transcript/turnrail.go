//go:build gui

package transcript

import (
	"image"
	"maps"
	"slices"
	"strconv"
	"strings"

	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	turnRailMaxMarkers    = 24
	turnRailPreviewRunes  = 56
	turnRailMarkerHeight  = theme.Space4
	turnRailTickActiveW   = theme.Space3
	turnRailEdgeMargin    = theme.Space1
	turnRailVerticalInset = theme.Space4
)

type turnRail struct {
	markers map[string]*railMarker
}

type railMarker struct {
	id      string
	frame   uint64
	control form.Control
	tip     chrome.Tooltip
}

type railTurn struct {
	id         string
	index      int
	firstEntry int
	preview    string
}

func (t *Transcript) layoutTurnRail(gtx layout.Context, env shell.Env, p *pane) {
	size := gtx.Constraints.Max
	stripW := chrome.Dp(gtx, theme.TurnRailWidth)
	edgeX := chrome.Dp(gtx, turnRailEdgeMargin)
	padY := chrome.Dp(gtx, turnRailVerticalInset)
	availH := size.Y - 2*padY
	stepH := chrome.Dp(gtx, turnRailMarkerHeight)
	if availH < 2*stepH || size.X < 2*stripW {
		clear(p.rail.markers)
		return
	}
	shown := collectRailTurns(p.order, min(turnRailMaxMarkers, availH/stepH))
	if len(shown) <= 1 {
		clear(p.rail.markers)
		return
	}
	activeID := activeRailTurnID(p)
	p.rail.bind(shown, p.frame)
	totalH := len(shown) * stepH
	topY := padY + max(0, (availH-totalH)/2)
	for i, turn := range shown {
		y := topY + i*stepH
		active := turn.id == activeID
		t.paintRailMarker(gtx, env, p, p.rail.markers[turn.id], railMarkerDraw{
			turn:   turn,
			at:     image.Pt(edgeX, y),
			size:   image.Pt(stripW, stepH),
			active: active,
			above:  y > size.Y/2,
		})
	}
}

type railMarkerDraw struct {
	turn   railTurn
	at     image.Point
	size   image.Point
	active bool
	above  bool
}

func (r *turnRail) bind(shown []railTurn, frame uint64) {
	if r.markers == nil {
		r.markers = make(map[string]*railMarker, len(shown))
	}
	for _, turn := range shown {
		m := r.markers[turn.id]
		if m == nil {
			m = &railMarker{id: turn.id}
			r.markers[turn.id] = m
		}
		m.frame = frame
	}
	if len(r.markers) > len(shown) {
		maps.DeleteFunc(r.markers, func(_ string, m *railMarker) bool { return m.frame != frame })
	}
}

func (t *Transcript) paintRailMarker(gtx layout.Context, env shell.Env, p *pane, m *railMarker, d railMarkerDraw) {
	if m.control.Clicked(gtx) {
		jumpToTurn(gtx, p, d.turn.firstEntry)
	}
	mgtx := gtx
	mgtx.Constraints = layout.Exact(d.size)
	name := messages.ReaderJumpToTurn(d.turn.index, d.turn.preview)
	draw := func(gtx layout.Context) layout.Dimensions {
		return m.control.Custom(gtx, form.CustomFace{
			Ring:   t.palette.Text,
			Radius: chrome.Dp(gtx, theme.RadiusEdit),
			Node:   platform.SemanticNode{Role: platform.RoleButton, Name: name, Selected: d.active, Action: "activate"},
		}, func(gtx layout.Context, hovered bool) layout.Dimensions {
			semantic.SelectedOp(d.active).Add(gtx.Ops)
			return m.tip.Layout(gtx, chrome.TooltipSpec{
				Shaper:  env.Shaper,
				Palette: t.palette,
				Text:    d.turn.preview,
				Hovered: hovered,
				Focused: gtx.Focused(m.control.Tag()),
				Above:   d.above,
			}, func(gtx layout.Context) layout.Dimensions {
				t.paintRailTick(gtx, d.size, d.active, hovered)
				bounds := image.Rectangle{Max: d.size}
				chrome.Cursor(gtx, bounds, pointer.CursorPointer)
				return layout.Dimensions{Size: d.size}
			})
		})
	}
	defer op.Offset(d.at).Push(gtx.Ops).Pop()
	draw(mgtx)
}

func (t *Transcript) paintRailTick(gtx layout.Context, size image.Point, active, hovered bool) {
	w := chrome.Dp(gtx, theme.TurnRailTickWidth)
	h := chrome.Dp(gtx, theme.TurnRailTickHeight)
	c := t.palette.Line
	switch {
	case active:
		w, h, c = chrome.Dp(gtx, turnRailTickActiveW), chrome.Dp(gtx, theme.TurnRailActiveTickHeight), t.palette.AccentText
	case hovered:
		w, h, c = chrome.Dp(gtx, turnRailTickActiveW), chrome.Dp(gtx, theme.TurnRailActiveTickHeight), t.palette.Strong
	}
	y := max(0, (size.Y-h)/2)
	x := chrome.Dp(gtx, theme.Space1/2)
	chrome.FillRRect(gtx, c, image.Rect(x, y, x+w, y+h), max(1, h/2))
}

func jumpToTurn(gtx layout.Context, p *pane, entry int) {
	if entry < 0 || entry >= p.scope.Len() {
		return
	}
	pos := p.scope.Edge(entry, false)
	row, ok := p.vp.Locate(p.scope, pos)
	if !ok {
		return
	}
	p.vp.ScrollBy(p.vp.RowTop(row) - p.vp.Offset())
	p.pinTop = row == 0
	p.captureAnchor()
	gtx.Execute(op.InvalidateCmd{})
}

func collectRailTurns(order []*row, limit int) []railTurn {
	var turns []railTurn
	seen := make(map[string]struct{})
	for i, r := range order {
		if r.synth != synthNone || r.entry.Turn == "" {
			continue
		}
		id := r.entry.Turn
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		turns = append(turns, railTurn{id: id, index: len(turns) + 1, firstEntry: i})
	}
	shown := sampleRailTurns(turns, limit)
	if len(shown) > 1 {
		fillRailPreviews(order, shown)
	}
	return shown
}

func fillRailPreviews(order []*row, shown []railTurn) {
	byID := make(map[string]*railTurn, len(shown))
	for i := range shown {
		byID[shown[i].id] = &shown[i]
	}
	for _, r := range order {
		if r.synth != synthNone {
			continue
		}
		if turn := byID[r.entry.Turn]; turn != nil {
			assignRailPreview(turn, r)
		}
	}
	for i := range shown {
		turn := &shown[i]
		if turn.preview == "" {
			turn.preview = messages.ReaderTurn(turn.index)
		} else {
			turn.preview = strconv.Itoa(turn.index) + " · " + railPreviewText(turn.preview)
		}
	}
}

func assignRailPreview(turn *railTurn, r *row) {
	if turn.preview != "" && r.entry.Kind != KindUser {
		return
	}
	raw := r.sheet.source
	if raw == "" && r.doc != nil {
		raw = railDocPreview(r)
	}
	if toolKind(r.entry.Kind) {
		raw = entryHeaderTitle(r)
	}
	if text := strings.TrimSpace(raw); text != "" {
		turn.preview = text
	}
}

func railDocPreview(r *row) string {
	var b strings.Builder
	for i := 0; i < r.doc.Len() && b.Len() < turnRailPreviewRunes; i++ {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(r.doc.Block(i).Projection.Text)
	}
	return b.String()
}

func railPreviewText(raw string) string {
	clean := strings.Join(strings.Fields(raw), " ")
	runes := []rune(clean)
	if len(runes) <= turnRailPreviewRunes {
		return textinput.Escaped(clean)
	}
	return textinput.Escaped(string(runes[:turnRailPreviewRunes-1]) + "…")
}

func activeRailTurnID(p *pane) string {
	if len(p.order) == 0 || p.vp.Rows() == 0 {
		return ""
	}
	if p.vp.Following() {
		return lastRealTurnID(p.order)
	}
	rowIdx := p.vp.RowAt(p.vp.Offset())
	if rowIdx < 0 || rowIdx >= p.vp.Rows() {
		return ""
	}
	entry := p.vp.Row(rowIdx).Entry
	if entry >= 0 && entry < len(p.order) && p.order[entry].entry.Turn != "" {
		return p.order[entry].entry.Turn
	}
	return ""
}

func lastRealTurnID(order []*row) string {
	for _, r := range slices.Backward(order) {
		if r.synth == synthNone && r.entry.Turn != "" {
			return r.entry.Turn
		}
	}
	return ""
}

func sampleRailTurns(turns []railTurn, limit int) []railTurn {
	if limit <= 0 || len(turns) == 0 {
		return nil
	}
	if len(turns) <= limit {
		return turns
	}
	if limit == 1 {
		return turns[:1]
	}
	out := make([]railTurn, limit)
	last := len(turns) - 1
	for i := range limit {
		idx := i * last / (limit - 1)
		out[i] = turns[idx]
	}
	return out
}
