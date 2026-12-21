//go:build gui

package manage

import (
	"io"
	"strings"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/transfer"
	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dalgona/gui/terminal"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func (t *Terminal) handleInput(gtx layout.Context, s *termSession) {
	tag := &t.viewport
	mods := key.ModCtrl | key.ModShift | key.ModAlt | key.ModCommand
	filters := []event.Filter{
		key.FocusFilter{Target: tag},
		key.Filter{Focus: tag, Optional: mods},
		key.Filter{Focus: tag, Name: key.NameTab, Optional: key.ModShift},
		key.Filter{Focus: tag, Name: key.NameEscape, Optional: mods},
		transfer.TargetFilter{Target: tag, Type: "application/text"},
		pointer.Filter{Target: tag, Kinds: pointer.Press | pointer.Drag | pointer.Release | pointer.Scroll, ScrollY: pointer.ScrollRange{Min: -1 << 16, Max: 1 << 16}},
	}
	for {
		ev, ok := gtx.Event(filters...)
		if !ok {
			return
		}
		t.dispatch(gtx, s, ev)
	}
}

func (t *Terminal) dispatch(gtx layout.Context, s *termSession, ev event.Event) {
	switch e := ev.(type) {
	case key.FocusEvent:
		t.input(s, s.encodeFocus(e.Focus))
	case key.EditEvent:
		t.input(s, terminal.EncodeText(nil, e.Text, 0))
	case key.Event:
		if !t.leave(gtx, e) {
			t.keyPress(s, e)
		}
	case transfer.DataEvent:
		t.paste(s, e)
	case pointer.Event:
		t.pointer(gtx, s, e)
	}
}

func (t *Terminal) leave(gtx layout.Context, e key.Event) bool {
	if e.Name != key.NameTab || !e.Modifiers.Contain(key.ModCtrl) {
		return false
	}
	step := 1
	if e.Modifiers.Contain(key.ModShift) {
		step = -1
	}
	if e.State == key.Press {
		t.frame.Step(gtx, step)
	}
	return true
}

func (t *Terminal) input(s *termSession, data []byte) {
	if len(data) == 0 {
		return
	}
	if err := s.send(data); err != nil {
		t.notice = err.Error()
	}
}

func (t *Terminal) keyPress(s *termSession, e key.Event) {
	if e.State != key.Press {
		return
	}
	if t.keyShortcut(s, e) {
		return
	}
	mods := terminalModifiers(e.Modifiers)
	if k, ok := keyMap[e.Name]; ok {
		t.follow = true
		t.input(s, s.encodeKey(k, mods))
		return
	}
	if text := keyText(e); text != "" && mods&(terminal.ModCtrl|terminal.ModAlt) != 0 {
		t.follow = true
		t.input(s, terminal.EncodeText(nil, text, mods))
	}
}

var selectionKeys = map[key.Name]terminal.SelectionMove{key.NameLeftArrow: terminal.MoveLeft, key.NameRightArrow: terminal.MoveRight, key.NameUpArrow: terminal.MoveUp, key.NameDownArrow: terminal.MoveDown, key.NameHome: terminal.MoveHome, key.NameEnd: terminal.MoveEnd}

func (t *Terminal) keyShortcut(s *termSession, e key.Event) bool {
	if e.Modifiers != key.ModCtrl|key.ModShift {
		return false
	}
	switch string(e.Name) {
	case "C":
		if t.sel != nil {
			t.copied = s.selected(*t.sel)
		}
	case "V":
		t.pasteAsked = true
	default:
		move, ok := selectionKeys[e.Name]
		if !ok {
			return false
		}
		t.extendSelection(s, move)
	}
	return true
}

func (t *Terminal) extendSelection(s *termSession, move terminal.SelectionMove) {
	lines := t.view.Lines
	if len(lines) == 0 {
		return
	}
	if t.sel == nil {
		at := terminal.Point{Line: lines[0].ID}
		if t.view.Cursor.Visible && t.view.CursorLine >= at.Line && t.view.CursorLine <= lines[len(lines)-1].ID {
			at = terminal.Point{Line: t.view.CursorLine, Column: t.view.Cursor.Column}
		}
		t.sel = &terminal.Selection{Anchor: at, Head: at, Mode: t.selMode}
	}
	t.top = s.moveSelection(t.sel, move, t.top, int64(len(lines)))
	t.follow = false
}

func keyText(e key.Event) string {
	if e.Name == key.NameSpace {
		return " "
	}
	if len([]rune(string(e.Name))) != 1 {
		return ""
	}
	return strings.ToLower(string(e.Name))
}

