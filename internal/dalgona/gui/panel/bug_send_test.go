//go:build gui

package panel

import (
	"slices"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestBugPanelSendUnknownKeepsThePreviewAndChecksAgain(t *testing.T) {
	h := consentedDesktopBug(t)
	h.click("Submit with consent")
	h.fail(h.call(rpc.MethodBugBundle), bugUnknownWire)
	h.want(bugUnknown, "dalgona-report-1", bugCheckLabel)
	h.reject(bugCreated, "Report not sent.")
	if got := h.panels.bug.result.Body; got != bugBody {
		t.Fatalf("the reviewed report left the panel: %q", got)
	}
	h.take()
	h.click(bugCheckLabel)
	again := h.call(rpc.MethodBugBundle)
	if got := params[rpc.BugBundleParams](t, again); !got.Submit || got.Digest != strings.Repeat("a", 64) || got.BundlePath != "/tmp/dalgona-bug.json" {
		t.Fatalf("Check again sent %+v, want the same previewed path and digest", got)
	}
	h.answer(again, rpc.BugBundleResult{BundlePath: "/tmp/dalgona-bug.json", IssueURL: bugIssueURL})
	h.want(bugSubmitted, bugIssueURL, bugTitle)
	h.reject(bugUnknown)
	if _, ok := h.button(bugCheckLabel); ok {
		t.Fatal("Check again is offered for a sent report")
	}
	h.take()
	h.click("Submit with consent")
	if methods := h.methods(); len(methods) != 0 {
		t.Fatalf("a sent report was submitted again: %v", methods)
	}
}

func TestBugPanelSendResultSurvivesAClosedPanel(t *testing.T) {
	h := consentedDesktopBug(t)
	h.click("Submit with consent")
	call := h.call(rpc.MethodBugBundle)
	h.running(call)
	h.take()
	h.open(shell.Route{Panel: "keywords"})
	h.answer(call, rpc.BugBundleResult{BundlePath: "/tmp/dalgona-bug.json", IssueURL: bugIssueURL})
	posted := submitted[state.PostNotice](h.take())
	if len(posted) != 1 || !strings.Contains(posted[0].Text, bugIssueURL) {
		t.Fatalf("notices = %+v, want the issue link for a panel closed during the send", posted)
	}
	if slices.Contains(h.labels(), bugTitle) {
		t.Fatalf("the bug report replaced the panel that was opened meanwhile: %q", h.labels())
	}
}

func TestBugPanelUnknownSendSurvivesAClosedPanel(t *testing.T) {
	h := consentedDesktopBug(t)
	h.click("Submit with consent")
	call := h.call(rpc.MethodBugBundle)
	h.running(call)
	h.take()
	h.open(shell.Route{Panel: "keywords"})
	h.fail(call, bugUnknownWire)
	posted := submitted[state.PostNotice](h.take())
	if len(posted) != 1 || !strings.Contains(posted[0].Text, "result is unknown") {
		t.Fatalf("notices = %+v, want the unknown result for a panel closed during the send", posted)
	}
	h.open(shell.Route{Panel: "bug"})
	h.want(bugUnknown, bugCheckLabel, bugTitle)
	h.take()
	h.click(bugCheckLabel)
	again := h.call(rpc.MethodBugBundle)
	if got := params[rpc.BugBundleParams](t, again); !got.Submit || got.Digest != strings.Repeat("a", 64) {
		t.Fatalf("Check again after reopening sent %+v, want the same digest", got)
	}
}
