//go:build gui

package transcript

import (
	"context"
	"image"
	"image/color"
	"io"
	"time"

	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const panelFork = "fork"

type turnActions struct {
	copy        form.Control
	save        form.Control
	fork        form.Control
	rewind      form.Control
	copyTip     chrome.Tooltip
	saveTip     chrome.Tooltip
	forkTip     chrome.Tooltip
	rewindTip   chrome.Tooltip
	copiedUntil time.Time
}

func (a *turnActions) copiedActive(now time.Time) bool {
	return !a.copiedUntil.IsZero() && now.Before(a.copiedUntil)
}

func (a *turnActions) active(gtx layout.Context) bool {
	return a.copiedActive(gtx.Now) ||
		gtx.Focused(a.copy.Tag()) || gtx.Focused(a.save.Tag()) || gtx.Focused(a.fork.Tag()) || gtx.Focused(a.rewind.Tag())
}

func isMessageRow(r *row) bool {
	return r.synth == synthNone && (r.entry.Kind == KindUser || r.entry.Kind == KindAssistant)
}

func pollRowHover(gtx layout.Context, r *row) {
	if !isMessageRow(r) {
		return
	}
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &r.hoverTag, Kinds: pointer.Enter | pointer.Leave | pointer.Cancel})
		if !ok {
			return
		}
		if pe, ok := ev.(pointer.Event); ok {
			r.hovered = pe.Kind == pointer.Enter
		}
	}
}

func registerRowHover(gtx layout.Context, r *row, area image.Rectangle) {
	if !isMessageRow(r) || area.Empty() {
		return
	}
	defer clip.Rect(area).Push(gtx.Ops).Pop()
	defer pointer.PassOp{}.Push(gtx.Ops).Pop()
	event.Op(gtx.Ops, &r.hoverTag)
}

func (t *Transcript) messageHeader(gtx layout.Context, env shell.Env, r *row, title string) layout.Dimensions {
	revealed := syncTurnActionReveal(gtx, r)
	label, speaker := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
		return chrome.DrawText(gtx, env.Shaper, caption(t.palette.Text), title)
	})
	width := gtx.Constraints.Max.X
	actions := op.Record(gtx.Ops)
	x, y, height := 0, 0, 0
	for _, button := range t.turnActionButtons(env, r, !revealed) {
		call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{}.Layout(gtx, button)
		})
		if x+dims.Size.X > width {
			y += height
			x, height = 0, 0
		}
		chrome.Place(gtx, image.Pt(x, y), call)
		x += dims.Size.X
		height = max(height, dims.Size.Y)
	}
	buttons := actions.Stop()
	actionSize := image.Pt(x, y+height)
	if y > 0 {
		actionSize.X = width
	}
	labelAt, actionsAt := image.Point{}, image.Pt(width-actionSize.X, 0)
	if speaker.Size.X > actionsAt.X {
		actionsAt.Y = speaker.Size.Y
	} else {
		labelAt.Y = max(0, (actionSize.Y-speaker.Size.Y)/2)
		actionsAt.Y = max(0, (speaker.Size.Y-actionSize.Y)/2)
	}
	chrome.Place(gtx, labelAt, label)
	chrome.Place(gtx, actionsAt, buttons)
	total := max(labelAt.Y+speaker.Size.Y, actionsAt.Y+actionSize.Y)
	return layout.Dimensions{Size: image.Pt(width, total+chrome.Dp(gtx, theme.Space1))}
}

func syncTurnActionReveal(gtx layout.Context, r *row) bool {
	revealed := r.hovered || r.turnAct.active(gtx)
	if r.turnAct.copiedActive(gtx.Now) {
		gtx.Execute(op.InvalidateCmd{At: r.turnAct.copiedUntil})
	} else {
		r.turnAct.copiedUntil = time.Time{}
	}
	return revealed
}

func assistantMarkdownRow(r *row) bool {
	if r.entry.Kind != KindAssistant {
		return false
	}
	return r.replica == nil || (r.doc != nil && r.doc.Format() == document.FormatReplica)
}

