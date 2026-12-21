//go:build gui

package panel

import (
	"fmt"
	"image"
	"slices"
	"strings"

	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"

	"github.com/gosuda/dalgona/internal/dalgona/gui/form"

	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

var authProgress = map[string]string{
	rpc.AuthStateAwaitingInput: "Starting login…",
	rpc.AuthStateWaiting:       "Waiting for login to finish…",
	rpc.AuthStateExchanging:    "Finishing login…",
}

func (l *loginPanel) bodyRows(gtx layout.Context, s *scene, groups []authGroup) []layout.Widget {
	switch {
	case l.listErr != "":
		return []layout.Widget{
			s.alert(messages.PanelProvidersFailed(l.listErr)),
			l.button(s, &l.retry, "Try again", chrome.ButtonSecondary),
		}
	case !l.loaded:
		return []layout.Widget{s.note("Loading providers…")}
	case len(l.targets) == 0:
		return []layout.Widget{s.para("This endpoint offers no login providers.")}
	}
	master := l.masterRows(s, groups)
	detail := l.detailPaneRows(s)
	if gtx.Constraints.Max.X >= chrome.Dp(gtx, theme.StatusCompactWidth) {
		return []layout.Widget{l.splitMasterDetail(s, master, detail)}
	}
	return slices.Concat(master, detail)
}

func (l *loginPanel) splitMasterDetail(s *scene, master, detail []layout.Widget) layout.Widget {
	p := s.env.Theme.Palette()
	return func(gtx layout.Context) layout.Dimensions {
		gap := chrome.Dp(gtx, theme.Space4)
		border := chrome.Dp(gtx, theme.BorderWidth)
		return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Start}.Layout(gtx,
			layout.Flexed(2, stackRows(master)),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Dimensions{Size: image.Pt(gap, 0)}
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				h := max(gtx.Constraints.Min.Y, chrome.Dp(gtx, theme.ControlHeight))
				chrome.FillRect(gtx, p.Line, image.Rect(0, 0, border, h))
				return layout.Dimensions{Size: image.Pt(border, h)}
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Dimensions{Size: image.Pt(gap, 0)}
			}),
			layout.Flexed(3, stackRows(detail)),
		)
	}
}

func stackRows(widgets []layout.Widget) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		children := make([]layout.FlexChild, 0, len(widgets)*2)
		for i, w := range widgets {
			if i > 0 {
				children = append(children, layout.Rigid(layout.Spacer{Height: dpUnit(theme.Space2)}.Layout))
			}
			children = append(children, layout.Rigid(w))
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
	}
}

func (l *loginPanel) masterRows(s *scene, groups []authGroup) []layout.Widget {
	out := []layout.Widget{func(gtx layout.Context) layout.Dimensions { return l.filter.Layout(gtx, s.frame.Focusable, s.env) }}
	visible := flattenAuthGroups(groups)
	for len(l.choices) < len(visible) {
		l.choices = append(l.choices, form.Control{})
	}
	if len(visible) == 0 {
		return append(out, s.note("No providers or runners match this filter."))
	}
	idx := 0
	for _, g := range groups {
		out = append(out, s.legend(g.title))
		for _, d := range g.items {
			choiceIdx := idx
			item := d
			out = append(out, func(gtx layout.Context) layout.Dimensions {
				return l.choices[choiceIdx].Radio(gtx, s.frame.Focusable, s.env, providerOption(item, l.picked))
			})
			idx++
		}
	}
	return out
}

func providerOption(d rpc.AuthDescriptor, picked string) form.Option {
	marker := "Not logged in"
	if d.SignedIn {
		marker = "Logged in"
	}
	return form.Option{
		Label:       d.DisplayName,
		Description: providerSummary(d),
		Marker:      marker,
		Selected:    targetKey(d.Target) == picked,
	}
}

func providerSummary(d rpc.AuthDescriptor) string {
	var parts []string
	if d.AccountLabel != "" {
		parts = append(parts, d.AccountLabel)
	}
	if len(d.Slots) > 1 {
		parts = append(parts, messages.PanelSlotCount(len(d.Slots)))
	}
	return strings.Join(parts, " · ")
}

func (l *loginPanel) detailPaneRows(s *scene) []layout.Widget {
	d, ok := l.chosen()
	if !ok {
		return []layout.Widget{s.note("Choose a provider or runner to view credentials and log in.")}
	}
	return l.detailRows(s, d)
}

func (l *loginPanel) button(s *scene, b *form.Control, label string, kind chrome.ButtonKind) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		return b.Button(gtx, s.frame.Focusable, s.env, label, kind)
	}
}

