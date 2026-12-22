//go:build gui

package manage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"gioui.org/io/clipboard"
	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/panel"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

type diagnosticRun struct {
	endpoint client.EndpointID
	online   bool
	local    bool
	rows     []DiagnosticRow
	exit     int
	err      error
	running  bool
	stop     context.CancelFunc
	serial   uint64
}

type Diagnostics struct {
	base
	endpoint client.EndpointID
	pick     []form.Control
	run      diagnosticRun
	serial   uint64
	offline  form.Control
	online   form.Control
	cancel   form.Control
	copyBtn  form.Control
	export   form.Control
	copied   string
	exported string
	expErr   error
}

func newDiagnostics(h *Hub) *Diagnostics {
	d := &Diagnostics{}
	d.init(h)
	return d
}

func (d *Diagnostics) Opened(route shell.Route) {
	d.reopen()
	if route.Thread.Endpoint != "" && route.Thread.Endpoint != d.endpoint {
		d.endpoint, d.run = route.Thread.Endpoint, diagnosticRun{}
	}
}

func (d *Diagnostics) Layout(gtx layout.Context, host shell.Env) layout.Dimensions {
	env := d.scene(host)
	d.work.settle()
	d.chooseEndpoint(gtx, env)
	b := bind(env.View, d.endpoint)
	if clicked(gtx, &d.offline, d.run.running || d.blocked(env, b) != "") {
		d.start(b, false)
	}
	if clicked(gtx, &d.online, d.run.running || d.blocked(env, b) != "") {
		d.start(b, true)
	}
	if clicked(gtx, &d.cancel, !d.run.running) {
		d.run.stop()
	}
	if clicked(gtx, &d.copyBtn, len(d.run.rows) == 0) {
		d.copied = d.report()
	}
	if clicked(gtx, &d.export, len(d.run.rows) == 0) {
		d.exportReport()
	}
	if d.copied != "" {
		gtx.Execute(clipboard.WriteCmd{Type: "application/text", Data: io.NopCloser(strings.NewReader(d.copied))})
		d.copied = ""
		d.exported = "Copied the masked diagnostics."
	}
	d.flush(env)
	return d.show(gtx, env, page{
		title:   "Diagnostics",
		context: panel.EndpointContext(env.View, d.endpoint),
		body:    d.body(env, b),
		footer:  d.footer(env, b),
	})
}

func (d *Diagnostics) chooseEndpoint(gtx layout.Context, env scene) {
	eps := env.View.Endpoints()
	if d.endpoint == "" && len(eps) > 0 {
		d.endpoint = cmpEndpoint(env.Thread.Endpoint, eps[0].ID)
	}
	at := pickedControl(gtx, d.pick, len(eps))
	if at >= 0 && eps[at].ID != d.endpoint && !d.run.running {
		d.endpoint, d.run = eps[at].ID, diagnosticRun{}
	}
}

func (d *Diagnostics) local(env scene) bool {
	e, _ := endpointView(env.View, d.endpoint)
	return e.Kind == client.EndpointLocal
}

func (d *Diagnostics) blocked(env scene, b binding) string {
	switch {
	case b.live:
		return b.gate(rpc.FeatureDiagnostics, "diagnostics")
	case d.local(env):
		return ""
	}
	return messages.ManageDiagnosticsBlocked(string(d.endpoint), state.PhaseName(b.phase))
}

func (d *Diagnostics) start(b binding, online bool) {
	d.serial++
	ctx, stop := context.WithTimeout(d.hub.ctx, pageDeadline)
	d.run = diagnosticRun{endpoint: d.endpoint, online: online, local: !b.live, running: true, stop: stop, serial: d.serial}
	serial, endpoint := d.serial, d.endpoint
	d.work.spawn(func() func() {
		defer stop()
		rows, exit, err := d.diagnose(ctx, b, endpoint, online)
		return func() {
			if d.run.serial != serial {
				return
			}
			d.run.running, d.run.rows, d.run.exit, d.run.err = false, rows, exit, err
			d.announce(platform.AnnounceCompletion, messages.ManageDiagnosticsFinished(string(endpoint)))
		}
	})
}

func (d *Diagnostics) diagnose(ctx context.Context, b binding, endpoint client.EndpointID, online bool) ([]DiagnosticRow, int, error) {
	if !b.live {
		rows, err := d.hub.deps.Lifecycle.Diagnose(ctx, endpoint, online)
		return rows, localExitCode(rows), err
	}
	var res rpc.DiagnosticsRunResult
	if err := d.hub.callContext(ctx, operationRequest{binding: b, deadline: pageDeadline, method: rpc.MethodDiagnosticsRun, params: rpc.DiagnosticsRunParams{Online: online}, result: &res}); err != nil {
		return nil, 0, err
	}
	rows := make([]DiagnosticRow, len(res.Rows))
	for i, r := range res.Rows {
		rows[i] = DiagnosticRow(r)
	}
	return rows, res.ExitCode, nil
}

