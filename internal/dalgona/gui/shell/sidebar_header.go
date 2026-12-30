//go:build gui

package shell

import (
	"image"
	"slices"

	"gioui.org/layout"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	filterShortest = "Fil…"
	unbounded      = 1 << 24
)

type headerFit struct {
	f        frame
	space    theme.Dp
	palette  int
	menu     int
	collapse int
	filter   image.Point
	triage   bool
	waiting  layout.Widget
}

func (s *Shell) sidebarHeader(gtx layout.Context, f frame) layout.Dimensions {
	s.apps.paletteFolded = false
	h := s.fitHeader(gtx, f)
	if gtx.Constraints.Max.X >= gtx.Sp(unit.Sp(theme.RailDefault-2*navInline)) {
		return s.wideHeader(gtx, h)
	}
	if s.nav.compact {
		return s.compactHeader(gtx, h)
	}
	return s.stackedHeader(gtx, h)
}

func (s *Shell) fitHeader(gtx layout.Context, f frame) headerFit {
	p := f.palette
	text := chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeSmall, Leading: theme.LeadingTight, MaxLines: 1}
	shortest := s.textSize(gtx, text, filterShortest)
	filter := image.Pt(shortest.X+2*chrome.Dp(gtx, theme.Space2), max(chrome.Dp(gtx, theme.ControlHeight), shortest.Y+2*chrome.Dp(gtx, theme.Space1)))
	waiting := s.buttonWidth(gtx, p, s.waitingButton(f.view.KnownRequests()))
	h := headerFit{
		f:        f,
		space:    theme.Space2,
		palette:  s.buttonWidth(gtx, p, s.paletteButton(gtx, p)),
		menu:     s.buttonWidth(gtx, p, button{label: appMenuLabel}),
		collapse: s.buttonWidth(gtx, p, s.hideButton()),
		filter:   filter,
		triage:   fits(gtx, filter.X, chrome.Dp(gtx, theme.Space2), waiting),
		waiting: func(gtx layout.Context) layout.Dimensions {
			return s.control(gtx, p, s.waitingButton(f.view.KnownRequests()))
		},
	}
	if s.nav.compact {
		h.space = theme.Space1
	}
	return h
}

func (s *Shell) buttonWidth(gtx layout.Context, p theme.Palette, b button) int {
	gtx.Constraints.Max.X = unbounded
	return b.width(gtx, s.shaper, p)
}

func (s *Shell) textSize(gtx layout.Context, st chrome.TextStyle, txt string) image.Point {
	gtx.Constraints = layout.Constraints{Max: image.Pt(unbounded, gtx.Constraints.Max.Y)}
	_, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
		return chrome.PaintText(gtx, s.shaper, st, txt)
	})
	return dims.Size
}

func fits(gtx layout.Context, widths ...int) bool {
	total := 0
	for _, w := range widths {
		total += w
	}
	return total <= gtx.Constraints.Max.X
}

func rowSpace(height theme.Dp) layout.FlexChild {
	return layout.Rigid(layout.Spacer{Height: logical(height)}.Layout)
}

func controlGap() layout.FlexChild {
	return layout.Rigid(layout.Spacer{Width: logical(theme.Space1)}.Layout)
}

func (s *Shell) wideHeader(gtx layout.Context, h headerFit) layout.Dimensions {
	trailing := 0
	tools := layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		d := s.headerTools(gtx, h.f)
		trailing = d.Size.X
		return d
	})
	top := layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		d := layout.Flex{Alignment: layout.Middle}.Layout(gtx, layout.Flexed(1, s.headerBrand(h.f)), tools)
		s.anchorAppMenu(gtx, d.Size, trailing)
		return d
	})
	create := layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx, layout.Flexed(1, s.headerStart(h.f)), controlGap(), layout.Rigid(s.headerPalette(h.f)))
	})
	space := rowSpace(h.space)
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, top, space, create, space, layout.Rigid(s.headerTriage(h)))
}

func (s *Shell) compactHeader(gtx layout.Context, h headerFit) layout.Dimensions {
	gap, mark := chrome.Dp(gtx, theme.Space1), chrome.Dp(gtx, theme.Dp(markBandSize))
	tools := h.menu + gap + h.collapse
	top, markInTools := s.compactOneRow(h), false
	if !fits(gtx, h.palette, tools) {
		s.apps.paletteFolded = s.paletteCrowdsList(gtx, h)
		markInTools = !fits(gtx, mark, gap, s.buttonWidth(gtx, h.f.palette, s.startButton())) && fits(gtx, mark, tools)
		top = s.compactTwoRows(h, markInTools)
	}
	if s.apps.paletteFolded {
		s.focus.fold(&s.palette.trigger, &s.apps.toggle)
		h = s.tightenWaiting(gtx, h)
	}
	create := s.besideMark(h)
	if markInTools {
		create = s.headerStart(h.f)
	}
	space := rowSpace(h.space)
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, layout.Rigid(top), space, layout.Rigid(create), space, layout.Rigid(s.headerTriage(h)))
}