func (l *loginPanel) detailRows(s *scene, d rpc.AuthDescriptor) []layout.Widget {
	out := []layout.Widget{s.legend(d.DisplayName), s.note(accountSummary(d))}
	if d.UnavailableReason != "" {
		out = append(out, s.para(messages.PanelSignInUnavailable(d.UnavailableReason)))
	}
	out = append(out, l.slotRows(s, d)...)
	offered := l.offered(s.env.View, d)
	if len(offered) == 0 && d.UnavailableReason == "" {
		out = append(out, s.para(messages.PanelNoSignInMethod(d.DisplayName)))
	}
	out = append(out, l.binaryModeRows(s, d, offered)...)
	if flow := l.currentFlow(s.env.View, d); flow != "" {
		if flow != rpc.AuthFlowAPIKey {
			out = append(out, l.flowChoiceRows(s, signInFlowsOf(offered))...)
		}
		out = append(out, l.flowRows(s, flow)...)
	}
	if l.done != "" {
		out = append(out, s.para(l.done))
	}
	out = append(out, l.logout.status(s, "Logging out")...)
	if d.SignedIn {
		out = append(out, l.logout.button(s, "Log out", "Logging out", chrome.ButtonDestructive))
	}
	return out
}

func accountSummary(d rpc.AuthDescriptor) string {
	if !d.SignedIn {
		return "Not logged in."
	}
	if d.AccountLabel != "" {
		return messages.PanelSignedInAs(d.AccountLabel)
	}
	return "Logged in."
}

func (l *loginPanel) slotRows(s *scene, d rpc.AuthDescriptor) []layout.Widget {
	if len(d.Slots) == 0 {
		return nil
	}
	for len(l.slotRemoves) < len(d.Slots) {
		l.slotRemoves = append(l.slotRemoves, form.Control{})
	}
	out := []layout.Widget{s.legend(messages.PanelSlots(len(d.Slots)))}
	for i, slot := range d.Slots {
		idx := i
		summary := formatSlotSummary(slot)
		out = append(out, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
				layout.Flexed(1, s.note(summary)),
				layout.Rigid(layout.Spacer{Width: dpUnit(theme.Space2)}.Layout),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return l.slotRemoves[idx].Button(gtx, s.frame.Focusable, s.env, "Remove", chrome.ButtonQuiet)
				}),
			)
		})
	}
	out = append(out, l.button(s, &l.addSlotBtn, "Add slot", chrome.ButtonSecondary))
	if l.addingSlot {
		out = append(out, s.note(messages.PanelAddingSlot(d.DisplayName)))
	}
	return out
}

func formatSlotSummary(slot rpc.AuthSlotSummary) string {
	parts := []string{fmt.Sprintf("#%d", slot.Index+1), slot.Label}
	if slot.Kind != "" {
		parts = append(parts, slot.Kind)
	}
	if slot.Source != "" {
		parts = append(parts, slot.Source)
	}
	if slot.Status != "" {
		parts = append(parts, slot.Status)
	}
	if slot.Active {
		parts = append(parts, "Active")
	}
	return strings.Join(parts, " · ")
}

func (l *loginPanel) binaryModeRows(s *scene, d rpc.AuthDescriptor, offered []string) []layout.Widget {
	hasKey := slices.Contains(offered, rpc.AuthFlowAPIKey)
	signIn := signInFlowsOf(offered)
	if !hasKey || len(signIn) == 0 {
		return nil
	}
	flow := l.currentFlow(s.env.View, d)
	signInKind, keyKind := chrome.ButtonSecondary, chrome.ButtonQuiet
	if flow == rpc.AuthFlowAPIKey {
		signInKind, keyKind = chrome.ButtonQuiet, chrome.ButtonSecondary
	}
	l.signInBtn.Disabled = l.flow.live()
	l.apiKeyBtn.Disabled = l.flow.live()
	return []layout.Widget{func(gtx layout.Context) layout.Dimensions {
		return flowWidgetRow(gtx,
			l.button(s, &l.signInBtn, "Account", signInKind),
			l.button(s, &l.apiKeyBtn, "API key", keyKind),
		)
	}}
}

func flowWidgetRow(gtx layout.Context, widgets ...layout.Widget) layout.Dimensions {
	return form.Flow(gtx, theme.Space3, widgets...)
}

