package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const bugSubmittedActions = "c copy issue URL · Esc close"

type bugSend struct {
	seq     int
	thread  string
	note    string
	report  rpc.BugBundleResult
	sending bool
	cause   string
}

func (m *model) bugCommand(argument string) tea.Cmd {
	note := strings.TrimSpace(argument)
	if m.bugSend == nil {
		return m.previewBug(note)
	}
	if note != "" {
		m.bugSend.note = note
	}
	m.showBugSend()
	return nil
}

func (m *model) openBugPanel(seq int, note string) {
	m.openInfo(&infoPanel{
		kind:    infoBug,
		title:   "Bug report preview",
		actions: []string{"Esc close"},
		cursor:  -1,
		seq:     seq,
		bugNote: note,
	})
}

func (m *model) previewBug(note string) tea.Cmd {
	seq := m.nextInfoSeq()
	m.openBugPanel(seq, note)
	m.info.loading = true
	params := rpc.BugBundleParams{ThreadID: m.thread.id, Submit: false, Note: note}
	return m.callSeq(seq, "bugPreview", rpc.MethodBugBundle, params, new(rpc.BugBundleResult))
}

func (m *model) showBugSend() {
	send := m.bugSend
	m.openBugPanel(send.seq, send.note)
	m.showBugReport(send.report)
	if send.sending {
		m.showBugSending()
		return
	}
	m.showBugUnknown(send.cause)
}

func (m *model) showBugReport(report rpc.BugBundleResult) {
	p := m.info
	p.bugResult, p.armedAt, p.scroll = report, m.now(), 0
	p.body = m.renderBugPreview(report)
	p.actions = []string{bugPreviewActions(report)}
}

func (m *model) showBugSending() {
	p := m.info
	p.loading, p.err = true, ""
	p.status = "Submitting GitHub issue" + m.iconSet().ellipsis
	p.actions = []string{"Esc close"}
}

func (m *model) showBugUnknown(cause string) {
	p := m.info
	p.loading, p.status, p.armedAt = false, "", m.now()
	p.err = sanitizeText("The result is unknown: " + cause)
	p.actions = []string{"Enter check again · r new preview · c copy bundle path · Esc close"}
}

func bugPreviewActions(report rpc.BugBundleResult) string {
	if bugReportComplete(report) {
		return "Enter submit GitHub issue · r new preview · c copy bundle path · Esc close"
	}
	return "r new preview · c copy bundle path · Esc close"
}

func bugReportComplete(r rpc.BugBundleResult) bool {
	return r.BundlePath != "" && r.Digest != "" && r.Title != "" && r.Body != ""
}

func (m *model) applyBugResult(msg resultMsg) {
	if msg.op == "bugSubmit" {
		m.applyBugSend(msg)
		return
	}
	result, ok := decodeInfoReply[rpc.BugBundleResult](m, infoBug, msg, "Bug bundle failed", "Bug bundle")
	if ok {
		m.showBugReport(*result)
	}
}

func (m *model) applyBugSend(msg resultMsg) {
	send := m.bugSend
	if send == nil || send.seq != msg.seq {
		return
	}
	result, ok := msg.value.(*rpc.BugBundleResult)
	switch {
	case msg.err == nil && ok:
		m.bugSent(send, result.IssueURL)
	case rpc.Refused(msg.err):
		m.bugRefused(send, failureCause(msg.err))
	case msg.err != nil:
		m.bugUnknown(send, failureCause(msg.err))
	default:
		m.bugUnknown(send, "the reply has an unexpected shape")
	}
}

func (m *model) showsBugSend(send *bugSend) bool {
	return m.info != nil && m.info.kind == infoBug && m.info.seq == send.seq
}

func (m *model) bugSent(send *bugSend, issueURL string) {
	m.bugSend = nil
	if !m.showsBugSend(send) {
		m.noticef("GitHub issue submitted: %s", issueURL)
		return
	}
	report := send.report
	report.IssueURL = issueURL
	p := m.info
	p.loading, p.bugSubmitted, p.bugResult, p.scroll = false, true, report, 0
	p.body = m.renderBugSent(report)
	p.actions = []string{bugSubmittedActions}
	p.err, p.status = "", "GitHub issue submitted"
}