func (t *Transcript) turnActionButtons(env shell.Env, r *row, hidden bool) []layout.FlexChild {
	act := &r.turnAct
	out := []layout.FlexChild{t.turnCopyAction(r, hidden)}
	if assistantMarkdownRow(r) {
		out = append(out, t.turnSaveAction(r, hidden))
	}
	if r.entry.Turn != "" {
		out = append(out,
			t.turnRouteAction(env, r, turnRouteSpec{
				click:    &act.fork,
				tip:      &act.forkTip,
				label:    "Fork",
				semantic: "Fork",
				tooltip:  "Fork from this turn",
				panel:    panelFork,
				hidden:   hidden,
			}),
			t.turnRouteAction(env, r, turnRouteSpec{
				click:    &act.rewind,
				tip:      &act.rewindTip,
				label:    "Rewind",
				semantic: "Rewind to here",
				tooltip:  "Rewind to here",
				panel:    panelRevert,
				hidden:   hidden,
			}),
		)
	}
	return out
}

type turnRouteSpec struct {
	click    *form.Control
	tip      *chrome.Tooltip
	label    string
	semantic string
	tooltip  string
	panel    string
	hidden   bool
}

func (t *Transcript) turnCopyAction(r *row, hidden bool) layout.FlexChild {
	act := &r.turnAct
	semName, tooltip := "Copy message", "Copy message"
	if assistantMarkdownRow(r) {
		semName, tooltip = "Copy Markdown", "Copy Markdown"
	}
	return layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		if act.copy.Clicked(gtx) {
			if t.copyMessageRow(gtx, r) {
				act.copiedUntil = gtx.Now.Add(copiedConfirmDuration)
				gtx.Execute(op.InvalidateCmd{At: act.copiedUntil})
			}
		}
		label, ink := "Copy", color.NRGBA{}
		if act.copiedActive(gtx.Now) {
			label, ink, hidden = "Copied", t.palette.AddedText, false
		}
		return layout.Inset{Left: unit.Dp(theme.Space1)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return t.ctrl.quietButton(gtx, quietButtonSpec{
				click:      &act.copy,
				label:      label,
				semantic:   semName,
				tooltip:    tooltip,
				tip:        &act.copyTip,
				ink:        ink,
				alignRight: true,
				hidden:     hidden,
			})
		})
	})
}

func (t *Transcript) turnSaveAction(r *row, hidden bool) layout.FlexChild {
	act := &r.turnAct
	return layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		if act.save.Clicked(gtx) {
			t.saveMarkdownRow(gtx, r)
		}
		return layout.Inset{Left: unit.Dp(theme.Space1)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return t.ctrl.quietButton(gtx, quietButtonSpec{
				click:      &act.save,
				label:      "Save",
				semantic:   "Save Markdown",
				tooltip:    "Save Markdown",
				tip:        &act.saveTip,
				alignRight: true,
				hidden:     hidden,
			})
		})
	})
}

func (t *Transcript) turnRouteAction(env shell.Env, r *row, spec turnRouteSpec) layout.FlexChild {
	return layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		if spec.click.Clicked(gtx) {
			env.Open(shell.Route{Panel: spec.panel, Thread: env.Thread, Turn: r.entry.Turn})
		}
		return layout.Inset{Left: unit.Dp(theme.Space1)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return t.ctrl.quietButton(gtx, quietButtonSpec{
				click:      spec.click,
				label:      spec.label,
				semantic:   spec.semantic,
				tooltip:    spec.tooltip,
				tip:        spec.tip,
				alignRight: true,
				hidden:     spec.hidden,
			})
		})
	})
}

func (t *Transcript) copyMessageRow(gtx layout.Context, r *row) bool {
	if assistantMarkdownRow(r) {
		return t.exportMarkdown(gtx, r, nil)
	}
	text := userCopySource(r)
	if len(text) > document.MaxCopyBytes {
		t.notice = "Copy failed: the message is too large for the clipboard."
		return false
	}
	return t.copyExact(gtx, text, "message")
}

func userCopySource(r *row) string {
	if r.sheet.userFoldable {
		if len(r.sheet.sources) > 0 && r.sheet.sources[0].complete() && r.sheet.sources[0].start == 0 {
			return r.sheet.sources[0].text()
		}
		if r.sheet.userFull != "" {
			return r.sheet.userFull
		}
	}
	if r.doc != nil {
		return r.doc.Source()
	}
	return r.sheet.source
}

func (t *Transcript) saveMarkdownRow(gtx layout.Context, r *row) {
	t.exportMarkdown(gtx, r, func(write func(context.Context, io.Writer) error) {
		release, ok := t.leaseExportSource(r.doc)
		if !ok {
			t.notice = "Export failed: the complete Markdown source could not be held."
			return
		}
		t.beginSave(saveRequest{title: "Markdown", filename: "document.md", write: func(ctx context.Context, w io.Writer, _ int) error {
			return write(ctx, w)
		}, release: release})
	})
}
