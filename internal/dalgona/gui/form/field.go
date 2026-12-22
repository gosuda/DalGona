//go:build gui

package form

import (
	"errors"

	"gioui.org/io/event"
	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/editor"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type Field struct {
	ID          platform.NodeID
	Label       string
	Placeholder string
	Hint        string
	Fault       string
	Policy      textinput.Policy
	Secret      bool
	input       *editor.Editor
	source      *platform.EditorInput
}

type Events struct {
	Changed bool
	Submit  bool
}

func (f *Field) Ensure() *editor.Editor {
	if f.input == nil {
		source := platform.NewEditorInput()
		input, err := editor.New(f.Policy, textinput.Draft{}, source)
		if err != nil {
			f.Fault = FaultNotice(err, f.Policy)
			return nil
		}
		if f.Policy.Lines == textinput.MultiLine {
			input.BreakOnReturn()
		}
		if f.Secret {
			input.Mask = '•'
		}
		f.input, f.source = input, source
	}
	return f.input
}

func (f *Field) Text() string {
	if f.input == nil {
		return ""
	}
	return f.input.Draft().Text
}

func (f *Field) Composing() bool {
	return f.input != nil && f.input.Composing()
}

func (f *Field) Focused(gtx layout.Context) bool {
	return f.input != nil && gtx.Focused(f.input.Tag())
}

func (f *Field) Clear() {
	if f.input != nil {
		if err := f.input.SetDraft(textinput.Draft{}); err != nil {
			f.input, f.source = nil, nil
		} else {
			f.input.TakeRejected()
		}
	}
	f.Fault = ""
}

func (f *Field) Set(text string) {
	if text == "" {
		f.Clear()
		return
	}
	if input := f.Ensure(); input != nil {
		at := textinput.Range{Start: len(text), End: len(text)}
		if err := input.SetDraft(textinput.Draft{Text: text, Selection: at}); err != nil {
			f.reject(err)
			return
		}
		input.TakeRejected()
		f.Fault = ""
	}
}

func (f *Field) Update(gtx layout.Context, dismiss func()) Events {
	var out Events
	input := f.Ensure()
	for input != nil {
		e, ok := input.Update(gtx)
		if !ok {
			break
		}
		switch e.Kind {
		case editor.Change:
			f.Fault, out.Changed = "", true
		case editor.Rejected:
			f.reject(e.Err)
		case editor.Submit:
			out.Submit = true
		case editor.Cancel:
			dismiss()
		case editor.Key:
		}
	}
	return out
}

func (f *Field) reject(err error) {
	if f.Secret {
		f.input.TakeRejected()
	}
	f.Fault = FaultNotice(err, f.Policy)
}

func FaultNotice(err error, policy textinput.Policy) string {
	reason, ok := errors.AsType[textinput.Reason](err)
	if !ok {
		return err.Error()
	}
	switch reason {
	case textinput.InvalidEncoding:
		return "This text has an incomplete character. Retype the last character."
	case textinput.DisallowedControl:
		return "This text has a NUL character. Remove it to continue."
	case textinput.LineBreakNotAllowed:
		return "This field takes one line. Paste or drop text without line breaks."
	case textinput.InvalidOffset:
		return "The selection no longer matches the text. Select it again."
	case textinput.TextTooLarge:
		return messages.FieldLimit(policy.Limit.Max, unitName(policy.Limit.Unit))
	}
	return string(reason)
}

func unitName(unit textinput.Unit) string {
	switch unit {
	case textinput.Bytes:
		return "byte"
	case textinput.UTF16Units:
		return "UTF-16 unit"
	case textinput.Scalars:
		return "character"
	}
	panic("unknown text limit unit")
}

func (f *Field) Layout(gtx layout.Context, register func(event.Tag), env Env) layout.Dimensions {
	p := env.FormPalette()
	input := f.Ensure()
	if input == nil {
		return chrome.DrawText(gtx, env.FormShaper(), chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightStrong, Size: theme.SizeBody, Leading: theme.LeadingBody, Tracking: theme.TrackingBody, Color: p.FailedText}, f.Fault)
	}
	f.source.Clipboard, f.source.Wake = env.FormClipboard(), env.FormWake()
	if gtx.Enabled() {
		register(input.Tag())
	}
	field := chrome.Field{ID: f.ID, Palette: p, Label: f.Label, Placeholder: f.Placeholder, Hint: f.Hint, Error: f.Fault}
	return field.Layout(gtx, env.FormShaper(), input, f.reject)
}
