//go:build gui

package manage

import (
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"strings"

	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/form"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/panel"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	failuresPageLimit = 50
	consentWord       = "yes"
	reporterTarget    = "failure-reporting"
	ghNotice          = "Gh mode reads a token once through `gh auth token --hostname github.com --no-refresh` each time it reports; dalgona never logs in, refreshes, or borrows another credential."
)

var confirmPolicy = textinput.Policy{Lines: textinput.SingleLine, Limit: textinput.Limit{Unit: textinput.Bytes, Max: 16}}

type Failures struct {
	base
	endpoint client.EndpointID
	pick     []form.Control
	epoch    uint64
	records  []rpc.FailureSummary
	cursor   string
	loading  bool
	listErr  error
	loaded   bool
	more     form.Control
	reload   form.Control
	open     []form.Control
	record   *rpc.FailureRecord
	raw      jsontext.Value
	readErr  error
	reading  bool
	export   form.Control
	exported string
	expErr   error
	report   reportingPanel
	pending  map[client.EndpointID]*reportingWrites
}

type reportingWrites struct {
	latest          string
	requestedMethod string
	enable          mutation
	disable         mutation
}

type reportingPanel struct {
	*reportingWrites
	link     client.Link
	readID   uint64
	state    *rpc.ReportingState
	err      error
	loading  bool
	method   string
	methods  []form.Control
	confirm  form.Field
	enableB  form.Control
	disableB form.Control
	result   string
	auth     *authFlow
}

func newFailures(h *Hub) *Failures {
	f := &Failures{pending: make(map[client.EndpointID]*reportingWrites)}
	f.init(h)
	f.selectEndpoint("")
	return f
}

func (f *Failures) Opened(route shell.Route) {
	f.reopen()
	if id := route.Thread.Endpoint; id != "" && id != f.endpoint {
		f.selectEndpoint(id)
	}
}

func (f *Failures) selectEndpoint(id client.EndpointID) {
	if w := f.report.reportingWrites; w != nil && (w.enable.unresolved() || w.disable.unresolved()) {
		w.enable.orphan()
		w.disable.orphan()
		f.pending[f.endpoint] = w
	}
	w := f.pending[id]
	if w == nil {
		w = new(reportingWrites)
	}
	delete(f.pending, id)
	f.endpoint = id
	f.resetRecords()
	f.report = reportingPanel{reportingWrites: w, confirm: form.Field{Policy: confirmPolicy}, auth: newAuthFlow()}
}

func (f *Failures) resetRecords() {
	f.epoch++
	f.records, f.cursor, f.loading, f.listErr, f.loaded = nil, "", false, nil, false
	f.record, f.raw, f.readErr, f.reading, f.exported, f.expErr = nil, nil, nil, false, "", nil
}

func (r *reportingPanel) reconnect(link client.Link) {
	r.link, r.state, r.loading, r.err = link, nil, false, nil
	r.readID++
	r.result = ""
	r.enable.orphan()
	r.disable.orphan()
}

func (f *Failures) syncReportingLink(b binding) {
	r := &f.report
	if b.gate(rpc.FeatureReporting, "reporting") != "" {
		if r.link != (client.Link{}) {
			r.reconnect(client.Link{})
		}
	} else if r.link != b.link {
		r.reconnect(b.link)
	}
}

func (f *Failures) Layout(gtx layout.Context, host shell.Env) layout.Dimensions {
	env := f.scene(host)
	f.syncReportingLink(bind(env.View, f.endpoint))
	f.work.settle()
	f.chooseEndpoint(gtx, env)
	b := bind(env.View, f.endpoint)
	f.syncReportingLink(b)
	f.updateList(gtx, b)
	f.reload.Busy = ""
	if f.loading {
		f.reload.Busy = "Loading"
	}
	r := &f.report
	if b.gate(rpc.FeatureReporting, "reporting") == "" {
		if r.needsInitialRead() {
			f.readReporting(b, "")
		}
		f.updateReporting(gtx, env, b)
	}
	f.flush(env)
	return f.show(gtx, env, page{
		title:   "Failures and reporting",
		context: panel.EndpointContext(env.View, f.endpoint),
		body:    f.body(env, b),
		footer:  []action{{ctl: &f.reload, label: "Reload", kind: chrome.ButtonQuiet}},
	})
}

