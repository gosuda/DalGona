//go:build gui

package composer

import (
	"image"
	"strings"

	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const queueLabel = "Queued follow-ups"

type followUpQueue struct {
	next   map[uint64]*form.Control
	steer  map[uint64]*form.Control
	edit   map[uint64]*form.Control
	remove map[uint64]*form.Control
	rows   popupList
}

func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return line
}

func followUpSummary(f state.FollowUp) string {
	return messages.ComposerFollowUpSummary(firstLine(f.Text), len(f.Attachments))
}

func (q *followUpQueue) update(gtx layout.Context, d *Dock, env frame) {
	items := env.view.FollowUps(d.key)
	q.release(gtx, d, env, items)
	live := make(map[uint64]bool, len(items))
	for _, f := range items {
		live[f.ID] = true
		if c := q.steer[f.ID]; c != nil && c.Clicked(gtx) {
			d.steerFollowUp(env, f)
		}
		if c := q.edit[f.ID]; c != nil && c.Clicked(gtx) {
			env.Submit(state.EditFollowUp{Key: d.key, ID: f.ID})
			d.palette.reopen()
			gtx.Execute(focusEditor(d))
		}
		if c := q.remove[f.ID]; c != nil && c.Clicked(gtx) {
			env.Submit(state.RemoveFollowUp{Key: d.key, ID: f.ID})
		}
	}
	q.prune(live)
}

func (q *followUpQueue) release(gtx layout.Context, d *Dock, env frame, items []state.FollowUp) {
	for i, f := range items {
		if c := q.next[f.ID]; c != nil && c.Clicked(gtx) && i == 0 && d.acceptsTurn(env) && d.offersNext(env) {
			env.Submit(state.SendFollowUp{Key: d.key, ID: f.ID})
		}
	}
}

func (d *Dock) offersNext(env frame) bool {
	tv, ok := threadOf(env)
	return ok && tv.Idle && d.ui.shown.key == d.key && d.ui.shown.turn == tv.ActiveTurn
}

func (d *Dock) steerFollowUp(env frame, f state.FollowUp) {
	if !d.acceptsTurn(env) || d.ui.shown.turn == "" {
		return
	}
	env.Submit(state.SteerFollowUp{Key: d.key, ID: f.ID, Turn: d.ui.shown.turn})
}

func (q *followUpQueue) prune(live map[uint64]bool) {
	for id := range q.edit {
		if !live[id] {
			delete(q.next, id)
			delete(q.steer, id)
			delete(q.edit, id)
			delete(q.remove, id)
		}
	}
}

func (q *followUpQueue) click(m map[uint64]*form.Control, id uint64) *form.Control {
	c := m[id]
	if c == nil {
		c = new(form.Control)
		m[id] = c
	}
	return c
}

func (q *followUpQueue) layout(gtx layout.Context, d *Dock, env frame, look dockLook) layout.Dimensions {
	items := env.view.FollowUps(d.key)
	if len(items) == 0 {
		return layout.Dimensions{}
	}
	gtx.Constraints.Max.Y = min(gtx.Constraints.Max.Y, max(chrome.Dp(gtx, theme.FieldActionHeight), env.ComposerHeight/2))
	call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
		return q.rows.layout(gtx, look, len(items)+1, func(gtx layout.Context, i int) layout.Dimensions {
			return layout.Inset{Left: unit.Dp(theme.Space4), Right: unit.Dp(theme.Space4)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				if i > 0 {
					return q.item(gtx, env, look, items[i-1], i == 1 && d.offersNext(env))
				}
				st := caption(look.palette.Dim)
				st.Weight = theme.WeightControl
				return chrome.PaintText(gtx, env.Shaper, st, messages.ComposerQueueLabel(len(items)))
			})
		})
	})
	size := image.Pt(gtx.Constraints.Max.X, dims.Size.Y)
	r := chrome.Dp(gtx, theme.RadiusField)
	stack := clip.RRect{Rect: image.Rectangle{Max: size}, NW: r, NE: r}.Push(gtx.Ops)
	paint.Fill(gtx.Ops, look.palette.Tone)
	stack.Pop()
	border := chrome.Dp(gtx, theme.BorderWidth)
	chrome.FillRect(gtx, look.palette.Line, image.Rect(0, max(0, size.Y-border), size.X, size.Y))
	region(gtx, queueLabel, call, layout.Dimensions{Size: size})
	return layout.Dimensions{Size: size}
}

func (q *followUpQueue) item(gtx layout.Context, env frame, look dockLook, f state.FollowUp, next bool) layout.Dimensions {
	summary := followUpSummary(f)
	var controls []layout.Widget
	if next {
		send := control{ctl: q.click(q.next, f.ID), label: "Send next", describe: summary, variant: variantQuiet, height: theme.TagHeight}
		controls = append(controls, func(gtx layout.Context) layout.Dimensions { return send.layout(gtx, look) })
	}
	if running(env) {
		steer := control{ctl: q.click(q.steer, f.ID), label: "Steer now", describe: summary, variant: variantQuiet, height: theme.TagHeight}
		controls = append(controls, func(gtx layout.Context) layout.Dimensions { return steer.layout(gtx, look) })
	}
	edit := control{ctl: q.click(q.edit, f.ID), label: "Edit", describe: summary, variant: variantQuiet, height: theme.TagHeight}
	remove := control{ctl: q.click(q.remove, f.ID), label: "Remove", describe: summary, variant: variantQuiet, height: theme.TagHeight}
	controls = append(controls,
		func(gtx layout.Context) layout.Dimensions { return edit.layout(gtx, look) },
		func(gtx layout.Context) layout.Dimensions { return remove.layout(gtx, look) },
	)
	items := append([]layout.Widget{
		func(gtx layout.Context) layout.Dimensions {
			st := caption(look.palette.Text)
			st.MaxLines = 1
			return chrome.PaintText(gtx, env.Shaper, st, summary)
		},
	}, controls...)
	return flow(gtx, theme.Space1, items...)
}