func (s *Shell) paletteCrowdsList(gtx layout.Context, h headerFit) bool {
	button, gap := chrome.Dp(gtx, theme.ControlHeight), chrome.Dp(gtx, h.space)
	header := 3*button + h.filter.Y + 3*gap
	if !h.triage {
		header += button + gap
	}
	list := gtx.Constraints.Max.Y - header - 2*chrome.Dp(gtx, theme.Space1)
	return list < s.twoRowHeight(gtx, h.f)
}

func (s *Shell) twoRowHeight(gtx layout.Context, f frame) int {
	l, rows, threads := firstRows(f.lanes)
	if threads < 2 {
		return 0
	}
	lead := 0
	if len(f.lanes) > 1 || l.endpoint.Phase != client.PhaseConnected {
		lead = s.recordedHeight(gtx, s.laneHeader(f, l))
	}
	heading := s.headingHeight(gtx, l.rows)
	between := 0
	if !slices.ContainsFunc(rows[1:], func(r laneRow) bool { return r.cwd == rows[0].cwd }) {
		between = heading
	}
	margins := chrome.Dp(gtx, theme.FocusWidth+theme.FocusOffset) + 3*chrome.Dp(gtx, theme.Space1)
	return margins + lead + heading + s.rowHeight(gtx, f, rows[0]) + between + chrome.Dp(gtx, theme.TargetMin)
}

func firstRows(lanes []lane) (first lane, rows []laneRow, threads int) {
	for _, l := range lanes {
		if threads == 0 {
			first, rows = l, l.rows
		}
		threads += len(l.rows)
	}
	return first, rows, threads
}

func (s *Shell) headingHeight(gtx layout.Context, rows []laneRow) int {
	if !slices.ContainsFunc(rows, func(r laneRow) bool { return r.cwd != "" }) {
		return 0
	}
	st := chrome.TextStyle{Face: platform.TitleFace, Weight: theme.WeightTitle, Size: theme.SizeCaption, Leading: theme.LeadingLabel, Tracking: theme.TrackingCaption, MaxLines: 1}
	return chrome.Dp(gtx, theme.Space3) + s.textSize(gtx, st, "Other").Y + chrome.Dp(gtx, theme.Space1)
}

func (s *Shell) rowHeight(gtx layout.Context, f frame, r laneRow) int {
	width := gtx.Constraints.Max.X - 2*chrome.Dp(gtx, theme.FocusWidth+theme.FocusOffset)
	gtx.Constraints = layout.Constraints{Min: image.Pt(width, 0), Max: image.Pt(width, unbounded)}
	return s.recordedHeight(gtx, func(gtx layout.Context) layout.Dimensions {
		return chrome.Clickable(gtx, &s.nav.probe, f.palette.Text, 0, func(gtx layout.Context) layout.Dimensions {
			return s.rowFace(gtx, f, r, false)
		})
	})
}

func (s *Shell) recordedHeight(gtx layout.Context, w layout.Widget) int {
	_, dims := chrome.Record(access.Hide(gtx), w)
	return dims.Size.Y
}

func (s *Shell) tightenWaiting(gtx layout.Context, h headerFit) headerFit {
	if h.triage {
		return h
	}
	b := s.waitingButton(h.f.view.KnownRequests())
	text := chrome.TextStyle{Face: platform.TitleFace, Weight: theme.WeightControl, Size: theme.SizeCaption, Leading: theme.LeadingTight, Tracking: theme.TrackingBody, MaxLines: 1}
	width := max(s.textSize(gtx, text, b.display).X+2*chrome.Dp(gtx, theme.Space1), chrome.Dp(gtx, theme.TargetMin))
	if !fits(gtx, h.filter.X, chrome.Dp(gtx, theme.Space2), width) {
		return h
	}
	h.triage = true
	h.waiting = func(gtx layout.Context) layout.Dimensions {
		s.focus.drawn(gtx, b.click)
		b.still = h.f.still
		return compactHeaderButton(gtx, s.shaper, h.f.palette, b)
	}
	return h
}

func (s *Shell) compactOneRow(h headerFit) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		trailing := 0
		tools := layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			d := s.headerTools(gtx, h.f)
			trailing = d.Size.X
			return d
		})
		d := layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(gtx, layout.Rigid(s.headerPalette(h.f)), tools)
		s.anchorAppMenu(gtx, d.Size, trailing)
		return d
	}
}

