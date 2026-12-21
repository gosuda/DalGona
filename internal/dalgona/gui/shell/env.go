//go:build gui

package shell

import (
	"image"

	"gioui.org/io/event"
	"gioui.org/layout"
	"gioui.org/text"

	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type Env struct {
	Theme            theme.Name
	Shaper           *text.Shaper
	View             *state.View
	Submit           func(state.Intent)
	Window           state.WindowID
	Thread           state.ThreadKey
	Navigate         func(state.ThreadKey)
	Open             func(Route)
	Close            func()
	CloseWindow      func()
	Quote            func(string)
	Announce         func(platform.Announcement)
	Clipboard        func() platform.ClipboardReader
	Wake             func()
	Still            bool
	Opaque           bool
	Inactive         bool
	Modal            bool
	Docked           bool
	EnterProgress    *float32
	CaptureEnter     func(card, scrim image.Rectangle)
	PointerDismiss   func()
	InspectionWidth  int
	NextRequest      func(layout.Context) (layout.Dimensions, event.Tag)
	Deciding         bool
	TextInputFocused bool
	ComposerHeight   int
	CompletionHeight int
	FindRequested    bool
}

func (env Env) FormPalette() theme.Palette {
	return env.Theme.Palette()
}

func (env Env) FormHue() theme.Hue {
	return env.Theme.Point(env.Thread.Thread)
}

func (env Env) FormShaper() *text.Shaper {
	return env.Shaper
}

func (env Env) FormClipboard() func() platform.ClipboardReader {
	return env.Clipboard
}

func (env Env) FormWake() func() {
	return env.Wake
}

func (env Env) FormStill() bool {
	return env.Still
}

func (env Env) FormDocked() bool {
	return env.Docked
}

type FindOpener interface {
	OpenFind()
}

type ReaderControls interface {
	ReaderInset(gtx layout.Context) int
}

type TextInputOwner interface {
	TextInputFocused(gtx layout.Context) bool
}

type ModalOwner interface {
	ModalActive() bool
}

type SessionIndicator interface {
	ActiveSession() bool
}

type LeaveGuard interface {
	RequestLeave(next Route) bool
}

type Quoter interface {
	InsertQuote(snippet string)
}

type Route struct {
	Panel   string
	Thread  state.ThreadKey
	Turn    string
	Context string
}
