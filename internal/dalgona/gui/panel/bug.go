//go:build gui

package panel

import (
	"strings"

	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
)

const (
	bugCheckLabel = "Check again"
	bugSubmitted  = "Diagnostic bundle submitted with consent."
	bugUnknown    = "The result is unknown: the report may or may not have been sent."
)

type bugPanel struct {
	thread      state.ThreadKey
	endpoint    client.EndpointID
	openLink    func(string) error
	note        form.Field
	call        pending
	hasResult   bool
	previewNote string
	result      rpc.BugBundleResult
	errText     string
	statusMsg   string
	consent     bool
	send        pending
	sentParams  rpc.BugBundleParams
	sent        bool
	unknown     string
	consentChk  form.Control
	bundleBtn   form.Control
	submitBtn   form.Control
	checkBtn    form.Control
	copyPathBtn form.Control
	issueBtn    form.Control
	failuresBtn form.Control
}

func (b *bugPanel) unresolved() bool { return b.send.running() || b.unknown != "" }

func (b *bugPanel) open(r shell.Route) {
	if b.unresolved() {
		b.thread, b.errText = r.Thread, ""
		return
	}
	b.thread = r.Thread
	b.note = form.Field{Label: "Short problem note (optional)", Policy: linePolicy}
	b.call, b.send = pending{}, pending{}
	b.hasResult, b.previewNote, b.result = false, "", rpc.BugBundleResult{}
	b.errText, b.statusMsg, b.consent = "", "", false
	b.sentParams, b.sent, b.unknown = rpc.BugBundleParams{}, false, ""
}

func (b *bugPanel) release(out *[]state.Intent) {
	b.call.release(out)
}

func (b *bugPanel) textInputFocused(gtx layout.Context) bool {
	return b.note.Focused(gtx)
}

func (b *bugPanel) noteText() string { return strings.TrimSpace(b.note.Text()) }

func (b *bugPanel) noteContext(gtx layout.Context) layout.Context {
	if b.send.running() {
		return gtx.Disabled()
	}
	return gtx
}

func (b *bugPanel) reportComplete() bool {
	return b.hasResult && b.result.Digest != "" && b.result.Title != "" && b.result.Body != ""
}

func (b *bugPanel) consentable() bool {
	return b.reportComplete() && !b.sent && !b.send.running() && b.unknown == ""
}

func (b *bugPanel) offersSubmit() bool {
	return b.unknown == "" && (!b.hasResult || b.reportComplete())
}

func (b *bugPanel) submitBlocked() string {
	switch {
	case b.send.running():
		return "Submit waits until the running request ends."
	case b.sent:
		return "This report was already sent."
	case !b.hasResult:
		return "Create a masked bundle to review the report first."
	case !b.reportComplete():
		return "This daemon returned no title and body to review. Update dalgona."
	case !b.consent:
		return "Submit is unavailable until you consent to sending the report above."
	}
	return ""
}

func (b *bugPanel) discardPreview() {
	b.hasResult, b.result, b.consent = false, rpc.BugBundleResult{}, false
	b.sentParams = rpc.BugBundleParams{}
}

func (b *bugPanel) discardEditedPreview() {
	if b.hasResult && b.noteText() != b.previewNote {
		b.discardPreview()
		b.statusMsg = "Preview discarded: the note changed while it was built."
	}
}

func (b *bugPanel) startPreview(s *scene) {
	b.endpoint = defaultEndpoint(s.env, b.thread.Endpoint)
	b.errText, b.statusMsg, b.sent, b.unknown = "", "", false, ""
	b.discardPreview()
	params := rpc.BugBundleParams{ThreadID: b.thread.Thread, Note: b.noteText()}
	b.previewNote = params.Note
	b.call.startCall(s, func(id state.CallID) state.Call {
		return state.BugBundleCall(id, b.endpoint, params)
	})
}

func (b *bugPanel) startSend(s *scene) {
	b.endpoint = defaultEndpoint(s.env, b.thread.Endpoint)
	b.errText, b.statusMsg, b.sent, b.unknown = "", "", false, ""
	params := b.sentParams
	if params.BundlePath == "" {
		params = rpc.BugBundleParams{
			ThreadID: b.thread.Thread, Submit: true, Note: b.previewNote,
			BundlePath: b.result.BundlePath, Digest: b.result.Digest,
		}
		b.sentParams = params
	}
	b.send.startCall(s, func(id state.CallID) state.Call {
		return state.BugBundleCall(id, b.endpoint, params)
	})
}

