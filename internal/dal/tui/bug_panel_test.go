package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const (
	bugTitle    = "[dalgona test] bug report: dock drift"
	bugBody     = "# [dalgona test] bug report: dock drift\n- Report ID: dalgona-report-1\n- Redacted values: 4\n- Product: dalgona\n\n## Note\n\ndock drift"
	bugIssueURL = "https://github.com/example/repo/issues/99"
	bugUnknown  = "the report may or may not have been sent: search the dalgona issues for dalgona-report-1, or check again"
	bugRefusal  = "nothing sent: bug bundle: submission needs failure reporting consent"
	bugCheck    = "Enter check again"
)

func reviewedBugPreview() rpc.BugBundleResult {
	return rpc.BugBundleResult{BundlePath: "/tmp/dal-bug-1.tar.gz", RedactedCount: 4, Digest: strings.Repeat("a", 64), Title: bugTitle, Body: bugBody}
}

func bugClockModel(t *testing.T, caller *humaneCaller) (model, *time.Time) {
	t.Helper()
	now := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	m := humaneModel(t, caller, "")
	m.conn.clock = func() time.Time { return now }
	m, cmd := submitSlash(t, m, "/bug dock drift")
	m = runCommand(t, m, cmd, "/bug preview produced no command")
	if m.info == nil || m.info.kind != infoBug || m.info.bugSubmitted {
		t.Fatalf("expected tier-1 bug preview panel, got %#v", m.info)
	}
	return m, &now
}

func armedBugEnter(t *testing.T, m model, now *time.Time) (model, tea.Cmd) {
	t.Helper()
	m, cmd := drive(t, m, press(tea.KeyEnter, 0, ""))
	if cmd != nil {
		t.Fatal("disarmed Enter submitted GitHub issue before arming window")
	}
	*now = now.Add(decisionArmWindow)
	m, cmd = drive(t, m, press(tea.KeyEnter, 0, ""))
	if cmd == nil {
		t.Fatal("armed Enter on /bug produced no submit command")
	}
	return m, cmd
}

func TestBugTwoTierPreviewAndOptInSubmit(t *testing.T) {
	t.Parallel()
	caller := &humaneCaller{
		bugPre: reviewedBugPreview(),
		bugSub: rpc.BugBundleResult{BundlePath: "/tmp/dal-bug-1.tar.gz", IssueURL: bugIssueURL, RedactedCount: 4},
	}
	m, now := bugClockModel(t, caller)
	assertContains(t, dockText(m), "Tier 1 · Redacted local bundle ready", "/tmp/dal-bug-1.tar.gz", "4 secrets", "Title: "+bugTitle)
	assertContains(t, strings.Join(m.info.body, "\n"), "  dock drift", "sent unchanged", "Tier 2 · GitHub issue (opt-in)")

	m, cmd := drive(t, m, press('c', 0, "c"))
	if got := clipboardText(t, flatten(cmd)); got != "/tmp/dal-bug-1.tar.gz" {
		t.Fatalf("c copied %q, want bundle path", got)
	}
	m, cmd = armedBugEnter(t, m, now)
	m = runCommand(t, m, cmd, "submit produced no command")
	if !m.info.bugSubmitted {
		t.Fatal("bug panel did not transition to submitted state")
	}
	assertContains(t, dockText(m), "Tier 2 · GitHub issue submitted", bugIssueURL, bugTitle, "The text that was sent")
}

func TestBugPreviewWithoutTitleAndBodyIsNeverSubmitted(t *testing.T) {
	t.Parallel()
	for name, incomplete := range map[string]rpc.BugBundleResult{
		"no title and no body": {},
		"no title":             {Body: bugBody},
		"no body":              {Title: bugTitle},
	} {
		t.Run(name, func(t *testing.T) {
			incomplete.BundlePath = "/tmp/dal-bug-1.tar.gz"
			incomplete.RedactedCount, incomplete.Digest = 4, strings.Repeat("a", 64)
			caller := &humaneCaller{bugPre: incomplete}
			m, now := bugClockModel(t, caller)
			assertContains(t, dockText(m), "Update dalgona, then")
			if strings.Contains(strings.Join(m.info.actions, " "), "Enter submit GitHub issue") {
				t.Fatalf("Submit is offered for a preview without title and body: %q", m.info.actions)
			}
			*now = now.Add(decisionArmWindow)
			if _, cmd := drive(t, m, press(tea.KeyEnter, 0, "")); cmd != nil {
				t.Fatal("armed Enter submitted a preview without title and body")
			}
			if got := callMethods(caller.calls); len(got) != 1 || got[0] != rpc.MethodBugBundle {
				t.Fatalf("calls = %q, want only the preview", got)
			}
		})
	}
}

func TestBugSendResultSurvivesEsc(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		failure error
		want    string
		failed  bool
	}{
		{name: "sent", want: "GitHub issue submitted: " + bugIssueURL},
		{name: "refused", failure: &rpc.RPCError{Code: rpc.CodeInvalidRequest, Message: bugRefusal}, want: "Report not sent: " + bugRefusal + ". Run /bug to build a new preview.", failed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			caller := &humaneCaller{bugPre: reviewedBugPreview(), bugSub: rpc.BugBundleResult{IssueURL: bugIssueURL}, bugFailure: tc.failure}
			m, now := bugClockModel(t, caller)
			m, cmd := armedBugEnter(t, m, now)
			m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
			m = runCommand(t, m, cmd, "submit produced no command")
			if m.notice != tc.want || m.noticeError != tc.failed {
				t.Fatalf("notice = %q (error %t), want %q (error %t)", m.notice, m.noticeError, tc.want, tc.failed)
			}
		})
	}
}

