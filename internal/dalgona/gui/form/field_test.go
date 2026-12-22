//go:build gui

package form_test

import (
	"image"
	"slices"
	"testing"

	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
)

type fieldBatch struct {
	lines  textinput.Lines
	start  string
	caret  int
	sel    textinput.Range
	events []event.Event
}

func (b fieldBatch) run(t *testing.T) (form.Events, textinput.Draft, string) {
	t.Helper()
	r := newRig(t, image.Pt(640, 160), 1)
	field := form.Field{
		Label:  "Note",
		Policy: textinput.Policy{Lines: b.lines, Limit: textinput.Limit{Unit: textinput.Bytes, Max: 100}},
	}
	var got form.Events
	draw := func(gtx layout.Context) layout.Dimensions {
		got = field.Update(gtx, func() { t.Fatal("editing dismissed the field") })
		return field.Layout(gtx, func(event.Tag) {}, r.env())
	}
	field.Set(b.start)
	editor := field.Ensure()
	at := textinput.Range{Start: b.caret, End: b.caret}
	if b.sel.End > b.sel.Start {
		at = b.sel
	}
	if err := editor.Select(at); err != nil {
		t.Fatal(err)
	}
	r.router.Source().Execute(key.FocusCmd{Tag: editor.Tag()})
	r.frame(draw)
	r.router.Queue(b.events...)
	r.frame(draw)
	_, copied, _ := r.router.WriteClipboard()
	return got, editor.Draft(), string(copied)
}

func TestFieldReturnBreaksLineInItsNativeBatch(t *testing.T) {
	for _, tc := range []struct {
		lines  textinput.Lines
		edit   int
		want   string
		submit bool
	}{
		{textinput.MultiLine, 2, "a\nb", false},
		{textinput.SingleLine, 1, "ab", true},
	} {
		batch := fieldBatch{lines: tc.lines, start: "a", caret: 1, events: []event.Event{
			key.Event{Name: key.NameReturn, State: key.Press},
			key.EditEvent{Range: key.Range{Start: tc.edit, End: tc.edit}, Text: "b"},
			key.SelectionEvent{Start: tc.edit + 1, End: tc.edit + 1},
		}}
		got, draft, _ := batch.run(t)
		want := textinput.Draft{Text: tc.want, Selection: textinput.Range{Start: len(tc.want), End: len(tc.want)}}
		if draft != want || got.Submit != tc.submit || !got.Changed {
			t.Errorf("lines %v produced %+v events %+v, want %+v with submit=%t", tc.lines, draft, got, want, tc.submit)
		}
	}
}

func TestFieldMotionAndReturnKeepBatchOrder(t *testing.T) {
	left := key.Event{Name: key.NameLeftArrow, State: key.Press}
	right := key.Event{Name: key.NameRightArrow, State: key.Press}
	ret := key.Event{Name: key.NameReturn, State: key.Press}
	selectLeft := key.Event{Name: key.NameLeftArrow, State: key.Press, Modifiers: key.ModShift}
	for _, tc := range []struct {
		name, start string
		caret       int
		keys        []event.Event
		want        string
		offset      int
		copied      string
	}{
		{"left-return", "ab", 2, []event.Event{left, ret}, "a\nb", 2, ""},
		{"return-left", "ab", 2, []event.Event{ret, left}, "ab\n", 2, ""},
		{"right-return", "ab", 1, []event.Event{right, ret}, "ab\n", 3, ""},
		{"delete-backward-return", "ab", 2, []event.Event{key.Event{Name: key.NameDeleteBackward, State: key.Press}, ret}, "a\n", 2, ""},
		{"home-return", "ab", 2, []event.Event{key.Event{Name: key.NameHome, State: key.Press}, ret}, "\nab", 1, ""},
		{"shift-left-return", "ab", 2, []event.Event{selectLeft, ret}, "a\n", 2, ""},
		{"word-left-return", "ab cd", 5, []event.Event{key.Event{Name: key.NameLeftArrow, State: key.Press, Modifiers: key.ModShortcutAlt}, ret}, "ab \ncd", 4, ""},
		{"down-return", "ab\ncd", 1, []event.Event{key.Event{Name: key.NameDownArrow, State: key.Press}, ret}, "ab\nc\nd", 5, ""},
		{"end-return", "ab\ncd", 0, []event.Event{key.Event{Name: key.NameEnd, State: key.Press}, ret}, "ab\n\ncd", 3, ""},
		{"combining-mark", "a\u0301b", 0, []event.Event{right, ret}, "a\u0301\nb", len("a\u0301\n"), ""},
		{"select-all", "ab", 2, []event.Event{key.Event{Name: "A", State: key.Press, Modifiers: key.ModShortcut}, ret}, "\n", 1, ""},
		{"cut", "ab", 2, []event.Event{selectLeft, key.Event{Name: "X", State: key.Press, Modifiers: key.ModShortcut}, ret}, "a\n", 2, "b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			batch := fieldBatch{lines: textinput.MultiLine, start: tc.start, caret: tc.caret, events: tc.keys}
			got, draft, copied := batch.run(t)
			want := textinput.Draft{Text: tc.want, Selection: textinput.Range{Start: tc.offset, End: tc.offset}}
			if draft != want || got.Submit || !got.Changed {
				t.Errorf("batch produced %+v events %+v, want %+v without submitting", draft, got, want)
			}
			if copied != tc.copied {
				t.Errorf("clipboard = %q, want %q", copied, tc.copied)
			}
		})
	}
}

