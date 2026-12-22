//go:build gui

package manage

import (
	"maps"
	"slices"
	"testing"
	"time"

	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
)

func watchPoint(t *testing.T) {
	t.Helper()
	held := map[time.Time]map[*form.Control]string{}
	pointShown = func(gtx layout.Context, a action) {
		frame := held[gtx.Now]
		if frame == nil {
			frame = map[*form.Control]string{}
			held[gtx.Now] = frame
		}
		if _, again := frame[a.ctl]; !again && len(frame) > 0 {
			t.Errorf("one frame shows the pointed action %q beside %q", a.label, slices.Sorted(maps.Values(frame)))
		}
		frame[a.ctl] = a.label
	}
	t.Cleanup(func() { pointShown = nil })
}
