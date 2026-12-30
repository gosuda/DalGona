//go:build gui

package transcript

import (
	"image"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestDetachedExpandedFailedCallKeepsExitDiagnosticAndCopyWhileSiblingStreams(t *testing.T) {
	const command = "make check"
	output := "first fault\n" + strings.Repeat("tail line\n", 40) + "tail end"
	withTranscript(t, func(d *daemon) []rpc.HistoryTurn {
		return failedCallHistory(d, command, output)
	}, func(t *testing.T, h *harness) {
		newDetachedFailedCall(h, command, output).run()
	})
}

func failedCallHistory(d *daemon, command, output string) []rpc.HistoryTurn {
	return []rpc.HistoryTurn{frozenTurn("old", rpc.StatusCompleted,
		d.header("asker", rpc.KindUser, nil, fieldData{name: "text", data: "detached anchor question"}),
		d.header("message", rpc.KindAgent, nil, fieldData{name: "text", data: strings.Repeat("paragraph\n\n", 60)}),
		d.header("cmd", rpc.KindCommand, map[string]any{"status": rpc.StatusFailed, "exitCode": 17, "durationMs": 531},
			fieldData{name: "command", data: command}, fieldData{name: "aggregatedOutput", data: output}),
		d.header("reply", rpc.KindAgent, nil, fieldData{name: "text", data: strings.Repeat("aftermath\n\n", 8)}))}
}

type detachedFailedCall struct {
	h        *harness
	p        *pane
	viewport image.Rectangle
	command  string
	output   string
}

func newDetachedFailedCall(h *harness, command, output string) *detachedFailedCall {
	return &detachedFailedCall{
		h:        h,
		p:        h.tr.panes[h.key],
		viewport: image.Rectangle{Max: h.size},
		command:  command,
		output:   output,
	}
}

func (f *detachedFailedCall) run() {
	f.h.settle()
	f.expandFailedCall()
	f.streamSiblingWhileDetached()
	f.copyWholeFailedCall()
}

func (f *detachedFailedCall) expandFailedCall() {
	f.h.t.Helper()
	if !f.scrollUpUntilVisible(f.failedHeaderVisible) {
		f.h.t.Fatalf("setup: detached reader never reached the collapsed failed call; labels=%q offset=%v following=%v",
			f.h.labels(), f.p.vp.Offset(), f.p.vp.Following())
	}
	f.assertFailedHeader("collapsed")
	if f.h.has("tail end") {
		f.h.t.Fatal("failed call opened its output tail without disclosure")
	}
	if !f.detailsToggleVisible() {
		f.h.t.Fatalf("setup: failed call toggle is not on its row; labels=%q", f.h.labels())
	}
	f.h.click("Details")
	f.h.settle()
	if f.p.vp.Following() {
		f.h.t.Fatal("expanding the failed call re-attached the reader to the tail")
	}
	if !f.scrollDownUntilVisible(f.tailVisible) {
		f.h.t.Fatalf("expanded failed call never showed its last line; labels=%q offset=%v following=%v",
			f.h.labels(), f.p.vp.Offset(), f.p.vp.Following())
	}
	if !f.scrollUpUntilVisible(f.failedHeaderVisible) {
		f.h.t.Fatalf("expanded failed call header never became visible again; labels=%q offset=%v following=%v",
			f.h.labels(), f.p.vp.Offset(), f.p.vp.Following())
	}
	f.assertFailedHeader("expanded")
}

func (f *detachedFailedCall) streamSiblingWhileDetached() {
	f.h.t.Helper()
	before := f.p.vp.Offset()
	f.startStreamingSibling()
	f.h.settle()
	if f.p.rows[identity(f.h.key, "live", "sib")] == nil {
		f.h.t.Fatal("streamed sibling row is absent")
	}
	if f.p.vp.Following() || f.p.vp.Offset() != before {
		f.h.t.Fatalf("streamed sibling moved the detached reader from %v following=%v", before, f.p.vp.Following())
	}
	f.assertFailedHeader("after sibling streaming")
	if !f.scrollDownUntilVisible(f.siblingHeaderVisible) {
		f.h.t.Fatalf("streamed sibling is not reachable; labels=%q offset=%v following=%v",
			f.h.labels(), f.p.vp.Offset(), f.p.vp.Following())
	}
	if f.h.has("sibling progress") {
		f.h.t.Fatal("streamed sibling opened its output without disclosure")
	}
	if f.p.expanded[identity(f.h.key, "live", "sib")] {
		f.h.t.Fatal("streamed sibling expanded without disclosure")
	}
}

func (f *detachedFailedCall) startStreamingSibling() {
	f.h.d.event(f.h.key.Thread, "turn/started", map[string]any{"turn": map[string]any{"id": "live", "status": rpc.StatusInProgress}})
	f.h.d.mu.Lock()
	sibling := f.h.d.headerLocked("sib", rpc.KindCommand, map[string]any{"status": rpc.StatusInProgress},
		fieldData{name: "command", data: "make sibling"})
	f.h.d.mu.Unlock()
	publishLiveTail(f.h, sibling, "sibling progress\n")
}

func (f *detachedFailedCall) copyWholeFailedCall() {
	f.h.t.Helper()
	if !f.scrollUpUntilVisible(f.openFullTextVisible) {
		f.h.t.Fatalf("failed call full text action never became visible; labels=%q offset=%v following=%v",
			f.h.labels(), f.p.vp.Offset(), f.p.vp.Following())
	}
	f.h.click("Open full text")
	f.h.frame()
	f.h.settleUntil("first fault")
	f.h.expect("Full text", "Copy all")
	if !f.buttonVisible("Copy all") {
		f.h.t.Fatalf("copy all action is not visible; labels=%q", f.h.labels())
	}
	f.h.click("Copy all")
	waitReviewWork(f.h)
	if _, data, ok := f.h.router.WriteClipboard(); !ok || string(data) != f.command+"\n\n"+f.output {
		f.h.t.Fatalf("copied failed call changed after detachment and sibling streaming: %q", data)
	}
}

func (f *detachedFailedCall) assertFailedHeader(phase string) {
	f.h.t.Helper()
	for _, label := range []string{"Failed", "exit 17", "first fault", "$ make check"} {
		if got := f.countInRow("old", "cmd", label); got != 1 {
			f.h.t.Fatalf("%s: label %q on the failed row = %d, want 1; labels=%q offset=%v following=%v",
				phase, label, got, f.h.labels(), f.p.vp.Offset(), f.p.vp.Following())
		}
	}
}

func (f *detachedFailedCall) scrollUpUntilVisible(visible func() bool) bool {
	return f.scrollUntilVisible(-f.scrollStep(), visible)
}

func (f *detachedFailedCall) scrollDownUntilVisible(visible func() bool) bool {
	return f.scrollUntilVisible(f.scrollStep(), visible)
}

func (f *detachedFailedCall) scrollStep() float32 {
	return max(1, float32(f.viewport.Dy())/5)
}

func (f *detachedFailedCall) scrollUntilVisible(dy float32, visible func() bool) bool {
	for !visible() {
		before := f.p.vp.Offset()
		f.h.scroll(dy)
		if f.p.vp.Offset() == before {
			break
		}
	}
	return visible()
}

func (f *detachedFailedCall) failedHeaderVisible() bool {
	return !f.p.vp.Following() &&
		f.countInRow("old", "cmd", "exit 17") >= 1 &&
		f.countInRow("old", "cmd", "first fault") >= 1
}

func (f *detachedFailedCall) tailVisible() bool {
	return f.h.has("tail end")
}

func (f *detachedFailedCall) siblingHeaderVisible() bool {
	return f.countInRow("live", "sib", "$ make sibling") >= 1
}

func (f *detachedFailedCall) detailsToggleVisible() bool {
	return f.buttonVisible("Details") && f.countInRow("old", "cmd", "Details") >= 1
}

func (f *detachedFailedCall) openFullTextVisible() bool {
	return f.buttonVisible("Open full text")
}

func (f *detachedFailedCall) buttonVisible(label string) bool {
	n, ok := f.h.button(label)
	return ok && f.inViewport(n.Desc.Bounds)
}

func (f *detachedFailedCall) countInRow(turn, item, label string) int {
	count := 0
	for _, n := range f.h.nodes {
		if n.Desc.Label == label && f.inViewport(n.Desc.Bounds) && f.onRow(turn, item, n.Desc.Bounds) {
			count++
		}
	}
	return count
}

func (f *detachedFailedCall) onRow(turn, item string, bounds image.Rectangle) bool {
	id := identity(f.h.key, turn, item)
	for _, pl := range f.p.placed {
		if pl.row != nil && pl.row.id == id &&
			bounds.Min.Y >= pl.y && bounds.Max.Y <= pl.y+pl.height {
			return true
		}
	}
	return false
}

func (f *detachedFailedCall) inViewport(bounds image.Rectangle) bool {
	return !bounds.Empty() && bounds.In(f.viewport)
}