func (f *Failures) chooseEndpoint(gtx layout.Context, env scene) {
	eps := env.View.Endpoints()
	if f.endpoint == "" && len(eps) > 0 {
		f.endpoint = cmpEndpoint(env.Thread.Endpoint, eps[0].ID)
	}
	at := pickedControl(gtx, f.pick, len(eps))
	if at >= 0 && eps[at].ID != f.endpoint {
		f.selectEndpoint(eps[at].ID)
	}
}

func (f *Failures) list(b binding, cursor string) {
	f.loading, f.listErr = true, nil
	epoch := f.epoch
	f.work.spawn(func() func() {
		var page rpc.FailuresListResult
		err := f.hub.call(b, metadataDeadline, rpc.MethodFailuresList, rpc.FailuresListParams{Cursor: cursor, Limit: failuresPageLimit}, &page)
		return func() {
			if f.epoch != epoch {
				return
			}
			f.loading, f.listErr = false, err
			if err == nil {
				f.loaded, f.cursor = true, page.NextCursor
				f.records = append(f.records, page.Records...)
			}
		}
	})
}

func (f *Failures) needsInitialPage(b binding) bool {
	return !f.loaded && !f.loading && f.listErr == nil && b.gate(rpc.FeatureFailureRecords, "failure records") == ""
}

func (f *Failures) reloadList(b binding) {
	f.resetRecords()
	f.report.state, f.report.err, f.report.loading = nil, nil, false
	if b.gate(rpc.FeatureReporting, "reporting") == "" {
		var release []*mutation
		for _, op := range []*mutation{&f.report.enable, &f.report.disable} {
			if op.reloadable() {
				release = append(release, op)
			}
		}
		f.readReporting(b, "", release...)
	}
}

func (f *Failures) updateList(gtx layout.Context, b binding) {
	if f.reload.Clicked(gtx) {
		f.reloadList(b)
	}
	if f.needsInitialPage(b) {
		f.list(b, "")
	}
	if clicked(gtx, &f.more, f.loading || f.cursor == "") {
		f.list(b, f.cursor)
	}
	at := pickedControl(gtx, f.open, len(f.records))
	if at >= 0 && !f.reading {
		f.read(b, f.records[at].ID)
	}
	if clicked(gtx, &f.export, f.raw == nil) {
		f.exportRecord()
	}
}

func (f *Failures) read(b binding, id string) {
	f.reading, f.readErr, f.record, f.raw, f.exported, f.expErr = true, nil, nil, nil, "", nil
	epoch := f.epoch
	f.work.spawn(func() func() {
		var raw jsontext.Value
		err := f.hub.call(b, metadataDeadline, rpc.MethodFailuresRead, rpc.FailureReadParams{ID: id}, &raw)
		var rec rpc.FailureRecord
		if err == nil {
			err = json.Unmarshal(raw, &rec)
		}
		return func() {
			if f.epoch != epoch {
				return
			}
			f.reading, f.readErr = false, err
			if err == nil {
				f.record, f.raw = &rec, raw
			}
		}
	})
}

func (f *Failures) exportRecord() {
	raw, id := f.raw, f.record.ID
	f.work.spawn(func() func() {
		err := f.hub.export("dalgona-failure-"+id+".json", raw)
		return func() {
			f.exported, f.expErr = exportResult(err, "Exported the masked record. Exporting never enables reporting.")
		}
	})
}

func (f *Failures) body(env scene, b binding) []layout.Widget {
	out := []layout.Widget{f.endpointChoice(env)}
	if gate := b.gate(rpc.FeatureFailureRecords, "failure records"); gate != "" {
		out = append(out, sayer(env, toneWarning, gate))
	} else {
		out = append(out, f.recordWidgets(env)...)
	}
	out = append(out, sayer(env, toneHeading, messages.ManageReportingOn(string(f.endpoint))))
	if gate := b.gate(rpc.FeatureReporting, "failure reporting"); gate != "" {
		return append(out, sayer(env, toneWarning, gate))
	}
	return append(out, f.reportingWidgets(env)...)
}

func (f *Failures) endpointChoice(env scene) layout.Widget {
	return endpointChoiceWidget(env, &f.pick, f.endpoint, func(e state.EndpointView) string {
		return messages.ManageFailuresOn(string(e.ID), state.PhaseName(e.Phase))
	})
}

