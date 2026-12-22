//go:build gui

package manage

import (
	"cmp"
	"encoding/json/jsontext"
	"image"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gioui.org/io/key"
	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestDiagnosticsWaitForAnExplicitRunAndKeepTheirTarget(t *testing.T) {
	r := newRig(t)
	r.connect(remoteEndpoint)
	p := r.panels.Diagnostics
	r.life.diag = []DiagnosticRow{{Status: "ok", Check: "config", Detail: "settings.toml parsed"}}
	r.daemon.onAt(remoteEndpoint, rpc.MethodDiagnosticsRun, func(c call) (any, error) {
		return rpc.DiagnosticsRunResult{Rows: []rpc.DiagnosticRow{{Status: "fail", Check: "provider", Detail: "remote provider refused"}}, ExitCode: 1}, nil
	})
	p.Opened(shell.Route{Panel: "doctor", Thread: state.ThreadKey{Endpoint: localEndpoint}})
	r.settle(p, &p.work)
	if len(r.life.diags) != 0 || len(r.daemon.sent(rpc.MethodDiagnosticsRun)) != 0 {
		t.Fatal("opening diagnostics must not run checks")
	}
	r.click(p, "Run local checks")
	r.settle(p, &p.work)
	if len(r.life.diags) != 1 || r.life.diags[0] {
		t.Fatalf("a disconnected local endpoint must run the lifecycle Diagnose offline; got %v", r.life.diags)
	}
	r.mustShow("OK · config · settings.toml parsed")
	r.mustShow("Exit code 0")
	r.click(p, "Diagnose builder · Connected")
	r.click(p, "Run online checks")
	r.settle(p, &p.work)
	runs := r.daemon.sent(rpc.MethodDiagnosticsRun)
	if len(runs) != 1 || runs[0].link.Endpoint != remoteEndpoint || !params[rpc.DiagnosticsRunParams](t, runs[0]).Online {
		t.Fatalf("online checks %+v; want one online run on builder", runs)
	}
	if len(r.life.diags) != 1 {
		t.Fatal("remote checks must not fall back to local diagnostics")
	}
	r.mustShow("Failed · provider · remote provider refused")
	r.mustShow("Exit code 1")
	r.mustHide("settings.toml parsed")
}

func TestDiagnosticsCancelShowsNoResultAndARerunReplacesIt(t *testing.T) {
	r := newRig(t)
	r.connect(remoteEndpoint)
	p := r.panels.Diagnostics
	gate := r.daemon.gate(rpc.MethodDiagnosticsRun)
	r.daemon.onAt(remoteEndpoint, rpc.MethodDiagnosticsRun, func(call) (any, error) {
		return rpc.DiagnosticsRunResult{Rows: []rpc.DiagnosticRow{{Status: "warn", Check: "provider", Detail: "slow answer"}}}, nil
	})
	p.Opened(shell.Route{Panel: "doctor", Thread: state.ThreadKey{Endpoint: remoteEndpoint}})
	r.settle(p, &p.work)
	r.click(p, "Run online checks")
	r.frame(p)
	r.mustShow("Running Online checks for builder")
	r.click(p, "Stop checks")
	r.settle(p, &p.work)
	r.mustShow("Checks stopped; no result is shown as complete.")
	for _, absent := range []string{"Exit code", "Copy diagnostics", "Export diagnostics", "slow answer", "Stop checks"} {
		r.mustHide(absent)
	}
	if len(r.life.diags) != 0 {
		t.Fatal("a cancelled remote run fell back to local diagnostics")
	}
	close(gate)
	r.click(p, "Run online checks")
	r.settle(p, &p.work)
	r.mustShow("Warning · provider · slow answer")
	r.mustShow("Exit code 0")
	r.mustHide("Checks stopped")
	if runs := r.daemon.sent(rpc.MethodDiagnosticsRun); len(runs) != 2 || runs[1].link.Endpoint != remoteEndpoint {
		t.Fatalf("diagnostic runs %+v; want the cancelled run and one rerun on builder", runs)
	}
}

func TestDiagnosticsCopyCarriesTheOrderedRowsAndTheExitCode(t *testing.T) {
	r := newRig(t)
	p := r.panels.Diagnostics
	r.life.diag = []DiagnosticRow{{Status: "ok", Check: "config", Detail: "settings.toml parsed"}, {Status: "fail", Check: "daemon", Detail: "not running"}}
	p.Opened(shell.Route{Panel: "doctor", Thread: state.ThreadKey{Endpoint: localEndpoint}})
	r.settle(p, &p.work)
	r.click(p, "Run local checks")
	r.settle(p, &p.work)
	r.mustShow("Exit code 1")
	r.click(p, "Copy diagnostics")
	want := "dalgona diagnostics for " + string(localEndpoint) + " (local)\nok\tconfig\tsettings.toml parsed\nfail\tdaemon\tnot running\nexit code 1\n"
	if _, copied, ok := r.router.WriteClipboard(); !ok || string(copied) != want {
		t.Fatalf("copied %q (%v), want %q", copied, ok, want)
	}
	r.frame(p)
	r.mustShow("Copied the masked diagnostics.")
}

func reportingRig(t *testing.T) *rig {
	r := newRig(t)
	r.connect(remoteEndpoint)
	r.daemon.on(rpc.MethodFailuresList, func(call) (any, error) { return rpc.FailuresListResult{}, nil })
	r.daemon.on(rpc.MethodAuthProviders, func(call) (any, error) { return rpc.AuthProvidersResponse{}, nil })
	r.daemon.on(rpc.MethodReportingRead, func(c call) (any, error) {
		method := params[rpc.ReportingReadParams](t, c).Method
		return rpc.ReportingState{Method: cmp.Or(method, "gh"), Available: true, ConsentText: "Send masked excerpts of " + cmp.Or(method, "gh") + " failures.", TextHash: "hash-" + cmp.Or(method, "gh"), Authorization: "ready"}, nil
	})
	p := r.panels.Failures
	p.Opened(shell.Route{Panel: "failures", Thread: remoteThread})
	r.settle(p, &p.work)
	return r
}

type resizedReportingPanel struct{ shell.Panel }

func (p resizedReportingPanel) Layout(gtx layout.Context, env shell.Env) layout.Dimensions {
	gtx.Constraints = layout.Exact(image.Pt(820, 1100))
	return p.Panel.Layout(gtx, env)
}

func TestFailureReloadKeepsFocusAwayFromConsent(t *testing.T) {
	r := reportingRig(t)
	p := r.panels.Failures
	r.focus(p, p.reload.Tag())
	gate := r.daemon.gate(rpc.MethodFailuresList)
	r.key(p, key.NameSpace, 0)
	r.frame(p)
	reload := r.button("Reload")
	if !r.focused(p.reload.Tag()) || !reload.Desc.Disabled || reload.Desc.Description == "" {
		t.Error("pending Reload must keep focus and expose progress without accepting another activation")
	}
	r.key(p, key.NameSpace, 0)
	r.click(p, "Reload")
	close(gate)
	r.settle(p, &p.work)
	calls := r.daemon.sent(rpc.MethodFailuresList)
	if len(calls) != 2 || calls[1].link.Endpoint != remoteEndpoint {
		t.Fatalf("initial read and one retry on builder expected, got %+v", calls)
	}
	if !r.focused(p.reload.Tag()) || r.button("Reload").Desc.Disabled {
		t.Error("completed Reload did not retain keyboard focus for the next action")
	}
	r.mustShow("No failure records on builder.")
	wantNoPublication(t, r)
}

func TestReportingConsentCannotRepeatDuringRefresh(t *testing.T) {
	for _, kind := range []rpc.ErrorKind{rpc.ErrorStaleRevision, rpc.ErrorPermissionDenied} {
		t.Run(string(kind), func(t *testing.T) {
			r := reportingRig(t)
			p := r.panels.Failures
			r.daemon.on(rpc.MethodReportingEnable, func(call) (any, error) {
				return nil, rpc.NativeKind(kind)
			})
			r.typeInto(p, "Type yes to agree to the text above", "yes")
			r.frame(resizedReportingPanel{p})
			r.frame(p)
			wantNoPublication(t, r)
			gate := r.daemon.gate(rpc.MethodReportingRead)
			r.click(p, "Enable reporting")
			p.work.running.Wait()
			r.frame(p)
			if !r.button("Enable reporting").Desc.Disabled {
				t.Error("rejected consent remained actionable before the replacement text arrived")
			}
			r.click(p, "Enable reporting")
			close(gate)
			r.settle(p, &p.work)
			if n := len(r.daemon.sent(rpc.MethodReportingEnable)); n != 1 {
				t.Fatalf("one confirmation sent %d enables", n)
			}
			if !r.button("Enable reporting").Desc.Disabled {
				t.Fatal("refreshed consent must require new confirmation")
			}
			if kind == rpc.ErrorStaleRevision {
				r.mustShow("The consent text changed; read the new text and type yes again.")
			}
			r.mustHide("Consent receipt stored")
		})
	}
}

func TestReportingDisconnectDropsQueuedConsent(t *testing.T) {
	r := reportingRig(t)
	p := r.panels.Failures
	r.typeInto(p, "Type yes to agree to the text above", "yes")
	r.press(r.button("Enable reporting").Desc.Bounds)
	if err := r.daemon.Disconnect(remoteEndpoint); err != nil {
		t.Fatal(err)
	}
	r.await(func(v *state.View) bool { return !bind(v, remoteEndpoint).live })
	r.settle(p, &p.work)
	r.mustHide("Enable reporting")
	wantNoPublication(t, r)
	r.daemon.on(rpc.MethodReportingRead, func(call) (any, error) {
		return rpc.ReportingState{Method: "gh", Available: false}, nil
	})
	r.connect(remoteEndpoint)
	r.settle(p, &p.work)
	r.mustShow("Reporting is unavailable on this daemon with method gh; nothing can enable it here.")
	r.mustHide("Enable reporting")
	r.mustHide("Type yes to agree to the text above")
	wantNoPublication(t, r)
}

func (r *rig) reconnectBuilder(p shell.Panel) {
	r.t.Helper()
	if err := r.daemon.Disconnect(remoteEndpoint); err != nil {
		r.t.Fatal(err)
	}
	r.await(func(v *state.View) bool { return !bind(v, remoteEndpoint).live })
	r.frame(p)
	r.connect(remoteEndpoint)
	r.frame(p)
}

func (r *rig) requireReconnectedReceipt(original call, id string) {
	r.t.Helper()
	reads := r.daemon.sent(rpc.MethodOperationRead)
	if len(reads) != 1 {
		r.t.Fatalf("Check outcome sent %d receipt reads, want one", len(reads))
	}
	read := reads[0]
	if got := params[rpc.OperationParams](r.t, read).OperationID; id == "" || got != id {
		r.t.Fatalf("checked operation %q, want original id %q", got, id)
	}
	if read.link.Endpoint != original.link.Endpoint || read.link.Generation <= original.link.Generation {
		r.t.Fatalf("checked on %+v, want a newer connection to %+v", read.link, original.link)
	}
}

func (r *rig) reconnectUnavailable(p *Failures) {
	r.t.Helper()
	r.daemon.on(rpc.MethodReportingRead, func(call) (any, error) {
		return rpc.ReportingState{Method: "gh", Available: false}, nil
	})
	r.reconnectBuilder(p)
	r.await(func(*state.View) bool {
		r.frame(p)
		return p.report.state != nil && !p.report.state.Available
	})
}

func TestReportingLateEnableResultDoesNotSurviveReconnect(t *testing.T) {
	r := reportingRig(t)
	p := r.panels.Failures
	gate := r.daemon.gate(rpc.MethodReportingEnable)
	r.daemon.on(rpc.MethodReportingEnable, func(call) (any, error) {
		return rpc.ReportingEnableResult{ConsentReceipt: &rpc.ReportingConsentReceipt{SchemaVersion: 1, Method: "gh", TextHash: "hash-gh", Time: "2026-11-24T00:00:00.000Z"}, Authorization: "ready"}, nil
	})
	r.typeInto(p, "Type yes to agree to the text above", "yes")
	r.click(p, "Enable reporting")
	waitSent(t, r.daemon, rpc.MethodReportingEnable, 1)
	r.reconnectUnavailable(p)
	close(gate)
	r.settle(p, &p.work)
	r.mustHide("Consent receipt stored")
	r.mustShow("Outcome unknown on builder")
	r.mustShow("Reporting is unavailable on this daemon with method gh; nothing can enable it here.")
	if n := len(r.daemon.sent(rpc.MethodReportingEnable)); n != 1 {
		t.Fatalf("enable reporting sent %d times after reconnect, want exactly 1", n)
	}
}

func unknownEnable(t *testing.T, r *rig) call {
	t.Helper()
	p := r.panels.Failures
	r.daemon.on(rpc.MethodReportingEnable, func(call) (any, error) { return nil, errTransportLost })
	r.typeInto(p, "Type yes to agree to the text above", "yes")
	r.click(p, "Enable reporting")
	r.settle(p, &p.work)
	r.mustShow("Outcome unknown on builder")
	sent := r.daemon.sent(rpc.MethodReportingEnable)
	if len(sent) != 1 || sent[0].link.Endpoint != remoteEndpoint {
		t.Fatalf("want one consent operation on builder, got %+v", sent)
	}
	r.daemon.on(rpc.MethodOperationRead, func(call) (any, error) {
		return rpc.OperationRecord{State: "failed", Method: rpc.MethodReportingEnable, Error: rpc.NativeKind(rpc.ErrorPermissionDenied)}, nil
	})
	return sent[0]
}

func TestReportingLateCheckOutcomeFailureDoesNotSurviveReconnect(t *testing.T) {
	r := reportingRig(t)
	p := r.panels.Failures
	unknownEnable(t, r)
	gate := r.daemon.gate(rpc.MethodOperationRead)
	r.click(p, "Check outcome")
	waitSent(t, r.daemon, rpc.MethodOperationRead, 1)
	r.reconnectUnavailable(p)
	if r.button("Check outcome").Desc.Disabled {
		t.Fatal("the old connection blocked a new check")
	}
	close(gate)
	r.settle(p, &p.work)
	r.mustHide("Permission was declined")
	r.mustShow("Reporting is unavailable on this daemon with method gh; nothing can enable it here.")
	r.mustShow("Outcome unknown on builder")
	r.click(p, "Check outcome")
	r.settle(p, &p.work)
	r.mustShow("Permission was declined")
}

func TestReportingUnknownEnableSurvivesReconnectAndChecksOnOriginalEndpoint(t *testing.T) {
	r := reportingRig(t)
	p := r.panels.Failures
	first := unknownEnable(t, r)
	id := params[rpc.ReportingEnableParams](t, first).OperationID
	r.reconnectBuilder(p)
	r.settle(p, &p.work)
	r.mustShow("Outcome unknown on builder")
	r.click(p, "Reload")
	r.settle(p, &p.work)
	r.mustShow("Outcome unknown on builder")
	r.typeInto(p, "Type yes to agree to the text above", "yes")
	r.click(p, "Enable reporting")
	r.settle(p, &p.work)
	if n := len(r.daemon.sent(rpc.MethodReportingEnable)); n != 1 {
		t.Fatalf("enable while outcome unknown sent %d enables, want exactly 1", n)
	}
	r.click(p, "Check outcome")
	r.settle(p, &p.work)
	r.requireReconnectedReceipt(first, id)
	r.mustShow("Permission was declined")
	r.daemon.on(rpc.MethodReportingEnable, func(call) (any, error) {
		return rpc.ReportingEnableResult{ConsentReceipt: &rpc.ReportingConsentReceipt{SchemaVersion: 1, Method: "gh", TextHash: "hash-gh", Time: "2026-11-24T00:00:00.000Z"}, Authorization: "ready"}, nil
	})
	r.daemon.on(rpc.MethodReportingRead, reportingEnabled)
	r.typeInto(p, "Type yes to agree to the text above", "yes")
	r.click(p, "Enable reporting")
	r.settle(p, &p.work)
	sent := r.daemon.sent(rpc.MethodReportingEnable)
	if len(sent) != 2 {
		t.Fatalf("enable after failed check sent %d times, want 2", len(sent))
	}
	if second := params[rpc.ReportingEnableParams](t, sent[1]); second.OperationID == "" || second.OperationID == id {
		t.Fatalf("second enable operation id %+v, want a new id different from %q", second, id)
	}
	r.mustShow("Consent receipt stored")
}

func TestReportingUnknownDisableIsBoundToItsEndpoint(t *testing.T) {
	r := failuresRig(t)
	p := r.panels.Failures
	r.daemon.on(rpc.MethodReportingDisable, func(call) (any, error) { return nil, errTransportLost })
	r.daemon.on(rpc.MethodOperationRead, func(call) (any, error) {
		return rpc.OperationRecord{State: "failed", Method: rpc.MethodReportingDisable, Error: rpc.NativeKind(rpc.ErrorPermissionDenied)}, nil
	})
	r.click(p, "Disable reporting")
	r.settle(p, &p.work)
	r.mustShow("Outcome unknown on builder")
	p.Opened(shell.Route{Panel: "failures", Thread: localThread})
	r.settle(p, &p.work)
	r.mustHide("Check outcome")
	if r.button("Disable reporting").Desc.Disabled {
		t.Fatal("the builder request blocked disabling on local")
	}
	p.Opened(shell.Route{Panel: "failures", Thread: remoteThread})
	r.settle(p, &p.work)
	r.mustShow("Outcome unknown on builder")
	r.click(p, "Disable reporting")
	r.settle(p, &p.work)
	r.click(p, "Check outcome")
	r.settle(p, &p.work)
	sent, reads := r.daemon.sent(rpc.MethodReportingDisable), r.daemon.sent(rpc.MethodOperationRead)
	if len(sent) != 1 || len(reads) != 1 || reads[0].link.Endpoint != remoteEndpoint {
		t.Fatalf("want one disable and one receipt check on builder, got %+v and %+v", sent, reads)
	}
	id := params[rpc.OperationParams](t, sent[0]).OperationID
	if id == "" || params[rpc.OperationParams](t, reads[0]).OperationID != id {
		t.Fatal("the check did not use the original disable operation")
	}
	r.mustShow("Permission was declined")
}

func TestDiagnosticsFailureReplacesCompletedChecks(t *testing.T) {
	r := newRig(t)
	r.connect(remoteEndpoint)
	p := r.panels.Diagnostics
	p.Opened(shell.Route{Panel: "doctor", Thread: remoteThread})
	r.daemon.on(rpc.MethodDiagnosticsRun, func(call) (any, error) {
		return rpc.DiagnosticsRunResult{Rows: []rpc.DiagnosticRow{{Status: "ok", Check: "config", Detail: "parsed"}}}, nil
	})
	r.settle(p, &p.work)
	r.click(p, "Run online checks")
	r.settle(p, &p.work)
	r.mustShow("OK · config · parsed")
	r.daemon.on(rpc.MethodDiagnosticsRun, func(call) (any, error) {
		return nil, rpc.NativeKind(rpc.ErrorPermissionDenied)
	})
	r.click(p, "Run online checks")
	r.settle(p, &p.work)
	r.mustShow("Checks failed for builder: Permission was declined or revoked. Request access before retrying.")
	for _, label := range []string{"OK · config · parsed", "Exit code", "Copy diagnostics", "Export diagnostics"} {
		r.mustHide(label)
	}
	if err := r.daemon.Disconnect(remoteEndpoint); err != nil {
		t.Fatal(err)
	}
	r.await(func(v *state.View) bool { return !bind(v, remoteEndpoint).live })
	r.frame(p)
	for _, label := range []string{"Run local checks", "Run online checks"} {
		if !r.button(label).Desc.Disabled {
			t.Fatalf("%s available for disconnected builder", label)
		}
		r.click(p, label)
	}
	r.settle(p, &p.work)
	if len(r.daemon.sent(rpc.MethodDiagnosticsRun)) != 2 || len(r.life.diags) != 0 {
		t.Fatal("disconnect dispatched another check or fell back to local diagnostics")
	}
	wantNoPublication(t, r)
}

func TestReportingEnableRequiresTypedYesAndSendsTheShownHash(t *testing.T) {
	r := reportingRig(t)
	p := r.panels.Failures
	r.daemon.on(rpc.MethodReportingEnable, func(call) (any, error) {
		return rpc.ReportingEnableResult{ConsentReceipt: &rpc.ReportingConsentReceipt{SchemaVersion: 1, Method: "gh", TextHash: "hash-gh", Time: "2026-11-24T00:00:00.000Z"}, Authorization: "ready"}, nil
	})
	r.mustShow("Send masked excerpts of gh failures.")
	r.typeInto(p, "Type yes to agree to the text above", "Yes")
	if !r.button("Enable reporting").Desc.Disabled {
		t.Fatal("only the exact word yes may enable reporting")
	}
	r.click(p, "Enable reporting")
	r.settle(p, &p.work)
	if n := len(r.daemon.sent(rpc.MethodReportingEnable)); n != 0 {
		t.Fatalf("a mistyped confirmation sent %d enables", n)
	}
	r.daemon.on(rpc.MethodReportingRead, reportingEnabled)
	r.typeInto(p, "Type yes to agree to the text above", "yes")
	r.click(p, "Enable reporting")
	r.settle(p, &p.work)
	sent := r.daemon.sent(rpc.MethodReportingEnable)
	if len(sent) != 1 {
		t.Fatalf("enable sent %d times", len(sent))
	}
	got := params[rpc.ReportingEnableParams](t, sent[0])
	if got.Method != "gh" || got.TextHash != "hash-gh" || got.Confirmation != "yes" || got.OperationID == "" || sent[0].link.Endpoint != remoteEndpoint {
		t.Fatalf("enable request %+v on %s", got, sent[0].link.Endpoint)
	}
	r.mustShow("Consent receipt stored")
	requireFreshConsentAfterRemoval(t, r, p)
}

func requireFreshConsentAfterRemoval(t *testing.T, r *rig, p *Failures) {
	t.Helper()
	r.daemon.on(rpc.MethodReportingRead, func(call) (any, error) {
		return rpc.ReportingState{Method: "gh", Available: true, ConsentText: "New consent", TextHash: "new-hash", Authorization: "ready"}, nil
	})
	reloadReporting(t, r, p)
	r.mustShow("Reporting is off")
	r.mustHide("Reporting is on")
	r.mustHide("Consent receipt stored")
	if !r.button("Enable reporting").Desc.Disabled || r.button("Disable reporting").Desc.Disabled {
		t.Fatal("a fresh off read did not require new consent and retain the removal action")
	}
}

func TestReportingMethodChangeAsksForFreshConsentAndDisableKeepsIssues(t *testing.T) {
	r := reportingRig(t)
	p := r.panels.Failures
	r.daemon.on(rpc.MethodReportingDisable, func(call) (any, error) {
		return rpc.ReportingDisableResult{QueuedReportsDeleted: true}, nil
	})
	r.typeInto(p, "Type yes to agree to the text above", "yes")
	r.click(p, "Report with app")
	r.settle(p, &p.work)
	r.mustShow("Send masked excerpts of app failures.")
	if p.report.confirm.Text() != "" {
		t.Fatal("changing the method must discard the earlier confirmation")
	}
	r.click(p, "Disable reporting")
	r.settle(p, &p.work)
	if len(r.daemon.sent(rpc.MethodReportingDisable)) != 1 {
		t.Fatal("Disable must call dalgona/reporting/disable")
	}
	r.mustShow("Issues already published on GitHub stay published.")
}

const (
	maskedRecord  = `{"id":"f-1","time":"2026-11-20T10:00:00Z","class":"panic","tool":"shell","error":"boom at [MASKED]","stack":[{"function":"main.run","file":"run.go","line":12}],"args":"","output":"exit 2","contentFree":false,"reportable":true,"fingerprint":"ab12"}`
	removedRecord = `{"id":"f-2","time":"2026-11-21T11:00:00Z","class":"tool_error","tool":"","error":"","stack":[],"args":"","output":"","contentFree":true,"reportable":false}`
	firstRow      = "2026-11-20T10:00:00Z · panic · shell · reportable"
	removedRow    = "2026-11-21T11:00:00Z · tool_error · no tool · content removed"
)

func failuresRig(t *testing.T) *rig {
	t.Helper()
	r := newRig(t)
	r.connect(localEndpoint, remoteEndpoint)
	r.daemon.on(rpc.MethodAuthProviders, func(call) (any, error) { return rpc.AuthProvidersResponse{}, nil })
	r.daemon.on(rpc.MethodReportingRead, reportingEnabled)
	r.daemon.onAt(remoteEndpoint, rpc.MethodFailuresList, func(call) (any, error) {
		return rpc.FailuresListResult{Records: []rpc.FailureSummary{
			{ID: "f-1", Time: "2026-11-20T10:00:00Z", Class: "panic", Tool: "shell", Reportable: true},
			{ID: "f-2", Time: "2026-11-21T11:00:00Z", Class: "tool_error", ContentFree: true},
		}}, nil
	})
	r.daemon.onAt(remoteEndpoint, rpc.MethodFailuresRead, func(c call) (any, error) {
		switch params[rpc.FailureReadParams](t, c).ID {
		case "f-1":
			return jsontext.Value(maskedRecord), nil
		case "f-2":
			return jsontext.Value(removedRecord), nil
		}
		return nil, rpc.NativeKind(rpc.ErrorNotFound)
	})
	p := r.panels.Failures
	p.Opened(shell.Route{Panel: "failures", Thread: remoteThread})
	r.settle(p, &p.work)
	return r
}

func wantNoPublication(t *testing.T, r *rig) {
	t.Helper()
	for _, method := range []string{rpc.MethodReportingEnable, rpc.MethodReportingDisable, rpc.MethodAuthStart} {
		if n := len(r.daemon.sent(method)); n != 0 {
			t.Fatalf("viewing or exporting a record sent %s %d times", method, n)
		}
	}
}

func TestFailureRecordOpensOnItsEndpointAndShowsTheMaskedFields(t *testing.T) {
	r := failuresRig(t)
	p := r.panels.Failures
	r.mustShow(removedRow)
	r.click(p, firstRow)
	r.settle(p, &p.work)
	reads := r.daemon.sent(rpc.MethodFailuresRead)
	if len(reads) != 1 || reads[0].link.Endpoint != remoteEndpoint || params[rpc.FailureReadParams](t, reads[0]).ID != "f-1" {
		t.Fatalf("failures/read calls %+v; want f-1 once on builder", reads)
	}
	for _, want := range []string{"Record f-1 on builder", "2026-11-20T10:00:00Z · panic · shell", "Error: boom at [MASKED]", "Output: exit 2", "Arguments: unavailable", "main.run run.go:12"} {
		r.mustShow(want)
	}
	r.mustHide("content was removed")
	wantNoPublication(t, r)
}

func TestFailureRecordWithRemovedContentSaysSoAndAGoneRecordIsNamed(t *testing.T) {
	r := failuresRig(t)
	p := r.panels.Failures
	r.click(p, removedRow)
	r.settle(p, &p.work)
	r.mustShow("This record's content was removed by masking; only its metadata remains.")
	r.mustShow("Error: unavailable")
	r.mustShow("Output: unavailable")
	r.daemon.onAt(remoteEndpoint, rpc.MethodFailuresRead, func(call) (any, error) { return nil, rpc.NativeKind(rpc.ErrorNotFound) })
	r.click(p, firstRow)
	r.settle(p, &p.work)
	r.mustShow("The record is gone; it was removed after the list loaded.")
	r.mustHide("Record f-2 on builder")
	r.mustHide("Export record")
}

func exportTarget(t *testing.T, name string) (target, witness string) {
	t.Helper()
	dir := t.TempDir()
	target, witness = filepath.Join(dir, name), filepath.Join(dir, "witness")
	if err := os.WriteFile(target, []byte("previous content"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(target, witness); err != nil {
		t.Fatal(err)
	}
	return target, witness
}

func wantAtomicExport(t *testing.T, target, witness, want string) {
	t.Helper()
	got, err := os.ReadFile(target)
	if err != nil || string(got) != want {
		t.Fatalf("exported %q (%v), want %q", got, err, want)
	}
	old, err := os.ReadFile(witness)
	if err != nil || string(old) != "previous content" {
		t.Fatalf("the export rewrote the previous file in place: its other link holds %q (%v)", old, err)
	}
	entries, err := os.ReadDir(filepath.Dir(target))
	if err != nil || len(entries) != 2 {
		t.Fatalf("the export left %d entries (%v) in the folder, want the file and its witness", len(entries), err)
	}
}

func (r *rig) lastDialog() platform.DialogRequest {
	r.t.Helper()
	r.dialogMu.Lock()
	defer r.dialogMu.Unlock()
	if len(r.dialogs) == 0 {
		r.t.Fatal("no dialog was requested")
	}
	return r.dialogs[len(r.dialogs)-1]
}

func TestFailureExportWritesTheMaskedRecordAtomicallyAndEnablesNothing(t *testing.T) {
	r := failuresRig(t)
	p := r.panels.Failures
	r.click(p, firstRow)
	r.settle(p, &p.work)
	r.click(p, "Export record")
	r.settle(p, &p.work)
	r.mustHide("Export failed")
	r.mustHide("Exported the masked record")
	target, witness := exportTarget(t, "record.json")
	r.chosen = target
	r.click(p, "Export record")
	r.settle(p, &p.work)
	r.mustShow("Exported the masked record. Exporting never enables reporting.")
	wantAtomicExport(t, target, witness, maskedRecord)
	req := r.lastDialog()
	if req.Kind != platform.DialogSaveFile || req.SuggestedName != "dalgona-failure-f-1.json" || len(req.Filters) != 1 || !slices.Equal(req.Filters[0].Extensions, []string{"json"}) || req.Check() != nil {
		t.Fatalf("save dialog %+v (%v); want the suggested record name with a json filter", req, req.Check())
	}
	wantNoPublication(t, r)
}

func TestDiagnosticsExportIsAtomicAndACancelledDialogIsNotAFailure(t *testing.T) {
	r := newRig(t)
	p := r.panels.Diagnostics
	r.life.diag = []DiagnosticRow{{Status: "warn", Check: "provider", Detail: "no key"}}
	p.Opened(shell.Route{Panel: "doctor", Thread: state.ThreadKey{Endpoint: localEndpoint}})
	r.settle(p, &p.work)
	r.click(p, "Run local checks")
	r.settle(p, &p.work)
	r.click(p, "Export diagnostics")
	r.settle(p, &p.work)
	r.mustHide("Export failed")
	r.mustHide("Exported the masked diagnostics.")
	target, witness := exportTarget(t, "report.txt")
	r.chosen = target
	r.click(p, "Export diagnostics")
	r.settle(p, &p.work)
	r.mustShow("Exported the masked diagnostics.")
	wantAtomicExport(t, target, witness, "dalgona diagnostics for "+string(localEndpoint)+" (local)\nwarn\tprovider\tno key\nexit code 0\n")
	if req := r.lastDialog(); req.SuggestedName != "dalgona-diagnostics.txt" || len(req.Filters) != 1 || !slices.Equal(req.Filters[0].Extensions, []string{"txt"}) {
		t.Fatalf("save dialog %+v; want the diagnostics name with a txt filter", req)
	}
}

func TestExportFiltersFollowTheSuggestedExtension(t *testing.T) {
	cases := map[string][]string{"a.json": {"json"}, "archive.tar.gz": {"gz"}, "Makefile": nil, "odd.*": nil, "trailing.": nil}
	for name, want := range cases {
		var got []string
		for _, f := range exportFilters(name) {
			got = append(got, f.Extensions...)
		}
		req := platform.DialogRequest{Kind: platform.DialogSaveFile, Title: "Export " + name, SuggestedName: name, Filters: exportFilters(name)}
		if !slices.Equal(got, want) || req.Check() != nil {
			t.Fatalf("%s: filter extensions %v (%v), want %v in a valid request", name, got, req.Check(), want)
		}
	}
}

func TestFailedDisableStaysVisibleAndIsNotShownAsOff(t *testing.T) {
	r := failuresRig(t)
	p := r.panels.Failures
	r.daemon.on(rpc.MethodReportingDisable, func(call) (any, error) { return nil, rpc.NativeKind(rpc.ErrorPermissionDenied) })
	r.click(p, "Disable reporting")
	r.settle(p, &p.work)
	if n := len(r.daemon.sent(rpc.MethodReportingDisable)); n != 1 {
		t.Fatalf("disable sent %d times, want 1", n)
	}
	r.mustShow("Permission was declined or revoked. Request access before retrying.")
	r.mustShow("Reporting is on with method gh.")
	r.mustHide("Reporting is off")
	for _, a := range r.announced {
		if strings.Contains(a.Text, "disabled") {
			t.Fatalf("a failed disable announced %q", a.Text)
		}
	}
}

func reporterRig(t *testing.T, targets ...rpc.AuthDescriptor) *rig {
	t.Helper()
	r := failuresRig(t)
	p := r.panels.Failures
	r.daemon.on(rpc.MethodReportingRead, func(c call) (any, error) {
		return rpc.ReportingState{Method: cmp.Or(params[rpc.ReportingReadParams](t, c).Method, "gh"), Available: true, Authorization: "required"}, nil
	})
	r.daemon.on(rpc.MethodAuthProviders, func(call) (any, error) { return rpc.AuthProvidersResponse{Targets: targets}, nil })
	r.mustHide("Reporter App login")
	r.click(p, "Report with app")
	r.settle(p, &p.work)
	r.settle(p, &p.work)
	r.mustShow("Reporter App login")
	return r
}

var (
	reporterApp   = rpc.AuthTarget{Kind: "reporter", ID: "failure-reporting"}
	decoyProvider = rpc.AuthDescriptor{Target: rpc.AuthTarget{Kind: "provider", ID: "failure-reporting"}, DisplayName: "Decoy provider", Flows: []string{rpc.AuthFlowAPIKey}}
)

func TestReporterAppSignInBindsTheReporterTarget(t *testing.T) {
	r := reporterRig(t, decoyProvider, rpc.AuthDescriptor{Target: reporterApp, DisplayName: "Reporter App", Flows: []string{rpc.AuthFlowDeviceCode}})
	p := r.panels.Failures
	r.daemon.on(rpc.MethodAuthStart, func(call) (any, error) {
		return rpc.AuthStatus{TransactionID: "tx-1", Target: reporterApp, State: "failed"}, nil
	})
	r.mustHide("Log in with an API key")
	r.click(p, "Log in with a device code")
	r.settle(p, &p.work)
	starts := r.daemon.sent(rpc.MethodAuthStart)
	if len(starts) != 1 || starts[0].link.Endpoint != remoteEndpoint {
		t.Fatalf("auth/start calls %+v; want one on builder", starts)
	}
	if got := params[rpc.AuthStartParams](t, starts[0]); got.Target != reporterApp || got.Flow != rpc.AuthFlowDeviceCode || got.CallbackMode != "device" {
		t.Fatalf("auth/start %+v; want the reporter target with the device flow", got)
	}
}

func TestReporterAppSignInNeverFallsBackToAnotherTarget(t *testing.T) {
	r := reporterRig(t, decoyProvider)
	r.mustShow("The daemon offers no login target for Reporter App.")
	r.mustHide("Log in with an API key")
	if n := len(r.daemon.sent(rpc.MethodAuthStart)); n != 0 {
		t.Fatalf("a missing reporter target started %d logins", n)
	}
	p := r.panels.Failures
	asked := len(r.daemon.sent(rpc.MethodAuthProviders))
	r.settle(p, &p.work)
	r.settle(p, &p.work)
	if n := len(r.daemon.sent(rpc.MethodAuthProviders)); n != asked {
		t.Fatalf("a missing reporter target asked for the providers %d more times", n-asked)
	}
}

func TestReportingInFlightCannotBeRetriedAfterEndpointDetour(t *testing.T) {
	r := reportingRig(t)
	r.connect(localEndpoint)
	p := r.panels.Failures
	gate := r.daemon.gate(rpc.MethodReportingEnable)
	r.daemon.on(rpc.MethodReportingEnable, func(call) (any, error) { return nil, errTransportLost })
	r.daemon.on(rpc.MethodOperationRead, func(call) (any, error) { return nil, rpc.NativeKind(rpc.ErrorNotFound) })
	r.typeInto(p, "Type yes to agree to the text above", "yes")
	r.click(p, "Enable reporting")
	waitSent(t, r.daemon, rpc.MethodReportingEnable, 1)
	p.Opened(shell.Route{Panel: "failures", Thread: localThread})
	r.frame(p)
	p.Opened(shell.Route{Panel: "failures", Thread: remoteThread})
	r.await(func(*state.View) bool {
		r.frame(p)
		return r.shows("Enable reporting")
	})
	if check, ok := r.find("Check outcome"); ok && !check.Desc.Disabled {
		r.click(p, "Check outcome")
		r.await(func(*state.View) bool {
			r.frame(p)
			return !p.report.enable.running()
		})
	}
	r.mustHide("safe to try again")
	r.click(p, "Enable reporting")
	close(gate)
	r.settle(p, &p.work)
	r.mustShow("Outcome unknown on builder")
	r.click(p, "Check outcome")
	r.settle(p, &p.work)
	r.mustShow("safe to try again")
	if len(r.daemon.sent(rpc.MethodReportingEnable)) != 1 {
		t.Fatal("the endpoint detour repeated the enable before the first request finished")
	}
}

func TestReportingReloadCannotOverwriteALaterConsentResult(t *testing.T) {
	r := reportingRig(t)
	p := r.panels.Failures
	enable := r.daemon.gate(rpc.MethodReportingEnable)
	r.daemon.on(rpc.MethodReportingEnable, func(call) (any, error) {
		return rpc.ReportingEnableResult{ConsentReceipt: &rpc.ReportingConsentReceipt{Method: "gh", Time: "2026-11-24T00:00:00.000Z"}}, nil
	})
	r.typeInto(p, "Type yes to agree to the text above", "yes")
	r.click(p, "Enable reporting")
	waitSent(t, r.daemon, rpc.MethodReportingEnable, 1)
	stale := r.daemon.gate(rpc.MethodReportingRead)
	r.click(p, "Reload")
	waitSent(t, r.daemon, rpc.MethodReportingRead, 2)
	close(r.daemon.gate(rpc.MethodReportingRead))
	r.daemon.on(rpc.MethodReportingRead, func(call) (any, error) {
		return rpc.ReportingState{Enabled: true, Available: true, Method: "gh", Authorization: "ready"}, nil
	})
	close(enable)
	r.await(func(*state.View) bool {
		r.frame(p)
		return r.shows("Reporting is on with method gh. Authorization: ready.")
	})
	close(stale)
	r.settle(p, &p.work)
	r.mustShow("Reporting is on with method gh. Authorization: ready.")
	r.mustHide("Reporting is off")
	r.mustHide("Enable reporting")
}

func TestReporterAppReloadRechecksMethodsWithoutStartingLogin(t *testing.T) {
	r := reporterRig(t, rpc.AuthDescriptor{Target: reporterApp, UnavailableReason: "Consent is required"})
	p := r.panels.Failures
	r.mustShow("Login is unavailable: Consent is required")
	r.daemon.on(rpc.MethodReportingRead, func(call) (any, error) {
		return rpc.ReportingState{Method: "app", Enabled: true, Available: true, Authorization: "required"}, nil
	})
	r.daemon.on(rpc.MethodAuthProviders, func(call) (any, error) {
		return rpc.AuthProvidersResponse{Targets: []rpc.AuthDescriptor{{Target: reporterApp, DisplayName: "Reporter App", Flows: []string{rpc.AuthFlowDeviceCode}}}}, nil
	})
	r.click(p, "Reload")
	r.settle(p, &p.work)
	r.settle(p, &p.work)
	r.mustShow("Log in with a device code")
	r.mustHide("Login is unavailable")
	wantNoPublication(t, r)
}

func TestReportingCheckUsesTheConfiguredMethodAfterAnEndpointDetour(t *testing.T) {
	r := reportingRig(t)
	r.connect(localEndpoint)
	p := r.panels.Failures
	r.click(p, "Report with app")
	r.settle(p, &p.work)
	first := unknownEnable(t, r)
	if params[rpc.ReportingEnableParams](t, first).Method != "app" {
		t.Fatal("the app confirmation was not sent for the selected method")
	}
	p.Opened(shell.Route{Panel: "failures", Thread: localThread})
	r.settle(p, &p.work)
	r.mustHide("Check outcome")
	p.Opened(shell.Route{Panel: "failures", Thread: remoteThread})
	r.settle(p, &p.work)
	r.mustShow("Reporting is off with method gh.")
	r.daemon.on(rpc.MethodReportingRead, func(c call) (any, error) {
		method := cmp.Or(params[rpc.ReportingReadParams](t, c).Method, "app")
		return rpc.ReportingState{Method: method, Enabled: method == "app", Available: true, Authorization: "ready"}, nil
	})
	r.daemon.on(rpc.MethodOperationRead, func(call) (any, error) {
		return rpc.OperationRecord{State: "succeeded", Method: rpc.MethodReportingEnable, Result: jsontext.Value(`{"consentReceipt":{"method":"app","time":"2026-11-24T00:00:00.000Z"},"authorization":"ready"}`)}, nil
	})
	r.click(p, "Check outcome")
	r.settle(p, &p.work)
	r.settle(p, &p.work)
	r.mustShow("Reporting is on with method app. Authorization: ready.")
	r.mustShow("Consent receipt stored")
	r.mustHide("Reporting is off")
	r.mustHide("Enable reporting")
	if len(r.daemon.sent(rpc.MethodReportingEnable)) != 1 || len(r.daemon.sent(rpc.MethodAuthStart)) != 0 {
		t.Fatal("checking the app receipt repeated consent or started login")
	}
}

func TestReportingCheckedDisablePreservesTheRemovalResult(t *testing.T) {
	for _, scenario := range []string{"refreshed", "unavailable"} {
		t.Run(scenario, func(t *testing.T) {
			r := failuresRig(t)
			p := r.panels.Failures
			r.daemon.on(rpc.MethodReportingDisable, func(call) (any, error) { return nil, errTransportLost })
			r.click(p, "Disable reporting")
			r.settle(p, &p.work)
			r.mustShow("Outcome unknown on builder")
			r.daemon.on(rpc.MethodOperationRead, func(call) (any, error) {
				return rpc.OperationRecord{State: "succeeded", Method: rpc.MethodReportingDisable, Result: jsontext.Value(`{"enabled":false,"queuedReportsDeleted":true,"publishedIssuesDeleted":false}`)}, nil
			})
			r.daemon.on(rpc.MethodReportingRead, func(call) (any, error) {
				if scenario == "unavailable" {
					return nil, rpc.NativeKind(rpc.ErrorUnavailable)
				}
				return rpc.ReportingState{Method: "gh", Available: true}, nil
			})
			r.click(p, "Check outcome")
			r.settle(p, &p.work)
			r.settle(p, &p.work)
			if scenario == "unavailable" {
				r.mustShow("Reporting state did not load")
			}
			checkReportingRemoval(t, r)
		})
	}
}

func checkReportingRemoval(t *testing.T, r *rig) {
	t.Helper()
	r.mustShow("Reporting is off. Consent, App credentials, and queued excerpts were removed.")
	r.mustShow("Issues already published on GitHub stay published.")
	r.mustHide("Reporting is on")
	if len(r.daemon.sent(rpc.MethodReportingDisable)) != 1 {
		t.Fatal("checking the removal repeated it")
	}
}

func TestReportingEarlierReceiptCannotUndoNewerDisable(t *testing.T) {
	r := reportingRig(t)
	p := r.panels.Failures
	first := unknownEnable(t, r)
	r.daemon.on(rpc.MethodReportingDisable, func(call) (any, error) {
		return rpc.ReportingDisableResult{QueuedReportsDeleted: true}, nil
	})
	r.click(p, "Disable reporting")
	r.settle(p, &p.work)
	checkReportingRemoval(t, r)
	r.daemon.on(rpc.MethodOperationRead, func(call) (any, error) {
		return rpc.OperationRecord{State: "succeeded", Method: rpc.MethodReportingEnable, Result: jsontext.Value(`{"consentReceipt":{"method":"gh","time":"2026-11-24T00:00:00.000Z"}}`)}, nil
	})
	start := len(r.announced)
	r.click(p, "Check outcome")
	r.settle(p, &p.work)
	checkReportingRemoval(t, r)
	r.mustHide("Check outcome")
	reads := r.daemon.sent(rpc.MethodOperationRead)
	if len(reads) != 1 || params[rpc.OperationParams](t, reads[0]).OperationID != params[rpc.ReportingEnableParams](t, first).OperationID {
		t.Fatalf("expected inspection of the earlier enable, got %+v", reads)
	}
	if len(r.daemon.sent(rpc.MethodReportingEnable)) != 1 {
		t.Fatal("checking historical consent submitted it again")
	}
	for _, msg := range r.announced[start:] {
		if strings.Contains(msg.Text, "reporting enabled") {
			t.Fatalf("historical consent was announced as current: %s", msg.Text)
		}
	}
	r.daemon.on(rpc.MethodReportingRead, func(call) (any, error) { return nil, rpc.NativeKind(rpc.ErrorUnavailable) })
	reloadReporting(t, r, p)
	r.mustShow("Reporting state did not load")
	checkReportingRemoval(t, r)
	r.mustHide("Disable reporting")
	r.mustHide("Enable reporting")
	r.daemon.on(rpc.MethodReportingRead, reportingEnabled)
	reloadReporting(t, r, p)
	r.mustShow("Reporting is on with method gh")
	r.mustHide("Reporting is off")
	r.mustHide("Enable reporting")
	if r.button("Disable reporting").Desc.Disabled {
		t.Fatal("the current reporting method could not be disabled")
	}
}

func reportingEnabled(call) (any, error) {
	return rpc.ReportingState{Method: "gh", Enabled: true, Available: true, Authorization: "ready"}, nil
}

func reloadReporting(t *testing.T, r *rig, p *Failures) {
	t.Helper()
	announced := len(r.announced)
	enables := len(r.daemon.sent(rpc.MethodReportingEnable))
	disables := len(r.daemon.sent(rpc.MethodReportingDisable))
	checks := len(r.daemon.sent(rpc.MethodOperationRead))
	r.click(p, "Reload")
	r.settle(p, &p.work)
	r.settle(p, &p.work)
	if len(r.announced) != announced || len(r.daemon.sent(rpc.MethodReportingEnable)) != enables || len(r.daemon.sent(rpc.MethodReportingDisable)) != disables || len(r.daemon.sent(rpc.MethodOperationRead)) != checks {
		t.Fatal("reloading reporting repeated an operation or announcement")
	}
}