func TestBugSendResultSurvivesANewBugCommand(t *testing.T) {
	t.Parallel()
	caller := &humaneCaller{bugPre: reviewedBugPreview(), bugSub: rpc.BugBundleResult{IssueURL: bugIssueURL}}
	m, now := bugClockModel(t, caller)
	m, cmd := armedBugEnter(t, m, now)
	seq := m.info.seq
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if again := m.executeSlash("bug", ""); again != nil {
		t.Fatal("a new /bug started another report while one is being sent")
	}
	if m.info == nil || m.info.seq != seq || !m.info.loading {
		t.Fatalf("a new /bug did not reopen the report that is being sent: %+v", m.info)
	}
	m = runCommand(t, m, cmd, "submit produced no command")
	if m.bugSend != nil || !m.info.bugSubmitted {
		t.Fatalf("the late result was dropped: send=%+v info=%+v", m.bugSend, m.info)
	}
	assertContains(t, dockText(m), "Tier 2 · GitHub issue submitted", bugIssueURL)
}

func TestBugSendWithAnUnknownOutcomeIsCheckedNotRepeated(t *testing.T) {
	t.Parallel()
	caller := &humaneCaller{bugPre: reviewedBugPreview(), bugFailure: &rpc.RPCError{Code: -32017, Message: bugUnknown}}
	m, now := bugClockModel(t, caller)
	m, cmd := armedBugEnter(t, m, now)
	m = runCommand(t, m, cmd, "submit produced no command")
	if m.bugSend == nil || m.bugSend.sending || m.bugSend.cause != bugUnknown {
		t.Fatalf("a lost outcome was treated as finished: %+v", m.bugSend)
	}
	assertContains(t, dockText(m), "The result is unknown", bugCheck, bugTitle)
	assertContains(t, m.info.err, bugUnknown)
	assertContains(t, strings.Join(m.info.actions, " "), bugCheck)
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	m.executeSlash("bug", "")
	assertContains(t, strings.Join(m.info.actions, " "), bugCheck)
	*now = now.Add(decisionArmWindow)
	m, cmd = drive(t, m, press(tea.KeyEnter, 0, ""))
	if cmd == nil {
		t.Fatal("check again produced no command")
	}
	last := caller.calls[len(caller.calls)-1]
	got := last.params.(rpc.BugBundleParams)
	if !got.Submit || got.Digest != strings.Repeat("a", 64) || got.BundlePath != "/tmp/dal-bug-1.tar.gz" {
		t.Fatalf("check again sent %+v, want the same previewed path and digest", got)
	}
}

func TestBugSendAfterALostConnectionIsUnknownAndNeverRepeatedByANewPreview(t *testing.T) {
	t.Parallel()
	caller := &humaneCaller{bugPre: reviewedBugPreview()}
	m, now := bugClockModel(t, caller)
	m, _ = armedBugEnter(t, m, now)
	m = loseLink(t, m, errors.New("EOF"))
	if m.bugSend == nil || m.bugSend.sending {
		t.Fatalf("a lost connection left the send marked as running: %+v", m.bugSend)
	}
	m.executeSlash("bug", "")
	if m.info == nil || m.bugSend == nil {
		t.Fatal("a new /bug replaced a report whose result is unknown")
	}
	assertContains(t, strings.Join(m.info.actions, " "), bugCheck)
	if strings.Contains(strings.Join(m.info.actions, " "), "Enter submit GitHub issue") {
		t.Fatalf("Submit is offered while the result is unknown: %q", m.info.actions)
	}
}

func TestBugRefusedSendKeepsTheReportAndSaysNotSent(t *testing.T) {
	t.Parallel()
	refusal := &rpc.RPCError{Code: rpc.CodeInvalidRequest, Message: bugRefusal}
	caller := &humaneCaller{bugPre: reviewedBugPreview(), bugFailure: refusal}
	m, now := bugClockModel(t, caller)
	m, cmd := armedBugEnter(t, m, now)
	m = runCommand(t, m, cmd, "submit produced no command")
	if m.bugSend != nil {
		t.Fatalf("a refusal left an unresolved send: %+v", m.bugSend)
	}
	assertContains(t, dockText(m), "Report not sent:", bugTitle, "The text below is sent unchanged")
	assertContains(t, m.info.err, "Report not sent: "+bugRefusal)
	assertContains(t, strings.Join(m.info.actions, " "), "Enter submit GitHub issue")
}

func TestBugPreviewBodyWrapsInsideTheDock(t *testing.T) {
	t.Parallel()
	preview := reviewedBugPreview()
	preview.Body += "\n" + strings.Repeat("drift ", 40)
	m := humaneModel(t, &humaneCaller{bugPre: preview}, "")
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: 140})
	m, cmd := submitSlash(t, m, "/bug dock drift")
	m = runCommand(t, m, cmd, "/bug preview produced no command")
	if !slices.Contains(m.info.body, "  "+strings.Repeat("drift ", 40)) {
		t.Fatalf("body = %q, want the note text as its own row", m.info.body)
	}
	m.info.scroll = len(m.wrapBugBody(m.info.body))
	view := make([]string, 0, len(m.dockLines()))
	for _, line := range m.dockLines() {
		if cells := m.screen.cells(line); cells > 40 {
			t.Fatalf("a %d cell line left the 40 column dock: %q", cells, stripANSI(line))
		}
		view = append(view, stripANSI(line))
	}
	assertContains(t, strings.Join(view, "\n"), "drift drift")
}
