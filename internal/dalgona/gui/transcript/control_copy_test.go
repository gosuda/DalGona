//go:build gui

package transcript

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gioui.org/io/key"
	"gioui.org/io/pointer"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

const controlAnswer = "bell\a back\b vt\v ff\f esc\x1b[31mred\x1b[0m osc\x1b]0;title\a del\x7f csi\u009b2J nul\x00 mayonnaise has been added, continue whisking until the mixtu"

func promptedAnswer(answer string) func(d *daemon) []rpc.HistoryTurn {
	return func(d *daemon) []rpc.HistoryTurn {
		return []rpc.HistoryTurn{
			frozenTurn("u1", rpc.StatusCompleted,
				d.header("p1", rpc.KindUser, nil, fieldData{name: "text", data: "first prompt"}),
				d.header("a1", rpc.KindAgent, nil, fieldData{name: "text", data: answer})),
			frozenTurn("u2", rpc.StatusCompleted,
				d.header("p2", rpc.KindUser, nil, fieldData{name: "text", data: "last prompt"})),
		}
	}
}

func (h *harness) selectBetween(from, to string) {
	h.t.Helper()
	h.router.Source().Execute(key.FocusCmd{Tag: h.tr.FocusTag()})
	h.frame()
	h.keyPress(key.NameEscape, 0)
	h.tap(h.textPoint(from))
	end := h.textPoint(to)
	h.router.Queue(
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: end, Modifiers: key.ModShift},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: end, Modifiers: key.ModShift},
	)
	h.frame()
}

func (h *harness) selectEverything() {
	h.t.Helper()
	h.router.Source().Execute(key.FocusCmd{Tag: h.tr.FocusTag()})
	h.frame()
	h.keyPress("A", key.ModShortcut)
}

func afterFirstByte(source, from, to string) string {
	return source[strings.Index(source, from)+1 : strings.Index(source, to)+1]
}

func TestSelectionOfAControlCharacterAnswerCopiesTheStoredBytes(t *testing.T) {
	answer := strings.Replace(controlAnswer, "\x00", "", 1)
	withTranscript(t, promptedAnswer(answer), func(t *testing.T, h *harness) {
		for _, shape := range []struct{ from, to, want string }{
			{"vt", "mayo", afterFirstByte(answer, "vt", "mayo")},
			{"first", "vt", "irst prompt\n\n" + answer[:strings.Index(answer, "vt")+1]},
			{"mayo", "last", answer[strings.Index(answer, "mayo")+1:] + "\n\nl"},
		} {
			h.selectBetween(shape.from, shape.to)
			h.keyPress("C", key.ModShortcut)
			assertActionClipboard(t, h, shape.want)
		}
		h.selectEverything()
		h.keyPress("C", key.ModShortcut)
		assertActionClipboard(t, h, "first prompt\n\n"+answer+"\n\nlast prompt")
		h.click("Copy Markdown")
		assertActionClipboard(t, h, answer)
	})
}

func (h *harness) expectRefusedCopy(action func()) {
	h.t.Helper()
	h.tr.notice = ""
	action()
	finishSelectionCopy(h.t, h)
	if mime, content, ok := h.router.WriteClipboard(); ok {
		h.t.Fatalf("a copy holding NUL wrote %q as %q", content, mime)
	}
	if h.tr.notice != "Copy failed: disallowed_control" {
		h.t.Fatalf("a copy holding NUL reported %q", h.tr.notice)
	}
}

func TestCopyHoldingNULIsRefusedAloneAndSaveKeepsTheBytes(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "answer.md")
	deps := Deps{Save: func(context.Context, platform.DialogRequest) (platform.DialogResult, error) {
		return platform.DialogResult{Files: []string{dest}}, nil
	}}
	withTranscriptDeps(t, "", deps, promptedAnswer(controlAnswer), func(t *testing.T, h *harness) {
		h.selectBetween("vt", "del")
		h.keyPress("C", key.ModShortcut)
		assertActionClipboard(t, h, afterFirstByte(controlAnswer, "vt", "del"))
		for _, shape := range [][2]string{{"del", "mayo"}, {"first", "mayo"}, {"vt", "last"}} {
			h.selectBetween(shape[0], shape[1])
			h.expectRefusedCopy(func() { h.keyPress("C", key.ModShortcut) })
		}
		h.selectEverything()
		h.expectRefusedCopy(func() { h.keyPress("C", key.ModShortcut) })
		h.expectRefusedCopy(func() { h.click("Copy Markdown") })
		h.click("Save Markdown")
		h.settleUntil("Saved the Markdown to " + dest)
	})
	if got, err := os.ReadFile(dest); err != nil || string(got) != controlAnswer {
		t.Fatalf("saved %q, err %v; want the stored bytes %q", got, err, controlAnswer)
	}
}

func TestStandInsOnScreenCopyAsTheStoredControls(t *testing.T) {
	const answer = "\u202eright to left\u202c \u200f\u200e \u2066isolated\u2069 egg yolk"
	const shown = "<U+202E>right to left<U+202C> <U+200F><U+200E> <U+2066>isolated<U+2069> egg yolk"
	withTranscript(t, promptedAnswer(answer), func(t *testing.T, h *harness) {
		h.expect(shown)
		h.selectBetween("left", "egg")
		h.keyPress("C", key.ModShortcut)
		assertActionClipboard(t, h, afterFirstByte(answer, "left", "egg"))
		h.selectEverything()
		h.keyPress("C", key.ModShortcut)
		assertActionClipboard(t, h, "first prompt\n\n"+answer+"\n\nlast prompt")
		h.click("Copy Markdown")
		assertActionClipboard(t, h, answer)
		h.expect(shown)
	})
}

func (h *harness) expectNothingCopied(state string) {
	h.t.Helper()
	h.keyPress("C", key.ModShortcut)
	if mime, content, ok := h.router.WriteClipboard(); ok {
		h.t.Fatalf("%s: copy wrote %q as %q", state, content, mime)
	}
}

func TestEmptySelectionOfAControlCharacterAnswerCopiesNothing(t *testing.T) {
	withTranscript(t, promptedAnswer(controlAnswer), func(t *testing.T, h *harness) {
		h.router.Source().Execute(key.FocusCmd{Tag: h.tr.FocusTag()})
		h.frame()
		h.expectNothingCopied("no selection")
		h.tap(h.textPoint("mayo"))
		h.expectNothingCopied("caret in the answer")
		h.selectBetween("vt", "del")
		h.keyPress(key.NameEscape, 0)
		h.expectNothingCopied("dismissed selection")
	})
}