func (s *Shell) toolsRow(h headerFit, markInTools bool) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		trailing := 0
		tools := layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			d := s.headerTools(gtx, h.f)
			trailing = d.Size.X
			return d
		})
		row, items := layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceStart}, []layout.FlexChild{tools}
		if markInTools {
			mark := layout.Rigid(func(gtx layout.Context) layout.Dimensions { return s.compactBrand(gtx, h.f.theme) })
			row.Spacing, items = layout.SpaceBetween, []layout.FlexChild{mark, tools}
		}
		d := row.Layout(gtx, items...)
		s.anchorAppMenu(gtx, d.Size, trailing)
		return d
	}
}

func (s *Shell) compactTwoRows(h headerFit, markInTools bool) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		column := layout.Flex{Axis: layout.Vertical}
		tools := layout.Rigid(s.toolsRow(h, markInTools))
		if s.apps.paletteFolded {
			return column.Layout(gtx, tools)
		}
		return column.Layout(gtx, tools, rowSpace(h.space), layout.Rigid(s.headerPalette(h.f)))
	}
}

func (s *Shell) stackedHeader(gtx layout.Context, h headerFit) layout.Dimensions {
	h.triage = false
	trailing := 0
	collapse := layout.Rigid(func(gtx layout.Context) layout.Dimensions { return s.collapseButton(gtx, h.f.palette) })
	identity := layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx, layout.Flexed(1, s.headerBrand(h.f)), collapse)
	})
	space := rowSpace(h.space)
	column := layout.Flex{Axis: layout.Vertical}
	top := layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		d := column.Layout(gtx, identity, space, layout.Rigid(s.stackedActions(h, &trailing)))
		s.anchorAppMenu(gtx, d.Size, trailing)
		return d
	})
	return column.Layout(gtx, top, space, layout.Rigid(s.headerStart(h.f)), space, layout.Rigid(s.headerTriage(h)))
}

func (s *Shell) stackedActions(h headerFit, trailing *int) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		menu := layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			d := s.appMenuButton(gtx, h.f)
			*trailing = d.Size.X
			return d
		})
		palette := layout.Rigid(s.headerPalette(h.f))
		if fits(gtx, h.palette, h.menu) {
			return layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(gtx, palette, menu)
		}
		end := layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Spacing: layout.SpaceStart}.Layout(gtx, menu)
		})
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, palette, rowSpace(h.space), end)
	}
}

func (s *Shell) headerTools(gtx layout.Context, f frame) layout.Dimensions {
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return s.appMenuButton(gtx, f) }),
		controlGap(),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return s.collapseButton(gtx, f.palette) }),
	)
}

func (s *Shell) headerBrand(f frame) layout.Widget {
	title := chrome.TextStyle{
		Face: platform.TitleFace, Weight: theme.WeightTitle, Size: theme.SizeHeading,
		Leading: theme.LeadingTight, Tracking: theme.TrackingTitle, Color: f.palette.Text, MaxLines: 1,
	}
	return func(gtx layout.Context) layout.Dimensions {
		return layout.Inset{Left: logical(theme.Space2)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			if s.textSize(gtx, title, "dalgona").X <= gtx.Constraints.Max.X {
				return chrome.DrawText(gtx, s.shaper, title, "dalgona")
			}
			d := s.compactBrand(gtx, f.theme)
			d.Size.X = gtx.Constraints.Max.X
			return d
		})
	}
}

func (s *Shell) compactBrand(gtx layout.Context, name theme.Name) layout.Dimensions {
	return labelled(gtx, "dalgona", func(gtx layout.Context) layout.Dimensions {
		return drawMark(gtx, s.shaper, name, Mark{Size: markBandSize, State: CandyIntact, Decorative: true}, &s.sidebar.mark)
	})
}

func (s *Shell) besideMark(h headerFit) layout.Widget {
	mark := layout.Rigid(func(gtx layout.Context) layout.Dimensions { return s.compactBrand(gtx, h.f.theme) })
	return func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx, mark, controlGap(), layout.Rigid(s.headerStart(h.f)))
	}
}

func (s *Shell) headerPalette(f frame) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions { return s.paletteTriggerButton(gtx, f.palette) }
}

func (s *Shell) startButton() button {
	return button{click: &s.nav.start, label: startLabel, display: "+ " + startLabel, variant: secondary}
}

func (s *Shell) headerStart(f frame) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		b := s.startButton()
		b.wide = gtx.Constraints.Max.X
		return s.control(gtx, f.palette, b)
	}
}

func (s *Shell) headerTriage(h headerFit) layout.Widget {
	filter := func(gtx layout.Context) layout.Dimensions { return s.filterField(gtx, h.f.palette) }
	return func(gtx layout.Context) layout.Dimensions {
		if h.triage {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx, layout.Flexed(1, filter), layout.Rigid(layout.Spacer{Width: logical(theme.Space2)}.Layout), layout.Rigid(h.waiting))
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, layout.Rigid(filter), rowSpace(h.space), layout.Rigid(h.waiting))
	}
}
