//go:build gui

package chrome

import (
	"testing"
	"time"

	"gioui.org/layout"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestShortReversalDoesNotRestartFullDuration(t *testing.T) {
	r := newRig(t)
	var tr Transition
	var value float32
	draw := func(gtx layout.Context) layout.Dimensions { value = tr.Value(gtx, false); return layout.Dimensions{} }
	tr.Jump(0)
	tr.Set(1, false)
	r.frame(draw)
	r.now = r.now.Add(16 * time.Millisecond)
	r.frame(draw)
	previous := value
	tr.Set(0, false)
	r.frame(draw)
	if previous <= 0 || previous >= 0.5 || value != previous {
		t.Fatalf("reversal jumped from %v to %v", previous, value)
	}
	r.now = r.now.Add(theme.MotionEnter / 2)
	_, woke := r.frame(draw)
	r.wantScalar("short reversal still moving after half duration", woke, false, value, 0)
}

func TestExitReopensAtLastScaleAndStopsUnderReducedMotion(t *testing.T) {
	r := newRig(t)
	var motion EnterMotion
	var scale, opacity float32
	exit, still := false, false
	draw := func(gtx layout.Context) layout.Dimensions {
		if exit {
			opacity = motion.Exit(gtx, still)
		}
		scale = motion.Scale(gtx, still)
		return layout.Dimensions{}
	}
	motion.Trigger()
	r.frame(draw)
	r.now = r.now.Add(theme.MotionEnter)
	r.frame(draw)
	exit = true
	r.frame(draw)
	r.now = r.now.Add(16 * time.Millisecond)
	_, woke := r.frame(draw)
	previous := scale
	r.wantScalarBetween("exit scale", woke, previous, theme.EnterScale, 1)
	exit = false
	motion.Trigger()
	_, woke = r.frame(draw)
	r.wantScalar("reopen", woke, true, scale, previous)
	still = true
	_, woke = r.frame(draw)
	r.wantScalar("reduced entry", woke, false, scale, 1)
	exit = true
	_, woke = r.frame(draw)
	r.wantScalar("reduced exit", woke, false, opacity, 0)
	exit = false
	motion.Trigger()
	r.frame(draw)
	exit, still = true, false
	r.frame(draw)
	r.now = r.now.Add(theme.MotionEnter)
	_, woke = r.frame(draw)
	r.wantScalar("settled exit", woke, false, opacity, 0)
}

func TestClosingDistanceBoundsTheLastFrame(t *testing.T) {
	r := newRig(t)
	for _, progress := range []float32{0.25, 0.5, 0.9, 1} {
		var motion EnterMotion
		motion.progress.Jump(progress)
		var opacity float32
		closeFrame := func(gtx layout.Context) layout.Dimensions {
			opacity = motion.Exit(gtx, false)
			return layout.Dimensions{}
		}
		_, woke := r.frame(closeFrame)
		r.wantScalar("exit start", woke, true, opacity, progress)
		duration := time.Duration(float64(theme.MotionQuick) * float64(progress))
		r.now = r.now.Add(duration / 2)
		_, woke = r.frame(closeFrame)
		r.wantScalarBetween("exit midpoint", woke, opacity, 0, progress)
		r.now = r.now.Add(duration - duration/2)
		_, woke = r.frame(closeFrame)
		r.wantScalar("exit deadline", woke, false, opacity, 0)
		assertSettledFrames(t, r, closeFrame, &opacity, 0)
	}
}

func TestInterruptedEntryKeepsTheDisplayedScale(t *testing.T) {
	r := newRig(t)
	var motion EnterMotion
	var scale float32
	draw := func(gtx layout.Context) layout.Dimensions {
		scale = motion.Scale(gtx, false)
		return layout.Dimensions{}
	}
	motion.Trigger()
	r.frame(draw)
	r.now = r.now.Add(theme.MotionEnter / 4)
	_, woke := r.frame(draw)
	r.wantScalarBetween("enter", woke, scale, theme.EnterScale, 1)
	last := scale
	motion.Trigger()
	_, woke = r.frame(draw)
	r.wantScalar("repeat entry", woke, true, scale, last)
	r.now = r.now.Add(2 * theme.MotionEnter)
	r.frame(func(gtx layout.Context) layout.Dimensions {
		motion.Exit(gtx, false)
		return draw(gtx)
	})
	if scale != last {
		t.Fatalf("first exit frame after pause jumped from %v to %v", last, scale)
	}
	r.now = r.now.Add(theme.MotionQuick / 4)
	r.frame(draw)
	last = scale
	r.now = r.now.Add(theme.MotionEnter)
	motion.Trigger()
	_, woke = r.frame(draw)
	r.wantScalar("resume during exit", woke, true, scale, last)
	r.now = r.now.Add(theme.MotionEnter)
	assertSettledFrames(t, r, draw, &scale, 1)
}