func (f *Failures) recordWidgets(env scene) []layout.Widget {
	var out []layout.Widget
	switch {
	case f.listErr != nil:
		return []layout.Widget{sayer(env, toneFailed, messages.ManageRecordsFailed(explain(f.listErr)))}
	case f.loading && len(f.records) == 0:
		return []layout.Widget{sayer(env, toneDim, "Loading failure records…")}
	case f.loaded && len(f.records) == 0:
		out = append(out, sayer(env, toneBody, messages.ManageNoRecords(string(f.endpoint))))
	}
	f.open = fitControls(f.open, len(f.records))
	for i, r := range f.records {
		label := fmt.Sprintf("%s · %s · %s · %s", r.Time, r.Class, cmp.Or(r.Tool, "no tool"), recordStatus(r))
		out = append(out, buttons(env, action{ctl: &f.open[i], label: label, kind: chrome.ButtonQuiet}))
	}
	if f.cursor != "" {
		out = append(out, buttons(env, action{ctl: &f.more, label: "Load more records", kind: chrome.ButtonQuiet, off: f.loading}))
	}
	return append(out, f.viewer(env)...)
}

func recordStatus(r rpc.FailureSummary) string {
	switch {
	case r.ContentFree:
		return "content removed"
	case r.Reportable:
		return "reportable"
	}
	return "local only"
}

func (f *Failures) viewer(env scene) []layout.Widget {
	switch {
	case f.reading:
		return []layout.Widget{sayer(env, toneDim, "Reading the record…")}
	case f.readErr != nil:
		return []layout.Widget{sayer(env, toneFailed, readFailure(f.readErr))}
	case f.record == nil:
		return nil
	}
	r := f.record
	out := []layout.Widget{
		sayer(env, toneHeading, messages.ManageRecord(r.ID, string(f.endpoint))),
		sayer(env, toneDim, fmt.Sprintf("%s · %s · %s", r.Time, r.Class, cmp.Or(r.Tool, "no tool"))),
	}
	if r.ContentFree {
		out = append(out, sayer(env, toneWarning, "This record's content was removed by masking; only its metadata remains."))
	}
	out = append(out, sayer(env, toneCode, excerpt("Error", r.Error)), sayer(env, toneCode, excerpt("Output", r.Output)), sayer(env, toneCode, excerpt("Arguments", r.Args)))
	if len(r.Stack) > 0 {
		lines := make([]string, len(r.Stack))
		for i, fr := range r.Stack {
			lines[i] = fmt.Sprintf("%s %s:%d", fr.Function, fr.File, fr.Line)
		}
		out = append(out, sayer(env, toneCode, strings.Join(lines, "\n")))
	}
	out = append(out, buttons(env, action{ctl: &f.export, label: "Export record", kind: chrome.ButtonSecondary}))
	if f.exported != "" {
		out = append(out, sayer(env, toneAdded, f.exported))
	}
	if f.expErr != nil {
		out = append(out, sayer(env, toneFailed, messages.ManageExportFailed(f.expErr.Error())))
	}
	return out
}

func readFailure(err error) string {
	if kindOf(err) == rpc.ErrorNotFound {
		return "The record is gone; it was removed after the list loaded."
	}
	return messages.ManageRecordFailed(explain(err))
}

func excerpt(name, text string) string {
	if text == "" {
		return messages.ManageExcerptUnavailable(name)
	}
	return name + ": " + text
}

func (r *reportingPanel) needsInitialRead() bool { return r.state == nil && !r.loading && r.err == nil }

func (f *Failures) readReporting(b binding, method string, release ...*mutation) {
	r := &f.report
	if b.link != r.link {
		return
	}
	r.confirm.Set("")
	r.loading, r.err = true, nil
	r.readID++
	epoch, readID := f.epoch, r.readID
	f.work.spawn(func() func() {
		var st rpc.ReportingState
		err := f.hub.call(b, metadataDeadline, rpc.MethodReportingRead, rpc.ReportingReadParams{Method: method}, &st)
		return func() {
			if f.epoch != epoch || r.readID != readID {
				return
			}
			r.loading, r.err = false, err
			if err != nil {
				return
			}
			for _, op := range release {
				op.state, op.err = outcomeIdle, nil
			}
			f.showReporting(b, &st)
		}
	})
}

func (f *Failures) showReporting(b binding, st *rpc.ReportingState) {
	r := &f.report
	enabled := r.latest == r.enable.id && r.enable.state == outcomeDone
	if enabled != st.Enabled || enabled && r.requestedMethod != st.Method {
		r.result = ""
	}
	r.state, r.method = st, st.Method
	r.confirm.Set("")
	if st.Method == "app" && r.auth.target.ID == reporterTarget && !r.auth.active() {
		r.auth.epoch++
		r.auth.load(f.hub, &f.work, b, "")
	}
}

