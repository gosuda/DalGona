//go:build gui

package panel

import (
	"slices"
	"strings"
	"testing"

	"gioui.org/io/semantic"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const (
	bugConsentLabel = "I consent to sending the masked diagnostic bundle"
	bugConsentOff   = "Submit is unavailable until you consent to sending the report above."
	bugCreated      = "Masked diagnostic bundle created locally."
	bugDiscarded    = "Preview discarded: the note changed while it was built."
	bugIssueURL     = "https://github.com/gosuda/dalgona/issues/99"
	bugNote         = "Layout clipped on narrow screen"
	bugNotSent      = "nothing sent: bug bundle: submission needs failure reporting consent"
	bugTitle        = "[dalgona test] bug report: Layout clipped on narrow screen"
	bugBody         = "# [dalgona test] bug report: Layout clipped on narrow screen\n- Report ID: dalgona-report-1\n- Redacted values: 4\n- Product: dalgona\n\n## Note\n\nLayout clipped on narrow screen"
	bugUnknownWire  = "the report may or may not have been sent: search the dalgona issues for dalgona-report-1, or check again"
	bugUpdate       = "This daemon returned no title and body to review. Update dalgona."
	bugWaiting      = "Submit waits until the running request ends."
)

func reviewedBugBundle() rpc.BugBundleResult {
	return rpc.BugBundleResult{BundlePath: "/tmp/dalgona-bug.json", RedactedCount: 4, Digest: strings.Repeat("a", 64), Title: bugTitle, Body: bugBody}
}

func openBugPanel(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	h.open(shell.Route{Panel: "bug"})
	h.typeInto(&h.panels.bug.note, bugNote)
	h.take()
	return h
}

func reviewedBugPanel(t *testing.T) *harness {
	t.Helper()
	h := openBugPanel(t)
	h.click("Create masked bundle")
	h.answer(h.call(rpc.MethodBugBundle), reviewedBugBundle())
	h.want(bugCreated)
	h.clickNode(semantic.CheckBox, bugConsentLabel)
	return h
}

func consentedDesktopBug(t *testing.T) *harness { return reviewedBugPanel(t) }

func (h *harness) announcedTexts() []string {
	var out []string
	for _, a := range h.announced {
		out = append(out, a.Text)
	}
	return out
}

func (h *harness) refuse(c state.Call, message string) {
	h.t.Helper()
	h.calls[c.ID] = state.CallView{
		ID: c.ID, Endpoint: c.Endpoint, Generation: 1, State: state.CallFailed,
		Err: &rpc.RPCError{Code: rpc.CodeInvalidRequest, Message: message},
	}
	h.settle()
}

func TestBugPanelTwoTierLocalBundleAndConsentedSubmit(t *testing.T) {
	h := reviewedBugPanel(t)
	h.want(bugTitle, "Layout clipped on narrow screen", "/tmp/dalgona-bug.json")
	h.click("Submit with consent")
	subCall := h.call(rpc.MethodBugBundle)
	got := params[rpc.BugBundleParams](t, subCall)
	if !got.Submit || got.BundlePath != "/tmp/dalgona-bug.json" || got.Digest != strings.Repeat("a", 64) {
		t.Fatalf("Tier 2 BugBundleParams = %+v, want the previewed path and digest", got)
	}
	h.answer(subCall, rpc.BugBundleResult{BundlePath: "/tmp/dalgona-bug.json", IssueURL: bugIssueURL})
	h.want(bugSubmitted, bugIssueURL, bugTitle)
	h.take()
	h.click("Submit with consent")
	if methods := h.methods(); len(methods) != 0 {
		t.Fatalf("a sent report was submitted again: %v", methods)
	}
}

func TestBugPanelExplainsWhySubmitIsUnavailable(t *testing.T) {
	h := openBugPanel(t)
	h.click("Create masked bundle")
	h.answer(h.call(rpc.MethodBugBundle), reviewedBugBundle())
	h.want(bugConsentOff)
	h.clickNode(semantic.CheckBox, bugConsentLabel)
	h.reject(bugConsentOff)
}

func TestBugPanelRefusesAPreviewWithoutTitleAndBody(t *testing.T) {
	for name, incomplete := range map[string]rpc.BugBundleResult{
		"no title and no body": {},
		"no title":             {Body: bugBody},
		"no body":              {Title: bugTitle},
	} {
		t.Run(name, func(t *testing.T) {
			incomplete.BundlePath = "/tmp/dalgona-bug.json"
			incomplete.RedactedCount, incomplete.Digest = 4, strings.Repeat("a", 64)
			h := openBugPanel(t)
			h.click("Create masked bundle")
			h.answer(h.call(rpc.MethodBugBundle), incomplete)
			h.want(bugUpdate)
			if _, ok := h.button("Submit with consent"); ok {
				t.Fatal("Submit is offered for a preview without title and body")
			}
			h.clickNode(semantic.CheckBox, bugConsentLabel)
			if h.panels.bug.consent {
				t.Fatal("consent was given to a preview without title and body")
			}
		})
	}
}

func TestBugPanelKeepsTheNoteReadOnlyWhileSending(t *testing.T) {
	h := reviewedBugPanel(t)
	h.click("Submit with consent")
	h.running(h.call(rpc.MethodBugBundle))
	h.typeInto(&h.panels.bug.note, " unsent edit")
	h.want(bugWaiting)
	if got := h.panels.bug.noteText(); got != bugNote {
		t.Fatalf("the note changed while the report was being sent: %q", got)
	}
}

func TestBugPanelDiscardsAPreviewEditedWhileItLoads(t *testing.T) {
	h := openBugPanel(t)
	h.click("Create masked bundle")
	call := h.call(rpc.MethodBugBundle)
	h.running(call)
	h.typeInto(&h.panels.bug.note, " after restart")
	h.take()
	h.answer(call, reviewedBugBundle())
	h.want(bugDiscarded)
	h.reject(bugCreated)
	if slices.Contains(h.announcedTexts(), bugCreated) {
		t.Fatalf("an edited preview was announced as created: %q", h.announcedTexts())
	}
	h.take()
	h.click("Submit with consent")
	if methods := h.methods(); len(methods) != 0 {
		t.Fatalf("a discarded preview was still submitted: %v", methods)
	}
}

func TestBugPanelDiscardsTheReviewedPreviewOnANoteEdit(t *testing.T) {
	h := reviewedBugPanel(t)
	h.typeInto(&h.panels.bug.note, " after restart")
	h.want(bugDiscarded)
	h.take()
	h.click("Submit with consent")
	if methods := h.methods(); len(methods) != 0 {
		t.Fatalf("a discarded preview was still submitted: %v", methods)
	}
	if h.panels.bug.hasResult || h.panels.bug.consent {
		t.Fatal("the preview or its consent survived")
	}
}

func TestBugPanelRefusedSendSaysNotSentAndKeepsTheReport(t *testing.T) {
	h := reviewedBugPanel(t)
	h.click("Submit with consent")
	h.refuse(h.call(rpc.MethodBugBundle), bugNotSent)
	h.want("Report not sent.", bugNotSent)
	h.reject(bugUnknown, bugCheckLabel)
	if got := h.panels.bug.result.Body; got != bugBody {
		t.Fatalf("a refusal discarded the reviewed report: %q", got)
	}
}
