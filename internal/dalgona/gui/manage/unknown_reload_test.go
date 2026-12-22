//go:build gui

package manage

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
)

func TestServersReloadWithoutReceipts(t *testing.T) {
	for _, closed := range []bool{false, true} {
		r, p := serversRig(t, stableServerInventory())
		r.withoutReceipts(p)
		r.settle(p, &p.work)
		r.daemon.onAt(remoteEndpoint, rpc.MethodMCPConfigWrite, func(call) (any, error) { return nil, errTransportLost })
		r.click(p, "Remove alpha")
		r.settle(p, &p.work)
		if closed {
			p.Close()
			p = New(r.hub).Servers
			p.Opened(shell.Route{Panel: "mcp", Thread: remoteThread})
			r.settle(p, &p.work)
		}
		if !r.button("Add user server").Desc.Disabled {
			t.Fatal("unconfirmed removal allowed another write before reload")
		}
		r.click(p, "Reload")
		r.settle(p, &p.work)
		if r.button("Add user server").Desc.Disabled {
			t.Fatalf("inventory reload did not release the write, original window closed: %v", closed)
		}
		other := New(r.hub).Servers
		other.Opened(shell.Route{Panel: "mcp", Thread: remoteThread})
		r.settle(other, &other.work)
		if r.button("Add user server").Desc.Disabled || len(r.daemon.sent(rpc.MethodMCPConfigWrite)) != 1 {
			t.Fatal("reload left another window blocked or repeated the removal")
		}
	}
}

func TestReportingReloadWithoutReceipts(t *testing.T) {
	r := reportingRig(t)
	p := r.panels.Failures
	r.daemon.on(rpc.MethodReportingRead, reportingEnabled)
	r.withoutReceipts(p)
	r.settle(p, &p.work)
	r.daemon.on(rpc.MethodReportingDisable, func(call) (any, error) { return nil, errTransportLost })
	r.click(p, "Disable reporting")
	r.settle(p, &p.work)
	r.settle(p, &p.work)
	if !r.button("Disable reporting").Desc.Disabled {
		t.Fatal("automatic refresh released an unconfirmed disable")
	}
	reloadReporting(t, r, p)
	if r.button("Disable reporting").Desc.Disabled {
		t.Fatal("reporting reload did not release the unconfirmed disable")
	}
}