func (l *loginPanel) flowChoiceRows(s *scene, flows []string) []layout.Widget {
	if len(flows) < 2 {
		return nil
	}
	for len(l.flowChoices) < len(flows) {
		l.flowChoices = append(l.flowChoices, form.Control{})
	}
	out := []layout.Widget{s.legend("Method")}
	for i, flow := range flows {
		o := form.Option{Label: flowLabels[flow], Selected: flow == l.flowName || l.flowName == "" && i == 0, Disabled: l.flow.live()}
		out = append(out, func(gtx layout.Context) layout.Dimensions {
			return l.flowChoices[i].Radio(gtx, s.frame.Focusable, s.env, o)
		})
	}
	return out
}

func (l *loginPanel) flowRows(s *scene, flow string) []layout.Widget {
	if flow == rpc.AuthFlowAPIKey {
		return l.keyRows(s)
	}
	if l.flow.live() && l.flow.flow == flow {
		return l.challengeRows(s)
	}
	out := l.outcomeRows(s, flow)
	return append(out, l.button(s, &l.begin, l.beginLabel(flow), chrome.ButtonPoint))
}

func (l *loginPanel) beginLabel(flow string) string {
	if l.flow.ended && l.flow.flow == flow && !l.flow.succeeded() {
		return "Try again"
	}
	return "Continue"
}

func (l *loginPanel) keyRows(s *scene) []layout.Widget {
	d, _ := l.chosen()
	l.key.Hint = d.KeyHint
	out := []layout.Widget{func(gtx layout.Context) layout.Dimensions { return l.key.Layout(gtx, s.frame.Focusable, s.env) }}
	if d.KeyHint != "" {
		out = append(out, s.note(d.KeyHint))
	}
	if l.flow.flow == rpc.AuthFlowAPIKey {
		out = append(out, l.outcomeRows(s, rpc.AuthFlowAPIKey)...)
	}
	l.begin.Busy = ""
	if l.blocked() {
		l.begin.Busy = "Logging in"
	}
	return append(out, l.button(s, &l.begin, "Log in", chrome.ButtonPoint))
}

func (l *loginPanel) outcomeRows(s *scene, flow string) []layout.Widget {
	if l.flow.flow != flow || !l.flow.began {
		return nil
	}
	var out []layout.Widget
	if l.flow.fault != "" {
		out = append(out, s.alert(l.flow.fault))
	}
	switch l.flow.status.State {
	case rpc.AuthStateFailed:
		out = append(out, s.alert(messages.PanelSignInFailed(l.flow.status.Error)))
	case rpc.AuthStateCancelled:
		out = append(out, s.para("Login stopped."))
	case rpc.AuthStateExpired:
		out = append(out, s.alert("The login expired before it finished."))
	}
	if l.recheck {
		out = append(out, s.note("Checking whether the login finished before offering another attempt."))
	}
	return out
}

func (l *loginPanel) challengeRows(s *scene) []layout.Widget {
	out := []layout.Widget{s.para(authProgress[l.flow.status.State])}
	if c := l.flow.status.Challenge; c != nil {
		out = append(out, l.linkRows(s, c)...)
		if note := expiry(c.ExpiresAt); note != "" {
			out = append(out, s.note(note))
		}
	}
	if l.flow.flow == rpc.AuthFlowManualCode && l.flow.id != "" {
		out = append(out, func(gtx layout.Context) layout.Dimensions { return l.paste.Layout(gtx, s.frame.Focusable, s.env) })
		if l.flow.fault != "" {
			out = append(out, s.alert(l.flow.fault))
		}
		out = append(out, l.button(s, &l.send, "Submit code", chrome.ButtonPoint))
	}
	if l.openErr != "" {
		out = append(out, s.alert(l.openErr))
	}
	out = append(out, l.button(s, &l.cancel, "Stop login", chrome.ButtonSecondary))
	return append(out, s.note("Closing this panel stops login."))
}

func (l *loginPanel) linkRows(s *scene, c *rpc.AuthChallenge) []layout.Widget {
	var out []layout.Widget
	link := c.AuthorizationURL
	if link == "" {
		link = c.VerificationURL
	}
	if c.Prompt != "" {
		out = append(out, s.para(c.Prompt))
	}
	if link != "" {
		l.openLink.Busy = ""
		if l.opening {
			l.openLink.Busy = "Opening"
		}
		out = append(out, s.code(link), l.button(s, &l.openLink, openLabel(l.flow.flow), chrome.ButtonSecondary), l.button(s, &l.copyLink, "Copy link", chrome.ButtonQuiet))
	}
	if c.UserCode != "" {
		out = append(out, s.para(messages.PanelSignInCode(c.UserCode)), l.button(s, &l.copyCode, "Copy code", chrome.ButtonQuiet))
	}
	return out
}

func openLabel(flow string) string {
	if flow == rpc.AuthFlowCursorDeepLink {
		return "Open Cursor"
	}
	return "Open in browser"
}