func (f *Failures) updateReporting(gtx layout.Context, env scene, b binding) {
	r := &f.report
	r.confirm.Update(gtx, f.frame.RequestDismiss)
	methods := []string{"app", "gh"}
	at := pickedControl(gtx, r.methods, len(methods))
	if at >= 0 && r.state != nil && methods[at] != r.method && !r.busy() {
		f.readReporting(b, methods[at])
	}
	if clicked(gtx, &r.enableB, !r.canEnable()) {
		f.enable(b)
	}
	if clicked(gtx, &r.disableB, r.state == nil || r.disable.unresolved() || r.enable.running()) {
		f.disable(b)
	}
	f.checkReporting(gtx, env, b)
	f.updateReportAuth(gtx, env, b, r)
}

func (f *Failures) checkReporting(gtx layout.Context, env scene, b binding) {
	r := &f.report
	f.hub.checkOutcome(gtx, &f.work, env.View, &r.enable, func(raw jsontext.Value) {
		var result rpc.ReportingEnableResult
		if err := json.Unmarshal(raw, &result); err != nil {
			r.enable.state, r.enable.err = outcomeUnknown, err
			return
		}
		if r.latest != r.enable.id {
			f.readReporting(b, "")
			return
		}
		f.enabled(b, result.ConsentReceipt)
	})
	f.hub.checkOutcome(gtx, &f.work, env.View, &r.disable, func(raw jsontext.Value) {
		var result rpc.ReportingDisableResult
		if err := json.Unmarshal(raw, &result); err != nil {
			r.disable.state, r.disable.err = outcomeUnknown, err
			return
		}
		f.disabled(b, result)
	})
}

func (r *reportingPanel) busy() bool {
	return r.loading || r.enable.unresolved() || r.disable.unresolved()
}

func (r *reportingPanel) canEnable() bool {
	return r.state != nil && !r.state.Enabled && r.state.Available && !r.busy() && r.err == nil && r.confirm.Text() == consentWord
}

func (f *Failures) updateReportAuth(gtx layout.Context, env scene, b binding, r *reportingPanel) {
	if r.state == nil || r.method != "app" {
		return
	}
	if r.auth.target.ID != reporterTarget {
		r.auth.bind(rpc.AuthTarget{Kind: rpc.AuthKindReporter, ID: reporterTarget}, "Reporter App")
	}
	ep, _ := endpointView(env.View, f.endpoint)
	r.auth.update(gtx, authWork{hub: f.hub, work: &f.work, view: env.View, bind: b, frame: &f.frame}, ep.Kind)
	if r.auth.reloadClicked(gtx) || !r.auth.loaded && !r.auth.loading && r.auth.loadErr == nil {
		r.auth.load(f.hub, &f.work, b, "")
	}
}

func (f *Failures) enable(b binding) {
	r := &f.report
	op := &r.enable
	r.requestedMethod = r.method
	id := op.begin(rpc.MethodReportingEnable, b, true)
	r.latest, r.result = id, ""
	params := rpc.ReportingEnableParams{Method: r.method, TextHash: r.state.TextHash, Confirmation: r.confirm.Text(), OperationID: id}
	f.work.spawn(func() func() {
		var res rpc.ReportingEnableResult
		err := f.hub.call(b, pageDeadline, rpc.MethodReportingEnable, params, &res)
		return func() {
			if !op.finish(id, err) {
				return
			}
			if err == nil {
				f.enabled(b, res.ConsentReceipt)
				return
			}
			if kindOf(err) == rpc.ErrorStaleRevision {
				r.result = "The consent text changed; read the new text and type yes again."
			}
			f.readReporting(b, params.Method)
		}
	})
}

func (f *Failures) enabled(b binding, receipt *rpc.ReportingConsentReceipt) {
	f.report.state = nil
	if receipt == nil {
		f.report.result = messages.ManageReportingEnabled(f.report.requestedMethod)
	} else {
		f.report.result = messages.ManageConsentReceipt(receipt.Method, receipt.Time)
	}
	f.announce(platform.AnnounceCompletion, "Failure reporting enabled")
	f.readReporting(b, "")
}