func TestFieldNativeCutThenStaleEditKeepsTail(t *testing.T) {
	cut := key.Event{Name: "X", State: key.Press, Modifiers: key.ModShortcut}
	staleInsert := []event.Event{
		cut,
		key.EditEvent{Range: key.Range{Start: 1, End: 3}, Text: "x"},
		key.SelectionEvent{Start: 2, End: 2},
	}
	batch := fieldBatch{
		lines:  textinput.MultiLine,
		start:  "abcde",
		sel:    textinput.Range{Start: 1, End: 3},
		events: staleInsert,
	}
	got, draft, copied := batch.run(t)
	want := textinput.Draft{Text: "axde", Selection: textinput.Range{Start: 2, End: 2}}
	if draft != want || copied != "bc" || got.Submit || !got.Changed {
		t.Errorf("Shortcut+X, Edit[1,3] x, Selection[2,2] in one batch produced draft %+v copied %q events %+v, want %+v copied bc", draft, copied, got, want)
	}
	undoEvents := slices.Clone(staleInsert)
	undoEvents = append(undoEvents, key.Event{Name: "Z", State: key.Press, Modifiers: key.ModShortcut})
	undoBatch := fieldBatch{
		lines:  textinput.MultiLine,
		start:  "abcde",
		sel:    textinput.Range{Start: 1, End: 3},
		events: undoEvents,
	}
	got, draft, copied = undoBatch.run(t)
	wantUndo := textinput.Draft{Text: "ade", Selection: textinput.Range{Start: 1, End: 1}}
	if draft != wantUndo || copied != "bc" || got.Submit || !got.Changed {
		t.Errorf("Shortcut+X, Edit[1,3] x, Selection[2,2], Shortcut+Z in one batch produced draft %+v copied %q events %+v, want %+v copied bc", draft, copied, got, wantUndo)
	}
}

func TestFieldLeftAndWordLeftTypeAtOldNativeCursor(t *testing.T) {
	for _, tc := range []struct {
		name      string
		start     string
		caret     int
		move      event.Event
		edit      key.Range
		selection int
		want      string
		offset    int
	}{
		{"left", "ab", 2, key.Event{Name: key.NameLeftArrow, State: key.Press}, key.Range{Start: 2, End: 2}, 3, "axb", 2},
		{"word-left", "ab cd", 5, key.Event{Name: key.NameLeftArrow, State: key.Press, Modifiers: key.ModShortcutAlt}, key.Range{Start: 5, End: 5}, 6, "ab xcd", 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			batch := fieldBatch{
				lines: textinput.MultiLine,
				start: tc.start,
				caret: tc.caret,
				events: []event.Event{
					tc.move,
					key.EditEvent{Range: tc.edit, Text: "x"},
					key.SelectionEvent{Start: tc.selection, End: tc.selection},
				},
			}
			got, draft, _ := batch.run(t)
			want := textinput.Draft{Text: tc.want, Selection: textinput.Range{Start: tc.offset, End: tc.offset}}
			if draft != want || got.Submit || !got.Changed {
				t.Errorf("%s then Edit[%d,%d] x, Selection[%d,%d] at the old cursor produced draft %+v events %+v, want %+v", tc.name, tc.edit.Start, tc.edit.End, tc.selection, tc.selection, draft, got, want)
			}
		})
	}
}

func TestFieldKoreanCommitThenLeftInSameBatch(t *testing.T) {
	batch := fieldBatch{
		lines: textinput.MultiLine,
		start: "ab",
		caret: 2,
		events: []event.Event{
			key.EditEvent{Range: key.Range{Start: 2, End: 2}, Text: "ㅎ"},
			key.CompositionEvent{Start: 2, End: 3},
			key.SelectionEvent{Start: 3, End: 3},
			key.EditEvent{Range: key.Range{Start: 2, End: 3}, Text: "한"},
			key.CompositionEvent{Start: 2, End: 3},
			key.SelectionEvent{Start: 3, End: 3},
			key.EditEvent{Range: key.Range{Start: 2, End: 3}, Text: "한"},
			key.CompositionEvent{Start: -1, End: -1},
			key.SelectionEvent{Start: 3, End: 3},
			key.Event{Name: key.NameLeftArrow, State: key.Press},
		},
	}
	got, draft, _ := batch.run(t)
	want := textinput.Draft{Text: "ab한", Selection: textinput.Range{Start: 2, End: 2}}
	if draft != want || got.Submit || !got.Changed {
		t.Errorf("Korean preedit, commit and independent Left in one batch produced draft %+v events %+v, want %+v without submitting", draft, got, want)
	}
}