func (m *model) bugRefused(send *bugSend, cause string) {
	m.bugSend = nil
	if !m.showsBugSend(send) {
		m.errorf("Report not sent: %s. Run /bug to build a new preview.", cause)
		return
	}
	p := m.info
	p.loading, p.status = false, ""
	p.err = sanitizeText("Report not sent: " + cause)
	p.actions = []string{bugPreviewActions(p.bugResult)}
}

func (m *model) bugUnknown(send *bugSend, cause string) {
	send.sending, send.cause = false, cause
	if !m.showsBugSend(send) {
		m.errorf("The result of the report is unknown: %s. Run /bug to check again.", cause)
		return
	}
	m.showBugUnknown(cause)
}

func (m *model) loseBugSend() {
	if send := m.bugSend; send != nil && send.sending {
		m.bugUnknown(send, "the connection to the daemon ended")
	}
}

func (m *model) renderBugSent(r rpc.BugBundleResult) []string {
	th := m.screen.dockTheme()
	icons := m.iconSet()
	lines := []string{
		th.paintBold(roleAddedText, icons.hint("Tier 1 · Redacted local bundle ready")),
		th.paintBold(roleAddedText, icons.hint("Tier 2 · GitHub issue submitted")),
	}
	if r.IssueURL != "" {
		lines = append(lines, "  Issue: "+sanitizeText(r.IssueURL))
	}
	return append(lines, m.bugReportLines(r, "  The text that was sent:")...)
}

func (m *model) renderBugPreview(r rpc.BugBundleResult) []string {
	th := m.screen.dockTheme()
	icons := m.iconSet()
	lines := []string{
		th.paintBold(roleAddedText, icons.hint("Tier 1 · Redacted local bundle ready")),
		"  Bundle: " + sanitizeText(r.BundlePath),
	}
	optIn := th.paintBold(roleWarningText, icons.hint("Tier 2 · GitHub issue (opt-in)"))
	if !bugReportComplete(r) {
		return append(lines, "", optIn,
			th.paint(roleWarningText, "  This daemon returned no title and body to review. Update dalgona, then run /bug again."))
	}
	lines = append(lines, m.bugReportLines(r, "  The text below is sent unchanged:")...)
	return append(lines, "", optIn)
}

func (m *model) bugReportLines(r rpc.BugBundleResult, heading string) []string {
	lines := []string{
		fmt.Sprintf("  Redacted: %s", pluralText(r.RedactedCount, "secret")),
		"",
		"  Title: " + sanitizeText(r.Title),
		m.screen.dockTheme().paint(roleDim, heading),
	}
	for line := range strings.SplitSeq(r.Body, "\n") {
		lines = append(lines, "  "+sanitizeText(line))
	}
	return lines
}

func (m *model) bugKey(key string) tea.Cmd {
	p := m.info
	switch key {
	case "c":
		return m.copyBugTarget()
	case "r":
		if p.bugSubmitted || p.loading {
			return nil
		}
		m.bugSend = nil
		return m.previewBug(p.bugNote)
	case "enter":
		return m.submitBugPreview()
	}
	return nil
}

func (m *model) copyBugTarget() tea.Cmd {
	p := m.info
	target, label := p.bugResult.BundlePath, "bundle path"
	if p.bugSubmitted && p.bugResult.IssueURL != "" {
		target, label = p.bugResult.IssueURL, "issue URL"
	}
	if target == "" {
		return nil
	}
	p.status = fmt.Sprintf("Copied %s to clipboard", label)
	return tea.SetClipboard(target)
}

func (m *model) submitBugPreview() tea.Cmd {
	p := m.info
	if p.bugSubmitted || p.loading || !bugReportComplete(p.bugResult) || !m.decisionArmed(p.armedAt) {
		return nil
	}
	thread := m.thread.id
	if m.bugSend != nil {
		thread = m.bugSend.thread
	}
	p.seq = m.nextInfoSeq()
	m.bugSend = &bugSend{seq: p.seq, thread: thread, note: p.bugNote, report: p.bugResult, sending: true}
	m.showBugSending()
	params := rpc.BugBundleParams{
		ThreadID:   thread,
		Submit:     true,
		Note:       p.bugNote,
		BundlePath: p.bugResult.BundlePath,
		Digest:     p.bugResult.Digest,
	}
	return m.callSeq(p.seq, "bugSubmit", rpc.MethodBugBundle, params, new(rpc.BugBundleResult))
}