func (b *bugPanel) settle(s *scene) {
	b.settleSend(s)
	b.settlePreview(s)
}

func (b *bugPanel) settlePreview(s *scene) {
	v, done := b.call.settle(s)
	if !done {
		return
	}
	res, err := decodeCall[rpc.BugBundleResult](v)
	if err != nil {
		b.errText = err.Error()
		s.announce(platform.AnnounceFailure, b.errText)
		return
	}
	b.hasResult, b.result, b.consent = true, res, false
	if b.noteText() != b.previewNote {
		b.discardPreview()
		b.statusMsg = "Preview discarded: the note changed while it was built."
		return
	}
	b.statusMsg = "Masked diagnostic bundle created locally."
	s.announce(platform.AnnounceCompletion, b.statusMsg)
}

func (b *bugPanel) settleSend(s *scene) {
	v, done := b.send.settle(s)
	if !done {
		return
	}
	res, err := decodeCall[rpc.BugBundleResult](v)
	switch {
	case err == nil:
		b.result.IssueURL = res.IssueURL
		b.sent, b.statusMsg = true, bugSubmitted
		b.reportSendOutcome(s, platform.AnnounceCompletion, messages.PanelBugSubmitted(res.IssueURL))
	case rpc.Refused(err):
		b.statusMsg, b.errText = "Report not sent.", err.Error()
		b.reportSendOutcome(s, platform.AnnounceFailure, messages.PanelBugRefused(err.Error()))
	default:
		b.unknown, b.errText, b.statusMsg = err.Error(), "", ""
		b.reportSendOutcome(s, platform.AnnounceFailure, messages.PanelBugUnknownCheck(b.unknown))
	}
}

func (b *bugPanel) reportSendOutcome(s *scene, kind platform.AnnouncementKind, text string) {
	s.announce(kind, text)
	*s.out = append(*s.out, state.PostNotice{Text: text, Failure: kind == platform.AnnounceFailure})
}

func (b *bugPanel) handleClicks(gtx layout.Context, s *scene) {
	b.note.Update(b.noteContext(gtx), s.frame.RequestDismiss)
	b.settle(s)
	b.discardEditedPreview()
	if b.consentChk.Clicked(gtx) && b.consentable() {
		b.consent = !b.consent
	}
	b.handleSendClicks(gtx, s)
	b.handleResultActions(gtx, s)
}

func (b *bugPanel) handleSendClicks(gtx layout.Context, s *scene) {
	if b.bundleBtn.Clicked(gtx) && b.call.id == "" && !b.send.running() {
		b.startPreview(s)
	}
	if b.checkBtn.Clicked(gtx) && b.unknown != "" {
		b.startSend(s)
	}
	if b.submitBtn.Clicked(gtx) && b.unknown == "" && b.submitBlocked() == "" {
		b.startSend(s)
	}
}

func (b *bugPanel) handleResultActions(gtx layout.Context, s *scene) {
	if b.copyPathBtn.Clicked(gtx) && b.result.BundlePath != "" {
		if err := platform.WriteText(gtx.Source, b.result.BundlePath); err != nil {
			b.errText = err.Error()
		} else {
			b.statusMsg = "Copied bundle path to clipboard."
		}
	}
	if b.issueBtn.Clicked(gtx) && b.result.IssueURL != "" {
		b.openIssueURL(gtx)
	}
	if b.failuresBtn.Clicked(gtx) && s.env.Open != nil {
		s.env.Open(shell.Route{Panel: "failures", Thread: b.thread})
	}
}

func (b *bugPanel) openIssueURL(gtx layout.Context) {
	if b.openLink != nil {
		if err := b.openLink(b.result.IssueURL); err != nil {
			b.errText = err.Error()
		} else {
			b.statusMsg = "Opened the issue in the browser."
		}
		return
	}
	if err := platform.WriteText(gtx.Source, b.result.IssueURL); err != nil {
		b.errText = err.Error()
	} else {
		b.statusMsg = "Copied issue URL to clipboard."
	}
}

