//go:build gui

package transcript

import (
	"strconv"
	"strings"
	"testing"

	"gioui.org/io/key"
)

func quotedCodeText() string {
	var text strings.Builder
	text.WriteString("> ```go\n")
	for i := 1; i <= 12; i++ {
		text.WriteString("> x" + strconv.Itoa(i) + "\n")
	}
	text.WriteString("> ```\n> \n> tail")
	return text.String()
}

func TestFindRevealsNestedQuotedCode(t *testing.T) {
	withTranscript(t, assistantTurn(quotedCodeText()), func(t *testing.T, h *harness) {
		h.click("Collapse code")
		h.settle()
		h.click("Collapse quotation")
		h.settle()
		h.tap(h.textPoint("x1"))
		h.keyPress("F", key.ModShortcut)
		h.frame()
		h.expect("Close find")
		h.findQuery("x12")
		h.expect("1/1", "x12")
	})
}

func TestQuotedCodeHeaderFoldsOnlyItsCodeBlock(t *testing.T) {
	withTranscript(t, assistantTurn(quotedCodeText()), func(t *testing.T, h *harness) {
		h.expect("Collapse quotation", "Collapse code")
		h.click("Collapse code")
		h.settle()
		h.expect("x1", "… 11 more lines folded", "Expand code", "tail")
		if h.has("x2") || h.has("x12") {
			t.Fatal("folding the code block inside a quotation still shows its folded code lines")
		}
		h.click("Collapse quotation")
		h.settle()
		h.expect("Expand quotation")
		if h.has("tail") {
			t.Fatal("quotation fold left quoted prose visible")
		}
		h.click("Expand quotation")
		h.settle()
		h.expect("tail", "Expand code")
	})
}