func localExitCode(rows []DiagnosticRow) int {
	if slices.ContainsFunc(rows, func(r DiagnosticRow) bool { return r.Status == "fail" }) {
		return 1
	}
	return 0
}

func (d *Diagnostics) footer(env scene, b binding) []action {
	off := d.run.running || d.blocked(env, b) != ""
	return []action{
		{ctl: &d.offline, label: "Run local checks", kind: chrome.ButtonPoint, off: off},
		{ctl: &d.online, label: "Run online checks", kind: chrome.ButtonSecondary, off: off},
	}
}

func (d *Diagnostics) body(env scene, b binding) []layout.Widget {
	out := []layout.Widget{
		d.endpointChoice(env),
		sayer(env, toneBody, "Local checks read configuration, credentials, and the daemon's state without contacting anyone. Online checks also send one bounded model-list request to each configured provider."),
		sayer(env, toneDim, "Neither run starts a daemon, repairs configuration, or changes credentials. Checks start only when you choose one."),
	}
	if reason := d.blocked(env, b); reason != "" {
		out = append(out, sayer(env, toneWarning, reason))
	}
	return append(out, d.results(env)...)
}

func (d *Diagnostics) endpointChoice(env scene) layout.Widget {
	return endpointChoiceWidget(env, &d.pick, d.endpoint, func(e state.EndpointView) string {
		return messages.ManageDiagnose(string(e.ID), state.PhaseName(e.Phase))
	})
}

func (d *Diagnostics) results(env scene) []layout.Widget {
	r := d.run
	switch {
	case r.running:
		return []layout.Widget{sayer(env, toneDim, messages.ManageRunningChecks(modeWord(r.online), string(r.endpoint))), buttons(env, action{ctl: &d.cancel, label: "Stop checks", kind: chrome.ButtonQuiet})}
	case errors.Is(r.err, context.Canceled) || kindOf(r.err) == "cancelled":
		return []layout.Widget{sayer(env, toneWarning, "Checks stopped; no result is shown as complete.")}
	case r.err != nil:
		return []layout.Widget{sayer(env, toneFailed, messages.ManageChecksFailed(string(r.endpoint), explain(r.err)))}
	case r.rows == nil:
		return nil
	}
	out := []layout.Widget{sayer(env, toneHeading, messages.ManageChecks(modeWord(r.online), string(r.endpoint), r.local))}
	for _, row := range r.rows {
		out = append(out, sayer(env, rowTone(row.Status), fmt.Sprintf("%s · %s · %s", statusLabel(row.Status), row.Check, row.Detail)))
	}
	out = append(out, sayer(env, exitTone(r.exit), messages.ManageExitCode(r.exit)))
	out = append(out, buttons(env,
		action{ctl: &d.copyBtn, label: "Copy diagnostics", kind: chrome.ButtonQuiet},
		action{ctl: &d.export, label: "Export diagnostics", kind: chrome.ButtonQuiet}))
	if d.exported != "" {
		out = append(out, sayer(env, toneAdded, d.exported))
	}
	if d.expErr != nil {
		out = append(out, sayer(env, toneFailed, messages.ManageExportFailed(d.expErr.Error())))
	}
	return out
}

func modeWord(online bool) string {
	if online {
		return "Online"
	}
	return "Local"
}

func rowTone(status string) tone {
	switch status {
	case "fail":
		return toneFailed
	case "warn":
		return toneWarning
	}
	return toneBody
}

func exitTone(code int) tone {
	if code != 0 {
		return toneFailed
	}
	return toneDim
}

func statusLabel(status string) string {
	switch status {
	case "ok":
		return "OK"
	case "warn":
		return "Warning"
	case "fail":
		return "Failed"
	}
	return status
}

func (d *Diagnostics) report() string {
	var b strings.Builder
	b.WriteString(messages.ManageDiagnosticsHeading(string(d.run.endpoint), strings.ToLower(modeWord(d.run.online))))
	for _, row := range d.run.rows {
		fmt.Fprintf(&b, "%s\t%s\t%s\n", row.Status, row.Check, row.Detail)
	}
	b.WriteString(strings.ToLower(messages.ManageExitCode(d.run.exit)))
	b.WriteByte('\n')
	return b.String()
}

func (d *Diagnostics) exportReport() {
	text := d.report()
	d.exported, d.expErr = "", nil
	d.work.spawn(func() func() {
		err := d.hub.export("dalgona-diagnostics.txt", []byte(text))
		return func() {
			d.exported, d.expErr = exportResult(err, "Exported the masked diagnostics.")
		}
	})
}