func (f *Failures) disable(b binding) {
	op := &f.report.disable
	id := op.begin(rpc.MethodReportingDisable, b, true)
	f.report.latest, f.report.result = id, ""
	f.work.spawn(func() func() {
		var res rpc.ReportingDisableResult
		err := f.hub.call(b, pageDeadline, rpc.MethodReportingDisable, rpc.OperationParams{OperationID: id}, &res)
		return func() {
			if !op.finish(id, err) {
				return
			}
			if err == nil {
				f.disabled(b, res)
				return
			}
			f.readReporting(b, "")
		}
	})
}

func (f *Failures) disabled(b binding, result rpc.ReportingDisableResult) {
	f.report.state = nil
	f.report.result = messages.ManageReportingDisabled(result.QueuedReportsDeleted)
	f.announce(platform.AnnounceCompletion, "Failure reporting disabled")
	f.readReporting(b, "")
}

func (f *Failures) reportingWidgets(env scene) []layout.Widget {
	r := &f.report
	out := f.reportingState(env)
	out = append(out, r.enable.line(env), r.disable.line(env))
	if r.result != "" {
		out = append(out, sayer(env, toneBody, r.result))
	}
	return out
}

func (f *Failures) reportingState(env scene) []layout.Widget {
	r := &f.report
	switch {
	case r.err != nil:
		return []layout.Widget{sayer(env, toneFailed, messages.ManageReportingFailed(explain(r.err)))}
	case r.state == nil:
		return []layout.Widget{sayer(env, toneDim, "Loading reporting state…")}
	}
	st := r.state
	out := []layout.Widget{f.methodChoice(env), sayer(env, toneBody, reportingSummary(*st))}
	if st.Restriction != nil {
		out = append(out, sayer(env, toneWarning, messages.ManageReportingRestricted(st.Restriction.Kind, st.Restriction.Message, st.Restriction.Until)))
	}
	if st.UncertainCount > 0 {
		out = append(out, sayer(env, toneWarning, messages.ManageDeliveryUncertain(st.UncertainCount)))
	}
	if r.method == "gh" {
		out = append(out, sayer(env, toneDim, ghNotice))
	}
	out = append(out, f.consentWidgets(env, *st)...)
	if r.method == "app" {
		out = append(out, sayer(env, toneHeading, "Reporter App login"))
		ep, _ := endpointView(env.View, f.endpoint)
		out = append(out, r.auth.widgets(env, ep.Kind)...)
	}
	return out
}

func reportingSummary(st rpc.ReportingState) string {
	state := "off"
	if st.Enabled {
		state = "on"
	}
	return messages.ManageReportingSummary(state, st.Method, st.Authorization, st.QueueCount)
}

func (f *Failures) methodChoice(env scene) layout.Widget {
	r := &f.report
	methods := []string{"app", "gh"}
	r.methods = fitControls(r.methods, len(methods))
	return func(gtx layout.Context) layout.Dimensions {
		items := make([]layout.Widget, len(methods))
		for i, m := range methods {
			label := messages.ManageReportWith(m)
			items[i] = func(gtx layout.Context) layout.Dimensions {
				return r.methods[i].Item(gtx, env.owner.frame.Focusable, env.Env, form.Option{Label: label, Selected: m == r.method, Disabled: r.busy(), Content: sayer(env, toneBody, label)})
			}
		}
		return form.Flow(gtx, theme.Space2, items...)
	}
}

func (f *Failures) consentWidgets(env scene, st rpc.ReportingState) []layout.Widget {
	r := &f.report
	disable := buttons(env, action{ctl: &r.disableB, label: "Disable reporting", kind: chrome.ButtonDestructive, off: r.disable.unresolved() || r.enable.running()})
	removal := sayer(env, toneDim, "Disabling removes the consent receipt, Reporter App credentials, and queued excerpts. Issues already published on GitHub stay published.")
	if st.Enabled {
		return []layout.Widget{removal, disable}
	}
	if !st.Available {
		return []layout.Widget{sayer(env, toneWarning, messages.ManageReportingUnavailable(st.Method)), removal, disable}
	}
	return []layout.Widget{
		sayer(env, toneBody, st.ConsentText),
		func(gtx layout.Context) layout.Dimensions {
			if r.loading || r.enable.running() || r.disable.running() {
				return disabledFieldLayout(gtx, env, &r.confirm, "Type yes to agree to the text above")
			}
			return fieldLayout(gtx, env, &r.confirm, "Type yes to agree to the text above")
		},
		buttons(env, action{ctl: &r.enableB, label: "Enable reporting", kind: chrome.ButtonPoint, off: !r.canEnable()}),
		removal, disable,
	}
}