func terminalModifiers(m key.Modifiers) terminal.Modifiers {
	var out terminal.Modifiers
	if m.Contain(key.ModShift) {
		out |= terminal.ModShift
	}
	if m.Contain(key.ModAlt) {
		out |= terminal.ModAlt
	}
	if m.Contain(key.ModCtrl) {
		out |= terminal.ModCtrl
	}
	return out
}

func (t *Terminal) paste(s *termSession, e transfer.DataEvent) {
	r := e.Open()
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, pasteLimit+1))
	t.pasteText(s, string(data), err)
}

func (t *Terminal) pointer(gtx layout.Context, s *termSession, e pointer.Event) {
	if e.Kind == pointer.Scroll {
		if s.reportsMouse() {
			at := t.cellAt(e.Position)
			t.input(s, s.encodeMouse(wheelEvent(e, at, s.screenTop())))
			return
		}
		t.scroll(e.Scroll.Y)
		return
	}
	at := t.cellAt(e.Position)
	if s.reportsMouse() {
		t.input(s, s.encodeMouse(mouseEvent(e, at, s.screenTop())))
		return
	}
	t.selectAt(gtx, at, e.Kind)
}

func (t *Terminal) selectAt(gtx layout.Context, at terminal.Point, kind pointer.Kind) {
	switch kind {
	case pointer.Press:
		gtx.Execute(key.FocusCmd{Tag: &t.viewport})
		t.sel = &terminal.Selection{Anchor: at, Head: at, Mode: t.selMode}
	case pointer.Drag:
		if t.sel != nil {
			t.sel.Head = at
		}
	case pointer.Release:
		if t.sel != nil && t.sel.Anchor == t.sel.Head {
			t.sel = nil
		}
	case pointer.Cancel, pointer.Move, pointer.Enter, pointer.Leave, pointer.Scroll:
	}
}

func (t *Terminal) scrollRowHeight() float32 {
	if t.cell.Y > 0 {
		return float32(t.cell.Y)
	}
	return float32(theme.SizeSmall)
}

func (t *Terminal) scroll(dy float32) {
	if dy == 0 {
		return
	}
	if (dy < 0 && t.scrollCarry > 0) || (dy > 0 && t.scrollCarry < 0) {
		t.scrollCarry = 0
	}
	t.scrollCarry += dy / t.scrollRowHeight()
	steps := int64(t.scrollCarry)
	if steps == 0 {
		return
	}
	t.scrollCarry -= float32(steps)
	t.top += steps
	if t.session != nil {
		first, end := t.session.history()
		maxTop := max(first, end-int64(len(t.view.Lines)))
		t.top = min(max(t.top, first), maxTop)
	}
	if steps < 0 {
		t.follow = false
	} else {
		t.follow = t.atBottom()
	}
}

func (t *Terminal) atBottom() bool {
	if t.session == nil {
		return true
	}
	return t.top+int64(len(t.view.Lines)) >= t.session.lineEnd()
}

func (t *Terminal) cellAt(pos f32.Point) terminal.Point {
	if t.cell.X <= 0 || t.cell.Y <= 0 || len(t.view.Lines) == 0 {
		return terminal.Point{}
	}
	row := max(0, min(int(pos.Y)/t.cell.Y, len(t.view.Lines)-1))
	return terminal.Point{Line: t.view.Lines[row].ID, Column: max(0, int(pos.X)/t.cell.X)}
}

func mouseEvent(e pointer.Event, at terminal.Point, screenTop int64) terminal.MouseEvent {
	ev := terminal.MouseEvent{Column: at.Column, Row: max(0, int(at.Line-screenTop)), Button: mouseButton(e.Buttons), Modifiers: terminalModifiers(e.Modifiers)}
	switch e.Kind {
	case pointer.Release:
		ev.Action = terminal.MouseRelease
	case pointer.Drag:
		ev.Action = terminal.MouseMotion
	case pointer.Press, pointer.Cancel, pointer.Move, pointer.Enter, pointer.Leave, pointer.Scroll:
		ev.Action = terminal.MousePress
	}
	return ev
}

func wheelEvent(e pointer.Event, at terminal.Point, screenTop int64) terminal.MouseEvent {
	button := terminal.MouseWheelDown
	if e.Scroll.Y < 0 {
		button = terminal.MouseWheelUp
	}
	return terminal.MouseEvent{Column: at.Column, Row: max(0, int(at.Line-screenTop)), Button: button, Action: terminal.MousePress, Modifiers: terminalModifiers(e.Modifiers)}
}

func mouseButton(b pointer.Buttons) terminal.MouseButton {
	switch {
	case b.Contain(pointer.ButtonSecondary):
		return terminal.MouseRight
	case b.Contain(pointer.ButtonTertiary):
		return terminal.MouseMiddle
	default:
		return terminal.MouseLeft
	}
}
