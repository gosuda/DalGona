//go:build gui

package platform

import (
	"runtime"
	"unicode/utf8"

	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/transfer"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/editinput"
)

type EditorInput struct {
	Clipboard     func() ClipboardReader
	Wake          func()
	UnmarkCommits bool

	paste pasteTransaction
	batch []event.Event
}

func NewEditorInput() *EditorInput {
	return &EditorInput{UnmarkCommits: runtime.GOOS == "darwin"}
}

type editorDrain struct {
	input          *EditorInput
	yield          func(event.Event) editinput.State
	target         editinput.Target
	ime            imeMirror
	native         key.Range
	selectionShift int
}

func (e *EditorInput) Drain(src input.Source, tag event.Tag, filters []event.Filter, initial editinput.State, yield func(event.Event) editinput.State) {
	filters = append(filters, PasteFilter(tag))
	for {
		ev, ok := src.Event(filters...)
		if !ok {
			break
		}
		e.batch = append(e.batch, ev)
	}
	if len(e.batch) == 0 {
		return
	}
	d := editorDrain{input: e, yield: yield, native: initial.Selection}
	d.rebase(initial)
	for i, ev := range e.batch {
		d.handle(ev, e.batch[i+1:])
	}
	d.settle()
	clear(e.batch)
	e.batch = e.batch[:0]
}

func (d *editorDrain) rebase(state editinput.State) {
	d.target = state.Target
	d.ime = imeMirror{
		text:      state.Shown,
		selection: state.Selection,
		region:    state.Mark,
		active:    state.Composing,
		ended:     d.ime.ended,
	}
	if state.Composing {
		draft := state.Draft
		d.ime.anchor = draft.Text[draft.Selection.Start:draft.Selection.End]
	}
}

func (d *editorDrain) handle(ev event.Event, rest []event.Event) {
	switch ev := ev.(type) {
	case key.EditEvent:
		d.edit(ev, nextComposition(rest))
	case key.CompositionEvent:
		d.mark(key.Range(ev))
	case key.SelectionEvent:
		d.selection(key.Range(ev))
	case key.SnippetEvent, key.FocusEvent:
		d.notify(ev)
	case key.Event:
		d.press(ev)
	case transfer.DataEvent:
		d.transfer(ev)
	}
}

func orderedRange(r key.Range) key.Range {
	return key.Range{Start: min(r.Start, r.End), End: max(r.Start, r.End)}
}

func (d *editorDrain) edit(ev key.EditEvent, next key.Range) {
	d.selectionShift = 0
	if d.ime.region.Start < 0 && next.Start < 0 && d.native != d.ime.selection && orderedRange(ev.Range) == orderedRange(d.native) {
		start := min(d.native.Start, d.native.End)
		ev.Range = orderedRange(d.ime.selection)
		d.selectionShift = ev.Range.Start - start
		end := start + utf8.RuneCountInString(ev.Text)
		d.native = key.Range{Start: end, End: end}
	}
	d.ime.edit(ev, next)
}

func (d *editorDrain) selection(r key.Range) {
	if r != d.native {
		d.selectionShift = 0
	}
	d.native = r
	d.ime.selection = key.Range{Start: r.Start + d.selectionShift, End: r.End + d.selectionShift}
	d.ime.dirty = true
	d.selectionShift = 0
}

func (d *editorDrain) notify(ev event.Event) {
	state := d.yield(ev)
	if !d.ime.dirty {
		d.rebase(state)
	}
	if focus, ok := ev.(key.FocusEvent); ok && !focus.Focus && d.ime.region.Start >= 0 {
		d.ime.active, d.ime.dirty = false, true
		d.settle()
	}
}

func (d *editorDrain) mark(r key.Range) {
	m := &d.ime
	if r.Start >= 0 {
		m.mark(r)
		return
	}
	m.dirty = true
	m.ended = m.ended || m.active
	m.active = false
	if m.region.Start < 0 || m.region.Start == m.region.End {
		return
	}
	if d.input.UnmarkCommits {
		m.region, m.anchor = noRuneRange, ""
		return
	}
	d.settle()
}

func (d *editorDrain) press(k key.Event) {
	if k.State != key.Press || d.ime.active {
		return
	}
	if d.ime.ended {
		d.ime.ended = false
		if k.Name == key.NameReturn || k.Name == key.NameEnter || k.Name == key.NameEscape || k.Name == key.NameTab {
			return
		}
	}
	d.settle()
	d.rebase(d.yield(k))
}

func (d *editorDrain) transfer(ev transfer.DataEvent) {
	if !d.input.paste.waiting {
		return
	}
	d.settle()
	d.rebase(d.yield(d.input.transferred(ev, d.target)))
}

func (d *editorDrain) settle() {
	m := &d.ime
	if !m.dirty {
		return
	}
	candidate, at := m.canonical()
	d.rebase(d.yield(editinput.Edit{
		Canonical: candidate,
		Shown:     m.text,
		Selection: m.selection,
		Mark:      m.region,
		Anchor:    textinput.Range{Start: at, End: at + len(m.anchor)},
		Active:    m.active,
	}))
}