func (b *bugPanel) layout(gtx layout.Context, s *scene) layout.Dimensions {
	b.endpoint = defaultEndpoint(s.env, b.thread.Endpoint)
	b.settle(s)
	b.handleClicks(gtx, s)
	content := b.body(s)
	n, row := rows(content)
	b.bundleBtn.Busy, b.submitBtn.Busy, b.checkBtn.Busy = "", "", ""
	if b.call.running() {
		b.bundleBtn.Busy = "Creating"
	}
	if b.send.running() {
		b.submitBtn.Busy, b.checkBtn.Busy = "Sending", "Checking"
	}
	reason := b.submitBlocked()
	b.submitBtn.Disabled, b.submitBtn.Reason = reason != "", reason
	b.checkBtn.Disabled = b.send.running()
	actions := []layout.Widget{
		func(gtx layout.Context) layout.Dimensions {
			return b.bundleBtn.Button(gtx, s.frame.Focusable, s.env, "Create masked bundle", chrome.ButtonPoint)
		},
	}
	if b.unknown != "" {
		actions = append(actions, func(gtx layout.Context) layout.Dimensions {
			return b.checkBtn.Button(gtx, s.frame.Focusable, s.env, bugCheckLabel, chrome.ButtonSecondary)
		})
	} else if b.offersSubmit() {
		actions = append(actions, func(gtx layout.Context) layout.Dimensions {
			return b.submitBtn.Button(gtx, s.frame.Focusable, s.env, "Submit with consent", chrome.ButtonSecondary)
		})
	}
	actions = append(actions, func(gtx layout.Context) layout.Dimensions {
		return b.failuresBtn.Button(gtx, s.frame.Focusable, s.env, "Inspect failures", chrome.ButtonQuiet)
	})
	return s.show(gtx, Content{
		Title:   titles["bug"],
		Context: presetContext(s, b.thread, b.endpoint),
		Rows:    n,
		Row:     row,
		Actions: actions,
		Wide:    true,
	})
}

func (b *bugPanel) body(s *scene) []layout.Widget {
	out := []layout.Widget{
		s.legend("Tier 1 · Local secret-masked bundle"),
		s.note("Creates a local diagnostic bundle with secrets masked and shows the exact report without sending data."),
		func(gtx layout.Context) layout.Dimensions {
			return b.note.Layout(b.noteContext(gtx), s.frame.Focusable, s.env)
		},
		s.legend("Tier 2 · Consented submission"),
		func(gtx layout.Context) layout.Dimensions {
			return b.consentChk.Check(gtx, s.frame.Focusable, s.env, form.Option{
				Label:       "I consent to sending the masked diagnostic bundle",
				Description: "Required before Submit with consent is enabled.",
				Selected:    b.consent,
				Disabled:    !b.consentable(),
			})
		},
	}
	out = append(out, b.statusWidgets(s)...)
	if b.hasResult {
		out = append(out, b.resultWidgets(s)...)
	}
	return out
}

func (b *bugPanel) statusWidgets(s *scene) []layout.Widget {
	var out []layout.Widget
	if b.unknown != "" {
		out = append(out, s.alert(messages.PanelBugUnknown(b.unknown)))
	}
	if b.errText != "" {
		out = append(out, s.alert(b.errText))
	}
	if b.statusMsg != "" {
		out = append(out, s.note(b.statusMsg))
	}
	if b.unknown != "" && b.send.running() {
		out = append(out, s.note("Checking the result."))
	}
	if reason := b.submitBlocked(); reason != "" && b.hasResult && b.unknown == "" {
		out = append(out, s.note(reason))
	}
	return out
}

func (b *bugPanel) resultWidgets(s *scene) []layout.Widget {
	out := []layout.Widget{
		s.legend(messages.PanelBundleReady(b.result.RedactedCount)),
		s.code(messages.PanelBugIssueTitle(b.result.Title)),
		s.code(b.result.Body),
		s.code(b.result.BundlePath),
	}
	var rowBtns []layout.Widget
	if b.result.BundlePath != "" {
		rowBtns = append(rowBtns, func(gtx layout.Context) layout.Dimensions {
			return b.copyPathBtn.Button(gtx, s.frame.Focusable, s.env, "Copy bundle path", chrome.ButtonSecondary)
		})
	}
	if b.result.IssueURL != "" {
		out = append(out, s.code(b.result.IssueURL))
		label := "Open issue draft"
		if b.sent {
			label = "Open issue"
		}
		rowBtns = append(rowBtns, func(gtx layout.Context) layout.Dimensions {
			return b.issueBtn.Button(gtx, s.frame.Focusable, s.env, label, chrome.ButtonSecondary)
		})
	}
	if len(rowBtns) > 0 {
		out = append(out, func(gtx layout.Context) layout.Dimensions { return form.Flow(gtx, theme.Space3, rowBtns...) })
	}
	return out
}
